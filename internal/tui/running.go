package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/app"
	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/git"
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
)

func elapsedClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	seconds := int64(d / time.Second)
	return fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
}

func shortDur(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

func (m *Model) runElapsed(r *state.Run) time.Duration {
	if r == nil {
		return 0
	}
	start := r.StartedAt
	if start.IsZero() {
		start = r.CreatedAt
	}
	if start.IsZero() {
		return 0
	}
	end := r.EndedAt
	if m.isActiveRun(r) {
		end = m.now()
	} else if r.Status == state.StatusRunning || end.IsZero() {
		if !r.UpdatedAt.IsZero() {
			end = r.UpdatedAt
		} else {
			end = m.now()
		}
	}
	d := end.Sub(start)
	if d < 0 {
		return 0
	}
	return d
}

func (m *Model) agentElapsed(a *state.Agent) time.Duration {
	if a == nil || a.StartedAt.IsZero() {
		return 0
	}
	end := a.EndedAt
	if end.IsZero() || a.Status == state.AgentActive || a.Status == state.AgentWaiting {
		end = m.now()
	}
	return end.Sub(a.StartedAt)
}

func (m *Model) styledStatus(status string) string {
	g, st := m.st.Symbol(status)
	return st.Render(g + " " + m.st.StatusLabel(status))
}

func (m *Model) eventFilterCycle() {
	order := []string{"all", "tools", "errors", "text", "tests"}
	for i, f := range order {
		if f == m.eventFilter {
			m.eventFilter = order[(i+1)%len(order)]
			return
		}
	}
	m.eventFilter = "all"
}

func (m *Model) drillFilterCycle() {
	order := []string{"all", "tools", "errors", "text", "tests"}
	for i, f := range order {
		if f == m.drillFilter {
			m.drillFilter = order[(i+1)%len(order)]
			return
		}
	}
	m.drillFilter = "all"
}

// agentTree returns the observed agents as a deterministic parent/child
// forest. Missing parents and cycles are surfaced at the top level.
func (m *Model) agentTree() []state.AgentTreeNode {
	if m.run == nil {
		return nil
	}
	return m.run.AgentTree()
}

// agentDepthMap returns the depth of each agent in the observed tree.
func (m *Model) agentDepthMap() map[string]int {
	out := map[string]int{}
	for _, n := range m.agentTree() {
		if n.Agent != nil {
			out[n.Agent.ID] = n.Depth
		}
	}
	return out
}

// agentRows returns agents in the same order sections are rendered: active
// (live/waiting) non-background agents in tree order, background jobs in tree
// order, then inactive/finished non-background agents in tree order.
func (m *Model) agentRows() []*state.Agent {
	nodes := m.agentTree()
	if len(nodes) == 0 {
		return nil
	}
	var active, bg, inactive []*state.Agent
	for _, n := range nodes {
		a := n.Agent
		if a == nil {
			continue
		}
		// Hidden descendants of a collapsed node stay out of the rendered
		// row list and selection order.
		if m.agentHiddenByCollapse(a) {
			continue
		}
		if a.Role == "background" {
			bg = append(bg, a)
			continue
		}
		if a.Status == state.AgentActive || a.Status == state.AgentWaiting {
			active = append(active, a)
		} else {
			inactive = append(inactive, a)
		}
	}
	out := make([]*state.Agent, 0, len(nodes))
	out = append(out, active...)
	out = append(out, bg...)
	out = append(out, inactive...)
	return out
}

func (m *Model) agentHiddenByCollapse(a *state.Agent) bool {
	if a == nil || len(m.agentCollapsed) == 0 || m.run == nil {
		return false
	}
	seen := map[string]bool{}
	cur := a
	for cur != nil && cur.ParentID != "" && !seen[cur.ID] {
		seen[cur.ID] = true
		if m.agentCollapsed[cur.ParentID] {
			return true
		}
		cur = m.run.Agents[cur.ParentID]
	}
	return false
}

func (m *Model) hasAgentChildren(id string) bool {
	if m.run == nil || id == "" {
		return false
	}
	for _, a := range m.run.Agents {
		if a != nil && a.ParentID == id {
			return true
		}
	}
	return false
}

func (m *Model) selectAgentByIndex(idx int) {
	rows := m.agentRows()
	// row 0 = all agents; rows 1..n = agents
	if idx <= 0 || len(rows) == 0 {
		m.selAgent = ""
		m.agentIdx = 0
	} else {
		if idx > len(rows) {
			idx = len(rows)
		}
		m.agentIdx = idx
		m.selAgent = rows[idx-1].ID
	}
	m.revealSelAgent = m.selAgent != ""
	m.followSelAgent = m.selAgent != ""
	m.timelineScroll = -1
}

func (m *Model) updateRunning(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.eventFilterOpen {
		return m.updateFilterChooser(key, false)
	}
	m.closeFilterChoosers()
	if key == "esc" {
		if m.isActiveRun(m.run) {
			m.fromRuns = false
			m.mode = ModeHome
			m.composer.Focus(true)
			return m, m.setStatus("Run active in background — /run returns · ctrl+c cancels")
		}
		if m.fromRuns {
			m.fromRuns = false
			m.mode = ModeRuns
			return m, nil
		}
		m.mode = ModeHome
		m.composer.Focus(true)
		return m, nil
	}
	if tab := m.effectiveRunTab(); tab != "activity" {
		sc := m.runTabScrollValue(tab)
		switch key {
		case "up", "k":
			m.setRunTabScroll(tab, sc-1)
			return m, nil
		case "down", "j":
			m.setRunTabScroll(tab, sc+1)
			return m, nil
		case "pgup":
			m.setRunTabScroll(tab, max(0, sc-6))
			return m, nil
		case "pgdown", " ":
			m.setRunTabScroll(tab, sc+6)
			return m, nil
		case "home":
			m.setRunTabScroll(tab, 0)
			return m, nil
		case "end":
			m.setRunTabScroll(tab, 1<<20)
			return m, nil
		case "x":
			m.setRunTab("activity")
			return m, m.jumpToFailure()
		case "c":
			if tab == "details" && m.run != nil {
				plan := m.runPlan(m.run)
				if usePlanGroups(len(plan)) {
					if m.planCollapsed == nil {
						m.planCollapsed = map[int]bool{}
					}
					group := m.planGroupOf(m.clampPlanIdx(plan))
					m.planCollapsed[group] = !m.planCollapsed[group]
					if m.planCollapsed[group] {
						return m, m.setStatus(fmt.Sprintf("Plan phase %d collapsed", group+1))
					}
					return m, m.setStatus(fmt.Sprintf("Plan phase %d expanded", group+1))
				}
			}
		case "C":
			if tab == "details" && m.run != nil {
				plan := m.runPlan(m.run)
				if usePlanGroups(len(plan)) {
					if m.planCollapsed == nil {
						m.planCollapsed = map[int]bool{}
					}
					groups := (len(plan) + planGroupSize - 1) / planGroupSize
					collapseAll := false
					for g := 0; g < groups; g++ {
						if !m.planCollapsed[g] {
							collapseAll = true
							break
						}
					}
					for g := 0; g < groups; g++ {
						m.planCollapsed[g] = collapseAll
					}
					if collapseAll {
						return m, m.setStatus("All plan phases collapsed")
					}
					return m, m.setStatus("All plan phases expanded")
				}
			}
		case "n":
			if tab == "details" && m.run != nil {
				plan := m.runPlan(m.run)
				if len(plan) > 0 {
					idx := m.currentPlanIndex(plan)
					m.positionPlanSelection(plan, idx)
					return m, m.setStatus(fmt.Sprintf("Jumped to current plan step %d/%d", idx+1, len(plan)))
				}
			}
		case "f":
			if tab == "details" && m.run != nil {
				m.planFollow = !m.planFollow
				if m.planFollow {
					plan := m.runPlan(m.run)
					if len(plan) > 0 {
						m.positionPlanSelection(plan, m.currentPlanIndex(plan))
					}
				}
				return m, m.setStatus("Plan follow " + map[bool]string{true: "on", false: "off"}[m.planFollow])
			}
		case "{", "}":
			if tab == "details" && m.run != nil {
				plan := m.runPlan(m.run)
				delta := 1
				if key == "{" {
					delta = -1
				}
				if idx, ok := m.navigatePlanGroup(plan, delta); ok {
					m.positionPlanSelection(plan, idx)
					return m, m.setStatus(fmt.Sprintf("Plan phase %d selected", m.planGroupOf(idx)+1))
				}
				return m, m.setStatus("No plan phase in that direction")
			}
		}
	}
	switch key {
	case "1", "2", "3", "4", "5":
		idx := int(key[0] - '1')
		if idx >= 0 && idx < len(runTabDefs) {
			m.setRunTab(runTabDefs[idx].id)
			return m, nil
		}
	case "[", "]":
		plan := m.runPlan(m.run)
		if len(plan) == 0 {
			return m, m.setStatus("No planned or observed step boundaries yet")
		}
		if m.planIdx >= len(plan) || m.planIdx < 0 {
			m.planIdx = 0
		}
		next := m.planIdx
		if key == "]" {
			next = (next + 1) % len(plan)
		} else {
			next = (next - 1 + len(plan)) % len(plan)
		}
		if m.effectiveRunTab() == "details" {
			m.positionPlanSelection(plan, next)
		} else {
			m.planIdx = next
		}
		return m, m.setStatus(fmt.Sprintf("Plan step %d/%d selected", m.planIdx+1, len(plan)))
	case "tab", "shift+tab", "a":
		m.activityFocus = 1 - m.activityFocus
	case "up", "k":
		if m.activityFocus == 0 {
			if m.agentIdx > 0 {
				m.selectAgentByIndex(m.agentIdx - 1)
			}
		} else {
			if m.timelineScroll < 0 {
				m.timelineScroll = m.timelineMaxScroll()
			}
			if m.timelineScroll > 0 {
				m.timelineScroll--
			}
		}
	case "down", "j":
		if m.activityFocus == 0 {
			n := len(m.agentRows())
			if m.agentIdx < n {
				m.selectAgentByIndex(m.agentIdx + 1)
			}
		} else {
			if m.timelineScroll >= 0 {
				m.timelineScroll++
				if m.timelineScroll > m.timelineMaxScroll() {
					m.timelineScroll = -1
				}
			}
		}
	case "pgup":
		if m.activityFocus == 0 {
			m.followSelAgent = false
			m.narrowTopScroll -= m.summaryPageStep()
			if m.narrowTopScroll < 0 {
				m.narrowTopScroll = 0
			}
		} else {
			if m.timelineScroll < 0 {
				m.timelineScroll = m.timelineMaxScroll()
			}
			m.timelineScroll -= 6
			if m.timelineScroll < 0 {
				m.timelineScroll = 0
			}
		}
	case "pgdown", " ":
		if m.activityFocus == 0 {
			m.followSelAgent = false
			m.narrowTopScroll += m.summaryPageStep()
		} else if m.timelineScroll >= 0 {
			m.timelineScroll += 6
			if m.timelineScroll >= m.timelineMaxScroll() {
				m.timelineScroll = -1
			}
		}
	case "home":
		if m.activityFocus == 0 {
			m.followSelAgent = false
			m.narrowTopScroll = 0
		} else {
			m.timelineScroll = 0
		}
	case "end":
		if m.activityFocus == 0 {
			m.followSelAgent = false
			m.narrowTopScroll = 1 << 20
		} else {
			m.timelineScroll = -1
		}
	case "f":
		m.openEventFilterChooser()
		return m, nil
	case "/":
		m.openRunSearch(ModeRunning)
		return m, nil
	case "x":
		return m, m.jumpToFailure()
	case "enter":
		// Drill-down uses the same zero-based agent list as the tree rows.
		idx := 0
		rows := m.agentRows()
		if m.selAgent != "" {
			for i, a := range rows {
				if a.ID == m.selAgent {
					idx = i
					break
				}
			}
		} else if m.agentIdx > 0 {
			idx = m.agentIdx - 1
		}
		if idx >= len(rows) && len(rows) > 0 {
			idx = len(rows) - 1
		}
		if idx < 0 {
			idx = 0
		}
		m.drillAgentIdx = idx
		m.drillScroll = 0
		m.drillFilter = "all"
		m.drillFilterIdx = 0
		m.closeFilterChoosers()
		m.mode = ModeAgentDrill
	case "d":
		return m.executeCommandFrom("diff", ModeRunning)
	case "r":
		m.returnMod = ModeRunning
		m.reloadRuns()
		m.mode = ModeRuns
		m.runIdx = 0
	case "p":
		return m.executeCommandFrom("preview", ModeRunning)
	case "s":
		if m.run != nil {
			m.run.Summary = m.run.BuildSummary(m.now())
			m.saveRunQuiet()
			m.summaryReturn = ModeRunning
			m.summaryScroll = 0
			m.summaryPinned = false
			m.mode = ModeSummary
		}
	case "u":
		return m.openSteer(ModeRunning)
	case "left", "h":
		if m.selAgent != "" && m.hasAgentChildren(m.selAgent) {
			if !m.agentCollapsed[m.selAgent] {
				m.toggleAgentCollapsed(m.selAgent)
				return m, m.setStatus("Agent subtree collapsed")
			}
		}
	case "right", "l":
		if m.selAgent != "" && m.agentCollapsed[m.selAgent] {
			m.toggleAgentCollapsed(m.selAgent)
			return m, m.setStatus("Agent subtree expanded")
		}
	}
	return m, nil
}

// summaryPageStep pages the Agents summary/tree by a small overlap so narrow
// windows do not skip selected or failed rows when scrolling one page at a time.
func (m *Model) summaryPageStep() int {
	if m.w < 100 {
		return 4
	}
	return 6
}

func (m *Model) timelineEvents() []event.Event {
	return m.filteredEvents(m.selAgent, m.eventFilter, m.eventQuery)
}

// filteredEvents applies the state kind filter and a free-text search over
// observed event fields and agent labels. It never matches hidden provider
// state that is not present in the event.
func (m *Model) filteredEvents(agentID, kind, query string) []event.Event {
	if m.run == nil {
		return nil
	}
	events := m.run.FilterEvents(agentID, kind)
	q := strings.ToLower(strings.TrimSpace(redact.Clean(query)))
	if q == "" {
		return events
	}
	var out []event.Event
	for _, e := range events {
		hay := strings.ToLower(strings.Join([]string{
			e.Text, e.Name, e.Status, string(e.Type), e.AgentID,
			m.agentLabel(e.AgentID),
		}, "\n"))
		if strings.Contains(hay, q) {
			out = append(out, e)
		}
	}
	return out
}

func (m *Model) agentLabel(id string) string {
	if id == "" {
		return ""
	}
	if m.run != nil {
		if a, ok := m.run.Agents[id]; ok {
			return redact.SanitizeLine(a.Name) + " " + redact.SanitizeLine(a.ID) + " " + redact.SanitizeLine(a.Role)
		}
	}
	return redact.SanitizeLine(id)
}

func (m *Model) timelineLineCount() int {
	return len(m.eventLines(m.timelineEvents(), false))
}

// timelineMaxScroll is only used in the narrow layout where the timeline
// shares the body with the summary; a conservative estimate keeps scrolling
// bounded.
func (m *Model) timelineMaxScroll() int {
	if m.run == nil {
		return 0
	}
	h := m.bodyHeight() - 8
	if h < 3 {
		h = 3
	}
	n := m.timelineLineCount() - h
	if n < 0 {
		n = 0
	}
	return n
}

func (m *Model) shortAgentName(id string) string {
	if m.run != nil {
		if a, ok := m.run.Agents[id]; ok && a.Name != "" {
			return redact.SanitizeLine(a.Name)
		}
	}
	for _, p := range []string{"executor:", "child:", "bg:", "planner:"} {
		id = strings.TrimPrefix(id, p)
	}
	return redact.SanitizeLine(id)
}

func eventStyleKey(e event.Event) (glyph, label, kind string) {
	switch e.Type {
	case event.RunStarted, event.StepStarted, event.AgentStarted, event.SessionStarted:
		return "◆", "ACTIVE", "accent"
	case event.RunCompleted, event.StepCompleted:
		return "✓", "DONE", "success"
	case event.AgentCompleted:
		switch e.Status {
		case "failed", "error":
			return "✕", "FAILED", "danger"
		case "inactive", "background":
			return "○", "INACTIVE", "muted"
		}
		return "✓", "DONE", "success"
	case event.ToolCompleted:
		return "✓", "TOOL", "success"
	case event.ToolFailed:
		if event.IsObservableNonFailure(e) {
			return "•", "OBSERVED", "warning"
		}
		return "✕", "FAILED", "danger"
	case event.Error, event.RunFailed:
		return "✕", "ERROR", "danger"
	case event.RunCancelled:
		return "◆", "CANCELLED", "warning"
	case event.Retry:
		return "▲", "RETRY", "warning"
	case event.PermissionAsked:
		return "▲", "PERM", "warning"
	case event.PermissionReplied:
		return "✓", "PERM", "success"
	case event.Text:
		return "○", "TEXT", "text"
	case event.Reasoning:
		return "○", "REASON", "muted"
	case event.TestResult:
		if strings.Contains(strings.ToLower(e.Status), "fail") {
			return "✕", "TEST FAIL", "danger"
		}
		return "✓", "TEST PASS", "success"
	case event.FileChange:
		return "○", "FILE", "warning"
	case event.Commit:
		return "✓", "COMMIT", "success"
	case event.BackgroundWait:
		return "▲", "WAIT", "warning"
	default:
		return "○", "INFO", "muted"
	}
}

func eventRepeatKey(e event.Event) string {
	return strings.Join([]string{string(e.Type), e.AgentID, e.Name, e.Status, e.Text}, "\x00")
}

func (m *Model) eventLines(events []event.Event, withAgent bool) []string {
	return m.eventLinesAt(events, withAgent, m.w)
}

func (m *Model) eventLinesAt(events []event.Event, withAgent bool, width int) []string {
	var out []string
	width = max(8, width)
	start := time.Time{}
	if m.run != nil {
		start = m.run.StartedAt
		if start.IsZero() {
			start = m.run.CreatedAt
		}
	}
	for i := 0; i < len(events); i++ {
		e := events[i]
		// Collapse consecutive repeated events (for example retries or repeated
		// tool output) into one row with an explicit repeat count, keeping the
		// underlying events intact in the bounded journal for the logs view.
		repeats := 1
		key := eventRepeatKey(e)
		for i+1 < len(events) && eventRepeatKey(events[i+1]) == key {
			repeats++
			i++
		}
		glyph, label, kind := eventStyleKey(e)
		offset := ""
		if !start.IsZero() && !e.Time.IsZero() {
			offset = fmt.Sprintf("+%s", shortDur(e.Time.Sub(start)))
		} else if !e.Time.IsZero() {
			offset = formatClock(e.Time)
		}
		text := redact.SanitizeLine(e.Text)
		if text == "" {
			text = string(e.Type)
		}
		if repeats > 1 {
			text += fmt.Sprintf(" ×%d", repeats)
		}
		agent := ""
		if withAgent || (m.selAgent == "" && m.run != nil && e.AgentID != "" && e.AgentID != m.run.RootAgentID) {
			agent = m.shortAgentName(e.AgentID) + " "
		}
		prefix := fmt.Sprintf("%s %-9s %6s %s", glyph, label, offset, agent)

		styledPrefix := prefix
		switch kind {
		case "success":
			styledPrefix = m.st.Success.Render(glyph) + prefix[len(glyph):]
		case "danger":
			styledPrefix = m.st.Danger.Render(glyph) + prefix[len(glyph):]
		case "warning":
			styledPrefix = m.st.Warning.Render(glyph) + prefix[len(glyph):]
		case "accent":
			styledPrefix = m.st.Accent.Render(glyph) + prefix[len(glyph):]
		case "text":
			styledPrefix = m.st.Muted.Render(glyph) + prefix[len(glyph):]
		default:
			styledPrefix = m.st.Muted.Render(prefix)
		}
		textW := max(1, width-strWidth(prefix))
		line := styledPrefix + m.st.Text.Render(clipPlain(text, textW))

		out = append(out, clipANSI(line, width))
	}
	return out
}

func (m *Model) agentIndent(depth int) string {
	if depth <= 0 {
		return ""
	}
	if depth > 6 {
		depth = 6
	}
	return strings.Repeat("  ", depth-1) + "└─ "
}

func (m *Model) agentElapsedLabel(a *state.Agent) string {
	return elapsedClock(m.agentElapsed(a))
}

// agentRowLine renders one agent in the observed tree as a single compact
// line carrying status, name, stable ID, role, elapsed, task, last meaningful
// action, retries, and blocker. Longer fields are clipped to the terminal
// width; the drill-down screen shows the full values.
func (m *Model) agentRowLine(a *state.Agent, selected bool, width, depth int) string {
	status := string(a.Status)
	if status == "" {
		status = "unknown"
	}
	g, st := m.st.Symbol(status)
	label := m.st.StatusLabel(status)
	arrow := "  "
	if selected {
		arrow = "▸ "
	}
	role := redact.SanitizeLine(a.Role)
	if role == "" {
		role = "agent"
	}
	var parts []string
	parts = append(parts, fmt.Sprintf("%s [%s] (%s)", redact.SanitizeLine(a.Name), redact.SanitizeLine(a.ID), role))
	if m.hasAgentChildren(a.ID) {
		live, spawned := descendantCounts(m.run, a.ID)
		parts = append(parts, fmt.Sprintf("descendants live %d · spawned %d", live, spawned))
	}
	// Blockers come immediately after identity so a blocked/failed row stays
	// readable in narrow terminals; elapsed, task, and last-action values
	// follow and remain available in drill-down detail.
	if blocker := m.blockerFor(a); blocker != "" {
		parts = append(parts, "blocked: "+redact.SanitizeLine(blocker))
	}
	parts = append(parts, "elapsed "+m.agentElapsedLabel(a))
	last := ""
	if a.LastAction != "" {
		last = redact.SanitizeLine(a.LastAction)
	} else if !a.LastActivityAt.IsZero() {
		last = lastActivity(a)
	}
	if last != "" {
		parts = append(parts, "last: "+last)
	}
	if task := strings.TrimSpace(a.Task); task != "" {
		parts = append(parts, "task: "+redact.SanitizeLine(task))
	}
	if a.Retries > 0 {
		parts = append(parts, fmt.Sprintf("↻%d", a.Retries))
	}
	rest := label + " " + strings.Join(parts, " · ")
	indent := m.agentIndent(depth)
	if m.agentCollapsed[a.ID] {
		indent += "▾ "
	}
	plain := indent + arrow + g + " " + rest
	if selected {
		return m.st.Selected.Render(clipPlain(plain, width))
	}
	gp := indent + arrow + g
	gpW := strWidth(gp)
	if gpW+1 >= width {
		return st.Render(clipPlain(gp, width))
	}
	return st.Render(gp) + " " + m.st.Text.Render(clipPlain(rest, max(1, width-gpW-1)))
}

func (m *Model) blockerFor(a *state.Agent) string {
	if a == nil {
		return ""
	}
	if a.Role == "background" && a.Status == state.AgentWaiting {
		return "background job waiting"
	}
	if a.Status == state.AgentFailed {
		if a.Error != "" {
			return a.Error
		}
		return "failed"
	}
	if m.run != nil {
		if b := m.run.BlockerFor(a.ID); b != "" {
			return b
		}
	}
	return a.Blocker
}

// inlineSectionLayout is the rendered form of an inline section: the output
// lines plus the line offset and x-shift of each item so click zones stay
// aligned whether the heading and first item share a line or stack.
type inlineSectionLayout struct {
	lines  []string
	rows   []int
	shifts []int
}

// inlineSection renders a section heading followed by its items. When the
// heading leaves too little room for a useful first item (split-pane left
// panes and very narrow terminals), items move to their own lines instead of
// being clipped to a few cells. This keeps background jobs and approval waits
// readable while still visually separate from agents.
func (m *Model) inlineSection(heading string, items []string, width int) inlineSectionLayout {
	if len(items) == 0 {
		return inlineSectionLayout{}
	}
	const minInlineContent = 30
	headingStyled := m.st.Heading.Render(heading)
	// If the heading prefix is styled, clipping the combined raw string is
	// unsafe; clip only the plain item when the heading leaves room.
	hw := strWidth(heading) + 3
	stacked := width-hw < minInlineContent
	out := inlineSectionLayout{}
	if !stacked {
		out.lines = append(out.lines, clipANSI(headingStyled+m.st.Subtle.Render(" · ")+clipANSI(items[0], max(4, width-hw)), width))
		out.rows = append(out.rows, 0)
		out.shifts = append(out.shifts, hw)
		for _, item := range items[1:] {
			out.lines = append(out.lines, clipANSI("  "+clipANSI(item, max(4, width-2)), width))
			out.rows = append(out.rows, len(out.lines)-1)
			out.shifts = append(out.shifts, 2)
		}
		return out
	}
	// Stack the heading above every item; when even the heading alone does
	// not fit it is clipped, but items remain visible on following rows.
	out.lines = append(out.lines, clipANSI(headingStyled, width))
	for _, item := range items {
		out.lines = append(out.lines, clipANSI("  "+clipANSI(item, max(4, width-2)), width))
		out.rows = append(out.rows, len(out.lines)-1)
		out.shifts = append(out.shifts, 2)
	}
	return out
}

func (m *Model) agentSectionLines(width int) []string {
	m.agentZones = nil
	return m.agentSectionLinesAt(width, 2)
}

func (m *Model) agentSectionLinesAt(width, baseY int) []string {
	return m.agentSectionLinesWithEvidence(width, baseY, nil, false)
}

func (m *Model) narrowSummaryLines(width, baseY int) []string {
	return m.agentSectionLinesWithEvidence(width, baseY, m.evidenceLines(width), true)
}

func (m *Model) agentSectionLinesWithEvidence(width, baseY int, evidence []string, narrow bool) []string {
	if m.run == nil {
		return []string{m.st.Muted.Render("No run loaded.")}
	}
	m.runTabZones = nil
	m.planZones = nil
	var out []string
	depths := m.agentDepthMap()
	rows := m.agentRows()
	// Clickable tab strip replaces the old visual all-agents row; selection
	// semantics (row 0 = all agents) are preserved for keyboard and detail.
	out = append(out, m.tabStripLine(width, baseY))
	if !narrow {
		if planLine := m.planSummaryLine(m.run, width, baseY+len(out)); planLine != "" {
			out = append(out, planLine)
		}
	}

	renderAgent := func(a *state.Agent) string {
		return m.agentRowLine(a, m.selAgent == a.ID, width, depths[a.ID])
	}
	foldX := func(a *state.Agent) int {
		// The fold marker sits at the start of the row's indentation (before
		// the selection arrow), so click zones follow actual tree depth.
		return max(0, strWidth(m.agentIndent(depths[a.ID])))
	}
	rowIdx := 0
	appendAgentRow := func(a *state.Agent) {
		rowY := baseY + len(out)
		out = append(out, renderAgent(a))
		if m.hasAgentChildren(a.ID) {
			fx := foldX(a)
			m.agentZones = append(m.agentZones, clickZone{Y0: rowY, Y1: rowY, X0: fx, X1: min(max(4, width), fx+4), Kind: "agent-toggle", ID: a.ID, Index: rowIdx})
		}
		m.agentZones = append(m.agentZones, clickZone{Y0: rowY, Y1: rowY, X0: 0, X1: max(4, width), Kind: "agent", ID: a.ID, Index: rowIdx})
		rowIdx++
	}

	var active, bg, inactive []*state.Agent
	for _, a := range rows {
		switch {
		case a.Role == "background":
			bg = append(bg, a)
		case a.Status == state.AgentActive || a.Status == state.AgentWaiting:
			active = append(active, a)
		default:
			inactive = append(inactive, a)
		}
	}
	if len(active) > 0 {
		heading := "Active agents · parent/child tree"
		if m.activityFocus == 0 {
			heading = "▸ " + heading
		}
		out = append(out, clipANSI(m.st.Heading.Render(heading), width))
		for _, a := range active {
			appendAgentRow(a)
		}
	} else {
		heading := "Active agents · none live or waiting"
		if m.activityFocus == 0 {
			heading = "▸ " + heading
		}
		out = append(out, clipANSI(m.st.Muted.Render(heading), width))
	}
	if len(bg) > 0 {
		items := make([]string, 0, len(bg))
		for _, a := range bg {
			items = append(items, renderAgent(a))
		}
		bgStart := len(out)
		bgHeading := "Background jobs (separate from active agents)"
		if width < 100 {
			bgHeading = "Background jobs (separate)"
		}
		layout := m.inlineSection(bgHeading, items, width)
		out = append(out, layout.lines...)
		for i, a := range bg {
			rowY := baseY + bgStart + layout.rows[i]
			if m.hasAgentChildren(a.ID) {
				fx := layout.shifts[i] + foldX(a)
				m.agentZones = append(m.agentZones, clickZone{Y0: rowY, Y1: rowY, X0: fx, X1: min(max(4, width), fx+4), Kind: "agent-toggle", ID: a.ID, Index: rowIdx})
			}
			m.agentZones = append(m.agentZones, clickZone{Y0: rowY, Y1: rowY, X0: 0, X1: max(4, width), Kind: "agent", ID: a.ID, Index: rowIdx})
			rowIdx++
		}
	}
	if len(m.run.ApprovalWaits) > 0 {
		items := make([]string, 0, len(m.run.ApprovalWaits))
		for _, w := range m.run.ApprovalWaits {
			status := w.Status
			if status == "" {
				status = "unknown"
			}
			g, st := m.st.Symbol(status)
			if status == "waiting" {
				g, st = "▲", m.st.Warning
			} else if status == "replied" {
				g, st = "✓", m.st.Success
			}
			who := m.shortAgentName(w.AgentID)
			text := redact.SanitizeLine(w.Text)
			if text == "" {
				text = "permission request"
			}
			at := ""
			if !w.Time.IsZero() {
				at = " · " + w.Time.Local().Format("15:04:05")
			}
			line := g + " " + strings.ToUpper(status) + " " + who + " · " + text + at
			items = append(items, st.Render(clipPlain(line, width)))
		}
		approvalHeading := "Approval waits (separate from agents)"
		if width < 100 {
			approvalHeading = "Approval waits (separate)"
		}
		layout := m.inlineSection(approvalHeading, items, width)
		out = append(out, layout.lines...)
	}
	evidenceHeadShown := false
	if narrow && len(evidence) > 0 && len(active) == 0 {
		// With no live agents, keep the compact Evidence head visible before
		// the inactive tree at tight sizes so Evidence remains present while
		// the tree stays reachable via the summary scroll indicator.
		out = append(out, evidence[0])
		evidenceHeadShown = true
	}
	if len(inactive) > 0 {
		const inactiveHeading = "Inactive agents · done / failed"
		if m.w < 100 {
			// Compact narrow layouts share the heading line with the first
			// inactive row so evidence and timeline stay visible.
			items := make([]string, 0, len(inactive))
			for _, a := range inactive {
				items = append(items, renderAgent(a))
			}
			rowY := baseY + len(out)
			layout := m.inlineSection(inactiveHeading, items, width)
			out = append(out, layout.lines...)
			for i, a := range inactive {
				zy := rowY + layout.rows[i]
				if m.hasAgentChildren(a.ID) {
					fx := layout.shifts[i] + foldX(a)
					m.agentZones = append(m.agentZones, clickZone{Y0: zy, Y1: zy, X0: fx, X1: min(max(4, width), fx+4), Kind: "agent-toggle", ID: a.ID, Index: rowIdx})
				}
				m.agentZones = append(m.agentZones, clickZone{Y0: zy, Y1: zy, X0: 0, X1: max(4, width), Kind: "agent", ID: a.ID, Index: rowIdx})
				rowIdx++
			}
		} else {
			out = append(out, clipANSI(m.st.Heading.Render(inactiveHeading), width))
			for _, a := range inactive {
				appendAgentRow(a)
			}
		}
	}
	if narrow {
		if len(evidence) > 0 {
			if evidenceHeadShown {
				out = append(out, evidence[1:]...)
			} else {
				out = append(out, evidence...)
			}
		}
		// Keep the plan summary reachable below the evidence/detail rows on
		// narrow layouts instead of spending the first summary row on it.
		if planLine := m.planSummaryLine(m.run, width, baseY+len(out)); planLine != "" {
			out = append(out, planLine)
		}
	}
	return out
}

func lastActivity(a *state.Agent) string {
	if a.LastActivityAt.IsZero() {
		return "no activity yet"
	}
	return "last activity " + a.LastActivityAt.Local().Format("15:04:05")
}

func (m *Model) evidenceLines(width int) []string {
	run := m.run
	if run == nil {
		return nil
	}
	var out []string
	active := len(run.ActiveAgents())
	// Keep the compact evidence head readable at narrow widths: it carries
	// the observed agent counts, reported tests, and a Usage marker so the
	// established evidence vocabulary stays visible even when the detail lines
	// scroll below the fold.
	evidenceHead := fmt.Sprintf("· active %d · bg %d · inactive %d", active, len(run.BackgroundJobs()), len(run.InactiveAgents()))
	if len(run.Tests) > 0 {
		evidenceHead += fmt.Sprintf(" · tests %d reported", len(run.Tests))
	}
	if run.Usage.Known() {
		if total := run.Usage.TokenTotal(); total != nil {
			evidenceHead += fmt.Sprintf(" · Usage: tokens %d", *total)
		} else {
			evidenceHead += " · Usage: tokens unknown"
		}
	} else {
		evidenceHead += " · Usage: tokens unknown"
	}
	out = append(out, clipANSI(m.st.Heading.Render("Evidence")+" "+m.st.Muted.Render(evidenceHead), width))
	wrapLine := func(text string, style func(...string) string) {
		for _, l := range wrapPlain(text, width) {
			out = append(out, clipANSI(style(l), width))
		}
	}
	// Surface a run-scoped session fetch error before the long usage details
	// so it remains visible in the narrow summary window.
	if m.sessionErr != "" && (m.sessionErrRunID == "" || m.sessionErrRunID == run.ID) {
		wrapLine("Session fetch: "+redact.SanitizeLine(m.sessionErr), m.st.Warning.Render)
	}
	// Tests (reported, never claimed Git-verified).
	if len(run.Tests) == 0 {
		out = append(out, clipANSI(m.st.Muted.Render("Tests: none reported yet"), width))
	} else {
		for _, t := range run.Tests {
			glyph := "▲"
			st := m.st.Warning
			if strings.Contains(strings.ToLower(t.Status), "pass") {
				glyph, st = "✓", m.st.Success
			} else if strings.Contains(strings.ToLower(t.Status), "fail") {
				glyph, st = "✕", m.st.Danger
			}
			status := redact.SanitizeLine(t.Status)
			if !strings.Contains(strings.ToLower(status), "reported") {
				status += " (reported)"
			}
			for _, l := range wrapPlain(redact.SanitizeLine(t.Name)+" — "+status, max(8, width-2)) {
				out = append(out, clipANSI(st.Render(glyph)+" "+m.st.Text.Render(l), width))
			}
		}
	}
	// Usage (only when supplied). Streamed usage is shown separately from
	// scoped session totals so the same tokens are never counted twice.
	if run.Usage.Known() {
		wrapLine("Usage: "+strings.Join(usageBreakdown(run.Usage), " · ")+" · source "+orDash(redact.SanitizeLine(run.Usage.Source)), m.st.Text.Render)
	} else {
		out = append(out, clipANSI(m.st.Muted.Render("Usage: tokens unknown · cost unknown (provider supplied none)"), width))
	}
	if run.SessionUsage != nil && run.SessionUsage.Known() {
		src := redact.SanitizeLine(run.SessionSource)
		if src == "" {
			src = "session"
		}
		wrapLine("Session (scoped): "+strings.Join(usageBreakdown(*run.SessionUsage), " · ")+" · source "+src+" · separate from streamed usage", m.st.Subtle.Render)
	}
	// Commits (Git-verified) vs reported.
	if len(run.Commits) > 0 {
		for _, c := range run.Commits {
			label := redact.SanitizeLine(c.Hash) + " " + redact.SanitizeLine(c.Subject) + " (Git-verified)"
			for _, l := range wrapPlain(label, max(8, width-12)) {
				out = append(out, clipANSI(m.st.Success.Render("✓ COMMIT")+" "+m.st.Text.Render(l), width))
			}
		}
	} else if !run.Demo {
		label := "Commits: none observed (Git-verified)"
		if m.isActiveRun(run) || run.Status == state.StatusRunning {
			label = "Commits: none observed yet (not yet verified)"
		}
		out = append(out, clipANSI(m.st.Muted.Render(label), width))
	}
	if len(run.ChangedFiles) > 0 {
		for _, f := range run.ChangedFiles {
			label := redact.SanitizeLine(f.Path) + " [" + redact.SanitizeLine(f.Status) + "]"
			for _, l := range wrapPlain(label, max(8, width-4)) {
				out = append(out, clipANSI(m.st.Text.Render("  Δ "+l)+m.st.Subtle.Render(" Git-verified"), width))
			}
		}
	} else {
		// Reported file changes are labelled as not Git-verified while running.
		reported := 0
		for _, e := range run.Events {
			if e.Type == event.FileChange {
				reported++
				name := redact.SanitizeLine(e.Name)
				if name == "" {
					name = redact.SanitizeLine(e.Text)
				}
				for _, l := range wrapPlain(name+" (reported, not Git-verified)", max(8, width-6)) {
					out = append(out, clipANSI(m.st.Warning.Render("○ FILE ")+m.st.Text.Render(l), width))
				}
				if reported >= 3 {
					break
				}
			}
		}
		if reported == 0 && !run.Demo {
			label := "Working changes: none observed yet (not yet verified)"
			if !m.isActiveRun(run) && run.Status != state.StatusRunning {
				label = "Working changes: none observed (Git-verified)"
			}
			out = append(out, clipANSI(m.st.Muted.Render(label), width))
		}
	}
	if run.PermissionDenied {
		wrapLine("▲ Permission request auto-rejected: non-interactive OpenCode cannot ask. Set permissions=auto (--auto) in /settings or run `opencode` interactively.", m.st.Warning.Render)
	}
	if run.Error != "" {
		wrapLine("✕ "+redact.SanitizeLine(run.Error), m.st.Danger.Render)
	}
	if run.GitEvidenceError != "" {
		wrapLine("▲ Git evidence: "+redact.SanitizeLine(run.GitEvidenceError), m.st.Warning.Render)
	}
	if run.StepSkipNote != "" {
		wrapLine("▲ "+redact.SanitizeLine(run.StepSkipNote), m.st.Warning.Render)
	}
	if run.ResumeOf != "" {
		prefix := "Continuation of "
		if run.FollowUp != "" {
			prefix = "Follow up of "
		}
		line := prefix + redact.SanitizeLine(run.ResumeOf) + " · session " + orDash(redact.SanitizeLine(run.SessionID))
		if run.Continuation != "" {
			line += " · " + redact.SanitizeLine(run.Continuation)
		}
		if run.FollowUp != "" {
			line += " · follow-up: " + redact.Clean(run.FollowUp)
		}
		for _, l := range wrapPlain(line, width) {
			out = append(out, clipANSI(m.st.Subtle.Render(l), width))
		}
	}
	// Observed completions and remaining work stay explicitly separated and
	// wrap across lines so evidence is never silently clipped.
	for _, l := range agentsCompletedRemaining(run, width) {
		out = append(out, clipANSI(m.st.Muted.Render(l), width))
	}
	return out
}

func usageBreakdown(u event.Usage) []string {
	var parts []string
	if u.InputTokens != nil {
		parts = append(parts, fmt.Sprintf("in %d", *u.InputTokens))
	}
	if u.OutputTokens != nil {
		parts = append(parts, fmt.Sprintf("out %d", *u.OutputTokens))
	}
	if u.ReasoningTokens != nil {
		parts = append(parts, fmt.Sprintf("reasoning %d", *u.ReasoningTokens))
	}
	if u.CacheReadTokens != nil {
		parts = append(parts, fmt.Sprintf("cache read %d", *u.CacheReadTokens))
	}
	if u.CacheWriteTokens != nil {
		parts = append(parts, fmt.Sprintf("cache write %d", *u.CacheWriteTokens))
	}
	if t := u.TokenTotal(); t != nil {
		parts = append(parts, fmt.Sprintf("total %d", *t))
	}
	if u.CostUSD != nil {
		parts = append(parts, fmt.Sprintf("$%.4f", *u.CostUSD))
	}
	return parts
}

func orDash(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// agentPath renders a stable root-to-agent breadcrumb with cycle protection.
func (m *Model) agentPath(a *state.Agent) string {
	if a == nil || m.run == nil {
		return ""
	}
	var parts []string
	seen := map[string]bool{}
	cur := a
	for cur != nil && !seen[cur.ID] {
		seen[cur.ID] = true
		parts = append(parts, redact.SanitizeLine(cur.Name)+" ["+redact.SanitizeLine(cur.ID)+"]")
		if cur.ParentID == "" {
			break
		}
		cur = m.run.Agents[cur.ParentID]
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, " → ")
}

func (m *Model) agentDetailLines(a *state.Agent, width int) []string {
	var out []string
	status := redact.SanitizeLine(string(a.Status))
	if status == "" {
		status = "unknown"
	}
	role := redact.SanitizeLine(a.Role)
	if role == "" {
		role = "agent"
	}
	out = append(out, clipANSI(m.st.Title.Render(clipPlain(redact.SanitizeLine(a.Name), max(8, width-12)))+" "+m.st.Muted.Render("("+role+")"), width))
	out = append(out, clipANSI(m.st.Muted.Render("ID ")+m.st.Text.Render(clipPlain(redact.SanitizeLine(a.ID), max(8, width-4)))+"  "+m.styledStatus(status), width))
	if a.Task != "" {
		out = append(out, clipANSI(m.st.Muted.Render("Task ")+m.st.Text.Render(clipPlain(redact.SanitizeLine(a.Task), max(8, width-6))), width))
	}
	if a.ParentID != "" {
		parent := redact.SanitizeLine(a.ParentID)
		if p, ok := m.run.Agents[a.ParentID]; ok && p != nil {
			parent = redact.SanitizeLine(p.Name) + " (" + redact.SanitizeLine(p.ID) + ")"
		}
		out = append(out, clipANSI(m.st.Muted.Render("Parent ")+m.st.Text.Render(clipPlain(parent, max(8, width-8))), width))
	}
	if path := m.agentPath(a); path != "" {
		out = append(out, clipANSI(m.st.Muted.Render("Path ")+m.st.Text.Render(clipPlain(path, max(8, width-6))), width))
	}
	detail := fmt.Sprintf("Elapsed %s · %s", elapsedClock(m.agentElapsed(a)), lastActivity(a))
	out = append(out, clipANSI(m.st.Muted.Render(detail), width))
	if m.hasAgentChildren(a.ID) {
		live, spawned := descendantCounts(m.run, a.ID)
		dline := fmt.Sprintf("Descendants live %d · spawned %d (unique, all depths)", live, spawned)
		out = append(out, clipANSI(m.st.Muted.Render(dline), width))
	}
	if a.LastAction != "" {
		out = append(out, clipANSI(m.st.Muted.Render("Last action ")+m.st.Text.Render(clipPlain(redact.SanitizeLine(a.LastAction), max(8, width-13))), width))
	}
	if blocker := m.blockerFor(a); blocker != "" {
		out = append(out, clipANSI(m.st.Warning.Render("▲ Blocked ")+m.st.Text.Render(clipPlain(redact.SanitizeLine(blocker), max(8, width-11))), width))
	}
	metrics := fmt.Sprintf("Tools %d", a.ToolCalls)
	if a.LastTool != "" {
		metrics += " (last " + redact.SanitizeLine(a.LastTool) + ")"
	}
	metrics += fmt.Sprintf(" · retries %d · attempts %d", a.Retries, a.Attempts)
	out = append(out, clipANSI(m.st.Muted.Render(metrics), width))
	if a.SessionID != "" {
		out = append(out, clipANSI(m.st.Muted.Render("Session "+redact.SanitizeLine(a.SessionID)), width))
	}
	if a.Error != "" {
		out = append(out, clipANSI(m.st.Danger.Render("✕ "+clipPlain(redact.SanitizeLine(a.Error), max(8, width-2))), width))
	}
	return out
}

func (m *Model) timelineHeaderLines(width int) []string {
	return m.timelineHeaderLinesWithNote(width, "")
}

func (m *Model) timelineHeaderLinesWithNote(width int, note string) []string {
	who := "all agents"
	if m.selAgent != "" && m.run != nil {
		if a, ok := m.run.Agents[m.selAgent]; ok {
			who = redact.SanitizeLine(a.Name)
		} else {
			who = redact.SanitizeLine(m.selAgent)
		}
	}
	events := m.timelineEvents()
	query := ""
	if strings.TrimSpace(m.eventQuery) != "" {
		query = " · search=" + quoteSearch(m.eventQuery)
	}
	marker := ""
	if m.activityFocus == 1 {
		marker = "▸ "
	}
	meta := redact.SanitizeLine(who) + " · filter=" + redact.SanitizeLine(m.eventFilter) + redact.SanitizeLine(query) + " · " + fmt.Sprintf("%d event(s)", len(events))
	if note != "" {
		out := []string{clipANSI(m.st.Heading.Render(marker+"TIMELINE")+" "+m.st.Accent.Render(note)+m.st.Muted.Render(" · "+meta), width)}
		return out
	}
	out := []string{
		clipANSI(m.st.Heading.Render(marker+"TIMELINE")+" "+m.st.Muted.Render("· "+redact.SanitizeLine(who)+" · filter="+redact.SanitizeLine(m.eventFilter)+redact.SanitizeLine(query)+" · "+fmt.Sprintf("%d event(s)", len(events))), width),
	}
	return out
}

func runPaneWidth(width int) int {
	return min(52, width/2)
}

// revealAgentScroll adjusts a summary scroll window so the selected agent's
// row is visible. It only runs after a selection change so manual pgup/pgdown
// scrolling still lets the user inspect evidence below the tree.
func revealAgentScroll(zones []clickZone, id string, topY, height, maxStart, start int) int {
	if maxStart < 0 {
		maxStart = 0
	}
	if start < 0 {
		start = 0
	}
	if start > maxStart {
		start = maxStart
	}
	if id == "" || height <= 0 {
		return start
	}
	for _, z := range zones {
		if z.Kind != "agent" || z.ID != id {
			continue
		}
		row := z.Y0 - topY
		if row < start {
			start = row
		}
		if row >= start+height {
			start = row - height + 1
		}
		break
	}
	if start < 0 {
		start = 0
	}
	if start > maxStart {
		start = maxStart
	}
	return start
}

func (m *Model) viewRunning() string {
	run := m.run
	if run == nil {
		return m.frame([]string{m.st.Muted.Render("No run loaded.")}, "esc back")
	}
	active := m.isActiveRun(run)
	status := string(run.Status)
	if active && status == "" {
		status = string(state.StatusRunning)
	}
	g, st := m.st.Symbol(mapRunStatus(status))
	label := m.st.StatusLabel(mapRunStatus(status))
	elapsed := elapsedClock(m.runElapsed(run))
	phase := m.runPhase(run)
	updated := "unknown"
	if !run.UpdatedAt.IsZero() {
		updated = run.UpdatedAt.Local().Format("15:04:05")
	}
	counts := run.AgentCounts()
	width := max(10, m.w)
	glyph := g
	glyphStyle := st
	glyphText := g
	if active {
		frames := []string{"◐", "◓", "◑", "◒"}
		glyphText = frames[m.spinnerFrame%len(frames)]
		glyph = glyphText
		glyphStyle = m.st.Accent
	}
	// Keep the status label visible even when a long run ID fills the line:
	// clip the ID against the space left after the glyph, "Run", and label.
	runID := redact.SanitizeLine(run.ID)
	idBudget := width - strWidth(glyphText+" Run ") - strWidth(" "+label)
	if idBudget < 1 {
		idBudget = 1
	}
	compactHeader := m.w < 100
	buildHeaderParts := func(runWidth int) []string {
		parts := []string{
			glyphText + " Run " + clipPlain(runID, runWidth) + " " + label,
			"phase " + redact.SanitizeLine(phase),
			"elapsed " + elapsed,
		}
		if !active && m.running && m.activeRun != nil {
			parts = append(parts, "active "+redact.SanitizeLine(m.activeRun.ID)+" continues")
		}
		if run.Demo {
			// Keep the demo marker on the run header so the narrow dashboard does
			// not spend a separate count line on it and can still show evidence.
			parts = append(parts, "demo")
		}
		return parts
	}
	headerParts := buildHeaderParts(idBudget)
	updatedInCounts := false
	if compactHeader {
		// On narrow/medium terminals prefer keeping the updated time on the
		// run line when it fits; otherwise move it to the counts row instead of
		// spending a whole extra header row on it (preserving summary/evidence
		// space at 64 and 80 columns).
		trial := append(append([]string(nil), headerParts...), "updated "+updated)
		if lines, truncated := packSegments(trial, width, 1); len(lines) == 1 && !truncated {
			headerParts = trial
		} else {
			updatedInCounts = true
			// A long run ID can otherwise force phase/elapsed onto a second
			// row. Narrow the ID first so the identity line stays one row and
			// the summary/evidence block keeps its compact budget.
			for n := idBudget; n >= 1; n-- {
				candidate := buildHeaderParts(n)
				if lines, truncated := packSegments(candidate, width, 1); len(lines) == 1 && !truncated {
					headerParts = candidate
					break
				}
			}
		}
	} else {
		headerParts = append(headerParts, "updated "+updated)
	}
	headerLines, _ := packSegments(headerParts, width, 2)
	headerBlock := make([]string, 0, 6)
	for i, line := range headerLines {
		if i == 0 && strings.HasPrefix(line, glyph+" ") {
			headerBlock = append(headerBlock, glyphStyle.Render(glyph)+m.st.Text.Render(line[len(glyph):]))
		} else {
			headerBlock = append(headerBlock, m.st.Muted.Render(line))
		}
	}
	// Counts and approval state stay on their own line so all distinct counts
	// remain visible on narrow terminals. Approval waits stay adjacent to the
	// base counts to preserve the established status phrase. On 80-column
	// layouts inactive/total move to the metadata row so the header keeps its
	// evidence visible; narrower layouts keep all counts together.
	inactiveTotal := fmt.Sprintf("inactive %d · total %d", counts.Inactive, counts.Total)
	countParts := []string{
		fmt.Sprintf("live %d · waiting %d · done %d · failed %d", counts.Live, counts.Waiting, counts.Done, counts.Failed),
	}
	if n := len(run.OpenApprovalWaits()); n > 0 {
		countParts = append(countParts, fmt.Sprintf("approval waits %d open", n))
	} else if len(run.ApprovalWaits) > 0 {
		countParts = append(countParts, fmt.Sprintf("approval waits %d", len(run.ApprovalWaits)))
	}
	metaCarriesCounts := m.w < 100 && width >= 80
	if updatedInCounts {
		countParts = append(countParts, "updated "+updated)
	}
	if !metaCarriesCounts {
		countParts = append(countParts, inactiveTotal)
	}
	countLines, _ := packSegments(countParts, width, 2)
	for _, line := range countLines {
		headerBlock = append(headerBlock, m.st.Muted.Render(line))
	}
	tokenSummary := "tokens observed unknown"
	if total := run.Usage.TokenTotal(); total != nil {
		tokenSummary = fmt.Sprintf("tokens observed %d", *total)
	}
	metaParts := []string{
		"workspace " + redact.SanitizeLine(run.Workspace),
		"model " + orDash(redact.SanitizeLine(run.ExecutorModel)),
		"permissions " + orDash(redact.SanitizeLine(run.Permissions)),
		"git policy " + orDash(redact.SanitizeLine(runGitPolicy(run))),
	}
	var metaLines []string
	if w := m.w; w >= 100 {
		// Wide layouts have room to wrap metadata so workspace, model,
		// permissions, and Git policy all stay visible instead of clipping.
		metaLines, _ = packSegments(metaParts, width, 2)
	} else if metaCarriesCounts {
		// At 80 columns keep workspace, model, and inactive/total on one row,
		// clipping long values so every labelled count stays readable.
		pairW := max(16, width-3-strWidth(inactiveTotal))
		metaParts[0], metaParts[1] = fitNarrowMetaPair(metaParts[0], metaParts[1], pairW)
		metaLines = []string{clipPlain(metaParts[0]+" · "+metaParts[1]+" · "+inactiveTotal, width)}
	} else {
		// Narrow layouts keep both workspace and model labels on one row,
		// clipping each long value rather than dropping model entirely. Full
		// values remain reachable in Details.
		metaParts[0], metaParts[1] = fitNarrowMetaPair(metaParts[0], metaParts[1], width)
		metaLines, _ = packSegments(metaParts, width, 1)
	}
	for _, line := range metaLines {
		headerBlock = append(headerBlock, m.st.Muted.Render(line))
	}
	// Now/Next/blockers give the most important state in plain language,
	// derived only from observed agents, approval waits, and events.
	nowNext := m.dashboardNowNextLines(m.dashboardNow(run), m.dashboardNext(run), width)
	for _, line := range nowNext {
		headerBlock = append(headerBlock, clipANSI(line, width))
	}
	blockerLines := m.dashboardBlockerLines(m.dashboardBlockers(run, width), width)
	for _, line := range blockerLines {
		headerBlock = append(headerBlock, clipANSI(line, width))
	}
	// A single grouped operations overview distinguishes concurrent running,
	// waiting, and failed work with glyphs plus words (never color alone).
	// Short terminals keep the pinned Agents summary/timeline budget; the
	// per-agent tree and header counts still show concurrent work.
	if m.h > 20 {
		opsMaxLines := 2
		if m.w < 100 {
			opsMaxLines = 1
		}
		for _, line := range m.operationsSummaryLines(run, "operations", width, opsMaxLines) {
			headerBlock = append(headerBlock, clipANSI(line, width))
		}
	}
	if queueLines := m.queueStatusViewLines(width); len(queueLines) > 0 {
		queueStyle := m.st.Accent.Render
		if queueNeedsAttention(m.qState) {
			queueStyle = m.st.Warning.Render
		}
		for _, line := range queueLines {
			headerBlock = append(headerBlock, queueStyle(clipANSI(line, width)))
		}
	}
	if m.keepAwakeVisible() {
		line := m.keepAwakeStatusLine()
		style := m.st.Muted.Render
		if strings.Contains(line, "keep-awake active") {
			style = m.st.Accent.Render
		} else if strings.Contains(line, "off (") || strings.Contains(line, "unavailable") || strings.Contains(line, "failed") {
			style = m.st.Warning.Render
		}
		headerBlock = append(headerBlock, style(clipANSI(line, width)))
	}
	// Current task, current planned/observed step, and observed tokens stay on
	// one stable line right below the blockers so they are read first without
	// inventing progress.
	taskText := strings.TrimSpace(run.Task)
	if taskText == "" {
		if root := run.Agents[run.RootAgentID]; root != nil {
			taskText = strings.TrimSpace(root.Task)
		}
	}
	if taskText == "" {
		taskText = "none observed"
	}
	stepSummary := m.currentStepSummary(run)
	avail := width - strWidth(tokenSummary) - 16
	if avail < 16 {
		avail = 16
	}
	taskW := avail / 2
	if taskW < 8 {
		taskW = 8
	}
	stepW := avail - taskW
	if stepW < 8 {
		stepW = 8
	}
	taskSeg := clipPlain("task "+redact.SanitizeLine(taskText), 5+taskW)
	stepSeg := clipPlain(stepSummary, stepW)
	priorityLines, _ := packSegments([]string{taskSeg, stepSeg, tokenSummary}, width, 1)
	for _, l := range priorityLines {
		headerBlock = append(headerBlock, m.st.Muted.Render(l))
	}
	if run.Error != "" {
		for _, l := range wrapPlain("✕ "+redact.SanitizeLine(run.Error), width) {
			headerBlock = append(headerBlock, m.st.Danger.Render(l))
		}
	}
	m.filterZones = nil
	if m.eventFilterOpen {
		headerBlock, chooser := m.fitFilterChooser(headerBlock, width, false)
		m.agentZones = nil
		m.runTabZones = nil
		m.planZones = nil
		body := append([]string{}, headerBlock...)
		body = append(body, chooser...)
		return m.frame(body, "↑↓/1-5 move · enter apply · esc close · click a row")
	}
	mh := m.bodyHeight() - len(headerBlock)
	if mh < 3 {
		mh = 3
	}
	hints := "tab focus · ↑↓ select · enter drill · ←→ fold · f filter · / search · x failure · s summary · u follow up · d diff · r runs · esc"
	if active {
		hints = "u follow · tab focus · r runs · p payload · ctrl+c · esc detach · s summary · x failure · d diff · f filter · / search · ↑↓ select · enter drill · ←→ fold"
	} else if m.running {
		hints = "active " + redact.SanitizeLine(m.activeRun.ID) + " · ctrl+c · r runs · p payload · esc · s summary · x failure · f filter · / search · d diff · u follow · ↑↓ select · ←→ fold"
	}

	w := m.w
	if tab := m.effectiveRunTab(); tab != "activity" {
		m.agentZones = nil
		m.runTabZones = nil
		m.planZones = nil
		baseY := 2 + len(headerBlock)
		body := append([]string{}, headerBlock...)
		body = append(body, m.tabStripLine(w, baseY))
		content, planRows := m.runTabPanelLines(run, tab, w)
		panelH := m.bodyHeight() - len(headerBlock) - 2
		if panelH < 1 {
			panelH = 1
		}
		maxScroll := len(content) - panelH
		if maxScroll < 0 {
			maxScroll = 0
		}
		sc := m.runTabScrollValue(tab)
		if sc > maxScroll {
			sc = maxScroll
		}
		m.setRunTabScroll(tab, sc)
		start := sc
		end := min(len(content), start+panelH)
		note := ""
		if maxScroll > 0 {
			note = fmt.Sprintf("lines %d-%d of %d · ↑↓ pgup/pgdn", start+1, end, len(content))
		}
		body = append(body, m.runTabHeading(tab, note, w))
		for i := start; i < end; i++ {
			body = append(body, clipANSI(content[i], w))
		}
		for itemIdx, ln := range planRows {
			y := baseY + 2 + ln - start
			if y < baseY+2 || y >= baseY+2+panelH {
				continue
			}
			m.planZones = append(m.planZones, clickZone{Y0: y, Y1: y, X0: 0, X1: max(4, w-1), Kind: "plan", Index: itemIdx, ID: "plan"})
		}
		tabHints := "1-5 tabs · ↑↓ scroll · [ ] step · n current · f follow · c/C collapse · { } phase · esc back"
		return m.frame(body, tabHints)
	}
	if w >= 100 {
		leftW := runPaneWidth(w)
		rightW := w - leftW - 3
		if rightW < 30 {
			rightW = 30
		}
		leftAll := m.leftPaneLines(run, leftW, 2+len(headerBlock))
		left := leftAll
		if len(leftAll) > mh && mh > 1 {
			// Reserve the last pane row for an explicit summary scroll
			// indicator instead of hiding the tail with no feedback.
			contentH := mh - 1
			maxStart := len(leftAll) - contentH
			if m.revealSelAgent {
				m.narrowTopScroll = revealAgentScroll(m.agentZones, m.selAgent, 2+len(headerBlock), contentH, maxStart, m.narrowTopScroll)
				m.revealSelAgent = false
			}
			if m.narrowTopScroll < 0 {
				m.narrowTopScroll = 0
			}
			if m.narrowTopScroll > maxStart {
				m.narrowTopScroll = maxStart
			}
			start := m.narrowTopScroll
			summaryNote := fmt.Sprintf("summary %d-%d of %d · pgup/pgdown scroll", start+1, start+contentH, len(leftAll))
			left = append([]string(nil), leftAll[start:start+contentH]...)
			left = append(left, clipANSI(m.st.Subtle.Render(summaryNote), leftW))
			m.agentZones = clipZoneRows(m.agentZones, start, contentH, 2+len(headerBlock))
			m.runTabZones = clipZoneRows(m.runTabZones, start, contentH, 2+len(headerBlock))
			m.planZones = clipZoneRows(m.planZones, start, contentH, 2+len(headerBlock))
		} else {
			m.revealSelAgent = false
			if m.narrowTopScroll > 0 {
				m.narrowTopScroll = 0
			}
		}
		right := m.rightPaneLines(run, rightW, mh)
		body := make([]string, 0, len(headerBlock)+mh)
		for _, l := range headerBlock {
			body = append(body, clipANSI(l, w))
		}
		for i := 0; i < mh; i++ {
			l := ""
			if i < len(left) {
				l = left[i]
			}
			r := ""
			if i < len(right) {
				r = right[i]
			}
			body = append(body, padANSI(l, leftW)+m.st.Subtle.Render(" │ ")+padANSI(r, rightW))
		}
		return m.frame(body, hints)
	}

	// Narrow layout: pinned tab strip/summary block then timeline window.
	body := append([]string{}, headerBlock...)
	m.agentZones = nil
	baseY := 2 + len(headerBlock)
	allTop := m.narrowSummaryLines(w, baseY)
	tabStrip := ""
	if len(allTop) > 0 {
		tabStrip = allTop[0]
		allTop = allTop[1:]
	} else {
		tabStrip = m.tabStripLine(w, baseY)
	}
	top := append([]string{}, allTop...)
	budget := m.bodyHeight() - len(headerBlock)
	if budget < 3 {
		budget = 3
	}
	// The pinned tab strip, timeline header, and at least one timeline event
	// row keep their space; the Agents summary scrolls in the remainder.
	maxTop := budget - 3
	if maxTop < 1 {
		maxTop = 1
	}
	summaryNote := ""
	if len(top) > maxTop {
		maxStart := len(top) - maxTop
		if m.revealSelAgent {
			m.narrowTopScroll = revealAgentScroll(m.agentZones, m.selAgent, baseY+1, maxTop, maxStart, m.narrowTopScroll)
			m.revealSelAgent = false
		}
		if m.narrowTopScroll < 0 {
			m.narrowTopScroll = 0
		}
		if m.narrowTopScroll > maxStart {
			m.narrowTopScroll = maxStart
		}
		start := m.narrowTopScroll
		m.narrowTopScroll = start
		moreBelow := len(top) - (start + maxTop)
		top = append([]string(nil), top[start:start+maxTop]...)
		m.agentZones = clipZoneRows(m.agentZones, start, maxTop, baseY+1)
		m.planZones = clipZoneRows(m.planZones, start, maxTop, baseY+1)
		switch {
		case start > 0 && moreBelow > 0:
			summaryNote = fmt.Sprintf("Agents ↑pgup ↓%d pgdown", moreBelow)
		case moreBelow > 0:
			summaryNote = fmt.Sprintf("Agents ↓%d pgdown", moreBelow)
		case start > 0:
			summaryNote = "Agents ↑pgup"
		}
	} else {
		m.revealSelAgent = false
		if m.narrowTopScroll > 0 {
			m.narrowTopScroll = 0
		}
	}
	if summaryNote != "" {
		// Rebuild the tab strip with the scroll note so its click zones stay
		// registered exactly once while the note remains visible while pinned.
		m.runTabZones = nil
		tabStrip = m.tabStripLineWithNote(w, baseY, summaryNote)
	}
	body = append(body, tabStrip)
	body = append(body, top...)
	timelineHeader := m.timelineHeaderLines(w)
	body = append(body, timelineHeader...)
	remaining := m.bodyHeight() - len(body)
	if remaining < 1 {
		remaining = 1
	}
	events := m.timelineEvents()
	lines := m.eventLinesNarrow(events, w)
	if len(lines) == 0 {
		body = append(body, m.st.Muted.Render("  No events match this filter yet."))
	} else {
		win, off := viewport(lines, m.timelineScrollOrBottom(len(lines), remaining), remaining)
		m.timelineScroll = off
		body = append(body, win...)
	}
	return m.frame(body, hints)
}

func (m *Model) timelineScrollOrBottom(total, height int) int {
	maxScroll := total - height
	if maxScroll < 0 {
		maxScroll = 0
	}
	if m.timelineScroll < 0 || m.timelineScroll > maxScroll {
		return maxScroll
	}
	return m.timelineScroll
}

func (m *Model) eventLinesNarrow(events []event.Event, width int) []string {
	// Wrap decoded event text to the available width for narrow terminals.
	var out []string
	start := time.Time{}
	if m.run != nil {
		start = m.run.StartedAt
		if start.IsZero() {
			start = m.run.CreatedAt
		}
	}
	for i := 0; i < len(events); i++ {
		e := events[i]
		repeats := 1
		key := eventRepeatKey(e)
		for i+1 < len(events) && eventRepeatKey(events[i+1]) == key {
			repeats++
			i++
		}
		glyph, label, kind := eventStyleKey(e)
		offset := ""
		if !start.IsZero() && !e.Time.IsZero() {
			offset = fmt.Sprintf("+%s", shortDur(e.Time.Sub(start)))
		}
		text := redact.SanitizeLine(e.Text)
		if text == "" {
			text = string(e.Type)
		}
		if repeats > 1 {
			text += fmt.Sprintf(" ×%d", repeats)
		}
		agent := ""
		if m.selAgent == "" && m.run != nil && e.AgentID != "" && e.AgentID != m.run.RootAgentID {
			agent = m.shortAgentName(e.AgentID) + " "
		}
		prefix := fmt.Sprintf("%s %-9s %6s %s", glyph, label, offset, agent)
		bodyW := max(1, width-strWidth(prefix))
		wrapped := wrapPlain(text, bodyW)
		first := prefix + wrapped[0]
		style := m.st.Text
		gStyle := m.st.Muted
		switch kind {
		case "success":
			gStyle = m.st.Success
		case "danger":
			gStyle = m.st.Danger
		case "warning":
			gStyle = m.st.Warning
		case "accent":
			gStyle = m.st.Accent
		}
		out = append(out, gStyle.Render(glyph)+first[len(glyph):])
		for _, l := range wrapped[1:] {
			out = append(out, strings.Repeat(" ", strWidth(prefix))+style.Render(l))
		}
	}
	return out
}

func (m *Model) leftPaneLines(run *state.Run, width, baseY int) []string {
	m.agentZones = nil
	lines := m.agentSectionLinesAt(width, baseY)
	lines = append(lines, "")
	lines = append(lines, m.evidenceLines(width)...)
	return lines
}

func (m *Model) rightPaneLines(run *state.Run, width, height int) []string {
	var out []string
	var a *state.Agent
	if m.selAgent != "" {
		a = run.Agents[m.selAgent]
	}
	if a != nil {
		out = append(out, m.agentDetailLines(a, width)...)
	} else {
		out = append(out, clipANSI(m.st.Heading.Render("ALL AGENTS · parent + child activity"), width))
		active := len(run.ActiveAgents())
		out = append(out, clipANSI(m.st.Muted.Render(fmt.Sprintf("Observed active: %d · root: %s", active, m.shortAgentName(run.RootAgentID))), width))
	}
	out = append(out, m.timelineHeaderLines(width)...)
	remaining := height - len(out)
	if remaining < 1 {
		remaining = 1
	}
	lines := m.eventLinesAt(m.timelineEvents(), false, width)
	if len(lines) == 0 {
		lines = []string{m.st.Muted.Render(clipPlain("No events match yet.", width))}
	}
	win, off := viewport(lines, m.timelineScrollOrBottom(len(lines), remaining), remaining)
	m.timelineScroll = off
	for _, l := range win {
		out = append(out, clipANSI(l, width))
	}
	return out
}

func quoteSearch(q string) string {
	q = redact.SanitizeLine(strings.TrimSpace(q))
	if len(q) > 24 {
		q = q[:24] + "…"
	}
	return "\"" + q + "\""
}

// runPhase reports the observed lifecycle phase without inventing progress.
func (m *Model) runPhase(run *state.Run) string {
	if run == nil {
		return "unknown"
	}
	if m.isActiveRun(run) {
		if len(run.OpenApprovalWaits()) > 0 {
			return "waiting for approval"
		}
		if m.pendingResult != nil {
			return "finishing"
		}
		return "executing"
	}
	switch run.Status {
	case state.StatusRunning:
		return "stale · not attached"
	case state.StatusCompleted:
		return "completed"
	case state.StatusFailed:
		return "failed"
	case state.StatusCancelled:
		return "cancelled"
	case state.StatusInterrupted:
		return "interrupted"
	case state.StatusIncomplete:
		return "incomplete"
	case state.StatusReady, state.StatusApproved:
		return string(run.Status)
	}
	if run.Status == "" {
		return "unknown"
	}
	return string(run.Status)
}

func (m *Model) openRunSearch(ret Mode) {
	m.closeFilterChoosers()
	m.searchReturn = ret
	if ret == ModeAgentDrill {
		m.searchBuf = m.drillQuery
	} else {
		m.searchBuf = m.eventQuery
	}
	m.mode = ModeRunSearch
	m.errMsg = ""
}

func (m *Model) updateRunSearch(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = m.searchReturn
		if m.mode == "" {
			m.mode = ModeRunning
		}
		return m, nil
	case "enter":
		q := strings.TrimSpace(redact.SanitizeLine(m.searchBuf))
		label := "Timeline search"
		if m.searchReturn == ModeAgentDrill {
			m.drillQuery = q
			m.drillScroll = 0
			label = "Agent search"
		} else {
			m.eventQuery = q
			m.timelineScroll = -1
		}
		m.mode = m.searchReturn
		if m.mode == "" {
			m.mode = ModeRunning
		}
		if q == "" {
			return m, m.setStatus(label + " cleared")
		}
		return m, m.setStatus(label + ": " + q)
	case "backspace", "ctrl+h":
		r := []rune(m.searchBuf)
		if len(r) > 0 {
			m.searchBuf = string(r[:len(r)-1])
		}
	case "ctrl+u":
		m.searchBuf = ""
	case "ctrl+w":
		r := []rune(m.searchBuf)
		for len(r) > 0 && r[len(r)-1] == ' ' {
			r = r[:len(r)-1]
		}
		for len(r) > 0 && r[len(r)-1] != ' ' {
			r = r[:len(r)-1]
		}
		m.searchBuf = string(r)
	default:
		if msg.Type == tea.KeySpace {
			m.searchBuf += " "
		} else if msg.Type == tea.KeyRunes && len(msg.Runes) > 0 {
			m.searchBuf += string(msg.Runes)
		}
	}
	return m, nil
}

func (m *Model) viewRunSearch() string {
	back := "timeline"
	current := m.eventQuery
	if m.searchReturn == ModeAgentDrill {
		back = "agent drill-down"
		current = m.drillQuery
	}
	body := []string{m.st.Title.Render("Search observed events")}
	for _, l := range wrapPlain("Filter matches event text, tool/name, status, type, and agent labels. Enter apply · Esc cancel.", max(10, m.w)) {
		body = append(body, m.st.Muted.Render(l))
	}
	body = append(body,
		"",
		m.st.Accent.Render("⌕ ")+m.st.Text.Render(m.searchBuf)+m.st.Cursor.Render(" "),
		"",
	)
	for _, l := range wrapPlain("Current search: "+orDash(current)+" · returns to "+back, max(10, m.w)) {
		body = append(body, m.st.Subtle.Render(l))
	}
	return m.frame(body, "type to search · enter apply · ctrl+u clear · esc cancel")
}

func isFailureEvent(e event.Event) bool {
	switch e.Type {
	case event.ToolFailed:
		return !event.IsObservableNonFailure(e)
	case event.Error, event.RunFailed:
		return true
	case event.TestResult:
		return strings.Contains(strings.ToLower(e.Status), "fail")
	case event.AgentCompleted:
		return strings.EqualFold(e.Status, "failed") || strings.EqualFold(e.Status, "error")
	case event.PermissionAsked:
		return e.Status == "auto-rejected" || e.Status == "denied"
	}
	return false
}

func (m *Model) failureAgentIDs() map[string]bool {
	out := map[string]bool{}
	if m.run == nil {
		return out
	}
	for _, a := range m.run.Agents {
		if a.Status == state.AgentFailed {
			out[a.ID] = true
		}
	}
	for _, e := range m.run.Events {
		if !isFailureEvent(e) || e.AgentID == "" {
			continue
		}
		if _, ok := m.run.Agents[e.AgentID]; ok {
			out[e.AgentID] = true
		}
	}
	return out
}

// jumpToFailure selects the next failing agent (cycling) and shows error
// events scoped to it. It reports clearly when no failure was observed.
func (m *Model) jumpToFailure() tea.Cmd {
	if m.run == nil {
		return m.setStatus("No run loaded")
	}
	failed := m.failureAgentIDs()
	if len(failed) == 0 {
		return m.setStatus("No failures observed in this run")
	}
	rows := m.agentRows()
	start := 0
	if m.selAgent != "" {
		for i, a := range rows {
			if a.ID == m.selAgent {
				start = i + 1
				break
			}
		}
	}
	var target *state.Agent
	for i := 0; i < len(rows); i++ {
		a := rows[(start+i)%len(rows)]
		if failed[a.ID] {
			target = a
			break
		}
	}
	if target == nil {
		return m.setStatus("No failures observed in this run")
	}
	m.selAgent = target.ID
	m.revealSelAgent = true
	m.followSelAgent = true
	m.agentIdx = 0
	for i, a := range rows {
		if a.ID == target.ID {
			m.agentIdx = i + 1
			break
		}
	}
	m.eventFilter = "errors"
	m.eventFilterIdx = eventFilterOptionIndex("errors")
	m.eventFilterOpen = false
	m.filterZones = nil
	m.eventQuery = ""
	m.timelineScroll = 0
	m.activityFocus = 1
	return m.setStatus("Jumped to failure: " + target.Name + " · error events scoped")
}

func (m *Model) jumpDrillFailure(agents []*state.Agent) tea.Cmd {
	failed := m.failureAgentIDs()
	if len(failed) == 0 {
		return m.setStatus("No failures observed in this run")
	}
	if len(agents) == 0 {
		return nil
	}
	start := m.drillAgentIdx + 1
	for i := 0; i < len(agents); i++ {
		idx := (start + i) % len(agents)
		if a := agents[idx]; failed[a.ID] {
			m.drillAgentIdx = idx
			m.drillFilter = "errors"
			m.drillFilterIdx = eventFilterOptionIndex("errors")
			m.drillFilterOpen = false
			m.filterZones = nil
			m.drillQuery = ""
			m.drillScroll = 0
			return m.setStatus("Jumped to failure: " + a.Name + " · error events scoped")
		}
	}
	return m.setStatus("No failures observed in this run")
}

// runBlockerSummary summarizes observed blockers for the stable run header.
func (m *Model) runBlockerSummary(run *state.Run) string {
	if run == nil {
		return "none observed"
	}
	var parts []string
	if n := len(run.OpenApprovalWaits()); n > 0 {
		parts = append(parts, fmt.Sprintf("%d approval wait", n))
	}
	waiting, failed := 0, 0
	for _, a := range run.AgentList() {
		switch a.Status {
		case state.AgentWaiting:
			waiting++
		case state.AgentFailed:
			failed++
		}
	}
	if waiting > 0 {
		parts = append(parts, fmt.Sprintf("%d waiting", waiting))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	if run.PermissionDenied {
		parts = append(parts, "permission auto-rejected")
	}
	if run.GitEvidenceError != "" {
		parts = append(parts, "Git evidence error")
	}
	if run.Error != "" {
		parts = append(parts, "run error")
	}
	if len(parts) == 0 {
		return "none observed"
	}
	return strings.Join(parts, " · ")
}

func mapRunStatus(s string) string {
	switch state.Status(s) {
	case state.StatusCompleted:
		return "done"
	case state.StatusRunning:
		return "active"
	case state.StatusFailed:
		return "failed"
	case state.StatusCancelled, state.StatusInterrupted:
		return "inactive"
	case state.StatusIncomplete:
		return "incomplete"
	case state.StatusReady, state.StatusApproved:
		return "ready"
	}
	return "unknown"
}

// ---- Model / agent pickers ----

func (m *Model) openModelPicker(returnMod Mode) {
	m.pickerReturn = returnMod
	if m.pickerReturn == "" {
		m.pickerReturn = ModeHome
	}
	// The search text persists across refreshes and picker reopenings so a
	// discovered model list can be narrowed once and kept while working.
	if m.modelIdx >= len(m.filteredModels()) {
		m.modelIdx = max(0, len(m.filteredModels())-1)
	}
	m.modelsErr = ""
	m.modelsLoading = len(m.models) == 0
	m.mode = ModeModels
	m.errMsg = ""
}

func (m *Model) discoverModelsCmd() tea.Cmd {
	m.modelsReq++
	reqID := m.modelsReq
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		models, err := executor.DiscoverModels(ctx)
		return modelsDoneMsg{models: models, err: err, reqID: reqID}
	}
}

func (m *Model) filteredModels() []executor.Model {
	q := strings.ToLower(strings.TrimSpace(m.modelFilter))
	var out []executor.Model
	for _, mo := range m.models {
		if m.modelFavOnly && !m.svc.Settings.IsFavorite(mo.ID) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(mo.ID), q) {
			continue
		}
		out = append(out, mo)
	}
	return out
}

