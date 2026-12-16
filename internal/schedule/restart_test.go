package schedule

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Podiom/Podiom/internal/store"
)

func TestStartResumesIntervalFromPersistedRun(t *testing.T) {
	ctx := context.Background()
	s, c, paths, cleanup := newTestScheduler(t)
	defer cleanup()

	now := time.Now().UTC().Truncate(time.Second)
	futureDue := now.Add(12 * time.Hour)
	for _, tc := range []struct {
		name, timing, enabled string
		lastRun               time.Time
	}{
		{"future", "every: 24h", "true", futureDue.Add(-24 * time.Hour)},
		{"overdue", "every: 24h", "true", now.Add(-7 * 24 * time.Hour)},
		{"never", "every: 24h", "true", time.Time{}},
		{"disabled", "every: 24h", "false", now.Add(-7 * 24 * time.Hour)},
		{"wall-clock", fmt.Sprintf(`cron: "CRON_TZ=UTC 0 %d * * *"`, (now.Hour()+12)%24), "true", now.Add(-7 * 24 * time.Hour)},
	} {
		writeSchedule(t, paths.SchedulesDir, tc.name+".md", strings.Join([]string{
			"---", "agent: jared", tc.timing, "enabled: " + tc.enabled, "---", "Run a test task.", "",
		}, "\n"))
		if tc.lastRun.IsZero() {
			continue
		}
		run, err := c.Store().CreateScheduleRun(ctx, store.ScheduleRun{
			ScheduleName: tc.name, Trigger: store.TriggerCron, Status: store.RunSuccess,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Store().DB().ExecContext(ctx, `UPDATE schedule_runs SET started_at = ? WHERE id = ?`,
			tc.lastRun.Format(time.DateTime), run.ID); err != nil {
			t.Fatal(err)
		}
	}

	s.Start()
	if next := s.nextRun("future"); next == nil || !next.Equal(futureDue) {
		t.Errorf("future interval: next run = %v, want %s", next, futureDue)
	}
	if next := s.nextRun("never"); next == nil || next.Before(now.Add(24*time.Hour)) {
		t.Errorf("never-run interval: next run = %v, want a normal interval from startup", next)
	}
	if next := s.nextRun("disabled"); next != nil {
		t.Errorf("disabled schedule should not gain a next run: %v", next)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		runs, err := c.Store().ListScheduleRuns(ctx, "overdue", 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) == 2 && runs[0].Status == store.RunSuccess && runs[0].SessionID != "" {
			break
		}
		if len(runs) > 2 || time.Now().After(deadline) {
			t.Fatalf("want one completed catch-up run in addition to history, got %+v", runs)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if next := s.nextRun("overdue"); next == nil || next.Before(now.Add(24*time.Hour)) {
		t.Errorf("catch-up should return to the interval: next run = %v", next)
	}
	for _, name := range []string{"disabled", "wall-clock"} {
		runs, err := c.Store().ListScheduleRuns(ctx, name, 10)
		if err != nil || len(runs) != 1 {
			t.Errorf("%s must not catch up: runs=%+v, err=%v", name, runs, err)
		}
	}
}
