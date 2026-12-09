package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"demolark/internal/shared"

	"github.com/gin-gonic/gin"
)

const (
	requestIDHeader = "X-Request-ID"
	requestIDKey    = "request_id"
	userIDKey       = "authenticated_user_id"
)

func RequireAuth(authenticate func(context.Context, string) (string, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		parts := strings.Fields(c.GetHeader("Authorization"))
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			Fail(c, shared.NewError(shared.Unauthorized))
			return
		}
		id, err := authenticate(c.Request.Context(), parts[1])
		if err != nil {
			Fail(c, err)
			return
		}
		c.Set(userIDKey, id)
		c.Next()
	}
}

func UserID(c *gin.Context) string { return c.GetString(userIDKey) }

func RequestIDMiddleware(ids shared.IDGenerator) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(requestIDHeader)
		if !validRequestID(id) {
			var err error
			id, err = ids.NewID()
			if err != nil {
				Fail(c, err)
				return
			}
		}
		c.Set(requestIDKey, id)
		c.Header(requestIDHeader, id)
		c.Next()
	}
}

func validRequestID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, char := range id {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' ||
			char >= '0' && char <= '9' || char == '-' || char == '_' || char == '.') {
			return false
		}
	}
	return true
}

func AccessLogMiddleware(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		path := c.FullPath()
		if path == "" {
			path = "<unmatched>"
		}
		logger.InfoContext(c.Request.Context(), "http request",
			"method", c.Request.Method, "path", path, "status", c.Writer.Status(),
			"latency_ms", time.Since(start).Milliseconds(), "request_id", c.GetString(requestIDKey))
	}
}

func RecoveryMiddleware(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if recover() != nil {
				logger.ErrorContext(c.Request.Context(), "http handler panic", "request_id", c.GetString(requestIDKey))
				c.Abort()
				if !c.Writer.Written() {
					Fail(c, shared.NewError(shared.InternalError))
				}
			}
		}()
		c.Next()
	}
}

func OK(c *gin.Context, status int, data any) {
	c.JSON(status, gin.H{"code": "OK", "data": data, "request_id": c.GetString(requestIDKey)})
}

func Fail(c *gin.Context, err error) {
	status, code, message := ErrorResponse(err)
	failWithStatus(c, status, code, message)
}

func ErrorResponse(err error) (int, shared.ErrorCode, string) {
	code := shared.CodeOf(err)
	status := http.StatusInternalServerError
	message := "Internal server error"
	switch code {
	case shared.InvalidArgument:
		status, message = http.StatusBadRequest, "Invalid argument"
	case shared.Unauthorized:
		status, message = http.StatusUnauthorized, "Authentication required"
	case shared.TokenExpired:
		status, message = http.StatusUnauthorized, "Access token expired"
	case shared.ConversationForbidden:
		status, message = http.StatusForbidden, "Conversation access forbidden"
	case shared.NotFound:
		status, message = http.StatusNotFound, "Resource not found"
	case shared.Conflict:
		status, message = http.StatusConflict, "Resource conflict"
	case shared.VersionConflict:
		status, message = http.StatusConflict, "Version conflict"
	case shared.RateLimited:
		status, message = http.StatusTooManyRequests, "Too many requests"
	default:
		code = shared.InternalError
	}
	return status, code, message
}

func failWithStatus(c *gin.Context, status int, code shared.ErrorCode, message string) {
	c.AbortWithStatusJSON(status, gin.H{"code": code, "message": message, "request_id": c.GetString(requestIDKey)})
}

func DecodeJSON(c *gin.Context, dst any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	decoder := json.NewDecoder(c.Request.Body)
	var extra json.RawMessage
	if err := decoder.Decode(dst); err != nil || decoder.Decode(&extra) != io.EOF {
		Fail(c, shared.NewError(shared.InvalidArgument))
		return false
	}
	return true
}

func RegisterProbes(router *gin.Engine, pingPostgres, pingRedis func(context.Context) error) {
	router.GET("/healthz", func(c *gin.Context) {
		OK(c, http.StatusOK, gin.H{"status": "ok"})
	})
	router.GET("/readyz", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		pgErr := pingPostgres(ctx)
		redisErr := pingRedis(ctx)
		if pgErr != nil || redisErr != nil {
			failWithStatus(c, http.StatusServiceUnavailable, shared.InternalError, "Service unavailable")
			return
		}
		OK(c, http.StatusOK, gin.H{"status": "ready"})
	})
}
