package main

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"demolark/internal/messaging/application"
	"demolark/internal/messaging/domain"
	"demolark/internal/shared"
)

type messageStore struct {
	domain.ConversationRepository
	domain.MessageRepository
	mu           sync.Mutex
	conversation domain.Conversation
	member       domain.Member
	peer         domain.Member
	messages     map[string]domain.Message
}

func messagingFixture() (*application.Service, *messageStore, *shared.InMemoryEventBus) {
	store := &messageStore{
		conversation: domain.Conversation{ID: convID, Type: domain.TypeGroup},
		member:       domain.Member{UserID: aliceID, Role: domain.RoleMember},
		messages:     map[string]domain.Message{},
	}
	bus := &shared.InMemoryEventBus{}
	return &application.Service{
		Conversations: store, Messages: store, Profiles: testProfiles{}, Tx: immediateTx{},
		Clock: shared.FixedClock{Time: epoch}, IDs: shared.UUIDv7Generator{}, Events: bus,
	}, store, bus
}

type testProfiles struct{}

func (testProfiles) ReadProfiles(_ context.Context, ids []string) (map[string]domain.UserProfile, error) {
	profiles := make(map[string]domain.UserProfile)
	for _, id := range ids {
		profiles[id] = domain.UserProfile{ID: id, DisplayName: "User"}
	}
	return profiles, nil
}

func (s *messageStore) MemberState(_ context.Context, id, actor string) (domain.Conversation, domain.Member, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == s.conversation.ID {
		for _, m := range []domain.Member{s.member, s.peer} {
			if m.UserID != "" && actor == m.UserID {
				return s.conversation, m, nil
			}
		}
	}
	return domain.Conversation{}, domain.Member{}, shared.NewError(shared.ConversationForbidden)
}

func (s *messageStore) ListMembers(context.Context, string) ([]domain.Member, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	members := []domain.Member{s.member}
	if s.peer.UserID != "" {
		members = append(members, s.peer)
	}
	return members, nil
}

func (s *messageStore) FindByClient(_ context.Context, id, actor, clientID string) (domain.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, message := range s.messages {
		if message.ConversationID == id && *message.SenderID == actor && *message.ClientMsgID == clientID {
			return message, nil
		}
	}
	return domain.Message{}, shared.NewError(shared.NotFound)
}

func (s *messageStore) NextSequence(_ context.Context, _ string, preview string, _ time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conversation.LastSeq++
	s.conversation.LastMsgPreview = preview
	return s.conversation.LastSeq, nil
}

func (s *messageStore) InsertMessage(_ context.Context, message domain.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages[message.ID] = message
	return nil
}

func (s *messageStore) AdvanceRead(_ context.Context, id, actor string, seq int64, _ time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == s.conversation.ID {
		for _, member := range []*domain.Member{&s.member, &s.peer} {
			if actor == member.UserID && seq > member.LastReadSeq {
				member.LastReadSeq = seq
				return true, nil
			}
		}
	}
	return false, nil
}

func (s *messageStore) FindMessage(_ context.Context, id string) (domain.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.messages[id]
	if !ok {
		return m, shared.NewError(shared.NotFound)
	}
	return m, nil
}

func (s *messageStore) LockConversation(context.Context, string) error { return nil }

func (s *messageStore) RevokeMessage(_ context.Context, id string, payload json.RawMessage, now time.Time) (domain.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.messages[id]
	m.Content, m.RevokedAt = payload, &now
	s.messages[id] = m
	return m, nil
}

func (s *messageStore) ReplaceLastPreview(_ context.Context, _ string, seq int64, preview string, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq == s.conversation.LastSeq {
		s.conversation.LastMsgPreview = preview
	}
	return nil
}

