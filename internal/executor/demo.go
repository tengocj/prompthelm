package executor

import (
	"context"
	"time"

	"github.com/prompthelm/prompthelm/internal/event"
)

// DemoRun emits a scripted, clearly synthetic event stream for the offline
// guided demo. It never spawns a process, calls a model, or touches Git.
func DemoRun(ctx context.Context, req RunRequest) RunResult {
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID := "demo-session-" + event.Hash(req.Prompt)[:10]
	if req.Resume && req.SessionID != "" {
		sessionID = req.SessionID
	}
	res := RunResult{StartedAt: time.Now().UTC(), ExitCode: 0, Completed: true, SessionID: sessionID}
	rootName := req.Agent
	if rootName == "" {
		rootName = "executor"
	}
	rootID := "executor:" + rootName
	res.SessionID = sessionID
	sleep := func() bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(140 * time.Millisecond):
			return true
		}
	}
	emit := func(e event.Event) {
		if req.OnEvent == nil {
			return
		}
		if e.Source == "" {
			e.Source = "demo"
		}
		if e.RunID == "" {
			e.RunID = req.RunID
		}
		if e.Time.IsZero() {
			e.Time = time.Now().UTC()
		}
		e.Reported = true
		e.Verified = false
		res.EventsEmitted++
		req.OnEvent(e)
	}
	if !sleep() {
		res.Cancelled = true
		res.Completed = false
		res.ExitCode = -1
		res.Error = "cancelled"
		res.EndedAt = time.Now().UTC()
		return res
	}
	emit(event.Event{Type: event.AgentStarted, AgentID: rootID, Name: rootName, Status: "active", Text: "demo: execute the approved brief", Data: map[string]any{"role": "executor"}})
	emit(event.Event{Type: event.StepStarted, AgentID: rootID, Name: "step", Status: "started", Text: "step 1 started (demo)"})
	emit(event.Event{Type: event.Text, AgentID: rootID, Name: "assistant", Status: "stream", Text: "Demo: reading src/calc.go and planning a focused change."})
	if !sleep() {
		res.Cancelled = true
		res.Completed = false
		res.ExitCode = -1
		res.Error = "cancelled"
		res.EndedAt = time.Now().UTC()
		return res
	}
	emit(event.Event{Type: event.ToolCompleted, AgentID: rootID, Name: "read", Status: "completed", Text: "read · src/calc.go → package calc (demo)", Data: map[string]any{"tool": "read", "input": "src/calc.go", "output": "package calc\n\nfunc Add(a, b int) int { return a + b }\n"}})
	// Child agent spawned through a task tool call.
	childID := "child:demo-task-1"
	childStart := time.Now().UTC()
	emit(event.Event{Type: event.AgentStarted, Time: childStart, AgentID: childID, ParentID: rootID, Name: "test-runner", Status: "active", Text: "Run focused tests for calculator edge cases", Data: map[string]any{"role": "subagent"}})
	if !sleep() {
		res.Cancelled = true
		res.Completed = false
		res.ExitCode = -1
		res.Error = "cancelled"
		res.EndedAt = time.Now().UTC()
		return res
	}
	testOut := "=== RUN   TestAdd\n--- PASS: TestAdd (0.00s)\n=== RUN   TestAddZero\n--- PASS: TestAddZero (0.00s)\nPASS\nok  \texample.test/calc\t0.002s\n"
	emit(event.Event{Type: event.ToolCompleted, AgentID: childID, ParentID: rootID, Name: "bash", Status: "completed", Text: "bash · go test ./... → PASS", Data: map[string]any{"tool": "bash", "input": "go test ./...", "output": testOut}})
	emit(event.Event{Type: event.TestResult, AgentID: childID, ParentID: rootID, Name: "go test ./...", Status: "reported pass", Text: "go test ./... — reported pass (synthetic demo)", Data: map[string]any{"detail": "--- PASS: TestAdd\n--- PASS: TestAddZero\nPASS"}})
	emit(event.Event{Type: event.AgentCompleted, AgentID: childID, ParentID: rootID, Name: "test-runner", Status: "done", Text: "Run focused tests for calculator edge cases", Data: map[string]any{"role": "subagent"}})
	// Background job wait.
	bgID := "bg:demo-lint"
	emit(event.Event{Type: event.AgentStarted, AgentID: bgID, ParentID: rootID, Name: "lint: go vet", Status: "waiting", Text: "background job waiting: go vet ./...", Data: map[string]any{"role": "background", "job_id": "demo-lint", "kind": "lint"}})
	emit(event.Event{Type: event.BackgroundWait, AgentID: bgID, ParentID: rootID, Name: "lint: go vet", Status: "waiting", Text: "waiting for lint: go vet"})
	if !sleep() {
		res.Cancelled = true
		res.Completed = false
		res.ExitCode = -1
		res.Error = "cancelled"
		res.EndedAt = time.Now().UTC()
		return res
	}
	emit(event.Event{Type: event.ToolCompleted, AgentID: rootID, Name: "edit", Status: "completed", Text: "edit · src/calc.go → updated Add and added clamp helper (demo)", Data: map[string]any{"tool": "edit", "input": "src/calc.go", "output": "updated 2 hunks"}})
	emit(event.Event{Type: event.FileChange, AgentID: rootID, Name: "src/calc.go", Status: "M", Text: "reported file change: src/calc.go (demo, not Git-verified)"})
	emit(event.Event{Type: event.Text, AgentID: rootID, Name: "assistant", Status: "stream", Text: "Demo: implemented the change, added tests, and verified the package with go test ./..."})
	usage := event.Usage{InputTokens: event.Int64(2400), OutputTokens: event.Int64(700), CacheReadTokens: event.Int64(800), CostUSD: event.Float64(0.0123), Source: "demo (synthetic)"}
	emit(event.Event{Type: event.StepCompleted, AgentID: rootID, Name: "step", Status: "completed", Text: "step 1 finished (demo)", Usage: &usage})
	emit(event.Event{Type: event.StepStarted, AgentID: rootID, Name: "step", Status: "started", Text: "step 2 started (demo summary)"})
	emit(event.Event{Type: event.StepCompleted, AgentID: rootID, Name: "step", Status: "completed", Text: "step 2 finished (demo summary)"})
	emit(event.Event{Type: event.AgentCompleted, AgentID: rootID, Name: rootName, Status: "done", Text: "demo run complete"})
	res.Usage = usage
	res.SessionID = sessionID
	res.EndedAt = time.Now().UTC()
	res.Duration = res.EndedAt.Sub(res.StartedAt)
	return res
}
