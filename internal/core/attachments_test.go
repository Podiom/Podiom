package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Podiom/Podiom/internal/config"
	"github.com/Podiom/Podiom/internal/store"
)

func TestAttachmentCleanupRemovesExpiredDraftsAndFilesystemOrphans(t *testing.T) {
	ctx := context.Background()
	c, _, cleanup := newTestCoreAdapter(t)
	defer cleanup()
	if _, err := c.CreateAgent(ctx, CreateAgentRequest{Name: "viewer", Provider: config.ProviderClaude}); err != nil {
		t.Fatal(err)
	}
	session, err := c.CreateSession(ctx, CreateSessionRequest{AgentName: "viewer", Origin: store.OriginWeb})
	if err != nil {
		t.Fatal(err)
	}
	draft, err := c.CreateAttachment(ctx, CreateAttachmentInput{
		SessionID: session.ID,
		Name:      "draft.png",
		MIMEType:  "image/png",
		Original:  []byte("original"),
		Visual:    []byte("visual"),
		Width:     2,
		Height:    2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.store.DB().ExecContext(ctx, `UPDATE attachments SET created_at = '2000-01-01 00:00:00' WHERE id = ?`, draft.ID); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(c.SessionAttachmentsDir(session.ID), "orphan")
	if err := os.MkdirAll(orphan, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := c.CleanupAttachments(ctx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.store.GetAttachment(ctx, draft.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expired draft remains: %v", err)
	}
	for _, dir := range []string{c.attachmentDir(session.ID, draft.ID), orphan} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("cleanup left %s: %v", dir, err)
		}
	}
}

func TestAttachmentExtension(t *testing.T) {
	tests := []struct {
		name     string
		mimeType string
		want     string
	}{
		{name: "jpeg", mimeType: "image/jpeg", want: ".jpg"},
		{name: "png", mimeType: "image/png", want: ".png"},
		{name: "gif", mimeType: "image/gif", want: ".gif"},
		{name: "webp", mimeType: "image/webp", want: ".webp"},
		{name: "case must match exactly", mimeType: "image/JPEG", want: ".bin"},
		{name: "parameters are not stripped", mimeType: "image/jpeg; charset=utf-8", want: ".bin"},
		{name: "empty", mimeType: "", want: ".bin"},
		{name: "unknown type", mimeType: "application/pdf", want: ".bin"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := attachmentExtension(tt.mimeType); got != tt.want {
				t.Fatalf("attachmentExtension(%q) = %q, want %q", tt.mimeType, got, tt.want)
			}
		})
	}
}

// TestCleanAttachmentNameKeepsValidUTF8 pins the 255-byte filename cap to a
// rune boundary. A raw slice at 255 splits a multi-byte character and stores
// invalid UTF-8. The result must stay valid and must still be at most 255 bytes.
func TestCleanAttachmentNameKeepsValidUTF8(t *testing.T) {
	long := strings.Repeat("é", 128) + ".png"
	got := cleanAttachmentName(long)
	if !utf8.ValidString(got) {
		t.Fatalf("cleanAttachmentName produced invalid UTF-8: %q", got)
	}
	if len(got) > 255 {
		t.Fatalf("cleanAttachmentName length = %d, want <= 255", len(got))
	}
	if len(got) == len(long) {
		t.Fatal("cleanAttachmentName did not truncate a name over 255 bytes")
	}

	ascii := cleanAttachmentName(strings.Repeat("a", 300) + ".png")
	if len(ascii) != 255 {
		t.Fatalf("ascii cap = %d bytes, want 255", len(ascii))
	}
	if !utf8.ValidString(ascii) {
		t.Fatalf("ascii cap is invalid UTF-8: %q", ascii)
	}

	short := cleanAttachmentName("café.png")
	if short != "café.png" {
		t.Fatalf("short name = %q, want café.png", short)
	}
}

func TestCleanAttachmentNameSanitising(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "strips directory prefix",
			in:   "../../etc/passwd",
			want: "passwd",
		},
		{
			name: "strips directory prefix with surrounding whitespace",
			in:   "  /var/tmp/report.pdf  ",
			want: "report.pdf",
		},
		{
			name: "removes control chars and DEL without replacement",
			in:   "a\x00\x01\x1fb\x7fc.png",
			want: "abc.png",
		},
		{
			name: "truncates on rune boundary without splitting multibyte rune",
			in:   strings.Repeat("a", 254) + "é.png",
			want: strings.Repeat("a", 254),
		},
		{
			name: "trims trailing space exposed by truncation",
			in:   strings.Repeat("a", 254) + " b.png",
			want: strings.Repeat("a", 254),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cleanAttachmentName(tt.in)
			if !utf8.ValidString(got) {
				t.Fatalf("cleanAttachmentName(%q) produced invalid UTF-8: %q", tt.in, got)
			}
			if len(got) > 255 {
				t.Fatalf("cleanAttachmentName(%q) length = %d, want <= 255", tt.in, len(got))
			}
			if got != tt.want {
				t.Fatalf("cleanAttachmentName(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
