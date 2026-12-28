package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/settings"
)

func delegationSubagentEvent(typ event.Type, id, name, status, text string) event.Event {
	return event.Event{
		ID:       string(typ) + ":" + id + ":" + status,
		Time:     time.Now().UTC(),
		Type:     typ,
		AgentID:  id,
		ParentID: "executor:main",
		Name:     name,
		Status:   status,
		Text:     text,
		Data:     map[string]any{"role": "subagent", "error": text},
	}
}

func TestDelegationPromptGuidanceCapabilityRolesFallbackAndDisabledToggle(t *testing.T) {
	m, _ := newRoutingTestModel(t)
	m.agents = []executor.AgentInfo{
		{ID: "build", Name: "Build", Description: "Implementation primary", Mode: "primary", Permissions: []executor.Permission{
			routingTestPerm("edit", "*", "allow"), routingTestPerm("shell", "*", "allow"), routingTestPerm("read", "*", "allow"),
		}},
		{ID: "tester", Name: "Test Runner", Description: "Runs tests and verifies changes", Mode: "subagent", Permissions: []executor.Permission{
			routingTestPerm("edit", "*", "deny"), routingTestPerm("shell", "*", "allow"), routingTestPerm("read", "*", "allow"),
		}},
		{ID: "reviewer", Name: "Reviewer", Description: "Reviews code and risks", Mode: "subagent", Permissions: []executor.Permission{
			routingTestPerm("edit", "*", "deny"), routingTestPerm("read", "*", "allow"),
		}},
	}
	b := &brief.Brief{
		Title:              "Implement and verify in parallel",
		Objective:          "Implement the feature, then review and test it in parallel.",
		Steps:              []string{"Implement", "Verify"},
		AcceptanceCriteria: []string{"tests pass"},
	}
	b.Normalize()
	m.brief = b
	m.task = b.Objective
	m.svc.Settings.Delegation = true
	m.svc.Settings.Concurrency = 2

	onPrompt := m.executionPrompt()
	for _, want := range []string{
		"## Delegation",
		"Capability-based delegation is enabled",
		"Skip delegation for simple tasks",
		"- test → tester (Test Runner)",
		"- review → reviewer [read-only]",
		"Unavailable", // fallback wording is checked case-insensitively below
		"at most 2 delegated subagent(s) concurrently",
		"finish or fail explicitly",
		"[[PROMPTHELM_STEP_COMPLETE:<n>]]",
	} {
		if want == "Unavailable" {
			if !strings.Contains(strings.ToLower(onPrompt), "unavailable") {
				t.Errorf("enabled prompt missing graceful unavailable-specialist fallback:\n%s", onPrompt)
			}
			continue
		}
		if !strings.Contains(onPrompt, want) {
			t.Errorf("enabled delegation prompt missing %q:\n%s", want, onPrompt)
		}
	}
	if strings.Contains(onPrompt, "Delegation is disabled") {
		t.Fatalf("enabled prompt contained disabled wording:\n%s", onPrompt)
	}
	// Routing proposes distinct agent IDs for distinct roles.
	if !strings.Contains(onPrompt, "test → tester") || !strings.Contains(onPrompt, "review → reviewer") {
		t.Fatalf("distinct specialist assignments missing:\n%s", onPrompt)
	}

	offHashBefore := m.approvalFingerprint()
	if err := m.applyGlobalSetting("delegation", "false"); err != nil {
		t.Fatalf("disable delegation setting: %v", err)
	}
	if m.svc.Settings.Delegation {
		t.Fatal("delegation setting did not apply")
	}
	offPrompt := m.executionPrompt()
	for _, want := range []string{
		"## Delegation",
		"Delegation is disabled for this run",
		"primary agent only",
		"Do not spawn or delegate to subagents",
	} {
		if !strings.Contains(offPrompt, want) {
			t.Errorf("disabled delegation prompt missing %q:\n%s", want, offPrompt)
		}
	}
	if strings.Contains(offPrompt, "Proposed specialist role assignments") || strings.Contains(offPrompt, "- test → tester") {
		t.Fatalf("disabled prompt still proposed delegated specialists:\n%s", offPrompt)
	}
	if m.approvalFingerprint() == offHashBefore {
		t.Fatal("delegation toggle did not change approval fingerprint")
	}
	if !m.approvalDirty {
		t.Fatal("delegation toggle did not invalidate approval")
	}

	// Runtime fallback when discovery fails: guidance stays honest and no
	// specialist assignments are invented.
	m.svc.Settings.Delegation = true
	m.agentsErr = "discovery failed"
	m.agentsLoaded = false
	fallbackPrompt := m.executionPrompt()
	if !strings.Contains(fallbackPrompt, "No matching specialist subagents were discovered") ||
		!strings.Contains(fallbackPrompt, "continue gracefully with the primary agent") {
		t.Fatalf("unavailable specialist fallback guidance missing:\n%s", fallbackPrompt)
	}
	if strings.Contains(fallbackPrompt, "- test → tester") {
		t.Fatalf("fallback prompt invented specialists:\n%s", fallbackPrompt)
	}
}

