// Package state owns the bounded, persisted run model: runs, agents, events,
// reported test results, and Git-verified evidence.
package state

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/recovery"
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
	LastAction     string      `json:"last_action,omitempty"`
	Blocker        string      `json:"blocker,omitempty"`
	Error          string      `json:"error,omitempty"`
	// StepIndex records the planned step boundary current when a delegated
	// subagent started, so a later failure blocks that stage rather than an
	// unrelated one. Zero means no step boundary was observed at start.
	StepIndex int `json:"step_index,omitempty"`
}

// ApprovalWait is one permission/approval request observed in a run. It is
// tracked separately from active agents and background jobs so the operator can
// distinguish an agent waiting for approval from one doing work.
type ApprovalWait struct {
	ID         string    `json:"id"`
	AgentID    string    `json:"agent_id,omitempty"`
	Status     string    `json:"status"` // waiting, replied, auto-rejected, denied, unresolved
	Text       string    `json:"text,omitempty"`
	Time       time.Time `json:"time"`
	ResolvedAt time.Time `json:"resolved_at,omitempty"`
}

// AgentCounts is a single source of truth for the live Agent view header.
// Counts are computed from the same agent set rendered in the tree so the two
// never disagree.
type AgentCounts struct {
	Live     int `json:"live"`
	Waiting  int `json:"waiting"`
	Done     int `json:"done"`
	Failed   int `json:"failed"`
	Inactive int `json:"inactive"`
	Total    int `json:"total"`
}

// AgentTreeNode is one agent placed in the observed parent/child forest.
type AgentTreeNode struct {
	Agent *Agent `json:"agent"`
	Depth int    `json:"depth"`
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
	Source  string    `json:"source"`            // git, executor, auto
	Trigger string    `json:"trigger,omitempty"` // executor, auto-end, auto-step
	Step    int       `json:"step,omitempty"`
}

// StepBoundary records one observed step start/completion and the Git evidence
// collected at that boundary. It never claims progress that was not observed.
type StepBoundary struct {
	Index        int          `json:"index"`
	Label        string       `json:"label,omitempty"`
	Status       string       `json:"status"` // started, completed
	StartedAt    time.Time    `json:"started_at,omitempty"`
	CompletedAt  time.Time    `json:"completed_at,omitempty"`
	ChangedFiles []FileChange `json:"changed_files,omitempty"`
	Commits      []Commit     `json:"commits,omitempty"`
	Commit       string       `json:"commit,omitempty"` // auto-commit created here
	Source       string       `json:"source,omitempty"`
	// Explicit records that the provider correlated this boundary to a
	// planned step index. Model turns and tool calls are not planned steps.
	Explicit     bool      `json:"explicit,omitempty"`
	Verified     bool      `json:"verified,omitempty"`
	FinalizedAt  time.Time `json:"finalized_at,omitempty"`
	SkipReason   string    `json:"skip_reason,omitempty"`
	SkippedPaths []string  `json:"skipped_paths,omitempty"`
	// DelegationFailures records delegated subagents that failed while this
	// boundary was the active/unfinalized stage. Such a stage is unverified and
	// must not produce a misleading step commit.
	DelegationFailures []string `json:"delegation_failures,omitempty"`
	// VerificationFailed records an explicitly failed completion status. Test
	// results are attributed by the observed step window when evidence is
	// collected.
	VerificationFailed bool `json:"verification_failed,omitempty"`
}

// RunSummary is the persisted end-of-run digest and action menu evidence.
type RunSummary struct {
	Status        string    `json:"status"`
	Headline      string    `json:"headline"`
	Outcome       string    `json:"outcome,omitempty"`
	Usage         string    `json:"usage,omitempty"`
	Elapsed       string    `json:"elapsed,omitempty"`
	NextActions   []string  `json:"next_actions,omitempty"`
	GeneratedAt   time.Time `json:"generated_at"`
	Completed     []string  `json:"completed,omitempty"`
	Remaining     []string  `json:"remaining,omitempty"`
	Failed        []string  `json:"failed,omitempty"`
	Blocked       []string  `json:"blocked,omitempty"`
	Evidence      []string  `json:"evidence,omitempty"`
	Commits       []string  `json:"commits,omitempty"`
	Uncommitted   []string  `json:"uncommitted,omitempty"`
	TestResults   []string  `json:"test_results,omitempty"`
	GitPaths      []string  `json:"git_paths,omitempty"`
	ChangedFiles  int       `json:"changed_files,omitempty"`
	FailedAgents  int       `json:"failed_agents,omitempty"`
	TestsReported int       `json:"tests_reported,omitempty"`
	TestsPassed   int       `json:"tests_passed,omitempty"`
	TestsFailed   int       `json:"tests_failed,omitempty"`
	// RequirementCoverage summarizes traceability statuses; Requirements lists
	// per-requirement provenance lines.
	RequirementCoverage string   `json:"requirement_coverage,omitempty"`
	Requirements        []string `json:"requirements,omitempty"`
	// Recovery classifies observed failures with actionable guidance and a
	// safe retry boundary (never automatic retry).
	RecoveryCategory string   `json:"recovery_category,omitempty"`
	Recovery         string   `json:"recovery,omitempty"`
	RecoverySteps    []string `json:"recovery_steps,omitempty"`
	SafeRetry        string   `json:"safe_retry,omitempty"`
}

// FileChange is a Git-verified working tree path status observed for the run.
type FileChange struct {
	Path        string `json:"path"`
	Status      string `json:"status"`
	Verified    bool   `json:"verified"`
	Preexisting bool   `json:"preexisting,omitempty"`
	Committed   bool   `json:"committed,omitempty"`
	// CommitHash records the observed commit that last covered this path so
	// summaries can attribute Git-verified paths to exact commits.
	CommitHash string `json:"commit_hash,omitempty"`
}

// Run is the complete persisted state of one execution run.
type Run struct {
	ID                 string              `json:"id"`
	CreatedAt          time.Time           `json:"created_at"`
	UpdatedAt          time.Time           `json:"updated_at"`
	StartedAt          time.Time           `json:"started_at,omitempty"`
	EndedAt            time.Time           `json:"ended_at,omitempty"`
	Status             Status              `json:"status"`
	Workspace          string              `json:"workspace"`
	Branch             string              `json:"branch,omitempty"`
	BaseHead           string              `json:"base_head,omitempty"`
	Preexisting        []string            `json:"preexisting,omitempty"`
	Planner            string              `json:"planner,omitempty"`
	PlannerModel       string              `json:"planner_model,omitempty"`
	ExecutorModel      string              `json:"executor_model,omitempty"`
	Provider           string              `json:"provider,omitempty"`
	AgentName          string              `json:"agent_name,omitempty"`
	AgentPolicy        string              `json:"agent_policy,omitempty"` // auto or manual
	AgentRationale     string              `json:"agent_rationale,omitempty"`
	RoutingEvidence    []string            `json:"routing_evidence,omitempty"`
	ProposedRoles      []string            `json:"proposed_roles,omitempty"`
	QueueBatchID       string              `json:"queue_batch_id,omitempty"`
	QueueItemID        string              `json:"queue_item_id,omitempty"`
	QueueOutcome       string              `json:"queue_outcome,omitempty"`
	QueueBatchSummary  string              `json:"queue_batch_summary,omitempty"`
	Permissions        string              `json:"permissions,omitempty"`
	Concurrency        int                 `json:"concurrency,omitempty"`
	AutoCommit         bool                `json:"auto_commit,omitempty"`
	GitPolicy          string              `json:"git_policy,omitempty"`
	AutoCommitted      bool                `json:"auto_committed,omitempty"`
	HandsFree          bool                `json:"hands_free,omitempty"`
	Delegation         bool                `json:"delegation"`
	ApprovalHash       string              `json:"approval_hash,omitempty"`
	Demo               bool                `json:"demo,omitempty"`
	Task               string              `json:"task,omitempty"`
	Brief              *brief.Brief        `json:"brief,omitempty"`
	Prompt             string              `json:"prompt,omitempty"`
	PromptHash         string              `json:"prompt_hash,omitempty"`
	ApprovedAt         time.Time           `json:"approved_at,omitempty"`
	SessionID          string              `json:"session_id,omitempty"`
	ProcessPID         int                 `json:"process_pid,omitempty"`
	ProcessPGID        int                 `json:"process_pgid,omitempty"`
	StderrTail         string              `json:"stderr_tail,omitempty"`
	Error              string              `json:"error,omitempty"`
	ResumeOf           string              `json:"resume_of,omitempty"`
	ResumedSession     bool                `json:"resumed_session,omitempty"`
	FollowUp           string              `json:"follow_up,omitempty"`
	Continuation       string              `json:"continuation,omitempty"` // session or fresh
	ContinuationReason string              `json:"continuation_reason,omitempty"`
	ModelTurns         int                 `json:"model_turns,omitempty"`
	ModelTurnSeen      map[int]bool        `json:"-"`
	GitEvidenceError   string              `json:"git_evidence_error,omitempty"`
	SkippedPaths       []string            `json:"skipped_paths,omitempty"`
	StepSkipNote       string              `json:"step_skip_note,omitempty"`
	CollapsedAgents    []string            `json:"collapsed_agents,omitempty"`
	Events             []event.Event       `json:"events"`
	EventsTotal        int                 `json:"events_total"`
	EventsDropped      int                 `json:"events_dropped,omitempty"`
	LastSeq            int                 `json:"last_seq,omitempty"`
	Agents             map[string]*Agent   `json:"agents,omitempty"`
	RootAgentID        string              `json:"root_agent_id,omitempty"`
	Usage              event.Usage         `json:"usage,omitempty"`
	SessionUsage       *event.Usage        `json:"session_usage,omitempty"`
	SessionSource      string              `json:"session_source,omitempty"`
	Tests              []TestResult        `json:"tests,omitempty"`
	Commits            []Commit            `json:"commits,omitempty"`
	ChangedFiles       []FileChange        `json:"changed_files,omitempty"`
	Steps              []StepBoundary      `json:"steps,omitempty"`
	Requirements       []Requirement       `json:"requirements,omitempty"`
	Summary            *RunSummary         `json:"summary,omitempty"`
	ApprovalWaits      []ApprovalWait      `json:"approval_waits,omitempty"`
	PermissionDenied   bool                `json:"permission_denied,omitempty"`
	Incomplete         bool                `json:"incomplete,omitempty"`
	Seen               map[string]struct{} `json:"-"`
	usageLedger        *event.UsageLedger  `json:"-"`
}

