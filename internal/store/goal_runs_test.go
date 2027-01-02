package store

import (
	"context"
	"errors"
	"testing"
)

func TestRunningGoalRunByGoalMeansTheLeadRun(t *testing.T) {
	ctx := context.Background()
	db := openGoalStore(t)
	goal, err := db.CreateGoal(ctx, Goal{Title: "Ship it", LeadAgent: "atlas"})
	if err != nil {
		t.Fatal(err)
	}

	createRun := func(kind GoalRunKind, startedAt string) GoalRun {
		t.Helper()
		run, err := db.CreateGoalRun(ctx, GoalRun{
			GoalID: goal.ID, SessionID: "sess-" + string(kind),
			Kind: kind, AgentName: "atlas",
		})
		if err != nil {
			t.Fatal(err)
		}
		// Explicit times keep the selection assertions independent of clock
		// resolution: newer non-lead runs must never win over the lead run.
		if _, err := db.db.ExecContext(ctx, "UPDATE goal_runs SET started_at = ? WHERE id = ?", startedAt, run.ID); err != nil {
			t.Fatal(err)
		}
		return run
	}

	expectNoLead := func() {
		t.Helper()
		run, err := db.GetRunningGoalRunByGoal(ctx, goal.ID)
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("lead lookup returned kind %q, err = %v, want ErrNotFound", run.Kind, err)
		}
	}

	expectNoLead()
	for _, kind := range []GoalRunKind{GoalRunTask, GoalRunSchedule, GoalRunConversation} {
		run := createRun(kind, "2026-01-01 00:00:02")
		expectNoLead()
		// The session lookup deliberately includes all kinds.
		got, err := db.GetRunningGoalRunBySession(ctx, run.SessionID)
		if err != nil || got.ID != run.ID {
			t.Errorf("session lookup for %q = %q, err = %v, want %q", kind, got.ID, err, run.ID)
		}
	}

	for _, kind := range []GoalRunKind{GoalRunPlanning, GoalRunReview} {
		run := createRun(kind, "2026-01-01 00:00:01")
		lead, err := db.GetRunningGoalRunByGoal(ctx, goal.ID)
		if err != nil || lead.ID != run.ID {
			t.Errorf("lead lookup = %q (kind %q), err = %v, want %q (kind %q)", lead.ID, lead.Kind, err, run.ID, kind)
		}
		if _, err := db.FinishGoalRun(ctx, run.ID, GoalRunSucceeded, ""); err != nil {
			t.Fatal(err)
		}
		expectNoLead()
	}
}
