package infrastructure

import (
	"testing"
	"time"

	"demolark/internal/shared"
)

func TestBcryptPassword(t *testing.T) {
	hasher := BcryptPasswords{}
	hash, err := hasher.Hash("passw0rd")
	if err != nil || hash == "passw0rd" {
		t.Fatalf("failed to hash password: %v", err)
	}
	if !hasher.Matches(hash, "passw0rd") || hasher.Matches(hash, "incorrect") {
		t.Fatal("incorrect password comparison")
	}
}

func TestAccessTokenExpirationAndSignature(t *testing.T) {
	now := time.Unix(1000, 0).UTC()
	tokens := JWTAccessTokens{Secret: []byte("test-secret-32-bytes-at-least-long")}
	id := "0195a200-7a1c-7000-8000-000000000001"
	token, err := tokens.Issue(id, now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := tokens.Verify(token, now); err != nil || got != id {
		t.Fatalf("subject=%q, error=%v", got, err)
	}
	if _, err := tokens.Verify(token, now.Add(time.Minute)); !shared.HasCode(err, shared.TokenExpired) {
		t.Fatalf("expired token: %v", err)
	}
	tokens.Secret = []byte("alternate-test-secret-32-bytes-long")
	if _, err := tokens.Verify(token, now); !shared.HasCode(err, shared.Unauthorized) {
		t.Fatalf("wrong signature: %v", err)
	}
}
