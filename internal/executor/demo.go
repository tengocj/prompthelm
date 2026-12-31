package executor

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/redact"
)

// demoPace returns the delay between synthetic demo events. It defaults to the
// historical 110ms so the interactive demo is observable, and can be tuned
// with PROMPTHELM_DEMO_PACE (for deterministic fast tests or a slower demo).
func demoPace() time.Duration {
	const fallback = 110 * time.Millisecond
	raw := strings.TrimSpace(os.Getenv("PROMPTHELM_DEMO_PACE"))
	if raw == "" {
		return fallback
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return fallback
	}
	if d > 2*time.Second {
		d = 2 * time.Second
	}
	return d
}

// DemoRun emits a scripted, clearly synthetic event stream for the offline
// guided demo. It never spawns a process, calls a model, or touches Git.
//
// The script deliberately exercises the full live Agents surface: concurrent
// child agents delegated by the root, a background job, an approval wait that
// later resolves, a failing first test pass, and a successful recovery pass.
// Every label and payload is marked synthetic.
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
	pace := demoPace()
	sleep := func() bool {
		if pace <= 0 {
			select {
			case <-ctx.Done():
				return false
			default:
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(pace):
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
	cancelled := func() RunResult {
		res.Cancelled = true
		res.Completed = false
		res.ExitCode = -1
		res.Error = "cancelled"
		res.EndedAt = time.Now().UTC()
		res.Duration = res.EndedAt.Sub(res.StartedAt)
		return res
	}
	if !sleep() {
		return cancelled()
	}
	if followUp := strings.TrimSpace(redact.SanitizeLine(req.FollowUp)); followUp != "" {
		return demoFollowUpRun(req, followUp, rootID, rootName, res, sleep, emit, cancelled)
	}
	emit(event.Event{Type: event.AgentStarted, AgentID: rootID, Name: rootName, Status: "active", Text: "demo: inspect calc.go and plan safe division", Data: map[string]any{"role": "executor", "synthetic": true}})
	emit(event.Event{Type: event.StepStarted, AgentID: rootID, Name: "step", Status: "started", Text: "step 1 started (demo)"})
	primaryOnly := req.DisableDelegation
	if primaryOnly {
		emit(event.Event{Type: event.Text, AgentID: rootID, Name: "assistant", Status: "stream", Text: "Demo: reading calc.go and implementing tests directly (delegation off)."})
	} else {
		emit(event.Event{Type: event.Text, AgentID: rootID, Name: "assistant", Status: "stream", Text: "Demo: reading calc.go and delegating tests plus review in parallel."})
	}
	if !sleep() {
		return cancelled()
	}
	emit(event.Event{Type: event.ToolCompleted, AgentID: rootID, Name: "read", Status: "completed", Text: "read · calc.go → package calc (demo)", Data: map[string]any{"tool": "read", "input": "calc.go", "output": "package calc\n\nfunc Add(a, b int) int { return a + b }\n"}})
	// HTTP 404 is an observable fetch outcome, not an automatic failure.
	fetch404 := event.Event{Type: event.ToolCompleted, AgentID: rootID, Name: "fetch", Status: "completed", Text: "fetch · https://example.invalid/optional-spec → HTTP 404 (demo, observable)", Data: map[string]any{"tool": "fetch", "input": "https://example.invalid/optional-spec", "output": "HTTP/1.1 404 Not Found\n", "synthetic": true}}
	event.ApplyOutcome(&fetch404, "fetch")
	emit(fetch404)

	// Root delegates two child agents concurrently. The task tool calls are
	// reported; the child agents appear under the root in the observed tree.
	testID := "child:demo-test-1"
	reviewID := "child:demo-review-1"
	if !primaryOnly {
		emit(event.Event{Type: event.ToolCompleted, AgentID: rootID, Name: "task", Status: "completed", Text: "task · delegate to test-runner: write and run calculator edge-case tests (demo)", Data: map[string]any{"tool": "task", "subagent_type": "test-runner", "synthetic": true}})
		emit(event.Event{Type: event.AgentStarted, AgentID: testID, ParentID: rootID, Name: "test-runner", Status: "active", Text: "Write and run edge-case tests for safe division", Data: map[string]any{"role": "subagent", "synthetic": true}})
		emit(event.Event{Type: event.ToolCompleted, AgentID: rootID, Name: "task", Status: "completed", Text: "task · delegate to reviewer: review division-by-zero plan (demo)", Data: map[string]any{"tool": "task", "subagent_type": "reviewer", "synthetic": true}})
		emit(event.Event{Type: event.AgentStarted, AgentID: reviewID, ParentID: rootID, Name: "reviewer", Status: "active", Text: "Review division-by-zero handling and error contract", Data: map[string]any{"role": "subagent", "synthetic": true}})
	}
	// The root's current task evolves as observed work progresses.
	if primaryOnly {
		emit(event.Event{Type: event.AgentStarted, AgentID: rootID, Name: rootName, Status: "active", Text: "demo: prepare divide-by-zero guard and run tests directly", Data: map[string]any{"role": "executor", "synthetic": true}})
	} else {
		emit(event.Event{Type: event.AgentStarted, AgentID: rootID, Name: rootName, Status: "active", Text: "demo: prepare divide-by-zero guard while tests and review run", Data: map[string]any{"role": "executor", "synthetic": true}})
	}

	// Background job waits separately from active agents.
	bgID := "bg:demo-lint"
	emit(event.Event{Type: event.AgentStarted, AgentID: bgID, ParentID: rootID, Name: "lint: go vet", Status: "waiting", Text: "background job waiting: go vet ./...", Data: map[string]any{"role": "background", "job_id": "demo-lint", "kind": "lint", "synthetic": true}})
	emit(event.Event{Type: event.BackgroundWait, AgentID: bgID, ParentID: rootID, Name: "lint: go vet", Status: "waiting", Text: "waiting for lint: go vet (demo)"})
	if !sleep() {
		return cancelled()
	}

	// Reviewer asks for a permission; the simulator approves it so the live
	// view demonstrates an approval wait resolving.
	permID := "demo-perm-1"
	permAgent, permParent := reviewID, rootID
	testAgent, testParent := testID, rootID
	if primaryOnly {
		permAgent, permParent = rootID, ""
		testAgent, testParent = rootID, ""
	}
	emit(event.Event{Type: event.PermissionAsked, ID: permID, AgentID: permAgent, ParentID: permParent, Name: "permission", Status: "waiting", Text: "bash: go test ./... (synthetic approval request)", Data: map[string]any{"tool": "bash", "synthetic": true}})
	emit(event.Event{Type: event.Text, AgentID: testAgent, ParentID: testParent, Name: "assistant", Status: "stream", Text: "Demo: writing TestDivideByZero and running the package tests."})
	emit(event.Event{Type: event.ToolStarted, AgentID: testAgent, ParentID: testParent, Name: "bash", Status: "running", Text: "bash · go test ./... (demo attempt 1)"})
	if !sleep() {
		return cancelled()
	}
	emit(event.Event{Type: event.PermissionReplied, ID: permID + ":reply", AgentID: permAgent, ParentID: permParent, Name: "permission", Status: "replied", Text: "approved by demo simulator", Data: map[string]any{"request_id": permID, "synthetic": true}})

	// First test pass fails. The failed child stays visible in the tree and
	// timeline as a recorded failure.
	testFailOut := "=== RUN   TestDivideByZero\n--- FAIL: TestDivideByZero (0.00s)\n    calc_test.go:18: expected an error for divisor 0\nFAIL\nFAIL\texample.test/calc\t0.002s\n"
	emit(event.Event{Type: event.ToolFailed, AgentID: testAgent, ParentID: testParent, Name: "bash", Status: "failed", Text: "bash · go test ./... → FAIL: TestDivideByZero (demo)", Data: map[string]any{"tool": "bash", "input": "go test ./...", "output": testFailOut, "error": "TestDivideByZero: expected an error for divisor 0", "synthetic": true}})
	emit(event.Event{Type: event.TestResult, AgentID: testAgent, ParentID: testParent, Name: "go test ./...", Status: "reported fail", Text: "go test ./... — reported fail (synthetic demo)", Data: map[string]any{"detail": "--- FAIL: TestDivideByZero\nexpected an error for divisor 0", "synthetic": true}})
	if !primaryOnly {
		emit(event.Event{Type: event.AgentCompleted, AgentID: testID, ParentID: rootID, Name: "test-runner", Status: "failed", Text: "TestDivideByZero failed on first run (demo)", Data: map[string]any{"role": "subagent", "error": "TestDivideByZero failed on first run (demo)", "synthetic": true}})
	}
	if !sleep() {
		return cancelled()
	}

	// Recovery: the root edits the helper, retries, and delegates a fresh
	// verification run. The reviewer completes after its approval wait.
	emit(event.Event{Type: event.AgentStarted, AgentID: rootID, Name: rootName, Status: "active", Text: "demo: add divide-by-zero guard and rerun failed tests (attempt 2)", Data: map[string]any{"role": "executor", "synthetic": true}})
	emit(event.Event{Type: event.Text, AgentID: rootID, Name: "assistant", Status: "stream", Text: "Demo: first test run failed for divisor 0; adding the guard and retrying."})
	emit(event.Event{Type: event.ToolCompleted, AgentID: rootID, Name: "edit", Status: "completed", Text: "edit · calc.go → added divide-by-zero guard (demo)", Data: map[string]any{"tool": "edit", "input": "calc.go", "output": "updated 1 hunk", "synthetic": true}})
	emit(event.Event{Type: event.FileChange, AgentID: rootID, Name: "calc.go", Status: "M", Text: "reported file change: calc.go (demo, not Git-verified)"})
	emit(event.Event{Type: event.Retry, AgentID: rootID, Name: "retry", Status: "attempt 2", Text: "retry after fixing divide-by-zero (demo)", Data: map[string]any{"attempt": 2, "synthetic": true}})
	verifyID := "child:demo-verify-1"
	verifyAgent, verifyParent := verifyID, rootID
	if primaryOnly {
		verifyAgent, verifyParent = rootID, ""
	} else {
		emit(event.Event{Type: event.ToolCompleted, AgentID: rootID, Name: "task", Status: "completed", Text: "task · delegate to verifier: rerun tests after guard (demo)", Data: map[string]any{"tool": "task", "subagent_type": "verifier", "synthetic": true}})
		emit(event.Event{Type: event.AgentStarted, AgentID: verifyID, ParentID: rootID, Name: "verifier", Status: "active", Text: "Re-run calculator tests and lint after the divide-by-zero guard", Data: map[string]any{"role": "subagent", "synthetic": true}})
	}
	if !primaryOnly {
		emit(event.Event{Type: event.ToolCompleted, AgentID: reviewID, ParentID: rootID, Name: "read", Status: "completed", Text: "review · calc.go → division guard matches approved brief (demo)", Data: map[string]any{"tool": "read", "input": "calc.go", "synthetic": true}})
		emit(event.Event{Type: event.AgentCompleted, AgentID: reviewID, ParentID: rootID, Name: "reviewer", Status: "done", Text: "Review approved: error contract is explicit", Data: map[string]any{"role": "subagent", "synthetic": true}})
	}
	if !sleep() {
		return cancelled()
	}
	testOut := "=== RUN   TestAdd\n--- PASS: TestAdd (0.00s)\n=== RUN   TestAddZero\n--- PASS: TestAddZero (0.00s)\n=== RUN   TestDivideByZero\n--- PASS: TestDivideByZero (0.00s)\nPASS\nok  \texample.test/calc\t0.002s\n"
	emit(event.Event{Type: event.ToolCompleted, AgentID: verifyAgent, ParentID: verifyParent, Name: "bash", Status: "completed", Text: "bash · go test ./... → PASS (demo recovery)", Data: map[string]any{"tool": "bash", "input": "go test ./...", "output": testOut, "synthetic": true}})
	emit(event.Event{Type: event.TestResult, AgentID: verifyAgent, ParentID: verifyParent, Name: "go test ./...", Status: "reported pass", Text: "go test ./... — reported pass (synthetic demo, recovery)", Data: map[string]any{"detail": "--- PASS: TestAdd\n--- PASS: TestAddZero\n--- PASS: TestDivideByZero\nPASS", "synthetic": true}})
	if !primaryOnly {
		emit(event.Event{Type: event.AgentCompleted, AgentID: verifyID, ParentID: rootID, Name: "verifier", Status: "done", Text: "Re-ran tests after guard", Data: map[string]any{"role": "subagent", "synthetic": true}})
	}
	emit(event.Event{Type: event.ToolCompleted, AgentID: bgID, ParentID: rootID, Name: "bash", Status: "completed", Text: "bash · go vet ./... → PASS (demo)", Data: map[string]any{"tool": "bash", "input": "go vet ./...", "output": "go vet: clean", "synthetic": true}})
	emit(event.Event{Type: event.AgentCompleted, AgentID: bgID, ParentID: rootID, Name: "lint: go vet", Status: "background", Text: "background job finished (demo)", Data: map[string]any{"role": "background", "synthetic": true}})
	emit(event.Event{Type: event.AgentStarted, AgentID: rootID, Name: rootName, Status: "active", Text: "demo: verify recovery and report results", Data: map[string]any{"role": "executor", "synthetic": true}})
	emit(event.Event{Type: event.Text, AgentID: rootID, Name: "assistant", Status: "stream", Text: "Demo: recovery passed; tests and vet report success (synthetic)."})
	// Nested child usage plus a parent cumulative aggregate that already
	// includes children: the ledger must not double count, and a duplicate
	// snapshot key is ignored.
	childUsage := event.Usage{InputTokens: event.Int64(600), OutputTokens: event.Int64(200), Reporting: "cumulative", Key: "demo-child-usage", Scope: "child:demo-verify-1", Source: "demo (synthetic child)"}
	emit(event.Event{Type: event.TypeUsage, AgentID: verifyAgent, ParentID: verifyParent, Name: "usage", Status: "reported", Text: "child usage reported (demo, synthetic)", Usage: &childUsage, Data: map[string]any{"synthetic": true}})
	usage := event.Usage{InputTokens: event.Int64(2400), OutputTokens: event.Int64(700), CacheReadTokens: event.Int64(800), CostUSD: event.Float64(0.0123), Reporting: "cumulative", IncludesChildren: true, Key: "demo-root-usage", Source: "demo (synthetic)"}
	emit(event.Event{Type: event.StepCompleted, AgentID: rootID, Name: "step", Status: "completed", Text: "step 1 finished (demo)", Usage: &usage})
	dupUsage := usage
	emit(event.Event{Type: event.TypeUsage, AgentID: rootID, Name: "usage", Status: "reported", Text: "duplicate usage snapshot ignored (demo)", Usage: &dupUsage, Data: map[string]any{"synthetic": true}})
	emit(event.Event{Type: event.StepStarted, AgentID: rootID, Name: "step", Status: "started", Text: "step 2 started (demo summary)"})
	emit(event.Event{Type: event.StepCompleted, AgentID: rootID, Name: "step", Status: "completed", Text: "step 2 finished (demo summary)"})
	emit(event.Event{Type: event.AgentCompleted, AgentID: rootID, Name: rootName, Status: "done", Text: "demo run complete"})
	res.Usage = usage
	res.SessionID = sessionID
	res.EndedAt = time.Now().UTC()
	res.Duration = res.EndedAt.Sub(res.StartedAt)
	return res
}

// demoFollowUpRun emits the synthetic follow-up script: it preserves completed
// work, verifies the requested correction through a nested child, shows an
// explicit approval blocker that resolves, and completes as a new demo session.
func demoFollowUpRun(req RunRequest, followUp, rootID, rootName string, res RunResult, sleep func() bool, emit func(event.Event), cancelled func() RunResult) RunResult {
	label := strings.Join(strings.Fields(followUp), " ")
	if len([]rune(label)) > 90 {
		label = string([]rune(label)[:89]) + "…"
	}
	emit(event.Event{Type: event.AgentStarted, AgentID: rootID, Name: rootName, Status: "active", Text: "demo follow-up: " + label, Data: map[string]any{"role": "executor", "synthetic": true, "resume_of": req.ResumeOf}})
	emit(event.Event{Type: event.StepStarted, AgentID: rootID, Name: "step", Status: "started", Text: "step 1 started (demo follow-up)"})
	emit(event.Event{Type: event.Text, AgentID: rootID, Name: "assistant", Status: "stream", Text: "Demo follow-up: reviewing completed work and applying only the requested correction (synthetic)."})
	if !sleep() {
		return cancelled()
	}
	emit(event.Event{Type: event.ToolCompleted, AgentID: rootID, Name: "read", Status: "completed", Text: "read · calc.go → prior guard and tests preserved (demo follow-up)", Data: map[string]any{"tool": "read", "input": "calc.go", "synthetic": true}})
	verifyID := "child:demo-followup-verify-1"
	emit(event.Event{Type: event.ToolCompleted, AgentID: rootID, Name: "task", Status: "completed", Text: "task · delegate to verifier: confirm the follow-up correction without replay (demo)", Data: map[string]any{"tool": "task", "subagent_type": "verifier", "synthetic": true}})
	emit(event.Event{Type: event.AgentStarted, AgentID: verifyID, ParentID: rootID, Name: "verifier", Status: "active", Text: "Verify the follow-up correction and preserve completed work", Data: map[string]any{"role": "subagent", "synthetic": true}})
	emit(event.Event{Type: event.AgentStarted, AgentID: rootID, Name: rootName, Status: "active", Text: "demo follow-up: " + label + " — verify correction", Data: map[string]any{"role": "executor", "synthetic": true, "resume_of": req.ResumeOf}})
	permID := "demo-followup-perm-1"
	emit(event.Event{Type: event.PermissionAsked, ID: permID, AgentID: verifyID, ParentID: rootID, Name: "permission", Status: "waiting", Text: "bash: go test ./... (synthetic follow-up approval request)", Data: map[string]any{"tool": "bash", "synthetic": true}})
	if !sleep() {
		return cancelled()
	}
	emit(event.Event{Type: event.PermissionReplied, ID: permID + ":reply", AgentID: verifyID, ParentID: rootID, Name: "permission", Status: "replied", Text: "approved by demo simulator", Data: map[string]any{"request_id": permID, "synthetic": true}})
	emit(event.Event{Type: event.ToolCompleted, AgentID: rootID, Name: "edit", Status: "completed", Text: "edit · calc.go → applied follow-up correction (demo follow-up)", Data: map[string]any{"tool": "edit", "input": "calc.go", "output": "updated 1 hunk", "synthetic": true}})
	emit(event.Event{Type: event.FileChange, AgentID: rootID, Name: "calc.go", Status: "M", Text: "reported file change: calc.go (demo follow-up, not Git-verified)"})
	testOut := "=== RUN   TestAdd\n--- PASS: TestAdd (0.00s)\n=== RUN   TestDivideByZero\n--- PASS: TestDivideByZero (0.00s)\nPASS\nok  \texample.test/calc\t0.002s\n"
	emit(event.Event{Type: event.ToolCompleted, AgentID: verifyID, ParentID: rootID, Name: "bash", Status: "completed", Text: "bash · go test ./... → PASS (demo follow-up)", Data: map[string]any{"tool": "bash", "input": "go test ./...", "output": testOut, "synthetic": true}})
	emit(event.Event{Type: event.TestResult, AgentID: verifyID, ParentID: rootID, Name: "go test ./...", Status: "reported pass", Text: "go test ./... — reported pass (synthetic follow-up)", Data: map[string]any{"detail": "--- PASS: TestAdd\n--- PASS: TestDivideByZero\nPASS", "synthetic": true}})
	emit(event.Event{Type: event.AgentCompleted, AgentID: verifyID, ParentID: rootID, Name: "verifier", Status: "done", Text: "Follow-up correction and prior tests verified", Data: map[string]any{"role": "subagent", "synthetic": true}})
	emit(event.Event{Type: event.AgentStarted, AgentID: rootID, Name: rootName, Status: "active", Text: "demo follow-up: report outcome and preserved work", Data: map[string]any{"role": "executor", "synthetic": true, "resume_of": req.ResumeOf}})
	emit(event.Event{Type: event.Text, AgentID: rootID, Name: "assistant", Status: "stream", Text: "Demo follow-up: correction applied; completed work preserved and tests report success (synthetic)."})
	usage := event.Usage{InputTokens: event.Int64(1300), OutputTokens: event.Int64(420), CacheReadTokens: event.Int64(600), CostUSD: event.Float64(0.0067), Source: "demo (synthetic)"}
	emit(event.Event{Type: event.StepCompleted, AgentID: rootID, Name: "step", Status: "completed", Text: "step 1 finished (demo follow-up)", Usage: &usage})
	emit(event.Event{Type: event.StepStarted, AgentID: rootID, Name: "step", Status: "started", Text: "step 2 started (demo follow-up summary)"})
	emit(event.Event{Type: event.StepCompleted, AgentID: rootID, Name: "step", Status: "completed", Text: "step 2 finished (demo follow-up summary)"})
	emit(event.Event{Type: event.AgentCompleted, AgentID: rootID, Name: rootName, Status: "done", Text: "demo follow-up run complete"})
	res.Usage = usage
	res.EndedAt = time.Now().UTC()
	res.Duration = res.EndedAt.Sub(res.StartedAt)
	return res
}
