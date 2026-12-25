package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Podiom/Podiom/internal/config"
	podiommcp "github.com/Podiom/Podiom/internal/mcp"
)

func TestDisplayNameForNativeAgent(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{"émile", "Émile"},
		{"über_helper", "Über Helper"},
		{"日本語-agent", "日本語 Agent"},
		{"normal-agent", "Normal Agent"},
		{"podiom-normal-agent-deadbeef", "Normal Agent"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := displayNameForNativeAgent(tt.name); got != tt.want {
				t.Errorf("displayNameForNativeAgent(%q) = %q, want %q", tt.name, got, tt.want)
			}
		})
	}
}

func TestEnrichClaudeNativeAgentActivityDisplaysUnicodeName(t *testing.T) {
	activity, ok := enrichClaudeNativeAgentActivity(TurnRequest{}, nil, &NativeAgentActivity{
		ProviderAgentName: "révision_über",
	})
	if !ok || activity.DisplayName != "Révision Über" {
		t.Fatalf("got activity %+v, ok=%t; want display name %q", activity, ok, "Révision Über")
	}
}

func TestClaudeArgsApproveWritesPermissionMCPConfig(t *testing.T) {
	workspace := t.TempDir()
	c := &Claude{
		daemonAddr:        "127.0.0.1:8787",
		podiomHome:        "/data/podiom",
		permissionTimeout: time.Minute,
		mcpCommand:        "/tmp/podiomd",
	}

	args, cleanup, _, err := c.args(TurnRequest{
		SessionID: "session-1",
		Settings: TurnSettings{
			Model:             "sonnet",
			Effort:            "medium",
			PermissionMode:    config.PermissionApprove,
			WorkspaceDir:      workspace,
			InstructionPath:   "/tmp/CLAUDE.md",
			PermissionTurnID:  "turn-1",
			PermissionTimeout: 5 * time.Minute,
		},
	}, true)
	defer cleanup()
	if err != nil {
		t.Fatalf("args: %v", err)
	}
	got := strings.Join(args, " ")
	for _, want := range []string{
		"-p",
		"--input-format stream-json",
		"--output-format stream-json",
		"--model sonnet",
		"--effort medium",
		"--append-system-prompt-file /tmp/CLAUDE.md",
		"--mcp-config",
		"--strict-mcp-config",
		"--permission-prompt-tool mcp__podiom_permission__prompt",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("args %q missing %q", got, want)
		}
	}
	configIndex := indexOf(args, "--mcp-config")
	if configIndex == -1 || configIndex+1 >= len(args) {
		t.Fatalf("missing mcp config path in args: %#v", args)
	}
	raw, err := os.ReadFile(args[configIndex+1])
	if err != nil {
		t.Fatalf("read mcp config: %v", err)
	}
	if !strings.Contains(string(raw), "permission-mcp") || !strings.Contains(string(raw), "turn-1") || !strings.Contains(string(raw), "5m0s") {
		t.Fatalf("unexpected mcp config:\n%s", raw)
	}
	var parsed struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("parse mcp config: %v\n%s", err, raw)
	}
	permission := parsed.MCPServers["podiom_permission"]
	env, ok := permission["env"].(map[string]any)
	if !ok {
		t.Fatalf("permission MCP missing env: %+v", permission)
	}
	if got := env[config.EnvHome]; got != "/data/podiom" {
		t.Fatalf("permission MCP %s env = %v, want /data/podiom", config.EnvHome, got)
	}
}

func TestClaudeArgsIncludesAssignedMCPServersStrictly(t *testing.T) {
	workspace := t.TempDir()
	c := &Claude{}
	args, cleanup, _, err := c.args(TurnRequest{
		SessionID: "session-2",
		Settings: TurnSettings{
			PermissionMode: config.PermissionYolo,
			WorkspaceDir:   workspace,
			MCPServers: []podiommcp.Server{{
				Name:      "filesystem",
				Transport: podiommcp.TransportStdio,
				Command:   "npx",
				Args:      []string{"-y", "@modelcontextprotocol/server-filesystem"},
			}},
		},
	}, true)
	defer cleanup()
	if err != nil {
		t.Fatalf("args: %v", err)
	}
	got := strings.Join(args, " ")
	if !strings.Contains(got, "--strict-mcp-config") {
		t.Fatalf("expected strict mcp config in args: %q", got)
	}
	configIndex := indexOf(args, "--mcp-config")
	if configIndex == -1 || configIndex+1 >= len(args) {
		t.Fatalf("missing mcp config path in args: %#v", args)
	}
	raw, err := os.ReadFile(args[configIndex+1])
	if err != nil {
		t.Fatalf("read mcp config: %v", err)
	}
	var parsed struct {
		MCPServers map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("parse generated config: %v\n%s", err, raw)
	}
	if _, ok := parsed.MCPServers["filesystem"]; !ok {
		t.Fatalf("assigned server missing from config: %s", raw)
	}
	if _, ok := parsed.MCPServers["podiom_permission"]; ok {
		t.Fatalf("yolo config should not include permission relay: %s", raw)
	}
}

func TestClaudeArgsYoloBypassesPermissions(t *testing.T) {
	c := &Claude{}
	workspace := t.TempDir()
	args, cleanup, _, err := c.args(TurnRequest{
		Handle: Handle{ID: "claude-session"},
		Settings: TurnSettings{
			PermissionMode: config.PermissionYolo,
			WorkspaceDir:   workspace,
		},
	}, true)
	defer cleanup()
	if err != nil {
		t.Fatalf("args: %v", err)
	}
	got := strings.Join(args, " ")
	if !strings.Contains(got, "--permission-mode bypassPermissions") {
		t.Fatalf("expected yolo permissions in args: %q", got)
	}
	if !strings.Contains(got, "--resume claude-session") {
		t.Fatalf("expected resume handle in args: %q", got)
	}
	// Skills exposure: the workspace (holding .claude/skills) is added so Claude
	// discovers the union (S6).
	if !strings.Contains(got, "--add-dir "+workspace) {
		t.Fatalf("expected --add-dir %s in args: %q", workspace, got)
	}
}

