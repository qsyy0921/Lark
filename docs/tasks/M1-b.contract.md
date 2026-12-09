# Task Contract: M1-b — WebSocket 实时网关 Hub + Redis Pub/Sub 跨节点广播 + 在线状态 Presence

> 状态：FROZEN（冻结契约，严格按范围施工，遵守 `AGENTS.md` 全部红线）
> taskId: `M1-b`

---

## 1. 目标与必读参考

- **目标**：在 M1-a 基础上落地生产级实时通信引擎，打通跨节点实时 IM 闭环：
  1. WebSocket 入口 `GET /ws?ticket=<ticket>`（基于 `github.com/coder/websocket`），严格复用 `identity.Service.ConsumeTicket` 一次性票据鉴权，禁止长效 JWT 拼在 URL 中；
  2. 并发安全 `Hub`：支持同一用户多端/多标签页同时在线、单协程 `writePump` + 有界缓冲防慢客户端拖垮进程、60 秒心跳读超时、`SIGINT/SIGTERM` 优雅关闭全部 WS 连接；
  3. Redis Pub/Sub 跨节点分发（频道 `im:cluster:dispatch`，对齐 `docs/03-api-and-ws-protocol.md` 第 5 节）：任意节点落库 `MessageSent` / `MessageUpdated` / `ReadCursorAdvanced` / `TypingStarted` 后，实时精准投递到全集群所有持有目标用户连接的节点，并支持 `exclude_conn_id` 实现多端同步不回声；
  4. 基于 Redis 的分布式在线状态 Presence（带 TTL 续期，节点崩溃自动过期），接入 `GET /api/v1/conversations/:id/members` 返回真实 `online` 状态；
  5. 通过完整单元测试、WS 协议测试、`-race` 竞态检测，以及**双节点（`node-a` ↔ `node-b`）直连真实 `172.31.50.8` PG16 + Redis7 跨节点实时聊天集成测试**。
- **必读文件**：
  - `AGENTS.md`
  - `docs/01-architecture-and-ddd.md`
  - `docs/03-api-and-ws-protocol.md`（重点第 3、4、5 节）
  - `backend/internal/arch_test.go`
  - `backend/cmd/server/main.go` & `backend/cmd/server/integration_test.go`

---

## 2. 改动边界

- **Writable Scope（允许新增/修改）**：
  - `backend/cmd/server/**`
  - `backend/internal/config/**`
  - `backend/internal/shared/**`（仅允许向后兼容地新增少量通用工具，不得破坏已有接口与测试）
  - `backend/internal/platform/**`
  - `backend/internal/messaging/**`
  - `backend/go.mod` / `backend/go.sum`（仅允许 `go mod tidy` 整理已有依赖，禁止新增需要联网下载的新外部依赖；`github.com/coder/websocket` 已在 `go.mod` 缓存中）
- **Forbidden Scope（严禁触碰）**：
  - `AGENTS.md`
  - `docs/01-architecture-and-ddd.md`、`docs/02-database-schema.md`、`docs/03-api-and-ws-protocol.md`、`docs/tasks/M1-a.contract.md`
  - `backend/internal/arch_test.go`（绝对禁止放宽或修改任何规则）
  - `backend/migrations/**`、`deploy/**`、`scripts/**`
  - `backend/internal/identity/**`（M1-a 已提供 `ConsumeTicket` 与 `GetProfile`，直接复用即可，无需修改 `identity`）
  - 严禁执行 `git commit` / `git push` / `git reset`

---

## 3. 详细技术与行为契约

### 3.1 配置扩展（`internal/config`）
向后兼容地新增可选配置（均提供安全默认值，不破坏 M1-a 已有配置测试）：
- `REDIS_DISPATCH_CHANNEL`（默认 `im:cluster:dispatch`）
- `WS_HEARTBEAT_TIMEOUT`（默认 `60s`）
- `WS_WRITE_TIMEOUT`（默认 `10s`）
- `WS_SEND_BUFFER`（默认 `64`）
- `PRESENCE_TTL`（默认 `75s`）
- `WS_ALLOWED_ORIGINS`（逗号分隔，默认空表示开发期允许同源及常见本地/内网 Origin；生产可通过环境变量显式配置）

### 3.2 `internal/messaging/domain` 与 `application` 扩展（严守零外部依赖）
1. **领域事件携带路由所需信息**：
   - `MessageSent`：携带 `Message MessageView`、`MemberIDs []string`、`ExcludeConnID string`；
   - `MessageUpdated`：携带 `Message MessageView`、`MemberIDs []string`；
   - `ReadCursorAdvanced`：携带 `ConversationID, UserID string`、`LastReadSeq int64`、`ExcludeConnID string`；
   - `TypingStarted`（新增领域事件，`EventName() == "TypingStarted"`）：携带 `ConversationID, UserID, DisplayName string`、`MemberIDs []string`、`ExcludeConnID string`。
   - **要求**：原有 M1-a 的 `SendMessage` / `MarkRead` 方法签名保持兼容，或通过 `context`（例如 `domain.WithSourceConnID(ctx, connID)`）传递来源 `connID`，避免破坏既有调用与测试！
