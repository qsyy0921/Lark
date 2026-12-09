# 01. 系统架构与 DDD 领域建模设计

> **项目定位**：以 IM（即时通讯）为底座的飞书式生产级协作平台（Go 后端 + React 前端）
> **架构风格**：务实版 DDD（领域驱动设计）+ 六边形依赖倒置 + 领域事件驱动 + 双活无状态集群

---

## 1. 生产级多节点物理拓扑

基于三台实测主机，遵循 **「开发机 / 无状态计算层 / 有状态数据层」分离** 原则：

```mermaid
flowchart TB
    Dev["172.31.50.1 (Windows 11 / i9 / 64GB)<br/>开发工作站：Go 1.26 + Node 25 + pnpm"]

    subgraph Node2["172.31.50.2 (Ubuntu 26.04 / 72C / 121GB / NVMe)"]
        Nginx["Nginx :8800<br/>静态前端 + HTTP/WS 负载均衡"]
        App1["Go App 实例 #1 :8810<br/>HTTP API + WS Hub"]
        Obs["Prometheus :9090 + Grafana :3100 + Loki<br/>可观测性中心"]
    end

    subgraph Node8["172.31.50.8 (Ubuntu 26.04 / 72C / 60GB / 366GB Free)"]
        App2["Go App 实例 #2 :8810<br/>HTTP API + WS Hub"]
        PG[("PostgreSQL 16 :5432<br/>主业务库 (lark_prod / lark_dev)")]
        Redis[("Redis 7 :6379<br/>Pub/Sub 跨节点广播 / 在线状态 / 限流 / RefreshToken")]
        MinIO[("MinIO :9000/:9001<br/>图片与附件对象存储")]
    end

    Dev -. "开发直连 lark_dev / 部署" .-> Node8
    Dev -. "发布构建" .-> Node2

    Nginx --> App1
    Nginx --> App2

    App1 --> PG
    App2 --> PG
    App1 <--> Redis
    App2 <--> Redis
    App1 --> MinIO
    App2 --> MinIO

    Obs -. "拉取 /metrics" .-> App1
    Obs -. "拉取 /metrics" .-> App2
```

### 为什么这样部署才是“生产级”？
1. **应用层无状态（Stateless）**：`App #1` 和 `App #2` 本地**不存数据库、不存上传文件、不存单机独享会话状态**，挂掉任意一台不影响整体可用性。
2. **跨节点实时投递**：A 连在 `.2`、B 连在 `.8` 时，消息先落库 PostgreSQL 保证不丢，再通过 Redis Pub/Sub 通知所有在线网关，哪个网关持有 B 的 WebSocket 连接就由谁推送。
3. **直传对象存储**：聊天图片/文件由 Go 签发 MinIO 预签名 URL，React 浏览器直传 MinIO，大文件绝不拖垮 Go 业务网关内存。

---

## 2. DDD 战略设计：限界上下文（Bounded Context）

我们先通过“事件风暴”思想，把整个协作平台拆成 **3 个内聚的限界上下文** + **1 个共享内核（Shared Kernel）**：

```mermaid
flowchart LR
    subgraph Identity["1. Identity（身份与组织上下文）"]
        User["User 聚合根"]
        Session["RefreshSession 实体"]
    end

    subgraph Messaging["2. Messaging（IM 底座上下文 — 核心域）"]
        Conv["Conversation 聚合根"]
        Msg["Message 实体"]
        Cursor["ReadCursor 值对象"]
    end

    subgraph Collaboration["3. Collaboration（协作上下文 — 支撑域）"]
        Task["Task 聚合根"]
        Doc["Doc 聚合根 (Phase 4)"]
    end

    Bus[["Domain Event Bus<br/>(进程内 + Redis Pub/Sub)"]]

    Collaboration -- "发布 TaskCreated / TaskStatusChanged" --> Bus
    Bus -- "订阅并生成/更新 task_card 消息" --> Messaging
    Messaging -- "校验发送者存在 (通过防腐层 ACL 只读接口)" --> Identity
```

