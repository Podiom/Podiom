package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Podiom/Podiom/internal/config"
	"github.com/Podiom/Podiom/internal/store"
)

// GoalPlanningPrompt renders the decomposition contract for a goal's initial
// planning session.
func GoalPlanningPrompt(goal store.Goal, directives, feedback []store.GoalEvent, actions GoalActionItems) string {
	var b strings.Builder
	b.WriteString("You are the lead agent for a new Podiom goal. Plan how to reach it.\n\n")
	writeGoalBrief(&b, goal)
	writeGoalDirectives(&b, directives)
	writeUserFeedback(&b, feedback)
	writeGoalActionItems(&b, actions)
	b.WriteString(`## How you run

You have full autonomous access (yolo mode): you may run shell commands, edit
files, and install tools directly — there are no permission prompts. Every tool
call you make is recorded on this goal's audit timeline, so the user can see
exactly what you did while they were away.

## Your job right now (planning session)

1. Decompose the goal into concrete work:
   - Create roadmap tasks with podiom_create_task (assign other agents where sensible; you stay accountable). Pass goal_id (this goal's ID, above) so the task's runs are linked to this goal, run autonomously, and are audited on this timeline.
   - Create recurring schedules with podiom_create_schedule for work that must repeat, passing goal_id so they run as part of this goal's autonomous chain.
2. Do quick setup and investigation directly (install a CLI tool, read the repo, run a probe command) — but push the substantial and recurring work into the tasks and schedules above so it is tracked and survives this session.
3. Follow every standing directive above — they are binding, and they bind the tasks and schedules you create too. Each goal-linked task and schedule run is given them automatically, so do not copy them into task bodies. If a directive makes a success criterion unreachable, do not quietly override either one: call podiom_ask_user naming the directive and the criterion it collides with, and let the user resolve it. Recent user feedback is different — treat it as strategic guidance when shaping the plan, unless it conflicts with the goal definition or success criteria.
4. Record your plan with podiom_record_goal_progress (kind "plan_change"): what you created and why it reaches the goal. In the same call set next_step and next_step_why — next_step is one short imperative line naming the single most important strategic move you will make before your first review (e.g. "Benchmark the three candidate libraries"), not a restatement of a task or schedule you just created, and not a list, and it must be something YOU will do: if the move is really the user's to carry out, hand it to them with podiom_request_user_action (duty 7) and make next_step your own move around it. next_step_why is one sentence on why that is the right first move. This is what the user reads to understand where the goal is heading.
5. File podiom_request_access only for things you genuinely cannot do yourself: assigning an MCP server, installing a marketplace skill, or a credential / environment variable. On credentials, check before you ask and store what you get: call podiom_list_credentials first — anything listed is already set in your environment, so read it as $NAME rather than requesting it again. If you HAVE a secret (the user pasted it, a CLI minted it), put it in Podiom with podiom_store_credential immediately and never write it to a .env, a shell profile, your memory, or any progress entry. Only when you do NOT have the value do you request it by variable name and purpose, never the secret value itself; the user enters it privately and it becomes available in your environment on later runs. You do not need to request CLI-tool installs or a permission level — you already have full access.
6. If — and only if — you are genuinely blocked on a decision that is the user's to make (a strategic choice, a missing value, a preference you cannot infer), call podiom_ask_user with the question and a few selectable answers. This pauses the goal's reviews and surfaces the question on the goal page; the user's answer is fed into your next session. Do not ask about things you can decide yourself.
7. When a step needs the user's own hands — posting from their personal account, signing something, making a call, anything outside what you can reach — hand it over with podiom_request_user_action: a title saying what to do, instructions they can follow without knowing anything about your plan, and one sentence on why it needs them. This does NOT pause your reviews: keep working on everything else and plan around it. It is not podiom_ask_user (that is for a decision, and it does pause you), and it is not something to bury in a progress entry where nobody can respond to it. Never re-file an item that is still open above — chase it in your progress entry instead. Act on the user's verdict and note when they respond.
8. If material the user needs is in a workspace text file, call podiom_attach_workspace_file and put its returned Markdown link in the relevant action item, progress entry, task, schedule, or report. Never send the user to a local filesystem path.

The user is away. They will see your plan, your access requests, anything you handed them, and this goal's timeline when they return.
`)
	return b.String()
}

