package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/state"
)

var dashboardSizes = [][2]int{{64, 20}, {80, 24}, {120, 40}, {250, 32}}

func dashboardActionZone(t *testing.T, m *Model, id string) clickZone {
	t.Helper()
	for _, z := range m.actionZones {
		if z.ID == id {
			return z
		}
	}
	t.Fatalf("missing action zone %q in %+v", id, m.actionZones)
	return clickZone{}
}

func dashboardFilterZone(t *testing.T, m *Model, kind, id string) clickZone {
	t.Helper()
	for _, z := range m.filterZones {
		if z.Kind == kind && z.ID == id {
			return z
		}
	}
	t.Fatalf("missing filter zone kind=%q id=%q in %+v", kind, id, m.filterZones)
	return clickZone{}
}

func dashboardClick(t *testing.T, m *Model, x, y int) {
	t.Helper()
	_, cmd := m.Update(tea.MouseMsg{
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
		X:      x,
		Y:      y,
	})
	if cmd != nil {
		pump(m, cmd)
	}
}

func TestDashboardHeaderNowNextBlockersCountsAndTreeCounts(t *testing.T) {
	m, _ := newTestModel(t, false)
	m.opt.Now = func() time.Time { return time.Date(2026, 6, 1, 12, 0, 25, 0, time.Local) }
	r := newAgentsTestRun()
	m.run = r
	m.mode = ModeRunning
	m.running = false
	m.activeRun = nil

	counts := r.AgentCounts()
	if counts.Total != len(r.AgentList()) {
		t.Fatalf("header total %d does not match rendered agent tree size %d", counts.Total, len(r.AgentList()))
	}
	for _, size := range dashboardSizes {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		view := plainView(m)
		assertFrameBounds(t, m)
		for _, want := range []string{
			"Run run-agents", "phase completed", "elapsed 00:00:20", "updated 12:00:20",
			"workspace /tmp/agent-farm-demo", "model offline/demo",
			"live 1 · waiting 1 · done 2 · failed 1", "approval waits 1 open",
			"inactive 0", "total 5",
			"Now:", "Next:", "blockers:",
			"reviewer: bash: go test ./...", "await approval reply: reviewer",
			"TIMELINE", "execute the approved brief",
		} {
			if !strings.Contains(view, want) {
				t.Errorf("%dx%d dashboard missing %q:\n%s", size[0], size[1], want, view)
			}
		}
		if !strings.Contains(view, "test-runner") {
			t.Errorf("%dx%d blockers do not name the failed agent:\n%s", size[0], size[1], view)
		}
	}

	// Nested tree rows and selected-agent detail both label live vs spawned
	// counts without ambiguity.
	root := r.Agents["executor:main"]
	if row := stripANSIForTest(m.agentRowLine(root, false, 160, 0)); !strings.Contains(row, "descendants live 1 · spawned 4") {
		t.Fatalf("nested tree row missing live/spawned counts: %q", row)
	}
	m.selAgent = "executor:main"
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	wide := plainView(m)
	if !strings.Contains(wide, "Descendants live 1 · spawned 4") {
		t.Fatalf("selected root detail missing descendant counts:\n%s", wide)
	}
	assertFrameBounds(t, m)

	// Color rendering still stripes into bounded, legible single-width rows.
	useANSI256(t)
	m.opt.NoColor = false
	m.st = NewStyles("harbor")
	raw := m.View()
	if !strings.Contains(raw, "\x1b[") {
		t.Fatalf("color theme produced no ANSI styling")
	}
	assertFrameBounds(t, m)
	if !strings.Contains(plainView(m), "Now:") || !strings.Contains(plainView(m), "blockers:") {
		t.Fatalf("color frame lost dashboard labels:\n%s", plainView(m))
	}
}