### 上下文边界规则（铁律）
1. **禁止跨上下文直接写对方的数据库表**：例如 `Collaboration` 创建任务时，**绝不允许**直接 `INSERT INTO messages`，必须发布领域事件 `TaskCreated`，由 `Messaging` 上下文自己决定如何落库一条 `task_card` 消息并推送。
2. **上下文之间只传 ID 和只读视图（ACL 防腐层）**：`Messaging` 里不直接引用 `Identity` 的 `User` 数据库模型，只存 `sender_id`，需要头像/昵称时通过 `UserProfileReader` 接口批量查询。
3. **允许适当冗余快照**：推送消息给前端时，可附带发送者昵称/头像，避免前端每渲染一条消息就发一次 HTTP 请求。

---

## 3. DDD 战术设计：各上下文核心模型与业务不变量

> **什么是“业务不变量（Invariant）”？**
> 就是“无论什么接口、什么并发情况下，都绝对不允许被破坏的业务规则”。在 DDD 里，不变量必须由**聚合根的方法**亲自守护，而不是散落在各个 Controller/SQL 里。

### 3.1 `identity` 上下文（身份认证）

| 元素类型 | 名称 | 核心属性与职责 |
| :--- | :--- | :--- |
| **聚合根** | `User` | `ID`, `Username`, `Email`, `DisplayName`, `AvatarURL`, `PasswordHash`, `Status(active/disabled)`, `CreatedAt` |
| **值对象** | `PasswordHash` | 封装 `bcrypt` 生成与比对，确保明文密码永远不会泄漏到日志或 JSON |
| **值对象** | `TokenPair` | `AccessToken`（短期 15m JWT）+ `RefreshToken`（长期 7d，存 Redis/DB 支持撤销与踢人） |
| **仓储接口** | `UserRepository` | `Save`, `FindByID`, `FindByEmail`, `FindByIDs`（批量查头像昵称） |

**核心不变量**：
- 邮箱/用户名全局唯一（不区分大小写规范化）。
- 被禁用（`disabled`）的用户不允许登录，也不允许刷新 Token。

---

### 3.2 `messaging` 上下文（IM 核心底座）

这是整个软件最核心的领域，必须建模得极其扎实：

| 元素类型 | 名称 | 核心属性与职责 |
| :--- | :--- | :--- |
| **聚合根** | `Conversation` | `ID`, `Type(dm/group)`, `Name`, `OwnerID`, `DirectKey`(单聊唯一防重键), `LastSeq`, `LastMessageAt`, `Members` |
| **子实体** | `Member` | `ConversationID`, `UserID`, `Role(owner/admin/member)`, `LastReadSeq`, `Muted`, `JoinedAt` |
| **聚合根/实体** | `Message` | `ID(UUIDv7)`, `ConversationID`, `Seq(会话内严格递增)`, `ClientMsgID(客户端幂等键)`, `SenderID`, `MsgType`, `Content(JSON)`, `ReplyToMsgID`, `RevokedAt`, `CreatedAt` |
| **值对象** | `MessageType` | `text` / `image` / `file` / `task_card` / `system` |
| **值对象** | `UnreadCount` | 领域计算公式：`max(0, conversation.LastSeq - member.LastReadSeq)` |
| **领域事件** | `MessageSent` | 消息落库成功后发出 → 触发 Redis Pub/Sub 广播给所有在线成员的 WS 连接 |
| **领域事件** | `MessageUpdated` | 消息被撤回、或任务卡片状态更新后发出 → 广播前端原地刷新该条消息 |
| **领域事件** | `ReadCursorAdvanced` | 某用户已读游标前进 → 同步给该用户的其他在线设备（多端同步消红点！） |

