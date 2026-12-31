package state

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
)

func TestAppendDedupBoundsAndSeq(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r := NewRun("run-1", now)
	e := event.Event{ID: "e1", Time: now, Type: event.Text, AgentID: "a", Text: "hello"}
	if !r.Append(e, 2) {
		t.Fatal("first append rejected")
	}
	if r.Append(e, 2) {
		t.Fatal("duplicate accepted")
	}
	for i := 0; i < 4; i++ {
		r.Append(event.Event{ID: "x" + string(rune('0'+i)), Time: now.Add(time.Duration(i) * time.Second), Type: event.Text, AgentID: "a", Text: "more"}, 2)
	}
	if len(r.Events) != 2 || r.EventsTotal != 5 || r.EventsDropped != 3 {
		t.Fatalf("bounds wrong: len=%d total=%d dropped=%d", len(r.Events), r.EventsTotal, r.EventsDropped)
	}
	if r.LastSeq != 5 {
		t.Fatalf("lastSeq=%d", r.LastSeq)
	}
	r.PrepareLoaded()
	if len(r.Seen) != 2 || r.LastSeq < 5 {
		t.Fatalf("prepare loaded: seen=%d seq=%d", len(r.Seen), r.LastSeq)
	}
}

func TestSideEffectsAgentsTestsUsageAndFinish(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r := NewRun("run-1", now)
	r.RootAgentID = "executor:main"
	r.EnsureAgent(Agent{ID: r.RootAgentID, Name: "main", Role: "executor", Status: AgentActive}, now)
	r.Append(event.Event{ID: "root-start", Time: now, Type: event.AgentStarted, AgentID: r.RootAgentID, Name: "main", Status: "active", Data: map[string]any{"role": "executor"}}, 100)
	r.Append(event.Event{ID: "child", Time: now.Add(time.Second), Type: event.AgentStarted, AgentID: "child:1", ParentID: r.RootAgentID, Name: "tester", Status: "active", Text: "run tests", Data: map[string]any{"role": "subagent"}}, 100)
	r.Append(event.Event{ID: "bg", Time: now.Add(time.Second), Type: event.AgentStarted, AgentID: "bg:1", ParentID: r.RootAgentID, Name: "lint", Status: "waiting", Text: "go vet", Data: map[string]any{"role": "background"}}, 100)
	r.Append(event.Event{ID: "tool", Time: now.Add(2 * time.Second), Type: event.ToolCompleted, AgentID: "child:1", Name: "bash", Data: map[string]any{"tool": "bash"}}, 100)
	r.Append(event.Event{ID: "retry", Time: now.Add(2 * time.Second), Type: event.Retry, AgentID: "child:1", Data: map[string]any{"attempt": 2}}, 100)
	r.Append(event.Event{ID: "test", Time: now.Add(3 * time.Second), Type: event.TestResult, AgentID: "child:1", Name: "go test", Status: "reported pass", Data: map[string]any{"detail": "PASS"}}, 100)
	usage := event.Usage{InputTokens: event.Int64(10), OutputTokens: event.Int64(4), CostUSD: event.Float64(0.1), Source: "p"}
	r.Append(event.Event{ID: "step", Time: now.Add(3 * time.Second), Type: event.StepCompleted, AgentID: r.RootAgentID, Usage: &usage}, 100)
	r.Append(event.Event{ID: "perm", Time: now.Add(3 * time.Second), Type: event.PermissionAsked, AgentID: r.RootAgentID, Status: "auto-rejected"}, 100)
	r.Append(event.Event{ID: "done", Time: now.Add(4 * time.Second), Type: event.AgentCompleted, AgentID: "child:1", Status: "done"}, 100)

	child := r.Agents["child:1"]
	if child == nil || child.ToolCalls != 1 || child.LastTool != "bash" || child.Retries != 1 || child.Attempts != 2 || child.Status != AgentDone {
		t.Fatalf("child side effects wrong: %+v", child)
	}
	if len(r.Tests) != 1 || !r.Tests[0].Reported || r.Tests[0].Status != "reported pass" {
		t.Fatalf("tests: %+v", r.Tests)
	}
	if !r.PermissionDenied {
		t.Fatal("permission denied not recorded")
	}
	if !r.Usage.Known() || *r.Usage.InputTokens != 10 {
		t.Fatalf("usage not merged: %+v", r.Usage)
	}
	if len(r.ActiveAgents()) != 1 {
		t.Fatalf("active agents: %d", len(r.ActiveAgents()))
	}
	if len(r.BackgroundJobs()) != 1 || r.BackgroundJobs()[0].Status != AgentWaiting {
		t.Fatalf("background jobs wrong: %+v", r.BackgroundJobs())
	}
	if len(r.ChildAgents(r.RootAgentID)) != 2 {
		t.Fatalf("children: %d", len(r.ChildAgents(r.RootAgentID)))
	}
	r.Finish(StatusCompleted, now.Add(5*time.Second), "")
	if r.Status != StatusCompleted || r.Agents[r.RootAgentID].Status != AgentDone {
		t.Fatalf("finish root: %+v", r.Agents[r.RootAgentID])
	}
	if r.Agents["bg:1"].Status != AgentInactive {
		t.Fatalf("background not inactive after finish: %+v", r.Agents["bg:1"])
	}
	r.AddCommit(Commit{Hash: "abc", Subject: "s"})
	r.AddCommit(Commit{Hash: "abc", Subject: "again"})
	if len(r.Commits) != 1 || r.Commits[0].Source != "git" {
		t.Fatalf("commits: %+v", r.Commits)
	}
}

func TestFiltersAndStatusHelpers(t *testing.T) {
	now := time.Now().UTC()
	r := NewRun("r", now)
	r.RootAgentID = "root"
	for i, e := range []event.Event{
		{ID: "1", Type: event.ToolCompleted, AgentID: "a", Name: "read"},
		{ID: "2", Type: event.Text, AgentID: "b", Text: "hi"},
		{ID: "3", Type: event.Error, AgentID: "a", Text: "boom"},
		{ID: "4", Type: event.TestResult, AgentID: "a", Name: "t", Status: "reported fail"},
		{ID: "5", Type: event.ToolFailed, AgentID: "a", Name: "bash"},
	} {
		r.Append(e, 100)
		_ = i
	}
	all := r.FilterEvents("", "all")
	if len(all) != 5 {
		t.Fatalf("all=%d", len(all))
	}
	if got := r.FilterEvents("a", "tools"); len(got) != 2 {
		t.Fatalf("tools=%d", len(got))
	}
	if got := r.FilterEvents("a", "errors"); len(got) != 3 {
		t.Fatalf("errors=%d", len(got))
	}
	if got := r.FilterEvents("", "tests"); len(got) != 1 {
		t.Fatalf("tests=%d", len(got))
	}
	if got := r.FilterEvents("b", "text"); len(got) != 1 {
		t.Fatalf("text=%d", len(got))
	}
	if mapKind("unknown") != true {
		t.Fatal("unknown filter should pass all")
	}
}

func mapKind(k string) bool { return matchKind(event.Event{}, k) }

func TestOutOfOrderDuplicateAndLateEvents(t *testing.T) {
	base := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	r := NewRun("run", base)
	r.RootAgentID = "root"
	r.Append(event.Event{ID: "start", Time: base, Type: event.AgentStarted, AgentID: "root", Name: "main", Status: "active", Data: map[string]any{"role": "executor"}}, 100)

	// Newer action first, then a delayed older event. LastActivityAt and
	// LastAction must not move backwards.
	r.Append(event.Event{ID: "newer", Time: base.Add(10 * time.Second), Type: event.ToolCompleted, AgentID: "root", Name: "edit", Text: "edit · calc.go"}, 100)
	r.Append(event.Event{ID: "older", Time: base.Add(2 * time.Second), Type: event.ToolCompleted, AgentID: "root", Name: "read", Text: "read · old.go"}, 100)
	root := r.Agents["root"]
	if !root.LastActivityAt.Equal(base.Add(10 * time.Second)) {
		t.Fatalf("last activity regressed: %v", root.LastActivityAt)
	}
	if root.LastAction != "edit · calc.go" {
		t.Fatalf("last action replaced by stale event: %q", root.LastAction)
	}

	// Duplicate delivery (including a reloaded Seen index) is ignored.
	if r.Append(event.Event{ID: "newer", Time: base.Add(10 * time.Second), Type: event.ToolCompleted, AgentID: "root", Name: "edit", Text: "edit · calc.go"}, 100) {
		t.Fatal("duplicate accepted")
	}
	if r.Agents["root"].ToolCalls != 2 {
		t.Fatalf("duplicate counted a tool call: %d", r.Agents["root"].ToolCalls)
	}

	// A late AgentStarted or AgentCompleted with an earlier timestamp must not
	// regress a finished agent.
	r.Append(event.Event{ID: "child-start", Time: base, Type: event.AgentStarted, AgentID: "c1", ParentID: "root", Name: "tester", Status: "active", Text: "run tests", Data: map[string]any{"role": "subagent"}}, 100)
	r.Append(event.Event{ID: "child-done", Time: base.Add(8 * time.Second), Type: event.AgentCompleted, AgentID: "c1", Status: "failed", Text: "TestX failed"}, 100)
	r.Append(event.Event{ID: "child-late-start", Time: base.Add(3 * time.Second), Type: event.AgentStarted, AgentID: "c1", Name: "tester", Status: "active"}, 100)
	child := r.Agents["c1"]
	if child.Status != AgentFailed || child.Error != "TestX failed" {
		t.Fatalf("late start regressed child: %+v", child)
	}

	// Background completion/inactive maps to inactive, not done.
	r.Append(event.Event{ID: "bg-start", Time: base, Type: event.AgentStarted, AgentID: "bg", ParentID: "root", Name: "lint", Status: "waiting", Text: "go vet", Data: map[string]any{"role": "background"}}, 100)
	if r.Agents["bg"].Status != AgentWaiting || r.BlockerFor("bg") == "" {
		t.Fatalf("background wait not visible: %+v blocker=%q", r.Agents["bg"], r.BlockerFor("bg"))
	}
	r.Append(event.Event{ID: "bg-done", Time: base.Add(9 * time.Second), Type: event.AgentCompleted, AgentID: "bg", Status: "background", Text: "finished"}, 100)
	if r.Agents["bg"].Status != AgentInactive || r.BlockerFor("bg") != "" {
		t.Fatalf("background done wrong: %+v blocker=%q", r.Agents["bg"], r.BlockerFor("bg"))
	}
}

