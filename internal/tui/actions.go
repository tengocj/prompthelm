package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

type actionRole int

const (
	actionSecondary actionRole = iota
	actionPrimary
	actionDestructive
)

type action struct {
	label string
	key   string
	role  actionRole
}

func secondaryAction(label, key string) action {
	return action{label: label, key: key, role: actionSecondary}
}

func primaryAction(label, key string) action {
	return action{label: label, key: key, role: actionPrimary}
}

func destructiveAction(label, key string) action {
	return action{label: label, key: key, role: actionDestructive}
}

func (m *Model) actions() []action {
	switch m.mode {
	case ModeHome:
		start := primaryAction("Plan", "enter")
		if m.running {
			start = primaryAction("Live run", "/run")
		} else if m.handsFreeEnabled() && m.svc.Trusted {
			start.label = "Plan & run"
		}
		return []action{
			start,
			secondaryAction("Model", "/model"),
			secondaryAction("Settings", "/settings"),
			secondaryAction("Planner", "/connect"),
			secondaryAction("Context", "/context"),
			secondaryAction("Agent", "/agents"),
			secondaryAction("History", "/runs"),
		}
	case ModeOnboarding:
		return []action{
			primaryAction("Choose", "enter"),
			secondaryAction("Model", "m"),
			secondaryAction("Settings", "s"),
			secondaryAction("Login", "l"),
			secondaryAction("Refresh", "r"),
		}
	case ModeConnect:
		return []action{
			primaryAction("Choose", "enter"),
			secondaryAction("Previous", "up"),
			secondaryAction("Next", "down"),
			secondaryAction("Login", "l"),
			secondaryAction("Refresh", "r"),
			secondaryAction("Back", "esc"),
		}
	case ModeThinking:
		return []action{secondaryAction("Cancel planning", "esc")}
	case ModeQuestions:
		return []action{primaryAction("Send answer", "enter"), secondaryAction("Cancel", "esc")}
	case ModeBrief:
		// Keep core review/edit/save controls visible at 64 columns; lesser
		// actions remain reachable from the overflow menu and hotkeys.
		return []action{
			primaryAction("Review", "a"),
			secondaryAction("Edit", "e"),
			secondaryAction("Revise", "r"),
			secondaryAction("Undo", "u"),
			secondaryAction("Copy", "c"),
			secondaryAction("Save", "s"),
			secondaryAction("Back", "esc"),
			secondaryAction("Compare", "d"),
			secondaryAction("Exact prompt", "v"),
		}
	case ModeBriefEdit, ModeSetEdit, ModeWorkspace:
		return []action{primaryAction("Save", "enter"), secondaryAction("Cancel", "esc")}
	case ModeRevise:
		return []action{primaryAction("Revise prompt", "enter"), secondaryAction("Back", "esc")}
	case ModeApproval:
		// Keep approve, back and destination controls visible at 64 columns;
		// the exact prompt and planner payload remain one click away via More.
		return []action{
			secondaryAction("Back", "b"),
			primaryAction("Approve & run", "enter"),
			secondaryAction("Model", "m"),
			secondaryAction("Agent", "g"),
			secondaryAction("Workspace", "w"),
			secondaryAction("Trust", "t"),
			secondaryAction("Exact prompt", "v"),
			secondaryAction("Payload", "p"),
		}
	case ModeExactPrompt:
		acts := []action{}
		if m.exactPromptReturn == ModeApproval {
			acts = append(acts, primaryAction("Approve & run", "enter"))
		}
		acts = append(acts, secondaryAction("Copy", "c"), secondaryAction("Back", "esc"))
		return acts
	case ModeActionMenu:
		return []action{secondaryAction("Back", "esc")}
	case ModeContext:
		return []action{primaryAction("Done", "enter"), secondaryAction("Preview", "ctrl+p"), secondaryAction("Back", "esc")}
	case ModeModels:
		return []action{
			primaryAction("Select", "enter"),
			secondaryAction("Clear", "ctrl+u"),
			secondaryAction("Favorites", "ctrl+t"),
			secondaryAction("Refresh", "ctrl+r"),
			secondaryAction("Back", "esc"),
		}
	case ModeAgents:
		return []action{primaryAction("Select", "enter"), secondaryAction("Back", "esc")}
	case ModeSettings:
		return []action{
			primaryAction("Change", "enter"),
			secondaryAction("Scope", "p"),
			secondaryAction("Trust", "t"),
			secondaryAction("Back", "esc"),
		}
	case ModeTrust:
		return []action{secondaryAction("Back", "esc"), primaryAction("Trust workspace", "enter")}
	case ModeRunning:
		controls := []action{
			primaryAction("Inspect", "enter"),
			secondaryAction("Filter", "f"),
			secondaryAction("Diff", "d"),
			secondaryAction("Follow up", "u"),
			secondaryAction("Summary", "s"),
		}
		if m.isActiveRun(m.run) {
			controls = append(controls, destructiveAction("Stop", "/stop"))
		} else if m.running && m.activeRun != nil && m.run != nil && m.activeRun.ID != m.run.ID {
			controls = append(controls, primaryAction("Live", "/live"))
		}
		return append(controls,
			secondaryAction("Back", "esc"),
			secondaryAction("Search", "/"),
			secondaryAction("Logs", "/logs"),
		)
	case ModeAgentDrill:
		return []action{
			secondaryAction("Back", "esc"),
			secondaryAction("Search", "/"),
			secondaryAction("Filter", "f"),
			secondaryAction("Failure", "x"),
		}
	case ModeRunSearch:
		return []action{primaryAction("Apply", "enter"), secondaryAction("Cancel", "esc")}
	case ModeSteer:
		if m.steerShowPrompt {
			return []action{secondaryAction("Back", "esc")}
		}
		submit := "Refine follow-up"
		if m.steerTarget != nil && m.steerTargetLive(m.steerTarget) {
			submit = "Queue follow-up"
		}
		viewLabel := "Detailed view"
		if m.steerDetailed {
			viewLabel = "Simple view"
		}
		return []action{
			primaryAction(submit, "enter"),
			secondaryAction(viewLabel, "ctrl+d"),
			secondaryAction("Prompt", "ctrl+p"),
			secondaryAction("Back", "esc"),
		}
	case ModeSummary:
		return []action{
			primaryAction("Activity", "enter"),
			secondaryAction("Follow up", "u"),
			secondaryAction("Diff", "d"),
			secondaryAction("Copy", "c"),
			secondaryAction("New task", "n"),
			secondaryAction("History", "r"),
		}
	case ModeQueue:
		return []action{
			primaryAction("Authorize", "enter"),
			secondaryAction("Add", "a"),
			secondaryAction("Edit", "e"),
			secondaryAction("Remove", "d"),
			secondaryAction("Pause", "space"),
			secondaryAction("Stop after", "s"),
			secondaryAction("Clear", "x"),
			secondaryAction("Reload", "r"),
			secondaryAction("Back", "esc"),
		}
	case ModeQueueConsent:
		return []action{
			primaryAction("Authorize batch", "enter"),
			secondaryAction("Keep awake", "K"),
			secondaryAction("Back", "esc"),
		}
	case ModeQueueAdd, ModeQueueEdit:
		return []action{
			primaryAction("Save", "enter"),
			secondaryAction("Clear", "ctrl+u"),
			secondaryAction("Back", "esc"),
		}
	case ModeQueueClear:
		return []action{
			primaryAction("Clear", "enter"),
			secondaryAction("Back", "esc"),
		}
	case ModeRuns:
		return []action{
			primaryAction("Open", "enter"),
			secondaryAction("Follow up", "u"),
			secondaryAction("Resume", "r"),
			secondaryAction("Diff", "d"),
			secondaryAction("Back", "esc"),
		}
	case ModeDiff, ModeLogs, ModePreview, ModeHelp:
		return []action{secondaryAction("Back", "esc")}
	}
	return nil
}