func TestClaudeArgsIncludesBestEffortNativeAgents(t *testing.T) {
	c := &Claude{}
	workspace := t.TempDir()
	args, cleanup, native, err := c.args(TurnRequest{
		Settings: TurnSettings{
			PermissionMode:  config.PermissionYolo,
			WorkspaceDir:    workspace,
			NativeAgentName: "podiom-builder-12345678",
			NativeAgents: []NativeAgent{{
				Name:         "podiom-builder-12345678",
				Description:  "Podiom agent builder",
				Instructions: "builder instructions",
				Model:        "sonnet",
				Effort:       "medium",
			}},
		},
	}, true)
	defer cleanup()
	if err != nil {
		t.Fatalf("args: %v", err)
	}
	if !native {
		t.Fatalf("expected native agent projection to be enabled")
	}
	got := strings.Join(args, " ")
	for _, want := range []string{"--agents", "--agent podiom-builder-12345678"} {
		if !strings.Contains(got, want) {
			t.Fatalf("args %q missing %q", got, want)
		}
	}
	idx := indexOf(args, "--agents")
	if idx == -1 || idx+1 >= len(args) {
		t.Fatalf("missing --agents payload: %#v", args)
	}
	if !strings.Contains(args[idx+1], `"podiom-builder-12345678"`) || !strings.Contains(args[idx+1], `"builder instructions"`) {
		t.Fatalf("unexpected native agents JSON: %s", args[idx+1])
	}
}

func TestClaudeNativeAgentFailureRetriesWithoutNativeAgents(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake CLI is Unix-only")
	}
	dir := t.TempDir()
	fakeClaude := filepath.Join(dir, "claude")
	if err := os.WriteFile(fakeClaude, []byte(`#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = "--agent" ]; then
    echo "native agent rejected" >&2
    exit 2
  fi
done
cat >/dev/null
printf '%s\n' '{"type":"assistant","message":{"content":[{"type":"text","text":"fallback ok"}]}}'
`), 0o755); err != nil {
		t.Fatalf("write fake claude: %v", err)
	}

	c := &Claude{bin: fakeClaude}
	events, err := c.SendTurn(context.Background(), TurnRequest{
		Message: "hello",
		Settings: TurnSettings{
			PermissionMode:  config.PermissionYolo,
			WorkspaceDir:    dir,
			NativeAgentName: "podiom-builder-12345678",
			NativeAgents: []NativeAgent{{
				Name:         "podiom-builder-12345678",
				Description:  "Podiom agent builder",
				Instructions: "builder instructions",
			}},
		},
	})
	if err != nil {
		t.Fatalf("send turn: %v", err)
	}
	var final string
	for event := range events {
		if event.Kind == EventAssistantMessage {
			final = event.Content
		}
	}
	if final != "fallback ok" {
		t.Fatalf("final message = %q, want fallback ok", final)
	}
}

func TestParseClaudeStream(t *testing.T) {
	input := strings.NewReader(`{"type":"system","session_id":"abc"}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"O"}},"session_id":"abc"}
{"type":"assistant_delta","delta":{"text":"hel"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"hello"}]}}
`)
	out := make(chan Event, 8)
	if err := parseClaudeStream(context.Background(), input, out); err != nil {
		t.Fatalf("parse: %v", err)
	}
	close(out)
	var events []Event
	for event := range out {
		events = append(events, event)
	}
	if len(events) != 4 {
		b, _ := json.Marshal(events)
		t.Fatalf("expected 4 events, got %d: %s", len(events), b)
	}
	if events[0].Kind != EventHandleUpdated || events[0].Handle.ID != "abc" {
		t.Fatalf("bad handle event: %+v", events[0])
	}
	if events[1].Kind != EventAssistantDelta || events[1].Content != "O" {
		t.Fatalf("bad nested delta event: %+v", events[1])
	}
	if events[2].Kind != EventAssistantDelta || events[2].Content != "hel" {
		t.Fatalf("bad delta event: %+v", events[2])
	}
	if events[3].Kind != EventAssistantMessage || events[3].Content != "hello" {
		t.Fatalf("bad assistant event: %+v", events[3])
	}
}

func TestParseClaudeToolUse(t *testing.T) {
	// A complete assistant message with mixed text + tool_use blocks must yield
	// the assistant text once and one EventToolUse per tool_use block, while the
	// streaming partial (content_block_start) emits no tool_use.
	input := strings.NewReader(`{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"tool_use","id":"toolu_partial","name":"Bash","input":{}}}}
{"type":"assistant","message":{"content":[{"type":"text","text":"running it"},{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"npm install left-pad"}},{"type":"tool_use","id":"toolu_2","name":"Read","input":{"file_path":"/repo/main.go"}}]}}
`)
	out := make(chan Event, 16)
	if err := parseClaudeStream(context.Background(), input, out); err != nil {
		t.Fatalf("parse: %v", err)
	}
	close(out)
	var toolUses []ToolUse
	assistantCount := 0
	for event := range out {
		switch event.Kind {
		case EventToolUse:
			if event.ToolUse != nil {
				toolUses = append(toolUses, *event.ToolUse)
			}
		case EventAssistantMessage:
			assistantCount++
		}
	}
	if assistantCount != 1 {
		t.Fatalf("assistant messages = %d, want 1", assistantCount)
	}
	if len(toolUses) != 2 {
		t.Fatalf("tool uses = %+v, want 2 (partial must not emit)", toolUses)
	}
	if got := toolUses[0]; got.Name != "Bash" || got.ToolUseID != "toolu_1" || got.Summary != "npm install left-pad" {
		t.Fatalf("bad bash tool use: %+v", got)
	}
	if got := toolUses[1]; got.Name != "Read" || got.Summary != "/repo/main.go" {
		t.Fatalf("bad read tool use: %+v", got)
	}
}

