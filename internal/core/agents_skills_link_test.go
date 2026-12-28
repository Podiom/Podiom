package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Podiom/Podiom/internal/config"
	"github.com/Podiom/Podiom/internal/skills"
)

// TestAgentUpdateBackfillsClaudeSkillsLink checks that UpdateAgent repairs a
// missing .claude/skills link. CreateAgent only warns when the link cannot be
// made, and agents created before the skills union never had one, so the
// update path (also run for every agent at daemon start) must re-link it.
func TestAgentUpdateBackfillsClaudeSkillsLink(t *testing.T) {
	ctx := context.Background()
	skillsHome := t.TempDir()
	t.Setenv(skills.EnvHome, skillsHome)
	union := filepath.Join(skillsHome, ".agents", "skills")
	if err := os.MkdirAll(union, 0o755); err != nil {
		t.Fatalf("create skills union: %v", err)
	}

	c, cleanup := newTestCore(t)
	defer cleanup()

	agent, err := c.CreateAgent(ctx, CreateAgentRequest{Name: "alpha", Provider: config.ProviderClaude})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	link := filepath.Join(c.AgentPaths(agent.Name).Workspace, ".claude", "skills")
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("create did not make the skills link: %v", err)
	}

	// Stand in for an agent that never got the link (or a create-time failure).
	if err := os.Remove(link); err != nil {
		t.Fatalf("remove skills link: %v", err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("skills link still present after remove: %v", err)
	}

	if _, err := c.UpdateAgent(ctx, agent); err != nil {
		t.Fatalf("update agent: %v", err)
	}
	fi, err := os.Lstat(link)
	if err != nil {
		t.Fatalf("UpdateAgent left the skills link missing: %v", err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf(".claude/skills is not a symlink (mode %v)", fi.Mode())
	}
	target, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("read skills link: %v", err)
	}
	if target != union {
		t.Fatalf(".claude/skills points to %q, want %q", target, union)
	}
}
