package main

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	identity "demolark/internal/identity/application"
	"demolark/internal/identity/domain"
	"demolark/internal/identity/infrastructure"
	"demolark/internal/shared"
)

const (
	aliceID = "0195a200-7a1c-7000-8000-000000000001"
	bobID   = "0195a200-7a1c-7000-8000-000000000002"
	convID  = "0195a200-7a1c-7000-8000-000000000003"
)

var epoch = time.Unix(1765280000, 0).UTC()

type immediateTx struct{}

func (immediateTx) WithinTx(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

type identityStore struct {
	ticketMu sync.Mutex
	users    map[string]domain.User
	sessions map[string]domain.RefreshSession
	tickets  map[string]string
}

func identityFixture() (*identity.Service, *identityStore) {
	store := &identityStore{users: map[string]domain.User{}, sessions: map[string]domain.RefreshSession{}, tickets: map[string]string{}}
	return &identity.Service{
		Users: store, Sessions: store, Tickets: store, Tx: immediateTx{},
		Passwords: infrastructure.BcryptPasswords{},
		Access:    infrastructure.JWTAccessTokens{Secret: []byte("test-key-of-at-least-thirty-two-bytes")},
		Clock:     shared.FixedClock{Time: epoch}, IDs: shared.UUIDv7Generator{},
		AccessTTL: 15 * time.Minute, RefreshTTL: 168 * time.Hour, TicketTTL: 30 * time.Second,
	}, store
}

func (s *identityStore) CreateUser(_ context.Context, user domain.User) error {
	for _, existing := range s.users {
		if strings.EqualFold(user.Username, existing.Username) || strings.EqualFold(user.Email, existing.Email) {
			return shared.NewError(shared.Conflict)
		}
	}
	s.users[user.ID] = user
	return nil
}

func (s *identityStore) FindByAccount(_ context.Context, account string) (domain.User, error) {
	for _, user := range s.users {
		if strings.EqualFold(account, user.Username) || strings.EqualFold(account, user.Email) {
			return user, nil
		}
	}
	return domain.User{}, shared.NewError(shared.NotFound)
}

func (s *identityStore) FindProfiles(_ context.Context, ids []string) (map[string]domain.Profile, error) {
	profiles := make(map[string]domain.Profile)
	for _, id := range ids {
		if user, exists := s.users[id]; exists {
			profiles[id] = user.Profile
		}
	}
	return profiles, nil
}

func (s *identityStore) SearchUsers(context.Context, string) ([]domain.Profile, error) {
	return []domain.Profile{}, nil
}

func (s *identityStore) SaveSession(_ context.Context, session domain.RefreshSession) error {
	s.sessions[session.TokenHash] = session
	return nil
}

func (s *identityStore) ConsumeSession(_ context.Context, hash string, now time.Time) (domain.RefreshSession, error) {
	session, exists := s.sessions[hash]
	if !exists || session.RevokedAt != nil || !now.Before(session.ExpiresAt) || !s.users[session.UserID].Active {
		return session, shared.NewError(shared.Unauthorized)
	}
	session.RevokedAt = &now
	s.sessions[hash] = session
	return session, nil
}

func (s *identityStore) RevokeSession(_ context.Context, id, hash string, now time.Time) error {
	session, exists := s.sessions[hash]
	if !exists || session.UserID != id {
		return shared.NewError(shared.Unauthorized)
	}
	session.RevokedAt = &now
	s.sessions[hash] = session
	return nil
}

func (s *identityStore) SaveTicket(_ context.Context, ticket, id string, ttl time.Duration) error {
	s.ticketMu.Lock()
	defer s.ticketMu.Unlock()
	if ttl != 30*time.Second {
		return shared.NewError(shared.InternalError)
	}
	s.tickets[ticket] = id
	return nil
}

func (s *identityStore) ConsumeTicket(_ context.Context, ticket string) (string, error) {
	s.ticketMu.Lock()
	defer s.ticketMu.Unlock()
	id, exists := s.tickets[ticket]
	if !exists {
		return "", shared.NewError(shared.Unauthorized)
	}
	delete(s.tickets, ticket)
	return id, nil
}

func registerAlice(t *testing.T, service *identity.Service) identity.AuthResult {
	t.Helper()
	result, err := service.Register(context.Background(), identity.RegisterInput{
		Username: "Alice", Email: "alice@example.test", DisplayName: "Alice", Password: "secret123",
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestRegistrationAndLogin(t *testing.T) {
	ctx := context.Background()
	service, store := identityFixture()
	result := registerAlice(t, service)
	for _, input := range []identity.RegisterInput{
		{Username: "ALICE", Email: "other@example.test", DisplayName: "Other", Password: "secret123"},
		{Username: "Other", Email: "ALICE@example.test", DisplayName: "Other", Password: "secret123"},
	} {
		if _, err := service.Register(ctx, input); !shared.HasCode(err, shared.Conflict) {
			t.Fatalf("duplicate registration: %v", err)
		}
	}
	for _, account := range []string{"aLiCe", "ALICE@EXAMPLE.TEST"} {
		login, err := service.Login(ctx, identity.LoginInput{Account: account, Password: "secret123"})
		if err != nil || login.User.ID != result.User.ID || login.TokenPair.RefreshToken == "" {
			t.Fatalf("login failed for %q: %v", account, err)
		}
	}
	if _, err := service.Login(ctx, identity.LoginInput{Account: "alice", Password: "wrong"}); !shared.HasCode(err, shared.Unauthorized) {
		t.Fatalf("wrong password: %v", err)
	}
	user := store.users[result.User.ID]
	user.Active = false
	store.users[user.ID] = user
	if _, err := service.Login(ctx, identity.LoginInput{Account: "alice", Password: "secret123"}); !shared.HasCode(err, shared.Unauthorized) {
		t.Fatalf("disabled login: %v", err)
	}
	if _, err := service.Refresh(ctx, result.RefreshToken); !shared.HasCode(err, shared.Unauthorized) {
		t.Fatalf("disabled refresh: %v", err)
	}
}

func TestRefreshRotationAndLogout(t *testing.T) {
	ctx := context.Background()
	service, store := identityFixture()
	registered := registerAlice(t, service)
	if _, exists := store.sessions[registered.RefreshToken]; exists {
		t.Fatal("stored plaintext refresh token")
	}
	next, err := service.Refresh(ctx, registered.RefreshToken)
	if err != nil || next.RefreshToken == registered.RefreshToken || next.RefreshToken == "" {
		t.Fatalf("rotation failed: %v", err)
	}
	if _, err := service.Refresh(ctx, registered.RefreshToken); !shared.HasCode(err, shared.Unauthorized) {
		t.Fatalf("refresh replay: %v", err)
	}
	if err := service.Logout(ctx, bobID, next.RefreshToken); !shared.HasCode(err, shared.Unauthorized) {
		t.Fatalf("wrong token owner: %v", err)
	}
	if err := service.Logout(ctx, registered.User.ID, next.RefreshToken); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Refresh(ctx, next.RefreshToken); !shared.HasCode(err, shared.Unauthorized) {
		t.Fatalf("refresh after logout: %v", err)
	}
}

func TestTicketConsumedOnce(t *testing.T) {
	ctx := context.Background()
	service, _ := identityFixture()
	ticket, ttl, err := service.IssueTicket(ctx, aliceID)
	if err != nil || ticket == "" || ttl != 30 {
		t.Fatalf("issued ticket has wrong lifetime or no value: %v", err)
	}
	if id, err := service.ConsumeTicket(ctx, ticket); err != nil || id != aliceID {
		t.Fatalf("consume ID=%q, error=%v", id, err)
	}
	if _, err := service.ConsumeTicket(ctx, ticket); !shared.HasCode(err, shared.Unauthorized) {
		t.Fatalf("second consume: %v", err)
	}
}
