// Package state owns the bounded, persisted run model: runs, agents, events,
// reported test results, and Git-verified evidence.
package state

import (
	"sort"
	"strings"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
)

// Status is a run lifecycle state.
type Status string

const (
	StatusPlanning    Status = "planning"
	StatusReady       Status = "ready"
	StatusApproved    Status = "approved"
	StatusRunning     Status = "running"
	StatusCompleted   Status = "completed"
	StatusIncomplete  Status = "incomplete"
	StatusFailed      Status = "failed"
	StatusCancelled   Status = "cancelled"
	StatusInterrupted Status = "interrupted"
)

// AgentStatus describes observed agent state.
type AgentStatus string

const (
	AgentActive   AgentStatus = "active"
	AgentWaiting  AgentStatus = "waiting"
	AgentDone     AgentStatus = "done"
	AgentFailed   AgentStatus = "failed"
	AgentInactive AgentStatus = "inactive"
)

// Agent is a parent, child, or background job observed in a run.
type Agent struct {
	ID             string      `json:"id"`
	ParentID       string      `json:"parent_id,omitempty"`
	Name           string      `json:"name"`
	Role           string      `json:"role"` // planner, executor, subagent, background
	Task           string      `json:"task,omitempty"`
	Status         AgentStatus `json:"status"`
	SessionID      string      `json:"session_id,omitempty"`
	StartedAt      time.Time   `json:"started_at,omitempty"`
	EndedAt        time.Time   `json:"ended_at,omitempty"`
	LastActivityAt time.Time   `json:"last_activity_at,omitempty"`
	Attempts       int         `json:"attempts,omitempty"`
	Retries        int         `json:"retries,omitempty"`
	ToolCalls      int         `json:"tool_calls,omitempty"`
	LastTool       string      `json:"last_tool,omitempty"`
	Error          string      `json:"error,omitempty"`
}

// TestResult is a test outcome reported by an agent tool, never presented as
// Git-verified. Verified stays false.
type TestResult struct {
	Name     string    `json:"name"`
	Status   string    `json:"status"` // reported pass / reported fail / reported
	Detail   string    `json:"detail,omitempty"`
	AgentID  string    `json:"agent_id,omitempty"`
	Time     time.Time `json:"time"`
	Reported bool      `json:"reported"`
}

// Commit is a Git-verified commit observed in the target repository.
type Commit struct {
	Hash    string    `json:"hash"`
	Subject string    `json:"subject"`
	Time    time.Time `json:"time,omitempty"`
	Source  string    `json:"source"` // git
}

// FileChange is a Git-verified working tree path status observed for the run.
type FileChange struct {
	Path        string `json:"path"`
	Status      string `json:"status"`
	Verified    bool   `json:"verified"`
	Preexisting bool   `json:"preexisting,omitempty"`
}

// Run is the complete persisted state of one execution run.
type Run struct {
	ID               string              `json:"id"`
	CreatedAt        time.Time           `json:"created_at"`
	UpdatedAt        time.Time           `json:"updated_at"`
	StartedAt        time.Time           `json:"started_at,omitempty"`
	EndedAt          time.Time           `json:"ended_at,omitempty"`
	Status           Status              `json:"status"`
	Workspace        string              `json:"workspace"`
	Branch           string              `json:"branch,omitempty"`
	BaseHead         string              `json:"base_head,omitempty"`
	Preexisting      []string            `json:"preexisting,omitempty"`
	Planner          string              `json:"planner,omitempty"`
	PlannerModel     string              `json:"planner_model,omitempty"`
	ExecutorModel    string              `json:"executor_model,omitempty"`
	Provider         string              `json:"provider,omitempty"`
	AgentName        string              `json:"agent_name,omitempty"`
	Permissions      string              `json:"permissions,omitempty"`
	Concurrency      int                 `json:"concurrency,omitempty"`
	AutoCommit       bool                `json:"auto_commit,omitempty"`
	AutoCommitted    bool                `json:"auto_committed,omitempty"`
	Demo             bool                `json:"demo,omitempty"`
	Task             string              `json:"task,omitempty"`
	Brief            *brief.Brief        `json:"brief,omitempty"`
	Prompt           string              `json:"prompt,omitempty"`
	PromptHash       string              `json:"prompt_hash,omitempty"`
	ApprovedAt       time.Time           `json:"approved_at,omitempty"`
	SessionID        string              `json:"session_id,omitempty"`
	ProcessPID       int                 `json:"process_pid,omitempty"`
	ProcessPGID      int                 `json:"process_pgid,omitempty"`
	StderrTail       string              `json:"stderr_tail,omitempty"`
	Error            string              `json:"error,omitempty"`
	ResumeOf         string              `json:"resume_of,omitempty"`
	ResumedSession   bool                `json:"resumed_session,omitempty"`
	Events           []event.Event       `json:"events"`
	EventsTotal      int                 `json:"events_total"`
	EventsDropped    int                 `json:"events_dropped,omitempty"`
	LastSeq          int                 `json:"last_seq,omitempty"`
	Agents           map[string]*Agent   `json:"agents,omitempty"`
	RootAgentID      string              `json:"root_agent_id,omitempty"`
	Usage            event.Usage         `json:"usage,omitempty"`
	Tests            []TestResult        `json:"tests,omitempty"`
	Commits          []Commit            `json:"commits,omitempty"`
	ChangedFiles     []FileChange        `json:"changed_files,omitempty"`
	PermissionDenied bool                `json:"permission_denied,omitempty"`
	Incomplete       bool                `json:"incomplete,omitempty"`
	Seen             map[string]struct{} `json:"-"`
}

