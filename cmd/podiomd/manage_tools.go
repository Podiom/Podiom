package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// manageTools returns the full Podiom self-management tool set. Every handler
// forwards to an existing daemon REST endpoint via the manageClient, so the tools
// inherit the API's validation, persistence, and live-apply behavior. Tools are
// grouped by domain: the calling session itself, roadmap tasks, projects,
// schedules, skills, MCP servers, goals, agents, then config / logs / usage.
//
// sessionID/agentName are the calling session's identity (the --session/--agent
// flags Podiom injects per session). Goal tools stamp them into request bodies,
// and the tools that create durable work stamp them as authorship — both
// server-side of the model, so provenance never depends on the model remembering
// to pass its own identity.
func manageTools(c *manageClient, sessionID, agentName string) []mcpTool {
	var tools []mcpTool
	tools = append(tools, sessionTools(c, sessionID)...)
	tools = append(tools, taskTools(c, sessionID, agentName)...)
	tools = append(tools, projectTools(c)...)
	tools = append(tools, scheduleTools(c, sessionID, agentName)...)
	tools = append(tools, skillTools(c)...)
	tools = append(tools, mcpServerTools(c)...)
	tools = append(tools, goalTools(c, sessionID, agentName)...)
	tools = append(tools, agentTools(c, agentName)...)
	tools = append(tools, credentialTools(c, sessionID, agentName)...)
	tools = append(tools, toolsetTools(c, sessionID, agentName)...)
	tools = append(tools, platformTools(c)...)
	return tools
}

// --- schema + argument helpers ---------------------------------------------

func objectSchema(required []string, props map[string]any) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	schema := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}
func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}
func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}
func strArrProp(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

// envVarArrProp describes an array of {name, value} env var objects. value is
// optional: omit it to pass the var through from the daemon's own OS
// environment instead of storing a value in Podiom.
func envVarArrProp(desc string) map[string]any {
	return map[string]any{
		"type": "array",
		"items": map[string]any{
			"type":     "object",
			"required": []string{"name"},
			"properties": map[string]any{
				"name":  strProp("Env var name, e.g. UNIFI_NETWORK_PASSWORD."),
				"value": strProp("Value to store for this server. Omit to pass the var through from the daemon's own environment instead."),
			},
		},
		"description": desc,
	}
}

// confirmProp is the guard shared by every destructive tool.
var confirmProp = boolProp("Must be true to proceed. Only pass true after the user has explicitly asked for this destructive action.")

// argMap unmarshals a tools/call arguments object into a raw key map. An empty
// arguments payload yields an empty map rather than an error.
func argMap(args json.RawMessage) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	trimmed := strings.TrimSpace(string(args))
	if trimmed == "" || trimmed == "null" {
		return out, nil
	}
	if err := json.Unmarshal(args, &out); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	return out, nil
}