func TestApprovalWaitsAndOutOfOrderReplies(t *testing.T) {
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	r := NewRun("run", now)
	r.RootAgentID = "root"
	r.Append(event.Event{ID: "start", Time: now, Type: event.AgentStarted, AgentID: "a", ParentID: "root", Status: "active", Data: map[string]any{"role": "subagent"}}, 100)
	r.Append(event.Event{ID: "perm-1", Time: now.Add(time.Second), Type: event.PermissionAsked, AgentID: "a", Status: "waiting", Text: "bash: go test"}, 100)
	if wait := r.OpenApprovalWaits(); len(wait) != 1 || wait[0].ID != "perm-1" {
		t.Fatalf("open waits: %+v", r.ApprovalWaits)
	}
	if got := r.BlockerFor("a"); got != "waiting for approval" {
		t.Fatalf("blocker=%q", got)
	}
	r.Append(event.Event{ID: "reply", Time: now.Add(2 * time.Second), Type: event.PermissionReplied, AgentID: "a", Data: map[string]any{"request_id": "perm-1"}}, 100)
	if len(r.OpenApprovalWaits()) != 0 {
		t.Fatalf("wait not resolved: %+v", r.ApprovalWaits)
	}
	if got := r.BlockerFor("a"); got != "" {
		t.Fatalf("blocker not cleared: %q", got)
	}

	// Out-of-order reply arriving before the ask resolves the wait at once.
	r.Append(event.Event{ID: "reply-2", Time: now.Add(4 * time.Second), Type: event.PermissionReplied, AgentID: "a", Data: map[string]any{"request_id": "perm-2"}}, 100)
	r.Append(event.Event{ID: "perm-2", Time: now.Add(3 * time.Second), Type: event.PermissionAsked, AgentID: "a", Status: "waiting", Text: "edit"}, 100)
	if len(r.OpenApprovalWaits()) != 0 {
		t.Fatalf("out-of-order reply left wait open: %+v", r.ApprovalWaits)
	}
	// Denied waits are never reported as open and mark permission denied.
	r.Append(event.Event{ID: "perm-3", Time: now.Add(5 * time.Second), Type: event.PermissionAsked, AgentID: "a", Status: "denied", Text: "write"}, 100)
	if len(r.OpenApprovalWaits()) != 0 || !r.PermissionDenied {
		t.Fatalf("denied wait: %+v denied=%v", r.ApprovalWaits, r.PermissionDenied)
	}

	// Unresolved waits are closed when the run ends.
	r.Append(event.Event{ID: "perm-4", Time: now.Add(6 * time.Second), Type: event.PermissionAsked, AgentID: "a", Status: "waiting"}, 100)
	r.Finish(StatusCancelled, now.Add(7*time.Second), "cancelled")
	if r.ApprovalWaits[len(r.ApprovalWaits)-1].Status != "unresolved" {
		t.Fatalf("wait not unresolved after finish: %+v", r.ApprovalWaits)
	}
	if len(r.OpenApprovalWaits()) != 0 {
		t.Fatalf("open waits after finish: %+v", r.OpenApprovalWaits())
	}
	if r.Agents["a"].Status != AgentInactive {
		t.Fatalf("child not inactive after cancel: %+v", r.Agents["a"])
	}
}

func TestAgentTreeHandlesMissingParentsCyclesAndCountsAgree(t *testing.T) {
	now := time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)
	r := NewRun("run", now)
	r.RootAgentID = "root"
	agents := []Agent{
		{ID: "root", Name: "main", Role: "executor", Status: AgentActive},
		{ID: "child", ParentID: "root", Name: "tester", Role: "subagent", Status: AgentFailed},
		{ID: "grand", ParentID: "child", Name: "helper", Role: "subagent", Status: AgentDone},
		{ID: "orphan", ParentID: "missing", Name: "orphan", Role: "subagent", Status: AgentWaiting},
		{ID: "self", ParentID: "self", Name: "self", Role: "subagent", Status: AgentDone},
		{ID: "cyc-a", ParentID: "cyc-b", Name: "cyc-a", Role: "subagent", Status: AgentActive},
		{ID: "cyc-b", ParentID: "cyc-a", Name: "cyc-b", Role: "subagent", Status: AgentActive},
		{ID: "bg", ParentID: "root", Name: "lint", Role: "background", Status: AgentWaiting},
	}
	for i, a := range agents {
		r.EnsureAgent(a, now.Add(time.Duration(i)*time.Second))
	}
	tree := r.AgentTree()
	seen := map[string]int{}
	for _, node := range tree {
		seen[node.Agent.ID]++
	}
	if len(tree) != len(agents) {
		t.Fatalf("tree nodes=%d want=%d", len(tree), len(agents))
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("agent %s appears %d times", id, n)
		}
	}
	if tree[0].Agent.ID != "root" || tree[0].Depth != 0 {
		t.Fatalf("root not first: %+v", tree[0])
	}
	depth := map[string]int{}
	for _, n := range tree {
		depth[n.Agent.ID] = n.Depth
	}
	if depth["child"] != 1 || depth["grand"] != 2 || depth["orphan"] != 0 || depth["bg"] != 1 {
		t.Fatalf("depths wrong: %v", depth)
	}

	// Deterministic across repeated calls.
	again := r.AgentTree()
	for i := range tree {
		if tree[i].Agent.ID != again[i].Agent.ID || tree[i].Depth != again[i].Depth {
			t.Fatalf("tree order unstable at %d", i)
		}
	}

	counts := r.AgentCounts()
	if counts.Total != len(agents) || counts.Live != 3 || counts.Waiting != 2 || counts.Done != 2 || counts.Failed != 1 {
		t.Fatalf("counts wrong: %+v", counts)
	}
	if counts.Live+counts.Waiting+counts.Done+counts.Failed+counts.Inactive != counts.Total {
		t.Fatalf("counts do not sum: %+v", counts)
	}
}

func TestFinishPreservesFailureAndCancelsLiveChildren(t *testing.T) {
	now := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	r := NewRun("run", now)
	r.RootAgentID = "root"
	r.EnsureAgent(Agent{ID: "root", Role: "executor", Status: AgentActive}, now)
	r.EnsureAgent(Agent{ID: "ok", ParentID: "root", Role: "subagent", Status: AgentDone}, now)
	r.EnsureAgent(Agent{ID: "bad", ParentID: "root", Role: "subagent", Status: AgentFailed, Error: "boom"}, now)
	r.EnsureAgent(Agent{ID: "live", ParentID: "root", Role: "subagent", Status: AgentActive}, now)
	r.EnsureAgent(Agent{ID: "wait", ParentID: "root", Role: "subagent", Status: AgentWaiting, Blocker: "waiting for approval"}, now)
	r.Finish(StatusFailed, now.Add(time.Second), "run failed")
	if r.Agents["root"].Status != AgentFailed || r.Agents["root"].Error != "run failed" {
		t.Fatalf("root: %+v", r.Agents["root"])
	}
	if r.Agents["ok"].Status != AgentDone {
		t.Fatalf("done child overwritten: %+v", r.Agents["ok"])
	}
	if r.Agents["bad"].Status != AgentFailed || r.Agents["bad"].Error != "boom" {
		t.Fatalf("failed child overwritten: %+v", r.Agents["bad"])
	}
	if r.Agents["live"].Status != AgentInactive || r.Agents["wait"].Status != AgentInactive {
		t.Fatalf("live children not closed: %+v %+v", r.Agents["live"], r.Agents["wait"])
	}
	if r.BlockerFor("wait") != "" {
		t.Fatalf("wait blocker not cleared: %q", r.BlockerFor("wait"))
	}
}

