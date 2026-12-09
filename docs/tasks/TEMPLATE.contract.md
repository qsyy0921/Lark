# Task Contract: <TASK_ID> — <切片标题>

> 状态：FROZEN（冻结契约，施工方不得擅自扩大范围或削弱验收门槛）
> taskId: `<TASK_ID>`

## 1. 目标与必读参考
- **目标**：一句话描述本切片要打通的业务闭环与技术目标。
- **必读文件**：
  - `AGENTS.md`
  - `docs/01-architecture-and-ddd.md`
  - `docs/02-database-schema.md`
  - `docs/03-api-and-ws-protocol.md`

## 2. 改动边界
- **Writable Scope（允许新增/修改）**：
  - `<path/module>`
- **Forbidden Scope（严禁触碰）**：
  - `AGENTS.md`
  - `scripts/dispatch-codex.ps1`
  - `backend/internal/arch_test.go`（一旦建立不得放宽规则）
  - 任何 `git commit` / `git push` 命令

## 3. 领域、接口与行为契约
- 领域模型与不变量：...
- API / WebSocket 契约：...
- 并发、幂等与安全要求：...

## 4. 必须实现的测试与验证命令
- 单元测试：...
- 集成/契约测试：...
- 必跑门禁命令：
  ```powershell
  Set-Location "L:\demoLark\backend"
  go vet ./...
  go test -race -count=1 ./...
  go build ./cmd/server
  ```

## 5. 完成定义（DoD）
- 所有要求测试全部实跑通过且无新增跳过；
- 按 `scripts/codex-report.schema.json` 输出真实、准确的结构化 JSON 回执。
