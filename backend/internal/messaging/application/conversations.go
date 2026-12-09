package application

import (
	"context"

	"demolark/internal/messaging/domain"
	"demolark/internal/shared"
)

type Service struct {
	Conversations domain.ConversationRepository
	Messages      domain.MessageRepository
	Profiles      domain.UserProfileReader
	Presence      domain.PresenceReader
	Tx            shared.TxManager
	Clock         shared.Clock
	IDs           shared.IDGenerator
	Events        shared.EventBus
}

func (s *Service) CreateDM(ctx context.Context, actor, target string) (domain.ConversationSummary, error) {
	target, err := shared.NormalizeID(target)
	if err != nil {
		return domain.ConversationSummary{}, err
	}
	key, err := domain.BuildDirectKey(actor, target)
	if err != nil {
		return domain.ConversationSummary{}, err
	}
	profiles, err := s.Profiles.ReadProfiles(ctx, []string{target})
	if err != nil {
		return domain.ConversationSummary{}, err
	}
	peer, ok := profiles[target]
	if !ok {
		return domain.ConversationSummary{}, shared.NewError(shared.NotFound)
	}

	var result domain.ConversationSummary
	err = s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		conversation, err := s.Conversations.FindDirect(ctx, key)
		if shared.HasCode(err, shared.NotFound) {
			conversation, err = s.insertDM(ctx, actor, target)
		}
		if err != nil {
			return err
		}
		conversation, member, err := s.memberState(ctx, actor, conversation.ID)
		if err != nil {
			return err
		}
		result = domain.ConversationSummary{
			Conversation: conversation, LastReadSeq: member.LastReadSeq, UnreadCount: conversation.UnreadCount(member),
			PeerID: &target, Peer: &peer,
		}
		return nil
	})
	if err != nil {
		return domain.ConversationSummary{}, err
	}
	return result, nil
}

func (s *Service) insertDM(ctx context.Context, actor, target string) (domain.Conversation, error) {
	id, err := s.IDs.NewID()
	if err != nil {
		return domain.Conversation{}, err
	}
	now := s.Clock.Now()
	c, members, err := domain.NewDirectConversation(id, actor, target, now)
	if err != nil {
		return domain.Conversation{}, err
	}
	created, err := s.Conversations.CreateConversation(ctx, c)
	if err != nil {
		return domain.Conversation{}, err
	}
	if !created {
		// The partial unique index waited for the other creation to commit.
		return s.Conversations.FindDirect(ctx, *c.DirectKey)
	}
	if err := s.Conversations.AddMembers(ctx, id, members, now); err != nil {
		return domain.Conversation{}, err
	}
	return c, nil
}

func (s *Service) CreateGroup(ctx context.Context, actor, name string, userIDs []string) (domain.ConversationSummary, error) {
	ids, err := normalizeIDs(userIDs)
	if err != nil {
		return domain.ConversationSummary{}, err
	}
	id, err := s.IDs.NewID()
	if err != nil {
		return domain.ConversationSummary{}, err
	}
	now := s.Clock.Now()
	c, members, err := domain.NewGroupConversation(id, actor, name, ids, now)
	if err != nil {
		return domain.ConversationSummary{}, err
	}
	if err := s.checkUsers(ctx, members[1:]); err != nil {
		return domain.ConversationSummary{}, err
	}
	err = s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		created, err := s.Conversations.CreateConversation(ctx, c)
		if err != nil {
			return err
		}
		if !created {
			return shared.NewError(shared.InternalError)
		}
		return s.Conversations.AddMembers(ctx, id, members, now)
	})
	if err != nil {
		return domain.ConversationSummary{}, err
	}
	return domain.ConversationSummary{Conversation: c}, nil
}

