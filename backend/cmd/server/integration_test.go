package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"demolark/internal/config"
	identity "demolark/internal/identity/application"
	identityInfra "demolark/internal/identity/infrastructure"
	messaging "demolark/internal/messaging/application"
	"demolark/internal/messaging/domain"
	messagingInfra "demolark/internal/messaging/infrastructure"
	"demolark/internal/platform/postgres"
	"demolark/internal/platform/redisclient"
	"demolark/internal/shared"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDevStorageIntegration(t *testing.T) {
	if os.Getenv("DEMOLARK_DEV_STORAGE_TEST") != "1" {
		t.Skip("set DEMOLARK_DEV_STORAGE_TEST=1 to test PostgreSQL and Redis in the development environment")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	pool := isolatedDevPool(t, ctx, cfg.DatabaseURL)
	cache := redisclient.New(cfg.RedisAddr, cfg.RedisPassword, cfg.RedisDB)
	t.Cleanup(func() { _ = cache.Close() })
	users, messages := identityInfra.PostgresRepository{Pool: pool}, messagingInfra.PostgresRepository{Pool: pool}
	tx := postgres.TxManager{Pool: pool}
	ids, clock := shared.UUIDv7Generator{}, shared.SystemUTCClock{}
	auth := &identity.Service{
		Users: users, Sessions: users, Tickets: identityInfra.RedisTicketStore{Client: cache},
		Passwords: identityInfra.BcryptPasswords{}, Access: identityInfra.JWTAccessTokens{Secret: []byte(cfg.JWTSecret)},
		Tx: tx, Clock: clock, IDs: ids, AccessTTL: cfg.AccessTokenTTL, RefreshTTL: cfg.RefreshTokenTTL, TicketTTL: 30 * time.Second,
	}
	events := &shared.InMemoryEventBus{}
	chat := &messaging.Service{
		Conversations: messages, Messages: messages, Profiles: profileReader{identity: auth},
		Tx: tx, Clock: clock, IDs: ids, Events: events,
	}
	alice := registerAlice(t, auth)
	bob, err := auth.Register(ctx, identity.RegisterInput{
		Username: "bob_test", Email: "bob@example.test", DisplayName: "Bob", Password: "secret456",
	})
	if err != nil {
		t.Fatal(err)
	}
	profiles, err := auth.SearchUsers(ctx, "BOB_")
	if err != nil || len(profiles) != 1 || profiles[0].ID != bob.User.ID {
		t.Fatalf("case-insensitive literal search found %+v, error=%v", profiles, err)
	}
	profiles, err = auth.SearchUsers(ctx, "%")
	if err != nil || len(profiles) != 0 {
		t.Fatalf("wildcard search found %d users, error=%v", len(profiles), err)
	}

	var refreshed atomic.Int64
	runConcurrently(t, 8, func(_ int) error {
		pair, err := auth.Refresh(ctx, alice.RefreshToken)
		if shared.HasCode(err, shared.Unauthorized) {
			return nil
		}
		if err == nil && pair.RefreshToken != "" && pair.RefreshToken != alice.RefreshToken {
			refreshed.Add(1)
			return nil
		}
		return fmt.Errorf("unexpected refresh result, error=%v", err)
	})
	if refreshed.Load() != 1 {
		t.Fatalf("%d successful refreshes, want 1", refreshed.Load())
	}

	ticket, ttl, err := auth.IssueTicket(ctx, alice.User.ID)
	if err != nil || ttl != 30 {
		t.Fatalf("ticket issuance: ttl=%d, error=%v", ttl, err)
	}
	var consumed atomic.Int64
	runConcurrently(t, 8, func(_ int) error {
		id, err := auth.ConsumeTicket(ctx, ticket)
		if shared.HasCode(err, shared.Unauthorized) {
			return nil
		}
		if err == nil && id == alice.User.ID {
			consumed.Add(1)
			return nil
		}
		return fmt.Errorf("unexpected ticket result, error=%v", err)
	})
	if consumed.Load() != 1 {
		t.Fatalf("%d successful ticket consumes, want 1", consumed.Load())
	}

	actors := []string{alice.User.ID, bob.User.ID}
	conversations := make([]string, 8)
	runConcurrently(t, len(conversations), func(i int) error {
		c, err := chat.CreateDM(ctx, actors[i%2], actors[(i+1)%2])
		conversations[i] = c.ID
		return err
	})
	cid := conversations[0]
	for _, id := range conversations {
		if id != cid || id == "" {
			t.Fatalf("DM creation produced different IDs: %v", conversations)
		}
	}
	var sent atomic.Int64
	events.Subscribe("MessageSent", func(context.Context, shared.DomainEvent) { sent.Add(1) })
	input := messaging.SendInput{ClientMsgID: "dedup", MsgType: "text", Content: json.RawMessage(`{"text":"first"}`)}
	messageIDs := make([]string, 12)
	timestamps := make([]time.Time, len(messageIDs))
	runConcurrently(t, len(messageIDs), func(i int) error {
		message, err := chat.SendMessage(ctx, alice.User.ID, cid, input)
		if err != nil {
			return err
		}
		if message.Seq != 1 || message.Sender == nil || message.Sender.DisplayName != "Alice" {
			return fmt.Errorf("unexpected message seq or sender: %+v", message)
		}
		messageIDs[i] = message.ID
		timestamps[i] = message.CreatedAt
		return nil
	})
	for _, id := range messageIDs {
		if id != messageIDs[0] || id == "" {
			t.Fatalf("retry produced different messages: %v", messageIDs)
		}
	}
	for _, createdAt := range timestamps {
		if !createdAt.Equal(timestamps[0]) {
			t.Fatalf("retry returned a different creation timestamp: %v", timestamps)
		}
	}
	for _, clientID := range []string{"second", "third"} {
		input.ClientMsgID = clientID
		input.Content = json.RawMessage(`{"text":"original preview"}`)
		if _, err := chat.SendMessage(ctx, alice.User.ID, cid, input); err != nil {
			t.Fatal(err)
		}
	}
	if sent.Load() != 3 {
		t.Fatalf("got %d MessageSent events, want 3", sent.Load())
	}

	after, before := int64(0), int64(3)
	checkPage := func(query domain.PageQuery, wantMore bool, want ...int64) []domain.MessageView {
		t.Helper()
		items, more, err := chat.ListMessages(ctx, bob.User.ID, cid, query)
		var seqs []int64
		for _, m := range items {
			seqs = append(seqs, m.Seq)
		}
		if err != nil || more != wantMore || !slices.Equal(seqs, want) {
			t.Fatalf("page seq=%v more=%t error=%v, want %v more=%t", seqs, more, err, want, wantMore)
		}
		return items
	}
	latest := checkPage(domain.PageQuery{Limit: 2}, true, 2, 3)
	checkPage(domain.PageQuery{After: &after, Limit: 2}, true, 1, 2)
	checkPage(domain.PageQuery{Before: &before, Limit: 2}, false, 1, 2)
	list, err := chat.ListConversations(ctx, alice.User.ID)
	if err != nil || len(list) != 1 || list[0].UnreadCount != 0 || list[0].LastReadSeq != 3 ||
		list[0].Peer == nil || list[0].Peer.ID != bob.User.ID {
		t.Fatalf("sender conversations: %+v, error=%v", list, err)
	}
	list, err = chat.ListConversations(ctx, bob.User.ID)
	if err != nil || len(list) != 1 || list[0].UnreadCount != 3 {
		t.Fatalf("peer conversations: %+v, error=%v", list, err)
	}
	if err := chat.MarkRead(ctx, bob.User.ID, cid, 3); err != nil {
		t.Fatal(err)
	}
	revoked, err := chat.RevokeMessage(ctx, alice.User.ID, latest[1].ID)
	if err != nil || revoked.RevokedAt == nil || strings.Contains(string(revoked.Content), "original preview") {
		t.Fatalf("revoke result: %+v, error=%v", revoked, err)
	}
	list, err = chat.ListConversations(ctx, bob.User.ID)
	if err != nil || len(list) != 1 || list[0].UnreadCount != 0 || list[0].LastMsgPreview != domain.RevokedPreview {
		t.Fatalf("conversation after revoke/read: %+v, error=%v", list, err)
	}
	group, err := chat.CreateGroup(ctx, alice.User.ID, "Integration Group", []string{alice.User.ID})
	if err != nil || group.LastSeq != 0 || group.Type != domain.TypeGroup {
		t.Fatalf("create group: %+v, error=%v", group, err)
	}
	if err := chat.InviteMembers(ctx, alice.User.ID, group.ID, []string{bob.User.ID, bob.User.ID}); err != nil {
		t.Fatal(err)
	}
	members, err := chat.ListMembers(ctx, bob.User.ID, group.ID)
	if err != nil || len(members) != 2 || members[0].Role != domain.RoleOwner || members[1].Role != domain.RoleMember {
		t.Fatalf("group members: %+v, error=%v", members, err)
	}
}

func isolatedDevPool(t *testing.T, ctx context.Context, databaseURL string) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil || cfg.ConnConfig.Database != "lark_dev" {
		t.Fatal("storage integration test requires a lark_dev connection")
	}
	control, err := postgres.NewPool(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(control.Close)
	id, err := (shared.UUIDv7Generator{}).NewID()
	if err != nil {
		t.Fatal(err)
	}
	schema := "m1a_test_" + strings.ReplaceAll(id, "-", "")
	identifier := pgx.Identifier{schema}.Sanitize()
	if _, err := control.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := control.Exec(ctx, "DROP SCHEMA "+identifier+" CASCADE"); err != nil {
			t.Errorf("cleanup isolated schema %s: %v", schema, err)
		}
	})
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	migration, err := os.ReadFile("../../migrations/000001_init.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(migration)); err != nil {
		t.Fatal(err)
	}
	return pool
}

func runConcurrently(t *testing.T, n int, fn func(int) error) {
	t.Helper()
	start := make(chan struct{})
	var workers sync.WaitGroup
	for i := range n {
		workers.Go(func() {
			<-start
			if err := fn(i); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	workers.Wait()
	if t.Failed() {
		t.FailNow()
	}
}
