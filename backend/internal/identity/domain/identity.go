package domain

import (
	"context"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"demolark/internal/shared"
)

type Profile struct {
	ID, Username, Email, DisplayName, AvatarURL string
	Active                                      bool
}

type User struct {
	Profile
	PasswordHash string `json:"-"`
	CreatedAt    time.Time
}

type TokenPair struct {
	AccessToken, RefreshToken string
}

type RefreshSession struct {
	ID, UserID, TokenHash, DeviceInfo string
	CreatedAt, ExpiresAt              time.Time
	RevokedAt                         *time.Time
}

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,64}$`)

func ValidateRegistration(username, email, displayName, password string) error {
	address, err := mail.ParseAddress(email)
	if !usernamePattern.MatchString(username) || !ValidText(email, 255) ||
		err != nil || address.Address != email || address.Name != "" || !strings.Contains(email, "@") ||
		displayName == "" || !ValidText(displayName, 100) ||
		utf8.RuneCountInString(password) < 8 || len(password) > 72 {
		return shared.NewError(shared.InvalidArgument)
	}
	return nil
}

func ValidText(value string, maxLength int) bool {
	return utf8.ValidString(value) && !strings.ContainsRune(value, 0) && utf8.RuneCountInString(value) <= maxLength
}

type UserRepository interface {
	CreateUser(ctx context.Context, user User) error
	FindByAccount(ctx context.Context, account string) (User, error)
	FindProfiles(ctx context.Context, ids []string) (map[string]Profile, error)
	SearchUsers(ctx context.Context, query string) ([]Profile, error)
}

type SessionRepository interface {
	SaveSession(ctx context.Context, session RefreshSession) error
	// ConsumeSession atomically revokes and returns an unexpired session for an active user.
	ConsumeSession(ctx context.Context, tokenHash string, now time.Time) (RefreshSession, error)
	RevokeSession(ctx context.Context, userID, tokenHash string, now time.Time) error
}

type TicketStore interface {
	SaveTicket(ctx context.Context, ticket, userID string, ttl time.Duration) error
	ConsumeTicket(ctx context.Context, ticket string) (string, error)
}

type PasswordHasher interface {
	Hash(password string) (string, error)
	Matches(hash, password string) bool
}

type AccessTokens interface {
	Issue(userID string, issuedAt, expiresAt time.Time) (string, error)
	Verify(token string, now time.Time) (string, error)
}
