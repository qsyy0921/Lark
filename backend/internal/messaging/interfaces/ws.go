package interfaces

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"demolark/internal/messaging/application"
	"demolark/internal/messaging/domain"
	"demolark/internal/messaging/infrastructure/realtime"
	"demolark/internal/messaging/wire"
	"demolark/internal/platform/httpapi"
	"demolark/internal/shared"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"
)

type WebSocket struct {
	Service          *application.Service
	ConsumeTicket    func(context.Context, string) (string, error)
	Hub              *realtime.Hub
	Presence         domain.PresenceWriter
	Clock            shared.Clock
	Logger           *slog.Logger
	HeartbeatTimeout time.Duration
	AllowedOrigins   []string
	Production       bool
}

func (h WebSocket) Connect(c *gin.Context) {
	ticket := c.Query("ticket")
	if ticket == "" {
		httpapi.Fail(c, shared.NewError(shared.Unauthorized))
		return
	}
	ctx := c.Request.Context()
	userID, err := h.ConsumeTicket(ctx, ticket)
	if err != nil || userID == "" {
		httpapi.Fail(c, shared.NewError(shared.Unauthorized))
		return
	}
	origins := h.AllowedOrigins
	if len(origins) == 0 && !h.Production {
		if origin := localOrigin(c.GetHeader("Origin")); origin != "" {
			origins = []string{origin}
		}
	}
	conn, err := websocket.Accept(c.Writer, c.Request, &websocket.AcceptOptions{OriginPatterns: origins})
	if err != nil {
		return
	}
	conn.SetReadLimit(64 << 10)
	client, err := h.Hub.Register(ctx, userID, conn)
	if err != nil {
		_ = conn.CloseNow()
		return
	}
	defer h.Hub.Unregister(client)
	if h.Presence != nil {
		defer h.removePresence(client)
		if err := h.touchPresence(client.Context(), client); err != nil {
			h.Logger.Warn("could not register WebSocket presence", "error", err)
			return
		}
	}
	h.readPump(conn, client)
}

// The development default trusts loopback and private IP origins with any port.
// Deriving the exact pattern here keeps hostnames outside that set subject to Accept's check.
func localOrigin(origin string) string {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return origin
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if ip.IsLoopback() || ip.IsPrivate() {
			// Escape brackets in an IPv6 host for coder/websocket's path.Match.
			return strings.NewReplacer("[", `\[`, "]", `\]`).Replace(origin)
		}
	}
	return ""
}

type requestFrame struct {
	Type    string          `json:"type"`
	ReqID   string          `json:"req_id"`
	TS      int64           `json:"ts"`
	Payload json.RawMessage `json:"payload"`
}

func (h WebSocket) readPump(conn *websocket.Conn, client *realtime.Client) {
	ctx := domain.WithSourceConnID(client.Context(), client.ConnID)
	deadline := time.Now().Add(h.HeartbeatTimeout)
	for ctx.Err() == nil {
		// The writer sends the shutdown Close before it closes the transport.
		// A reader tied to the client cancellation would close the transport first.
		readCtx, cancel := context.WithDeadline(context.Background(), deadline)
		kind, data, err := conn.Read(readCtx)
		cancel()
		if err != nil || ctx.Err() != nil {
			return
		}

		var req requestFrame
		if kind != websocket.MessageText || json.Unmarshal(data, &req) != nil ||
			len(req.Payload) == 0 || req.Payload[0] != '{' {
			h.replyError(client, req.ReqID, shared.NewError(shared.InvalidArgument))
			continue
		}
		if req.Type == "ping" {
			deadline = time.Now().Add(h.HeartbeatTimeout)
		}
		commandCtx, cancel := context.WithDeadline(ctx, deadline)
		err = h.handle(commandCtx, client, req)
		cancel()
		if err != nil {
			h.replyError(client, req.ReqID, err)
		}
	}
}

func (h WebSocket) handle(ctx context.Context, client *realtime.Client, req requestFrame) error {
	actor := client.UserID
	switch req.Type {
	case "ping":
		if h.Presence != nil {
			if err := h.touchPresence(ctx, client); err != nil {
				return err
			}
		}
		h.reply(client, "pong", req.ReqID, struct{}{})
	case "message.send":
		var input struct {
			ConversationID string `json:"conversation_id"`
			wire.SendMessage
		}
		if json.Unmarshal(req.Payload, &input) != nil {
			return shared.NewError(shared.InvalidArgument)
		}
		message, err := h.Service.SendMessage(ctx, actor, input.ConversationID, application.SendInput{
			ClientMsgID: input.ClientMsgID, MsgType: input.MsgType, Content: input.Content, ReplyToMsgID: input.ReplyToMsgID,
		})
		if err != nil {
			return err
		}
		h.reply(client, "message.ack", req.ReqID, gin.H{"client_msg_id": input.ClientMsgID, "message": wire.MessageDTO(message)})
	case "read.ack":
		var input struct {
			ConversationID string `json:"conversation_id"`
			Seq            *int64 `json:"seq"`
		}
		if json.Unmarshal(req.Payload, &input) != nil || input.Seq == nil {
			return shared.NewError(shared.InvalidArgument)
		}
		return h.Service.MarkRead(ctx, actor, input.ConversationID, *input.Seq)
	case "typing.start":
		var input struct {
			ConversationID string `json:"conversation_id"`
		}
		if json.Unmarshal(req.Payload, &input) != nil {
			return shared.NewError(shared.InvalidArgument)
		}
		return h.Service.Typing(ctx, actor, input.ConversationID)
	default:
		return shared.NewError(shared.InvalidArgument)
	}
	return nil
}

func (h WebSocket) replyError(client *realtime.Client, reqID string, err error) {
	_, code, message := httpapi.ErrorResponse(err)
	h.reply(client, "error", reqID, gin.H{"req_id": reqID, "code": code, "message": message})
}

func (h WebSocket) reply(client *realtime.Client, typ, reqID string, payload any) {
	data, err := json.Marshal(wire.Envelope{Type: typ, ReqID: reqID, TS: h.Clock.Now().UnixMilli(), Payload: payload})
	if err != nil {
		h.Logger.Error("could not encode WebSocket response", "type", typ, "error", err)
		return
	}
	h.Hub.Reply(client, data)
}

func (h WebSocket) touchPresence(ctx context.Context, c *realtime.Client) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return h.Presence.Touch(ctx, c.UserID, c.ConnID)
}

func (h WebSocket) removePresence(c *realtime.Client) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := h.Presence.Remove(ctx, c.UserID, c.ConnID); err != nil {
		h.Logger.Warn("could not remove WebSocket presence", "error", err)
	}
}
