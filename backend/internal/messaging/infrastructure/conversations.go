package infrastructure

import (
	"context"
	"errors"
	"time"

	"demolark/internal/messaging/domain"
	"demolark/internal/platform/postgres"
	"demolark/internal/shared"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresRepository struct{ Pool *pgxpool.Pool }

func (r PostgresRepository) MemberState(ctx context.Context, conversationID, userID string) (domain.Conversation, domain.Member, error) {
	var c domain.Conversation
	m := domain.Member{UserID: userID}
	err := postgres.Connection(ctx, r.Pool).QueryRow(ctx, `
		SELECT c.id::text, c.type, c.name, c.avatar_url, c.owner_id::text, c.direct_key,
		       c.last_seq, c.last_msg_preview, c.last_message_at, m.role, m.last_read_seq
		FROM conversation_members m JOIN conversations c ON c.id=m.conversation_id
		WHERE m.conversation_id=$1::text::uuid AND m.user_id=$2::text::uuid`,
		conversationID, userID).Scan(&c.ID, &c.Type, &c.Name, &c.AvatarURL, &c.OwnerID, &c.DirectKey,
		&c.LastSeq, &c.LastMsgPreview, &c.LastMessageAt, &m.Role, &m.LastReadSeq)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Conversation{}, domain.Member{}, shared.NewError(shared.ConversationForbidden)
	}
	return c, m, err
}

func (r PostgresRepository) FindDirect(ctx context.Context, key string) (domain.Conversation, error) {
	var c domain.Conversation
	err := postgres.Connection(ctx, r.Pool).QueryRow(ctx, `
		SELECT id::text, type, name, avatar_url, owner_id::text, direct_key, last_seq, last_msg_preview, last_message_at
		FROM conversations WHERE direct_key=$1`, key).
		Scan(&c.ID, &c.Type, &c.Name, &c.AvatarURL, &c.OwnerID, &c.DirectKey, &c.LastSeq, &c.LastMsgPreview, &c.LastMessageAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Conversation{}, shared.NewError(shared.NotFound)
	}
	return c, err
}

func (r PostgresRepository) CreateConversation(ctx context.Context, c domain.Conversation) (bool, error) {
	result, err := postgres.Connection(ctx, r.Pool).Exec(ctx, `
		INSERT INTO conversations (id, type, name, avatar_url, owner_id, direct_key, last_message_at, created_at, updated_at)
		VALUES ($1::text::uuid, $2, $3, $4, $5::text::uuid, $6, $7, $7, $7)
		ON CONFLICT (direct_key) WHERE direct_key IS NOT NULL DO NOTHING`,
		c.ID, c.Type, c.Name, c.AvatarURL, c.OwnerID, c.DirectKey, c.LastMessageAt)
	return result.RowsAffected() == 1, err
}

func (r PostgresRepository) AddMembers(ctx context.Context, conversationID string, members []domain.Member, now time.Time) error {
	if len(members) == 0 {
		return nil
	}
	ids, roles := make([]string, 0, len(members)), make([]string, 0, len(members))
	for _, member := range members {
		ids = append(ids, member.UserID)
		roles = append(roles, member.Role)
	}
	_, err := postgres.Connection(ctx, r.Pool).Exec(ctx, `
		INSERT INTO conversation_members (conversation_id, user_id, role, joined_at, updated_at)
		SELECT $1::text::uuid, v.user_id::uuid, v.role, $4::timestamptz, $4::timestamptz
		FROM unnest($2::text[], $3::text[]) AS v(user_id, role)
		ORDER BY v.user_id
		ON CONFLICT (conversation_id, user_id) DO NOTHING`, conversationID, ids, roles, now)
	return err
}

func (r PostgresRepository) ListConversations(ctx context.Context, userID string) ([]domain.ConversationSummary, error) {
	rows, err := postgres.Connection(ctx, r.Pool).Query(ctx, `
		SELECT c.id::text, c.type, c.name, c.avatar_url, c.owner_id::text, c.direct_key,
		       c.last_seq, c.last_msg_preview, c.last_message_at, m.last_read_seq,
		       GREATEST(0, c.last_seq-m.last_read_seq), peer.user_id::text
		FROM conversation_members m JOIN conversations c ON c.id=m.conversation_id
		LEFT JOIN LATERAL (
		  SELECT p.user_id FROM conversation_members p
		  WHERE c.type='dm' AND p.conversation_id=c.id AND p.user_id<>m.user_id
		  ORDER BY p.user_id LIMIT 1
		) peer ON true
		WHERE m.user_id=$1::text::uuid
		ORDER BY m.pinned DESC, c.last_message_at DESC, c.id DESC`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.ConversationSummary, error) {
		var c domain.ConversationSummary
		err := row.Scan(&c.ID, &c.Type, &c.Name, &c.AvatarURL, &c.OwnerID, &c.DirectKey, &c.LastSeq,
			&c.LastMsgPreview, &c.LastMessageAt, &c.LastReadSeq, &c.UnreadCount, &c.PeerID)
		return c, err
	})
}

func (r PostgresRepository) ListMembers(ctx context.Context, conversationID string) ([]domain.Member, error) {
	rows, err := postgres.Connection(ctx, r.Pool).Query(ctx, `
		SELECT user_id::text, role, last_read_seq FROM conversation_members
		WHERE conversation_id=$1::text::uuid ORDER BY joined_at, user_id`, conversationID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Member, error) {
		var member domain.Member
		err := row.Scan(&member.UserID, &member.Role, &member.LastReadSeq)
		return member, err
	})
}

func (r PostgresRepository) NextSequence(ctx context.Context, conversationID, preview string, now time.Time) (int64, error) {
	var seq int64
	err := postgres.Connection(ctx, r.Pool).QueryRow(ctx, `
		UPDATE conversations SET last_seq=last_seq+1, last_msg_preview=$2,
		    last_message_at=GREATEST(last_message_at, $3), updated_at=GREATEST(updated_at, $3)
		WHERE id=$1::text::uuid RETURNING last_seq`, conversationID, preview, now).Scan(&seq)
	return seq, err
}

func (r PostgresRepository) AdvanceRead(ctx context.Context, conversationID, userID string, seq int64, now time.Time) (bool, error) {
	result, err := postgres.Connection(ctx, r.Pool).Exec(ctx, `
		UPDATE conversation_members
		SET last_read_seq=GREATEST(last_read_seq, $3), updated_at=GREATEST(updated_at, $4)
		WHERE conversation_id=$1::text::uuid AND user_id=$2::text::uuid AND last_read_seq<$3`,
		conversationID, userID, seq, now)
	return result.RowsAffected() == 1, err
}

func (r PostgresRepository) LockConversation(ctx context.Context, conversationID string) error {
	var id string
	return postgres.Connection(ctx, r.Pool).QueryRow(ctx, `
		SELECT id::text FROM conversations WHERE id=$1::text::uuid FOR NO KEY UPDATE`, conversationID).Scan(&id)
}

func (r PostgresRepository) ReplaceLastPreview(ctx context.Context, conversationID string, seq int64, preview string, now time.Time) error {
	_, err := postgres.Connection(ctx, r.Pool).Exec(ctx, `
		UPDATE conversations SET last_msg_preview=$3, updated_at=GREATEST(updated_at, $4)
		WHERE id=$1::text::uuid AND last_seq=$2`, conversationID, seq, preview, now)
	return err
}
