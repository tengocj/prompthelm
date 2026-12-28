package tui

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/app"
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
)

// clickZone records a clickable body row for mouse interaction. Y values are
// zero-based screen rows (header + rule occupy the first two rows).
type clickZone struct {
	Y0, Y1 int
	X0, X1 int
	Kind   string
	ID     string
	Index  int
}

func (m *Model) handsFreeEnabled() bool {
	switch m.handsFreeOverride {
	case 1:
		return true
	case -1:
		return false
	}
	return m.svc.Settings.HandsFree
}

func (m *Model) handsFreeScope() string {
	if m.handsFreeOverride != 0 {
		return "session"
	}
	if m.svc.Trusted && m.setProject.HandsFree != nil {
		return "repository"
	}
	return "global"
}

// gitPolicyLabel resolves the effective commit policy, keeping legacy
// auto_commit-only settings working.
func gitPolicyLabel(s settings.Settings) string {
	if s.GitPolicy != "" {
		return s.GitPolicy
	}
	if s.AutoCommit {
		return settings.GitPolicyEnd
	}
	return settings.GitPolicyOff
}

// runGitPolicy resolves a run's effective commit policy, keeping journals that
// only recorded the legacy auto_commit boolean compatible.
func runGitPolicy(r *state.Run) string {
	if r == nil {
		return settings.GitPolicyOff
	}
	if r.GitPolicy != "" {
		return r.GitPolicy
	}
	if r.AutoCommit {
		return settings.GitPolicyEnd
	}
	return settings.GitPolicyOff
}

// handsFreeAssumption builds the explicit assumption used to auto-resolve a
// planned clarification round.
func (m *Model) handsFreeAssumption(questions []string) string {
	var clean []string
	for _, q := range questions {
		if t := strings.TrimSpace(redact.Clean(q)); t != "" {
			clean = append(clean, t)
		}
	}
	task := m.task
	if len(task) > 120 {
		task = task[:120] + "…"
	}
	if len(clean) == 0 {
		return "Use safe defaults, preserve existing behavior, and verify with the project's tests."
	}
	return fmt.Sprintf("Hands-free assumption for %q: use safe defaults for each question, preserve existing behavior, and verify with the project's tests. Questions: %s", task, strings.Join(clean, " | "))
}

func (m *Model) handsFreeTrusted() bool {
	return m.svc != nil && m.svc.Trusted
}

func (m *Model) handsFreeSummary() string {
	stateLabel := onOff(m.handsFreeEnabled())
	trust := "workspace untrusted"
	if m.handsFreeTrusted() {
		trust = "workspace trusted"
	}
	return fmt.Sprintf("%s · scope %s · %s", stateLabel, m.handsFreeScope(), trust)
}

// toggleHandsFree flips setup mode for the current session/run. When the
// toggled value matches the configured default, the session override clears
// so the visible scope returns to global/repository.
func (m *Model) toggleHandsFree() string {
	target := !m.handsFreeEnabled()
	override := 1
	if !target {
		override = -1
	}
	if target == m.svc.Settings.HandsFree {
		m.handsFreeOverride = 0
	} else {
		m.handsFreeOverride = override
	}
	if m.run != nil && !m.running && m.pendingResume == nil {
		m.run.HandsFree = m.handsFreeEnabled()
		m.saveRunQuiet()
	}
	if m.brief != nil && (m.approvalHash != "" || m.mode == ModeApproval) {
		m.invalidateApproval("setup mode changed")
	}
	return "Setup mode: " + m.handsFreeSummary()
}

