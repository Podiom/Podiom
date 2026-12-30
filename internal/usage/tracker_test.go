package usage

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Podiom/Podiom/internal/adapter"
	"github.com/Podiom/Podiom/internal/config"
)

// isolateHome points the implicit-default credential lookups at empty temp dirs
// so tracker tests never touch the developer's real ~/.claude or ~/.codex (which
// would make a live network call). Named profiles still use their explicit dirs.
func isolateHome(t *testing.T) {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
}

// newClaudeServer serves the claude fixture and counts hits.
func newClaudeServer(t *testing.T, hits *int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(hits, 1)
		http.ServeFile(w, r, "testdata/claude_usage.json")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTrackerTargetsIncludeDefaults(t *testing.T) {
	tr := New(Options{Profiles: func() []config.Profile { return nil }})
	tgs := tr.targets()
	if len(tgs) != 2 {
		t.Fatalf("targets = %d", len(tgs))
	}
	if !tgs[0].isDefault || !tgs[1].isDefault {
		t.Errorf("defaults not flagged: %+v", tgs)
	}
}

func TestTrackerRefreshAndPrune(t *testing.T) {
	isolateHome(t)
	var hits int32
	srv := newClaudeServer(t, &hits)
	restore := claudeUsageURL
	claudeUsageURL = srv.URL
	defer func() { claudeUsageURL = restore }()

	// A named claude profile whose config dir has valid creds.
	dir := writeClaudeCreds(t, time.Now().Add(time.Hour).UnixMilli(), []string{"user:profile"})
	profiles := []config.Profile{{Name: "work", Provider: config.ProviderClaude, ConfigDir: dir}}
	tr := New(Options{
		Profiles:   func() []config.Profile { return profiles },
		HTTPClient: srv.Client(),
	})

	snaps := tr.Refresh(context.Background(), true)
	// claude default + codex default + work
	if len(snaps) != 3 {
		t.Fatalf("snapshots = %d", len(snaps))
	}
	var work Snapshot
	for _, s := range snaps {
		if s.Profile == "work" {
			work = s
		}
	}
	if work.Status != StatusOK {
		t.Fatalf("work status = %q err=%q", work.Status, work.Error)
	}

	// Remove the named profile; it should be pruned from the cache.
	profiles = nil
	snaps = tr.Refresh(context.Background(), true)
	for _, s := range snaps {
		if s.Profile == "work" {
			t.Fatalf("work not pruned")
		}
	}
}

func TestTrackerDedupeByPath(t *testing.T) {
	isolateHome(t)
	var hits int32
	srv := newClaudeServer(t, &hits)
	restore := claudeUsageURL
	claudeUsageURL = srv.URL
	defer func() { claudeUsageURL = restore }()

	dir := writeClaudeCreds(t, time.Now().Add(time.Hour).UnixMilli(), []string{"user:profile"})
	// Two named profiles pointing at the same config dir -> one fetch.
	profiles := []config.Profile{
		{Name: "a", Provider: config.ProviderClaude, ConfigDir: dir},
		{Name: "b", Provider: config.ProviderClaude, ConfigDir: dir},
	}
	tr := New(Options{Profiles: func() []config.Profile { return profiles }, HTTPClient: srv.Client()})
	tr.Refresh(context.Background(), true)
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("expected 1 fetch for shared path, got %d", got)
	}
}

func TestTrackerRateLimitGate(t *testing.T) {
	isolateHome(t)
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Retry-After", "300")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	restore := claudeUsageURL
	claudeUsageURL = srv.URL
	defer func() { claudeUsageURL = restore }()

	dir := writeClaudeCreds(t, time.Now().Add(time.Hour).UnixMilli(), []string{"user:profile"})
	profiles := []config.Profile{{Name: "work", Provider: config.ProviderClaude, ConfigDir: dir}}
	tr := New(Options{Profiles: func() []config.Profile { return profiles }, HTTPClient: srv.Client()})

	tr.Refresh(context.Background(), true)
	first := atomic.LoadInt32(&hits)
	// A forced refresh inside the gate must NOT hit the server again.
	tr.Refresh(context.Background(), true)
	if got := atomic.LoadInt32(&hits); got != first {
		t.Fatalf("forced refresh bypassed rate gate: %d -> %d", first, got)
	}
	for _, s := range tr.Snapshots() {
		if s.Profile == "work" && s.Status != StatusRateLimited {
			t.Errorf("work status = %q, want rate_limited", s.Status)
		}
	}
}

func TestTrackerSkippedRefreshPreservesBackoff(t *testing.T) {
	isolateHome(t)
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	restore := claudeUsageURL
	claudeUsageURL = srv.URL
	defer func() { claudeUsageURL = restore }()

	dir := writeClaudeCreds(t, time.Now().Add(time.Hour).UnixMilli(), []string{"user:profile"})
	profiles := []config.Profile{{Name: "work", Provider: config.ProviderClaude, ConfigDir: dir}}
	tr := New(Options{Profiles: func() []config.Profile { return profiles }, HTTPClient: srv.Client()})
	path := credentialPath(config.ProviderClaude, dir)
	ctx := context.Background()

	tr.Refresh(ctx, true)
	gate := tr.backoff[path]
	if !gate.After(time.Now()) || tr.failure[path] != 1 {
		t.Fatalf("first failure: gate = %v, streak = %d", gate, tr.failure[path])
	}

	for range 4 {
		tr.Refresh(ctx, false)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("server received %d requests, want 1", got)
	}
	if got := tr.failure[path]; got != 1 {
		t.Errorf("failure streak after skips = %d, want 1", got)
	}
	if got := tr.backoff[path]; !got.Equal(gate) {
		t.Errorf("backoff moved from %v to %v without a fetch", gate, got)
	}
	if got := snapshotFor(t, tr, "work").NextRetryAt; !got.Equal(gate) {
		t.Errorf("published retry time = %v, want %v", got, gate)
	}
}

