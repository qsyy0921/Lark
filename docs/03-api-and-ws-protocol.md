# 03. HTTP RESTful API 与 WebSocket 实时协议契约

> **契约先行（Contract-First）**：Go 后端与 React 前端共同遵守本文档。一旦定稿，后端可独立编写 Handler + 单元测试，前端可同时定义 TypeScript 类型并开发界面。

---

## 1. HTTP 统一规范

### 1.1 基础路径与鉴权
- API 版本前缀：`/api/v1`
- 鉴权请求头：`Authorization: Bearer <access_token>`
- 链路追踪头：服务端对每个请求生成或透传 `X-Request-ID`，并同时写入 `slog` 日志与响应 JSON，线上排查问题一查即准。

### 1.2 统一 JSON 响应信封

**成功响应（HTTP 200 / 201）**：
```json
{
  "code": "OK",
  "data": { ... },
  "request_id": "0195a200-7a1c-7000-8000-000000000001"
}
```

**错误响应（HTTP 4xx / 5xx）**：
```json
{
  "code": "CONVERSATION_FORBIDDEN",
  "message": "你不是该会话的成员，无法发送消息",
  "request_id": "0195a200-7a1c-7000-8000-000000000002"
}
```

| HTTP 状态码 | 典型业务错误码 `code` | 含义 |
| :--- | :--- | :--- |
| `400` | `INVALID_ARGUMENT` | 参数校验失败 |
| `401` | `UNAUTHORIZED` / `TOKEN_EXPIRED` | 未登录或 Access Token 过期（前端自动触发 Refresh） |
| `403` | `CONVERSATION_FORBIDDEN` | 非会话成员或无管理员权限 |
| `404` | `NOT_FOUND` | 资源不存在 |
| `409` | `CONFLICT` / `VERSION_CONFLICT` | 邮箱已注册 / 任务乐观锁版本冲突（需刷新后重试） |
| `429` | `RATE_LIMITED` | 触发 Redis 限流 |
| `500` | `INTERNAL_ERROR` | 服务端内部异常（不向前端暴露敏感栈信息） |

---

## 2. RESTful API 完整清单

### 2.1 `identity`（身份与用户）

| 方法 & 路径 | 鉴权 | 说明 | 关键请求 / 响应字段 |
| :--- | :---: | :--- | :--- |
| `POST /api/v1/auth/register` | 否 | 注册账号 | Req: `{ username, email, display_name, password }`<br>Res: `{ user, access_token, refresh_token }` |
| `POST /api/v1/auth/login` | 否 | 密码登录 | Req: `{ account, password, device_info }` (`account` 支持邮箱或用户名)<br>Res: `{ user, access_token, refresh_token }` |
| `POST /api/v1/auth/refresh` | 否 | 刷新双 Token（旋转机制） | Req: `{ refresh_token }`<br>Res: `{ access_token, refresh_token }` |
| `POST /api/v1/auth/logout` | 是 | 注销当前设备 Refresh Token | Req: `{ refresh_token }` |
| `POST /api/v1/auth/ws-ticket` | 是 | **签发一次性 WS 连接票据** | Res: `{ ticket, expires_in: 30 }` *(存 Redis 30 秒，用后即焚)* |
| `GET /api/v1/users/me` | 是 | 获取当前登录用户信息 | Res: `{ id, username, email, display_name, avatar_url }` |
| `GET /api/v1/users?q=张` | 是 | 搜索联系人（用于发起单聊/拉人建群） | Res: `{ items: [UserProfile...] }` |

> **生产级安全设计 —— 为什么 WS 连接要用一次性 `ws-ticket`？**
> 浏览器原生 `new WebSocket(url)` 不支持自定义 `Authorization` 请求头。如果把 JWT 直接拼在 `?token=xxx` 里，JWT 会明文落进 Nginx 访问日志和代理日志。改用 **30 秒有效、使用一次立即删除的随机 Ticket**（`GET /ws?ticket=<uuid>`），既安全又干净！

---

### 2.2 `messaging`（IM 核心会话与消息）