// NewRun creates an empty run with initialized collections.
func NewRun(id string, now time.Time) *Run {
	return &Run{
		ID:          id,
		CreatedAt:   now,
		UpdatedAt:   now,
		Status:      StatusPlanning,
		Events:      []event.Event{},
		Agents:      map[string]*Agent{},
		Seen:        map[string]struct{}{},
		usageLedger: event.NewUsageLedger(),
	}
}

// PrepareLoaded rebuilds transient indexes after unmarshalling a run.
func (r *Run) PrepareLoaded() {
	if r.Agents == nil {
		r.Agents = map[string]*Agent{}
	}
	r.Seen = make(map[string]struct{}, len(r.Events))
	r.ModelTurnSeen = map[int]bool{}
	for _, e := range r.Events {
		registerSeenEvent(r.Seen, e)
		if e.Seq > r.LastSeq {
			r.LastSeq = e.Seq
		}
		r.rebuildModelTurnEvent(e)
	}
	if len(r.ModelTurnSeen) > r.ModelTurns {
		r.ModelTurns = len(r.ModelTurnSeen)
	}
	if r.EventsTotal == 0 {
		r.EventsTotal = len(r.Events)
	}
	r.usageLedger = event.NewUsageLedger()
	for _, e := range r.Events {
		r.usageLedger.Observe(e)
	}
}

// mergeEventUsage normalizes one event's usage through the ledger so
// cumulative snapshots, duplicate keys, and parent/subagent overlap do not
// inflate totals. Only the positive delta is merged into the run total.
func (r *Run) mergeEventUsage(e event.Event) {
	if e.Usage == nil {
		return
	}
	if r.usageLedger == nil {
		r.usageLedger = event.NewUsageLedger()
	}
	if delta, ok := r.usageLedger.Observe(e); ok {
		r.Usage.Merge(delta)
	}
}

// registerSeenEvent records an event's dedup key plus its zero-time key so a
// zero-timestamp replay still matches after Append filled in a default time.
func registerSeenEvent(seen map[string]struct{}, e event.Event) {
	seen[e.DedupKey()] = struct{}{}
	if !e.Time.IsZero() {
		zero := e
		zero.Time = time.Time{}
		seen[zero.DedupKey()] = struct{}{}
	}
}

// rememberModelTurn adds turn to the observed set without changing the
// cumulative ModelTurns count. It reports whether the turn was new.
func (r *Run) rememberModelTurn(turn int) bool {
	if turn <= 0 {
		return false
	}
	if r.ModelTurnSeen == nil {
		r.ModelTurnSeen = map[int]bool{}
	}
	if r.ModelTurnSeen[turn] {
		return false
	}
	r.ModelTurnSeen[turn] = true
	return true
}

// observeModelTurn records one live observed model turn exactly once.
// ModelTurns tracks the cumulative number of distinct observed turns and is
// never lowered when older events leave the bounded history.
func (r *Run) observeModelTurn(turn int) {
	if !r.rememberModelTurn(turn) {
		return
	}
	r.ModelTurns++
	if len(r.ModelTurnSeen) > r.ModelTurns {
		r.ModelTurns = len(r.ModelTurnSeen)
	}
}

func (r *Run) nextModelTurn() int {
	// Start above the persisted cumulative count so a reloaded run whose
	// older events were dropped cannot reuse an already-counted ordinal.
	for turn := r.ModelTurns + 1; ; turn++ {
		if !r.ModelTurnSeen[turn] {
			return turn
		}
	}
}

// liveModelTurnEvent accounts for a model-turn event while appending. An
// unnumbered turn start receives the next unused ordinal so out-of-order
// explicit turns cannot collide with it.
func (r *Run) liveModelTurnEvent(e event.Event) {
	if !IsModelTurn(e) || (e.Type != event.StepStarted && e.Type != event.StepCompleted) {
		return
	}
	if turn, ok := dataInt(e.Data, "turn"); ok && turn > 0 {
		r.observeModelTurn(turn)
		return
	}
	if e.Type == event.StepStarted {
		r.observeModelTurn(r.nextModelTurn())
	}
}

// rebuildModelTurnEvent reconstructs ModelTurnSeen from retained events
// without counting retained turns a second time against persisted ModelTurns.
func (r *Run) rebuildModelTurnEvent(e event.Event) {
	if !IsModelTurn(e) || (e.Type != event.StepStarted && e.Type != event.StepCompleted) {
		return
	}
	if turn, ok := dataInt(e.Data, "turn"); ok && turn > 0 {
		r.rememberModelTurn(turn)
		return
	}
	if e.Type == event.StepStarted {
		r.rememberModelTurn(r.nextModelTurn())
	}
}

