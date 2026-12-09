# 02. PostgreSQL 16 生产级数据库 Schema 与索引设计

> **设计原则**：
> 1. **UUID v7 作为主键**：由 Go 应用层生成（带毫秒时间戳前缀），既全局唯一、不暴露业务增长量，又保持 B-Tree 索引顺序追加写入（无随机 UUID v4 导致的严重页分裂问题）。
> 2. **上下文内强一致，跨上下文弱耦合**：同一限界上下文内使用外键保证数据完整；**跨限界上下文只存逻辑 ID，不建跨库物理外键**，为未来拆库/微服务留出边界。
> 3. **禁止 `OFFSET` 深分页**：聊天记录一律采用基于 `seq` 的 **游标分页（Keyset Pagination）**，确保百万级消息翻页恒定毫秒级响应。
> 4. **时间统一用 `TIMESTAMPTZ`**：所有时间以 UTC 存储，前端按本地时区渲染，彻底杜绝跨时区错乱。

---

## 1. ER 关系总览

```mermaid
erDiagram
    users ||--o{ refresh_tokens : "has"
    conversations ||--o{ conversation_members : "contains"
    conversations ||--o{ messages : "has"
    tasks {
        uuid id PK
        uuid conversation_id "逻辑关联(无物理外键)"
        uuid source_message_id "逻辑关联 task_card 消息"
        uuid creator_id "逻辑关联"
        uuid assignee_id "逻辑关联"
        varchar status
        int version "乐观锁版本号"
    }
    users {
        uuid id PK
        varchar username UK
        varchar email UK
        varchar display_name
        text avatar_url
        varchar password_hash
        varchar status
    }
    conversations {
        uuid id PK
        varchar type "dm | group"
        varchar name
        varchar direct_key UK "单聊防重键"
        bigint last_seq "会话内最新消息序号"
        timestamptz last_message_at
    }
    conversation_members {
        uuid conversation_id PK,FK
        uuid user_id PK
        varchar role "owner | admin | member"
        bigint last_read_seq "已读水位线"
        boolean muted
    }
    messages {
        uuid id PK
        uuid conversation_id FK
        bigint seq "会话内严格递增序号"
        varchar client_msg_id "幂等防重键"
        uuid sender_id
        varchar msg_type "text|image|file|task_card|system"
        jsonb content
        uuid reply_to_msg_id
        timestamptz revoked_at
    }
```

---

## 2. 完整生产级建表 DDL（对应 `000001_init.up.sql`）

### 2.1 `identity` 上下文表

```sql
-- 用户表
CREATE TABLE users (
    id            UUID        PRIMARY KEY,
    username      VARCHAR(64) NOT NULL,
    email         VARCHAR(255) NOT NULL,
    display_name  VARCHAR(100) NOT NULL,
    avatar_url    TEXT        NOT NULL DEFAULT '',
    password_hash VARCHAR(255) NOT NULL,
    status        VARCHAR(20) NOT NULL DEFAULT 'active'
                  CHECK (status IN ('active', 'disabled')),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 不区分大小写的唯一约束（防止 Alice 和 alice 重复注册）
CREATE UNIQUE INDEX uk_users_username_lower ON users (LOWER(username));
CREATE UNIQUE INDEX uk_users_email_lower    ON users (LOWER(email));

-- Refresh Token 会话表（支持多端登录、安全刷新、强制踢人下线）
CREATE TABLE refresh_tokens (
    id          UUID        PRIMARY KEY,
    user_id     UUID        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash  VARCHAR(64) NOT NULL UNIQUE, -- 存 SHA-256 哈希，不存明文 Token！
    device_info VARCHAR(255) NOT NULL DEFAULT '',
    expires_at  TIMESTAMPTZ NOT NULL,
    revoked_at  TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_refresh_tokens_user_id ON refresh_tokens (user_id);
CREATE INDEX idx_refresh_tokens_expires ON refresh_tokens (expires_at) WHERE revoked_at IS NULL;
```

> **安全设计细节**：`refresh_tokens` 表里只存 `SHA-256(refresh_token)`，哪怕数据库被拖库，攻击者也无法直接拿哈希值去换取新的 Access Token。

---

### 2.2 `messaging` 上下文表（IM 核心底座）