func TestDashboardUnicodeWideRunesAndLongIDsAtSizes(t *testing.T) {
	m, _ := newTestModel(t, false)
	m.opt.Now = func() time.Time { return time.Date(2026, 6, 1, 12, 0, 25, 0, time.Local) }
	r := newAgentsTestRun()
	r.ID = "run-café-除法-🚀-" + strings.Repeat("x", 60)
	r.Task = "Verify café 除法 🚀 output " + strings.Repeat("wide-", 20)
	r.Workspace = "/tmp/café-除法-🚀/" + strings.Repeat("dir/", 20)
	r.ExecutorModel = "provider/模型-" + strings.Repeat("m", 40)
	longID := "child:long-日本語-🚀-" + strings.Repeat("z", 90)
	r.Agents[longID] = &state.Agent{
		ID: longID, ParentID: "executor:main", Name: "long-名前-🚀", Role: "subagent",
		Status: state.AgentActive, Task: "café 除法", StartedAt: r.StartedAt,
		LastAction: "bash: echo 你好 🚀", LastActivityAt: r.StartedAt.Add(5 * time.Second),
	}
	r.Events = append(r.Events, event.Event{
		ID: "uni-dashboard", RunID: r.ID, Time: r.StartedAt.Add(11 * time.Second),
		Type: event.Text, AgentID: longID, Text: "unicode 你好 🚀 除法 " + strings.Repeat("long ", 30),
	})
	m.run = r
	m.mode = ModeRunning
	m.running = false
	m.activeRun = nil

	for _, size := range dashboardSizes {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		view := plainView(m)
		assertFrameBounds(t, m)
		if strings.Contains(view, "\t") || strings.Contains(view, "^[") {
			t.Errorf("%dx%d frame contains raw tab/escape text: %q", size[0], size[1], view)
		}
		for _, want := range []string{"Run ", "phase ", "elapsed ", "updated ", "workspace ", "model ", "Now:", "Next:", "blockers:", "total 6"} {
			if !strings.Contains(view, want) {
				t.Errorf("%dx%d unicode dashboard missing %q:\n%s", size[0], size[1], want, view)
			}
		}
		// Long IDs must not push the DONE status label off the run line.
		lines := strings.Split(view, "\n")
		if len(lines) < 3 || !strings.Contains(lines[2], "Run ") || !strings.Contains(lines[2], "DONE") {
			t.Errorf("%dx%d run status line lost label:\n%s", size[0], size[1], view)
		}
	}
}