// ensureTransientIndexes repairs indexes that are not persisted across a
// journal load (storage intentionally drops transient maps when copying a run).
// Rebuilding Seen from retained events prevents a reconnected duplicate from
// being applied a second time with double-counted side effects.
func (r *Run) ensureTransientIndexes() {
	if r.Seen == nil || (len(r.Seen) == 0 && len(r.Events) > 0) {
		r.Seen = make(map[string]struct{}, len(r.Events))
		for _, existing := range r.Events {
			registerSeenEvent(r.Seen, existing)
		}
	}
	if r.ModelTurnSeen == nil || (len(r.ModelTurnSeen) == 0 && len(r.Events) > 0) {
		r.ModelTurnSeen = map[int]bool{}
		for _, existing := range r.Events {
			r.rebuildModelTurnEvent(existing)
		}
		if len(r.ModelTurnSeen) > r.ModelTurns {
			r.ModelTurns = len(r.ModelTurnSeen)
		}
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
	if existing, ok := r.Agents[a.ID]; ok && existing != nil {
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
		if a.LastAction != "" {
			existing.LastAction = a.LastAction
		}
		if a.Blocker != "" {
			existing.Blocker = a.Blocker
		}
		if existing.StartedAt.IsZero() && !a.StartedAt.IsZero() {
			existing.StartedAt = a.StartedAt
		}
		if !a.LastActivityAt.IsZero() && a.LastActivityAt.After(existing.LastActivityAt) {
			existing.LastActivityAt = a.LastActivityAt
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
	r.ensureTransientIndexes()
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
		// Drop oldest events in place to avoid an O(n^2) allocation pattern
		// while keeping the bounded history ordered for readers/marshalling.
		copy(r.Events, r.Events[drop:])
		for i := maxEvents; i < len(r.Events); i++ {
			r.Events[i] = event.Event{}
		}
		r.Events = r.Events[:maxEvents]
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
	// Touch the agent referenced by this event. Out-of-order events must not
	// move LastActivityAt backwards; LastAction only reflects the newest
	// observed meaningful action.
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
			action := agentAction(e)
			if action != "" && (agent.LastActivityAt.IsZero() || !e.Time.Before(agent.LastActivityAt) || agent.LastAction == "") {
				agent.LastAction = action
			}
			if !e.Time.IsZero() && e.Time.After(agent.LastActivityAt) {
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
				Role:      role,
				Status:    AgentActive,
				SessionID: stringData(e.Data, "session_id"),
				StartedAt: e.Time,
			}, e.Time)
			if a != nil {
				// stale marks an out-of-order start whose timestamp is older
				// than activity already observed for this agent. It may fill
				// blanks but must not rewrite the newer task/name/status.
				stale := !e.Time.IsZero() && !a.LastActivityAt.IsZero() && e.Time.Before(a.LastActivityAt)
				if e.Name != "" && (a.Name == "" || a.Name == a.ID || !stale) {
					a.Name = e.Name
				}
				if e.Text != "" && (a.Task == "" || !stale) {
					a.Task = e.Text
				}
				if a.Role == "" {
					a.Role = "agent"
				}
				// A late AgentStarted event arriving after completion must not
				// regress the terminal state of the agent. Terminal state with
				// no EndedAt timestamp is preserved rather than guessed newer.
				terminal := a.Status == AgentDone || a.Status == AgentFailed || a.Status == AgentInactive
				reactivate := false
				switch {
				case terminal:
					reactivate = !a.EndedAt.IsZero() && e.Time.After(a.EndedAt)
					if reactivate {
						a.EndedAt = time.Time{}
						a.Error = ""
					}
				case !stale:
					reactivate = true
				}
				if a.Role == "subagent" && a.StepIndex == 0 {
					if current := r.CurrentStep(); current != nil {
						a.StepIndex = current.Index
					}
				}
				if reactivate {
					a.Status = AgentActive
					if a.Role == "background" || e.Status == "waiting" {
						a.Status = AgentWaiting
					}
				}
				if a.Status == AgentWaiting && a.Role == "background" {
					if a.Blocker == "" || a.Blocker == "waiting" || a.Blocker == "background job waiting" {
						a.Blocker = "background job waiting"
					}
				} else if a.Blocker == "background job waiting" {
					a.Blocker = ""
				}
				if a.StartedAt.IsZero() || (!e.Time.IsZero() && e.Time.Before(a.StartedAt)) {
					a.StartedAt = e.Time
				}
				if e.Time.After(a.LastActivityAt) {
					a.LastActivityAt = e.Time
				}
			}
		}
	case event.AgentCompleted, event.RunCompleted, event.RunFailed, event.RunCancelled:
		id := e.AgentID
		if id == "" {
			id, _ = dataString(e.Data, "agent_id")
		}
		if e.Type != event.AgentCompleted && id == "" {
			id = r.RootAgentID
		}
		if id != "" {
			a, ok := r.Agents[id]
			if !ok || a == nil {
				a = r.EnsureAgent(Agent{
					ID:        id,
					ParentID:  e.ParentID,
					Name:      e.Name,
					Role:      role,
					SessionID: stringData(e.Data, "session_id"),
					StartedAt: e.Time,
				}, e.Time)
			}
			if a != nil {
				status := AgentDone
				switch {
				case e.Type == event.RunCancelled || e.Status == "cancelled" || e.Status == "interrupted":
					status = AgentInactive
				case e.Type == event.RunFailed || e.Status == "failed" || e.Status == "error":
					status = AgentFailed
				case e.Type == event.AgentCompleted && (e.Status == "inactive" || e.Status == "background"):
					status = AgentInactive
				}
				if e.Type == event.AgentCompleted && e.Status == "background" && (a.Role == "" || a.Role == "agent") {
					a.Role = "background"
				}
				if e.Name != "" && (a.Name == "" || a.Name == a.ID) {
					a.Name = e.Name
				}
				previousStatus := a.Status
				applied := false
				if a.EndedAt.IsZero() || !e.Time.Before(a.EndedAt) {
					a.Status = status
					a.EndedAt = e.Time
					a.Blocker = ""
					applied = true
				} else if status == AgentFailed && a.Status != AgentFailed {
					// Preserve a recorded failure even if a newer event exists.
					a.Status = AgentFailed
					a.Blocker = ""
				}
				if applied || (a.Status == AgentFailed && previousStatus != AgentFailed) {
					r.closeApprovalWaitsForAgent(id, e.Time)
				}
				if e.Time.After(a.LastActivityAt) {
					a.LastActivityAt = e.Time
				}
				// Prefer the structured error field; fall back to the failure
				// text only when no structured error was reported.
				errMsg := stringData(e.Data, "error")
				if errMsg == "" && e.Type == event.AgentCompleted && (e.Status == "failed" || e.Status == "error") {
					errMsg = strings.TrimSpace(e.Text)
				}
				if errMsg != "" && (applied || a.Error == "") {
					a.Error = errMsg
				}
				if a.Role == "subagent" && a.Status == AgentFailed {
					name := a.Name
					if strings.TrimSpace(name) == "" {
						name = a.ID
					}
					r.recordDelegationFailureForStep(a.StepIndex, name)
				}
			}
		}
		if e.Type != event.AgentCompleted {
			for aid, a := range r.Agents {
				if a == nil || aid == id {
					continue
				}
				if a.Status == AgentActive || a.Status == AgentWaiting || a.Status == "" {
					a.Status = AgentInactive
					if a.EndedAt.IsZero() || (!e.Time.IsZero() && e.Time.After(a.EndedAt)) {
						a.EndedAt = e.Time
					}
					if e.Time.After(a.LastActivityAt) {
						a.LastActivityAt = e.Time
					}
				}
				// The run is terminal, so no preserved done/failed child may keep
				// displaying a stale blocker.
				a.Blocker = ""
			}
			// A terminal run event leaves no approval request open.
			for i := range r.ApprovalWaits {
				if r.ApprovalWaits[i].Status == "waiting" {
					r.ApprovalWaits[i].Status = "unresolved"
					r.ApprovalWaits[i].ResolvedAt = e.Time
				}
			}
		}
	case event.BackgroundWait:
		id := e.AgentID
		if id == "" {
			id, _ = dataString(e.Data, "agent_id")
		}
		if id != "" {
			a := r.EnsureAgent(Agent{
				ID:        id,
				ParentID:  e.ParentID,
				Status:    AgentWaiting,
				StartedAt: e.Time,
			}, e.Time)
			if a != nil {
				if a.Role == "" || a.Role == "agent" {
					a.Role = "background"
				}
				if e.Name != "" && (a.Name == "" || a.Name == a.ID) {
					a.Name = e.Name
				}
				if e.Text != "" && a.Task == "" {
					a.Task = e.Text
				}
				stale := !e.Time.IsZero() && !a.LastActivityAt.IsZero() && e.Time.Before(a.LastActivityAt)
				terminal := a.Status == AgentDone || a.Status == AgentFailed || a.Status == AgentInactive
				if terminal {
					if !a.EndedAt.IsZero() && e.Time.After(a.EndedAt) {
						a.EndedAt = time.Time{}
						a.Error = ""
						a.Status = AgentWaiting
						a.Blocker = "background job waiting"
					}
				} else if !stale {
					a.Status = AgentWaiting
					a.Blocker = "background job waiting"
				}
				if e.Time.After(a.LastActivityAt) {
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
				if e.Type == event.ToolFailed && !event.IsObservableNonFailure(e) && stringData(e.Data, "error") != "" && a.Error == "" {
					// Keep last tool error visible on the agent. Observable HTTP
					// 404/client outcomes are not automatically failures.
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
				if e.Time.After(a.LastActivityAt) {
					a.LastActivityAt = e.Time
				}
			}
		}
	case event.PermissionAsked:
		status := "waiting"
		switch e.Status {
		case "auto-rejected", "denied", "replied", "unresolved":
			status = e.Status
		}
		if status == "auto-rejected" || status == "denied" {
			r.PermissionDenied = true
		}
		agentID := strings.TrimSpace(e.AgentID)
		if agentID == "" {
			agentID, _ = dataString(e.Data, "agent_id")
			agentID = strings.TrimSpace(agentID)
		}
		id := strings.TrimSpace(e.ID)
		if id == "" {
			id, _ = dataString(e.Data, "request_id")
			id = strings.TrimSpace(id)
		}
		if id == "" {
			id, _ = dataString(e.Data, "id")
			id = strings.TrimSpace(id)
		}
		if id == "" {
			id = e.DedupKey()
		}
		// Out-of-order events: a reply may have arrived before the ask. If a
		// previously recorded PermissionReplied names this request, resolve
		// the wait immediately instead of leaving it pending forever.
		if status == "waiting" {
			for _, prev := range r.Events {
				if prev.Type != event.PermissionReplied {
					continue
				}
				rid, _ := dataString(prev.Data, "request_id")
				if rid == "" {
					rid, _ = dataString(prev.Data, "id")
				}
				rid = strings.TrimSpace(rid)
				if rid != "" && rid == id {
					status = "replied"
					break
				}
				prevAgent := strings.TrimSpace(prev.AgentID)
				if prevAgent == "" {
					prevAgent, _ = dataString(prev.Data, "agent_id")
					prevAgent = strings.TrimSpace(prevAgent)
				}
				if rid == "" && agentID != "" && prevAgent == agentID &&
					!prev.Time.IsZero() && !e.Time.IsZero() && !prev.Time.Before(e.Time) {
					// A request-less reply observed no earlier than this ask was
					// delivered out of order; do not leave the wait open.
					status = "replied"
					break
				}
			}
		}
		// If the agent already finished before this delayed ask is applied,
		// the wait is stale and must not reopen an approval blocker.
		if status == "waiting" && agentID != "" {
			if a := r.Agents[agentID]; a != nil {
				terminal := a.Status == AgentDone || a.Status == AgentFailed || a.Status == AgentInactive
				if terminal && (a.EndedAt.IsZero() || !a.EndedAt.Before(e.Time)) {
					status = "unresolved"
				}
			}
		}
		wait := ApprovalWait{ID: id, AgentID: agentID, Status: status, Text: e.Text, Time: e.Time}
		if status != "waiting" {
			wait.ResolvedAt = e.Time
		}
		updated := false
		for i := range r.ApprovalWaits {
			w := &r.ApprovalWaits[i]
			if w.ID != id {
				continue
			}
			updated = true
			if w.Status != "waiting" {
				// Never reopen a resolved wait; an older duplicate resolution
				// must not override a newer observed outcome.
				if status == "waiting" {
					break
				}
				if !w.ResolvedAt.IsZero() && !e.Time.IsZero() && e.Time.Before(w.ResolvedAt) {
					break
				}
			}
			if w.Status == "waiting" || status == "denied" || status == "auto-rejected" {
				w.Status = status
				if w.AgentID == "" && agentID != "" {
					w.AgentID = agentID
				}
				if wait.Text != "" && (w.Text == "" || w.Time.IsZero() || !e.Time.Before(w.Time)) {
					w.Text = wait.Text
				}
				if status != "waiting" {
					w.ResolvedAt = e.Time
				}
				if w.Time.IsZero() {
					w.Time = e.Time
				}
			}
			break
		}
		if !updated {
			r.ApprovalWaits = append(r.ApprovalWaits, wait)
		}
		if agentID != "" {
			r.syncApprovalBlocker(agentID)
		}
	case event.PermissionReplied:
		rid, _ := dataString(e.Data, "request_id")
		if rid == "" {
			rid, _ = dataString(e.Data, "id")
		}
		rid = strings.TrimSpace(rid)
		replyAgent := strings.TrimSpace(e.AgentID)
		affected := map[string]bool{}
		if replyAgent != "" {
			affected[replyAgent] = true
		}
		for i := len(r.ApprovalWaits) - 1; i >= 0; i-- {
			w := &r.ApprovalWaits[i]
			if w.Status != "waiting" {
				continue
			}
			if (rid != "" && w.ID == rid) || (rid == "" && (w.AgentID == replyAgent || replyAgent == "")) {
				w.Status = "replied"
				w.ResolvedAt = e.Time
				if w.AgentID == "" && replyAgent != "" {
					w.AgentID = replyAgent
				}
				if w.AgentID != "" {
					affected[w.AgentID] = true
				}
				if rid == "" {
					break
				}
			}
		}
		for id := range affected {
			r.syncApprovalBlocker(id)
		}
	case event.TypeUsage:
		r.mergeEventUsage(e)
	case event.StepStarted:
		if IsModelTurn(e) {
			r.liveModelTurnEvent(e)
			return
		}
		idx, explicit, malformed := StepIndexFromEvent(e)
		if malformed {
			// An explicitly supplied but malformed step index must not be
			// confused with an implicit boundary or complete another step.
			return
		}
		label := r.stepLabelForEvent(e, idx, explicit)
		if explicit {
			// Explicit indices are authoritative: never reuse a different
			// step's boundary for an unknown explicit index. Duplicate and
			// late starts are idempotent and never regress a completed step.
			if step := r.stepByIndex(idx); step != nil {
				if !e.Time.IsZero() && (step.StartedAt.IsZero() || e.Time.Before(step.StartedAt)) {
					step.StartedAt = e.Time
				} else if step.StartedAt.IsZero() {
					step.StartedAt = e.Time
				}
				if label != "" && (step.Label == "" || !step.Explicit) {
					step.Label = label
				}
				upgraded := !step.Explicit
				step.Explicit = true
				if step.Status == "" {
					step.Status = "started"
				}
				if upgraded && step.Status == "completed" && !step.FinalizedAt.IsZero() {
					// An implicit completed/finalized boundary became explicit;
					// allow the explicit boundary to collect evidence.
					step.FinalizedAt = time.Time{}
					step.Verified = false
				}
				return
			}
			r.Steps = append(r.Steps, StepBoundary{Index: idx, Label: label, Status: "started", StartedAt: e.Time, Explicit: true})
			return
		}
		if n := len(r.Steps); n > 0 {
			last := &r.Steps[n-1]
			if last.Status == "started" && !last.Explicit {
				if last.StartedAt.IsZero() || (!e.Time.IsZero() && e.Time.Before(last.StartedAt)) {
					last.StartedAt = e.Time
				}
				if label != "" {
					last.Label = label
				}
				return
			}
			idx = r.nextStepIndex()
		} else {
			idx = 1
		}
		r.Steps = append(r.Steps, StepBoundary{Index: idx, Label: label, Status: "started", StartedAt: e.Time, Explicit: false})
	case event.StepCompleted:
		if IsModelTurn(e) {
			r.liveModelTurnEvent(e)
			r.mergeEventUsage(e)
			return
		}
		idx, explicit, malformed := StepIndexFromEvent(e)
		if malformed {
			r.mergeEventUsage(e)
			return
		}
		label := r.stepLabelForEvent(e, idx, explicit)
		var step *StepBoundary
		if explicit {
			step = r.stepByIndex(idx)
		} else {
			// An uncorrelated completion only closes an implicit step. Never
			// let a generic completion close an explicitly indexed step and
			// turn it into a step-commit trigger.
			for i := len(r.Steps) - 1; i >= 0; i-- {
				if r.Steps[i].Status != "completed" && !r.Steps[i].Explicit {
					step = &r.Steps[i]
					break
				}
			}
		}
		newBoundary := step == nil
		usageNew := newBoundary
		if newBoundary {
			if !explicit {
				idx = r.nextStepIndex()
			}
			// A completion-only explicit boundary does not fabricate a start
			// timestamp; a delayed matching start can fill it in later.
			r.Steps = append(r.Steps, StepBoundary{Index: idx, Label: label, Status: "completed", CompletedAt: e.Time, Explicit: explicit, VerificationFailed: completionFailed(e.Status)})
			step = &r.Steps[len(r.Steps)-1]
		} else {
			wasCompleted := step.Status == "completed"
			if label != "" && (step.Label == "" || step.Label == "step" || explicit) {
				step.Label = label
			}
			retryFailure := step.retryableFailure()
			step.Status = "completed"
			step.VerificationFailed = completionFailed(e.Status)
			if step.CompletedAt.IsZero() || (!e.Time.IsZero() && e.Time.Before(step.CompletedAt)) {
				step.CompletedAt = e.Time
			}
			if !wasCompleted {
				usageNew = true
			}
			if explicit && !step.Explicit {
				step.Explicit = true
				usageNew = true
				// If an implicit completion already finalized this boundary via
				// a skipped evidence pass, reopen finalization so the explicit
				// correlated completion can commit and merge its evidence.
				step.FinalizedAt = time.Time{}
				step.Verified = false
			}
			if explicit && !step.FinalizedAt.IsZero() && (!wasCompleted || retryFailure) {
				// A fresh explicit completion transition (or a retry after a
				// failed verification/commit) must be eligible for evidence
				// collection even if an earlier pass finalized it.
				step.FinalizedAt = time.Time{}
				step.Verified = false
				if wasCompleted && !e.Time.IsZero() && e.Time.After(step.CompletedAt) {
					step.CompletedAt = e.Time
				}
			}
		}
		if e.Usage != nil && usageNew {
			r.mergeEventUsage(e)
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

// retryableFailure reports whether a finalized boundary failed verification or
// auto-commit and can be retried when the same explicit step completes again.
func (s *StepBoundary) retryableFailure() bool {
	if s == nil || s.FinalizedAt.IsZero() {
		return false
	}
	if s.Source == "auto-commit failed" {
		return true
	}
	return strings.Contains(strings.ToLower(s.SkipReason), "verification failed")
}

// RetryableFailure is the exported form used by orchestration to preserve the
// original boundary baseline while a failed step can still be retried.
func (s *StepBoundary) RetryableFailure() bool { return s.retryableFailure() }

func completionFailed(status string) bool {
	lower := strings.ToLower(strings.TrimSpace(status))
	return strings.Contains(lower, "fail") || strings.Contains(lower, "error")
}

// StepVerificationFailures returns reported test names whose latest result in
// this step's observed window failed, plus an explicit failed completion
// status. A later pass for the same test clears the earlier failure.
func (r *Run) StepVerificationFailures(step *StepBoundary) []string {
	if r == nil || step == nil {
		return nil
	}
	start := step.StartedAt
	if start.IsZero() {
		for i := range r.Steps {
			if &r.Steps[i] != step {
				continue
			}
			if i > 0 {
				start = r.Steps[i-1].CompletedAt
				if start.IsZero() {
					start = r.Steps[i-1].StartedAt
				}
			}
			break
		}
	}
	if start.IsZero() {
		start = r.StartedAt
	}
	if start.IsZero() {
		start = r.CreatedAt
	}
	end := step.CompletedAt
	if end.IsZero() {
		end = r.UpdatedAt
	}
	if end.IsZero() {
		end = time.Now().UTC()
	}
	latest := map[string]bool{}
	for _, t := range r.Tests {
		if !start.IsZero() && t.Time.Before(start) {
			continue
		}
		if !t.Time.IsZero() && t.Time.After(end) {
			continue
		}
		name := strings.TrimSpace(t.Name)
		if name == "" {
			name = "test command"
		}
		lower := strings.ToLower(t.Status)
		latest[name] = strings.Contains(lower, "fail") || strings.Contains(lower, "error")
	}
	var out []string
	for _, name := range sortedKeys(latest) {
		if latest[name] {
			out = append(out, name)
		}
	}
	if step.VerificationFailed {
		out = appendUniqueStrings(out, "step completion reported failure")
	}
	return out
}

// IsModelTurn reports whether a step event is an executor model turn (for
// example OpenCode step_start/step_finish) rather than a planned implementation
// step boundary. It must never be treated as completion of a planned step.
func IsModelTurn(e event.Event) bool {
	if e.Data == nil {
		return false
	}
	kind, _ := e.Data["kind"].(string)
	return kind == "model_turn"
}

// StepIndexFromEvent extracts a 1-based planned step index from event Data.
// It returns explicit=true only for a well-formed positive integer index.
// malformed is true when an "index" key is present but unusable (zero,
// negative, fractional, non-numeric, or nil); callers must not confuse that
// with an implicit boundary that omitted the key entirely.
func StepIndexFromEvent(e event.Event) (idx int, explicit bool, malformed bool) {
	if e.Data == nil {
		return 0, false, false
	}
	v, ok := e.Data["index"]
	if !ok {
		return 0, false, false
	}
	n, ok := stepIndexValue(v)
	if !ok || n <= 0 {
		return 0, false, true
	}
	return n, true, false
}

func stepIndexValue(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int8:
		return int(n), true
	case int16:
		return int(n), true
	case int32:
		return int(n), true
	case int64:
		if int64(int(n)) != n {
			return 0, false
		}
		return int(n), true
	case uint:
		if uint64(int(n)) != uint64(n) {
			return 0, false
		}
		return int(n), true
	case uint8:
		return int(n), true
	case uint16:
		return int(n), true
	case uint32:
		if uint32(int(n)) != n {
			return 0, false
		}
		return int(n), true
	case uint64:
		if uint64(int(n)) != n {
			return 0, false
		}
		return int(n), true
	case float32:
		f := float64(n)
		if f != float64(int64(f)) {
			return 0, false
		}
		return int(f), true
	case float64:
		if n != float64(int64(n)) {
			return 0, false
		}
		return int(n), true
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return 0, false
		}
		parsed, err := strconv.Atoi(s)
		if err != nil {
			return 0, false
		}
		return parsed, true
	case interface{ String() string }:
		// json.Number and similar numeric wrappers.
		s := strings.TrimSpace(n.String())
		if s == "" {
			return 0, false
		}
		parsed, err := strconv.Atoi(s)
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

func stepLabelFromEvent(e event.Event) string {
	if label := strings.TrimSpace(stringData(e.Data, "label")); label != "" {
		return label
	}
	if e.Data != nil {
		if kind, _ := e.Data["kind"].(string); kind == "planned_step" {
			// Executor marker events carry generic transport text; the planned
			// brief step label (when available) is more meaningful and stable.
			return ""
		}
	}
	label := strings.TrimSpace(e.Name)
	if label == "" || label == "step" {
		label = strings.TrimSpace(e.Text)
	}
	return label
}

// stepLabelForEvent resolves a human-readable label for an explicit boundary,
// falling back to the approved brief's step label when the event carries only
// synthetic marker metadata.
func (r *Run) stepLabelForEvent(e event.Event, idx int, explicit bool) string {
	label := stepLabelFromEvent(e)
	if label == "" && explicit && r != nil && r.Brief != nil && idx >= 1 && idx <= len(r.Brief.Steps) {
		label = strings.TrimSpace(r.Brief.Steps[idx-1])
	}
	return label
}

func (r *Run) stepByIndex(idx int) *StepBoundary {
	for i := range r.Steps {
		if r.Steps[i].Index == idx {
			return &r.Steps[i]
		}
	}
	return nil
}

func (r *Run) nextStepIndex() int {
	// Avoid colliding with an explicit index that was observed out of order.
	used := make(map[int]bool, len(r.Steps))
	maxIdx := 0
	for _, s := range r.Steps {
		used[s.Index] = true
		if s.Index > maxIdx {
			maxIdx = s.Index
		}
	}
	for i := 1; i <= len(r.Steps)+1 || i <= maxIdx+1; i++ {
		if !used[i] {
			return i
		}
	}
	return len(r.Steps) + 1
}

// StepByIndex returns the observed boundary for an explicit index.
func (r *Run) StepByIndex(idx int) *StepBoundary { return r.stepByIndex(idx) }

// agentAction summarizes the most recent meaningful observed action for an
// agent. It never invents reasoning or progress.
func agentAction(e event.Event) string {
	text := strings.TrimSpace(e.Text)
	if text == "" {
		text = strings.TrimSpace(e.Name)
	}
	switch e.Type {
	case event.AgentStarted:
		if text == "" {
			return "started"
		}
		if !strings.HasPrefix(text, "background job waiting") {
			return "started: " + text
		}
		return text
	case event.ToolStarted, event.ToolCompleted, event.ToolFailed:
		name := strings.TrimSpace(e.Name)
		if name == "" {
			name = "tool"
		}
		if text == "" || text == name {
			return name
		}
		return text
	case event.Text:
		if text != "" {
			return "reported: " + text
		}
	case event.Error:
		if text != "" {
			return "error: " + text
		}
	case event.Retry:
		if text != "" {
			return text
		}
	case event.PermissionAsked, event.PermissionReplied:
		if text != "" {
			return text
		}
	case event.AgentCompleted:
		switch e.Status {
		case "failed", "error":
			if text != "" {
				return "failed: " + text
			}
			return "failed"
		case "inactive", "background":
			return "inactive"
		default:
			if text != "" {
				return "completed: " + text
			}
			return "completed"
		}
	case event.BackgroundWait:
		if text != "" {
			return text
		}
		return "waiting"
	}
	return ""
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
		if a, ok := r.Agents[r.RootAgentID]; ok && a != nil {
			a.EndedAt = now
			a.LastActivityAt = now
			a.Blocker = ""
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
	for id, a := range r.Agents {
		if a == nil || id == r.RootAgentID {
			continue
		}
		if a.Status == AgentActive || a.Status == AgentWaiting || a.Status == "" {
			// Any child or background job still marked live/waiting when the
			// run ends is no longer live. Preserve done/failed observations
			// (including a failed background job).
			a.Status = AgentInactive
			if a.EndedAt.IsZero() || now.After(a.EndedAt) {
				a.EndedAt = now
			}
			a.LastActivityAt = now
		}
		a.Blocker = ""
	}
	for i := range r.ApprovalWaits {
		if r.ApprovalWaits[i].Status == "waiting" {
			r.ApprovalWaits[i].Status = "unresolved"
			r.ApprovalWaits[i].ResolvedAt = now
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

// CurrentStep returns the newest step boundary, or nil when no step was
// observed yet.
func (r *Run) CurrentStep() *StepBoundary {
	if len(r.Steps) == 0 {
		return nil
	}
	return &r.Steps[len(r.Steps)-1]
}

// BuildSummary computes the persisted end-of-run digest. It reports only
// observed facts: reported tests stay labelled reported, Git commits/files are
// labelled verified, and unresolved failures/steps stay in Remaining.
func (r *Run) BuildSummary(now time.Time) *RunSummary {
	s := &RunSummary{
		Status:        string(r.Status),
		GeneratedAt:   now,
		TestsReported: len(r.Tests),
	}
	s.Elapsed = summaryElapsed(r, now)
	observedPaths := 0
	for _, f := range r.ChangedFiles {
		if f.Status != "cleaned" || f.Committed {
			observedPaths++
		}
	}
	s.ChangedFiles = observedPaths
	for _, c := range r.Commits {
		label := strings.TrimSpace(c.Hash + " " + c.Subject)
		if label != "" {
			s.Commits = append(s.Commits, label)
		}
	}
	for _, f := range r.ChangedFiles {
		if f.Status == "cleaned" || committedPath(f, r.Commits) {
			continue
		}
		s.Uncommitted = append(s.Uncommitted, f.Path)
	}
	for _, a := range r.AgentList() {
		if a.Status == AgentFailed {
			s.FailedAgents++
		}
	}
	failedTests := map[string]bool{}
	for _, t := range r.Tests {
		status := strings.ToLower(t.Status)
		label := strings.TrimSpace(t.Name + " — " + t.Status)
		if !strings.Contains(status, "pass") && !strings.Contains(status, "fail") {
			s.Remaining = append(s.Remaining, "test result reported without pass/fail: "+t.Name)
		}
		if strings.Contains(status, "pass") {
			s.TestsPassed++
			delete(failedTests, t.Name)
		} else if strings.Contains(status, "fail") {
			s.TestsFailed++
			failedTests[t.Name] = true
		}
		if !strings.Contains(status, "reported") {
			label += " (reported)"
		}
		if label != "" {
			s.TestResults = append(s.TestResults, label)
		}
	}
	// Git-verified paths with the commit hash that covers each path when one
	// is known. Hashes come from observed commit records only; legacy records
	// without per-path hashes fall back to their step boundary commit.
	pathHash := map[string]string{}
	for _, step := range r.Steps {
		if step.Commit == "" {
			continue
		}
		for _, f := range step.ChangedFiles {
			if f.Committed {
				pathHash[f.Path] = step.Commit
			}
		}
	}
	for _, f := range r.ChangedFiles {
		if f.Status == "" && f.Path == "" {
			continue
		}
		label := strings.TrimSpace(f.Path)
		if f.Status != "" {
			label += " [" + f.Status + "]"
		}
		if f.Preexisting {
			label += " · pre-existing"
		}
		switch {
		case f.Committed:
			hash := strings.TrimSpace(f.CommitHash)
			if hash == "" {
				hash = pathHash[f.Path]
			}
			if hash != "" {
				label += " · commit " + hash
			} else {
				label += " · committed"
			}
		case f.Status == "cleaned":
			label += " · cleaned"
		default:
			label += " · uncommitted"
		}
		s.GitPaths = append(s.GitPaths, label)
	}
	hasExplicitStep := false
	for _, step := range r.Steps {
		label := strings.TrimSpace(step.Label)
		if label == "" {
			label = fmt.Sprintf("step %d", step.Index)
		}
		if step.Explicit {
			hasExplicitStep = true
		}
		if step.Status == "completed" {
			s.Completed = append(s.Completed, "step completed: "+label)
		} else {
			s.Remaining = append(s.Remaining, "step not observed complete: "+label)
		}
		if step.SkipReason != "" && !allSkippedPathsCommitted(step.SkippedPaths, r.ChangedFiles) {
			s.Remaining = append(s.Remaining, "step evidence skipped ("+label+"): "+step.SkipReason)
		}
		for _, p := range step.SkippedPaths {
			if !pathCommitted(p, r.ChangedFiles) {
				s.Uncommitted = appendUniqueStrings(s.Uncommitted, p)
			}
		}
		if step.Source == "auto-commit failed" && step.SkipReason == "" {
			s.Remaining = append(s.Remaining, "step auto-commit failed ("+label+")")
		}
	}
	if !hasExplicitStep && r.Status == StatusCompleted {
		s.Completed = append(s.Completed, "run completed (no explicit step boundaries reported)")
	}
	if r.ModelTurns > 0 {
		s.Evidence = append(s.Evidence, fmt.Sprintf("%d model turn(s) observed (not planned step completion)", r.ModelTurns))
	}
	for _, name := range sortedKeys(failedTests) {
		msg := "reported test failing: " + name
		s.Remaining = append(s.Remaining, msg)
		s.Failed = appendUniqueStrings(s.Failed, msg)
	}
	if s.FailedAgents > 0 {
		for _, a := range r.AgentList() {
			if a.Status == AgentFailed {
				msg := a.Name + " failed"
				if a.Error != "" {
					msg += ": " + a.Error
				}
				s.Remaining = append(s.Remaining, msg)
				s.Failed = appendUniqueStrings(s.Failed, msg)
			}
		}
	}
	blockedAgents := map[string]bool{}
	for _, a := range r.AgentList() {
		if a == nil || a.Status == AgentFailed {
			continue
		}
		if blocker := r.BlockerFor(a.ID); blocker != "" {
			msg := a.Name + " blocked: " + blocker
			s.Blocked = appendUniqueStrings(s.Blocked, msg)
			blockedAgents[a.ID] = true
		}
	}
	for _, w := range r.OpenApprovalWaits() {
		if w.AgentID != "" && blockedAgents[w.AgentID] {
			// The agent blocker already describes this approval wait.
			continue
		}
		msg := "approval waiting"
		if w.AgentID != "" {
			msg += " for " + w.AgentID
		}
		if w.Text != "" {
			msg += ": " + w.Text
		}
		s.Blocked = appendUniqueStrings(s.Blocked, msg)
	}
	if r.PermissionDenied {
		s.Blocked = appendUniqueStrings(s.Blocked, "permission requests were auto-rejected")
	}
	if r.Status != StatusCompleted && r.Status != "" {
		s.Remaining = append(s.Remaining, "run status: "+string(r.Status))
		if r.Error != "" {
			s.Remaining = append(s.Remaining, "error: "+r.Error)
		}
		if r.Status == StatusFailed || r.Status == StatusIncomplete {
			msg := "run " + string(r.Status)
			if r.Error != "" {
				msg += ": " + r.Error
			}
			s.Failed = appendUniqueStrings(s.Failed, msg)
		}
	}
	if r.Status == StatusCompleted && r.Error != "" {
		s.Remaining = append(s.Remaining, "run error: "+r.Error)
	}
	if r.GitEvidenceError != "" {
		s.Remaining = append(s.Remaining, "Git evidence error: "+r.GitEvidenceError)
	}
	if r.StepSkipNote != "" {
		s.Evidence = append(s.Evidence, r.StepSkipNote)
	}
	for _, p := range r.SkippedPaths {
		if !pathCommitted(p, r.ChangedFiles) {
			s.Uncommitted = appendUniqueStrings(s.Uncommitted, p)
		}
	}
	if len(s.Commits) > 0 {
		s.Completed = append(s.Completed, fmt.Sprintf("%d Git-verified commit(s)", len(s.Commits)))
	}
	if s.ChangedFiles > 0 {
		s.Completed = append(s.Completed, fmt.Sprintf("%d Git-verified changed path(s)", s.ChangedFiles))
	}
	if len(r.Tests) > 0 {
		s.Completed = append(s.Completed, fmt.Sprintf("%d reported test result(s)", len(r.Tests)))
	}
	if r.Usage.Known() {
		s.Evidence = append(s.Evidence, "streamed usage reported by "+orUnknown(r.Usage.Source))
	} else {
		s.Evidence = append(s.Evidence, "streamed usage: tokens/cost unknown (provider supplied none)")
	}
	if r.SessionUsage != nil && r.SessionUsage.Known() {
		src := strings.TrimSpace(r.SessionSource)
		if src == "" {
			src = "session"
		}
		s.Evidence = append(s.Evidence, "session usage reported by "+src+" (separate from streamed usage, not double counted)")
	}
	if r.Demo {
		s.Evidence = append(s.Evidence, "offline demo evidence is synthetic; Git verification skipped")
	} else {
		s.Evidence = append(s.Evidence, "commits and changed files are Git-verified; tests are reported")
	}
	if r.PermissionDenied {
		s.Remaining = append(s.Remaining, "permission requests were auto-rejected")
	}
	if r.Status == StatusCompleted && len(s.Remaining) == 0 {
		s.Headline = "Run completed with no observed failures"
	} else if r.Status == StatusCompleted {
		s.Headline = fmt.Sprintf("Run completed with %d remaining item(s)", len(s.Remaining))
	} else {
		msg := "Run " + string(r.Status)
		if r.Error != "" {
			msg += ": " + r.Error
		}
		s.Headline = msg
	}
	r.Requirements = r.BuildRequirements()
	if coverage, summary := RequirementCoverage(r.Requirements); len(coverage) > 0 {
		s.Requirements = coverage
		s.RequirementCoverage = summary
	}
	if cls, ok := classifyRunFailure(r, s); ok {
		s.RecoveryCategory = cls.Category
		s.Recovery = cls.Format()
		s.RecoverySteps = cls.NextSteps
		s.SafeRetry = cls.RetryAdvice
	}
	s.Usage = summaryUsage(r)
	s.NextActions = summaryNextActions(r, s)
	s.Outcome = summaryOutcome(r, s)
	return s
}

// summaryUsage renders a concise token/cost line for the persisted outcome.
// Unknown provider figures stay explicitly unknown instead of reading as zero.
func summaryUsage(r *Run) string {
	if r == nil {
		return "tokens unknown · cost unknown (provider supplied none)"
	}
	parts := make([]string, 0, 4)
	if r.Usage.Known() {
		if total := r.Usage.TokenTotal(); total != nil {
			parts = append(parts, fmt.Sprintf("tokens %d", *total))
		} else {
			parts = append(parts, "tokens unknown")
		}
		if r.Usage.CostUSD != nil {
			parts = append(parts, fmt.Sprintf("$%.4f", *r.Usage.CostUSD))
		}
		if src := strings.TrimSpace(r.Usage.Source); src != "" {
			parts = append(parts, "source "+src)
		}
	} else {
		parts = append(parts, "tokens unknown · cost unknown (provider supplied none)")
	}
	if r.SessionUsage != nil && r.SessionUsage.Known() {
		src := strings.TrimSpace(r.SessionSource)
		if src == "" {
			src = "session"
		}
		if total := r.SessionUsage.TokenTotal(); total != nil {
			parts = append(parts, fmt.Sprintf("session tokens %d (%s, separate)", *total, src))
		} else if r.SessionUsage.CostUSD != nil {
			parts = append(parts, fmt.Sprintf("session cost $%.4f (%s, separate)", *r.SessionUsage.CostUSD, src))
		}
	}
	return strings.Join(parts, " · ")
}

// summaryNextActions derives concrete, status-aware next steps. These are
// persisted with the summary so failure/cancel outcomes are never silent.
// classifyRunFailure gathers observed failure text and classifies it. A clean
// completed run has no recovery classification.
func classifyRunFailure(r *Run, s *RunSummary) (recovery.Classification, bool) {
	if r == nil || s == nil {
		return recovery.Classification{}, false
	}
	var parts []string
	if strings.TrimSpace(r.Error) != "" {
		parts = append(parts, r.Error)
	}
	if strings.TrimSpace(r.StderrTail) != "" {
		parts = append(parts, r.StderrTail)
	}
	for _, a := range r.AgentList() {
		if a != nil && a.Status == AgentFailed && strings.TrimSpace(a.Error) != "" {
			parts = append(parts, a.Error)
		}
	}
	for _, t := range r.Tests {
		if strings.Contains(strings.ToLower(t.Status), "fail") {
			parts = append(parts, t.Name+" "+t.Detail)
		}
	}
	if len(parts) == 0 && r.Status == StatusCompleted {
		return recovery.Classification{}, false
	}
	if len(parts) == 0 && r.PermissionDenied {
		parts = append(parts, "permission request auto-rejected")
	}
	if len(parts) == 0 && len(s.Failed) > 0 {
		parts = append(parts, s.Failed[0])
	}
	if len(parts) == 0 && len(s.Remaining) > 0 && r.Status != StatusCompleted {
		parts = append(parts, s.Remaining[0])
	}
	if len(parts) == 0 {
		return recovery.Classification{}, false
	}
	cls := recovery.Classify(strings.Join(parts, "\n"))
	if cls.Category == recovery.CategoryUnknown && r.Status == StatusCompleted {
		return recovery.Classification{}, false
	}
	return cls, true
}

func summaryNextActions(r *Run, s *RunSummary) []string {
	if r == nil || s == nil {
		return nil
	}
	var out []string
	add := func(msg string) {
		for _, existing := range out {
			if existing == msg {
				return
			}
		}
		out = append(out, msg)
	}
	if r.Status != StatusCompleted {
		if r.Status == StatusCancelled {
			add("review the stop point, then retry or steer with a follow-up")
		} else {
			add("review the error, then resume or steer with a follow-up")
		}
	}
	for _, step := range s.RecoverySteps {
		add(step)
	}
	for _, rem := range s.Remaining {
		if strings.HasPrefix(rem, "reported test failing:") {
			add("fix reported failing tests and re-run validation")
			break
		}
	}
	if len(s.Uncommitted) > 0 {
		add("review and commit uncommitted working-tree changes")
	}
	if r.PermissionDenied {
		add("enable permissions=auto or approve tool requests")
	}
	if r.GitEvidenceError != "" {
		add("verify Git evidence manually")
	}
	if r.Status == StatusCompleted && len(s.Remaining) > 0 {
		if strings.HasPrefix(s.Remaining[0], "step not observed complete:") {
			add("complete remaining planned steps and verify")
		} else {
			add("review remaining / unresolved items")
		}
	}
	if r.Status == StatusCompleted && len(s.Remaining) == 0 && len(s.Uncommitted) == 0 {
		add("review the diff and close out")
	}
	if len(out) == 0 {
		add("review the run summary")
	}
	if len(out) > 4 {
		out = out[:4]
	}
	return out
}

func summaryOutcome(r *Run, s *RunSummary) string {
	status := string(r.Status)
	if status == "" {
		status = "unknown"
	}
	tokens := "tokens unknown"
	if r.Usage.TokensKnown() {
		if total := r.Usage.TokenTotal(); total != nil {
			tokens = fmt.Sprintf("tokens %d", *total)
		}
	}
	if r.Usage.CostUSD != nil {
		tokens += fmt.Sprintf(" cost $%.4f", *r.Usage.CostUSD)
	}
	next := "(none)"
	if len(s.NextActions) > 0 {
		next = strings.Join(s.NextActions, "; ")
	}
	elapsed := s.Elapsed
	if elapsed == "" {
		elapsed = "unknown"
	}
	return fmt.Sprintf("%s · time %s · changed %d · tests %d reported (%d pass, %d fail) · commits %d · completed %d · remaining %d · failed %d · blocked %d · %s · next: %s",
		status, elapsed, s.ChangedFiles, s.TestsReported, s.TestsPassed, s.TestsFailed, len(s.Commits), len(s.Completed), len(s.Remaining), len(s.Failed), len(s.Blocked), tokens, next)
}

// summaryElapsed reports observed wall time from run start to end. Unknown or
// missing timestamps stay explicit instead of reading as zero.
func summaryElapsed(r *Run, now time.Time) string {
	if r == nil {
		return "unknown"
	}
	start := r.StartedAt
	if start.IsZero() {
		start = r.CreatedAt
	}
	if start.IsZero() {
		return "unknown"
	}
	end := r.EndedAt
	if end.IsZero() {
		switch r.Status {
		case StatusCompleted, StatusFailed, StatusCancelled, StatusIncomplete:
			// Legacy terminal journals may lack EndedAt; use the last persisted
			// update instead of letting elapsed time grow on every view.
			if r.UpdatedAt.IsZero() {
				return "unknown"
			}
			end = r.UpdatedAt
		default:
			end = now
		}
	}
	d := end.Sub(start)
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		return "<1s"
	}
	return d.Round(time.Second).String()
}

func appendUniqueStrings(dst []string, items ...string) []string {
	seen := make(map[string]bool, len(dst))
	for _, d := range dst {
		seen[d] = true
	}
	for _, it := range items {
		if it == "" || seen[it] {
			continue
		}
		seen[it] = true
		dst = append(dst, it)
	}
	return dst
}

func committedPath(f FileChange, commits []Commit) bool {
	// Changed files stay visible as evidence even after an auto-commit; the
	// Committed flag records that PromptHelm committed this path.
	return f.Committed || f.Status == "committed"
}

func pathCommitted(path string, files []FileChange) bool {
	for _, f := range files {
		if f.Path == path {
			return committedPath(f, nil)
		}
	}
	return false
}

func allSkippedPathsCommitted(paths []string, files []FileChange) bool {
	if len(paths) == 0 {
		return false
	}
	for _, p := range paths {
		if !pathCommitted(p, files) {
			return false
		}
	}
	return true
}

func orUnknown(s string) string {
	if strings.TrimSpace(s) == "" {
		return "provider (source unknown)"
	}
	return s
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// agentOrderTime is the observed activity timestamp used to order agents:
// last activity when known, otherwise the start time. Zero means unknown.
func agentOrderTime(a *Agent) time.Time {
	if a == nil {
		return time.Time{}
	}
	if !a.LastActivityAt.IsZero() {
		return a.LastActivityAt
	}
	return a.StartedAt
}

// AgentList returns agents in stable chronological activity order: oldest
// observed activity first and newest activity last, matching the documented
// observed-tree order. Equal timestamps fall back to start/end times, then
// stable identity fields. Map keys are sorted first so map iteration order can
// never leak into the result even when two agents tie on every field.
func (r *Run) AgentList() []*Agent {
	keys := make([]string, 0, len(r.Agents))
	for id, a := range r.Agents {
		if a != nil {
			keys = append(keys, id)
		}
	}
	sort.Strings(keys)
	out := make([]*Agent, 0, len(keys))
	for _, id := range keys {
		out = append(out, r.Agents[id])
	}
	sort.SliceStable(out, func(i, j int) bool {
		ai, aj := out[i], out[j]
		ti, tj := agentOrderTime(ai), agentOrderTime(aj)
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		if !ai.StartedAt.Equal(aj.StartedAt) {
			return ai.StartedAt.Before(aj.StartedAt)
		}
		if !ai.EndedAt.Equal(aj.EndedAt) {
			return ai.EndedAt.Before(aj.EndedAt)
		}
		if ai.ID != aj.ID {
			return ai.ID < aj.ID
		}
		if ai.ParentID != aj.ParentID {
			return ai.ParentID < aj.ParentID
		}
		if ai.Name != aj.Name {
			return ai.Name < aj.Name
		}
		if ai.Role != aj.Role {
			return ai.Role < aj.Role
		}
		return ai.Status < aj.Status
	})
	return out
}

// IsDelegatedSubagent reports whether a is a delegated child specialist.
func (a *Agent) IsDelegatedSubagent() bool {
	return a != nil && a.Role == "subagent"
}

// ActiveDelegatedSubagents returns delegated subagents that have started and
// have not yet reported a terminal done/failed/inactive outcome.
func (r *Run) ActiveDelegatedSubagents() []*Agent {
	var out []*Agent
	for _, a := range r.AgentList() {
		if !a.IsDelegatedSubagent() {
			continue
		}
		switch a.Status {
		case AgentActive, AgentWaiting, "":
			out = append(out, a)
		}
	}
	return out
}

// FailedDelegatedSubagents returns delegated subagents that explicitly failed.
func (r *Run) FailedDelegatedSubagents() []*Agent {
	var out []*Agent
	for _, a := range r.AgentList() {
		if a.IsDelegatedSubagent() && a.Status == AgentFailed {
			out = append(out, a)
		}
	}
	return out
}

// FailActiveDelegatedSubagents explicitly fails any delegated subagent still
// active or waiting when a run ends without a terminal child event. It returns
// the number of agents marked failed so callers can surface the condition.
func (r *Run) FailActiveDelegatedSubagents(now time.Time, reason string) int {
	active := r.ActiveDelegatedSubagents()
	for _, a := range active {
		name := a.Name
		if strings.TrimSpace(name) == "" {
			name = a.ID
		}
		r.recordDelegationFailureForStep(a.StepIndex, name)
		a.Status = AgentFailed
		if strings.TrimSpace(reason) != "" && a.Error == "" {
			a.Error = reason
		}
		a.Blocker = ""
		if a.EndedAt.IsZero() || now.After(a.EndedAt) {
			a.EndedAt = now
		}
		if a.LastActivityAt.IsZero() || now.After(a.LastActivityAt) {
			a.LastActivityAt = now
		}
	}
	if len(active) > 0 {
		r.UpdatedAt = now
	}
	return len(active)
}

// RecordDelegationFailure attaches a failed delegated subagent to the current
// stage boundary (the newest incomplete or unfinalized boundary, else the
// newest boundary). It is idempotent per display name.
func (r *Run) RecordDelegationFailure(name string) {
	name = strings.TrimSpace(name)
	if r == nil || name == "" || len(r.Steps) == 0 {
		return
	}
	idx := -1
	for i := len(r.Steps) - 1; i >= 0; i-- {
		if r.Steps[i].Status != "completed" || r.Steps[i].FinalizedAt.IsZero() {
			idx = i
			break
		}
	}
	if idx < 0 {
		idx = len(r.Steps) - 1
	}
	r.addDelegationFailureAt(idx, name)
}

// recordDelegationFailureForStep prefers the boundary recorded when the child
// started and falls back to the currently active boundary.
func (r *Run) recordDelegationFailureForStep(stepIndex int, name string) {
	if r == nil || strings.TrimSpace(name) == "" {
		return
	}
	name = strings.TrimSpace(name)
	if stepIndex > 0 {
		for i := range r.Steps {
			if r.Steps[i].Index == stepIndex {
				r.addDelegationFailureAt(i, name)
				return
			}
		}
	}
	r.RecordDelegationFailure(name)
}

func (r *Run) addDelegationFailureAt(idx int, name string) {
	if r == nil || idx < 0 || idx >= len(r.Steps) || name == "" {
		return
	}
	for _, existing := range r.Steps[idx].DelegationFailures {
		if existing == name {
			return
		}
	}
	r.Steps[idx].DelegationFailures = append(r.Steps[idx].DelegationFailures, name)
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

// AgentTree returns all observed agents as a deterministic parent/child
// forest. Missing parents, self-parenting, and cycles are tolerated: orphaned
// or cyclic nodes are promoted to roots in stable order so every agent appears
// exactly once.
func (r *Run) AgentTree() []AgentTreeNode {
	list := r.AgentList()
	if len(list) == 0 {
		return nil
	}
	idx := make(map[string]*Agent, len(list))
	for _, a := range list {
		idx[a.ID] = a
	}
	children := make(map[string][]*Agent, len(list))
	rootCandidates := make([]*Agent, 0, len(list))
	for _, a := range list {
		parent := a.ParentID
		if parent == "" || parent == a.ID {
			rootCandidates = append(rootCandidates, a)
			continue
		}
		if _, ok := idx[parent]; !ok {
			// Missing parent: surface the agent at the top level rather than
			// dropping it from the tree.
			rootCandidates = append(rootCandidates, a)
			continue
		}
		children[parent] = append(children[parent], a)
	}
	// Put the run's root agent first when present, then stable AgentList order.
	orderedRoots := make([]*Agent, 0, len(list))
	if root := idx[r.RootAgentID]; root != nil {
		orderedRoots = append(orderedRoots, root)
	}
	for _, a := range rootCandidates {
		if a.ID == r.RootAgentID {
			continue
		}
		orderedRoots = append(orderedRoots, a)
	}
	visited := make(map[string]bool, len(list))
	var out []AgentTreeNode
	var walk func(a *Agent, depth int)
	walk = func(a *Agent, depth int) {
		if a == nil || visited[a.ID] {
			return
		}
		visited[a.ID] = true
		out = append(out, AgentTreeNode{Agent: a, Depth: depth})
		for _, child := range children[a.ID] {
			walk(child, depth+1)
		}
	}
	for _, root := range orderedRoots {
		walk(root, 0)
	}
	// Any remaining nodes participate in a parent cycle (no path from a root).
	// Promote each unvisited node deterministically.
	for _, a := range list {
		if !visited[a.ID] {
			walk(a, 0)
		}
	}
	return out
}

// AgentCounts summarizes agent statuses from the same set rendered in the
// tree. Live/waiting/done/failed are mutually exclusive.
func (r *Run) AgentCounts() AgentCounts {
	var c AgentCounts
	for _, a := range r.AgentList() {
		c.Total++
		switch a.Status {
		case AgentActive:
			c.Live++
		case AgentWaiting:
			c.Waiting++
		case AgentDone:
			c.Done++
		case AgentFailed:
			c.Failed++
		default:
			c.Inactive++
		}
	}
	return c
}

// closeApprovalWaitsForAgent marks pending approval waits for an agent that
// already reached a terminal state as unresolved, so a missing reply event does
// not leave a stale open approval wait or blocker.
func (r *Run) closeApprovalWaitsForAgent(agentID string, at time.Time) {
	if agentID == "" {
		return
	}
	for i := range r.ApprovalWaits {
		w := &r.ApprovalWaits[i]
		if w.Status == "waiting" && w.AgentID == agentID {
			w.Status = "unresolved"
			w.ResolvedAt = at
		}
	}
}

// syncApprovalBlocker updates an agent's approval blocker from the observed
// approval waits. It only clears the blocker and reactivates a waiting agent
// when no other request for that agent is still open.
func (r *Run) syncApprovalBlocker(agentID string) {
	if agentID == "" {
		return
	}
	a := r.Agents[agentID]
	if a == nil {
		return
	}
	open := false
	for _, w := range r.ApprovalWaits {
		if w.Status != "waiting" {
			continue
		}
		if w.AgentID == agentID || (w.AgentID == "" && a.Status == AgentWaiting) {
			open = true
			break
		}
	}
	if open {
		a.Blocker = "waiting for approval"
		return
	}
	if a.Blocker == "waiting for approval" {
		a.Blocker = ""
	}
	if a.Status == AgentWaiting {
		if a.Role == "background" {
			if a.Blocker == "" {
				a.Blocker = "background job waiting"
			}
		} else if a.EndedAt.IsZero() {
			a.Status = AgentActive
		}
	}
}

// OpenApprovalWaits returns approval waits that are still waiting for a reply.
func (r *Run) OpenApprovalWaits() []ApprovalWait {
	var out []ApprovalWait
	for _, w := range r.ApprovalWaits {
		if w.Status == "waiting" {
			out = append(out, w)
		}
	}
	return out
}

// BlockerFor returns a human-readable blocker for an agent, or "" when the
// agent is not blocked. It only uses observed state (never guesses progress).
func (r *Run) BlockerFor(agentID string) string {
	a := r.Agents[agentID]
	for _, w := range r.ApprovalWaits {
		if w.Status == "waiting" && (w.AgentID == agentID || (w.AgentID == "" && a != nil && a.Status == AgentWaiting)) {
			return "waiting for approval"
		}
	}
	if a == nil {
		return ""
	}
	if a.Blocker != "" {
		return a.Blocker
	}
	if a.Role == "background" && a.Status == AgentWaiting {
		return "background job waiting"
	}
	if a.Status == AgentWaiting {
		return "waiting"
	}
	if a.Status == AgentFailed {
		if a.Error != "" {
			return a.Error
		}
		return "failed"
	}
	return ""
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
		return e.Type == event.Error || e.Type == event.ToolFailed || e.Type == event.RunFailed || e.Type == event.Retry ||
			(e.Type == event.TestResult && strings.Contains(strings.ToLower(e.Status), "fail"))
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
