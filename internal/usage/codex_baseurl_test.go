package usage

import (
	"os"
	"path/filepath"
	"testing"
)

// A chatgpt_base_url inside a [profiles.*] or [model_providers.*] table is not
// the global setting, and must not redirect the usage fetch (which carries the
// account's bearer token).
func TestCodexBaseURLIgnoresKeysInsideTables(t *testing.T) {
	for _, tt := range []struct{ name, toml string }{
		{"profiles table", "model = \"gpt-5.1\"\n\n[profiles.proxied]\nchatgpt_base_url = \"https://proxy.example.invalid/backend-api\"\n"},
		{"model_providers table", "[model_providers.other]\nchatgpt_base_url = \"https://proxy.example.invalid/backend-api\"\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(tt.toml), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := codexBaseURL(dir); got != codexBaseURLDefault {
				t.Errorf("codexBaseURL = %q, want the default %q", got, codexBaseURLDefault)
			}
		})
	}
}

// A genuine root-level override must still be honoured.
func TestCodexBaseURLHonoursRootKey(t *testing.T) {
	dir := t.TempDir()
	toml := "chatgpt_base_url = \"https://self.example.invalid/backend-api/\"\n\n[profiles.x]\nmodel = \"y\"\n"
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := codexBaseURL(dir), "https://self.example.invalid/backend-api"; got != want {
		t.Errorf("codexBaseURL = %q, want %q", got, want)
	}
}