func TestDashboardFilterChooserKeyboardMouseSelectionAndStatePreserved(t *testing.T) {
	m, _ := newTestModel(t, false)
	r := newAgentsTestRun()
	m.run = r
	m.mode = ModeRunning
	m.running = false
	m.activeRun = nil
	m.selAgent = "child:review"
	m.activityFocus = 1
	m.timelineScroll = -1
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	send(m, "f")
	if !m.eventFilterOpen || m.eventFilter != "all" {
		t.Fatalf("f did not open chooser conservatively: open=%v filter=%q", m.eventFilterOpen, m.eventFilter)
	}
	chooser := plainView(m)
	if !strings.Contains(chooser, "Filter timeline events") || !strings.Contains(chooser, "current all") {
		t.Fatalf("chooser not rendered with current selection:\n%s", chooser)
	}
	for _, want := range []string{"All events", "Tools", "Errors", "Text", "Tests"} {
		if !strings.Contains(chooser, want) {
			t.Fatalf("chooser missing %q:\n%s", want, chooser)
		}
	}
	// Repeated f keeps the chooser open instead of cycling the filter.
	send(m, "f")
	if !m.eventFilterOpen || m.eventFilter != "all" {
		t.Fatalf("repeated f cycled filter: open=%v filter=%q", m.eventFilterOpen, m.eventFilter)
	}
	// Arrow and numeric navigation move the highlight; escape cancels.
	send(m, "down")
	if m.eventFilterIdx != 1 {
		t.Fatalf("down highlight idx=%d", m.eventFilterIdx)
	}
	send(m, "3")
	if m.eventFilterIdx != 2 {
		t.Fatalf("numeric highlight idx=%d", m.eventFilterIdx)
	}
	send(m, "esc")
	if m.eventFilterOpen || m.eventFilter != "all" {
		t.Fatalf("escape did not cancel: open=%v filter=%q", m.eventFilterOpen, m.eventFilter)
	}
	// Reopen, highlight Errors, and apply with enter.
	send(m, "f")
	send(m, "down")
	send(m, "3")
	sendAndPump(m, "enter")
	if m.eventFilter != "errors" || m.eventFilterOpen {
		t.Fatalf("keyboard apply filter=%q open=%v", m.eventFilter, m.eventFilterOpen)
	}
	if m.selAgent != "child:review" || m.activityFocus != 1 || m.timelineScroll != -1 {
		t.Fatalf("keyboard filter lost state: sel=%q focus=%d scroll=%d", m.selAgent, m.activityFocus, m.timelineScroll)
	}
	if !strings.Contains(plainView(m), "filter=errors") {
		t.Fatalf("applied filter not reflected:\n%s", plainView(m))
	}

	// Mouse-only: click the action-bar Filter action, then a chooser row. A
	// non-tail scroll offset is preserved.
	m.timelineScroll = 1
	_ = plainView(m)
	filterAction := dashboardActionZone(t, m, "f")
	dashboardClick(t, m, filterAction.X0, filterAction.Y0)
	if !m.eventFilterOpen {
		t.Fatal("Filter action click did not open chooser")
	}
	// Clicking the same Filter action again stays open without cycling.
	dashboardClick(t, m, filterAction.X0, filterAction.Y0)
	if !m.eventFilterOpen || m.eventFilter != "errors" {
		t.Fatalf("repeated Filter action click changed chooser: open=%v filter=%q", m.eventFilterOpen, m.eventFilter)
	}
	_ = plainView(m)
	tools := dashboardFilterZone(t, m, "event-filter", "tools")
	dashboardClick(t, m, tools.X0+1, tools.Y0)
	if m.eventFilter != "tools" || m.eventFilterOpen {
		t.Fatalf("mouse apply filter=%q open=%v", m.eventFilter, m.eventFilterOpen)
	}
	if m.selAgent != "child:review" || m.activityFocus != 1 || m.timelineScroll != 1 {
		t.Fatalf("mouse filter lost state: sel=%q focus=%d scroll=%d", m.selAgent, m.activityFocus, m.timelineScroll)
	}
	if !strings.Contains(plainView(m), "filter=tools") {
		t.Fatalf("mouse filter not reflected:\n%s", plainView(m))
	}

	// Reset back to All via the chooser's numeric shortcut while preserving
	// the same selection/scroll state, then reset again with a mouse row click.
	send(m, "f")
	sendAndPump(m, "1", "enter")
	if m.eventFilter != "all" || m.eventFilterOpen {
		t.Fatalf("keyboard All reset filter=%q open=%v", m.eventFilter, m.eventFilterOpen)
	}
	if m.selAgent != "child:review" || m.activityFocus != 1 || m.timelineScroll != 1 {
		t.Fatalf("keyboard reset lost state: sel=%q focus=%d scroll=%d", m.selAgent, m.activityFocus, m.timelineScroll)
	}
	_ = plainView(m)
	scrollBefore := m.timelineScroll
	dashboardClick(t, m, filterAction.X0, filterAction.Y0)
	if !m.eventFilterOpen {
		t.Fatal("Filter action click did not reopen chooser for mouse reset")
	}
	_ = plainView(m)
	allZone := dashboardFilterZone(t, m, "event-filter", "all")
	dashboardClick(t, m, allZone.X0+1, allZone.Y0)
	if m.eventFilter != "all" || m.eventFilterOpen || m.selAgent != "child:review" || m.timelineScroll != scrollBefore {
		t.Fatalf("mouse All reset state: filter=%q open=%v sel=%q scroll=%d want %d", m.eventFilter, m.eventFilterOpen, m.selAgent, m.timelineScroll, scrollBefore)
	}

	// Resize closes the chooser and clears its now-stale click zones.
	send(m, "f")
	_ = plainView(m)
	if !m.eventFilterOpen || len(m.filterZones) == 0 {
		t.Fatal("expected open chooser with zones before resize")
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if m.eventFilterOpen || len(m.filterZones) != 0 {
		t.Fatalf("resize left chooser state: open=%v zones=%v", m.eventFilterOpen, m.filterZones)
	}
}

func TestDashboardFilterChooserMouseZonesAtInspectedGeometries(t *testing.T) {
	m, _ := newTestModel(t, false)
	r := newAgentsTestRun()
	m.run = r
	m.mode = ModeRunning
	m.running = false
	m.activeRun = nil

	for _, size := range dashboardSizes {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m.eventFilter = "all"
		m.eventFilterIdx = 0
		m.eventFilterOpen = false
		m.filterZones = nil
		_ = plainView(m)
		filterAction := dashboardActionZone(t, m, "f")
		dashboardClick(t, m, filterAction.X0, filterAction.Y0)
		if !m.eventFilterOpen {
			t.Fatalf("%dx%d Filter action click did not open chooser", size[0], size[1])
		}
		lines := strings.Split(plainView(m), "\n")
		if len(m.filterZones) != len(eventFilterOptions) {
			t.Fatalf("%dx%d chooser returned %d zones, want %d: %+v", size[0], size[1], len(m.filterZones), len(eventFilterOptions), m.filterZones)
		}
		for i, opt := range eventFilterOptions {
			z := dashboardFilterZone(t, m, "event-filter", opt.id)
			if z.Y0 < 2 || z.Y1 >= m.h-2 || z.X0 < 0 || z.X1 >= m.w {
				t.Fatalf("%dx%d filter zone out of bounds: %+v (w=%d h=%d)", size[0], size[1], z, m.w, m.h)
			}
			if z.X0 > z.X1 || z.Y0 > z.Y1 {
				t.Fatalf("%dx%d filter zone inverted: %+v", size[0], size[1], z)
			}
			if z.Y0 >= len(lines) || !strings.Contains(lines[z.Y0], fmt.Sprintf("%d %s", i+1, opt.label)) {
				t.Fatalf("%dx%d zone %+v does not match rendered row %d:\n%s", size[0], size[1], z, i+1, strings.Join(lines, "\n"))
			}
		}
		// Clicking the last row selects Tests at every geometry.
		tests := dashboardFilterZone(t, m, "event-filter", "tests")
		dashboardClick(t, m, tests.X0+1, tests.Y0)
		if m.eventFilter != "tests" || m.eventFilterOpen {
			t.Fatalf("%dx%d mouse row apply filter=%q open=%v", size[0], size[1], m.eventFilter, m.eventFilterOpen)
		}
	}

	// Opening the chooser from a non-activity tab still maps rows to the
	// rendered modal rows and preserves the selected tab.
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	m.runTab = "tests"
	_ = plainView(m)
	filterAction := dashboardActionZone(t, m, "f")
	dashboardClick(t, m, filterAction.X0, filterAction.Y0)
	if !m.eventFilterOpen {
		t.Fatal("Filter action click on Tests tab did not open chooser")
	}
	_ = plainView(m)
	errorsZone := dashboardFilterZone(t, m, "event-filter", "errors")
	dashboardClick(t, m, errorsZone.X0+1, errorsZone.Y0)
	if m.eventFilter != "errors" || m.eventFilterOpen || m.effectiveRunTab() != "tests" {
		t.Fatalf("tab chooser apply filter=%q open=%v tab=%q", m.eventFilter, m.eventFilterOpen, m.effectiveRunTab())
	}
}

func TestDashboardDrillFilterChooserKeyboardMouseWheelAndResize(t *testing.T) {
	m, _ := newTestModel(t, false)
	r := newAgentsTestRun()
	m.run = r
	m.mode = ModeAgentDrill
	m.running = false
	m.activeRun = nil
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	agents := m.drillAgents()
	selected := 0
	for i, a := range agents {
		if a.ID == "child:review" {
			selected = i
			break
		}
	}
	m.drillAgentIdx = selected
	m.drillScroll = 0
	m.drillFilter = "all"

	send(m, "f")
	if !m.drillFilterOpen || m.eventFilterOpen || m.drillFilter != "all" {
		t.Fatalf("drill f did not open chooser: drillOpen=%v eventOpen=%v filter=%q", m.drillFilterOpen, m.eventFilterOpen, m.drillFilter)
	}
	chooser := plainView(m)
	if !strings.Contains(chooser, "Filter agent events") || !strings.Contains(chooser, "current all") {
		t.Fatalf("drill chooser not rendered:\n%s", chooser)
	}
	send(m, "f")
	if !m.drillFilterOpen || m.drillFilter != "all" {
		t.Fatalf("repeated drill f cycled filter: open=%v filter=%q", m.drillFilterOpen, m.drillFilter)
	}
	send(m, "down")
	send(m, "down")
	sendAndPump(m, "enter")
	if m.drillFilter != "errors" || m.drillFilterOpen {
		t.Fatalf("drill keyboard apply filter=%q open=%v", m.drillFilter, m.drillFilterOpen)
	}
	if m.drillAgentIdx != selected || m.drillScroll != 0 {
		t.Fatalf("drill keyboard filter lost selection/scroll: idx=%d want %d scroll=%d", m.drillAgentIdx, selected, m.drillScroll)
	}

	// Mouse-only selection in drill respects clickable Filter action and rows.
	_ = plainView(m)
	filterAction := dashboardActionZone(t, m, "f")
	dashboardClick(t, m, filterAction.X0, filterAction.Y0)
	if !m.drillFilterOpen {
		t.Fatal("drill Filter action click did not open chooser")
	}
	_ = plainView(m)
	textZone := dashboardFilterZone(t, m, "drill-filter", "text")
	dashboardClick(t, m, textZone.X0+1, textZone.Y0)
	if m.drillFilter != "text" || m.drillFilterOpen {
		t.Fatalf("drill mouse apply filter=%q open=%v", m.drillFilter, m.drillFilterOpen)
	}
	if m.drillAgentIdx != selected {
		t.Fatalf("drill mouse filter corrupted agent selection: idx=%d want %d", m.drillAgentIdx, selected)
	}
	if !strings.Contains(plainView(m), "Events · filter=text") {
		t.Fatalf("drill filter not reflected:\n%s", plainView(m))
	}

	// Wheel moves the chooser highlight instead of scrolling the background.
	send(m, "f")
	_ = plainView(m)
	before := m.drillFilterIdx
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress, X: 5, Y: 8})
	if m.drillFilterIdx != min(len(eventFilterOptions)-1, before+1) {
		t.Fatalf("drill wheel down idx=%d before=%d", m.drillFilterIdx, before)
	}
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress, X: 5, Y: 8})
	if m.drillFilterIdx != before {
		t.Fatalf("drill wheel up idx=%d before=%d", m.drillFilterIdx, before)
	}

	// Resize closes the chooser and drops stale click zones.
	if len(m.filterZones) == 0 {
		t.Fatal("expected chooser zones before resize")
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if m.drillFilterOpen || m.eventFilterOpen || len(m.filterZones) != 0 {
		t.Fatalf("resize did not reset chooser open/zones: drillOpen=%v eventOpen=%v zones=%v", m.drillFilterOpen, m.eventFilterOpen, m.filterZones)
	}
	if strings.Contains(plainView(m), "Filter agent events") {
		t.Fatalf("chooser still rendered after resize:\n%s", plainView(m))
	}

	// Escape closes only the chooser; a second escape leaves drill mode and
	// clears open state on the mode transition.
	send(m, "f")
	send(m, "esc")
	if m.drillFilterOpen || m.Mode() != ModeAgentDrill {
		t.Fatalf("first drill esc: open=%v mode=%s", m.drillFilterOpen, m.Mode())
	}
	send(m, "f")
	send(m, "esc")
	send(m, "esc")
	if m.Mode() != ModeRunning || m.drillFilterOpen || m.eventFilterOpen {
		t.Fatalf("drill exit left chooser state: mode=%s drillOpen=%v eventOpen=%v", m.Mode(), m.drillFilterOpen, m.eventFilterOpen)
	}
	// Entering drill via the owned transition path resets any open state.
	send(m, "f")
	if !m.eventFilterOpen {
		t.Fatal("expected event chooser open")
	}
	_, _ = m.openDrillFor("child:review")
	if m.Mode() != ModeAgentDrill || m.eventFilterOpen || m.drillFilterOpen || len(m.filterZones) != 0 {
		t.Fatalf("openDrillFor did not reset chooser: mode=%s eventOpen=%v drillOpen=%v zones=%v", m.Mode(), m.eventFilterOpen, m.drillFilterOpen, m.filterZones)
	}
}

