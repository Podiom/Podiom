package schedule

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Podiom/Podiom/internal/adapter"
	"github.com/Podiom/Podiom/internal/config"
	"github.com/Podiom/Podiom/internal/core"
	"github.com/Podiom/Podiom/internal/notify"
	"github.com/Podiom/Podiom/internal/projects"
	"github.com/Podiom/Podiom/internal/store"
)

func newTestScheduler(t *testing.T) (*Scheduler, *core.Core, config.Paths, func()) {
	t.Helper()
	home := t.TempDir()
	paths := config.NewPaths(home)
	if _, err := config.Scaffold(paths); err != nil {
		t.Fatalf("scaffold: %v", err)
	}
	if err := os.WriteFile(paths.BaseAgents, []byte("base layer\n"), 0o644); err != nil {
		t.Fatalf("write base agents: %v", err)
	}
	db, err := store.Open(paths.DB)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	fake := adapter.NewFake()
	fake.Responses = []string{"scheduled work done"}
	coreSvc, err := core.New(core.Options{Paths: paths, Store: db, Adapter: fake, DisableBackgroundWork: true})
	if err != nil {
		t.Fatalf("new core: %v", err)
	}
	if _, err := coreSvc.CreateAgent(context.Background(), core.CreateAgentRequest{Name: "jared", Provider: config.ProviderClaude}); err != nil {
		t.Fatalf("create agent: %v", err)
	}
	s := New(Options{Dir: paths.SchedulesDir, Core: coreSvc, Store: db})
	return s, coreSvc, paths, func() {
		s.Stop()
		if err := db.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}
	}
}

func TestRunNowCreatesScheduleSessionAndRunRecord(t *testing.T) {
	ctx := context.Background()
	s, c, paths, cleanup := newTestScheduler(t)
	defer cleanup()
	if _, err := c.CreateProject(ctx, projects.Project{ID: "mission-control", Name: "Mission Control"}); err != nil {
		t.Fatalf("create project: %v", err)
	}

	writeSchedule(t, paths.SchedulesDir, "morning.md", `---
agent: jared
cron: "0 7 * * *"
run_permission: preapproved
enabled: true
project: mission-control
---
Summarise the calendar.
`)

	run, err := s.RunNow(ctx, "morning")
	if err != nil {
		t.Fatalf("run now: %v", err)
	}
	if run.Status != store.RunSuccess {
		t.Fatalf("run status = %q, want success (%q)", run.Status, run.Error)
	}
	if run.Trigger != store.TriggerManual || run.SessionID == "" {
		t.Fatalf("unexpected run record: %+v", run)
	}

	sess, err := c.GetSession(ctx, run.SessionID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if sess.Origin != store.OriginSchedule || sess.ScheduleID != "morning" || sess.RunID != run.ID {
		t.Fatalf("session provenance wrong: %+v", sess)
	}
	if sess.ProjectID != "mission-control" || sess.InheritedProjectID != "mission-control" {
		t.Fatalf("session project binding = project %q inherited %q, want mission-control", sess.ProjectID, sess.InheritedProjectID)
	}

	runs, err := c.Store().ListScheduleRuns(ctx, "morning", 10)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("expected one recorded run, got %d", len(runs))
	}
}

func TestSchedulerLogsSyncAndManualRun(t *testing.T) {
	ctx := context.Background()
	var buf bytes.Buffer
	s, _, paths, cleanup := newTestScheduler(t)
	defer cleanup()
	s.log = slog.New(slog.NewTextHandler(&buf, nil))

	writeSchedule(t, paths.SchedulesDir, "morning.md", `---
agent: jared
cron: "0 7 * * *"
run_permission: preapproved
enabled: true
---
Summarise the calendar.
`)

	s.Sync()
	if _, err := s.RunNow(ctx, "morning"); err != nil {
		t.Fatalf("run now: %v", err)
	}
	logs := buf.String()
	for _, want := range []string{
		`event=schedule`,
		`msg="schedule scan started"`,
		`msg="schedule job registered"`,
		`msg="scheduled run started"`,
		`msg="scheduled run finished"`,
		`schedule=morning`,
		`trigger=manual`,
	} {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs missing %q:\n%s", want, logs)
		}
	}
}