2. **新增 `Typing(ctx, actor, conversationID)` 用例**：
   - 校验成员资格（非成员返回 `CONVERSATION_FORBIDDEN`），不写数据库，查出成员 ID 与发送者 `DisplayName` 后发布 `TypingStarted` 事件。
3. **在线状态只读端口 `PresenceReader`**：
   - 定义在 `messaging/domain`：`OnlineUsers(ctx context.Context, userIDs []string) (map[string]bool, error)`；
   - `MemberView` 新增 `Online bool` 字段，`messaging.Service` 可选注入 `Presence domain.PresenceReader`（为 nil 时默认 `false`），`ListMembers` 和 HTTP `GET /api/v1/conversations/:id/members` 填充真实在线状态。

### 3.3 `internal/messaging/infrastructure/realtime`（Hub + Redis Pub/Sub + Presence）
1. **并发安全 `Hub`**：
   - 结构：`clients map[userID]map[connID]*Client`，全操作受 `sync.RWMutex` 保护，必须 100% 通过 `go test -race`；
   - 每个 `Client` 持有：唯一 `ConnID`（UUID v7）、`UserID`、有界 `send chan []byte`（容量来自配置，默认 64）、独立 `cancel` 函数；
   - **单协程写保证**：所有向 `websocket.Conn` 写入的帧（文本消息与 Close 帧）统一由该客户端专属的 `writePump` 执行，绝不允许其他协程并发写连接；
   - **慢客户端保护**：`Deliver` 向 `client.send` 非阻塞投递（`select { case c.send <- data: default: ... }`），缓冲区满时主动触发该慢连接关闭与摘除，绝不阻塞 `Hub` 或 Redis 订阅循环；
   - **优雅停机 `Shutdown(ctx)`**：关闭所有在线客户端连接（尽量发送 `websocket.StatusGoingAway`），等待 `writePump` 退出或 `ctx` 超时。
2. **分布式广播器（`ClusterDispatcher` 接口）**：
   - 实现 1：`RedisDispatcher`（生产实现）
     - 跨节点消息 JSON 严格遵守 `docs/03-api-and-ws-protocol.md` 第 5 节：
       ```json
       {
         "origin_node": "app-node-1",
         "target_user_ids": ["uid_a", "uid_b"],
         "exclude_conn_id": "conn_sender_tab1",
         "envelope": { "type": "message.push", "ts": 1765280000123, "payload": { ... } }
       }
       ```
     - `Start(ctx)` 订阅 `REDIS_DISPATCH_CHANNEL`（收到异常自动短暂退避重连，收到 `ctx.Done()` 优雅退出）；
     - 收到每条 Redis 消息后解析 `target_user_ids` 与 `exclude_conn_id`，将序列化后的 `envelope` JSON 交由本机 `Hub.Deliver(...)` 投递；
     - 提供 `BindEvents(bus shared.EventBus)` 订阅 `MessageSent`、`MessageUpdated`、`ReadCursorAdvanced`、`TypingStarted`：
       - `MessageSent` → `envelope.type = "message.push"`，`payload = { "message": <与 HTTP 一致的 message DTO> }`，目标为 `MemberIDs`，排除 `ExcludeConnID`；
       - `MessageUpdated` → `envelope.type = "message.updated"`，`payload = { "conversation_id", "message_id", "seq", "revoked_at", "content" }`，目标为 `MemberIDs`；
       - `ReadCursorAdvanced` → `envelope.type = "read.synced"`，`payload = { "conversation_id", "last_read_seq" }`，目标为 `[event.UserID]`，排除 `ExcludeConnID`（实现多端同步消红点！）；
       - `TypingStarted` → `envelope.type = "typing.notify"`，`payload = { "conversation_id", "user_id", "display_name" }`，目标为 `MemberIDs`（排除发送者自身或 `ExcludeConnID`）。
   - 实现 2：`LocalDispatcher`（内存实现，供无 Redis 的纯单元/HTTP+WS 契约测试使用，直接投递到本地 `Hub`）。
3. **分布式在线状态 `RedisPresence`**：
   - 键设计：每条连接一个轻量 Key `im:presence:conn:<user_id>:<conn_id>`（或 User Set + Per-Conn TTL Key / Hash 存过期毫秒戳），**核心要求**：
     - 同一用户开 2 个标签页，关掉 1 个时仍保持 `online = true`，2 个都关掉（或超时过期）才变为 `online = false`；
     - 节点直接 `kill -9` 崩溃后，凭借 `PRESENCE_TTL`（75 秒）自动过期，不留永久僵尸在线状态；
     - `OnlineUsers(ctx, userIDs)` 使用 Redis Pipeline 批量检查，避免 N 次串行往返。