**核心不变量（由领域层严格强制）**：
1. **单聊唯一性**：A 和 B 之间只能存在**唯一一个**单聊会话。通过规范化 `DirectKey = min(userA, userB) + ":" + max(userA, userB)` + 数据库唯一约束根治并发重复建单聊问题。
2. **成员权限校验**：只有当前会话的成员才能发送消息或拉取历史消息；单聊不允许增删成员；群聊只有 `owner/admin` 可踢人或改群名。
3. **消息序号 `Seq` 严格单调递增且无间隙冲突**：每个会话内部独立递增（1, 2, 3...），在数据库事务中原子递增 `conversations.last_seq` 并将新值赋予 `messages.seq`。
4. **消息发送幂等性**：同一个 `(conversation_id, sender_id, client_msg_id)` 重复提交时，直接返回已落库的那条消息，绝不重复入库或重复推送。
5. **已读游标只进不退**：`new_read_seq` 必须满足 `member.LastReadSeq < new_read_seq <= conversation.LastSeq`。
6. **撤回规则**：仅发送者本人（或群主）且在允许时限内（如 2 分钟内，管理员除外）可撤回，撤回采用软标记 `revoked_at` + 内容替换，保留 `seq` 连续性。

---

### 3.3 `collaboration` 上下文（飞书式协作能力）

以 **「群内协作任务卡片」** 作为第一个长在 IM 上的业务域，完整演示跨上下文协作：

| 元素类型 | 名称 | 核心属性与职责 |
| :--- | :--- | :--- |
| **聚合根** | `Task` | `ID`, `ConversationID`(关联群聊), `SourceMessageID`(关联卡片消息), `Title`, `Description`, `CreatorID`, `AssigneeID`, `Status(todo/in_progress/done/cancelled)`, `Priority`, `DueAt`, `Version`(乐观锁版本号) |
| **领域事件** | `TaskCreated` | 触发 `messaging` 在关联群里发送一条 `task_card` 消息，并回写 `SourceMessageID` |
| **领域事件** | `TaskStatusChanged` | 触发 `messaging` 更新原 `task_card` 消息的 `content` 并通过 WS 实时推送 `message.updated` |

**核心不变量**：
- 合法的状态机流转（例如已取消 `cancelled` 的任务不能直接标为 `done`，必须先重新打开）。
- **并发防覆盖（乐观锁 `Version`）**：群里两个人同时点击卡片按钮修改同一个任务时，用 `WHERE id = $1 AND version = $2` 防止状态被静默覆盖。

---

## 4. Go 后端务实 DDD 分层与依赖规则

```mermaid
flowchart TD
    I["interfaces (接口层)<br/>Gin HTTP Handler / WS Endpoint / DTO"]
    A["application (应用层)<br/>UseCase 用例编排 / 事务边界 / 事件发布"]
    D["domain (领域层 — 零外部依赖)<br/>聚合根 / 值对象 / 不变量 / 仓储接口 / 领域事件"]
    Inf["infrastructure (基础设施层)<br/>PostgreSQL(pgx+sqlc) / Redis PubSub / WS Hub / MinIO / JWT"]

    I --> A
    A --> D
    Inf -. "实现 domain 定义的接口 (依赖倒置)" .-> D
```

### 严格依赖检查清单（写代码时对照自检）
- `domain/` 目录下的所有 `.go` 文件：**只能 import Go 标准库和 `internal/shared`**，绝对不能出现 `gin`、`pgx`、`redis`、`websocket`、`minio`！
- `application/`：接收 `Command` / `Query` 结构体，通过 `TxManager` 开启事务，编排 `domain` 逻辑和 `Repository`，**不写 SQL，不直接操作 HTTP Response**。
- `infrastructure/`：实现 `domain` 的仓储接口和外部能力（如 `RealtimeGateway`、`ObjectStorage`）。
- `cmd/server/main.go`（装配根 Composition Root）：统一把所有基础设施实例注入给 Application 和 Interfaces。

---

## 5. 完整 Monorepo 目录蓝图

