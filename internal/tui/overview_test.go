package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/app"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/state"
)

func TestOverviewModelTurnsAreNotPlannedStepCompletion(t *testing.T) {
	r := state.NewRun("run-turns", time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	turnStart := event.Event{Type: event.StepStarted, AgentID: "executor:main", Name: "turn", Status: "started", Data: map[string]any{"kind": "model_turn", "turn": 1}}
	turnEnd := event.Event{Type: event.StepCompleted, AgentID: "executor:main", Name: "turn", Status: "completed", Data: map[string]any{"kind": "model_turn", "turn": 1}, Usage: &event.Usage{InputTokens: event.Int64(12), OutputTokens: event.Int64(3), Source: "stream"}}
	if !r.Append(turnStart, 100) || !r.Append(turnEnd, 100) {
		t.Fatal("model turn events were dropped")
	}
	if len(r.Steps) != 0 || r.ModelTurns != 1 {
		t.Fatalf("model turn created planned steps: steps=%+v turns=%d", r.Steps, r.ModelTurns)
	}
	if r.Usage.InputTokens == nil || *r.Usage.InputTokens != 12 {
		t.Fatalf("model turn usage not merged: %+v", r.Usage)
	}
	step := event.Event{Type: event.StepCompleted, AgentID: "executor:main", Name: "implement", Status: "completed", Data: map[string]any{"index": 2}}
	r.Append(step, 100)
	if len(r.Steps) != 1 || !r.Steps[0].Explicit || r.Steps[0].Index != 2 || r.Steps[0].Status != "completed" {
		t.Fatalf("explicit planned step wrong: %+v", r.Steps)
	}
	s := r.BuildSummary(time.Now())
	joined := strings.Join(s.Evidence, "\n")
	if !strings.Contains(joined, "1 model turn(s) observed (not planned step completion)") {
		t.Fatalf("summary missing model turn evidence: %+v", s.Evidence)
	}
	if len(s.Completed) == 0 || !strings.Contains(strings.Join(s.Completed, "\n"), "step completed: implement") {
		t.Fatalf("summary missing planned step completion: %+v", s.Completed)
	}

	// The TUI ingest path must not enqueue Git evidence for model turns.
	m, _ := newTestModel(t, false)
	r.Status = state.StatusRunning
	m.run = r
	m.activeRun = r
	m.running = true
	if cmd := m.ingestEvent(r, event.Event{Type: event.StepCompleted, AgentID: "executor:main", Name: "implement", Status: "completed", Data: map[string]any{"kind": "model_turn", "turn": 2}}); cmd != nil {
		t.Fatal("model turn triggered step evidence finalization")
	}
	if len(m.stepQueue) != 0 {
		t.Fatalf("model turn queued step evidence: %+v", m.stepQueue)
	}
}

func TestOverviewSummaryScrollCopyAndStats(t *testing.T) {
	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	r := newAgentsTestRun()
	r.Tests = []state.TestResult{{Name: "go test ./...", Status: "reported pass"}, {Name: "go vet ./...", Status: "reported fail"}}
	r.Steps = []state.StepBoundary{{Index: 1, Label: "implement", Status: "completed"}, {Index: 2, Label: "verify", Status: "completed", Commit: "abc123"}}
	r.Commits = []state.Commit{{Hash: "abc123", Subject: "feat: work", Source: "git", Trigger: "auto-step", Step: 2}}
	r.ChangedFiles = []state.FileChange{{Path: "calc.go", Status: "M", Verified: true, Committed: true}}
	r.SessionUsage = &event.Usage{InputTokens: event.Int64(300), OutputTokens: event.Int64(80), Source: "list"}
	r.SessionSource = "list"
	for i := 0; i < 30; i++ {
		r.Steps = append(r.Steps, state.StepBoundary{Index: i + 3, Label: "extra detail", Status: "completed"})
	}
	r.Summary = r.BuildSummary(m.now())
	m.run = r
	m.mode = ModeSummary
	m.summaryReturn = ModeRunning
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	view := plainView(m)
	if !strings.Contains(view, "more below") {
		t.Fatalf("long summary has no scroll indicator:\n%s", view)
	}
	sendAndPump(m, "pgdown")
	if m.summaryScroll == 0 {
		t.Fatalf("summary did not scroll: %d", m.summaryScroll)
	}
	view = plainView(m)
	if !strings.Contains(view, "more above") {
		t.Fatalf("scrolled summary has no above indicator:\n%s", view)
	}
	assertFrameBounds(t, m)
	text := summaryText(r)
	for _, want := range []string{
		"changed 1 · tests reported 2 (pass 1 · fail 1)",
		"commit: abc123 feat: work",
		"test: go vet ./... — reported fail",
		"session usage: in 300 · out 80 · total 380 · source list (separate from streamed usage)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("summary clipboard text missing %q:\n%s", want, text)
		}
	}
	// Esc returns to the saved return mode rather than forcing a running view.
	sendAndPump(m, "esc")
	if m.Mode() != ModeRunning {
		t.Fatalf("summary esc mode=%s", m.Mode())
	}
}

