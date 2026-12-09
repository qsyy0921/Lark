package config

import (
	"testing"
	"time"
)

func TestLoadDevelopmentDefaults(t *testing.T) {
	for _, key := range []string{"APP_ENV", "GIN_MODE", "APP_ADDR", "JWT_SECRET", "WS_TICKET_TTL"} {
		t.Setenv(key, "")
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AppAddr != ":8810" || len(cfg.JWTSecret) < 32 || cfg.WSTicketTTL != 30*time.Second {
		t.Fatal("unexpected development defaults")
	}
}

func TestLoadProductionRequiresSecret(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("JWT_SECRET", "")
	if _, err := Load(); err == nil {
		t.Fatal("accepted default JWT secret in production")
	}
}
