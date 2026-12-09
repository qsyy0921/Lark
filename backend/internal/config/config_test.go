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

func TestLoadRealtimeDefaultsAndOverrides(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("GIN_MODE", "")
	t.Setenv("JWT_SECRET", "")
	for _, key := range []string{"REDIS_DISPATCH_CHANNEL", "WS_HEARTBEAT_TIMEOUT", "WS_WRITE_TIMEOUT", "WS_SEND_BUFFER", "PRESENCE_TTL", "WS_ALLOWED_ORIGINS"} {
		t.Setenv(key, "")
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RedisDispatchChannel != "im:cluster:dispatch" || cfg.WSHeartbeatTimeout != time.Minute ||
		cfg.WSWriteTimeout != 10*time.Second || cfg.WSSendBuffer != 64 ||
		cfg.PresenceTTL != 75*time.Second || len(cfg.WSAllowedOrigins) != 0 {
		t.Fatal("incorrect realtime defaults")
	}
	t.Setenv("REDIS_DISPATCH_CHANNEL", "test:dispatch")
	t.Setenv("WS_HEARTBEAT_TIMEOUT", "30s")
	t.Setenv("WS_WRITE_TIMEOUT", "2s")
	t.Setenv("WS_SEND_BUFFER", "8")
	t.Setenv("PRESENCE_TTL", "45s")
	t.Setenv("WS_ALLOWED_ORIGINS", " https://chat.example.test , ,http://localhost:5173")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RedisDispatchChannel != "test:dispatch" || cfg.WSHeartbeatTimeout != 30*time.Second ||
		cfg.WSWriteTimeout != 2*time.Second || cfg.WSSendBuffer != 8 || cfg.PresenceTTL != 45*time.Second ||
		len(cfg.WSAllowedOrigins) != 2 || cfg.WSAllowedOrigins[0] != "https://chat.example.test" ||
		cfg.WSAllowedOrigins[1] != "http://localhost:5173" {
		t.Fatal("incorrect realtime environment overrides")
	}
	t.Setenv("WS_SEND_BUFFER", "0")
	if _, err := Load(); err == nil {
		t.Fatal("accepted zero send buffer")
	}
}
