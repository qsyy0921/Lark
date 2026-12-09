package infrastructure

import (
	"context"
	"errors"
	"time"

	"demolark/internal/shared"

	"github.com/redis/go-redis/v9"
)

type RedisTicketStore struct{ Client *redis.Client }

const ticketPrefix = "im:ws-ticket:"

func (s RedisTicketStore) SaveTicket(ctx context.Context, ticket, userID string, ttl time.Duration) error {
	stored, err := s.Client.SetNX(ctx, ticketPrefix+ticket, userID, ttl).Result()
	if err == nil && !stored {
		return shared.NewError(shared.InternalError)
	}
	return err
}

func (s RedisTicketStore) ConsumeTicket(ctx context.Context, ticket string) (string, error) {
	userID, err := s.Client.GetDel(ctx, ticketPrefix+ticket).Result()
	if errors.Is(err, redis.Nil) {
		return "", shared.NewError(shared.Unauthorized)
	}
	return userID, err
}
