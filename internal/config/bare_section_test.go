package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetSettingsReplacesNonMappingSection(t *testing.T) {
	for _, section := range []string{"global", "voice"} {
		for _, value := range []struct{ name, yaml string }{
			{"bare", ""},
			{"scalar", " unexpected"},
			{"sequence", " [unexpected]"},
		} {
			t.Run(section+"/"+value.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "config.yaml")
				raw := section + ":" + value.yaml + " # keep section comment\nserver:\n  port: 8787\n"
				if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
					t.Fatal(err)
				}
				if section == "global" {
					if err := SetGlobal(path, Global{Provider: ProviderClaude, Model: "example-model"}); err != nil {
						t.Fatal(err)
					}
				} else if err := SetVoice(path, Voice{OpenAIAPIKey: "example-only-key"}); err != nil {
					t.Fatal(err)
				}

				cfg, err := Load(path)
				if err != nil {
					t.Fatal(err)
				}
				if section == "global" && cfg.Global.Model != "example-model" {
					t.Fatalf("model after reload = %q, want example-model", cfg.Global.Model)
				}
				if section == "voice" && cfg.Voice.OpenAIAPIKey != "example-only-key" {
					t.Fatal("synthetic voice key did not survive reload")
				}
				got := mustRead(t, path)
				if !strings.Contains(got, "keep section comment") || !strings.Contains(got, "port: 8787") || strings.Count(got, section+":") != 1 {
					t.Fatalf("section, comment or neighbor was not preserved: %s", got)
				}
			})
		}
	}
}
