package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const developmentJWTSecret = "demoLark-development-only-jwt-secret-2026"

type Config struct {
	AppAddr, NodeID          string
	DatabaseURL              string
	RedisAddr, RedisPassword string
	RedisDB                  int
	JWTSecret                string
	AccessTokenTTL           time.Duration
	RefreshTokenTTL          time.Duration
	WSTicketTTL              time.Duration
}

func Load() (Config, error) {
	cfg := Config{
		AppAddr:       env("APP_ADDR", ":8810"),
		NodeID:        env("NODE_ID", "app-local-1"),
		DatabaseURL:   env("DATABASE_URL", "postgres://demolark:demolark_dev_2026@172.31.50.8:5432/lark_dev?sslmode=disable&TimeZone=UTC"),
		RedisAddr:     env("REDIS_ADDR", "172.31.50.8:6379"),
		RedisPassword: "demolark_redis_2026",
	}
	if password, set := os.LookupEnv("REDIS_PASSWORD"); set {
		cfg.RedisPassword = password
	}
	environment := strings.ToLower(os.Getenv("APP_ENV"))
	production := environment == "production" || environment == "prod" || os.Getenv("GIN_MODE") == "release"
	cfg.JWTSecret = os.Getenv("JWT_SECRET")
	if cfg.JWTSecret == "" && !production {
		cfg.JWTSecret = developmentJWTSecret
	}
	if len(cfg.JWTSecret) < 32 || (production && cfg.JWTSecret == developmentJWTSecret) {
		return Config{}, fmt.Errorf("JWT_SECRET must be at least 32 bytes and set explicitly in production")
	}

	db, err := strconv.Atoi(env("REDIS_DB", "0"))
	if err != nil || db < 0 {
		return Config{}, fmt.Errorf("REDIS_DB must be a nonnegative integer")
	}
	cfg.RedisDB = db
	for _, entry := range []struct {
		key, fallback string
		dst           *time.Duration
	}{
		{"ACCESS_TOKEN_TTL", "15m", &cfg.AccessTokenTTL},
		{"REFRESH_TOKEN_TTL", "168h", &cfg.RefreshTokenTTL},
		{"WS_TICKET_TTL", "30s", &cfg.WSTicketTTL},
	} {
		value, err := time.ParseDuration(env(entry.key, entry.fallback))
		if err != nil || value < time.Second || (entry.key == "WS_TICKET_TTL" && value%time.Second != 0) {
			return Config{}, fmt.Errorf("%s must be a duration of at least one second (whole seconds for WS tickets)", entry.key)
		}
		*entry.dst = value
	}
	return cfg, nil
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
