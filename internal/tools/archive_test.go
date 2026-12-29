package tools

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// tarEntry is one file, directory, or symlink to write into a test archive.
type tarEntry struct {
	name string
	body string
	mode int64
	link string // non-empty makes this a symlink
	dir  bool
}

func makeTarGz(t *testing.T, entries []tarEntry, globalPAX ...map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, records := range globalPAX {
		if err := tw.WriteHeader(&tar.Header{
			Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader, PAXRecords: records,
		}); err != nil {
			t.Fatalf("write global PAX header: %v", err)
		}
	}
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: e.mode}
		switch {
		case e.dir:
			hdr.Typeflag = tar.TypeDir
		case e.link != "":
			hdr.Typeflag = tar.TypeSymlink
			hdr.Linkname = e.link
		default:
			hdr.Typeflag = tar.TypeReg
			hdr.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header %s: %v", e.name, err)
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatalf("tar body %s: %v", e.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func makeZip(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		hdr.SetMode(os.FileMode(e.mode))
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("zip header %s: %v", e.name, err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatalf("zip body %s: %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

// serveArchive stands up a test server for one archive and points the download
// client at it, returning the payload's digest.
func serveArchive(t *testing.T, payload []byte) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	t.Cleanup(srv.Close)
	restore := SetHTTPClientForTest(&http.Client{Transport: rewriteTransport{base: srv.URL}})
	t.Cleanup(restore)
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func TestArchiveInstallTarGz(t *testing.T) {
	root := filepath.Join(t.TempDir(), "toolset")
	payload := makeTarGz(t, []tarEntry{
		{name: "rg-14.1.0/", dir: true, mode: 0o755},
		{name: "rg-14.1.0/README.md", body: "docs", mode: 0o644},
		{name: "rg-14.1.0/rg", body: "#!/bin/sh\necho ripgrep 14.1.0\n", mode: 0o755},
	})
	digest := serveArchive(t, payload)

	spec := Spec{Tool: "rg", Installer: InstallerArchive, URL: "https://example.test/rg.tar.gz", SHA256: digest}
	res, err := Install(context.Background(), spec, root, ManifestEntry{InstalledBy: "atlas"})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if res.Path != filepath.Join(root, "bin", "rg") {
		t.Fatalf("path = %q", res.Path)
	}
	if !strings.Contains(res.VersionOutput, "ripgrep 14.1.0") {
		t.Fatalf("version = %q", res.VersionOutput)
	}
	// Adjacent files come along, which is the point of extracting into pkg/
	// rather than lifting the one executable out.
	if _, err := os.Stat(filepath.Join(root, "pkg", "rg", "rg-14.1.0", "README.md")); err != nil {
		t.Fatalf("adjacent file missing: %v", err)
	}

	// Uninstall takes the extraction directory with it.
	if err := Uninstall(context.Background(), root, "rg"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "pkg", "rg")); !os.IsNotExist(err) {
		t.Fatalf("extraction dir survived uninstall: %v", err)
	}
}

func TestArchiveInstallTarGzWithGlobalPAXHeader(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture is a shell script")
	}
	root := filepath.Join(t.TempDir(), "toolset")
	payload := makeTarGz(t, []tarEntry{
		{name: "example-1.0/", dir: true, mode: 0o755},
		{name: "example-1.0/example", body: "#!/bin/sh\necho example 1.0\n", mode: 0o755},
	}, map[string]string{"comment": strings.Repeat("1", 40)})
	spec := Spec{
		Tool: "example", Installer: InstallerArchive,
		URL: "https://example.test/example.tar.gz", SHA256: serveArchive(t, payload),
	}
	res, err := Install(context.Background(), spec, root, ManifestEntry{InstalledBy: "atlas"})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if !strings.Contains(res.VersionOutput, "example 1.0") {
		t.Fatalf("version = %q", res.VersionOutput)
	}
	if _, err := os.Stat(filepath.Join(root, "pkg", "example", "pax_global_header")); !os.IsNotExist(err) {
		t.Fatalf("global PAX metadata must not be extracted: stat error = %v", err)
	}
}

func TestArchiveInstallZipWithNamedPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "toolset")
	// Two candidates: only the named path is correct, and it is not the one a
	// name search would find first.
	payload := makeZip(t, []tarEntry{
		{name: "extras/tool", body: "#!/bin/sh\necho wrong\n", mode: 0o755},
		{name: "bin/tool", body: "#!/bin/sh\necho right 2.0\n", mode: 0o755},
	})
	digest := serveArchive(t, payload)

	spec := Spec{
		Tool: "tool", Installer: InstallerArchive,
		URL: "https://example.test/tool.zip", SHA256: digest, Path: "bin/tool",
	}
	res, err := Install(context.Background(), spec, root, ManifestEntry{})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if !strings.Contains(res.VersionOutput, "right 2.0") {
		t.Fatalf("version = %q — wrong candidate linked", res.VersionOutput)
	}
	// The spec's path is kept so a reinstall picks the same file again.
	list, _ := List(root)
	if len(list) != 1 || list[0].Path != "bin/tool" {
		t.Fatalf("manifest = %+v", list)
	}
}

func TestArchiveMissingExecutableIsAnError(t *testing.T) {
	root := filepath.Join(t.TempDir(), "toolset")
	payload := makeTarGz(t, []tarEntry{{name: "pkg/other", body: "x", mode: 0o755}})
	digest := serveArchive(t, payload)

	spec := Spec{Tool: "rg", Installer: InstallerArchive, URL: "https://example.test/rg.tar.gz", SHA256: digest}
	_, err := Install(context.Background(), spec, root, ManifestEntry{})
	if err == nil || !strings.Contains(err.Error(), "no file named") {
		t.Fatalf("err = %v, want a missing-executable error", err)
	}
	if _, err := os.Stat(filepath.Join(root, "pkg", "rg")); !os.IsNotExist(err) {
		t.Fatalf("failed install must leave no extraction dir behind")
	}
	if list, _ := List(root); len(list) != 0 {
		t.Fatalf("failed install must record nothing: %+v", list)
	}
}

// TestArchiveExtractionRejectsEscapes is the zip-slip guard: no archive entry
// may write outside its own extraction directory, whatever the format.
func TestArchiveExtractionRejectsEscapes(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.txt")

	cases := []struct {
		name    string
		payload []byte
	}{
		{"tar parent traversal", makeTarGz(t, []tarEntry{{name: "../outside.txt", body: "pwned", mode: 0o644}})},
		{"tar absolute path", makeTarGz(t, []tarEntry{{name: "/tmp/outside.txt", body: "pwned", mode: 0o644}})},
		{"tar escaping symlink", makeTarGz(t, []tarEntry{{name: "link", link: "../../outside.txt", mode: 0o777}})},
		{"tar absolute symlink", makeTarGz(t, []tarEntry{{name: "link", link: "/etc/passwd", mode: 0o777}})},
		{"zip parent traversal", makeZip(t, []tarEntry{{name: "../outside.txt", body: "pwned", mode: 0o644}})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "extract")
			src := filepath.Join(t.TempDir(), "archive")
			if err := os.WriteFile(src, tc.payload, 0o644); err != nil {
				t.Fatalf("write archive: %v", err)
			}
			if err := extractArchive(src, dir); err == nil {
				t.Fatal("escaping entry was accepted")
			}
			if _, err := os.Stat(outside); err == nil {
				t.Fatal("extraction wrote outside its directory")
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatal("a failed extraction must not leave its directory behind")
			}
		})
	}
}

