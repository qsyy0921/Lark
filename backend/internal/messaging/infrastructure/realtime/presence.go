package realtime

import (
	"context"
	"time"

	"demolark/internal/messaging/domain"

	"github.com/redis/go-redis/v9"
)

// Each user has a sorted set of connection IDs scored by their Redis-time expiry.
// The key expires as soon as its latest connection does, even after a node crash.
const redisNow = `
local now = redis.call("TIME")
local ms = now[1] * 1000 + math.floor(now[2] / 1000)
`

const touchPresence = redisNow + `
redis.call("ZREMRANGEBYSCORE", KEYS[1], "-inf", ms)
redis.call("ZADD", KEYS[1], ms + ARGV[2], ARGV[1])
local latest = redis.call("ZRANGE", KEYS[1], -1, -1, "WITHSCORES")
return redis.call("PEXPIREAT", KEYS[1], latest[2])
`

const countOnline = redisNow + `
return redis.call("ZCOUNT", KEYS[1], ms + 1, "+inf")
`

type RedisPresence struct {
	Client *redis.Client
	TTL    time.Duration
}

var (
	_ domain.PresenceReader = RedisPresence{}
	_ domain.PresenceWriter = RedisPresence{}
)

func (p RedisPresence) Touch(ctx context.Context, userID, connID string) error {
	return p.Client.Eval(ctx, touchPresence, []string{presenceKey(userID)}, connID, p.TTL.Milliseconds()).Err()
}

func (p RedisPresence) Remove(ctx context.Context, userID, connID string) error {
	return p.Client.ZRem(ctx, presenceKey(userID), connID).Err()
}

func (p RedisPresence) OnlineUsers(ctx context.Context, userIDs []string) (map[string]bool, error) {
	online := make(map[string]bool, len(userIDs))
	if len(userIDs) == 0 {
		return online, nil
	}
	cmds := make([]*redis.Cmd, len(userIDs))
	_, err := p.Client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for i, id := range userIDs {
			cmds[i] = pipe.Eval(ctx, countOnline, []string{presenceKey(id)})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i, cmd := range cmds {
		count, err := cmd.Int64()
		if err != nil {
			return nil, err
		}
		online[userIDs[i]] = count > 0
	}
	return online, nil
}

func presenceKey(userID string) string { return "im:presence:user:" + userID }