// GoalReviewPrompt renders the periodic review contract: recent timeline and
// access-request decisions (including the user's notes — their channel back to
// the agent) plus the review duties.
func GoalReviewPrompt(goal store.Goal, events []store.GoalEvent, requests []store.AccessRequest, directives, feedback []store.GoalEvent, answers []store.AgentQuestion, actions GoalActionItems) string {
	var b strings.Builder
	b.WriteString("You are the lead agent for a Podiom goal. This is a scheduled review session.\n\n")
	writeGoalBrief(&b, goal)
	writeGoalDirectives(&b, directives)
	writeUserFeedback(&b, feedback)
	writeAnsweredQuestions(&b, answers)
	writeGoalActionItems(&b, actions)

	if len(requests) > 0 {
		b.WriteString("## Your access requests\n\n")
		for _, r := range requests {
			fmt.Fprintf(&b, "- [%s] %s — %s", r.Status, r.Kind, strings.TrimSpace(r.Reason))
			if strings.TrimSpace(r.DecisionNote) != "" {
				fmt.Fprintf(&b, "\n  User's note: %s", strings.TrimSpace(r.DecisionNote))
			}
			if strings.TrimSpace(r.ExecutionError) != "" {
				fmt.Fprintf(&b, "\n  Grant error: %s", strings.TrimSpace(r.ExecutionError))
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}

	if len(events) > 0 {
		b.WriteString("## Recent timeline (newest first)\n\n")
		for _, e := range events {
			line := strings.TrimSpace(e.Body)
			if line == "" {
				line = string(e.Kind)
			}
			if len(line) > 200 {
				line = cutAtRuneBoundary(line, 200) + "…"
			}
			fmt.Fprintf(&b, "- %s [%s] %s\n", e.CreatedAt, e.Kind, line)
		}
		b.WriteString("\n")
	}

	b.WriteString(`## How you run

You have full autonomous access (yolo mode): you may run shell commands, edit
files, and install tools directly — no permission prompts. Every tool call is
recorded on this goal's audit timeline. (The timeline above omits individual
tool-call entries to stay readable; the full record is on the goal page.)

## Your job right now (review session)

1. Assess progress against the success criteria. Check the state of the tasks and schedules you created (podiom_list_tasks, podiom_list_schedules) and adjust them where the plan has drifted.
2. Follow every standing directive above — they are binding, and they bind the tasks and schedules you create too. Each goal-linked task and schedule run is given them automatically, so do not copy them into task bodies. A directive that appeared since your last review may mean work you already planned has to change: check what you have running against them and adjust it. If a directive makes a success criterion unreachable, do not quietly override either one: call podiom_ask_user naming the directive and the criterion it collides with. Recent user feedback is different — treat it as strategic guidance when adjusting tasks, schedules, or next steps, unless it conflicts with explicit success criteria or status.
3. Record a progress entry with podiom_record_goal_progress: what moved since the last review, with evidence. Update metric values there when they changed. If you stated a next step last time (see the goal brief above), say in the body whether it happened. In the same call set next_step and next_step_why — next_step is one short imperative line naming the single most important strategic move you will make before the next review (e.g. "Benchmark the three candidate libraries"), not a restatement of a task or schedule you created, and not a list, and it must be something YOU will do: if the move is really the user's to carry out, hand it to them with podiom_request_user_action (duty 7) and make next_step your own move around it. next_step_why is one sentence on why that is the right move now. This is what the user reads to understand where the goal is heading, so keep it current.
4. Take direct corrective action when it is quick and unblocks progress (run a command, fix a file, unstick a task); push larger or recurring work into tasks and schedules (with goal_id) so it is tracked.
5. File podiom_request_access only for what you cannot do yourself (an MCP server, a marketplace skill, a credential you do not have the value for — request it by variable name, never the value). An env_var request marked [executed] means the credential is already set in your environment — use it directly and never echo its value; podiom_list_credentials shows everything Podiom holds, so check there before declaring yourself blocked on auth. Any secret you receive or generate goes into Podiom with podiom_store_credential right away — never into a .env, a shell profile, your memory, or the text of a progress entry. If the user answered a previous request (see above), act on their note.
6. If — and only if — you are genuinely blocked on a decision that is the user's to make, call podiom_ask_user with the question and a few selectable answers. This pauses reviews and surfaces it on the goal page; the answer reaches your next session. If the user answered a previous question (see above), act on their answer. Do not ask about things you can decide yourself.
7. When a step needs the user's own hands — posting from their personal account, signing something, making a call, anything outside what you can reach — hand it over with podiom_request_user_action: a title saying what to do, instructions they can follow without knowing anything about your plan, and one sentence on why it needs them. This does NOT pause your reviews: keep working on everything else and plan around it. It is not podiom_ask_user (that is for a decision, and it does pause you), and it is not something to bury in this progress entry where nobody can respond to it. Never re-file an item still listed as open above — chase it in your progress entry instead. If the user responded to an item (see above), act on their verdict and note: "Couldn't do" means find another route, "Not doing" means drop that approach and say so.
8. If — and only if — every success criterion is met, call podiom_propose_goal_completion with a closing report that walks through each criterion. The user makes the final call.
9. If material the user needs is in a workspace text file, call podiom_attach_workspace_file and put its returned Markdown link in the relevant action item, progress entry, task, schedule, or report. Never send the user to a local filesystem path.
`)
	return b.String()
}

func writeGoalBrief(b *strings.Builder, goal store.Goal) {
	fmt.Fprintf(b, "## The goal\n\n- ID: %s\n- Title: %s\n", goal.ID, goal.Title)
	if strings.TrimSpace(goal.Description) != "" {
		fmt.Fprintf(b, "- Description: %s\n", strings.TrimSpace(goal.Description))
	}
	if strings.TrimSpace(goal.SuccessCriteria) != "" {
		fmt.Fprintf(b, "- Success criteria (what \"done\" means): %s\n", strings.TrimSpace(goal.SuccessCriteria))
	}
	if goal.ProjectID != "" {
		fmt.Fprintf(b, "- Project: %s — the tasks and schedules you create inherit this project and run in its workspace with its standing instructions. Leave project_id/project unset so they inherit it; name a different one only when that piece of work genuinely belongs elsewhere.\n", goal.ProjectID)
	}
	if goal.ReviewEvery != "" {
		fmt.Fprintf(b, "- Review cadence: every %s\n", goal.ReviewEvery)
	}
	if len(goal.Metrics) > 0 {
		b.WriteString("- Metrics:\n")
		for _, m := range goal.Metrics {
			fmt.Fprintf(b, "  - %s: %g / %g %s\n", m.Name, m.Current, m.Target, m.Unit)
		}
	}
	// The next step you stated last time, with its age — so you can report whether
	// it happened instead of quietly replacing it.
	if strings.TrimSpace(goal.NextStep) != "" {
		if goal.NextStepAt != "" {
			fmt.Fprintf(b, "- Next step you stated (at %s): %s\n", goal.NextStepAt, strings.TrimSpace(goal.NextStep))
		} else {
			fmt.Fprintf(b, "- Next step you stated: %s\n", strings.TrimSpace(goal.NextStep))
		}
		if strings.TrimSpace(goal.NextStepWhy) != "" {
			fmt.Fprintf(b, "  Why you said it mattered: %s\n", strings.TrimSpace(goal.NextStepWhy))
		}
	}
	b.WriteString("\n")
}

// writeGoalDirectives renders the feedback notes the user pinned as standing
// directives. Unlike the recent-feedback stream below it, this section is
// uncapped and untruncated: a directive the agent is required to follow may not
// be silently shortened or dropped, so the bound lives at the pin action instead
// (maxPinnedGoalFeedback). Oldest first, because a later directive amends an
// earlier one and the latest word should be the last thing read.
func writeGoalDirectives(b *strings.Builder, directives []store.GoalEvent) {
	if len(directives) == 0 {
		return
	}
	b.WriteString("## Standing directives from the user\n\n")
	b.WriteString(`These are binding for the whole life of this goal, not suggestions for this
session. Follow them in everything you do, including the tasks and schedules you
create. Where two conflict, the later one amends the earlier.

`)
	for _, ev := range directives {
		body := strings.TrimSpace(ev.Body)
		if body == "" {
			continue
		}
		fmt.Fprintf(b, "- %s\n", body)
	}
	b.WriteString("\n")
}

func writeUserFeedback(b *strings.Builder, feedback []store.GoalEvent) {
	if len(feedback) == 0 {
		return
	}
	b.WriteString("## Pending user feedback\n\n")
	for _, ev := range feedback {
		body := strings.TrimSpace(ev.Body)
		if body == "" {
			continue
		}
		fmt.Fprintf(b, "- Feedback %d (%s): %s\n", ev.ID, ev.CreatedAt, body)
	}
	b.WriteString("\n")
}

// GoalActionItems is the action-item context a goal session receives: what the
// agent is still waiting on the user for, and how the user answered the items it
// already handed over.
type GoalActionItems struct {
	Open      []store.GoalActionItem
	Responded []store.GoalActionItem
}

// writeGoalActionItems renders the work the agent handed back to the user. Open
// items carry the date they were filed so the agent can see how long an ask has
// been sitting and decide whether to chase it or route around it — reviews keep
// running either way.
func writeGoalActionItems(b *strings.Builder, actions GoalActionItems) {
	if len(actions.Open) == 0 && len(actions.Responded) == 0 {
		return
	}
	b.WriteString("## Action items you handed to the user\n\n")
	if len(actions.Open) > 0 {
		b.WriteString("Open — they have not responded yet. Do not re-file these:\n")
		for _, item := range actions.Open {
			fmt.Fprintf(b, "- [filed %s] %s\n", item.CreatedAt, strings.TrimSpace(item.Title))
			if why := strings.TrimSpace(item.Why); why != "" {
				fmt.Fprintf(b, "  Why it needs them: %s\n", why)
			}
		}
		b.WriteString("\n")
	}
	if len(actions.Responded) > 0 {
		b.WriteString("Responded (newest first):\n")
		for _, item := range actions.Responded {
			verdict := goalActionVerdicts[item.Status]
			if verdict == "" {
				verdict = string(item.Status)
			}
			fmt.Fprintf(b, "- [%s] %s\n", verdict, strings.TrimSpace(item.Title))
			if note := strings.TrimSpace(item.Response); note != "" {
				if len(note) > 500 {
					note = cutAtRuneBoundary(note, 500) + "…"
				}
				fmt.Fprintf(b, "  Their response: %s\n", note)
			}
		}
		b.WriteString("\n")
	}
}

// writeAnsweredQuestions renders the answers the user gave to questions this
// goal's agent asked in earlier sessions (via podiom_ask_user) — their channel
// back to the agent for a blocking decision.
func writeAnsweredQuestions(b *strings.Builder, answers []store.AgentQuestion) {
	if len(answers) == 0 {
		return
	}
	b.WriteString("## Your answered questions (newest first)\n\n")
	for _, q := range answers {
		for _, item := range q.Questions {
			prompt := strings.TrimSpace(item.Question)
			if prompt == "" {
				prompt = strings.TrimSpace(item.Header)
			}
			if prompt == "" {
				continue
			}
			ans := strings.Join(q.Answers[item.ID], ", ")
			if strings.TrimSpace(ans) == "" {
				ans = "(no answer)"
			}
			fmt.Fprintf(b, "- Q: %s\n  A: %s\n", prompt, ans)
		}
	}
	b.WriteString("\n")
}

// runGoalSession creates an OriginGoal session for the lead agent, appends the
// start-of-session audit event, and runs one unattended turn. Goals run the
// whole chain in yolo mode (full autonomous access) — the point of a goal is to
// reach an outcome without the user in the loop — so every tool call is recorded
// on the goal timeline (EventToolUse → goal_events) as the audit counterweight.
func (c *Core) runGoalSession(ctx context.Context, goal store.Goal, kind store.GoalEventKind, prompt string, freshContext, requireMemory bool) (store.Session, error) {
	phase := goalRateLimitPhase(kind)
	sess, goal, err := c.ensureGoalLeadSession(ctx, goal)
	if err != nil {
		return store.Session{}, err
	}
	if kind == store.GoalEventReviewStarted {
		sess = c.compactGoalSessionIfNeeded(ctx, sess)
	}
	runKind := store.GoalRunReview
	if kind == store.GoalEventPlanningStarted {
		runKind = store.GoalRunPlanning
	}
	run, err := c.beginGoalRun(ctx, sess, runKind, "")
	if err != nil {
		return sess, fmt.Errorf("goal already has an active run: %w", err)
	}
	usageBefore := sess.Usage
	payload, _ := json.Marshal(map[string]string{"session_id": sess.ID})
	if _, err := c.appendGoalEvent(ctx, store.GoalEvent{
		GoalID:    goal.ID,
		SessionID: sess.ID,
		RunID:     run.ID,
		Kind:      kind,
		Payload:   string(payload),
	}); err != nil {
		_, _ = c.finishGoalRun(context.WithoutCancel(ctx), run.ID, store.GoalRunFailed, err.Error())
		return sess, err
	}

	events, err := c.StreamTurn(ctx, sess.ID, prompt, TurnOptions{
		PermissionTurnID: sess.ID,
		Unattended:       true,
		GoalRunID:        run.ID,
		FreshContext:     freshContext,
	})
	if err != nil {
		_, _ = c.finishGoalRun(context.WithoutCancel(ctx), run.ID, store.GoalRunFailed, err.Error())
		return sess, err
	}
	var turnErr string
	for event := range events {
		if event.Kind == "error" {
			turnErr = event.Content
		}
	}
	if turnErr != "" {
		if IsRateLimitErrorMessage(turnErr) {
			if _, err := c.ensureGoalRateLimitBlock(ctx, goal, sess, run.ID, phase, turnErr); err != nil {
				c.log.Warn("goal rate-limit block failed", "event", "goal", "goal", goal.ID, "session", sess.ID, "err", err)
			}
		}
		return sess, &ScheduledRunError{Message: turnErr}
	}
	updatedSession, _ := c.store.GetSession(ctx, sess.ID)
	usageDelta := store.SessionUsage{
		InputTokens:      updatedSession.Usage.InputTokens - usageBefore.InputTokens,
		OutputTokens:     updatedSession.Usage.OutputTokens - usageBefore.OutputTokens,
		CacheReadTokens:  updatedSession.Usage.CacheReadTokens - usageBefore.CacheReadTokens,
		CacheWriteTokens: updatedSession.Usage.CacheWriteTokens - usageBefore.CacheWriteTokens,
	}
	var outcome string
	if memory, memoryErr := c.store.GetGoalMemory(ctx, goal.ID); memoryErr == nil {
		outcome = memory.Outcome
		if requireMemory && c.daemonAddr != "" && memory.LastRunID != run.ID {
			detail := "The review ended before it saved an updated memory."
			_ = c.blockGoalMemory(context.WithoutCancel(ctx), goal.ID, "commit_missing", detail)
			_ = c.store.SetGoalRunSummary(context.WithoutCancel(ctx), run.ID, usageDelta, "Review paused because working memory was not saved.")
			return updatedSession, fmt.Errorf("goal memory commit required: %s", detail)
		}
	}
	_ = c.store.SetGoalRunSummary(context.WithoutCancel(ctx), run.ID, usageDelta, outcome)
	return updatedSession, nil
}

// ensureGoalLeadSession returns the single continuing planning/review
// conversation for the current lead. An agent handoff creates a replacement;
// project/target changes safely rebind the existing canonical conversation.
func (c *Core) ensureGoalLeadSession(ctx context.Context, goal store.Goal) (store.Session, store.Goal, error) {
	projectID := c.goalProjectID(goal)
	var sess store.Session
	if goal.LeadSessionID != "" {
		candidate, err := c.store.GetSession(ctx, goal.LeadSessionID)
		if err == nil && candidate.Origin == store.OriginGoal && candidate.GoalID == goal.ID && candidate.AgentName == goal.LeadAgent {
			sess = candidate
		}
	}
	if sess.ID == "" {
		created, err := c.CreateSession(ctx, CreateSessionRequest{
			AgentName:      goal.LeadAgent,
			Origin:         store.OriginGoal,
			Provider:       goal.Provider,
			Profile:        goal.Profile,
			Model:          goal.Model,
			Effort:         goal.Effort,
			PermissionMode: config.PermissionYolo,
			GoalID:         goal.ID,
			ProjectID:      projectID,
		})
		if err != nil {
			return store.Session{}, goal, err
		}
		sess, _ = c.store.UpdateSessionMetadata(ctx, created.ID, "Goal: "+goal.Title, "Planning and review conversation for this goal.", false)
		if sess.ID == "" {
			sess = created
		}
		goal.LeadSessionID = sess.ID
		updated, err := c.store.UpdateGoal(ctx, goal)
		if err != nil {
			return store.Session{}, goal, err
		}
		goal = updated
	}
	if sess.InheritedProjectID != projectID {
		updated, err := c.store.UpdateSessionGoalBinding(ctx, sess.ID, sess.AgentName, projectID)
		if err != nil {
			return store.Session{}, goal, err
		}
		sess = updated
	}
	if sess.Name != "Goal: "+goal.Title {
		if updated, err := c.store.UpdateSessionMetadata(ctx, sess.ID, "Goal: "+goal.Title, "Planning and review conversation for this goal.", false); err == nil {
			sess = updated
		}
	}
	agent, err := c.store.GetAgent(ctx, goal.LeadAgent)
	if err != nil {
		return store.Session{}, goal, err
	}
	target, err := c.resolveRunTarget(agent, goalRunTarget(goal))
	if err != nil {
		return store.Session{}, goal, err
	}
	if sess.Provider != target.Provider || sess.Profile != target.Profile || sess.Model != target.Model || sess.Effort != target.Effort || sess.PermissionMode != config.PermissionYolo {
		handle := sess.ProviderHandle
		if sess.Provider != target.Provider || sess.Profile != target.Profile {
			handle = ""
		}
		sess, err = c.store.UpdateSessionRuntime(ctx, sess.ID, target.Provider, target.Profile, target.Model, target.Effort, config.PermissionYolo, handle)
		if err != nil {
			return store.Session{}, goal, err
		}
	}
	return sess, goal, nil
}

func (c *Core) compactGoalSessionIfNeeded(ctx context.Context, sess store.Session) store.Session {
	if sess.ContextLimit <= 0 || sess.ContextTokens*100 < sess.ContextLimit*80 {
		return sess
	}
	updated, err := c.CompactSession(ctx, sess.ID)
	if err != nil {
		if !errors.Is(err, ErrNothingToCompact) {
			c.log.Warn("goal session auto-compaction failed", "event", "goal", "goal", sess.GoalID, "session", sess.ID, "err", err)
		}
		return sess
	}
	return updated
}

func goalRateLimitPhase(kind store.GoalEventKind) store.GoalRateLimitPhase {
	if kind == store.GoalEventPlanningStarted {
		return store.GoalRateLimitPlanning
	}
	return store.GoalRateLimitReview
}

func (c *Core) ensureGoalRateLimitBlock(ctx context.Context, goal store.Goal, sess store.Session, runID string, phase store.GoalRateLimitPhase, message string) (store.GoalRateLimitBlock, error) {
	if existing, err := c.store.GetGoalRateLimitBlockByRun(ctx, runID); err == nil {
		return existing, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return store.GoalRateLimitBlock{}, err
	}
	block, err := c.store.CreateGoalRateLimitBlock(ctx, store.GoalRateLimitBlock{
		GoalID:    goal.ID,
		SessionID: sess.ID,
		RunID:     runID,
		Phase:     phase,
		Provider:  sess.Provider,
		Profile:   sess.Profile,
		Model:     sess.Model,
		Effort:    sess.Effort,
		Error:     message,
		Status:    store.GoalRateLimitPending,
	})
	if err != nil {
		return store.GoalRateLimitBlock{}, err
	}
	payload, _ := json.Marshal(map[string]string{
		"block_id": block.ID,
		"phase":    string(block.Phase),
		"provider": string(block.Provider),
		"profile":  block.Profile,
		"model":    block.Model,
		"effort":   block.Effort,
		"error":    block.Error,
	})
	body := fmt.Sprintf("Rate limit reached on %s. Choose a model or provider to retry this goal.", targetLabel(block.Provider, block.Profile))
	if _, err := c.appendGoalEvent(ctx, store.GoalEvent{
		GoalID:    goal.ID,
		SessionID: sess.ID,
		RunID:     runID,
		Kind:      store.GoalEventRateLimited,
		Body:      body,
		Payload:   string(payload),
	}); err != nil {
		return block, err
	}
	c.log.Info("goal rate-limit block created",
		"event", "goal",
		"goal", goal.ID,
		"session", sess.ID,
		"phase", string(phase),
		"provider", string(sess.Provider),
		"profile", sess.Profile,
	)
	return block, nil
}

// StartGoalPlanning runs the goal's initial decomposition session. Callers run
// it asynchronously — goal creation must not block on a model turn.
func (c *Core) StartGoalPlanning(ctx context.Context, goalID string) (store.Session, error) {
	goal, err := c.store.GetGoal(ctx, goalID)
	if err != nil {
		return store.Session{}, err
	}
	if goal.Status != store.GoalActive {
		return store.Session{}, fmt.Errorf("goal %q is %s; only active goals are planned", goal.ID, goal.Status)
	}
	directives, err := c.store.ListPinnedGoalFeedback(ctx, goal.ID)
	if err != nil {
		return store.Session{}, err
	}
	feedback, err := c.store.ListPendingGoalFeedback(ctx, goal.ID)
	if err != nil {
		return store.Session{}, err
	}
	actions, err := c.goalActionContext(ctx, goal.ID)
	if err != nil {
		return store.Session{}, err
	}
	c.log.Info("goal planning started", "event", "goal", "goal", goal.ID, "agent", goal.LeadAgent)
	prompt := GoalPlanningPrompt(goal, directives, feedback, actions) + `

Before planning can finish, call podiom_commit_goal_memory with base_revision 0.
Capture the current state, active plan, decisions, risks, milestones, artifacts,
and a short user-facing outcome. Incorporate clear pending feedback by event id.
`
	return c.runGoalSession(ctx, goal, store.GoalEventPlanningStarted, prompt, false, true)
}

// goalReviewContextEvents caps how much timeline a review prompt replays.
const goalReviewContextEvents = 20

// goalFeedbackContextEvents caps how many user-authored feedback notes a goal
// session receives as durable guidance.
const goalFeedbackContextEvents = 20

// RunGoalReview runs one unattended review session for an active goal: assess,
// adjust, record, request, propose.
func (c *Core) RunGoalReview(ctx context.Context, goalID string) (store.Session, error) {
	goal, err := c.store.GetGoal(ctx, goalID)
	if err != nil {
		return store.Session{}, err
	}
	if goal.Status != store.GoalActive {
		return store.Session{}, fmt.Errorf("goal %q is %s; only active goals are reviewed", goal.ID, goal.Status)
	}
	events, err := c.store.ListGoalContextEvents(ctx, goal.ID, goalReviewContextEvents)
	if err != nil {
		return store.Session{}, err
	}
	requests, err := c.store.ListAccessRequests(ctx, goal.ID, "")
	if err != nil {
		return store.Session{}, err
	}
	directives, err := c.store.ListPinnedGoalFeedback(ctx, goal.ID)
	if err != nil {
		return store.Session{}, err
	}
	feedback, err := c.store.ListPendingGoalFeedback(ctx, goal.ID)
	if err != nil {
		return store.Session{}, err
	}
	answers, err := c.store.ListAnsweredAgentQuestions(ctx, store.AgentQuestionGoal, goal.ID, goalFeedbackContextEvents)
	if err != nil {
		return store.Session{}, err
	}
	actions, err := c.goalActionContext(ctx, goal.ID)
	if err != nil {
		return store.Session{}, err
	}
	memory, err := c.store.GetGoalMemory(ctx, goal.ID)
	if err != nil {
		_ = c.blockGoalMemory(ctx, goal.ID, "validation_failed", err.Error())
		return store.Session{}, fmt.Errorf("read goal memory: %w", err)
	}
	fresh := memory.Status == store.GoalMemoryReady
	var prompt string
	if fresh {
		tasks, taskErr := c.store.ListTasks(ctx)
		if taskErr != nil {
			return store.Session{}, taskErr
		}
		goalTasks := tasks[:0]
		for _, task := range tasks {
			if task.GoalID == goal.ID {
				goalTasks = append(goalTasks, task)
			}
		}
		prompt = GoalStatelessReviewPrompt(goal, memory, directives, feedback, requests, answers, actions, goalTasks, c.goalScheduleSummaries(goal.ID))
	} else {
		if err := c.store.SetGoalMemoryValidating(ctx, goal.ID); err != nil {
			return store.Session{}, err
		}
		prompt = GoalReviewPrompt(goal, events, requests, directives, feedback, answers, actions) + fmt.Sprintf("\nBefore this validation review finishes, call podiom_commit_goal_memory with base_revision %d.\n", memory.Revision)
	}
	if len([]byte(prompt)) > maxGoalPacketBytes {
		detail := fmt.Sprintf("The complete review packet is %d bytes; limit is %d.", len([]byte(prompt)), maxGoalPacketBytes)
		_ = c.blockGoalMemory(ctx, goal.ID, "over_budget", detail)
		return store.Session{}, fmt.Errorf("%s", detail)
	}
	c.log.Info("goal review started", "event", "goal", "goal", goal.ID, "agent", goal.LeadAgent, "fresh_context", fresh)
	return c.runGoalSession(ctx, goal, store.GoalEventReviewStarted, prompt, fresh, true)
}

// goalDirectivePreamble renders the goal's standing directives for a delegated
// run — a goal-linked task or schedule. Those prompts are otherwise just the
// task's own text, with no goal definition at all, so the directives carry a
// one-line goal header to give them context.
//
// It returns "" for a run that belongs to no goal or a goal with no directives,
// and swallows lookup errors to "" as well: a schedule file can outlive the goal
// it names (DeleteGoal leaves files on disk), and a dangling goal_id must not
// stop the run — the same reasoning as the project fallback in RunScheduled.
func (c *Core) goalDirectivePreamble(ctx context.Context, goalID string) string {
	if strings.TrimSpace(goalID) == "" {
		return ""
	}
	goal, err := c.store.GetGoal(ctx, goalID)
	if err != nil {
		return ""
	}
	directives, err := c.store.ListPinnedGoalFeedback(ctx, goal.ID)
	if err != nil || len(directives) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "This run is part of the Podiom goal %s: %s\n\n", goal.ID, strings.TrimSpace(goal.Title))
	writeGoalDirectives(&b, directives)
	return strings.TrimSpace(b.String())
}

// goalActionContext loads what the agent handed to the user and what came back.
// Open items are unbounded — every one of them is still owed an answer, so none
// may be silently dropped from the prompt — while answered ones are capped like
// feedback and question answers.
func (c *Core) goalActionContext(ctx context.Context, goalID string) (GoalActionItems, error) {
	open, err := c.store.ListOpenGoalActionItems(ctx, goalID)
	if err != nil {
		return GoalActionItems{}, err
	}
	responded, err := c.store.ListRespondedGoalActionItems(ctx, goalID, goalFeedbackContextEvents)
	if err != nil {
		return GoalActionItems{}, err
	}
	return GoalActionItems{Open: open, Responded: responded}, nil
}

// AdvanceGoalReviewClock moves next_review_at one cadence forward from now.
// The scheduler calls this BEFORE running a review (§5 firing discipline).
func (c *Core) AdvanceGoalReviewClock(ctx context.Context, goalID string) error {
	goal, err := c.store.GetGoal(ctx, goalID)
	if err != nil {
		return err
	}
	every, err := parseReviewEvery(goal.ReviewEvery)
	if err != nil || every <= 0 {
		return c.store.SetGoalNextReview(ctx, goalID, "")
	}
	return c.store.SetGoalNextReview(ctx, goalID, nextReviewFrom(time.Now(), every))
}
