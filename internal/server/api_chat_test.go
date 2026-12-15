package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Podiom/Podiom/internal/config"
	"github.com/Podiom/Podiom/internal/core"
)

func TestChatStreamEmitsOneDone(t *testing.T) {
	_, srv, cleanup := newAgentAPITestServer(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := srv.core.CreateAgent(ctx, core.CreateAgentRequest{Name: "tester", Provider: config.ProviderClaude}); err != nil {
		t.Fatalf("create test agent: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"agent_name":"tester","message":"hello"}`)).WithContext(ctx)
	res := httptest.NewRecorder()
	srv.httpSrv.Handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", res.Code, res.Body.String())
	}

	dec := json.NewDecoder(res.Body)
	var types []string
	done := 0
	for {
		var event streamEvent
		if err := dec.Decode(&event); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("decode event: %v", err)
		}
		types = append(types, event.Type)
		switch event.Type {
		case "error":
			t.Fatalf("unexpected chat error: %s", event.Error)
		case "done":
			done++
		}
	}
	if done != 1 || len(types) == 0 || types[len(types)-1] != "done" {
		t.Fatalf("expected one terminal done event, got %d in %v", done, types)
	}
}
