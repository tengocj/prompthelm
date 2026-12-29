// Package git observes the target repository using git argument arrays. It
// never rewrites history and never discards pre-existing changes.
package git

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/state"
)

// FileStatus is one porcelain status entry.
type FileStatus struct {
	Code string `json:"code"`
	Path string `json:"path"`
}

// Snapshot is the observed repository state at one point in time.
type Snapshot struct {
	IsRepo    bool              `json:"is_repo"`
	Root      string            `json:"root,omitempty"`
	Branch    string            `json:"branch,omitempty"`
	Head      string            `json:"head,omitempty"`
	HeadFull  string            `json:"head_full,omitempty"`
	Files     []FileStatus      `json:"files,omitempty"`
	StatusMap map[string]string `json:"-"`
	// Fingerprints content-hashes each dirty path so a pre-existing modified
	// file that is changed again during a run is still observed as changed.
	Fingerprints map[string]string `json:"-"`
	Err          string            `json:"error,omitempty"`
}

func (s Snapshot) fingerprint(path string) string {
	if s.Fingerprints != nil {
		if v, ok := s.Fingerprints[path]; ok {
			return v
		}
	}
	return ""
}

func fileFingerprint(root, rel string) string {
	full := filepath.Join(root, filepath.FromSlash(rel))
	data, err := os.ReadFile(full)
	if err != nil {
		return "missing"
	}
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// Paths returns the status paths sorted as observed.
func (s Snapshot) Paths() []string {
	out := make([]string, 0, len(s.Files))
	for _, f := range s.Files {
		out = append(out, f.Path)
	}
	return out
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Disable repository-controlled fsmonitor and hooks so observing or
	// auto-committing in an untrusted checkout cannot execute local scripts.
	// Callers must still opt into hooks explicitly if that is ever wanted.
	gitArgs := append([]string{
		"-C", dir,
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgsign=false",
	}, args...)
	cmd := exec.CommandContext(cctx, "git", gitArgs...)
	cmd.Env = append(baseEnv(), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_LITERAL_PATHSPECS=1")
	// Run git in its own process group and kill the whole group on timeout so
	// helper children (pagers, fsmonitor, hooks) cannot leak past the timeout.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), errors.New(msg)
	}
	return out.String(), nil
}

func baseEnv() []string {
	// Keep the user's environment so user git config and PATH work, but drop
	// repository/config injection variables that can redirect observation to a
	// different repository or inject untrusted config.
	var out []string
	for _, kv := range environ() {
		name := kv
		if i := strings.IndexByte(name, '='); i >= 0 {
			name = name[:i]
		}
		switch name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE",
			"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
			"GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0",
			"GIT_CONFIG_VALUE_0", "GIT_PREFIX", "GIT_NAMESPACE",
			"GIT_CEILING_DIRECTORIES":
			continue
		}
		if strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// Observe observes branch, HEAD, and working tree status.
func Observe(ctx context.Context, dir string) Snapshot {
	s := Snapshot{StatusMap: map[string]string{}, Fingerprints: map[string]string{}}
	if dir == "" {
		s.Err = "no workspace directory"
		return s
	}
	inside, err := runGit(ctx, dir, "rev-parse", "--is-inside-work-tree")
	if err != nil || strings.TrimSpace(inside) != "true" {
		if err != nil {
			s.Err = err.Error()
		}
		return s
	}
	s.IsRepo = true
	if root, err := runGit(ctx, dir, "rev-parse", "--show-toplevel"); err == nil {
		s.Root = strings.TrimSpace(root)
	}
	if branch, err := runGit(ctx, dir, "branch", "--show-current"); err == nil {
		s.Branch = strings.TrimSpace(branch)
	}
	if head, err := runGit(ctx, dir, "rev-parse", "--short", "HEAD"); err == nil {
		s.Head = strings.TrimSpace(head)
	}
	if headFull, err := runGit(ctx, dir, "rev-parse", "HEAD"); err == nil {
		s.HeadFull = strings.TrimSpace(headFull)
	}
	// -z keeps paths verbatim (no C-style quoting or rename arrows), including
	// names with spaces, quotes, tabs, or newlines. Rename/copy records are
	// followed by the original path, which is skipped here.
	status, err := runGit(ctx, dir, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		s.Err = err.Error()
		return s
	}
	records := strings.Split(status, "\x00")
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if len(rec) < 4 || rec[2] != ' ' {
			continue
		}
		code := rec[:2]
		path := rec[3:]
		if code[0] == 'R' || code[0] == 'C' {
			i++ // skip the original path record
		}
		if path == "" {
			continue
		}
		s.Files = append(s.Files, FileStatus{Code: code, Path: path})
		s.StatusMap[path] = code
	}
	for _, f := range s.Files {
		s.Fingerprints[f.Path] = fileFingerprint(s.Root, f.Path)
	}
	return s
}

// ChangedSince returns paths whose status or dirty content changed between
// before and after (including new paths). Paths that were already dirty before
// the run are marked Preexisting so callers can avoid sweeping unrelated hunks
// into an optional auto-commit.
func ChangedSince(before, after Snapshot) []state.FileChange {
	var out []state.FileChange
	seen := map[string]bool{}
	for _, f := range after.Files {
		seen[f.Path] = true
		prevCode, existed := before.StatusMap[f.Path]
		statusChanged := !existed || prevCode != f.Code
		contentChanged := before.fingerprint(f.Path) != after.fingerprint(f.Path)
		if statusChanged || contentChanged {
			out = append(out, state.FileChange{
				Path: f.Path, Status: strings.TrimSpace(f.Code), Verified: true, Preexisting: existed,
			})
		}
	}
	for _, f := range before.Files {
		if !seen[f.Path] {
			// Path was cleaned up, committed, or reverted during the run.
			out = append(out, state.FileChange{Path: f.Path, Status: "cleaned", Verified: true, Preexisting: true})
		}
	}
	return out
}

// CommitsSince returns Git-verified commits reachable from HEAD but not base.
func CommitsSince(ctx context.Context, dir, base string) ([]state.Commit, error) {
	if base == "" {
		return nil, nil
	}
	out, err := runGit(ctx, dir, "log", "--reverse", "--format=%H%x1f%h%x1f%s%x1f%cI", base+"..HEAD")
	if err != nil {
		return nil, err
	}
	var commits []state.Commit
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Split(line, "\x1f")
		if len(parts) < 3 {
			continue
		}
		c := state.Commit{Hash: parts[1], Subject: parts[2], Source: "git", Time: time.Now().UTC()}
		if len(parts) >= 4 {
			if t, err := time.Parse(time.RFC3339, parts[3]); err == nil {
				c.Time = t
			}
		}
		if len(parts[0]) >= 12 {
			c.Hash = parts[0][:12]
		}
		commits = append(commits, c)
	}
	return commits, nil
}