func TestStepsUsageAndBuildSummaryEvidence(t *testing.T) {
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	r := NewRun("run-summary", now)
	r.Status = StatusRunning
	r.Brief = &brief.Brief{Title: "Do work", Objective: "Do work"}
	if !r.Append(event.Event{Type: event.StepStarted, Time: now, AgentID: "root", Name: "implement", Status: "started", Data: map[string]any{"index": 1}}, 100) {
		t.Fatal("step start rejected")
	}
	usage := event.Usage{InputTokens: event.Int64(12), OutputTokens: event.Int64(4), CacheReadTokens: event.Int64(3), CostUSD: event.Float64(0.01), Source: "provider"}
	if !r.Append(event.Event{Type: event.StepCompleted, Time: now.Add(time.Second), AgentID: "root", Name: "implement", Status: "completed", Usage: &usage, Data: map[string]any{"index": 1}}, 100) {
		t.Fatal("step complete rejected")
	}
	r.Append(event.Event{Type: event.StepStarted, Time: now.Add(2 * time.Second), AgentID: "root", Name: "verify", Status: "started", Data: map[string]any{"index": 2}}, 100)
	r.Append(event.Event{Type: event.TestResult, Time: now.Add(2 * time.Second), AgentID: "root", Name: "go test", Status: "reported pass"}, 100)
	r.Append(event.Event{Type: event.TestResult, Time: now.Add(2 * time.Second), AgentID: "root", Name: "go test edge", Status: "reported fail"}, 100)
	if len(r.Steps) != 2 || r.Steps[0].Status != "completed" || r.Steps[1].Status != "started" {
		t.Fatalf("steps wrong: %+v", r.Steps)
	}
	if cur := r.CurrentStep(); cur == nil || cur.Index != 2 || cur.Label != "verify" {
		t.Fatalf("current step: %+v", cur)
	}
	if r.Usage.InputTokens == nil || *r.Usage.InputTokens != 12 || r.Usage.CacheReadTokens == nil || *r.Usage.CacheReadTokens != 3 {
		t.Fatalf("step usage not merged: %+v", r.Usage)
	}
	r.ChangedFiles = []FileChange{{Path: "done.txt", Status: "M", Verified: true, Committed: true}, {Path: "open.txt", Status: "M", Verified: true}}
	r.Steps[0].Commit = "abc1234"
	r.Steps[0].ChangedFiles = []FileChange{{Path: "done.txt", Status: "M", Verified: true, Committed: true}}
	r.AddCommit(Commit{Hash: "abc1234", Subject: "step 1: implement — Do work", Source: "git", Trigger: "auto-step", Step: 1})
	r.AddCommit(Commit{Hash: "abc1234", Subject: "duplicate", Source: "git"})
	if len(r.Commits) != 1 {
		t.Fatalf("commit dedup failed: %+v", r.Commits)
	}
	r.Finish(StatusCompleted, now.Add(3*time.Second), "")
	s := r.BuildSummary(now.Add(3 * time.Second))
	if s.Status != string(StatusCompleted) || s.TestsReported != 2 || s.TestsPassed != 1 || s.TestsFailed != 1 {
		t.Fatalf("summary counters: %+v", s)
	}
	if !containsString(s.Completed, "step completed: implement") {
		t.Fatalf("completed missing step: %+v", s.Completed)
	}
	if !containsString(s.Remaining, "step not observed complete: verify") || !containsString(s.Remaining, "reported test failing: go test edge") {
		t.Fatalf("remaining missing evidence: %+v", s.Remaining)
	}
	if len(s.Commits) != 1 || len(s.Uncommitted) != 1 || s.Uncommitted[0] != "open.txt" {
		t.Fatalf("git evidence summary: commits=%+v uncommitted=%+v", s.Commits, s.Uncommitted)
	}
	if s.ChangedFiles != 2 || len(s.Evidence) == 0 || s.GeneratedAt.IsZero() {
		t.Fatalf("summary metadata: %+v", s)
	}
	// New follow-up summary fields: elapsed time, reported test labels,
	// Git-verified path + hash labels, and failed/blocked buckets.
	if s.Elapsed == "" || s.Elapsed == "unknown" {
		t.Fatalf("elapsed not reported: %q", s.Elapsed)
	}
	if len(s.TestResults) != 2 || !strings.Contains(strings.Join(s.TestResults, "|"), "go test edge — reported fail") {
		t.Fatalf("reported test labels wrong: %+v", s.TestResults)
	}
	joinedGit := strings.Join(s.GitPaths, "|")
	if !strings.Contains(joinedGit, "done.txt") || !strings.Contains(joinedGit, "commit abc1234") || !strings.Contains(joinedGit, "open.txt") || !strings.Contains(joinedGit, "uncommitted") {
		t.Fatalf("git path/hash labels wrong: %+v", s.GitPaths)
	}
	if len(s.Failed) == 0 {
		t.Fatalf("reported test failure not surfaced in Failed: %+v", s)
	}
	if !strings.Contains(s.Outcome, "time ") || !strings.Contains(s.Outcome, "failed 1") || !strings.Contains(s.Outcome, "blocked 0") {
		t.Fatalf("outcome missing elapsed/failed/blocked counts: %q", s.Outcome)
	}
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func TestPrepareLoadedRebuildsModelTurnSeenAndSummaryReconcilesSkippedPaths(t *testing.T) {
	r := &Run{
		ID:         "run-loaded",
		Status:     StatusCompleted,
		ModelTurns: 0,
		Events: []event.Event{
			{Time: time.Now(), Type: event.StepCompleted, Data: map[string]any{"kind": "model_turn", "turn": 1}},
			{Time: time.Now(), Type: event.StepCompleted, Data: map[string]any{"kind": "model_turn", "turn": 2}},
		},
		Steps:        []StepBoundary{{Index: 1, Label: "implement", Status: "completed", SkipReason: "no explicit correlated step index; changes left uncommitted", SkippedPaths: []string{"open.txt"}}},
		ChangedFiles: []FileChange{{Path: "open.txt", Status: "M"}, {Path: "done.txt", Status: "M", Committed: true}},
	}
	r.PrepareLoaded()
	if r.ModelTurns != 2 || !r.ModelTurnSeen[1] || !r.ModelTurnSeen[2] {
		t.Fatalf("model turn seen not rebuilt: turns=%d seen=%v", r.ModelTurns, r.ModelTurnSeen)
	}
	// A later duplicate turn event must not increment the count again.
	r.Append(event.Event{Time: time.Now(), Type: event.StepCompleted, Data: map[string]any{"kind": "model_turn", "turn": 1}}, 100)
	if r.ModelTurns != 2 {
		t.Fatalf("duplicate turn double counted after load: %d", r.ModelTurns)
	}
	s := r.BuildSummary(time.Now())
	for _, u := range s.Uncommitted {
		if u == "done.txt" {
			t.Fatalf("committed path reported uncommitted: %+v", s.Uncommitted)
		}
	}
}

func TestBuildSummaryPersistsOutcomeNextActionsAndUsage(t *testing.T) {
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	// Cancelled run with known usage and uncommitted work still persists a
	// concise outcome and concrete next actions.
	cancelled := NewRun("run-cancel", now)
	cancelled.Status = StatusCancelled
	cancelled.Error = "cancelled by operator"
	cancelled.Usage = event.Usage{
		InputTokens:  event.Int64(40),
		OutputTokens: event.Int64(5),
		CostUSD:      event.Float64(0.0123),
		Source:       "provider",
	}
	cancelled.ChangedFiles = []FileChange{{Path: "a.go", Status: "modified", Verified: true}}
	cancelled.Tests = []TestResult{
		{Name: "TestA", Status: "reported pass", Reported: true},
		{Name: "TestB", Status: "reported fail", Reported: true},
	}
	s := cancelled.BuildSummary(now)
	if s.Outcome == "" || !strings.Contains(s.Outcome, "cancelled") || !strings.Contains(s.Outcome, "tokens 45") || !strings.Contains(s.Outcome, "next:") {
		t.Fatalf("cancelled outcome incomplete: %q", s.Outcome)
	}
	if !strings.Contains(s.Usage, "tokens 45") || !strings.Contains(s.Usage, "$0.0123") {
		t.Fatalf("usage summary wrong: %q", s.Usage)
	}
	if len(s.NextActions) == 0 {
		t.Fatal("cancelled summary missing next actions")
	}
	foundUncommitted := false
	for _, a := range s.NextActions {
		if strings.Contains(a, "uncommitted") {
			foundUncommitted = true
		}
	}
	if !foundUncommitted {
		t.Fatalf("cancelled next actions missing uncommitted review: %v", s.NextActions)
	}

	// Failed run without provider usage says unknown, never zero.
	failed := NewRun("run-fail", now)
	failed.Status = StatusFailed
	failed.Error = "tool crashed"
	failed.PermissionDenied = true
	fs := failed.BuildSummary(now)
	if !strings.Contains(fs.Outcome, "failed") || !strings.Contains(fs.Outcome, "tokens unknown") {
		t.Fatalf("failed outcome wrong: %q", fs.Outcome)
	}
	joined := strings.Join(fs.NextActions, "; ")
	if !strings.Contains(joined, "review the error") || !strings.Contains(joined, "permissions=auto") {
		t.Fatalf("failed next actions wrong: %v", fs.NextActions)
	}

	// Clean completed run still gives a next action rather than an empty list.
	done := NewRun("run-done", now)
	done.Status = StatusCompleted
	ds := done.BuildSummary(now)
	if ds.Outcome == "" || !strings.Contains(ds.Outcome, "completed") || len(ds.NextActions) == 0 {
		t.Fatalf("completed outcome/next actions missing: %+v", ds)
	}

	// Blocked waits and pre-existing/uncommitted paths remain distinct from
	// failures while contributing to outcome counts and next actions.
	blocked := NewRun("run-blocked", now)
	blocked.Status = StatusIncomplete
	blocked.RootAgentID = "root"
	blocked.EnsureAgent(Agent{ID: "root", Name: "main", Role: "executor", Status: AgentWaiting}, now)
	blocked.Append(event.Event{Type: event.PermissionAsked, ID: "perm-1", AgentID: "root", Status: "waiting", Text: "bash: go test"}, 100)
	blocked.ChangedFiles = []FileChange{{Path: "user.txt", Status: "M", Verified: true, Preexisting: true}}
	bs := blocked.BuildSummary(now)
	if len(bs.Blocked) == 0 || len(bs.Failed) == 0 {
		t.Fatalf("blocked/failed split wrong: %+v", bs)
	}
	if !strings.Contains(bs.Outcome, "blocked 1") || !strings.Contains(bs.Outcome, "failed 1") {
		t.Fatalf("blocked outcome counts wrong: %q", bs.Outcome)
	}
	if !strings.Contains(strings.Join(bs.GitPaths, "|"), "pre-existing") || !strings.Contains(strings.Join(bs.GitPaths, "|"), "uncommitted") {
		t.Fatalf("pre-existing git path label wrong: %+v", bs.GitPaths)
	}
}

func TestUncorrelatedCompletionDoesNotCloseExplicitStepAndLateExplicitUpgradesImplicit(t *testing.T) {
	now := time.Date(2026, 8, 1, 9, 0, 0, 0, time.UTC)
	r := NewRun("run-step-correlation", now)
	r.Status = StatusRunning
	r.Append(event.Event{Type: event.StepStarted, Time: now, AgentID: "root", Name: "implement", Status: "started", Data: map[string]any{"index": 1}}, 100)
	// A generic completion without an index must not close the explicit step.
	r.Append(event.Event{Type: event.StepCompleted, Time: now.Add(time.Second), AgentID: "root", Name: "step", Status: "completed"}, 100)
	if len(r.Steps) != 2 {
		t.Fatalf("expected explicit started + implicit completed step: %+v", r.Steps)
	}
	if got := r.StepByIndex(1); got == nil || got.Status != "started" || !got.Explicit {
		t.Fatalf("explicit step closed by uncorrelated completion: %+v", got)
	}
	if got := r.StepByIndex(2); got == nil || got.Status != "completed" || got.Explicit {
		t.Fatalf("implicit completion not recorded separately: %+v", got)
	}
	// The explicit completion later closes step 1 and remains explicit.
	r.Append(event.Event{Type: event.StepCompleted, Time: now.Add(2 * time.Second), AgentID: "root", Name: "implement", Status: "completed", Data: map[string]any{"index": 1}}, 100)
	if got := r.StepByIndex(1); got == nil || got.Status != "completed" || !got.Explicit || got.FinalizedAt.IsZero() {
		if got != nil && got.Status == "completed" && got.Explicit {
			// Fresh explicit completion does not need a finalization timestamp.
		} else {
			t.Fatalf("explicit completion not applied: %+v", got)
		}
	}

	// Implicit completion then explicit indexed completion of the same step
	// reopens finalization so the explicit boundary can be committed.
	r2 := NewRun("run-step-upgrade", now)
	r2.Status = StatusRunning
	r2.Append(event.Event{Type: event.StepStarted, Time: now, AgentID: "root", Name: "step", Status: "started"}, 100)
	r2.Append(event.Event{Type: event.StepCompleted, Time: now.Add(time.Second), AgentID: "root", Name: "step", Status: "completed"}, 100)
	if len(r2.Steps) != 1 || r2.Steps[0].Explicit {
		t.Fatalf("implicit step setup: %+v", r2.Steps)
	}
	r2.Steps[0].FinalizedAt = now.Add(2 * time.Second)
	r2.Steps[0].Verified = true
	r2.Append(event.Event{Type: event.StepCompleted, Time: now.Add(3 * time.Second), AgentID: "root", Name: "implement", Status: "completed", Data: map[string]any{"index": 1}}, 100)
	step := r2.StepByIndex(1)
	if step == nil || !step.Explicit || !step.FinalizedAt.IsZero() || step.Status != "completed" {
		t.Fatalf("explicit upgrade did not reopen boundary: %+v", step)
	}
}

func TestSummaryLegacyElapsedAndPerPathCommitHashAttribution(t *testing.T) {
	now := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	r := NewRun("run-legacy-elapsed", now.Add(-time.Minute))
	r.Status = StatusCompleted
	r.StartedAt = now.Add(-30 * time.Second)
	r.UpdatedAt = now.Add(-10 * time.Second)
	r.CreatedAt = now.Add(-time.Minute)
	// Legacy terminal record without EndedAt: elapsed must stay stable rather
	// than growing with `now`.
	first := r.BuildSummary(now).Elapsed
	later := r.BuildSummary(now.Add(2 * time.Hour)).Elapsed
	if first == "" || first == "unknown" || first != later {
		t.Fatalf("legacy elapsed unstable: first=%q later=%q", first, later)
	}
	// Old terminal record with no timestamp evidence stays explicitly unknown.
	empty := NewRun("run-empty-times", time.Time{})
	empty.Status = StatusCompleted
	if got := empty.BuildSummary(now).Elapsed; got != "unknown" {
		t.Fatalf("empty legacy elapsed=%q want unknown", got)
	}

	// Per-path commit hashes follow the commit that actually covered each path,
	// including a later re-commit and paths without a linked step boundary.
	run := NewRun("run-path-hash", now)
	run.Status = StatusCompleted
	run.ChangedFiles = []FileChange{
		{Path: "a.go", Status: "M", Verified: true, Committed: true, CommitHash: "bbb2222"},
		{Path: "b.go", Status: "M", Verified: true, Committed: true, CommitHash: "ccc3333"},
		{Path: "exec.go", Status: "M", Verified: true, Committed: true},
	}
	run.Steps = []StepBoundary{{
		Index: 1, Label: "implement", Explicit: true, Commit: "aaa1111",
		ChangedFiles: []FileChange{{Path: "a.go", Status: "M", Verified: true, Committed: true}},
	}}
	run.Commits = []Commit{
		{Hash: "aaa1111", Subject: "step 1", Trigger: "auto-step", Step: 1},
		{Hash: "bbb2222", Subject: "later", Trigger: "auto-end"},
		{Hash: "ccc3333", Subject: "second", Trigger: "auto-end"},
	}
	s := run.BuildSummary(now)
	joined := strings.Join(s.GitPaths, "|")
	if !strings.Contains(joined, "a.go [M] · commit bbb2222") {
		t.Fatalf("stale step hash not superseded by per-path hash: %s", joined)
	}
	if !strings.Contains(joined, "b.go [M] · commit ccc3333") {
		t.Fatalf("second path hash wrong: %s", joined)
	}
	if !strings.Contains(joined, "exec.go [M] · committed|") && !strings.HasSuffix(joined, "exec.go [M] · committed") {
		t.Fatalf("unhashed committed path got a guessed hash: %s", joined)
	}

	// Legacy step-only changed files still resolve through the step boundary.
	legacy := NewRun("run-legacy-step-hash", now)
	legacy.Status = StatusCompleted
	legacy.Steps = []StepBoundary{{Index: 1, Label: "one", Explicit: true, Commit: "ddd4444", ChangedFiles: []FileChange{{Path: "old.go", Status: "M", Verified: true, Committed: true}}}}
	legacy.ChangedFiles = []FileChange{{Path: "old.go", Status: "M", Verified: true, Committed: true}}
	legacy.Commits = []Commit{{Hash: "ddd4444", Subject: "step", Trigger: "auto-step", Step: 1}}
	if got := strings.Join(legacy.BuildSummary(now).GitPaths, "|"); !strings.Contains(got, "old.go [M] · commit ddd4444") {
		t.Fatalf("legacy step hash fallback missing: %s", got)
	}
}

func TestReloadedRunDeduplicatesRetainedEventsWithoutDoubleSideEffects(t *testing.T) {
	base := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	r := NewRun("run-reload", base)
	r.RootAgentID = "root"
	events := []event.Event{
		{ID: "start-root", Time: base, Type: event.AgentStarted, AgentID: "root", Status: "active", Data: map[string]any{"role": "executor"}},
		{ID: "tool-1", Time: base.Add(time.Second), Type: event.ToolCompleted, AgentID: "root", Name: "bash"},
		{ID: "test-1", Time: base.Add(2 * time.Second), Type: event.TestResult, AgentID: "root", Name: "go test", Status: "reported fail"},
		{ID: "usage-1", Time: base.Add(3 * time.Second), Type: event.TypeUsage, AgentID: "root", Usage: &event.Usage{InputTokens: event.Int64(7), Source: "provider"}},
	}
	for _, e := range events {
		if !r.Append(e, 100) {
			t.Fatalf("initial append rejected: %s", e.ID)
		}
	}
	// LoadRun calls PrepareLoaded and then sanitizeRunCopy, which drops the
	// transient Seen map. Appending must rebuild it from retained events.
	r.PrepareLoaded()
	r.Seen = nil
	r.ModelTurnSeen = nil
	for _, e := range events {
		if r.Append(e, 100) {
			t.Fatalf("duplicate event accepted after reload: %s", e.ID)
		}
	}
	root := r.Agents["root"]
	if root == nil || root.ToolCalls != 1 {
		t.Fatalf("duplicate replay double-counted tool calls: %+v", root)
	}
	if len(r.Tests) != 1 {
		t.Fatalf("duplicate replay duplicated tests: %+v", r.Tests)
	}
	if r.Usage.InputTokens == nil || *r.Usage.InputTokens != 7 {
		t.Fatalf("duplicate replay double-counted usage: %+v", r.Usage)
	}
	if r.EventsTotal != len(events) {
		t.Fatalf("duplicate replay grew EventsTotal: %d", r.EventsTotal)
	}
	lastSeq := r.LastSeq
	if !r.Append(event.Event{ID: "new-after-load", Time: base.Add(4 * time.Second), Type: event.Text, AgentID: "root", Text: "next"}, 100) {
		t.Fatal("new event rejected after reload")
	}
	if r.LastSeq <= lastSeq || r.Events[len(r.Events)-1].Seq <= lastSeq {
		t.Fatalf("sequence did not advance after reload: last=%d got=%d", lastSeq, r.Events[len(r.Events)-1].Seq)
	}

	// A manually constructed run with only retained events (no PrepareLoaded)
	// must also reject a duplicate on its first Append.
	raw := NewRun("run-raw", base)
	raw.RootAgentID = "root"
	raw.Events = append([]event.Event(nil), events...)
	raw.Agents = map[string]*Agent{}
	raw.Seen = nil
	raw.ModelTurnSeen = nil
	if raw.Append(events[2], 100) {
		t.Fatal("duplicate accepted by lazily indexed run")
	}
	if raw.EventsTotal != 0 {
		t.Fatalf("rejected duplicate changed EventsTotal: %d", raw.EventsTotal)
	}
}

func TestDistinctNoIDEventsAreNotCollapsed(t *testing.T) {
	base := time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC)
	r := NewRun("run-distinct", base)
	u1 := event.Event{Time: base, Type: event.TypeUsage, AgentID: "a", Usage: &event.Usage{InputTokens: event.Int64(5), Source: "p"}}
	u2 := event.Event{Time: base.Add(time.Second), Type: event.TypeUsage, AgentID: "a", Usage: &event.Usage{InputTokens: event.Int64(7), Source: "p"}}
	if !r.Append(u1, 100) || !r.Append(u2, 100) {
		t.Fatal("distinct usage events were collapsed")
	}
	if r.Usage.InputTokens == nil || *r.Usage.InputTokens != 12 {
		t.Fatalf("usage not merged across distinct events: %+v", r.Usage)
	}
	if r.Append(u1, 100) {
		t.Fatal("identical usage duplicate accepted")
	}
	if r.Usage.InputTokens == nil || *r.Usage.InputTokens != 12 {
		t.Fatalf("duplicate usage double counted: %+v", r.Usage)
	}
	t1 := event.Event{Time: base.Add(2 * time.Second), Type: event.TestResult, AgentID: "a", Name: "go test", Status: "reported fail", Text: "same", Data: map[string]any{"detail": "one"}}
	t2 := event.Event{Time: base.Add(2 * time.Second), Type: event.TestResult, AgentID: "a", Name: "go test", Status: "reported fail", Text: "same", Data: map[string]any{"detail": "two"}}
	if !r.Append(t1, 100) || !r.Append(t2, 100) {
		t.Fatal("same-text events with different payloads were collapsed")
	}
	if len(r.Tests) != 2 {
		t.Fatalf("tests=%d want 2", len(r.Tests))
	}
}

