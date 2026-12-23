package github

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Podiom/Podiom/internal/config"
	"github.com/Podiom/Podiom/internal/projects"
)

func TestListReposPaginatesInstallations(t *testing.T) {
	for _, tc := range []struct {
		name       string
		counts     []int
		wantPages  []string
		failSecond bool
	}{
		{name: "multiple installations", counts: []int{150, 2}, wantPages: []string{"1:1", "1:2", "2:1"}},
		{name: "exact page size", counts: []int{100}, wantPages: []string{"1:1", "1:2"}},
		{name: "empty installation", counts: []int{0}, wantPages: []string{"1:1"}},
		{name: "later page error", counts: []int{150}, wantPages: []string{"1:1", "1:2"}, failSecond: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var pages []string
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/user/installations" {
					installations := make([]map[string]int, len(tc.counts))
					for i := range tc.counts {
						installations[i] = map[string]int{"id": i + 1}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"installations": installations})
					return
				}
				var inst int
				if _, err := fmt.Sscanf(r.URL.Path, "/user/installations/%d/repositories", &inst); err != nil || inst < 1 || inst > len(tc.counts) {
					http.NotFound(w, r)
					return
				}
				query := r.URL.Query()
				page := 1
				if query.Get("page") != "" {
					var err error
					page, err = strconv.Atoi(query.Get("page"))
					if err != nil || page < 1 {
						http.Error(w, "invalid page", http.StatusBadRequest)
						return
					}
				}
				if query.Get("per_page") != "100" {
					http.Error(w, "unexpected page size", http.StatusBadRequest)
					return
				}
				mu.Lock()
				pages = append(pages, fmt.Sprintf("%d:%d", inst, page))
				mu.Unlock()
				if tc.failSecond && page == 2 {
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				repos := make([]map[string]any, 0)
				n := tc.counts[inst-1]
				for i := (page - 1) * 100; i < min(page*100, n); i++ {
					name := fmt.Sprintf("repo-%d-%d", inst, i)
					repos = append(repos, map[string]any{
						"id": inst*1000 + i, "name": name, "full_name": "acme/" + name,
						"owner": map[string]string{"login": "acme"}, "default_branch": "main",
					})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"total_count": n, "repositories": repos})
			}))
			defer api.Close()
			svc := New(Options{Config: config.GitHub{APIBase: api.URL}, Home: t.TempDir(), Client: api.Client()})
			if err := svc.saveToken(tokenFile{AccessToken: "synthetic-token"}); err != nil {
				t.Fatal(err)
			}
			got, err := svc.ListRepos(context.Background())
			if tc.failSecond {
				if err == nil || got != nil {
					t.Fatalf("expected later page error and no partial result; got %d repos, err=%v", len(got), err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				index := 0
				for i, count := range tc.counts {
					for j := 0; j < count; j++ {
						name := fmt.Sprintf("repo-%d-%d", i+1, j)
						want := Repo{ID: int64((i+1)*1000 + j), Owner: "acme", Name: name, FullName: "acme/" + name, DefaultBranch: "main"}
						if index >= len(got) || got[index] != want {
							t.Fatalf("repository %d missing or wrong; got %d repos, want %s", index, len(got), want.FullName)
						}
						index++
					}
				}
				if len(got) != index {
					t.Fatalf("got %d repos, want %d", len(got), index)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if strings.Join(pages, ",") != strings.Join(tc.wantPages, ",") {
				t.Fatalf("requests = %v, want %v", pages, tc.wantPages)
			}
		})
	}
}

