package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/state"
)

// eventFilterOption is one choice in the keyboard/mouse filter chooser. The
// order matches the stable 1-5 shortcuts and the timeline filter vocabulary.
type eventFilterOption struct {
	id    string
	label string
}

var eventFilterOptions = []eventFilterOption{
	{id: "all", label: "All events"},
	{id: "tools", label: "Tools"},
	{id: "errors", label: "Errors"},
	{id: "text", label: "Text"},
	{id: "tests", label: "Tests"},
}

func eventFilterOptionIndex(id string) int {
	for i, opt := range eventFilterOptions {
		if opt.id == id {
			return i
		}
	}
	return -1
}

// closeFilterChoosers dismisses any open timeline or drill filter chooser.
func (m *Model) closeFilterChoosers() {
	m.eventFilterOpen = false
	m.drillFilterOpen = false
	m.filterZones = nil
}

func (m *Model) openEventFilterChooser() {
	m.drillFilterOpen = false
	m.eventFilterOpen = true
	m.filterZones = nil
	idx := eventFilterOptionIndex(m.eventFilter)
	if idx < 0 {
		idx = 0
	}
	m.eventFilterIdx = idx
}

func (m *Model) openDrillFilterChooser() {
	m.eventFilterOpen = false
	m.drillFilterOpen = true
	m.filterZones = nil
	idx := eventFilterOptionIndex(m.drillFilter)
	if idx < 0 {
		idx = 0
	}
	m.drillFilterIdx = idx
}

// applyFilterChoice applies the option at idx (or id when supplied) and closes
// the chooser. Applying a filter preserves the selected agent and the existing
// scroll/tail state; opening and cancelling the chooser mutates neither.
func (m *Model) applyFilterChoice(drill bool, idx int, id string) (tea.Model, tea.Cmd) {
	if id != "" {
		if i := eventFilterOptionIndex(id); i >= 0 {
			idx = i
		}
	}
	if idx < 0 || idx >= len(eventFilterOptions) {
		idx = 0
	}
	opt := eventFilterOptions[idx]
	if drill {
		m.drillFilter = opt.id
		m.drillFilterIdx = idx
		m.drillFilterOpen = false
		m.filterZones = nil
		return m, m.setStatus("Agent drill-down filter: " + m.drillFilter)
	}
	m.eventFilter = opt.id
	m.eventFilterIdx = idx
	m.eventFilterOpen = false
	m.filterZones = nil
	return m, m.setStatus("Timeline filter: " + m.eventFilter)
}

// updateFilterChooser handles modal chooser keys: arrows/1-5 move the
// highlight, enter applies, esc cancels, and repeated f never cycles the filter.
func (m *Model) updateFilterChooser(key string, drill bool) (tea.Model, tea.Cmd) {
	idx := m.eventFilterIdx
	if drill {
		idx = m.drillFilterIdx
	}
	if idx < 0 || idx >= len(eventFilterOptions) {
		idx = 0
	}
	setIdx := func(v int) {
		if v < 0 {
			v = 0
		}
		if v >= len(eventFilterOptions) {
			v = len(eventFilterOptions) - 1
		}
		if drill {
			m.drillFilterIdx = v
		} else {
			m.eventFilterIdx = v
		}
	}
	switch key {
	case "esc":
		if drill {
			m.drillFilterOpen = false
		} else {
			m.eventFilterOpen = false
		}
		m.filterZones = nil
		return m, nil
	case "up", "k", "left", "h":
		setIdx(idx - 1)
		return m, nil
	case "down", "j", "right", "l":
		setIdx(idx + 1)
		return m, nil
	case "home":
		setIdx(0)
		return m, nil
	case "end":
		setIdx(len(eventFilterOptions) - 1)
		return m, nil
	case "1", "2", "3", "4", "5":
		setIdx(int(key[0] - '1'))
		return m, nil
	case "enter":
		return m.applyFilterChoice(drill, idx, "")
	case "f":
		// Keep the chooser open without cycling the active filter.
		return m, nil
	default:
		return m, nil
	}
}

func (m *Model) applyFilterZone(z clickZone) (tea.Model, tea.Cmd) {
	switch z.Kind {
	case "event-filter":
		return m.applyFilterChoice(false, z.Index, z.ID)
	case "drill-filter":
		return m.applyFilterChoice(true, z.Index, z.ID)
	}
	return m, nil
}