// approvalFingerprint binds an approval to every material execution input.
// Any difference means the reviewed configuration is stale.
func (m *Model) approvalFingerprint() string {
	planner := m.planner
	model := m.model
	agent := m.agent
	workspace := m.workspace
	perm := ""
	gitPolicy := ""
	concurrency := 0
	if m.svc != nil {
		perm = m.svc.Settings.Permissions
		gitPolicy = gitPolicyLabel(m.svc.Settings)
		concurrency = m.svc.Settings.Concurrency
	}
	ctx := strings.Join(m.selectedContextPaths(), "\n")
	contextDigest := ""
	contextErr := ""
	if len(m.selected) > 0 {
		if files, err := app.ReadContextFiles(workspace, m.selectedContextPaths()); err != nil {
			contextErr = err.Error()
		} else {
			ch := sha256.New()
			for _, f := range files {
				ch.Write([]byte(f.Path))
				ch.Write([]byte{0})
				ch.Write(f.Content)
				ch.Write([]byte{0})
			}
			contextDigest = hex.EncodeToString(ch.Sum(nil))
		}
	}
	prompt := m.executionPrompt()
	if prompt == "" {
		prompt = m.prompt
	}
	trusted := false
	projectOK := false
	if m.svc != nil {
		trusted = m.svc.Trusted
		projectOK = m.svc.ProjectOK
	}
	resumeID, resumeSession := "", ""
	resumeFlag := false
	if m.pendingResume != nil {
		resumeID = m.pendingResume.ID
		resumeSession = m.pendingResume.SessionID
		resumeFlag = true
	}
	h := sha256.New()
	for _, part := range []string{
		prompt, model, agent, workspace, perm, gitPolicy, planner,
		m.plannerModel, ctx, contextDigest, contextErr,
		fmt.Sprintf("hf=%t", m.handsFreeEnabled()),
		fmt.Sprintf("delegation=%t", m.delegationEnabled()),
		fmt.Sprintf("conc=%d", concurrency),
		fmt.Sprintf("trusted=%t", trusted),
		fmt.Sprintf("project=%t", projectOK),
		fmt.Sprintf("resume=%t", resumeFlag), resumeID, resumeSession,
		m.steerFollowUp, m.continuationMode, m.continuationReason,
		routingPolicyLabel(m.agent), m.currentRouting().ConsentEvidence(),
	} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (m *Model) shortApprovalHash(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

// resetPointerState clears transient click targets and double-click tracking.
// It runs on resize so stale coordinates from the previous layout cannot fire.
func (m *Model) resetPointerState() {
	m.actionZones = nil
	m.rowZones = nil
	m.modelZones = nil
	m.agentZones = nil
	m.runTabZones = nil
	m.planZones = nil
	m.agentPickZones = nil
	m.settingsZones = nil
	m.runsZones = nil
	m.sessionZones = nil
	m.actionMenuZones = nil
	m.filterZones = nil
	m.eventFilterOpen = false
	m.drillFilterOpen = false
	if idx := eventFilterOptionIndex(m.eventFilter); idx >= 0 {
		m.eventFilterIdx = idx
	}
	if idx := eventFilterOptionIndex(m.drillFilter); idx >= 0 {
		m.drillFilterIdx = idx
	}
	m.actionMode = ""
	m.lastClickKind = ""
	m.lastButtonID = ""
	m.lastButtonX = 0
	m.lastClickY = 0
	m.lastClickMode = ""
	m.lastClickRow = 0
	m.lastClickAt = time.Time{}
}

// handleMouse routes mouse presses and wheel events for clickable surfaces.
func (m *Model) handleMouse(mm tea.MouseMsg) (tea.Model, tea.Cmd) {
	if mm.Action == tea.MouseActionMotion || mm.Action == tea.MouseActionRelease {
		return m, nil
	}
	if mm.Button == tea.MouseButtonWheelUp || mm.Button == tea.MouseButtonWheelDown {
		if m.mode == ModeRunning && !m.eventFilterOpen && m.effectiveRunTab() == "activity" && m.w >= 100 {
			m.activityFocus = 0
			if mm.X >= runPaneWidth(m.w)+3 {
				m.activityFocus = 1
			}
		}
		return m.handleWheel(mm.Button == tea.MouseButtonWheelUp)
	}
	if mm.Button != tea.MouseButtonLeft || mm.Action != tea.MouseActionPress {
		return m, nil
	}
	hit := func(zones []clickZone) *clickZone {
		for i := range zones {
			z := zones[i]
			if mm.Y >= z.Y0 && mm.Y <= z.Y1 && mm.X >= z.X0 && mm.X <= z.X1 {
				return &zones[i]
			}
		}
		return nil
	}
	isDouble := func(kind string, idx int) bool {
		now := m.now()
		double := m.lastClickMode == m.mode && m.lastClickKind == kind && m.lastClickRow == idx &&
			m.lastClickY == mm.Y && now.Sub(m.lastClickAt) <= 600*time.Millisecond
		m.lastClickMode, m.lastClickKind = m.mode, kind
		m.lastClickRow, m.lastClickY, m.lastClickAt = idx, mm.Y, now
		if double {
			m.lastClickKind = ""
			m.lastClickAt = time.Time{}
		}
		return double
	}
	clearClick := func() {
		m.lastClickKind = ""
		m.lastButtonID = ""
		m.lastClickAt = time.Time{}
	}
	if m.mode == m.actionMode {
		if z := hit(m.actionZones); z != nil {
			now := m.now()
			// A second press on the same cells must not re-trigger an action,
			// especially when the first press changed screens (Review -> Approve,
			// Plan -> Thinking, Approve -> Running, More -> actions).
			sensitive := z.ID == "enter" || z.ID == "esc" || z.ID == "u" || z.ID == "e" ||
				z.ID == "r" || z.ID == "a" || z.ID == "s" || z.ID == "b" || z.ID == "/stop"
			oneShot := func(mode Mode) bool {
				switch mode {
				case ModeHome, ModeApproval, ModeTrust, ModeActionMenu, ModeExactPrompt, ModeRunning, ModeThinking:
					return true
				}
				return false
			}
			sameCell := mm.X == m.lastButtonX && mm.Y == m.lastClickY && now.Sub(m.lastClickAt) < 450*time.Millisecond
			if m.lastClickKind == "button" && sameCell {
				if m.mode != m.lastClickMode {
					// A press on a one-shot destination screen at the same cells
					// as the previous click is the second half of a double-click.
					if oneShot(m.mode) {
						clearClick()
						return m, nil
					}
				} else if m.lastButtonID == z.ID && sensitive {
					clearClick()
					return m, nil
				}
			}
			m.lastClickMode, m.lastClickKind, m.lastButtonX, m.lastButtonID, m.lastClickY, m.lastClickAt = m.mode, "button", mm.X, z.ID, mm.Y, now
			return m.activateButton(z.ID)
		}
		if m.mode == ModeActionMenu {
			if z := hit(m.actionMenuZones); z != nil && z.Index >= 0 && z.Index < len(m.actionMenuItems) {
				m.actionMenuIdx = z.Index
				m.lastClickMode, m.lastClickKind, m.lastButtonX, m.lastButtonID, m.lastClickY, m.lastClickAt = m.mode, "menu", mm.X, m.actionMenuItems[z.Index].key, mm.Y, m.now()
				return m.activateActionMenuItem()
			}
		}
		if z := hit(m.rowZones); z != nil {
			switch m.mode {
			case ModeOnboarding, ModeConnect:
				m.connectIdx = z.Index
			case ModeBrief:
				m.fieldIdx = z.Index
				if isDouble("field", z.Index) {
					return m.activateButton("e")
				}
			case ModeContext:
				m.ctxIdx = z.Index
				return m.updateContext(tea.KeyMsg{Type: tea.KeySpace})
			}
			return m, nil
		}
	}
	tracked := false
	switch m.mode {
	case ModeModels:
		if z := hit(m.modelZones); z != nil {
			tracked = true
			if z.Kind == "model-star" && z.ID != "" {
				if err := m.toggleModelFavorite(z.ID); err != nil {
					return m, m.setError("save favorite: " + err.Error())
				}
				return m, m.setStatus(m.status)
			}
			if z.Index < 0 || z.Index >= len(m.filteredModels()) {
				return m, nil
			}
			double := isDouble("model", z.Index)
			m.modelIdx = z.Index
			if double {
				return m.chooseModel(m.filteredModels())
			}
		}
	case ModeAgents:
		if z := hit(m.agentPickZones); z != nil && z.Index >= 0 && z.Index < len(m.agentPickRows()) {
			tracked = true
			double := isDouble("agent-pick", z.Index)
			m.agentPickIdx = z.Index
			if double {
				return m.chooseAgent(m.agentPickRows())
			}
		}
	case ModeRunning:
		if z := hit(m.filterZones); z != nil {
			clearClick()
			return m.applyFilterZone(*z)
		}
		if m.eventFilterOpen {
			clearClick()
			return m, nil
		}
		if z := hit(m.runTabZones); z != nil && z.ID != "" {
			clearClick()
			m.setRunTab(z.ID)
			return m, nil
		}
		if z := hit(m.planZones); z != nil && z.Index >= 0 && m.run != nil && z.Index < len(m.runPlan(m.run)) {
			tracked = true
			m.planIdx = z.Index
			return m, nil
		}
		if z := hit(m.agentZones); z != nil {
			if z.Kind == "agent-all" {
				clearClick()
				m.selectAgentByIndex(0)
				return m, nil
			}
			if z.Kind == "agent-toggle" && z.ID != "" {
				clearClick()
				m.toggleAgentCollapsed(z.ID)
				return m, nil
			}
			tracked = true
			if z.ID != "" {
				double := isDouble("agent", z.Index)
				m.selectedAgentID(z.ID)
				if double {
					return m.openDrillFor(z.ID)
				}
			}
		}
	case ModeAgentDrill:
		if z := hit(m.filterZones); z != nil {
			clearClick()
			return m.applyFilterZone(*z)
		}
		if m.drillFilterOpen {
			clearClick()
			return m, nil
		}
	case ModeSessions:
		if z := hit(m.sessionZones); z != nil && z.Index >= 0 && z.Index < len(m.sessions) {
			tracked = true
			double := isDouble("session", z.Index)
			m.sessionIdx = z.Index
			if double {
				return m.attachSelectedSession()
			}
		}
	case ModeSettings:
		if m.setChoiceOpen {
			if z := hit(m.settingsZones); z != nil && z.Index >= 0 && z.Index < len(m.setChoiceOpts) {
				clearClick()
				return m.applySettingChoice(z.Index)
			}
			break
		}
		if z := hit(m.settingsZones); z != nil && z.Index >= 0 && z.Index < len(m.settingDefs()) {
			tracked = true
			double := isDouble("setting", z.Index)
			m.setIdx = z.Index
			if double {
				return m.activateSetting()
			}
		}
	case ModeRuns:
		if z := hit(m.runsZones); z != nil && z.Index >= 0 && z.Index < len(m.runs) {
			tracked = true
			double := isDouble("run", z.Index)
			m.runIdx = z.Index
			if double {
				return m.updateRuns(tea.KeyMsg{Type: tea.KeyEnter})
			}
		}
	case ModeQueue:
		if z := hit(m.qZones); z != nil && z.Index >= 0 {
			if m.qState == nil || z.Index >= len(m.qState.Items) {
				return m, nil
			}
			tracked = true
			double := isDouble("queue-item", z.Index)
			m.qIdx = z.Index
			if double {
				return m.openQueueConsent()
			}
		}
	case ModeQueueClear:
		if z := hit(m.qClearZones); z != nil && z.Index >= 0 && z.Index < len(queueClearScopes) {
			tracked = true
			double := isDouble("queue-clear", z.Index)
			m.qClearIdx = z.Index
			if double {
				return m.updateQueueClear(tea.KeyMsg{Type: tea.KeyEnter})
			}
		}
	}
	if !tracked {
		clearClick()
	}
	return m, nil
}

func (m *Model) handleWheel(up bool) (tea.Model, tea.Cmd) {
	switch m.mode {
	case ModeBrief, ModeApproval, ModePreview, ModeExactPrompt, ModeActionMenu, ModeContext, ModeOnboarding, ModeConnect:
		if up {
			return m.activateButton("up")
		}
		return m.activateButton("down")
	case ModeModels:
		list := m.filteredModels()
		if len(list) == 0 {
			return m, nil
		}
		if up {
			if m.modelIdx > 0 {
				m.modelIdx--
			}
		} else if m.modelIdx < len(list)-1 {
			m.modelIdx++
		}
	case ModeAgents:
		rows := m.agentPickRows()
		if len(rows) == 0 {
			return m, nil
		}
		if up {
			if m.agentPickIdx > 0 {
				m.agentPickIdx--
			}
		} else if m.agentPickIdx < len(rows)-1 {
			m.agentPickIdx++
		}
	case ModeSettings:
		if m.setChoiceOpen {
			if up {
				if m.setChoiceIdx > 0 {
					m.setChoiceIdx--
				}
			} else if m.setChoiceIdx < len(m.setChoiceOpts)-1 {
				m.setChoiceIdx++
			}
			return m, nil
		}
		defs := m.settingDefs()
		if up {
			if m.setIdx > 0 {
				m.setIdx--
			}
		} else if m.setIdx < len(defs)-1 {
			m.setIdx++
		}
	case ModeRuns:
		if up {
			if m.runIdx > 0 {
				m.runIdx--
			}
		} else if m.runIdx < len(m.runs)-1 {
			m.runIdx++
		}
	case ModeSessions:
		if up {
			if m.sessionIdx > 0 {
				m.sessionIdx--
			}
		} else if m.sessionIdx < len(m.sessions)-1 {
			m.sessionIdx++
		}
	case ModeSummary:
		m.summaryPinned = false
		if up {
			if m.summaryScroll > 0 {
				m.summaryScroll--
			}
		} else {
			m.summaryScroll++
		}
	case ModeAgentDrill:
		if m.drillFilterOpen {
			delta := 1
			if up {
				delta = -1
			}
			m.moveFilterChooser(delta, true)
			return m, nil
		}
		if up {
			if m.drillScroll > 0 {
				m.drillScroll--
			}
		} else {
			m.drillScroll++
		}
	case ModeHelp:
		if up {
			if m.helpScroll > 0 {
				m.helpScroll--
			}
		} else {
			m.helpScroll++
		}
	case ModeDiff:
		if up {
			if m.diffScroll > 0 {
				m.diffScroll--
			}
		} else {
			m.diffScroll++
		}
	case ModeLogs:
		if up {
			if m.logsScroll > 0 {
				m.logsScroll--
			}
		} else {
			m.logsScroll++
		}
	case ModeSteer:
		if up {
			if m.steerScroll > 0 {
				m.steerScroll--
			}
		} else {
			m.steerScroll++
		}
	case ModeQueue:
		if up {
			if m.qIdx > 0 {
				m.qIdx--
			}
		} else if m.qState != nil && m.qIdx < len(m.qState.Items)-1 {
			m.qIdx++
		}
	case ModeQueueConsent:
		if up {
			if m.qConsentScroll > 0 {
				m.qConsentScroll--
			}
		} else {
			m.qConsentScroll++
		}
	case ModeRunning:
		if m.eventFilterOpen {
			delta := 1
			if up {
				delta = -1
			}
			m.moveFilterChooser(delta, false)
			return m, nil
		}
		if tab := m.effectiveRunTab(); tab != "activity" {
			sc := m.runTabScrollValue(tab)
			if up {
				sc--
			} else {
				sc++
			}
			m.setRunTabScroll(tab, sc)
			return m, nil
		}
		if m.activityFocus == 1 {
			if up {
				return m.activateButton("up")
			}
			return m.activateButton("down")
		}
		m.followSelAgent = false
		if up {
			m.narrowTopScroll = max(0, m.narrowTopScroll-1)
		} else {
			m.narrowTopScroll++
		}
	}
	return m, nil
}

// toggleAgentCollapsed folds/unfolds a node in the observed agent tree.
func (m *Model) toggleAgentCollapsed(id string) {
	if m.agentCollapsed == nil {
		m.agentCollapsed = map[string]bool{}
	}
	m.agentCollapsed[id] = !m.agentCollapsed[id]
	m.persistCollapsedAgents()
}

func (m *Model) syncCollapsedFromRun(run *state.Run) {
	m.agentCollapsed = map[string]bool{}
	if run == nil {
		return
	}
	for _, id := range run.CollapsedAgents {
		if id != "" {
			m.agentCollapsed[id] = true
		}
	}
}

func (m *Model) persistCollapsedAgents() {
	if m.run == nil {
		return
	}
	ids := make([]string, 0, len(m.agentCollapsed))
	for id, collapsed := range m.agentCollapsed {
		if collapsed {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	m.run.CollapsedAgents = ids
	if !m.isActiveRun(m.run) || m.activeRun == m.run {
		m.saveRunQuiet()
	}
}

// selectedAgentID selects an observed agent id and syncs the row index.
func (m *Model) selectedAgentID(id string) {
	m.selAgent = id
	m.agentIdx = 0
	for i, a := range m.agentRows() {
		if a.ID == id {
			m.agentIdx = i + 1
			break
		}
	}
	m.revealSelAgent = id != ""
	m.followSelAgent = id != ""
	m.timelineScroll = -1
}

func (m *Model) openDrillFor(id string) (tea.Model, tea.Cmd) {
	rows := m.agentRows()
	idx := 0
	found := false
	for i, a := range rows {
		if a.ID == id {
			idx = i
			found = true
			break
		}
	}
	if !found && len(rows) > 0 {
		idx = max(0, min(m.drillAgentIdx, len(rows)-1))
	}
	m.drillAgentIdx = idx
	m.drillScroll = 0
	m.drillFilter = "all"
	m.drillFilterIdx = 0
	m.closeFilterChoosers()
	m.mode = ModeAgentDrill
	return m, nil
}

// settingsZones/runZones are populated by their views for mouse selection.
var _ = redact.SanitizeLine

// agentsCompletedRemaining renders an explicit evidence section separating
// observed completions from remaining or unresolved work. Items wrap across
// lines rather than joining into one clipped line.
func agentsCompletedRemaining(run *state.Run, width int) []string {
	if run == nil {
		return nil
	}
	var completed, remaining []string
	for _, a := range run.AgentList() {
		switch a.Status {
		case state.AgentDone:
			completed = append(completed, "agent done: "+a.Name)
		case state.AgentFailed:
			msg := "agent failed: " + a.Name
			if a.Error != "" {
				msg += " (" + a.Error + ")"
			}
			remaining = append(remaining, msg)
		case state.AgentWaiting:
			remaining = append(remaining, "agent waiting: "+a.Name)
		case state.AgentActive:
			remaining = append(remaining, "agent active: "+a.Name)
		}
	}
	for _, step := range run.Steps {
		label := strings.TrimSpace(step.Label)
		if label == "" {
			label = fmt.Sprintf("step %d", step.Index)
		}
		if step.Status == "completed" {
			completed = append(completed, "step completed: "+label)
		} else {
			remaining = append(remaining, "step pending: "+label)
		}
	}
	for _, t := range run.Tests {
		status := strings.ToLower(t.Status)
		if strings.Contains(status, "pass") {
			completed = append(completed, "reported test pass: "+t.Name)
		} else if strings.Contains(status, "fail") {
			remaining = append(remaining, "reported test fail: "+t.Name)
		}
	}
	clean := func(v string) string { return redact.SanitizeLine(v) }
	var out []string
	addSection := func(prefix string, items []string) {
		if len(items) == 0 {
			return
		}
		w := max(8, width)
		for i, it := range items {
			head := prefix
			if i == 0 {
				head = prefix + " · "
			} else {
				head = strings.Repeat(" ", strWidth(prefix)) + " · "
			}
			lines := wrapPlain(clean(it), max(8, w-strWidth(head)))
			if len(lines) == 0 {
				lines = []string{""}
			}
			out = append(out, head+lines[0])
			for _, l := range lines[1:] {
				out = append(out, strings.Repeat(" ", strWidth(head))+l)
			}
		}
	}
	addSection("Completed", completed)
	addSection("Remaining", remaining)
	if len(out) == 0 {
		out = append(out, "Completed · none observed yet · Remaining · none observed yet")
	}
	return out
}
