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
	if strings.Contains(strings.ToLower(commits[0].Subject), "prompthelm") {
		t.Fatalf("commit subject leaked product branding: %q", commits[0].Subject)
	}
	if !strings.HasPrefix(commits[0].Subject, "a very long subject") || len([]rune(commits[0].Subject)) > 72 {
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

func TestCommitMessagesUnbrandedMeaningfulAndConventionPreserving(t *testing.T) {
	cases := []struct {
		name         string
		subject      string
		idx          int
		label        string
		wantContains []string
		wantPrefix   string
		wantExclude  string
	}{
		{
			name:         "plain subject",
			subject:      "  Add safe divide helper  ",
			wantContains: []string{"Add safe divide helper"},
		},
		{
			name:         "step label describes work",
			subject:      "Add safe divide helper",
			idx:          3,
			label:        "Guard zero divisor",
			wantContains: []string{"Guard zero divisor", "Add safe divide helper"},
		},
		{
			name:         "generic step label falls back to subject",
			subject:      "Add safe divide helper",
			idx:          2,
			label:        "step 2",
			wantContains: []string{"Add safe divide helper"},
		},
		{
			name:         "subject conventional prefix preserved",
			subject:      "feat(calc): add divide helper",
			idx:          1,
			label:        "guard zero divisor",
			wantPrefix:   "feat(calc): ",
			wantContains: []string{"guard zero divisor"},
		},
		{
			name:       "label conventional prefix preserved",
			subject:    "Add divide helper",
			idx:        1,
			label:      "fix: guard zero divisor",
			wantPrefix: "fix: ",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := StepCommitMessage(tc.subject, tc.idx, tc.label)
			if strings.Contains(strings.ToLower(msg), "prompthelm") {
				t.Fatalf("subject leaks product branding: %q", msg)
			}
			if tc.wantPrefix != "" && !strings.HasPrefix(msg, tc.wantPrefix) {
				t.Fatalf("subject %q missing prefix %q", msg, tc.wantPrefix)
			}
			for _, want := range tc.wantContains {
				if !strings.Contains(msg, want) {
					t.Fatalf("subject %q missing meaningful work %q", msg, want)
				}
			}
			if len([]rune(msg)) > 100 {
				t.Fatalf("subject not bounded: %d %q", len([]rune(msg)), msg)
			}
		})
	}
	if got := CommitMessage("fix: keep convention"); got != "fix: keep convention" {
		t.Fatalf("CommitMessage altered conventional prefix: %q", got)
	}
}

