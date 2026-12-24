package updater

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveNames(t *testing.T) {
	if got := ArchiveName("v0.1.42", "darwin", "arm64"); got != "podiom_v0.1.42_darwin_arm64.tar.gz" {
		t.Fatalf("ArchiveName darwin = %q", got)
	}
	if got := ArchiveName("v0.1.42", "windows", "amd64"); got != "podiom_v0.1.42_windows_amd64.zip" {
		t.Fatalf("ArchiveName windows = %q", got)
	}
	if got := LatestArchiveName("linux", "arm64"); got != "podiom_linux_arm64.tar.gz" {
		t.Fatalf("LatestArchiveName = %q", got)
	}
}

func TestUnreleasedBuilds(t *testing.T) {
	for _, v := range []string{"", "dev", "v0.1.7-dirty", "4fac018-dirty", "v0.1.514-1-gd606842", "0.1.514-3-gabc1234"} {
		if !IsUnreleasedBuild(v) {
			t.Errorf("%q should be unreleased", v)
		}
	}
	for _, v := range []string{"v0.1.514", "0.1.514", "514", "v514"} {
		if IsUnreleasedBuild(v) {
			t.Errorf("%q should be a release", v)
		}
	}
}

func TestApplyBlocksCleanSourceBuildWithoutForce(t *testing.T) {
	const latest = "v0.1.514"
	archive := ArchiveName(latest, "linux", "amd64")
	srv := fakeReleaseServer(t, latest, map[string][]byte{archive: []byte("unused")})
	// A non-directory home makes any attempt to take an update lock fail.
	home := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(home, nil, 0600); err != nil {
		t.Fatal(err)
	}
	opts := Options{
		CurrentVersion: latest + "-3-gabc1234", APIBase: srv.URL,
		Home: home, GOOS: "linux", GOARCH: "amd64",
	}
	result, err := Apply(context.Background(), opts)
	if err == nil || !strings.Contains(err.Error(), "--force") || !result.Status.UpdateAvailable || result.Status.BlockingReason == "" || result.Installed {
		t.Fatalf("Apply = %+v, %v; want an available release blocked before taking the update lock", result, err)
	}
}

