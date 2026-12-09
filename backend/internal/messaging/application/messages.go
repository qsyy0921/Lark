package application

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"demolark/internal/messaging/domain"
	"demolark/internal/shared"
)

const revokeWindow = 2 * time.Minute

type SendInput struct {
	ClientMsgID  string
	MsgType      string
	Content      json.RawMessage
	ReplyToMsgID *string
}

func (s *Service) SendMessage(ctx context.Context, actor, conversationID string, input SendInput) (domain.MessageView, error) {
	if strings.TrimSpace(input.ClientMsgID) == "" || strings.ContainsRune(input.ClientMsgID, 0) ||
		!utf8.ValidString(input.ClientMsgID) || utf8.RuneCountInString(input.ClientMsgID) > 64 {
		return domain.MessageView{}, shared.NewError(shared.InvalidArgument)
	}
	preview, err := domain.MessagePreview(input.MsgType, input.Content)
	if err != nil {
		return domain.MessageView{}, err
	}
	if input.ReplyToMsgID != nil {
		id, err := shared.NormalizeID(*input.ReplyToMsgID)
		if err != nil {
			return domain.MessageView{}, err
		}
		input.ReplyToMsgID = &id
	}

	var view domain.MessageView
	var recipients []string
	err = s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		c, _, err := s.memberState(ctx, actor, conversationID)
		if err != nil {
			return err
		}
		message, err := s.Messages.FindByClient(ctx, c.ID, actor, input.ClientMsgID)
		if shared.HasCode(err, shared.NotFound) {
			message, err = s.insertMessage(ctx, actor, c.ID, input, preview)
			if err == nil {
				recipients, err = s.recipients(ctx, c.ID)
			}
		}
		if err != nil {
			return err
		}
		view, err = s.messageView(ctx, message)
		return err
	})
	if errors.Is(err, domain.ErrDuplicateMessage) {
		// A competing send committed after our initial lookup. Rollback undid our
		// sequence increment, so the winning message can be returned unchanged.
		c, _, err := s.memberState(ctx, actor, conversationID)
		if err != nil {
			return domain.MessageView{}, err
		}
		winner, err := s.Messages.FindByClient(ctx, c.ID, actor, input.ClientMsgID)
		if err != nil {
			return domain.MessageView{}, err
		}
		return s.messageView(ctx, winner)
	}
	if err != nil {
		return domain.MessageView{}, err
	}
	if recipients != nil {
		s.Events.Publish(ctx, domain.MessageSent{Message: view, MemberIDs: recipients, ExcludeConnID: domain.SourceConnID(ctx)})
	}
	return view, nil
}

