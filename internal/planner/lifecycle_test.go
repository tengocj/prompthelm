package planner

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/event"
)

func lifecycleStageEvents(events []event.Event) []event.Event {
	var out []event.Event
	for _, ev := range events {
		if ev.Data == nil {
			continue
		}
		if _, ok := ev.Data["stage"].(string); ok {
			out = append(out, ev)
		}
	}
	return out
}

func lifecycleStages(events []event.Event) []string {
	var out []string
	for _, ev := range lifecycleStageEvents(events) {
		out = append(out, ev.Data["stage"].(string))
	}
	return out
}

func assertLifecycleMetadata(t *testing.T, events []event.Event, agentID string) []event.Event {
	t.Helper()
	staged := lifecycleStageEvents(events)
	for _, ev := range staged {
		stage, _ := ev.Data["stage"].(string)
		state, _ := ev.Data["state"].(string)
		if stage == "" || state == "" {
			t.Errorf("lifecycle event missing stage/state: %+v", ev)
		}
		if ev.Source != "planner" {
			t.Errorf("lifecycle source = %q, want planner: %+v", ev.Source, ev)
		}
		if ev.AgentID != agentID {
			t.Errorf("lifecycle agent = %q, want %q: %+v", ev.AgentID, agentID, ev)
		}
		if ev.Text == "" {
			t.Errorf("lifecycle event missing human text: %+v", ev)
		}
		if _, ok := ev.Data["elapsed_ms"]; !ok {
			t.Errorf("lifecycle event missing elapsed_ms: %+v", ev)
		}
		if ev.Data["role"] != "planner" {
			t.Errorf("lifecycle role = %v, want planner: %+v", ev.Data["role"], ev)
		}
		if strings.ContainsRune(ev.Text, 0x1b) {
			t.Errorf("lifecycle text contains raw escape sequence: %q", ev.Text)
		}
	}
	return staged
}

func assertStages(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("stages = %v\nwant      %v", got, want)
	}
}

func TestCodexLifecycleStages(t *testing.T) {
	bin, _, _ := setupFakeCodex(t)
	c := &Codex{Path: bin}
	t.Setenv("CODEX_SCENARIO", "questions")
	var collector eventCollector
	req := sampleRequest(makeIsolatedDir(t), collector.add)
	req.Task = "Add a parser API_TOKEN=supersecret123"
	req.Transcript = []Turn{{Role: "user", Text: req.Task}}

	resp, err := c.Plan(context.Background(), req)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if resp.Reply.Kind != "questions" {
		t.Fatalf("reply = %+v", resp.Reply)
	}

	events := collector.snapshot()
	staged := assertLifecycleMetadata(t, events, codexAgentID)
	assertStages(t, lifecycleStages(events), []string{
		StageContextReady,
		StageLaunching,
		StageCLIStarted,
		StageWaitingFirstResponse,
		StageSessionStarted,
		StageTurnStarted,
		StageToolStarted,
		StageToolCompleted,
		StageValidatingReply,
		StageReady,
	})
	for _, ev := range staged {
		switch ev.Data["stage"] {
		case StageContextReady:
			if ev.Data["context_files"] != 2 {
				t.Errorf("context_files = %v, want 2", ev.Data["context_files"])
			}
		case StageCLIStarted:
			if pid, ok := ev.Data["pid"].(int); !ok || pid <= 0 {
				t.Errorf("cli_started pid = %v", ev.Data["pid"])
			}
		case StageSessionStarted:
			if ev.Type != event.SessionStarted {
				t.Errorf("session_started type = %q", ev.Type)
			}
			if ev.Data["session_id"] != "thr_fake_1" {
				t.Errorf("session_id = %v", ev.Data["session_id"])
			}
		case StageToolStarted:
			if ev.Type != event.ToolStarted || ev.Name != "command_execution" {
				t.Errorf("tool event = %+v", ev)
			}
		case StageToolCompleted:
			if ev.Type != event.ToolCompleted || ev.Name != "command_execution" || ev.Data["state"] != "completed" {
				t.Errorf("tool event = %+v", ev)
			}
		case StageReady:
			if ev.Data["reply_kind"] != "questions" {
				t.Errorf("ready reply_kind = %v", ev.Data["reply_kind"])
			}
		}
	}
	for _, ev := range events {
		for _, leaked := range []string{"supersecret123", "# PromptHelm planning request"} {
			if strings.Contains(ev.Text, leaked) {
				t.Errorf("event text leaks %q: %+v", leaked, ev)
			}
		}
	}
}