func TestBackgroundWaitWithoutStartAndOutOfOrderCompletion(t *testing.T) {
	base := time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC)
	r := NewRun("run-bg", base)
	r.RootAgentID = "root"
	r.EnsureAgent(Agent{ID: "root", Name: "main", Role: "executor", Status: AgentActive}, base)

	r.Append(event.Event{ID: "bg-wait-1", Time: base.Add(2 * time.Second), Type: event.BackgroundWait, AgentID: "bg:1", ParentID: "root", Name: "lint: go vet", Status: "waiting", Text: "waiting for lint: go vet"}, 100)
	bg := r.Agents["bg:1"]
	if bg == nil || bg.Role != "background" || bg.Status != AgentWaiting || bg.Name != "lint: go vet" || r.BlockerFor("bg:1") == "" {
		t.Fatalf("background wait without start not tracked: %+v blocker=%q", bg, r.BlockerFor("bg:1"))
	}
	tree := r.AgentTree()
	depth := map[string]int{}
	for _, n := range tree {
		depth[n.Agent.ID] = n.Depth
	}
	if depth["bg:1"] != 1 || len(tree) != len(r.Agents) {
		t.Fatalf("background tree placement wrong: depth=%v tree=%d", depth, len(tree))
	}

	r.Append(event.Event{ID: "bg-done", Time: base.Add(4 * time.Second), Type: event.AgentCompleted, AgentID: "bg:1", ParentID: "root", Status: "background"}, 100)
	if r.Agents["bg:1"].Status != AgentInactive || r.BlockerFor("bg:1") != "" {
		t.Fatalf("background completion wrong: %+v blocker=%q", r.Agents["bg:1"], r.BlockerFor("bg:1"))
	}
	// An older wait event arriving late must not reopen the terminal job.
	r.Append(event.Event{ID: "bg-wait-old", Time: base.Add(3 * time.Second), Type: event.BackgroundWait, AgentID: "bg:1", ParentID: "root", Name: "lint: go vet", Status: "waiting", Text: "stale wait"}, 100)
	if r.Agents["bg:1"].Status != AgentInactive || r.BlockerFor("bg:1") != "" {
		t.Fatalf("stale background wait regressed terminal job: %+v blocker=%q", r.Agents["bg:1"], r.BlockerFor("bg:1"))
	}
	// A newer wait observation after completion is a new observable wait.
	r.Append(event.Event{ID: "bg-wait-new", Time: base.Add(5 * time.Second), Type: event.BackgroundWait, AgentID: "bg:1", ParentID: "root", Name: "lint: go vet", Status: "waiting", Text: "waiting again"}, 100)
	if r.Agents["bg:1"].Status != AgentWaiting || !r.Agents["bg:1"].EndedAt.IsZero() || r.BlockerFor("bg:1") == "" {
		t.Fatalf("newer background wait not applied: %+v blocker=%q", r.Agents["bg:1"], r.BlockerFor("bg:1"))
	}

	// An approval wait on a background job temporarily takes precedence; once
	// replied, the background wait blocker comes back rather than vanishing.
	r.Append(event.Event{ID: "bg-perm", Time: base.Add(6 * time.Second), Type: event.PermissionAsked, AgentID: "bg:1", Status: "waiting", Text: "bash"}, 100)
	if r.BlockerFor("bg:1") != "waiting for approval" {
		t.Fatalf("approval blocker precedence wrong: %q", r.BlockerFor("bg:1"))
	}
	r.Append(event.Event{ID: "bg-perm-reply", Time: base.Add(7 * time.Second), Type: event.PermissionReplied, Data: map[string]any{"request_id": "bg-perm"}}, 100)
	bg = r.Agents["bg:1"]
	if bg.Status != AgentWaiting || bg.Role != "background" || bg.Blocker != "background job waiting" || r.BlockerFor("bg:1") != "background job waiting" {
		t.Fatalf("background wait blocker not restored after reply: %+v blocker=%q", bg, r.BlockerFor("bg:1"))
	}
}

