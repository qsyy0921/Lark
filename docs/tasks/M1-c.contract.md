# Task Contract: M1-c — React 飞书三栏生产级 IM 前端（Vite + TypeScript + Zustand + TanStack Query + Tailwind）

> 状态：FROZEN（冻结契约，严格按范围施工，遵守 `AGENTS.md` 全部红线）
> taskId: `M1-c`

---

## 1. 目标与必读参考

- **目标**：在 `frontend/` 中实现可直接部署到 `172.31.50.2:8800` Nginx 并直连真实 Go 双活集群的**飞书风格三栏生产级 IM 前端**：
  1. 完整认证体验：注册、登录、Token 持久化与静默刷新（收到 `401 TOKEN_EXPIRED` / `401 UNAUTHORIZED` 自动调 `POST /api/v1/auth/refresh` 旋转刷新并重放原请求；刷新失败优雅退回登录页）、登出；
  2. 飞书三栏高质感工作台 UI（飞书蓝 `#3370FF` + 清爽白灰层次 + 精细线条与圆角卡片）：
     - **最左侧应用窄栏**：当前用户头像/姓名/连接状态灯（绿=已连、黄=重连中、灰=断开）、消息视图入口、后续协作任务入口占位、退出登录按钮；
     - **中间会话列表栏**：搜索框、快捷「发起单聊」&「创建群聊」弹窗（调 `GET /api/v1/users?q=` 实时搜人）、会话列表（按置顶 + 最新时间排序、展示对方头像/群头像、最新消息预览、时间戳、醒目**未读数小红点**）；
     - **右侧聊天主窗口**：顶部会话标题 + 群成员抽屉（展示成员列表、角色与实时**在线绿点** + 邀请新成员进群）、中间消息流（支持**向上加载更多历史消息 `before_seq`**、虚拟化或高性能滚动定位、新消息提示、气泡展示、引用回复、2 分钟内右键/悬停「撤回」按钮、对方「正在输入...」提示）、底部消息输入区（Enter 发送 / Shift+Enter 换行、发送状态机 `sending` / `sent` / `failed` 可点重试）；
  3. 生产级自研 **`WSClient`（原生 WebSocket）**：
     - 先调 `POST /api/v1/auth/ws-ticket` 拿一次性票据再连 `/ws?ticket=...`；
     - 每 25 秒发 `ping`、监听 `pong`、超时自动断开；
     - **指数退避重连**（1s → 2s → 4s → 8s → 最大 15s + 随机抖动）；
     - **断线重连零丢消息差量同步**：重连成功后自动刷新会话列表，并对当前打开会话按本地最大 `seq` 调 `GET /api/v1/conversations/:id/messages?after_seq=<last_seq>` 补齐缺口；
     - 完整处理下行事件：`message.ack`（替换乐观临时消息为正式 `id`/`seq`）、`message.push`（多端同步与接收新消息、更新会话预览与未读数）、`message.updated`（原地刷新撤回消息）、`read.synced`（多端同步清红点）、`typing.notify`（3 秒自动消失）、`error`；
  4. 关键核心模块单元测试（`vitest`）：覆盖 HTTP 自动刷新 Token 拦截器、`WSClient` 退避重连/心跳/事件派发、聊天 Store 乐观更新 + `message.ack` 去重替换 + 未读数计算 + 撤回原地更新。
- **必读文件**：
  - `AGENTS.md`
  - `docs/03-api-and-ws-protocol.md`（**严格对齐所有 HTTP 路径、请求/响应字段、信封结构与错误码**）
  - `backend/internal/identity/interfaces/http.go`（核对真实 JSON 字段名）
  - `backend/internal/messaging/interfaces/http.go` & `ws.go` & `wire/message.go`（核对真实 JSON 字段名）

---

## 2. 改动边界

- **Writable Scope（允许新增/修改）**：
  - `frontend/**`（除已锁定安装好的 `node_modules/`；禁止随意新增需要联网安装的新依赖包，现有 `package.json` 依赖已全部安装就绪）
- **Forbidden Scope（严禁触碰）**：
  - `AGENTS.md`、`docs/**`、`backend/**`、`deploy/**`、`scripts/**`
  - 严禁执行 `git commit` / `git push` / `git reset`

---

## 3. 技术与工程规范