func (m *Model) updateModels(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	list := m.filteredModels()
	switch msg.String() {
	case "esc":
		m.mode = m.pickerReturn
	case "up", "ctrl+p":
		if m.modelIdx > 0 {
			m.modelIdx--
		}
	case "down", "ctrl+n":
		if m.modelIdx < len(list)-1 {
			m.modelIdx++
		}
	case "home":
		m.modelIdx = 0
	case "end":
		if len(list) > 0 {
			m.modelIdx = len(list) - 1
		}
	case "pgup":
		m.modelIdx -= 8
		if m.modelIdx < 0 {
			m.modelIdx = 0
		}
	case "pgdown":
		m.modelIdx += 8
		if len(list) > 0 && m.modelIdx >= len(list) {
			m.modelIdx = len(list) - 1
		}
	case "enter":
		return m.chooseModel(list)
	case "ctrl+f":
		if len(list) > 0 {
			if m.modelIdx >= len(list) {
				m.modelIdx = len(list) - 1
			}
			if err := m.toggleModelFavorite(list[m.modelIdx].ID); err != nil {
				return m, m.setError("save favorite: " + err.Error())
			}
		}
	case "ctrl+t":
		m.modelFavOnly = !m.modelFavOnly
		m.modelIdx = 0
	case "ctrl+r":
		m.modelsLoading = true
		m.modelsErr = ""
		return m, m.discoverModelsCmd()
	case "backspace", "ctrl+h":
		r := []rune(m.modelFilter)
		if len(r) > 0 {
			m.modelFilter = string(r[:len(r)-1])
			m.modelIdx = 0
		}
	case "ctrl+u":
		m.modelFilter = ""
		m.modelIdx = 0
	default:
		if msg.Type == tea.KeySpace {
			m.modelFilter += " "
			m.modelIdx = 0
		} else if msg.Type == tea.KeyRunes && len(msg.Runes) > 0 {
			m.modelFilter += string(msg.Runes)
			m.modelIdx = 0
		}
	}
	if len(list) == 0 {
		m.modelIdx = 0
	} else if m.modelIdx >= len(list) {
		m.modelIdx = len(list) - 1
	}
	return m, nil
}