// NewRun creates an empty run with initialized collections.
func NewRun(id string, now time.Time) *Run {
	return &Run{
		ID:        id,
		CreatedAt: now,
		UpdatedAt: now,
		Status:    StatusPlanning,
		Events:    []event.Event{},
		Agents:    map[string]*Agent{},
		Seen:      map[string]struct{}{},
	}
}

// PrepareLoaded rebuilds transient indexes after unmarshalling a run.
func (r *Run) PrepareLoaded() {
	if r.Agents == nil {
		r.Agents = map[string]*Agent{}
	}
	r.Seen = make(map[string]struct{}, len(r.Events))
	for _, e := range r.Events {
		r.Seen[e.DedupKey()] = struct{}{}
		if e.Seq > r.LastSeq {
			r.LastSeq = e.Seq
		}
	}
	if r.EventsTotal == 0 {
		r.EventsTotal = len(r.Events)
	}
}

// EnsureAgent creates an agent if it does not exist yet.
func (r *Run) EnsureAgent(a Agent, now time.Time) *Agent {
	if r.Agents == nil {
		r.Agents = map[string]*Agent{}
	}
	if a.ID == "" {
		return nil
	}
	if existing, ok := r.Agents[a.ID]; ok {
		if a.ParentID != "" {
			existing.ParentID = a.ParentID
		}
		if a.Name != "" {
			existing.Name = a.Name
		}
		if a.Role != "" {
			existing.Role = a.Role
		}
		if a.Task != "" {
			existing.Task = a.Task
		}
		if a.SessionID != "" {
			existing.SessionID = a.SessionID
		}
		if existing.StartedAt.IsZero() && !a.StartedAt.IsZero() {
			existing.StartedAt = a.StartedAt
		}
		return existing
	}
	if a.StartedAt.IsZero() {
		a.StartedAt = now
	}
	if a.LastActivityAt.IsZero() {
		a.LastActivityAt = now
	}
	if a.Status == "" {
		a.Status = AgentActive
	}
	if a.Name == "" {
		a.Name = a.ID
	}
	cp := a
	r.Agents[a.ID] = &cp
	return &cp
}

// Append adds an event to the bounded history, drops duplicates, applies
// agent/test/usage side effects, and returns false when the event was a
// duplicate.
func (r *Run) Append(e event.Event, maxEvents int) bool {
	if r.Seen == nil {
		r.Seen = map[string]struct{}{}
	}
	key := e.DedupKey()
	if _, dup := r.Seen[key]; dup {
		return false
	}
	r.Seen[key] = struct{}{}
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	}
	if e.RunID == "" {
		e.RunID = r.ID
	}
	if e.Seq == 0 {
		r.LastSeq++
		e.Seq = r.LastSeq
	} else if e.Seq > r.LastSeq {
		r.LastSeq = e.Seq
	}
	r.Events = append(r.Events, e)
	r.EventsTotal++
	if maxEvents > 0 && len(r.Events) > maxEvents {
		drop := len(r.Events) - maxEvents
		r.Events = append([]event.Event(nil), r.Events[drop:]...)
		r.EventsDropped += drop
	}
	if r.UpdatedAt.Before(e.Time) || r.UpdatedAt.IsZero() {
		r.UpdatedAt = e.Time
	}
	r.applySideEffects(e)
	return true
}

