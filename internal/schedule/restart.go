package schedule

import (
	"log/slog"
	"time"

	podiomlog "github.com/Podiom/Podiom/internal/logging"
	cron "github.com/robfig/cron/v3"
)

// restartInterval uses the most recent persisted run only for the first tick.
// Cron calls Next serially. After that tick, use cron's ordinary relative delay.
type restartInterval struct {
	cadence cron.ConstantDelaySchedule
	lastRun time.Time
}

func (r *restartInterval) Next(now time.Time) time.Time {
	lastRun := r.lastRun
	r.lastRun = time.Time{}
	if lastRun.IsZero() {
		return r.cadence.Next(now)
	}
	if missedSlot(lastRun, r.cadence.Delay, now) {
		// Cron expects Next to be strictly after now. Catch up on the next
		// clock second, once, instead of replaying every missed interval.
		return now.Truncate(time.Second).Add(time.Second)
	}
	return lastRun.Add(r.cadence.Delay)
}

func (s *Scheduler) resumeInterval(name, every string) cron.Schedule {
	interval, err := time.ParseDuration(every)
	if err != nil || s.store == nil {
		return nil
	}
	runs, err := s.store.ListScheduleRuns(s.ctx, name, 1)
	if err != nil {
		s.log.Warn("interval schedule history unavailable", "event", "schedule", "schedule", name, podiomlog.ErrorAttr(err))
		return nil
	}
	if len(runs) == 0 {
		return nil
	}
	// SQLite's datetime('now') writes a UTC timestamp without an offset.
	lastRun, err := time.Parse(time.DateTime, runs[0].StartedAt)
	if err != nil {
		s.log.Warn("interval schedule start time invalid", "event", "schedule", "schedule", name, slog.String("run", runs[0].ID), podiomlog.ErrorAttr(err))
		return nil
	}
	return &restartInterval{cadence: cron.Every(interval), lastRun: lastRun}
}