func TestTrackerBackoffProgression(t *testing.T) {
	tr := New(Options{Profiles: func() []config.Profile { return nil }})
	path := "/x"
	tr.recordBackoff(path, Snapshot{Status: StatusError})
	first := time.Until(tr.backoff[path])
	tr.recordBackoff(path, Snapshot{Status: StatusError})
	second := time.Until(tr.backoff[path])
	if second <= first {
		t.Fatalf("backoff not increasing: %s -> %s", first, second)
	}
	tr.recordBackoff(path, Snapshot{Status: StatusOK})
	if !tr.backoff[path].IsZero() {
		t.Fatalf("backoff not reset on success")
	}
}

func TestTrackerIngestPassive(t *testing.T) {
	tr := New(Options{Profiles: func() []config.Profile { return nil }})
	rs := adapter.RateStatus{
		UsedPercent: 55,
		Windows: []adapter.RateWindow{
			{Key: WindowPrimary, UsedPercent: 55, ResetsAt: time.Now().Add(time.Hour), WindowSeconds: 18000},
			{Key: WindowSecondary, UsedPercent: 20},
		},
	}
	tr.IngestPassive("codex", config.ProviderCodex, rs)
	var found bool
	for _, s := range tr.Snapshots() {
		if s.Profile == "codex" {
			found = true
			if s.Source != SourcePassive {
				t.Errorf("source = %q", s.Source)
			}
			if len(s.Windows) != 2 {
				t.Errorf("windows = %d", len(s.Windows))
			}
		}
	}
	if !found {
		t.Fatal("passive snapshot not cached")
	}
}

func TestTrackerIngestPassivePreservesMissingWindows(t *testing.T) {
	tr := New(Options{Profiles: func() []config.Profile { return nil }})
	prev := []Window{{Key: WindowPrimary, UsedPercent: 10}, {Key: WindowSecondary, UsedPercent: 42}}
	tr.cache["codex"] = Snapshot{Windows: prev}
	tr.IngestPassive("codex", config.ProviderCodex, adapter.RateStatus{
		Windows: []adapter.RateWindow{{Key: WindowPrimary, UsedPercent: 25}, {Key: "extra", UsedPercent: 5}},
	})
	got := tr.cache["codex"].Windows
	if len(got) != 3 || got[0].UsedPercent != 25 || got[1].Key != WindowSecondary || got[1].UsedPercent != 42 || got[2].Key != "extra" {
		t.Fatalf("unexpected merged windows: %+v", got)
	}
	if prev[0].UsedPercent != 10 {
		t.Fatal("passive update mutated the earlier snapshot")
	}
}

func TestTrackerIngestPassiveClearsFetchError(t *testing.T) {
	tr := New(Options{Profiles: func() []config.Profile { return nil }})
	tr.cache["codex"] = Snapshot{
		Status:      StatusError,
		Error:       "unexpected status 500",
		NextRetryAt: time.Now().Add(time.Minute),
	}
	tr.IngestPassive("codex", config.ProviderCodex, adapter.RateStatus{
		Windows: []adapter.RateWindow{{Key: WindowPrimary, UsedPercent: 55}},
	})

	snap := tr.Snapshots()[0]
	if snap.Status != StatusOK || snap.Error != "" || !snap.NextRetryAt.IsZero() {
		t.Fatalf("passive update retained failure state: %+v", snap)
	}
	if len(snap.Windows) != 1 || snap.Windows[0].Key != WindowPrimary || snap.Windows[0].UsedPercent != 55 {
		t.Fatalf("unexpected passive windows: %+v", snap.Windows)
	}
}

func TestTrackerNoTokenInJSON(t *testing.T) {
	isolateHome(t)
	var hits int32
	srv := newClaudeServer(t, &hits)
	restore := claudeUsageURL
	claudeUsageURL = srv.URL
	defer func() { claudeUsageURL = restore }()

	dir := writeClaudeCreds(t, time.Now().Add(time.Hour).UnixMilli(), []string{"user:profile"})
	profiles := []config.Profile{{Name: "work", Provider: config.ProviderClaude, ConfigDir: dir}}
	tr := New(Options{Profiles: func() []config.Profile { return profiles }, HTTPClient: srv.Client()})
	snaps := tr.Refresh(context.Background(), true)
	raw, _ := json.Marshal(snaps)
	if strings.Contains(string(raw), testAccessToken) || strings.Contains(string(raw), "refresh-secret") {
		t.Fatalf("token leaked into snapshot JSON")
	}
}