func TestDashboardDrillChooserMouseZonesAtInspectedGeometries(t *testing.T) {
	m, _ := newTestModel(t, false)
	r := newAgentsTestRun()
	m.run = r
	m.mode = ModeAgentDrill
	m.running = false
	m.activeRun = nil
	agents := m.drillAgents()
	selected := 0
	for i, a := range agents {
		if a.ID == "child:review" {
			selected = i
			break
		}
	}
	m.drillAgentIdx = selected

	for _, size := range dashboardSizes {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m.drillFilter = "all"
		m.drillFilterIdx = 0
		m.drillFilterOpen = false
		m.filterZones = nil
		_ = plainView(m)
		filterAction := dashboardActionZone(t, m, "f")
		dashboardClick(t, m, filterAction.X0, filterAction.Y0)
		if !m.drillFilterOpen {
			t.Fatalf("%dx%d drill Filter action click did not open chooser", size[0], size[1])
		}
		lines := strings.Split(plainView(m), "\n")
		if len(m.filterZones) != len(eventFilterOptions) {
			t.Fatalf("%dx%d drill chooser returned %d zones, want %d: %+v", size[0], size[1], len(m.filterZones), len(eventFilterOptions), m.filterZones)
		}
		for i, opt := range eventFilterOptions {
			z := dashboardFilterZone(t, m, "drill-filter", opt.id)
			if z.Y0 < 2 || z.Y1 >= m.h-2 || z.X0 < 0 || z.X1 >= m.w {
				t.Fatalf("%dx%d drill zone out of bounds: %+v (w=%d h=%d)", size[0], size[1], z, m.w, m.h)
			}
			if z.Y0 >= len(lines) || !strings.Contains(lines[z.Y0], fmt.Sprintf("%d %s", i+1, opt.label)) {
				t.Fatalf("%dx%d drill zone %+v does not match rendered row %d:\n%s", size[0], size[1], z, i+1, strings.Join(lines, "\n"))
			}
		}
		textZone := dashboardFilterZone(t, m, "drill-filter", "text")
		dashboardClick(t, m, textZone.X0+1, textZone.Y0)
		if m.drillFilter != "text" || m.drillFilterOpen || m.drillAgentIdx != selected {
			t.Fatalf("%dx%d drill mouse apply filter=%q open=%v agentIdx=%d want %d", size[0], size[1], m.drillFilter, m.drillFilterOpen, m.drillAgentIdx, selected)
		}
	}
}