func (m *Model) chooseModel(list []executor.Model) (tea.Model, tea.Cmd) {
	if len(list) == 0 {
		return m, nil
	}
	if m.modelIdx < 0 {
		m.modelIdx = 0
	}
	if m.modelIdx >= len(list) {
		m.modelIdx = len(list) - 1
	}
	chosen := list[m.modelIdx]
	if m.pickerReturn == ModeSettings {
		if err := m.applySetting("executor_model", chosen.ID); err != nil {
			return m, m.setError(err.Error())
		}
		m.mode = ModeSettings
		return m, m.setStatus("Destination model: " + chosen.ID)
	}
	if err := m.applyGlobalSetting("executor_model", chosen.ID); err != nil {
		return m, m.setError("save model: " + err.Error())
	}
	m.model = chosen.ID
	if m.run != nil && m.pendingResume == nil {
		m.run.ExecutorModel = chosen.ID
		m.run.Provider = chosen.Provider
	}
	if m.pickerReturn == ModeApproval {
		m.invalidateApproval("destination model changed")
		if m.pendingResume != nil && m.steerFollowUp != "" {
			m.syncSteeringContinuation()
			m.prompt = m.executionPrompt()
		}
	}
	m.mode = m.pickerReturn
	return m, m.setStatus("Destination model: " + chosen.ID)
}