func argString(m map[string]json.RawMessage, key string) string {
	raw, ok := m[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return strings.TrimSpace(string(raw))
}

func argBool(m map[string]json.RawMessage, key string) bool {
	raw, ok := m[key]
	if !ok {
		return false
	}
	var b bool
	_ = json.Unmarshal(raw, &b)
	return b
}

// requireField returns an error if the named argument is missing or blank.
func requireField(m map[string]json.RawMessage, key string) error {
	if strings.TrimSpace(argString(m, key)) == "" {
		return fmt.Errorf("%q is required", key)
	}
	return nil
}

// requireConfirm gates a destructive tool: it must be called with confirm=true.
func requireConfirm(m map[string]json.RawMessage) error {
	if !argBool(m, "confirm") {
		return fmt.Errorf("destructive action refused: pass confirm=true only after the user has explicitly agreed")
	}
	return nil
}

// bodyFrom builds a request body from the provided keys, keeping only those the
// caller actually supplied. Absent keys stay absent so the server's pointer-based
// PATCH semantics leave unspecified fields untouched.
func bodyFrom(m map[string]json.RawMessage, keys ...string) map[string]json.RawMessage {
	body := map[string]json.RawMessage{}
	for _, k := range keys {
		if raw, ok := m[k]; ok {
			body[k] = raw
		}
	}
	return body
}

// stampCreator records the calling session and agent as the author of a new
// durable artifact, so a schedule or task an agent decided to create is
// traceable back to the conversation it came out of. The identity comes from
// this process's own --session/--agent flags, never from the model, so it can be
// neither forged nor forgotten.
//
// Only creation is stamped. Updates deliberately leave the fields alone:
// authorship is a creation fact, and rewriting it on every edit would let a
// later agent claim a task the user made. The known gap is that
// podiom_update_task can set pickup_at on a user-created task and make it
// self-firing without becoming its author; closing that needs a per-field
// mutation log, which is out of proportion to the problem.
//
// The keys are deliberately distinct from the goal tools' session_id/agent_name:
// a task body already has assigned_agent and a schedule body already has agent,
// both meaning something else.
func stampCreator(body map[string]json.RawMessage, sessionID, agentName string) map[string]json.RawMessage {
	if body == nil {
		body = map[string]json.RawMessage{}
	}
	if strings.TrimSpace(sessionID) != "" {
		body["created_by_session"], _ = json.Marshal(sessionID)
	}
	if strings.TrimSpace(agentName) != "" {
		body["created_by_agent"], _ = json.Marshal(agentName)
	}
	return body
}

// --- roadmap tasks ----------------------------------------------------------

func taskTools(c *manageClient, sessionID, agentName string) []mcpTool {
	return []mcpTool{
		{
			Name:        "podiom_list_tasks",
			APIRoutes:   []string{"/api/tasks"},
			Description: "List roadmap items (tasks). Optionally filter by project_id, status (backlog|in_progress|review|done), or assigned_agent.",
			InputSchema: objectSchema(nil, map[string]any{
				"project_id":     strProp("Only return tasks in this project."),
				"status":         strProp("Only return tasks with this status: backlog, in_progress, review, or done."),
				"assigned_agent": strProp("Only return tasks assigned to this agent."),
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				body, err := c.get(ctx, "/api/tasks")
				if err != nil {
					return "", err
				}
				return filterTasks(body, argString(m, "project_id"), argString(m, "status"), argString(m, "assigned_agent"))
			},
		},
		{
			Name:        "podiom_get_task",
			APIRoutes:   []string{"/api/tasks/"},
			Description: "Get a single roadmap item (task) by id.",
			InputSchema: objectSchema([]string{"id"}, map[string]any{"id": strProp("Task id.")}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "id"); err != nil {
					return "", err
				}
				return c.get(ctx, "/api/tasks/"+url.PathEscape(argString(m, "id")))
			},
		},
		{
			Name:        "podiom_create_task",
			APIRoutes:   []string{"/api/tasks"},
			Description: "Create a roadmap item (task). plan_required=true puts the agent in plan mode for this task. Leave pickup_at empty for an on-demand task, or set an RFC3339 timestamp to schedule automatic pickup. The task records your session and agent name, and the user sees it as created by you with a link back to this conversation." + workspaceFileProseGuidance,
			InputSchema: objectSchema([]string{"title"}, map[string]any{
				"project_id":     strProp("Project id this task belongs to. Omit it on a goal task to inherit the goal's project; pass one only when the work belongs in a different project."),
				"title":          strProp("Short task title."),
				"body":           strProp("Task description / prompt."),
				"assigned_agent": strProp("Agent that will work the task."),
				"provider":       strProp("Provider override: claude or codex. Omit for agent default."),
				"profile":        strProp("Profile override. Omit for agent default."),
				"model":          strProp("Model override. Required with any run target override."),
				"effort":         strProp("Effort override. Required with any run target override."),
				"status":         strProp("Initial status (defaults to backlog): backlog, in_progress, review, done."),
				"plan_required":  boolProp("Require plan mode for this task."),
				"pickup_at":      strProp("RFC3339 time to auto-start the task; empty = on-demand."),
				"goal_id":        strProp("Goal id when this task is part of a goal's plan. REQUIRED for tasks you create for a goal: it links the task's runs to the goal timeline and runs them autonomously (yolo)."),
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "title"); err != nil {
					return "", err
				}
				body := bodyFrom(m, "project_id", "title", "body", "assigned_agent", "provider", "profile", "model", "effort", "status", "plan_required", "pickup_at", "goal_id")
				return c.post(ctx, "/api/tasks", stampCreator(body, sessionID, agentName))
			},
		},
		{
			Name:        "podiom_update_task",
			APIRoutes:   []string{"/api/tasks/"},
			Description: "Update fields of an existing roadmap item (task). Only the fields you pass are changed." + workspaceFileProseGuidance,
			InputSchema: objectSchema([]string{"id"}, map[string]any{
				"id":             strProp("Task id."),
				"project_id":     strProp("New project id."),
				"title":          strProp("New title."),
				"body":           strProp("New description / prompt."),
				"assigned_agent": strProp("New assignee agent."),
				"provider":       strProp("Provider override: claude or codex. Empty string returns to agent default."),
				"profile":        strProp("Profile override. Empty string returns to agent default."),
				"model":          strProp("Model override. Empty string returns to agent default only when the whole target is empty."),
				"effort":         strProp("Effort override. Empty string returns to agent default only when the whole target is empty."),
				"status":         strProp("New status: backlog, in_progress, review, done. Setting in_progress does not start the task or create a session — use podiom_start_task for that."),
				"plan_required":  boolProp("Toggle plan mode."),
				"pickup_at":      strProp("RFC3339 scheduled pickup time; empty string clears it."),
				"goal_id":        strProp("Goal id to link this task to a goal (its runs become autonomous and audited on the goal timeline); empty string unlinks it."),
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "id"); err != nil {
					return "", err
				}
				body := bodyFrom(m, "project_id", "title", "body", "assigned_agent", "provider", "profile", "model", "effort", "status", "plan_required", "pickup_at", "goal_id")
				return c.patch(ctx, "/api/tasks/"+url.PathEscape(argString(m, "id")), body)
			},
		},
		{
			Name:        "podiom_delete_task",
			APIRoutes:   []string{"/api/tasks/"},
			Description: "Delete a roadmap item (task). Destructive: requires confirm=true.",
			InputSchema: objectSchema([]string{"id", "confirm"}, map[string]any{
				"id":      strProp("Task id."),
				"confirm": confirmProp,
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "id"); err != nil {
					return "", err
				}
				if err := requireConfirm(m); err != nil {
					return "", err
				}
				return c.del(ctx, "/api/tasks/"+url.PathEscape(argString(m, "id")))
			},
		},
		{
			Name:        "podiom_start_task",
			APIRoutes:   []string{"/api/tasks/"},
			Description: "Start a roadmap item (task) now: creates a session for its assigned agent, moves it to in_progress, and immediately runs the task as that agent's first turn. Returns as soon as the session exists; the run continues in the background. A task linked to a goal (goal_id) runs autonomously; a task with no goal_id runs with all side effects denied.",
			InputSchema: objectSchema([]string{"id"}, map[string]any{"id": strProp("Task id.")}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "id"); err != nil {
					return "", err
				}
				// Always unattended: an MCP caller has no browser to send the first
				// turn, so without this the session would sit empty and never run.
				return c.post(ctx, "/api/tasks/"+url.PathEscape(argString(m, "id"))+"/start", map[string]any{"unattended": true})
			},
		},
	}
}