```text
demoLark/
├── docs/                                   # 架构与协议设计文档（本目录）
│   ├── 01-architecture-and-ddd.md
│   ├── 02-database-schema.md
│   └── 03-api-and-ws-protocol.md
├── deploy/                                 # 生产级多节点部署编排
│   ├── node-data/                          # 部署到 172.31.50.8 (PG + Redis + MinIO)
│   │   └── docker-compose.yml
│   ├── node-app/                           # 部署到 172.31.50.2 & .8 (Go 双活 + Nginx)
│   │   ├── docker-compose.yml
│   │   └── nginx/default.conf
│   └── node-obs/                           # 部署到 172.31.50.2 (Prometheus + Grafana + Loki)
│       └── docker-compose.yml
├── backend/                                # Go DDD 后端
│   ├── cmd/
│   │   ├── server/main.go                  # 业务主服务入口（含优雅停机）
│   │   └── loadtest/main.go                # 千级并发 WS 压测工具 (Phase 4)
│   ├── migrations/                         # 版本化 SQL 迁移脚本 (golang-migrate)
│   ├── internal/
│   │   ├── config/                         # 强类型配置加载
│   │   ├── shared/                         # 共享内核：ErrCode、TxManager、EventBus、ID(UUIDv7)
│   │   ├── identity/                       # 限界上下文 1：身份认证
│   │   │   ├── domain/
│   │   │   ├── application/
│   │   │   ├── infrastructure/
│   │   │   └── interfaces/
│   │   ├── messaging/                      # 限界上下文 2：IM 底座
│   │   │   ├── domain/
│   │   │   ├── application/
│   │   │   ├── infrastructure/
│   │   │   │   ├── persistence/            # PostgreSQL 仓储 (pgx + sqlc)
│   │   │   │   └── realtime/               # WS Hub + Redis Pub/Sub 跨节点路由
│   │   │   └── interfaces/                 # HTTP Handler + WS Handler
│   │   ├── collaboration/                  # 限界上下文 3：协作任务卡片
│   │   │   ├── domain/
│   │   │   ├── application/
│   │   │   ├── infrastructure/
│   │   │   └── interfaces/
│   │   └── platform/                       # 横切平台能力：PG 连接池、Redis、MinIO、Metrics、中间件
│   ├── go.mod
│   └── Dockerfile
└── frontend/                               # React + Vite + TS 前端
    ├── src/
    │   ├── api/                            # HTTP 客户端（含自动刷新 Token 拦截器）
    │   ├── ws/                             # 自封装 WSClient（心跳 / 退避重连 / 差量同步）
    │   ├── stores/                         # Zustand（会话列表 / 未读数 / WS 状态 / 乐观消息）
    │   ├── features/
    │   │   ├── auth/                       # 登录/注册
    │   │   ├── chat/                       # 三栏会话、虚拟消息列表、输入区、已读同步
    │   │   └── tasks/                      # 交互任务卡片、右侧任务协作面板
    │   └── components/                     # 通用 UI 基础组件
    ├── package.json
    └── Dockerfile
```

---

## 6. 核心业务全链路时序（跨节点发消息示例）

看懂下面这张图，就彻底打通了“DDD + 分布式 IM”的任督二脉：

```mermaid
sequenceDiagram
    actor A as 用户A (React @ .2)
    participant App1 as Go实例#1 (.2)
    participant PG as PostgreSQL (.8)
    participant Redis as Redis Pub/Sub (.8)
    participant App2 as Go实例#2 (.8)
    actor B as 用户B (React @ .8)

    A->>A: 1. 生成 client_msg_id，乐观渲染「发送中」
    A->>App1: 2. WS发送 message.send
    App1->>PG: 3. 开启事务: 校验成员 -> 查幂等 -> conversations.last_seq+1 -> 插入 messages
    PG-->>App1: 4. 提交成功，返回正式 msg_id & seq=105
    App1-->>A: 5. WS回包 message.ack (msg_id, seq=105)
    A->>A: 6. 更新气泡状态为「已发送」
    App1->>Redis: 7. 发布领域事件到频道 im:conv:{conv_id} (或按成员路由)
    Redis-->>App1: 8a. 广播给节点#1（同步给A的其他在线设备）
    Redis-->>App2: 8b. 广播给节点#2
    App2->>B: 9. 查本地 Hub 命中用户B，WS推送 message.push (seq=105)
    B->>B: 10. 渲染新消息 / 更新会话未读红点
```
