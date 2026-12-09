# Task Contract: M1-a — Go DDD 后端底座 + `identity` 身份认证 + `messaging` 核心会话与消息闭环

> 状态：FROZEN（冻结契约，严格按范围施工，遵守 `AGENTS.md` 全部红线）
> taskId: `M1-a`

---

## 1. 目标与必读参考

- **目标**：在 `backend/` 中落地符合 Go 务实 DDD 四层架构的生产级后端核心闭环：
  1. 共享内核 `internal/shared`、配置 `internal/config`、基础设施底座 `internal/platform`（PostgreSQL `pgxpool` + 事务管理器、Redis 客户端、Gin 中间件与健康探针 `/healthz` `/readyz`）；
  2. `identity` 限界上下文：注册、登录、双 Token 刷新（严格旋转作废旧 Refresh Token）、登出、签发 30 秒一次性 `ws-ticket`、查询当前用户与搜索联系人；
  3. `messaging` 限界上下文：单聊幂等创建（`direct_key`）、群聊创建与拉人、我的会话列表（含未读数 `last_seq - last_read_seq` 与单聊 `peer_user`）、高并发固定锁序发消息（原子递增 `last_seq` + `client_msg_id` 幂等 + 推进发送者 `last_read_seq`）、游标分页查历史/差量补拉消息（严禁 `OFFSET`）、推进已读水位线、撤回消息；
  4. `cmd/server/main.go` 装配入口与 `SIGINT/SIGTERM` 优雅停机；
  5. 完整的领域单测、应用用例单测与 HTTP 契约测试，确保 `internal/arch_test.go` 零违例、`go test -race -count=1 ./...` 全绿。
- **必读文件**：
  - `AGENTS.md`
  - `docs/01-architecture-and-ddd.md`
  - `docs/02-database-schema.md`
  - `docs/03-api-and-ws-protocol.md`
  - `backend/migrations/000001_init.up.sql`（严格对齐表名、列名、约束与索引）
  - `backend/internal/arch_test.go`（DDD 架构自动守卫）

---

## 2. 改动边界

- **Writable Scope（允许新增/修改）**：
  - `backend/cmd/server/**`
  - `backend/internal/config/**`
  - `backend/internal/shared/**`
  - `backend/internal/platform/**`
  - `backend/internal/identity/**`
  - `backend/internal/messaging/**`
  - `backend/go.mod` / `backend/go.sum`（仅允许 `go mod tidy` 整理已有依赖，禁止新增需要联网下载的新外部依赖）
- **Forbidden Scope（严禁触碰）**：
  - `AGENTS.md`
  - `docs/01-architecture-and-ddd.md`、`docs/02-database-schema.md`、`docs/03-api-and-ws-protocol.md`
  - `backend/internal/arch_test.go`（绝对禁止修改或放宽任何架构守卫规则）
  - `backend/migrations/000001_init.up.sql`
  - `deploy/**`、`scripts/**`
  - 严禁执行 `git commit` / `git push` / `git reset`

---

## 3. 详细技术与行为契约

### 3.1 `internal/shared`（共享内核，仅标准库 + `github.com/google/uuid`）
- `Clock` 接口：`Now() time.Time`（生产实现 `SystemUTCClock{}` 返回 `time.Now().UTC()`，测试可注入 `FixedClock`）。
- `IDGenerator` 接口：`NewID() (string, error)`（生产实现使用 `uuid.NewV7()` 返回标准 UUID 字符串）。
- `ErrorCode` 与 `AppError`：严格映射 `docs/03-api-and-ws-protocol.md` 第 1.2 节：
  - `INVALID_ARGUMENT` (400)、`UNAUTHORIZED` (401)、`TOKEN_EXPIRED` (401)、`CONVERSATION_FORBIDDEN` (403)、`NOT_FOUND` (404)、`CONFLICT` (409)、`VERSION_CONFLICT` (409)、`RATE_LIMITED` (429)、`INTERNAL_ERROR` (500)。
- `TxManager` 接口：`WithinTx(ctx context.Context, fn func(ctx context.Context) error) error`。
- `DomainEvent` 接口与 `EventBus` 接口（`Publish(ctx, events...)`、`Subscribe(eventName, handler)`）及线程安全的内存 `InMemoryEventBus`（供 M1-a 单元测试与后续 M1-b 挂载 WS/Redis 推送监听器）。

### 3.2 `internal/config` 与 `internal/platform`
- 环境变量配置默认值（兼顾本机开发直连 `172.31.50.8` 与容器部署）：
  - `APP_ADDR`（默认 `:8810`）、`NODE_ID`（默认 `app-local-1`）
  - `DATABASE_URL`（默认 `postgres://demolark:demolark_dev_2026@172.31.50.8:5432/lark_dev?sslmode=disable&TimeZone=UTC`）
  - `REDIS_ADDR`（默认 `172.31.50.8:6379`）、`REDIS_PASSWORD`（默认 `demolark_redis_2026`）、`REDIS_DB`（默认 `0`）
  - `JWT_SECRET`（默认开发环境安全长度默认值，至少 32 字节；生产环境必填）
  - `ACCESS_TOKEN_TTL`（默认 `15m`）、`REFRESH_TOKEN_TTL`（默认 `168h` / 7d）、`WS_TICKET_TTL`（默认 `30s`）