func (m *Model) toggleModelFavorite(id string) error {
	g := m.svc.Global
	added := g.ToggleFavorite(id)
	if err := m.svc.SaveGlobal(g); err != nil {
		return err
	}
	m.svc.Global = g
	if added {
		m.status = "★ Favorite added: " + id
	} else {
		m.status = "Favorite removed: " + id
	}
	return nil
}

func (m *Model) viewModels() string {
	body := []string{m.st.Title.Render("Choose the destination OpenCode model")}
	if m.modelFilter == "" {
		body = append(body, m.st.Muted.Render("⌕ ")+m.st.Subtle.Render("type to search provider or model ID…"))
	} else {
		body = append(body, m.st.Accent.Render("⌕ ")+m.st.Text.Render(m.modelFilter))
	}
	currentModel := m.model
	if m.pickerReturn == ModeSettings {
		currentModel = m.currentRawValue("executor_model")
	}
	body = append(body, clipANSI(m.st.Muted.Render("Current ")+m.st.Text.Render(clipPlain(orDash(currentModel), max(8, m.w-34)))+m.st.Subtle.Render(" · Default: (none)"), max(10, m.w)))
	meta := fmt.Sprintf("%d discovered · filter %q · favorites only %s", len(m.models), m.modelFilter, onOff(m.modelFavOnly))
	if m.modelsLoading {
		meta += " · refreshing…"
	}
	body = append(body, m.st.Muted.Render(clipPlain(meta, max(10, m.w-2))))
	if m.modelsErr != "" && len(m.models) > 0 {
		body = append(body, clipANSI(m.st.Warning.Render("▲ refresh failed: "+clipPlain(redact.SanitizeLine(m.modelsErr), max(10, m.w-22)))+m.st.Muted.Render(" · ctrl+r retry"), max(10, m.w)))
	}
	body = append(body, "")
	list := m.filteredModels()
	m.modelZones = nil
	switch {
	case m.modelsLoading && len(m.models) == 0:
		body = append(body, m.st.Muted.Render("Discovering models via `opencode models`…"))
	case m.modelsErr != "" && len(m.models) == 0:
		body = append(body, m.st.Danger.Render("✕ "+clipPlain(m.modelsErr, max(10, m.w-2))))
		body = append(body, m.st.Muted.Render("Ensure `opencode` is installed, on PATH, and a provider is configured (`opencode auth login`)."))
		body = append(body, m.st.Muted.Render("Press ctrl+r to retry · esc back"))
	case len(list) == 0:
		if strings.TrimSpace(m.modelFilter) == "" && !m.modelFavOnly {
			body = append(body, m.st.Muted.Render("No models discovered yet. Press ctrl+r to refresh or configure an OpenCode provider."))
		} else {
			body = append(body, m.st.Muted.Render("No models match this search/filter."))
		}
	default:
		if m.modelIdx < 0 {
			m.modelIdx = 0
		}
		if m.modelIdx >= len(list) {
			m.modelIdx = len(list) - 1
		}
		selected := list[m.modelIdx]
		// Reserve space for the full selected ID detail so long multi-slash IDs
		// and variants stay readable without an ellipsis at any terminal width.
		detail := m.modelDetailLines(selected)
		avail := m.bodyHeight() - len(body) - len(detail) - 1
		if avail < 1 {
			avail = 1
		}
		start := 0
		if m.modelIdx >= avail {
			start = m.modelIdx - avail + 1
		}
		if start > len(list)-avail {
			start = max(0, len(list)-avail)
		}
		for i := start; i < len(list) && i < start+avail; i++ {
			mo := list[i]
			star := " "
			if m.svc.Settings.IsFavorite(mo.ID) {
				star = "★"
			}
			sel := "  "
			if i == m.modelIdx {
				sel = "▸ "
			}
			rowY := 2 + len(body)
			idLabel := clipPlain(mo.ID, max(10, m.w-16))
			if i == m.modelIdx {
				body = append(body, m.st.Selected.Render(clipPlain(sel+star+" "+idLabel, max(10, m.w-14)))+" "+m.st.Subtle.Render("["+mo.Provider+"]"))
			} else {
				body = append(body, m.st.Text.Render(clipPlain(sel+star+" "+idLabel, max(10, m.w-14)))+" "+m.st.Subtle.Render("["+mo.Provider+"]"))
			}
			m.modelZones = append(m.modelZones,
				clickZone{Y0: rowY, Y1: rowY, X0: 2, X1: 2, Kind: "model-star", Index: i, ID: mo.ID},
				clickZone{Y0: rowY, Y1: rowY, X0: 0, X1: max(4, m.w), Kind: "model", Index: i},
			)
		}
		body = append(body, "")
		body = append(body, detail...)
	}
	hints := "filter · ↑↓ select · enter choose · ctrl+r refresh · ctrl+f ★ · ctrl+t fav · ctrl+u clear · esc back"
	return m.frame(body, hints)
}

