# AGENTS.md — demoLark 工程宪法（所有 Agent 必读）

> 仓库根目录：`L:\demoLark`
> 角色定位：你是本仓库的施工工程师。所有架构边界、协议契约与改动范围以本文件、`docs/` 设计文档及本次派发的冻结 Task Contract 为准。

---

## 1. 开发与三机集群环境

- **本机 (`172.31.50.1` / Windows 11)**：
  - Go：`go1.26.4`（`GOPROXY=https://goproxy.cn,direct`）
  - Node：`v25.9.0` / `pnpm 10.33.2`
- **后端标准验证命令（在 `backend/` 目录下）**：
  ```powershell
  go vet ./...
  go test -race -count=1 ./...
  go build ./cmd/server
  ```
- **前端标准验证命令（在 `frontend/` 目录下）**：
  ```powershell
  pnpm typecheck
  pnpm build
  ```
- **三机生产拓扑与端口隔离铁律**：
  - `172.31.50.2`：Nginx `:8800`、Go 实例 #1 `:8810`、Prometheus `:9090`、Grafana `:3100`
  - `172.31.50.8`：Go 实例 #2 `:8810`、PostgreSQL 16 `:5432`（`lark_dev` / `lark_prod`）、Redis 7 `:6379`、MinIO `:9000/:9001`
  - **绝对红线**：严禁触碰、停止或修改两台服务器上既有的 `deliverydash-v2-*` 容器、端口（`3000/8088/8089/8095/8096/13309/16382/18081/19876`）或其他项目文件。

---

## 2. Go 务实 DDD 架构红线（由 `arch_test.go` AST 自动守卫）

项目按**限界上下文（Bounded Context）**组织：`identity`、`messaging`、`collaboration`，共享内核位于 `internal/shared`，横切技术底座位于 `internal/platform`。

1. **`internal/shared`**：仅允许依赖 Go 标准库（及轻量 UUID 生成），**严禁依赖**任何业务上下文、Web 框架或数据库/Redis 驱动。
2. **`internal/<ctx>/domain`（领域层 — 绝对纯净）**：
   - **只能 import Go 标准库和 `demolark/internal/shared`**。
   - **绝对禁止 import**：`github.com/gin-gonic/gin`、`github.com/jackc/pgx`、`github.com/redis/go-redis`、`github.com/coder/websocket`、`database/sql`、`net/http`、以及任何 `infrastructure` / `interfaces` / `application` 包。
   - 聚合根必须保护业务不变量（例如 `Conversation` 校验单聊防重、成员权限、已读游标只进不退；`Task` 校验合法状态跃迁与乐观锁版本）。
   - 所有仓储（`*Repository`）与外部能力端口接口必须定义在 `domain` 包内，由 `infrastructure` 实现（依赖倒置）。
3. **`internal/<ctx>/application`（应用层 — 薄编排）**：
   - 编排事务边界（通过 `shared.TxManager`）、调用聚合根与仓储、发布领域事件。
   - **严禁直接 import `gin` / `net/http` / `pgx` / `go-redis`**，严禁写裸 SQL。
   - 禁止跨上下文直接写对方的表或依赖对方的 `infrastructure`；跨上下文只通过领域事件或只读 ACL 接口交互。
4. **`internal/<ctx>/infrastructure`（基础设施层）**：
   - 使用 `pgx/v5` + 显式参数化 SQL 实现仓储，严禁拼接 SQL 字符串，严禁引入 ORM Tag 污染 `domain` 结构体。
5. **`internal/<ctx>/interfaces`（接口适配层）**：
   - 只负责解析 HTTP/WS DTO、鉴权上下文提取、调用 `application` 用例并映射统一响应信封与错误码（`docs/03-api-and-ws-protocol.md`）。

---

## 3. 生产级 IM、并发与安全铁律

1. **ID 与时间**：所有实体主键使用 Go 生成的 **UUID v7**；所有数据库时间列统一 `TIMESTAMPTZ`（UTC），后端统一使用可注入的 `shared.Clock`（严禁在核心领域逻辑里硬编码 `time.Now()` 导致无法单测）。
2. **高并发 `seq` 事务固定锁序**（详见 `docs/02-database-schema.md` 第 3.1 节）：
   - `校验成员 -> 查 client_msg_id 幂等 -> UPDATE conversations SET last_seq = last_seq + 1 RETURNING last_seq -> INSERT messages -> 推进发送者 last_read_seq`。
3. **游标分页**：消息查询一律基于 `(conversation_id, seq)` 游标（`before_seq` / `after_seq`），**严禁使用 `OFFSET`**。
4. **认证与安全**：
   - 密码必须使用 `bcrypt`（或 `argon2id`）加盐哈希，`password_hash` 永不序列化返回前端或写入日志。
   - `refresh_tokens` 表仅存 `SHA-256(token)` 哈希，刷新时严格执行 Token 旋转（旧 Token 立即作废）。
   - WebSocket 握手必须使用短期一次性 `ws-ticket`（存 Redis 30 秒，用一次即删），禁止把长期 JWT 拼在 WS URL 中。
   - 所有对外错误响应仅返回安全错误码与 `request_id`，不得泄漏 SQL/堆栈细节。
5. **并发安全与优雅停机**：
   - 所有共享内存结构（如 WS Hub）必须经得起 `go test -race ./...` 检验；写 WebSocket 严格单协程 `writePump` + 有界缓冲防慢客户端拖垮进程。
   - 主服务必须支持 `SIGINT/SIGTERM` 优雅停机。

---

## 4. 施工纪律与交付红线

1. **严守契约边界**：只修改本次 Task Contract 的 `Writable Scope`，严禁触碰 `Forbidden Scope`。
2. **严禁改弱测试或架构守卫**：不得放宽 `arch_test.go`、不得删除/跳过已有测试来“凑绿灯”。
3. **禁止私自 Git 提交或推送**：严禁运行 `git commit` / `git push` / `git reset --hard`，版本提交统一由总控验收后执行。
4. **只汇报真实执行结果**：按 `scripts/codex-report.schema.json` 输出结构化 JSON 回执，所有 `testsRun` 必须是本轮真实执行并核实通过的命令；未全部跑通不得标为 `DONE`。