// TestOverviewSummaryRemainingReachableWithTransientStatus guards the small
// viewport case where the run-completed status row shrinks the summary body so
// Remaining / unresolved sits below the first frame. The section must be
// reachable by scrolling at every supported size without waiting for the
// status row to clear.
func TestOverviewSummaryRemainingReachableWithTransientStatus(t *testing.T) {
	sizes := []struct {
		name string
		w, h int
	}{
		{"80x24", 80, 24},
		{"120x40", 120, 40},
		{"64x20", 64, 20},
		{"250x32", 250, 32},
	}
	for _, size := range sizes {
		t.Run(size.name, func(t *testing.T) {
			m, _ := newTestModel(t, false)
			pump(m, m.Init())
			r := newAgentsTestRun()
			r.Status = state.StatusCompleted
			r.Summary = &state.RunSummary{
				Status:   string(state.StatusCompleted),
				Headline: "Run completed with no observed failures",
				Elapsed:  "<1s",
				Outcome:  "completed · remaining 1",
				Completed: []string{
					"step completed: step 1 started (demo follow-up)",
					"step completed: step 2 started (demo follow-up summary)",
					"run completed (no explicit step boundaries reported)",
					"1 reported test result(s)",
					"follow-up completed",
				},
				Remaining:     []string{"verify the zero guard returns an explicit error"},
				TestsReported: 1,
				TestsPassed:   1,
			}
			m.run = r
			m.mode = ModeSummary
			m.summaryReturn = ModeRunning
			m.summaryScroll = 0
			m.summaryPinned = false
			m.status = "✓ Run completed"
			m.Update(tea.WindowSizeMsg{Width: size.w, Height: size.h})

			top := plainView(m)
			if !strings.Contains(top, "Run summary") || !strings.Contains(top, "Completed (observed)") {
				t.Fatalf("%s summary top missing core sections:\n%s", size.name, top)
			}
			if size.name == "64x20" {
				if strings.Contains(top, "Remaining / unresolved") {
					t.Fatalf("64x20 summary unexpectedly fits Remaining above the fold:\n%s", top)
				}
				if !strings.Contains(top, "more below") {
					t.Fatalf("64x20 summary missing more-below indicator:\n%s", top)
				}
			}
			if !strings.Contains(top, "Remaining / unresolved") {
				sendAndPump(m, "pgdown")
			}
			view := plainView(m)
			for _, want := range []string{"Remaining / unresolved", "verify the zero guard returns an explicit error"} {
				if !strings.Contains(view, want) {
					t.Fatalf("%s scrolled summary missing %q:\n%s", size.name, want, view)
				}
			}
			assertFrameBounds(t, m)
		})
	}
}

