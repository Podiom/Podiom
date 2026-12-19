package skills

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureClaudeWorkspaceLinkRepairsDangling(t *testing.T) {
	r := rootsIn(t)
	ws := t.TempDir()
	if err := EnsureClaudeWorkspaceLink(ws); err != nil {
		t.Fatal(err)
	}
	// The union root goes away (home moved, container rebuilt, ...).
	if err := os.RemoveAll(r.Agents); err != nil {
		t.Fatal(err)
	}
	// A new home is provisioned and the workspace is ensured again.
	t.Setenv(EnvHome, t.TempDir())
	if err := Provision(); err != nil {
		t.Fatal(err)
	}
	if err := EnsureClaudeWorkspaceLink(ws); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(ws, ".claude", "skills")
	if _, err := os.Stat(link); err != nil {
		t.Fatalf("workspace skills link still dangles: %v", err)
	}
}

func TestEnsureClaudeWorkspaceLinkLeavesRealDirectory(t *testing.T) {
	rootsIn(t)
	ws := t.TempDir()
	link := filepath.Join(ws, ".claude", "skills")
	if err := os.MkdirAll(link, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(link, "keep.txt")
	if err := os.WriteFile(keep, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureClaudeWorkspaceLink(ws); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		t.Fatalf("real directory was replaced (mode %v)", info.Mode())
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("file in real directory was removed: %v", err)
	}
}

func TestEnsureClaudeWorkspaceLinkDoesNotRedirectResolvingLink(t *testing.T) {
	rootsIn(t)
	ws := t.TempDir()
	other := t.TempDir()
	link := filepath.Join(ws, ".claude", "skills")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	if err := EnsureClaudeWorkspaceLink(ws); err != nil {
		t.Fatal(err)
	}
	target, err := os.Readlink(link)
	if err != nil {
		t.Fatal(err)
	}
	if target != other {
		t.Fatalf("resolving symlink was redirected to %q, want %q", target, other)
	}
}