func TestParseClaudeDelegationSummary(t *testing.T) {
	for _, name := range []string{"Agent", "Task"} {
		t.Run(name, func(t *testing.T) {
			input := strings.NewReader(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu_1","name":"` + name + `","input":{"description":"Review changes","prompt":"Longer instructions"}}]}}` + "\n")
			out := make(chan Event, 8)
			if err := parseClaudeStream(context.Background(), input, out); err != nil {
				t.Fatal(err)
			}
			close(out)
			for event := range out {
				if event.Kind == EventToolUse {
					if got := event.ToolUse; got == nil || got.Name != name || got.Summary != "Review changes" {
						t.Fatalf("unexpected delegation: %+v", got)
					}
					return
				}
			}
			t.Fatal("missing delegation event")
		})
	}
}

func TestParseClaudeNativeAgentActivity(t *testing.T) {
	input := strings.NewReader(`{"type":"system","subtype":"task_started","task_id":"agent-1","tool_use_id":"toolu_1","description":"Review changes","subagent_type":"podiom-reviewer-12345678","task_type":"local_agent","session_id":"abc"}
{"type":"system","subtype":"task_notification","task_id":"agent-1","tool_use_id":"toolu_1","status":"completed","summary":"done","session_id":"abc"}
`)
	out := make(chan Event, 8)
	if err := parseClaudeStream(context.Background(), input, out); err != nil {
		t.Fatalf("parse: %v", err)
	}
	close(out)
	var activities []NativeAgentActivity
	for event := range out {
		if event.Kind == EventNativeAgentActivity && event.NativeAgent != nil {
			activities = append(activities, *event.NativeAgent)
		}
	}
	if len(activities) != 2 {
		t.Fatalf("activities = %+v, want start and completion", activities)
	}
	if got := activities[0]; got.Status != "started" || got.TaskID != "agent-1" || got.ProviderAgentName != "podiom-reviewer-12345678" || got.ToolUseID != "toolu_1" {
		t.Fatalf("bad start activity: %+v", got)
	}
	if got := activities[1]; got.Status != "completed" || got.TaskID != "agent-1" || got.ProviderAgentName != "" {
		t.Fatalf("bad completion activity: %+v", got)
	}
}

func TestClaudeNativeAgentActivityEnrichment(t *testing.T) {
	req := TurnRequest{Settings: TurnSettings{NativeAgents: []NativeAgent{{
		PodiomName: "Researcher",
		Name:       "podiom-researcher-12345678",
	}}}}
	track := claudeStreamTrack{nativeAgentTasks: map[string]NativeAgentActivity{}}
	start, ok := enrichClaudeNativeAgentActivity(req, &track, &NativeAgentActivity{
		TaskID:            "agent-1",
		ProviderAgentName: "podiom-researcher-12345678",
		Status:            "started",
	})
	if !ok {
		t.Fatal("start activity was dropped")
	}
	if start.PodiomAgentName != "Researcher" || start.DisplayName != "Researcher" {
		t.Fatalf("bad start enrichment: %+v", start)
	}
	done, ok := enrichClaudeNativeAgentActivity(req, &track, &NativeAgentActivity{
		TaskID: "agent-1",
		Status: "completed",
	})
	if !ok {
		t.Fatal("completion activity was dropped")
	}
	if done.ProviderAgentName != "podiom-researcher-12345678" || done.DisplayName != "Researcher" || done.Status != "completed" {
		t.Fatalf("bad completion enrichment: %+v", done)
	}
}

func TestParseClaudeReasoningStream(t *testing.T) {
	// The shapes Claude emits: thinking prose is under "thinking", not "text".
	input := strings.NewReader(`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"working"}}}
{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"private","signature":"sig"},{"type":"text","text":"public"}]}}
`)
	out := make(chan Event, 8)
	if err := parseClaudeStream(context.Background(), input, out); err != nil {
		t.Fatalf("parse: %v", err)
	}
	close(out)
	var events []Event
	for event := range out {
		events = append(events, event)
	}
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %+v", events)
	}
	if events[0].Kind != EventReasoningDelta || events[0].Content != "working" {
		t.Fatalf("bad reasoning delta: %+v", events[0])
	}
	if events[1].Kind != EventReasoningMessage || events[1].Content != "private" {
		t.Fatalf("bad reasoning message: %+v", events[1])
	}
	if events[2].Kind != EventAssistantMessage || events[2].Content != "public" {
		t.Fatalf("bad assistant message: %+v", events[2])
	}
}

// Core splits a turn into working notes and an answer at tool-call boundaries,
// which only works if an assistant line emits its text *before* the tool_use it
// carries. This pins that order.
func TestParseClaudeEmitsTextBeforeToolUseInOneMessage(t *testing.T) {
	input := strings.NewReader(`{"type":"assistant","message":{"content":[{"type":"thinking","text":"private"},{"type":"text","text":"let me look"},{"type":"tool_use","id":"tu-1","name":"Read","input":{"file_path":"/tmp/a"}}]}}
`)
	out := make(chan Event, 8)
	if err := parseClaudeStream(context.Background(), input, out); err != nil {
		t.Fatalf("parse: %v", err)
	}
	close(out)
	var kinds []EventKind
	for event := range out {
		kinds = append(kinds, event.Kind)
	}
	want := []EventKind{EventReasoningMessage, EventAssistantMessage, EventToolUse}
	if len(kinds) != len(want) {
		t.Fatalf("event kinds = %v, want %v", kinds, want)
	}
	for i, w := range want {
		if kinds[i] != w {
			t.Fatalf("event[%d] = %q, want %q (full order %v)", i, kinds[i], w, kinds)
		}
	}
}

func TestParseClaudeRateLimitErrorEvent(t *testing.T) {
	input := strings.NewReader(`{"type":"error","error":{"message":"Claude usage limit reached. Try again later."}}
`)
	out := make(chan Event, 1)
	if err := parseClaudeStream(context.Background(), input, out); err != nil {
		t.Fatalf("parse: %v", err)
	}
	close(out)
	event := <-out
	if event.Kind != EventRateLimited {
		t.Fatalf("expected rate limit event, got %+v", event)
	}
}