// modelDetailLines shows the complete selected model ID and its parsed parts
// so multi-slash IDs and variants are never hidden by list clipping.
func (m *Model) modelDetailLines(mo executor.Model) []string {
	width := max(10, m.w-2)
	lines := []string{}
	for i, l := range wrapPlain("Full ID: "+mo.ID, width) {
		if i == 0 {
			lines = append(lines, m.st.Muted.Render("Full ID: ")+m.st.Text.Render(strings.TrimPrefix(l, "Full ID: ")))
		} else {
			lines = append(lines, m.st.Text.Render(l))
		}
	}
	meta := "provider " + orDash(mo.Provider)
	if mo.Name != "" && mo.Name != mo.ID {
		meta += " · name " + mo.Name
	}
	if mo.Variant != "" {
		meta += " · variant " + mo.Variant
	}
	for _, l := range wrapPlain(meta, width) {
		lines = append(lines, m.st.Subtle.Render(l))
	}
	return lines
}

func (m *Model) openAgentPicker(returnMod Mode) {
	m.pickerReturn = returnMod
	if m.pickerReturn == "" {
		m.pickerReturn = ModeHome
	}
	rows := m.agentPickRows()
	m.agentPickIdx = 0
	for i, r := range rows {
		if r.ID == m.agent && (r.ID != "" || m.agent == "") && (i > 0 || m.agent == settings.AgentAuto) {
			m.agentPickIdx = i
			break
		}
	}
	if m.agentPickIdx >= len(rows) {
		m.agentPickIdx = max(0, len(rows)-1)
	}
	m.agentsErr = ""
	m.agentsLoading = len(m.agents) == 0
	m.mode = ModeAgents
	m.errMsg = ""
}