func TestReleaseNumber(t *testing.T) {
	for _, tc := range []struct {
		version string
		want    [3]uint64
		ok      bool
	}{
		{version: "v0.1.12", want: [3]uint64{0, 1, 12}, ok: true},
		{version: "0.1.12", want: [3]uint64{0, 1, 12}, ok: true},
		{version: " 0.1.12 ", want: [3]uint64{0, 1, 12}, ok: true},
		{version: "12", want: [3]uint64{0, 1, 12}, ok: true},
		{version: "v12", want: [3]uint64{0, 1, 12}, ok: true},
		{version: " v2.10.3 ", want: [3]uint64{2, 10, 3}, ok: true},
		{version: "1.2"},
		{version: "1..3"},
		{version: "1.2.3.4"},
		{version: "1.2.-1"},
		{version: "v0.1.12-rc1"},
		{version: "v0.1.12-dirty"},
		{version: "dev"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			got, ok := releaseNumber(tc.version)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("releaseNumber(%q) = (%d, %t), want (%d, %t)", tc.version, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestCheckComparesUnprefixedBuildVersions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		current string
		latest  string
		want    bool
	}{
		{name: "same version", current: "0.1.12", latest: "v0.1.12"},
		{name: "older release", current: "0.1.12", latest: "v0.1.9"},
		{name: "newer release", current: "0.1.9", latest: "v0.1.12", want: true},
		{name: "both bare", current: "0.1.12", latest: "0.1.9"},
		{name: "bare release tag", current: "v0.1.12", latest: "0.1.12"},
		{name: "older major", current: "1.0.0", latest: "v0.9.9"},
		{name: "older minor", current: "0.2.0", latest: "v0.1.99"},
		{name: "older patch", current: "v2.0.10", latest: "v2.0.9"},
		{name: "same outside initial series", current: "2.0.0", latest: "v2.0.0"},
		{name: "newer major", current: "v9.9.9", latest: "v10.0.0", want: true},
		{name: "newer minor", current: "1.9.99", latest: "v1.10.0", want: true},
		{name: "legacy shorthand", current: "v12", latest: "0.1.12"},
		{name: "unparsed label", current: "v1.0.0", latest: "v1.0.0-rc1", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive := ArchiveName(tc.latest, "linux", "amd64")
			srv := fakeReleaseServer(t, tc.latest, map[string][]byte{archive: []byte("archive")})
			status, err := Check(context.Background(), Options{
				CurrentVersion: tc.current, APIBase: srv.URL, GOOS: "linux", GOARCH: "amd64",
			})
			if err != nil {
				t.Fatal(err)
			}
			if status.UpdateAvailable != tc.want || status.BlockingReason != "" {
				t.Fatalf("Check(%q, %q) = updateAvailable %t, reason %q; want %t and no blocking reason",
					tc.current, tc.latest, status.UpdateAvailable, status.BlockingReason, tc.want)
			}
		})
	}
}

func TestCheckSelectsVersionedAssetAndBlocksDirty(t *testing.T) {
	srv := fakeReleaseServer(t, "v0.1.9", map[string][]byte{
		"podiom_v0.1.9_windows_arm64.zip": []byte("zip-ish"),
	})
	status, err := Check(context.Background(), Options{
		CurrentVersion: "v0.1.8-dirty",
		CurrentCommit:  "abc123",
		APIBase:        srv.URL,
		GOOS:           "windows",
		GOARCH:         "arm64",
	})
	if err != nil {
		t.Fatal(err)
	}
	if status.AssetName != "podiom_v0.1.9_windows_arm64.zip" {
		t.Fatalf("asset = %q", status.AssetName)
	}
	if !status.UpdateAvailable {
		t.Fatal("expected update to be available")
	}
	if status.BlockingReason == "" {
		t.Fatal("dirty build should have blocking reason")
	}
	if !strings.Contains(status.ReleaseNotes, "- Add release notes (`abc1234`)") {
		t.Fatalf("release notes = %q", status.ReleaseNotes)
	}
}

func TestVerifyChecksum(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "podiom_linux_amd64.tar.gz")
	data := []byte("archive")
	if err := os.WriteFile(archive, data, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	sums := filepath.Join(dir, "SHA256SUMS")
	if err := os.WriteFile(sums, []byte(fmt.Sprintf("%x  podiom_linux_amd64.tar.gz\n", sum)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyChecksum("podiom_linux_amd64.tar.gz", archive, sums); err != nil {
		t.Fatal(err)
	}
	if err := VerifyChecksum("missing.tar.gz", archive, sums); err == nil {
		t.Fatal("missing checksum entry should fail")
	}
}

func TestVerifyChecksumSumsFormats(t *testing.T) {
	const asset = "podiom_linux_amd64.tar.gz"
	data := []byte("archive")
	good := fmt.Sprintf("%x", sha256.Sum256(data))
	bad := fmt.Sprintf("%x", sha256.Sum256([]byte("other")))

	cases := []struct {
		name    string
		sums    string
		asset   string
		wantErr bool
	}{
		{name: "binary mode", sums: good + " *" + asset + "\n", asset: asset},
		{name: "text mode", sums: good + "  " + asset + "\n", asset: asset},
		{name: "binary mode wrong hash", sums: bad + " *" + asset + "\n", asset: asset, wantErr: true},
		{name: "binary mode missing asset", sums: good + " *" + asset + "\n", asset: "missing.tar.gz", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			archive := filepath.Join(dir, asset)
			if err := os.WriteFile(archive, data, 0o644); err != nil {
				t.Fatal(err)
			}
			sums := filepath.Join(dir, "SHA256SUMS")
			if err := os.WriteFile(sums, []byte(tc.sums), 0o644); err != nil {
				t.Fatal(err)
			}
			err := VerifyChecksum(tc.asset, archive, sums)
			if tc.wantErr && err == nil {
				t.Fatal("expected an error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestApplyFromFakeReleaseServer(t *testing.T) {
	archive := makeTarGz(t, map[string]string{
		"podiom":  "new podiom",
		"podiomd": "new podiomd",
	})
	srv := fakeReleaseServer(t, "v0.1.2", map[string][]byte{
		"podiom_v0.1.2_darwin_amd64.tar.gz": archive,
	})
	installDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(installDir, "podiom"), []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installDir, "podiomd"), []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	result, err := Apply(context.Background(), Options{
		CurrentVersion: "v0.1.1",
		CurrentCommit:  "abc123",
		APIBase:        srv.URL,
		GOOS:           "darwin",
		GOARCH:         "amd64",
		InstallDir:     installDir,
		Home:           t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Installed {
		t.Fatalf("result = %+v, want installed", result)
	}
	got, err := os.ReadFile(filepath.Join(installDir, "podiom"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new podiom" {
		t.Fatalf("podiom content = %q", got)
	}
}

func fakeReleaseServer(t *testing.T, tag string, files map[string][]byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/latest") || strings.Contains(r.URL.Path, "/tags/"):
			var assets []string
			for name := range files {
				assets = append(assets, fmt.Sprintf(`{"name":%q,"browser_download_url":"%s/assets/%s"}`, name, externalURL(r), name))
			}
			assets = append(assets, fmt.Sprintf(`{"name":"SHA256SUMS","browser_download_url":"%s/assets/SHA256SUMS"}`, externalURL(r)))
			body := fmt.Sprintf("# Podiom %s\n\n- Add release notes (`abc1234`)", tag)
			fmt.Fprintf(w, `{"tag_name":%q,"target_commitish":"abc123","html_url":"%s/releases/%s","body":%q,"assets":[%s]}`, tag, externalURL(r), tag, body, strings.Join(assets, ","))
		case strings.HasPrefix(r.URL.Path, "/assets/"):
			name := strings.TrimPrefix(r.URL.Path, "/assets/")
			if name == "SHA256SUMS" {
				for file, data := range files {
					sum := sha256.Sum256(data)
					fmt.Fprintf(w, "%x  %s\n", sum, file)
				}
				return
			}
			data, ok := files[name]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func externalURL(r *http.Request) string {
	return "http://" + r.Host
}

func makeTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b strings.Builder
	gz := gzip.NewWriter(&builderWriter{b: &b})
	tw := tar.NewWriter(gz)
	for name, content := range files {
		body := []byte(content)
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return []byte(b.String())
}

type builderWriter struct{ b *strings.Builder }

func (w *builderWriter) Write(p []byte) (int, error) { return w.b.Write(p) }

func TestResolveInstallDir(t *testing.T) {
	t.Run("relative override becomes absolute", func(t *testing.T) {
		rel := filepath.Join("nested", "bin")
		want, err := filepath.Abs(rel)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ResolveInstallDir(rel)
		if err != nil {
			t.Fatalf("ResolveInstallDir(%q) error = %v", rel, err)
		}
		if !filepath.IsAbs(got) {
			t.Fatalf("ResolveInstallDir(%q) = %q, want absolute path", rel, got)
		}
		if got != want {
			t.Fatalf("ResolveInstallDir(%q) = %q, want %q", rel, got, want)
		}
	})

	t.Run("absolute override is returned unchanged", func(t *testing.T) {
		abs := filepath.Join(t.TempDir(), "bin")
		got, err := ResolveInstallDir(abs)
		if err != nil {
			t.Fatalf("ResolveInstallDir(%q) error = %v", abs, err)
		}
		if got != abs {
			t.Fatalf("ResolveInstallDir(%q) = %q, want %q", abs, got, abs)
		}
	})

	t.Run("empty override returns executable directory", func(t *testing.T) {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		got, err := ResolveInstallDir("")
		if err != nil {
			t.Fatalf("ResolveInstallDir(\"\") error = %v", err)
		}
		if got == exe {
			t.Fatalf("ResolveInstallDir(\"\") = %q, want directory rather than executable path", got)
		}
		if want := filepath.Dir(exe); got != want {
			t.Fatalf("ResolveInstallDir(\"\") = %q, want %q", got, want)
		}
		info, err := os.Stat(got)
		if err != nil {
			t.Fatalf("stat %q: %v", got, err)
		}
		if !info.IsDir() {
			t.Fatalf("%q is not a directory", got)
		}
	})
}