// filterTasks applies optional client-side filters to the /api/tasks response,
// which the endpoint returns unfiltered.
func filterTasks(body, projectID, status, assignedAgent string) (string, error) {
	if projectID == "" && status == "" && assignedAgent == "" {
		return body, nil
	}
	var tasks []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &tasks); err != nil {
		return body, nil // not an array we understand; return as-is
	}
	kept := make([]map[string]json.RawMessage, 0, len(tasks))
	for _, t := range tasks {
		// The /api/tasks endpoint serializes store.Task with Go's default
		// marshaling (no JSON tags), so the response keys are PascalCase.
		if projectID != "" && argString(t, "ProjectID") != projectID {
			continue
		}
		if status != "" && argString(t, "Status") != status {
			continue
		}
		if assignedAgent != "" && argString(t, "AssignedAgent") != assignedAgent {
			continue
		}
		kept = append(kept, t)
	}
	out, err := json.MarshalIndent(kept, "", "  ")
	if err != nil {
		return body, nil
	}
	return string(out), nil
}

// --- projects ---------------------------------------------------------------

func projectTools(c *manageClient) []mcpTool {
	return []mcpTool{
		{
			Name:        "podiom_list_projects",
			APIRoutes:   []string{"/api/projects"},
			Description: "List all projects.",
			InputSchema: objectSchema(nil, nil),
			Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
				return c.get(ctx, "/api/projects")
			},
		},
		{
			Name:        "podiom_get_project",
			APIRoutes:   []string{"/api/projects/"},
			Description: "Get a single project by id.",
			InputSchema: objectSchema([]string{"id"}, map[string]any{"id": strProp("Project id.")}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "id"); err != nil {
					return "", err
				}
				return c.get(ctx, "/api/projects/"+url.PathEscape(argString(m, "id")))
			},
		},
		{
			Name:        "podiom_create_project",
			APIRoutes:   []string{"/api/projects"},
			Description: "Create a project. id is optional (derived from name when omitted)." + workspaceFileProseGuidance,
			InputSchema: objectSchema([]string{"name"}, map[string]any{
				"id":          strProp("Explicit project id (optional)."),
				"name":        strProp("Project name."),
				"description": strProp("Project description."),
				"stack":       strArrProp("Technology stack tags."),
				"notes":       strProp("Freeform notes."),
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "name"); err != nil {
					return "", err
				}
				body := bodyFrom(m, "id", "name", "description", "stack", "notes")
				return c.post(ctx, "/api/projects", body)
			},
		},
		{
			Name:        "podiom_update_project",
			APIRoutes:   []string{"/api/projects/"},
			Description: "Update fields of a project. Only the fields you pass are changed. To remove a project use podiom_delete_project; to keep it but hide it, set status=archived." + workspaceFileProseGuidance,
			InputSchema: objectSchema([]string{"id"}, map[string]any{
				"id":          strProp("Project id."),
				"name":        strProp("New name."),
				"description": strProp("New description."),
				"color":       strProp("New color."),
				"status":      strProp("New status (e.g. archived)."),
				"stack":       strArrProp("New stack tags."),
				"notes":       strProp("New notes."),
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "id"); err != nil {
					return "", err
				}
				body := bodyFrom(m, "name", "description", "color", "status", "stack", "notes")
				return c.patch(ctx, "/api/projects/"+url.PathEscape(argString(m, "id")), body)
			},
		},
		{
			Name:      "podiom_delete_project",
			APIRoutes: []string{"/api/projects/"},
			Description: "Delete a project. Destructive: requires confirm=true. The project's files on disk are kept, " +
				"and its tasks and sessions are not deleted — they are orphaned (kept without a project).",
			InputSchema: objectSchema([]string{"id", "confirm"}, map[string]any{
				"id":      strProp("Project id."),
				"confirm": confirmProp,
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "id"); err != nil {
					return "", err
				}
				if err := requireConfirm(m); err != nil {
					return "", err
				}
				return c.del(ctx, "/api/projects/"+url.PathEscape(argString(m, "id")))
			},
		},
	}
}

