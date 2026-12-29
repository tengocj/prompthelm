package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/git"
	"github.com/prompthelm/prompthelm/internal/planner"
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
	"github.com/prompthelm/prompthelm/internal/storage"
)

// Context limit bounds what is copied into the planner's isolated directory.
const (
	MaxContextFiles = 24
	MaxContextBytes = 128 * 1024
	MaxListedFiles  = 500
)

// Candidate is a project file offered in the context picker.
type Candidate struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// ListContextCandidates returns a bounded, deterministic list of readable
// project files (tracked, untracked, non-ignored), excluding .git.
func ListContextCandidates(ctx context.Context, workspace string) []Candidate {
	if workspace == "" {
		return nil
	}
	var paths []string
	seen := map[string]bool{}
	add := func(p string) {
		p = filepath.ToSlash(filepath.Clean(p))
		if p == "" || p == "." || p == ".." || strings.HasPrefix(p, "../") || strings.HasPrefix(p, ".git/") || p == ".git" {
			return
		}
		if seen[p] {
			return
		}
		seen[p] = true
		paths = append(paths, p)
	}
	// Prefer tracked + untracked non-ignored files via git.
	if out, err := exec.CommandContext(ctx, "git", "-C", workspace, "ls-files", "-co", "--exclude-standard").Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if t := strings.TrimSpace(line); t != "" {
				add(t)
			}
		}
	} else {
		// Non-git workspace: bounded directory walk.
		_ = filepath.WalkDir(workspace, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, rerr := filepath.Rel(workspace, p)
			if rerr != nil {
				return nil
			}
			if d.IsDir() {
				if d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == "vendor" || d.Name() == "dist" || d.Name() == "bin" {
					return filepath.SkipDir
				}
				return nil
			}
			add(rel)
			if len(paths) >= MaxListedFiles*2 {
				return fs.SkipAll
			}
			return nil
		})
	}
	var out []Candidate
	for _, p := range paths {
		if len(out) >= MaxListedFiles {
			break
		}
		info, err := os.Lstat(filepath.Join(workspace, p))
		if err != nil || !info.Mode().IsRegular() || info.Size() > MaxContextBytes {
			continue
		}
		out = append(out, Candidate{Path: p, Size: info.Size()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// ReadContextFile reads one selected context file. Resolution happens inside
// an os.Root so symlinks cannot escape the workspace and the containment check
// is enforced at read time.
func ReadContextFile(workspace, rel string) ([]byte, error) {
	if workspace == "" {
		return nil, fmt.Errorf("context file %s: no workspace", rel)
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || clean == "." {
		return nil, fmt.Errorf("invalid context path %q", rel)
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, fmt.Errorf("context file %s: %w", rel, err)
	}
	defer root.Close()
	info, err := root.Stat(clean)
	if err != nil {
		return nil, fmt.Errorf("context file %s: %w", rel, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("context path %s is not a regular file", rel)
	}
	if info.Size() > MaxContextBytes {
		return nil, fmt.Errorf("context file %s exceeds %d KiB", rel, MaxContextBytes/1024)
	}
	f, err := root.Open(clean)
	if err != nil {
		return nil, fmt.Errorf("context file %s: %w", rel, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxContextBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxContextBytes {
		return nil, fmt.Errorf("context file %s exceeds %d KiB", rel, MaxContextBytes/1024)
	}
	return data, nil
}

// ReadContextFiles reads selected files (capped) for the planner payload.
func ReadContextFiles(workspace string, selected []string) ([]planner.ContextFile, error) {
	var out []planner.ContextFile
	var total int64
	for _, rel := range selected {
		clean := filepath.Clean(filepath.FromSlash(rel))
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("invalid context path %q", rel)
		}
		data, err := ReadContextFile(workspace, rel)
		if err != nil {
			return nil, err
		}
		if len(out) >= MaxContextFiles {
			return nil, fmt.Errorf("at most %d context files may be selected", MaxContextFiles)
		}
		if total+int64(len(data)) > MaxContextBytes {
			return nil, fmt.Errorf("selected context exceeds %d KiB", MaxContextBytes/1024)
		}
		total += int64(len(data))
		out = append(out, planner.ContextFile{Path: filepath.ToSlash(clean), Size: int64(len(data)), Content: data})
	}
	return out, nil
}

// PrepareIsolatedDir creates a clean temporary planner directory populated
// only with the selected context files at their relative paths.
func PrepareIsolatedDir(base string, files []planner.ContextFile) (string, error) {
	parent := base
	if parent == "" {
		parent = os.TempDir()
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(parent, "prompthelm-plan-*")
	if err != nil {
		return "", err
	}
	for _, f := range files {
		rel := filepath.Clean(filepath.FromSlash(f.Path))
		if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			_ = os.RemoveAll(dir)
			return "", fmt.Errorf("invalid context path %q", f.Path)
		}
		target := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			_ = os.RemoveAll(dir)
			return "", err
		}
		if err := os.WriteFile(target, f.Content, 0o600); err != nil {
			_ = os.RemoveAll(dir)
			return "", err
		}
	}
	return dir, nil
}

// Service bundles paths, settings, and persistence used by CLI and TUI.
type Service struct {
	Paths     storage.Paths
	Store     *storage.Store
	Workspace string
	Settings  settings.Settings
	Global    settings.Settings
	Project   *settings.Project
	ProjectOK bool
	Trusted   bool
	Git       git.Snapshot
}

// LoadService resolves global + (trusted) repository settings and observes
// the workspace. Repository settings are only applied when trusted.
func LoadService(paths storage.Paths, workspace string) (*Service, error) {
	global, err := settings.LoadGlobal(paths.ConfigDir)
	if err != nil {
		// Keep running with defaults but report the parse issue to the caller.
		svc := &Service{Paths: paths, Store: storage.NewStore(paths.DataDir), Workspace: workspace, Settings: global, Global: global, Git: git.Observe(context.Background(), workspace)}
		return svc, err
	}
	svc := &Service{
		Paths:     paths,
		Store:     storage.NewStore(paths.DataDir),
		Workspace: workspace,
		Settings:  global,
		Global:    global,
		Trusted:   global.IsTrusted(workspace),
		Git:       git.Observe(context.Background(), workspace),
	}
	if p, exists, perr := settings.LoadProject(workspace); exists {
		svc.Project = &p
		svc.ProjectOK = true
		if perr == nil && svc.Trusted {
			if merged, aerr := settings.ApplyProject(global, p); aerr == nil {
				svc.Settings = merged
			} else {
				perr = aerr
			}
		}
		if perr != nil {
			return svc, perr
		}
	}
	return svc, nil
}

// SaveGlobal persists global settings and updates the active settings.
func (s *Service) SaveGlobal(g settings.Settings) error {
	if err := settings.SaveGlobal(s.Paths.ConfigDir, g); err != nil {
		return err
	}
	s.Global = g
	s.Settings = g
	if s.ProjectOK && s.Trusted && s.Project != nil {
		if merged, err := settings.ApplyProject(g, *s.Project); err == nil {
			s.Settings = merged
		}
	}
	return nil
}

// TrustWorkspace records trust for the workspace and applies repository
// settings immediately if present. The repository file is re-read and
// validated before trust is persisted so the user applies what is on disk.
func (s *Service) TrustWorkspace(workspace string) error {
	g := s.Global
	g.TrustedRepos = make(map[string]bool, len(s.Global.TrustedRepos)+1)
	for k, v := range s.Global.TrustedRepos {
		g.TrustedRepos[k] = v
	}
	g.Trust(workspace)
	merged := g
	var (
		proj   *settings.Project
		projOK bool
	)
	if p, exists, perr := settings.LoadProject(workspace); exists {
		if perr != nil {
			return perr
		}
		m, aerr := settings.ApplyProject(g, p)
		if aerr != nil {
			return aerr
		}
		proj = &p
		projOK = true
		merged = m
	}
	if err := settings.SaveGlobal(s.Paths.ConfigDir, g); err != nil {
		return err
	}
	s.Global = g
	s.Settings = merged
	s.Trusted = true
	s.Project = proj
	s.ProjectOK = projOK
	return nil
}

// PlannerFor returns the adapter for a planner name.
func PlannerFor(name string) (planner.Adapter, error) {
	switch name {
	case settings.PlannerCodex:
		return planner.NewCodex(), nil
	case settings.PlannerClaude:
		return planner.NewClaude(), nil
	case settings.PlannerDemo, "":
		return planner.NewDemo(), nil
	}
	return nil, fmt.Errorf("unknown planner %q", name)
}

// ResolvePlanner picks the configured planner; if unset it defaults to the
// always-available offline demo planner (codex/claude are selected during
// onboarding or via settings).
func (s *Service) ResolvePlanner(demo bool) (string, planner.Adapter, error) {
	if demo {
		return settings.PlannerDemo, planner.NewDemo(), nil
	}
	name := s.Settings.Planner
	if name == "" {
		name = settings.PlannerDemo
	}
	a, err := PlannerFor(name)
	return name, a, err
}

// NewRun creates a run populated with current settings and workspace state.
func (s *Service) NewRun(now time.Time, demo bool, task string) *state.Run {
	r := state.NewRun(storage.NewRunID(now), now)
	r.Workspace = s.Workspace
	r.Demo = demo
	r.Task = task
	r.Planner = s.Settings.Planner
	if r.Planner == "" && demo {
		r.Planner = settings.PlannerDemo
	}
	r.PlannerModel = s.Settings.PlannerModel
	r.ExecutorModel = s.Settings.ExecutorModel
	r.AgentName = s.Settings.ExecutorAgent
	r.Permissions = s.Settings.Permissions
	r.Concurrency = s.Settings.Concurrency
	r.Delegation = s.Settings.Delegation
	r.GitPolicy = s.Settings.GitPolicy
	if r.GitPolicy == "" {
		if s.Settings.AutoCommit {
			r.GitPolicy = settings.GitPolicyEnd
		} else {
			r.GitPolicy = settings.GitPolicyOff
		}
	}
	r.AutoCommit = s.Settings.AutoCommit
	snap := git.Observe(context.Background(), s.Workspace)
	r.BaseHead = snap.HeadFull
	if r.BaseHead == "" {
		r.BaseHead = snap.Head
	}
	r.Branch = snap.Branch
	r.Preexisting = snap.Paths()
	return r
}

// SaveRun persists the run with bounded events, pruning old journals.
func (s *Service) SaveRun(r *state.Run, transcript []byte) error {
	maxEvents := s.Settings.Retention.MaxEvents
	if maxEvents <= 0 {
		maxEvents = 2000
	}
	if err := s.Store.SaveRun(r, maxEvents, transcript); err != nil {
		return err
	}
	_ = s.Store.Prune(storage.Retention{
		MaxRuns:   s.Settings.Retention.MaxRuns,
		MaxEvents: maxEvents,
		MaxDiskMB: s.Settings.Retention.MaxDiskMB,
		KeepID:    r.ID,
	})
	return nil
}

// FinalizeRun verifies Git evidence, optionally auto-commits the run's changed
// paths, and finishes the run status. It never replays mutations.
func (s *Service) FinalizeRun(ctx context.Context, r *state.Run, res executor.RunResult) {
	s.FinalizeRunFrom(ctx, r, res, s.Git)
}

// FinalizeRunFrom verifies Git evidence against an explicit pre-run snapshot.
func (s *Service) FinalizeRunFrom(ctx context.Context, r *state.Run, res executor.RunResult, before git.Snapshot) {
	now := time.Now().UTC()
	if r.StartedAt.IsZero() {
		r.StartedAt = now
	}
	r.EndedAt = now
	if res.SessionID != "" {
		r.SessionID = res.SessionID
	}
	r.StderrTail = res.StderrTail
	if res.PermissionDenied {
		r.PermissionDenied = true
	}
	status := state.StatusCompleted
	errMsg := res.Error
	switch {
	case res.Cancelled:
		status = state.StatusCancelled
		errMsg = "cancelled"
	case res.Incomplete:
		status = state.StatusIncomplete
	case res.Error != "" || res.ExitCode != 0:
		status = state.StatusFailed
	}
	if r.Demo {
		r.Finish(status, now, errMsg)
		r.Summary = r.BuildSummary(now)
		return
	}
	// A subagent that never reported completion is an explicit failure before
	// finalization so step commits and trailing commits are never attributed to
	// unfinished delegated work.
	r.FailActiveDelegatedSubagents(now, "did not report completion before run ended")
	if !before.IsRepo && s != nil && s.Git.IsRepo && (r.Workspace == "" || normalizePathCompare(s.Workspace, r.Workspace)) {
		before = s.Git
	}
	if before.HeadFull == "" && before.Head != "" {
		before.HeadFull = before.Head
	}
	base := r.BaseHead
	if before.HeadFull != "" {
		base = before.HeadFull
	}
	// Git verification: commits and working changes are observed, not assumed.
	if before.IsRepo || (s != nil && s.Git.IsRepo) || r.Workspace != "" {
		if errMsg := addObservedCommits(ctx, r, base, now, nil); errMsg != "" {
			r.GitEvidenceError = errMsg
		}
		after := git.Observe(ctx, r.Workspace)
		observed := git.ChangedSince(before, after)
		if len(observed) == 0 && !after.IsRepo && before.IsRepo {
			// A repository observed before the run disappeared or became
			// unreadable; keep the error visible rather than claiming a clean
			// working tree. Non-Git workspaces simply have no Git evidence.
			if after.Err != "" {
				r.GitEvidenceError = after.Err
			}
		}
		r.ChangedFiles = mergeChangedFiles(r.ChangedFiles, observed)
		policy := runGitPolicy(r)
		if status == state.StatusCompleted && policy != settings.GitPolicyOff {
			paths, skipped := isolatedPaths(observed)
			if len(skipped) > 0 {
				r.SkippedPaths = appendUnique(r.SkippedPaths, skipped...)
			}
			if fails := r.FailedDelegatedSubagents(); len(fails) > 0 {
				// A failed delegated child leaves the stage unverified; keep the
				// remaining changes uncommitted and surface the failure.
				r.SkippedPaths = appendUnique(r.SkippedPaths, paths...)
				if len(paths) > 0 {
					names := make([]string, 0, len(fails))
					for _, a := range fails {
						name := a.Name
						if name == "" {
							name = a.ID
						}
						names = append(names, redact.SanitizeLine(name))
					}
					note := "delegated subagent failed (" + strings.Join(names, ", ") + "); trailing changes left uncommitted for review"
					if r.StepSkipNote == "" {
						r.StepSkipNote = note
					} else if !strings.Contains(r.StepSkipNote, note) {
						r.StepSkipNote += "; " + note
					}
				}
			} else if len(paths) > 0 {
				msg := git.CommitMessage(runSubject(r))
				if hash, err := git.AutoCommit(ctx, r.Workspace, msg, paths); err != nil {
					r.Error = "auto-commit failed: " + redact.SanitizeLine(err.Error())
					r.AutoCommitted = false
					// Re-observe after AutoCommit restored the index so the
					// evidence reflects the restored working tree.
					after = git.Observe(ctx, r.Workspace)
				} else if hash != "" {
					r.AutoCommitted = true
					c := state.Commit{Hash: hash, Subject: msg, Source: "git", Trigger: "auto-end", Time: now}
					r.AddCommit(c)
					markCommitted(r, nil, paths, hash)
					after = git.Observe(ctx, r.Workspace)
				}
			}
			if policy == settings.GitPolicyStep && len(skipped) > 0 {
				note := fmt.Sprintf("pre-existing dirty path(s) left uncommitted for review: %s", strings.Join(skipped, ", "))
				if r.StepSkipNote == "" {
					r.StepSkipNote = note
				} else if !strings.Contains(r.StepSkipNote, note) {
					r.StepSkipNote += "; " + note
				}
			}
			// Reconcile any commits observed after the final auto-commit.
			if errMsg := addObservedCommits(ctx, r, base, now, nil); errMsg != "" {
				r.GitEvidenceError = errMsg
			}
		}
	}
	r.Finish(status, now, errMsg)
	r.Summary = r.BuildSummary(now)
}

func normalizePathCompare(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b)
}

// StepSpec is the immutable input for collecting Git evidence at one explicit
// correlated step boundary. It is safe to execute off the UI goroutine.
type StepSpec struct {
	Workspace            string
	BaseHead             string
	Subject              string
	Policy               string
	StepIndex            int
	StepLabel            string
	Explicit             bool
	AllowAuto            bool
	DelegationFailures   []string
	VerificationFailures []string
	// PreexistingPaths holds the run's pre-run dirty paths. When non-nil it
	// distinguishes unrelated user changes from files left dirty by an earlier
	// failed/skipped step, so repeated edits to the same file still commit.
	PreexistingPaths map[string]bool
	Before           git.Snapshot
	Now              time.Time
}

// StepEvidence is the Git observation collected for a step boundary. The
// caller applies it to persisted run state on the owning goroutine.
type StepEvidence struct {
	After                git.Snapshot
	Changed              []state.FileChange
	ObservedCommits      []state.Commit
	CommittedPaths       []string
	AutoCommit           *state.Commit
	AutoCommitError      string
	SkipReason           string
	SkippedPaths         []string
	GitError             string
	VerificationFailures []string
	Now                  time.Time
	// Explicit records whether this evidence was collected for an explicitly
	// correlated boundary. Callers use it to detect a boundary upgraded while
	// collection was in flight.
	Explicit bool
}

// CollectStepEvidence observes Git and optionally creates a step commit
// without mutating run state. Only explicit correlated boundaries commit, and
// only newly changed, non-pre-existing paths are isolated into the commit.
func CollectStepEvidence(ctx context.Context, spec StepSpec) StepEvidence {
	now := spec.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ev := StepEvidence{Now: now, Explicit: spec.Explicit}
	before := spec.Before
	if before.HeadFull == "" && before.Head != "" {
		before.HeadFull = before.Head
	}
	after := git.Observe(ctx, spec.Workspace)
	ev.After = after
	changed := git.ChangedSince(before, after)
	if spec.PreexistingPaths != nil {
		for i := range changed {
			if changed[i].Status == "cleaned" {
				continue
			}
			// Track the run's original dirty paths only; a run-created file
			// left dirty by an earlier boundary is still attributable work.
			changed[i].Preexisting = spec.PreexistingPaths[changed[i].Path]
		}
	}
	ev.Changed = changed
	if !before.IsRepo && after.IsRepo {
		// No baseline repository: all dirty paths are ambiguous, not new.
		for i := range changed {
			if changed[i].Status != "cleaned" {
				changed[i].Preexisting = true
			}
		}
		ev.Changed = changed
	}
	base := before.HeadFull
	if base == "" {
		base = spec.BaseHead
	}
	if after.IsRepo || before.IsRepo {
		commits, err := git.CommitsSince(ctx, spec.Workspace, base)
		if err != nil {
			ev.GitError = redact.SanitizeLine(err.Error())
		} else {
			for _, c := range commits {
				if c.Source == "" {
					c.Source = "git"
				}
				if c.Trigger == "" {
					c.Trigger = "executor"
				}
				if c.Time.IsZero() {
					c.Time = now
				}
				ev.ObservedCommits = append(ev.ObservedCommits, c)
			}
		}
	}
	if spec.Policy != settings.GitPolicyStep {
		return ev
	}
	if len(spec.DelegationFailures) > 0 {
		paths, skipped := isolatedPaths(changed)
		ev.SkippedPaths = append(ev.SkippedPaths, paths...)
		ev.SkippedPaths = append(ev.SkippedPaths, skipped...)
		sort.Strings(ev.SkippedPaths)
		ev.SkipReason = "delegated subagent failed (" + strings.Join(spec.DelegationFailures, ", ") + "); changes left uncommitted for review"
		return ev
	}
	if !spec.Explicit {
		paths, skipped := isolatedPaths(changed)
		if len(paths) > 0 || len(skipped) > 0 {
			ev.SkipReason = "no explicit correlated step index; changes left uncommitted"
			ev.SkippedPaths = append(ev.SkippedPaths, paths...)
			ev.SkippedPaths = append(ev.SkippedPaths, skipped...)
			sort.Strings(ev.SkippedPaths)
		}
		return ev
	}
	if !spec.AllowAuto {
		return ev
	}
	paths, skipped := isolatedPaths(changed)
	ev.SkippedPaths = append(ev.SkippedPaths, skipped...)
	if len(spec.VerificationFailures) > 0 {
		ev.VerificationFailures = append([]string(nil), spec.VerificationFailures...)
		ev.SkippedPaths = append(ev.SkippedPaths, paths...)
		sort.Strings(ev.SkippedPaths)
		ev.SkipReason = "verification failed (" + strings.Join(spec.VerificationFailures, ", ") + "); changes left uncommitted for review"
		return ev
	}
	if len(paths) == 0 {
		if len(skipped) > 0 {
			ev.SkipReason = "only pre-existing paths changed; left uncommitted for review"
		}
		return ev
	}
	msg := git.StepCommitMessage(spec.Subject, spec.StepIndex, spec.StepLabel)
	hash, err := git.AutoCommit(ctx, spec.Workspace, msg, paths)
	if err != nil {
		ev.AutoCommitError = redact.SanitizeLine(err.Error())
		// AutoCommit restores the index on failure; observe the restored tree
		// so the next boundary starts from an accurate baseline. If the commit
		// actually landed before the error/timeout, reconcile it as evidence.
		ev.After = git.Observe(ctx, spec.Workspace)
		if base != "" {
			if commits, cerr := git.CommitsSince(ctx, spec.Workspace, base); cerr == nil {
				for _, c := range commits {
					if c.Source == "" {
						c.Source = "git"
					}
					if c.Trigger == "" {
						c.Trigger = "executor"
					}
					if c.Time.IsZero() {
						c.Time = now
					}
					ev.ObservedCommits = append(ev.ObservedCommits, c)
				}
			}
		}
		return ev
	}
	if hash == "" {
		ev.After = git.Observe(ctx, spec.Workspace)
		return ev
	}
	c := state.Commit{Hash: hash, Subject: msg, Source: "git", Trigger: "auto-step", Step: spec.StepIndex, Time: now}
	ev.AutoCommit = &c
	ev.CommittedPaths = paths
	ev.After = git.Observe(ctx, spec.Workspace)
	return ev
}

// ApplyStepEvidence merges collected evidence into run/step state. Duplicate
// boundaries merge evidence instead of overwriting prior observations.
func ApplyStepEvidence(r *state.Run, step *state.StepBoundary, ev StepEvidence) {
	if r == nil || step == nil {
		return
	}
	// FinalizedAt is the idempotency marker: evidence for an already finalized
	// step may still reconcile late commits, but must not re-merge observations
	// or restart finalization. A step reopened for explicit correlation has a
	// zero FinalizedAt and is eligible again.
	already := !step.FinalizedAt.IsZero()
	if !already {
		// A fresh finalization (including an explicit re-finalization after an
		// implicit boundary was reopened) replaces prior boundary observations
		// and skip metadata instead of leaving stale evidence behind. Duplicate
		// evidence for an already finalized step continues to reconcile below.
		step.ChangedFiles = mergeChangedFiles(nil, ev.Changed)
		step.SkipReason = ev.SkipReason
		step.SkippedPaths = appendUnique(nil, ev.SkippedPaths...)
		if step.Source == "auto-commit failed" {
			step.Source = ""
			if strings.HasPrefix(r.Error, "step auto-commit failed:") {
				r.Error = ""
			}
		}
	}
	for _, c := range ev.ObservedCommits {
		r.AddCommit(c)
		addStepCommit(step, c)
	}
	r.ChangedFiles = mergeChangedFiles(r.ChangedFiles, ev.Changed)
	if ev.GitError != "" {
		if r.GitEvidenceError == "" {
			r.GitEvidenceError = ev.GitError
		} else if !strings.Contains(r.GitEvidenceError, ev.GitError) {
			r.GitEvidenceError += "; " + ev.GitError
		}
	}
	if ev.AutoCommit != nil && step.Commit == "" {
		c := *ev.AutoCommit
		r.AutoCommitted = true
		r.AddCommit(c)
		addStepCommit(step, c)
		step.Commit = c.Hash
		if step.Source == "auto-commit failed" {
			step.Source = ""
		}
		markCommitted(r, step, ev.CommittedPaths, c.Hash)
	}
	if ev.AutoCommitError != "" && step.Commit == "" {
		r.Error = "step auto-commit failed: " + ev.AutoCommitError
		r.AutoCommitted = false
		step.Source = "auto-commit failed"
	}
	if !already {
		step.Verified = (ev.After.IsRepo || step.Verified) && len(ev.VerificationFailures) == 0
		now := ev.Now
		if now.IsZero() {
			now = time.Now().UTC()
		}
		step.FinalizedAt = now
	}
}

// FinalizeStep records Git evidence at one observed step boundary and, when
// the effective policy is "step" and the boundary is explicitly correlated,
// commits only newly changed paths for that step. It returns the new baseline
// snapshot for the next step.
func (s *Service) FinalizeStep(ctx context.Context, r *state.Run, step *state.StepBoundary, before git.Snapshot) git.Snapshot {
	if r == nil || step == nil || r.Demo {
		return before
	}
	policy := runGitPolicy(r)
	ev := CollectStepEvidence(ctx, StepSpec{
		Workspace:            r.Workspace,
		BaseHead:             r.BaseHead,
		Subject:              runSubject(r),
		Policy:               policy,
		StepIndex:            step.Index,
		StepLabel:            step.Label,
		Explicit:             step.Explicit,
		AllowAuto:            r.Status == state.StatusRunning || r.Status == state.StatusApproved,
		DelegationFailures:   append([]string(nil), step.DelegationFailures...),
		VerificationFailures: r.StepVerificationFailures(step),
		PreexistingPaths:     pathSet(r.Preexisting),
		Before:               before,
	})
	ApplyStepEvidence(r, step, ev)
	return ev.After
}

func runGitPolicy(r *state.Run) string {
	if r == nil {
		return settings.GitPolicyOff
	}
	if r.GitPolicy == settings.GitPolicyStep || r.GitPolicy == settings.GitPolicyEnd {
		return r.GitPolicy
	}
	// Legacy runs may only carry the boolean; Normalize upgrades true+off to
	// "end", so honor it here as well.
	if r.AutoCommit {
		return settings.GitPolicyEnd
	}
	if settings.ValidGitPolicy(r.GitPolicy) {
		return r.GitPolicy
	}
	return settings.GitPolicyOff
}

func runSubject(r *state.Run) string {
	if r != nil && r.Brief != nil {
		if r.Brief.Title != "" {
			return r.Brief.Title
		}
		if r.Brief.Objective != "" {
			return r.Brief.Objective
		}
	}
	if r != nil && strings.TrimSpace(r.Task) != "" {
		return r.Task
	}
	return ""
}

func committablePaths(changed []state.FileChange) []string {
	var paths []string
	for _, fc := range changed {
		if fc.Status != "cleaned" && !fc.Preexisting && fc.Path != "" {
			paths = append(paths, fc.Path)
		}
	}
	sort.Strings(paths)
	return paths
}

// isolatedPaths splits newly changed paths from ambiguous pre-existing or
// cleaned paths so step commits never sweep unrelated user hunks.
func isolatedPaths(changed []state.FileChange) (commit, skipped []string) {
	for _, fc := range changed {
		if fc.Path == "" || fc.Status == "cleaned" {
			// Cleaned paths were committed/reverted and are not left dirty.
			continue
		}
		if fc.Preexisting {
			skipped = append(skipped, fc.Path)
			continue
		}
		commit = append(commit, fc.Path)
	}
	sort.Strings(commit)
	sort.Strings(skipped)
	return commit, skipped
}

func addObservedCommits(ctx context.Context, r *state.Run, base string, now time.Time, step *state.StepBoundary) string {
	if r == nil || base == "" {
		return ""
	}
	commits, err := git.CommitsSince(ctx, r.Workspace, base)
	if err != nil {
		return redact.SanitizeLine(err.Error())
	}
	for _, c := range commits {
		if c.Source == "" {
			c.Source = "git"
		}
		if c.Trigger == "" {
			c.Trigger = "executor"
		}
		if c.Time.IsZero() {
			c.Time = now
		}
		r.AddCommit(c)
		if step != nil {
			addStepCommit(step, c)
		}
	}
	return ""
}

func addStepCommit(step *state.StepBoundary, c state.Commit) {
	if step == nil {
		return
	}
	for _, existing := range step.Commits {
		if sameCommit(existing.Hash, c.Hash) {
			return
		}
	}
	step.Commits = append(step.Commits, c)
}

func sameCommit(a, b string) bool {
	if a == b {
		return true
	}
	if len(a) >= 7 && len(b) >= 7 {
		return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
	}
	return false
}

func pathSet(paths []string) map[string]bool {
	out := make(map[string]bool, len(paths))
	for _, p := range paths {
		if p != "" {
			out[p] = true
		}
	}
	return out
}

func appendUnique(dst []string, items ...string) []string {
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

// markCommitted flags only the current step boundary and run-level evidence,
// never unrelated earlier steps that happened to touch the same path.
func markCommitted(r *state.Run, step *state.StepBoundary, paths []string, hash string) {
	if r == nil || len(paths) == 0 {
		return
	}
	set := make(map[string]bool, len(paths))
	for _, p := range paths {
		set[p] = true
	}
	for i := range r.ChangedFiles {
		if set[r.ChangedFiles[i].Path] {
			r.ChangedFiles[i].Committed = true
			if hash != "" {
				r.ChangedFiles[i].CommitHash = hash
			}
		}
	}
	if step != nil {
		for i := range step.ChangedFiles {
			if set[step.ChangedFiles[i].Path] {
				step.ChangedFiles[i].Committed = true
				if hash != "" {
					step.ChangedFiles[i].CommitHash = hash
				}
			}
		}
	}
}

func mergeChangedFiles(existing, observed []state.FileChange) []state.FileChange {
	merged := make(map[string]state.FileChange, len(existing)+len(observed))
	for _, f := range existing {
		if f.Path != "" {
			merged[f.Path] = f
		}
	}
	for _, f := range observed {
		if f.Path == "" {
			continue
		}
		if prev, ok := merged[f.Path]; ok {
			// A path committed at an earlier step boundary and now clean stays
			// recorded as committed evidence instead of being downgraded to a
			// "cleaned" observation. A path observed dirty again is a new change.
			if f.Status == "cleaned" && prev.Committed {
				continue
			}
			// Re-applying the same evidence for an already-committed path must
			// be idempotent: keep the committed flag when the dirty observation
			// matches the previously recorded state. A genuinely new change
			// (different status or new content metadata) clears it.
			if prev.Committed && !f.Preexisting && f.Status == prev.Status {
				continue
			}
			f.Committed = false
			if prev.Preexisting {
				f.Preexisting = true
			}
		}
		merged[f.Path] = f
	}
	out := make([]state.FileChange, 0, len(merged))
	for _, f := range merged {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// ResumePrompt is the data-only prompt used when resuming a session.
func ResumePrompt(original string, interrupted bool) string {
	if !interrupted {
		return original
	}
	return "Continue the approved brief from where the previous run stopped. Do not redo completed work or replay file mutations. Original brief:\n\n" + original
}

// FreshContinuationPrompt is the data-only prompt for continuing a run in a
// new provider session when no compatible recorded session can be resumed.
// The reason is included so a fresh continuation is never silent.
func FreshContinuationPrompt(original, reason string) string {
	reason = redact.SanitizeLine(strings.TrimSpace(reason))
	if reason == "" {
		reason = "no compatible session was recorded"
	}
	return "Continue the remaining approved work in a fresh session (no compatible OpenCode session resumed: " + reason + "). Do not redo completed work or replay completed file mutations. Original brief:\n\n" + original
}

// SteerPrompt builds the data-only prompt for a follow-up or change of
// direction applied to a previous run. Resume and fresh continuations are
// distinguished explicitly so compatibility is visible to the operator and
// the executor.
func SteerPrompt(original, followUp string, resume bool, reason string) string {
	followUp = redact.Clean(strings.TrimSpace(followUp))
	if resume {
		return "Continue the approved brief from where the previous run stopped and apply this follow-up / change of direction. Do not redo completed work or replay completed file mutations.\nFollow-up: " + followUp + "\n\nApproved brief:\n\n" + original
	}
	reason = redact.SanitizeLine(strings.TrimSpace(reason))
	if reason == "" {
		reason = "no compatible session was recorded"
	}
	return "Start a fresh continuation (no compatible OpenCode session resumed: " + reason + ") and apply this follow-up / change of direction. Do not silently replay completed work or file mutations.\nFollow-up: " + followUp + "\n\nApproved brief:\n\n" + original
}

// BriefPrompt builds the exact approved prompt from a brief.
func BriefPrompt(b *brief.Brief) string {
	if b == nil {
		return ""
	}
	return b.Render()
}

// CopyToClipboard copies text using the platform clipboard tool when one is
// available. It returns an error with guidance when no tool exists.
func CopyToClipboard(text string) error {
	var candidates [][]string
	switch {
	case isDarwin():
		candidates = [][]string{{"pbcopy"}}
	default:
		candidates = [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "--clipboard", "--input"}}
	}
	for _, c := range candidates {
		if path, err := exec.LookPath(c[0]); err == nil {
			cmd := exec.Command(path, c[1:]...)
			cmd.Stdin = strings.NewReader(text)
			if err := cmd.Run(); err == nil {
				return nil
			}
		}
	}
	return errors.New("no clipboard command found (install pbcopy, wl-copy, xclip, or xsel); text was saved to the run/journal instead")
}

func isDarwin() bool {
	// runtime.GOOS without importing runtime in every caller.
	return os.Getenv("OSTYPE") == "darwin" || fileExists("/usr/bin/pbcopy")
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// SanitizeTranscript redacts a transcript before optional persistence/export.
func SanitizeTranscript(r *state.Run) []byte {
	if r == nil {
		return nil
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "run %s — %s\n", r.ID, r.Status)
	fmt.Fprintf(&sb, "workspace: %s\n", r.Workspace)
	if r.Brief != nil {
		sb.WriteString("\n")
		sb.WriteString(r.Brief.Render())
	}
	sb.WriteString("\n# Activity\n")
	for _, e := range r.Events {
		fmt.Fprintf(&sb, "%s  %-16s %s\n", e.Time.UTC().Format(time.RFC3339), e.Type, redact.SanitizeLine(e.Text))
	}
	return []byte(redact.Clean(sb.String()))
}

// Retention bounds stored data; exposed for doctor/settings display.
func (s *Service) Retention() storage.Retention {
	return storage.Retention{
		MaxRuns:   s.Settings.Retention.MaxRuns,
		MaxEvents: s.Settings.Retention.MaxEvents,
		MaxDiskMB: s.Settings.Retention.MaxDiskMB,
	}
}