func TestParseClaudeResultRateLimited(t *testing.T) {
	cases := []struct {
		name    string
		line    string
		limited bool
	}{
		{"usage limit banner", `{"type":"result","subtype":"success","is_error":false,"result":"Claude AI usage limit reached|1783650000"}`, true},
		{"error result with limit text", `{"type":"result","is_error":true,"result":"API Error: 429 too many requests"}`, true},
		{"api error status 429", `{"type":"result","is_error":true,"api_error_status":429,"result":"request failed"}`, true},
		{"reply that merely mentions rate limits", `{"type":"result","is_error":false,"result":"The rate limit fallback logic looks correct."}`, false},
		{"error without limit text", `{"type":"result","is_error":true,"result":"something else broke"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			events, err := parseClaudeLine([]byte(tc.line))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if len(events) != 1 {
				t.Fatalf("expected 1 event, got %+v", events)
			}
			if limited := events[0].Kind == EventRateLimited; limited != tc.limited {
				t.Fatalf("rate limited = %v, want %v: %+v", limited, tc.limited, events[0])
			}
		})
	}
}

func TestParseClaudeResultRecordsUsageBeforeTerminalEvent(t *testing.T) {
	cases := []struct {
		name     string
		line     string
		terminal EventKind
		want     int64
	}{
		{
			name:     "rate limited",
			line:     `{"type":"result","is_error":true,"result":"Claude AI usage limit reached|1783650000","usage":{"input_tokens":52000,"cache_read_input_tokens":30000,"output_tokens":120}}`,
			terminal: EventRateLimited,
			want:     82120,
		},
		{
			name:     "auth required",
			line:     `{"type":"result","subtype":"success","is_error":true,"terminal_reason":"api_error","result":"Not logged in · Please run /login","usage":{"input_tokens":400,"output_tokens":20}}`,
			terminal: EventAuthRequired,
			want:     420,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			events, err := parseClaudeLine([]byte(tc.line))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			usageIdx, terminalIdx := -1, -1
			var gotTotal int64
			for i, e := range events {
				switch e.Kind {
				case EventTurnUsage:
					usageIdx = i
					if e.TurnUsage != nil {
						gotTotal = e.TurnUsage.Total()
					}
				case tc.terminal:
					terminalIdx = i
				}
			}
			if usageIdx < 0 {
				t.Fatalf("expected EventTurnUsage, got %+v", events)
			}
			if terminalIdx < 0 {
				t.Fatalf("expected %s, got %+v", tc.terminal, events)
			}
			if gotTotal != tc.want {
				t.Fatalf("usage total = %d, want %d", gotTotal, tc.want)
			}
			if usageIdx >= terminalIdx {
				t.Fatalf("EventTurnUsage (index %d) must precede %s (index %d): %+v", usageIdx, tc.terminal, terminalIdx, events)
			}
		})
	}
}

func TestParseClaudeRateLimitEvent(t *testing.T) {
	events, err := parseClaudeLine([]byte(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1783650000,"rateLimitType":"five_hour"}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(events) != 1 || events[0].Kind != EventRateLimited {
		t.Fatalf("expected rate limit event for rejected status, got %+v", events)
	}
	events, err = parseClaudeLine([]byte(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1783650000,"rateLimitType":"five_hour"}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("allowed status must not emit events, got %+v", events)
	}
}

func TestParseClaudeJSONArrayAnswer(t *testing.T) {
	const answer = `[{"name":"alpha","port":80},{"name":"beta","port":443}]`
	for _, tt := range []struct {
		name string
		line string
		want string
	}{
		{"result", `{"type":"result","result":"[{\"name\":\"alpha\",\"port\":80},{\"name\":\"beta\",\"port\":443}]"}`, answer},
		{"assistant", `{"type":"assistant","message":{"content":[{"type":"text","text":"[{\"name\":\"alpha\",\"port\":80},{\"name\":\"beta\",\"port\":443}]"}]}}`, answer},
		{"mixed", `{"type":"result","result":"[{\"question\":\"Which region?\"},{\"name\":\"beta\"}]"}`, `[{"question":"Which region?"},{"name":"beta"}]`},
		{"blank", `{"type":"result","result":"[{\"question\":\"   \"}]"}`, `[{"question":"   "}]`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			events := parseClaudeLineForTest(t, tt.line)
			if len(events) != 1 || events[0].Kind != EventAssistantMessage || events[0].Content != tt.want {
				t.Fatalf("events = %+v, want only an assistant message with %q", events, tt.want)
			}
		})
	}
}

func TestParseClaudeJSONQuestions(t *testing.T) {
	for _, tt := range []struct {
		name string
		line string
	}{
		{"bare", `{"type":"result","result":"[{\"question\":\"Which region?\",\"options\":[{\"label\":\"eu\"}]}]"}`},
		{"wrapped", `{"type":"result","result":"{\"questions\":[{\"question\":\"Which region?\",\"options\":[{\"label\":\"eu\"}]}]}"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			events := parseClaudeLineForTest(t, tt.line)
			if len(events) != 1 || events[0].Kind != EventUserInputRequest || events[0].UserInputRequest == nil {
				t.Fatalf("events = %+v, want only a user input request", events)
			}
			req := events[0].UserInputRequest
			if !req.EndsTurn || len(req.Questions) != 1 {
				t.Fatalf("bad request: %+v", req)
			}
			q := req.Questions[0]
			if q.Question != "Which region?" || len(q.Options) != 1 || q.Options[0].Label != "eu" {
				t.Fatalf("bad question: %+v", q)
			}
		})
	}
}

func TestParseClaudeRawQuestionsText(t *testing.T) {
	input := strings.NewReader(`{"type":"assistant","message":{"content":[{"type":"text","text":"questions: [{\"question\":\"What do you want from \\\"testing roadmap\\\"?\",\"header\":\"Intent\",\"options\":[{\"label\":\"Draft a testing roadmap\",\"description\":\"Create a phased plan/document for what testing to build over time.\"},{\"label\":\"Roadmap for a specific project\",\"description\":\"Analyze an existing codebase and produce a tailored testing strategy.\"}],\"multiSelect\":false}]"}]}}
`)
	out := make(chan Event, 2)
	if err := parseClaudeStream(context.Background(), input, out); err != nil {
		t.Fatalf("parse: %v", err)
	}
	close(out)
	event := <-out
	if event.Kind != EventUserInputRequest || event.UserInputRequest == nil {
		t.Fatalf("expected user input request, got %+v", event)
	}
	req := event.UserInputRequest
	if req.Provider != config.ProviderClaude || len(req.Questions) != 1 {
		t.Fatalf("bad request: %+v", req)
	}
	q := req.Questions[0]
	if q.ID != "q1" || q.Header != "Intent" || q.MultiSelect {
		t.Fatalf("bad question metadata: %+v", q)
	}
	if !req.EndsTurn {
		t.Fatal("raw question text must remain a turn-ending fallback")
	}
	if len(q.Options) != 2 || q.Options[0].Label != "Draft a testing roadmap" {
		t.Fatalf("bad options: %+v", q.Options)
	}
	select {
	case extra, ok := <-out:
		if !ok {
			return
		}
		t.Fatalf("raw question text should be suppressed, got extra event %+v", extra)
	default:
	}
}

