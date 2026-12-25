package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/state"
)

func newMonitorPlanRun() *state.Run {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	r := state.NewRun("run-plan", base)
	r.RootAgentID = "executor:main"
	r.Workspace = "/tmp/agent-farm-plan"
	r.ExecutorModel = "offline/demo"
	r.Permissions = "auto"
	r.Status = state.StatusRunning
	r.Task = "Add a guarded divide helper"
	r.Brief = &brief.Brief{
		Title:     "Guarded divide",
		Steps:     []string{"inspect code", "edit calc.go", "run tests", "docs", "commit", "report"},
		Scope:     []string{"calc.go"},
		Tests:     []string{"go test ./..."},
		Objective: "Add Divide with a zero guard.",
	}
	r.Agents["executor:main"] = &state.Agent{
		ID: "executor:main", Name: "main", Role: "executor", Status: state.AgentActive,
		Task: "Add a guarded divide helper", StartedAt: base, LastActivityAt: base.Add(time.Second),
	}
	return r
}

func TestMonitorPlanStatesEvidenceAndPlannedVsObserved(t *testing.T) {
	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	r := newMonitorPlanRun()
	base := r.StartedAt
	r.Steps = []state.StepBoundary{
		{Index: 1, Label: "inspect code", Status: "completed", Explicit: true, StartedAt: base, CompletedAt: base.Add(5 * time.Second), Commit: "abc123", Verified: true, ChangedFiles: []state.FileChange{{Path: "calc.go", Status: "M", Verified: true}}},
		{Index: 2, Label: "edit calc.go", Status: "started", Explicit: true, StartedAt: base.Add(6 * time.Second)},
		{Index: 3, Label: "run tests", Status: "started", Explicit: true, StartedAt: base.Add(7 * time.Second), SkipReason: "no test files changed"},
		{Index: 4, Label: "docs", Status: "completed", Explicit: true, Source: "auto-commit failed"},
		// Step 5 and 6 are pending: no observed boundary exists.
		{Index: 9, Label: "observed shell step", Status: "completed"},
		{Index: 12, Label: "explicit unknown index", Status: "completed", Explicit: true},
	}
	r.ModelTurns = 3
	r.ApprovalWaits = []state.ApprovalWait{{ID: "perm-1", AgentID: "executor:main", Status: "waiting", Text: "bash: go test"}}
	m.run = r
	m.mode = ModeRunning
	m.running = true
	m.activeRun = r

	plan := m.runPlan(r)
	if len(plan) != 8 {
		t.Fatalf("plan rows = %d, want 6 planned + 2 observed: %+v", len(plan), plan)
	}
	wantStates := map[int]string{1: "completed", 2: "waiting", 3: "skipped", 4: "failed", 5: "pending", 6: "pending"}
	for idx, want := range wantStates {
		it := plan[idx-1]
		if !it.Planned || it.Index != idx || it.State != want {
			t.Errorf("planned row %d = %+v, want state %s", idx, it, want)
		}
	}
	if got := plan[0].Evidence; !strings.Contains(got, "commit abc123") || !strings.Contains(got, "Git evidence verified") || !strings.Contains(got, "1 changed path") {
		t.Errorf("completed evidence = %q", got)
	}
	if got := plan[1].Evidence; !strings.Contains(got, "approval") {
		t.Errorf("waiting evidence = %q", got)
	}
	if got := plan[2].Evidence; !strings.Contains(got, "skip") {
		t.Errorf("skipped evidence = %q", got)
	}
	if got := plan[3].Evidence; !strings.Contains(got, "auto-commit failed") {
		t.Errorf("failed evidence = %q", got)
	}
	if got := plan[4].Evidence; !strings.Contains(got, "no observed step boundary") {
		t.Errorf("pending evidence = %q", got)
	}

	// With the approval wait resolved and no waiting agent, the started step
	// is observed running rather than waiting.
	r.ApprovalWaits = nil
	plan = m.runPlan(r)
	if plan[1].State != "running" || !strings.Contains(plan[1].Evidence, "in progress") {
		t.Errorf("running row = %+v", plan[1])
	}

	// Unmatched explicit and uncorrelated boundaries stay observed-only and
	// never masquerade as planned steps. Model turns add no rows.
	if plan[6].Planned || !plan[6].ObservedOnly || !strings.Contains(plan[6].Evidence, "not correlated") {
		t.Errorf("non-explicit observed row = %+v", plan[6])
	}
	if plan[7].Planned || !plan[7].ObservedOnly || !strings.Contains(plan[7].Evidence, "not in approved plan") {
		t.Errorf("unmatched explicit row = %+v", plan[7])
	}

	// Once the run stops being attached, a started boundary is unknown, not
	// running or complete.
	r.Status = state.StatusCompleted
	m.running = false
	m.activeRun = nil
	plan = m.runPlan(r)
	if plan[1].State != "unknown" || !strings.Contains(plan[1].Evidence, "completion not observed") {
		t.Errorf("stopped run started row = %+v", plan[1])
	}
	// Failed run while started maps to failed.
	r.Status = state.StatusFailed
	r.Steps[1].Status = "started"
	plan = m.runPlan(r)
	if plan[1].State != "failed" {
		t.Errorf("failed run started row = %+v", plan[1])
	}

	// The Details tab renders the selectable plan with explicit states and
	// evidence in addition to the compact Activity summary.
	m.run = r
	m.mode = ModeRunning
	m.runTab = "details"
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	view := plainView(m)
	for _, want := range []string{
		"PLAN · planned vs observed", "[completed]", "[failed]", "[skipped]", "[pending]",
		"planned·correlated", "observed", "Selected plan item", "Evidence:",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("details plan view missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)
}

func monitorZone(t *testing.T, zones []clickZone, kind, id string, index int) clickZone {
	t.Helper()
	for _, z := range zones {
		if kind != "" && z.Kind != kind {
			continue
		}
		if id != "" && z.ID != id {
			continue
		}
		if index >= 0 && z.Index != index {
			continue
		}
		return z
	}
	t.Fatalf("missing click zone kind=%q id=%q index=%d in %+v", kind, id, index, zones)
	return clickZone{}
}

func clickZoneAt(m *Model, z clickZone) {
	m.Update(tea.MouseMsg{X: z.X0 + 1, Y: z.Y0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
}

func TestMonitorTabsMouseScrollAndSelectionPreserved(t *testing.T) {
	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	r := newMonitorPlanRun()
	r.Status = state.StatusCompleted
	r.Steps = []state.StepBoundary{
		{Index: 1, Label: "inspect code", Status: "completed", Explicit: true, StartedAt: r.StartedAt, CompletedAt: r.StartedAt.Add(2 * time.Second)},
		{Index: 2, Label: "edit calc.go", Status: "started", Explicit: true, StartedAt: r.StartedAt.Add(3 * time.Second)},
	}
	r.ChangedFiles = []state.FileChange{{Path: "calc.go", Status: "M", Verified: true}}
	r.Events = []event.Event{
		{ID: "e1", RunID: r.ID, Time: r.StartedAt, Type: event.ToolCompleted, AgentID: "executor:main", Name: "bash", Text: "go test ./..."},
		{ID: "e2", RunID: r.ID, Time: r.StartedAt.Add(time.Second), Type: event.FileChange, AgentID: "executor:main", Name: "calc.go", Text: "calc.go"},
	}
	r.Tests = []state.TestResult{{Name: "go test ./...", Status: "reported fail", Reported: true, Time: r.StartedAt.Add(time.Second)}}
	m.run = r
	m.mode = ModeRunning
	m.running = false
	m.activeRun = nil
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	_ = plainView(m)

	// Every tab is a clickable hit target with its own zone.
	tabY := -1
	for _, id := range []string{"activity", "details", "tests", "changes", "commits"} {
		z := monitorZone(t, m.runTabZones, "run-tab", id, 0)
		if tabY == -1 {
			tabY = z.Y0
		} else if z.Y0 != tabY {
			t.Errorf("tab %s row %d != %d", id, z.Y0, tabY)
		}
	}
	clickZoneAt(m, monitorZone(t, m.runTabZones, "run-tab", "details", 0))
	if m.effectiveRunTab() != "details" {
		t.Fatalf("click Details tab -> %q", m.effectiveRunTab())
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	view := plainView(m)
	if !strings.Contains(view, "PLAN · planned vs observed") || !strings.Contains(view, "USAGE & SESSION") {
		t.Fatalf("Details tab content missing:\n%s", view)
	}
	// Clicking a plan row selects it and updates the detail panel.
	clickZoneAt(m, monitorZone(t, m.planZones, "plan", "plan", 1))
	if m.planIdx != 1 {
		t.Fatalf("plan click idx=%d", m.planIdx)
	}
	view = plainView(m)
	if !strings.Contains(view, "Selected plan item") || !strings.Contains(view, "edit calc.go") {
		t.Fatalf("selected plan detail missing:\n%s", view)
	}

	// Per-tab wheel/keys scroll and clamp while selection is preserved.
	before := m.runTabScrollValue("details")
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if m.runTabScrollValue("details") <= before {
		t.Fatalf("wheel did not scroll details: %d -> %d", before, m.runTabScrollValue("details"))
	}
	send(m, "end")
	_ = plainView(m)
	endScroll := m.runTabScrollValue("details")
	if endScroll <= 0 {
		t.Fatalf("end did not scroll: %d", endScroll)
	}
	send(m, "1")
	if m.effectiveRunTab() != "activity" {
		t.Fatalf("key 1 -> %q", m.effectiveRunTab())
	}
	if m.planIdx != 1 {
		t.Fatalf("plan selection lost after tab switch: %d", m.planIdx)
	}
	_ = plainView(m)
	send(m, "2")
	if m.effectiveRunTab() != "details" || m.runTabScrollValue("details") != endScroll {
		t.Fatalf("scroll not preserved: tab=%q scroll=%d want %d", m.effectiveRunTab(), m.runTabScrollValue("details"), endScroll)
	}
	_ = plainView(m)
	send(m, "]")
	if m.planIdx != 2 {
		t.Fatalf("] plan idx=%d", m.planIdx)
	}
	m.planIdx = 1

	// Activity plan summary clicks through to Details without losing scroll.
	send(m, "1")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	_ = plainView(m)
	var summaryZone *clickZone
	for i := range m.runTabZones {
		z := m.runTabZones[i]
		if z.Kind == "run-tab" && z.ID == "details" && z.Y0 > tabY {
			summaryZone = &z
		}
	}
	if summaryZone == nil {
		t.Fatalf("clickable plan summary zone missing: %+v", m.runTabZones)
	}
	clickZoneAt(m, *summaryZone)
	if m.effectiveRunTab() != "details" {
		t.Fatalf("plan summary click -> %q", m.effectiveRunTab())
	}

	// Other tabs are reachable by mouse and label reported vs verified data.
	for _, tc := range []struct {
		id   string
		want []string
	}{
		{"tests", []string{"Reported results:", "reported fail", "not Git-verified"}},
		{"changes", []string{"GIT-VERIFIED WORKING CHANGES", "calc.go", "REPORTED FILE EVENTS", "not Git-verified"}},
		{"commits", []string{"Policy", "no pushes", "Commits: none observed"}},
		{"activity", []string{"Evidence", "Active agents", "TIMELINE"}},
	} {
		m.runTab = "activity"
		_ = plainView(m)
		clickZoneAt(m, monitorZone(t, m.runTabZones, "run-tab", tc.id, 0))
		if m.effectiveRunTab() != tc.id {
			t.Fatalf("click tab %s -> %q", tc.id, m.effectiveRunTab())
		}
		view := plainView(m)
		for _, want := range tc.want {
			if !strings.Contains(view, want) {
				t.Errorf("%s tab missing %q:\n%s", tc.id, want, view)
			}
		}
		assertFrameBounds(t, m)
	}
}

func TestMonitorDescendantCountsUniqueAcrossAllDepths(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	r := state.NewRun("run-tree", base)
	r.RootAgentID = "root"
	r.Status = state.StatusCompleted
	r.Workspace = "/tmp/tree"
	set := func(id, parent string, status state.AgentStatus, role string) {
		r.Agents[id] = &state.Agent{ID: id, ParentID: parent, Name: id, Role: role, Status: status, StartedAt: base, LastActivityAt: base, Task: "task " + id}
	}
	set("root", "", state.AgentActive, "executor")
	set("a", "root", state.AgentActive, "subagent")
	set("b", "root", state.AgentWaiting, "subagent")
	set("c", "a", state.AgentDone, "subagent")
	set("d", "a", state.AgentActive, "subagent")
	set("e", "c", state.AgentDone, "subagent")
	set("bg", "a", state.AgentWaiting, "background")
	// Add a cycle back to root; unique counting must terminate and not
	// double-count a shared descendant.
	r.Agents["root"].ParentID = "e"
	r.Agents["e"].ParentID = "c"
	r.Agents["c"].ParentID = "a"

	live, spawned := descendantCounts(r, "root")
	if live != 3 || spawned != 6 {
		t.Fatalf("descendantCounts root = live %d spawned %d, want 3/6", live, spawned)
	}
	if live, spawned := descendantCounts(r, "a"); live != 3 || spawned != 6 {
		t.Fatalf("descendantCounts a = live %d spawned %d, want 3/6", live, spawned)
	}

	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	m.run = r
	m.mode = ModeRunning
	m.running = false
	m.activeRun = nil
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	_ = plainView(m)
	// Select root so the detail panel shows counts across all depths.
	m.selAgent = "root"
	view := plainView(m)
	for _, want := range []string{
		"descendants live 3",
		"Descendants live 3 · spawned 6 (unique, all depths)",
		"Background jobs (separate",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("tree view missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)
}

func TestMonitorReturnToLiveFromHistoricalRun(t *testing.T) {
	m, ws := newTestModel(t, false)
	pump(m, m.Init())
	now := time.Date(2026, 6, 1, 12, 1, 0, 0, time.UTC)
	active := m.svc.NewRun(now, false, "live task")
	active.Status = state.StatusRunning
	active.Workspace = ws
	old := newAgentsTestRun()
	old.Status = state.StatusCompleted
	m.run = old
	m.mode = ModeRunning
	m.running = true
	m.activeRun = active
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	view := plainView(m)
	if !strings.Contains(view, "Live") || !strings.Contains(view, "active "+active.ID+" continues") {
		t.Fatalf("historical view lacks return-to-live affordance:\n%s", view)
	}
	found := false
	for _, a := range m.actions() {
		if a.key == "/live" && a.role == actionPrimary {
			found = true
		}
	}
	if !found {
		t.Fatalf("Live action missing/not primary: %+v", m.actions())
	}
	m.runTab = "details"
	_, cmd := m.executeCommandFrom("live", ModeRunning)
	if m.run != active || m.mode != ModeRunning || m.runTab != "activity" {
		t.Fatalf("return to live: run=%v mode=%s tab=%q", m.run == active, m.mode, m.runTab)
	}
	if !strings.Contains(m.status, "Returned to live run "+active.ID) {
		t.Fatalf("return status=%q", m.status)
	}
	if cmd == nil {
		t.Fatal("return to live did not emit status clear command")
	}
}

func TestMonitorUsageUnknownVsZeroAndDedupe(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	r := state.NewRun("run-usage", base)
	r.Workspace = "/tmp/usage"
	r.Status = state.StatusCompleted
	u := event.Usage{InputTokens: event.Int64(10), OutputTokens: event.Int64(4), Source: "stream"}
	e := event.Event{ID: "usage-1", Time: base, Type: event.TypeUsage, AgentID: "root", Usage: &u}
	if !r.Append(e, 100) {
		t.Fatal("first usage event rejected")
	}
	// Same event ID delivered twice must not double count usage.
	if r.Append(e, 100) {
		t.Fatal("duplicate usage event accepted")
	}
	if r.Usage.InputTokens == nil || *r.Usage.InputTokens != 10 || *r.Usage.OutputTokens != 4 {
		t.Fatalf("usage after dedupe = %+v", r.Usage)
	}

	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	m.run = r
	m.mode = ModeRunning
	m.running = false
	m.activeRun = nil
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if view := plainView(m); !strings.Contains(view, "tokens observed 14") {
		t.Fatalf("header does not show observed tokens:\n%s", view)
	}

	// Unknown usage is rendered explicitly, never as zero.
	u2 := state.NewRun("run-unknown", base)
	u2.Workspace = "/tmp/usage"
	u2.Status = state.StatusCompleted
	m.run = u2
	if view := plainView(m); !strings.Contains(view, "tokens observed unknown") {
		t.Fatalf("unknown usage rendered as known:\n%s", view)
	}
	// A provider-supplied zero is known and distinct from unknown.
	u2.Usage.Merge(event.Usage{InputTokens: event.Int64(0), Source: "stream"})
	if view := plainView(m); !strings.Contains(view, "tokens observed 0") {
		t.Fatalf("known zero usage not distinguished:\n%s", view)
	}

	// Scoped session zero supplied with an explicit known flag is preserved,
	// while an unknown field stays nil and never becomes a fake zero.
	applySessionEvidence(u2, executor.SessionInfo{ID: "ses-zero", Source: "export", InputTokens: 0, InputKnown: true})
	if u2.SessionUsage == nil || u2.SessionUsage.InputTokens == nil || *u2.SessionUsage.InputTokens != 0 {
		t.Fatalf("known zero session input lost: %+v", u2.SessionUsage)
	}
	if u2.SessionUsage.OutputTokens != nil {
		t.Fatalf("unknown session output invented: %+v", u2.SessionUsage)
	}
	applySessionEvidence(u2, executor.SessionInfo{ID: "ses-unknown", Source: "export"})
	if u2.SessionUsage != nil {
		t.Fatalf("unknown session response kept stale totals: %+v", u2.SessionUsage)
	}
}

func TestMonitorFramesSizesUnicodeTabsAndStableLayout(t *testing.T) {
	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	r := newMonitorPlanRun()
	r.Status = state.StatusCompleted
	r.Task = "alpha\tbeta\u2713 — wide 漢字 \x1b[31mred\x1b[0m"
	r.Steps = []state.StepBoundary{
		{Index: 1, Label: "inspect\tcode", Status: "completed", Explicit: true, StartedAt: r.StartedAt, CompletedAt: r.StartedAt.Add(time.Second)},
	}
	r.Events = []event.Event{
		{ID: "long", RunID: r.ID, Time: r.StartedAt, Type: event.ToolCompleted, AgentID: "executor:main", Name: "bash", Text: strings.Repeat("long-command-output ", 30)},
	}
	r.Tests = append(r.Tests, state.TestResult{Name: "go test ./...", Status: "reported fail", Reported: true, Time: r.StartedAt.Add(time.Second)})
	m.opt.Now = func() time.Time { return r.StartedAt.Add(30 * time.Second) }
	m.run = r
	m.mode = ModeRunning
	m.running = false
	m.activeRun = nil
	m.selAgent = "executor:main"
	m.planIdx = 0

	for _, sz := range []struct{ w, h int }{{64, 20}, {80, 24}, {120, 40}, {250, 32}} {
		m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		view := plainView(m)
		if strings.Contains(view, "\t") || strings.Contains(view, "^[") {
			t.Errorf("%dx%d frame contains raw tab/escape text: %q", sz.w, sz.h, view)
		}
		for _, want := range []string{"task alpha  beta", "tokens observed unknown", "blockers:", "step ", "[Activity/Logs]"} {
			if !strings.Contains(view, want) {
				t.Errorf("%dx%d frame missing %q:\n%s", sz.w, sz.h, want, view)
			}
		}
		assertFrameBounds(t, m)
		if len(m.runTabZones) < len(runTabDefs) {
			t.Errorf("%dx%d has %d tab zones, want %d", sz.w, sz.h, len(m.runTabZones), len(runTabDefs))
		}
		// Stable layout: identical state renders identical frames.
		if again := plainView(m); again != view {
			t.Errorf("%dx%d frame changed without state change", sz.w, sz.h)
		}
	}

	// Resize preserves selection, tab scroll, and plan selection.
	m.runTab = "details"
	m.planIdx = 0
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	_ = plainView(m)
	send(m, "down")
	scroll := m.runTabScrollValue("details")
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	_ = plainView(m)
	if m.effectiveRunTab() != "details" || m.runTabScrollValue("details") != scroll || m.selAgent != "executor:main" || m.planIdx != 0 {
		t.Fatalf("resize lost state: tab=%q scroll=%d want %d sel=%q plan=%d", m.effectiveRunTab(), m.runTabScrollValue("details"), scroll, m.selAgent, m.planIdx)
	}
	assertFrameBounds(t, m)
	m.Update(tea.WindowSizeMsg{Width: 250, Height: 32})
	_ = plainView(m)
	if m.effectiveRunTab() != "details" || m.selAgent != "executor:main" {
		t.Fatalf("resize lost selection: tab=%q sel=%q", m.effectiveRunTab(), m.selAgent)
	}
	assertFrameBounds(t, m)
}
