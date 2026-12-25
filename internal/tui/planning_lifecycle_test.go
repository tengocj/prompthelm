package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/planner"
	"github.com/prompthelm/prompthelm/internal/settings"
)

func TestPlanningLifecycleTUIWaitProfilesAndWarnings(t *testing.T) {
	m, _ := newTestModel(t, true)
	now := time.Date(2026, 4, 5, 12, 0, 0, 0, time.UTC)
	m.opt.Now = func() time.Time { return now }
	m.mode = ModeThinking
	m.planner = settings.PlannerCodex
	m.planElapsed = now.Add(-6 * time.Second)
	m.task = "Review the planner lifecycle"
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	view := plainView(m)
	assertFrameBounds(t, m)
	for _, want := range []string{
		"Elapsed 00:00:06 · read-only",
		"Planning lifecycle",
		"✓ Request prepared",
		"○ Launch Codex CLI — pending until observed",
		"codex exec --json · read-only sandbox · isolated directory",
		"Waiting for first observed planner signal · 6s since start",
		"Silent wait 6s — no planner output yet; may be reading context or waiting on auth/input · esc cancels, keeps draft",
		"Waiting for the first observed planner event…",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("silent thinking view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "✓ Launch Codex CLI") {
		t.Fatalf("launch checked before any observed planner event:\n%s", view)
	}

	// Each provider has an explicit, honest execution profile.
	for _, tc := range []struct {
		planner string
		want    []string
	}{
		{settings.PlannerCodex, []string{"Codex CLI", "codex exec --json", "read-only sandbox", "isolated directory"}},
		{settings.PlannerClaude, []string{"Claude Code", "claude -p", "read-only plan mode (Read/Glob/Grep)"}},
		{settings.PlannerDemo, []string{"Demo planner", "offline deterministic script", "no CLI, model call, or network"}},
	} {
		m.planner = tc.planner
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
		v := plainView(m)
		for _, want := range tc.want {
			if !strings.Contains(v, want) {
				t.Fatalf("%s profile missing %q:\n%s", tc.planner, want, v)
			}
		}
	}

	// Observe a representative stream with duplicate, retry, stderr and
	// provider warning events.
	m.resetPlanningLifecycle()
	m.planner = settings.PlannerClaude
	m.planElapsed = now.Add(-3 * time.Second)
	tool := event.Event{ID: "evt-1", Type: event.ToolStarted, Name: "Read", Status: "in_progress", Text: "Read files", Time: now, Data: map[string]any{"stage": planner.StageToolStarted, "state": "in_progress"}}
	m.observePlanningEvent(tool)
	m.observePlanningEvent(tool) // duplicate explicit ID ignored
	m.observePlanningEvent(event.Event{Type: event.ToolCompleted, Name: "Read", Status: "completed", Text: "Read files done", Time: now, Data: map[string]any{"stage": planner.StageToolCompleted, "state": "completed"}})
	// A payload-identical event without an explicit ID is deduplicated too.
	semantic := event.Event{Type: event.ToolStarted, Name: "Grep", Status: "in_progress", Text: "Grep files", Time: now}
	m.observePlanningEvent(semantic)
	m.observePlanningEvent(semantic)
	if len(m.planSignals) != 3 {
		t.Fatalf("duplicate events counted: signals=%d events=%v", len(m.planSignals), m.planEvents)
	}
	if m.planTools != 3 {
		t.Fatalf("tool observations=%d want 3", m.planTools)
	}

	m.observePlanningEvent(event.Event{ID: "stderr-1", Type: event.Info, Name: "stderr", Text: "stderr: retry hint \x1b[31mred\x1b[0m", Time: now, Data: map[string]any{"stage": planner.StageStderr, "state": "observed"}})
	m.observePlanningEvent(event.Event{ID: "retry-1", Type: event.Retry, Text: "retrying provider request", Time: now, Data: map[string]any{"stage": planner.StageRetry, "state": "retrying"}})
	m.observePlanningEvent(event.Event{ID: "warn-1", Type: event.Error, Text: "\x1b[33mprovider warning: deprecated flag\x1b[0m", Time: now, Data: map[string]any{"stage": planner.StageWarning, "state": "failed"}})
	// Duplicate text warning (new ID) must not repeat in the warning list.
	m.observePlanningEvent(event.Event{ID: "warn-2", Type: event.Error, Text: "provider warning: deprecated flag", Time: now, Data: map[string]any{"stage": planner.StageWarning, "state": "failed"}})
	if m.planRetries != 1 {
		t.Fatalf("retry notices=%d want 1", m.planRetries)
	}
	if len(m.planWarnings) != 2 {
		t.Fatalf("deduped warnings=%v", m.planWarnings)
	}
	for _, w := range m.planWarnings {
		if strings.ContainsRune(w, 0x1b) || strings.Contains(w, "[31m") || strings.Contains(w, "[33m") {
			t.Fatalf("warning not sanitized: %q", w)
		}
	}
	if m.planStage[planner.StageStderr] != "observed" || m.planStage[planner.StageWarning] != "failed" || m.planStage[planner.StageRetry] != "retrying" {
		t.Fatalf("stages=%v", m.planStage)
	}

	// Active observation view reports only observed counts, never percentages,
	// and shows the newest warning plus stderr/stage evidence.
	view = plainView(m)
	assertFrameBounds(t, m)
	for _, want := range []string{
		"Observing planner activity",
		"✓ Launch Claude Code",
		"observed event(s)",
		"tool event(s)",
		"retry notice(s)",
		"last signal",
		"Stages:",
		"stderr: observed",
		"retry: retrying",
		"▲ retrying provider request",
		"▲ provider warning: deprecated flag",
		"Parse structured reply — pending until the planner returns",
		"Observed planner activity",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("active lifecycle view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "\x1b[") || strings.Contains(view, "%") {
		t.Fatalf("active view contains raw escapes or invented percentages:\n%s", view)
	}

	// Long silence while observing appends the explicit next-signal wait hint.
	future := now.Add(8 * time.Second)
	m.planElapsed = future.Add(-12 * time.Second)
	m.opt.Now = func() time.Time { return future }
	m.Update(tea.WindowSizeMsg{Width: 250, Height: 32})
	view = plainView(m)
	if !strings.Contains(view, "waiting for next signal") {
		t.Fatalf("silent active wait hint missing:\n%s", view)
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	// Small terminal frames remain bounded while waiting and observing.
	for _, size := range [][2]int{{64, 20}, {80, 24}, {120, 40}, {250, 32}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		assertFrameBounds(t, m)
		v := plainView(m)
		if !strings.Contains(v, "Observing planner activity") && !strings.Contains(v, "Waiting for first observed planner signal") {
			t.Fatalf("%dx%d lifecycle state not visible:\n%s", size[0], size[1], v)
		}
	}
}

func TestPlanningLifecycleUIEventBoundsWarningsAndLateEvents(t *testing.T) {
	m, _ := newTestModel(t, true)
	now := time.Date(2026, 4, 5, 12, 30, 0, 0, time.UTC)
	m.opt.Now = func() time.Time { return now }
	m.mode = ModeThinking
	m.planner = settings.PlannerCodex
	m.planID = 11
	m.planCh = nil
	m.planElapsed = now

	// Stale request IDs do not leak into the active lifecycle.
	m.Update(planEventMsg{reqID: 10, ev: event.Event{ID: "stale", Type: event.Info, Text: "stale event", Time: now}})
	if len(m.planSignals) != 0 || len(m.planEvents) != 0 {
		t.Fatalf("stale request event leaked: signals=%v events=%v", m.planSignals, m.planEvents)
	}
	m.Update(planEventMsg{reqID: 11, ev: event.Event{ID: "live", Type: event.Info, Text: "live event", Time: now}})
	if !m.planSignals["live"] || len(m.planEvents) != 1 {
		t.Fatalf("matching request event dropped: signals=%v events=%v", m.planSignals, m.planEvents)
	}
	// Duplicate delivery of the same event ID keeps a single observation.
	m.Update(planEventMsg{reqID: 11, ev: event.Event{ID: "live", Type: event.Info, Text: "live event", Time: now}})
	if len(m.planEvents) != 1 {
		t.Fatalf("duplicate event appended: %v", m.planEvents)
	}

	// Bounded event and warning lists keep the newest observations.
	for i := 0; i < 12; i++ {
		m.observePlanningEvent(event.Event{
			ID:   "evt-" + string(rune('a'+i)),
			Type: event.Info,
			Text: "observation " + string(rune('a'+i)),
			Time: now.Add(time.Duration(i) * time.Second),
		})
	}
	if len(m.planEvents) != 8 {
		t.Fatalf("planEvents len=%d want 8: %v", len(m.planEvents), m.planEvents)
	}
	for i := 0; i < 6; i++ {
		m.observePlanningEvent(event.Event{
			ID:   "warn-" + string(rune('a'+i)),
			Type: event.Error,
			Text: "warning " + string(rune('a'+i)),
			Time: now,
		})
	}
	if len(m.planWarnings) != 4 {
		t.Fatalf("planWarnings=%v want bounded to 4", m.planWarnings)
	}
	if m.planWarnings[3] != "warning f" {
		t.Fatalf("newest warnings not retained: %v", m.planWarnings)
	}
	// Every bounded warning is rendered, not only the newest one.
	rendered := strings.Join(m.planningLifecycleLines(200, now), "\n")
	for _, w := range []string{"warning c", "warning d", "warning e", "warning f"} {
		if !strings.Contains(rendered, "▲ "+w) {
			t.Fatalf("bounded warning %q not rendered:\n%s", w, rendered)
		}
	}
	// The validator's real stage name hides the pending parse row and the
	// observed launch is checked.
	m.observePlanningEvent(event.Event{ID: "validating", Type: event.Info, Text: "validating reply", Time: now,
		Data: map[string]any{"stage": planner.StageValidatingReply, "state": "started"}})
	m.observePlanningEvent(event.Event{ID: "launching", Type: event.Info, Text: "launching", Time: now,
		Data: map[string]any{"stage": planner.StageLaunching, "state": "started"}})
	rendered = strings.Join(m.planningLifecycleLines(200, now), "\n")
	if strings.Contains(rendered, "Parse structured reply — pending") {
		t.Fatalf("pending parse row remained after validating_reply stage:\n%s", rendered)
	}
	if !m.planningLaunchObserved() || !strings.Contains(rendered, "✓ Launch Codex CLI") {
		t.Fatalf("observed launch not checked:\n%s", rendered)
	}

	// Completion advances planID; late stream events and duplicate completions
	// are ignored without mutating the next screen.
	m.transcript = []planner.Turn{{Role: "user", Text: "Plan something"}}
	m.task = "Plan something"
	m.Update(planDoneMsg{reqID: 11, resp: planner.Response{Reply: brief.PlannerReply{Kind: "questions", Questions: []string{"Which edge case?"}}}})
	if m.mode != ModeQuestions || m.planID != 12 {
		t.Fatalf("plan completion mode=%s planID=%d err=%q", m.mode, m.planID, m.errMsg)
	}
	beforeEvents, beforeSignals := len(m.planEvents), len(m.planSignals)
	m.Update(planEventMsg{reqID: 11, ev: event.Event{ID: "late-after-done", Type: event.Info, Text: "late", Time: now}})
	m.Update(planEventMsg{reqID: 12, ev: event.Event{ID: "wrong-screen", Type: event.Info, Text: "late", Time: now}})
	m.Update(planDoneMsg{reqID: 11, resp: planner.Response{Reply: brief.PlannerReply{Kind: "brief", Brief: &brief.Brief{Title: "Duplicate"}}}})
	if m.mode != ModeQuestions || len(m.planEvents) != beforeEvents || len(m.planSignals) != beforeSignals {
		t.Fatalf("late/duplicate completion mutated state: mode=%s events=%d->%d signals=%d->%d", m.mode, beforeEvents, len(m.planEvents), beforeSignals, len(m.planSignals))
	}
}

func TestPlanningLifecycleTUICancelPreservesDraftAndResetsPerTurn(t *testing.T) {
	m, _ := newTestModel(t, true)
	now := time.Date(2026, 4, 5, 13, 0, 0, 0, time.UTC)
	m.opt.Now = func() time.Time { return now }
	pump(m, m.Init())
	m.planner = settings.PlannerDemo
	m.mode = ModeThinking
	m.planID = 20
	m.planElapsed = now
	m.task = "Keep this planning task"
	m.composer.Reset()
	m.demoPrefill = false
	m.observePlanningEvent(event.Event{ID: "sentinel", Type: event.Info, Text: "work observed before cancel", Time: now})
	cancelled := false
	m.cancelPlan = func() { cancelled = true }

	sendAndPump(m, "esc")
	if !cancelled || m.mode != ModeHome || m.cancelPlan != nil {
		t.Fatalf("cancel: cancelled=%v mode=%s cancelPlan=%v", cancelled, m.mode, m.cancelPlan)
	}
	if m.composer.Value() != "Keep this planning task" {
		t.Fatalf("draft lost on cancel: composer=%q", m.composer.Value())
	}
	if !strings.Contains(m.status, "Planning cancelled — task restored to composer") {
		t.Fatalf("cancel status=%q", m.status)
	}
	if m.planID != 21 {
		t.Fatalf("planID after cancel=%d want 21", m.planID)
	}
	if !strings.Contains(plainView(m), "Keep this planning task") {
		t.Fatalf("restored draft not visible on home:\n%s", plainView(m))
	}
	// Late events from the cancelled request cannot append to the home screen.
	sendAndPump(m, "esc")
	before := len(m.planEvents)
	m.Update(planEventMsg{reqID: 20, ev: event.Event{ID: "late-cancel", Type: event.Info, Text: "late", Time: now}})
	if len(m.planEvents) != before {
		t.Fatalf("late cancelled event appended: %v", m.planEvents)
	}

	// A new planning turn resets the lifecycle so no prior signal, stage,
	// warning, retry, or observation leaks into it.
	cmd := m.startPlanning(false, m.task)
	if cmd == nil || m.mode != ModeThinking {
		t.Fatalf("startPlanning mode=%s cmd=%v err=%q", m.mode, cmd, m.errMsg)
	}
	if len(m.planEvents) != 0 || len(m.planSignals) != 0 || len(m.planStageOrd) != 0 || len(m.planWarnings) != 0 || m.planRetries != 0 || m.planTools != 0 {
		t.Fatalf("new turn leaked prior lifecycle: events=%v signals=%v stages=%v warnings=%v retries=%d tools=%d",
			m.planEvents, m.planSignals, m.planStageOrd, m.planWarnings, m.planRetries, m.planTools)
	}
	if m.planStage == nil || len(m.planStage) != 0 {
		t.Fatalf("stage map not reset: %v", m.planStage)
	}
	if m.cancelPlan != nil {
		m.cancelPlan()
		m.cancelPlan = nil
	}
}

// runPlanningCommand executes a startPlanning batch synchronously, feeding the
// complete live event stream to the model before the completion message. The
// ordinary test pump stops listening after the first event because it executes
// the batch commands to completion before dispatching results.
func runPlanningCommand(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("nil planning command")
	}
	bm, ok := cmd().(tea.BatchMsg)
	if !ok {
		t.Fatal("start planning did not return a batch")
	}
	id := m.planID
	results := make(chan tea.Msg, len(bm))
	for _, c := range bm {
		go func(c tea.Cmd) { results <- c() }(c)
	}
	var done tea.Msg
	for i := 0; i < len(bm); i++ {
		switch msg := (<-results).(type) {
		case planEventMsg:
			m.Update(msg)
		case planDoneMsg:
			done = msg
		}
	}
	if ch := m.planCh; ch != nil {
		for ev := range ch {
			m.Update(planEventMsg{ev: ev, reqID: id})
		}
	}
	if done == nil {
		t.Fatal("planning produced no completion message")
	}
	m.Update(done)
}

func TestPlanningLifecycleUILiveDemoStream(t *testing.T) {
	t.Setenv("PROMPTHELM_DEMO_PACE", "2ms")
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	runPlanningCommand(t, m, send(m, "enter"))
	if m.mode != ModeQuestions {
		t.Fatalf("first demo turn mode=%s err=%q view:\n%s", m.mode, m.errMsg, plainView(m))
	}
	if len(m.planEvents) == 0 || m.planTools != 4 || m.planRetries != 0 {
		t.Fatalf("demo lifecycle observations: events=%v tools=%d retries=%d", m.planEvents, m.planTools, m.planRetries)
	}
	if len(m.planEvents) > 8 {
		t.Fatalf("demo planEvents exceeded bound: %d", len(m.planEvents))
	}
	for _, stage := range []string{
		planner.StageContextReady, planner.StageLaunching, planner.StageCLIStarted,
		planner.StageWaitingFirstResponse, planner.StageSessionStarted, planner.StageTurnStarted,
		planner.StageToolStarted, planner.StageToolCompleted, planner.StageValidatingReply, planner.StageReady,
	} {
		if _, ok := m.planStage[stage]; !ok {
			t.Fatalf("demo stream missing stage %q: %v", stage, m.planStage)
		}
	}
	if m.planStage[planner.StageReady] != "completed" {
		t.Fatalf("ready state=%q", m.planStage[planner.StageReady])
	}
	joined := strings.Join(m.planEvents, "\n")
	if !strings.Contains(joined, "Planner reply ready") || !strings.Contains(joined, "inspect_context completed") {
		t.Fatalf("demo observed events missing expected lines:\n%s", joined)
	}

	// A sentinel from turn one must be cleared by turn two's reset.
	m.observePlanningEvent(event.Event{ID: "turn-one-sentinel", Type: event.Info, Text: "turn one sentinel", Time: m.now()})
	send(m, "Use table tests and verify with go test ./...")
	runPlanningCommand(t, m, send(m, "enter"))
	if m.mode != ModeBrief {
		t.Fatalf("second demo turn mode=%s err=%q view:\n%s", m.mode, m.errMsg, plainView(m))
	}
	if m.planSignals["turn-one-sentinel"] {
		t.Fatalf("previous turn signal leaked: %v", m.planSignals)
	}
	if strings.Contains(strings.Join(m.planEvents, "\n"), "turn one sentinel") {
		t.Fatalf("previous turn event leaked: %v", m.planEvents)
	}
	if m.planStage[planner.StageReady] != "completed" || m.planTools != 4 {
		t.Fatalf("second turn lifecycle incomplete: stage=%v tools=%d events=%v", m.planStage, m.planTools, m.planEvents)
	}
	if !strings.Contains(strings.Join(m.planEvents, "\n"), "Planner reply ready") {
		t.Fatalf("second turn events missing ready:\n%s", strings.Join(m.planEvents, "\n"))
	}
}
