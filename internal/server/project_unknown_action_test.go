package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Podiom/Podiom/internal/projects"
	"github.com/Podiom/Podiom/internal/store"
)

// handleProject dispatches a handful of named sub-paths and then falls through
// to CRUD keyed on the id alone. Without a guard an unrecognised action reaches
// that CRUD, so DELETE on any unknown sub-path removes the project itself.
func TestProjectUnknownActionIsNotProjectCRUD(t *testing.T) {
	ctx := context.Background()
	_, srv, cleanup := newAgentAPITestServer(t)
	defer cleanup()
	if _, err := srv.core.CreateProject(ctx, projects.Project{ID: "mission-control", Name: "Mission Control"}); err != nil {
		t.Fatalf("create project: %v", err)
	}

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodDelete, "/api/projects/mission-control/repos"},
		{http.MethodDelete, "/api/projects/mission-control/settings"},
		{http.MethodGet, "/api/projects/mission-control/nope"},
	} {
		rr := httptest.NewRecorder()
		srv.handleProject(rr, httptest.NewRequest(tc.method, tc.path, nil))
		if rr.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404; body=%s", tc.method, tc.path, rr.Code, rr.Body.String())
		}
		if _, err := srv.core.GetProject(ctx, "mission-control"); err != nil {
			t.Fatalf("%s %s destroyed the project: %v", tc.method, tc.path, err)
		}
	}
}

// podiom_delete_project escapes the id into the path, which net/http decodes
// back before routing. A path-shaped id that does not exist must not resolve to
// the project named by its first segment.
func TestDeleteProjectWithPathShapedIDDoesNotHitAnotherProject(t *testing.T) {
	ctx := context.Background()
	_, srv, cleanup := newAgentAPITestServer(t)
	defer cleanup()
	if _, err := srv.core.CreateProject(ctx, projects.Project{ID: "mission-control", Name: "Mission Control"}); err != nil {
		t.Fatalf("create project: %v", err)
	}

	rr := httptest.NewRecorder()
	srv.handleProject(rr, httptest.NewRequest(http.MethodDelete, "/api/projects/mission-control%2Fcode", nil))
	if rr.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404; body=%s", rr.Code, rr.Body.String())
	}
	if _, err := srv.core.GetProject(ctx, "mission-control"); err != nil {
		t.Fatalf("deleting id %q destroyed a different project: %v", "mission-control/code", err)
	}
}

// The known actions must still route, so the guard cannot simply reject any
// non-empty action before the branches above it.
func TestProjectKnownActionsStillRoute(t *testing.T) {
	ctx := context.Background()
	_, srv, cleanup := newAgentAPITestServer(t)
	defer cleanup()
	if _, err := srv.core.CreateProject(ctx, projects.Project{ID: "mission-control", Name: "Mission Control"}); err != nil {
		t.Fatalf("create project: %v", err)
	}
	rr := httptest.NewRecorder()
	srv.handleProject(rr, httptest.NewRequest(http.MethodGet, "/api/projects/mission-control/instructions", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET instructions = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	srv.handleProject(rr, httptest.NewRequest(http.MethodGet, "/api/projects/mission-control", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET project = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
}

// handleTask carries the same shape, and the same DELETE fall-through.
func TestTaskUnknownActionIsNotTaskCRUD(t *testing.T) {
	ctx := context.Background()
	_, srv, cleanup := newAgentAPITestServer(t)
	defer cleanup()
	if _, err := srv.core.CreateProject(ctx, projects.Project{ID: "mission-control", Name: "Mission Control"}); err != nil {
		t.Fatalf("create project: %v", err)
	}
	task, err := srv.core.CreateTask(ctx, store.Task{ProjectID: "mission-control", Title: "Ship it"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	rr := httptest.NewRecorder()
	srv.handleTask(rr, httptest.NewRequest(http.MethodDelete, "/api/tasks/"+task.ID+"/sessions", nil))
	if rr.Code != http.StatusNotFound {
		t.Errorf("DELETE unknown task action = %d, want 404; body=%s", rr.Code, rr.Body.String())
	}
	if _, err := srv.core.GetTask(ctx, task.ID); err != nil {
		t.Fatalf("unknown sub-path destroyed the task: %v", err)
	}
}
