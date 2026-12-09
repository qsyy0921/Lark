package realtime

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
)

type testSocket struct {
	writes  chan string
	closing chan websocket.StatusCode
	closed  chan struct{}
	started chan struct{}
	unblock chan struct{}
}

func newTestSocket() *testSocket {
	return &testSocket{
		writes: make(chan string, 32), closing: make(chan websocket.StatusCode, 1), closed: make(chan struct{}),
	}
}

func (s *testSocket) Write(ctx context.Context, _ websocket.MessageType, data []byte) error {
	if s.unblock != nil {
		select {
		case s.started <- struct{}{}:
		default:
		}
		select {
		case <-s.unblock:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	select {
	case s.writes <- string(data):
	default:
	}
	return nil
}

func (s *testSocket) Close(code websocket.StatusCode, _ string) error {
	s.closing <- code
	return nil
}

func (s *testSocket) CloseNow() error {
	close(s.closed)
	return nil
}

func TestHubEvictsSlowConnectionAndDeliversToOtherTabs(t *testing.T) {
	hub := NewHub(1, 3*time.Second)
	slow, fast, excluded := newTestSocket(), newTestSocket(), newTestSocket()
	slow.started = make(chan struct{}, 1)
	slow.unblock = make(chan struct{})
	register := func(sock *testSocket) *Client {
		t.Helper()
		c, err := hub.Register(context.Background(), "alice", sock)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { hub.Unregister(c) })
		id, err := uuid.Parse(c.ConnID)
		if err != nil || id.Version() != 7 {
			t.Fatalf("connection ID is not UUID v7: %s", c.ConnID)
		}
		return c
	}
	slowClient := register(slow)
	register(fast)
	excludedClient := register(excluded)
	for _, frame := range []string{"in flight", "queued", "overflow"} {
		hub.Deliver([]string{"alice"}, excludedClient.ConnID, []byte(frame))
		if got := awaitHub(t, fast.writes); got != frame {
			t.Fatalf("fast client received %q, want %q", got, frame)
		}
		if frame == "in flight" {
			awaitHub(t, slow.started)
		}
	}
	awaitHub(t, slowClient.Context().Done())
	hub.mu.RLock()
	_, routed := hub.clients["alice"][slowClient.ConnID]
	hub.mu.RUnlock()
	if routed {
		t.Fatal("slow client is still registered for dispatch")
	}
	close(slow.unblock)
	if got := awaitHub(t, slow.closing); got != websocket.StatusPolicyViolation {
		t.Fatalf("slow client closed with %d", got)
	}
	awaitHub(t, slow.closed)

	hub.Deliver([]string{"alice"}, "", []byte("barrier"))
	if got := awaitHub(t, excluded.writes); got != "barrier" {
		t.Fatalf("excluded tab received %q before barrier", got)
	}
}

func TestHubConcurrentSessionsAndShutdown(t *testing.T) {
	hub := NewHub(64, time.Second)
	stable := newTestSocket()
	client, err := hub.Register(context.Background(), "stable", stable)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hub.Unregister(client) })
	release := make(chan struct{})
	ready := make(chan struct{}, 12)
	var workers sync.WaitGroup
	for range cap(ready) {
		workers.Go(func() {
			active, err := hub.Register(context.Background(), "shared", newTestSocket())
			if err != nil {
				t.Error(err)
			}
			ready <- struct{}{}
			<-release
			if active != nil {
				defer hub.Unregister(active)
			}
			for range 64 {
				hub.Deliver([]string{"shared"}, "", []byte("broadcast"))
				transient, err := hub.Register(context.Background(), "shared", newTestSocket())
				if err == nil {
					hub.Unregister(transient)
				} else if !errors.Is(err, errHubClosed) {
					t.Error(err)
				}
			}
		})
	}
	for range cap(ready) {
		awaitHub(t, ready)
	}
	close(release)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutdown := make(chan error, 1)
	go func() { shutdown <- hub.Shutdown(shutdownCtx) }()
	if got := awaitHub(t, stable.closing); got != websocket.StatusGoingAway {
		t.Errorf("shutdown sent status %d", got)
	}
	awaitHub(t, stable.closed)
	hub.Unregister(client)
	workers.Wait()
	if err := awaitHub(t, shutdown); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.Register(context.Background(), "late", newTestSocket()); !errors.Is(err, errHubClosed) {
		t.Fatalf("late registration after shutdown: %v", err)
	}
}

func awaitHub[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case got := <-ch:
		return got
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for hub")
		var zero T
		return zero
	}
}
