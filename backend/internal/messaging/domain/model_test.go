package domain

import (
	"encoding/json"
	"testing"
	"time"

	"demolark/internal/shared"
)

func TestBuildDirectKey(t *testing.T) {
	for _, pair := range [][2]string{{"a", "b"}, {"b", "a"}} {
		key, err := BuildDirectKey(pair[0], pair[1])
		if err != nil || key != "a:b" {
			t.Fatalf("key=%q, error=%v", key, err)
		}
	}
	if _, err := BuildDirectKey("a", "a"); !shared.HasCode(err, shared.InvalidArgument) {
		t.Fatalf("self DM: %v", err)
	}
}

func TestValidateMessageContent(t *testing.T) {
	for _, input := range []struct{ kind, body string }{
		{"text", `null`}, {"text", `{}`}, {"text", `{"text":"  "}`},
		{"text", `{"text":1}`}, {"file", `[]`}, {"unknown", `{}`},
	} {
		if _, err := MessagePreview(input.kind, json.RawMessage(input.body)); !shared.HasCode(err, shared.InvalidArgument) {
			t.Errorf("%s %s: %v", input.kind, input.body, err)
		}
	}
	if preview, err := MessagePreview("text", json.RawMessage(`{"text":"hello"}`)); err != nil || preview != "hello" {
		t.Fatalf("preview=%q error=%v", preview, err)
	}
}

func TestRevokeWindowBoundary(t *testing.T) {
	now := time.Unix(1000, 0)
	m := Message{SenderID: stringPtr("sender"), CreatedAt: now.Add(-2 * time.Minute)}
	if err := m.CanRevoke("sender", RoleMember, now, 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := m.CanRevoke("sender", RoleMember, now.Add(time.Nanosecond), 2*time.Minute); !shared.HasCode(err, shared.ConversationForbidden) {
		t.Fatalf("after deadline: %v", err)
	}
}

func stringPtr(value string) *string { return &value }