func TestArchiveRejectsUnsupportedFormat(t *testing.T) {
	src := filepath.Join(t.TempDir(), "archive")
	// xz magic: a real format Podiom deliberately does not decode.
	if err := os.WriteFile(src, []byte("\xfd7zXZ\x00\x00\x00\x00"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	err := extractArchive(src, filepath.Join(t.TempDir(), "extract"))
	if err == nil || !strings.Contains(err.Error(), "unsupported archive format") {
		t.Fatalf("err = %v", err)
	}
}

func TestArchiveEntryCap(t *testing.T) {
	entries := make([]tarEntry, maxArchiveEntries+1)
	for i := range entries {
		entries[i] = tarEntry{name: "f" + strings.Repeat("0", 4) + string(rune('a'+i%26)) + itoa(i), body: "x", mode: 0o644}
	}
	src := filepath.Join(t.TempDir(), "archive")
	if err := os.WriteFile(src, makeTarGz(t, entries), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	err := extractArchive(src, filepath.Join(t.TempDir(), "extract"))
	if err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("err = %v, want an entry-count refusal", err)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// TestCopyFileCopiesBytesAndTruncatesDestination verifies that copying replaces
// stale destination contents rather than leaving trailing bytes behind.
func TestCopyFileCopiesBytesAndTruncatesDestination(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source")
	dest := filepath.Join(dir, "destination")
	want := []byte("short source")

	if err := os.WriteFile(src, want, 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}
	if err := os.WriteFile(dest, []byte("stale destination contents that are longer"), 0o644); err != nil {
		t.Fatalf("write destination: %v", err)
	}

	if err := copyFile(src, dest); err != nil {
		t.Fatalf("copyFile: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read destination: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("destination bytes = %q, want %q", got, want)
	}
}

func TestCopyFileCreatesDestinationWithExecutableMode(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source")
	dest := filepath.Join(dir, "destination")

	if err := os.WriteFile(src, []byte("executable"), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}
	if err := copyFile(src, dest); err != nil {
		t.Fatalf("copyFile: %v", err)
	}

	info, err := os.Stat(dest)
	if err != nil {
		t.Fatalf("stat destination: %v", err)
	}
	// Windows does not expose Unix executable permission bits in the same way.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
		t.Fatalf("destination mode = %#o, want %#o", info.Mode().Perm(), 0o755)
	}
}

func TestCopyFileMissingSourceReturnsError(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "missing-source")
	dest := filepath.Join(dir, "destination")

	if err := copyFile(src, dest); !os.IsNotExist(err) {
		t.Fatalf("copyFile error = %v, want not-exist error", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("destination should not exist after missing-source error, stat error = %v", err)
	}
}

func TestFindArchiveExecutableAgreesWithItself(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lib", "rg-real"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(dir, "bin", "rg")
	if err := os.Symlink(filepath.FromSlash("../lib/rg-real"), linkPath); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Fatal(err)
	}

	named, namedErr := findArchiveExecutable(dir, "rg", "bin/rg")
	found, foundErr := findArchiveExecutable(dir, "rg", "")
	if namedErr != nil {
		t.Fatalf("named branch: %v", namedErr)
	}
	if foundErr != nil {
		t.Fatalf("search branch: %v (named branch resolved the same file to %q)", foundErr, named)
	}
	if found != named {
		t.Fatalf("search found %q, want %q", found, named)
	}
}

func TestFindArchiveExecutableSkipsInvalidSymlinks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target string
	}{
		{"dangling", "../lib/missing"},
		{"directory", "../lib"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, "lib"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.FromSlash(tc.target), filepath.Join(dir, "bin", "rg")); err != nil {
				if runtime.GOOS == "windows" {
					t.Skipf("symlinks unavailable: %v", err)
				}
				t.Fatal(err)
			}
			if _, err := findArchiveExecutable(dir, "rg", "bin/rg"); err == nil {
				t.Fatalf("named branch accepted %s symlink", tc.name)
			}
			if _, err := findArchiveExecutable(dir, "rg", ""); err == nil {
				t.Fatalf("search branch accepted %s symlink", tc.name)
			}
		})
	}
}