func (m *Model) discoverAgentsCmd() tea.Cmd {
	m.agentsReq++
	reqID := m.agentsReq
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		agents, err := executor.DiscoverAgents(ctx)
		return agentsDoneMsg{agents: agents, err: err, reqID: reqID}
	}
}

type agentPickRow struct {
	ID          string
	Name        string
	Description string
	Mode        string
}

func (m *Model) agentPickRows() []agentPickRow {
	rows := []agentPickRow{
		{ID: settings.AgentAuto, Name: "Auto (capability routing)", Description: "Choose from fresh OpenCode agent discovery; falls back/asks when stale or missing"},
		{ID: "", Name: "(default primary)", Description: "Manual: pass no --agent override"},
	}
	q := strings.ToLower(strings.TrimSpace(m.agentFilterStr))
	for _, a := range m.agents {
		if q != "" && !strings.Contains(strings.ToLower(a.ID+" "+a.Name+" "+a.Description), q) {
			continue
		}
		rows = append(rows, agentPickRow{ID: a.ID, Name: a.Name, Description: a.Description, Mode: a.Mode})
	}
	return rows
}

func (m *Model) updateAgents(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	rows := m.agentPickRows()
	switch msg.String() {
	case "esc":
		m.mode = m.pickerReturn
	case "up", "ctrl+p":
		if m.agentPickIdx > 0 {
			m.agentPickIdx--
		}
	case "down", "ctrl+n":
		if m.agentPickIdx < len(rows)-1 {
			m.agentPickIdx++
		}
	case "home":
		m.agentPickIdx = 0
	case "end":
		if len(rows) > 0 {
			m.agentPickIdx = len(rows) - 1
		}
	case "pgup":
		m.agentPickIdx -= 8
		if m.agentPickIdx < 0 {
			m.agentPickIdx = 0
		}
	case "pgdown":
		m.agentPickIdx += 8
		if len(rows) > 0 && m.agentPickIdx >= len(rows) {
			m.agentPickIdx = len(rows) - 1
		}
	case "enter":
		return m.chooseAgent(rows)
	case "ctrl+r":
		m.agentsLoading = true
		m.agentsErr = ""
		return m, m.discoverAgentsCmd()
	case "backspace", "ctrl+h":
		r := []rune(m.agentFilterStr)
		if len(r) > 0 {
			m.agentFilterStr = string(r[:len(r)-1])
			m.agentPickIdx = 0
		}
	case "ctrl+u":
		m.agentFilterStr = ""
		m.agentPickIdx = 0
	default:
		if msg.Type == tea.KeySpace {
			m.agentFilterStr += " "
			m.agentPickIdx = 0
		} else if msg.Type == tea.KeyRunes && len(msg.Runes) > 0 {
			m.agentFilterStr += string(msg.Runes)
			m.agentPickIdx = 0
		}
	}
	if len(rows) > 0 && m.agentPickIdx >= len(rows) {
		m.agentPickIdx = len(rows) - 1
	}
	return m, nil
}