func TestSendMessageMembershipAndDeduplication(t *testing.T) {
	ctx := context.Background()
	service, store, bus := messagingFixture()
	sent := 0
	bus.Subscribe("MessageSent", func(_ context.Context, event shared.DomainEvent) {
		sent++
		if store.member.LastReadSeq != 1 || event.(domain.MessageSent).Message.Seq != 1 {
			t.Fatal("event published before state became visible")
		}
	})
	input := application.SendInput{ClientMsgID: "client-1", MsgType: "text", Content: json.RawMessage(`{"text":"hello"}`)}
	if _, err := service.SendMessage(ctx, bobID, convID, input); !shared.HasCode(err, shared.ConversationForbidden) {
		t.Fatalf("nonmember send: %v", err)
	}
	first, err := service.SendMessage(ctx, aliceID, convID, input)
	if err != nil || first.Seq != 1 {
		t.Fatalf("first seq=%d, error=%v", first.Seq, err)
	}
	next, err := service.SendMessage(ctx, aliceID, convID, input)
	if err != nil || next.ID != first.ID || next.Seq != 1 {
		t.Fatalf("retry seq=%d, same message=%t, error=%v", next.Seq, next.ID == first.ID, err)
	}
	if store.conversation.LastSeq != 1 || store.member.LastReadSeq != 1 || sent != 1 || len(store.messages) != 1 {
		t.Fatalf("last=%d read=%d sent=%d stored=%d", store.conversation.LastSeq, store.member.LastReadSeq, sent, len(store.messages))
	}
}

func TestMarkReadMonotonic(t *testing.T) {
	ctx := context.Background()
	service, store, bus := messagingFixture()
	store.conversation.LastSeq = 5
	events := 0
	bus.Subscribe("ReadCursorAdvanced", func(_ context.Context, event shared.DomainEvent) {
		events++
		if event.(domain.ReadCursorAdvanced).LastReadSeq != 5 {
			t.Fatal("unexpected event cursor")
		}
	})
	for _, seq := range []int64{5, 2, 5} {
		if err := service.MarkRead(ctx, aliceID, convID, seq); err != nil {
			t.Fatal(err)
		}
	}
	if err := service.MarkRead(ctx, aliceID, convID, 6); !shared.HasCode(err, shared.InvalidArgument) {
		t.Fatalf("read beyond last: %v", err)
	}
	if store.conversation.UnreadCount(store.member) != 0 || store.member.LastReadSeq != 5 || events != 1 {
		t.Fatalf("read=%d, events=%d", store.member.LastReadSeq, events)
	}
}

func TestRevokeMessage(t *testing.T) {
	for _, tc := range []struct {
		name        string
		age         time.Duration
		role, actor string
		allowed     bool
	}{
		{"recent sender", time.Minute, domain.RoleMember, aliceID, true},
		{"late sender", 3 * time.Minute, domain.RoleMember, aliceID, false},
		{"late owner", 3 * time.Minute, domain.RoleOwner, aliceID, true},
		{"nonmember", time.Minute, domain.RoleMember, bobID, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			service, store, bus := messagingFixture()
			store.member.Role = tc.role
			sender := aliceID
			if tc.role == domain.RoleOwner {
				sender = bobID
			}
			id := "0195a200-7a1c-7000-8000-000000000004"
			store.messages[id] = domain.Message{
				ID: id, ConversationID: convID, Seq: 1, SenderID: &sender, MsgType: "text",
				CreatedAt: epoch.Add(-tc.age), Content: json.RawMessage(`{"text":"private"}`),
			}
			store.conversation.LastSeq, store.conversation.LastMsgPreview = 1, "private"
			updated := 0
			bus.Subscribe("MessageUpdated", func(context.Context, shared.DomainEvent) { updated++ })
			result, err := service.RevokeMessage(ctx, tc.actor, id)
			if !tc.allowed {
				if !shared.HasCode(err, shared.ConversationForbidden) || updated != 0 || store.messages[id].RevokedAt != nil {
					t.Fatalf("revoke denied incorrectly: %v", err)
				}
				return
			}
			if err != nil || result.RevokedAt == nil || string(result.Content) == `{"text":"private"}` ||
				store.conversation.LastMsgPreview == "private" || updated != 1 {
				t.Fatalf("revoke result=%+v, events=%d, error=%v", result, updated, err)
			}
			if _, err := service.RevokeMessage(ctx, tc.actor, id); err != nil || updated != 1 {
				t.Fatalf("repeated revoke: events=%d error=%v", updated, err)
			}
		})
	}
}
