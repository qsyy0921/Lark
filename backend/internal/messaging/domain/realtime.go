package domain

import "context"

type TypingStarted struct {
	ConversationID, UserID, DisplayName string
	MemberIDs                           []string
	ExcludeConnID                       string
}

func (TypingStarted) EventName() string { return "TypingStarted" }

type sourceConnKey struct{}

func WithSourceConnID(ctx context.Context, connID string) context.Context {
	return context.WithValue(ctx, sourceConnKey{}, connID)
}

func SourceConnID(ctx context.Context) string {
	id, _ := ctx.Value(sourceConnKey{}).(string)
	return id
}
