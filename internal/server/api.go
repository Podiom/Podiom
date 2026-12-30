package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Podiom/Podiom/internal/adapter"
	"github.com/Podiom/Podiom/internal/config"
	"github.com/Podiom/Podiom/internal/core"
	podiomlog "github.com/Podiom/Podiom/internal/logging"
	"github.com/Podiom/Podiom/internal/notify"
	"github.com/Podiom/Podiom/internal/store"
	"github.com/Podiom/Podiom/internal/tokenmeter"
	"github.com/google/uuid"
)

const defaultHTTPPermissionTimeout = 3 * time.Minute

type agentCreateRequest struct {
	Name           string                `json:"name"`
	Provider       config.Provider       `json:"provider,omitempty"`
	Profile        string                `json:"profile,omitempty"`
	Model          string                `json:"model,omitempty"`
	Effort         string                `json:"effort,omitempty"`
	PermissionMode config.PermissionMode `json:"permission_mode,omitempty"`
	Fallback       []string              `json:"fallback,omitempty"`
	MCPServers     []string              `json:"mcp_servers,omitempty"`
}

type sessionCreateRequest struct {
	AgentName                      string                `json:"agent_name"`
	Origin                         store.SessionOrigin   `json:"origin"`
	Provider                       config.Provider       `json:"provider,omitempty"`
	Profile                        string                `json:"profile,omitempty"`
	Model                          string                `json:"model,omitempty"`
	Effort                         string                `json:"effort,omitempty"`
	PermissionMode                 config.PermissionMode `json:"permission_mode,omitempty"`
	ProjectID                      string                `json:"project_id,omitempty"`
	CreatePlanBeforeImplementation bool                  `json:"create_plan_before_implementation,omitempty"`
}

type chatRequest struct {
	SessionID                      string                `json:"session_id,omitempty"`
	AgentName                      string                `json:"agent_name,omitempty"`
	Message                        string                `json:"message"`
	AttachmentIDs                  []string              `json:"attachment_ids,omitempty"`
	Provider                       config.Provider       `json:"provider,omitempty"`
	Profile                        string                `json:"profile,omitempty"`
	Model                          string                `json:"model,omitempty"`
	Effort                         string                `json:"effort,omitempty"`
	PermissionMode                 config.PermissionMode `json:"permission_mode,omitempty"`
	ProjectID                      string                `json:"project_id,omitempty"`
	CreatePlanBeforeImplementation bool                  `json:"create_plan_before_implementation,omitempty"`
}

type streamEvent struct {
	Type        string                       `json:"type"`
	Session     *store.Session               `json:"session,omitempty"`
	Message     *store.Message               `json:"message,omitempty"`
	Delta       string                       `json:"delta,omitempty"`
	Notice      string                       `json:"notice,omitempty"`
	Request     *adapter.PermissionRequest   `json:"request,omitempty"`
	Input       *adapter.UserInputRequest    `json:"input,omitempty"`
	NativeAgent *adapter.NativeAgentActivity `json:"native_agent,omitempty"`
	Error       string                       `json:"error,omitempty"`
	AutoDenied  bool                         `json:"auto_denied,omitempty"`
}

