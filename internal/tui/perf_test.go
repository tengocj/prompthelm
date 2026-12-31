package tui

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/state"
)

func benchLargePlanModel(b *testing.B, width, height int) *Model {
	b.Helper()
	ws := b.TempDir()
	paths := storagePathsForBench(b)
	m := New(Options{Paths: paths, Workspace: ws, Demo: true, NoColor: true, Now: time.Now})
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.Local)
	r := state.NewRun("run-bench-plan", base)
	r.RootAgentID = "executor:main"
	r.Workspace = ws
	r.Task = "Implement a large multi-phase change"
	r.Status = state.StatusRunning
	steps := make([]string, 120)
	for i := range steps {
		steps[i] = "Implement milestone task " + string(rune('A'+i%26))
	}
	r.Brief = &brief.Brief{Objective: r.Task, Steps: steps, AcceptanceCriteria: []string{"Tests pass"}}
	for n := 0; n < 600; n++ {
		r.Append(event.Event{
			ID:   "ev-" + string(rune('a'+n%26)) + time.Duration(n).String(),
			Time: base.Add(time.Duration(n) * time.Second), Type: event.ToolCompleted,
			AgentID: "executor:main", Name: "bash",
			Text: "bash · go test ./internal/pkg → PASS",
		}, 2000)
	}
	for n := 1; n <= 40; n++ {
		r.Steps = append(r.Steps, state.StepBoundary{Index: n, Label: steps[n-1], Status: "completed", Explicit: true})
	}
	m.run = r
	m.activeRun = r
	m.mode = ModeRunning
	m.runTab = "details"
	m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return m
}

func BenchmarkViewRunningLargePlanDetails(b *testing.B) {
	m := benchLargePlanModel(b, 120, 40)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.View()
	}
}

func BenchmarkViewRunningLargePlanActivity(b *testing.B) {
	m := benchLargePlanModel(b, 120, 40)
	m.runTab = "activity"
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.View()
	}
}

func BenchmarkRunPlanLarge(b *testing.B) {
	m := benchLargePlanModel(b, 120, 40)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.runPlan(m.run)
	}
}