func (m *Model) chooseAgent(rows []agentPickRow) (tea.Model, tea.Cmd) {
	if len(rows) == 0 {
		return m, nil
	}
	if m.agentPickIdx < 0 {
		m.agentPickIdx = 0
	}
	if m.agentPickIdx >= len(rows) {
		m.agentPickIdx = len(rows) - 1
	}
	chosen := rows[m.agentPickIdx]
	label := chosen.ID
	if label == "" {
		label = "(default primary)"
	}
	if m.pickerReturn == ModeSettings {
		if err := m.applySetting("executor_agent", chosen.ID); err != nil {
			return m, m.setError(err.Error())
		}
		m.mode = ModeSettings
		return m, m.setStatus("Executor agent: " + label)
	}
	if err := m.applyGlobalSetting("executor_agent", chosen.ID); err != nil {
		return m, m.setError("save agent: " + err.Error())
	}
	m.agent = chosen.ID
	if m.pickerReturn == ModeApproval {
		m.invalidateApproval("executor agent changed")
	}
	m.mode = m.pickerReturn
	return m, m.setStatus("Executor agent: " + label)
}

func (m *Model) viewAgents() string {
	body := []string{m.st.Title.Render("Choose the OpenCode agent")}
	if m.agentFilterStr == "" {
		body = append(body, m.st.Muted.Render("⌕ ")+m.st.Subtle.Render("type to filter agents…"))
	} else {
		body = append(body, m.st.Accent.Render("⌕ ")+m.st.Text.Render(m.agentFilterStr))
	}
	currentAgent := m.agent
	if m.pickerReturn == ModeSettings {
		currentAgent = m.currentRawValue("executor_agent")
	}
	meta := fmt.Sprintf("%d discovered · current %s · default %s", len(m.agents), orDash(currentAgent), settings.AgentAuto)
	if m.agentsLoading {
		meta += " · refreshing…"
	}
	body = append(body, m.st.Muted.Render(meta))
	if m.agentsErr != "" && len(m.agents) > 0 {
		body = append(body, clipANSI(m.st.Warning.Render("▲ refresh failed: "+clipPlain(redact.SanitizeLine(m.agentsErr), max(10, m.w-22)))+m.st.Muted.Render(" · ctrl+r retry"), max(10, m.w)))
	}
	body = append(body, "")
	rows := m.agentPickRows()
	m.agentPickZones = nil
	switch {
	case m.agentsLoading && len(m.agents) == 0:
		body = append(body, m.st.Muted.Render("Discovering agents via `opencode debug agents`…"))
	case m.agentsErr != "" && len(m.agents) == 0:
		body = append(body, m.st.Danger.Render("✕ "+clipPlain(m.agentsErr, max(10, m.w-2))))
		body = append(body, m.st.Muted.Render("Verify `opencode` is installed; press ctrl+r to retry."))
	case len(rows) == 0:
		body = append(body, m.st.Muted.Render("No agents match this filter."))
	default:
		discoveredShown := len(rows) - 2
		if discoveredShown <= 0 {
			if strings.TrimSpace(m.agentFilterStr) != "" {
				body = append(body, m.st.Muted.Render("No discovered agents match this filter. Auto and default remain selectable."))
			} else {
				body = append(body, m.st.Muted.Render("No OpenCode agents discovered yet. Auto and default remain selectable; press ctrl+r to refresh."))
			}
		}
		avail := m.bodyHeight() - len(body)
		if avail < 1 {
			avail = 1
		}
		if m.agentPickIdx < 0 {
			m.agentPickIdx = 0
		}
		if m.agentPickIdx >= len(rows) {
			m.agentPickIdx = len(rows) - 1
		}
		start := 0
		if m.agentPickIdx >= avail {
			start = m.agentPickIdx - avail + 1
		}
		for i := start; i < len(rows) && i < start+avail; i++ {
			r := rows[i]
			sel := "  "
			if i == m.agentPickIdx {
				sel = "▸ "
			}
			name := r.Name
			if r.ID != "" && r.ID != r.Name {
				name += " (" + r.ID + ")"
			}
			switch {
			case r.ID == currentAgent:
				name += " · current"
			case r.ID == settings.AgentAuto:
				name += " · default"
			}
			rowY := 2 + len(body)
			line := clipPlain(sel+name, max(10, m.w-16))
			meta := r.Description
			if r.Mode != "" {
				meta = r.Mode + " · " + meta
			}
			if i == m.agentPickIdx {
				body = append(body, m.st.Selected.Render(line)+" "+m.st.Subtle.Render(clipPlain(meta, max(4, m.w-strWidth(line)-2))))
			} else {
				body = append(body, m.st.Text.Render(line)+" "+m.st.Subtle.Render(clipPlain(meta, max(4, m.w-strWidth(line)-2))))
			}
			m.agentPickZones = append(m.agentPickZones, clickZone{Y0: rowY, Y1: rowY, X0: 0, X1: max(4, m.w), Kind: "agent-pick", Index: i})
		}
	}
	hints := "filter · ↑↓ select · enter choose · ctrl+r refresh · ctrl+u clear · esc back"
	return m.frame(body, hints)
}

// ---- Agent drill-down ----

func (m *Model) drillAgents() []*state.Agent {
	// Use the same deterministic order as the Agents tree so entering
	// drill-down keeps the currently selected agent in focus.
	return m.agentRows()
}

func (m *Model) updateAgentDrill(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.drillFilterOpen {
		return m.updateFilterChooser(key, true)
	}
	m.closeFilterChoosers()
	agents := m.drillAgents()
	switch key {
	case "esc", "q":
		m.mode = ModeRunning
	case "up", "k":
		if m.drillAgentIdx > 0 {
			m.drillAgentIdx--
			m.drillScroll = 0
		}
	case "down", "j":
		if m.drillAgentIdx < len(agents)-1 {
			m.drillAgentIdx++
			m.drillScroll = 0
		}
	case "home":
		m.drillAgentIdx = 0
		m.drillScroll = 0
	case "end":
		if len(agents) > 0 {
			m.drillAgentIdx = len(agents) - 1
			m.drillScroll = 0
		}
	case "f":
		m.openDrillFilterChooser()
		return m, nil
	case "/":
		m.openRunSearch(ModeAgentDrill)
		return m, nil
	case "x":
		return m, m.jumpDrillFailure(agents)
	case "pgup":
		m.drillScroll -= 6
		if m.drillScroll < 0 {
			m.drillScroll = 0
		}
	case "pgdown", " ":
		m.drillScroll += 6
	}
	if m.drillAgentIdx >= len(agents) {
		m.drillAgentIdx = max(0, len(agents)-1)
	}
	return m, nil
}

// agentDrillDetailLines renders the focused agent's observed fields. On short
// terminals it omits zero-valued metrics so the scoped event list stays
// visible instead of being clipped below the fold.
func (m *Model) agentDrillDetailLines(a *state.Agent, width int, compact bool) []string {
	if !compact {
		return m.agentDetailLines(a, width)
	}
	if a == nil {
		return nil
	}
	var out []string
	status := redact.SanitizeLine(string(a.Status))
	if status == "" {
		status = "unknown"
	}
	role := redact.SanitizeLine(a.Role)
	if role == "" {
		role = "agent"
	}
	out = append(out, clipANSI(m.st.Title.Render(clipPlain(redact.SanitizeLine(a.Name), max(8, width-12)))+" "+m.st.Muted.Render("("+role+")"), width))
	out = append(out, clipANSI(m.st.Muted.Render("ID ")+m.st.Text.Render(clipPlain(redact.SanitizeLine(a.ID), max(8, width-4)))+"  "+m.styledStatus(status), width))
	if a.Task != "" {
		out = append(out, clipANSI(m.st.Muted.Render("Task ")+m.st.Text.Render(clipPlain(redact.SanitizeLine(a.Task), max(8, width-6))), width))
	}
	if path := m.agentPath(a); path != "" {
		out = append(out, clipANSI(m.st.Muted.Render("Path ")+m.st.Text.Render(clipPlain(path, max(8, width-6))), width))
	} else if a.ParentID != "" {
		parent := redact.SanitizeLine(a.ParentID)
		if p, ok := m.run.Agents[a.ParentID]; ok && p != nil {
			parent = redact.SanitizeLine(p.Name) + " (" + redact.SanitizeLine(p.ID) + ")"
		}
		out = append(out, clipANSI(m.st.Muted.Render("Parent ")+m.st.Text.Render(clipPlain(parent, max(8, width-8))), width))
	}
	out = append(out, clipANSI(m.st.Muted.Render(fmt.Sprintf("Elapsed %s · %s", elapsedClock(m.agentElapsed(a)), lastActivity(a))), width))
	if a.LastAction != "" {
		out = append(out, clipANSI(m.st.Muted.Render("Last action ")+m.st.Text.Render(clipPlain(redact.SanitizeLine(a.LastAction), max(8, width-13))), width))
	}
	if blocker := m.blockerFor(a); blocker != "" {
		out = append(out, clipANSI(m.st.Warning.Render("▲ Blocked ")+m.st.Text.Render(clipPlain(redact.SanitizeLine(blocker), max(8, width-11))), width))
	}
	if a.ToolCalls > 0 || a.Retries > 0 || a.Attempts > 0 {
		metrics := fmt.Sprintf("Tools %d", a.ToolCalls)
		if a.LastTool != "" {
			metrics += " (last " + redact.SanitizeLine(a.LastTool) + ")"
		}
		metrics += fmt.Sprintf(" · retries %d · attempts %d", a.Retries, a.Attempts)
		out = append(out, clipANSI(m.st.Muted.Render(metrics), width))
	}
	if a.SessionID != "" {
		out = append(out, clipANSI(m.st.Muted.Render("Session "+redact.SanitizeLine(a.SessionID)), width))
	}
	if a.Error != "" {
		out = append(out, clipANSI(m.st.Danger.Render("✕ "+clipPlain(redact.SanitizeLine(a.Error), max(8, width-2))), width))
	}
	return out
}

func (m *Model) viewAgentDrill() string {
	if m.run == nil {
		return m.frame([]string{"No run loaded."}, "esc back")
	}
	if !m.drillFilterOpen {
		m.filterZones = nil
	}
	agents := m.drillAgents()
	body := []string{m.st.Title.Render("Observed agents · drill-down")}
	if m.bodyHeight() >= 22 {
		body = append(body, m.st.Muted.Render("Every row is an observed parent, child, or background job. f opens the event filter chooser."), "")
	}
	if m.drillFilterOpen {
		body = append(body, m.filterChooserLines(m.w, 2+len(body), true)...)
		return m.frame(body, "↑↓/1-5 move · enter apply · esc close · click a row")
	}
	if len(agents) == 0 {
		body = append(body, m.st.Muted.Render("No agents observed yet."))
		return m.frame(body, "esc back")
	}
	if m.drillAgentIdx >= len(agents) {
		m.drillAgentIdx = len(agents) - 1
	}
	// Compact agent list (windowed around selection).
	listRows := 5
	if m.bodyHeight() < 18 {
		listRows = 2
	} else if m.bodyHeight() < 22 {
		listRows = 4
	}
	start := 0
	if m.drillAgentIdx >= listRows {
		start = m.drillAgentIdx - listRows + 1
	}
	if len(agents) > listRows {
		shownEnd := min(len(agents), start+listRows)
		body[0] = clipANSI(m.st.Title.Render("Observed agents · drill-down")+m.st.Muted.Render(fmt.Sprintf(" · rows %d-%d of %d · ↑↓ select", start+1, shownEnd, len(agents))), m.w)
	}
	for i := start; i < len(agents) && i < start+listRows; i++ {
		a := agents[i]
		status := string(a.Status)
		if status == "" {
			status = "unknown"
		}
		sel := "  "
		if i == m.drillAgentIdx {
			sel = "▸ "
		}
		role := redact.SanitizeLine(a.Role)
		if role == "" {
			role = "agent"
		}
		line := fmt.Sprintf("%s%s %s · %s (%s) · %s", sel, m.st.StatusLabel(status), clipPlain(redact.SanitizeLine(a.Name), 18), role, elapsedClock(m.agentElapsed(a)), lastActivity(a))
		if i == m.drillAgentIdx {
			body = append(body, m.st.Selected.Render(clipPlain(line, max(10, m.w))))
		} else {
			body = append(body, clipPlain(line, max(10, m.w)))
		}
	}
	body = append(body, "")
	sel := agents[m.drillAgentIdx]
	body = append(body, m.agentDrillDetailLines(sel, m.w, m.bodyHeight() < 22)...)
	events := m.filteredEvents(sel.ID, m.drillFilter, m.drillQuery)
	filterLabel := m.drillFilter
	if strings.TrimSpace(m.drillQuery) != "" {
		filterLabel += " · search=" + quoteSearch(m.drillQuery)
	}
	lines := m.eventLines(events, false)
	if len(lines) == 0 {
		lines = []string{m.st.Muted.Render("  No events match this filter.")}
	}
	// Account for the Events heading row when sizing the scroll window; show
	// the visible line range in that heading so hidden events are discoverable.
	mh := m.bodyHeight()
	remaining := mh - len(body) - 1
	if remaining < 1 {
		remaining = 1
	}
	win, off := viewport(lines, m.drillScroll, remaining)
	m.drillScroll = off
	eventHeading := fmt.Sprintf("Events · filter=%s · %d", filterLabel, len(events))
	if len(lines) > remaining {
		eventHeading += fmt.Sprintf(" · lines %d-%d · pgup/pgdown", off+1, off+len(win))
	}
	body = append(body, clipANSI(m.st.Heading.Render(eventHeading), m.w))
	body = append(body, win...)
	hints := "↑↓ agent · f filter · / search · x failure · pgup/pgdn scroll · esc back"
	return m.frame(body, hints)
}

