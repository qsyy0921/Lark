# demoLark — 生产级飞书式 IM 协作平台（Go DDD + React）

以 **IM（即时通讯）为底座** 的企业级实时协作平台：单聊/群聊、高并发严格有序消息流、已读水位线与多端同步、跨节点 Redis Pub/Sub 实时广播，并在 IM 之上以 DDD 领域事件驱动生长出交互式任务卡片与文件协作能力。

## 文档导航

1. [AGENTS.md](AGENTS.md) — 工程宪法（Go DDD 分层红线、并发与安全铁律、Codex 协作规约）
2. [docs/01-architecture-and-ddd.md](docs/01-architecture-and-ddd.md) — 三节点分布式拓扑、DDD 限界上下文、聚合根与领域事件
3. [docs/02-database-schema.md](docs/02-database-schema.md) — PostgreSQL 16 生产级表结构、索引与高并发 `seq` 事务设计
4. [docs/03-api-and-ws-protocol.md](docs/03-api-and-ws-protocol.md) — RESTful API、WebSocket 一次性 Ticket 握手、断线补拉与跨节点路由协议

## 集群拓扑

- `172.31.50.1`（Windows 11）：本地开发工作站（Go 1.26 / Node 25 / pnpm 10）
- `172.31.50.2`（Ubuntu 26.04）：Nginx 统一入口 `:8800` + Go 实例 #1 `:8810` + Prometheus/Grafana/Loki
- `172.31.50.8`（Ubuntu 26.04）：Go 实例 #2 `:8810` + PostgreSQL 16 `:5432` + Redis 7 `:6379` + MinIO `:9000/:9001`