// moveFilterChooser moves the active chooser highlight for wheel input.
func (m *Model) moveFilterChooser(delta int, drill bool) {
	if drill {
		if !m.drillFilterOpen {
			return
		}
		idx := max(0, min(len(eventFilterOptions)-1, m.drillFilterIdx+delta))
		m.drillFilterIdx = idx
		return
	}
	if !m.eventFilterOpen {
		return
	}
	idx := max(0, min(len(eventFilterOptions)-1, m.eventFilterIdx+delta))
	m.eventFilterIdx = idx
}

// filterChooserLines renders the modal chooser and records click zones using
// absolute frame row coordinates (header row 0, action row 1, body starts at 2).
func (m *Model) filterChooserLines(width, baseY int, drill bool) []string {
	if width < 10 {
		width = 10
	}
	current := m.eventFilter
	title := "Filter timeline events"
	idx := m.eventFilterIdx
	kind := "event-filter"
	if drill {
		current = m.drillFilter
		title = "Filter agent events"
		idx = m.drillFilterIdx
		kind = "drill-filter"
	}
	if current == "" {
		current = "all"
	}
	if idx < 0 || idx >= len(eventFilterOptions) {
		idx = eventFilterOptionIndex(current)
		if idx < 0 {
			idx = 0
		}
		if drill {
			m.drillFilterIdx = idx
		} else {
			m.eventFilterIdx = idx
		}
	}
	m.filterZones = nil
	lines := []string{
		clipANSI(m.st.Heading.Render(title)+m.st.Muted.Render(" · current "+redact.SanitizeLine(current)), width),
	}
	for i, opt := range eventFilterOptions {
		y := baseY + len(lines)
		marker := "  "
		if i == idx {
			marker = "▸ "
		}
		suffix := ""
		if opt.id == current {
			suffix = " · current"
		}
		plain := fmt.Sprintf("%s%d %s%s", marker, i+1, opt.label, suffix)
		var rendered string
		switch {
		case i == idx:
			rendered = m.st.Selected.Render(clipPlain(plain, width))
		case opt.id == current:
			rendered = m.st.Accent.Render(clipPlain(plain, width))
		default:
			rendered = m.st.Text.Render(clipPlain(plain, width))
		}
		lines = append(lines, clipANSI(rendered, width))
		m.filterZones = append(m.filterZones, clickZone{
			Y0: y, Y1: y, X0: 0, X1: max(4, width-1), Kind: kind, ID: opt.id, Index: i,
		})
	}
	hint := "↑↓ or 1-5 select · enter apply · esc close · click a row"
	lines = append(lines, clipANSI(m.st.Muted.Render(hint), width))
	return lines
}

// fitFilterChooser trims trailing header lines only when required so every
// chooser row remains visible on short terminals. It rebuilds zones against
// the final base Y after any trimming and returns the possibly trimmed header
// alongside the chooser lines.
func (m *Model) fitFilterChooser(headerBlock []string, width int, drill bool) ([]string, []string) {
	lines := m.filterChooserLines(width, 2+len(headerBlock), drill)
	need := len(lines)
	avail := m.bodyHeight() - len(headerBlock)
	if avail < need && len(headerBlock) > 2 {
		maxHeader := m.bodyHeight() - need
		if maxHeader < 2 {
			maxHeader = 2
		}
		if maxHeader < len(headerBlock) {
			headerBlock = append([]string(nil), headerBlock[:maxHeader]...)
		}
		lines = m.filterChooserLines(width, 2+len(headerBlock), drill)
	}
	return headerBlock, lines
}