func (s *Service) insertMessage(ctx context.Context, actor, conversationID string, input SendInput, preview string) (domain.Message, error) {
	id, err := s.IDs.NewID()
	if err != nil {
		return domain.Message{}, err
	}
	// Use the persisted timestamp precision for both first sends and retries.
	now := s.Clock.Now().Truncate(time.Microsecond)
	seq, err := s.Conversations.NextSequence(ctx, conversationID, preview, now)
	if err != nil {
		return domain.Message{}, err
	}
	m := domain.Message{
		ID: id, ConversationID: conversationID, Seq: seq, ClientMsgID: &input.ClientMsgID, SenderID: &actor,
		MsgType: input.MsgType, Content: input.Content, ReplyToMsgID: input.ReplyToMsgID, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.Messages.InsertMessage(ctx, m); err != nil {
		return domain.Message{}, err
	}
	if _, err := s.Conversations.AdvanceRead(ctx, conversationID, actor, seq, now); err != nil {
		return domain.Message{}, err
	}
	return m, nil
}

func (s *Service) ListMessages(ctx context.Context, actor, conversationID string, query domain.PageQuery) ([]domain.MessageView, bool, error) {
	page, err := query.Normalize()
	if err != nil {
		return nil, false, err
	}
	c, _, err := s.memberState(ctx, actor, conversationID)
	if err != nil {
		return nil, false, err
	}
	limit := page.Limit
	page.Limit++
	messages, err := s.Messages.ListMessages(ctx, c.ID, page)
	if err != nil {
		return nil, false, err
	}
	hasMore := len(messages) > limit
	if hasMore {
		messages = messages[:limit]
	}
	if page.After == nil {
		slices.Reverse(messages)
	}
	items, err := s.messageViews(ctx, messages)
	return items, hasMore, err
}

func (s *Service) MarkRead(ctx context.Context, actor, conversationID string, seq int64) error {
	c, member, err := s.memberState(ctx, actor, conversationID)
	if err != nil {
		return err
	}
	allowed, err := c.CanAdvanceRead(member, seq)
	if err != nil || !allowed {
		return err
	}
	advanced, err := s.Conversations.AdvanceRead(ctx, c.ID, actor, seq, s.Clock.Now())
	if err == nil && advanced {
		s.Events.Publish(ctx, domain.ReadCursorAdvanced{
			ConversationID: c.ID, UserID: actor, LastReadSeq: seq, ExcludeConnID: domain.SourceConnID(ctx),
		})
	}
	return err
}

func (s *Service) RevokeMessage(ctx context.Context, actor, messageID string) (domain.MessageView, error) {
	id, err := shared.NormalizeID(messageID)
	if err != nil {
		return domain.MessageView{}, err
	}
	var view domain.MessageView
	var recipients []string
	err = s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		message, err := s.Messages.FindMessage(ctx, id)
		if err != nil {
			return err
		}
		c, member, err := s.memberState(ctx, actor, message.ConversationID)
		if err != nil {
			return err
		}
		if err := message.CanRevoke(actor, member.Role, s.Clock.Now(), revokeWindow); err != nil {
			return err
		}
		// Match send's lock order before changing the message or conversation preview.
		if err := s.Conversations.LockConversation(ctx, c.ID); err != nil {
			return err
		}
		message, err = s.Messages.FindMessage(ctx, id)
		if err != nil {
			return err
		}
		now := s.Clock.Now()
		if err := message.CanRevoke(actor, member.Role, now, revokeWindow); err != nil {
			return err
		}
		if message.RevokedAt == nil {
			message, err = s.Messages.RevokeMessage(ctx, id, json.RawMessage(domain.RevokedContent), now)
			if err != nil {
				return err
			}
			if err := s.Conversations.ReplaceLastPreview(ctx, c.ID, message.Seq, domain.RevokedPreview, now); err != nil {
				return err
			}
			recipients, err = s.recipients(ctx, c.ID)
			if err != nil {
				return err
			}
		}
		view, err = s.messageView(ctx, message)
		return err
	})
	if err != nil {
		return domain.MessageView{}, err
	}
	if recipients != nil {
		s.Events.Publish(ctx, domain.MessageUpdated{Message: view, MemberIDs: recipients})
	}
	return view, nil
}

func (s *Service) recipients(ctx context.Context, conversationID string) ([]string, error) {
	members, err := s.Conversations.ListMembers(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	return memberIDs(members), nil
}

func (s *Service) messageView(ctx context.Context, message domain.Message) (domain.MessageView, error) {
	views, err := s.messageViews(ctx, []domain.Message{message})
	if err != nil {
		return domain.MessageView{}, err
	}
	return views[0], nil
}

func (s *Service) messageViews(ctx context.Context, messages []domain.Message) ([]domain.MessageView, error) {
	ids := make([]string, 0, len(messages))
	for _, message := range messages {
		if message.SenderID != nil {
			ids = append(ids, *message.SenderID)
		}
	}
	var profiles map[string]domain.UserProfile
	if len(ids) > 0 {
		var err error
		profiles, err = s.Profiles.ReadProfiles(ctx, ids)
		if err != nil {
			return nil, err
		}
	}
	views := make([]domain.MessageView, 0, len(messages))
	for _, message := range messages {
		if message.RevokedAt != nil {
			message.Content = json.RawMessage(domain.RevokedContent)
		}
		view := domain.MessageView{Message: message}
		if message.SenderID != nil {
			sender := profileFor(profiles, *message.SenderID)
			view.Sender = &sender
		}
		views = append(views, view)
	}
	return views, nil
}
