package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/git"
	"github.com/prompthelm/prompthelm/internal/planner"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
	"github.com/prompthelm/prompthelm/internal/storage"
)

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q")
	gitRun(t, dir, "config", "user.name", "Test")
	gitRun(t, dir, "config", "user.email", "test@example.com")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b\n"), 0o600)
	gitRun(t, dir, "add", ".")
	gitRun(t, dir, "commit", "-q", "-m", "base")
	return dir
}

func TestContextCandidatesReadAndIsolate(t *testing.T) {
	ws := newRepo(t)
	os.MkdirAll(filepath.Join(ws, "sub"), 0o700)
	os.WriteFile(filepath.Join(ws, "sub", "calc.go"), []byte("package calc\n"), 0o600)
	os.WriteFile(filepath.Join(ws, "secret.bin"), []byte{0, 1, 2}, 0o600)
	cands := ListContextCandidates(context.Background(), ws)
	found := map[string]int64{}
	for _, c := range cands {
		found[c.Path] = c.Size
	}
	if _, ok := found["sub/calc.go"]; !ok {
		t.Fatalf("missing calc.go in %+v", cands)
	}
	if _, ok := found["a.txt"]; !ok {
		t.Fatalf("missing a.txt in %+v", cands)
	}
	files, err := ReadContextFiles(ws, []string{"a.txt", "sub/calc.go"})
	if err != nil || len(files) != 2 {
		t.Fatalf("read: %+v %v", files, err)
	}
	if _, err := ReadContextFiles(ws, []string{"../x"}); err == nil {
		t.Fatal("expected traversal rejection")
	}
	if _, err := ReadContextFiles(ws, []string{"sub"}); err == nil {
		t.Fatal("expected directory rejection")
	}
	base := t.TempDir()
	dir, err := PrepareIsolatedDir(base, files)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	got, err := os.ReadFile(filepath.Join(dir, "sub", "calc.go"))
	if err != nil || string(got) != "package calc\n" {
		t.Fatalf("isolated file: %q %v", got, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("extra files copied: %v", entries)
	}
	if _, err := PrepareIsolatedDir(base, []planner.ContextFile{{Path: "../escape", Content: []byte("x")}}); err == nil {
		t.Fatal("expected traversal rejection in isolated dir")
	}
}

func TestServiceSettingsTrustAndProject(t *testing.T) {
	ws := newRepo(t)
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	g := settings.Defaults()
	g.Planner = settings.PlannerDemo
	if err := settings.SaveGlobal(paths.ConfigDir, g); err != nil {
		t.Fatal(err)
	}
	// Write repo override before trust: must not apply.
	model := "acme/team/model#fast"
	ac := true
	p := settings.Project{Version: 1, ExecutorModel: &model, AutoCommit: &ac}
	if err := settings.SaveProject(ws, g, p); err != nil {
		t.Fatal(err)
	}
	svc, err := LoadService(paths, ws)
	if err != nil {
		t.Fatal(err)
	}
	if !svc.ProjectOK || svc.Trusted || svc.Settings.ExecutorModel == model || svc.Settings.AutoCommit {
		t.Fatalf("untrusted project applied: %+v", svc.Settings)
	}
	if err := svc.TrustWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if !svc.Trusted || svc.Settings.ExecutorModel != model || !svc.Settings.AutoCommit {
		t.Fatalf("trusted project not applied: %+v", svc.Settings)
	}
	// Reload sees trust.
	svc2, err := LoadService(paths, ws)
	if err != nil || !svc2.Trusted || svc2.Settings.ExecutorModel != model {
		t.Fatalf("reload trust: %+v %v", svc2.Settings, err)
	}
	// Unknown planner gives actionable error.
	if _, err := PlannerFor("bogus"); err == nil {
		t.Fatal("expected unknown planner error")
	}
	name, _, err := svc.ResolvePlanner(true)
	if err != nil || name != settings.PlannerDemo {
		t.Fatalf("demo planner: %q %v", name, err)
	}
}

func TestFinalizeRunGitVerifiedAndAutoCommit(t *testing.T) {
	ws := newRepo(t)
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	svc, err := LoadService(paths, ws)
	if err != nil {
		t.Fatal(err)
	}
	// Pre-existing unrelated change.
	os.WriteFile(filepath.Join(ws, "b.txt"), []byte("preexisting\n"), 0o600)
	before := git.Observe(context.Background(), ws)
	now := time.Now().UTC()
	r := svc.NewRun(now, false, "task")
	r.Brief = &brief.Brief{Title: "Update a", Objective: "Update a"}
	r.BaseHead = before.HeadFull
	r.Preexisting = before.Paths()
	r.AutoCommit = true
	// Simulate executor editing a.txt and leaving it uncommitted.
	os.WriteFile(filepath.Join(ws, "a.txt"), []byte("from run\n"), 0o600)
	svc.FinalizeRunFrom(context.Background(), r, executor.RunResult{ExitCode: 0, Completed: true, SessionID: "ses-x", Usage: event.Usage{InputTokens: event.Int64(10), OutputTokens: event.Int64(5), Source: "test"}}, before)
	if r.Status != state.StatusCompleted || !r.AutoCommitted || len(r.Commits) != 1 {
		t.Fatalf("finalize auto-commit: status=%s auto=%v commits=%+v err=%s", r.Status, r.AutoCommitted, r.Commits, r.Error)
	}
	if len(r.ChangedFiles) == 0 {
		t.Fatal("changed files not recorded")
	}
	status := gitRun(t, ws, "status", "--porcelain")
	if !strings.Contains(status, "b.txt") || strings.Contains(status, "a.txt") {
		t.Fatalf("selective auto-commit status=%q", status)
	}
	if r.SessionID != "ses-x" || r.BaseHead == "" {
		t.Fatalf("run metadata not preserved: %+v", r)
	}
	// Demo run never touches Git verification/autocommit.
	rd := svc.NewRun(now, true, "demo")
	rd.AutoCommit = true
	svc.FinalizeRunFrom(context.Background(), rd, executor.RunResult{ExitCode: 0, Completed: true}, git.Snapshot{})
	if rd.Status != state.StatusCompleted || rd.AutoCommitted || len(rd.Commits) != 0 {
		t.Fatalf("demo finalize mutated: %+v", rd)
	}
}

func TestSaveRunRetentionTranscriptAndSanitize(t *testing.T) {
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	svc, err := LoadService(paths, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc.Settings.Retention.MaxRuns = 2
	svc.Settings.Privacy.Transcripts = true
	now := time.Now().UTC()
	for i := 0; i < 4; i++ {
		r := svc.NewRun(now.Add(time.Duration(i)*time.Second), true, "task")
		r.Brief = &brief.Brief{Objective: "do"}
		var tr []byte
		if i == 3 {
			tr = SanitizeTranscript(r)
			if bytes.Contains(tr, []byte("API_KEY=abcd1234")) {
				t.Fatal("secret not redacted in transcript")
			}
		}
		if err := svc.SaveRun(r, tr); err != nil {
			t.Fatal(err)
		}
	}
	runs, _ := svc.Store.ListRuns()
	if len(runs) != 2 {
		t.Fatalf("retention left %d", len(runs))
	}
}

func TestDoctorAndDemoScriptOffline(t *testing.T) {
	// Strip PATH so only built-in demo works; doctor still succeeds.
	t.Setenv("PATH", t.TempDir())
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	ws := t.TempDir()
	rep := Doctor(context.Background(), paths, ws)
	if !rep.SettingsOK || rep.ConfigDir != paths.ConfigDir || rep.Platform == "" {
		t.Fatalf("doctor report: %+v", rep)
	}
	if rep.OpenCode.Installed || rep.Planners["demo"].Installed != true {
		t.Fatalf("expected missing opencode and builtin demo: %+v", rep)
	}
	var txt bytes.Buffer
	WriteDoctorText(&txt, rep)
	if !strings.Contains(txt.String(), "PromptHelm doctor") || !strings.Contains(txt.String(), "demo") {
		t.Fatalf("doctor text:\n%s", txt.String())
	}
	var js bytes.Buffer
	if err := WriteDoctorJSON(&js, rep); err != nil {
		t.Fatal(err)
	}
	var parsed DoctorReport
	if err := json.Unmarshal(js.Bytes(), &parsed); err != nil || parsed.Workspace != ws {
		t.Fatalf("doctor json: %v %+v", err, parsed)
	}
	var demo bytes.Buffer
	if err := DemoScript(context.Background(), &demo); err != nil {
		t.Fatal(err)
	}
	out := demo.String()
	for _, want := range []string{"offline demo", "Planner asks 2", "Editable execution brief", "Approval gate", "binding hash", "hands-free", "Agents and sessions", "Git commit policy", "Completed (observed)", "prompthelm demo --interactive"} {
		if !strings.Contains(out, want) {
			t.Errorf("demo script missing %q", want)
		}
	}
	// WorkspacePath resolution.
	got, err := WorkspacePath("", ws, settings.Defaults())
	want, _ := filepath.EvalSymlinks(ws)
	if err != nil || got != want {
		t.Fatalf("workspace path: %q want %q %v", got, want, err)
	}
	s := settings.Defaults()
	s.Workspace = ws
	got, err = WorkspacePath("", "/", s)
	if err != nil || got != want {
		t.Fatalf("configured workspace: %q want %q %v", got, want, err)
	}
	if err := CopyToClipboard("hello"); err != nil && !strings.Contains(err.Error(), "clipboard") {
		t.Fatalf("unexpected clipboard error: %v", err)
	}
}

func TestFinalizePreexistingModifiedFileNotSweptIntoAutoCommit(t *testing.T) {
	ws := newRepo(t)
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	svc, err := LoadService(paths, ws)
	if err != nil {
		t.Fatal(err)
	}
	// b.txt already has user changes before the run.
	if err := os.WriteFile(filepath.Join(ws, "b.txt"), []byte("user pre-existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := git.Observe(context.Background(), ws)
	r := svc.NewRun(time.Now().UTC(), false, "task")
	r.Brief = &brief.Brief{Title: "Update", Objective: "Update"}
	r.BaseHead = before.HeadFull
	r.Preexisting = before.Paths()
	r.AutoCommit = true
	// Run edits both the pre-existing dirty file and a new file.
	if err := os.WriteFile(filepath.Join(ws, "b.txt"), []byte("user pre-existing\nrun addition\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "run.txt"), []byte("new from run\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc.FinalizeRunFrom(context.Background(), r, executor.RunResult{ExitCode: 0, Completed: true}, before)
	if !r.AutoCommitted || len(r.Commits) != 1 {
		t.Fatalf("auto-commit: %+v", r)
	}
	status := gitRun(t, ws, "status", "--porcelain")
	if !strings.Contains(status, "b.txt") {
		t.Fatalf("pre-existing modified file swept into commit: %q", status)
	}
	if strings.Contains(status, "run.txt") {
		t.Fatalf("new run file not committed: %q", status)
	}
	var preexistingSeen bool
	for _, fc := range r.ChangedFiles {
		if fc.Path == "b.txt" && fc.Preexisting {
			preexistingSeen = true
		}
	}
	if !preexistingSeen {
		t.Fatalf("pre-existing changed file not marked: %+v", r.ChangedFiles)
	}
}

func TestContextSymlinkContainmentAndDotDotNames(t *testing.T) {
	ws := newRepo(t)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ws, "escape.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "inside.txt"), []byte("inside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("inside.txt", filepath.Join(ws, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "..foo.txt"), []byte("dots\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := ReadContextFile(ws, "link.txt"); err != nil || string(data) != "inside\n" {
		t.Fatalf("internal symlink: %q %v", data, err)
	}
	if _, err := ReadContextFile(ws, "escape.txt"); err == nil {
		t.Fatal("symlink escaping workspace was accepted")
	}
	if _, err := ReadContextFiles(ws, []string{"escape.txt"}); err == nil {
		t.Fatal("ReadContextFiles accepted escaping symlink")
	}
	if data, err := ReadContextFile(ws, "..foo.txt"); err != nil || string(data) != "dots\n" {
		t.Fatalf("..foo name rejected: %q %v", data, err)
	}
	foundDot := false
	for _, c := range ListContextCandidates(context.Background(), ws) {
		if c.Path == "..foo.txt" {
			foundDot = true
		}
	}
	if !foundDot {
		t.Fatal("..foo.txt missing from candidates")
	}
	dir, err := PrepareIsolatedDir(t.TempDir(), []planner.ContextFile{{Path: "..foo.txt", Content: []byte("x")}})
	if err != nil {
		t.Fatalf("PrepareIsolatedDir rejected ..foo.txt: %v", err)
	}
	defer os.RemoveAll(dir)
}

func TestTrustWorkspaceReReadsAndValidatesFreshProject(t *testing.T) {
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	ws := newRepo(t)
	svc, err := LoadService(paths, ws)
	if err != nil {
		t.Fatal(err)
	}
	if svc.ProjectOK || svc.Trusted {
		t.Fatalf("unexpected initial project state: %+v", svc)
	}
	// Create the repository file after the service was loaded; trust must read
	// and apply the current contents, not the cached absent state.
	model, ac := "fresh/model#v", true
	if err := settings.SaveProject(ws, svc.Global, settings.Project{Version: 1, ExecutorModel: &model, AutoCommit: &ac}); err != nil {
		t.Fatal(err)
	}
	if err := svc.TrustWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if !svc.Trusted || !svc.ProjectOK || svc.Settings.ExecutorModel != model || !svc.Settings.AutoCommit {
		t.Fatalf("fresh project not applied: trusted=%v projectOK=%v settings=%+v", svc.Trusted, svc.ProjectOK, svc.Settings)
	}

	// An invalid override must not record trust.
	paths2 := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	ws2 := newRepo(t)
	svc2, err := LoadService(paths2, ws2)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws2, ".prompthelm"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings.ProjectPath(ws2), []byte(`{"version":1,"permissions":"bogus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svc2.TrustWorkspace(ws2); err == nil {
		t.Fatal("invalid repository override was trusted")
	}
	if svc2.Trusted || svc2.Global.IsTrusted(ws2) {
		t.Fatalf("invalid override recorded trust: %+v", svc2)
	}
}

func TestSteerPromptsDistinguishSessionAndFreshAndSanitize(t *testing.T) {
	base := "# Brief\n\nImplement safe divide."
	follow := "Focus on zero divisor API_TOKEN=secretfollow123"
	session := SteerPrompt(base, follow, true, "should not be used for session")
	if !strings.HasPrefix(session, "Continue the approved brief from where the previous run stopped") {
		t.Fatalf("session prompt prefix wrong: %q", session)
	}
	if !strings.Contains(session, "Follow-up: Focus on zero divisor") || !strings.Contains(session, base) {
		t.Fatalf("session prompt missing follow-up/brief: %q", session)
	}
	if strings.Contains(session, "secretfollow123") || strings.Contains(session, "fresh session") {
		t.Fatalf("session prompt leaked reason/secret: %q", session)
	}
	fresh := SteerPrompt(base, follow, false, "model changed API_TOKEN=secretreason123")
	if !strings.HasPrefix(fresh, "Start a fresh continuation (no compatible OpenCode session resumed: model changed") {
		t.Fatalf("fresh prompt prefix wrong: %q", fresh)
	}
	if strings.Contains(fresh, "secretfollow123") || strings.Contains(fresh, "secretreason123") {
		t.Fatalf("fresh prompt not sanitized: %q", fresh)
	}
	if !strings.Contains(fresh, "[REDACTED]") {
		t.Fatalf("fresh prompt missing redaction marker: %q", fresh)
	}
	cont := FreshContinuationPrompt(base, "workspace changed")
	if !strings.HasPrefix(cont, "Continue the remaining approved work in a fresh session (no compatible OpenCode session resumed: workspace changed)") {
		t.Fatalf("fresh continuation prompt wrong: %q", cont)
	}
	emptyReason := FreshContinuationPrompt(base, "")
	if !strings.Contains(emptyReason, "no compatible session was recorded") {
		t.Fatalf("empty reason fallback missing: %q", emptyReason)
	}
}