func (s *Service) ListConversations(ctx context.Context, actor string) ([]domain.ConversationSummary, error) {
	items, err := s.Conversations.ListConversations(ctx, actor)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		if item.PeerID != nil {
			ids = append(ids, *item.PeerID)
		}
	}
	if len(ids) == 0 {
		return items, nil
	}
	profiles, err := s.Profiles.ReadProfiles(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if items[i].PeerID != nil {
			peer := profileFor(profiles, *items[i].PeerID)
			items[i].Peer = &peer
		}
	}
	return items, nil
}

func (s *Service) ListMembers(ctx context.Context, actor, conversationID string) ([]domain.MemberView, error) {
	c, _, err := s.memberState(ctx, actor, conversationID)
	if err != nil {
		return nil, err
	}
	members, err := s.Conversations.ListMembers(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	ids := memberIDs(members)
	profiles, err := s.Profiles.ReadProfiles(ctx, ids)
	if err != nil {
		return nil, err
	}
	var online map[string]bool
	if s.Presence != nil {
		online, err = s.Presence.OnlineUsers(ctx, ids)
		if err != nil {
			return nil, err
		}
	}
	items := make([]domain.MemberView, 0, len(members))
	for _, member := range members {
		items = append(items, domain.MemberView{Member: member, Profile: profileFor(profiles, member.UserID), Online: online[member.UserID]})
	}
	return items, nil
}

func (s *Service) Typing(ctx context.Context, actor, conversationID string) error {
	c, _, err := s.memberState(ctx, actor, conversationID)
	if err != nil {
		return err
	}
	members, err := s.Conversations.ListMembers(ctx, c.ID)
	if err != nil {
		return err
	}
	profiles, err := s.Profiles.ReadProfiles(ctx, []string{actor})
	if err != nil {
		return err
	}
	s.Events.Publish(ctx, domain.TypingStarted{
		ConversationID: c.ID, UserID: actor, DisplayName: profileFor(profiles, actor).DisplayName,
		MemberIDs: memberIDs(members), ExcludeConnID: domain.SourceConnID(ctx),
	})
	return nil
}

func (s *Service) InviteMembers(ctx context.Context, actor, conversationID string, userIDs []string) error {
	if len(userIDs) == 0 {
		return shared.NewError(shared.InvalidArgument)
	}
	ids, err := normalizeIDs(userIDs)
	if err != nil {
		return err
	}
	return s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		c, member, err := s.memberState(ctx, actor, conversationID)
		if err != nil {
			return err
		}
		members, err := c.InvitedMembers(member, ids)
		if err != nil {
			return err
		}
		if err := s.checkUsers(ctx, members); err != nil {
			return err
		}
		return s.Conversations.AddMembers(ctx, c.ID, members, s.Clock.Now())
	})
}

func (s *Service) memberState(ctx context.Context, actor, id string) (domain.Conversation, domain.Member, error) {
	id, err := shared.NormalizeID(id)
	if err != nil {
		return domain.Conversation{}, domain.Member{}, err
	}
	c, member, err := s.Conversations.MemberState(ctx, id, actor)
	if err != nil {
		return domain.Conversation{}, domain.Member{}, err
	}
	return c, member, c.RequireMember(member)
}

func (s *Service) checkUsers(ctx context.Context, members []domain.Member) error {
	if len(members) == 0 {
		return nil
	}
	profiles, err := s.Profiles.ReadProfiles(ctx, memberIDs(members))
	if err != nil {
		return err
	}
	for _, member := range members {
		if _, ok := profiles[member.UserID]; !ok {
			return shared.NewError(shared.InvalidArgument)
		}
	}
	return nil
}

func memberIDs(members []domain.Member) []string {
	ids := make([]string, 0, len(members))
	for _, member := range members {
		ids = append(ids, member.UserID)
	}
	return ids
}

func normalizeIDs(values []string) ([]string, error) {
	ids := make([]string, 0, len(values))
	for _, value := range values {
		id, err := shared.NormalizeID(value)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func profileFor(profiles map[string]domain.UserProfile, id string) domain.UserProfile {
	if profile, ok := profiles[id]; ok {
		return profile
	}
	return domain.UserProfile{ID: id}
}