// --- schedules --------------------------------------------------------------

func scheduleTools(c *manageClient, sessionID, agentName string) []mcpTool {
	return []mcpTool{
		{
			Name:        "podiom_list_schedules",
			APIRoutes:   []string{"/api/schedules"},
			Description: "List all schedules with their next run time and recent run history.",
			InputSchema: objectSchema(nil, nil),
			Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
				return c.get(ctx, "/api/schedules")
			},
		},
		{
			Name:        "podiom_create_schedule",
			APIRoutes:   []string{"/api/schedules"},
			Description: "Create a schedule: a job that starts unattended sessions on its own from then on. Provide at least one trigger — cron (5-field) or every (interval like 6h) for a clock-driven job, and/or webhook=true for one an outside service fires by calling a URL. Use podiom_update_schedule to change it later, including enabled=false to park it without losing its history. Create one when the user asked for work that repeats or should react to an outside event, and tell them the name you used so they can find it. For a webhook schedule, read it back with podiom_get_schedule and give the user the URL and secret so they can wire up the sender. The schedule records your session and agent name, and the user sees it as created by you with a link back to this conversation." + workspaceFileProseGuidance,
			InputSchema: objectSchema([]string{"name", "agent", "body"}, map[string]any{
				"name":           strProp("Schedule name (also the filename)."),
				"agent":          strProp("Agent that runs the schedule."),
				"body":           strProp("The task prompt the agent runs each time."),
				"cron":           strProp("5-field cron spec (mutually exclusive with every)."),
				"every":          strProp("Interval like 6h or 30m (mutually exclusive with cron)."),
				"webhook":        boolProp("true also lets an external POST fire this schedule. Podiom generates the secret; the request body is handed to the run."),
				"provider":       strProp("Provider override: claude or codex. Omit for agent default."),
				"profile":        strProp("Profile override. Omit for agent default."),
				"model":          strProp("Model override (optional)."),
				"effort":         strProp("Effort override (optional)."),
				"run_permission": strProp("preapproved (default) or yolo."),
				"allowed_tools":  strArrProp("Tools permitted under preapproved runs."),
				"goal_id":        strProp("Goal id, if this schedule is part of a goal's plan (optional). Pass the id from your goal brief so this schedule shows up as linked to the goal."),
				"project":        strProp("Project id the runs work in, so they get the project directory and its standing instructions. Omit it on a goal schedule to inherit the goal's project; pass one only when the work belongs in a different project."),
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				for _, f := range []string{"name", "agent", "body"} {
					if err := requireField(m, f); err != nil {
						return "", err
					}
				}
				body := bodyFrom(m, "name", "agent", "body", "cron", "every", "webhook", "provider", "profile", "model", "effort", "run_permission", "allowed_tools", "goal_id", "project")
				return c.post(ctx, "/api/schedules", stampCreator(body, sessionID, agentName))
			},
		},
		{
			Name:        "podiom_get_schedule",
			APIRoutes:   []string{"/api/schedules/"},
			Description: "Get one schedule in full: the agent that runs it, its cadence, whether it has a webhook trigger (and that trigger's secret, so you can tell the user the URL to POST to), run permission and allowed tools, whether it is enabled, the task body it runs each time, its next run time, who created it, and its recent runs with any errors. Read this before podiom_update_schedule so you patch real current values rather than assumptions.",
			InputSchema: objectSchema([]string{"name"}, map[string]any{"name": strProp("Schedule name.")}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "name"); err != nil {
					return "", err
				}
				return c.get(ctx, "/api/schedules/"+url.PathEscape(argString(m, "name")))
			},
		},
		{
			Name:      "podiom_update_schedule",
			APIRoutes: []string{"/api/schedules/"},
			Description: "Update an existing schedule in place. Only the fields you pass are changed; everything else in the file is preserved, including its run history and who created it. " +
				"Set enabled=false to park a schedule — it stays on disk with its history but stops firing automatically (you can still trigger it with podiom_run_schedule); enabled=true re-arms it. " +
				"Setting cron clears every, and setting every clears cron; webhook is independent of both, so a schedule can have a cadence, a webhook, or both. The name cannot be changed — delete and recreate to rename. A schedule's goal link cannot be changed here, because a goal-linked schedule runs with full autonomy." + workspaceFileProseGuidance,
			InputSchema: objectSchema([]string{"name"}, map[string]any{
				"name":           strProp("Schedule name."),
				"agent":          strProp("New agent to run the schedule."),
				"body":           strProp("New task prompt."),
				"cron":           strProp("New 5-field cron spec (clears every)."),
				"every":          strProp("New interval like 6h or 30m (clears cron)."),
				"webhook":        boolProp("true opens a webhook trigger and generates its secret; false closes it and retires the secret. Turning it off and back on is how a leaked secret is rotated."),
				"provider":       strProp("Provider override: claude or codex."),
				"profile":        strProp("Profile override."),
				"model":          strProp("Model override."),
				"effort":         strProp("Effort override."),
				"run_permission": strProp("preapproved or yolo."),
				"allowed_tools":  strArrProp("Tools permitted under preapproved runs (replaces the current list)."),
				"enabled":        boolProp("false parks the schedule without deleting it; true re-arms it."),
				"project":        strProp("Project id the runs work in; empty string unbinds it from any project."),
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "name"); err != nil {
					return "", err
				}
				body := bodyFrom(m, "agent", "body", "cron", "every", "webhook", "provider", "profile", "model", "effort", "run_permission", "allowed_tools", "enabled", "project")
				if len(body) == 0 {
					return "", fmt.Errorf("provide at least one field to change")
				}
				return c.patch(ctx, "/api/schedules/"+url.PathEscape(argString(m, "name")), body)
			},
		},
		{
			Name:        "podiom_delete_schedule",
			APIRoutes:   []string{"/api/schedules/"},
			Description: "Delete a schedule. Destructive: requires confirm=true.",
			InputSchema: objectSchema([]string{"name", "confirm"}, map[string]any{
				"name":    strProp("Schedule name."),
				"confirm": confirmProp,
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "name"); err != nil {
					return "", err
				}
				if err := requireConfirm(m); err != nil {
					return "", err
				}
				return c.del(ctx, "/api/schedules/"+url.PathEscape(argString(m, "name")))
			},
		},
		{
			Name:        "podiom_run_schedule",
			APIRoutes:   []string{"/api/schedules/"},
			Description: "Run a schedule immediately, outside its normal cadence.",
			InputSchema: objectSchema([]string{"name"}, map[string]any{"name": strProp("Schedule name.")}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "name"); err != nil {
					return "", err
				}
				return c.post(ctx, "/api/schedules/"+url.PathEscape(argString(m, "name"))+"/run", nil)
			},
		},
	}
}