// fitNarrowMetaPair clips workspace and model values independently so both
// labels remain readable on a narrow header row even when either value is a
// long Unicode path or ID.
func fitNarrowMetaPair(workspace, model string, width int) (string, string) {
	if strWidth(workspace)+3+strWidth(model) <= width {
		return workspace, model
	}
	const wsLabel, modelLabel = "workspace ", "model "
	wsValue, wsOK := strings.CutPrefix(workspace, wsLabel)
	modelValue, modelOK := strings.CutPrefix(model, modelLabel)
	if !wsOK || !modelOK {
		avail := max(4, width-3)
		half := max(2, avail/2)
		return clipPlain(workspace, half), clipPlain(model, max(2, avail-half))
	}
	avail := width - strWidth(wsLabel) - 3 - strWidth(modelLabel)
	if avail < 4 {
		half := max(2, (width-3)/2)
		return clipPlain(workspace, half), clipPlain(model, max(2, width-3-half))
	}
	wsWant := strWidth(wsValue)
	modelWant := strWidth(modelValue)
	wsBudget := min(wsWant, max(4, avail/2))
	if wsBudget > avail-4 {
		wsBudget = max(1, avail-4)
	}
	modelBudget := min(modelWant, avail-wsBudget)
	wsBudget = min(wsWant, avail-modelBudget)
	return wsLabel + clipPlain(wsValue, wsBudget), modelLabel + clipPlain(modelValue, modelBudget)
}

func agentDisplayName(a *state.Agent) string {
	if a == nil {
		return "unknown agent"
	}
	name := strings.TrimSpace(redact.SanitizeLine(a.Name))
	if name == "" {
		name = strings.TrimSpace(redact.SanitizeLine(a.ID))
	}
	if name == "" {
		name = "unknown agent"
	}
	return name
}

func describeCurrentAgent(a *state.Agent) string {
	name := agentDisplayName(a)
	action := strings.TrimSpace(redact.SanitizeLine(a.LastAction))
	if action == "" {
		action = strings.TrimSpace(redact.SanitizeLine(a.Task))
	}
	switch a.Status {
	case state.AgentWaiting:
		if action != "" {
			return name + " waiting · " + action
		}
		return name + " waiting (no action observed yet)"
	case state.AgentActive:
		if action != "" {
			return name + ": " + action
		}
		return name + " active (no action observed yet)"
	case state.AgentFailed:
		if action != "" {
			return name + " failed · " + action
		}
		return name + " failed"
	default:
		status := redact.SanitizeLine(string(a.Status))
		if status == "" {
			status = "unknown"
		}
		if action != "" {
			return name + " " + status + " · " + action
		}
		return name + " " + status
	}
}

func lastObservedEventText(run *state.Run) string {
	if run == nil {
		return ""
	}
	for i := len(run.Events) - 1; i >= 0; i-- {
		e := run.Events[i]
		text := strings.TrimSpace(redact.SanitizeLine(e.Text))
		if text != "" {
			return text
		}
	}
	return ""
}

// runOperation is one observed unit of work in a run (active agent, waiting
// agent/background job, approval wait, or failed agent) summarized for the
// dashboard overview. Glyphs are paired with status words so the overview
// never relies on color alone.
type runOperation struct {
	Name       string
	Status     state.AgentStatus
	Glyph      string
	Background bool
	Approval   bool
}

// operationGlyph returns a text glyph for an observed agent status.
func operationGlyph(status state.AgentStatus) string {
	switch status {
	case state.AgentActive:
		return "●"
	case state.AgentWaiting:
		return "◐"
	case state.AgentFailed:
		return "✕"
	case state.AgentDone:
		return "✓"
	case state.AgentInactive:
		return "○"
	}
	return "·"
}

// runOperations collects observed running, waiting, and failed operations in
// deterministic tree order. Completed/inactive agents are counted separately.
func (m *Model) runOperations(run *state.Run) []runOperation {
	if run == nil {
		return nil
	}
	var out []runOperation
	seenApproval := map[string]bool{}
	for _, w := range run.OpenApprovalWaits() {
		if w.AgentID != "" {
			seenApproval[w.AgentID] = true
		}
	}
	for _, n := range run.AgentTree() {
		a := n.Agent
		if a == nil {
			continue
		}
		var status state.AgentStatus
		switch a.Status {
		case state.AgentActive:
			status = state.AgentActive
		case state.AgentWaiting:
			status = state.AgentWaiting
		case state.AgentFailed:
			status = state.AgentFailed
		default:
			continue
		}
		name := agentDisplayName(a)
		if seenApproval[a.ID] {
			name += " (approval)"
		} else if a.Role == "background" {
			name += " (job)"
		}
		out = append(out, runOperation{
			Name:       name,
			Status:     status,
			Glyph:      operationGlyph(status),
			Background: a.Role == "background",
			Approval:   seenApproval[a.ID],
		})
		// Approval waits represented by their agent need no duplicate row.
	}
	for _, w := range run.OpenApprovalWaits() {
		if w.AgentID != "" {
			if a := run.Agents[w.AgentID]; a != nil {
				switch a.Status {
				case state.AgentActive, state.AgentWaiting, state.AgentFailed:
					continue
				}
			}
		}
		name := strings.TrimSpace(redact.SanitizeLine(m.shortAgentName(w.AgentID)))
		if name == "" {
			name = "approval request"
		}
		out = append(out, runOperation{
			Name:     name + " (approval)",
			Status:   state.AgentWaiting,
			Glyph:    operationGlyph(state.AgentWaiting),
			Approval: true,
		})
	}
	return out
}