// An archive built with `tar czf x.tar.gz .` starts with a "./" root member.
// That is the extraction directory itself, not a symlink escape, and the
// files behind it must still extract. The barrier must still bite on a
// literal escape and on a symlink chain out of dest.
func TestExtractArchiveAcceptsRootEntry(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload []byte
	}{
		{"tar", makeTarGz(t, []tarEntry{
			{name: "./", dir: true, mode: 0o755},
			{name: "./mytool", body: "hi", mode: 0o755},
		})},
		{"zip", makeZip(t, []tarEntry{
			{name: "./", dir: true, mode: 0o755 | int64(os.ModeDir)},
			{name: "./mytool", body: "hi", mode: 0o755},
		})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "extract")
			src := filepath.Join(t.TempDir(), "archive")
			if err := os.WriteFile(src, tc.payload, 0o644); err != nil {
				t.Fatalf("write archive: %v", err)
			}
			if err := extractArchive(src, dir); err != nil {
				t.Fatalf("archive with a root entry was rejected: %v", err)
			}
			got, err := os.ReadFile(filepath.Join(dir, "mytool"))
			if err != nil || string(got) != "hi" {
				t.Fatalf("mytool = %q, %v", got, err)
			}
		})
	}

	for _, tc := range []struct {
		name    string
		payload []byte
	}{
		{"literal escape", makeTarGz(t, []tarEntry{{name: "../escape", body: "pwned", mode: 0o644}})},
		{"symlink chain", makeTarGz(t, []tarEntry{
			{name: "a", link: "..", mode: 0o777},
			{name: "a/b", body: "pwned", mode: 0o644},
		})},
	} {
		t.Run(tc.name+" still rejected", func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "extract")
			src := filepath.Join(t.TempDir(), "archive")
			if err := os.WriteFile(src, tc.payload, 0o644); err != nil {
				t.Fatalf("write archive: %v", err)
			}
			if err := extractArchive(src, dir); err == nil {
				t.Fatal("escaping entry was accepted")
			}
		})
	}
}
