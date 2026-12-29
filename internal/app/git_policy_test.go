package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/git"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
	"github.com/prompthelm/prompthelm/internal/storage"
)

func policyService(t *testing.T, ws string) *Service {
	t.Helper()
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	svc, err := LoadService(paths, ws)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func policyRun(svc *Service, ws string, before git.Snapshot, policy string) *state.Run {
	r := svc.NewRun(time.Now().UTC(), false, "task")
	r.Workspace = ws
	r.Brief = &brief.Brief{Title: "Policy work", Objective: "Policy work"}
	r.BaseHead = before.HeadFull
	r.Preexisting = before.Paths()
	r.Status = state.StatusRunning
	r.GitPolicy = policy
	r.AutoCommit = policy != settings.GitPolicyOff
	return r
}

func TestFinalizeRunGitPoliciesOffEndAndStepTrailing(t *testing.T) {
	for _, policy := range []string{settings.GitPolicyOff, settings.GitPolicyEnd, settings.GitPolicyStep} {
		t.Run(policy, func(t *testing.T) {
			ws := newRepo(t)
			svc := policyService(t, ws)
			before := git.Observe(context.Background(), ws)
			r := policyRun(svc, ws, before, policy)
			if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("changed during run\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if policy == settings.GitPolicyStep {
				r.Append(event.Event{Type: event.StepStarted, AgentID: "root", Name: "implement", Status: "started", Data: map[string]any{"index": 1}}, 100)
				r.Append(event.Event{Type: event.StepCompleted, AgentID: "root", Name: "implement", Status: "completed", Data: map[string]any{"index": 1}}, 100)
				// No FinalizeStep call: this exercises trailing step work at end.
			}
			svc.FinalizeRunFrom(context.Background(), r, executor.RunResult{ExitCode: 0, Completed: true}, before)
			if r.Status != state.StatusCompleted || r.Summary == nil {
				t.Fatalf("status=%s summary=%v", r.Status, r.Summary)
			}
			status := gitRun(t, ws, "status", "--porcelain")
			switch policy {
			case settings.GitPolicyOff:
				if r.AutoCommitted || len(r.Commits) != 0 {
					t.Fatalf("off committed: %+v", r.Commits)
				}
				if !strings.Contains(status, "a.txt") {
					t.Fatalf("off policy unexpectedly committed: %q", status)
				}
				if len(r.ChangedFiles) == 0 || r.ChangedFiles[0].Committed {
					t.Fatalf("off changed files: %+v", r.ChangedFiles)
				}
				found := false
				for _, f := range r.Summary.Uncommitted {
					if f == "a.txt" {
						found = true
					}
				}
				if !found {
					t.Fatalf("summary missing uncommitted path: %+v", r.Summary)
				}
			case settings.GitPolicyEnd, settings.GitPolicyStep:
				if !r.AutoCommitted || len(r.Commits) != 1 {
					t.Fatalf("policy %s commits=%+v auto=%v err=%s", policy, r.Commits, r.AutoCommitted, r.Error)
				}
				if r.Commits[0].Trigger != "auto-end" {
					t.Fatalf("trigger=%q want auto-end", r.Commits[0].Trigger)
				}
				if r.Commits[0].Step != 0 {
					t.Fatalf("auto-end commit must not be attributed to a step: got %d", r.Commits[0].Step)
				}
				if strings.Contains(status, "a.txt") {
					t.Fatalf("policy %s left a.txt dirty: %q", policy, status)
				}
				if len(r.ChangedFiles) == 0 || !r.ChangedFiles[0].Committed {
					t.Fatalf("changed file not marked committed: %+v", r.ChangedFiles)
				}
				if len(r.Summary.Uncommitted) != 0 || len(r.Summary.Commits) != 1 {
					t.Fatalf("summary commit evidence wrong: %+v", r.Summary)
				}
			}
		})
	}
}

func TestFinalizeStepCommitsAtBoundariesAndReconcilesExecutorCommits(t *testing.T) {
	ws := newRepo(t)
	svc := policyService(t, ws)
	// Pre-existing user change must never be swept into a step commit.
	if err := os.WriteFile(filepath.Join(ws, "b.txt"), []byte("user pre-existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := git.Observe(context.Background(), ws)
	r := policyRun(svc, ws, before, settings.GitPolicyStep)
	base := before

	// Step 1: write a new file, touch the pre-existing file, and complete the
	// observed boundary.
	if err := os.WriteFile(filepath.Join(ws, "one.txt"), []byte("step one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "b.txt"), []byte("user pre-existing\nrun addition\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Append(event.Event{Type: event.StepStarted, AgentID: "root", Name: "implement", Status: "started", Data: map[string]any{"index": 1}}, 100)
	r.Append(event.Event{Type: event.StepCompleted, AgentID: "root", Name: "implement", Status: "completed", Data: map[string]any{"index": 1}}, 100)
	step1 := r.CurrentStep()
	base = svc.FinalizeStep(context.Background(), r, step1, base)
	if step1.Commit == "" || len(step1.Commits) != 1 || step1.Commits[0].Trigger != "auto-step" {
		t.Fatalf("step1 commit evidence: %+v", step1)
	}
	if step1.Commits[0].Step != 1 || !strings.Contains(step1.Commits[0].Subject, "step 1") {
		t.Fatalf("step1 metadata: %+v", step1.Commits[0])
	}
	if len(step1.ChangedFiles) == 0 {
		t.Fatal("step1 changed files missing")
	}
	var oneCommitted, bCommitted bool
	for _, fc := range step1.ChangedFiles {
		if fc.Path == "one.txt" && fc.Committed {
			oneCommitted = true
		}
		if fc.Path == "b.txt" && fc.Committed {
			bCommitted = true
		}
	}
	if !oneCommitted || bCommitted {
		t.Fatalf("step1 committed flags wrong: %+v", step1.ChangedFiles)
	}
	status := gitRun(t, ws, "status", "--porcelain")
	if strings.Contains(status, "one.txt") || !strings.Contains(status, "b.txt") {
		t.Fatalf("step1 commit status unexpected: %q", status)
	}

	// Step 2: change the same file again; verify a second distinct boundary commit.
	if err := os.WriteFile(filepath.Join(ws, "one.txt"), []byte("step two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Append(event.Event{Type: event.StepStarted, AgentID: "root", Name: "verify", Status: "started", Data: map[string]any{"index": 2}}, 100)
	r.Append(event.Event{Type: event.StepCompleted, AgentID: "root", Name: "verify", Status: "completed", Data: map[string]any{"index": 2}}, 100)
	step2 := r.CurrentStep()
	base = svc.FinalizeStep(context.Background(), r, step2, base)
	if step2.Commit == "" || step2.Commit == step1.Commit || len(r.Commits) != 2 {
		t.Fatalf("step2 commit evidence: step=%+v run=%+v", step2, r.Commits)
	}

	// Step 3: executor makes its own commit and leaves another path dirty;
	// PromptHelm reconciles the executor commit and commits only the remainder.
	if err := os.WriteFile(filepath.Join(ws, "executor.txt"), []byte("executor\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, ws, "add", "executor.txt")
	gitRun(t, ws, "commit", "-q", "-m", "executor commit")
	if err := os.WriteFile(filepath.Join(ws, "three.txt"), []byte("step three\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Append(event.Event{Type: event.StepStarted, AgentID: "root", Name: "review", Status: "started", Data: map[string]any{"index": 3}}, 100)
	r.Append(event.Event{Type: event.StepCompleted, AgentID: "root", Name: "review", Status: "completed", Data: map[string]any{"index": 3}}, 100)
	step3 := r.CurrentStep()
	svc.FinalizeStep(context.Background(), r, step3, base)
	var sawExecutor, sawStep bool
	for _, c := range step3.Commits {
		if c.Trigger == "executor" && strings.Contains(c.Subject, "executor commit") {
			sawExecutor = true
		}
		if c.Trigger == "auto-step" && c.Step == 3 {
			sawStep = true
		}
	}
	if !sawExecutor || !sawStep {
		t.Fatalf("step3 did not reconcile reconciliations: %+v", step3.Commits)
	}
	if len(r.Commits) != 4 {
		t.Fatalf("expected executor + 3 step commits, got %+v", r.Commits)
	}
	status = gitRun(t, ws, "status", "--porcelain")
	if strings.Contains(status, "three.txt") || !strings.Contains(status, "b.txt") {
		t.Fatalf("step3 status unexpected: %q", status)
	}
	if !strings.Contains(status, "b.txt") {
		t.Fatal("pre-existing file was swept")
	}
}

func TestFinalizeRunWithExecutorCommitAndRemainingChanges(t *testing.T) {
	ws := newRepo(t)
	svc := policyService(t, ws)
	before := git.Observe(context.Background(), ws)
	r := policyRun(svc, ws, before, settings.GitPolicyEnd)
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("executor commit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, ws, "add", "a.txt")
	gitRun(t, ws, "commit", "-q", "-m", "executor change")
	if err := os.WriteFile(filepath.Join(ws, "left.txt"), []byte("left dirty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc.FinalizeRunFrom(context.Background(), r, executor.RunResult{ExitCode: 0, Completed: true}, before)
	var execCommit, autoCommit bool
	for _, c := range r.Commits {
		if c.Trigger == "executor" && strings.Contains(c.Subject, "executor change") {
			execCommit = true
		}
		if c.Trigger == "auto-end" {
			autoCommit = true
		}
	}
	if !execCommit || !autoCommit {
		t.Fatalf("expected reconciled executor and auto-end commits: %+v", r.Commits)
	}
	status := gitRun(t, ws, "status", "--porcelain")
	if strings.Contains(status, "left.txt") {
		t.Fatalf("leftover change not committed: %q", status)
	}
}

func TestStepEvidenceReapplyKeepsCommittedAndCleanedNotUncommitted(t *testing.T) {
	ws := newRepo(t)
	svc := policyService(t, ws)
	before := git.Observe(context.Background(), ws)
	r := policyRun(svc, ws, before, settings.GitPolicyOff)
	// Cleaned path (reverted during run) must not be reported uncommitted.
	if err := os.WriteFile(filepath.Join(ws, "temp.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapDirty := git.Observe(context.Background(), ws)
	if err := os.Remove(filepath.Join(ws, "temp.txt")); err != nil {
		t.Fatal(err)
	}
	ev := CollectStepEvidence(context.Background(), StepSpec{Workspace: ws, Before: snapDirty, Policy: settings.GitPolicyOff})
	step := &state.StepBoundary{Index: 1, Label: "step", Status: "completed", Explicit: true}
	ApplyStepEvidence(r, step, ev)
	if len(r.SkippedPaths) != 0 {
		t.Fatalf("cleaned path became skipped: %+v", r.SkippedPaths)
	}
	// Idempotent re-apply of an already committed step must keep Committed.
	svc2 := policyService(t, ws)
	before2 := git.Observe(context.Background(), ws)
	r2 := policyRun(svc2, ws, before2, settings.GitPolicyStep)
	if err := os.WriteFile(filepath.Join(ws, "new.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	step2 := &state.StepBoundary{Index: 1, Label: "new", Status: "completed", Explicit: true}
	ev2 := CollectStepEvidence(context.Background(), StepSpec{Workspace: ws, BaseHead: r2.BaseHead, Subject: "new", Policy: settings.GitPolicyStep, StepIndex: 1, StepLabel: "new", Explicit: true, AllowAuto: true, Before: before2})
	ApplyStepEvidence(r2, step2, ev2)
	if step2.Commit == "" {
		t.Fatalf("step did not commit: %+v err=%q", step2, r2.Error)
	}
	ApplyStepEvidence(r2, step2, ev2)
	for _, fc := range r2.ChangedFiles {
		if fc.Path == "new.txt" && !fc.Committed {
			t.Fatalf("re-apply cleared committed flag: %+v", r2.ChangedFiles)
		}
	}
	s := r2.BuildSummary(time.Now())
	for _, u := range s.Uncommitted {
		if u == "new.txt" {
			t.Fatalf("committed path listed uncommitted after re-apply: %+v", s.Uncommitted)
		}
	}
}

func TestGitPoliciesCommitSubdirectoryWorkspaceSafely(t *testing.T) {
	for _, policy := range []string{settings.GitPolicyEnd, settings.GitPolicyStep} {
		t.Run(policy, func(t *testing.T) {
			repo := newRepo(t)
			sub := filepath.Join(repo, "services", "api")
			if err := os.MkdirAll(sub, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sub, "main.go"), []byte("package api\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			gitRun(t, repo, "add", "services/api/main.go")
			gitRun(t, repo, "commit", "-q", "-m", "add subdir file")
			if err := os.WriteFile(filepath.Join(repo, "user.txt"), []byte("pre-existing\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			before := git.Observe(context.Background(), sub)
			svc := policyService(t, sub)
			r := policyRun(svc, sub, before, policy)
			if err := os.WriteFile(filepath.Join(sub, "main.go"), []byte("package api\n// run change\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			step := &state.StepBoundary{Index: 1, Label: "implement", Status: "completed", Explicit: true}
			if policy == settings.GitPolicyStep {
				r.Append(event.Event{Type: event.StepStarted, AgentID: "root", Name: "implement", Status: "started", Data: map[string]any{"index": 1}}, 100)
				r.Append(event.Event{Type: event.StepCompleted, AgentID: "root", Name: "implement", Status: "completed", Data: map[string]any{"index": 1}}, 100)
				step = r.CurrentStep()
				svc.FinalizeStep(context.Background(), r, step, before)
				if step.Commit == "" || len(step.Commits) == 0 || step.Commits[0].Trigger != "auto-step" {
					t.Fatalf("subdir step commit missing: %+v err=%s", step, r.Error)
				}
			}
			svc.FinalizeRunFrom(context.Background(), r, executor.RunResult{ExitCode: 0, Completed: true}, before)
			if r.Status != state.StatusCompleted || r.Error != "" {
				t.Fatalf("status=%s err=%q", r.Status, r.Error)
			}
			show := gitRun(t, repo, "show", "--name-only", "--format=", "HEAD")
			if strings.TrimSpace(show) != "services/api/main.go" {
				t.Fatalf("subdir commit paths = %q", show)
			}
			status := gitRun(t, repo, "status", "--porcelain")
			if strings.Contains(status, "main.go") || !strings.Contains(status, "user.txt") {
				t.Fatalf("subdir status unexpected: %q", status)
			}
		})
	}
}

func TestStepEvidenceExplicitReopenNoEmptyCommitTrailingAndPreexisting(t *testing.T) {
	ws := newRepo(t)
	svc := policyService(t, ws)
	// Pre-existing user work must survive both step and trailing commits.
	if err := os.WriteFile(filepath.Join(ws, "b.txt"), []byte("user pre-existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := git.Observe(context.Background(), ws)
	r := policyRun(svc, ws, before, settings.GitPolicyStep)
	r.Brief.Steps = []string{"implement", "verify"}

	// An implicit completion is observed (and skipped), then upgraded by a late
	// explicit boundary; finalization reopens and commits from the original baseline.
	if err := os.WriteFile(filepath.Join(ws, "one.txt"), []byte("step one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "b.txt"), []byte("user pre-existing\nrun addition\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Append(event.Event{ID: "imp-start", Time: time.Now(), Type: event.StepStarted, AgentID: "root", Name: "step", Status: "started"}, 100)
	r.Append(event.Event{ID: "imp-complete", Time: time.Now(), Type: event.StepCompleted, AgentID: "root", Name: "step", Status: "completed"}, 100)
	step1 := r.StepByIndex(1)
	if step1 == nil || step1.Explicit {
		t.Fatalf("implicit step setup wrong: %+v", step1)
	}
	base := svc.FinalizeStep(context.Background(), r, step1, before)
	if step1.Commit != "" || len(r.Commits) != 0 || step1.SkipReason == "" || step1.FinalizedAt.IsZero() {
		t.Fatalf("implicit boundary evidence wrong: step=%+v commits=%+v", step1, r.Commits)
	}
	r.Append(event.Event{ID: "explicit-start", Time: time.Now(), Type: event.StepStarted, AgentID: "root", Name: "step", Status: "started", Data: map[string]any{"index": 1, "kind": "planned_step"}}, 100)
	r.Append(event.Event{ID: "explicit-complete", Time: time.Now(), Type: event.StepCompleted, AgentID: "root", Name: "step", Status: "completed", Data: map[string]any{"index": 1, "kind": "planned_step"}}, 100)
	step1 = r.StepByIndex(1)
	if step1 == nil || !step1.Explicit || !step1.FinalizedAt.IsZero() || step1.Label != "implement" {
		t.Fatalf("late explicit correlation did not reopen step: %+v", step1)
	}
	// Use the original pre-boundary baseline so the skipped step changes are
	// still observed and committed at the explicit boundary.
	base = svc.FinalizeStep(context.Background(), r, step1, before)
	if step1.Commit == "" || len(r.Commits) != 1 || r.Commits[0].Trigger != "auto-step" || r.Commits[0].Step != 1 {
		t.Fatalf("explicit reopened step commit wrong: step=%+v commits=%+v err=%q", step1, r.Commits, r.Error)
	}
	if step1.SkipReason != "" {
		t.Fatalf("stale implicit skip reason remained after explicit commit: %q", step1.SkipReason)
	}
	status := gitRun(t, ws, "status", "--porcelain")
	if strings.Contains(status, "one.txt") || !strings.Contains(status, "b.txt") {
		t.Fatalf("explicit reopen commit touched wrong paths: %q", status)
	}
	// Re-applying duplicate evidence for the finalized boundary is idempotent.
	dupEv := CollectStepEvidence(context.Background(), StepSpec{Workspace: ws, BaseHead: r.BaseHead, Subject: "Policy work", Policy: settings.GitPolicyStep, StepIndex: 1, StepLabel: step1.Label, Explicit: true, AllowAuto: true, Before: base})
	ApplyStepEvidence(r, step1, dupEv)
	if len(r.Commits) != 1 || step1.Commit == "" {
		t.Fatalf("duplicate evidence duplicated commit: step=%+v commits=%+v", step1, r.Commits)
	}

	// Step 2 completes with no file changes and must not create an empty commit.
	r.Append(event.Event{ID: "s2-start", Time: time.Now(), Type: event.StepStarted, AgentID: "root", Name: "verify", Status: "started", Data: map[string]any{"index": 2}}, 100)
	r.Append(event.Event{ID: "s2-complete", Time: time.Now(), Type: event.StepCompleted, AgentID: "root", Name: "verify", Status: "completed", Data: map[string]any{"index": 2}}, 100)
	step2 := r.StepByIndex(2)
	base = svc.FinalizeStep(context.Background(), r, step2, base)
	if step2.Commit != "" || len(r.Commits) != 1 || step2.FinalizedAt.IsZero() || !step2.Verified {
		t.Fatalf("no-change step produced empty/incorrect evidence: step=%+v commits=%+v", step2, r.Commits)
	}

	// Work after the last boundary is committed separately at finalization.
	if err := os.WriteFile(filepath.Join(ws, "trailing.txt"), []byte("trailing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc.FinalizeRunFrom(context.Background(), r, executor.RunResult{ExitCode: 0, Completed: true}, before)
	if r.Status != state.StatusCompleted || len(r.Commits) != 2 {
		t.Fatalf("finalization commits wrong: status=%s commits=%+v err=%q", r.Status, r.Commits, r.Error)
	}
	var stepHash, endHash string
	for _, c := range r.Commits {
		switch c.Trigger {
		case "auto-step":
			stepHash = c.Hash
		case "auto-end":
			endHash = c.Hash
		}
	}
	if stepHash == "" || endHash == "" || stepHash == endHash {
		t.Fatalf("step/trailing commits not distinct: %+v", r.Commits)
	}
	stepFiles := gitRun(t, ws, "show", "--name-only", "--format=", stepHash)
	endFiles := gitRun(t, ws, "show", "--name-only", "--format=", endHash)
	if strings.TrimSpace(stepFiles) != "one.txt" || strings.TrimSpace(endFiles) != "trailing.txt" {
		t.Fatalf("commit isolation wrong: step=%q end=%q", stepFiles, endFiles)
	}
	status = gitRun(t, ws, "status", "--porcelain")
	if strings.Contains(status, "one.txt") || strings.Contains(status, "trailing.txt") || !strings.Contains(status, "b.txt") {
		t.Fatalf("final working tree wrong: %q", status)
	}
	if r.Summary == nil || len(r.Summary.Commits) != 2 {
		t.Fatalf("summary commits wrong: %+v", r.Summary)
	}
}

func TestStepVerificationFailureSkipsCommitAndLaterStepPreservesChanges(t *testing.T) {
	ws := newRepo(t)
	svc := policyService(t, ws)
	before := git.Observe(context.Background(), ws)
	r := policyRun(svc, ws, before, settings.GitPolicyStep)
	r.Brief.Steps = []string{"Implement shared behavior", "Verify and refine shared behavior"}
	base := time.Now().UTC()
	if err := os.WriteFile(filepath.Join(ws, "shared.txt"), []byte("first attempt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Append(event.Event{ID: "s1-start", Time: base.Add(time.Second), Type: event.StepStarted, AgentID: "root", Name: "Implement shared behavior", Status: "started", Data: map[string]any{"index": 1}}, 100)
	r.Append(event.Event{ID: "s1-fail", Time: base.Add(2 * time.Second), Type: event.TestResult, AgentID: "root", Name: "go test ./...", Status: "reported fail"}, 100)
	r.Append(event.Event{ID: "s1-complete", Time: base.Add(3 * time.Second), Type: event.StepCompleted, AgentID: "root", Name: "Implement shared behavior", Status: "completed", Data: map[string]any{"index": 1}}, 100)
	step1 := r.StepByIndex(1)
	baseSnap := svc.FinalizeStep(context.Background(), r, step1, before)
	if step1.Commit != "" || len(r.Commits) != 0 || step1.Verified || !strings.Contains(step1.SkipReason, "verification failed") {
		t.Fatalf("failed verification should leave step uncommitted: step=%+v commits=%+v", step1, r.Commits)
	}
	if status := gitRun(t, ws, "status", "--porcelain"); !strings.Contains(status, "shared.txt") {
		t.Fatalf("failed verification change lost: %q", status)
	}
	// The next verified step edits the same file and commits the pending work.
	if err := os.WriteFile(filepath.Join(ws, "shared.txt"), []byte("first attempt\nverified second attempt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Append(event.Event{ID: "s2-start", Time: base.Add(4 * time.Second), Type: event.StepStarted, AgentID: "root", Name: "Verify and refine shared behavior", Status: "started", Data: map[string]any{"index": 2}}, 100)
	r.Append(event.Event{ID: "s2-pass", Time: base.Add(5 * time.Second), Type: event.TestResult, AgentID: "root", Name: "go test ./...", Status: "reported pass"}, 100)
	r.Append(event.Event{ID: "s2-complete", Time: base.Add(6 * time.Second), Type: event.StepCompleted, AgentID: "root", Name: "Verify and refine shared behavior", Status: "completed", Data: map[string]any{"index": 2}}, 100)
	step2 := r.StepByIndex(2)
	baseSnap = svc.FinalizeStep(context.Background(), r, step2, baseSnap)
	if step2.Commit == "" || !step2.Verified || len(r.Commits) != 1 || r.Commits[0].Step != 2 {
		t.Fatalf("later verified step commit wrong: step=%+v commits=%+v err=%q", step2, r.Commits, r.Error)
	}
	if strings.Contains(strings.ToLower(r.Commits[0].Subject), "prompthelm") {
		t.Fatalf("step subject leaked branding: %q", r.Commits[0].Subject)
	}
	show := gitRun(t, ws, "show", "--format=", r.Commits[0].Hash)
	if !strings.Contains(show, "first attempt") || !strings.Contains(show, "verified second attempt") {
		t.Fatalf("later step commit lost pending changes: %s", show)
	}
	svc.FinalizeRunFrom(context.Background(), r, executor.RunResult{ExitCode: 0, Completed: true}, before)
	if len(r.Commits) != 1 {
		t.Fatalf("finalization duplicated incremental work: %+v", r.Commits)
	}
	if status := gitRun(t, ws, "status", "--porcelain"); status != "" {
		t.Fatalf("working tree not clean: %q", status)
	}
}

func TestStepEvidenceCommitFailureIsVisibleAndPreservesTree(t *testing.T) {
	ws := newRepo(t)
	svc := policyService(t, ws)
	// Stage a pre-existing user change that a failed step commit must preserve.
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("user staged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, ws, "add", "a.txt")
	before := git.Observe(context.Background(), ws)
	r := policyRun(svc, ws, before, settings.GitPolicyStep)
	if err := os.WriteFile(filepath.Join(ws, "failed.txt"), []byte("needs commit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	branch := gitRun(t, ws, "symbolic-ref", "--short", "HEAD")
	lock := filepath.Join(ws, ".git", "refs", "heads", branch+".lock")
	if err := os.WriteFile(lock, []byte("locked"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Append(event.Event{ID: "fail-start", Time: time.Now(), Type: event.StepStarted, AgentID: "root", Name: "implement", Status: "started", Data: map[string]any{"index": 1}}, 100)
	r.Append(event.Event{ID: "fail-complete", Time: time.Now(), Type: event.StepCompleted, AgentID: "root", Name: "implement", Status: "completed", Data: map[string]any{"index": 1}}, 100)
	step := r.StepByIndex(1)
	ev := CollectStepEvidence(context.Background(), StepSpec{Workspace: ws, BaseHead: r.BaseHead, Subject: "Policy work", Policy: settings.GitPolicyStep, StepIndex: 1, StepLabel: "implement", Explicit: true, AllowAuto: true, Before: before})
	ApplyStepEvidence(r, step, ev)
	if ev.AutoCommitError == "" {
		t.Fatalf("expected forced commit failure: %+v", ev)
	}
	if step.Commit != "" || step.Source != "auto-commit failed" || step.FinalizedAt.IsZero() || !strings.Contains(r.Error, "step auto-commit failed") {
		t.Fatalf("commit failure not recorded on step/run: step=%+v err=%q", step, r.Error)
	}
	if len(r.Commits) != 0 {
		t.Fatalf("failed commit fabricated commit evidence: %+v", r.Commits)
	}
	status := gitRun(t, ws, "status", "--porcelain")
	staged := gitRun(t, ws, "diff", "--cached", "--name-only")
	if !strings.Contains(status, "a.txt") || !strings.Contains(status, "?? failed.txt") || strings.TrimSpace(staged) != "a.txt" {
		t.Fatalf("failed commit did not preserve index/worktree: status=%q staged=%q", status, staged)
	}
	s := r.BuildSummary(time.Now())
	if !strings.Contains(strings.Join(s.Remaining, "\n"), "step auto-commit failed (implement)") {
		t.Fatalf("summary missing failed step evidence: %+v", s.Remaining)
	}
	_ = os.Remove(lock)
}