### 3.1 构建与代理配置
- `frontend/vite.config.ts`：
  - 使用 `@vitejs/plugin-react` 与 `@tailwindcss/vite`；
  - 开发代理 `server.proxy`：将 `/api`、`/healthz`、`/readyz` 代理到 `process.env.VITE_API_TARGET || 'http://172.31.50.2:8800'`，将 `/ws` 开启 `ws: true` 代理到同一目标（生产部署时前端与 `/api`、`/ws` 同源走 Nginx `:8800`，无需硬编码主机 IP！）。
- `frontend/tsconfig.json`：开启 `strict: true`、`noUnusedLocals`、`noUnusedParameters`，确保 `pnpm typecheck` 零报错。
- 生产构建产物输出到 `frontend/dist/`，使用相对同源路径 `/api/v1/...` 和 `ws(s)://${location.host}/ws?ticket=...`。

### 3.2 目录结构（清晰模块化）
```text
frontend/
├── index.html
├── vite.config.ts
├── tsconfig.json
└── src/
    ├── main.tsx
    ├── App.tsx
    ├── index.css                   # Tailwind v4 (@import "tailwindcss";) + 飞书配色变量
    ├── types/                      # 强类型契约：User, Conversation, Message, WSEnvelope
    ├── api/                        # client.ts (带单飞 Refresh 锁防并发重复刷新), auth.ts, messaging.ts
    ├── ws/                         # client.ts (原生 WSClient: ws-ticket, 25s ping, 指数退避重连, 事件订阅)
    ├── stores/                     # authStore.ts, chatStore.ts (Zustand: 会话、消息池、乐观队列、未读、typing、WS 状态)
    └── features/
        ├── auth/                   # AuthPage.tsx (清爽飞书风格登录/注册切换卡片)
        └── chat/                   # WorkspacePage.tsx, NavRail.tsx, ConversationList.tsx,
                                    # ChatWindow.tsx, MessageBubble.tsx, Composer.tsx,
                                    # NewChatModal.tsx, MembersDrawer.tsx
```

### 3.3 关键生产级前端细节（必须落实）
1. **单飞 Refresh Token 锁（Single-Flight Refresh）**：页面同时发出 3 个并发 API 请求碰到 `401` 时，只触发 **1 次** `POST /api/v1/auth/refresh`（因为后端严格执行 Refresh Token 旋转，并发发 2 次 refresh 第二次必失败！），其余请求等待该 Promise 完成后用新 `access_token` 自动重试。
2. **乐观更新与严格去重**：
   - 发消息先用 `crypto.randomUUID()` 生成 `client_msg_id`，立刻在界面渲染 `localStatus: 'sending'` 气泡；
   - 优先走 WS `message.send`（若 WS 暂未连接，可回退 HTTP `POST /api/v1/conversations/:id/messages` 或标记失败支持一键重试）；
   - 收到 `message.ack` 或 `message.push` 时，按 `client_msg_id` 或 `id` 严格去重合并，并按 `seq` 升序排列，绝不出现重复气泡。
3. **自动标记已读**：进入会话或当前打开会话收到新消息且处于底部时，防抖上报 `read.ack`（优先 WS，回退 HTTP `POST /api/v1/conversations/:id/read`），本地红点即时清零。
4. **安全与可访问性**：消息文本默认按纯文本安全渲染（严禁 `dangerouslySetInnerHTML` 防 XSS）；按钮具备清晰中文标签与禁用态反馈。

---

## 4. 必须实现的测试与验证命令

1. `src/api/client.test.ts`：测试 `401` 并发请求触发单飞 Refresh 旋转与自动重试，以及 Refresh 失败清理登录态。
2. `src/ws/client.test.ts`：测试 `ws-ticket` 握手、25 秒 `ping`/`pong` 心跳、断开指数退避重连及事件分发。
3. `src/stores/chatStore.test.ts`：测试乐观消息发送 → `message.ack` 原地替换去重、接收 `message.push` 更新未读红点、`read.synced` 清红点、`message.updated` 撤回原地更新、断线 `after_seq` 补拉合并保持 `seq` 严格有序。
4. **必跑门禁命令（全部在 `L:\demoLark\frontend` 下真实执行）**：
   ```powershell
   pnpm typecheck
   pnpm test
   pnpm build
   ```

---

## 5. 完成定义（DoD）
- 所有改动严格落在 `frontend/**` 内，零触碰 `Forbidden Scope`；
- `pnpm typecheck`、`pnpm test`、`pnpm build` 全部真实执行并全绿通过，成功产出 `frontend/dist/index.html`；
- 按 `scripts/codex-report.schema.json` 输出真实、准确的结构化 JSON 回执。
