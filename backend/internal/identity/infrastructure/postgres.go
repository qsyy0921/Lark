package infrastructure

import (
	"context"
	"errors"
	"strings"
	"time"

	"demolark/internal/identity/domain"
	"demolark/internal/platform/postgres"
	"demolark/internal/shared"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresRepository struct{ Pool *pgxpool.Pool }

func (r PostgresRepository) CreateUser(ctx context.Context, user domain.User) error {
	_, err := postgres.Connection(ctx, r.Pool).Exec(ctx, `
		INSERT INTO users (id, username, email, display_name, avatar_url, password_hash, created_at, updated_at)
		VALUES ($1::text::uuid, $2, $3, $4, $5, $6, $7, $7)`,
		user.ID, user.Username, user.Email, user.DisplayName, user.AvatarURL, user.PasswordHash, user.CreatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" &&
		(pgErr.ConstraintName == "uk_users_username_lower" || pgErr.ConstraintName == "uk_users_email_lower") {
		return shared.NewError(shared.Conflict)
	}
	return err
}

func (r PostgresRepository) FindByAccount(ctx context.Context, account string) (domain.User, error) {
	row := postgres.Connection(ctx, r.Pool).QueryRow(ctx, `
		SELECT id::text, username, email, display_name, avatar_url, status='active', password_hash, created_at
		FROM users WHERE lower(username)=lower($1) OR lower(email)=lower($1)
		ORDER BY (lower(username)=lower($1)) DESC LIMIT 1`, account)
	return scanUser(row)
}

func scanUser(row pgx.Row) (domain.User, error) {
	var u domain.User
	err := row.Scan(&u.ID, &u.Username, &u.Email, &u.DisplayName, &u.AvatarURL, &u.Active, &u.PasswordHash, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, shared.NewError(shared.NotFound)
	}
	return u, err
}

func (r PostgresRepository) FindProfiles(ctx context.Context, ids []string) (map[string]domain.Profile, error) {
	profiles := make(map[string]domain.Profile, len(ids))
	if len(ids) == 0 {
		return profiles, nil
	}
	rows, err := postgres.Connection(ctx, r.Pool).Query(ctx, `
		SELECT id::text, username, email, display_name, avatar_url, status='active'
		FROM users WHERE id=ANY($1::text[]::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		profile, err := scanProfile(rows)
		if err != nil {
			return nil, err
		}
		profiles[profile.ID] = profile
	}
	return profiles, rows.Err()
}

var escapeLike = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

func (r PostgresRepository) SearchUsers(ctx context.Context, query string) ([]domain.Profile, error) {
	pattern := "%" + escapeLike.Replace(query) + "%"
	rows, err := postgres.Connection(ctx, r.Pool).Query(ctx, `
		SELECT id::text, username, email, display_name, avatar_url, status='active'
		FROM users WHERE status='active' AND
		(username ILIKE $1 OR display_name ILIKE $1 OR email ILIKE $1)
		ORDER BY lower(username), id LIMIT 30`, pattern)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Profile, error) { return scanProfile(row) })
}

func scanProfile(row pgx.Row) (domain.Profile, error) {
	var p domain.Profile
	err := row.Scan(&p.ID, &p.Username, &p.Email, &p.DisplayName, &p.AvatarURL, &p.Active)
	return p, err
}

func (r PostgresRepository) SaveSession(ctx context.Context, s domain.RefreshSession) error {
	_, err := postgres.Connection(ctx, r.Pool).Exec(ctx, `
		INSERT INTO refresh_tokens (id, user_id, token_hash, device_info, expires_at, created_at)
		VALUES ($1::text::uuid, $2::text::uuid, $3, $4, $5, $6)`,
		s.ID, s.UserID, s.TokenHash, s.DeviceInfo, s.ExpiresAt, s.CreatedAt)
	return err
}

func (r PostgresRepository) ConsumeSession(ctx context.Context, hash string, now time.Time) (domain.RefreshSession, error) {
	var session domain.RefreshSession
	err := postgres.Connection(ctx, r.Pool).QueryRow(ctx, `
		UPDATE refresh_tokens r SET revoked_at=$2
		FROM users u
		WHERE r.token_hash=$1 AND r.revoked_at IS NULL AND r.expires_at>$2
		  AND u.id=r.user_id AND u.status='active'
		RETURNING r.id::text, r.user_id::text, r.device_info, r.expires_at, r.created_at, r.revoked_at`,
		hash, now).Scan(&session.ID, &session.UserID, &session.DeviceInfo, &session.ExpiresAt, &session.CreatedAt, &session.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.RefreshSession{}, shared.NewError(shared.Unauthorized)
	}
	session.TokenHash = hash
	return session, err
}

func (r PostgresRepository) RevokeSession(ctx context.Context, id, hash string, now time.Time) error {
	result, err := postgres.Connection(ctx, r.Pool).Exec(ctx, `
		UPDATE refresh_tokens SET revoked_at=COALESCE(revoked_at, $3)
		WHERE user_id=$1::text::uuid AND token_hash=$2`, id, hash, now)
	if err == nil && result.RowsAffected() == 0 {
		return shared.NewError(shared.Unauthorized)
	}
	return err
}