// operationsSummaryLines renders a compact status/attention overview of
// observed operations. It groups multiple concurrent operations so operators
// can distinguish them at a glance without parsing the full agent tree.
func (m *Model) operationsSummaryLines(run *state.Run, label string, width, maxLines int) []string {
	if run == nil {
		return nil
	}
	if width < 16 {
		width = 16
	}
	if maxLines < 1 {
		maxLines = 1
	}
	var running, waiting, failed []string
	for _, op := range m.runOperations(run) {
		switch op.Status {
		case state.AgentActive:
			running = append(running, op.Name)
		case state.AgentWaiting:
			waiting = append(waiting, op.Name)
		case state.AgentFailed:
			failed = append(failed, op.Name)
		}
	}
	joinNames := func(names []string) string {
		shown := names
		suffix := ""
		if len(shown) > 3 {
			shown = shown[:3]
			suffix = fmt.Sprintf(" +%d more", len(names)-3)
		}
		return strings.Join(shown, ", ") + suffix
	}
	var parts []string
	if len(running) > 0 {
		parts = append(parts, fmt.Sprintf("● %d running — %s", len(running), joinNames(running)))
	}
	if len(failed) > 0 {
		parts = append(parts, fmt.Sprintf("✕ %d failed — %s", len(failed), joinNames(failed)))
	}
	if len(waiting) > 0 {
		parts = append(parts, fmt.Sprintf("◐ %d waiting — %s", len(waiting), joinNames(waiting)))
	}
	counts := run.AgentCounts()
	if len(parts) == 0 {
		switch run.Status {
		case state.StatusCompleted:
			parts = append(parts, fmt.Sprintf("✓ completed — %d done, no active or failed operations", counts.Done+counts.Inactive))
		case state.StatusFailed:
			parts = append(parts, "✕ failed — no active operations observed")
		case state.StatusIncomplete:
			parts = append(parts, "✕ incomplete — no active operations observed")
		default:
			parts = append(parts, "○ no active operations observed")
		}
	} else if done := counts.Done + counts.Inactive; done > 0 {
		parts = append(parts, fmt.Sprintf("✓ %d done", done))
	}
	text := strings.TrimSpace(label)
	if text != "" {
		text += ": "
	}
	text += strings.Join(parts, " · ")
	wrapped := wrapPlain(text, width)
	if len(wrapped) > maxLines {
		wrapped = wrapped[:maxLines]
		wrapped[maxLines-1] = clipPlain(wrapped[maxLines-1]+"…", width)
	}
	out := make([]string, 0, len(wrapped))
	for i, l := range wrapped {
		if i == 0 && label != "" && strings.HasPrefix(l, label+":") {
			out = append(out, clipANSI(m.st.Muted.Render(label+":")+m.st.Text.Render(l[len(label)+1:]), width))
		} else {
			out = append(out, clipANSI(m.st.Text.Render(l), width))
		}
	}
	return out
}

