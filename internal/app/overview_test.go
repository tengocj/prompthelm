package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/git"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
)

func TestOverviewStepEvidenceSkipsImplicitAndDuplicateApply(t *testing.T) {
	ws := newRepo(t)
	svc := policyService(t, ws)
	before := git.Observe(context.Background(), ws)
	r := policyRun(svc, ws, before, settings.GitPolicyStep)
	if err := os.WriteFile(filepath.Join(ws, "implicit.txt"), []byte("implicit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A boundary without an explicit correlated index must not auto-commit,
	// and must explain why evidence was skipped.
	r.Append(event.Event{Type: event.StepStarted, AgentID: "root", Name: "guess", Status: "started"}, 100)
	r.Append(event.Event{Type: event.StepCompleted, AgentID: "root", Name: "guess", Status: "completed"}, 100)
	step := r.CurrentStep()
	if step == nil || step.Explicit {
		t.Fatalf("implicit boundary wrong: %+v", step)
	}
	base := svc.FinalizeStep(context.Background(), r, step, before)
	if step.Commit != "" || len(r.Commits) != 0 {
		t.Fatalf("implicit boundary committed: step=%+v commits=%+v", step, r.Commits)
	}
	if !strings.Contains(step.SkipReason, "no explicit correlated step index") || len(step.SkippedPaths) == 0 {
		t.Fatalf("implicit skip reason missing: %+v", step)
	}
	if status := gitRun(t, ws, "status", "--porcelain"); !strings.Contains(status, "implicit.txt") {
		t.Fatalf("implicit step swept change: %q", status)
	}

	// Explicit boundary commits newly changed non-pre-existing paths.
	if err := os.WriteFile(filepath.Join(ws, "explicit.txt"), []byte("explicit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Append(event.Event{Type: event.StepStarted, AgentID: "root", Name: "implement", Status: "started", Data: map[string]any{"index": 2}}, 100)
	r.Append(event.Event{Type: event.StepCompleted, AgentID: "root", Name: "implement", Status: "completed", Data: map[string]any{"index": 2}}, 100)
	step2 := r.StepByIndex(2)
	ev := CollectStepEvidence(context.Background(), StepSpec{
		Workspace: ws, BaseHead: r.BaseHead, Subject: "step work", Policy: settings.GitPolicyStep,
		StepIndex: 2, StepLabel: "implement", Explicit: true, AllowAuto: true, Before: base,
		Now: step2.CompletedAt,
	})
	ApplyStepEvidence(r, step2, ev)
	if step2.Commit == "" || len(r.Commits) != 1 {
		t.Fatalf("explicit boundary did not commit: step=%+v commits=%+v err=%q", step2, r.Commits, r.Error)
	}
	// Re-applying the same evidence must be idempotent: no duplicate commits,
	// changed paths, or skipped paths.
	beforeCount := len(r.Commits)
	beforeChanged := len(r.ChangedFiles)
	beforeStepChanged := len(step2.ChangedFiles)
	ev2 := CollectStepEvidence(context.Background(), StepSpec{
		Workspace: ws, BaseHead: r.BaseHead, Subject: "step work", Policy: settings.GitPolicyStep,
		StepIndex: 2, StepLabel: "implement", Explicit: true, AllowAuto: true, Before: ev.After,
		Now: step2.CompletedAt,
	})
	ApplyStepEvidence(r, step2, ev2)
	ApplyStepEvidence(r, step2, ev2)
	if len(r.Commits) != beforeCount {
		t.Fatalf("duplicate commit after re-apply: %+v", r.Commits)
	}
	// Re-applying the original evidence should also not add a second commit.
	ApplyStepEvidence(r, step2, ev)
	if len(r.Commits) != beforeCount || len(r.ChangedFiles) != beforeChanged || len(step2.ChangedFiles) != beforeStepChanged {
		t.Fatalf("non-idempotent apply: commits=%d/%d changed=%d/%d step=%d/%d", len(r.Commits), beforeCount, len(r.ChangedFiles), beforeChanged, len(step2.ChangedFiles), beforeStepChanged)
	}
}

func TestOverviewModelTurnUsageOnlyAndSummaryEvidence(t *testing.T) {
	r := state.NewRun("run-overview", time.Now().UTC())
	turn := event.Event{Type: event.StepCompleted, AgentID: "executor:main", Name: "assistant", Status: "completed", Data: map[string]any{"kind": "model_turn", "turn": 1}, Usage: &event.Usage{InputTokens: event.Int64(5), Source: "stream"}}
	r.Append(event.Event{Type: event.StepStarted, AgentID: "executor:main", Name: "assistant", Status: "started", Data: map[string]any{"kind": "model_turn", "turn": 1}}, 100)
	r.Append(turn, 100)
	if len(r.Steps) != 0 || r.ModelTurns != 1 || r.Usage.InputTokens == nil {
		t.Fatalf("model turn semantics wrong: steps=%+v turns=%d usage=%+v", r.Steps, r.ModelTurns, r.Usage)
	}
}

func TestOverviewCommitMessagesSanitizedAndBounded(t *testing.T) {
	msg := git.StepCommitMessage("Title with token=supersecret\nand newline", 2, "step\x1b[31m label token=abcdef")
	if strings.ContainsAny(msg, "\x1b\n") {
		t.Fatalf("unsanitized commit subject: %q", msg)
	}
	if !strings.Contains(msg, "step 2:") || !strings.Contains(msg, "label") {
		t.Fatalf("meaningful step subject missing: %q", msg)
	}
	if strings.Contains(strings.ToLower(msg), "prompthelm") {
		t.Fatalf("commit subject leaked product branding: %q", msg)
	}
	if strings.Contains(msg, "supersecret") || strings.Contains(msg, "token=abcdef") {
		t.Fatalf("secret leaked into commit subject: %q", msg)
	}
	if len([]rune(msg)) > 100 {
		t.Fatalf("commit subject not bounded: %d %q", len([]rune(msg)), msg)
	}
}
