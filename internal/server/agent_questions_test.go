package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Podiom/Podiom/internal/config"
	"github.com/Podiom/Podiom/internal/core"
	"github.com/Podiom/Podiom/internal/notify"
	"github.com/Podiom/Podiom/internal/store"
)

func TestScheduleQuestionAnswerResolvesOnlyItsNotification(t *testing.T) {
	srv, db, _ := newNotifyTestServer(t)
	ctx := context.Background()
	if _, err := srv.core.CreateAgent(ctx, core.CreateAgentRequest{Name: "runner", Provider: config.ProviderClaude}); err != nil {
		t.Fatalf("create agent: %v", err)
	}
	sess, err := srv.core.CreateSession(ctx, core.CreateSessionRequest{
		AgentName: "runner", Origin: store.OriginSchedule, ScheduleID: "nightly",
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	ask := func(itemID string) string {
		t.Helper()
		body, err := json.Marshal(agentQuestionCreateRequest{
			SessionID: sess.ID,
			Questions: []store.AgentQuestionItem{{ID: itemID, Question: "Which option?"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		rr := httptest.NewRecorder()
		srv.handleAgentQuestions(rr, httptest.NewRequest(http.MethodPost, "/api/agent-questions", strings.NewReader(string(body))))
		if rr.Code != http.StatusOK {
			t.Fatalf("ask status = %d: %s", rr.Code, rr.Body.String())
		}
		var result struct {
			QuestionID string `json:"question_id"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil || result.QuestionID == "" {
			t.Fatalf("decode ask response: id=%q err=%v", result.QuestionID, err)
		}
		return result.QuestionID
	}
	first := ask("first")
	second := ask("second")
	waitForCount(t, db, notify.TypeScheduleQuestion, 2)

	assertUnresolved := func(want ...string) {
		t.Helper()
		rows, err := db.ListNotifications(ctx, store.NotificationFilter{})
		if err != nil {
			t.Fatalf("list unresolved notifications: %v", err)
		}
		got := make(map[string]bool)
		seen := make(map[string]bool)
		for _, row := range rows {
			if row.Type == notify.TypeScheduleQuestion && row.ResourceKind == string(notify.ResourceAgentQuestion) {
				seen[row.ResourceID] = true
				if row.ResolvedAt == "" {
					got[row.ResourceID] = true
				}
			}
		}
		if len(seen) != 2 || !seen[first] || !seen[second] {
			t.Fatalf("stored schedule question notifications = %v, want both question IDs", seen)
		}
		if len(got) != len(want) {
			t.Fatalf("unresolved schedule question notifications = %v, want %v", got, want)
		}
		for _, id := range want {
			if !got[id] {
				t.Fatalf("notification for %q not unresolved; got %v", id, got)
			}
		}
	}
	assertUnresolved(first, second)
	answer := func(id, body string) *httptest.ResponseRecorder {
		t.Helper()
		rr := httptest.NewRecorder()
		srv.handleAgentQuestion(rr, httptest.NewRequest(http.MethodPost, "/api/agent-questions/"+id+"/answer", strings.NewReader(body)))
		return rr
	}
	if rr := answer(first, `{"answers":`); rr.Code == http.StatusOK {
		t.Fatalf("malformed answer returned success: %s", rr.Body.String())
	}
	assertUnresolved(first, second)
	if rr := answer(first, `{"answers":{"first":["Stable"]}}`); rr.Code != http.StatusOK {
		t.Fatalf("answer status = %d: %s", rr.Code, rr.Body.String())
	}
	assertUnresolved(second)
	if rr := answer(second, `{"answers":{"second":["Beta"]}}`); rr.Code != http.StatusOK {
		t.Fatalf("answer status = %d: %s", rr.Code, rr.Body.String())
	}
	assertUnresolved()
}
