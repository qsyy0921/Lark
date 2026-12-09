package application

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"

	"demolark/internal/identity/domain"
	"demolark/internal/shared"
)

type Service struct {
	Users                            domain.UserRepository
	Sessions                         domain.SessionRepository
	Tickets                          domain.TicketStore
	Passwords                        domain.PasswordHasher
	Access                           domain.AccessTokens
	Tx                               shared.TxManager
	Clock                            shared.Clock
	IDs                              shared.IDGenerator
	AccessTTL, RefreshTTL, TicketTTL time.Duration
}

type RegisterInput struct{ Username, Email, DisplayName, Password string }
type LoginInput struct{ Account, Password, DeviceInfo string }

type AuthResult struct {
	User domain.Profile
	domain.TokenPair
}

func (s *Service) Register(ctx context.Context, input RegisterInput) (AuthResult, error) {
	input.Email = strings.TrimSpace(input.Email)
	input.DisplayName = strings.TrimSpace(input.DisplayName)
	if err := domain.ValidateRegistration(input.Username, input.Email, input.DisplayName, input.Password); err != nil {
		return AuthResult{}, err
	}
	hash, err := s.Passwords.Hash(input.Password)
	if err != nil {
		return AuthResult{}, err
	}
	id, err := s.IDs.NewID()
	if err != nil {
		return AuthResult{}, err
	}
	now := s.Clock.Now()
	profile := domain.Profile{ID: id, Username: input.Username, Email: input.Email, DisplayName: input.DisplayName, Active: true}
	user := domain.User{Profile: profile, PasswordHash: hash, CreatedAt: now}
	var pair domain.TokenPair
	err = s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.Users.CreateUser(ctx, user); err != nil {
			return err
		}
		pair, err = s.issuePair(ctx, id, "", now)
		return err
	})
	if err != nil {
		return AuthResult{}, err
	}
	return AuthResult{User: profile, TokenPair: pair}, nil
}

func (s *Service) Login(ctx context.Context, input LoginInput) (AuthResult, error) {
	input.Account = strings.TrimSpace(input.Account)
	if !domain.ValidText(input.DeviceInfo, 255) {
		return AuthResult{}, shared.NewError(shared.InvalidArgument)
	}
	if input.Account == "" || !domain.ValidText(input.Account, 255) || len(input.Password) > 72 {
		return AuthResult{}, shared.NewError(shared.Unauthorized)
	}
	user, err := s.Users.FindByAccount(ctx, input.Account)
	if err != nil && !shared.HasCode(err, shared.NotFound) {
		return AuthResult{}, err
	}
	if !s.Passwords.Matches(user.PasswordHash, input.Password) || !user.Active || err != nil {
		return AuthResult{}, shared.NewError(shared.Unauthorized)
	}
	pair, err := s.issuePair(ctx, user.ID, input.DeviceInfo, s.Clock.Now())
	if err != nil {
		return AuthResult{}, err
	}
	return AuthResult{User: user.Profile, TokenPair: pair}, nil
}

func (s *Service) Refresh(ctx context.Context, token string) (domain.TokenPair, error) {
	if token == "" {
		return domain.TokenPair{}, shared.NewError(shared.Unauthorized)
	}
	var pair domain.TokenPair
	now := s.Clock.Now()
	err := s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		session, err := s.Sessions.ConsumeSession(ctx, hashToken(token), now)
		if err != nil {
			return err
		}
		pair, err = s.issuePair(ctx, session.UserID, session.DeviceInfo, now)
		return err
	})
	if err != nil {
		return domain.TokenPair{}, err
	}
	return pair, nil
}

func (s *Service) Logout(ctx context.Context, userID, token string) error {
	if token == "" {
		return shared.NewError(shared.InvalidArgument)
	}
	return s.Sessions.RevokeSession(ctx, userID, hashToken(token), s.Clock.Now())
}

func (s *Service) Authenticate(ctx context.Context, token string) (string, error) {
	userID, err := s.Access.Verify(token, s.Clock.Now())
	if err != nil {
		return "", err
	}
	if _, err := s.GetProfile(ctx, userID); err != nil {
		return "", err
	}
	return userID, nil
}

func (s *Service) GetProfile(ctx context.Context, id string) (domain.Profile, error) {
	profiles, err := s.Users.FindProfiles(ctx, []string{id})
	if err != nil {
		return domain.Profile{}, err
	}
	if profile := profiles[id]; profile.Active {
		return profile, nil
	}
	return domain.Profile{}, shared.NewError(shared.Unauthorized)
}

func (s *Service) FindProfiles(ctx context.Context, ids []string) (map[string]domain.Profile, error) {
	return s.Users.FindProfiles(ctx, ids)
}

func (s *Service) SearchUsers(ctx context.Context, query string) ([]domain.Profile, error) {
	query = strings.TrimSpace(query)
	if !domain.ValidText(query, 255) {
		return nil, shared.NewError(shared.InvalidArgument)
	}
	return s.Users.SearchUsers(ctx, query)
}

func (s *Service) IssueTicket(ctx context.Context, userID string) (ticket string, expiresIn int64, err error) {
	ticket = randomToken()
	if err := s.Tickets.SaveTicket(ctx, ticket, userID, s.TicketTTL); err != nil {
		return "", 0, err
	}
	return ticket, int64(s.TicketTTL / time.Second), nil
}

func (s *Service) ConsumeTicket(ctx context.Context, ticket string) (string, error) {
	if len(ticket) != base64.RawURLEncoding.EncodedLen(32) {
		return "", shared.NewError(shared.Unauthorized)
	}
	return s.Tickets.ConsumeTicket(ctx, ticket)
}

func (s *Service) issuePair(ctx context.Context, userID, device string, now time.Time) (domain.TokenPair, error) {
	id, err := s.IDs.NewID()
	if err != nil {
		return domain.TokenPair{}, err
	}
	access, err := s.Access.Issue(userID, now, now.Add(s.AccessTTL))
	if err != nil {
		return domain.TokenPair{}, err
	}
	refresh := randomToken()
	session := domain.RefreshSession{
		ID: id, UserID: userID, TokenHash: hashToken(refresh), DeviceInfo: device,
		CreatedAt: now, ExpiresAt: now.Add(s.RefreshTTL),
	}
	if err := s.Sessions.SaveSession(ctx, session); err != nil {
		return domain.TokenPair{}, err
	}
	return domain.TokenPair{AccessToken: access, RefreshToken: refresh}, nil
}

func randomToken() string {
	var entropy [32]byte
	rand.Read(entropy[:])
	return base64.RawURLEncoding.EncodeToString(entropy[:])
}

func hashToken(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}