func TestSyncRegistersEnabledNotDisabled(t *testing.T) {
	ctx := context.Background()
	s, _, paths, cleanup := newTestScheduler(t)
	defer cleanup()

	writeSchedule(t, paths.SchedulesDir, "on.md", `---
agent: jared
cron: "0 7 * * *"
enabled: true
---
do it
`)
	writeSchedule(t, paths.SchedulesDir, "off.md", `---
agent: jared
cron: "0 7 * * *"
enabled: false
---
do not
`)
	s.cron.Start() // entries only compute Next once the cron loop is running

	statuses, err := s.List(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	byName := map[string]Status{}
	for _, st := range statuses {
		byName[st.Name] = st
	}
	on, off := byName["on"], byName["off"]
	if !on.Enabled || on.NextRun == nil {
		t.Fatalf("enabled schedule should be registered with a next run: %+v", on)
	}
	if off.Enabled || off.NextRun != nil {
		t.Fatalf("disabled schedule must not be registered to fire: %+v", off)
	}
}

// webhookSchedule is the file a webhook test drives: no cadence, so the only
// way it can ever run is through its endpoint.
const webhookSchedule = `---
agent: jared
webhook: true
webhook_secret: s3cr3t
enabled: true
---
React to the push.
`

// TestSyncSkipsWebhookOnlySchedule pins that a schedule with no cadence is
// neither registered to fire on a clock nor reported as broken. Registering it
// would mean handing robfig/cron an empty spec, which errors and would surface
// as a parse error on a perfectly valid file.
func TestSyncSkipsWebhookOnlySchedule(t *testing.T) {
	ctx := context.Background()
	s, _, paths, cleanup := newTestScheduler(t)
	defer cleanup()

	writeSchedule(t, paths.SchedulesDir, "on-push.md", webhookSchedule)
	s.cron.Start()

	statuses, err := s.List(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(statuses) != 1 {
		t.Fatalf("expected one schedule, got %d: %+v", len(statuses), statuses)
	}
	st := statuses[0]
	if st.ParseError != "" {
		t.Fatalf("webhook-only schedule should be valid, got parse error %q", st.ParseError)
	}
	if st.NextRun != nil {
		t.Fatalf("webhook-only schedule has no cadence, so no next run: %+v", st.NextRun)
	}
	if !st.Webhook || st.WebhookSecret != "s3cr3t" {
		t.Fatalf("status should carry the webhook trigger: %+v", st)
	}
}

func TestPrepareWebhookRunByTitle(t *testing.T) {
	ctx := context.Background()
	s, c, _, cleanup := newTestScheduler(t)
	defer cleanup()

	st, err := s.Create(ctx, CreateParams{
		Name: "On Push", Agent: "jared", Webhook: true, Enabled: true, Body: "Review the push",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, run, err := s.PrepareWebhookRun(ctx, "On Push", st.WebhookSecret)
	if err != nil {
		t.Fatalf("prepare webhook by title: %v", err)
	}
	runs, err := c.Store().ListScheduleRuns(ctx, "on-push", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != run.ID {
		t.Fatalf("expected run %s in on-push history, got %+v", run.ID, runs)
	}
}

// TestWebhookRunRecordsTriggerAndPayload covers the happy path end to end: the
// secret authorizes, the run is recorded as webhook-triggered, and the request
// body reaches the agent's prompt so the run can react to what fired it.
func TestWebhookRunRecordsTriggerAndPayload(t *testing.T) {
	ctx := context.Background()
	s, c, paths, cleanup := newTestScheduler(t)
	defer cleanup()

	writeSchedule(t, paths.SchedulesDir, "on-push.md", webhookSchedule)

	sched, run, err := s.PrepareWebhookRun(ctx, "on-push", "s3cr3t")
	if err != nil {
		t.Fatalf("prepare webhook run: %v", err)
	}
	if run.Trigger != store.TriggerWebhook || run.Status != store.RunRunning {
		t.Fatalf("unexpected prepared run: %+v", run)
	}
	s.ExecuteWebhookRun(sched, run, `{"event":"push","ref":"main"}`)

	runs, err := c.Store().ListScheduleRuns(ctx, "on-push", 10)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("expected one recorded run, got %d", len(runs))
	}
	finished := runs[0]
	if finished.Status != store.RunSuccess {
		t.Fatalf("run status = %q, want success (%q)", finished.Status, finished.Error)
	}
	if finished.Trigger != store.TriggerWebhook || finished.SessionID == "" {
		t.Fatalf("unexpected finished run: %+v", finished)
	}

	messages, err := c.Store().ListMessages(ctx, finished.SessionID)
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	if len(messages) == 0 {
		t.Fatal("expected the run to have prompted the agent")
	}
	prompt := messages[0].Content
	for _, want := range []string{"React to the push.", "## Webhook payload", `{"event":"push","ref":"main"}`} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

// TestPrepareWebhookRunRejections pins that every way of failing authorization
// looks the same to the caller and leaves no run behind. The endpoint is
// reachable without the gateway token, so a rejection must not double as a
// probe for which schedules exist.
func TestPrepareWebhookRunRejections(t *testing.T) {
	ctx := context.Background()
	s, c, paths, cleanup := newTestScheduler(t)
	defer cleanup()

	writeSchedule(t, paths.SchedulesDir, "on-push.md", webhookSchedule)
	writeSchedule(t, paths.SchedulesDir, "clock-only.md", `---
agent: jared
cron: "0 7 * * *"
enabled: true
---
Tick.
`)

	cases := []struct {
		name     string
		schedule string
		secret   string
	}{
		{"wrong secret", "on-push", "guess"},
		{"empty secret", "on-push", ""},
		{"unknown schedule", "ghost", "s3cr3t"},
		{"schedule has no webhook trigger", "clock-only", "s3cr3t"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := s.PrepareWebhookRun(ctx, tc.schedule, tc.secret); !errors.Is(err, ErrWebhookUnauthorized) {
				t.Fatalf("err = %v, want ErrWebhookUnauthorized", err)
			}
			runs, err := c.Store().ListScheduleRuns(ctx, tc.schedule, 10)
			if err != nil {
				t.Fatalf("list runs: %v", err)
			}
			if len(runs) != 0 {
				t.Fatalf("a rejected webhook must not record a run, got %+v", runs)
			}
		})
	}
}

// TestPrepareWebhookRunRejectsDisabled pins that parking a schedule stops its
// webhook too — otherwise enabled: false would only be half an off switch.
func TestPrepareWebhookRunRejectsDisabled(t *testing.T) {
	ctx := context.Background()
	s, _, paths, cleanup := newTestScheduler(t)
	defer cleanup()

	writeSchedule(t, paths.SchedulesDir, "on-push.md", `---
agent: jared
webhook: true
webhook_secret: s3cr3t
enabled: false
---
React to the push.
`)

	if _, _, err := s.PrepareWebhookRun(ctx, "on-push", "s3cr3t"); !errors.Is(err, ErrWebhookDisabled) {
		t.Fatalf("err = %v, want ErrWebhookDisabled", err)
	}
}

// TestUpdateWebhookMintsAndRetiresSecret pins the rotation story: there is no
// separate rotate call, so toggling the trigger off and back on must produce a
// different secret rather than restoring the old one.
func TestUpdateWebhookMintsAndRetiresSecret(t *testing.T) {
	ctx := context.Background()
	s, _, _, cleanup := newTestScheduler(t)
	defer cleanup()

	created, err := s.Create(ctx, CreateParams{Name: "on-push", Agent: "jared", Webhook: true, Body: "React."})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !created.Webhook || created.WebhookSecret == "" {
		t.Fatalf("create should mint a secret: %+v", created)
	}
	first := created.WebhookSecret

	off := false
	parked, err := s.Update(ctx, "on-push", UpdateParams{Webhook: &off, Cron: strPtr("0 7 * * *")})
	if err != nil {
		t.Fatalf("update off: %v", err)
	}
	if parked.Webhook || parked.WebhookSecret != "" {
		t.Fatalf("turning the trigger off should retire its secret: %+v", parked)
	}

	on := true
	back, err := s.Update(ctx, "on-push", UpdateParams{Webhook: &on})
	if err != nil {
		t.Fatalf("update on: %v", err)
	}
	if back.WebhookSecret == "" || back.WebhookSecret == first {
		t.Fatalf("re-enabling should mint a fresh secret, got %q (was %q)", back.WebhookSecret, first)
	}
}

func strPtr(s string) *string { return &s }

func TestListIncludesScheduleBody(t *testing.T) {
	ctx := context.Background()
	s, _, paths, cleanup := newTestScheduler(t)
	defer cleanup()

	writeSchedule(t, paths.SchedulesDir, "morning.md", `---
agent: jared
cron: "0 7 * * *"
enabled: true
---
Summarise the calendar.
`)

	statuses, err := s.List(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(statuses) != 1 {
		t.Fatalf("expected one schedule, got %d: %+v", len(statuses), statuses)
	}
	if statuses[0].Body != "Summarise the calendar." {
		t.Fatalf("body = %q", statuses[0].Body)
	}
}

func TestCreatedBySession(t *testing.T) {
	tests := []struct {
		name      string
		sessionID string
		s         *Scheduler
		wantErr   error
		wantNames []string
	}{
		{name: "empty session id", sessionID: "", s: &Scheduler{}, wantErr: nil, wantNames: nil},
		{name: "whitespace session id", sessionID: "   ", s: &Scheduler{}, wantErr: nil, wantNames: nil},
		{name: "empty session id", sessionID: "123", s: &Scheduler{dir: t.TempDir()}, wantErr: nil, wantNames: nil},
		{name: "non matching session id", sessionID: "abc", s: &Scheduler{dir: writeDirWithSchedule(t, "good.md")}, wantErr: nil, wantNames: []string{}},
		{name: "one session", sessionID: "123", s: &Scheduler{dir: writeDirWithSchedule(t, "good.md")}, wantErr: nil, wantNames: []string{"good"}},
		{name: "multiple unsorted", sessionID: "123", s: &Scheduler{dir: writeDirWithSchedule(t, "b.md", "a.md")}, wantErr: nil, wantNames: []string{"a", "b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotNames, gotErr := tt.s.CreatedBySession(tt.sessionID)
			if gotErr != tt.wantErr {
				t.Fatalf("unexpected error, got: %v, want: %v", gotErr, tt.wantErr)
			}
			if !slices.Equal(gotNames, tt.wantNames) {
				t.Errorf("unexpected session names, got: %v, want: %v", gotNames, tt.wantNames)
			}
		})
	}
}

func TestRunNowFailsForMissingSchedule(t *testing.T) {
	ctx := context.Background()
	s, _, _, cleanup := newTestScheduler(t)
	defer cleanup()
	if _, err := s.RunNow(ctx, "ghost"); err == nil {
		t.Fatal("expected error for missing schedule, got nil")
	}
}

func TestDeleteRemovesFileRegistrationAndRuns(t *testing.T) {
	ctx := context.Background()
	s, c, paths, cleanup := newTestScheduler(t)
	defer cleanup()

	writeSchedule(t, paths.SchedulesDir, "morning.md", `---
agent: jared
cron: "0 7 * * *"
run_permission: preapproved
enabled: true
---
Summarise the calendar.
`)

	// A run creates history we expect Delete to clear.
	if _, err := s.RunNow(ctx, "morning"); err != nil {
		t.Fatalf("run now: %v", err)
	}

	if stem, err := s.Delete(ctx, "morning"); err != nil || stem != "morning" {
		t.Fatalf("delete schedule: stem=%q, err=%v", stem, err)
	}
	if _, err := os.Stat(paths.SchedulesDir + "/morning.md"); !os.IsNotExist(err) {
		t.Fatalf("schedule file should be gone: err = %v", err)
	}
	statuses, err := s.List(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, st := range statuses {
		if st.Name == "morning" {
			t.Fatalf("deleted schedule should not be listed: %+v", st)
		}
	}
	runs, err := c.Store().ListScheduleRuns(ctx, "morning", 10)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 0 {
		t.Fatalf("run history should be cleared, got %d", len(runs))
	}

	if _, err := s.Delete(ctx, "ghost"); err == nil {
		t.Fatal("expected error deleting a missing schedule")
	}
}

func TestPickupDueGoalReviews(t *testing.T) {
	ctx := context.Background()
	s, coreSvc, _, cleanup := newTestScheduler(t)
	defer cleanup()

	goal, err := coreSvc.CreateGoal(ctx, store.Goal{Title: "Ship docs", LeadAgent: "jared", ReviewEvery: "24h"})
	if err != nil {
		t.Fatalf("create goal: %v", err)
	}

	// Not yet due: the fresh next_review_at is a day away.
	s.pickupDueGoalReviews(ctx)
	events, err := coreSvc.ListGoalEvents(ctx, goal.ID, 0, 0)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	for _, ev := range events {
		if ev.Kind == store.GoalEventReviewStarted {
			t.Fatalf("review fired before it was due")
		}
	}

	// Make it overdue and tick: exactly one review fires, and the clock has
	// advanced BEFORE the run so an immediate second tick is a no-op.
	if err := s.store.SetGoalNextReview(ctx, goal.ID, "2000-01-01T00:00:00Z"); err != nil {
		t.Fatalf("backdate: %v", err)
	}
	s.pickupDueGoalReviews(ctx)
	s.pickupDueGoalReviews(ctx)

	events, err = coreSvc.ListGoalEvents(ctx, goal.ID, 0, 0)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	reviews := 0
	for _, ev := range events {
		if ev.Kind == store.GoalEventReviewStarted {
			reviews++
			sess, err := coreSvc.GetSession(ctx, ev.SessionID)
			if err != nil {
				t.Fatalf("get review session: %v", err)
			}
			if sess.Origin != store.OriginGoal || sess.GoalID != goal.ID {
				t.Fatalf("review session = %+v, want origin goal", sess)
			}
		}
	}
	if reviews != 1 {
		t.Fatalf("review sessions = %d, want exactly 1", reviews)
	}
	after, err := coreSvc.GetGoal(ctx, goal.ID)
	if err != nil {
		t.Fatalf("get goal: %v", err)
	}
	if after.NextReviewAt <= "2000-01-01T00:00:00Z" {
		t.Fatalf("next_review_at did not advance: %q", after.NextReviewAt)
	}

	// A paused goal never fires even when overdue.
	if _, err := coreSvc.TransitionGoal(ctx, goal.ID, store.GoalPaused, ""); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if err := s.store.SetGoalNextReview(ctx, goal.ID, "2000-01-01T00:00:00Z"); err != nil {
		t.Fatalf("backdate: %v", err)
	}
	s.pickupDueGoalReviews(ctx)
	events, _ = coreSvc.ListGoalEvents(ctx, goal.ID, 0, 0)
	reviews = 0
	for _, ev := range events {
		if ev.Kind == store.GoalEventReviewStarted {
			reviews++
		}
	}
	if reviews != 1 {
		t.Fatalf("paused goal fired a review (total %d)", reviews)
	}
}

func TestCreateRejectsBothCronAndEvery(t *testing.T) {
	for _, every := range []string{"6h", "null"} {
		t.Run(every, func(t *testing.T) {
			s, _, _, cleanup := newTestScheduler(t)
			defer cleanup()

			_, err := s.Create(context.Background(), CreateParams{
				Name: "digest", Agent: "jared", Body: "Summarise the inbox.",
				Cron: "0 9 * * *", Every: every,
			})
			if err == nil || !strings.Contains(err.Error(), "only one of cron or every") {
				t.Errorf("Create() error = %v, want a cadence conflict", err)
			}
			if _, err := os.Stat(s.pathFor("digest")); !os.IsNotExist(err) {
				t.Errorf("stat after rejected create = %v, want no schedule file", err)
			}
		})
	}
}

func TestCreatePersistsWildcardCron(t *testing.T) {
	const spec = "*/15 * * * *"
	s, _, _, cleanup := newTestScheduler(t)
	defer cleanup()

	created, err := s.Create(context.Background(), CreateParams{
		Name: "quarter-hourly", Agent: "jared", Cron: spec, Body: "Check the calendar.",
	})
	if err != nil {
		t.Fatalf("create schedule: %v", err)
	}
	sched, err := Parse(created.Path)
	if err != nil {
		t.Fatalf("read persisted schedule: %v", err)
	}
	if got := sched.CronSpec(); got != spec {
		t.Errorf("CronSpec() = %q, want %q", got, spec)
	}
}

// A schedule created for a goal records the goal's project in the file, for the
// same reason it records run_permission: yolo — the workspace its runs will use
// should be visible on disk, not only derived at fire time.
func TestCreateStampsGoalProject(t *testing.T) {
	ctx := context.Background()
	s, coreSvc, _, cleanup := newTestScheduler(t)
	defer cleanup()

	for _, id := range []string{"mission-control", "beta"} {
		if _, err := coreSvc.CreateProject(ctx, projects.Project{ID: id, Name: id}); err != nil {
			t.Fatalf("create project %q: %v", id, err)
		}
	}
	goal, err := coreSvc.CreateGoal(ctx, store.Goal{Title: "Ship it", LeadAgent: "jared", ProjectID: "mission-control"})
	if err != nil {
		t.Fatalf("create goal: %v", err)
	}

	inherited, err := s.Create(ctx, CreateParams{
		Name:   "goal-sched",
		Agent:  "jared",
		Cron:   "0 7 * * *",
		GoalID: goal.ID,
		Body:   "Do the recurring thing.",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if inherited.Project != "mission-control" {
		t.Fatalf("goal schedule project = %q, want mission-control", inherited.Project)
	}
	onDisk, err := os.ReadFile(inherited.Path)
	if err != nil {
		t.Fatalf("read schedule file: %v", err)
	}
	if !strings.Contains(string(onDisk), "project: mission-control") {
		t.Fatalf("goal's project is not visible on disk:\n%s", onDisk)
	}

	// Explicit wins: a goal's plan may put one schedule in another project.
	explicit, err := s.Create(ctx, CreateParams{
		Name:    "goal-sched-elsewhere",
		Agent:   "jared",
		Cron:    "0 8 * * *",
		GoalID:  goal.ID,
		Project: "beta",
		Body:    "Do the other thing.",
	})
	if err != nil {
		t.Fatalf("create with explicit project: %v", err)
	}
	if explicit.Project != "beta" {
		t.Fatalf("explicit schedule project = %q, want beta", explicit.Project)
	}

	// An unknown project fails at create time rather than producing a schedule
	// whose runs would silently land in no project at all.
	if _, err := s.Create(ctx, CreateParams{
		Name:    "bad-project",
		Agent:   "jared",
		Cron:    "0 9 * * *",
		Project: "nope",
		Body:    "Should not exist.",
	}); err == nil {
		t.Fatal("expected an unknown project to be rejected")
	}
}

// TestUpdatePreservesUnpatchedFields pins the contract that makes Update safe to
// hand an agent: a partial patch keeps everything it did not mention — including
// the creator attribution and the body — and parking a schedule stops it firing
// without destroying it.
func TestUpdatePreservesUnpatchedFields(t *testing.T) {
	ctx := context.Background()
	s, coreSvc, _, cleanup := newTestScheduler(t)
	defer cleanup()

	if _, err := coreSvc.CreateProject(ctx, projects.Project{ID: "mission-control", Name: "Mission Control"}); err != nil {
		t.Fatalf("create project: %v", err)
	}
	created, err := s.Create(ctx, CreateParams{
		Name:             "morning",
		Agent:            "jared",
		Cron:             "0 7 * * *",
		GoalID:           "goal-1",
		Project:          "mission-control",
		CreatedBySession: "sess-1",
		CreatedByAgent:   "jared",
		Body:             "Summarise the calendar.",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !created.Enabled {
		t.Fatalf("a freshly created schedule should be armed")
	}

	parked := false
	updated, err := s.Update(ctx, "morning", UpdateParams{Enabled: &parked})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Enabled {
		t.Errorf("enabled=false did not park the schedule")
	}
	if updated.Body != "Summarise the calendar." {
		t.Errorf("body was lost: %q", updated.Body)
	}
	if updated.CreatedBySession != "sess-1" || updated.CreatedByAgent != "jared" {
		t.Errorf("update dropped the creator attribution: %+v", updated)
	}
	if updated.GoalID != "goal-1" {
		t.Errorf("update dropped the goal link: %q", updated.GoalID)
	}
	if updated.Project != "mission-control" {
		t.Errorf("update dropped the project binding: %q", updated.Project)
	}
	// Parking unregisters the cron job; the file itself stays on disk.
	if updated.NextRun != nil {
		t.Errorf("a parked schedule should have no next run, got %v", updated.NextRun)
	}
	if _, err := os.Stat(updated.Path); err != nil {
		t.Errorf("parked schedule file should still exist: %v", err)
	}

	// Cadence is exclusive: switching to `every` clears `cron` without the caller
	// having to blank it.
	every := "6h"
	switched, err := s.Update(ctx, "morning", UpdateParams{Every: &every})
	if err != nil {
		t.Fatalf("update cadence: %v", err)
	}
	if switched.Every != "6h" || switched.Cron != "" {
		t.Errorf("cadence switch left both set: cron=%q every=%q", switched.Cron, switched.Every)
	}
}

// TestUpdateRejectsBadPatchWithoutTouchingTheFile keeps a broken edit from
// replacing a working schedule.
func TestUpdateRejectsBadPatchWithoutTouchingTheFile(t *testing.T) {
	ctx := context.Background()
	s, _, _, cleanup := newTestScheduler(t)
	defer cleanup()

	if _, err := s.Create(ctx, CreateParams{
		Name:  "morning",
		Agent: "jared",
		Cron:  "0 7 * * *",
		Body:  "Summarise the calendar.",
	}); err != nil {
		t.Fatalf("create: %v", err)
	}

	blank := ""
	if _, err := s.Update(ctx, "morning", UpdateParams{Body: &blank}); err == nil {
		t.Fatal("expected an empty body to be rejected")
	}
	after, err := s.Status(ctx, "morning")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if after.Body != "Summarise the calendar." {
		t.Errorf("rejected patch still modified the file: %q", after.Body)
	}

	armed := true
	if _, err := s.Update(ctx, "nope", UpdateParams{Enabled: &armed}); err == nil {
		t.Error("expected an unknown schedule to error")
	}
}

// TestScheduleSuccessNotifiesWithTheAgentsAnswer drives a scheduled run end to end and
// checks the notification reports what the agent did rather than only that the run
// finished. The scheduler reads the answer after RunScheduled has drained the turn's
// events, so this covers the third of the three completion producers.
func TestScheduleSuccessNotifiesWithTheAgentsAnswer(t *testing.T) {
	fake := adapter.NewFake()
	fake.Responses = []string{"## Summary\nSummarised eleven events; two need a decision."}
	s, dir := newScheduleNotificationTestScheduler(t, fake)
	writeSchedule(t, dir, "morning.md", `---
agent: jared
cron: "0 7 * * *"
run_permission: preapproved
enabled: true
---
Summarise the calendar.
`)

	run, err := s.RunNow(context.Background(), "morning")
	if err != nil {
		t.Fatalf("run now: %v", err)
	}
	if run.Status != store.RunSuccess {
		t.Fatalf("run status = %q, want success (%q)", run.Status, run.Error)
	}

	row := waitForScheduleNotification(t, s.store, notify.TypeScheduleSucceeded)
	want := "Summary Summarised eleven events; two need a decision."
	if row.Body != want {
		t.Errorf("body = %q, want the agent's closing words %q", row.Body, want)
	}
}

func TestScheduleEmptyTurnReportsOutcome(t *testing.T) {
	const profile = "private-profile"
	for _, tt := range []struct {
		name       string
		events     []adapter.Event
		status     store.RunStatus
		goalStatus store.GoalRunStatus
		notice     string
	}{
		{"signed out", []adapter.Event{{Kind: adapter.EventAuthRequired}}, store.RunError, store.GoalRunFailed, notify.TypeScheduleFailed},
		{"no work", []adapter.Event{{Kind: adapter.EventTurnDone}}, store.RunSuccess, store.GoalRunSucceeded, notify.TypeScheduleSucceeded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			fake := adapter.NewFake()
			fake.Script = tt.events
			s, dir := newScheduleNotificationTestScheduler(t, fake, config.Profile{
				Name: profile, Provider: config.ProviderClaude, ConfigDir: t.TempDir(),
			})
			goal, err := s.core.CreateGoal(ctx, store.Goal{Title: "Check the calendar", LeadAgent: "jared"})
			if err != nil {
				t.Fatal(err)
			}
			writeSchedule(t, dir, "morning.md", `---
agent: jared
cron: "0 7 * * *"
provider: claude
profile: `+profile+`
model: sonnet
effort: medium
enabled: true
goal_id: `+goal.ID+`
---
Summarise the calendar.
`)

			run, err := s.RunNow(ctx, "morning")
			if run.Status != tt.status || (err != nil) != (tt.status == store.RunError) {
				t.Fatalf("run status = %q, error = %v, want %q", run.Status, err, tt.status)
			}
			if answer := s.core.TurnAnswer(ctx, run.SessionID); answer != "" {
				t.Fatalf("empty turn answer = %q", answer)
			}
			runs, err := s.core.ListGoalRuns(ctx, goal.ID, 1)
			if err != nil || len(runs) != 1 || runs[0].Status != tt.goalStatus {
				t.Fatalf("goal runs = %+v, error = %v, want one %q run", runs, err, tt.goalStatus)
			}
			row := waitForScheduleNotification(t, s.store, tt.notice)
			if tt.status == store.RunSuccess {
				return
			}
			for _, detail := range []string{run.Error, row.Body} {
				if !strings.Contains(detail, "signed out") || strings.Contains(detail, profile) {
					t.Errorf("failure detail = %q, want generic sign-in guidance", detail)
				}
			}
			history, err := s.core.History(ctx, run.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(history, func(msg store.Message) bool {
				return msg.Kind == store.KindError && strings.Contains(msg.Content, profile)
			}) {
				t.Error("schedule transcript is missing the account-specific diagnostic")
			}

			// A reply in the completed schedule's session is an attended turn.
			events, err := s.core.StreamTurn(ctx, run.SessionID, "Try again.", core.TurnOptions{})
			if err != nil {
				t.Fatal(err)
			}
			var auth *core.AuthRequired
			for event := range events {
				switch event.Kind {
				case adapter.EventAuthRequired:
					auth = event.AuthRequired
				case "error":
					t.Errorf("attended turn emitted an extra terminal error: %q", event.Content)
				}
			}
			if auth == nil || auth.Profile != profile {
				t.Errorf("attended sign-in event = %+v, want profile %q", auth, profile)
			}
		})
	}
}

func newScheduleNotificationTestScheduler(t *testing.T, fake *adapter.Fake, profiles ...config.Profile) (*Scheduler, string) {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	paths := config.NewPaths(home)
	if _, err := config.Scaffold(paths); err != nil {
		t.Fatalf("scaffold: %v", err)
	}
	if err := os.WriteFile(paths.BaseAgents, []byte("base layer\n"), 0o644); err != nil {
		t.Fatalf("write base agents: %v", err)
	}
	db, err := store.Open(paths.DB)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	engine := notify.New(notify.Options{Store: db})
	t.Cleanup(engine.Close)

	coreSvc, err := core.New(core.Options{
		Paths: paths, Store: db, Adapter: fake, Profiles: profiles,
		DisableBackgroundWork: true, Notifications: engine,
	})
	if err != nil {
		t.Fatalf("new core: %v", err)
	}
	if _, err := coreSvc.CreateAgent(ctx, core.CreateAgentRequest{Name: "jared", Provider: config.ProviderClaude}); err != nil {
		t.Fatalf("create agent: %v", err)
	}
	s := New(Options{Dir: paths.SchedulesDir, Core: coreSvc, Store: db, Notifications: engine})
	t.Cleanup(s.Stop)
	return s, paths.SchedulesDir
}

// waitForScheduleNotification polls for a stored notification of a type. The engine's
// worker is asynchronous, so the test waits on the effect rather than the publish.
func waitForScheduleNotification(t *testing.T, db *store.Store, notifType string) store.Notification {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		list, err := db.ListNotifications(context.Background(), store.NotificationFilter{Limit: 200})
		if err != nil {
			t.Fatalf("list notifications: %v", err)
		}
		for _, row := range list {
			if row.Type == notifType {
				return row
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s notification was stored", notifType)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func writeDirWithSchedule(t *testing.T, names ...string) string {
	t.Helper()
	content := "---\nagent: jared\nevery: 1h\ncreated_by_session: 123\n---\nwork\n"
	dir := t.TempDir()
	for _, name := range names {
		writeSchedule(t, dir, name, content)
	}
	return dir
}

// TestWithWebhookPayloadKeepsValidUTF8 pins the webhook payload cap to a rune
// boundary. A raw slice at webhookPayloadLimit splits a multi-byte character
// and hands the agent invalid UTF-8. The kept payload must stay valid and must
// still be at most webhookPayloadLimit bytes.
func TestWithWebhookPayloadKeepsValidUTF8(t *testing.T) {
	kept := func(t *testing.T, got string) string {
		t.Helper()
		start := strings.Index(got, "```\n")
		end := strings.LastIndex(got, "\n…(truncated)")
		if start < 0 || end < start {
			t.Fatalf("no truncated payload block in %q", got)
		}
		return got[start+len("```\n") : end]
	}

	// One ASCII byte shifts every "é" so the cut lands inside one.
	split := "a" + strings.Repeat("é", webhookPayloadLimit/2)
	got := withWebhookPayload("body", split)
	if !utf8.ValidString(got) {
		t.Fatal("withWebhookPayload produced invalid UTF-8")
	}
	if n := len(kept(t, got)); n > webhookPayloadLimit || n < webhookPayloadLimit-1 {
		t.Fatalf("kept payload = %d bytes, want %d or %d", n, webhookPayloadLimit-1, webhookPayloadLimit)
	}

	ascii := withWebhookPayload("body", strings.Repeat("a", webhookPayloadLimit+100))
	if n := len(kept(t, ascii)); n != webhookPayloadLimit {
		t.Fatalf("ascii cap = %d bytes, want %d", n, webhookPayloadLimit)
	}

	short := withWebhookPayload("body", "café")
	if !strings.Contains(short, "```\ncafé\n```") || strings.Contains(short, "truncated") {
		t.Fatalf("short payload changed: %q", short)
	}
}

func TestStatusAndUpdateFindScheduleByListedName(t *testing.T) {
	ctx := context.Background()
	s, _, _, cleanup := newTestScheduler(t)
	defer cleanup()

	// A hand-authored file keeps its filename casing: List reports "Weekly-Report".
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeSchedule(t, s.dir, "Weekly-Report.md", "---\nagent: jared\ncron: \"0 3 * * *\"\nrun_permission: preapproved\nenabled: true\n---\n\nwrite the weekly report\n")
	if _, err := s.Status(ctx, "Weekly-Report"); err != nil {
		t.Fatalf("status Weekly-Report: %v", err)
	}
	parked := false
	if _, err := s.Update(ctx, "Weekly-Report", UpdateParams{Enabled: &parked}); err != nil {
		t.Fatalf("update Weekly-Report: %v", err)
	}

	// A schedule created from a human title is filed under its slug, and the
	// title is still the name callers use to reach it.
	if _, err := s.Create(ctx, CreateParams{Name: "My Schedule", Agent: "jared", Cron: "0 7 * * *", Body: "Summarise the calendar."}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := s.Status(ctx, "My Schedule"); err != nil {
		t.Fatalf("status My Schedule: %v", err)
	}
	if _, err := s.Update(ctx, "My Schedule", UpdateParams{Enabled: &parked}); err != nil {
		t.Fatalf("update My Schedule: %v", err)
	}
}

func TestRunNowAndDeleteFindScheduleByListedName(t *testing.T) {
	for _, name := range []string{"Morning Digest", "morning-digest"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, c, _, cleanup := newTestScheduler(t)
			defer cleanup()
			const stem = "morning-digest"
			if _, err := s.Create(ctx, CreateParams{
				Name: "Morning Digest", Agent: "jared", Cron: "0 7 * * *",
				RunPermission: "preapproved", Body: "Summarise the calendar.",
			}); err != nil {
				t.Fatalf("create: %v", err)
			}
			if _, err := s.Status(ctx, name); err != nil {
				t.Fatalf("status: %v", err)
			}
			parked := false
			if _, err := s.Update(ctx, name, UpdateParams{Enabled: &parked}); err != nil {
				t.Fatalf("update: %v", err)
			}
			if _, err := s.RunNow(ctx, name); err != nil {
				t.Errorf("run now: %v", err)
				// Seed history via the established slug path to test Delete independently.
				if _, err := s.RunNow(ctx, stem); err != nil {
					t.Fatalf("run now by slug: %v", err)
				}
			}
			if runs, err := c.Store().ListScheduleRuns(ctx, stem, 10); err != nil || len(runs) != 1 {
				t.Fatalf("expected one run under %q: %v, %v", stem, runs, err)
			}
			if deleted, err := s.Delete(ctx, name); err != nil || deleted != stem {
				t.Fatalf("delete: stem=%q, want %q, err=%v", deleted, stem, err)
			}
			if _, err := s.Status(ctx, stem); err == nil {
				t.Fatal("deleted schedule still has status")
			}
			if runs, err := c.Store().ListScheduleRuns(ctx, stem, 10); err != nil || len(runs) != 0 {
				t.Fatalf("expected no run history under %q: %v, %v", stem, runs, err)
			}
		})
	}
}
