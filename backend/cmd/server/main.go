package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"demolark/internal/config"
	identity "demolark/internal/identity/application"
	identityInfra "demolark/internal/identity/infrastructure"
	identityHTTP "demolark/internal/identity/interfaces"
	messaging "demolark/internal/messaging/application"
	messagingDomain "demolark/internal/messaging/domain"
	messagingInfra "demolark/internal/messaging/infrastructure"
	messagingHTTP "demolark/internal/messaging/interfaces"
	"demolark/internal/platform/httpapi"
	"demolark/internal/platform/postgres"
	"demolark/internal/platform/redisclient"
	"demolark/internal/shared"

	"github.com/gin-gonic/gin"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, logger); err != nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger = logger.With("node_id", cfg.NodeID)
	pool, err := postgres.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return errors.New("PostgreSQL pool configuration failed")
	}
	defer pool.Close()
	cache := redisclient.New(cfg.RedisAddr, cfg.RedisPassword, cfg.RedisDB)
	defer cache.Close()

	ids, clock := shared.UUIDv7Generator{}, shared.SystemUTCClock{}
	tx := postgres.TxManager{Pool: pool}
	users := identityInfra.PostgresRepository{Pool: pool}
	auth := &identity.Service{
		Users: users, Sessions: users, Tickets: identityInfra.RedisTicketStore{Client: cache},
		Passwords: identityInfra.BcryptPasswords{}, Access: identityInfra.JWTAccessTokens{Secret: []byte(cfg.JWTSecret)},
		Tx: tx, IDs: ids, Clock: clock, AccessTTL: cfg.AccessTokenTTL, RefreshTTL: cfg.RefreshTokenTTL, TicketTTL: cfg.WSTicketTTL,
	}
	messages := messagingInfra.PostgresRepository{Pool: pool}
	chat := &messaging.Service{
		Conversations: messages, Messages: messages, Profiles: profileReader{identity: auth},
		Tx: tx, IDs: ids, Clock: clock, Events: &shared.InMemoryEventBus{},
	}
	server := &http.Server{
		Addr: cfg.AppAddr,
		Handler: newRouter(logger, auth, chat, pool.Ping, func(ctx context.Context) error {
			return cache.Ping(ctx).Err()
		}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       time.Minute,
	}
	return serve(ctx, logger, server)
}

func serve(ctx context.Context, logger *slog.Logger, server *http.Server) error {
	result := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", server.Addr)
		result <- server.ListenAndServe()
	}()
	select {
	case err := <-result:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			return err
		}
		if err := <-result; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

func newRouter(logger *slog.Logger, auth *identity.Service, chat *messaging.Service,
	pingPostgres, pingRedis func(context.Context) error,
) *gin.Engine {
	router := gin.New()
	router.RedirectTrailingSlash = false
	router.Use(httpapi.RequestIDMiddleware(shared.UUIDv7Generator{}), httpapi.AccessLogMiddleware(logger), httpapi.RecoveryMiddleware(logger))
	router.NoRoute(func(c *gin.Context) { httpapi.Fail(c, shared.NewError(shared.NotFound)) })
	httpapi.RegisterProbes(router, pingPostgres, pingRedis)
	public := router.Group("/api/v1")
	secured := router.Group("/api/v1", httpapi.RequireAuth(auth.Authenticate))
	identityHTTP.RegisterRoutes(public, secured, auth)
	messagingHTTP.RegisterRoutes(secured, chat)
	return router
}

type profileReader struct{ identity *identity.Service }

func (r profileReader) ReadProfiles(ctx context.Context, ids []string) (map[string]messagingDomain.UserProfile, error) {
	users, err := r.identity.FindProfiles(ctx, ids)
	if err != nil {
		return nil, err
	}
	profiles := make(map[string]messagingDomain.UserProfile, len(users))
	for id, user := range users {
		profiles[id] = messagingDomain.UserProfile{ID: id, DisplayName: user.DisplayName, AvatarURL: user.AvatarURL}
	}
	return profiles, nil
}
