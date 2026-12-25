package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

type action struct {
	label string
	key   string
}

func (m *Model) actions() []action {
	switch m.mode {
	case ModeHome:
		start := action{"Plan", "enter"}
		if m.running {
			start = action{"Live run", "/run"}
		} else if m.handsFreeEnabled() && m.svc.Trusted {
			start.label = "Plan & run"
		}
		return []action{start, {"Model", "/model"}, {"Settings", "/settings"}, {"Planner", "/connect"}, {"Context", "/context"}, {"Agent", "/agents"}, {"History", "/runs"}}
	case ModeOnboarding:
		return []action{{"Choose", "enter"}, {"Model", "m"}, {"Settings", "s"}, {"Login", "l"}, {"Refresh", "r"}}
	case ModeConnect:
		return []action{{"Choose", "enter"}, {"Previous", "up"}, {"Next", "down"}, {"Login", "l"}, {"Refresh", "r"}, {"Back", "esc"}}
	case ModeThinking:
		return []action{{"Cancel planning", "esc"}}
	case ModeQuestions:
		return []action{{"Send answer", "enter"}, {"Cancel", "esc"}}
	case ModeBrief:
		return []action{{"Review", "a"}, {"Edit", "e"}, {"Revise", "r"}, {"Undo", "u"}, {"Diff", "d"}, {"Back", "esc"}, {"Copy", "c"}, {"Save", "s"}}
	case ModeBriefEdit, ModeSetEdit, ModeWorkspace:
		return []action{{"Save", "enter"}, {"Cancel", "esc"}}
	case ModeRevise:
		return []action{{"Revise prompt", "enter"}, {"Back", "esc"}}
	case ModeApproval:
		// Keep the run target away from the previous screen's Review button.
		return []action{{"Back to brief", "b"}, {"Model", "m"}, {"Agent", "g"}, {"Approve & run", "enter"}, {"Workspace", "w"}, {"Payload", "p"}}
	case ModeContext:
		return []action{{"Done", "enter"}, {"Preview", "ctrl+p"}, {"Back", "esc"}}
	case ModeModels:
		return []action{{"Select", "enter"}, {"Clear", "ctrl+u"}, {"Favorites", "ctrl+t"}, {"Refresh", "ctrl+r"}, {"Back", "esc"}}
	case ModeAgents:
		return []action{{"Select", "enter"}, {"Back", "esc"}}
	case ModeSettings:
		return []action{{"Change", "enter"}, {"Scope", "p"}, {"Trust", "t"}, {"Back", "esc"}}
	case ModeTrust:
		return []action{{"Back", "esc"}, {"Trust workspace", "enter"}}
	case ModeRunning:
		controls := []action{{"Inspect", "enter"}, {"Diff", "d"}, {"Steer", "u"}, {"Summary", "s"}}
		if m.isActiveRun(m.run) {
			controls = append(controls, action{"Stop", "/stop"})
		}
		return append(controls, action{"Back", "esc"}, action{"Search", "/"}, action{"Filter", "f"}, action{"Logs", "/logs"})
	case ModeAgentDrill:
		return []action{{"Back", "esc"}, {"Search", "/"}, {"Filter", "f"}, {"Failure", "x"}}
	case ModeRunSearch:
		return []action{{"Apply", "enter"}, {"Cancel", "esc"}}
	case ModeSteer:
		if m.steerShowPrompt {
			return []action{{"Back", "esc"}}
		}
		submit := "Continue"
		if m.running {
			submit = "Stop & revise"
		}
		return []action{{submit, "enter"}, {"Prompt", "ctrl+p"}, {"Back", "esc"}}
	case ModeSummary:
		return []action{{"Activity", "enter"}, {"Follow up", "u"}, {"Diff", "d"}, {"Copy", "c"}, {"New task", "n"}, {"History", "r"}}
	case ModeRuns:
		return []action{{"Open", "enter"}, {"Resume", "r"}, {"Diff", "d"}, {"Back", "esc"}}
	case ModeDiff, ModeLogs, ModePreview, ModeHelp:
		return []action{{"Back", "esc"}}
	}
	return nil
}

// Draw and hit-test the same cell ranges, including the button padding.
func (m *Model) actionBar(buttons []action) string {
	m.actionZones = nil
	m.actionMode = m.mode
	var line strings.Builder
	x := 0
	for i, button := range buttons {
		label := "[ " + button.label + " ]"
		if m.w < 100 {
			label = "[" + button.label + "]"
		}
		width := strWidth(label)
		if x+width > m.w {
			continue
		}
		style := m.st.Text
		if button.key == "/stop" {
			style = m.st.Danger
		} else if button.key == "enter" || (i == 0 && m.mode == ModeBrief) {
			style = m.st.Accent.Bold(true)
		}
		line.WriteString(style.Render(label))
		line.WriteByte(' ')
		m.actionZones = append(m.actionZones, clickZone{X0: x, X1: x + width - 1, Y0: 1, Y1: 1, ID: button.key})
		x += width + 1
	}
	return padANSI(line.String(), m.w)
}

func (m *Model) activateButton(key string) (tea.Model, tea.Cmd) {
	if len(key) > 1 && key[0] == '/' {
		return m.executeCommandFrom(key[1:], m.mode)
	}
	switch key {
	case "enter":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	case "esc":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	case "up":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyUp})
	case "down":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyDown})
	case "tab":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyTab})
	case "shift+tab":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyShiftTab})
	case "pgup":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyPgUp})
	case "pgdown":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyPgDown})
	case "home":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyHome})
	case "end":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyEnd})
	case "ctrl+p":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlP})
	case "ctrl+r":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	case "ctrl+t":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlT})
	case "ctrl+u":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlU})
	case "ctrl+f":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlF})
	}
	return m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
}