// homeStatusLines renders the home overview: idle/active/success/failure state,
// concurrent operations for an active run, recent-run attention, and live
// follow-up queue state. It derives everything from observed in-memory state.
func (m *Model) homeStatusLines(width int, compact bool) []string {
	if width < 16 {
		width = 16
	}
	maxOps := 2
	if compact || width < 76 || m.h <= 20 {
		maxOps = 1
	}
	var out []string
	if m.running && m.activeRun != nil {
		run := m.activeRun
		id := redact.SanitizeLine(run.ID)
		phase := redact.SanitizeLine(m.runPhase(run))
		prefix := "● Active run "
		var line string
		if compact {
			// Compact home keeps the full run ID visible and relies on the
			// operations line for phase/status detail.
			tail := " · /run returns · ctrl+c cancels"
			id = clipPlain(id, max(4, width-strWidth(prefix)-strWidth(tail)))
			line = clipPlain(prefix+id+tail, width)
		} else {
			tail := " · /run returns · ctrl+c cancels"
			phaseSep := " · "
			if width >= 100 {
				tail = " — /run returns · ctrl+c cancels"
				phaseSep = " — phase "
			}
			maxID := width - strWidth(prefix) - strWidth(tail) - strWidth(phaseSep) - 5
			if maxID < 8 {
				maxID = 8
			}
			id = clipPlain(id, maxID)
			phaseBudget := width - strWidth(prefix) - strWidth(id) - strWidth(tail) - strWidth(phaseSep)
			if phaseBudget < 4 {
				phaseBudget = 4
			}
			phase = clipPlain(phase, phaseBudget)
			line = clipPlain(prefix+id+phaseSep+phase+tail, width)
		}
		out = append(out, clipANSI(m.st.Accent.Render(line), width))
		out = append(out, m.operationsSummaryLines(run, "operations", width, maxOps)...)
	} else {
		var latest *state.Run
		if len(m.runs) > 0 && m.runs[0] != nil {
			latest = m.runs[0]
		} else if m.run != nil {
			latest = m.run
		}
		var line string
		switch {
		case latest == nil:
			line = "○ Idle — no active run or saved history · submit a task to begin"
		default:
			id := redact.SanitizeLine(latest.ID)
			switch latest.Status {
			case state.StatusCompleted:
				line = fmt.Sprintf("✓ Last run %s completed — /runs to review", id)
			case state.StatusFailed:
				line = fmt.Sprintf("✕ Attention · last run %s failed — /runs to inspect", id)
			case state.StatusIncomplete:
				line = fmt.Sprintf("✕ Attention · last run %s incomplete — /runs to inspect", id)
			case state.StatusCancelled, state.StatusInterrupted:
				line = fmt.Sprintf("◆ Last run %s %s — /runs to inspect", id, redact.SanitizeLine(string(latest.Status)))
			case state.StatusRunning:
				line = fmt.Sprintf("○ Last run %s marked running (not attached) — /runs to inspect", id)
			case state.StatusReady, state.StatusApproved:
				line = fmt.Sprintf("○ Last run %s %s — /runs to review", id, redact.SanitizeLine(string(latest.Status)))
			default:
				line = fmt.Sprintf("○ Last run %s saved — /runs to inspect", id)
			}
		}
		style := m.st.Muted
		switch {
		case strings.HasPrefix(line, "✕"):
			style = m.st.Warning
		case strings.HasPrefix(line, "✓"):
			style = m.st.Accent
		}
		for _, l := range wrapPlain(line, width) {
			out = append(out, clipANSI(style.Render(l), width))
		}
		if latest != nil && len(m.runs) > 1 {
			var done, failed, other int
			for _, r := range m.runs {
				if r == nil {
					continue
				}
				switch r.Status {
				case state.StatusCompleted:
					done++
				case state.StatusFailed, state.StatusIncomplete:
					failed++
				default:
					other++
				}
			}
			hist := fmt.Sprintf("History: %d saved · ✓ %d completed · ✕ %d failed", len(m.runs), done, failed)
			if other > 0 {
				hist += fmt.Sprintf(" · ◆ %d other", other)
			}
			hist += " · /runs"
			for _, l := range wrapPlain(hist, width) {
				out = append(out, clipANSI(m.st.Muted.Render(l), width))
			}
		}
	}
	if m.qState != nil && m.queueHasLiveWork(m.qState) {
		if summary := m.queueStatusSummaryText(m.qState); strings.TrimSpace(summary) != "" {
			lines := wrapPlain("Follow-ups: "+summary, width)
			if len(lines) > maxOps {
				lines = lines[:maxOps]
				lines[len(lines)-1] = clipPlain(lines[len(lines)-1]+"…", width)
			}
			for _, l := range lines {
				out = append(out, clipANSI(m.st.Accent.Render(l), width))
			}
		}
	}
	return out
}

