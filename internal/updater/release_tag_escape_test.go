package updater

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The release tag arrives from `--version` and from the POST /api/update/apply
// body. It must never be able to steer the request off the configured
// repository's releases path: the archive and the SHA256SUMS it is verified
// against both come from whatever release answers, so a redirected lookup
// verifies cleanly and still installs a foreign binary.
func TestFetchReleaseKeepsHostileTagsInsideTheReleasesPath(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version string
	}{
		{name: "path traversal", version: "../../../../evil/repo/releases/latest"},
		{name: "leading slash", version: "/evil/repo/releases/latest"},
		{name: "query injection", version: "v1.0.0?per_page=1"},
		{name: "fragment", version: "v1.0.0#frag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath, gotQuery string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// EscapedPath, not Path: the server decodes %2F back to "/", so
				// Path cannot tell an escaped tag from one that really did
				// escape its segment. EscapedPath is what went on the wire.
				gotPath, gotQuery = r.URL.EscapedPath(), r.URL.RawQuery
				http.Error(w, "not found", http.StatusNotFound)
			}))
			defer srv.Close()

			base := srv.URL + "/repos/Podiom/Podiom/releases"
			_, _ = fetchRelease(context.Background(), Options{APIBase: base, Version: tc.version})

			const prefix = "/repos/Podiom/Podiom/releases/tags/"
			if !strings.HasPrefix(gotPath, prefix) {
				t.Fatalf("request path = %q, want it to stay under %q", gotPath, prefix)
			}
			if rest := strings.TrimPrefix(gotPath, prefix); strings.Contains(rest, "/") {
				t.Fatalf("tag %q escaped its path segment: rest = %q", tc.version, rest)
			}
			if gotQuery != "" {
				t.Fatalf("tag %q injected a query string: %q", tc.version, gotQuery)
			}
		})
	}
}
