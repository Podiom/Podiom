package core

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Podiom/Podiom/internal/adapter"
	"github.com/Podiom/Podiom/internal/config"
	"github.com/Podiom/Podiom/internal/store"
)

func TestDeterministicSummary(t *testing.T) {
	tests := []struct {
		name    string
		history []store.Message
		want    string
	}{
		{name: "empty"},
		{
			name: "filters and flattens messages",
			history: []store.Message{
				{Role: store.RoleUser, Content: "  hello\n\tworld  "},
				{Role: store.RoleAssistant, Kind: store.KindReasoning, Content: "hidden"},
				{Role: store.RoleAssistant, Kind: store.KindMessage, Content: "   "},
			},
			want: "user: hello world",
		},
		{
			name: "includes attachments",
			history: []store.Message{{
				Role: store.RoleUser, Content: "look", Attachments: []store.Attachment{{Name: "a.png"}, {Name: "b.png"}},
			}},
			want: "user: look [Attached photo: a.png] [Attached photo: b.png]",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := deterministicSummary(tt.history); got != tt.want {
				t.Fatalf("deterministicSummary() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDeterministicSummaryTruncatesRunes(t *testing.T) {
	got := strings.TrimPrefix(deterministicSummary([]store.Message{{Role: store.RoleUser, Content: strings.Repeat("あ", 300)}}), "user: ")
	if utf8.RuneCountInString(got) != 220 || !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated summary = %q (%d runes)", got, utf8.RuneCountInString(got))
	}
}

type recordingLogHandler struct {
	messages []string
}

func (h *recordingLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *recordingLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.messages = append(h.messages, r.Message)
	return nil
}
func (h *recordingLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordingLogHandler) WithGroup(string) slog.Handler      { return h }

type relayInvokingAdapter struct {
	adapter.Adapter
}

func (a *relayInvokingAdapter) SendTurn(ctx context.Context, req adapter.TurnRequest) (<-chan adapter.Event, error) {
	if req.Relay != nil {
		if _, err := req.Relay.RequestPermission(ctx, adapter.PermissionRequest{
			ID:       "perm-1",
			TurnID:   req.Settings.PermissionTurnID,
			ToolName: "Read",
		}, 0); err != nil {
			return nil, err
		}
	}
	ch := make(chan adapter.Event, 1)
	ch <- adapter.Event{Kind: adapter.EventAssistantMessage, Content: "ok"}
	close(ch)
	return ch, nil
}

func TestUnattendedOneShotRelayUsesCoreLogger(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(ctx context.Context, c *Core, agent store.Agent)
	}{
		{
			name: "oneShotCompletionWithOptions",
			run: func(ctx context.Context, c *Core, agent store.Agent) {
				_ = c.oneShotCompletionWithOptions(ctx, agent, "analyze", oneShotOptions{
					Unattended:   true,
					AllowedTools: []string{"Read"},
				})
			},
		},
		{
			name: "oneShotCompletionErr",
			run: func(ctx context.Context, c *Core, agent store.Agent) {
				_, _ = c.oneShotCompletionErr(ctx, agent, "analyze", oneShotOptions{
					Unattended:   true,
					AllowedTools: []string{"Read"},
				})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, cleanup := newTestCoreAdapter(t)
			defer cleanup()
			rec := &recordingLogHandler{}
			c.log = slog.New(rec)
			c.adapter = &relayInvokingAdapter{Adapter: c.adapter}
			agent := store.Agent{Name: "reviewer", Provider: config.ProviderClaude}
			tc.run(context.Background(), c, agent)
			for _, msg := range rec.messages {
				if msg == "permission auto-decided" {
					return
				}
			}
			t.Fatalf("relay decision was not logged to core logger; saw %v", rec.messages)
		})
	}
}
