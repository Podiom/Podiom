package server

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/Podiom/Podiom/internal/config"
	"github.com/Podiom/Podiom/internal/core"
	"github.com/Podiom/Podiom/internal/notify"
	"github.com/Podiom/Podiom/internal/schedule"
	"github.com/Podiom/Podiom/internal/skills"
	"github.com/Podiom/Podiom/internal/store"
)

func TestMarkGoalDoneFromNotificationDeletesLinkedSchedules(t *testing.T) {
	t.Setenv(skills.EnvHome, t.TempDir())
	var sched *schedule.Scheduler
	srv, db, _ := newNotifyTestServerWithOptions(t, func(opts *Options) {
		sched = schedule.New(schedule.Options{Dir: opts.Paths.SchedulesDir, Core: opts.Core, Store: opts.Core.Store()})
		opts.Scheduler = sched
	})
	t.Cleanup(sched.Stop)
	ctx := context.Background()
	if _, err := srv.core.CreateAgent(ctx, core.CreateAgentRequest{Name: "atlas", Provider: config.ProviderClaude}); err != nil {
		t.Fatalf("create agent: %v", err)
	}
	goal := createGoalViaCore(t, srv, store.Goal{Title: "Complete this goal"})
	other := createGoalViaCore(t, srv, store.Goal{Title: "Keep working"})
	goalLinkedSchedule(t, sched, "goal-daily", goal.ID)
	goalLinkedSchedule(t, sched, "goal-weekly", goal.ID)
	goalLinkedSchedule(t, sched, "other-daily", other.ID)
	if got := schedulesForGoal(t, sched, goal.ID); len(got) != 2 {
		t.Fatalf("goal schedules before completion = %v, want 2", got)
	}

	if _, err := srv.core.ProposeGoalCompletion(ctx, goal.ID, "", "closing report"); err != nil {
		t.Fatalf("propose completion: %v", err)
	}
	n := seedNotification(t, db, store.Notification{
		Type: notify.TypeGoalCompletionProposed, GoalID: goal.ID,
		ResourceKind: string(notify.ResourceGoalCompletion), ResourceID: goal.ID, Actionable: true,
	})
	rr := postAction(t, srv, n.ID, string(notify.ActionMarkDone))
	if rr.Code != http.StatusOK {
		t.Fatalf("mark done status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	after, err := db.GetGoal(ctx, goal.ID)
	if err != nil || after.Status != store.GoalDone {
		t.Fatalf("goal after notification = %+v, err=%v, want done", after, err)
	}
	if got := schedulesForGoal(t, sched, goal.ID); len(got) != 0 {
		t.Fatalf("schedules still live after notification mark_done: %v", got)
	}
	for _, name := range []string{"goal-daily", "goal-weekly"} {
		if _, err := os.Stat(filepath.Join(srv.paths.SchedulesDir, name+".md")); !os.IsNotExist(err) {
			t.Fatalf("completed goal schedule %s should be gone: %v", name, err)
		}
	}
	if got := schedulesForGoal(t, sched, other.ID); len(got) != 1 || got[0] != "other-daily" {
		t.Fatalf("unrelated goal schedules = %v, want [other-daily]", got)
	}
	fresh, err := db.GetNotification(ctx, n.ID)
	if err != nil || fresh.ResolvedAt == "" {
		t.Fatalf("notification not resolved after completion: %+v, err=%v", fresh, err)
	}
}
