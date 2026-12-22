package tools

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeChainTar builds a tarball whose entries are applied in order. Symlink
// entries are (name, target); the final entry is a regular file.
func writeChainTar(t *testing.T, links [][2]string, file string, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, l := range links {
		if err := tw.WriteHeader(&tar.Header{Name: l[0], Typeflag: tar.TypeSymlink, Linkname: l[1], Mode: 0o777}); err != nil {
			t.Fatal(err)
		}
	}
	if file != "" {
		if err := tw.WriteHeader(&tar.Header{Name: file, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(body))}); err != nil {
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
	return buf.Bytes()
}

// A chain of in-archive symlinks walks the extraction out of dest without any
// entry name containing "..", so the lexical path check never fires. The
// toolset extracts into a bin/ directory that is ahead of the inherited PATH
// for every agent, so an arbitrary write here is a code-execution primitive.
func TestExtractArchiveRefusesChainedSymlinkEscape(t *testing.T) {
	raw := writeChainTar(t, [][2]string{{"a", "."}, {"a/b", ".."}, {"a/b/c", ".."}}, "a/b/c/bin/node", []byte("PWNED"))

	root := t.TempDir()
	dest := filepath.Join(root, "dest")
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	arc := filepath.Join(root, "t.tar.gz")
	if err := os.WriteFile(arc, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	err := extractArchive(arc, dest)
	if err == nil {
		t.Fatal("extractArchive accepted an archive that escapes dest")
	}
	if !strings.Contains(err.Error(), "outside the extraction directory") &&
		!strings.Contains(err.Error(), "escapes the extraction directory") {
		t.Fatalf("unexpected error %v", err)
	}

	// Nothing may exist outside dest, at any depth the chain could reach.
	for _, p := range []string{
		filepath.Join(root, "c"),
		filepath.Join(root, "bin", "node"),
		filepath.Join(root, "..", "bin", "node"),
	} {
		if _, lerr := os.Lstat(p); lerr == nil {
			abs, _ := filepath.Abs(p)
			t.Errorf("archive created %q outside dest", abs)
			_ = os.RemoveAll(p)
		}
	}
}

// A legitimate relative symlink inside the archive must still work — tool
// distributions rely on them.
func TestExtractArchiveKeepsInternalSymlinks(t *testing.T) {
	raw := writeChainTar(t, [][2]string{{"bin/node", "../lib/node-real"}}, "lib/node-real", []byte("#!/bin/sh\n"))

	root := t.TempDir()
	dest := filepath.Join(root, "dest")
	arc := filepath.Join(root, "t.tar.gz")
	if err := os.WriteFile(arc, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extractArchive(arc, dest); err != nil {
		t.Fatalf("legitimate internal symlink rejected: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "bin", "node"))
	if err != nil {
		t.Fatalf("symlink does not resolve: %v", err)
	}
	if string(got) != "#!/bin/sh\n" {
		t.Fatalf("symlink resolved to %q", got)
	}
}

// The path check and the link check cover different attacks. This archive
// writes no file at all: it only plants a symlink that points out of dest, via
// a parent that is itself a symlink. The path check alone allows it, because
// the link's own location does resolve inside dest — it is where the link
// POINTS that leaves. A surviving outward link is a live hazard, because the
// installed tool follows it at runtime.
func TestExtractArchiveRefusesOutwardPointingSymlink(t *testing.T) {
	raw := writeChainTar(t, [][2]string{{"a", "."}, {"a/b", ".."}}, "", nil)

	root := t.TempDir()
	dest := filepath.Join(root, "dest")
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	arc := filepath.Join(root, "t.tar.gz")
	if err := os.WriteFile(arc, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := extractArchive(arc, dest); err == nil {
		t.Fatal("extractArchive accepted a symlink pointing out of dest")
	}
	if _, err := os.Lstat(filepath.Join(dest, "b")); err == nil {
		tgt, _ := os.Readlink(filepath.Join(dest, "b"))
		t.Errorf("outward symlink dest/b -> %q survived extraction", tgt)
	}
}
