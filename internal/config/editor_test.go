package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestEditFileWithoutSettings(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"empty", ""},
		{"whitespace", "  \n"},
		{"comment", "# no settings yet\n"},
		{"document-start", "---\n"},
		{"null", "null\n"},
		{"tilde", "~\n"},
		{"commented-null", "# no settings yet\nnull # default\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := RemoveAgent(path, "absent"); err != nil {
				t.Fatal(err)
			}
			if err := RemoveProfile(path, "absent"); err != nil {
				t.Fatal(err)
			}
			if got := mustRead(t, path); got != tc.raw {
				t.Fatalf("removing missing entries rewrote file: %q", got)
			}

			if err := SetGlobal(path, Global{Model: "example-model"}); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.Global.Model; got != "example-model" {
				t.Fatalf("model after reload = %q, want example-model", got)
			}
		})
	}
}

func TestSetGlobalLeavesNonMappingFileUntouched(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"number", "42\n"},
		{"string", "hello\n"},
		{"quoted-null", "\"null\"\n"},
		{"sequence", "- example\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := SetGlobal(path, Global{Model: "example-model"}); err != nil {
				t.Fatal(err)
			}
			if got := mustRead(t, path); got != tc.raw {
				t.Fatalf("editing settings rewrote non-mapping config: %q", got)
			}
		})
	}
}

func TestSetGlobalPreservesFallbackComment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	raw := `global:
  permission_timeout: 3m # keep timeout comment
  fallback: [] # example fallback chain
  auto_archive_days: 30
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	// Cover both converting the inline empty list and editing the emitted block list.
	for _, profile := range []string{"example-profile", "another-profile"} {
		if err := SetGlobal(path, Global{PermissionTimeout: "3m", Fallback: []string{profile}, AutoArchiveDays: 30}); err != nil {
			t.Fatal(err)
		}
		got := mustRead(t, path)
		if !strings.Contains(got, "\n  permission_timeout: 3m # keep timeout comment\n") ||
			!strings.Contains(got, "\n  auto_archive_days: 30\n") {
			t.Fatalf("saving fallback %q changed a neighboring line: %q", profile, got)
		}
		if !strings.Contains(got, "\n  fallback: # example fallback chain\n") ||
			strings.Count(got, "# example fallback chain") != 1 {
			t.Errorf("saving fallback %q did not keep its comment on the fallback line exactly once: %q", profile, got)
		}
		var decoded struct {
			Global struct {
				Fallback []string
			}
		}
		if err := yaml.Unmarshal([]byte(got), &decoded); err != nil {
			t.Fatal(err)
		}
		if f := decoded.Global.Fallback; len(f) != 1 || f[0] != profile {
			t.Errorf("fallback = %v, want [%s]", f, profile)
		}
	}
}

func TestSequenceEqual(t *testing.T) {
	tests := []struct {
		name   string
		node   *yaml.Node
		values []string
		want   bool
	}{
		{name: "non-sequence", node: &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{{Value: "a"}}}, values: []string{"a"}, want: false},
		{name: "different length", node: &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{{Value: "a"}}}, values: []string{"a", "b"}, want: false},
		{name: "different value", node: &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{{Value: "a"}, {Value: "c"}}}, values: []string{"a", "b"}, want: false},
		{name: "matching values", node: &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{{Value: "a"}, {Value: "b"}}}, values: []string{"a", "b"}, want: true},
		{name: "both empty", node: &yaml.Node{Kind: yaml.SequenceNode}, values: nil, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sequenceEqual(tt.node, tt.values); got != tt.want {
				t.Fatalf("sequenceEqual() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRemoveAgentRemovesOnlyMatchingEntryAndKeepsConfigValid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	raw := `# keep root comment
global:
  # keep global comment
  provider: claude
  permission_mode: approve
agents:
  - name: atlas
    provider: claude
  # keep neighbor comment
  - name: builder
    provider: codex