func TestClaudeLifecycleStages(t *testing.T) {
	bin, _, _ := setupFakeClaude(t)
	c := &Claude{Path: bin}
	t.Setenv("CLAUDE_SCENARIO", "brief")
	var collector eventCollector
	req := sampleRequest(makeIsolatedDir(t), collector.add)
	req.Task = "Add a parser API_TOKEN=supersecret123"
	req.Transcript = []Turn{{Role: "user", Text: req.Task}}

	resp, err := c.Plan(context.Background(), req)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if resp.Reply.Kind != "brief" {
		t.Fatalf("reply = %+v", resp.Reply)
	}

	events := collector.snapshot()
	staged := assertLifecycleMetadata(t, events, claudeAgentID)
	assertStages(t, lifecycleStages(events), []string{
		StageContextReady,
		StageLaunching,
		StageCLIStarted,
		StageWaitingFirstResponse,
		StageSessionStarted,
		StageTurnStarted,
		StageToolStarted,
		StageToolCompleted,
		StageToolStarted,
		StageToolFailed,
		StageValidatingReply,
		StageReady,
	})
	var sawRead, sawGrepFailed bool
	for _, ev := range staged {
		switch ev.Data["stage"] {
		case StageSessionStarted:
			if ev.Type != event.SessionStarted || ev.Data["session_id"] != "sess_fake_2" {
				t.Errorf("session_started = %+v", ev)
			}
		case StageToolCompleted:
			if ev.Name == "Read" {
				sawRead = true
			}
		case StageToolFailed:
			if ev.Name == "Grep" {
				sawGrepFailed = true
			}
		case StageReady:
			if ev.Data["reply_kind"] != "brief" {
				t.Errorf("ready reply_kind = %v", ev.Data["reply_kind"])
			}
		}
	}
	if !sawRead || !sawGrepFailed {
		t.Fatalf("missing tool lifecycle events: read=%v grepFailed=%v (%+v)", sawRead, sawGrepFailed, staged)
	}
	for _, ev := range events {
		for _, leaked := range []string{"supersecret123", "# PromptHelm planning request"} {
			if strings.Contains(ev.Text, leaked) {
				t.Errorf("event text leaks %q: %+v", leaked, ev)
			}
		}
	}
}

func TestClaudeJSONFallbackLifecycleHonesty(t *testing.T) {
	bin, _, _ := setupFakeClaude(t)
	c := &Claude{Path: bin}
	t.Setenv("CLAUDE_HELP_FIXTURE", testdataPath(t, "claude_help_no_verbose.txt"))
	t.Setenv("CLAUDE_SCENARIO", "brief")
	var collector eventCollector
	req := sampleRequest(makeIsolatedDir(t), collector.add)

	if _, err := c.Plan(context.Background(), req); err != nil {
		t.Fatalf("Plan: %v", err)
	}
	events := collector.snapshot()
	assertLifecycleMetadata(t, events, claudeAgentID)
	stages := lifecycleStages(events)
	assertStages(t, stages, []string{
		StageContextReady,
		StageLaunching,
		StageCLIStarted,
		StageWaitingFirstResponse,
		StageSessionStarted,
		StageValidatingReply,
		StageReady,
	})
	for _, stage := range stages {
		if stage == StageTurnStarted || stage == StageToolStarted || stage == StageToolCompleted || stage == StageToolFailed {
			t.Errorf("JSON fallback claimed unexposed stage %q: %v", stage, stages)
		}
	}
}

func TestCodexLifecycleErrorAndStderr(t *testing.T) {
	bin, _, _ := setupFakeCodex(t)
	c := &Codex{Path: bin}
	t.Setenv("CODEX_SCENARIO", "error")
	var collector eventCollector
	req := sampleRequest(makeIsolatedDir(t), collector.add)

	if _, err := c.Plan(context.Background(), req); err == nil {
		t.Fatal("expected error")
	}
	events := collector.snapshot()
	staged := assertLifecycleMetadata(t, events, codexAgentID)
	stages := lifecycleStages(events)
	if len(stages) < 2 || stages[len(stages)-1] != StageError {
		t.Fatalf("stages = %v, want terminal error", stages)
	}
	var sawStderr, sawError bool
	var errorCount int
	for _, ev := range staged {
		switch ev.Data["stage"] {
		case StageStderr:
			sawStderr = true
			if !strings.Contains(ev.Text, "boom") {
				t.Errorf("stderr text = %q", ev.Text)
			}
		case StageError:
			sawError = true
			errorCount++
			if ev.Type != event.Error || ev.Data["state"] != "failed" {
				t.Errorf("error event = %+v", ev)
			}
			detail, _ := ev.Data["detail"].(string)
			if !strings.Contains(detail, "boom") || strings.ContainsRune(detail, 0x1b) {
				t.Errorf("error detail = %q", detail)
			}
		case StageReady:
			t.Errorf("ready emitted on error path")
		}
	}
	if !sawStderr || !sawError || errorCount != 1 {
		t.Fatalf("stderr=%v error=%v errorCount=%d (%+v)", sawStderr, sawError, errorCount, staged)
	}
}