func (r *Run) applySideEffects(e event.Event) {
	role := ""
	if e.Data != nil {
		if s, ok := e.Data["role"].(string); ok {
			role = s
		}
	}
	if e.AgentID != "" {
		agent := r.EnsureAgent(Agent{
			ID:        e.AgentID,
			ParentID:  e.ParentID,
			Role:      role,
			StartedAt: e.Time,
		}, e.Time)
		if agent != nil {
			if agent.Role == "" && role != "" {
				agent.Role = role
			}
			if !e.Time.IsZero() {
				agent.LastActivityAt = e.Time
			}
			if e.Type == event.StepCompleted && e.Usage != nil {
				// Usage belongs to the run, not the agent; nothing else here.
			}
		}
	}
	switch e.Type {
	case event.SessionStarted:
		if id, ok := dataString(e.Data, "session_id"); ok && id != "" {
			r.SessionID = id
		}
	case event.AgentStarted:
		id := e.AgentID
		if id == "" {
			id, _ = dataString(e.Data, "agent_id")
		}
		if id != "" {
			a := r.EnsureAgent(Agent{
				ID:        id,
				ParentID:  e.ParentID,
				Name:      e.Name,
				Role:      role,
				Task:      e.Text,
				Status:    AgentActive,
				SessionID: stringData(e.Data, "session_id"),
				StartedAt: e.Time,
			}, e.Time)
			if a != nil {
				if e.Name != "" {
					a.Name = e.Name
				}
				if e.Text != "" && a.Task == "" {
					a.Task = e.Text
				}
				a.Status = AgentActive
				if a.Role == "background" || e.Status == "waiting" {
					a.Status = AgentWaiting
				}
				if a.StartedAt.IsZero() {
					a.StartedAt = e.Time
				}
				if a.Role == "" {
					a.Role = "agent"
				}
				a.LastActivityAt = e.Time
			}
		}
	case event.AgentCompleted, event.RunCompleted, event.RunFailed, event.RunCancelled:
		id := e.AgentID
		if e.Type != event.AgentCompleted && id == "" {
			id = r.RootAgentID
		}
		if id != "" {
			if a, ok := r.Agents[id]; ok {
				status := AgentDone
				switch {
				case e.Type == event.RunCancelled || e.Status == "cancelled":
					status = AgentInactive
				case e.Type == event.RunFailed || e.Status == "failed" || e.Status == "error":
					status = AgentFailed
				case e.Type == event.AgentCompleted && e.Status == "inactive":
					status = AgentInactive
				case e.Type == event.AgentCompleted && e.Status == "background":
					status = AgentInactive
				}
				a.Status = status
				a.EndedAt = e.Time
				a.LastActivityAt = e.Time
				if msg := stringData(e.Data, "error"); msg != "" {
					a.Error = msg
				}
				if e.Type == event.AgentCompleted && e.Status == "failed" && e.Text != "" {
					a.Error = e.Text
				}
			}
		}
		if e.Type != event.AgentCompleted {
			for _, a := range r.Agents {
				if a.Role == "background" && a.Status == AgentWaiting {
					a.Status = AgentInactive
					if a.EndedAt.IsZero() {
						a.EndedAt = e.Time
					}
					a.LastActivityAt = e.Time
				}
			}
		}
	case event.ToolCompleted, event.ToolFailed:
		if e.AgentID != "" {
			if a, ok := r.Agents[e.AgentID]; ok {
				a.ToolCalls++
				if e.Name != "" {
					a.LastTool = e.Name
				}
				if e.Type == event.ToolFailed && stringData(e.Data, "error") != "" && a.Error == "" {
					// Keep last tool error visible on the agent.
					a.Error = stringData(e.Data, "error")
				}
			}
		}
	case event.Retry:
		if e.AgentID != "" {
			if a, ok := r.Agents[e.AgentID]; ok {
				a.Retries++
				if n, ok := dataInt(e.Data, "attempt"); ok && n > a.Attempts {
					a.Attempts = n
				}
				a.LastActivityAt = e.Time
			}
		}
	case event.PermissionAsked:
		if e.Status == "auto-rejected" || e.Status == "denied" {
			r.PermissionDenied = true
		}
	case event.TypeUsage:
		if e.Usage != nil {
			r.Usage.Merge(*e.Usage)
		}
	case event.StepCompleted:
		if e.Usage != nil {
			r.Usage.Merge(*e.Usage)
		}
	case event.TestResult:
		r.Tests = append(r.Tests, TestResult{
			Name:     e.Name,
			Status:   e.Status,
			Detail:   stringData(e.Data, "detail"),
			AgentID:  e.AgentID,
			Time:     e.Time,
			Reported: true,
		})
	}
}

