package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"demolark/internal/messaging/domain"
	"demolark/internal/platform/postgres"
	"demolark/internal/shared"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func (r PostgresRepository) FindMessage(ctx context.Context, id string) (domain.Message, error) {
	return scanMessage(postgres.Connection(ctx, r.Pool).QueryRow(ctx, `
		SELECT id::text, conversation_id::text, seq, client_msg_id, sender_id::text, msg_type, content,
		       reply_to_msg_id::text, revoked_at, created_at, updated_at
		FROM messages WHERE id=$1::text::uuid`, id))
}

func (r PostgresRepository) FindByClient(ctx context.Context, conversationID, senderID, clientID string) (domain.Message, error) {
	return scanMessage(postgres.Connection(ctx, r.Pool).QueryRow(ctx, `
		SELECT id::text, conversation_id::text, seq, client_msg_id, sender_id::text, msg_type, content,
		       reply_to_msg_id::text, revoked_at, created_at, updated_at
		FROM messages WHERE conversation_id=$1::text::uuid AND sender_id=$2::text::uuid AND client_msg_id=$3`,
		conversationID, senderID, clientID))
}

func (r PostgresRepository) InsertMessage(ctx context.Context, m domain.Message) error {
	_, err := postgres.Connection(ctx, r.Pool).Exec(ctx, `
		INSERT INTO messages (id, conversation_id, seq, client_msg_id, sender_id, msg_type, content,
		                      reply_to_msg_id, created_at, updated_at)
		VALUES ($1::text::uuid, $2::text::uuid, $3, $4, $5::text::uuid, $6, $7, $8::text::uuid, $9, $9)`,
		m.ID, m.ConversationID, m.Seq, m.ClientMsgID, m.SenderID, m.MsgType, m.Content, m.ReplyToMsgID, m.CreatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if pgErr.Code == "23505" && pgErr.ConstraintName == "uk_messages_client_dedup" {
			return domain.ErrDuplicateMessage
		}
		// JSONB rejects values such as unsupported Unicode escapes and out-of-range numbers.
		if pgErr.Code == "22P05" || pgErr.Code == "22P02" || pgErr.Code == "22003" {
			return shared.NewError(shared.InvalidArgument)
		}
	}
	return err
}

func (r PostgresRepository) ListMessages(ctx context.Context, conversationID string, page domain.PageQuery) ([]domain.Message, error) {
	db := postgres.Connection(ctx, r.Pool)
	var rows pgx.Rows
	var err error
	switch {
	case page.After != nil:
		rows, err = db.Query(ctx, `
			SELECT id::text, conversation_id::text, seq, client_msg_id, sender_id::text, msg_type, content,
			       reply_to_msg_id::text, revoked_at, created_at, updated_at
			FROM messages WHERE conversation_id=$1::text::uuid AND seq>$2 ORDER BY seq ASC LIMIT $3`,
			conversationID, *page.After, page.Limit)
	case page.Before != nil:
		rows, err = db.Query(ctx, `
			SELECT id::text, conversation_id::text, seq, client_msg_id, sender_id::text, msg_type, content,
			       reply_to_msg_id::text, revoked_at, created_at, updated_at
			FROM messages WHERE conversation_id=$1::text::uuid AND seq<$2 ORDER BY seq DESC LIMIT $3`,
			conversationID, *page.Before, page.Limit)
	default:
		rows, err = db.Query(ctx, `
			SELECT id::text, conversation_id::text, seq, client_msg_id, sender_id::text, msg_type, content,
			       reply_to_msg_id::text, revoked_at, created_at, updated_at
			FROM messages WHERE conversation_id=$1::text::uuid ORDER BY seq DESC LIMIT $2`,
			conversationID, page.Limit)
	}
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Message, error) { return scanMessage(row) })
}

func (r PostgresRepository) RevokeMessage(ctx context.Context, id string, content json.RawMessage, now time.Time) (domain.Message, error) {
	return scanMessage(postgres.Connection(ctx, r.Pool).QueryRow(ctx, `
		UPDATE messages SET revoked_at=$3, content=$2, updated_at=GREATEST(updated_at, $3)
		WHERE id=$1::text::uuid AND revoked_at IS NULL
		RETURNING id::text, conversation_id::text, seq, client_msg_id, sender_id::text, msg_type, content,
		          reply_to_msg_id::text, revoked_at, created_at, updated_at`, id, content, now))
}

func scanMessage(row pgx.Row) (domain.Message, error) {
	var m domain.Message
	err := row.Scan(&m.ID, &m.ConversationID, &m.Seq, &m.ClientMsgID, &m.SenderID, &m.MsgType, &m.Content,
		&m.ReplyToMsgID, &m.RevokedAt, &m.CreatedAt, &m.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Message{}, shared.NewError(shared.NotFound)
	}
	return m, err
}
