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
	r.AutoCommit = s.Settings.AutoCommit
	snap := git.Observe(context.Background(), s.Workspace)
	r.BaseHead = snap.Head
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
		return
	}
	// Git verification: commits and working changes are observed, not assumed.
	if before.IsRepo || s.Git.IsRepo {
		if commits, err := git.CommitsSince(ctx, r.Workspace, r.BaseHead); err == nil {
			for _, c := range commits {
				r.AddCommit(c)
			}
		}
		after := git.Observe(ctx, r.Workspace)
		r.ChangedFiles = git.ChangedSince(before, after)
		if status == state.StatusCompleted && r.AutoCommit && len(r.ChangedFiles) > 0 {
			if len(r.Commits) == 0 {
				paths := make([]string, 0, len(r.ChangedFiles))
				for _, fc := range r.ChangedFiles {
					// Skip paths that were already dirty before the run: committing
					// them as a whole file could sweep pre-existing hunks. They stay
					// as Git-verified changed evidence for manual review.
					if fc.Status != "cleaned" && !fc.Preexisting {
						paths = append(paths, fc.Path)
					}
				}
				subject := ""
				if r.Brief != nil {
					subject = r.Brief.Title
					if subject == "" {
						subject = r.Brief.Objective
					}
				}
				if hash, err := git.AutoCommit(ctx, r.Workspace, git.CommitMessage(subject), paths); err != nil {
					r.Error = "auto-commit failed: " + redact.SanitizeLine(err.Error())
					r.AutoCommitted = false
				} else if hash != "" {
					r.AutoCommitted = true
					r.AddCommit(state.Commit{Hash: hash, Subject: git.CommitMessage(subject), Source: "git", Time: now})
				}
			}
			if commits, err := git.CommitsSince(ctx, r.Workspace, r.BaseHead); err == nil {
				for _, c := range commits {
					r.AddCommit(c)
				}
			}
		}
	}
	r.Finish(status, now, errMsg)
}

// ResumePrompt is the data-only prompt used when resuming a session.
func ResumePrompt(original string, interrupted bool) string {
	if !interrupted {
		return original
	}
	return "Continue the approved brief from where the previous run stopped. Do not redo completed work or replay file mutations. Original brief:\n\n" + original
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