// --- skills (marketplace) ---------------------------------------------------

func skillTools(c *manageClient) []mcpTool {
	return []mcpTool{
		{
			Name:        "podiom_search_skills",
			APIRoutes:   []string{"/api/skills/search"},
			Description: "Search the skills marketplace.",
			InputSchema: objectSchema(nil, map[string]any{
				"query":    strProp("Search text."),
				"registry": strProp("Restrict to a registry."),
				"sort":     strProp("Sort order."),
				"page":     intProp("Page number (0-based)."),
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				q := url.Values{}
				if v := argString(m, "query"); v != "" {
					q.Set("q", v)
				}
				if v := argString(m, "registry"); v != "" {
					q.Set("registry", v)
				}
				if v := argString(m, "sort"); v != "" {
					q.Set("sort", v)
				}
				if raw, ok := m["page"]; ok {
					var p int
					if json.Unmarshal(raw, &p) == nil {
						q.Set("page", strconv.Itoa(p))
					}
				}
				return c.get(ctx, "/api/skills/search?"+q.Encode())
			},
		},
		{
			Name:        "podiom_list_installed_skills",
			APIRoutes:   []string{"/api/skills/installed"},
			Description: "List installed marketplace skills.",
			InputSchema: objectSchema(nil, nil),
			Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
				return c.get(ctx, "/api/skills/installed")
			},
		},
		{
			Name:        "podiom_install_skill",
			APIRoutes:   []string{"/api/skills/install"},
			Description: "Install a skill from the marketplace. Provide either registry+id, or a direct url. Set acknowledge=true to install a skill that contains executable content.",
			InputSchema: objectSchema(nil, map[string]any{
				"registry":    strProp("Registry name (use with id)."),
				"id":          strProp("Skill id within the registry (use with registry)."),
				"url":         strProp("Direct URL to a skill (alternative to registry+id)."),
				"acknowledge": boolProp("Acknowledge and allow executable skill content."),
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				body := bodyFrom(m, "registry", "id", "url", "acknowledge")
				return c.post(ctx, "/api/skills/install", body)
			},
		},
		{
			Name:        "podiom_uninstall_skill",
			APIRoutes:   []string{"/api/skills/installed/"},
			Description: "Uninstall a marketplace skill. Destructive: requires confirm=true.",
			InputSchema: objectSchema([]string{"name", "confirm"}, map[string]any{
				"name":    strProp("Installed skill name."),
				"confirm": confirmProp,
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "name"); err != nil {
					return "", err
				}
				if err := requireConfirm(m); err != nil {
					return "", err
				}
				return c.del(ctx, "/api/skills/installed/"+url.PathEscape(argString(m, "name")))
			},
		},
	}
}

// --- MCP servers ------------------------------------------------------------

func mcpServerTools(c *manageClient) []mcpTool {
	return []mcpTool{
		{
			Name:        "podiom_list_mcp",
			APIRoutes:   []string{"/api/mcp"},
			Description: "List MCP servers in the Podiom catalogue along with agents and their assignments.",
			InputSchema: objectSchema(nil, nil),
			Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
				return c.get(ctx, "/api/mcp")
			},
		},
		{
			Name:        "podiom_add_mcp_server",
			APIRoutes:   []string{"/api/mcp/servers"},
			Description: "Add or update an MCP server in the Podiom catalogue. Use transport=http with url, or transport=stdio with command (+args, +env_vars).",
			InputSchema: objectSchema([]string{"name", "transport"}, map[string]any{
				"name":      strProp("Server name."),
				"transport": strProp("http or stdio."),
				"url":       strProp("HTTP endpoint (for transport=http)."),
				"command":   strProp("Command to launch (for transport=stdio)."),
				"args":      strArrProp("Command arguments (for transport=stdio)."),
				"env_vars":  envVarArrProp("Environment variables for the launched process, e.g. [{\"name\":\"UNIFI_NETWORK_PASSWORD\",\"value\":\"...\"}]."),
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "name"); err != nil {
					return "", err
				}
				if err := requireField(m, "transport"); err != nil {
					return "", err
				}
				body := bodyFrom(m, "name", "transport", "url", "command", "args", "env_vars")
				return c.post(ctx, "/api/mcp/servers", body)
			},
		},
		{
			Name:        "podiom_remove_mcp_server",
			APIRoutes:   []string{"/api/mcp/servers/"},
			Description: "Remove an MCP server from the Podiom catalogue. Destructive: requires confirm=true. Only Podiom-managed servers can be removed.",
			InputSchema: objectSchema([]string{"name", "confirm"}, map[string]any{
				"name":    strProp("Server name."),
				"confirm": confirmProp,
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "name"); err != nil {
					return "", err
				}
				if err := requireConfirm(m); err != nil {
					return "", err
				}
				return c.del(ctx, "/api/mcp/servers/"+url.PathEscape(argString(m, "name")))
			},
		},
		{
			Name:        "podiom_test_mcp_server",
			APIRoutes:   []string{"/api/mcp/servers/"},
			Description: "Test an MCP server: connect and perform a JSON-RPC handshake, returning whether it works and its tool count.",
			InputSchema: objectSchema([]string{"name"}, map[string]any{"name": strProp("Server name.")}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "name"); err != nil {
					return "", err
				}
				return c.post(ctx, "/api/mcp/servers/"+url.PathEscape(argString(m, "name"))+"/test", nil)
			},
		},
		{
			Name:        "podiom_assign_mcp_server",
			APIRoutes:   []string{"/api/mcp/assignments"},
			Description: "Assign or unassign an MCP server to an agent. Set assigned=false to unassign.",
			InputSchema: objectSchema([]string{"agent_name", "server_name", "assigned"}, map[string]any{
				"agent_name":  strProp("Agent to change."),
				"server_name": strProp("MCP server name."),
				"assigned":    boolProp("true to assign, false to unassign."),
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "agent_name"); err != nil {
					return "", err
				}
				if err := requireField(m, "server_name"); err != nil {
					return "", err
				}
				if err := requireField(m, "assigned"); err != nil {
					return "", err
				}
				body := bodyFrom(m, "agent_name", "server_name", "assigned")
				return c.put(ctx, "/api/mcp/assignments", body)
			},
		},
	}
}