func TestCodexLifecycleValidationFailure(t *testing.T) {
	bin, _, _ := setupFakeCodex(t)
	c := &Codex{Path: bin}
	t.Setenv("CODEX_SCENARIO", "malformed")
	var collector eventCollector
	req := sampleRequest(makeIsolatedDir(t), collector.add)

	if _, err := c.Plan(context.Background(), req); err == nil {
		t.Fatal("expected parse error")
	}
	events := collector.snapshot()
	assertLifecycleMetadata(t, events, codexAgentID)
	stages := lifecycleStages(events)
	assertStages(t, stages, []string{
		StageContextReady,
		StageLaunching,
		StageCLIStarted,
		StageWaitingFirstResponse,
		StageSessionStarted,
		StageValidatingReply,
		StageError,
	})
}

func TestPlannerLifecycleCancellation(t *testing.T) {
	t.Run("codex", func(t *testing.T) {
		bin, _, _ := setupFakeCodex(t)
		c := &Codex{Path: bin}
		t.Setenv("CODEX_SCENARIO", "cancel")
		var collector eventCollector
		req := sampleRequest(makeIsolatedDir(t), nil)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req.OnEvent = func(ev event.Event) {
			collector.add(ev)
			if ev.Data != nil && ev.Data["stage"] == StageSessionStarted {
				cancel()
			}
		}
		if _, err := c.Plan(ctx, req); err == nil {
			t.Fatal("expected cancellation error")
		}
		events := collector.snapshot()
		assertLifecycleMetadata(t, events, codexAgentID)
		stages := lifecycleStages(events)
		assertStages(t, stages, []string{
			StageContextReady,
			StageLaunching,
			StageCLIStarted,
			StageWaitingFirstResponse,
			StageSessionStarted,
			StageCancelled,
		})
	})
	t.Run("claude", func(t *testing.T) {
		bin, _, _ := setupFakeClaude(t)
		c := &Claude{Path: bin}
		t.Setenv("CLAUDE_SCENARIO", "cancel")
		var collector eventCollector
		req := sampleRequest(makeIsolatedDir(t), nil)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req.OnEvent = func(ev event.Event) {
			collector.add(ev)
			if ev.Data != nil && ev.Data["stage"] == StageSessionStarted {
				cancel()
			}
		}
		if _, err := c.Plan(ctx, req); err == nil {
			t.Fatal("expected cancellation error")
		}
		events := collector.snapshot()
		assertLifecycleMetadata(t, events, claudeAgentID)
		stages := lifecycleStages(events)
		assertStages(t, stages, []string{
			StageContextReady,
			StageLaunching,
			StageCLIStarted,
			StageWaitingFirstResponse,
			StageSessionStarted,
			StageCancelled,
		})
	})
}

