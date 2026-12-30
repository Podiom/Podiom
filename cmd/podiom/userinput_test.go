package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Podiom/Podiom/internal/adapter"
	"github.com/Podiom/Podiom/internal/client"
)

func TestSelectedUserInputOptions(t *testing.T) {
	options := []adapter.UserInputOption{{Label: "Alpha"}, {Label: "Beta"}, {Label: "Gamma"}}
	tests := []struct {
		name  string
		line  string
		multi bool
		want  []string
		err   string
	}{
		{"single", " 2 ", false, []string{"Beta"}, ""},
		{"single does not split", "1,2", false, nil, `invalid choice "1,2"`},
		{"multi trims and skips blanks", " 1 ,, 3 ", true, []string{"Alpha", "Gamma"}, ""},
		{"zero", "0", false, nil, `invalid choice "0"`},
		{"negative", "-1", false, nil, `invalid choice "-1"`},
		{"too large", "4", false, nil, `invalid choice "4"`},
		{"non numeric", "one", false, nil, `invalid choice "one"`},
		{"empty", " , ", true, nil, "at least one answer is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := selectedUserInputOptions(adapter.UserInputQuestion{Options: options, MultiSelect: tt.multi}, tt.line)
			if tt.err != "" {
				if err == nil || err.Error() != tt.err {
					t.Fatalf("error = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFormatUserInputFollowup(t *testing.T) {
	one := adapter.UserInputRequest{Questions: []adapter.UserInputQuestion{{ID: "q1", Question: "Pick one"}}}
	if got := formatUserInputFollowup(one, map[string][]string{"q1": {"Alpha", "Beta"}}); got != `Answer to "Pick one": Alpha, Beta` {
		t.Fatalf("got %q", got)
	}
	many := adapter.UserInputRequest{Questions: []adapter.UserInputQuestion{{ID: "q1", Question: "First"}, {ID: "q2", Question: "Missing"}}}
	if got := formatUserInputFollowup(many, map[string][]string{"q1": {"Alpha", "Beta"}}); got != "Answers:\n- First: Alpha, Beta\n- Missing:" {
		t.Fatalf("got %q", got)
	}
}

func TestChatQuestionEndsTurn(t *testing.T) {
	for _, tt := range []struct {
		name      string
		endsTurn  bool
		wantChats int32
	}{
		{"blocking", false, 1},
		{"turn-ending", true, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("PODIOM_HOME", t.TempDir())
			in, out, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			if _, err := fmt.Fprintln(out, "Alpha"); err != nil {
				t.Fatal(err)
			}
			out.Close()
			old := os.Stdin
			os.Stdin = in
			defer func() { os.Stdin = old }()

			var chats, decisions atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("POST /api/chat", func(w http.ResponseWriter, r *http.Request) {
				if chats.Add(1) == 1 {
					fmt.Fprintln(w, `{"type":"session","session":{"id":"s1"}}`)
					fmt.Fprintf(w, `{"type":"user_input_request","input":{"id":"req","provider":"claude","ends_turn":%t,"questions":[{"id":"q1","question":"Pick one"}]}}`, tt.endsTurn)
					return
				}
				var req client.ChatRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
				}
				if req.SessionID != "s1" || req.Message != `Answer to "Pick one": Alpha` {
					t.Errorf("unexpected follow-up: %+v", req)
				}
			})
			mux.HandleFunc("POST /api/user-input-decisions/req", func(w http.ResponseWriter, r *http.Request) {
				decisions.Add(1)
				var d adapter.UserInputDecision
				if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
					t.Error(err)
				}
				if !slices.Equal(d.Answers["q1"], []string{"Alpha"}) {
					t.Errorf("answers = %v", d.Answers)
				}
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			cmd := newRootCmd()
			cmd.SetArgs([]string{"--addr", strings.TrimPrefix(srv.URL, "http://"), "chat", "--agent", "atlas", "Ask me"})
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if got := decisions.Load(); got != 1 {
				t.Errorf("decisions = %d, want 1", got)
			}
			if got := chats.Load(); got != tt.wantChats {
				t.Errorf("/api/chat calls = %d, want %d", got, tt.wantChats)
			}
		})
	}
}
