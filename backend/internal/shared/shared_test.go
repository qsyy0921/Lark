package shared

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
)

type testEvent struct{}

func (testEvent) EventName() string { return "test" }

func TestEventBusConcurrentPublish(t *testing.T) {
	var bus InMemoryEventBus
	var count atomic.Int64
	bus.Subscribe("test", func(_ context.Context, event DomainEvent) { count.Add(1) })
	var workers sync.WaitGroup
	for range 20 {
		workers.Go(func() { bus.Publish(context.Background(), testEvent{}) })
	}
	workers.Wait()
	if count.Load() != 20 {
		t.Fatalf("deliveries = %d", count.Load())
	}
}

func TestUUIDv7Generator(t *testing.T) {
	id, err := (UUIDv7Generator{}).NewID()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.Version() != 7 {
		t.Fatalf("expected UUID v7, got %q", id)
	}
}
