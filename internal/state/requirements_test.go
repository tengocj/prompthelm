package state

import (
	"strings"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
)

func findReq(reqs []Requirement, kind, substr string) *Requirement {
	for i := range reqs {
		if reqs[i].Kind == kind && strings.Contains(reqs[i].Text, substr) {
			return &reqs[i]
		}
	}
	return nil
}

func TestRequirementTraceabilityStatusesAndProvenance(t *testing.T) {
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	r := NewRun("run-req", now)
	r.Brief = &brief.Brief{
		Objective:          "Add safe divide helper",
		Scope:              []string{"Update internal/calc/divide.go"},
		Constraints:        []string{"Keep public API stable"},
		Steps:              []string{"Add divide guard", "Run unit tests"},
		AcceptanceCriteria: []string{"Divide returns error on zero divisor", "Existing calculator tests pass"},
		Tests:              []string{"go test ./internal/calc"},
		Assumptions:        []string{"Division by zero returns an error"},
	}
	r.Status = StatusRunning
	r.Steps = []StepBoundary{
		{Index: 1, Label: "Add divide guard", Status: "completed", Verified: true, Explicit: true,
			Commit: "abc1234", CompletedAt: now, ChangedFiles: []FileChange{{Path: "divide.go", Status: "M", Verified: true, Committed: true}}},
		{Index: 2, Label: "Run unit tests", Status: "started", Explicit: true, StartedAt: now},
	}
	reqs := r.BuildRequirements()
	if len(reqs) < 6 {
		t.Fatalf("expected traceable requirements, got %+v", reqs)
	}
	if reqs[0].Kind != "objective" || reqs[0].Source != "explicit_brief" || reqs[0].Status != ReqPending {
		t.Fatalf("objective not traced honestly: %+v", reqs[0])
	}
	step1 := findReq(reqs, "step", "Add divide guard")
	if step1 == nil || step1.Status != ReqVerified || step1.StepIndex != 1 {
		t.Fatalf("step1 status wrong: %+v", step1)
	}
	if len(step1.Evidence) < 2 || step1.Evidence[1].Kind != "git" || !step1.Evidence[1].Verified || step1.Evidence[1].Source != "abc1234" {
		t.Fatalf("step1 provenance missing git evidence: %+v", step1.Evidence)
	}
	step2 := findReq(reqs, "step", "Run unit tests")
	if step2 == nil || step2.Status != ReqPending {
		t.Fatalf("step2 should be pending: %+v", step2)
	}
	assumption := findReq(reqs, "assumption", "Division by zero")
	if assumption == nil || assumption.Source != "inferred_brief" || assumption.Status != ReqUnverified {
		t.Fatalf("assumption should be marked inferred/unverified: %+v", assumption)
	}
	testReq := findReq(reqs, "test", "go test")
	if testReq == nil || testReq.Status != ReqPending {
		t.Fatalf("test requirement before results: %+v", testReq)
	}

	// Matching acceptance criterion inherits Git-verified step status.
	accept := findReq(reqs, "acceptance", "Divide returns error")
	if accept == nil || accept.Status != ReqVerified || accept.StepIndex != 1 {
		t.Fatalf("acceptance should link to verified step: %+v", accept)
	}

	// Reported test results are "reported", never "verified".
	r.Tests = []TestResult{{Name: "go test ./internal/calc", Status: "reported pass", Reported: true, Time: now}}
	reqs = r.BuildRequirements()
	testReq = findReq(reqs, "test", "go test")
	if testReq == nil || testReq.Status != ReqReported || len(testReq.Evidence) != 1 || testReq.Evidence[0].Kind != "test" {
		t.Fatalf("reported test requirement wrong: %+v", testReq)
	}
	// Failed test overrides reported pass.
	r.Tests = append(r.Tests, TestResult{Name: "go test ./internal/calc", Status: "reported fail", Reported: true, Time: now})
	reqs = r.BuildRequirements()
	testReq = findReq(reqs, "test", "go test")
	if testReq == nil || testReq.Status != ReqFailed {
		t.Fatalf("failing test requirement wrong: %+v", testReq)
	}

	// Skipped and failed steps surface accurately.
	r.Steps[1].Status = "completed"
	r.Steps[1].SkipReason = "no diff observed"
	reqs = r.BuildRequirements()
	step2 = findReq(reqs, "step", "Run unit tests")
	if step2 == nil || step2.Status != ReqSkipped {
		t.Fatalf("skipped step requirement wrong: %+v", step2)
	}
	r.Steps[1].SkipReason = ""
	r.Steps[1].VerificationFailed = true
	reqs = r.BuildRequirements()
	step2 = findReq(reqs, "step", "Run unit tests")
	if step2 == nil || step2.Status != ReqFailed {
		t.Fatalf("failed verification requirement wrong: %+v", step2)
	}
	r.Steps[1].VerificationFailed = false
	r.Steps[1].DelegationFailures = []string{"tester failed"}
	reqs = r.BuildRequirements()
	step2 = findReq(reqs, "step", "Run unit tests")
	if step2 == nil || step2.Status != ReqBlocked {
		t.Fatalf("delegation failure requirement wrong: %+v", step2)
	}

	// Completion summary persists coverage without inflating verified.
	r.Status = StatusCompleted
	r.Steps[1].DelegationFailures = nil
	r.Steps[1].Verified = false
	s := r.BuildSummary(now)
	if s.RequirementCoverage == "" || len(s.Requirements) != len(r.Requirements) {
		t.Fatalf("summary missing requirement coverage: %q %v", s.RequirementCoverage, s.Requirements)
	}
	if !strings.Contains(s.RequirementCoverage, "verified") || !strings.Contains(s.RequirementCoverage, "tracked") {
		t.Fatalf("coverage summary wrong: %q", s.RequirementCoverage)
	}
	// Persist round-trip compatibility: additive JSON field present.
	if len(r.Requirements) != len(reqs) || r.Requirements[0].ID != "R1" {
		t.Fatalf("run requirements not persisted on summary: %+v", r.Requirements)
	}
}

