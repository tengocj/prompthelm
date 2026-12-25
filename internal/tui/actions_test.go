package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestMouseBriefToExecution(t *testing.T) {
	m, _ := newTestModel(t, true)
	m.mode = ModeBrief
	m.brief = steerTestBrief()
	click := func(label string) {
		t.Helper()
		view := plainView(m)
		for y, line := range strings.Split(view, "\n") {
			if x := strings.Index(line, label); x >= 0 {
				m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: strWidth(line[:x]), Y: y})
				return
			}
		}
		t.Fatalf("missing %q in %s", label, view)
	}
	click("Objective")
	click("[Edit]")
	if m.mode != ModeBriefEdit || m.editor.Value() != m.brief.Objective {
		t.Fatal("wrong field opened")
	}
	click("[Save]")
	click("[Review]")
	if m.mode != ModeApproval || m.running {
		t.Fatal("review must precede launch")
	}
	click("[Approve & run]")
	if !m.running || m.mode != ModeRunning {
		t.Fatal("click did not start demo")
	}
	m.cancelActiveRun()
}

func TestRunDividerAlignment(t *testing.T) {
	m, _ := newTestModel(t, true)
	m.mode = ModeRunning
	m.run = newAgentsTestRun()
	m.run.Agents["executor:main"].Name = "café 除法 🚀"
	for _, width := range []int{100, 120, 240} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 35})
		rows := 0
		for _, line := range strings.Split(plainView(m), "\n")[2:] {
			if i := strings.Index(line, " │ "); i >= 0 {
				rows++
				if strWidth(line[:i]) != runPaneWidth(width) {
					t.Fatalf("divider shifted: %q", line)
				}
			}
		}
		if rows < 4 {
			t.Fatalf("missing panes at %d", width)
		}
	}
}
