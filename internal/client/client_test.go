package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Podiom/Podiom/internal/gateway"
)

// TestPostLongJSONSendsGatewayToken guards against a regression where
// postLongJSON built a bare *http.Client that bypassed the token transport,
// causing GenerateAgentSoul to 401 during onboarding.
func TestPostLongJSONSendsGatewayToken(t *testing.T) {
	const token = "test-gateway-token"

	var gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get(gateway.Header)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	c := New(addr, WithToken(token))

	if _, err := c.GenerateAgentSoul(context.Background(), "jared", AgentGenerateRequest{}); err != nil {
		t.Fatalf("GenerateAgentSoul: %v", err)
	}
	if gotToken != token {
		t.Fatalf("gateway token header = %q, want %q", gotToken, token)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (rt roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return rt(req)
}

func TestDreamPreservesCallerDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	wantDeadline, _ := ctx.Deadline()

	// Observe the deadline that reaches the transport without waiting for it.
	c := New("unused", func(c *Client) {
		c.transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if got, ok := req.Context().Deadline(); !ok || !got.Equal(wantDeadline) {
				t.Errorf("request deadline = %v (set: %t), want caller deadline %v", got, ok, wantDeadline)
			}
			if req.Method != http.MethodPost || req.URL.EscapedPath() != "/api/agents/notes%20agent/dream" {
				t.Errorf("request = %s %s, want POST /api/agents/notes%%20agent/dream", req.Method, req.URL.EscapedPath())
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"noop":true}`)),
			}, nil
		})
	})

	result, err := c.Dream(ctx, "notes agent")
	if err != nil || !result.NoOp {
		t.Fatalf("Dream = %+v, %v; want a successful no-op", result, err)
	}
}

func TestRunScheduleEscapesName(t *testing.T) {
	for _, name := range []string{"report #2", "ready?", "100%"} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if want := "/api/schedules/" + name + "/run"; r.URL.Path != want {
					t.Errorf("request path = %q, want %q", r.URL.Path, want)
				}
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()

			c := New(strings.TrimPrefix(srv.URL, "http://"))
			if _, err := c.RunSchedule(context.Background(), name); err != nil {
				t.Fatalf("RunSchedule: %v", err)
			}
		})
	}
}

func TestSharedHelpersMapDaemonUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	addr := strings.TrimPrefix(srv.URL, "http://")
	srv.Close()

	c := New(addr)

	t.Run("GET", func(t *testing.T) {
		_, err := c.ListProfiles(context.Background())
		if !errors.Is(err, ErrDaemonUnreachable) {
			t.Fatalf("ListProfiles error = %v, want ErrDaemonUnreachable", err)
		}
	})

	t.Run("POST", func(t *testing.T) {
		_, err := c.CreateProfile(context.Background(), ProfileRequest{})
		if !errors.Is(err, ErrDaemonUnreachable) {
			t.Fatalf("CreateProfile error = %v, want ErrDaemonUnreachable", err)
		}
	})
}

func TestRemainingDaemonRequestsMapDaemonUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	addr := strings.TrimPrefix(srv.URL, "http://")
	srv.Close()

	c := New(addr)

	assertUnreachable := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, ErrDaemonUnreachable) {
			t.Fatalf("error = %v, want ErrDaemonUnreachable", err)
		}
	}

	t.Run("PUT", func(t *testing.T) {
		_, err := c.UpdateProfile(context.Background(), "test", ProfileRequest{})
		assertUnreachable(t, err)
	})

	t.Run("DELETE", func(t *testing.T) {
		err := c.DeleteProfile(context.Background(), "test")
		assertUnreachable(t, err)
	})

	t.Run("RUN_SCHEDULE", func(t *testing.T) {
		_, err := c.RunSchedule(context.Background(), "test")
		assertUnreachable(t, err)
	})

	t.Run("USAGE_REFRESH", func(t *testing.T) {
		_, err := c.Usage(context.Background(), true)
		assertUnreachable(t, err)
	})

	t.Run("CHAT", func(t *testing.T) {
		_, errs := c.Chat(context.Background(), ChatRequest{})
		err := <-errs
		assertUnreachable(t, err)
	})
}

func TestApplyUpdateWaitsForDaemon(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/update/apply" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var req UpdateApplyRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if req.Version != "v0.1.999" || !req.Force {
			t.Errorf("unexpected update request: %+v", req)
		}
		select {
		case <-time.After(6 * time.Second):
			_, _ = w.Write([]byte(`{"installed":true,"message":"updated"}`))
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	c := New(strings.TrimPrefix(srv.URL, "http://"))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	result, err := c.ApplyUpdate(ctx, UpdateApplyRequest{Version: "v0.1.999", Force: true})
	if err != nil {
		t.Fatalf("ApplyUpdate: %v", err)
	}
	if !result.Installed || result.Message != "updated" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestDeleteAgentWaitsForDaemon(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/api/agents/jared" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var req map[string]string
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req["confirmation"] != "jared" {
			t.Errorf("unexpected delete request: %v, err %v", req, err)
		}
		select {
		case <-time.After(200 * time.Millisecond):
			_, _ = w.Write([]byte(`{"archive_path":"/a","archived_sessions":42}`))
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	c := New(strings.TrimPrefix(srv.URL, "http://"))
	// Shrink the shared client's 5s bound so the test need not outlast it.
	c.http.Timeout = 50 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	result, err := c.DeleteAgent(ctx, "jared", "jared")
	if err != nil {
		t.Fatalf("DeleteAgent: %v", err)
	}
	if result.ArchivedSessions != 42 {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestApplyUpdateHonorsCallerDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Read the complete request so net/http observes the cancellation.
		var req UpdateApplyRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		<-r.Context().Done()
	}))
	defer srv.Close()

	c := New(strings.TrimPrefix(srv.URL, "http://"))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := c.ApplyUpdate(ctx, UpdateApplyRequest{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ApplyUpdate error = %v, want context.DeadlineExceeded", err)
	}
}