func TestRequirementTaskOnlyAndEmpty(t *testing.T) {
	now := time.Now().UTC()
	r := NewRun("r", now)
	if reqs := r.BuildRequirements(); len(reqs) != 0 {
		t.Fatalf("empty run should have no requirements: %+v", reqs)
	}
	r.Task = "Fix login redirect loop"
	reqs := r.BuildRequirements()
	if len(reqs) != 1 || reqs[0].Source != "explicit_task" || reqs[0].Status != ReqPending {
		t.Fatalf("task requirement wrong: %+v", reqs)
	}
	r.Status = StatusFailed
	r.Error = "planner crashed"
	reqs = r.BuildRequirements()
	if reqs[0].Status != ReqFailed || !strings.Contains(reqs[0].Reason, "planner crashed") {
		t.Fatalf("failed task requirement wrong: %+v", reqs[0])
	}
}

func TestCompletedRunWithRecoveredChildDoesNotReportRequirementsBlocked(t *testing.T) {
	now := time.Now().UTC()
	r := NewRun("r-recovered", now)
	r.Status = StatusCompleted
	r.Brief = &brief.Brief{
		Objective: "Add safe divide",
		Scope:     []string{"Update calculator"},
		Steps:     []string{"Add guard"},
	}
	r.Agents["child:test"] = &Agent{ID: "child:test", Name: "test-runner", Status: AgentFailed, Error: "first test run failed"}
	r.Agents["executor:main"] = &Agent{ID: "executor:main", Name: "main", Status: AgentDone}
	r.Steps = []StepBoundary{{Index: 1, Label: "Add guard", Status: "completed", Explicit: true}}
	reqs := r.BuildRequirements()
	scope := findReq(reqs, "requirement", "Update calculator")
	if scope == nil {
		t.Fatalf("scope requirement missing: %+v", reqs)
	}
	if scope.Status == ReqBlocked {
		t.Fatalf("completed run with recovered failed child marked requirement blocked: %+v", scope)
	}
	if scope.Status != ReqUnverified {
		t.Fatalf("scope requirement status=%s reason=%s", scope.Status, scope.Reason)
	}
	if len(scope.Evidence) == 0 || scope.Evidence[0].Kind != "agent" {
		t.Fatalf("historical failed agent evidence not retained: %+v", scope.Evidence)
	}
	// A non-completed run still reports the related agent as a blocker.
	r.Status = StatusFailed
	reqs = r.BuildRequirements()
	scope = findReq(reqs, "requirement", "Update calculator")
	if scope == nil || scope.Status != ReqBlocked {
		t.Fatalf("failed run requirement should be blocked: %+v", scope)
	}
}
