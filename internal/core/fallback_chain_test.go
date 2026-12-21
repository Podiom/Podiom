package core

import (
	"context"
	"testing"

	"github.com/Podiom/Podiom/internal/config"
	"github.com/Podiom/Podiom/internal/store"
)

// A session that starts on the agent's default target must still see the
// chain entries listed before that target in the chain.
func TestResolveNextFallbackOffersEntriesBeforeDefaultTarget(t *testing.T) {
	c, cleanup := newTestCore(t)
	defer cleanup()
	ctx := context.Background()
	if _, err := c.CreateAgent(ctx, CreateAgentRequest{
		Name: "writer", Provider: config.ProviderClaude, Fallback: []string{"codex", "default"},
	}); err != nil {
		t.Fatalf("create agent: %v", err)
	}
	sess, err := c.store.CreateSession(ctx, store.Session{
		AgentName: "writer", Name: "rate-limited", Provider: config.ProviderClaude, PermissionMode: config.PermissionApprove, Origin: store.OriginWeb,
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	provider, profile, ok, err := c.resolveNextFallback(ctx, sess, map[string]bool{})
	if err != nil {
		t.Fatalf("resolveNextFallback: %v", err)
	}
	if !ok || provider != config.ProviderCodex || profile != "" {
		t.Fatalf("want codex fallback, got provider=%q profile=%q ok=%v", provider, profile, ok)
	}
}