// --- credentials -------------------------------------------------------------

// credentialTools are the agent's two doors onto Podiom's credentials store:
// look at what is held, and put something in. There is deliberately no third
// door that reads a value back out — a stored credential reaches the agent as
// an environment variable in its own process, so listing names is enough to
// know what it already has. Deleting stays human-only.
//
// The store is the one place a secret belongs. Before this existed an agent
// handed a token had nowhere sanctioned to put it and would improvise a .env or
// a shell profile; the descriptions below are what turn that into a reflex, and
// they are the primary documentation an agent reads.
func credentialTools(c *manageClient, sessionID, agentName string) []mcpTool {
	return []mcpTool{
		{
			Name:      "podiom_list_credentials",
			APIRoutes: []string{"/api/credentials"},
			Description: "List the credentials Podiom holds — names, what each is for, and who stored it. Never values. " +
				"Call this before you tell the user you are blocked on missing auth, and before you ask them for a token: " +
				"anything listed here is already set in your environment as that environment variable, so read it as $NAME and use it directly. " +
				"Never echo a credential value into your reply, into a Podiom field, or into a shell command the user will see.",
			InputSchema: objectSchema(nil, nil),
			Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
				return c.get(ctx, "/api/credentials")
			},
		},
		{
			Name:      "podiom_store_credential",
			APIRoutes: []string{"/api/credentials"},
			Description: "Store a secret in Podiom's credentials store — the only place a credential belongs. " +
				"Use it whenever you receive or generate one: the user pastes a token in chat, a CLI mints an API key, a signup returns a secret. " +
				"Store it here instead of writing it to a .env, a shell profile, your memory, or a note. " +
				"It becomes an environment variable in every agent session from the next turn on, so you never have to ask for it again. " +
				"Storing over a name that already exists requires overwrite=true — pass that only when the user asked you to replace that specific credential. " +
				"If you do NOT have the value and need the user to supply it, use podiom_request_access with kind=env_var instead, and never invent a value. " +
				"What you store is attributed to you and shown to the user on the Credentials page.",
			InputSchema: objectSchema([]string{"name", "value"}, map[string]any{
				"name":      strProp("Environment variable name the credential will be exposed as, e.g. GITHUB_TOKEN. A bare name — no '=' and no spaces."),
				"value":     strProp("The secret itself. Sent once and never returned by any Podiom API."),
				"purpose":   strProp("One short line on what this credential is for, shown to the user on the Credentials page."),
				"overwrite": boolProp("Must be true to replace a credential that already exists. Only pass true after the user has asked you to replace that specific credential."),
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "name"); err != nil {
					return "", err
				}
				if err := requireField(m, "value"); err != nil {
					return "", err
				}
				body := bodyFrom(m, "name", "value", "purpose", "overwrite")
				return c.post(ctx, "/api/credentials", stampCreator(body, sessionID, agentName))
			},
		},
	}
}

