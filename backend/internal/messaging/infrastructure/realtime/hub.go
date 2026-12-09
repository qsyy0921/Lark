package realtime

import (
	"context"
	"errors"
	"sync"
	"time"

	"demolark/internal/shared"

	"github.com/coder/websocket"
)

var errHubClosed = errors.New("WebSocket hub is shutting down")

type socketWriter interface {
	Write(context.Context, websocket.MessageType, []byte) error
	Close(websocket.StatusCode, string) error
	CloseNow() error
}

type Client struct {
	ConnID string
	UserID string
	ctx    context.Context
	cancel context.CancelCauseFunc
	send   chan []byte
	done   chan struct{}
}

func (c *Client) Context() context.Context { return c.ctx }

func (c *Client) stop(code websocket.StatusCode) {
	c.cancel(websocket.CloseError{Code: code})
}

// enqueue never closes the queue. A producer can be holding a client when it disconnects.
func (c *Client) enqueue(data []byte) bool {
	if c.ctx.Err() != nil {
		return false
	}
	select {
	case c.send <- data:
		return true
	default:
		c.stop(websocket.StatusPolicyViolation)
		return false
	}
}

type Hub struct {
	mu           sync.RWMutex
	clients      map[string]map[string]*Client
	active       map[*Client]struct{}
	closing      bool
	drained      chan struct{}
	sendBuffer   int
	writeTimeout time.Duration
}

func NewHub(sendBuffer int, writeTimeout time.Duration) *Hub {
	return &Hub{
		clients: make(map[string]map[string]*Client), active: make(map[*Client]struct{}),
		drained: make(chan struct{}), sendBuffer: sendBuffer, writeTimeout: writeTimeout,
	}
}

func (h *Hub) Register(ctx context.Context, userID string, conn socketWriter) (*Client, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closing {
		return nil, errHubClosed
	}
	connID, err := (shared.UUIDv7Generator{}).NewID()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	c := &Client{
		ConnID: connID, UserID: userID, ctx: ctx, cancel: cancel,
		send: make(chan []byte, h.sendBuffer), done: make(chan struct{}),
	}
	if h.clients[userID] == nil {
		h.clients[userID] = make(map[string]*Client)
	}
	h.clients[userID][connID] = c
	h.active[c] = struct{}{}
	go h.writePump(c, conn)
	return c, nil
}

// Unregister releases the session after its handler has cleaned up presence.
func (h *Hub) Unregister(c *Client) {
	c.stop(0)
	h.detach(c)
	<-c.done

	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.active[c]; ok {
		delete(h.active, c)
		if h.closing && len(h.active) == 0 {
			close(h.drained)
		}
	}
}

func (h *Hub) detach(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	conns := h.clients[c.UserID]
	delete(conns, c.ConnID)
	if len(conns) == 0 {
		delete(h.clients, c.UserID)
	}
}

// Deliver uses data as immutable bytes and never waits for a network write.
func (h *Hub) Deliver(userIDs []string, excludeConnID string, data []byte) {
	var stopped []*Client
	h.mu.RLock()
	for _, userID := range userIDs {
		for connID, c := range h.clients[userID] {
			if connID != excludeConnID && !c.enqueue(data) {
				stopped = append(stopped, c)
			}
		}
	}
	h.mu.RUnlock()
	for _, c := range stopped {
		h.detach(c)
	}
}

func (h *Hub) Reply(c *Client, data []byte) bool {
	if c.enqueue(data) {
		return true
	}
	h.detach(c)
	return false
}

func (h *Hub) Shutdown(ctx context.Context) error {
	h.mu.Lock()
	if !h.closing {
		h.closing = true
		for c := range h.active {
			c.stop(websocket.StatusGoingAway)
		}
		if len(h.active) == 0 {
			close(h.drained)
		}
	}
	h.mu.Unlock()
	select {
	case <-h.drained:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *Hub) writePump(c *Client, conn socketWriter) {
	defer close(c.done)
	defer h.detach(c)
	defer conn.CloseNow()
	defer c.stop(0)
	for {
		select {
		case <-c.ctx.Done():
			var reason websocket.CloseError
			if errors.As(context.Cause(c.ctx), &reason) && reason.Code != 0 {
				_ = conn.Close(reason.Code, "")
			}
			return
		default:
		}
		select {
		case <-c.ctx.Done():
			continue
		case data := <-c.send:
			// A stop request leaves an in-flight write bounded by its own timeout.
			// Canceling it via the client context would close the socket before Close.
			ctx, cancel := context.WithTimeout(context.Background(), h.writeTimeout)
			err := conn.Write(ctx, websocket.MessageText, data)
			cancel()
			if err != nil {
				return
			}
		}
	}
}
