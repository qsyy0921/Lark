package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestHTTPContracts(t *testing.T) {
	identity, _ := identityFixture()
	messaging, _, _ := messagingFixture()
	router := newRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), identity, messaging,
		func(context.Context) error { return nil }, func(context.Context) error { return nil }, nil)
	request := func(method, target, body, token, requestID string, status int, code string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if requestID != "" {
			req.Header.Set("X-Request-ID", requestID)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var result struct {
			Code      string         `json:"code"`
			Data      map[string]any `json:"data"`
			RequestID string         `json:"request_id"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatalf("invalid response for %s: %s", target, rec.Body)
		}
		if rec.Code != status || result.Code != code {
			t.Fatalf("%s %s: status=%d, body=%s", method, target, rec.Code, rec.Body)
		}
		header := rec.Header().Get("X-Request-ID")
		if header == "" || result.RequestID != header || (requestID != "" && header != requestID) {
			t.Fatalf("request ID header=%q, body=%q", header, result.RequestID)
		}
		if requestID == "" {
			id, err := uuid.Parse(header)
			if err != nil || id.Version() != 7 {
				t.Fatalf("generated request ID is not UUID v7: %s", header)
			}
		}
		if strings.Contains(strings.ToLower(rec.Body.String()), "password") {
			t.Fatalf("credential field in response to %s", target)
		}
		return result.Data
	}
	request(http.MethodGet, "/healthz", "", "", "caller-request-1", 200, "OK")
	request(http.MethodGet, "/readyz", "", "", "", 200, "OK")
	request(http.MethodGet, "/api/v1/users/me", "", "", "", 401, "UNAUTHORIZED")
	register := request(http.MethodPost, "/api/v1/auth/register",
		`{"username":"RootUser","email":"root@example.test","display_name":"Root","password":"secret123"}`, "", "", 201, "OK")
	if register["user"].(map[string]any)["username"] != "RootUser" {
		t.Fatal("registration response missing user")
	}
	login := request(http.MethodPost, "/api/v1/auth/login",
		`{"account":"ROOT@example.test","password":"secret123"}`, "", "", 200, "OK")
	token := login["access_token"].(string)
	me := request(http.MethodGet, "/api/v1/users/me", "", token, "", 200, "OK")
	if me["email"] != "root@example.test" {
		t.Fatal("current-user response missing email")
	}
	request(http.MethodGet, "/api/v1/conversations/"+convID+"/messages", "", token, "", 403, "CONVERSATION_FORBIDDEN")
}