// WorkingDiff returns a dense, bounded view of working tree status and diff.
// It never includes untrusted terminal escapes; color is disabled.
func WorkingDiff(ctx context.Context, dir string, maxBytes int) (string, error) {
	if maxBytes <= 0 {
		maxBytes = 256 * 1024
	}
	status, _ := runGit(ctx, dir, "status", "--short", "--branch", "--untracked-files=all")
	stat, _ := runGit(ctx, dir, "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--stat")
	diff, err := runGit(ctx, dir, "diff", "--no-color", "--no-ext-diff", "--no-textconv")
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	sb.WriteString("$ git status --short --branch\n")
	sb.WriteString(strings.TrimRight(status, "\n") + "\n\n")
	sb.WriteString("$ git diff --stat\n")
	if strings.TrimSpace(stat) == "" {
		sb.WriteString("(no unstaged tracked changes)\n")
	} else {
		sb.WriteString(strings.TrimRight(stat, "\n") + "\n")
	}
	sb.WriteString("\n$ git diff --no-color\n")
	if strings.TrimSpace(diff) == "" {
		sb.WriteString("(clean tracked working tree; see status for untracked/staged entries)\n")
	} else {
		sb.WriteString(strings.TrimRight(diff, "\n") + "\n")
	}
	if len(sb.String()) > maxBytes {
		b := []byte(sb.String()[:maxBytes])
		return string(b) + "\n… diff truncated at retention bound …\n", nil
	}
	return sb.String(), nil
}

