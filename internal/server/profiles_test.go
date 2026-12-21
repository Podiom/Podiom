package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Podiom/Podiom/internal/config"
)

func TestProfileChangesPreserveGlobalDefault(t *testing.T) {
	for _, tc := range []struct {
		name, method, profile, body string
		wantStatus                  int
	}{
		{name: "delete default", method: http.MethodDelete, profile: "work", wantStatus: http.StatusBadRequest},
		{name: "change default provider", method: http.MethodPatch, profile: "work", body: `{"provider":"codex"}`, wantStatus: http.StatusBadRequest},
		{name: "delete unused", method: http.MethodDelete, profile: "spare", wantStatus: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths, srv, cleanup := newAgentAPITestServer(t)
			defer cleanup()
			writeConfig(t, paths.ConfigYAML, fmt.Sprintf(`global:
  provider: claude
  profile: work
profiles:
  - name: work
    provider: claude
    config_dir: %q
  - name: spare
    provider: claude
    config_dir: %q
`, filepath.Join(paths.Home, "work"), filepath.Join(paths.Home, "spare")))
			if _, err := config.Load(paths.ConfigYAML); err != nil {
				t.Fatalf("load initial config: %v", err)
			}
			req := httptest.NewRequest(tc.method, "/api/profiles/"+tc.profile, strings.NewReader(tc.body))
			w := httptest.NewRecorder()
			srv.handleProfile(w, req)
			if w.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d; body=%s", w.Code, tc.wantStatus, w.Body.String())
			}
			if tc.wantStatus == http.StatusBadRequest && strings.TrimSpace(w.Body.String()) != "profile is the global default profile" {
				t.Errorf("unexpected rejection: %s", w.Body.String())
			}
			cfg, err := config.Load(paths.ConfigYAML)
			if err != nil {
				t.Fatalf("config no longer loads: %v", err)
			}
			if cfg.Global.Profile != "work" {
				t.Errorf("global profile = %q, want work", cfg.Global.Profile)
			}
			wantProfiles := 2
			if tc.profile == "spare" {
				wantProfiles = 1
			}
			if len(cfg.Profiles) != wantProfiles {
				t.Errorf("profile count = %d, want %d", len(cfg.Profiles), wantProfiles)
			}
		})
	}
}