| 方法 & 路径 | 鉴权 | 说明 | 关键请求 / 响应字段 |
| :--- | :---: | :--- | :--- |
| `GET /api/v1/conversations` | 是 | 获取“我的会话列表”（按置顶+最新消息倒序） | Res: `{ items: [{ id, type, name, avatar_url, last_seq, last_read_seq, unread_count, last_msg_preview, last_message_at, peer_user? }] }` |
| `POST /api/v1/conversations/dm` | 是 | 发起/获取单聊（幂等：已存在则直接返回） | Req: `{ target_user_id }`<br>Res: `{ conversation }` |
| `POST /api/v1/conversations/group` | 是 | 创建群聊 | Req: `{ name, member_ids: [...] }`<br>Res: `{ conversation }` |
| `GET /api/v1/conversations/:id/members` | 是 | 获取会话成员列表（含角色与在线状态） | Res: `{ items: [{ user_id, display_name, avatar_url, role, online }] }` |
| `POST /api/v1/conversations/:id/members` | 是 | 邀请成员进群 | Req: `{ user_ids: [...] }` |
| `GET /api/v1/conversations/:id/messages` | 是 | **游标分页拉取消息（历史/补拉共用）** | Query: `before_seq`（向上翻历史）或 `after_seq`（断线向后补拉）, `limit=30`（最大 100）<br>Res: `{ items: [Message...], has_more: bool }` |
| `POST /api/v1/conversations/:id/messages` | 是 | HTTP 发送消息（备用通道，与 WS `message.send` 复用同一 UseCase） | Req: `{ client_msg_id, msg_type, content, reply_to_msg_id? }`<br>Res: `{ message }` |
| `POST /api/v1/conversations/:id/read` | 是 | 推进已读水位线（消除未读红点） | Req: `{ seq: 105 }` |
| `POST /api/v1/messages/:id/revoke` | 是 | 撤回消息（仅本人 2 分钟内或群主） | Res: `{ message }` |

---

### 2.3 `collaboration`（协作任务卡片 — Phase 3）

| 方法 & 路径 | 鉴权 | 说明 | 关键请求 / 响应字段 |
| :--- | :---: | :--- | :--- |
| `POST /api/v1/conversations/:id/tasks` | 是 | 在群聊中创建任务（**触发 `TaskCreated` 事件，自动往群里发交互卡片**） | Req: `{ title, description, assignee_id?, priority, due_at? }`<br>Res: `{ task, message }` |
| `GET /api/v1/conversations/:id/tasks` | 是 | 获取当前群聊右侧任务看板列表 | Query: `status=todo\|in_progress\|done`<br>Res: `{ items: [Task...] }` |
| `PATCH /api/v1/tasks/:id` | 是 | 更新任务状态/指派人（**带乐观锁 `version`，触发卡片实时同步**） | Req: `{ status?, assignee_id?, title?, version: 2 }`<br>Res: `{ task }` |

---

### 2.4 `files`（MinIO 预签名直传 — Phase 3）与 `ops`（生产级运维探针）

| 方法 & 路径 | 鉴权 | 说明 |
| :--- | :---: | :--- |
| `POST /api/v1/files/presign-upload` | 是 | 校验文件大小/类型，返回 `{ file_id, upload_url, expires_in }`，前端直传 MinIO |
| `POST /api/v1/files/:id/complete` | 是 | 确认上传成功，标记 `uploaded` |
| `GET /api/v1/files/:id/download` | 是 | 鉴权后 302 重定向到短期 MinIO 预签名下载链接 |
| `GET /healthz` | 否 | Liveness 存活探针（进程活着即返回 200） |
| `GET /readyz` | 否 | Readiness 就绪探针（校验 PostgreSQL + Redis Ping 均通才返回 200，供 Nginx / 编排摘流） |
| `GET /metrics` | 内网 | Prometheus 指标暴露（在线 WS 连接数、消息投递耗时、HTTP QPS） |

---

## 3. WebSocket 实时通信协议（`ws(s)://host:8800/ws?ticket=xxx`）

### 3.1 统一信封结构（Envelope）

无论上下行，所有 JSON 帧统一格式：
```json
{
  "type": "message.send",
  "req_id": "r_0195a210",
  "ts": 1765280000123,
  "payload": { }
}
```

### 3.2 上行事件（Client → Server）

| `type` | `payload` 示例 | 说明 |
| :--- | :--- | :--- |
| `ping` | `{}` | 应用层心跳（前端每 25 秒发一次，后端 60 秒无心跳则断开清理） |
| `message.send` | `{ "conversation_id": "...", "client_msg_id": "c_01", "msg_type": "text", "content": { "text": "你好" }, "reply_to_msg_id": null }` | 发送消息（要求服务端回 `message.ack`） |
| `read.ack` | `{ "conversation_id": "...", "seq": 105 }` | 上报已读水位线 |
| `typing.start` | `{ "conversation_id": "..." }` | 输入中提示（纯内存广播，不落库，前端节流每 3 秒最多发一次） |

