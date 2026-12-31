package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/state"
)

func newLargePlanRun(steps int) *state.Run {
	base := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	r := state.NewRun("run-large", base)
	r.RootAgentID = "executor:main"
	r.Workspace = "/tmp/large-plan"
	r.Status = state.StatusRunning
	r.Task = "Large plan"
	labels := make([]string, steps)
	for i := range labels {
		labels[i] = fmt.Sprintf("implement subtask %03d", i+1)
	}
	r.Brief = &brief.Brief{Title: "Large", Objective: "Large plan objective", Steps: labels}
	r.Agents["executor:main"] = &state.Agent{ID: "executor:main", Name: "main", Role: "executor", Status: state.AgentActive, StartedAt: base}
	for i := 1; i <= 45; i++ {
		r.Steps = append(r.Steps, state.StepBoundary{Index: i, Label: labels[i-1], Status: "completed", Explicit: true, Verified: i%2 == 0})
	}
	r.Steps = append(r.Steps, state.StepBoundary{Index: 46, Label: labels[45], Status: "started", Explicit: true, StartedAt: base})
	return r
}

func TestLargePlanGroupingCollapsePositionFollowAndSkip(t *testing.T) {
	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	r := newLargePlanRun(120)
	m.run = r
	m.activeRun = r
	m.running = true
	m.mode = ModeRunning
	m.runTab = "details"
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	plan := m.runPlan(r)
	if len(plan) != 120 {
		t.Fatalf("plan rows=%d want 120", len(plan))
	}
	// Grouped display rows: 12 group headers + collapsed/expanded rows. All
	// groups start expanded, so 120 item rows + 12 headers.
	rows := m.planDisplayRows(plan, 0)
	groups, items := 0, 0
	for _, row := range rows {
		if row.Group {
			groups++
		} else {
			items++
		}
	}
	if groups != 12 || items != 120 {
		t.Fatalf("expanded grouped rows: groups=%d items=%d", groups, items)
	}

	// Current-step jump picks the active step 46 (index 45) and positions it.
	send(m, "n")
	if m.planIdx != 45 {
		t.Fatalf("n jump to current plan idx=%d want 45", m.planIdx)
	}
	if sc := m.runTabScrollValue("details"); sc <= 0 {
		t.Fatalf("current step not positioned into view: scroll=%d", sc)
	}
	view := plainView(m)
	if !strings.Contains(view, "implement subtask 046") || !strings.Contains(view, "Phase 5") {
		t.Fatalf("current step/group missing from details view:\n%s", view)
	}

	// Collapse selected phase: only selected row remains visible in that group.
	send(m, "c")
	rows = m.planDisplayRows(plan, m.planIdx)
	visibleInGroup := 0
	for _, row := range rows {
		if !row.Group && row.PlanIdx >= 40 && row.PlanIdx <= 49 {
			visibleInGroup++
		}
	}
	if visibleInGroup != 1 {
		t.Fatalf("collapsed phase should show only selected row, got %d", visibleInGroup)
	}
	view = plainView(m)
	if !strings.Contains(view, "collapsed") {
		t.Fatalf("collapsed indicator missing:\n%s", view)
	}
	// Re-expand.
	send(m, "c")

	// Follow mode tracks a live step update without manual navigation.
	send(m, "n") // ensure current 46
	send(m, "f")
	if !m.planFollow {
		t.Fatal("follow mode not enabled")
	}
	r.Steps = append(r.Steps, state.StepBoundary{Index: 47, Label: "implement subtask 047", Status: "started", Explicit: true, StartedAt: time.Now()})
	r.Steps[45].Status = "completed"
	_ = plainView(m)
	if m.planIdx != 46 {
		t.Fatalf("follow did not track current step 47: idx=%d", m.planIdx)
	}
	send(m, "f") // follow off

	// Phase skip moves to the first step of the next/previous phase.
	m.positionPlanSelection(plan, 0)
	send(m, "}")
	if m.planIdx != 10 {
		t.Fatalf("} next phase idx=%d want 10", m.planIdx)
	}
	send(m, "{")
	if m.planIdx != 0 {
		t.Fatalf("{ previous phase idx=%d want 0", m.planIdx)
	}
	// Collapse all then expand all.
	send(m, "C")
	for g := 0; g < 12; g++ {
		if !m.planCollapsed[g] {
			t.Fatalf("group %d not collapsed by C", g)
		}
	}
	send(m, "C")
	for g := 0; g < 12; g++ {
		if m.planCollapsed[g] {
			t.Fatalf("group %d not expanded by C", g)
		}
	}
	assertFrameBounds(t, m)
}
