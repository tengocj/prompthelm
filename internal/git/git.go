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
	"strings"
	"time"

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
	cmd := exec.CommandContext(cctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(baseEnv(), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0")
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
	// Keep the user's environment so git config, signing, and PATH work, but
	// never invoke a shell or prompt interactively.
	return environ()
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
	status, err := runGit(ctx, dir, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		s.Err = err.Error()
		return s
	}
	for _, line := range strings.Split(status, "\n") {
		if len(line) < 4 {
			continue
		}
		code := line[:2]
		path := strings.TrimSpace(line[3:])
		if i := strings.Index(path, " -> "); i >= 0 {
			path = path[i+4:]
		}
		path = strings.Trim(path, "\"")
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
	stat, _ := runGit(ctx, dir, "diff", "--no-color", "--stat")
	diff, err := runGit(ctx, dir, "diff", "--no-color")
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
	args := append([]string{"add", "-A", "--"}, paths...)
	if _, err := runGit(ctx, dir, args...); err != nil {
		return "", fmt.Errorf("git add: %w", err)
	}
	if message == "" {
		message = "prompthelm: apply reviewed brief"
	}
	commitArgs := append([]string{"commit", "-m", message, "--"}, paths...)
	if _, err := runGit(ctx, dir, commitArgs...); err != nil {
		return "", fmt.Errorf("git commit: %w", err)
	}
	head, err := runGit(ctx, dir, "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(head), nil
}

// CommitMessage builds a bounded, data-only commit subject from a brief title
// or objective.
func CommitMessage(subject string) string {
	s := strings.Join(strings.Fields(subject), " ")
	if s == "" {
		s = "apply reviewed brief"
	}
	r := []rune(s)
	if len(r) > 60 {
		s = string(r[:59]) + "…"
	}
	return "prompthelm: " + s
}