func TestDemoLifecyclePacedStages(t *testing.T) {
	t.Setenv("PROMPTHELM_DEMO_PACE", "20ms")
	d := NewDemo()
	var collector eventCollector
	req := Request{
		Task:        "Add safe divide API_TOKEN=supersecret123",
		IsolatedDir: makeIsolatedDir(t),
		Context:     []ContextFile{{Path: "calc/divide.go", Size: 120}},
		Transcript: []Turn{
			{Role: "user", Text: "Add safe divide API_TOKEN=supersecret123"},
			{Role: "planner", Text: "Which edge case?"},
			{Role: "user", Text: "Return zero for division by zero"},
		},
		OnEvent: collector.add,
	}
	start := time.Now()
	resp, err := d.Plan(context.Background(), req)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if resp.Reply.Kind != "brief" {
		t.Fatalf("reply = %+v", resp.Reply)
	}
	if elapsed < 150*time.Millisecond {
		t.Errorf("paced demo finished too quickly: %v (expected pacing between stages)", elapsed)
	}
	if elapsed > 3*time.Second {
		t.Errorf("paced demo took too long: %v", elapsed)
	}

	events := collector.snapshot()
	staged := assertLifecycleMetadata(t, events, demoAgentID)
	assertStages(t, lifecycleStages(events), []string{
		StageContextReady,
		StageLaunching,
		StageCLIStarted,
		StageWaitingFirstResponse,
		StageSessionStarted,
		StageTurnStarted,
		StageToolStarted,
		StageToolCompleted,
		StageToolStarted,
		StageToolCompleted,
		StageValidatingReply,
		StageReady,
	})
	var lastElapsed int64 = -1
	var toolNames []string
	for _, ev := range staged {
		elapsedMS, ok := ev.Data["elapsed_ms"].(int64)
		if !ok {
			t.Fatalf("elapsed_ms type = %T (%+v)", ev.Data["elapsed_ms"], ev)
		}
		if elapsedMS < lastElapsed {
			t.Errorf("elapsed_ms went backwards: %d < %d", elapsedMS, lastElapsed)
		}
		lastElapsed = elapsedMS
		switch ev.Data["stage"] {
		case StageCLIStarted:
			if ev.Data["builtin"] != true {
				t.Errorf("demo cli_started builtin = %v", ev.Data["builtin"])
			}
			if _, hasPID := ev.Data["pid"]; hasPID {
				t.Errorf("demo invented a pid: %+v", ev)
			}
		case StageToolStarted, StageToolCompleted:
			toolNames = append(toolNames, ev.Name)
			if ev.Data["synthetic"] != true {
				t.Errorf("demo tool event not marked synthetic: %+v", ev)
			}
			if ev.Text != ev.Name+" started" && ev.Text != ev.Name+" completed" {
				t.Errorf("demo tool text = %q", ev.Text)
			}
		case StageReady:
			if ev.Data["reply_kind"] != "brief" {
				t.Errorf("ready reply_kind = %v", ev.Data["reply_kind"])
			}
		}
	}
	if strings.Join(toolNames, ",") != "inspect_context,inspect_context,draft_reply,draft_reply" {
		t.Errorf("demo tool names = %v", toolNames)
	}
	for _, ev := range events {
		for _, leaked := range []string{"supersecret123", "Add safe divide", "# PromptHelm planning request", "Return zero for division by zero"} {
			if strings.Contains(ev.Text, leaked) {
				t.Errorf("demo event leaks %q: %+v", leaked, ev)
			}
		}
	}
}

func TestDemoLifecycleCancelStopsPacingPromptly(t *testing.T) {
	t.Run("mid-stream", func(t *testing.T) {
		t.Setenv("PROMPTHELM_DEMO_PACE", "40ms")
		d := NewDemo()
		var collector eventCollector
		req := Request{Task: "Add safe divide", OnEvent: collector.add}
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(100*time.Millisecond, cancel)
		start := time.Now()
		_, err := d.Plan(ctx, req)
		elapsed := time.Since(start)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		if elapsed > 1*time.Second {
			t.Errorf("cancellation took too long: %v", elapsed)
		}
		events := collector.snapshot()
		assertLifecycleMetadata(t, events, demoAgentID)
		stages := lifecycleStages(events)
		if len(stages) < 2 || stages[0] != StageContextReady || stages[len(stages)-1] != StageCancelled {
			t.Fatalf("stages = %v, want context_ready ... cancelled", stages)
		}
		var cancelled, ready int
		for _, stage := range stages {
			switch stage {
			case StageCancelled:
				cancelled++
			case StageReady:
				ready++
			}
		}
		if cancelled != 1 || ready != 0 {
			t.Fatalf("cancelled=%d ready=%d stages=%v", cancelled, ready, stages)
		}
	})
	t.Run("pre-cancelled", func(t *testing.T) {
		d := NewDemo()
		var collector eventCollector
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := d.Plan(ctx, Request{Task: "Add safe divide", OnEvent: collector.add})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		events := collector.snapshot()
		assertLifecycleMetadata(t, events, demoAgentID)
		assertStages(t, lifecycleStages(events), []string{StageCancelled})
	})
}

