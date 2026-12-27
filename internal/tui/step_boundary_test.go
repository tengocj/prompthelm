package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/git"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
	"github.com/prompthelm/prompthelm/internal/storage"
)

type stepPolicyHarness struct {
	t      *testing.T
	m      *Model
	r      *state.Run
	ws     string
	before git.Snapshot
	runGit func(args ...string) string
}

func newStepPolicyHarness(t *testing.T, steps []string, setup func(ws string)) *stepPolicyHarness {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	ws := newProviderWorkspace(t)
	if setup != nil {
		setup(ws)
	}
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", ws}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	m := New(Options{Paths: paths, Workspace: ws, NoColor: true, Now: time.Now})
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	m.svc.Settings.GitPolicy = settings.GitPolicyStep
	m.svc.Settings.AutoCommit = true
	before := git.Observe(context.Background(), ws)
	if !before.IsRepo {
		t.Fatalf("harness workspace not a repo: %+v", before)
	}
	r := m.svc.NewRun(time.Now().UTC(), false, "step boundary task")
	r.Workspace = ws
	r.Brief = &brief.Brief{Title: "Step boundary task", Objective: "step boundary task", Steps: steps}
	r.BaseHead = before.HeadFull
	r.Preexisting = before.Paths()
	r.Status = state.StatusRunning
	r.GitPolicy = settings.GitPolicyStep
	r.AutoCommit = true
	m.run = r
	m.activeRun = r
	m.running = true
	m.mode = ModeRunning
	m.runBase = before
	m.stepBase = before
	m.stepBases = map[string]git.Snapshot{r.ID: before}
	return &stepPolicyHarness{t: t, m: m, r: r, ws: ws, before: before, runGit: runGit}
}

func (h *stepPolicyHarness) ingest(e event.Event, pumpCmd bool) {
	h.t.Helper()
	cmd := h.m.ingestEvent(h.r, e)
	if pumpCmd {
		pump(h.m, cmd)
	}
}

func (h *stepPolicyHarness) started(idx int, id string) event.Event {
	return event.Event{ID: id, Time: time.Now(), Type: event.StepStarted, AgentID: "executor:main", Name: "step", Status: "started", Data: map[string]any{"index": idx, "kind": "planned_step"}}
}

func (h *stepPolicyHarness) completed(idx int, id string) event.Event {
	return event.Event{ID: id, Time: time.Now(), Type: event.StepCompleted, AgentID: "executor:main", Name: "step", Status: "completed", Data: map[string]any{"index": idx, "kind": "planned_step"}}
}

