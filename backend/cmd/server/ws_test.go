package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"demolark/internal/identity/application"
	"demolark/internal/messaging/domain"
	"demolark/internal/messaging/infrastructure/realtime"
	messagingHTTP "demolark/internal/messaging/interfaces"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestWebSocketProtocol(t *testing.T) {
	auth, _ := identityFixture()
	alice := registerAlice(t, auth)
	bob := registerWSUser(t, auth, "bob")
	outsider := registerWSUser(t, auth, "outsider")
	chat, store, _ := messagingFixture()
	store.member.UserID = alice.User.ID
	store.peer = domain.Member{UserID: bob.User.ID, Role: domain.RoleMember}
	store.conversation.LastSeq = 1
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ping := func(context.Context) error { return nil }
	hub := realtime.NewHub(64, time.Second)
	realtime.LocalDispatcher{Hub: hub, Clock: chat.Clock}.BindEvents(chat.Events)
	ws := &messagingHTTP.WebSocket{
		Service: chat, ConsumeTicket: auth.ConsumeTicket, Hub: hub, Clock: chat.Clock,
		Logger: logger, HeartbeatTimeout: time.Minute,
	}
	router := newRouter(logger, auth, chat, ping, ping, ws)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	t.Cleanup(func() { shutdownHub(t, hub) })

	for _, ticket := range []string{"", "invalid"} {
		assertUnauthorizedWS(t, server.URL, ticket)
	}
	first, ticket := dialWS(t, server.URL, auth, alice.User.ID)
	assertUnauthorizedWS(t, server.URL, ticket)
	sendWS(t, first, "ping", "ping1", map[string]any{})
	receiveWS(t, first, "pong", "ping1")

	other, _ := dialWS(t, server.URL, auth, alice.User.ID)
	sendWS(t, other, "ping", "ready", map[string]any{})
	receiveWS(t, other, "pong", "ready")
	peer, _ := dialWS(t, server.URL, auth, bob.User.ID)
	sendWS(t, peer, "ping", "ready", map[string]any{})
	receiveWS(t, peer, "pong", "ready")

	payload := map[string]any{
		"conversation_id": convID, "client_msg_id": "client-1", "msg_type": "text",
		"content": map[string]string{"text": "hello"},
	}
	sendWS(t, first, "message.send", "send1", payload)
	ack := receiveWS(t, first, "message.ack", "send1")
	expectWSFields(t, ack, map[string]any{"client_msg_id": "client-1"})
	message := messageFromWS(t, ack)
	if message.ID == "" || message.Seq != 2 || message.Sender.ID != alice.User.ID {
		t.Fatalf("unexpected message: %+v", message)
	}
	for _, conn := range []*websocket.Conn{other, peer} {
		push := receiveWS(t, conn, "message.push", "")
		if messageFromWS(t, push) != message {
			t.Fatalf("push and ack differ: %s, %s", push, ack)
		}
	}
	sendWS(t, first, "ping", "no-echo", map[string]any{})
	receiveWS(t, first, "pong", "no-echo")

	req, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/messages/"+message.ID+"/revoke", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+alice.AccessToken)
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke HTTP status = %d", resp.StatusCode)
	}
	for _, conn := range []*websocket.Conn{first, other, peer} {
		event := receiveWS(t, conn, "message.updated", "")
		var update struct {
			MessageID string          `json:"message_id"`
			RevokedAt *time.Time      `json:"revoked_at"`
			Content   json.RawMessage `json:"content"`
		}
		if err := json.Unmarshal(event, &update); err != nil || update.MessageID != message.ID ||
			update.RevokedAt == nil || string(update.Content) != domain.RevokedContent {
			t.Fatalf("invalid revoke update %s: %v", event, err)
		}
	}

	bobOther, _ := dialWS(t, server.URL, auth, bob.User.ID)
	sendWS(t, bobOther, "ping", "ready", map[string]any{})
	receiveWS(t, bobOther, "pong", "ready")
	sendWS(t, peer, "read.ack", "read1", map[string]any{"conversation_id": convID, "seq": 2})
	expectWSFields(t, receiveWS(t, bobOther, "read.synced", ""), map[string]any{
		"conversation_id": convID, "last_read_seq": float64(2),
	})
	sendWS(t, peer, "ping", "no-read-echo", map[string]any{})
	receiveWS(t, peer, "pong", "no-read-echo")

	sendWS(t, first, "typing.start", "type1", map[string]any{"conversation_id": convID})
	expectWSFields(t, receiveWS(t, peer, "typing.notify", ""), map[string]any{
		"conversation_id": convID, "user_id": alice.User.ID, "display_name": "User",
	})
	outsiderConn, _ := dialWS(t, server.URL, auth, outsider.User.ID)
	sendWS(t, outsiderConn, "message.send", "forbidden", payload)
	expectWSFields(t, receiveWS(t, outsiderConn, "error", "forbidden"), map[string]any{
		"req_id": "forbidden", "code": "CONVERSATION_FORBIDDEN",
	})
	sendWS(t, outsiderConn, "typing.start", "typing-forbidden", map[string]any{"conversation_id": convID})
	expectWSFields(t, receiveWS(t, outsiderConn, "error", "typing-forbidden"), map[string]any{"code": "CONVERSATION_FORBIDDEN"})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := outsiderConn.Write(ctx, websocket.MessageText, []byte("{")); err != nil {
		t.Fatal(err)
	}
	expectWSFields(t, receiveWS(t, outsiderConn, "error", ""), map[string]any{"code": "INVALID_ARGUMENT"})
	sendWS(t, outsiderConn, "unknown", "unknown1", map[string]any{})
	expectWSFields(t, receiveWS(t, outsiderConn, "error", "unknown1"), map[string]any{"code": "INVALID_ARGUMENT"})
	sendWS(t, outsiderConn, "ping", "alive", map[string]any{})
	receiveWS(t, outsiderConn, "pong", "alive")
}

