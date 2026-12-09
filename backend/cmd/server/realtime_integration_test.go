package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"demolark/internal/config"
	identity "demolark/internal/identity/application"
	identityInfra "demolark/internal/identity/infrastructure"
	messaging "demolark/internal/messaging/application"
	messagingInfra "demolark/internal/messaging/infrastructure"
	"demolark/internal/messaging/infrastructure/realtime"
	messagingHTTP "demolark/internal/messaging/interfaces"
	"demolark/internal/platform/postgres"
	"demolark/internal/platform/redisclient"
	"demolark/internal/shared"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDevRealtimeAcrossNodes(t *testing.T) {
	if os.Getenv("DEMOLARK_DEV_STORAGE_TEST") != "1" {
		t.Skip("set DEMOLARK_DEV_STORAGE_TEST=1 to test realtime dispatch on the development PostgreSQL and Redis")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	dbConfig, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	redisHost, _, redisAddrErr := net.SplitHostPort(cfg.RedisAddr)
	if err != nil || redisAddrErr != nil || dbConfig.ConnConfig.Host != "172.31.50.8" || redisHost != "172.31.50.8" {
		t.Fatal("realtime integration requires development storage on 172.31.50.8")
	}
	poolA := isolatedDevPool(t, ctx, cfg.DatabaseURL)
	var pgVersion int
	if err := poolA.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&pgVersion); err != nil ||
		pgVersion/10000 != 16 {
		t.Fatalf("expected PostgreSQL 16, server_version_num=%d: %v", pgVersion, err)
	}
	poolB, err := pgxpool.NewWithConfig(ctx, poolA.Config())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(poolB.Close)
	ids := shared.UUIDv7Generator{}
	id, err := ids.NewID()
	if err != nil {
		t.Fatal(err)
	}
	channel := "im:test:dispatch:" + id
	nodeA := startDevRealtimeNode(t, ctx, cfg, poolA, "node-a", channel)
	nodeB := startDevRealtimeNode(t, ctx, cfg, poolB, "node-b", channel)

	alice := registerAlice(t, nodeA.auth)
	bob := registerWSUser(t, nodeB.auth, "bob")
	conversation, err := nodeA.chat.CreateDM(ctx, alice.User.ID, bob.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	sender := nodeA.connect(t, ctx, alice.AccessToken)
	peer := nodeB.connect(t, ctx, bob.AccessToken)
	for _, conn := range []*websocket.Conn{sender, peer} {
		sendWS(t, conn, "ping", "ready", map[string]any{})
		receiveWS(t, conn, "pong", "ready")
	}
	sendWS(t, sender, "message.send", "cross-node", map[string]any{
		"conversation_id": conversation.ID, "client_msg_id": "pg-and-redis",
		"msg_type": "text", "content": map[string]string{"text": "node-a to node-b"},
	})
	sent := messageFromWS(t, receiveWS(t, sender, "message.ack", "cross-node"))
	got := messageFromWS(t, receiveWS(t, peer, "message.push", ""))
	if sent.ID == "" || sent.Seq != 1 || sent.ClientMsgID != "pg-and-redis" ||
		got != sent || got.Sender.ID != alice.User.ID {
		t.Fatalf("cross-node message mismatch: ack=%+v push=%+v", sent, got)
	}
	for _, request := range []struct {
		node  devRealtimeNode
		token string
	}{{nodeA, alice.AccessToken}, {nodeB, bob.AccessToken}} {
		members := request.node.membersOnline(t, ctx, request.token, conversation.ID)
		if len(members) != 2 || !members[alice.User.ID] || !members[bob.User.ID] {
			t.Fatalf("cross-node online state = %v", members)
		}
	}

	second := nodeA.connect(t, ctx, bob.AccessToken)
	sendWS(t, second, "ping", "second", map[string]any{})
	receiveWS(t, second, "pong", "second")
	if err := peer.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Fatal(err)
	}
	waitForRealtime(t, "node-b to remove the first device", func() bool {
		count, err := nodeA.connectionCount(ctx, bob.User.ID)
		if err != nil {
			t.Fatal(err)
		}
		return count == 1
	})
	if members := nodeB.membersOnline(t, ctx, bob.AccessToken, conversation.ID); !members[bob.User.ID] {
		t.Fatalf("presence disappeared with another device connected: %v", members)
	}
	if err := second.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Fatal(err)
	}
	waitForRealtime(t, "Bob to go offline after the last connection closes", func() bool {
		members := nodeA.membersOnline(t, ctx, alice.AccessToken, conversation.ID)
		online, present := members[bob.User.ID]
		return members[alice.User.ID] && present && !online
	})
}

