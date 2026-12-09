package wire

import (
	"encoding/json"
	"time"

	"demolark/internal/messaging/domain"
)

type UserSnapshot struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	AvatarURL   string `json:"avatar_url"`
}

func Snapshot(user *domain.UserProfile) *UserSnapshot {
	if user == nil {
		return nil
	}
	return &UserSnapshot{ID: user.ID, DisplayName: user.DisplayName, AvatarURL: user.AvatarURL}
}

type Message struct {
	ID             string          `json:"id"`
	ConversationID string          `json:"conversation_id"`
	Seq            int64           `json:"seq"`
	ClientMsgID    *string         `json:"client_msg_id"`
	SenderID       *string         `json:"sender_id"`
	Sender         *UserSnapshot   `json:"sender"`
	MsgType        string          `json:"msg_type"`
	Content        json.RawMessage `json:"content"`
	ReplyToMsgID   *string         `json:"reply_to_msg_id"`
	RevokedAt      *time.Time      `json:"revoked_at"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

func MessageDTO(m domain.MessageView) Message {
	var revokedAt *time.Time
	if m.RevokedAt != nil {
		utc := m.RevokedAt.UTC()
		revokedAt = &utc
	}
	return Message{
		ID: m.ID, ConversationID: m.ConversationID, Seq: m.Seq, ClientMsgID: m.ClientMsgID, SenderID: m.SenderID,
		Sender: Snapshot(m.Sender), MsgType: m.MsgType, Content: m.Content, ReplyToMsgID: m.ReplyToMsgID,
		RevokedAt: revokedAt, CreatedAt: m.CreatedAt.UTC(), UpdatedAt: m.UpdatedAt.UTC(),
	}
}

type SendMessage struct {
	ClientMsgID  string          `json:"client_msg_id"`
	MsgType      string          `json:"msg_type"`
	Content      json.RawMessage `json:"content"`
	ReplyToMsgID *string         `json:"reply_to_msg_id"`
}

type Envelope struct {
	Type    string `json:"type"`
	ReqID   string `json:"req_id,omitempty"`
	TS      int64  `json:"ts"`
	Payload any    `json:"payload"`
}
