package server

import (
	"testing"

	"github.com/Podiom/Podiom/internal/adapter"
	"github.com/Podiom/Podiom/internal/core"
)

func TestStopClearsPendingPrompt(t *testing.T) {
	const sessionID = "session-1"
	for _, tt := range []struct {
		name    string
		record  func(*activeTurnHub)
		pending func(TurnState) bool
	}{
		{
			name: "sign-in card",
			record: func(h *activeTurnHub) {
				h.recordAuthRequired(sessionID, &core.AuthRequired{Profile: "test-profile"})
			},
			pending: func(state TurnState) bool { return state.PendingAuth != nil },
		},
		{
			name: "user input",
			record: func(h *activeTurnHub) {
				h.recordUserInput(sessionID, &adapter.UserInputRequest{})
			},
			pending: func(state TurnState) bool { return state.PendingUserInput != nil },
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newActiveTurnHub()
			if _, err := h.start(sessionID, "turn-1", "req-1", nil, nil); err != nil {
				t.Fatalf("start turn: %v", err)
			}
			tt.record(h)
			state, ok := h.attach(sessionID, nil)
			if !ok || !tt.pending(state) {
				t.Fatal("running turn should include the pending prompt")
			}
			if !h.stop(sessionID) {
				t.Fatal("expected to stop the active turn")
			}
			state, ok = h.attach(sessionID, nil)
			if !ok || state.Status != turnStatusStopped {
				t.Fatalf("attach after stop: status = %q, found = %t", state.Status, ok)
			}
			if tt.pending(state) {
				t.Fatal("stopped turn should not include a pending prompt")
			}
		})
	}
}