// Finish marks a run terminal and updates the root agent.
func (r *Run) Finish(status Status, now time.Time, errMsg string) {
	r.Status = status
	r.EndedAt = now
	r.UpdatedAt = now
	if errMsg != "" {
		r.Error = errMsg
	}
	if status == StatusIncomplete {
		r.Incomplete = true
	}
	if r.RootAgentID != "" {
		if a, ok := r.Agents[r.RootAgentID]; ok {
			a.EndedAt = now
			a.LastActivityAt = now
			switch status {
			case StatusCompleted:
				a.Status = AgentDone
			case StatusFailed, StatusIncomplete:
				a.Status = AgentFailed
				if a.Error == "" {
					a.Error = errMsg
				}
			case StatusCancelled, StatusInterrupted:
				a.Status = AgentInactive
			}
		}
	}
	for _, a := range r.Agents {
		if a.Role == "background" && (a.Status == AgentWaiting || a.Status == AgentActive) {
			a.Status = AgentInactive
			if a.EndedAt.IsZero() {
				a.EndedAt = now
			}
			a.LastActivityAt = now
		}
	}
}

// AddCommit records a Git-verified commit without duplicates.
func (r *Run) AddCommit(c Commit) {
	for _, existing := range r.Commits {
		if sameCommitHash(existing.Hash, c.Hash) {
			return
		}
	}
	if c.Source == "" {
		c.Source = "git"
	}
	r.Commits = append(r.Commits, c)
}

func sameCommitHash(a, b string) bool {
	if a == b {
		return true
	}
	if len(a) >= 7 && len(b) >= 7 {
		return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
	}
	return false
}

// AgentList returns agents in stable order (started time, then ID).
func (r *Run) AgentList() []*Agent {
	out := make([]*Agent, 0, len(r.Agents))
	for _, a := range r.Agents {
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].StartedAt.Before(out[j].StartedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ActiveAgents returns agents currently observed active (not background jobs).
func (r *Run) ActiveAgents() []*Agent {
	var out []*Agent
	for _, a := range r.AgentList() {
		if a.Status == AgentActive {
			out = append(out, a)
		}
	}
	return out
}

// BackgroundJobs returns agents whose role is background.
func (r *Run) BackgroundJobs() []*Agent {
	var out []*Agent
	for _, a := range r.AgentList() {
		if a.Role == "background" {
			out = append(out, a)
		}
	}
	return out
}

// InactiveAgents returns non-active, non-background agents.
func (r *Run) InactiveAgents() []*Agent {
	var out []*Agent
	for _, a := range r.AgentList() {
		if a.Role != "background" && a.Status != AgentActive {
			out = append(out, a)
		}
	}
	return out
}

// ChildAgents returns direct or indirect children of parentID.
func (r *Run) ChildAgents(parentID string) []*Agent {
	var out []*Agent
	for _, a := range r.AgentList() {
		if a.ParentID == parentID {
			out = append(out, a)
		}
	}
	return out
}

// FilterEvents returns events matching agentID (empty means all) and kind
// filter ("all", "tools", "errors", "text", "tests").
func (r *Run) FilterEvents(agentID, kind string) []event.Event {
	out := make([]event.Event, 0, len(r.Events))
	for _, e := range r.Events {
		if agentID != "" && e.AgentID != agentID && !(e.AgentID == "" && agentID == r.RootAgentID) {
			continue
		}
		if !matchKind(e, kind) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func matchKind(e event.Event, kind string) bool {
	switch strings.ToLower(kind) {
	case "", "all":
		return true
	case "tools":
		return e.Type == event.ToolStarted || e.Type == event.ToolCompleted || e.Type == event.ToolFailed
	case "errors":
		return e.Type == event.Error || e.Type == event.ToolFailed || e.Type == event.RunFailed || e.Type == event.Retry
	case "text":
		return e.Type == event.Text || e.Type == event.Reasoning || e.Type == event.Info
	case "tests":
		return e.Type == event.TestResult
	}
	return true
}

func dataString(m map[string]any, key string) (string, bool) {
	if m == nil {
		return "", false
	}
	v, ok := m[key]
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func stringData(m map[string]any, key string) string {
	s, _ := dataString(m, key)
	return s
}

func dataInt(m map[string]any, key string) (int, bool) {
	if m == nil {
		return 0, false
	}
	v, ok := m[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	}
	return 0, false
}