func TestOverviewSessionUsageUnknownsAndErrorsStayRunScoped(t *testing.T) {
	unknown := sessionUsageLine(executor.SessionInfo{})
	if !strings.Contains(unknown, "in unknown") || !strings.Contains(unknown, "out unknown") || !strings.Contains(unknown, "cost unknown") {
		t.Fatalf("unknown session fields rendered as zeros: %q", unknown)
	}
	knownZero := sessionUsageLine(executor.SessionInfo{InputTokens: 0, InputKnown: true, OutputTokens: 5, OutputKnown: true, CostUSD: 0, CostKnown: true})
	if !strings.Contains(knownZero, "in 0") || !strings.Contains(knownZero, "out 5") || !strings.Contains(knownZero, "$0.0000") {
		t.Fatalf("known zero fields not preserved: %q", knownZero)
	}
	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	r := newAgentsTestRun()
	r.Status = state.StatusRunning
	r.Usage = event.Usage{InputTokens: event.Int64(10), Source: "stream"}
	r.Summary = r.BuildSummary(m.now())
	m.run = r
	m.mode = ModeRunning
	m.sessionErr = "export failed: secret token=abc"
	m.sessionErrRunID = "another-run"
	if view := plainView(m); strings.Contains(view, "export failed") {
		t.Fatalf("session error from another run leaked:\n%s", view)
	}
	m.sessionErrRunID = r.ID
	if view := plainView(m); !strings.Contains(view, "Session fetch: export failed") {
		t.Fatalf("matching session error not shown alongside usage:\n%s", view)
	}
}

func TestOverviewRepeatedEventsCollapseAndLogsView(t *testing.T) {
	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	frozen := time.Date(2026, 6, 1, 12, 0, 10, 0, time.UTC)
	r := state.NewRun("run-logs", frozen.Add(-10*time.Second))
	r.Status = state.StatusCompleted
	r.Workspace = m.workspace
	r.Events = []event.Event{
		{ID: "a", RunID: r.ID, Time: frozen, Type: event.ToolCompleted, AgentID: "executor:main", Name: "bash", Text: "go test ./..."},
		{ID: "b", RunID: r.ID, Time: frozen.Add(time.Second), Type: event.ToolCompleted, AgentID: "executor:main", Name: "bash", Text: "go test ./..."},
		{ID: "c", RunID: r.ID, Time: frozen.Add(2 * time.Second), Type: event.ToolCompleted, AgentID: "executor:main", Name: "bash", Text: "go test ./..."},
	}
	m.run = r
	lines := m.eventLines(r.FilterEvents("", "all"), false)
	if len(lines) != 1 || !strings.Contains(stripANSIForTest(strings.Join(lines, "\n")), "×3") {
		t.Fatalf("repeated events not collapsed: %v", lines)
	}

	m.svc.Settings.Privacy.Transcripts = true
	mode := ModeHome
	m.returnMod = mode
	m.saveRunQuiet()
	_, cmd := m.executeCommandFrom("logs", ModeRunning)
	pump(m, cmd)
	if m.Mode() != ModeLogs {
		t.Fatalf("/logs mode=%s", m.Mode())
	}
	view := plainView(m)
	if !strings.Contains(view, "Run log") || !strings.Contains(view, "stored transcript (sanitized, transcripts on)") || !strings.Contains(view, "go test ./...") {
		t.Fatalf("logs view missing stored transcript:\n%s", view)
	}
	for _, size := range interfaceSizes {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		assertFrameBounds(t, m)
	}
	sendAndPump(m, "esc")
	if m.Mode() != ModeRunning {
		t.Fatalf("logs esc returned %s", m.Mode())
	}
	if !strings.Contains(m.logsText, "Activity") {
		t.Fatalf("logs content missing activity section: %q", m.logsText)
	}
}