- Gin 统一中间件：
  - `RequestIDMiddleware`：透传或生成 UUID v7 `X-Request-ID`，写入 Response Header、Gin Context 与 `slog` 日志；
  - `AccessLogMiddleware`：用 `log/slog` 输出结构化请求日志（method、path、status、latency_ms、request_id）；
  - `RecoveryMiddleware`：捕获 panic，返回 `500 INTERNAL_ERROR` 与 `request_id`，绝不泄漏堆栈给客户端；
  - 统一响应信封：`{ "code": "OK", "data": ..., "request_id": "..." }` 与 `{ "code": "...", "message": "...", "request_id": "..." }`；
  - 探针端点：`GET /healthz`（进程存活即 200）与 `GET /readyz`（检查 PG Ping + Redis Ping，均通过才返回 200，否则 503）。

### 3.3 `internal/identity`（身份认证上下文）
- **API 端点**（严格对齐 `docs/03-api-and-ws-protocol.md` 2.1 节）：
  - `POST /api/v1/auth/register`：校验 `username`（3~64 字母数字下划线/短横线）、`email`、`display_name`、`password`（>=8 位）；邮箱/用户名不区分大小写唯一（冲突返回 `409 CONFLICT`）；bcrypt 哈希密码；返回 `{ user, access_token, refresh_token }`（**绝不返回 `password_hash`**）。
  - `POST /api/v1/auth/login`：`account` 支持匹配 `LOWER(username)` 或 `LOWER(email)`；校验密码与 `status == 'active'`（停用用户返回 `403` 或 `401` 拒绝登录）；签发双 Token 并将 `SHA-256(refresh_token)` 存入 `refresh_tokens`。
  - `POST /api/v1/auth/refresh`：校验 `refresh_token` 哈希存在、未过期、未撤销且用户仍为 `active`；**在事务内撤销旧 Refresh Token 并写入新 Refresh Token（Token 旋转）**，若旧 Token 已被撤销/重放立即返回 `401 UNAUTHORIZED`。
  - `POST /api/v1/auth/logout`（需鉴权）：校验归属当前用户后撤销该 `refresh_token`。
  - `POST /api/v1/auth/ws-ticket`（需鉴权）：生成高熵随机 Ticket 存入 Redis（Key `im:ws-ticket:<ticket>`，Value 为 `user_id`，TTL 30 秒），返回 `{ ticket, expires_in: 30 }`；并提供 `ConsumeTicket(ctx, ticket)`（使用 Redis `GetDel` 原子读取并删除，实现严格一次性消费，供 M1-b WS 握手直接调用）。
  - `GET /api/v1/users/me`（需鉴权）：返回当前用户信息。
  - `GET /api/v1/users?q=`（需鉴权）：按 `username` / `display_name` / `email` 模糊搜索活跃用户（最多 30 条，使用参数化 `ILIKE` 并转义 `%`/`_`），返回 `{ items: [...] }`。

### 3.4 `internal/messaging`（IM 核心底座上下文）
- **领域不变量**（必须在 `messaging/domain` 中封装并有单测覆盖）：
  - `BuildDirectKey(userA, userB string) (string, error)`：禁止自己和自己建单聊（或返回 `INVALID_ARGUMENT`）；严格字典序 `min:max` 保证对称性。
  - `Conversation` 聚合根方法：校验成员资格、群聊/单聊规则、单聊禁止拉人、已读游标必须满足 `newSeq > currentReadSeq && newSeq <= lastSeq`（已读游标允许幂等忽略 `<= currentReadSeq`，禁止超过 `lastSeq`）。
  - `Message` 撤回规则：`CanRevoke(actorID, actorRole, now, revokeWindow)` — 群主/管理员可随时撤回，发送者本人在 `2 分钟` 内可撤回，已撤回消息幂等或返回合理状态，其他人返回 `403 CONVERSATION_FORBIDDEN`。
  - 合法 `msg_type` 枚举：`text`、`image`、`file`、`task_card`、`system`；发送接口校验 `content` 为合法 JSON 对象（`text` 类型须含非空 `text` 字段）。