func TestParseClaudeToolUseQuestions(t *testing.T) {
	input := strings.NewReader(`{"type":"assistant","session_id":"claude-session","message":{"content":[{"type":"tool_use","id":"toolu_question","name":"AskUserQuestion","input":{"questions":[{"id":"intent","question":"Pick one","header":"Intent","multiSelect":true,"options":[{"label":"A","description":"Alpha"},{"label":"B","description":"Beta"}]}],"autoResolutionMs":120000}}]}}
`)
	out := make(chan Event, 3)
	if err := parseClaudeStream(context.Background(), input, out); err != nil {
		t.Fatalf("parse: %v", err)
	}
	close(out)
	<-out // handle update
	event := <-out
	if event.Kind != EventUserInputRequest || event.UserInputRequest == nil {
		t.Fatalf("expected user input request, got %+v", event)
	}
	req := event.UserInputRequest
	if req.ItemID != "toolu_question" || req.AutoResolutionMS != 120000 {
		t.Fatalf("bad request metadata: %+v", req)
	}
	if !req.Questions[0].MultiSelect || req.Questions[0].ID != "intent" {
		t.Fatalf("bad question: %+v", req.Questions[0])
	}
	if !req.EndsTurn {
		t.Fatal("stream-parsed tool question must end the turn")
	}
}