// AutoCommit commits only the given paths after a run. It is called only when
// the user enabled auto-commit explicitly. It returns the new commit hash, or
// "" if there was nothing to commit.
func AutoCommit(ctx context.Context, dir, message string, paths []string) (string, error) {
	if len(paths) == 0 {
		return "", nil
	}
	// Observed paths are repository-root relative. Run staging and committing
	// from the repository root so a workspace rooted in a subdirectory still
	// resolves those pathspecs exactly once (git -C <subdir> would reinterpret
	// them relative to the subdirectory).
	root := dir
	if top, err := runGit(ctx, dir, "rev-parse", "--show-toplevel"); err == nil && strings.TrimSpace(top) != "" {
		root = strings.TrimSpace(top)
	}
	addPaths := uniqueSorted(paths)
	if len(addPaths) == 0 {
		return "", nil
	}
	// A staged rename/copy is recorded by porcelain only at its destination
	// path (the source is a separate NUL record). Include the source path in
	// the commit pathspec so committing the destination does not leave the
	// deletion behind. The source may no longer exist in the worktree, so it
	// is only added to the commit pathspec, not to `git add`.
	commitPaths := uniqueSorted(expandRenameSources(ctx, root, append([]string(nil), addPaths...)))
	// Snapshot the real index before staging anything so a failed add or
	// commit restores the exact pre-existing index (including already-staged
	// changes and unborn repositories with no HEAD to reset against).
	indexPath, indexData, indexExisted := snapshotIndex(ctx, root)
	restore := func() {
		restoreIndex(root, indexPath, indexData, indexExisted)
	}
	args := append([]string{"add", "-A", "--"}, addPaths...)
	if _, err := runGit(ctx, root, args...); err != nil {
		restore()
		return "", fmt.Errorf("git add: %w", err)
	}
	if message == "" {
		message = "apply reviewed brief"
	}
	commitArgs := append([]string{"commit", "-m", message, "--"}, commitPaths...)
	if _, err := runGit(ctx, root, commitArgs...); err != nil {
		restore()
		return "", fmt.Errorf("git commit: %w", err)
	}
	head, err := runGit(ctx, root, "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(head), nil
}

// expandRenameSources adds the source path of staged rename/copy records whose
// destination is one of paths. Plain moves show up as independent deleted and
// untracked records already, while `git mv`/staged renames only expose the
// destination through Observe.
func expandRenameSources(ctx context.Context, root string, paths []string) []string {
	wanted := make(map[string]bool, len(paths))
	for _, p := range paths {
		wanted[p] = true
	}
	status, err := runGit(ctx, root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return paths
	}
	records := strings.Split(status, "\x00")
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if len(rec) < 4 || rec[2] != ' ' {
			continue
		}
		code := rec[:2]
		dest := rec[3:]
		if code[0] == 'R' || code[0] == 'C' {
			if i+1 < len(records) {
				orig := records[i+1]
				i++
				if wanted[dest] && orig != "" && !wanted[orig] {
					paths = append(paths, orig)
					wanted[orig] = true
				}
			}
		}
	}
	return paths
}

func uniqueSorted(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// snapshotIndex reads the repository index file before an auto-commit so a
// failure can restore the exact staged state rather than unstaging user work.
func snapshotIndex(ctx context.Context, dir string) (string, []byte, bool) {
	rel, err := runGit(ctx, dir, "rev-parse", "--git-path", "index")
	if err != nil {
		return "", nil, false
	}
	p := strings.TrimSpace(rel)
	if p == "" {
		return "", nil, false
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return p, nil, false
	}
	return p, data, true
}

func restoreIndex(dir, indexPath string, data []byte, existed bool) {
	if indexPath == "" {
		return
	}
	if !existed {
		_ = os.Remove(indexPath)
		return
	}
	tmp := indexPath + ".prompthelm-restore"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, indexPath); err != nil {
		_ = os.Remove(tmp)
	}
}

var (
	genericStepLabelPattern = regexp.MustCompile(`(?i)^(?:step|subtask)\s+\d+[.:)\-]?$`)
	conventionalPrefixRE    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*(?:\([^)]*\))?!?:[ \t]*`)
)

// StepCommitMessage builds a bounded, data-only commit subject for a commit
// created at an observed step boundary. The planned step label describes the
// actual work; a generic/empty label falls back to the brief subject. Existing
// conventional-commit prefixes on the label or brief subject are preserved.
func StepCommitMessage(subject string, idx int, label string) string {
	base := CommitMessage(subject)
	detail := strings.Join(strings.Fields(redact.Clean(label)), " ")
	if genericStepLabel(detail) {
		detail = ""
	}
	var msg string
	switch {
	case detail != "" && conventionalPrefix(detail) != "":
		// The planned step already carries a repository commit convention.
		msg = detail
	case detail != "":
		if prefix := conventionalPrefix(base); prefix != "" {
			msg = prefix + detail
		} else if strings.EqualFold(detail, strings.TrimSuffix(base, "…")) {
			msg = fmt.Sprintf("step %d: %s", idx, detail)
		} else {
			msg = fmt.Sprintf("step %d: %s — %s", idx, detail, base)
		}
	case conventionalPrefix(base) != "":
		msg = base
	default:
		msg = fmt.Sprintf("step %d: %s", idx, base)
	}
	r := []rune(msg)
	if len(r) > 100 {
		msg = string(r[:99]) + "…"
	}
	return msg
}

func genericStepLabel(label string) bool {
	label = strings.TrimSpace(label)
	if label == "" || strings.EqualFold(label, "step") || strings.EqualFold(label, "step.") {
		return true
	}
	return genericStepLabelPattern.MatchString(label)
}

func conventionalPrefix(subject string) string {
	return conventionalPrefixRE.FindString(subject)
}

// CommitMessage builds a bounded, data-only commit subject from a brief title
// or objective without injecting product branding. Existing conventional
// prefixes are preserved as-is.
func CommitMessage(subject string) string {
	s := strings.Join(strings.Fields(redact.Clean(subject)), " ")
	if s == "" {
		s = "apply reviewed brief"
	}
	r := []rune(s)
	if len(r) > 60 {
		s = string(r[:59]) + "…"
	}
	return s
}
