package domain

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"demolark/internal/shared"
)

const (
	RevokedPreview = "消息已撤回"
	RevokedContent = `{"text":"消息已撤回"}`
)

var ErrDuplicateMessage = errors.New("duplicate client message")

type Message struct {
	ID, ConversationID   string
	Seq                  int64
	ClientMsgID          *string
	SenderID             *string
	MsgType              string
	Content              json.RawMessage
	ReplyToMsgID         *string
	RevokedAt            *time.Time
	CreatedAt, UpdatedAt time.Time
}

type MessageView struct {
	Message
	Sender *UserProfile
}

func (m Message) CanRevoke(actorID, actorRole string, now time.Time, revokeWindow time.Duration) error {
	switch actorRole {
	case RoleOwner, RoleAdmin:
		return nil
	case RoleMember:
		if m.SenderID != nil && actorID == *m.SenderID &&
			(m.RevokedAt != nil || !now.After(m.CreatedAt.Add(revokeWindow))) {
			return nil
		}
	}
	return shared.NewError(shared.ConversationForbidden)
}

func MessagePreview(kind string, content json.RawMessage) (string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(content, &fields); err != nil || fields == nil {
		return "", shared.NewError(shared.InvalidArgument)
	}
	switch kind {
	case "text":
		var body string
		if err := json.Unmarshal(fields["text"], &body); err != nil || strings.TrimSpace(body) == "" || strings.ContainsRune(body, 0) {
			return "", shared.NewError(shared.InvalidArgument)
		}
		runes := []rune(body)
		return string(runes[:min(len(runes), 200)]), nil
	case "image":
		return "[图片]", nil
	case "file":
		return "[文件]", nil
	case "task_card":
		return "[任务]", nil
	case "system":
		return "[系统消息]", nil
	default:
		return "", shared.NewError(shared.InvalidArgument)
	}
}

type PageQuery struct {
	Before, After *int64
	Limit         int
}

func (p PageQuery) Normalize() (PageQuery, error) {
	if (p.Before != nil && p.After != nil) ||
		(p.Before != nil && *p.Before < 0) || (p.After != nil && *p.After < 0) || p.Limit < 0 {
		return PageQuery{}, shared.NewError(shared.InvalidArgument)
	}
	if p.Limit == 0 {
		p.Limit = 30
	}
	p.Limit = min(p.Limit, 100)
	return p, nil
}

type MessageRepository interface {
	FindMessage(ctx context.Context, id string) (Message, error)
	FindByClient(ctx context.Context, conversationID, senderID, clientMsgID string) (Message, error)
	InsertMessage(ctx context.Context, message Message) error
	ListMessages(ctx context.Context, conversationID string, query PageQuery) ([]Message, error)
	RevokeMessage(ctx context.Context, id string, content json.RawMessage, now time.Time) (Message, error)
}

type MessageSent struct {
	Message       MessageView
	MemberIDs     []string
	ExcludeConnID string
}

func (MessageSent) EventName() string { return "MessageSent" }

type MessageUpdated struct {
	Message   MessageView
	MemberIDs []string
}

func (MessageUpdated) EventName() string { return "MessageUpdated" }

type ReadCursorAdvanced struct {
	ConversationID, UserID string
	LastReadSeq            int64
	ExcludeConnID          string
}

func (ReadCursorAdvanced) EventName() string { return "ReadCursorAdvanced" }