func (s *Server) handleAgents(w http.ResponseWriter, r *http.Request) {
	if s.core == nil {
		http.Error(w, "core unavailable", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		agents, err := s.core.ListAgents(r.Context())
		writeJSON(w, agents, err)
	case http.MethodPost:
		if err := s.refreshProfilesFromConfig(); err != nil {
			writeJSON(w, nil, err)
			return
		}
		var req agentCreateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		agent, err := s.core.CreateAgent(r.Context(), core.CreateAgentRequest{
			Name:           req.Name,
			Provider:       req.Provider,
			Profile:        req.Profile,
			Model:          req.Model,
			Effort:         req.Effort,
			PermissionMode: req.PermissionMode,
			Fallback:       req.Fallback,
			MCPServers:     req.MCPServers,
		})
		writeJSON(w, agent, err)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

type profileRequest struct {
	Name      string          `json:"name,omitempty"`
	Provider  config.Provider `json:"provider,omitempty"`
	ConfigDir string          `json:"config_dir,omitempty"`
	HomeDir   string          `json:"home_dir,omitempty"`
}

// handleProfiles serves configured auth profiles and creates new ones.
//
//	GET  /api/profiles -> profiles from config.yaml
//	POST /api/profiles -> create/update a profile in config.yaml
func (s *Server) handleProfiles(w http.ResponseWriter, r *http.Request) {
	if s.core == nil {
		http.Error(w, "core unavailable", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		if err := s.refreshProfilesFromConfig(); err != nil {
			writeJSON(w, nil, err)
			return
		}
		writeJSON(w, s.core.ListProfileDetails(), nil)
	case http.MethodPost:
		s.saveProfile(w, r, "")
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleProfile serves update/delete for one configured auth profile.
//
//	PUT/PATCH /api/profiles/<name> -> update provider/path
//	DELETE    /api/profiles/<name> -> remove when not referenced
func (s *Server) handleProfile(w http.ResponseWriter, r *http.Request) {
	if s.core == nil {
		http.Error(w, "core unavailable", http.StatusServiceUnavailable)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/api/profiles/")
	if unescaped, err := url.PathUnescape(name); err == nil {
		name = unescaped
	}
	if name == "" {
		http.Error(w, "profile name is required", http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		s.saveProfile(w, r, name)
	case http.MethodDelete:
		s.deleteProfile(w, r, name)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) saveProfile(w http.ResponseWriter, r *http.Request, currentName string) {
	var req profileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if currentName != "" {
		req.Name = currentName
		old, ok := s.profileByName(currentName)
		if !ok {
			http.Error(w, "profile not found", http.StatusNotFound)
			return
		}
		if req.Provider == "" {
			req.Provider = old.Provider
		}
		if req.ConfigDir == "" {
			req.ConfigDir = old.ConfigDir
		}
		if req.HomeDir == "" {
			req.HomeDir = old.HomeDir
		}
	}
	beforeProfile := config.Profile{}
	if currentName != "" {
		beforeProfile, _ = s.profileByName(currentName)
	}
	profile, err := s.profileFromRequest(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	existing := map[string]config.Provider{}
	for _, p := range s.core.ListProfileDetails() {
		if p.Name != currentName {
			existing[p.Name] = p.Provider
		}
	}
	if err := config.ValidateProfile(profile, existing); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if currentName != "" {
		old, _ := s.profileByName(currentName)
		if old.Provider != profile.Provider {
			if err := s.ensureProfileProviderChangeSafe(currentName); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
	}

	if err := os.MkdirAll(s.profileDir(profile), 0o700); err != nil {
		writeJSON(w, nil, err)
		return
	}
	if err := config.UpsertProfile(s.paths.ConfigYAML, profile); err != nil {
		writeJSON(w, nil, err)
		return
	}
	if err := s.refreshProfilesFromConfig(); err != nil {
		writeJSON(w, nil, err)
		return
	}
	saved, ok := s.profileByName(profile.Name)
	if !ok {
		writeJSON(w, nil, errors.New("saved profile was not found after config reload"))
		return
	}
	action := "profile created"
	changed := []string{"name", "provider", "path_set"}
	if currentName != "" {
		action = "profile updated"
		changed = podiomlog.ChangedFields(profileLogFields(beforeProfile), profileLogFields(saved))
	}
	s.log.Info(action,
		"event", "config",
		"profile", saved.Name,
		"provider", string(saved.Provider),
		"path_set", s.profileDir(saved) != "",
		"changed", changed,
	)
	writeJSON(w, saved, nil)
}

func profileLogFields(p config.Profile) map[string]string {
	return map[string]string{
		"name":     p.Name,
		"provider": string(p.Provider),
		"path_set": boolLogString(p.Dir() != ""),
	}
}

func boolLogString(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func (s *Server) deleteProfile(w http.ResponseWriter, r *http.Request, name string) {
	if _, ok := s.profileByName(name); !ok {
		http.Error(w, "profile not found", http.StatusNotFound)
		return
	}
	if err := s.ensureProfileUnused(name); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := config.RemoveProfile(s.paths.ConfigYAML, name); err != nil {
		writeJSON(w, nil, err)
		return
	}
	if err := s.refreshProfilesFromConfig(); err != nil {
		writeJSON(w, nil, err)
		return
	}
	s.log.Info("profile deleted", "event", "config", "profile", name)
	writeJSON(w, s.core.ListProfileDetails(), nil)
}

func (s *Server) profileFromRequest(req profileRequest) (config.Profile, error) {
	p := config.Profile{
		Name:     strings.TrimSpace(req.Name),
		Provider: req.Provider,
	}
	if p.Provider == "" {
		p.Provider = config.Providers()[0].ID
	}
	info, ok := config.ProviderInfoFor(p.Provider)
	if !ok {
		// Let config.ValidateProfile produce the canonical provider error.
		p.ConfigDir = strings.TrimSpace(req.ConfigDir)
		p.HomeDir = strings.TrimSpace(req.HomeDir)
		return p, nil
	}
	dir := strings.TrimSpace(req.ConfigDir)
	if info.ProfileDirKey == "home_dir" {
		dir = strings.TrimSpace(req.HomeDir)
	}
	if dir == "" && p.Name != "" {
		dir = filepath.Join(s.paths.Home, "profiles", string(p.Provider)+"-"+p.Name)
	}
	p.SetDir(dir)
	return p, nil
}

func (s *Server) profileDir(p config.Profile) string {
	return p.Dir()
}

func (s *Server) profileByName(name string) (config.Profile, bool) {
	if err := s.refreshProfilesFromConfig(); err != nil {
		return config.Profile{}, false
	}
	for _, p := range s.core.ListProfileDetails() {
		if p.Name == name {
			return p, true
		}
	}
	return config.Profile{}, false
}

func (s *Server) refreshProfilesFromConfig() error {
	cfg, err := config.Load(s.paths.ConfigYAML)
	if err != nil {
		return err
	}
	s.core.SetProfiles(cfg.Profiles)
	return nil
}

func (s *Server) ensureProfileProviderChangeSafe(name string) error {
	return s.ensureProfileUnused(name)
}

func (s *Server) ensureProfileUnused(name string) error {
	cfg, err := config.Load(s.paths.ConfigYAML)
	if err != nil {
		return err
	}
	if cfg.Global.Profile == name {
		return errors.New("profile is the global default profile")
	}
	for _, entry := range cfg.Global.Fallback {
		if entry == name {
			return errors.New("profile is used in the global fallback chain")
		}
	}
	for _, agent := range cfg.Agents {
		if agent.Profile == name {
			return &profileInUseError{message: "profile is used by configured agent " + agent.Name}
		}
		for _, entry := range agent.Fallback {
			if entry == name {
				return &profileInUseError{message: "profile is used in fallback for configured agent " + agent.Name}
			}
		}
	}
	agents, err := s.core.ListAgents(context.Background())
	if err != nil {
		return err
	}
	for _, agent := range agents {
		if agent.Profile == name {
			return &profileInUseError{message: "profile is used by agent " + agent.Name}
		}
		for _, entry := range agent.Fallback {
			if entry == name {
				return &profileInUseError{message: "profile is used in fallback for agent " + agent.Name}
			}
		}
	}
	return nil
}

type profileInUseError struct {
	message string
}

func (e *profileInUseError) Error() string { return e.message }

// agentDetail bundles an agent's durable defaults with its editable SOUL.md
// body so the web edit modal can load and save them together. MCPConfig stays
// redacted via the store.Agent json:"-" tag.
type agentDetail struct {
	store.Agent
	MCPServers []string `json:"MCPServers"`
	Soul       string   `json:"Soul"`
}

// agentUpdateRequest is the PUT body for editing an agent. Nil/empty engine
// fields fall back to the agent's current values; Soul, when non-nil, replaces
// the agent's SOUL.md.
type agentUpdateRequest struct {
	Provider       config.Provider       `json:"provider,omitempty"`
	Profile        *string               `json:"profile,omitempty"`
	Model          *string               `json:"model,omitempty"`
	Effort         *string               `json:"effort,omitempty"`
	PermissionMode config.PermissionMode `json:"permission_mode,omitempty"`
	Fallback       *[]string             `json:"fallback,omitempty"`
	MCPServers     *[]string             `json:"mcp_servers,omitempty"`
	Soul           *string               `json:"soul,omitempty"`
}

type agentDeleteRequest struct {
	Confirmation string `json:"confirmation"`
}

type agentGenerateRequest struct {
	Notes         string `json:"notes,omitempty"`
	Save          bool   `json:"save,omitempty"`
	Role          string `json:"role,omitempty"`
	Temperament   string `json:"temperament,omitempty"`
	Collaboration string `json:"collaboration,omitempty"`
	Autonomy      string `json:"autonomy,omitempty"`
	Strengths     string `json:"strengths,omitempty"`
	Boundaries    string `json:"boundaries,omitempty"`
	Playfulness   string `json:"playfulness,omitempty"`
	CaresAbout    string `json:"cares_about,omitempty"`
	Extra         string `json:"extra,omitempty"`
}

func (s *Server) handleAgent(w http.ResponseWriter, r *http.Request) {
	if s.core == nil {
		http.Error(w, "core unavailable", http.StatusServiceUnavailable)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/agents/")
	if rest == "" {
		http.Error(w, "agent name is required", http.StatusBadRequest)
		return
	}
	// Sub-resources: /api/agents/{name}/memory, /{name}/dreams, /{name}/dream,
	// /{name}/generate.
	// Dispatch on the segment after the name — unambiguous even for an agent
	// literally named "memory", since that only ever appears as the first segment.
	if name, sub, ok := strings.Cut(rest, "/"); ok {
		if sub == "generate" {
			s.handleAgentGenerate(w, r, name)
			return
		}
		s.handleAgentSubresource(w, r, name, sub)
		return
	}
	name := rest

	switch r.Method {
	case http.MethodGet:
		agent, err := s.core.GetAgent(r.Context(), name)
		if err != nil {
			writeJSON(w, nil, err)
			return
		}
		soul, err := s.core.ReadAgentSoul(name)
		if err != nil {
			writeJSON(w, nil, err)
			return
		}
		writeJSON(w, agentDetail{Agent: agent, MCPServers: agent.MCPServers, Soul: soul}, nil)
	case http.MethodPut, http.MethodPatch:
		if err := s.refreshProfilesFromConfig(); err != nil {
			writeJSON(w, nil, err)
			return
		}
		agent, err := s.core.GetAgent(r.Context(), name)
		if err != nil {
			writeJSON(w, nil, err)
			return
		}
		var req agentUpdateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Provider != "" {
			agent.Provider = req.Provider
		}
		if req.Profile != nil {
			agent.Profile = *req.Profile
		}
		if req.Model != nil {
			agent.Model = *req.Model
		}
		if req.Effort != nil {
			agent.Effort = *req.Effort
		}
		if req.PermissionMode != "" {
			agent.PermissionMode = req.PermissionMode
		}
		if req.Fallback != nil {
			agent.Fallback = *req.Fallback
		}
		if req.MCPServers != nil {
			agent.MCPServers = *req.MCPServers
		}
		updated, err := s.core.UpdateAgent(r.Context(), agent)
		if err != nil {
			writeJSON(w, nil, err)
			return
		}
		if req.Soul != nil {
			if err := s.core.WriteAgentSoul(name, *req.Soul); err != nil {
				writeJSON(w, nil, err)
				return
			}
		}
		soul, err := s.core.ReadAgentSoul(name)
		if err != nil {
			writeJSON(w, nil, err)
			return
		}
		writeJSON(w, agentDetail{Agent: updated, MCPServers: updated.MCPServers, Soul: soul}, nil)
	case http.MethodDelete:
		var req agentDeleteRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(req.Confirmation) != name {
			http.Error(w, "confirmation must match agent name", http.StatusBadRequest)
			return
		}
		result, err := s.core.DeleteAgent(r.Context(), name)
		if err != nil {
			writeJSON(w, nil, err)
			return
		}
		writeJSON(w, result, nil)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAgentGenerate(w http.ResponseWriter, r *http.Request, name string) {
	if s.core == nil {
		http.Error(w, "core unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := s.refreshProfilesFromConfig(); err != nil {
		writeJSON(w, nil, err)
		return
	}
	var req agentGenerateRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			if !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
	}
	result, err := s.core.GenerateAgentSoul(r.Context(), name, core.SoulGenerateRequest{
		Notes:         req.Notes,
		Save:          req.Save,
		Role:          req.Role,
		Temperament:   req.Temperament,
		Collaboration: req.Collaboration,
		Autonomy:      req.Autonomy,
		Strengths:     req.Strengths,
		Boundaries:    req.Boundaries,
		Playfulness:   req.Playfulness,
		CaresAbout:    req.CaresAbout,
		Extra:         req.Extra,
	})
	writeJSON(w, result, err)
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	if s.core == nil {
		http.Error(w, "core unavailable", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		sessions, err := s.core.ListSessions(r.Context())
		writeJSON(w, sessions, err)
	case http.MethodPost:
		var req sessionCreateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Origin == "" {
			req.Origin = store.OriginCLI
		}
		session, err := s.core.CreateSession(r.Context(), core.CreateSessionRequest{
			AgentName:                      req.AgentName,
			Origin:                         req.Origin,
			Provider:                       req.Provider,
			Profile:                        req.Profile,
			Model:                          req.Model,
			Effort:                         req.Effort,
			PermissionMode:                 req.PermissionMode,
			ProjectID:                      req.ProjectID,
			CreatePlanBeforeImplementation: req.CreatePlanBeforeImplementation,
		})
		if err == nil {
			s.log.Info("session create requested", "event", "run", "session", session.ID, "agent", session.AgentName, "provider", string(session.Provider), "origin", string(session.Origin), "project", session.ProjectID)
		}
		writeJSON(w, session, err)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

type sessionDetail struct {
	Session     store.Session        `json:"session"`
	History     []store.Message      `json:"history"`
	Task        *store.Task          `json:"task,omitempty"`
	ProjectID   string               `json:"project_id,omitempty"`
	ProjectName string               `json:"project_name,omitempty"`
	Usage       *tokenmeter.Estimate `json:"usage,omitempty"`
	// CreatedTasks/CreatedSchedules are the upward half of provenance: what this
	// session made, as opposed to Task above, which is what made this session.
	// Both are derived from the artifacts themselves, so a deleted task or
	// schedule simply stops being listed instead of the record advertising
	// something that no longer exists.
	CreatedTasks     []store.Task `json:"created_tasks,omitempty"`
	CreatedSchedules []string     `json:"created_schedules,omitempty"`
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	if s.core == nil {
		http.Error(w, "core unavailable", http.StatusServiceUnavailable)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/sessions/")
	if id, sub, ok := strings.Cut(rest, "/"); ok {
		switch sub {
		case "attachments":
			s.handleSessionAttachments(w, r, id)
		case "archive":
			s.handleSessionArchive(w, r, id)
		default:
			http.NotFound(w, r)
		}
		return
	}
	id := rest
	if id == "" {
		http.Error(w, "session id is required", http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodGet:
		// handled below
	case http.MethodDelete:
		if err := s.core.DeleteSession(r.Context(), id); err != nil {
			writeJSON(w, nil, err)
			return
		}
		s.interviews.remove(id)
		s.log.Info("session delete requested", "event", "run", "session", id)
		writeJSON(w, map[string]string{"deleted": id}, nil)
		return
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	session, err := s.core.GetSession(r.Context(), id)
	if err != nil {
		writeJSON(w, nil, err)
		return
	}
	history, err := s.core.History(r.Context(), id)
	if err != nil {
		writeJSON(w, nil, err)
		return
	}
	detail := sessionDetail{Session: session, History: history}
	detail.Usage = s.sessionUsageEstimate(session)
	detail.ProjectID = session.ProjectID
	if detail.ProjectID != "" {
		if project, err := s.core.GetProject(r.Context(), detail.ProjectID); err == nil {
			detail.ProjectName = project.Name
		}
	}
	// Attach roadmap task provenance when this session came from a task.
	if session.TaskID != "" {
		if task, err := s.core.GetTask(r.Context(), session.TaskID); err == nil {
			detail.Task = &task
			if detail.ProjectID == "" {
				detail.ProjectID = task.ProjectID
				if task.ProjectID != "" {
					if project, err := s.core.GetProject(r.Context(), task.ProjectID); err == nil {
						detail.ProjectName = project.Name
					}
				}
			}
			if detail.ProjectName == "" && detail.ProjectID != "" {
				if project, err := s.core.GetProject(r.Context(), detail.ProjectID); err == nil {
					detail.ProjectName = project.Name
				}
			}
		}
	}
	// What this session created. Errors are swallowed like the project lookups
	// above: provenance is context, and failing to gather it must never stop a
	// conversation from loading.
	if tasks, err := s.core.ListTasksCreatedBySession(r.Context(), id); err == nil {
		detail.CreatedTasks = tasks
	}
	if s.scheduler != nil {
		if names, err := s.scheduler.CreatedBySession(id); err == nil {
			detail.CreatedSchedules = names
		}
	}
	writeJSON(w, detail, nil)
}

// sessionArchiveRequest toggles a session's archive marker. It is a pointer so a
// malformed body cannot silently read as "unarchive".
type sessionArchiveRequest struct {
	Archived *bool `json:"archived"`
}

// handleSessionArchive serves POST /api/sessions/<id>/archive: the user filing a
// conversation away by hand, or bringing one back. The daemon archives finished
// unattended runs on its own; this is the same marker, set deliberately.
func (s *Server) handleSessionArchive(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req sessionArchiveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Archived == nil {
		http.Error(w, "archived is required", http.StatusBadRequest)
		return
	}
	session, err := s.core.SetSessionArchived(r.Context(), id, *req.Archived)
	if err != nil {
		writeJSON(w, nil, err)
		return
	}
	s.log.Info("session archive requested", "event", "run", "session", id, "archived", *req.Archived)
	// Every connected client keeps its own session list, so the row has to move
	// on all of them, not just the one that pressed the button.
	s.broadcastWS(ServerMessage{Type: "session", SessionID: session.ID, Session: &session})
	writeJSON(w, session, nil)
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	if s.core == nil {
		http.Error(w, "core unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req chatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Message) == "" && len(req.AttachmentIDs) == 0 {
		http.Error(w, "message is required", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	var session store.Session
	var err error
	if req.SessionID == "" {
		if req.AgentName == "" {
			http.Error(w, "agent_name is required when session_id is omitted", http.StatusBadRequest)
			return
		}
		session, err = s.core.CreateSession(ctx, core.CreateSessionRequest{
			AgentName:                      req.AgentName,
			Origin:                         store.OriginCLI,
			Provider:                       req.Provider,
			Profile:                        req.Profile,
			Model:                          req.Model,
			Effort:                         req.Effort,
			PermissionMode:                 req.PermissionMode,
			ProjectID:                      req.ProjectID,
			CreatePlanBeforeImplementation: req.CreatePlanBeforeImplementation,
		})
	} else {
		session, err = s.core.GetSession(ctx, req.SessionID)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-cache")
	flusher, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	writeStreamEvent(enc, flusher, streamEvent{Type: "session", Session: &session})

	if len(req.AttachmentIDs) > 0 && strings.HasPrefix(strings.TrimSpace(req.Message), "/") {
		writeStreamEvent(enc, flusher, streamEvent{Type: "error", Error: "photos cannot be attached to slash commands"})
		return
	}
	slash, err := s.core.HandleSlashCommand(ctx, session.ID, req.Message)
	if err != nil {
		writeStreamEvent(enc, flusher, streamEvent{Type: "error", Error: err.Error()})
		return
	}
	if slash.Compact {
		turnID := uuid.NewString()
		compactCtx, cancel := context.WithCancel(context.Background())
		if _, startErr := s.turns.start(session.ID, turnID, "", nil, cancel); startErr != nil {
			cancel()
			writeStreamEvent(enc, flusher, streamEvent{Type: "error", Error: "a turn is already running — compact when it finishes"})
			return
		}
		defer cancel()
		writeStreamEvent(enc, flusher, streamEvent{Type: "notice", Notice: "Compacting conversation…"})
		updated, cErr := s.core.CompactSession(compactCtx, session.ID)
		if cErr != nil {
			// fail() broadcasts the error to attached web clients (no-op if the
			// turn was stopped); the CLI stream gets its own error event.
			s.turns.fail(session.ID, "Compaction failed: "+cErr.Error())
			writeStreamEvent(enc, flusher, streamEvent{Type: "error", Error: "Compaction failed: " + cErr.Error()})
			return
		}
		s.turns.recordSession(updated)
		s.turns.recordContext(session.ID, 0, updated.ContextLimit)
		s.turns.finish(session.ID)
		writeStreamEvent(enc, flusher, streamEvent{Type: "session", Session: &updated})
		writeStreamEvent(enc, flusher, streamEvent{Type: "notice", Notice: "Conversation compacted — the next turn continues from a summary plus recent messages."})
		writeStreamEvent(enc, flusher, streamEvent{Type: "done"})
		return
	}
	if slash.Handled {
		writeStreamEvent(enc, flusher, streamEvent{Type: "session", Session: &slash.Session})
		writeStreamEvent(enc, flusher, streamEvent{Type: "notice", Notice: slash.Notice})
		writeStreamEvent(enc, flusher, streamEvent{Type: "done"})
		return
	}

	turnID := uuid.NewString()
	requests, unsubscribePermissions := s.broker.subscribe(turnID)
	inputs, unsubscribeInputs := s.input.subscribe(turnID)
	s.broker.attachTurn(turnID, session.ID)
	subscribed := true
	defer func() {
		s.broker.detachTurn(turnID)
		if subscribed {
			unsubscribePermissions()
			unsubscribeInputs()
		}
	}()

	events, err := s.core.StreamTurn(ctx, session.ID, req.Message, core.TurnOptions{
		AttachmentIDs:    req.AttachmentIDs,
		PermissionTurnID: turnID,
		PermissionRelay:  s.broker,
		UserInputRelay:   s.input,
	})
	if err != nil {
		writeStreamEvent(enc, flusher, streamEvent{Type: "error", Error: err.Error()})
		return
	}

	var sawDone, sawError bool
	for events != nil || requests != nil || inputs != nil {
		select {
		case <-ctx.Done():
			return
		case request, ok := <-requests:
			if !ok {
				requests = nil
				continue
			}
			s.markRoadmapPermissionPending(ctx, session.ID, request.ID)
			writeStreamEvent(enc, flusher, streamEvent{Type: "permission_request", Request: &request})
		case input, ok := <-inputs:
			if !ok {
				inputs = nil
				continue
			}
			s.markRoadmapQuestionPending(ctx, session.ID, input.ID)
			writeStreamEvent(enc, flusher, streamEvent{Type: "user_input_request", Input: &input})
		case event, ok := <-events:
			if !ok {
				events = nil
				if subscribed {
					unsubscribePermissions()
					unsubscribeInputs()
					subscribed = false
					requests = nil
					inputs = nil
				}
				continue
			}
			switch event.Kind {
			case "message_stored":
				writeStreamEvent(enc, flusher, streamEvent{Type: "message", Message: event.Message})
			case adapter.EventReasoningDelta:
				writeStreamEvent(enc, flusher, streamEvent{Type: "reasoning_delta", Delta: event.Content})
			case adapter.EventReasoningMessage:
				writeStreamEvent(enc, flusher, streamEvent{Type: "reasoning", Delta: event.Content})
			case adapter.EventAssistantDelta:
				writeStreamEvent(enc, flusher, streamEvent{Type: "delta", Delta: event.Content})
			case adapter.EventAssistantMessage:
				writeStreamEvent(enc, flusher, streamEvent{Type: "assistant", Delta: event.Content})
			case adapter.EventPermissionRequest:
				if event.PermissionRequest != nil {
					s.markRoadmapPermissionPending(ctx, session.ID, event.PermissionRequest.ID)
				}
				writeStreamEvent(enc, flusher, streamEvent{Type: "permission_request", Request: event.PermissionRequest})
			case adapter.EventUserInputRequest:
				if event.UserInputRequest != nil {
					s.markRoadmapQuestionPending(ctx, session.ID, event.UserInputRequest.ID)
				}
				writeStreamEvent(enc, flusher, streamEvent{Type: "user_input_request", Input: event.UserInputRequest})
			case adapter.EventNativeAgentActivity:
				writeStreamEvent(enc, flusher, streamEvent{Type: "native_agent_activity", NativeAgent: event.NativeAgent})
			case adapter.EventTurnDone:
				sawDone = true
				s.markRoadmapSessionFinished(ctx, session.ID)
				writeStreamEvent(enc, flusher, streamEvent{Type: "done"})
			case "error":
				sawError = true
				writeStreamEvent(enc, flusher, streamEvent{Type: "error", Error: event.Content})
			}
		}
	}
	if !sawDone {
		if !sawError && ctx.Err() == nil {
			s.markRoadmapSessionFinished(ctx, session.ID)
		}
		writeStreamEvent(enc, flusher, streamEvent{Type: "done"})
	}
}

func (s *Server) handleUserInputDecision(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/user-input-decisions/")
	var decision adapter.UserInputDecision
	if err := json.NewDecoder(r.Body).Decode(&decision); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if decision.Answers == nil {
		http.Error(w, "answers are required", http.StatusBadRequest)
		return
	}
	decided := s.input.decide(id, decision)
	restored := s.markRoadmapQuestionResolved(r.Context(), id)
	if !decided && !restored {
		http.Error(w, "user input request not found", http.StatusNotFound)
		return
	}
	// Live session questions do not reach the goal timeline either, so the
	// notification about this one is settled here.
	s.resolveNotificationsFor(r.Context(), notify.ResourceSessionQuestion, id)
	writeJSON(w, map[string]string{"status": "ok"}, nil)
}

// handleUserInputRequest is the blocking HTTP side of the provider-neutral
// user-input relay. Internal provider helpers post a structured question here;
// the request remains open until the browser answers through the matching
// decision endpoint or the configured timeout expires.
func (s *Server) handleUserInputRequest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	turnID := strings.TrimPrefix(r.URL.Path, "/api/user-input-requests/")
	if turnID == "" {
		http.Error(w, "turn id is required", http.StatusBadRequest)
		return
	}
	var req adapter.UserInputRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	adapter.NormalizeUserInputQuestions(req.Questions)
	if len(req.Questions) == 0 {
		http.Error(w, "questions are required", http.StatusBadRequest)
		return
	}
	for _, question := range req.Questions {
		if question.Question == "" {
			http.Error(w, "question text is required", http.StatusBadRequest)
			return
		}
	}
	req.TurnID = turnID
	req.EndsTurn = false
	if req.ID == "" {
		req.ID = uuid.NewString()
	}
	// Internal helpers do not own provider identity. Resolve it from the active
	// session so the relay stays provider-neutral and registry-backed.
	if s.broker != nil && s.core != nil {
		if sessionID, ok := s.broker.sessionForTurn(turnID); ok {
			sess, err := s.core.GetSession(r.Context(), sessionID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if sess.Origin == store.OriginInterview {
				http.Error(w, "interview questions must use the profile interview relay", http.StatusForbidden)
				return
			}
			req.Provider = sess.Provider
		}
	}
	timeout := defaultHTTPPermissionTimeout
	if rawTimeout := r.URL.Query().Get("timeout"); rawTimeout != "" {
		if parsed, err := time.ParseDuration(rawTimeout); err == nil {
			timeout = parsed
		}
	}
	decision, err := s.input.RequestUserInput(r.Context(), req, timeout)
	if err != nil && err != errUserInputTimeout && err != context.Canceled {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if decision.Answers == nil {
		decision.Answers = map[string][]string{}
	}
	writeJSON(w, decision, nil)
}

func (s *Server) handlePermissionDecision(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/permission-decisions/")
	var decision adapter.PermissionDecision
	if err := json.NewDecoder(r.Body).Decode(&decision); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if decision.Behavior != "allow" && decision.Behavior != "deny" {
		http.Error(w, "behavior must be allow or deny", http.StatusBadRequest)
		return
	}
	decided := s.broker.decide(id, decision)
	restored := s.markRoadmapPermissionResolved(r.Context(), id)
	if !decided && !restored {
		http.Error(w, "permission request not found", http.StatusNotFound)
		return
	}
	// A permission request never reaches the goal timeline, so the notification
	// about it is settled here — otherwise deciding in the dashboard would leave a
	// phone still showing Allow and Deny.
	s.resolveNotificationsFor(r.Context(), notify.ResourcePermissionRequest, id)
	writeJSON(w, map[string]string{"status": "ok"}, nil)
}

func (s *Server) handlePermissionRequest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	turnID := strings.TrimPrefix(r.URL.Path, "/api/permissions/")
	var req adapter.PermissionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req.TurnID = turnID
	if req.ID == "" {
		req.ID = uuid.NewString()
	}
	timeout := defaultHTTPPermissionTimeout
	if rawTimeout := r.URL.Query().Get("timeout"); rawTimeout != "" {
		if parsed, err := time.ParseDuration(rawTimeout); err == nil {
			timeout = parsed
		}
	}
	sessionID, ok := s.broker.sessionForTurn(turnID)
	if !ok {
		sessionID, ok = s.turns.sessionForTurn(turnID)
	}
	if ok {
		sess, err := s.core.GetSession(r.Context(), sessionID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if sess.Origin == store.OriginInterview {
			decision, err := core.NewInterviewGateRelay(s.log).RequestPermission(r.Context(), req, timeout)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, decision, nil)
			return
		}
		if core.PlanGateActive(sess) {
			decision, err := core.NewPlanGateRelay(s.log).RequestPermission(r.Context(), req, timeout)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, decision, nil)
			return
		}
	}
	decision, err := s.broker.RequestPermission(r.Context(), req, timeout)
	if err != nil && err != errPermissionTimeout && err != context.Canceled {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, decision, nil)
}

func writeJSON(w http.ResponseWriter, value any, err error) {
	if err != nil {
		// Asking for a row that does not exist is not a malformed request. The
		// store wraps ErrNotFound on every miss, so this is the one place that
		// has to tell the two apart; everything else stays a 400.
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func writeStreamEvent(enc *json.Encoder, flusher http.Flusher, event streamEvent) {
	_ = enc.Encode(event)
	if flusher != nil {
		flusher.Flush()
	}
}
