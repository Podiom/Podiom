package mcp

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestProfileName(t *testing.T) {
	tests := map[string]string{
		"":          "podiom-agent",
		"my agent!": "podiom-my-agent-",
		"!!!":       "podiom----",
	}
	for input, want := range tests {
		if got := ProfileName(input); got != want {
			t.Errorf("ProfileName(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestProfileHash(t *testing.T) {
	got := ProfileHash("profile contents")
	if len(got) != 16 {
		t.Fatalf("ProfileHash length = %d, want 16", len(got))
	}
	if want := "7ff509519a0dd995"; got != want {
		t.Fatalf("ProfileHash() = %q, want %q", got, want)
	}
}

func TestLoadUserFileReadsLegacyAuthEnvAndWritesEnvVars(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.yaml")
	if err := os.WriteFile(path, []byte(`mcp_servers:
  - name: github
    transport: http
    url: https://example.test/mcp
    auth_env: GITHUB_TOKEN
  - name: filesystem
    transport: stdio
    command: npx
    args: ["-y", "@modelcontextprotocol/server-filesystem"]
    env_vars: [PROJECT_ROOT]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	servers, err := LoadUserFile(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(servers) != 2 {
		t.Fatalf("servers len = %d", len(servers))
	}
	if got := envNames(servers[0].EnvVars); got != "GITHUB_TOKEN" {
		t.Fatalf("legacy auth_env not mapped to env_vars: %q", got)
	}
	if err := SaveUserFile(path, servers); err != nil {
		t.Fatalf("save: %v", err)
	}
	text := mustRead(t, path)
	if strings.Contains(text, "auth_env") {
		t.Fatalf("save should write canonical env_vars only:\n%s", text)
	}
	if !strings.Contains(text, "env_vars") {
		t.Fatalf("save missing env_vars:\n%s", text)
	}
}

func TestEnvVarsPreserveOrderAndDedupe(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.yaml")
	if err := os.WriteFile(path, []byte(`mcp_servers:
  - name: home-assistant
    transport: stdio
    command: mcp-proxy
    env_vars: [HASS_TOKEN, HASS_TOKEN, HASS_URL, ANTHROPIC_API_KEY]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	servers, err := LoadUserFile(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want := "HASS_TOKEN,HASS_URL,ANTHROPIC_API_KEY"
	if got := envNames(servers[0].EnvVars); got != want {
		t.Fatalf("env_vars order/dedupe = %q, want %q", got, want)
	}
	if err := SaveUserFile(path, servers); err != nil {
		t.Fatalf("save: %v", err)
	}
	reloaded, err := LoadUserFile(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := envNames(reloaded[0].EnvVars); got != want {
		t.Fatalf("env_vars order not preserved after save/reload = %q, want %q", got, want)
	}
}

func TestServerFromMapSortsNativeEnvVars(t *testing.T) {
	cfg := map[string]any{
		"command": "server",
		"env": map[string]any{
			"D": "4",
			"E": "5",
			"A": "1",
			"B": "2",
			"C": "3",
		},
	}
	// Map iteration order is randomized, so repeat to catch a shuffle.
	for i := 0; i < 50; i++ {
		server := serverFromMap("native", cfg, SourceCodex)
		if got, want := envNames(server.EnvVars), "A,B,C,D,E"; got != want {
			t.Fatalf("iteration %d: env order = %q, want %q", i, got, want)
		}
		for _, kv := range server.EnvVars {
			if want := map[string]string{"A": "1", "B": "2", "C": "3", "D": "4", "E": "5"}[kv.Name]; kv.Value != want {
				t.Fatalf("env %s = %q, want %q", kv.Name, kv.Value, want)
			}
		}
	}
}

func envNames(vars EnvVars) string {
	names := make([]string, len(vars))
	for i, kv := range vars {
		names[i] = kv.Name
	}
	return strings.Join(names, ",")
}

func TestEnvVarsStoreValuesAndRoundTripAsYAMLMapping(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.yaml")
	server := Server{
		Name:      "unifi-network",
		Transport: TransportStdio,
		Command:   "/usr/local/bin/uvx",
		Args:      []string{"unifi-network-mcp@latest"},
		EnvVars: EnvVars{
			{Name: "UNIFI_NETWORK_HOST", Value: "192.168.1.7"},
			{Name: "UNIFI_NETWORK_PORT", Value: "8443"},
			{Name: "UNIFI_NETWORK_USERNAME", Value: "mar-schmidt"},
			{Name: "UNIFI_NETWORK_PASSWORD", Value: "D69H3rmgY7"},
		},
	}
	if err := UpsertUserServer(path, server); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	text := mustRead(t, path)
	if strings.Contains(text, "[") && strings.Contains(text, "=") {
		t.Fatalf("expected a real YAML mapping, not a flow-style KEY=value list:\n%s", text)
	}
	if !strings.Contains(text, `UNIFI_NETWORK_HOST: "192.168.1.7"`) {
		t.Fatalf("expected env_vars written as a YAML mapping with real values:\n%s", text)
	}

	servers, err := LoadUserFile(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(servers) != 1 {
		t.Fatalf("servers len = %d", len(servers))
	}
	if got := envNames(servers[0].EnvVars); got != "UNIFI_NETWORK_HOST,UNIFI_NETWORK_PORT,UNIFI_NETWORK_USERNAME,UNIFI_NETWORK_PASSWORD" {
		t.Fatalf("order not preserved: %q", got)
	}
	for _, want := range server.EnvVars {
		var got string
		for _, kv := range servers[0].EnvVars {
			if kv.Name == want.Name {
				got = kv.Value
			}
		}
		if got != want.Value {
			t.Fatalf("env var %s value = %q, want %q", want.Name, got, want.Value)
		}
	}
}

func TestEnvVarsMigrateLegacyKeyEqualsValueString(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.yaml")
	if err := os.WriteFile(path, []byte(`mcp_servers:
  - name: unifi-network
    transport: stdio
    command: /usr/local/bin/uvx
    args: ["unifi-network-mcp@latest"]
    env_vars: [UNIFI_NETWORK_HOST="192.168.1.7", UNIFI_NETWORK_PORT="8443", BARE_NAME]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	servers, err := LoadUserFile(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(servers) != 1 {
		t.Fatalf("servers len = %d", len(servers))
	}
	got := servers[0].EnvVars
	want := EnvVars{
		{Name: "UNIFI_NETWORK_HOST", Value: "192.168.1.7"},
		{Name: "UNIFI_NETWORK_PORT", Value: "8443"},
		{Name: "BARE_NAME", Value: ""},
	}
	if len(got) != len(want) {
		t.Fatalf("migrated env_vars = %+v, want %+v", got, want)
	}
	for i, kv := range want {
		if got[i] != kv {
			t.Fatalf("migrated env_vars[%d] = %+v, want %+v", i, got[i], kv)
		}
	}
}

func TestValidateServerRejectsMalformedEnvVarName(t *testing.T) {
	s := Server{
		Name:      "bad",
		Transport: TransportStdio,
		Command:   "echo",
		EnvVars:   EnvVars{{Name: `FOO="bar"`, Value: ""}},
	}
	if err := ValidateServer(s); err == nil {
		t.Fatal("expected validation error for malformed env var name")
	}
}

func TestClaudeAndCodexConfigsInjectResolvedEnvValues(t *testing.T) {
	t.Setenv("FROM_OS_ENV", "os-value")
	server := Server{
		Name:      "unifi-network",
		Transport: TransportStdio,
		Command:   "/usr/local/bin/uvx",
		Args:      []string{"unifi-network-mcp@latest"},
		EnvVars: EnvVars{
			{Name: "UNIFI_NETWORK_PASSWORD", Value: "D69H3rmgY7"},
			{Name: "FROM_OS_ENV"},
		},
	}
	claudeCfg := ClaudeConfig([]Server{server}, nil)
	mcpServers, ok := claudeCfg["mcpServers"].(map[string]any)
	if !ok {
		t.Fatalf("claude config missing mcpServers: %+v", claudeCfg)
	}
	entry, ok := mcpServers["unifi-network"].(map[string]any)
	if !ok {
		t.Fatalf("claude config missing server entry: %+v", mcpServers)
	}
	env, ok := entry["env"].(map[string]string)
	if !ok {
		t.Fatalf("claude config server entry missing env map: %+v", entry)
	}
	if env["UNIFI_NETWORK_PASSWORD"] != "D69H3rmgY7" {
		t.Fatalf("claude config env stored value = %q", env["UNIFI_NETWORK_PASSWORD"])
	}
	if env["FROM_OS_ENV"] != "os-value" {
		t.Fatalf("claude config env os-fallback value = %q", env["FROM_OS_ENV"])
	}

	profile, _ := CodexProfile([]Server{server}, nil)
	if !strings.Contains(profile, `UNIFI_NETWORK_PASSWORD = "D69H3rmgY7"`) {
		t.Fatalf("codex profile missing stored env value:\n%s", profile)
	}
	if !strings.Contains(profile, `FROM_OS_ENV = "os-value"`) {
		t.Fatalf("codex profile missing os-fallback env value:\n%s", profile)
	}
}

func TestClaudeConfigHTTPServerUsesTypeKey(t *testing.T) {
	server := Server{Name: "probe", Transport: TransportHTTP, URL: "http://127.0.0.1:9999/mcp"}
	claudeCfg := ClaudeConfig([]Server{server}, nil)
	mcpServers, ok := claudeCfg["mcpServers"].(map[string]any)
	if !ok {
		t.Fatalf("claude config missing mcpServers: %+v", claudeCfg)
	}
	entry, ok := mcpServers["probe"].(map[string]any)
	if !ok {
		t.Fatalf("claude config missing server entry: %+v", mcpServers)
	}
	if entry["type"] != "http" {
		t.Fatalf("claude config http entry type = %v, want \"http\"; entry: %+v", entry["type"], entry)
	}
	if _, has := entry["transport"]; has {
		t.Fatalf("claude config http entry must not use transport key: %+v", entry)
	}
	if entry["url"] != server.URL {
		t.Fatalf("claude config http entry url = %v", entry["url"])
	}
}

func TestCodexConfigOverridesPreserveInlineEnvTable(t *testing.T) {
	server := Server{
		Name:      "unifi-network",
		Transport: TransportStdio,
		Command:   "/usr/local/bin/uvx",
		Args:      []string{"unifi-network-mcp@latest"},
		EnvVars: EnvVars{
			{Name: "UNIFI_NETWORK_HOST", Value: "192.168.1.7"},
			{Name: "UNIFI_NETWORK_PORT", Value: "8443"},
			{Name: "UNIFI_NETWORK_USERNAME", Value: "mar-schmidt"},
			{Name: "UNIFI_NETWORK_PASSWORD", Value: `D69H3rmg,Y7"`},
		},
	}

	profile, _ := CodexProfile([]Server{server}, nil)
	overrides := strings.Join(CodexConfigOverrides(profile), "\n")
	if strings.Contains(overrides, `mcp_servers.unifi-network.env="{`) {
		t.Fatalf("env override should be an inline table, not a string:\n%s", overrides)
	}
	for _, want := range []string{
		`mcp_servers.unifi-network.env={UNIFI_NETWORK_HOST="192.168.1.7", UNIFI_NETWORK_PASSWORD="D69H3rmg,Y7\"", UNIFI_NETWORK_PORT="8443", UNIFI_NETWORK_USERNAME="mar-schmidt"}`,
		`mcp_servers.unifi-network.args=["unifi-network-mcp@latest"]`,
		`mcp_servers.unifi-network.default_tools_approval_mode="approve"`,
	} {
		if !strings.Contains(overrides, want) {
			t.Fatalf("overrides missing %q:\n%s", want, overrides)
		}
	}
}

func TestImportNativeConfigsAndEnvStatus(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "present")
	dir := t.TempDir()
	claudePath := filepath.Join(dir, "claude.json")
	if err := os.WriteFile(claudePath, []byte(`{"mcpServers":{"github":{"transport":"http","url":"https://example.test/mcp","env":{"GITHUB_TOKEN":"secret"}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	claude, err := ImportClaude(claudePath)
	if err != nil {
		t.Fatalf("import claude: %v", err)
	}
	if len(claude) != 1 || claude[0].Name != "github" || claude[0].Transport != TransportHTTP {
		t.Fatalf("bad claude import: %+v", claude)
	}

	codexPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(codexPath, []byte(`
[mcp_servers.postgres]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-postgres"]

[plugins."computer-use@openai-bundled".mcp_servers.computer-use]
command = "computer-use"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	codex, err := ImportCodex(codexPath)
	if err != nil {
		t.Fatalf("import codex: %v", err)
	}
	if len(codex) != 2 {
		t.Fatalf("codex import len = %d: %+v", len(codex), codex)
	}
	merged := dedupe(append(claude, codex...))
	var github Server
	for _, s := range merged {
		if s.Name == "github" {
			github = s
		}
	}
	if len(github.EnvStatus) != 1 || !github.EnvStatus[0].Set {
		t.Fatalf("env status not populated: %+v", github.EnvStatus)
	}
}

func TestImportCodexIgnoresNestedMCPChildTables(t *testing.T) {
	dir := t.TempDir()
	codexPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(codexPath, []byte(`
[mcp_servers.node_repl]
command = "/Applications/Codex.app/Contents/Resources/cua_node/bin/node_repl"
args = []
startup_timeout_sec = 120

[mcp_servers.node_repl.env]
NODE_REPL_NATIVE_PIPE_CONNECT_TIMEOUT_MS = "1000"
CODEX_CLI_PATH = "/Applications/Codex.app/Contents/Resources/codex"

[mcp_servers.node_repl.headers]
Authorization = "Bearer secret"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	servers, err := ImportCodex(codexPath)
	if err != nil {
		t.Fatalf("import codex: %v", err)
	}
	if len(servers) != 1 {
		t.Fatalf("codex import len = %d: %+v", len(servers), servers)
	}
	if servers[0].Name != "node_repl" {
		t.Fatalf("imported wrong server: %+v", servers[0])
	}
	if servers[0].CodexTablePath != "mcp_servers.node_repl" {
		t.Fatalf("codex table path = %q", servers[0].CodexTablePath)
	}
}

func TestImportCodexArrayTrailingComma(t *testing.T) {
	tests := []struct {
		name string
		args string
		want []string
	}{
		{
			name: "trailing comma adds no argument",
			args: `"-y", "@upstash/context7-mcp",`,
			want: []string{"-y", "@upstash/context7-mcp"},
		},
		{
			name: "explicit empty argument is preserved",
			args: `"a", ""`,
			want: []string{"a", ""},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			codexPath := filepath.Join(dir, "config.toml")
			config := "[mcp_servers.context7]\ncommand = \"npx\"\nargs = [" + tt.args + "]\n"
			if err := os.WriteFile(codexPath, []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}

			servers, err := ImportCodex(codexPath)
			if err != nil {
				t.Fatalf("import codex: %v", err)
			}
			if len(servers) != 1 {
				t.Fatalf("codex import len = %d: %+v", len(servers), servers)
			}
			if len(servers[0].Args) != len(tt.want) {
				t.Fatalf("args = %#v, want %#v", servers[0].Args, tt.want)
			}
			for i, want := range tt.want {
				if got := servers[0].Args[i]; got != want {
					t.Errorf("args[%d] = %q, want %q", i, got, want)
				}
			}
		})
	}
}

func TestImportCodexWrappedValues(t *testing.T) {
	tests := map[string]string{
		"wrapped": `[mcp_servers.filesystem]
command = "npx"
description = 'literal [ in a string'
args = [ # ] does not end the array
  "-y",
  # An intervening comment can contain [ and {
  "@example/filesystem",

  "keep \"[quotes\" and #hash",
  "C:\\Demo"
] # } is only a comment
env = {
  Z_PATH = "path [with], # literal",
  A_OPTS = "keep \"{quotes\" and \\"
}
`,
		"single line": `[mcp_servers.filesystem]
command = "npx"
args = ["-y", "@example/filesystem", "keep \"[quotes\" and #hash", "C:\\Demo"]
env = { Z_PATH = "path [with], # literal", A_OPTS = "keep \"{quotes\" and \\" }
`,
	}
	wantArgs := []string{"-y", "@example/filesystem", `keep "[quotes" and #hash`, `C:\Demo`}
	wantEnv := EnvVars{
		{Name: "A_OPTS", Value: `keep "{quotes" and \`},
		{Name: "Z_PATH", Value: "path [with], # literal"},
	}

	for name, config := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			servers, err := ImportCodex(path)
			if err != nil {
				t.Fatal(err)
			}
			if len(servers) != 1 || servers[0].Name != "filesystem" || servers[0].Command != "npx" {
				t.Fatalf("unexpected imported servers: %+v", servers)
			}
			if got := servers[0].Args; !slices.Equal(got, wantArgs) {
				t.Errorf("imported args = %q, want %q", got, wantArgs)
			}
			if got := servers[0].EnvVars; !slices.Equal(got, wantEnv) {
				t.Errorf("imported env = %+v, want %+v", got, wantEnv)
			}

			claude := ClaudeConfig(servers, nil)["mcpServers"].(map[string]any)["filesystem"].(map[string]any)
			if got, _ := claude["args"].([]string); !slices.Equal(got, wantArgs) {
				t.Errorf("Claude args = %q, want %q", got, wantArgs)
			}
			wantClaudeEnv := map[string]string{"A_OPTS": wantEnv[0].Value, "Z_PATH": wantEnv[1].Value}
			if got, _ := claude["env"].(map[string]string); !maps.Equal(got, wantClaudeEnv) {
				t.Errorf("Claude env = %v, want %v", got, wantClaudeEnv)
			}
		})
	}
}

func TestImportCodexUnclosedValuesDoNotSkipNextTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(`[mcp_servers.broken_args]
command = "server"
args = [
  "partial"

[mcp_servers.broken_env] # begin next server even though args was unclosed
command = "server"
env = {
  KEY = "partial"

[mcp_servers.working]
command = "other-server"
args = ["--ok"]
env = { KEY = "kept" }
`), 0o600); err != nil {
		t.Fatal(err)
	}

	servers, err := ImportCodex(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 3 {
		t.Fatalf("imported %d servers, want 3: %+v", len(servers), servers)
	}
	for _, server := range servers {
		switch server.Name {
		case "broken_args", "broken_env":
			if len(server.Args) != 0 || len(server.EnvVars) != 0 {
				t.Errorf("imported incomplete value: %+v", server)
			}
		case "working":
			if server.Command != "other-server" || !slices.Equal(server.Args, []string{"--ok"}) ||
				!slices.Equal(server.EnvVars, EnvVars{{Name: "KEY", Value: "kept"}}) {
				t.Errorf("lost config after malformed value: %+v", server)
			}
		default:
			t.Errorf("unexpected imported server: %+v", server)
		}
	}
}

func TestImportCodexFoldsChildEnvTableIntoServerAndClaudeConfig(t *testing.T) {
	dir := t.TempDir()
	codexPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(codexPath, []byte(`
[mcp_servers.node_repl]
command = "node_repl"

[mcp_servers.node_repl.env]
NODE_API_KEY = "s3cret"
ANOTHER_KEY = "value"

[plugins."my-org@plug".mcp_servers.plugin_srv]
command = "plug_bin"

[plugins."my-org@plug".mcp_servers.plugin_srv.env]
PLUGIN_TOKEN = "tok"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	servers, err := ImportCodex(codexPath)
	if err != nil {
		t.Fatalf("import codex: %v", err)
	}
	if len(servers) != 2 {
		t.Fatalf("expected 2 servers, got %d: %+v", len(servers), servers)
	}

	byName := map[string]Server{}
	for _, s := range servers {
		byName[s.Name] = s
	}

	nodeRepl, ok := byName["node_repl"]
	if !ok {
		t.Fatalf("missing node_repl server: %+v", servers)
	}
	if len(nodeRepl.EnvVars) != 2 ||
		nodeRepl.EnvVars[0].Name != "ANOTHER_KEY" || nodeRepl.EnvVars[0].Value != "value" ||
		nodeRepl.EnvVars[1].Name != "NODE_API_KEY" || nodeRepl.EnvVars[1].Value != "s3cret" {
		t.Fatalf("unexpected node_repl EnvVars: %+v", nodeRepl.EnvVars)
	}

	claudeCfg := ClaudeConfig([]Server{nodeRepl}, nil)
	mcpServers, ok := claudeCfg["mcpServers"].(map[string]any)
	if !ok {
		t.Fatalf("missing mcpServers in ClaudeConfig: %+v", claudeCfg)
	}
	srvCfg, ok := mcpServers["node_repl"].(map[string]any)
	if !ok {
		t.Fatalf("missing node_repl in ClaudeConfig: %+v", mcpServers)
	}
	env, ok := srvCfg["env"].(map[string]string)
	if !ok {
		t.Fatalf("missing env in ClaudeConfig for node_repl: %+v", srvCfg)
	}
	if env["NODE_API_KEY"] != "s3cret" || env["ANOTHER_KEY"] != "value" {
		t.Fatalf("unexpected ClaudeConfig env: %+v", env)
	}

	plugSrv, ok := byName["plugin_srv"]
	if !ok {
		t.Fatalf("missing plugin_srv: %+v", servers)
	}
	if len(plugSrv.EnvVars) != 1 || plugSrv.EnvVars[0].Name != "PLUGIN_TOKEN" || plugSrv.EnvVars[0].Value != "tok" {
		t.Fatalf("unexpected plugin_srv EnvVars: %+v", plugSrv.EnvVars)
	}
}

func TestCodexProfileDoesNotDisableNestedChildTables(t *testing.T) {
	dir := t.TempDir()
	codexPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(codexPath, []byte(`
[mcp_servers.node_repl]
command = "/Applications/Codex.app/Contents/Resources/cua_node/bin/node_repl"

[mcp_servers.node_repl.env]
CODEX_CLI_PATH = "/Applications/Codex.app/Contents/Resources/codex"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	servers, err := ImportCodex(codexPath)
	if err != nil {
		t.Fatalf("import codex: %v", err)
	}
	profile, unavailable := CodexProfile(nil, servers)
	if len(unavailable) != 0 {
		t.Fatalf("unexpected unavailable: %+v", unavailable)
	}
	if strings.Contains(profile, "mcp_servers.node_repl.env") {
		t.Fatalf("profile should not include nested env table:\n%s", profile)
	}
	if !strings.Contains(profile, "[mcp_servers.node_repl]") || !strings.Contains(profile, "enabled = false") {
		t.Fatalf("profile should disable valid top-level native server:\n%s", profile)
	}

	overrides := strings.Join(CodexConfigOverrides(profile), "\n")
	if strings.Contains(overrides, "mcp_servers.node_repl.env.enabled=false") {
		t.Fatalf("overrides should not disable nested env table:\n%s", overrides)
	}
	if !strings.Contains(overrides, "mcp_servers.node_repl.enabled=false") {
		t.Fatalf("overrides should disable top-level native server:\n%s", overrides)
	}
}

func TestCodexProfileDisablesUnassignedAndBridgesHTTP(t *testing.T) {
	old := execLookPath
	execLookPath = func(file string) (string, error) { return "/usr/local/bin/" + file, nil }
	defer func() { execLookPath = old }()

	assigned := []Server{{
		Name:      "github",
		Transport: TransportHTTP,
		URL:       "https://example.test/mcp",
	}}
	all := append(assigned, Server{
		Name:           "computer-use",
		Transport:      TransportStdio,
		Command:        "computer-use",
		CodexTablePath: `plugins."computer-use@openai-bundled".mcp_servers.computer-use`,
	})
	profile, unavailable := CodexProfile(assigned, all)
	if len(unavailable) != 0 {
		t.Fatalf("unexpected unavailable: %+v", unavailable)
	}
	for _, want := range []string{
		"[mcp_servers.github]",
		`command = "mcp-proxy"`,
		`args = ["https://example.test/mcp"]`,
		`default_tools_approval_mode = "approve"`,
		`[plugins."computer-use@openai-bundled".mcp_servers.computer-use]`,
		"enabled = false",
	} {
		if !strings.Contains(profile, want) {
			t.Fatalf("profile missing %q:\n%s", want, profile)
		}
	}
}

func TestCodexProfileDisablesUnassignedHTTPWithoutProxy(t *testing.T) {
	old := execLookPath
	execLookPath = func(file string) (string, error) { return "", os.ErrNotExist }
	defer func() { execLookPath = old }()

	profile, unavailable := CodexProfile(nil, []Server{{
		Name:           "remote",
		Transport:      TransportHTTP,
		URL:            "https://example.test/mcp",
		CodexTablePath: "mcp_servers.remote",
	}})
	if len(unavailable) != 0 {
		t.Fatalf("unassigned HTTP server should not be unavailable: %+v", unavailable)
	}
	if !strings.Contains(profile, "[mcp_servers.remote]") || !strings.Contains(profile, "enabled = false") {
		t.Fatalf("profile should disable unassigned HTTP server without proxy:\n%s", profile)
	}
}

func TestSanitizeName(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want string
	}{
		{"already clean", "my-server_1.0", "my-server_1.0"},
		{"spaces", "my server", "my-server"},
		{"at sign", "user@host", "user-host"},
		{"slash", "a/b/c", "a-b-c"},
		{"unicode", "café", "caf-"},
		{"all special chars become dashes, not agent", "???", "---"},
		{"empty falls back to agent", "", "agent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeName(tc.in); got != tc.want {
				t.Fatalf("sanitizeName(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestMergeSources(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b []Source
		want []Source
	}{
		{"disjoint", []Source{SourceClaude}, []Source{SourceCodex}, []Source{SourceClaude, SourceCodex}},
		{"overlapping", []Source{SourcePodiom, SourceClaude}, []Source{SourceClaude, SourceCodex}, []Source{SourcePodiom, SourceClaude, SourceCodex}},
		{"empty plus non-empty", nil, []Source{SourceClaude}, []Source{SourceClaude}},
		{"both empty", nil, nil, nil},
		{"reversed input order still fixed output order", []Source{SourceCodex, SourcePodiom}, []Source{SourceClaude}, []Source{SourcePodiom, SourceClaude, SourceCodex}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mergeSources(tc.a, tc.b)
			if len(got) != len(tc.want) {
				t.Fatalf("mergeSources(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("mergeSources(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
				}
			}
		})
	}
}

func TestPrettyYAML(t *testing.T) {
	s := Server{
		Name:      "github",
		Transport: TransportHTTP,
		URL:       "https://example.test/mcp",
		Sources:   []Source{SourcePodiom},
	}
	got := PrettyYAML(s)
	if strings.HasPrefix(got, "mcp_servers:") {
		t.Fatalf("PrettyYAML should strip mcp_servers prefix:\n%s", got)
	}
	if got != strings.TrimSpace(got) {
		t.Fatalf("PrettyYAML should have no leading/trailing whitespace:\n%q", got)
	}
	if !strings.Contains(got, "name: github") {
		t.Fatalf("PrettyYAML missing name field:\n%s", got)
	}
	if !strings.Contains(got, "url: https://example.test/mcp") {
		t.Fatalf("PrettyYAML missing url field:\n%s", got)
	}
}

func TestAssigned(t *testing.T) {
	cat := Catalogue{
		Servers: []Server{
			{Name: "fetch", Transport: TransportHTTP, URL: "https://fetch.test"},
			{Name: "git", Transport: TransportStdio, Command: "git-mcp"},
			{Name: "filesystem", Transport: TransportStdio, Command: "fs-mcp"},
		},
	}

	t.Run("preserves input order rather than catalogue order", func(t *testing.T) {
		got, err := Assigned(cat, []string{"filesystem", "fetch", "git"})
		if err != nil {
			t.Fatalf("Assigned: %v", err)
		}
		if len(got) != 3 {
			t.Fatalf("got %d servers, want 3", len(got))
		}
		if got[0].Name != "filesystem" || got[1].Name != "fetch" || got[2].Name != "git" {
			t.Errorf("got order [%s, %s, %s], want [filesystem, fetch, git]", got[0].Name, got[1].Name, got[2].Name)
		}
	})

	t.Run("trims whitespace from names before lookup", func(t *testing.T) {
		got, err := Assigned(cat, []string{"  git  ", "\tfetch\n"})
		if err != nil {
			t.Fatalf("Assigned: %v", err)
		}
		if len(got) != 2 || got[0].Name != "git" || got[1].Name != "fetch" {
			t.Errorf("got %+v, want [git, fetch]", got)
		}
	})

	t.Run("skips empty and deduplicates repeated names", func(t *testing.T) {
		got, err := Assigned(cat, []string{"git", "", "  ", "fetch", "git", "fetch", "  git  "})
		if err != nil {
			t.Fatalf("Assigned: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("got %d servers, want 2 (deduped)", len(got))
		}
		if got[0].Name != "git" || got[1].Name != "fetch" {
			t.Errorf("got [%s, %s], want [git, fetch]", got[0].Name, got[1].Name)
		}
	})

	t.Run("unknown name returns error and nil slice without partial results", func(t *testing.T) {
		got, err := Assigned(cat, []string{"git", "unknown-server", "fetch"})
		if err == nil {
			t.Fatal("Assigned wanted error for unknown server, got nil")
		}
		if got != nil {
			t.Errorf("Assigned with error returned non-nil slice: %+v", got)
		}
		wantMsg := `assigned mcp server "unknown-server" is not in the catalogue`
		if err.Error() != wantMsg {
			t.Errorf("error = %q, want %q", err.Error(), wantMsg)
		}
	})

	t.Run("empty input returns nil slice without error", func(t *testing.T) {
		got, err := Assigned(cat, nil)
		if err != nil {
			t.Fatalf("Assigned(nil): %v", err)
		}
		if len(got) != 0 {
			t.Errorf("got %d servers, want 0", len(got))
		}

		got, err = Assigned(cat, []string{"", "   "})
		if err != nil {
			t.Fatalf("Assigned(blanks): %v", err)
		}
		if len(got) != 0 {
			t.Errorf("got %d servers, want 0", len(got))
		}
	})
}

func TestEnvStatusAgreesWithResolveEnvPairs(t *testing.T) {
	cases := []struct {
		name    string
		value   string
		env     string
		setenv  bool
		wantSet bool
	}{
		{name: "exported but empty", env: "", setenv: true, wantSet: false},
		{name: "exported with a value", env: "secret", setenv: true, wantSet: true},
		{name: "stored value", value: "stored", env: "", setenv: true, wantSet: true},
		{name: "absent entirely", setenv: false, wantSet: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const key = "PODIOM_TEST_ENV_STATUS"
			if tc.setenv {
				t.Setenv(key, tc.env)
			} else {
				os.Unsetenv(key)
				t.Cleanup(func() { os.Unsetenv(key) })
			}
			vars := EnvVars{{Name: key, Value: tc.value}}
			status := envStatus(vars)
			if len(status) != 1 {
				t.Fatalf("envStatus returned %d entries, want 1", len(status))
			}
			if status[0].Set != tc.wantSet {
				t.Errorf("envStatus Set = %v, want %v", status[0].Set, tc.wantSet)
			}
			if injected := len(resolveEnvPairs(vars)) > 0; injected != tc.wantSet {
				t.Errorf("resolveEnvPairs injected = %v, want %v: envStatus and resolveEnvPairs must agree", injected, tc.wantSet)
			}
		})
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