server:
  bind: 127.0.0.1
  port: 8787
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveAgent(path, "atlas"); err != nil {
		t.Fatalf("remove agent: %v", err)
	}
	edited, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(edited)
	if strings.Contains(text, "name: atlas") {
		t.Fatalf("removed agent still present:\n%s", text)
	}
	if !strings.Contains(text, "name: builder") {
		t.Fatalf("neighbor agent was removed:\n%s", text)
	}
	if !strings.Contains(text, "keep root comment") || !strings.Contains(text, "keep global comment") || !strings.Contains(text, "keep neighbor comment") {
		t.Fatalf("expected comments to survive edit:\n%s", text)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("mode = %v, want 0600", got)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("load edited config: %v", err)
	}
	if len(cfg.Agents) != 1 || cfg.Agents[0].Name != "builder" {
		t.Fatalf("agents after edit = %+v", cfg.Agents)
	}
}

func TestRemoveAgentNoOpsWhenAgentOrAgentsSectionAbsent(t *testing.T) {
	dir := t.TempDir()
	withAgents := filepath.Join(dir, "with-agents.yaml")
	rawWithAgents := "global:\n  provider: claude\n  permission_mode: approve\nagents:\n  - name: atlas\nserver:\n  bind: 127.0.0.1\n  port: 8787\n"
	if err := os.WriteFile(withAgents, []byte(rawWithAgents), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RemoveAgent(withAgents, "ghost"); err != nil {
		t.Fatalf("remove absent agent: %v", err)
	}
	got, err := os.ReadFile(withAgents)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != rawWithAgents {
		t.Fatalf("absent agent edit should not rewrite file:\n%s", got)
	}

	withoutAgents := filepath.Join(dir, "without-agents.yaml")
	rawWithoutAgents := "global:\n  provider: claude\n  permission_mode: approve\nserver:\n  bind: 127.0.0.1\n  port: 8787\n"
	if err := os.WriteFile(withoutAgents, []byte(rawWithoutAgents), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RemoveAgent(withoutAgents, "ghost"); err != nil {
		t.Fatalf("remove from config without agents: %v", err)
	}
	got, err = os.ReadFile(withoutAgents)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != rawWithoutAgents {
		t.Fatalf("missing agents edit should not rewrite file:\n%s", got)
	}
}

func TestUpsertProfileWritesBlockSequence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	const example = "# Example: add a work profile"
	if err := os.WriteFile(path, []byte("profiles: []\n"+example+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	work := Profile{Name: "work", Provider: ProviderClaude, ConfigDir: "/example/work"}
	personal := Profile{Name: "personal", Provider: ProviderCodex, HomeDir: "/example/personal"}
	updated := Profile{Name: work.Name, Provider: work.Provider, ConfigDir: "/example/updated"}
	upsertAndCheck := func(edit Profile, want ...Profile) {
		t.Helper()
		if err := UpsertProfile(path, edit); err != nil {
			t.Fatal(err)
		}
		got := mustRead(t, path)
		if !strings.Contains(got, "profiles:\n  - name: work\n") {
			t.Errorf("expected a block profile list, got:\n%s", got)
		}
		if strings.Count(got, example) != 1 {
			t.Errorf("profile comment did not survive exactly once:\n%s", got)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(cfg.Profiles, want) {
			t.Errorf("profiles after reload = %+v, want %+v", cfg.Profiles, want)
		}
	}
	upsertAndCheck(work, work)
	upsertAndCheck(personal, work, personal)
	upsertAndCheck(updated, updated, personal)
}

func TestUpsertProfilePreservesEntryComments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	const raw = `profiles:
  # Work account
  - name: work
    provider: claude
    config_dir: /old/work
  # Personal account
  - name: personal
    provider: claude
    config_dir: /example/personal
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProfile(path, Profile{Name: "work", Provider: ProviderClaude, ConfigDir: "/new/work"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(raw, "/old/work", "/new/work", 1); string(got) != want {
		t.Fatalf("expected only the work directory to change, got:\n%s", got)
	}
}

func TestUpsertAndRemoveProfileKeepConfigValid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	raw := `global:
  provider: claude
  permission_mode: approve
profiles:
  - name: work
    provider: claude
    config_dir: /tmp/old-claude
server:
  bind: 127.0.0.1
  port: 8787
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProfile(path, Profile{Name: "work", Provider: ProviderCodex, HomeDir: "/tmp/codex-work"}); err != nil {
		t.Fatalf("upsert profile: %v", err)
	}
	if err := UpsertProfile(path, Profile{Name: "personal", Provider: ProviderClaude, ConfigDir: "/tmp/claude-personal"}); err != nil {
		t.Fatalf("add profile: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("load edited config: %v", err)
	}
	if len(cfg.Profiles) != 2 {
		t.Fatalf("profiles = %+v", cfg.Profiles)
	}
	if cfg.Profiles[0].Provider != ProviderCodex || cfg.Profiles[0].HomeDir != "/tmp/codex-work" || cfg.Profiles[0].ConfigDir != "" {
		t.Fatalf("updated profile = %+v", cfg.Profiles[0])
	}
	if err := RemoveProfile(path, "work"); err != nil {
		t.Fatalf("remove profile: %v", err)
	}
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("load after remove: %v", err)
	}
	if len(cfg.Profiles) != 1 || cfg.Profiles[0].Name != "personal" {
		t.Fatalf("profiles after remove = %+v", cfg.Profiles)
	}
}

// profileNodeEqual decides whether a profile already in config.yaml matches
// the one being written; a wrong true means an edit is silently skipped. The
// cases below pin every reject path (issue #392).
func TestProfileNodeEqual(t *testing.T) {
	parse := func(literal string) *yaml.Node {
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(literal), &doc); err != nil {
			t.Fatalf("parse %q: %v", literal, err)
		}
		return doc.Content[0]
	}

	claude := Profile{Name: "work", Provider: "claude", ConfigDir: "/auth/claude"}
	codex := Profile{Name: "lab", Provider: "codex", HomeDir: "/auth/codex"}

	tests := []struct {
		name    string
		literal string
		profile Profile
		want    bool
	}{
		{
			name:    "non-mapping node is rejected",
			literal: "- name: work",
			profile: claude,
			want:    false,
		},
		{
			name:    "different name is rejected",
			literal: "name: personal\nprovider: claude\nconfig_dir: /auth/claude",
			profile: claude,
			want:    false,
		},
		{
			name:    "different provider is rejected",
			literal: "name: work\nprovider: codex\nhome_dir: /auth/claude",
			profile: claude,
			want:    false,
		},
		{
			name:    "unknown provider is rejected",
			literal: "name: work\nprovider: mystery\nconfig_dir: /auth/claude",
			profile: Profile{Name: "work", Provider: "mystery", ConfigDir: "/auth/claude"},
			want:    false,
		},
		{
			name:    "claude profile carrying home_dir too is rejected",
			literal: "name: work\nprovider: claude\nconfig_dir: /auth/claude\nhome_dir: /auth/codex",
			profile: claude,
			want:    false,
		},
		{
			name:    "codex profile carrying config_dir too is rejected",
			literal: "name: lab\nprovider: codex\nhome_dir: /auth/codex\nconfig_dir: /auth/claude",
			profile: codex,
			want:    false,
		},
		{
			name:    "own directory key mismatch is rejected",
			literal: "name: work\nprovider: claude\nconfig_dir: /auth/other",
			profile: claude,
			want:    false,
		},
		{
			name:    "matching claude profile compares equal",
			literal: "name: work\nprovider: claude\nconfig_dir: /auth/claude",
			profile: claude,
			want:    true,
		},
		{
			name:    "matching codex profile compares equal",
			literal: "name: lab\nprovider: codex\nhome_dir: /auth/codex",
			profile: codex,
			want:    true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := profileNodeEqual(parse(tt.literal), tt.profile); got != tt.want {
				t.Fatalf("profileNodeEqual(%q, %+v) = %v, want %v", tt.literal, tt.profile, got, tt.want)
			}
		})
	}
}
