// Package storage persists validated preferences and bounded run journals
// atomically with restrictive permissions.
package storage

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/state"
)

// Paths resolves configuration and data directories. Environment overrides
// (PROMPTHELM_CONFIG_DIR, PROMPTHELM_DATA_DIR, XDG_*) make tests hermetic.
type Paths struct {
	ConfigDir string
	DataDir   string
}

// ResolvePaths computes app directories from the environment.
func ResolvePaths() Paths {
	home, _ := os.UserHomeDir()
	cfg := os.Getenv("PROMPTHELM_CONFIG_DIR")
	if cfg == "" {
		if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
			cfg = filepath.Join(x, "prompthelm")
		} else {
			cfg = filepath.Join(home, ".config", "prompthelm")
		}
	}
	data := os.Getenv("PROMPTHELM_DATA_DIR")
	if data == "" {
		if x := os.Getenv("XDG_DATA_HOME"); x != "" {
			data = filepath.Join(x, "prompthelm")
		} else {
			data = filepath.Join(home, ".local", "share", "prompthelm")
		}
	}
	return Paths{ConfigDir: cfg, DataDir: data}
}

// AtomicWriteFile writes data to a temporary file in the same directory with
// the requested mode, fsyncs, and renames it into place.
func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// Retention bounds persisted run history and disk growth.
type Retention struct {
	MaxRuns   int
	MaxEvents int
	MaxDiskMB int
	KeepID    string
}

// Store manages run journals under DataDir.
type Store struct {
	DataDir string
}

// NewStore creates a store rooted at dataDir.
func NewStore(dataDir string) *Store { return &Store{DataDir: dataDir} }

func (s *Store) runsDir() string        { return filepath.Join(s.DataDir, "runs") }
func (s *Store) transcriptsDir() string { return filepath.Join(s.DataDir, "transcripts") }

// NewRunID returns a sortable, unique run identifier.
func NewRunID(now time.Time) string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return fmt.Sprintf("r-%s-%s", now.UTC().Format("20060102-150405"), hex.EncodeToString(b))
}