// dashboardNow reports the observed current action from agents/events without
// inventing progress.
func (m *Model) dashboardNow(run *state.Run) string {
	if run == nil {
		return "no run loaded"
	}
	nodes := run.AgentTree()
	prefer := func(status state.AgentStatus, background bool) *state.Agent {
		for _, n := range nodes {
			a := n.Agent
			if a == nil || a.Status != status || (a.Role == "background") != background {
				continue
			}
			return a
		}
		return nil
	}
	for _, status := range []state.AgentStatus{state.AgentActive, state.AgentWaiting} {
		if a := prefer(status, false); a != nil {
			return describeCurrentAgent(a)
		}
		if a := prefer(status, true); a != nil {
			return describeCurrentAgent(a)
		}
	}
	base := "no active agent observed"
	if s := strings.TrimSpace(redact.SanitizeLine(string(run.Status))); s != "" {
		base += " (" + s + ")"
	}
	if last := lastObservedEventText(run); last != "" {
		return base + " · last event: " + last
	}
	return base
}

// dashboardNext reports the next observable item from open approvals, the
// approved/observed plan, or agent status. It never predicts unobserved work.
func (m *Model) dashboardNext(run *state.Run) string {
	if run == nil {
		return "none observed"
	}
	if waits := run.OpenApprovalWaits(); len(waits) > 0 {
		if len(waits) == 1 {
			if who := m.shortAgentName(waits[0].AgentID); who != "" {
				return "await approval reply: " + redact.SanitizeLine(who)
			}
		}
		return fmt.Sprintf("await approval reply (%d open)", len(waits))
	}
	plan := m.runPlan(run)
	plannedTotal := len(plan)
	if run.Brief != nil && len(run.Brief.Steps) > 0 {
		plannedTotal = len(run.Brief.Steps)
	}
	for _, it := range plan {
		if !it.Planned {
			continue
		}
		if it.State != "pending" && it.State != "" {
			continue
		}
		idx := it.Index
		if idx <= 0 {
			idx = it.DisplayIndex
		}
		label := strings.TrimSpace(redact.SanitizeLine(it.Label))
		if label == "" {
			label = "planned step"
		}
		return fmt.Sprintf("planned step %d/%d: %s (pending)", idx, plannedTotal, label)
	}
	nodes := run.AgentTree()
	for _, n := range nodes {
		a := n.Agent
		if a != nil && a.Status == state.AgentFailed {
			return "inspect failed agent: " + agentDisplayName(a)
		}
	}
	for _, n := range nodes {
		a := n.Agent
		if a == nil || a.Role == "background" {
			continue
		}
		if a.Status == state.AgentWaiting {
			return "waiting on " + agentDisplayName(a)
		}
	}
	for _, n := range nodes {
		a := n.Agent
		if a == nil || a.Role == "background" {
			continue
		}
		if a.Status == state.AgentActive {
			return "await " + agentDisplayName(a) + " to finish"
		}
	}
	if run.Status == state.StatusCompleted {
		return "none observed · run completed"
	}
	return "none observed yet"
}