func (m *Model) actionButtonLabel(label string) string {
	if m.w >= 100 {
		return "[ " + label + " ]"
	}
	return "[" + label + "]"
}

// Draw and hit-test the same cell ranges, including the button padding.
// Buttons that do not fit are reachable through a [More] overflow menu rather
// than being silently dropped.
func (m *Model) actionBar(buttons []action) string {
	m.actionZones = nil
	m.actionMode = m.mode
	if len(buttons) == 0 {
		return padANSI("", m.w)
	}
	labels := make([]string, len(buttons))
	total := 0
	for i, button := range buttons {
		labels[i] = m.actionButtonLabel(button.label)
		width := strWidth(labels[i])
		if i > 0 {
			total++
		}
		total += width
	}
	showMore := total > m.w
	moreLabel := m.actionButtonLabel("More")
	moreWidth := strWidth(moreLabel)
	limit := m.w
	if showMore {
		limit = m.w - moreWidth - 1
		if limit < 0 {
			limit = 0
		}
	}
	var line strings.Builder
	x := 0
	draw := func(label string, role actionRole, id string) {
		width := strWidth(label)
		style := m.st.Text
		switch role {
		case actionPrimary:
			style = m.st.Accent.Bold(true)
		case actionDestructive:
			style = m.st.Danger.Bold(true).Underline(true)
		}
		line.WriteString(style.Render(label))
		m.actionZones = append(m.actionZones, clickZone{X0: x, X1: x + width - 1, Y0: 1, Y1: 1, ID: id})
		x += width
		if x < m.w {
			line.WriteByte(' ')
			x++
		}
	}
	for i, button := range buttons {
		label := labels[i]
		width := strWidth(label)
		if x+width > limit {
			break
		}
		draw(label, button.role, button.key)
	}
	if showMore {
		style := m.st.Key
		line.WriteString(style.Render(moreLabel))
		m.actionZones = append(m.actionZones, clickZone{X0: x, X1: x + moreWidth - 1, Y0: 1, Y1: 1, ID: "__more__"})
	}
	return padANSI(line.String(), m.w)
}

func (m *Model) activateButton(key string) (tea.Model, tea.Cmd) {
	// Action-bar clicks are explicit commands: dismiss any open filter chooser
	// first so slash commands and screen transitions cannot leave stale state.
	m.closeFilterChoosers()
	if key == "__more__" {
		m.openActionMenu()
		return m, nil
	}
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