### 3.3 下行事件（Server → Client）

| `type` | `payload` 示例 | 说明 |
| :--- | :--- | :--- |
| `pong` | `{}` | 心跳响应 |
| `message.ack` | `{ "client_msg_id": "c_01", "message": { "id": "...", "seq": 105, ... } }` | 回复发送者：消息已持久化落库，前端把“发送中”改为“已发送” |
| `message.push` | `{ "message": { "id": "...", "conversation_id": "...", "seq": 105, "sender": {...}, "msg_type": "text", "content": {...} } }` | 实时推送新消息给会话所有在线成员（含发送者其他设备） |
| `message.updated` | `{ "conversation_id": "...", "message_id": "...", "seq": 105, "revoked_at": null, "content": { ... } }` | 撤回消息或**任务卡片状态变更**时，前端原地更新该条消息 |
| `read.synced` | `{ "conversation_id": "...", "last_read_seq": 105 }` | 多端同步已读状态（手机看了消息，电脑端红点同步消失） |
| `typing.notify` | `{ "conversation_id": "...", "user_id": "...", "display_name": "张三" }` | 通知群/对方“某人正在输入...” |
| `error` | `{ "req_id": "r_0195a210", "code": "CONVERSATION_FORBIDDEN", "message": "..." }` | 针对某条上行指令的错误回包 |

---

## 4. 断线重连与“零丢消息”同步机制

```mermaid
stateDiagram-v2
    [*] --> Connecting: 申请 ws-ticket 并连接 /ws
    Connecting --> Connected: 握手成功
    Connected --> Reconnecting: 断开 / 心跳超时 (2次未回pong)
    Reconnecting --> Connecting: 指数退避 (1s -> 2s -> 4s -> 最大15s + 随机抖动)
    Connected --> Syncing: 重连成功后自动触发
    Syncing --> Connected: 1. 拉取 GET /conversations 获取各会话最新 last_seq<br/>2. 若当前打开会话 server.last_seq > local.last_seq<br/>   拉取 GET /messages?after_seq=local.last_seq 补齐缺口
```

> **为什么这套机制能做到“生产级不丢消息”？**
> WebSocket 只负责**低延迟实时通知**，而 PostgreSQL 里的单调 `seq` 才是**唯一真相来源（Single Source of Truth）**。即使停掉 `.2` 的 Go 实例、断网 10 分钟，重连后只需拿本地最大 `seq` 去问服务端补差量，消息 100% 完整且顺序严格一致。

---

## 5. 跨节点 Redis Pub/Sub 内部广播协议（`.2` ↔ `.8`）

当两个 Go 实例同时运行在 `172.31.50.2` 和 `172.31.50.8` 时，每个实例只持有连在自己身上的 WebSocket 客户端（本地 `Hub`）。

### 跨节点消息信封（Redis 频道：`im:cluster:dispatch`）
```json
{
  "origin_node": "app-node-1",
  "target_user_ids": ["uid_a", "uid_b", "uid_c"],
  "exclude_conn_id": "conn_sender_tab1",
  "envelope": {
    "type": "message.push",
    "ts": 1765280000123,
    "payload": { ... }
  }
}
```

### 路由过程（极简、高性能、无单点状态）
1. 任意 Go 实例启动时，订阅 Redis 频道 `im:cluster:dispatch`。
2. 当 `App #1 (.2)` 完成消息落库事务后，从 DB 拿到该会话的 `member_user_ids`，把上述 JSON Publish 到 `im:cluster:dispatch`。
3. `App #1 (.2)` 和 `App #2 (.8)` 几乎同时收到该 Redis 消息：
   - 各自检查本地 `Hub`：`target_user_ids` 里有哪些用户当前正连在**我这台机器**上？
   - 命中的连接立即写入该连接的 `send channel`（跳过 `exclude_conn_id`，因为发送者当前标签页已经收到了 `message.ack`，但发送者的**其他标签页/设备**仍会收到 `message.push` 实现多端同步！）。
4. **演进空间**：在 2～20 台网关节点规模下，单频道广播极其高效；未来如果扩张到上百台网关，只需把 `infrastructure/realtime` 改造成“Redis 记录 `user -> node_id` 映射 + 每节点独立频道 `im:node:{node_id}`”——**领域层与应用层代码零改动**！
