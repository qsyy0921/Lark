package infrastructure

import (
	"errors"
	"time"

	"demolark/internal/shared"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

type BcryptPasswords struct{}

func (BcryptPasswords) Hash(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(hash), err
}

func (BcryptPasswords) Matches(hash, password string) bool {
	if len(password) > 72 {
		return false
	}
	if hash == "" {
		// Perform a comparison at the usual cost for an unknown account.
		const dummyHash = "$2a$10$XajjQvNhvvRt5GSeFk1xFeyqRrsxkhBkUiQeg0dt.wU1qD4aFDcga"
		_ = bcrypt.CompareHashAndPassword([]byte(dummyHash), []byte(password))
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

type JWTAccessTokens struct{ Secret []byte }

const tokenIssuer = "demolark"

func (t JWTAccessTokens) Issue(userID string, issuedAt, expiresAt time.Time) (string, error) {
	id, err := (shared.UUIDv7Generator{}).NewID()
	if err != nil {
		return "", err
	}
	claims := jwt.RegisteredClaims{
		ID: id, Subject: userID, Issuer: tokenIssuer,
		IssuedAt: jwt.NewNumericDate(issuedAt), ExpiresAt: jwt.NewNumericDate(expiresAt),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(t.Secret)
}

func (t JWTAccessTokens) Verify(value string, now time.Time) (string, error) {
	claims := &jwt.RegisteredClaims{}
	token, err := jwt.ParseWithClaims(value, claims, func(*jwt.Token) (any, error) {
		return t.Secret, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(tokenIssuer), jwt.WithExpirationRequired(), jwt.WithTimeFunc(func() time.Time { return now }))
	if errors.Is(err, jwt.ErrTokenExpired) {
		return "", shared.NewError(shared.TokenExpired)
	}
	if err != nil || !token.Valid {
		return "", shared.NewError(shared.Unauthorized)
	}
	id, err := shared.NormalizeID(claims.Subject)
	if err != nil {
		return "", shared.NewError(shared.Unauthorized)
	}
	return id, nil
}
