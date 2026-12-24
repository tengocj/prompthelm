package state

import (
	"testing"
	"time"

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
	if got := r.FilterEvents("a", "errors"); len(got) != 2 {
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