func TestDevRedisPresenceExpiresWithoutDisconnect(t *testing.T) {
	if os.Getenv("DEMOLARK_DEV_STORAGE_TEST") != "1" {
		t.Skip("set DEMOLARK_DEV_STORAGE_TEST=1 to test Redis presence expiration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	redisHost, _, err := net.SplitHostPort(cfg.RedisAddr)
	if err != nil || redisHost != "172.31.50.8" {
		t.Fatal("presence integration requires development Redis on 172.31.50.8")
	}
	cache := redisclient.New(cfg.RedisAddr, cfg.RedisPassword, cfg.RedisDB)
	defer cache.Close()
	userID, err := (shared.UUIDv7Generator{}).NewID()
	if err != nil {
		t.Fatal(err)
	}
	presence := realtime.RedisPresence{Client: cache, TTL: time.Second}
	if err := presence.Touch(ctx, userID, "disconnected-node"); err != nil {
		t.Fatal(err)
	}
	online, err := presence.OnlineUsers(ctx, []string{userID})
	if err != nil || !online[userID] {
		t.Fatalf("new presence = %v: %v", online, err)
	}
	waitForRealtime(t, "presence to expire without a disconnect", func() bool {
		status, err := presence.OnlineUsers(ctx, []string{userID})
		if err != nil {
			t.Fatal(err)
		}
		return !status[userID]
	})
}

type devRealtimeNode struct {
	server          *httptest.Server
	auth            *identity.Service
	chat            *messaging.Service
	connectionCount func(context.Context, string) (int64, error)
}

func startDevRealtimeNode(t *testing.T, ctx context.Context, cfg config.Config, pool *pgxpool.Pool, node, channel string) devRealtimeNode {
	t.Helper()
	cache := redisclient.New(cfg.RedisAddr, cfg.RedisPassword, cfg.RedisDB)
	t.Cleanup(func() { _ = cache.Close() })
	info, err := cache.Info(ctx, "server").Result()
	if err != nil || !strings.Contains(info, "\r\nredis_version:7.") {
		t.Fatalf("expected Redis 7 on the development host: %v", err)
	}
	users, messages := identityInfra.PostgresRepository{Pool: pool}, messagingInfra.PostgresRepository{Pool: pool}
	ids, clock := shared.UUIDv7Generator{}, shared.SystemUTCClock{}
	tx := postgres.TxManager{Pool: pool}
	auth := &identity.Service{
		Users: users, Sessions: users, Tickets: identityInfra.RedisTicketStore{Client: cache},
		Passwords: identityInfra.BcryptPasswords{}, Access: identityInfra.JWTAccessTokens{Secret: []byte(cfg.JWTSecret)},
		Tx: tx, IDs: ids, Clock: clock, AccessTTL: cfg.AccessTokenTTL, RefreshTTL: cfg.RefreshTokenTTL, TicketTTL: 30 * time.Second,
	}
	events := &shared.InMemoryEventBus{}
	presence := realtime.RedisPresence{Client: cache, TTL: 75 * time.Second}
	chat := &messaging.Service{
		Conversations: messages, Messages: messages, Profiles: profileReader{identity: auth}, Presence: presence,
		Tx: tx, IDs: ids, Clock: clock, Events: events,
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	hub := realtime.NewHub(64, time.Second)
	dispatcher := realtime.NewRedisDispatcher(cache, hub, node, channel, clock, logger)
	dispatcher.BindEvents(events)
	subCtx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() {
		stop()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("dispatch subscriber did not stop")
		}
	})
	go func() {
		defer close(done)
		dispatcher.Start(subCtx)
	}()
	waitForRealtime(t, node+" to subscribe", dispatcher.Ready)
	ws := &messagingHTTP.WebSocket{
		Service: chat, ConsumeTicket: auth.ConsumeTicket, Hub: hub, Presence: presence,
		Clock: clock, Logger: logger, HeartbeatTimeout: time.Minute,
	}
	server := httptest.NewServer(newRouter(logger, auth, chat, pool.Ping, func(ctx context.Context) error {
		return cache.Ping(ctx).Err()
	}, ws))
	t.Cleanup(server.Close)
	t.Cleanup(func() { shutdownHub(t, hub) })
	return devRealtimeNode{
		server: server, auth: auth, chat: chat,
		connectionCount: func(ctx context.Context, userID string) (int64, error) {
			return cache.ZCard(ctx, "im:presence:user:"+userID).Result()
		},
	}
}

func (n devRealtimeNode) connect(t *testing.T, ctx context.Context, token string) *websocket.Conn {
	t.Helper()
	var body struct {
		Data struct{ Ticket string }
	}
	n.request(t, ctx, http.MethodPost, "/api/v1/auth/ws-ticket", token, &body)
	if body.Data.Ticket == "" {
		t.Fatal("ticket endpoint returned an empty ticket")
	}
	conn, _, err := websocket.Dial(ctx, wsURL(n.server.URL, body.Data.Ticket), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func (n devRealtimeNode) membersOnline(t *testing.T, ctx context.Context, token, conversationID string) map[string]bool {
	t.Helper()
	var body struct {
		Data struct {
			Items []struct {
				UserID string `json:"user_id"`
				Online *bool  `json:"online"`
			} `json:"items"`
		}
	}
	n.request(t, ctx, http.MethodGet, "/api/v1/conversations/"+conversationID+"/members", token, &body)
	online := make(map[string]bool, len(body.Data.Items))
	for _, item := range body.Data.Items {
		if item.Online == nil {
			t.Fatalf("missing online field for member %s", item.UserID)
		}
		online[item.UserID] = *item.Online
	}
	return online
}

func (n devRealtimeNode) request(t *testing.T, ctx context.Context, method, path, token string, out any) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, n.server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := n.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s returned HTTP %d", method, path, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatal(err)
	}
}

func waitForRealtime(t *testing.T, description string, condition func() bool) {
	t.Helper()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !condition() {
		select {
		case <-timeout.C:
			t.Fatalf("timed out waiting for %s", description)
		case <-tick.C:
		}
	}
}