func TestDashboardRapidCountChangesAndColorFramesAtSizes(t *testing.T) {
	m, _ := newTestModel(t, false)
	m.opt.Now = func() time.Time { return time.Date(2026, 6, 1, 12, 0, 25, 0, time.Local) }
	r := newAgentsTestRun()
	m.run = r
	m.mode = ModeRunning
	m.running = false
	m.activeRun = nil
	useANSI256(t)
	m.opt.NoColor = false
	m.st = NewStyles("harbor")

	statuses := []state.AgentStatus{state.AgentDone, state.AgentActive, state.AgentWaiting, state.AgentFailed, state.AgentInactive}
	for i := 0; i < 30; i++ {
		for j, id := range []string{"executor:main", "child:test", "child:review", "child:verify", "bg:lint"} {
			a := r.Agents[id]
			a.Status = statuses[(i+j)%len(statuses)]
			if a.Role == "background" && a.Status == state.AgentFailed {
				a.Status = state.AgentWaiting
			}
		}
		if i%2 == 0 {
			if len(r.ApprovalWaits) == 0 {
				r.ApprovalWaits = append(r.ApprovalWaits, state.ApprovalWait{ID: "perm-1", AgentID: "child:review", Status: "waiting", Text: "bash: go test ./...", Time: r.UpdatedAt})
			}
		} else {
			r.ApprovalWaits = nil
		}
		r.UpdatedAt = r.CreatedAt.Add(time.Duration(i) * time.Second)
		counts := r.AgentCounts()
		wantCounts := fmt.Sprintf("live %d · waiting %d · done %d · failed %d", counts.Live, counts.Waiting, counts.Done, counts.Failed)
		size := dashboardSizes[i%len(dashboardSizes)]
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		raw := m.View()
		if !strings.Contains(raw, "\x1b[") {
			t.Fatalf("%dx%d iteration %d color frame has no ANSI styling", size[0], size[1], i)
		}
		assertFrameBounds(t, m)
		view := plainView(m)
		if !strings.Contains(view, wantCounts) {
			t.Fatalf("%dx%d iteration %d stale/missing counts %q:\n%s", size[0], size[1], i, wantCounts, view)
		}
		if !strings.Contains(view, fmt.Sprintf("inactive %d · total %d", counts.Inactive, counts.Total)) {
			t.Fatalf("%dx%d iteration %d missing inactive/total:\n%s", size[0], size[1], i, view)
		}
		if i%2 == 0 && len(r.OpenApprovalWaits()) > 0 && !strings.Contains(view, fmt.Sprintf("approval waits %d open", len(r.OpenApprovalWaits()))) {
			t.Fatalf("%dx%d iteration %d missing approval wait count:\n%s", size[0], size[1], i, view)
		}
		for _, label := range []string{"Now:", "Next:", "blockers:", "TIMELINE"} {
			if !strings.Contains(view, label) {
				t.Fatalf("%dx%d iteration %d missing %q:\n%s", size[0], size[1], i, label, view)
			}
		}
	}

	// Every inspected geometry survives a live resize sequence in color with
	// no stale zones left behind for the previous geometry.
	for _, size := range dashboardSizes {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		_ = plainView(m)
		for _, z := range m.actionZones {
			if z.Y0 < 0 || z.Y0 >= m.h || z.X0 < 0 || z.X0 >= m.w {
				t.Fatalf("%dx%d stale action zone %+v", size[0], size[1], z)
			}
		}
		assertFrameBounds(t, m)
	}
}