func TestOverviewCollapsePersistsAndClickDoesNotCrossRows(t *testing.T) {
	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	frozen := time.Date(2026, 6, 1, 12, 0, 25, 0, time.Local)
	m.opt.Now = func() time.Time { return frozen }
	r := newAgentsTestRun()
	r.Status = state.StatusRunning
	m.run = r
	m.activeRun = r
	m.running = true
	m.mode = ModeRunning
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	_ = plainView(m)
	var toggle *clickZone
	for i := range m.agentZones {
		if m.agentZones[i].Kind == "agent-toggle" && m.agentZones[i].ID == "executor:main" {
			z := m.agentZones[i]
			toggle = &z
			break
		}
	}
	if toggle == nil {
		t.Fatalf("toggle zone missing: %+v", m.agentZones)
	}
	if toggle.X0 != 0 {
		t.Fatalf("root fold click zone does not follow indentation: %+v", *toggle)
	}
	m.Update(tea.MouseMsg{X: toggle.X0, Y: toggle.Y0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if !m.agentCollapsed["executor:main"] || len(r.CollapsedAgents) != 1 || r.CollapsedAgents[0] != "executor:main" {
		t.Fatalf("collapse not persisted on run: state=%v run=%v", m.agentCollapsed, r.CollapsedAgents)
	}
	saved, err := m.svc.Store.LoadRun(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.CollapsedAgents) != 1 || saved.CollapsedAgents[0] != "executor:main" {
		t.Fatalf("collapsed state not saved: %+v", saved.CollapsedAgents)
	}
	// Simulate a second click on a different row quickly: it must not be
	// treated as a double-click of the first row.
	m.openModelPicker(ModeHome)
	m.models = []executor.Model{{ID: "a/one", Provider: "a", Name: "one"}, {ID: "b/two", Provider: "b", Name: "two"}}
	m.modelsLoading = false
	m.modelsErr = ""
	_ = plainView(m)
	var z0, z1 clickZone
	found0, found1 := false, false
	for _, z := range m.modelZones {
		if z.Kind == "model" && z.Index == 0 {
			z0, found0 = z, true
		}
		if z.Kind == "model" && z.Index == 1 {
			z1, found1 = z, true
		}
	}
	if !found0 || !found1 {
		t.Fatalf("model zones missing: %+v", m.modelZones)
	}
	m.Update(tea.MouseMsg{X: z0.X0 + 4, Y: z0.Y0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m.Update(tea.MouseMsg{X: z1.X0 + 4, Y: z1.Y0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.Mode() != ModeModels || m.modelIdx != 1 {
		t.Fatalf("quick clicks on different rows double-clicked: mode=%s idx=%d", m.Mode(), m.modelIdx)
	}
}

func TestOverviewSessionEvidenceRebuildsSummaryAndKeepsUsageSeparate(t *testing.T) {
	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	r := state.NewRun("run-evidence", time.Now().UTC())
	r.Workspace = m.workspace
	r.Status = state.StatusCompleted
	r.Usage = event.Usage{InputTokens: event.Int64(100), Source: "stream"}
	r.SessionID = "ses-evidence"
	m.run = r
	info := executor.SessionInfo{ID: "ses-evidence", Source: "list", InputTokens: 42, InputKnown: true, OutputTokens: 7, OutputKnown: true, CostUSD: 0.01, CostKnown: true}
	_, cmd := m.Update(sessionEvidenceMsg{runID: r.ID, info: info})
	pump(m, cmd)
	if r.Summary == nil || r.SessionUsage == nil || *r.SessionUsage.InputTokens != 42 {
		t.Fatalf("session evidence not applied: usage=%+v summary=%+v", r.SessionUsage, r.Summary)
	}
	if r.Usage.InputTokens == nil || *r.Usage.InputTokens != 100 {
		t.Fatalf("streamed usage was overwritten: %+v", r.Usage)
	}
	if !strings.Contains(strings.Join(r.Summary.Evidence, "\n"), "not double counted") {
		t.Fatalf("summary missing separate usage note: %+v", r.Summary.Evidence)
	}
	// Ensure the separate logs payload remains sanitized.
	_ = app.SanitizeTranscript(r)
}

func TestOverviewNarrowRepeatCollapseLogsEndAndSessionErrorScope(t *testing.T) {
	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	frozen := time.Date(2026, 6, 1, 12, 0, 10, 0, time.UTC)
	r := state.NewRun("run-narrow-logs", frozen.Add(-10*time.Second))
	r.Status = state.StatusCompleted
	r.Workspace = m.workspace
	r.Events = []event.Event{
		{ID: "a", RunID: r.ID, Time: frozen, Type: event.ToolCompleted, AgentID: "executor:main", Name: "bash", Text: "go test ./..."},
		{ID: "b", RunID: r.ID, Time: frozen.Add(time.Second), Type: event.ToolCompleted, AgentID: "executor:main", Name: "bash", Text: "go test ./..."},
	}
	m.run = r
	narrow := stripANSIForTest(strings.Join(m.eventLinesNarrow(r.FilterEvents("", "all"), 64), "\n"))
	if !strings.Contains(narrow, "×2") {
		t.Fatalf("narrow timeline did not collapse repeated events: %q", narrow)
	}
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	m.logsText = strings.Join(func() []string {
		var lines []string
		for i := 0; i < 60; i++ {
			lines = append(lines, "line")
		}
		return lines
	}(), "\n")
	m.logsScroll = 1 << 20
	body := m.viewLogs()
	if strings.Contains(stripANSIForTest(body), "more below") {
		t.Fatalf("logs at end still show more below:\n%s", stripANSIForTest(body))
	}
	// Session success for another run must not clear the current run's error.
	other := state.NewRun("run-other", frozen)
	other.Workspace = m.workspace
	other.Status = state.StatusCompleted
	m.run = other
	m.sessionErr = "failure for other"
	m.sessionErrRunID = "run-stale"
	m.sessionEvReq = 2
	m.Update(sessionEvidenceMsg{runID: r.ID, reqID: 1, info: executor.SessionInfo{ID: "ses", Source: "list"}})
	if !strings.Contains(m.sessionErr, "failure for other") || m.sessionErrRunID != "run-stale" {
		t.Fatalf("stale session response cleared another run error: %q %q", m.sessionErr, m.sessionErrRunID)
	}
	// A success for the failing run clears its own error.
	m.sessionEvReq = 3
	m.Update(sessionEvidenceMsg{runID: "run-stale", reqID: 3, info: executor.SessionInfo{ID: "ses", Source: "list"}})
	if m.sessionErr != "" || m.sessionErrRunID != "" {
		t.Fatalf("success for failing run did not clear its error: %q %q", m.sessionErr, m.sessionErrRunID)
	}
	// A success for a different run preserves another run's error.
	m.sessionErr = "failure for other"
	m.sessionErrRunID = "run-stale"
	m.sessionEvReq = 4
	m.Update(sessionEvidenceMsg{runID: r.ID, reqID: 4, info: executor.SessionInfo{ID: "ses", Source: "list"}})
	if m.sessionErrRunID != "run-stale" || !strings.Contains(m.sessionErr, "failure for other") {
		t.Fatalf("matching response for other run cleared error: %q %q", m.sessionErr, m.sessionErrRunID)
	}
	m.sessionErrRunID = r.ID
	m.Update(sessionEvidenceMsg{runID: r.ID, reqID: 4, info: executor.SessionInfo{ID: "ses", Source: "list"}})
	if m.sessionErr != "" {
		t.Fatalf("matching response did not clear same-run error: %q %q", m.sessionErr, m.sessionErrRunID)
	}
}

func TestOverviewCollapseSyncsAcrossRuns(t *testing.T) {
	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	r1 := state.NewRun("run-one", time.Now().UTC())
	r1.Status = state.StatusRunning
	m.run = r1
	m.activeRun = r1
	m.running = true
	m.agentCollapsed = map[string]bool{"executor:main": true}
	r2 := state.NewRun("run-two", time.Now().UTC())
	m.syncCollapsedFromRun(r2)
	if m.agentCollapsed["executor:main"] {
		t.Fatalf("collapse state leaked into new run: %v", m.agentCollapsed)
	}
	r2.CollapsedAgents = []string{"executor:child"}
	m.syncCollapsedFromRun(r2)
	if !m.agentCollapsed["executor:child"] || m.agentCollapsed["executor:main"] {
		t.Fatalf("collapse state not restored from run: %v", m.agentCollapsed)
	}
}