- **API 端点**（严格对齐 `docs/03-api-and-ws-protocol.md` 2.2 节，均需鉴权）：
  - `GET /api/v1/conversations`：返回我的所有会话列表（`ORDER BY m.pinned DESC, c.last_message_at DESC`），每条包含 `id, type, name, avatar_url, last_seq, last_read_seq, unread_count (= GREATEST(0, last_seq - last_read_seq)), last_msg_preview, last_message_at`，且 `type == "dm"` 时附带对方资料 `peer_user`。
  - `POST /api/v1/conversations/dm`：传入 `{ target_user_id }`，校验目标用户存在（通过 `UserProfileReader` ACL），幂等创建或返回已有单聊（处理 `uk_conversations_direct_key` 并发冲突自动回查返回）。
  - `POST /api/v1/conversations/group`：传入 `{ name, member_ids }`，校验群名非空，自动将创建者设为 `owner` 并去重加入所有合法成员，可写入一条 `system` 欢迎消息或初始 `last_seq = 0`。
  - `GET /api/v1/conversations/:id/members`：仅会话成员可查，返回成员列表（含 `user_id, display_name, avatar_url, role, online`，`online` 本切片可默认为 `false` 留待 M1-b 接 Presence）。
  - `POST /api/v1/conversations/:id/members`：仅群聊且当前操作人为成员（或 `owner/admin`）可邀请新成员进群（`ON CONFLICT DO NOTHING` 幂等），单聊返回 `400 INVALID_ARGUMENT` 或 `403 CONVERSATION_FORBIDDEN`。
  - `GET /api/v1/conversations/:id/messages`：仅会话成员可查；支持 `before_seq`（倒序拉取历史，返回按 `seq ASC` 排列方便渲染，附带 `has_more`）或 `after_seq`（正序断线补拉，附带 `has_more`），不传则拉取最新 `limit` 条（默认 30，最大 100），**严禁使用 `OFFSET`**；每条消息附带 `sender` 只读快照（`id, display_name, avatar_url`）。
  - `POST /api/v1/conversations/:id/messages`：调用统一的 `SendMessage` 用例（严格按 `docs/02-database-schema.md` 3.1 节固定锁序事务执行：`校验成员 -> 查 client_msg_id 幂等 -> UPDATE conversations SET last_seq = last_seq + 1 ... RETURNING last_seq -> INSERT messages -> UPDATE conversation_members SET last_read_seq = GREATEST(last_read_seq, new_seq)`），事务提交后通过 `EventBus` 发布 `MessageSent` 事件。
  - `POST /api/v1/conversations/:id/read`：传入 `{ seq }`，仅成员可调，单调推进 `last_read_seq`（不超过 `conversations.last_seq`），发布 `ReadCursorAdvanced` 事件。
  - `POST /api/v1/messages/:id/revoke`：校验撤回权限与 2 分钟时窗，软标记 `revoked_at = NOW()` 并将对外展示的 `content` 替换为安全撤回载荷，发布 `MessageUpdated` 事件。

---

## 4. 必须实现的测试与验证命令

1. **DDD 架构守卫**：`backend/internal/arch_test.go`（必须 100% 通过，零修改）。
2. **`identity` 单元与用例测试**：
   - 密码 bcrypt 哈希与校验；
   - 注册/登录/重复邮箱用户名 `409`/停用账号拒绝；
   - Refresh Token 旋转：刷新后旧 Token 再次使用必须被拒绝（防重放）；
   - 一次性 `ws-ticket` 签发与消费（Fake/内存 Store 单测验证二次消费失败）。
3. **`messaging` 领域与用例测试**：
   - `BuildDirectKey` 对称性及禁止自聊；
   - `SendMessage` 成员鉴权、同 `client_msg_id` 幂等返回原 `seq` 且不重复递增 `last_seq`、发送者 `last_read_seq` 同步推进；
   - `MarkRead` 未读数归零、游标不可倒退、不可超过 `last_seq`；
   - `RevokeMessage` 2 分钟内发送者可撤回、超过 2 分钟普通成员被拒、群主超时仍可撤回、非成员被拒。
4. **HTTP 接口契约测试（`httptest`）**：
   - 验证统一响应信封与 `X-Request-ID` 回传；
   - 验证 `password_hash` 永不序列化在注册/登录/用户信息响应中；
   - 验证未带 Token 返回 `401 UNAUTHORIZED`、跨会话越权返回 `403 CONVERSATION_FORBIDDEN`。
5. **必跑门禁命令（全部在 `L:\demoLark\backend` 下真实执行）**：
   ```powershell
   go vet ./...
   go test -race -count=1 ./...
   go build ./cmd/server
   ```

---

## 5. 完成定义（DoD）
- 所有改动严格落在 `Writable Scope` 内，零触碰 `Forbidden Scope`；
- `go vet ./...`、`go test -race -count=1 ./...`、`go build ./cmd/server` 全部真实执行并全绿通过；
- 编译产生的 `server.exe` 如留在 `backend/` 下请删除，保持工作区整洁；
- 按 `scripts/codex-report.schema.json` 输出真实、准确的结构化 JSON 回执。