// ---- Runs ----

func (m *Model) reloadRuns() {
	runs, err := m.svc.Store.ListRuns()
	if err != nil {
		m.errMsg = "runs: " + err.Error()
		m.runs = nil
		return
	}
	m.runs = runs
}

func (m *Model) updateRuns(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = m.returnMod
		if m.mode == "" || m.mode == ModeRuns {
			m.mode = ModeHome
			m.composer.Focus(true)
		}
	case "up", "k":
		if m.runIdx > 0 {
			m.runIdx--
		}
	case "down", "j":
		if m.runIdx < len(m.runs)-1 {
			m.runIdx++
		}
	case "home":
		m.runIdx = 0
	case "end":
		if len(m.runs) > 0 {
			m.runIdx = len(m.runs) - 1
		}
	case "pgup":
		m.runIdx -= 5
		if m.runIdx < 0 {
			m.runIdx = 0
		}
	case "pgdown":
		m.runIdx += 5
		if len(m.runs) > 0 && m.runIdx >= len(m.runs) {
			m.runIdx = len(m.runs) - 1
		}
	case "enter":
		if len(m.runs) == 0 {
			return m, nil
		}
		if m.runIdx >= len(m.runs) {
			m.runIdx = len(m.runs) - 1
		}
		r := m.runs[m.runIdx]
		if m.running && m.activeRun != nil && m.activeRun.ID == r.ID {
			m.run = m.activeRun
			m.syncCollapsedFromRun(m.run)
			m.mode = ModeRunning
			m.fromRuns = false
			return m, nil
		}
		m.run = r
		m.fromRuns = true
		m.syncCollapsedFromRun(r)
		m.selAgent = ""
		m.agentIdx = 0
		m.activityFocus = 0
		m.timelineScroll = -1
		m.eventFilter = "all"
		m.eventFilterIdx = 0
		m.drillFilterIdx = 0
		m.closeFilterChoosers()
		m.mode = ModeRunning
		if m.running {
			// A live run keeps its event channel, cancellation, and result
			// state; the selected saved run is only being inspected.
			m.errMsg = ""
		} else {
			m.runBase = git.Snapshot{}
			m.runEvCh = nil
			m.pendingResult = nil
			m.eventsClosed = true
			if m.now().Sub(r.UpdatedAt) > 2*time.Minute && r.Status == state.StatusRunning {
				m.status = "▲ Journal says running but no live process is attached — treat as interrupted (r to resume)"
				m.errMsg = ""
			}
		}
		return m, nil
	case "u":
		if len(m.runs) == 0 {
			return m, m.setError("No saved run to follow up on")
		}
		if m.runIdx >= len(m.runs) {
			m.runIdx = len(m.runs) - 1
		}
		r := m.runs[m.runIdx]
		m.run = r
		m.fromRuns = true
		m.syncCollapsedFromRun(r)
		return m.openSteer(ModeRuns)
	case "r":
		if len(m.runs) == 0 {
			return m, nil
		}
		if m.runIdx >= len(m.runs) {
			m.runIdx = len(m.runs) - 1
		}
		return m.prepareResume(m.runs[m.runIdx])
	case "d":
		return m.executeCommandFrom("diff", ModeRuns)
	case "R":
		m.reloadRuns()
		return m, m.setStatus(fmt.Sprintf("Loaded %d saved run(s)", len(m.runs)))
	}
	return m, nil
}

func (m *Model) prepareResume(r *state.Run) (tea.Model, tea.Cmd) {
	if r == nil {
		return m, nil
	}
	if r.Brief == nil && strings.TrimSpace(r.Prompt) == "" {
		return m, m.setError("Run " + r.ID + " has no brief or prompt to resume")
	}
	if r.Brief != nil {
		cp := r.Brief.Clone()
		m.brief = &cp
		m.plannerBrief = cloneBriefPtr(&cp)
	} else {
		b := &brief.Brief{
			Title:     "Resume " + r.ID,
			Objective: r.Prompt,
			Steps: []string{
				"Inspect the previous run output and workspace state.",
				"Continue only the remaining approved work.",
				"Verify with relevant tests.",
			},
			AcceptanceCriteria: []string{"Remaining approved work is completed and verified without replaying completed mutations."},
			CommitPolicy:       brief.CommitPolicyText(gitPolicyLabel(m.svc.Settings)),
		}
		b.Normalize()
		m.brief = b
		m.plannerBrief = cloneBriefPtr(b)
	}
	ws := r.Workspace
	if ws == "" {
		ws = m.workspace
	}
	if info, err := os.Stat(ws); err != nil || !info.IsDir() {
		ws = m.workspace
	}
	if ws != m.workspace {
		// Repository overrides and trust are workspace-scoped: reload so the
		// resume approval and execution use the target repository's policy.
		if svc, err := app.LoadService(m.opt.Paths, ws); err == nil {
			m.svc = svc
			m.plannerModel = svc.Settings.PlannerModel
			m.setProject, m.setHasProj, _ = settings.LoadProject(ws)
			if m.setProject.Version == 0 {
				m.setProject.Version = 1
			}
			m.selected = map[string]bool{}
			m.runBase = git.Observe(context.Background(), ws)
		} else {
			return m, m.setError("settings for resume workspace: " + err.Error())
		}
	}
	m.workspace = ws
	m.planner = r.Planner
	if m.planner == "" {
		if r.Demo {
			m.planner = settings.PlannerDemo
		} else {
			m.planner = m.plannerIndexName()
		}
	}
	m.model = r.ExecutorModel
	if m.model == "" && r.Demo {
		m.model = "demo/synthetic"
	}
	m.agent = r.AgentName
	m.task = r.Task
	m.prevPlannerBrief = nil
	m.briefUndo = nil
	m.pendingResume = r
	m.clearSteeringState()
	m.briefVersion++
	m.prompt = m.executionPrompt()
	m.approvalDirty = false
	m.approvalReason = ""
	m.approvalHash = m.approvalFingerprint()
	m.approvalScroll = 0
	m.mode = ModeApproval
	m.errMsg = ""
	if r.SessionID != "" {
		return m, m.setStatus("Review the resume prompt — enter approves and continues the session without replay")
	}
	return m, m.setStatus("Review the retry prompt — no OpenCode session recorded; enter starts a fresh continuation")
}

func (m *Model) plannerIndexName() string {
	if m.planner != "" {
		return m.planner
	}
	if m.svc != nil && m.svc.Settings.Planner != "" {
		return m.svc.Settings.Planner
	}
	return settings.PlannerDemo
}

func (m *Model) viewRuns() string {
	body := []string{m.st.Title.Render("Saved runs")}
	m.runsZones = nil
	if len(m.runs) == 0 {
		body = append(body, "")
		body = append(body, m.st.Muted.Render("No saved runs yet. Start in /home; runs are stored under "+m.opt.Paths.DataDir+"."))
		return m.frame(body, "esc back · R refresh")
	}
	if m.runIdx >= len(m.runs) {
		m.runIdx = len(m.runs) - 1
	}
	const detailRows = 5
	avail := m.bodyHeight() - 1 - detailRows
	if avail < 2 {
		avail = 2
	}
	start := 0
	if m.runIdx >= avail {
		start = m.runIdx - avail + 1
	}
	for i := start; i < len(m.runs) && i < start+avail; i++ {
		r := m.runs[i]
		sel := "  "
		if i == m.runIdx {
			sel = "▸ "
		}
		status := string(r.Status)
		if r.Status == state.StatusRunning && !(m.running && m.activeRun != nil && m.activeRun.ID == r.ID) {
			status = "incomplete"
		}
		g, st := m.st.Symbol(mapRunStatus(status))
		label := m.st.StatusLabel(mapRunStatus(status))
		summary := ""
		if r.Brief != nil {
			summary = r.Brief.Summary(44)
		} else if r.Task != "" {
			summary = redact.Truncate(r.Task, 44)
		}
		if summary == "" {
			summary = r.ID
		}
		session := ""
		if r.SessionID != "" {
			session = " · session " + clipPlain(redact.SanitizeLine(r.SessionID), 18)
		}
		if r.ResumeOf != "" {
			kind := "continuation"
			if r.FollowUp != "" {
				kind = "follow-up"
			}
			session += " · " + kind + " of " + redact.SanitizeLine(r.ResumeOf)
			switch r.Continuation {
			case "fresh":
				session += " (fresh)"
			case "session":
				session += " (resumed session)"
			}
		}
		line := fmt.Sprintf("%s%s %-10s %s  %s  %s%s", sel, g, label, redact.SanitizeLine(r.ID), r.CreatedAt.Local().Format("01-02 15:04"), redact.SanitizeLine(summary), session)
		rowY := 2 + len(body)
		m.runsZones = append(m.runsZones, clickZone{Y0: rowY, Y1: rowY + 1, X0: 0, X1: max(4, m.w), Kind: "run", Index: i})
		if i == m.runIdx {
			body = append(body, m.st.Selected.Render(clipPlain(line, max(10, m.w))))
		} else {
			body = append(body, st.Render(g)+m.st.Text.Render(clipPlain(line[len(sel)+len(g)+1:], max(10, m.w-len(sel)-len(g)-1))))
		}
		detail := "    workspace " + clipPlain(redact.SanitizeLine(r.Workspace), 30) + " · model " + orDash(redact.SanitizeLine(r.ExecutorModel))
		if r.EventsTotal > 0 {
			detail += fmt.Sprintf(" · %d event(s)", r.EventsTotal)
		}
		if r.Incomplete {
			detail += " · incomplete stream"
		}
		body = append(body, m.st.Subtle.Render(clipPlain(detail, max(10, m.w))))
	}
	selected := m.runs[m.runIdx]
	status := string(selected.Status)
	if selected.Status == state.StatusRunning && !(m.running && m.activeRun != nil && m.activeRun.ID == selected.ID) {
		status = "incomplete"
	}
	session := orDash(redact.SanitizeLine(selected.SessionID))
	if selected.SessionID == "" {
		session = "unknown"
	}
	sessionLine := "session " + session
	if selected.ResumeOf != "" {
		kind := "continuation"
		if selected.FollowUp != "" {
			kind = "follow-up"
		}
		sessionLine += " · " + kind + " of " + redact.SanitizeLine(selected.ResumeOf)
		if selected.Continuation == "fresh" {
			sessionLine += " (fresh continuation)"
		} else if selected.Continuation == "session" {
			sessionLine += " (resumed session)"
		}
	}
	if selected.ResumedSession {
		sessionLine += " · resumed without replay"
	}
	if selected.FollowUp != "" {
		sessionLine += " · follow-up: " + redact.Clean(selected.FollowUp)
	}
	body = append(body, "", clipANSI(m.st.Heading.Render("Selected ")+m.st.Text.Render(clipPlain(selected.ID+" · "+m.st.StatusLabel(mapRunStatus(status)), max(12, m.w-9))), m.w))
	body = append(body, clipANSI(m.st.Muted.Render("  "+clipPlain(sessionLine, max(12, m.w-2))), m.w))
	detail := "  workspace " + redact.SanitizeLine(selected.Workspace) + " · model " + orDash(redact.SanitizeLine(selected.ExecutorModel))
	if selected.EventsTotal > 0 {
		detail += fmt.Sprintf(" · %d event(s)", selected.EventsTotal)
	}
	body = append(body, clipANSI(m.st.Muted.Render(clipPlain(detail, max(12, m.w))), m.w))
	prompt := strings.TrimSpace(selected.Prompt)
	if i := strings.IndexByte(prompt, '\n'); i >= 0 {
		prompt = prompt[:i]
	}
	body = append(body, clipANSI(m.st.Muted.Render(clipPlain("  prompt "+orDash(redact.SanitizeLine(prompt)), max(12, m.w))), m.w))
	hints := "↑↓ select · enter view · u follow up · r resume · d diff · R refresh · esc back"
	return m.frame(body, hints)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ---- Diff ----

func (m *Model) updateDiff(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	lines := m.diffLines()
	maxScroll := len(lines) - m.bodyHeight() + 2
	if maxScroll < 0 {
		maxScroll = 0
	}
	switch msg.String() {
	case "esc", "q", "enter":
		ret := m.diffReturn
		if ret == "" {
			ret = ModeHome
		}
		m.mode = ret
		return m, nil
	case "up", "k":
		m.diffScroll--
	case "down", "j":
		m.diffScroll++
	case "pgup":
		m.diffScroll -= 10
	case "pgdown", " ":
		m.diffScroll += 10
	case "g":
		m.diffScroll = 0
	case "G":
		m.diffScroll = maxScroll
	}
	if m.diffScroll < 0 {
		m.diffScroll = 0
	}
	if m.diffScroll > maxScroll {
		m.diffScroll = maxScroll
	}
	return m, nil
}

func (m *Model) diffLines() []string {
	var out []string
	for _, l := range strings.Split(m.diffText, "\n") {
		for _, w := range wrapPlain(redact.Clean(l), max(8, m.w)) {
			if m.diffStyled {
				switch {
				case strings.HasPrefix(l, "+"):
					out = append(out, m.st.DiffAdd.Render(w))
				case strings.HasPrefix(l, "-"):
					out = append(out, m.st.DiffDel.Render(w))
				case strings.HasPrefix(l, "Initial") || strings.HasPrefix(l, "("):
					out = append(out, m.st.Muted.Render(w))
				default:
					out = append(out, w)
				}
			} else {
				switch {
				case strings.HasPrefix(l, "+"):
					out = append(out, m.st.DiffAdd.Render(w))
				case strings.HasPrefix(l, "-"):
					out = append(out, m.st.DiffDel.Render(w))
				case strings.HasPrefix(l, "diff ") || strings.HasPrefix(l, "$ "):
					out = append(out, m.st.Muted.Render(w))
				default:
					out = append(out, w)
				}
			}
		}
	}
	return out
}

func (m *Model) viewDiff() string {
	lines := m.diffLines()
	header := []string{m.st.Title.Render(m.diffTitle), ""}
	all := append(header, lines...)
	mh := m.bodyHeight()
	win, off := viewport(all, m.diffScroll-2, mh)
	if m.diffScroll == 0 {
		win, _ = viewport(all, 0, mh)
	} else {
		m.diffScroll = off + 2
		if m.diffScroll < 0 {
			m.diffScroll = 0
		}
	}
	body := make([]string, mh)
	copy(body, win)
	if len(lines) == 0 {
		body = append([]string{m.st.Title.Render(m.diffTitle), "", m.st.Muted.Render("(empty)")}, body...)
	}
	hints := "↑↓/pgup/pgdn scroll · g/G top/bottom · esc back"
	return m.frame(body, hints)
}

// keep app/brief imports used for resume paths
var (
	_ = app.ResumePrompt
	_ = settings.PlannerDemo
	_ = filepath.Clean
)
