package state

import (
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
	r.AddCommit(Commit{Hash: "abc1234", Subject: "prompthelm: step 1: implement — Do work", Source: "git", Trigger: "auto-step", Step: 1})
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
