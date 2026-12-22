package notify

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadOrCreateVAPIDKeysKeepsUnreadableFile(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadOrCreateVAPIDKeys(dir)
	if err != nil {
		t.Fatalf("first load: %v", err)
	}

	path := filepath.Join(dir, vapidFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read vapid file: %v", err)
	}
	// Drop the closing brace: the JSON is now unparseable but the private key is still on disk.
	truncated := raw[:len(raw)-1]
	if err := os.WriteFile(path, truncated, 0o600); err != nil {
		t.Fatalf("truncate vapid file: %v", err)
	}

	if _, err := LoadOrCreateVAPIDKeys(dir); err == nil {
		t.Fatal("expected an error for an unreadable vapid file, got nil")
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read vapid file after load: %v", err)
	}
	if string(after) != string(truncated) {
		t.Fatalf("unreadable vapid file was overwritten; contents changed")
	}
	if !strings.Contains(string(after), first.Private) {
		t.Fatalf("original private key was lost from %s", path)
	}
}