```sql
-- 会话表（统一建模单聊与群聊）
CREATE TABLE conversations (
    id              UUID         PRIMARY KEY,
    type            VARCHAR(16)  NOT NULL CHECK (type IN ('dm', 'group')),
    name            VARCHAR(128) NOT NULL DEFAULT '',
    avatar_url      TEXT         NOT NULL DEFAULT '',
    owner_id        UUID,                         -- 群主（单聊为 NULL）
    direct_key      VARCHAR(100),                 -- 单聊专用：min(uid1,uid2)||':'||max(uid1,uid2)
    last_seq        BIGINT       NOT NULL DEFAULT 0,
    last_msg_preview VARCHAR(200) NOT NULL DEFAULT '',
    last_message_at TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),

    -- 约束：单聊必须有 direct_key，群聊 direct_key 必须为空
    CONSTRAINT chk_conv_direct_key CHECK (
        (type = 'dm'    AND direct_key IS NOT NULL) OR
        (type = 'group' AND direct_key IS NULL)
    )
);

-- 彻底杜绝并发重复创建同一个单聊（PostgreSQL 部分唯一索引）
CREATE UNIQUE INDEX uk_conversations_direct_key
    ON conversations (direct_key)
    WHERE direct_key IS NOT NULL;

-- 会话成员表（承载成员关系 + 已读水位线）
CREATE TABLE conversation_members (
    conversation_id UUID        NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    user_id         UUID        NOT NULL, -- 跨上下文逻辑 ID，不建物理外键
    role            VARCHAR(16) NOT NULL DEFAULT 'member'
                    CHECK (role IN ('owner', 'admin', 'member')),
    last_read_seq   BIGINT      NOT NULL DEFAULT 0,
    muted           BOOLEAN     NOT NULL DEFAULT FALSE,
    pinned          BOOLEAN     NOT NULL DEFAULT FALSE,
    joined_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    PRIMARY KEY (conversation_id, user_id)
);

-- 高频查询：加载“我的所有会话列表”
CREATE INDEX idx_conv_members_user_id ON conversation_members (user_id);

-- 消息表（IM 吞吐量最大的核心大表）
CREATE TABLE messages (
    id              UUID        PRIMARY KEY,
    conversation_id UUID        NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    seq             BIGINT      NOT NULL,
    client_msg_id   VARCHAR(64), -- 前端生成的幂等 UUID（系统消息可为空）
    sender_id       UUID,        -- 系统消息可为空
    msg_type        VARCHAR(32) NOT NULL
                    CHECK (msg_type IN ('text', 'image', 'file', 'task_card', 'system')),
    content         JSONB       NOT NULL,
    reply_to_msg_id UUID,        -- 引用回复 / 话题基础字段
    revoked_at      TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 【最核心索引】保证会话内 seq 唯一，同时直接加速“向前翻页历史消息”和“断线向后差量补拉”
CREATE UNIQUE INDEX uk_messages_conv_seq
    ON messages (conversation_id, seq DESC);

-- 【幂等防重索引】防止弱网重试导致重复发送同一条消息
CREATE UNIQUE INDEX uk_messages_client_dedup
    ON messages (conversation_id, sender_id, client_msg_id)
    WHERE client_msg_id IS NOT NULL;

-- 【任务卡片反查索引】利用 PG JSONB 表达式索引，当任务状态更新时精准定位对应的卡片消息
CREATE INDEX idx_messages_task_card_id
    ON messages ((content->>'task_id'))
    WHERE msg_type = 'task_card';
```

---

### 2.3 `collaboration` 上下文表（任务协作卡片）

```sql
-- 协作任务表
CREATE TABLE tasks (
    id                UUID         PRIMARY KEY,
    conversation_id   UUID         NOT NULL, -- 关联的群聊 ID（跨上下文逻辑引用）
    source_message_id UUID,                  -- 对应的群内 task_card 消息 ID
    title             VARCHAR(255) NOT NULL,
    description       TEXT         NOT NULL DEFAULT '',
    creator_id        UUID         NOT NULL,
    assignee_id       UUID,
    status            VARCHAR(20)  NOT NULL DEFAULT 'todo'
                      CHECK (status IN ('todo', 'in_progress', 'done', 'cancelled')),
    priority          VARCHAR(16)  NOT NULL DEFAULT 'medium'
                      CHECK (priority IN ('low', 'medium', 'high', 'urgent')),
    due_at            TIMESTAMPTZ,
    version           INT          NOT NULL DEFAULT 1, -- 乐观锁版本号，防止多人并发改卡片丢更新
    created_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_tasks_conversation_status ON tasks (conversation_id, status, created_at DESC);
CREATE INDEX idx_tasks_assignee_status     ON tasks (assignee_id, status) WHERE assignee_id IS NOT NULL;
```

---

### 2.4 附件元数据表（Phase 3 接入 MinIO）

```sql
-- 文件对象元数据表（文件本体在 MinIO，数据库只存元信息与权限归属）
CREATE TABLE file_objects (
    id           UUID         PRIMARY KEY,
    uploader_id  UUID         NOT NULL,
    bucket       VARCHAR(64)  NOT NULL,
    object_key   VARCHAR(512) NOT NULL UNIQUE,
    filename     VARCHAR(255) NOT NULL,
    content_type VARCHAR(128) NOT NULL,
    size_bytes   BIGINT       NOT NULL,
    status       VARCHAR(16)  NOT NULL DEFAULT 'pending'
                 CHECK (status IN ('pending', 'uploaded')),
    created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
```