func validRunID(id string) bool {
	return id != "" && !strings.ContainsAny(id, `/\`) && !strings.Contains(id, "..")
}

func cleanValue(v any) any {
	switch x := v.(type) {
	case string:
		return redact.Clean(x)
	case []any:
		arr := make([]any, len(x))
		for i, item := range x {
			arr[i] = cleanValue(item)
		}
		return arr
	case []string:
		arr := make([]string, len(x))
		for i, item := range x {
			arr[i] = redact.Clean(item)
		}
		return arr
	case map[string]any:
		return cleanMap(x)
	case map[string]string:
		out := make(map[string]string, len(x))
		for k, item := range x {
			out[redact.SanitizeLine(k)] = redact.Clean(item)
		}
		return out
	default:
		return v
	}
}

func cleanMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[redact.SanitizeLine(k)] = cleanValue(v)
	}
	return out
}

func cleanStringSlice(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	for i, v := range in {
		out[i] = redact.Clean(v)
	}
	return out
}

func validContentHash(hash string) bool {
	if len(hash) != 20 {
		return false
	}
	for _, r := range hash {
		if !(r >= '0' && r <= '9') && !(r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

func cleanCommits(in []state.Commit) []state.Commit {
	if in == nil {
		return nil
	}
	out := make([]state.Commit, len(in))
	for i, c := range in {
		c.Hash = redact.SanitizeLine(c.Hash)
		c.Subject = redact.SanitizeLine(c.Subject)
		c.Source = redact.SanitizeLine(c.Source)
		c.Trigger = redact.SanitizeLine(c.Trigger)
		out[i] = c
	}
	return out
}

func cleanFileChanges(in []state.FileChange) []state.FileChange {
	if in == nil {
		return nil
	}
	out := make([]state.FileChange, len(in))
	for i, f := range in {
		f.Path = redact.SanitizeLine(f.Path)
		f.Status = redact.SanitizeLine(f.Status)
		f.CommitHash = redact.SanitizeLine(f.CommitHash)
		out[i] = f
	}
	return out
}

func cleanBrief(b *brief.Brief) *brief.Brief {
	if b == nil {
		return nil
	}
	c := b.Clone()
	c.Title = redact.SanitizeLine(c.Title)
	c.Objective = redact.Clean(c.Objective)
	for _, list := range []*[]string{&c.Scope, &c.OutOfScope, &c.Constraints, &c.Steps, &c.AcceptanceCriteria, &c.Tests, &c.Assumptions, &c.Risks, &c.FinalReport} {
		for i := range *list {
			(*list)[i] = redact.Clean((*list)[i])
		}
	}
	c.CommitPolicy = redact.Clean(c.CommitPolicy)
	return &c
}

// sanitizeRunCopy returns a deep copy with secrets redacted and control
// sequences escaped for safe persistence and later CLI display.
func sanitizeRunCopy(r *state.Run) *state.Run {
	cp := *r
	cp.Seen = nil
	cp.ID = redact.SanitizeLine(cp.ID)
	cp.Status = state.Status(redact.SanitizeLine(string(cp.Status)))
	cp.Workspace = redact.SanitizeLine(cp.Workspace)
	cp.Branch = redact.SanitizeLine(cp.Branch)
	cp.BaseHead = redact.SanitizeLine(cp.BaseHead)
	cp.Planner = redact.SanitizeLine(cp.Planner)
	cp.PlannerModel = redact.SanitizeLine(cp.PlannerModel)
	cp.ExecutorModel = redact.SanitizeLine(cp.ExecutorModel)
	cp.Provider = redact.SanitizeLine(cp.Provider)
	cp.AgentName = redact.SanitizeLine(cp.AgentName)
	cp.AgentPolicy = redact.SanitizeLine(cp.AgentPolicy)
	cp.AgentRationale = redact.Clean(cp.AgentRationale)
	cp.RoutingEvidence = cleanStringSlice(cp.RoutingEvidence)
	cp.ProposedRoles = cleanStringSlice(cp.ProposedRoles)
	cp.QueueBatchID = redact.SanitizeLine(cp.QueueBatchID)
	cp.QueueItemID = redact.SanitizeLine(cp.QueueItemID)
	cp.QueueOutcome = redact.Clean(cp.QueueOutcome)
	cp.QueueBatchSummary = redact.Clean(cp.QueueBatchSummary)
	cp.Permissions = redact.SanitizeLine(cp.Permissions)
	cp.Task = redact.Clean(cp.Task)
	originalPrompt := r.Prompt
	originalPromptHash := redact.SanitizeLine(r.PromptHash)
	cp.Prompt = redact.Clean(cp.Prompt)
	// Preserve an audit hash that matched the exact approved prompt before
	// redaction, and keep a previously persisted content hash across reloads
	// where the original bytes are no longer available. Fall back to the
	// canonical redacted prompt for stale/empty hashes.
	if originalPromptHash != "" && (originalPromptHash == event.Hash(originalPrompt) || validContentHash(originalPromptHash)) {
		cp.PromptHash = originalPromptHash
	} else {
		cp.PromptHash = event.Hash(cp.Prompt)
	}
	cp.SessionID = redact.SanitizeLine(cp.SessionID)
	cp.Error = redact.SanitizeLine(cp.Error)
	cp.StderrTail = redact.Clean(cp.StderrTail)
	cp.ResumeOf = redact.SanitizeLine(cp.ResumeOf)
	cp.FollowUp = redact.Clean(cp.FollowUp)
	cp.Continuation = redact.SanitizeLine(cp.Continuation)
	cp.ContinuationReason = redact.Clean(cp.ContinuationReason)
	cp.RootAgentID = redact.SanitizeLine(cp.RootAgentID)
	cp.GitEvidenceError = redact.Clean(cp.GitEvidenceError)
	cp.SkippedPaths = cleanStringSlice(cp.SkippedPaths)
	cp.StepSkipNote = redact.Clean(cp.StepSkipNote)
	cp.CollapsedAgents = cleanStringSlice(cp.CollapsedAgents)
	cp.SessionSource = redact.SanitizeLine(cp.SessionSource)
	if r.SessionUsage != nil {
		u := *r.SessionUsage
		u.Source = redact.SanitizeLine(u.Source)
		cp.SessionUsage = &u
	}
	cp.Brief = cleanBrief(cp.Brief)
	if r.Summary != nil {
		sc := *r.Summary
		sc.Status = redact.SanitizeLine(sc.Status)
		sc.Headline = redact.Clean(sc.Headline)
		sc.Outcome = redact.Clean(sc.Outcome)
		sc.Usage = redact.Clean(sc.Usage)
		sc.Elapsed = redact.SanitizeLine(sc.Elapsed)
		sc.Completed = cleanStringSlice(sc.Completed)
		sc.Remaining = cleanStringSlice(sc.Remaining)
		sc.Failed = cleanStringSlice(sc.Failed)
		sc.Blocked = cleanStringSlice(sc.Blocked)
		sc.Evidence = cleanStringSlice(sc.Evidence)
		sc.Commits = cleanStringSlice(sc.Commits)
		sc.Uncommitted = cleanStringSlice(sc.Uncommitted)
		sc.TestResults = cleanStringSlice(sc.TestResults)
		sc.GitPaths = cleanStringSlice(sc.GitPaths)
		sc.NextActions = cleanStringSlice(sc.NextActions)
		sc.RequirementCoverage = redact.SanitizeLine(sc.RequirementCoverage)
		sc.Requirements = cleanStringSlice(sc.Requirements)
		sc.RecoveryCategory = redact.SanitizeLine(sc.RecoveryCategory)
		sc.Recovery = redact.Clean(sc.Recovery)
		sc.RecoverySteps = cleanStringSlice(sc.RecoverySteps)
		sc.SafeRetry = redact.Clean(sc.SafeRetry)
		cp.Summary = &sc
	}
	if cp.Preexisting != nil {
		cp.Preexisting = append([]string(nil), cp.Preexisting...)
		for i := range cp.Preexisting {
			cp.Preexisting[i] = redact.SanitizeLine(cp.Preexisting[i])
		}
	}
	cp.Events = make([]event.Event, len(r.Events))
	for i, e := range r.Events {
		e.ID = redact.SanitizeLine(e.ID)
		e.RunID = redact.SanitizeLine(e.RunID)
		e.Type = event.Type(redact.SanitizeLine(string(e.Type)))
		e.Source = redact.SanitizeLine(e.Source)
		e.AgentID = redact.SanitizeLine(e.AgentID)
		e.ParentID = redact.SanitizeLine(e.ParentID)
		e.Name = redact.SanitizeLine(e.Name)
		e.Status = redact.SanitizeLine(e.Status)
		e.Text = redact.Clean(e.Text)
		e.Data = cleanMap(e.Data)
		if e.Usage != nil {
			u := *e.Usage
			u.Source = redact.SanitizeLine(u.Source)
			e.Usage = &u
		}
		cp.Events[i] = e
	}
	cp.Usage.Source = redact.SanitizeLine(cp.Usage.Source)
	if r.Agents != nil {
		cp.Agents = make(map[string]*state.Agent, len(r.Agents))
		for id, a := range r.Agents {
			if a == nil {
				continue
			}
			ac := *a
			ac.ID = redact.SanitizeLine(ac.ID)
			ac.ParentID = redact.SanitizeLine(ac.ParentID)
			ac.Name = redact.SanitizeLine(ac.Name)
			ac.Role = redact.SanitizeLine(ac.Role)
			ac.Task = redact.Clean(ac.Task)
			ac.Status = state.AgentStatus(redact.SanitizeLine(string(ac.Status)))
			ac.SessionID = redact.SanitizeLine(ac.SessionID)
			ac.LastTool = redact.SanitizeLine(ac.LastTool)
			ac.LastAction = redact.SanitizeLine(ac.LastAction)
			ac.Blocker = redact.SanitizeLine(ac.Blocker)
			ac.Error = redact.SanitizeLine(ac.Error)
			cp.Agents[redact.SanitizeLine(id)] = &ac
		}
	}
	cp.Tests = make([]state.TestResult, len(r.Tests))
	for i, t := range r.Tests {
		t.Name = redact.SanitizeLine(t.Name)
		t.Status = redact.SanitizeLine(t.Status)
		t.Detail = redact.Clean(t.Detail)
		t.AgentID = redact.SanitizeLine(t.AgentID)
		cp.Tests[i] = t
	}
	cp.Commits = cleanCommits(r.Commits)
	cp.ChangedFiles = cleanFileChanges(r.ChangedFiles)
	cp.Steps = make([]state.StepBoundary, len(r.Steps))
	for i, st := range r.Steps {
		st.Label = redact.SanitizeLine(st.Label)
		st.Status = redact.SanitizeLine(st.Status)
		st.Commit = redact.SanitizeLine(st.Commit)
		st.Source = redact.SanitizeLine(st.Source)
		st.SkipReason = redact.Clean(st.SkipReason)
		st.ChangedFiles = cleanFileChanges(st.ChangedFiles)
		st.Commits = cleanCommits(st.Commits)
		st.SkippedPaths = cleanStringSlice(st.SkippedPaths)
		cp.Steps[i] = st
	}
	if r.Requirements != nil {
		cp.Requirements = make([]state.Requirement, len(r.Requirements))
		for i, req := range r.Requirements {
			req.ID = redact.SanitizeLine(req.ID)
			req.Text = redact.Clean(req.Text)
			req.Kind = redact.SanitizeLine(req.Kind)
			req.Source = redact.SanitizeLine(req.Source)
			req.Status = redact.SanitizeLine(req.Status)
			req.Reason = redact.Clean(req.Reason)
			if req.Evidence != nil {
				ev := make([]state.RequirementEvidence, len(req.Evidence))
				for j, e := range req.Evidence {
					e.Kind = redact.SanitizeLine(e.Kind)
					e.Source = redact.SanitizeLine(e.Source)
					e.Detail = redact.Clean(e.Detail)
					e.Status = redact.SanitizeLine(e.Status)
					ev[j] = e
				}
				req.Evidence = ev
			}
			cp.Requirements[i] = req
		}
	}
	cp.ApprovalWaits = make([]state.ApprovalWait, len(r.ApprovalWaits))
	for i, w := range r.ApprovalWaits {
		w.ID = redact.SanitizeLine(w.ID)
		w.AgentID = redact.SanitizeLine(w.AgentID)
		w.Status = redact.SanitizeLine(w.Status)
		w.Text = redact.SanitizeLine(w.Text)
		cp.ApprovalWaits[i] = w
	}
	return &cp
}

// SaveRun writes a run journal atomically with 0600 permissions, bounded to
// maxEvents stored events. If transcript is non-nil it is persisted separately
// (transcript persistence is opt-in).
func (s *Store) SaveRun(r *state.Run, maxEvents int, transcript []byte) error {
	if r == nil || r.ID == "" {
		return errors.New("run has no id")
	}
	if !validRunID(r.ID) {
		return errors.New("invalid run id")
	}
	if maxEvents > 0 && len(r.Events) > maxEvents {
		r.Events = append([]event.Event(nil), r.Events[len(r.Events)-maxEvents:]...)
	}
	cp := sanitizeRunCopy(r)
	data, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.runsDir(), 0o700); err != nil {
		return err
	}
	if err := AtomicWriteFile(filepath.Join(s.runsDir(), r.ID+".json"), append(data, '\n'), 0o600); err != nil {
		return err
	}
	if transcript != nil {
		if err := os.MkdirAll(s.transcriptsDir(), 0o700); err != nil {
			return err
		}
		if err := AtomicWriteFile(filepath.Join(s.transcriptsDir(), r.ID+".json"), transcript, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// LoadRun reads and validates a run journal.
func (s *Store) LoadRun(id string) (*state.Run, error) {
	if !validRunID(id) {
		return nil, errors.New("invalid run id")
	}
	data, err := os.ReadFile(filepath.Join(s.runsDir(), id+".json"))
	if err != nil {
		return nil, err
	}
	var r state.Run
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	if r.ID == "" {
		r.ID = id
	}
	r.PrepareLoaded()
	// Sanitize on load too so journals written by older versions are still
	// redacted and control-safe at every CLI/TUI display boundary.
	return sanitizeRunCopy(&r), nil
}

// ListRuns returns runs newest first, tolerating corrupt older journals.
func (s *Store) ListRuns() ([]*state.Run, error) {
	entries, err := os.ReadDir(s.runsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var runs []*state.Run
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(ent.Name(), ".json")
		r, err := s.LoadRun(id)
		if err != nil {
			continue
		}
		runs = append(runs, r)
	}
	sort.SliceStable(runs, func(i, j int) bool {
		if !runs[i].CreatedAt.Equal(runs[j].CreatedAt) {
			return runs[i].CreatedAt.After(runs[j].CreatedAt)
		}
		return runs[i].ID > runs[j].ID
	})
	return runs, nil
}

// Prune removes oldest run journals (and transcripts) beyond MaxRuns and
// trims the oldest further while total run-journal bytes exceed MaxDiskMB.
// KeepID is never removed.
func (s *Store) Prune(ret Retention) error {
	if ret.MaxRuns <= 0 {
		ret.MaxRuns = 50
	}
	if ret.MaxDiskMB <= 0 {
		ret.MaxDiskMB = 8
	}
	runs, err := s.ListRuns()
	if err != nil {
		return err
	}
	remove := map[string]bool{}
	for i := ret.MaxRuns; i < len(runs); i++ {
		if runs[i].ID != ret.KeepID {
			remove[runs[i].ID] = true
		}
	}
	// KeepID may have occupied a removable slot; trim one more oldest run.
	if len(runs)-len(remove) > ret.MaxRuns {
		for i := len(runs) - 1; i >= 0; i-- {
			if len(runs)-len(remove) <= ret.MaxRuns {
				break
			}
			if runs[i].ID != ret.KeepID && !remove[runs[i].ID] {
				remove[runs[i].ID] = true
			}
		}
	}
	total := func() int64 {
		var sum int64
		for _, r := range runs {
			if remove[r.ID] {
				continue
			}
			if fi, err := os.Stat(filepath.Join(s.runsDir(), r.ID+".json")); err == nil {
				sum += fi.Size()
			}
			if fi, err := os.Stat(filepath.Join(s.transcriptsDir(), r.ID+".json")); err == nil {
				sum += fi.Size()
			}
		}
		return sum
	}
	limit := int64(ret.MaxDiskMB) * 1024 * 1024
	for i := len(runs) - 1; i >= 0 && total() > limit; i-- {
		if runs[i].ID != ret.KeepID {
			remove[runs[i].ID] = true
		}
	}
	for id := range remove {
		_ = os.Remove(filepath.Join(s.runsDir(), id+".json"))
		_ = os.Remove(filepath.Join(s.transcriptsDir(), id+".json"))
	}
	// Remove orphan transcripts whose run journal no longer exists.
	keep := map[string]bool{}
	for _, r := range runs {
		if !remove[r.ID] {
			keep[r.ID] = true
		}
	}
	if entries, err := os.ReadDir(s.transcriptsDir()); err == nil {
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
				continue
			}
			id := strings.TrimSuffix(ent.Name(), ".json")
			if !keep[id] {
				_ = os.Remove(filepath.Join(s.transcriptsDir(), ent.Name()))
			}
		}
	}
	return nil
}

// LoadTranscript returns a saved transcript if present.
func (s *Store) LoadTranscript(id string) ([]byte, error) {
	if !validRunID(id) {
		return nil, errors.New("invalid run id")
	}
	return os.ReadFile(filepath.Join(s.transcriptsDir(), id+".json"))
}
