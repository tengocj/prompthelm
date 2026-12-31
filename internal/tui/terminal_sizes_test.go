package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/state"
)

// TestTerminalSizesKeyScreensStayBounded guards the five primary terminal
// geometries across the major surfaces, including a 120-step plan.
func TestTerminalSizesKeyScreensStayBounded(t *testing.T) {
	sizes := [][2]int{{80, 24}, {100, 30}, {120, 40}, {160, 50}, {200, 60}}
	m, _ := newTestModel(t, true)
	pump(m, m.Init())

	check := func(name string, want ...string) {
		t.Helper()
		for _, size := range sizes {
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			assertFrameBounds(t, m)
			view := plainView(m)
			for _, w := range want {
				if !strings.Contains(view, w) {
					t.Errorf("%s %dx%d missing %q:\n%s", name, size[0], size[1], w, view)
				}
			}
		}
	}

	m.mode = ModeHome
	check("home", "What should we build?")

	m.brief = steerTestBrief()
	m.prompt = m.brief.Render()
	m.mode = ModeBrief
	check("brief", "Review the execution brief", "Explicit requirements")

	m.enterApproval()
	check("approval", "Approve execution")

	// Running: large 120-step plan in Details and Activity tabs.
	r := newLargePlanRun(120)
	r.Append(event.Event{ID: "size-ev-1", Time: time.Now(), Type: event.ToolCompleted, AgentID: "executor:main", Name: "bash", Text: "bash · go test ./... → PASS"}, 2000)
	m.run = r
	m.activeRun = r
	m.running = true
	m.mode = ModeRunning
	m.runTab = "details"
	check("running-details", "DETAILS", "Phase 1")

	m.runTab = "activity"
	check("running-activity", "TIMELINE")

	r.Status = state.StatusFailed
	r.Error = "go test ./... failed: exit status 1"
	r.Summary = r.BuildSummary(time.Now())
	m.run = r
	m.mode = ModeSummary
	m.summaryScroll = 0
	check("summary", "Run summary")
}