---

## 3. 生产级核心事务与并发控制详解

### 3.1 发消息时如何高并发安全分配 `seq`？（防竞态、防重复）

假设一个 500 人大群同一毫秒有 20 个人同时发消息，Go 后端的事务执行顺序必须精确设计：

```sql
BEGIN;

-- 1. 校验发送者是否为会话成员（同时读出角色，防止被踢出的人发消息）
SELECT role FROM conversation_members
WHERE conversation_id = $1 AND user_id = $2;
-- 若无记录 -> ROLLBACK 返回 ErrNotConversationMember

-- 2. 幂等检查：若 client_msg_id 已存在，直接返回原消息（不递增 seq！）
SELECT id, seq, msg_type, content, created_at
FROM messages
WHERE conversation_id = $1 AND sender_id = $2 AND client_msg_id = $3;
-- 若命中 -> ROLLBACK 并直接返回该消息 (ACK)

-- 3. 原子递增会话 last_seq（PostgreSQL 自动对该行加排他行锁，保证同会话 seq 严格连续无冲突）
UPDATE conversations
SET last_seq         = last_seq + 1,
    last_msg_preview = $4,
    last_message_at  = NOW(),
    updated_at       = NOW()
WHERE id = $1
RETURNING last_seq;

-- 4. 使用刚拿到的 new_seq 插入消息表
INSERT INTO messages (id, conversation_id, seq, client_msg_id, sender_id, msg_type, content, reply_to_msg_id)
VALUES ($5, $1, $new_seq, $3, $2, $6, $7, $8);

-- 5. 发送者自己的已读水位线同步推进到 new_seq（自己发的消息当然是已读的！）
UPDATE conversation_members
SET last_read_seq = GREATEST(last_read_seq, $new_seq),
    updated_at    = NOW()
WHERE conversation_id = $1 AND user_id = $2;

COMMIT;
```

> **为什么这个事务设计非常优雅？**
> - **锁粒度极小**：只锁当前单个 `conversation` 的那一行，不同群聊之间 100% 并行无竞争。
> - **不会死锁**：所有发消息事务都按固定顺序先锁 `conversations` 再写 `messages` 和 `conversation_members`。
> - **发送者免红点**：第 5 步顺手把发送者的 `last_read_seq` 推到最新，自己不会看到自己触发的未读红点。

### 3.2 `messages.content` 的 `JSONB` 结构规范

不同 `msg_type` 对应严格约定的 JSON Schema（前后端用 Go Struct + TypeScript Discriminated Union 强类型校验）：

```json
// 1. msg_type = "text"
{
  "text": "今晚 8 点评审 DDD 领域模型",
  "mentions": ["0195a1b2-..."]
}

// 2. msg_type = "image"
{
  "file_id": "0195a1c0-...",
  "url": "/api/v1/files/0195a1c0-.../download",
  "width": 1920,
  "height": 1080,
  "size_bytes": 245760
}

// 3. msg_type = "task_card"（飞书式交互卡片）
{
  "task_id": "0195a1d5-...",
  "title": "搭建 172.31.50.8 PostgreSQL + Redis 容器",
  "status": "in_progress",
  "priority": "high",
  "assignee_id": "0195a1b2-...",
  "assignee_name": "张三",
  "due_at": "2026-12-12T10:00:00Z",
  "version": 2
}

// 4. msg_type = "system"
{
  "event": "member_joined",
  "text": "张三 邀请了 李四 加入群聊"
}
```

### 3.3 百万级数据下的高频 SQL 索引验证

| 业务场景 | 核心 SQL 模式 | 命中索引 |
| :--- | :--- | :--- |
| 我的会话列表 + 未读数 | `SELECT c.*, (c.last_seq - m.last_read_seq) AS unread FROM conversation_members m JOIN conversations c ON c.id = m.conversation_id WHERE m.user_id = $1 ORDER BY m.pinned DESC, c.last_message_at DESC` | `idx_conv_members_user_id` + PK |
| 聊天框向上翻历史消息 | `SELECT * FROM messages WHERE conversation_id = $1 AND seq < $2 ORDER BY seq DESC LIMIT 30` | `uk_messages_conv_seq` (Index Scan) |
| 断网重连后差量补拉 | `SELECT * FROM messages WHERE conversation_id = $1 AND seq > $2 ORDER BY seq ASC LIMIT 100` | `uk_messages_conv_seq` (Index Scan) |
| 任务状态更新找对应卡片 | `SELECT id, conversation_id FROM messages WHERE msg_type = 'task_card' AND content->>'task_id' = $1` | `idx_messages_task_card_id` |
