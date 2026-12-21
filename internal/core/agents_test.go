package core

import (
	"context"
	"strings"
	"testing"

	"github.com/Podiom/Podiom/internal/config"
)

func TestAgentCreateAndUpdateValidateEffort(t *testing.T) {
	ctx := context.Background()
	c, cleanup := newTestCore(t)
	defer cleanup()

	_, err := c.CreateAgent(ctx, CreateAgentRequest{
		Name:     "bad",
		Provider: config.ProviderClaude,
		Effort:   "turbo",
	})
	if err == nil {
		t.Fatal("CreateAgent accepted unknown effort")
	}
	if !strings.Contains(err.Error(), `unknown effort "turbo"`) {
		t.Fatalf("CreateAgent error = %q, want unknown effort %q", err.Error(), "turbo")
	}
	if _, err := c.GetAgent(ctx, "bad"); err == nil {
		t.Fatal("rejected agent was persisted")
	}

	agent, err := c.CreateAgent(ctx, CreateAgentRequest{
		Name:     "good",
		Provider: config.ProviderClaude,
		Effort:   "high",
	})
	if err != nil {
		t.Fatalf("CreateAgent with valid effort high: %v", err)
	}
	if agent.Effort != "high" {
		t.Fatalf("created agent effort = %q, want high", agent.Effort)
	}

	defaulted, err := c.CreateAgent(ctx, CreateAgentRequest{
		Name:     "defaulted",
		Provider: config.ProviderClaude,
	})
	if err != nil {
		t.Fatalf("CreateAgent with empty effort: %v", err)
	}
	if defaulted.Effort == "" {
		t.Fatal("expected empty effort to inherit default effort")
	}

	badUpdate := agent
	badUpdate.Effort = "turbo"
	if _, err := c.UpdateAgent(ctx, badUpdate); err == nil {
		t.Fatal("UpdateAgent accepted unknown effort")
	} else if !strings.Contains(err.Error(), `unknown effort "turbo"`) {
		t.Fatalf("UpdateAgent error = %q, want unknown effort %q", err.Error(), "turbo")
	}
	stored, err := c.GetAgent(ctx, agent.Name)
	if err != nil {
		t.Fatalf("GetAgent after rejected update: %v", err)
	}
	if stored.Effort != "high" {
		t.Fatalf("stored effort after rejected update = %q, want high", stored.Effort)
	}

	goodUpdate := agent
	goodUpdate.Effort = "max"
	updated, err := c.UpdateAgent(ctx, goodUpdate)
	if err != nil {
		t.Fatalf("UpdateAgent with valid effort max: %v", err)
	}
	if updated.Effort != "max" {
		t.Fatalf("updated agent effort = %q, want max", updated.Effort)
	}
}