func TestDelegationApprovalAndRunStatePersistToggle(t *testing.T) {
	m, _ := newRoutingTestModel(t)
	m.svc.Settings.Delegation = false
	routingPrepareApproval(t, m, "Simple task", "Rename a local variable")
	view := plainView(m)
	if !strings.Contains(view, "delegation off (primary only)") {
		t.Fatalf("approval missing disabled delegation material field:\n%s", view)
	}
	m.svc.Settings.Delegation = true
	m.approvalDirty = false
	routingPrepareApproval(t, m, "Parallel task", "Implement and test in parallel")
	if !strings.Contains(plainView(m), "delegation on") {
		t.Fatalf("approval missing enabled delegation material field:\n%s", plainView(m))
	}
	r := m.svc.NewRun(time.Now().UTC(), false, "delegation persistence")
	if !r.Delegation {
		t.Fatalf("NewRun did not record effective delegation setting: %+v", r)
	}
}

func TestStepPolicyDefersCommitUntilDelegatedSubagentTerminal(t *testing.T) {
	h := newStepPolicyHarness(t, []string{"implement", "verify"}, nil)
	h.m.svc.Settings.Delegation = true
	h.r.Delegation = true
	h.ingest(h.started(1, "s1-start"), false)
	if err := os.WriteFile(filepath.Join(h.ws, "impl.txt"), []byte("implemented\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	child := delegationSubagentEvent(event.AgentStarted, "child:task-1", "tester", "active", "run tests")
	h.ingest(child, false)
	if err := os.WriteFile(filepath.Join(h.ws, "delegated.txt"), []byte("child work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Step 1 completes while the required delegated child is still active:
	// evidence must queue but no commit may happen yet.
	h.ingest(h.completed(1, "s1-complete"), true)
	step1 := h.r.StepByIndex(1)
	if step1 == nil || step1.Commit != "" || len(h.r.Commits) != 0 || !step1.FinalizedAt.IsZero() {
		t.Fatalf("active child did not defer step commit: step=%+v commits=%+v", step1, h.r.Commits)
	}
	if len(h.m.stepQueue) != 1 || h.m.stepEvidenceBusy {
		t.Fatalf("deferred evidence queue wrong: busy=%v queue=%+v", h.m.stepEvidenceBusy, h.m.stepQueue)
	}
	// Child completion flushes the queued boundary and commits the whole stage.
	h.ingest(delegationSubagentEvent(event.AgentCompleted, "child:task-1", "tester", "done", "tests passed"), true)
	step1 = h.r.StepByIndex(1)
	if step1 == nil || step1.Commit == "" || len(h.r.Commits) != 1 || h.r.Commits[0].Trigger != "auto-step" {
		t.Fatalf("terminal child did not release step commit: step=%+v commits=%+v", step1, h.r.Commits)
	}
	committed := h.runGit("show", "--name-only", "--format=", h.r.Commits[0].Hash)
	if !strings.Contains(committed, "impl.txt") || !strings.Contains(committed, "delegated.txt") {
		t.Fatalf("stage commit omitted delegated work: %q", committed)
	}
	if status := h.runGit("status", "--porcelain"); strings.Contains(status, "impl.txt") || strings.Contains(status, "delegated.txt") {
		t.Fatalf("verified stage left work dirty: %q", status)
	}
	if agents := h.r.ActiveDelegatedSubagents(); len(agents) != 0 {
		t.Fatalf("terminal child still active: %+v", agents)
	}
}

func TestStepPolicyFailedDelegatedSubagentLeavesStageUncommittedAndSurfaces(t *testing.T) {
	h := newStepPolicyHarness(t, []string{"implement"}, nil)
	h.m.svc.Settings.Delegation = true
	h.r.Delegation = true
	h.ingest(h.started(1, "s1-start"), false)
	if err := os.WriteFile(filepath.Join(h.ws, "failed-stage.txt"), []byte("partial\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ingest(delegationSubagentEvent(event.AgentStarted, "child:tester-1", "tester", "active", "run tests"), false)
	h.ingest(h.completed(1, "s1-complete"), true)
	if len(h.r.Commits) != 0 {
		t.Fatalf("committed while child active: %+v", h.r.Commits)
	}
	h.ingest(delegationSubagentEvent(event.AgentCompleted, "child:tester-1", "tester", "failed", "TestDivide failed"), true)
	step := h.r.StepByIndex(1)
	if step == nil || step.Commit != "" || len(h.r.Commits) != 0 || step.FinalizedAt.IsZero() {
		t.Fatalf("failed child produced misleading commit: step=%+v commits=%+v", step, h.r.Commits)
	}
	if !strings.Contains(step.SkipReason, "delegated subagent failed") || !strings.Contains(step.SkipReason, "tester") {
		t.Fatalf("step skip reason missing explicit child failure: %+v", step)
	}
	if len(step.SkippedPaths) == 0 || !strings.Contains(strings.Join(step.SkippedPaths, ","), "failed-stage.txt") {
		t.Fatalf("failed stage paths not preserved as skipped: %+v", step.SkippedPaths)
	}
	// Trailing work after a failed child also stays uncommitted and visible.
	if err := os.WriteFile(filepath.Join(h.ws, "trailing.txt"), []byte("trailing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.m.pendingResult = &executor.RunResult{ExitCode: 0, Completed: true}
	h.m.eventsClosed = true
	pump(h.m, h.m.maybeFinalizeRun())
	if len(h.r.Commits) != 0 {
		t.Fatalf("failed child run committed trailing work: %+v", h.r.Commits)
	}
	if len(h.r.FailedDelegatedSubagents()) != 1 {
		t.Fatalf("failed delegated agent not recorded: %+v", h.r.Agents)
	}
	if h.r.StepSkipNote == "" || !strings.Contains(h.r.StepSkipNote, "delegated subagent failed") {
		t.Fatalf("run did not surface delegation failure: %q", h.r.StepSkipNote)
	}
	status := h.runGit("status", "--porcelain")
	if !strings.Contains(status, "failed-stage.txt") || !strings.Contains(status, "trailing.txt") {
		t.Fatalf("failed child work was discarded or swept: %q", status)
	}
}

func TestStepPolicyActiveSubagentAtFinalizationFailsExplicitlyAndSkipsCommit(t *testing.T) {
	h := newStepPolicyHarness(t, []string{"implement"}, nil)
	h.ingest(h.started(1, "s1-start"), false)
	if err := os.WriteFile(filepath.Join(h.ws, "unfinished.txt"), []byte("unfinished\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ingest(delegationSubagentEvent(event.AgentStarted, "child:slow-1", "reviewer", "active", "review"), false)
	h.ingest(h.completed(1, "s1-complete"), true)
	if len(h.r.Commits) != 0 {
		t.Fatalf("committed before active child terminal: %+v", h.r.Commits)
	}
	h.m.pendingResult = &executor.RunResult{ExitCode: 0, Completed: true}
	h.m.eventsClosed = true
	pump(h.m, h.m.maybeFinalizeRun())
	if len(h.r.Commits) != 0 {
		t.Fatalf("unfinished child still produced commit(s): %+v", h.r.Commits)
	}
	step := h.r.StepByIndex(1)
	if step == nil || step.Commit != "" || step.FinalizedAt.IsZero() {
		t.Fatalf("step finalized incorrectly: %+v", step)
	}
	if len(step.SkippedPaths) == 0 || !strings.Contains(strings.Join(step.SkippedPaths, ","), "unfinished.txt") {
		t.Fatalf("unfinished work not surfaced as skipped: %+v", step)
	}
	failed := h.r.FailedDelegatedSubagents()
	if len(failed) != 1 || failed[0].ID != "child:slow-1" || failed[0].Error == "" {
		t.Fatalf("active child not explicitly failed at finalization: %+v", failed)
	}
	if status := h.runGit("status", "--porcelain"); !strings.Contains(status, "unfinished.txt") {
		t.Fatalf("unfinished work discarded/swept: %q", status)
	}
}

func TestStepCommitAndDelegationToggleMatrixRealGit(t *testing.T) {
	combos := []struct {
		name       string
		commit     bool
		delegation bool
	}{
		{"commit-off_delegation-off", false, false},
		{"commit-off_delegation-on", false, true},
		{"commit-step_delegation-off", true, false},
		{"commit-step_delegation-on", true, true},
	}
	for _, tc := range combos {
		t.Run(tc.name, func(t *testing.T) {
			h := newStepPolicyHarness(t, []string{"stage one", "stage two"}, func(ws string) {
				if err := os.WriteFile(filepath.Join(ws, "preexisting.txt"), []byte("user\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			})
			h.m.svc.Settings.Delegation = tc.delegation
			h.r.Delegation = tc.delegation
			if !tc.commit {
				h.m.svc.Settings.GitPolicy = settings.GitPolicyOff
				h.m.svc.Settings.AutoCommit = false
				h.r.GitPolicy = settings.GitPolicyOff
				h.r.AutoCommit = false
			}
			stage := func(idx int, fileName string, childID string) {
				h.ingest(h.started(idx, "start-"+fileName), false)
				if err := os.WriteFile(filepath.Join(h.ws, fileName), []byte(fileName+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(h.ws, "preexisting.txt"), []byte("user\n"+fileName+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if tc.delegation {
					h.ingest(delegationSubagentEvent(event.AgentStarted, childID, "tester", "active", fileName), false)
				}
				commitsBefore := len(h.r.Commits)
				h.ingest(h.completed(idx, "complete-"+fileName), true)
				if tc.delegation {
					if len(h.r.Commits) != commitsBefore && tc.commit {
						t.Fatalf("stage %d committed before child completed: %+v", idx, h.r.Commits)
					}
					h.ingest(delegationSubagentEvent(event.AgentCompleted, childID, "tester", "done", fileName+" verified"), true)
				}
			}
			stage(1, "one.txt", "child:stage-1")
			stage(2, "two.txt", "child:stage-2")
			if err := os.WriteFile(filepath.Join(h.ws, "trailing.txt"), []byte("trailing\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			h.m.pendingResult = &executor.RunResult{ExitCode: 0, Completed: true}
			h.m.eventsClosed = true
			pump(h.m, h.m.maybeFinalizeRun())

			subagents := 0
			for _, a := range h.r.Agents {
				if a != nil && a.Role == "subagent" {
					subagents++
				}
			}
			if tc.delegation && subagents != 2 {
				t.Fatalf("delegation on observed %d subagents, want 2: %+v", subagents, h.r.Agents)
			}
			if !tc.delegation && subagents != 0 {
				t.Fatalf("delegation off spawned %d subagents: %+v", subagents, h.r.Agents)
			}
			status := h.runGit("status", "--porcelain")
			if tc.commit {
				if len(h.r.Commits) != 3 {
					t.Fatalf("step commit + trailing expected 3 commits, got %+v", h.r.Commits)
				}
				if h.r.Commits[0].Trigger != "auto-step" || h.r.Commits[0].Step != 1 ||
					h.r.Commits[1].Trigger != "auto-step" || h.r.Commits[1].Step != 2 ||
					h.r.Commits[2].Trigger != "auto-end" {
					t.Fatalf("commit triggers/order wrong: %+v", h.r.Commits)
				}
				if got := h.runGit("show", "--name-only", "--format=", h.r.Commits[0].Hash); got != "one.txt" {
					t.Fatalf("step1 commit paths=%q", got)
				}
				if got := h.runGit("show", "--name-only", "--format=", h.r.Commits[1].Hash); got != "two.txt" {
					t.Fatalf("step2 commit paths=%q", got)
				}
				if got := h.runGit("show", "--name-only", "--format=", h.r.Commits[2].Hash); got != "trailing.txt" {
					t.Fatalf("trailing commit paths=%q", got)
				}
				if !strings.Contains(status, "preexisting.txt") || strings.Contains(status, "one.txt") || strings.Contains(status, "two.txt") || strings.Contains(status, "trailing.txt") {
					t.Fatalf("commit-enabled working tree wrong: %q", status)
				}
			} else {
				if len(h.r.Commits) != 0 {
					t.Fatalf("commit-off produced commits: %+v", h.r.Commits)
				}
				for _, p := range []string{"one.txt", "two.txt", "trailing.txt", "preexisting.txt"} {
					if !strings.Contains(status, p) {
						t.Fatalf("commit-off lost dirty path %s: %q", p, status)
					}
				}
			}
			// Each finished step is verified and finalized exactly once.
			for i := 1; i <= 2; i++ {
				step := h.r.StepByIndex(i)
				if step == nil || step.FinalizedAt.IsZero() {
					t.Fatalf("step %d not finalized: %+v", i, step)
				}
			}
		})
	}
}

func TestStepPolicyFailedChildOnlyBlocksItsOwnStageAndLaterStageCommits(t *testing.T) {
	h := newStepPolicyHarness(t, []string{"first", "second"}, nil)
	h.m.svc.Settings.Delegation = true
	h.r.Delegation = true
	h.ingest(h.started(1, "s1-start"), false)
	if err := os.WriteFile(filepath.Join(h.ws, "one.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ingest(delegationSubagentEvent(event.AgentStarted, "child:stage1", "tester", "active", "verify first"), false)
	h.ingest(h.completed(1, "s1-complete"), true)
	// A child that started during step 1 fails after step 2 has started; the
	// failure still belongs to step 1, not the unrelated new stage.
	h.ingest(h.started(2, "s2-start"), false)
	h.ingest(delegationSubagentEvent(event.AgentCompleted, "child:stage1", "tester", "failed", "first stage failed"), true)
	step1 := h.r.StepByIndex(1)
	if step1 == nil || step1.Commit != "" || step1.FinalizedAt.IsZero() || len(step1.DelegationFailures) == 0 {
		t.Fatalf("stage 1 failed boundary wrong: %+v", step1)
	}
	if err := os.WriteFile(filepath.Join(h.ws, "two.txt"), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ingest(h.completed(2, "s2-complete"), true)
	step2 := h.r.StepByIndex(2)
	if step2 == nil || step2.Commit == "" || len(step2.DelegationFailures) != 0 {
		t.Fatalf("verified stage 2 did not commit independently: %+v commits=%+v", step2, h.r.Commits)
	}
	if len(h.r.Commits) != 1 || h.r.Commits[0].Trigger != "auto-step" || h.r.Commits[0].Step != 2 {
		t.Fatalf("unexpected commits after failed stage 1: %+v", h.r.Commits)
	}
	if got := h.runGit("show", "--name-only", "--format=", h.r.Commits[0].Hash); got != "two.txt" {
		t.Fatalf("stage 2 commit paths=%q", got)
	}
	status := h.runGit("status", "--porcelain")
	if !strings.Contains(status, "one.txt") || strings.Contains(status, "two.txt") {
		t.Fatalf("failed stage work should stay dirty while stage 2 is committed: %q", status)
	}
}