// dashboardBlockers renders concise plain-language blockers from observed
// approval waits, agent statuses, and run error flags. Narrow widths use a
// compact wording so the summary stays on one line at 64 columns.
func (m *Model) dashboardBlockers(run *state.Run, width int) string {
	if run == nil {
		return "none observed"
	}
	compact := width < 80
	var parts []string
	represented := map[string]bool{}
	if waits := run.OpenApprovalWaits(); len(waits) > 0 {
		if len(waits) == 1 {
			who := strings.TrimSpace(redact.SanitizeLine(m.shortAgentName(waits[0].AgentID)))
			if who != "" {
				if compact {
					parts = append(parts, "approval "+who)
				} else {
					parts = append(parts, "waiting for approval: "+who)
				}
				represented[waits[0].AgentID] = true
			} else if compact {
				parts = append(parts, "1 approval wait")
			} else {
				parts = append(parts, "1 waiting for approval")
			}
		} else {
			if compact {
				parts = append(parts, fmt.Sprintf("%d approvals", len(waits)))
			} else {
				parts = append(parts, fmt.Sprintf("%d waiting for approval", len(waits)))
			}
			for _, w := range waits {
				represented[w.AgentID] = true
			}
		}
	}
	var failed, waiting, bgWaiting []string
	var activeBlocked []string
	for _, n := range run.AgentTree() {
		a := n.Agent
		if a == nil || represented[a.ID] {
			continue
		}
		name := agentDisplayName(a)
		switch a.Status {
		case state.AgentFailed:
			failed = append(failed, name)
		case state.AgentWaiting:
			if a.Role == "background" {
				bgWaiting = append(bgWaiting, name)
			} else {
				waiting = append(waiting, name)
			}
		default:
			if m.blockerFor(a) != "" {
				activeBlocked = append(activeBlocked, name)
			}
		}
	}
	sep := ": "
	if compact {
		sep = " "
	}
	addNames := func(prefix string, names []string) {
		if len(names) == 0 {
			return
		}
		shown := names
		suffix := ""
		if len(shown) > 2 {
			shown = shown[:2]
			suffix = fmt.Sprintf(" (+%d more)", len(names)-2)
		}
		parts = append(parts, prefix+sep+strings.Join(shown, ", ")+suffix)
	}
	addNames("failed", failed)
	addNames("waiting", waiting)
	if len(bgWaiting) == 1 {
		if compact {
			parts = append(parts, "1 job waiting")
		} else {
			parts = append(parts, "1 waiting job")
		}
	} else if len(bgWaiting) > 1 {
		parts = append(parts, fmt.Sprintf("%d waiting jobs", len(bgWaiting)))
	}
	addNames("blocked", activeBlocked)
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

// dashboardNowNextLines renders Now/Next together when they fit, otherwise as
// two clipped lines so header height stays bounded at narrow widths.
func (m *Model) dashboardNowNextLines(now, next string, width int) []string {
	nowLabel, nextLabel := "Now", "Next"
	nowText := redact.SanitizeLine(strings.TrimSpace(now))
	nextText := redact.SanitizeLine(strings.TrimSpace(next))
	if nowText == "" {
		nowText = "none observed"
	}
	if nextText == "" {
		nextText = "none observed"
	}
	maxNow := max(4, width-strWidth(nowLabel+": "))
	maxNext := max(4, width-strWidth(nextLabel+": "))
	nowText = clipPlain(nowText, maxNow)
	nextText = clipPlain(nextText, maxNext)
	labelStyle := m.st.Accent.Bold(true)
	renderNow := func() string {
		return labelStyle.Render(nowLabel+":") + m.st.Text.Render(" "+nowText)
	}
	renderNext := func() string {
		return labelStyle.Render(nextLabel+":") + m.st.Text.Render(" "+nextText)
	}
	nowPlain := nowLabel + ": " + nowText
	nextPlain := nextLabel + ": " + nextText
	if strWidth(nowPlain)+3+strWidth(nextPlain) <= width {
		return []string{renderNow() + m.st.Subtle.Render(" · ") + renderNext()}
	}
	return []string{renderNow(), renderNext()}
}

// dashboardBlockerLines wraps the blocker summary to at most two lines so the
// header never crowds out the observed activity on short terminals.
func (m *Model) dashboardBlockerLines(summary string, width int) []string {
	label := "blockers"
	summary = strings.TrimSpace(redact.SanitizeLine(summary))
	if summary == "" {
		summary = "none observed"
	}
	wrapped := wrapPlain(label+": "+summary, width)
	if len(wrapped) > 2 {
		wrapped = wrapped[:2]
		wrapped[1] = clipPlain(wrapped[1]+"…", width)
	}
	out := make([]string, 0, len(wrapped))
	for i, line := range wrapped {
		if i == 0 && strings.HasPrefix(line, label+":") {
			labelStyle := m.st.Muted
			if summary != "none observed" {
				labelStyle = m.st.Warning.Bold(true)
			}
			out = append(out, clipANSI(labelStyle.Render(label+":")+m.st.Text.Render(line[len(label)+1:]), width))
		} else {
			out = append(out, clipANSI(m.st.Text.Render(line), width))
		}
	}
	return out
}
