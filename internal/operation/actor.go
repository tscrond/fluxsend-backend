package operation

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	ActorSession = "session"
	ActorAPIKey  = "api_key"
	ActorWorker  = "worker"
)

// Actor is deliberately limited to non-secret identity data. Display is a
// snapshot and may become stale if the underlying user or key is renamed.
type Actor struct {
	Kind    string
	ID      string
	Display string
}

type contextKey struct{}

func WithActor(ctx context.Context, actor Actor) context.Context {
	return context.WithValue(ctx, contextKey{}, NormalizeActor(actor))
}

func ActorFromContext(ctx context.Context) (Actor, bool) {
	actor, ok := ctx.Value(contextKey{}).(Actor)
	return actor, ok && actor.Kind != "" && actor.ID != ""
}

func NormalizeActor(actor Actor) Actor {
	actor.Kind = strings.TrimSpace(actor.Kind)
	actor.ID = cleanText(actor.ID, 160)
	actor.Display = cleanText(actor.Display, 200)
	return actor
}

func DisplaySnapshot(parts ...string) string {
	clean := make([]string, 0, len(parts))
	for _, part := range parts {
		if value := cleanText(part, 200); value != "" {
			clean = append(clean, value)
		}
	}
	return cleanText(strings.Join(clean, " · "), 200)
}

func KeyPrefix(key string) string {
	key = strings.TrimSpace(key)
	if len(key) <= 8 {
		return "hidden"
	}
	return cleanText(key[:8]+"…", 16)
}

func cleanText(value string, maxRunes int) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(value))
	if utf8.RuneCountInString(value) <= maxRunes {
		return value
	}
	runes := []rune(value)
	return string(runes[:maxRunes])
}