func TestStepPolicyIngestMultiStepDuplicateMalformedOutOfOrder(t *testing.T) {
	h := newStepPolicyHarness(t, []string{"one", "two", "three"}, func(ws string) {
		if err := os.WriteFile(filepath.Join(ws, "user.txt"), []byte("pre-existing\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	// Step 1 changes a new file and a pre-existing dirty file.
	h.ingest(h.started(1, "s1-start"), false)
	if err := os.WriteFile(filepath.Join(h.ws, "one.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.ws, "user.txt"), []byte("pre-existing\nrun addition\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ingest(h.completed(1, "s1-complete"), true)
	// Duplicate boundaries are idempotent and must not create another commit.
	h.ingest(h.started(1, "s1-start-dup"), true)
	h.ingest(h.completed(1, "s1-complete-dup"), true)
	step1 := h.r.StepByIndex(1)
	if step1 == nil || step1.Commit == "" || len(h.r.Commits) != 1 || h.r.Commits[0].Trigger != "auto-step" || h.r.Commits[0].Step != 1 {
		t.Fatalf("step1 commit wrong: step=%+v commits=%+v", step1, h.r.Commits)
	}

	// Malformed indices are ignored: no new boundary, no implicit fallback, no
	// evidence queue entry, and no commit of another step.
	for i, bad := range []any{0, -2, 1.5, "bad", nil} {
		e := event.Event{ID: "bad-" + string(rune('a'+i)), Time: time.Now(), Type: event.StepCompleted, AgentID: "executor:main", Name: "step", Status: "completed", Data: map[string]any{"index": bad}}
		if cmd := h.m.ingestEvent(h.r, e); cmd != nil {
			t.Fatalf("malformed boundary %#v queued evidence", bad)
		}
	}
	if len(h.r.Steps) != 1 || len(h.r.Commits) != 1 || h.m.stepEvidenceBusy || len(h.m.stepQueue) != 0 {
		t.Fatalf("malformed boundary changed evidence: steps=%+v commits=%+v busy=%v queue=%+v", h.r.Steps, h.r.Commits, h.m.stepEvidenceBusy, h.m.stepQueue)
	}

	// Completion before start (out of order) still correlates to index 2; a
	// delayed start fills the timestamp without reopening or duplicating work.
	if err := os.WriteFile(filepath.Join(h.ws, "two.txt"), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ingest(h.completed(2, "s2-complete"), true)
	h.ingest(h.started(2, "s2-start-late"), true)
	step2 := h.r.StepByIndex(2)
	if step2 == nil || !step2.Explicit || step2.Commit == "" || step2.StartedAt.IsZero() || len(h.r.Commits) != 2 {
		t.Fatalf("out-of-order boundary wrong: step=%+v commits=%+v", step2, h.r.Commits)
	}
	if h.r.Commits[0].Hash == h.r.Commits[1].Hash || h.r.Commits[1].Step != 2 {
		t.Fatalf("step commits not distinct/correlated: %+v", h.r.Commits)
	}

	// A step with no file changes completes without an empty commit.
	h.ingest(h.started(3, "s3-start"), false)
	h.ingest(h.completed(3, "s3-complete"), true)
	step3 := h.r.StepByIndex(3)
	if step3 == nil || step3.Status != "completed" || !step3.Explicit || step3.Commit != "" || step3.FinalizedAt.IsZero() || len(h.r.Commits) != 2 {
		t.Fatalf("no-change step produced empty/wrong evidence: step=%+v commits=%+v", step3, h.r.Commits)
	}
	// Pre-existing dirty path remains uncommitted throughout.
	status := h.runGit("status", "--porcelain")
	if strings.Contains(status, "one.txt") || strings.Contains(status, "two.txt") || !strings.Contains(status, "user.txt") {
		t.Fatalf("working tree evidence wrong: %q", status)
	}
	if h.runGit("show", "--name-only", "--format=", h.r.Commits[0].Hash) != "one.txt" {
		t.Fatalf("step1 commit swept unexpected paths: %q", h.runGit("show", "--name-only", "--format=", h.r.Commits[0].Hash))
	}
}

func TestStepPolicyFinalizationProcessesPendingBoundaryBeforeTrailing(t *testing.T) {
	h := newStepPolicyHarness(t, []string{"one"}, nil)
	if err := os.WriteFile(filepath.Join(h.ws, "pending.txt"), []byte("pending\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Append the boundary directly without ingest so the TUI finalization path
	// must discover and serialize the still-pending completed boundary.
	h.r.Append(h.started(1, "pending-start"), 100)
	h.r.Append(h.completed(1, "pending-complete"), 100)
	h.m.pendingResult = &executor.RunResult{ExitCode: 0, Completed: true}
	h.m.eventsClosed = true
	pump(h.m, h.m.maybeFinalizeRun())
	step := h.r.StepByIndex(1)
	if step == nil || step.Commit == "" || step.FinalizedAt.IsZero() {
		t.Fatalf("pending boundary was not finalized before trailing work: step=%+v commits=%+v", step, h.r.Commits)
	}
	var stepCommit, endCommit bool
	for _, c := range h.r.Commits {
		if c.Trigger == "auto-step" && c.Step == 1 {
			stepCommit = true
		}
		if c.Trigger == "auto-end" {
			endCommit = true
		}
	}
	if !stepCommit {
		t.Fatalf("pending boundary committed as trailing work instead of auto-step: %+v", h.r.Commits)
	}
	if endCommit {
		t.Fatalf("unexpected auto-end commit after pending boundary consumed changes: %+v", h.r.Commits)
	}
	status := h.runGit("status", "--porcelain")
	if strings.Contains(status, "pending.txt") {
		t.Fatalf("pending boundary left path dirty: %q", status)
	}
}

func TestStepPolicyTrailingChangesCommitSeparately(t *testing.T) {
	h := newStepPolicyHarness(t, []string{"one"}, nil)
	if err := os.WriteFile(filepath.Join(h.ws, "step.txt"), []byte("step\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ingest(h.started(1, "s1-start"), false)
	h.ingest(h.completed(1, "s1-complete"), true)
	if len(h.r.Commits) != 1 || h.r.Commits[0].Trigger != "auto-step" {
		t.Fatalf("step commit missing: %+v", h.r.Commits)
	}
	if err := os.WriteFile(filepath.Join(h.ws, "trailing.txt"), []byte("trailing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.m.pendingResult = &executor.RunResult{ExitCode: 0, Completed: true}
	h.m.eventsClosed = true
	pump(h.m, h.m.maybeFinalizeRun())
	if h.r.Status != state.StatusCompleted || len(h.r.Commits) != 2 {
		t.Fatalf("finalization commits wrong: status=%s commits=%+v", h.r.Status, h.r.Commits)
	}
	if h.r.Commits[0].Trigger != "auto-step" || h.r.Commits[1].Trigger != "auto-end" {
		t.Fatalf("commit ordering/triggers wrong: %+v", h.r.Commits)
	}
	if got := h.runGit("show", "--name-only", "--format=", h.r.Commits[0].Hash); got != "step.txt" {
		t.Fatalf("step commit files=%q", got)
	}
	if got := h.runGit("show", "--name-only", "--format=", h.r.Commits[1].Hash); got != "trailing.txt" {
		t.Fatalf("trailing commit files=%q", got)
	}
}

func TestStepPolicyLateExplicitUpgradeReopensBaseline(t *testing.T) {
	h := newStepPolicyHarness(t, []string{"one"}, nil)
	if err := os.WriteFile(filepath.Join(h.ws, "late.txt"), []byte("late\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Implicit boundary is finalized as skipped and advances the baseline.
	h.ingest(event.Event{ID: "imp-start", Time: time.Now(), Type: event.StepStarted, AgentID: "executor:main", Name: "step", Status: "started"}, false)
	h.ingest(event.Event{ID: "imp-complete", Time: time.Now(), Type: event.StepCompleted, AgentID: "executor:main", Name: "step", Status: "completed"}, true)
	step := h.r.StepByIndex(1)
	if step == nil || step.Explicit || step.Commit != "" || len(h.r.Commits) != 0 || step.FinalizedAt.IsZero() || step.SkipReason == "" {
		t.Fatalf("implicit boundary evidence wrong: step=%+v commits=%+v", step, h.r.Commits)
	}
	// A late explicit start upgrades the completed implicit boundary; the TUI
	// must reuse the original boundary baseline to commit the skipped changes.
	h.ingest(h.started(1, "late-start"), true)
	step = h.r.StepByIndex(1)
	if step == nil || !step.Explicit || step.Commit == "" || len(h.r.Commits) != 1 || h.r.Commits[0].Trigger != "auto-step" || step.SkipReason != "" {
		t.Fatalf("late explicit upgrade did not commit from original baseline: step=%+v commits=%+v", step, h.r.Commits)
	}
	if status := h.runGit("status", "--porcelain"); strings.Contains(status, "late.txt") {
		t.Fatalf("late explicit upgrade left path dirty: %q", status)
	}
}

func TestStepPolicyExplicitUpgradeDuringInFlightEvidence(t *testing.T) {
	h := newStepPolicyHarness(t, []string{"one"}, nil)
	if err := os.WriteFile(filepath.Join(h.ws, "inflight.txt"), []byte("inflight\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ingest(event.Event{ID: "imp-start", Time: time.Now(), Type: event.StepStarted, AgentID: "executor:main", Name: "step", Status: "started"}, false)
	cmd := h.m.ingestEvent(h.r, event.Event{ID: "imp-complete", Time: time.Now(), Type: event.StepCompleted, AgentID: "executor:main", Name: "step", Status: "completed"})
	if cmd == nil || !h.m.stepEvidenceBusy {
		t.Fatalf("implicit evidence was not started: cmd=%v busy=%v", cmd != nil, h.m.stepEvidenceBusy)
	}
	// Explicit correlation arrives while the implicit collection is in flight;
	// the pending key suppresses a duplicate task, so the completed result must
	// detect the upgrade and re-collect explicitly from the saved baseline.
	h.ingest(h.started(1, "explicit-inflight-start"), true)
	if step := h.r.StepByIndex(1); step == nil || !step.Explicit {
		t.Fatalf("late explicit start did not upgrade in-flight step: %+v", step)
	}
	pump(h.m, cmd)
	step := h.r.StepByIndex(1)
	if step == nil || !step.Explicit || step.Commit == "" || len(h.r.Commits) != 1 || h.r.Commits[0].Trigger != "auto-step" {
		t.Fatalf("in-flight explicit upgrade lost evidence: step=%+v commits=%+v busy=%v queue=%+v", step, h.r.Commits, h.m.stepEvidenceBusy, h.m.stepQueue)
	}
	if status := h.runGit("status", "--porcelain"); strings.Contains(status, "inflight.txt") {
		t.Fatalf("in-flight upgrade left path dirty: %q", status)
	}
}

func TestStepPolicyInterruptedRunKeepsCompletedBoundaryAndNoFabricatedTrailing(t *testing.T) {
	h := newStepPolicyHarness(t, []string{"one", "two"}, nil)
	if err := os.WriteFile(filepath.Join(h.ws, "done.txt"), []byte("done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ingest(h.started(1, "s1-start"), false)
	h.ingest(h.completed(1, "s1-complete"), true)
	if len(h.r.Commits) != 1 {
		t.Fatalf("completed step commit missing: %+v", h.r.Commits)
	}
	// Step 2 begins and changes a file but the run is interrupted before its
	// boundary completes; no trailing commit or fabricated completion is allowed.
	if err := os.WriteFile(filepath.Join(h.ws, "partial.txt"), []byte("partial\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ingest(h.started(2, "s2-start"), false)
	h.m.pendingResult = &executor.RunResult{Cancelled: true, ExitCode: 1, Error: "cancelled"}
	h.m.eventsClosed = true
	pump(h.m, h.m.maybeFinalizeRun())
	if h.r.Status != state.StatusCancelled || len(h.r.Commits) != 1 {
		t.Fatalf("interrupted finalization wrong: status=%s commits=%+v", h.r.Status, h.r.Commits)
	}
	step2 := h.r.StepByIndex(2)
	if step2 == nil || step2.Status != "started" || step2.Commit != "" {
		t.Fatalf("interrupted step fabricated completion/commit: %+v", step2)
	}
	if status := h.runGit("status", "--porcelain"); !strings.Contains(status, "partial.txt") {
		t.Fatalf("interrupted trailing work was unexpectedly committed: %q", status)
	}
	if h.r.Summary == nil || !strings.Contains(strings.Join(h.r.Summary.Remaining, "\n"), "step not observed complete") {
		t.Fatalf("interrupted summary missing incomplete step: %+v", h.r.Summary)
	}
}
