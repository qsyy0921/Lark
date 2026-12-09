package shared

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
)

type Clock interface {
	Now() time.Time
}

type SystemUTCClock struct{}

func (SystemUTCClock) Now() time.Time { return time.Now().UTC() }

type FixedClock struct{ Time time.Time }

func (c FixedClock) Now() time.Time { return c.Time.UTC() }

type IDGenerator interface {
	NewID() (string, error)
}

type UUIDv7Generator struct{}

func (UUIDv7Generator) NewID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

func NormalizeID(value string) (string, error) {
	id, err := uuid.Parse(value)
	if err != nil || id == uuid.Nil {
		return "", NewError(InvalidArgument)
	}
	return id.String(), nil
}

type TxManager interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

type DomainEvent interface {
	EventName() string
}

type EventHandler func(ctx context.Context, event DomainEvent)

type EventBus interface {
	Publish(ctx context.Context, events ...DomainEvent)
	Subscribe(eventName string, handler EventHandler)
}

type InMemoryEventBus struct {
	mu       sync.RWMutex
	handlers map[string][]EventHandler
}

func (b *InMemoryEventBus) Subscribe(eventName string, handler EventHandler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.handlers == nil {
		b.handlers = make(map[string][]EventHandler)
	}
	b.handlers[eventName] = append(b.handlers[eventName], handler)
}

func (b *InMemoryEventBus) Publish(ctx context.Context, events ...DomainEvent) {
	for _, event := range events {
		b.mu.RLock()
		handlers := append([]EventHandler(nil), b.handlers[event.EventName()]...)
		b.mu.RUnlock()
		for _, handler := range handlers {
			handler(ctx, event)
		}
	}
}

type ErrorCode string

const (
	InvalidArgument       ErrorCode = "INVALID_ARGUMENT"
	Unauthorized          ErrorCode = "UNAUTHORIZED"
	TokenExpired          ErrorCode = "TOKEN_EXPIRED"
	ConversationForbidden ErrorCode = "CONVERSATION_FORBIDDEN"
	NotFound              ErrorCode = "NOT_FOUND"
	Conflict              ErrorCode = "CONFLICT"
	VersionConflict       ErrorCode = "VERSION_CONFLICT"
	RateLimited           ErrorCode = "RATE_LIMITED"
	InternalError         ErrorCode = "INTERNAL_ERROR"
)

type AppError struct{ Code ErrorCode }

func (e *AppError) Error() string { return string(e.Code) }

func NewError(code ErrorCode) *AppError { return &AppError{Code: code} }

func CodeOf(err error) ErrorCode {
	var applicationError *AppError
	if errors.As(err, &applicationError) {
		return applicationError.Code
	}
	return InternalError
}

func HasCode(err error, code ErrorCode) bool {
	var applicationError *AppError
	return errors.As(err, &applicationError) && applicationError.Code == code
}