func TestPlannerLifecycleDedupeAndSanitization(t *testing.T) {
	var events []event.Event
	lc := newPlannerLifecycle(Request{OnEvent: func(ev event.Event) {
		events = append(events, ev)
	}}, codexAgentID)
	if !lc.EmitOnce(StageSessionStarted, "started", "first", nil) {
		t.Fatal("first session_started was not emitted")
	}
	if lc.EmitOnce(StageSessionStarted, "started", "second", nil) {
		t.Fatal("duplicate session_started emitted")
	}
	if !lc.Dispatch(event.Event{
		Type:   event.ToolStarted,
		Name:   "Read",
		Status: "in_progress",
		Text:   "Read API_TOKEN=supersecret123 \x1b[31mstarted\x1b[0m",
		Data:   map[string]any{"command": "echo API_TOKEN=supersecret123"},
	}) {
		t.Fatal("tool dispatch was not emitted")
	}
	if !lc.ValidatingReply() || lc.ValidatingReply() {
		t.Fatal("validating_reply should emit once")
	}
	if !lc.Ready(map[string]any{"reply_kind": "brief"}) {
		t.Fatal("ready was not emitted")
	}
	if lc.Fail(errors.New("late error")) || lc.Cancel(context.Canceled) ||
		lc.Warning("late warning", nil) || lc.Retry("late retry", nil) ||
		lc.Dispatch(event.Event{Type: event.ToolCompleted, Name: "Read", Status: "completed"}) {
		t.Fatalf("late events emitted after ready: %+v", events)
	}
	if len(events) != 4 {
		t.Fatalf("events = %d, want 4: %+v", len(events), events)
	}
	if events[3].Data["stage"] != StageReady || events[3].Data["state"] != "completed" {
		t.Errorf("terminal event = %+v", events[3])
	}
	tool := events[1]
	if tool.Data["stage"] != StageToolStarted || tool.Data["state"] != "in_progress" {
		t.Errorf("tool stage/state = %+v", tool.Data)
	}
	if strings.Contains(tool.Text, "supersecret123") || strings.ContainsRune(tool.Text, 0x1b) {
		t.Errorf("tool text not sanitized: %q", tool.Text)
	}
	if cmd, _ := tool.Data["command"].(string); strings.Contains(cmd, "supersecret123") {
		t.Errorf("tool data not redacted: %q", cmd)
	}

	// Cancellation is terminal and reliable, and only one terminal event wins.
	var cancelEvents []event.Event
	lc2 := newPlannerLifecycle(Request{OnEvent: func(ev event.Event) {
		cancelEvents = append(cancelEvents, ev)
	}}, claudeAgentID)
	if !lc2.Warning("temporary issue", nil) {
		t.Fatal("warning was not emitted")
	}
	if !lc2.Retry("retrying", nil) {
		t.Fatal("retry was not emitted")
	}
	if len(cancelEvents) != 2 {
		t.Fatalf("warning/retry events = %+v", cancelEvents)
	}
	if !lc2.Cancel(context.DeadlineExceeded) {
		t.Fatal("cancelled was not emitted")
	}
	if lc2.Fail(errors.New("after cancel")) || lc2.Cancel(context.Canceled) {
		t.Fatal("events emitted after cancelled")
	}
	staged := lifecycleStageEvents(cancelEvents)
	if len(staged) != 3 {
		t.Fatalf("staged = %+v", staged)
	}
	last := staged[2]
	if last.Data["stage"] != StageCancelled || last.Data["state"] != "cancelled" {
		t.Errorf("cancel event = %+v", last)
	}
	if detail, _ := last.Data["detail"].(string); !strings.Contains(detail, "deadline exceeded") {
		t.Errorf("cancel detail = %q", detail)
	}

	// Bounded sanitized error detail.
	var failEvents []event.Event
	lc3 := newPlannerLifecycle(Request{OnEvent: func(ev event.Event) {
		failEvents = append(failEvents, ev)
	}}, codexAgentID)
	lc3.Fail(errors.New("boom API_TOKEN=supersecret123 \x1b[31m" + strings.Repeat("x", 2000)))
	if len(failEvents) != 1 {
		t.Fatalf("fail events = %+v", failEvents)
	}
	fail := failEvents[0]
	detail, _ := fail.Data["detail"].(string)
	if strings.Contains(detail, "supersecret123") || strings.ContainsRune(detail, 0x1b) {
		t.Errorf("detail not sanitized: %q", detail)
	}
	if runes := []rune(detail); len(runes) > maxLifecycleDetailRunes {
		t.Errorf("detail length = %d, want <= %d", len(runes), maxLifecycleDetailRunes)
	}
	if runes := []rune(fail.Text); len(runes) > maxLifecycleTextRunes {
		t.Errorf("error text length = %d, want <= %d", len(runes), maxLifecycleTextRunes)
	}
}