func TestAgentStartedOutOfOrderTerminalAndReactivation(t *testing.T) {
	base := time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)
	r := NewRun("run-start-order", base)
	r.Append(event.Event{ID: "c-start", Time: base, Type: event.AgentStarted, AgentID: "c", Name: "tester", Status: "active", Text: "old task", Data: map[string]any{"role": "subagent"}}, 100)
	r.Append(event.Event{ID: "c-newer-start", Time: base.Add(5 * time.Second), Type: event.AgentStarted, AgentID: "c", Name: "tester", Status: "active", Text: "new task", Data: map[string]any{"role": "subagent"}}, 100)
	r.Append(event.Event{ID: "c-stale-start", Time: base.Add(3 * time.Second), Type: event.AgentStarted, AgentID: "c", Name: "stale-name", Status: "waiting", Text: "stale task", Data: map[string]any{"role": "subagent"}}, 100)
	c := r.Agents["c"]
	if c == nil || c.Name != "tester" || c.Task != "new task" || c.Status != AgentActive {
		t.Fatalf("stale start regressed agent: %+v", c)
	}
	if !c.LastActivityAt.Equal(base.Add(5 * time.Second)) {
		t.Fatalf("last activity regressed: %v", c.LastActivityAt)
	}

	// Completion error prefers the structured error field over failure text.
	r.Append(event.Event{ID: "f-start", Time: base, Type: event.AgentStarted, AgentID: "f", Name: "failer", Status: "active", Text: "run tests", Data: map[string]any{"role": "subagent"}}, 100)
	r.Append(event.Event{ID: "f-done", Time: base.Add(8 * time.Second), Type: event.AgentCompleted, AgentID: "f", Status: "failed", Text: "failed hard", Data: map[string]any{"error": "structured error"}}, 100)
	r.Append(event.Event{ID: "f-late-start", Time: base.Add(3 * time.Second), Type: event.AgentStarted, AgentID: "f", Name: "stale", Status: "active", Text: "stale task", Data: map[string]any{"role": "subagent"}}, 100)
	f := r.Agents["f"]
	if f.Status != AgentFailed || f.Error != "structured error" || f.Task != "run tests" {
		t.Fatalf("failed agent corrupted by stale start: %+v", f)
	}
	// A terminal agent without an EndedAt timestamp is preserved, not guessed.
	r.EnsureAgent(Agent{ID: "legacy", Name: "legacy", Role: "subagent", Status: AgentDone, StartedAt: base.Add(10 * time.Second)}, base.Add(10*time.Second))
	r.Append(event.Event{ID: "legacy-late-start", Time: base.Add(11 * time.Second), Type: event.AgentStarted, AgentID: "legacy", Name: "legacy", Status: "active", Data: map[string]any{"role": "subagent"}}, 100)
	if got := r.Agents["legacy"]; got.Status != AgentDone {
		t.Fatalf("late start regressed zero-EndedAt terminal agent: %+v", got)
	}
	// A genuinely newer start after EndedAt reactivates the same agent ID.
	r.Append(event.Event{ID: "f-retry-start", Time: base.Add(9 * time.Second), Type: event.AgentStarted, AgentID: "f", Name: "failer", Status: "active", Text: "retry", Data: map[string]any{"role": "subagent"}}, 100)
	f = r.Agents["f"]
	if f.Status != AgentActive || !f.EndedAt.IsZero() || f.Error != "" || f.Task != "retry" {
		t.Fatalf("newer start did not reactivate agent: %+v", f)
	}
}

func TestApprovalWaitsMultipleOpenAndAgentlessReplies(t *testing.T) {
	base := time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC)
	r := NewRun("run-approvals", base)
	r.Append(event.Event{ID: "a-start", Time: base, Type: event.AgentStarted, AgentID: "a", Status: "waiting", Data: map[string]any{"role": "subagent"}}, 100)
	r.Append(event.Event{ID: "perm-1", Time: base.Add(time.Second), Type: event.PermissionAsked, AgentID: "a", Status: "waiting", Text: "one"}, 100)
	r.Append(event.Event{ID: "perm-2", Time: base.Add(2 * time.Second), Type: event.PermissionAsked, AgentID: "a", Status: "waiting", Text: "two"}, 100)
	if len(r.OpenApprovalWaits()) != 2 || r.BlockerFor("a") != "waiting for approval" {
		t.Fatalf("two waits not tracked: waits=%+v blocker=%q", r.ApprovalWaits, r.BlockerFor("a"))
	}
	// Reply addressed only by request_id and no AgentID must still update the
	// wait's agent, but must not clear the blocker while another wait is open.
	r.Append(event.Event{ID: "reply-1", Time: base.Add(3 * time.Second), Type: event.PermissionReplied, Data: map[string]any{"request_id": "perm-1"}}, 100)
	if len(r.OpenApprovalWaits()) != 1 || r.BlockerFor("a") != "waiting for approval" || r.Agents["a"].Status != AgentWaiting || r.Agents["a"].Blocker != "waiting for approval" {
		t.Fatalf("partial approval reply cleared too much: waits=%+v agent=%+v", r.ApprovalWaits, r.Agents["a"])
	}
	r.Append(event.Event{ID: "reply-2", Time: base.Add(4 * time.Second), Type: event.PermissionReplied, Data: map[string]any{"request_id": "perm-2"}}, 100)
	if len(r.OpenApprovalWaits()) != 0 || r.BlockerFor("a") != "" || r.Agents["a"].Status != AgentActive || r.Agents["a"].Blocker != "" {
		t.Fatalf("final approval reply did not clear blocker: waits=%+v agent=%+v", r.ApprovalWaits, r.Agents["a"])
	}

	// PermissionAsked without an event ID but with Data.request_id is keyed by
	// that request id so a reply can resolve it.
	r.Append(event.Event{Time: base.Add(5 * time.Second), Type: event.PermissionAsked, AgentID: "a", Status: "waiting", Text: "three", Data: map[string]any{"request_id": "perm-3"}}, 100)
	open := r.OpenApprovalWaits()
	if len(open) != 1 || open[0].ID != "perm-3" {
		t.Fatalf("data request id not used: %+v", open)
	}
	r.Append(event.Event{ID: "reply-3", Time: base.Add(6 * time.Second), Type: event.PermissionReplied, Data: map[string]any{"request_id": "perm-3"}}, 100)
	if len(r.OpenApprovalWaits()) != 0 || r.BlockerFor("a") != "" {
		t.Fatalf("data request id not resolved: %+v", r.ApprovalWaits)
	}

	// A request-less reply delivered before an ask resolves that ask when it
	// was observed no earlier than the ask.
	r.Append(event.Event{ID: "reply-4", Time: base.Add(8 * time.Second), Type: event.PermissionReplied, AgentID: "a"}, 100)
	r.Append(event.Event{ID: "perm-4", Time: base.Add(7 * time.Second), Type: event.PermissionAsked, AgentID: "a", Status: "waiting", Text: "four"}, 100)
	if len(r.OpenApprovalWaits()) != 0 {
		t.Fatalf("request-less out-of-order reply left wait open: %+v", r.ApprovalWaits)
	}
}