// --- the shared toolset -----------------------------------------------------

func toolsetTools(c *manageClient, sessionID, agentName string) []mcpTool {
	return []mcpTool{
		{
			Name:      "podiom_list_toolset",
			APIRoutes: []string{"/api/toolset"},
			Description: "List the command-line tools installed in Podiom's shared toolset — what each one is, how it was installed, and its version. " +
				"Check here before installing anything: the toolset is shared with every agent, so a tool another agent added is already on your PATH. " +
				"An entry marked needs_reinstall was carried over from an older per-agent layout and has no files yet — install it again with the same fields to restore it. " +
				"An entry marked broken is one whose executable has since gone missing.",
			InputSchema: objectSchema(nil, nil),
			Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
				return c.get(ctx, "/api/toolset")
			},
		},
		{
			Name:      "podiom_install_tool",
			APIRoutes: []string{"/api/toolset"},
			Description: "Install a command-line tool you are missing into Podiom's shared toolset. This is the durable place for tools: it lives under $PODIOM_HOME, it is on the PATH of every agent session, and in the Home Assistant app it survives app updates — `npm install -g`, `pip install` and `brew install` do not, because everything outside /data is wiped. " +
				"Prefer this over installing by hand in the shell. It needs no approval, but it is recorded against you and the user can see and remove anything you add, so install what the work needs and nothing else. " +
				"Installers and their fields: " +
				"installer=npm{package,version?}; installer=uv{package,version?} for Python tools; installer=go{package (module path)}; installer=cargo{package,version?} for Rust crates; " +
				"installer=binary{url,sha256} for a single executable; installer=archive{url,sha256,path?} for a .tar.gz or .zip release, where path names the executable inside it. " +
				"Downloads must be https and are checked against the sha256 you pin — get it from the project's published checksums, never guess it, and a mismatch discards the download. " +
				"The call returns once the install has finished and the executable has been verified, so a success means you can use the tool on your next command. " +
				"Names that would shadow the host's own tools (node, npm, git, python, go, uv, claude, codex, …) are refused: the toolset sits ahead of the system PATH for everyone.",
			InputSchema: objectSchema([]string{"tool", "installer"}, map[string]any{
				"tool":      strProp("The executable name you will invoke, e.g. `rg`. A bare name — no path, no spaces."),
				"installer": strProp("One of: npm, uv, go, cargo, binary, archive."),
				"package":   strProp("Package name (npm/uv/cargo) or Go module path. Required for npm, uv, go and cargo."),
				"version":   strProp("Version to pin. Omit for the latest at install time."),
				"url":       strProp("https URL of the executable (binary) or the release archive (archive)."),
				"sha256":    strProp("64 hex characters. The pinned digest of the download; a mismatch is discarded."),
				"path":      strProp("For archive: the path of the executable inside the archive, e.g. `ripgrep-14.1.0-x86_64-unknown-linux-musl/rg`. Omit to search the extracted files for one named after the tool."),
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				for _, field := range []string{"tool", "installer"} {
					if err := requireField(m, field); err != nil {
						return "", err
					}
				}
				body := bodyFrom(m, "tool", "installer", "package", "version", "url", "sha256", "path")
				return c.post(ctx, "/api/toolset", stampInstaller(body, sessionID, agentName))
			},
		},
		{
			Name:      "podiom_remove_tool",
			APIRoutes: []string{"/api/toolset/"},
			Description: "Remove a tool from the shared toolset: uninstall it and drop its manifest entry. Destructive: requires confirm=true. " +
				"Every agent shares this toolset, so removing something you no longer need may break work someone else is relying on — only pass confirm=true when the user has asked for that specific removal.",
			InputSchema: objectSchema([]string{"tool", "confirm"}, map[string]any{
				"tool":    strProp("Name of the installed tool to remove."),
				"confirm": confirmProp,
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				if err := requireField(m, "tool"); err != nil {
					return "", err
				}
				if !argBool(m, "confirm") {
					return "", fmt.Errorf("removing %q needs confirm=true; the toolset is shared with every agent", argString(m, "tool"))
				}
				return c.del(ctx, "/api/toolset/"+url.PathEscape(argString(m, "tool")))
			},
		},
	}
}

// stampInstaller records who asked for an install. Stamped here from the MCP
// helper's own launch flags rather than from the model, so provenance never
// depends on the model reporting its own identity — same rule as
// stampCreator.
func stampInstaller(body map[string]json.RawMessage, sessionID, agentName string) map[string]json.RawMessage {
	if body == nil {
		body = map[string]json.RawMessage{}
	}
	if strings.TrimSpace(sessionID) != "" {
		body["session_id"], _ = json.Marshal(sessionID)
	}
	if strings.TrimSpace(agentName) != "" {
		body["installed_by"], _ = json.Marshal(agentName)
	}
	return body
}

// --- config / logs / usage ---------------------------------------------------

func platformTools(c *manageClient) []mcpTool {
	return []mcpTool{
		{
			Name:        "podiom_get_config",
			APIRoutes:   []string{"/api/config"},
			Description: "Get the global Podiom configuration (default provider, profile, model, effort, permission mode, timeout, fallback).",
			InputSchema: objectSchema(nil, nil),
			Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
				return c.get(ctx, "/api/config")
			},
		},
		{
			Name:        "podiom_patch_config",
			APIRoutes:   []string{"/api/config"},
			Description: "Update global Podiom configuration. Only the fields you pass are changed; changes are validated, persisted, and applied live without a restart.",
			InputSchema: objectSchema(nil, map[string]any{
				"provider":           strProp("Default provider (claude|codex)."),
				"profile":            strProp("Default auth profile."),
				"model":              strProp("Default model."),
				"effort":             strProp("Default effort."),
				"permission_mode":    strProp("approve, auto, or yolo."),
				"permission_timeout": strProp("Permission prompt timeout (e.g. 3m)."),
				"fallback":           strArrProp("Ordered fallback provider list."),
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				body := bodyFrom(m, "provider", "profile", "model", "effort", "permission_mode", "permission_timeout", "fallback")
				if len(body) == 0 {
					return "", fmt.Errorf("provide at least one config field to change")
				}
				return c.patch(ctx, "/api/config", body)
			},
		},
		{
			Name:      "podiom_get_usage",
			APIRoutes: []string{"/api/usage"},
			Description: "Read how much of each provider plan's rate-limit windows is already spent, per auth profile: the windows with their used percentage and reset time, the plan name, and any extra-credit balance. " +
				"Check it before fanning work out — starting several tasks or a tight schedule when the weekly window is nearly spent just moves the failure later. " +
				"The figures are the provider's own and refresh in the background, so a profile may report a credentials or rate-limit error instead of windows. For this session's own token use, call podiom_session_context.",
			InputSchema: objectSchema(nil, nil),
			Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
				// No refresh option on purpose: the tracker already refreshes on an
				// interval, and ?refresh=1 forces live provider calls that a model
				// would happily trigger in a loop.
				return c.get(ctx, "/api/usage")
			},
		},
		{
			Name:        "podiom_read_logs",
			APIRoutes:   []string{"/api/logs"},
			Description: "Read the tail of the Podiom daemon log. Pass lines to control how many (default 200, max 5000). Call again for newer lines.",
			InputSchema: objectSchema(nil, map[string]any{
				"lines": intProp("Number of trailing log lines to return (default 200, max 5000)."),
			}),
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				m, err := argMap(args)
				if err != nil {
					return "", err
				}
				path := "/api/logs"
				if raw, ok := m["lines"]; ok {
					var n int
					if json.Unmarshal(raw, &n) == nil && n > 0 {
						path += "?lines=" + strconv.Itoa(n)
					}
				}
				return c.get(ctx, path)
			},
		},
	}
}