func TestParseClaudeToolUseQuestionSuppressedForPermissionRelay(t *testing.T) {
	input := strings.NewReader(`{"type":"assistant","session_id":"claude-session","message":{"content":[{"type":"tool_use","id":"toolu_question","name":"AskUserQuestion","input":{"questions":[{"question":"Pick one","header":"Intent","multiSelect":false,"options":[{"label":"A"},{"label":"B"}]}]}}]}}
`)
	out := make(chan Event, 4)
	if err := parseClaudeStream(context.Background(), input, out, claudeStreamOptions{SuppressStructuredQuestions: true}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	close(out)
	var sawToolUse bool
	for event := range out {
		if event.Kind == EventUserInputRequest {
			t.Fatalf("permission relay mode emitted duplicate question: %+v", event)
		}
		if event.Kind == EventToolUse {
			sawToolUse = true
		}
	}
	if !sawToolUse {
		t.Fatal("question suppression must retain the tool-use audit event")
	}
}

func TestParseClaudeRawQuestionRemainsFallbackWithPermissionRelay(t *testing.T) {
	input := strings.NewReader(`{"type":"assistant","message":{"content":[{"type":"text","text":"questions: [{\"question\":\"Pick one\",\"options\":[{\"label\":\"A\"},{\"label\":\"B\"}],\"multiSelect\":false}]"}]}}
`)
	out := make(chan Event, 2)
	if err := parseClaudeStream(context.Background(), input, out, claudeStreamOptions{SuppressStructuredQuestions: true}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	close(out)
	event := <-out
	if event.Kind != EventUserInputRequest || event.UserInputRequest == nil || !event.UserInputRequest.EndsTurn {
		t.Fatalf("raw fallback was not preserved: %+v", event)
	}
}

func TestClaudeQuestionViaPermissionRelayModes(t *testing.T) {
	tests := []struct {
		name     string
		settings TurnSettings
		want     bool
	}{
		{name: "approve", settings: TurnSettings{PermissionMode: config.PermissionApprove}, want: true},
		{name: "auto", settings: TurnSettings{PermissionMode: config.PermissionAuto}, want: true},
		{name: "yolo", settings: TurnSettings{PermissionMode: config.PermissionYolo}, want: false},
		{name: "plan", settings: TurnSettings{PermissionMode: config.PermissionApprove, PlanMode: true}, want: false},
		{name: "unattended", settings: TurnSettings{PermissionMode: config.PermissionApprove, Unattended: true}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := claudeQuestionViaPermissionRelay(TurnRequest{Settings: tt.settings}); got != tt.want {
				t.Fatalf("relay = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestClaudeRateLimitedText(t *testing.T) {
	for _, message := range []string{
		"rate limit exceeded",
		"usage_limit_exceeded",
		"too many requests",
		"HTTP 429 from upstream",
	} {
		if !claudeRateLimitedText(message) {
			t.Fatalf("expected %q to be classified as a rate limit", message)
		}
	}
	if claudeRateLimitedText("authentication failed") {
		t.Fatal("auth failure should not be classified as a rate limit")
	}
}

func TestClaudeRateLimited(t *testing.T) {
	tests := []struct {
		name string
		raw  map[string]any
		want bool
	}{
		{name: "status float 429", raw: map[string]any{"status": float64(429)}, want: true},
		{name: "status code float 429", raw: map[string]any{"status_code": float64(429)}, want: true},
		{name: "statusCode float 429", raw: map[string]any{"statusCode": float64(429)}, want: true},
		{name: "status string 429", raw: map[string]any{"status": "429"}, want: true},
		{name: "non 429 status", raw: map[string]any{"status": float64(500)}, want: false},
		{name: "unsupported status type", raw: map[string]any{"status": true}, want: false},
		{name: "message fallback", raw: map[string]any{"message": "API Error: 429 too many requests"}, want: true},
		{name: "empty payload", raw: map[string]any{}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := claudeRateLimited(tt.raw); got != tt.want {
				t.Fatalf("claudeRateLimited(%v) = %v, want %v", tt.raw, got, tt.want)
			}
		})
	}
}

func TestClaudeWaitErrorKeepsProviderMessage(t *testing.T) {
	event, send := claudeWaitEvent(errors.New("exit status 1"), "", claudeStreamTrack{lastMessage: "claude error: not logged in"})
	if send {
		t.Fatalf("expected provider message to be preserved without generic replacement, got send=%v event=%+v", send, event)
	}
}

func TestClaudeWaitErrorUsesStderrWhenNoProviderMessage(t *testing.T) {
	event, send := claudeWaitEvent(errors.New("exit status 1"), "workspace trust prompt declined", claudeStreamTrack{})
	if !send {
		t.Fatal("expected generic event when no provider message was emitted")
	}
	if event.Kind != EventAssistantMessage || !strings.Contains(event.Content, "workspace trust prompt declined") {
		t.Fatalf("unexpected event: %+v", event)
	}
}

// A signed-out CLI must produce the structured auth event, not a chat bubble
// telling the user to go find a terminal.
func TestClaudeWaitErrorSignalsAuthRequired(t *testing.T) {
	for _, stderr := range []string{
		"Not logged in · Please run /login",
		"Login expired · Please run /login",
		"OAuth token revoked · Please run /login",
		"Your organization has disabled API key authentication · Run /login to sign in with your claude.ai account",
	} {
		event, send := claudeWaitEvent(errors.New("exit status 1"), stderr, claudeStreamTrack{})
		if !send || event.Kind != EventAuthRequired {
			t.Fatalf("stderr %q produced %+v (send=%v), want EventAuthRequired", stderr, event, send)
		}
		if event.Content != stderr {
			t.Fatalf("content = %q, want the provider's own wording %q", event.Content, stderr)
		}
	}
}

// Transient and API-key failures must stay ordinary errors: signing in would
// not fix either, and offering to would send the user down the wrong path.
func TestClaudeAuthFailureTextExcludesNonSignInErrors(t *testing.T) {
	for _, message := range []string{
		"Authentication error · This may be a temporary network issue, please try again",
		"Invalid API key · Fix external API key",
		"Credit balance is too low",
		"Prompt is too long",
	} {
		if claudeAuthFailureText(message) {
			t.Fatalf("%q should not be classified as a sign-in failure", message)
		}
	}
}

// A message already delivered to the user wins: the turn said something, so
// replacing it with a sign-in card would drop real output.
func TestClaudeWaitErrorPrefersDeliveredMessageOverAuthCard(t *testing.T) {
	event, send := claudeWaitEvent(errors.New("exit status 1"), "", claudeStreamTrack{lastMessage: "partial answer"})
	if send {
		t.Fatalf("expected no event, got %+v", event)
	}
}

func TestCollectStderrKeepsTail(t *testing.T) {
	got := collectStderr(strings.NewReader("0123456789abcdef"), 6)
	if got.err != nil {
		t.Fatalf("collect stderr: %v", got.err)
	}
	if got.text != "abcdef" {
		t.Fatalf("expected stderr tail, got %q", got.text)
	}
}

func indexOf(values []string, want string) int {
	for i, value := range values {
		if value == want {
			return i
		}
	}
	return -1
}

func TestClaudeContextEventAndWindow(t *testing.T) {
	contextStatus := func(t *testing.T, line string) *ContextStatus {
		t.Helper()
		events, err := parseClaudeLine([]byte(line))
		if err != nil {
			t.Fatalf("parse %s: %v", line, err)
		}
		for _, event := range events {
			if event.Kind == EventContextStatus {
				return event.ContextStatus
			}
		}
		return nil
	}

	// An assistant line's message.usage is one API request's prompt: input plus
	// both cache classes, output excluded.
	status := contextStatus(t, `{"type":"assistant","message":{"usage":{"input_tokens":50000,"cache_creation_input_tokens":1000,"cache_read_input_tokens":30000,"output_tokens":400}}}`)
	if status == nil || status.UsedTokens != 81000 {
		t.Fatalf("assistant context status = %+v, want 81000 used", status)
	}
	if status.MaxTokens != 0 {
		t.Errorf("max tokens should be stamped later, got %d", status.MaxTokens)
	}

	// The result line's usage sums every API call the run made — reading it as a
	// window snapshot is what reported multiples of the window on long turns.
	if status := contextStatus(t, `{"type":"result","result":"done","usage":{"input_tokens":50000,"cache_creation_input_tokens":1000,"cache_read_input_tokens":30000,"output_tokens":400}}`); status != nil {
		t.Errorf("result line should not report context, got %+v", status)
	}

	// Subagent lines describe their own window, not the session's.
	if status := contextStatus(t, `{"type":"assistant","parent_tool_use_id":"toolu_1","message":{"usage":{"input_tokens":900,"cache_read_input_tokens":100}}}`); status != nil {
		t.Errorf("sidechain line should not report context, got %+v", status)
	}

	// No usage → no event.
	if status := contextStatus(t, `{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}]}}`); status != nil {
		t.Errorf("expected no context event without usage, got %+v", status)
	}

	if got := claudeContextWindow("claude-sonnet-4-5"); got != claudeDefaultContextWindow {
		t.Errorf("default window = %d, want %d", got, claudeDefaultContextWindow)
	}
	if got := claudeContextWindow("claude-sonnet-4-5[1m]"); got != 1_000_000 {
		t.Errorf("1M window = %d, want 1000000", got)
	}
}

func TestClaudeTurnUsageEvent(t *testing.T) {
	// Billed usage is taken from the terminal result event, including output.
	var result map[string]any
	if err := json.Unmarshal([]byte(`{"type":"result","result":"done","usage":{"input_tokens":50000,"cache_creation_input_tokens":1000,"cache_read_input_tokens":30000,"output_tokens":400}}`), &result); err != nil {
		t.Fatal(err)
	}
	event, ok := claudeTurnUsageEvent(result)
	if !ok || event.Kind != EventTurnUsage || event.TurnUsage == nil {
		t.Fatalf("expected turn usage event, got %+v ok=%v", event, ok)
	}
	tu := *event.TurnUsage
	if tu.Input != 50000 || tu.Output != 400 || tu.CacheWrite != 1000 || tu.CacheRead != 30000 {
		t.Errorf("breakdown = %+v", tu)
	}
	if tu.Total() != 81400 {
		t.Errorf("total = %d, want 81400", tu.Total())
	}

	// The full parse only emits it on the terminal result, not per-message.
	assistantEvents, err := parseClaudeLine([]byte(`{"type":"assistant","message":{"usage":{"input_tokens":10,"output_tokens":2}}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range assistantEvents {
		if e.Kind == EventTurnUsage {
			t.Error("assistant event must not emit turn usage (would double-count)")
		}
	}
	resultEvents, err := parseClaudeLine([]byte(`{"type":"result","result":"done","usage":{"input_tokens":10,"output_tokens":2}}`))
	if err != nil {
		t.Fatal(err)
	}
	var sawUsage bool
	for _, e := range resultEvents {
		if e.Kind == EventTurnUsage {
			sawUsage = true
		}
	}
	if !sawUsage {
		t.Error("result event should emit a turn usage event")
	}

	// No usage → no event.
	var bare map[string]any
	if err := json.Unmarshal([]byte(`{"type":"result","result":"hi"}`), &bare); err != nil {
		t.Fatal(err)
	}
	if _, ok := claudeTurnUsageEvent(bare); ok {
		t.Error("expected no turn usage event without usage")
	}
}

func TestClaudeEnvAppliesExtraEnv(t *testing.T) {
	t.Setenv("PODIOM_TEST_TOKEN", "inherited")

	// Nil supplier is a no-op.
	c := &Claude{}
	for _, kv := range c.env("") {
		if kv == "PODIOM_TEST_TOKEN=stored" {
			t.Fatal("nil supplier must not inject values")
		}
	}

	// Supplier pairs are injected and a stored value wins over an inherited
	// variable of the same name.
	c = &Claude{extraEnv: func() []string {
		return []string{"PODIOM_TEST_TOKEN=stored", "GITHUB_TOKEN=tok_123", "malformed"}
	}}
	env := c.env("/profile")
	var sawStored, sawInherited, sawNew, sawProfile bool
	for _, kv := range env {
		switch kv {
		case "PODIOM_TEST_TOKEN=stored":
			sawStored = true
		case "PODIOM_TEST_TOKEN=inherited":
			sawInherited = true
		case "GITHUB_TOKEN=tok_123":
			sawNew = true
		case "CLAUDE_CONFIG_DIR=/profile":
			sawProfile = true
		}
	}
	if !sawStored || sawInherited {
		t.Fatalf("stored value should replace inherited: stored=%v inherited=%v", sawStored, sawInherited)
	}
	if !sawNew {
		t.Fatal("supplier pair missing from env")
	}
	if !sawProfile {
		t.Fatal("CLAUDE_CONFIG_DIR handling must survive extra env injection")
	}
	for _, kv := range env {
		if kv == "malformed" {
			t.Fatal("malformed supplier pairs must be dropped")
		}
	}
}

// The CLI reports a signed-out account as a synthetic *assistant* message, not
// a stream error — this envelope is copied from a real `claude -p` run against
// a logged-out CLAUDE_CONFIG_DIR. Classifying it as model output is what used
// to put "Please run /login" in the transcript as if the agent had said it.
func TestParseClaudeStreamRoutesSyntheticAuthMessageToAuthEvent(t *testing.T) {
	line := `{"type":"assistant","message":{"id":"1","model":"<synthetic>","role":"assistant",` +
		`"type":"message","content":[{"type":"text","text":"Not logged in · Please run /login"}]},` +
		`"error":"authentication_failed","is_api_error_message":true}`
	events := parseClaudeLineForTest(t, line)
	if len(events) != 1 {
		t.Fatalf("events = %+v, want exactly the auth event", events)
	}
	if events[0].Kind != EventAuthRequired {
		t.Fatalf("kind = %q, want %q", events[0].Kind, EventAuthRequired)
	}
	if events[0].Content != "Not logged in · Please run /login" {
		t.Fatalf("content = %q", events[0].Content)
	}
}

// The terminal result line repeats the same text with is_error set.
func TestParseClaudeStreamRoutesAuthResultLineToAuthEvent(t *testing.T) {
	line := `{"type":"result","subtype":"success","is_error":true,"terminal_reason":"api_error",` +
		`"result":"Not logged in · Please run /login"}`
	events := parseClaudeLineForTest(t, line)
	if len(events) != 1 || events[0].Kind != EventAuthRequired {
		t.Fatalf("events = %+v, want exactly the auth event", events)
	}
}

// A real model answer that merely talks about signing in stays an ordinary
// message: the wording is only consulted on lines already marked as CLI errors.
func TestParseClaudeStreamKeepsGenuineMessageMentioningLogin(t *testing.T) {
	line := `{"type":"assistant","message":{"id":"1","model":"claude-opus-4-8","role":"assistant",` +
		`"type":"message","content":[{"type":"text","text":"You are not logged in yet — run /login to continue."}]}}`
	events := parseClaudeLineForTest(t, line)
	if len(events) != 1 || events[0].Kind != EventAssistantMessage {
		t.Fatalf("events = %+v, want an ordinary assistant message", events)
	}
}

// parseClaudeLineForTest runs one stream-json line through the real parser.
func parseClaudeLineForTest(t *testing.T, line string) []Event {
	t.Helper()
	out := make(chan Event, 8)
	if err := parseClaudeStream(context.Background(), strings.NewReader(line+"\n"), out); err != nil {
		t.Fatalf("parse: %v", err)
	}
	close(out)
	var events []Event
	for event := range out {
		events = append(events, event)
	}
	return events
}

// TestClaudeEnvPutsToolsetOnPath pins the PATH contract: toolset directories
// lead PATH, so an agent-installed tool wins over a same-named host tool.
func TestClaudeEnvPutsToolsetOnPath(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/bin")
	c := &Claude{toolsetPathDirs: []string{"/data/podiom/toolset/bin", "/data/podiom/toolset/npm/bin"}}

	var path string
	for _, kv := range c.env("") {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	want := "/data/podiom/toolset/bin:/data/podiom/toolset/npm/bin:/usr/bin:/bin"
	if path != want {
		t.Fatalf("PATH = %q, want %q", path, want)
	}
}
func TestIsLowerHex(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "Single hex letter", value: "a", want: true},
		{name: "Single number", value: "0", want: true},
		{name: "All lowercase hex letters", value: "deadbeef", want: true},
		{name: "Numbers", value: "261391", want: true},
		{name: "Hex letter and numbers", value: "0a1b2c", want: true},
		{name: "Non-hex letter", value: "deadg", want: false},
		{name: "Upercase hex letters", value: "DEAD", want: false},
		{name: "Empty string", value: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isLowerHex(tt.value)
			if got != tt.want {
				t.Errorf("for value: %s, got: %v, want: %v", tt.value, got, tt.want)
			}
		})
	}
}

func TestNonEmptyTools(t *testing.T) {
	tests := []struct {
		name  string
		tools []string
		want  []string
	}{
		{name: "Non empty tools", tools: []string{"read", "write"}, want: []string{"read", "write"}},
		{name: "Empty tools", tools: []string{"read", "", " ", "  write "}, want: []string{"read", "write"}},
		{name: "Nil input", tools: []string{}, want: []string{}},
		{name: "Empty input", tools: []string{"  ", ""}, want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := nonEmptyTools(tt.tools)
			if !slices.Equal(got, tt.want) {
				t.Errorf("for tools: %v, got: %v, want: %v", tt.tools, got, tt.want)
			}
		})
	}
}

func TestClaudeToolSummary(t *testing.T) {
	tests := []struct {
		name  string
		tool  string
		input map[string]any
		want  string
	}{
		{name: "Bash command", tool: "Bash", input: map[string]any{"command": "go test ./..."}, want: "go test ./..."},
		{name: "Bash non-string command", tool: "Bash", input: map[string]any{"command": 42}, want: ""},
		{name: "Bash nil input", tool: "Bash", input: nil, want: ""},
		{name: "Write file_path", tool: "Write", input: map[string]any{"file_path": "/a/b.go"}, want: "/a/b.go"},
		{name: "Edit file_path", tool: "Edit", input: map[string]any{"file_path": "/a/c.go"}, want: "/a/c.go"},
		{name: "MultiEdit file_path", tool: "MultiEdit", input: map[string]any{"file_path": "/a/d.go"}, want: "/a/d.go"},
		{name: "NotebookEdit prefers file_path over notebook_path", tool: "NotebookEdit", input: map[string]any{"file_path": "/a/nb.go", "notebook_path": "/a/nb.ipynb"}, want: "/a/nb.go"},
		{name: "NotebookEdit notebook_path fallback", tool: "NotebookEdit", input: map[string]any{"notebook_path": "/a/nb.ipynb"}, want: "/a/nb.ipynb"},
		{name: "Read path fallback", tool: "Read", input: map[string]any{"path": "/fallback"}, want: "/fallback"},
		{name: "Read empty file_path short-circuits fallback", tool: "Read", input: map[string]any{"file_path": "", "path": "/fallback"}, want: ""},
		{name: "WebFetch url", tool: "WebFetch", input: map[string]any{"url": "https://example.com"}, want: "https://example.com"},
		{name: "WebFetch missing url", tool: "WebFetch", input: map[string]any{}, want: ""},
		{name: "WebSearch query", tool: "WebSearch", input: map[string]any{"query": "golang table tests"}, want: "golang table tests"},
		{name: "WebSearch missing query", tool: "WebSearch", input: map[string]any{}, want: ""},
		{name: "Grep pattern", tool: "Grep", input: map[string]any{"pattern": "claudeToolSummary"}, want: "claudeToolSummary"},
		{name: "Grep path only returns empty", tool: "Grep", input: map[string]any{"path": "internal/adapter"}, want: ""},
		{name: "Glob pattern", tool: "Glob", input: map[string]any{"pattern": "*.go"}, want: "*.go"},
		{name: "Glob prefers pattern over path", tool: "Glob", input: map[string]any{"pattern": "*.go", "path": "internal/adapter"}, want: "*.go"},
		{name: "Glob path fallback", tool: "Glob", input: map[string]any{"path": "internal/adapter"}, want: "internal/adapter"},
		{name: "Task description", tool: "Task", input: map[string]any{"description": "Run unit tests"}, want: "Run unit tests"},
		{name: "Unknown tool", tool: "UnknownTool", input: map[string]any{"command": "ls"}, want: ""},
		{name: "Lowercase tool name", tool: "bash", input: map[string]any{"command": "ls"}, want: ""},
		{name: "Uppercase tool name", tool: "BASH", input: map[string]any{"command": "ls"}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := claudeToolSummary(tt.tool, tt.input)
			if got != tt.want {
				t.Errorf("claudeToolSummary(%q, %v) = %q, want %q", tt.tool, tt.input, got, tt.want)
			}
		})
	}
}

func TestInt64FromAny(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  int64
	}{
		{name: "Nil", value: nil, want: 0},
		{name: "Float64 zero", value: float64(0), want: 0},
		{name: "Float64 positive truncates", value: float64(42.9), want: 42},
		{name: "Float64 negative truncates toward zero", value: float64(-3.9), want: -3},
		{name: "Int64 zero", value: int64(0), want: 0},
		{name: "Int64 positive", value: int64(1234567890123), want: 1234567890123},
		{name: "Int64 negative", value: int64(-99), want: -99},
		{name: "Int zero", value: int(0), want: 0},
		{name: "Int positive", value: int(7), want: 7},
		{name: "Int negative", value: int(-7), want: -7},
		{name: "JSON number positive", value: json.Number("42"), want: 42},
		{name: "JSON number negative", value: json.Number("-17"), want: -17},
		{name: "JSON number zero", value: json.Number("0"), want: 0},
		{name: "JSON number float returns zero", value: json.Number("12.7"), want: 0},
		{name: "JSON number invalid returns zero", value: json.Number("abc"), want: 0},
		{name: "JSON number empty returns zero", value: json.Number(""), want: 0},
		{name: "Int32 unsupported", value: int32(5), want: 0},
		{name: "Uint64 unsupported", value: uint64(5), want: 0},
		{name: "Float32 unsupported", value: float32(5.5), want: 0},
		{name: "String unsupported", value: "5", want: 0},
		{name: "Bool unsupported", value: true, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := int64FromAny(tt.value)
			if got != tt.want {
				t.Errorf("int64FromAny(%#v) = %d, want %d", tt.value, got, tt.want)
			}
		})
	}
}
