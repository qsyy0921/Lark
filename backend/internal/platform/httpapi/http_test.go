package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"demolark/internal/shared"

	"github.com/gin-gonic/gin"
)

func TestReadinessChecksBothDependencies(t *testing.T) {
	router := gin.New()
	router.Use(RequestIDMiddleware(shared.UUIDv7Generator{}))
	redisChecked := false
	RegisterProbes(router, func(context.Context) error {
		return errors.New("private database details")
	}, func(context.Context) error {
		redisChecked = true
		return nil
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable || !redisChecked ||
		!strings.Contains(rec.Body.String(), "INTERNAL_ERROR") || strings.Contains(rec.Body.String(), "private database details") {
		t.Fatalf("readiness response=%d %s, Redis checked=%t", rec.Code, rec.Body, redisChecked)
	}
}

func TestRecoveryUsesSafeErrorEnvelope(t *testing.T) {
	router := gin.New()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router.Use(RequestIDMiddleware(shared.UUIDv7Generator{}), RecoveryMiddleware(logger))
	router.GET("/panic", func(*gin.Context) { panic("private panic details") })

	req := httptest.NewRequest(http.MethodGet, "/panic", nil)
	req.Header.Set("X-Request-ID", "recover-test")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusInternalServerError || rec.Header().Get("X-Request-ID") != "recover-test" ||
		!strings.Contains(body, "INTERNAL_ERROR") || !strings.Contains(body, "recover-test") ||
		strings.Contains(body, "private panic details") {
		t.Fatalf("recovery response=%d %s", rec.Code, body)
	}
}
