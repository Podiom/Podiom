package marketplace

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Podiom/Podiom/internal/skills"
)

func TestReinstallAfterUpstreamRenameUpdatesInPlace(t *testing.T) {
	repo := &mockRepo{
		owner: "acme", repo: "skills", sha: "sha1",
		files: map[string]string{
			"skills/hello/SKILL.md": "---\nname: Hello Skill\ndescription: says hi\n---\nbody\n",
		},
	}
	gh := newMockGitHub(t, repo)
	svc := newTestService(t, gh.URL)
	ctx := context.Background()
	req := InstallRequest{Registry: RegistryGitHub, ID: "acme/skills/skills/hello", Acknowledge: true}

	first, err := svc.Install(ctx, req)
	if err != nil {
		t.Fatalf("first install: %v", err)
	}

	// Upstream renames the skill in its own frontmatter and ships a new commit.
	repo.files["skills/hello/SKILL.md"] = "---\nname: Hello Renamed\ndescription: says hi\n---\nbody2\n"
	repo.sha = "sha2"

	if _, err := svc.Install(ctx, req); err != nil {
		t.Fatalf("reinstall: %v", err)
	}

	roots, _ := skills.DefaultRoots()
	ents, _ := os.ReadDir(roots.Agents)
	var dirs []string
	for _, e := range ents {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			dirs = append(dirs, e.Name())
		}
	}
	if len(dirs) != 1 {
		t.Errorf("skills root holds %d copies of one skill: %v", len(dirs), dirs)
	}

	entries, _ := svc.lock.Entries()
	if len(entries) != 1 {
		t.Errorf("lockfile holds %d entries for one skill: %v", len(entries), entries)
	}
	_ = first
}
