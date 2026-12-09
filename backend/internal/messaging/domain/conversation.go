package domain

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"demolark/internal/shared"
)

const (
	TypeDM     = "dm"
	TypeGroup  = "group"
	RoleOwner  = "owner"
	RoleAdmin  = "admin"
	RoleMember = "member"
)

type Conversation struct {
	ID, Type, Name, AvatarURL string
	OwnerID, DirectKey        *string
	LastSeq                   int64
	LastMsgPreview            string
	LastMessageAt             time.Time
}

type Member struct {
	UserID, Role string
	LastReadSeq  int64
}

type UserProfile struct {
	ID, DisplayName, AvatarURL string
}

type ConversationSummary struct {
	Conversation
	LastReadSeq, UnreadCount int64
	PeerID                   *string
	Peer                     *UserProfile
}

type MemberView struct {
	Member
	Profile UserProfile
	Online  bool
}

type PresenceReader interface {
	OnlineUsers(ctx context.Context, userIDs []string) (map[string]bool, error)
}

type PresenceWriter interface {
	Touch(ctx context.Context, userID, connID string) error
	Remove(ctx context.Context, userID, connID string) error
}

func BuildDirectKey(userA, userB string) (string, error) {
	if userA == "" || userB == "" || userA == userB || strings.Contains(userA, ":") || strings.Contains(userB, ":") {
		return "", shared.NewError(shared.InvalidArgument)
	}
	if userA > userB {
		userA, userB = userB, userA
	}
	return userA + ":" + userB, nil
}

func NewDirectConversation(id, actor, peer string, now time.Time) (Conversation, []Member, error) {
	key, err := BuildDirectKey(actor, peer)
	if err != nil {
		return Conversation{}, nil, err
	}
	c := Conversation{ID: id, Type: TypeDM, DirectKey: &key, LastMessageAt: now}
	return c, []Member{{UserID: actor, Role: RoleMember}, {UserID: peer, Role: RoleMember}}, nil
}

func NewGroupConversation(id, owner, name string, userIDs []string, now time.Time) (Conversation, []Member, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 128 || strings.ContainsRune(name, 0) {
		return Conversation{}, nil, shared.NewError(shared.InvalidArgument)
	}
	c := Conversation{ID: id, Type: TypeGroup, Name: name, OwnerID: &owner, LastMessageAt: now}
	ownerMember := Member{UserID: owner, Role: RoleOwner}
	members, err := c.InvitedMembers(ownerMember, userIDs)
	if err != nil {
		return Conversation{}, nil, err
	}
	return c, append([]Member{ownerMember}, members...), nil
}

func (c Conversation) RequireMember(member Member) error {
	if member.UserID == "" || (member.Role != RoleOwner && member.Role != RoleAdmin && member.Role != RoleMember) {
		return shared.NewError(shared.ConversationForbidden)
	}
	return nil
}

func (c Conversation) InvitedMembers(actor Member, userIDs []string) ([]Member, error) {
	if err := c.RequireMember(actor); err != nil {
		return nil, err
	}
	if c.Type != TypeGroup {
		return nil, shared.NewError(shared.InvalidArgument)
	}
	members := make([]Member, 0, len(userIDs))
	seen := map[string]bool{actor.UserID: true}
	for _, id := range userIDs {
		if !seen[id] {
			members = append(members, Member{UserID: id, Role: RoleMember})
			seen[id] = true
		}
	}
	return members, nil
}

func (c Conversation) UnreadCount(member Member) int64 {
	return max(0, c.LastSeq-member.LastReadSeq)
}

func (c Conversation) CanAdvanceRead(member Member, seq int64) (bool, error) {
	if err := c.RequireMember(member); err != nil {
		return false, err
	}
	if seq < 0 || seq > c.LastSeq {
		return false, shared.NewError(shared.InvalidArgument)
	}
	return seq > member.LastReadSeq, nil
}

type ConversationRepository interface {
	MemberState(ctx context.Context, conversationID, userID string) (Conversation, Member, error)
	FindDirect(ctx context.Context, directKey string) (Conversation, error)
	CreateConversation(ctx context.Context, conversation Conversation) (created bool, err error)
	AddMembers(ctx context.Context, conversationID string, members []Member, now time.Time) error
	ListConversations(ctx context.Context, userID string) ([]ConversationSummary, error)
	ListMembers(ctx context.Context, conversationID string) ([]Member, error)
	NextSequence(ctx context.Context, conversationID, preview string, now time.Time) (int64, error)
	AdvanceRead(ctx context.Context, conversationID, userID string, seq int64, now time.Time) (advanced bool, err error)
	LockConversation(ctx context.Context, conversationID string) error
	ReplaceLastPreview(ctx context.Context, conversationID string, seq int64, preview string, now time.Time) error
}

type UserProfileReader interface {
	ReadProfiles(ctx context.Context, ids []string) (map[string]UserProfile, error)
}