func TestExtractZipSnapshotStripsGitHubTopLevel(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("owner-repo-sha/dir/file.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	dest := t.TempDir()
	if err := extractZipSnapshot(bytes.NewReader(buf.Bytes()), int64(buf.Len()), dest); err != nil {
		t.Fatalf("extract: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "dir", "file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello" {
		t.Fatalf("file content = %q", got)
	}
}

func TestExtractZipSnapshotRejectsUnsafePath(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if _, err := zw.Create("../escape.txt"); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := extractZipSnapshot(bytes.NewReader(buf.Bytes()), int64(buf.Len()), t.TempDir()); err == nil {
		t.Fatal("expected unsafe path error")
	}
}

func TestSyncProjectStoresSourceInRepoDirAndManifestInProjectDir(t *testing.T) {
	archive := githubArchive(t, map[string]string{
		"owner-repo-sha/app/main.go": "package main\n",
	})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/widget/commits/main":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"sha":"abc123"}`))
		case "/repos/acme/widget/zipball/main":
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()

	home := t.TempDir()
	var logs bytes.Buffer
	svc := New(Options{
		Config: config.GitHub{APIBase: api.URL, WebBase: "https://github.example", LoginBase: "https://github.example/login"},
		Home:   home,
		Client: api.Client(),
		Logger: slog.New(slog.NewTextHandler(&logs, nil)),
	})
	if err := svc.saveToken(tokenFile{AccessToken: "SUPERSECRET", UpdatedAt: time.Now().UTC().Format(time.RFC3339)}); err != nil {
		t.Fatalf("save token: %v", err)
	}

	repo := projects.SnapshotRepo("acme", "widget", "https://github.example/acme/widget", "main", "main")
	res, err := svc.SyncProject(context.Background(), SyncRequest{
		Project: projects.Project{ID: "mission-control", Path: "mission-control"},
		Repo:    repo,
	})
	if err != nil {
		t.Fatalf("sync project: %v", err)
	}

	projectRoot := filepath.Join(home, "projects", "mission-control")
	repoRoot := filepath.Join(projectRoot, "repo")
	if res.Path != repoRoot {
		t.Fatalf("result path = %q, want %q", res.Path, repoRoot)
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "app", "main.go")); err != nil {
		t.Fatalf("repo source missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(projectRoot, ".podiom-source.json")); err != nil {
		t.Fatalf("project manifest missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repoRoot, ".podiom-source.json")); !os.IsNotExist(err) {
		t.Fatalf("repo manifest should not exist, stat err = %v", err)
	}
	gotLogs := logs.String()
	for _, want := range []string{
		`event=github`,
		`msg="github project sync requested"`,
		`msg="github archive download started"`,
		`msg="github archive extraction finished"`,
		`msg="github project sync finished"`,
		`repo=acme/widget`,
		`project=mission-control`,
	} {
		if !strings.Contains(gotLogs, want) {
			t.Fatalf("logs missing %q:\n%s", want, gotLogs)
		}
	}
	if strings.Contains(gotLogs, "SUPERSECRET") || strings.Contains(gotLogs, "/zipball/main?") {
		t.Fatalf("github logs leaked token or archive URL:\n%s", gotLogs)
	}
}

func TestMigrateLegacyRootSnapshotBacksUpOldRootContents(t *testing.T) {
	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, ".podiom-source.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := migrateLegacyRootSnapshot(projectRoot); err != nil {
		t.Fatalf("migrate legacy snapshot: %v", err)
	}
	if _, err := os.Stat(filepath.Join(projectRoot, "main.go")); !os.IsNotExist(err) {
		t.Fatalf("legacy source should be moved out of project root, stat err = %v", err)
	}
	matches, err := filepath.Glob(filepath.Join(projectRoot, ".podiom-backups", "*", "legacy-root", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("legacy backup matches = %v, want one backed up main.go", matches)
	}
}

func TestExpiresAt(t *testing.T) {
	tests := []struct {
		name     string
		seconds  int
		want     string
		wantTime bool
	}{
		{name: "negative seconds", seconds: -100, want: "", wantTime: false},
		{name: "zero seconds", seconds: 0, want: "", wantTime: false},
		{name: "postive seconds", seconds: 100, wantTime: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := expiresAt(tt.seconds)
			if !tt.wantTime {
				if got != tt.want {
					t.Errorf("invalid output, want: %q, got %q", tt.want, got)
				}
			} else {
				// Check time difference
				maxTimeDifference := 5
				now := time.Now().UTC()
				wantTime := now.Add(time.Duration(tt.seconds) * time.Second)

				gotTime, err := time.Parse(time.RFC3339, got)
				if err != nil {
					t.Fatalf("invalid time, want: %q, got %q", wantTime.Format(time.RFC3339), got)
				}
				differenceSeconds := int(math.Abs(wantTime.Sub(gotTime).Seconds()))
				if differenceSeconds > maxTimeDifference {
					t.Errorf("too large time difference of secounds %d", differenceSeconds)
				}
			}
		})
	}
}

func githubArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestInstallURL(t *testing.T) {
	tests := []struct {
		name   string
		config config.GitHub
		want   string
	}{
		{
			name: "empty app slug",
			want: "",
		},
		{
			name:   "default web base",
			config: config.GitHub{AppSlug: "podiom"},
			want:   "https://github.com/apps/podiom/installations/new",
		},
		{
			name:   "trailing slash",
			config: config.GitHub{AppSlug: "podiom", WebBase: "https://github.com/"},
			want:   "https://github.com/apps/podiom/installations/new",
		},
		{
			name:   "multiple trailing slashes",
			config: config.GitHub{AppSlug: "podiom", WebBase: "https://ghe.example.com///"},
			want:   "https://ghe.example.com/apps/podiom/installations/new",
		},
		{
			name:   "GitHub Enterprise web base",
			config: config.GitHub{AppSlug: "internal-app", WebBase: "https://ghe.example.com"},
			want:   "https://ghe.example.com/apps/internal-app/installations/new",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := New(Options{Config: tt.config})
			if got := svc.installURL(); got != tt.want {
				t.Fatalf("installURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

// An API base that ignores ?page= hands back a full page forever. The listing
// must stop with an error rather than looping and growing repos without bound.
func TestListReposStopsOnEndlessPagination(t *testing.T) {
	var requests int
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/user/installations" {
			_ = json.NewEncoder(w).Encode(map[string]any{"installations": []map[string]int{{"id": 1}}})
			return
		}
		requests++
		repos := make([]map[string]any, 0, 100)
		for i := 0; i < 100; i++ {
			name := fmt.Sprintf("repo-%d", i)
			repos = append(repos, map[string]any{"id": i, "name": name, "full_name": "acme/" + name,
				"owner": map[string]string{"login": "acme"}, "default_branch": "main"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"repositories": repos})
	}))
	defer api.Close()
	svc := New(Options{Config: config.GitHub{APIBase: api.URL}, Home: t.TempDir(), Client: api.Client()})
	if err := svc.saveToken(tokenFile{AccessToken: "synthetic-token"}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.ListRepos(context.Background())
	if err == nil {
		t.Fatalf("want an error, got %d repos", len(got))
	}
	if got != nil {
		t.Errorf("want no partial result, got %d repos", len(got))
	}
	if !strings.Contains(err.Error(), "did not end after") {
		t.Errorf("error = %v, want the page-cap message", err)
	}
	if requests != 100 {
		t.Errorf("requests = %d, want 100", requests)
	}
}