func TestObserveNonRepoAndCommitMessage(t *testing.T) {
	s := Observe(context.Background(), t.TempDir())
	if s.IsRepo {
		t.Fatalf("temp dir unexpectedly in git repo: %+v", s)
	}
	if got := CommitMessage(""); got != "apply reviewed brief" {
		t.Fatalf("default message: %q", got)
	}
	if strings.Contains(strings.ToLower(CommitMessage("")), "prompthelm") {
		t.Fatalf("default message leaked product branding: %q", CommitMessage(""))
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

func TestObserveSpecialPathsAndAutoCommitUsesLiteralPathspecs(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	// Pre-existing unrelated modification must stay out of the commit even when
	// a run-created filename begins with Git pathspec magic.
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("pre-existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := Observe(ctx, dir)
	special := []string{":(glob)**", "new\nline.txt", `quote "name".txt`}
	for _, name := range special {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o600); err != nil {
			t.Fatalf("write %q: %v", name, err)
		}
	}
	after := Observe(ctx, dir)
	changed := ChangedSince(before, after)
	got := map[string]bool{}
	var paths []string
	for _, c := range changed {
		if c.Status != "cleaned" {
			got[c.Path] = true
			paths = append(paths, c.Path)
		}
	}
	for _, name := range special {
		if !got[name] {
			t.Fatalf("Observe/ChangedSince missing %q: %+v", name, changed)
		}
	}
	if len(paths) != len(special) {
		t.Fatalf("changed paths = %q, want only %q", paths, special)
	}
	if _, err := AutoCommit(ctx, dir, "literal paths", paths); err != nil {
		t.Fatalf("AutoCommit: %v", err)
	}
	committed := gitCmd(t, dir, "show", "--format=", "--name-only", "-z", "HEAD")
	for _, name := range special {
		if !strings.Contains(committed, name) {
			t.Fatalf("commit missing %q in %q", name, committed)
		}
	}
	if strings.Contains(committed, "b.txt") {
		t.Fatalf("pre-existing b.txt was swept into commit: %q", committed)
	}
	if status := gitCmd(t, dir, "status", "--porcelain"); !strings.Contains(status, "b.txt") {
		t.Fatalf("pre-existing change lost: %q", status)
	}
}

func TestObserveAndAutoCommitIgnoreRepoGitConfigCommands(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	markerDir := t.TempDir()
	fsMarker := filepath.Join(markerDir, "fsmonitor-ran")
	script := filepath.Join(t.TempDir(), "fsmonitor.sh")
	body := "#!/bin/sh\nprintf ran >> \"" + fsMarker + "\"\nexit 0\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "config", "core.fsmonitor", script)

	if snap := Observe(ctx, dir); !snap.IsRepo || snap.Err != "" {
		t.Fatalf("Observe failed: %+v", snap)
	}
	if _, err := os.Stat(fsMarker); err == nil {
		t.Fatalf("Observe executed repository core.fsmonitor script")
	}

	hooksDir := t.TempDir()
	hookMarker := filepath.Join(markerDir, "hook-ran")
	hook := "#!/bin/sh\nprintf ran >> \"" + hookMarker + "\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(hooksDir, "pre-commit"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "config", "core.hooksPath", hooksDir)
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("run change\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := AutoCommit(ctx, dir, "safe commit", []string{"a.txt"}); err != nil {
		t.Fatalf("AutoCommit: %v", err)
	}
	if _, err := os.Stat(hookMarker); err == nil {
		t.Fatalf("AutoCommit executed repository hook")
	}
}

func TestObserveIgnoresInjectedGitEnvironment(t *testing.T) {
	dir := initRepo(t)
	other := initRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "other.txt"), []byte("other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, other, "add", "other.txt")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	snap := Observe(context.Background(), dir)
	if !snap.IsRepo || len(snap.Files) != 1 || snap.Files[0].Path != "a.txt" {
		t.Fatalf("Observe followed injected GIT_DIR/GIT_WORK_TREE: %+v", snap)
	}
}

func TestAutoCommitFailureRestoresExactIndex(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	// Stage a pre-existing user change that must survive a failed auto-commit.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("user staged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "a.txt")
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("run change\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	branch := gitCmd(t, dir, "symbolic-ref", "--short", "HEAD")
	lock := filepath.Join(dir, ".git", "refs", "heads", branch+".lock")
	if err := os.WriteFile(lock, []byte("locked"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := AutoCommit(ctx, dir, "fails to lock ref", []string{"b.txt"}); err == nil {
		_ = os.Remove(lock)
		t.Fatal("expected commit failure while ref is locked")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	staged := gitCmd(t, dir, "diff", "--cached", "--name-only")
	if strings.TrimSpace(staged) != "a.txt" {
		t.Fatalf("index not restored: staged=%q", staged)
	}
	status := gitCmd(t, dir, "status", "--porcelain")
	if !strings.Contains(status, " M b.txt") {
		t.Fatalf("auto-commit path left staged/unrestored: %q", status)
	}
	if !strings.Contains(status, "M  a.txt") {
		t.Fatalf("pre-existing staged change lost: %q", status)
	}
}

func TestAutoCommitSubdirectoryWorkspaceUsesRootRelativePaths(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "x.go"), []byte("package sub\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "sub/x.go")
	gitCmd(t, dir, "commit", "-q", "-m", "add sub")
	if err := os.WriteFile(filepath.Join(sub, "x.go"), []byte("package sub\n// changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "unrelated.txt"), []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := Observe(ctx, sub)
	if len(before.Files) != 2 || before.StatusMap["sub/x.go"] == "" {
		t.Fatalf("subdir observe: %+v", before)
	}
	changed := ChangedSince(Snapshot{IsRepo: true, StatusMap: map[string]string{}}, before)
	paths := []string{}
	for _, fc := range changed {
		if fc.Path == "sub/x.go" {
			paths = append(paths, fc.Path)
		}
	}
	if len(paths) != 1 {
		t.Fatalf("subdir changed paths: %+v", changed)
	}
	hash, err := AutoCommit(ctx, sub, "sub change", paths)
	if err != nil || hash == "" {
		t.Fatalf("subdir AutoCommit hash=%q err=%v", hash, err)
	}
	if show := gitCmd(t, dir, "show", "--name-only", "--format=", "HEAD"); strings.TrimSpace(show) != "sub/x.go" {
		t.Fatalf("subdir commit paths = %q", show)
	}
	status := gitCmd(t, dir, "status", "--porcelain")
	if !strings.Contains(status, "?? unrelated.txt") || strings.Contains(status, "x.go") {
		t.Fatalf("subdir status unexpected: %q", status)
	}
}

func TestAutoCommitPreservesStagedRenameAndUnrelatedStagedUntracked(t *testing.T) {
	dir := initRepo(t)
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(dir, "c.txt"), []byte("staged user\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "c.txt")
	if err := os.WriteFile(filepath.Join(dir, "u.txt"), []byte("untracked user\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "mv", "a.txt", "moved.txt")
	// Commit only the rename; unrelated staged/untracked work must survive.
	hash, err := AutoCommit(ctx, dir, "rename a", []string{"moved.txt"})
	if err != nil || hash == "" {
		t.Fatalf("rename AutoCommit hash=%q err=%v", hash, err)
	}
	show := gitCmd(t, dir, "show", "--name-status", "--format=", "HEAD")
	if !strings.Contains(show, "R") || !strings.Contains(show, "a.txt") || !strings.Contains(show, "moved.txt") {
		t.Fatalf("rename commit name-status = %q", show)
	}
	if strings.Contains(show, "c.txt") || strings.Contains(show, "u.txt") {
		t.Fatalf("rename commit swept unrelated work: %q", show)
	}
	status := gitCmd(t, dir, "status", "--porcelain")
	if !strings.Contains(status, "A  c.txt") || !strings.Contains(status, "?? u.txt") {
		t.Fatalf("pre-existing staged/untracked work changed: %q", status)
	}
	if strings.Contains(status, "moved.txt") || strings.Contains(status, "a.txt") {
		t.Fatalf("rename left dirty state: %q", status)
	}
}