### 3.4 WebSocket 协议适配层（`internal/messaging/interfaces/ws.go`）
- 路由：`GET /ws`（挂在根路由，不走 Bearer JWT 中间件，专门走一次性 `ticket` 鉴权）
- 握手鉴权：
  1. 读取 `c.Query("ticket")`，为空或 `ConsumeTicket` 失败直接返回 `401 UNAUTHORIZED` 统一 JSON 错误信封（**升级前拒绝**）；
  2. `websocket.Accept` 升级连接，设置合理单帧大小上限（如 `64 KiB`）；
  3. 注册进 `Hub` 与 `Presence`，启动 `writePump` 与 `readPump`；连接退出时 `defer` 从 `Hub` 与 `Presence` 清理。
- 信封协议（严格对齐 `docs/03-api-and-ws-protocol.md` 第 3 节）：
  - 上行：`{ "type", "req_id", "ts", "payload" }`
  - 下行：`{ "type", "req_id" (omitempty), "ts" (UTC unix ms), "payload" }`
  - 支持上行 `type`：
    - `ping` → 续期 Presence 并回 `{ "type": "pong", "req_id": req.ReqID, "ts": ..., "payload": {} }`
    - `message.send` → 解析 `{ conversation_id, client_msg_id, msg_type, content, reply_to_msg_id? }`，注入当前 `connID` 后调 `messaging.Service.SendMessage`，成功回 `message.ack`（`payload: { "client_msg_id", "message": ... }`，带 `req_id`），失败回 `error`（`payload: { "req_id", "code", "message" }`）
    - `read.ack` → 解析 `{ conversation_id, seq }`，注入当前 `connID` 后调 `messaging.Service.MarkRead`，失败回 `error`
    - `typing.start` → 解析 `{ conversation_id }`，注入当前 `connID` 后调 `messaging.Service.Typing`，失败回 `error`
    - 未知 `type` 或非法 JSON → 回 `error`（`code: INVALID_ARGUMENT`），**不因为单条坏消息崩溃连接**。
- `cmd/server/main.go`：
  - 将 `Hub`、`RedisDispatcher`（含独立 `Start(ctx)` 后台监听）、`RedisPresence` 装配到 `main.go`；
  - 优雅停机流程：收到 `SIGINT/SIGTERM` 后，先取消订阅与调用 `hub.Shutdown(...)` 通知客户端断开，再 `server.Shutdown(...)`。

---

## 4. 必须实现的测试与验证命令

1. **DDD 架构守卫**：`backend/internal/arch_test.go`（零违例）。
2. **`Hub` 并发安全测试**：
   - 多协程并发 Register / Unregister / Deliver / 慢客户端缓冲满自动断开 / `Shutdown`，在 `-race` 下零竞态、无 goroutine 泄漏。
3. **WebSocket 协议端到端测试（`httptest.Server` + `coder/websocket.Dial`）**：
   - 无票据、错误票据、二次复用已消费票据均被 401 拒绝；
   - `ping` ↔ `pong`；
   - `message.send` → 发送者当前连接收 `message.ack`（不重复收 `message.push`），发送者第二连接与接收者均收到 `message.push`；
   - `POST /api/v1/messages/:id/revoke` → 在线双方实时收到 `message.updated`；
   - `read.ack` → 发送者第二连接实时收到 `read.synced`；
   - `typing.start` → 对方收到 `typing.notify`；
   - 非成员发 `message.send` → 收到 `error`（`CONVERSATION_FORBIDDEN`）且连接保持存活。
4. **双节点跨实例真实 PG16 + Redis7 集成测试（`DEMOLARK_DEV_STORAGE_TEST=1`）**：
   - 构造两个独立 `Hub` + `RedisDispatcher` + `httptest.Server`（`node-a` 和 `node-b`），共享 `172.31.50.8` 真实 PostgreSQL（临时隔离 Schema）与 Redis（独立随机测试频道防串扰）；
   - Alice 通过 `ws-ticket` 连到 `node-a`，Bob 通过 `ws-ticket` 连到 `node-b`；
   - Alice 在 `node-a` 发 WS 消息 → **验证 Bob 在 `node-b` 实时收到 `message.push`**，验证双方 `GET /conversations/:id/members` 均返回 `online: true`；Bob 断连后 `online` 变为 `false`！
5. **必跑门禁命令（全部在 `L:\demoLark\backend` 下真实执行，启用 MinGW gcc + CGO + `DEMOLARK_DEV_STORAGE_TEST=1`）**：
   ```powershell
   $env:PATH = "F:\siyuan\toolchains\w64devkit\bin;" + $env:PATH
   $env:CGO_ENABLED = "1"
   $env:DEMOLARK_DEV_STORAGE_TEST = "1"
   go vet ./...
   go test -race -count=1 ./...
   go build ./cmd/server
   ```

---

## 5. 完成定义（DoD）
- 所有改动严格落在 `Writable Scope` 内，零触碰 `Forbidden Scope`；
- 上述 3 条门禁命令（含真实双节点 PG+Redis 集成测试与 `-race` 检测）全部实跑通过；
- 清理临时编译产物 `server.exe`；
- 按 `scripts/codex-report.schema.json` 输出真实、准确的结构化 JSON 回执。