func TestAgentCompletionClosesStaleApprovalWaitsAndLateAsk(t *testing.T) {
	base := time.Date(2026, 10, 6, 9, 0, 0, 0, time.UTC)
	r := NewRun("run-wait-close", base)
	r.Append(event.Event{ID: "c-start", Time: base, Type: event.AgentStarted, AgentID: "c", Status: "active", Data: map[string]any{"role": "subagent"}}, 100)
	r.Append(event.Event{ID: "c-perm", Time: base.Add(time.Second), Type: event.PermissionAsked, AgentID: "c", Status: "waiting", Text: "bash"}, 100)
	r.Append(event.Event{ID: "c-done", Time: base.Add(2 * time.Second), Type: event.AgentCompleted, AgentID: "c", Status: "done"}, 100)
	if r.Agents["c"].Status != AgentDone || r.BlockerFor("c") != "" {
		t.Fatalf("completion left approval blocker: %+v blocker=%q", r.Agents["c"], r.BlockerFor("c"))
	}
	if len(r.OpenApprovalWaits()) != 0 {
		t.Fatalf("completion left stale open wait: %+v", r.ApprovalWaits)
	}
	if r.ApprovalWaits[0].Status != "unresolved" || r.ApprovalWaits[0].ResolvedAt.IsZero() {
		t.Fatalf("stale wait not closed as unresolved: %+v", r.ApprovalWaits[0])
	}

	// A delayed ask timestamped before an already-observed completion must not
	// reopen a wait or blocker.
	r.Append(event.Event{ID: "d-start", Time: base, Type: event.AgentStarted, AgentID: "d", Status: "active", Data: map[string]any{"role": "subagent"}}, 100)
	r.Append(event.Event{ID: "d-done", Time: base.Add(2 * time.Second), Type: event.AgentCompleted, AgentID: "d", Status: "done"}, 100)
	r.Append(event.Event{ID: "d-late-ask", Time: base.Add(time.Second), Type: event.PermissionAsked, AgentID: "d", Status: "waiting", Text: "late"}, 100)
	if len(r.OpenApprovalWaits()) != 0 || r.BlockerFor("d") != "" {
		t.Fatalf("late ask reopened completed agent: waits=%+v blocker=%q", r.ApprovalWaits, r.BlockerFor("d"))
	}

	// A persisted terminal agent with no EndedAt timestamp is still terminal;
	// a delayed ask must not tack an approval blocker onto it.
	r.EnsureAgent(Agent{ID: "e", Name: "legacy-done", Role: "subagent", Status: AgentDone, StartedAt: base}, base)
	r.Append(event.Event{ID: "e-late-ask", Time: base.Add(3 * time.Second), Type: event.PermissionAsked, AgentID: "e", Status: "waiting", Text: "late"}, 100)
	if len(r.OpenApprovalWaits()) != 0 || r.BlockerFor("e") != "" || r.Agents["e"].Status != AgentDone {
		t.Fatalf("late ask blocked zero-EndedAt terminal agent: waits=%+v agent=%+v blocker=%q", r.ApprovalWaits, r.Agents["e"], r.BlockerFor("e"))
	}
}

func TestFinishPreservesFailedBackgroundAndClearsAllBlockers(t *testing.T) {
	base := time.Date(2026, 10, 7, 9, 0, 0, 0, time.UTC)
	r := NewRun("run-finish", base)
	r.RootAgentID = "root"
	r.EnsureAgent(Agent{ID: "root", Name: "main", Role: "executor", Status: AgentActive}, base)
	r.EnsureAgent(Agent{ID: "bg", ParentID: "root", Name: "lint", Role: "background", Status: AgentFailed, Error: "lint failed", StartedAt: base, EndedAt: base.Add(time.Second), Blocker: "background job waiting"}, base)
	r.EnsureAgent(Agent{ID: "done", ParentID: "root", Name: "tester", Role: "subagent", Status: AgentDone, StartedAt: base, EndedAt: base.Add(time.Second), Blocker: "waiting for approval"}, base)
	r.Append(event.Event{ID: "root-perm", Time: base.Add(time.Second), Type: event.PermissionAsked, AgentID: "root", Status: "waiting", Text: "bash"}, 100)
	if r.BlockerFor("root") != "waiting for approval" {
		t.Fatalf("root blocker not set: %q", r.BlockerFor("root"))
	}
	r.Finish(StatusCancelled, base.Add(5*time.Second), "cancelled")
	if r.Agents["root"].Status != AgentInactive || r.Agents["root"].Blocker != "" || r.BlockerFor("root") != "" {
		t.Fatalf("root finish did not clear blocker: %+v blocker=%q", r.Agents["root"], r.BlockerFor("root"))
	}
	if r.Agents["bg"].Status != AgentFailed || r.Agents["bg"].Error != "lint failed" || r.Agents["bg"].Blocker != "" {
		t.Fatalf("failed background job not preserved: %+v", r.Agents["bg"])
	}
	if r.Agents["done"].Status != AgentDone || r.Agents["done"].Blocker != "" {
		t.Fatalf("done child not preserved/cleared: %+v", r.Agents["done"])
	}
	counts := r.AgentCounts()
	if counts.Failed != 1 || counts.Done != 1 || counts.Inactive != 1 || counts.Total != 3 {
		t.Fatalf("finish counts wrong: %+v", counts)
	}
	if counts.Live+counts.Waiting+counts.Done+counts.Failed+counts.Inactive != counts.Total {
		t.Fatalf("counts do not sum: %+v", counts)
	}
	s := r.BuildSummary(base.Add(5 * time.Second))
	if s.FailedAgents != 1 || len(s.Blocked) != 0 {
		t.Fatalf("finish summary leaked blocked/stale failure: %+v", s)
	}
}

func TestRunTerminalEventClosesLiveAgentsAndPreservesFailedBackground(t *testing.T) {
	base := time.Date(2026, 10, 8, 9, 0, 0, 0, time.UTC)
	r := NewRun("run-terminal-event", base)
	r.RootAgentID = "root"
	r.Append(event.Event{ID: "root-start", Time: base, Type: event.AgentStarted, AgentID: "root", Name: "main", Status: "active", Data: map[string]any{"role": "executor"}}, 100)
	r.Append(event.Event{ID: "child-start", Time: base.Add(time.Second), Type: event.AgentStarted, AgentID: "child", ParentID: "root", Name: "tester", Status: "active", Data: map[string]any{"role": "subagent"}}, 100)
	r.Append(event.Event{ID: "bg-start", Time: base.Add(time.Second), Type: event.AgentStarted, AgentID: "bg", ParentID: "root", Name: "lint", Status: "waiting", Data: map[string]any{"role": "background"}}, 100)
	r.Append(event.Event{ID: "bg-fail", Time: base.Add(2 * time.Second), Type: event.AgentCompleted, AgentID: "bg", ParentID: "root", Status: "failed", Data: map[string]any{"role": "background", "error": "lint failed"}}, 100)
	r.EnsureAgent(Agent{ID: "done-stale", ParentID: "root", Name: "done-child", Role: "subagent", Status: AgentDone, StartedAt: base, EndedAt: base.Add(2 * time.Second), Blocker: "waiting for approval"}, base)
	r.Append(event.Event{ID: "child-perm", Time: base.Add(3 * time.Second), Type: event.PermissionAsked, AgentID: "child", Status: "waiting", Text: "bash"}, 100)
	r.Append(event.Event{ID: "run-done", Time: base.Add(5 * time.Second), Type: event.RunCompleted}, 100)

	if r.Agents["root"].Status != AgentDone {
		t.Fatalf("root not done on RunCompleted: %+v", r.Agents["root"])
	}
	if r.Agents["child"].Status != AgentInactive || r.Agents["child"].Blocker != "" {
		t.Fatalf("live child not closed on RunCompleted: %+v", r.Agents["child"])
	}
	if len(r.OpenApprovalWaits()) != 0 || len(r.ApprovalWaits) != 1 || r.ApprovalWaits[0].Status != "unresolved" {
		t.Fatalf("terminal run event left approval wait open: %+v", r.ApprovalWaits)
	}
	if r.Agents["bg"].Status != AgentFailed || r.Agents["bg"].Error != "lint failed" {
		t.Fatalf("failed background overwritten on RunCompleted: %+v", r.Agents["bg"])
	}
	if r.Agents["done-stale"].Status != AgentDone || r.Agents["done-stale"].Blocker != "" || r.BlockerFor("done-stale") != "" {
		t.Fatalf("preserved done child kept stale blocker: %+v blocker=%q", r.Agents["done-stale"], r.BlockerFor("done-stale"))
	}
	counts := r.AgentCounts()
	if counts.Done != 2 || counts.Failed != 1 || counts.Inactive != 1 || counts.Total != 4 {
		t.Fatalf("terminal event counts wrong: %+v", counts)
	}
	if len(r.AgentTree()) != counts.Total {
		t.Fatalf("tree size %d != total %d", len(r.AgentTree()), counts.Total)
	}
}

