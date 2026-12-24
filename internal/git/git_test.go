package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitCmd(t, dir, "init", "-q")
	gitCmd(t, dir, "config", "user.name", "Test User")
	gitCmd(t, dir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", ".")
	gitCmd(t, dir, "commit", "-q", "-m", "initial")
	return dir
}

func TestObserveChangedSinceAndDiff(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	before := Observe(ctx, dir)
	if !before.IsRepo || before.Head == "" || before.HeadFull == "" || len(before.Files) != 0 {
		t.Fatalf("initial observe: %+v", before)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	after := Observe(ctx, dir)
	changed := ChangedSince(before, after)
	if len(changed) != 2 {
		t.Fatalf("changed=%+v", changed)
	}
	for _, fc := range changed {
		if !fc.Verified || fc.Status == "" {
			t.Fatalf("change not verified: %+v", fc)
		}
	}
	diff, err := WorkingDiff(ctx, dir, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff, "a.txt") || !strings.Contains(diff, "new.txt") || !strings.Contains(diff, "changed") {
		t.Fatalf("diff missing content:\n%s", diff)
	}
	// Cleaning a path is reported as cleaned.
	before2 := after
	if err := os.Remove(filepath.Join(dir, "new.txt")); err != nil {
		t.Fatal(err)
	}
	changed = ChangedSince(before2, Observe(ctx, dir))
	foundCleaned := false
	for _, fc := range changed {
		if fc.Path == "new.txt" && fc.Status == "cleaned" {
			foundCleaned = true
		}
	}
	if !foundCleaned {
		t.Fatalf("expected cleaned new.txt: %+v", changed)
	}
}

func TestAutoCommitSelectiveAndCommitsSince(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	// Pre-existing unrelated modification must not be swept into the commit.
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("pre-existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := Observe(ctx, dir)
	// Run writes and stages its own path; auto-commit must restore index state.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("run change\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	after := Observe(ctx, dir)
	changed := ChangedSince(before, after)
	var paths []string
	for _, c := range changed {
		if c.Status != "cleaned" {
			paths = append(paths, c.Path)
		}
	}
	if len(paths) != 1 || paths[0] != "a.txt" {
		t.Fatalf("paths=%v", paths)
	}
	hash, err := AutoCommit(ctx, dir, CommitMessage("  a very long subject that should be bounded and whitespace normalized\n"), paths)
	if err != nil || hash == "" {
		t.Fatalf("autocommit: %q %v", hash, err)
	}
	commits, err := CommitsSince(ctx, dir, before.HeadFull)
	if err != nil || len(commits) != 1 {
		t.Fatalf("commits: %+v %v", commits, err)
	}
	if !strings.HasPrefix(commits[0].Subject, "prompthelm: a very long subject") || len([]rune(commits[0].Subject)) > 72 {
		t.Fatalf("subject=%q", commits[0].Subject)
	}
	if commits[0].Source != "git" {
		t.Fatalf("source=%q", commits[0].Source)
	}
	status := gitCmd(t, dir, "status", "--porcelain")
	if !strings.Contains(status, "b.txt") {
		t.Fatalf("pre-existing change lost: %q", status)
	}
	if strings.Contains(status, "a.txt") {
		t.Fatalf("committed path still dirty: %q", status)
	}
	if hash2, err := AutoCommit(ctx, dir, "x", nil); err != nil || hash2 != "" {
		t.Fatalf("empty autocommit: %q %v", hash2, err)
	}
}

func TestObserveNonRepoAndCommitMessage(t *testing.T) {
	s := Observe(context.Background(), t.TempDir())
	if s.IsRepo {
		t.Fatalf("temp dir unexpectedly in git repo: %+v", s)
	}
	if got := CommitMessage(""); got != "prompthelm: apply reviewed brief" {
		t.Fatalf("default message: %q", got)
	}
	if _, err := CommitsSince(context.Background(), t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
}

func TestChangedSinceDetectsPreExistingContentChange(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	// Pre-existing modification of b.txt.
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("pre-existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := Observe(ctx, dir)
	// The run edits the already-dirty file again; status code remains M.
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("run edit over pre-existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed := ChangedSince(before, Observe(ctx, dir))
	if len(changed) != 1 || changed[0].Path != "b.txt" || changed[0].Status != "M" || !changed[0].Preexisting {
		t.Fatalf("pre-existing content change not detected: %+v", changed)
	}
	// Identical pre-existing dirty file is not reported as changed.
	if got := ChangedSince(before, before); len(got) != 0 {
		t.Fatalf("unchanged snapshot reported changes: %+v", got)
	}
}