func TestWebSocketHeartbeatAndShutdown(t *testing.T) {
	for _, tc := range []struct {
		name      string
		heartbeat time.Duration
		shutdown  bool
	}{
		{"idle heartbeat timeout", 350 * time.Millisecond, false},
		{"server going away", time.Minute, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auth, _ := identityFixture()
			alice := registerAlice(t, auth)
			chat, _, _ := messagingFixture()
			hub := realtime.NewHub(64, time.Second)
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			ping := func(context.Context) error { return nil }
			ws := &messagingHTTP.WebSocket{
				Service: chat, ConsumeTicket: auth.ConsumeTicket, Hub: hub, Clock: chat.Clock,
				Logger: logger, HeartbeatTimeout: tc.heartbeat,
			}
			server := httptest.NewServer(newRouter(logger, auth, chat, ping, ping, ws))
			t.Cleanup(server.Close)
			t.Cleanup(func() { shutdownHub(t, hub) })
			conn, _ := dialWS(t, server.URL, auth, alice.User.ID)
			sendWS(t, conn, "ping", "ready", map[string]any{})
			receiveWS(t, conn, "pong", "ready")
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if tc.shutdown {
				done := make(chan error, 1)
				go func() { done <- hub.Shutdown(ctx) }()
				_, _, err := conn.Read(ctx)
				if websocket.CloseStatus(err) != websocket.StatusGoingAway {
					t.Fatalf("shutdown close: %v", err)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				return
			}
			_, _, err := conn.Read(ctx)
			if err == nil || ctx.Err() != nil {
				t.Fatalf("idle socket was not closed by the server: %v", err)
			}
		})
	}
}

func shutdownHub(t *testing.T, hub *realtime.Hub) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	if err := hub.Shutdown(ctx); err != nil {
		t.Error(err)
	}
}

func registerWSUser(t *testing.T, auth *application.Service, name string) application.AuthResult {
	t.Helper()
	user, err := auth.Register(context.Background(), application.RegisterInput{
		Username: name, Email: name + "@example.test", DisplayName: name, Password: "secret456",
	})
	if err != nil {
		t.Fatal(err)
	}
	return user
}

func assertUnauthorizedWS(t *testing.T, base, ticket string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, wsURL(base, ticket), nil)
	if conn != nil {
		_ = conn.CloseNow()
	}
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected handshake rejection with HTTP 401, got %v", err)
	}
	defer resp.Body.Close()
	var body struct {
		Code      string `json:"code"`
		RequestID string `json:"request_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.Code != "UNAUTHORIZED" || body.RequestID == "" {
		t.Fatalf("unexpected rejection body %+v: %v", body, err)
	}
}

func wsURL(base, ticket string) string {
	return "ws" + strings.TrimPrefix(base, "http") + "/ws?ticket=" + ticket
}

func dialWS(t *testing.T, base string, auth *application.Service, userID string) (*websocket.Conn, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ticket, _, err := auth.IssueTicket(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	conn, _, err := websocket.Dial(ctx, wsURL(base, ticket), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn, ticket
}

func sendWS(t *testing.T, conn *websocket.Conn, typ, reqID string, payload any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, conn, map[string]any{
		"type": typ, "req_id": reqID, "ts": time.Now().UnixMilli(), "payload": payload,
	}); err != nil {
		t.Fatal(err)
	}
}

func receiveWS(t *testing.T, conn *websocket.Conn, typ, reqID string) json.RawMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var frame struct {
		Type    string          `json:"type"`
		ReqID   string          `json:"req_id"`
		TS      int64           `json:"ts"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := wsjson.Read(ctx, conn, &frame); err != nil {
		t.Fatalf("waiting for %s: %v", typ, err)
	}
	if frame.Type != typ || frame.ReqID != reqID || frame.TS <= 0 || len(frame.Payload) == 0 {
		t.Fatalf("expected %s/%s, got %+v", typ, reqID, frame)
	}
	return frame.Payload
}

type wsTestMessage struct {
	ID          string `json:"id"`
	Seq         int64  `json:"seq"`
	ClientMsgID string `json:"client_msg_id"`
	Sender      struct {
		ID string `json:"id"`
	} `json:"sender"`
}

func messageFromWS(t *testing.T, payload json.RawMessage) wsTestMessage {
	t.Helper()
	var fields struct {
		Message wsTestMessage `json:"message"`
	}
	if err := json.Unmarshal(payload, &fields); err != nil {
		t.Fatal(err)
	}
	return fields.Message
}

func expectWSFields(t *testing.T, payload json.RawMessage, expected map[string]any) {
	t.Helper()
	var actual map[string]any
	if err := json.Unmarshal(payload, &actual); err != nil {
		t.Fatal(err)
	}
	for key, value := range expected {
		if actual[key] != value {
			t.Fatalf("expected %s=%v, got %s", key, value, payload)
		}
	}
}