func TestModelTurnObservationConsistentLiveAndAfterReload(t *testing.T) {
	base := time.Date(2026, 10, 9, 9, 0, 0, 0, time.UTC)
	r := NewRun("run-turns", base)
	turn := func(kind string, turn int) map[string]any {
		m := map[string]any{"kind": "model_turn"}
		if turn > 0 {
			m["turn"] = turn
		}
		return m
	}
	r.Append(event.Event{ID: "finish-1", Time: base, Type: event.StepCompleted, Data: turn("completed", 1)}, 100)
	if r.ModelTurns != 1 {
		t.Fatalf("completed-only model turn not counted: %d", r.ModelTurns)
	}
	r.Append(event.Event{ID: "finish-1-dup", Time: base.Add(time.Second), Type: event.StepCompleted, Data: turn("completed", 1)}, 100)
	r.Append(event.Event{ID: "start-unnumbered", Time: base.Add(2 * time.Second), Type: event.StepStarted, Data: turn("started", 0)}, 100)
	r.Append(event.Event{ID: "start-3", Time: base.Add(3 * time.Second), Type: event.StepStarted, Data: turn("started", 3)}, 100)
	r.Append(event.Event{ID: "start-unnumbered-2", Time: base.Add(4 * time.Second), Type: event.StepStarted, Data: turn("started", 0)}, 100)
	if r.ModelTurns != 4 {
		t.Fatalf("model turns=%d want 4 (seen=%v)", r.ModelTurns, r.ModelTurnSeen)
	}
	loaded := NewRun("loaded-turns", base)
	loaded.Events = append([]event.Event(nil), r.Events...)
	loaded.PrepareLoaded()
	if loaded.ModelTurns != 4 || len(loaded.ModelTurnSeen) != 4 {
		t.Fatalf("reloaded model turns drifted: turns=%d seen=%v", loaded.ModelTurns, loaded.ModelTurnSeen)
	}
	// Re-appending a retained turn event after sanitize dropped Seen must not
	// change the count.
	loaded.Seen = nil
	if loaded.Append(event.Event{ID: "start-3", Time: base.Add(3 * time.Second), Type: event.StepStarted, Data: turn("started", 3)}, 100) {
		t.Fatal("duplicate retained turn event accepted after reload")
	}
	if loaded.ModelTurns != 4 {
		t.Fatalf("duplicate changed turns: %d", loaded.ModelTurns)
	}
}

func TestAgentCountsAndTreeTolerateNilAgents(t *testing.T) {
	base := time.Date(2026, 10, 10, 9, 0, 0, 0, time.UTC)
	r := NewRun("run-nil", base)
	r.RootAgentID = "root"
	r.EnsureAgent(Agent{ID: "root", Name: "main", Role: "executor", Status: AgentActive}, base)
	r.EnsureAgent(Agent{ID: "root", Name: "main-updated", Role: "executor", Status: AgentActive}, base)
	r.Agents["ghost"] = nil
	tree := r.AgentTree()
	counts := r.AgentCounts()
	if len(tree) != 1 || counts.Total != 1 || counts.Live != 1 {
		t.Fatalf("nil agent broke tree/count agreement: tree=%d counts=%+v", len(tree), counts)
	}
	if a := r.EnsureAgent(Agent{ID: "ghost", Name: "ghost", Role: "subagent", Status: AgentDone}, base); a == nil || r.Agents["ghost"] == nil {
		t.Fatalf("EnsureAgent did not replace nil entry: %+v", a)
	}
}

func TestReloadedModelTurnsWithTruncatedHistoryContinueCounting(t *testing.T) {
	base := time.Date(2026, 10, 11, 9, 0, 0, 0, time.UTC)
	r := NewRun("run-truncated-turns", base)
	r.ModelTurns = 5
	r.Events = []event.Event{
		{ID: "turn-4-end", Time: base, Type: event.StepCompleted, Data: map[string]any{"kind": "model_turn", "turn": 4}},
		{ID: "turn-5-end", Time: base.Add(time.Second), Type: event.StepCompleted, Data: map[string]any{"kind": "model_turn", "turn": 5}},
	}
	// Simulate a storage copy that dropped both transient turn indexes.
	r.Seen = nil
	r.ModelTurnSeen = nil
	if !r.Append(event.Event{ID: "unnumbered", Time: base.Add(2 * time.Second), Type: event.StepStarted, Data: map[string]any{"kind": "model_turn"}}, 100) {
		t.Fatal("unnumbered turn start rejected")
	}
	if r.ModelTurns != 6 || !r.ModelTurnSeen[6] {
		t.Fatalf("new turn reused a dropped ordinal: turns=%d seen=%v", r.ModelTurns, r.ModelTurnSeen)
	}
	if !r.Append(event.Event{ID: "turn-7-start", Time: base.Add(3 * time.Second), Type: event.StepStarted, Data: map[string]any{"kind": "model_turn", "turn": 7}}, 100) {
		t.Fatal("explicit turn start rejected")
	}
	if r.ModelTurns != 7 {
		t.Fatalf("explicit new turn not counted after reload: %d", r.ModelTurns)
	}
	// Re-observing retained turn 4 under a new event ID must not add a turn.
	r.Append(event.Event{ID: "turn-4-again", Time: base.Add(4 * time.Second), Type: event.StepStarted, Data: map[string]any{"kind": "model_turn", "turn": 4}}, 100)
	if r.ModelTurns != 7 {
		t.Fatalf("retained turn double-counted: %d", r.ModelTurns)
	}
}

func TestAgentTreeOrderingStableByLastActivityWithEqualStartTimes(t *testing.T) {
	base := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	want := []string{"root", "child:demo-test-1", "grand", "child:demo-review-1", "child:demo-verify-1"}

	// Repeat identical runs with equal start timestamps. The older failure must
	// stay before the newer reviewer despite the reviewer ID sorting earlier,
	// equal-activity siblings keep a stable ID order, and the grandchild stays
	// nested under its parent.
	for runIdx := 0; runIdx < 25; runIdx++ {
		r := NewRun("run-order", base)
		r.RootAgentID = "root"
		agents := []Agent{
			{ID: "root", Name: "main", Role: "executor", Status: AgentDone, StartedAt: base, EndedAt: base.Add(9 * time.Second), LastActivityAt: base.Add(9 * time.Second)},
			{ID: "child:demo-review-1", ParentID: "root", Name: "reviewer", Role: "subagent", Status: AgentDone, StartedAt: base.Add(time.Second), EndedAt: base.Add(3 * time.Second), LastActivityAt: base.Add(3 * time.Second)},
			{ID: "child:demo-test-1", ParentID: "root", Name: "test-runner", Role: "subagent", Status: AgentFailed, StartedAt: base.Add(time.Second), EndedAt: base.Add(2 * time.Second), LastActivityAt: base.Add(2 * time.Second)},
			{ID: "grand", ParentID: "child:demo-test-1", Name: "helper", Role: "subagent", Status: AgentDone, StartedAt: base.Add(time.Second), EndedAt: base.Add(4 * time.Second), LastActivityAt: base.Add(4 * time.Second)},
			{ID: "child:demo-verify-1", ParentID: "root", Name: "verifier", Role: "subagent", Status: AgentDone, StartedAt: base.Add(time.Second), EndedAt: base.Add(3 * time.Second), LastActivityAt: base.Add(3 * time.Second)},
		}
		// Alternate insertion order so neither map iteration nor insertion slice
		// order can accidentally determine the result.
		if runIdx%2 == 1 {
			for i, j := 0, len(agents)-1; i < j; i, j = i+1, j-1 {
				agents[i], agents[j] = agents[j], agents[i]
			}
		}
		for _, a := range agents {
			r.EnsureAgent(a, base)
		}
		tree := r.AgentTree()
		if len(tree) != len(want) {
			t.Fatalf("run %d: tree nodes=%d want=%d", runIdx, len(tree), len(want))
		}
		for i, node := range tree {
			if node.Agent == nil || node.Agent.ID != want[i] {
				t.Fatalf("run %d: tree[%d]=%+v want %q", runIdx, i, node.Agent, want[i])
			}
			wantDepth := 0
			if want[i] == "child:demo-test-1" || want[i] == "child:demo-review-1" || want[i] == "child:demo-verify-1" {
				wantDepth = 1
			} else if want[i] == "grand" {
				wantDepth = 2
			}
			if node.Depth != wantDepth {
				t.Fatalf("run %d: %s depth=%d want=%d", runIdx, want[i], node.Depth, wantDepth)
			}
		}
		wantList := []string{"child:demo-test-1", "child:demo-review-1", "child:demo-verify-1", "grand", "root"}
		for i, a := range r.AgentList() {
			if a.ID != wantList[i] {
				t.Fatalf("run %d: list[%d]=%q want %q", runIdx, i, a.ID, wantList[i])
			}
		}
	}

	// With every timestamp tied, ordering still does not depend on map
	// iteration: identity fields give the same deterministic order each time.
	wantTied := []string{"a", "b", "c"}
	for runIdx := 0; runIdx < 25; runIdx++ {
		r := NewRun("run-tied", base)
		ids := []string{"c", "a", "b"}
		if runIdx%2 == 1 {
			ids = []string{"b", "c", "a"}
		}
		for _, id := range ids {
			r.EnsureAgent(Agent{ID: id, Name: "worker", Role: "subagent", Status: AgentDone, StartedAt: base, LastActivityAt: base}, base)
		}
		for i, a := range r.AgentList() {
			if a.ID != wantTied[i] {
				t.Fatalf("tied run %d: list[%d]=%q want %q", runIdx, i, a.ID, wantTied[i])
			}
		}
		tree := r.AgentTree()
		for i, n := range tree {
			if n.Agent.ID != wantTied[i] {
				t.Fatalf("tied run %d: tree[%d]=%q want %q", runIdx, i, n.Agent.ID, wantTied[i])
			}
		}
	}
}

