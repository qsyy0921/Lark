package realtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync/atomic"
	"time"

	"demolark/internal/messaging/domain"
	"demolark/internal/messaging/wire"
	"demolark/internal/shared"

	"github.com/redis/go-redis/v9"
)

type ClusterDispatcher interface {
	BindEvents(bus shared.EventBus)
}

type clusterFrame struct {
	OriginNode    string          `json:"origin_node"`
	TargetUserIDs []string        `json:"target_user_ids"`
	ExcludeConnID string          `json:"exclude_conn_id"`
	Envelope      json.RawMessage `json:"envelope"`
}

type RedisDispatcher struct {
	cache         *redis.Client
	hub           *Hub
	node, channel string
	clock         shared.Clock
	logger        *slog.Logger
	ready         atomic.Bool
}

func NewRedisDispatcher(cache *redis.Client, hub *Hub, node, channel string, clock shared.Clock, logger *slog.Logger) *RedisDispatcher {
	return &RedisDispatcher{cache: cache, hub: hub, node: node, channel: channel, clock: clock, logger: logger}
}

func (d *RedisDispatcher) Ready() bool { return d.ready.Load() }

func (d *RedisDispatcher) BindEvents(bus shared.EventBus) {
	bindEvents(bus, d.clock, func(ctx context.Context, users []string, exclude string, envelope []byte) {
		frame, err := json.Marshal(clusterFrame{
			OriginNode: d.node, TargetUserIDs: users, ExcludeConnID: exclude, Envelope: envelope,
		})
		if err != nil {
			d.logger.Warn("could not encode cluster dispatch")
			return
		}
		// Committed changes still need a publish if the initiating socket disconnects.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if err := d.cache.Publish(ctx, d.channel, frame).Err(); err != nil {
			d.logger.Warn("could not publish cluster dispatch", "error", err)
		}
	})
}

func (d *RedisDispatcher) Start(ctx context.Context) {
	for ctx.Err() == nil {
		err := d.subscribe(ctx)
		if ctx.Err() != nil {
			return
		}
		d.logger.Warn("cluster subscription interrupted", "error", err)
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (d *RedisDispatcher) subscribe(ctx context.Context) error {
	sub := d.cache.Subscribe(ctx)
	stop := context.AfterFunc(ctx, func() { _ = sub.Close() })
	defer stop()
	defer sub.Close()
	defer d.ready.Store(false)
	if err := sub.Subscribe(ctx, d.channel); err != nil {
		return err
	}
	for ctx.Err() == nil {
		var packet any
		var err error
		if d.Ready() {
			packet, err = sub.Receive(ctx)
		} else {
			packet, err = sub.ReceiveTimeout(ctx, 3*time.Second)
		}
		if err != nil {
			return err
		}
		switch msg := packet.(type) {
		case *redis.Subscription:
			if msg.Kind == "subscribe" && msg.Channel == d.channel {
				d.ready.Store(true)
			}
		case *redis.Message:
			var frame clusterFrame
			if json.Unmarshal([]byte(msg.Payload), &frame) == nil &&
				len(frame.Envelope) > 0 && frame.Envelope[0] == '{' {
				d.hub.Deliver(frame.TargetUserIDs, frame.ExcludeConnID, frame.Envelope)
			}
		}
	}
	return ctx.Err()
}

type LocalDispatcher struct {
	Hub   *Hub
	Clock shared.Clock
}

func (d LocalDispatcher) BindEvents(bus shared.EventBus) {
	bindEvents(bus, d.Clock, func(_ context.Context, users []string, exclude string, envelope []byte) {
		d.Hub.Deliver(users, exclude, envelope)
	})
}

var (
	_ ClusterDispatcher = (*RedisDispatcher)(nil)
	_ ClusterDispatcher = LocalDispatcher{}
)

func bindEvents(bus shared.EventBus, clock shared.Clock, deliver func(context.Context, []string, string, []byte)) {
	handler := func(ctx context.Context, event shared.DomainEvent) {
		var users []string
		var exclude, typ string
		var payload map[string]any
		switch e := event.(type) {
		case domain.MessageSent:
			users, exclude, typ = e.MemberIDs, e.ExcludeConnID, "message.push"
			payload = map[string]any{"message": wire.MessageDTO(e.Message)}
		case domain.MessageUpdated:
			users, typ = e.MemberIDs, "message.updated"
			message := wire.MessageDTO(e.Message)
			payload = map[string]any{
				"conversation_id": message.ConversationID, "message_id": message.ID, "seq": message.Seq,
				"revoked_at": message.RevokedAt, "content": message.Content,
			}
		case domain.ReadCursorAdvanced:
			users, exclude, typ = []string{e.UserID}, e.ExcludeConnID, "read.synced"
			payload = map[string]any{"conversation_id": e.ConversationID, "last_read_seq": e.LastReadSeq}
		case domain.TypingStarted:
			users, exclude, typ = e.MemberIDs, e.ExcludeConnID, "typing.notify"
			payload = map[string]any{"conversation_id": e.ConversationID, "user_id": e.UserID, "display_name": e.DisplayName}
		}
		if len(users) == 0 {
			return
		}
		data, err := json.Marshal(wire.Envelope{Type: typ, TS: clock.Now().UnixMilli(), Payload: payload})
		if err == nil {
			deliver(ctx, users, exclude, data)
		}
	}
	for _, event := range []shared.DomainEvent{domain.MessageSent{}, domain.MessageUpdated{}, domain.ReadCursorAdvanced{}, domain.TypingStarted{}} {
		bus.Subscribe(event.EventName(), handler)
	}
}