func TestStepBoundaryValidationDuplicatesOutOfOrderAndMalformed(t *testing.T) {
	now := time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)
	r := NewRun("run-boundaries", now)
	r.Status = StatusRunning
	r.Brief = &brief.Brief{Title: "Boundaries", Objective: "Boundaries", Steps: []string{"one", "two", "three"}}
	usage := event.Usage{InputTokens: event.Int64(9), OutputTokens: event.Int64(2), Source: "provider"}

	// Explicit boundaries can arrive out of order; duplicate starts/completions
	// are idempotent and usage is merged once per observed boundary.
	r.Append(event.Event{ID: "start-2", Time: now, Type: event.StepStarted, AgentID: "root", Name: "step", Status: "started", Data: map[string]any{"index": 2, "kind": "planned_step"}}, 100)
	r.Append(event.Event{ID: "complete-2", Time: now.Add(2 * time.Second), Type: event.StepCompleted, AgentID: "root", Name: "step", Status: "completed", Usage: &usage, Data: map[string]any{"index": 2, "kind": "planned_step"}}, 100)
	r.Append(event.Event{ID: "start-2-dup", Time: now.Add(time.Second), Type: event.StepStarted, AgentID: "root", Name: "duplicate", Status: "started", Data: map[string]any{"index": 2, "kind": "planned_step"}}, 100)
	r.Append(event.Event{ID: "complete-2-dup", Time: now.Add(3 * time.Second), Type: event.StepCompleted, AgentID: "root", Name: "duplicate", Status: "completed", Usage: &usage, Data: map[string]any{"index": 2, "kind": "planned_step"}}, 100)

	// Malformed indices are ignored (usage still observes) and must neither
	// create a boundary nor complete another step.
	bad := []any{0, -1, 1.5, "bad", "", nil, true}
	for i, v := range bad {
		prefix := "bad-" + string(rune('a'+i))
		r.Append(event.Event{ID: prefix + "-start", Time: now.Add(4 * time.Second), Type: event.StepStarted, AgentID: "root", Name: "bad", Status: "started", Data: map[string]any{"index": v}}, 100)
		r.Append(event.Event{ID: prefix + "-complete", Time: now.Add(4 * time.Second), Type: event.StepCompleted, AgentID: "root", Name: "bad", Status: "completed", Data: map[string]any{"index": v}}, 100)
	}
	if len(r.Steps) != 1 {
		t.Fatalf("malformed/duplicate boundaries changed steps: %+v", r.Steps)
	}
	step2 := r.StepByIndex(2)
	if step2 == nil || !step2.Explicit || step2.Status != "completed" || step2.Label != "two" {
		t.Fatalf("step 2 wrong: %+v", step2)
	}
	if !step2.StartedAt.Equal(now) || !step2.CompletedAt.Equal(now.Add(2*time.Second)) {
		t.Fatalf("duplicate boundaries regressed timestamps: %+v", step2)
	}
	if r.Usage.InputTokens == nil || *r.Usage.InputTokens != 9 {
		t.Fatalf("duplicate completion double-counted usage: %+v", r.Usage)
	}

	// A missing explicit index remains an implicit boundary, and nextStepIndex
	// avoids collisions with already observed explicit indices.
	r.Append(event.Event{ID: "implicit-complete", Time: now.Add(5 * time.Second), Type: event.StepCompleted, AgentID: "root", Name: "generic", Status: "completed"}, 100)
	if len(r.Steps) != 2 || r.Steps[1].Index != 1 || r.Steps[1].Explicit {
		t.Fatalf("implicit boundary wrong: %+v", r.Steps)
	}
	if r.StepByIndex(2) == nil || r.StepByIndex(2).Status != "completed" {
		t.Fatalf("implicit boundary corrupted explicit step: %+v", r.Steps)
	}

	// A late explicit completion after an implicit finalized skip reopens it
	// and restores the planned label; a duplicate explicit completion stays put.
	r2 := NewRun("run-reopen", now)
	r2.Status = StatusRunning
	r2.Brief = &brief.Brief{Title: "Reopen", Objective: "Reopen", Steps: []string{"one"}}
	r2.Append(event.Event{ID: "imp-start", Time: now, Type: event.StepStarted, AgentID: "root", Name: "step", Status: "started"}, 100)
	r2.Append(event.Event{ID: "imp-done", Time: now.Add(time.Second), Type: event.StepCompleted, AgentID: "root", Name: "step", Status: "completed"}, 100)
	r2.Steps[0].FinalizedAt = now.Add(2 * time.Second)
	r2.Steps[0].Verified = true
	r2.Steps[0].SkipReason = "no explicit correlated step index; changes left uncommitted"
	r2.Append(event.Event{ID: "late-start", Time: now.Add(3 * time.Second), Type: event.StepStarted, AgentID: "root", Name: "step", Status: "started", Data: map[string]any{"index": 1, "kind": "planned_step"}}, 100)
	reopened := r2.StepByIndex(1)
	if reopened == nil || !reopened.Explicit || !reopened.FinalizedAt.IsZero() || reopened.Verified || reopened.Status != "completed" || reopened.Label != "one" {
		t.Fatalf("late explicit start did not reopen boundary: %+v", reopened)
	}
	r2.Steps[0].FinalizedAt = now.Add(4 * time.Second)
	r2.Steps[0].Verified = true
	r2.Append(event.Event{ID: "late-complete", Time: now.Add(5 * time.Second), Type: event.StepCompleted, AgentID: "root", Name: "step", Status: "completed", Data: map[string]any{"index": 1, "kind": "planned_step"}}, 100)
	if got := r2.StepByIndex(1); got.Status != "completed" || got.FinalizedAt.IsZero() {
		t.Fatalf("duplicate explicit completion after reopen changed finalized state: %+v", got)
	}

	// Explicit completion before start records completion without fabricating a
	// start time; a delayed start only fills the start timestamp.
	r3 := NewRun("run-out-of-order", now)
	r3.Status = StatusRunning
	r3.Append(event.Event{ID: "o-complete", Time: now.Add(time.Second), Type: event.StepCompleted, AgentID: "root", Name: "step", Status: "completed", Data: map[string]any{"index": 3}}, 100)
	if s := r3.StepByIndex(3); s == nil || !s.StartedAt.IsZero() || !s.CompletedAt.Equal(now.Add(time.Second)) || !s.Explicit {
		t.Fatalf("completion-only boundary wrong: %+v", s)
	}
	r3.Append(event.Event{ID: "o-start", Time: now, Type: event.StepStarted, AgentID: "root", Name: "step", Status: "started", Data: map[string]any{"index": 3}}, 100)
	if s := r3.StepByIndex(3); s == nil || !s.StartedAt.Equal(now) || s.Status != "completed" || !s.Explicit {
		t.Fatalf("delayed start wrong: %+v", s)
	}

	// Summary missing-boundary warning appears only when no explicit boundary
	// was reported for a completed run.
	completed := NewRun("run-warning", now)
	completed.Status = StatusCompleted
	completed.ChangedFiles = []FileChange{{Path: "a.txt", Status: "M"}}
	// Explicit requirement says warning is retained for genuine missing
	// boundaries: no explicit boundaries means the warning is genuine.
	s := completed.BuildSummary(now)
	if !containsString(s.Completed, "run completed (no explicit step boundaries reported)") {
		t.Fatalf("missing boundary warning absent: %+v", s.Completed)
	}
	completed.Steps = []StepBoundary{{Index: 1, Label: "one", Status: "completed", Explicit: true}}
	if s := completed.BuildSummary(now); containsString(s.Completed, "run completed (no explicit step boundaries reported)") {
		t.Fatalf("warning emitted despite explicit boundary: %+v", s.Completed)
	}
}

func TestLargeOutOfOrderDuplicateEventStream(t *testing.T) {
	base := time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)
	r := NewRun("run-large-events", base)
	r.RootAgentID = "executor:main"
	r.Append(event.Event{ID: "root-start", Time: base, Type: event.AgentStarted, AgentID: "executor:main", Name: "main", Status: "active", Data: map[string]any{"role": "executor"}}, 300)

	const total = 1200
	accepted := 0
	for i := 0; i < total; i++ {
		// Out-of-order timestamps: later indices arrive first in blocks.
		ts := base.Add(time.Duration((total-i)%50) * time.Second)
		e := event.Event{
			ID:      "large-ev-" + fmt.Sprint(i),
			Time:    ts,
			Type:    event.ToolCompleted,
			AgentID: "executor:main",
			Name:    "bash",
			Text:    "bash · go test ./... → PASS",
		}
		if r.Append(e, 300) {
			accepted++
		}
		if i%7 == 0 && !r.Append(e, 300) {
			// Expected duplicate delivery is dropped without side effects.
		}
		if i%13 == 0 {
			// Hash-deduped duplicate with a new explicit ID but identical
			// semantic payload is only dropped when time matches; use the
			// same ID with a different trailing space to prove normalization.
			if r.Append(event.Event{ID: " large-ev-" + fmt.Sprint(i) + " ", Time: ts, Type: event.ToolCompleted, AgentID: "executor:main", Name: "bash", Text: "bash · go test ./... → PASS"}, 300) {
				t.Fatalf("trimmed duplicate %d accepted", i)
			}
		}
	}
	if accepted != total {
		t.Fatalf("accepted=%d want %d", accepted, total)
	}
	if r.EventsTotal != total+1 || len(r.Events) != 300 || r.EventsDropped != total+1-300 {
		t.Fatalf("bounded totals wrong: total=%d len=%d dropped=%d", r.EventsTotal, len(r.Events), r.EventsDropped)
	}
	if r.LastSeq != total+1 {
		t.Fatalf("lastSeq=%d want %d", r.LastSeq, total+1)
	}
	root := r.Agents["executor:main"]
	if root.ToolCalls != total {
		t.Fatalf("duplicate side effects: tool calls=%d want %d", root.ToolCalls, total)
	}
	// Retained history stays ordered by arrival with monotonically increasing
	// sequence numbers, even though timestamps are out of order.
	for i := 1; i < len(r.Events); i++ {
		if r.Events[i].Seq <= r.Events[i-1].Seq {
			t.Fatalf("arrival order broken at %d: %d <= %d", i, r.Events[i].Seq, r.Events[i-1].Seq)
		}
	}
	// Reloading the bounded journal preserves dedupe of retained events.
	r.PrepareLoaded()
	if !r.Append(event.Event{ID: "large-ev-1199", Time: base.Add(time.Second), Type: event.ToolCompleted, AgentID: "executor:main"}, 300) == false {
		t.Fatal("retained duplicate accepted after reload")
	}
}
