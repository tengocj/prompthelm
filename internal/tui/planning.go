package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/app"
	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/git"
	"github.com/prompthelm/prompthelm/internal/planner"
	"github.com/prompthelm/prompthelm/internal/project"
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/routing"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
	"github.com/prompthelm/prompthelm/internal/storage"
)

func (m *Model) tickCmd(seq int) tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg {
		return tickMsg{seq: seq}
	})
}

func (m *Model) waitPlanEvent(ch <-chan event.Event, id int) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return nil
		}
		return planEventMsg{ev: ev, reqID: id}
	}
}

func (m *Model) waitRunEvent(ch <-chan event.Event, runID string) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return execClosedMsg{runID: runID}
		}
		return execEventMsg{ev: ev, runID: runID}
	}
}

// ---- Home ----

func (m *Model) updateHome(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == m.svc.Settings.Keys.Palette {
		m.openPalette()
		return m, nil
	}
	if (m.composer.Value() == "" || m.demoPrefill) && key == m.svc.Settings.Keys.Help {
		m.returnMod = ModeHome
		m.helpScroll = 0
		m.mode = ModeHelp
		return m, nil
	}
	if m.demoPrefill && key != "enter" {
		if key == "/" || (msg.Type == tea.KeyRunes && strings.HasPrefix(key, "/")) {
			// A leading slash replaces the demo suggestion so slash commands
			// work without clearing the prefill first.
			m.composer.Reset()
			m.demoPrefill = false
		} else if key == "esc" {
			m.demoPrefill = false
		} else {
			m.demoPrefill = false
		}
	}
	switch key {
	case "esc":
		if m.composer.Value() != "" {
			// Esc never destroys a typed request. ctrl+u is the explicit
			// clear; drafts are also persisted across restarts.
			if m.errMsg != "" {
				m.errMsg = ""
			}
			m.composer.Focus(true)
			m.saveDraft()
			return m, m.setStatus("Draft preserved — ctrl+u clears when ready")
		}
		if m.errMsg != "" {
			m.errMsg = ""
			return m, nil
		}
	case "ctrl+o":
		return m.openContext(ModeHome)
	}
	submitted := m.composer.HandleKey(msg)
	if submitted {
		val := strings.TrimSpace(m.composer.Value())
		if val == "" {
			return m, nil
		}
		if strings.HasPrefix(val, "/") {
			m.composer.Reset()
			m.demoPrefill = false
			m.saveDraft()
			return m.executeCommandFrom(parseSlash(val), ModeHome)
		}
		m.composer.Reset()
		m.demoPrefill = false
		m.saveDraft()
		m.startTask(val)
		return m, m.startPlanning(false, m.task)
	}
	if !m.demoPrefill {
		m.saveDraft()
	}
	return m, nil
}

func (m *Model) saveDraft() {
	if m.opt.Demo {
		return
	}
	// Draft persistence is best-effort: a read-only data directory must not
	// interrupt typing. The composer remains the source of truth in memory.
	_ = storage.SaveDraft(m.opt.Paths, m.composer.Value())
}

func (m *Model) restoreTaskToComposer() {
	if strings.TrimSpace(m.task) != "" && m.composer.Value() == "" {
		m.composer.SetValue(m.task)
	}
	m.composer.Focus(true)
	m.layoutComposers()
	m.saveDraft()
}

func parseSlash(val string) string {
	f := strings.Fields(val)
	if len(f) == 0 {
		return ""
	}
	name := strings.TrimPrefix(f[0], "/")
	return strings.ToLower(name)
}

func (m *Model) startTask(task string) {
	m.task = task
	m.demoPrefill = false
	m.transcript = []planner.Turn{{Role: "user", Text: task}}
	m.questions = nil
	m.questionsMsg = ""
	m.plannerBrief = nil
	m.prevPlannerBrief = nil
	m.briefUndo = nil
	m.brief = nil
	m.briefVersion = 0
	m.fieldIdx = 0
	m.approvalDirty = false
	m.approvalReason = ""
	m.approvalHash = ""
	m.pendingResume = nil
	m.clearSteeringState()
	m.plannerUsage = nil
	m.planEvents = nil
	m.handsFreeRounds = 0
	m.autoAnswers = nil
	run := m.svc.NewRun(m.now(), m.isDemoPlanner(), task)
	run.Planner = m.planner
	run.ExecutorModel = m.model
	run.AgentName = m.agent
	m.run = run
	m.saveRunQuiet()
}

func (m *Model) isDemoPlanner() bool {
	return m.planner == settings.PlannerDemo
}

func (m *Model) isDemoExecution() bool {
	if m.opt.Demo {
		return true
	}
	return m.planner == settings.PlannerDemo && (m.model == "" || m.model == "demo/synthetic")
}

func (m *Model) selectedContextPaths() []string {
	var out []string
	for p := range m.selected {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func (m *Model) selectedBytes() int64 {
	var total int64
	for _, c := range m.candidates {
		if m.selected[c.Path] {
			total += c.Size
		}
	}
	return total
}

// plannerProductLabel names the provider behind each planner CLI so first
// launch and returning sessions are explicit about what will run.
func plannerProductLabel(name string) string {
	switch name {
	case settings.PlannerCodex:
		return "OpenAI via Codex"
	case settings.PlannerClaude:
		return "Anthropic via Claude"
	case settings.PlannerDemo:
		return "Offline demo"
	default:
		if strings.TrimSpace(name) == "" {
			return "No planner selected"
		}
		return name
	}
}

func gitModeSummary(policy string) string {
	switch policy {
	case settings.GitPolicyEnd:
		return policy + " (commit after run)"
	case settings.GitPolicyStep:
		return policy + " (per verified step)"
	default:
		return policy + " (observe only)"
	}
}

func (m *Model) homePlannerStatus() string {
	glyph, _, line := m.capabilitySummary(m.planner)
	line = strings.TrimSpace(line)
	if i := strings.Index(line, " ("); i > 0 {
		line = line[:i]
	}
	if line == "" {
		return glyph
	}
	for _, mark := range []string{"✓", "✕", "▲", "○"} {
		if strings.HasPrefix(line, mark) {
			return line
		}
	}
	return glyph + " " + line
}

// homeMeta renders one aligned home metadata row, wrapping long values with a
// hanging indent so narrow terminals keep the complete value readable.
func (m *Model) homeMeta(label, value, note string) []string {
	const labelW = 11
	label = strings.TrimSpace(label)
	pad := label
	if len(pad) < labelW {
		pad += strings.Repeat(" ", labelW-len(pad))
	}
	if len(pad) > labelW {
		pad = pad[:labelW]
	}
	lines := wrapPlain(value+note, max(16, m.w-labelW))
	out := make([]string, 0, len(lines))
	for i, l := range lines {
		prefix := strings.Repeat(" ", labelW)
		if i == 0 {
			prefix = m.st.Muted.Render(pad)
		}
		style := m.st.Text
		if i > 0 {
			style = m.st.Subtle
		}
		out = append(out, prefix+style.Render(strings.TrimSpace(l)))
	}
	return out
}

func displayWorkspacePath(path string) string {
	path = redact.SanitizeLine(path)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		home = strings.TrimRight(home, "/")
		if path == home {
			return "~"
		}
		if strings.HasPrefix(path, home+"/") {
			return "~" + strings.TrimPrefix(path, home)
		}
	}
	return path
}

func (m *Model) viewHome() string {
	compact := m.w < 76 || m.h < 24
	title := m.st.Title.Render("What should we build?")
	if compact && (m.opt.Demo || m.isDemoPlanner()) {
		// Keep the guided-demo notice visible at 64x20 without spending a
		// separate body row and pushing the composer below the fold.
		title += m.st.Accent.Render(" · Offline guided demo")
	}
	body := []string{title}
	statusLines := m.homeStatusLines(max(10, m.w-1), compact)
	body = append(body, statusLines...)
	if !compact && !(m.running && m.activeRun != nil) {
		body = append(body, "")
	}

	plannerName := m.planner
	if strings.TrimSpace(plannerName) == "" {
		plannerName = settings.PlannerDemo
	}
	plannerValue := plannerProductLabel(plannerName) + " (" + plannerName + ")"
	plannerStatus := m.homePlannerStatus()
	ocGlyph, _, ocLine := m.openCodeSummary()
	if i := strings.Index(ocLine, " ("); i > 0 {
		ocLine = ocLine[:i]
	}
	model := m.model
	if model == "" {
		model = "(choose in /model before executing)"
	}
	if m.isDemoExecution() {
		model = "demo/synthetic (offline)"
	}
	route := m.currentRouting()
	agent, agentNote := routingAgentDisplay(m.agent, "demo/synthetic", route)
	shortAgentNote := ""
	switch {
	case routing.IsAuto(m.agent) && route.Mode == routing.ModeAsk:
		shortAgentNote = " · auto needs discovery"
	case routing.IsAuto(m.agent) && route.Mode == routing.ModeFallback:
		shortAgentNote = " · auto fallback"
	case routing.IsAuto(m.agent):
		shortAgentNote = " · auto"
	default:
		shortAgentNote = " · manual"
	}
	ctx := fmt.Sprintf("%d file(s) · %s", len(m.selected), humanSize(m.selectedBytes()))
	policy := "permissions " + m.svc.Settings.Permissions + " · Git mode " + gitModeSummary(gitPolicyLabel(m.svc.Settings))
	if compact {
		// Compact rows keep every required fact plus the composer visible at
		// 64x20. Secondary hints are available through /model, /agents and
		// /context instead of being repeated inline.
		shortOC := ocLine
		if m.opt.Demo {
			shortOC = "offline demo simulation"
		}
		body = append(body, m.homeMeta("Planner", plannerValue+" · "+plannerStatus, "")...)
		body = append(body, m.homeMeta("Executor", "OpenCode · "+ocGlyph+" "+shortOC, "")...)
		body = append(body, m.homeMeta("Workspace", displayWorkspacePath(m.workspace), "")...)
		body = append(body, m.homeMeta("Model", model, "")...)
		body = append(body, m.homeMeta("Agent", agent, shortAgentNote)...)
		body = append(body, m.homeMeta("Context", ctx+" · /context", "")...)
		body = append(body, m.homeMeta("Policy", policy, "")...)
		if m.handsFreeEnabled() || m.handsFreeScope() != "global" {
			body = append(body, m.homeMeta("Setup", m.handsFreeSummary(), "")...)
		}
		body = append(body, m.homeMeta("Data", "planner: selected context only · executor: workspace + exact prompt", "")...)
	} else {
		body = append(body, m.homeMeta("Planner", plannerValue, " · "+plannerStatus)...)
		body = append(body, m.homeMeta("Executor", "OpenCode", " · "+ocGlyph+" "+ocLine)...)
		body = append(body, m.homeMeta("Workspace", displayWorkspacePath(m.workspace), "")...)
		body = append(body, m.homeMeta("Model", model, " · /model to change")...)
		body = append(body, m.homeMeta("Agent", agent, agentNote+" · /agents to choose")...)
		body = append(body, m.homeMeta("Context", ctx, " · /context to choose · planner reads only selected files")...)
		body = append(body, m.homeMeta("Policy", policy, "")...)
		if m.handsFreeEnabled() || m.handsFreeScope() != "global" {
			body = append(body, m.homeMeta("Setup", m.handsFreeSummary(), " · /hands-free toggles session")...)
		}
		body = append(body, m.homeMeta("Data", "planner: selected context only · executor: workspace + exact approved prompt", "")...)
	}
	if len(m.transcript) > 0 {
		if m.brief != nil {
			body = append(body, m.st.Muted.Render("Conversation ")+m.st.Text.Render(fmt.Sprintf("%d turn(s) · /brief reopens the ready brief", len(m.transcript))))
		} else {
			body = append(body, m.st.Muted.Render("Conversation ")+m.st.Text.Render(fmt.Sprintf("%d turn(s) · submit a task to plan again", len(m.transcript))))
		}
	}
	if (m.opt.Demo || m.isDemoPlanner()) && !compact {
		body = append(body, m.st.Accent.Render("Offline guided demo — synthetic planner + executor, no network or CLI needed."))
	}
	if m.svc.ProjectOK && !m.svc.Trusted {
		body = append(body, m.st.Warning.Render("▲ Repository settings present but untrusted — /trust to review (.prompthelm/config.json)"))
	}
	if !compact && len(statusLines) <= 1 {
		body = append(body, "")
	}

	// Composer block with a restrained focus rule.
	compLines := strings.Split(m.composer.View(m.st), "\n")
	for i, l := range compLines {
		prefix := "  "
		if m.composer.Focused() && i == 0 {
			prefix = m.st.Accent.Render("▸ ")
		} else {
			prefix = m.st.Subtle.Render("│ ")
		}
		body = append(body, prefix+l)
	}
	composerHint := "  ── enter plan · ctrl+j newline · paste supported · /help commands"
	if strWidth(composerHint) > m.w {
		composerHint = "  ── enter plan · ctrl+j newline · paste ok · /help commands"
		if strWidth(composerHint) > m.w {
			composerHint = clipPlain(composerHint, max(8, m.w))
		}
	}
	body = append(body, m.st.Subtle.Render(composerHint))
	hints := "type a task or /command · ctrl+k palette · ctrl+o context · /help"
	return m.frame(body, hints)
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// ---- Planning lifecycle ----

func (m *Model) ensureProjectProfile() *project.Profile {
	profile := m.loadProjectProfile()
	m.projectProfile = profile
	return profile
}

func (m *Model) loadProjectProfile() *project.Profile {
	if strings.TrimSpace(m.workspace) == "" {
		return nil
	}
	dataDir := ""
	if m.opt.Paths.DataDir != "" {
		dataDir = m.opt.Paths.DataDir
	}
	cfg := strings.Join([]string{m.planner, m.plannerModel, gitPolicyLabel(m.svc.Settings)}, "\x00")
	p, _, err := project.LoadOrDiscover(context.Background(), m.workspace, project.Options{DataDir: dataDir, ConfigFingerprint: cfg})
	if err != nil {
		return nil
	}
	return &p
}

func (m *Model) projectProfilePrompt() string {
	p := m.ensureProjectProfile()
	if p == nil {
		return ""
	}
	return p.PromptSection(m.selectedContextPaths())
}

func (m *Model) startPlanning(revision bool, taskForRequest string) tea.Cmd {
	files, err := app.ReadContextFiles(m.workspace, m.selectedContextPaths())
	if err != nil {
		return m.setError("context: " + err.Error())
	}
	base := filepath.Join(m.opt.Paths.DataDir, "tmp")
	dir, err := app.PrepareIsolatedDir(base, files)
	if err != nil {
		return m.setError("planner dir: " + err.Error())
	}
	adapter, err := app.PlannerFor(m.planner)
	if err != nil {
		_ = os.RemoveAll(dir)
		return m.setError(err.Error())
	}
	transcript := append([]planner.Turn(nil), m.transcript...)
	req := planner.Request{
		Task:        taskForRequest,
		Transcript:  transcript,
		IsolatedDir: dir,
		Context:     files,
		Revision:    revision,
		GitPolicy:   gitPolicyLabel(m.svc.Settings),
	}
	req.ProjectProfile = m.projectProfilePrompt()
	if !m.isDemoPlanner() {
		req.Model = m.plannerModel
	}
	if revision && m.brief != nil {
		prev := m.brief.Clone()
		req.PreviousBrief = &prev
	}
	if m.followUpActive() {
		req.FollowUp = m.followUpContext
		if req.PreviousBrief == nil {
			if m.followUpSourceBrief != nil {
				prev := m.followUpSourceBrief.Clone()
				req.PreviousBrief = &prev
			} else if m.pendingResume != nil && m.pendingResume.Brief != nil {
				prev := m.pendingResume.Brief.Clone()
				req.PreviousBrief = &prev
			}
		}
	}
	m.planID++
	id := m.planID
	ch := make(chan event.Event, 256)
	m.planCh = ch
	req.OnEvent = func(e event.Event) {
		select {
		case ch <- e:
		default:
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelPlan = cancel
	m.planElapsed = m.now()
	m.resetPlanningLifecycle()
	m.errMsg = ""
	m.status = ""
	m.mode = ModeThinking
	m.beginKeepAwakeWorkload("plan:" + strconv.Itoa(id))
	m.tickSeq++
	seq := m.tickSeq
	planCmd := func() tea.Msg {
		resp, perr := adapter.Plan(ctx, req)
		close(ch)
		_ = os.RemoveAll(dir)
		return planDoneMsg{resp: resp, err: perr, reqID: id, revision: revision}
	}
	return tea.Batch(m.waitPlanEvent(ch, id), planCmd, m.tickCmd(seq))
}

func (m *Model) handsFreeFallbackBrief() brief.Brief {
	task := strings.TrimSpace(m.task)
	if task == "" {
		task = "Complete the requested task"
	}
	title := task
	if r := []rune(title); len(r) > 52 {
		title = string(r[:51]) + "…"
	}
	paths := m.selectedContextPaths()
	b := brief.Brief{
		Title:     title,
		Objective: task,
		Steps: []string{
			"Inspect the workspace files and existing tests relevant to the objective.",
			"Implement the smallest coherent change satisfying the objective.",
			"Add or update focused tests and run validation.",
		},
		AcceptanceCriteria: []string{"The objective is implemented and verified by reported tests."},
		Tests:              []string{"Run the repository's documented test command."},
		CommitPolicy:       brief.CommitPolicyText(gitPolicyLabel(m.svc.Settings)),
		Assumptions: append([]string{
			"Hands-free mode resolved clarifying questions with safe defaults after repeated rounds.",
		}, m.autoAnswers...),
		Risks: []string{"Risk: ambiguous requirements were resolved by assumption; verify against the task."},
		FinalReport: []string{
			"Summarize changed files and behavior.",
			"Report tests actually run and their results.",
		},
	}
	if len(paths) > 0 {
		b.Scope = []string{"Selected context: " + strings.Join(paths, ", ")}
	} else {
		b.Assumptions = append(b.Assumptions, "No context files were selected; inspect the repository before editing.")
	}
	b.Normalize()
	return b
}

func (m *Model) handlePlanDone(msg planDoneMsg) tea.Cmd {
	if msg.err != nil {
		if m.qClaim != nil {
			m.pauseQueueClaim("queued planning failed — review before resuming")
		}
		if msg.revision && m.brief != nil {
			m.mode = ModeBrief
		} else if m.followUpActive() {
			// Keep the typed follow-up draft and source run intact.
			m.leaveFollowUpToSteer()
		} else {
			m.mode = ModeHome
			m.composer.Focus(true)
		}
		return m.setError("planning " + m.planner + " failed: " + redact.SanitizeLine(msg.err.Error()))
	}
	resp := msg.resp
	if resp.Usage != nil {
		m.plannerUsage = resp.Usage
	}
	reply := resp.Reply
	if reply.Kind == "questions" && m.handsFreeEnabled() && !m.followUpActive() {
		// Hands-free resolves necessary clarifications with explicit
		// assumptions. After three rounds it explicitly asks for a brief and,
		// if the planner still asks, synthesizes a scoped brief so the flow
		// never blocks on manual input.
		questionsText := strings.Join(reply.Questions, "\n")
		m.transcript = append(m.transcript, planner.Turn{Role: "planner", Text: questionsText})
		switch {
		case m.handsFreeRounds < 3:
			m.questions = reply.Questions
			m.questionsMsg = redact.Clean(reply.Message)
			m.handsFreeRounds++
			assumption := m.handsFreeAssumption(reply.Questions)
			m.autoAnswers = append(m.autoAnswers, assumption)
			m.transcript = append(m.transcript, planner.Turn{Role: "user", Text: assumption})
			if m.run != nil {
				m.run.Planner = m.planner
				m.run.HandsFree = true
				m.run.Append(event.Event{Type: event.Info, Source: "prompthelm", Name: "hands-free", Status: "assumption", Text: "hands-free setup assumed: " + assumption}, m.svc.Settings.Retention.MaxEvents)
				m.saveRunQuiet()
			}
			m.mode = ModeThinking
			m.planElapsed = m.now()
			return m.startPlanning(false, m.planTask())
		case m.handsFreeRounds == 3:
			m.handsFreeRounds++
			assumption := m.handsFreeAssumption(reply.Questions)
			m.autoAnswers = append(m.autoAnswers, assumption)
			m.transcript = append(m.transcript, planner.Turn{Role: "user", Text: "No more questions — return the brief now using safe defaults and these assumptions: " + assumption})
			m.mode = ModeThinking
			m.planElapsed = m.now()
			return m.startPlanning(false, m.planTask())
		default:
			m.autoAnswers = append(m.autoAnswers, m.handsFreeAssumption(reply.Questions))
			fb := m.handsFreeFallbackBrief()
			reply.Kind = "brief"
			reply.Brief = &fb
			reply.Message = "Hands-free fallback brief after repeated clarifications."
		}
	}
	switch reply.Kind {
	case "questions":
		m.questions = reply.Questions
		m.questionsMsg = redact.Clean(reply.Message)
		m.transcript = append(m.transcript, planner.Turn{Role: "planner", Text: strings.Join(reply.Questions, "\n")})
		m.answer.Reset()
		m.layoutComposers()
		m.answer.Focus(true)
		m.composer.Focus(false)
		m.mode = ModeQuestions
		m.errMsg = ""
		return nil
	case "brief":
		if reply.Brief == nil {
			m.mode = ModeHome
			return m.setError("planner returned an empty brief")
		}
		if msg.revision {
			if m.brief != nil {
				// Preserve the edited brief for comparison and undo; the
				// planner saw this edited copy as its previous brief.
				m.pushBriefUndo("planner revision")
				m.prevPlannerBrief = cloneBriefPtr(m.brief)
			} else if m.plannerBrief != nil {
				m.prevPlannerBrief = m.plannerBrief
			}
		} else {
			m.prevPlannerBrief = nil
		}
		b := reply.Brief.Clone()
		b.Normalize()
		// Align generated prose with the runtime Git policy PromptHelm
		// enforces; the executor must not create conflicting commits.
		b.CommitPolicy = brief.CommitPolicyText(gitPolicyLabel(m.svc.Settings))
		m.plannerBrief = &b
		work := b.Clone()
		m.brief = &work
		m.briefVersion++
		m.fieldIdx = 0
		m.approvalDirty = false
		m.approvalReason = ""
		m.approvalHash = ""
		m.prompt = m.executionPrompt()
		m.questions = nil
		if reply.Message != "" {
			m.transcript = append(m.transcript, planner.Turn{Role: "planner", Text: redact.Clean(reply.Message)})
		}
		if m.run == nil {
			m.run = m.svc.NewRun(m.now(), m.isDemoPlanner(), m.task)
		}
		if m.pendingResume == nil {
			runBrief := work.Clone()
			m.run.Brief = &runBrief
			m.run.Prompt = m.prompt
			m.run.PromptHash = event.Hash(m.prompt)
			m.run.Planner = m.planner
			m.run.Status = state.StatusReady
			m.run.UpdatedAt = m.now()
			m.saveRunQuiet()
		}
		m.mode = ModeBrief
		m.errMsg = ""
		if m.followUpActive() {
			if m.qClaim != nil && m.handsFreeEnabled() {
				if handled, cmd := m.queueAutoApproveFollowUp(); handled {
					return cmd
				}
			}
			// Follow-up refinements land in the editable brief so the operator
			// sees changes and can edit/revise before approving.
			return m.setStatus(fmt.Sprintf("Follow-up refined by %s (brief v%d) — review changes, edit/revise, or approve; source approval reset", m.planner, m.briefVersion))
		}
		if m.handsFreeEnabled() {
			cp := m.brief.Clone()
			cp.Normalize()
			if err := cp.Validate(); err == nil && (m.isDemoExecution() || m.model != "") {
				m.brief = &cp
				m.enterApproval()
				if !m.handsFreeTrusted() {
					if m.qClaim != nil {
						m.pauseQueueClaim("hands-free batch needs a trusted workspace")
					}
					return m.setStatus("Hands-free setup needs a trusted workspace — trust it in /settings (t) or approve manually")
				}
				if route := m.currentRouting(); route.Mode == routing.ModeAsk {
					m.invalidateApproval("auto agent routing needs fresh discovery")
					if m.qClaim != nil {
						m.pauseQueueClaim("auto agent routing needs fresh discovery (" + route.Reason + ")")
					}
					return tea.Batch(m.setStatus("Auto agent routing needs fresh discovery ("+route.Reason+") — refreshing; review /queue"), m.discoverAgentsCmd())
				}
				// Revalidate consent immediately before launching: the mode must
				// still be opted in, the workspace trusted, and the approved
				// fingerprint unchanged since the review snapshot.
				consentHash := m.approvalHash
				if !m.handsFreeEnabled() || !m.handsFreeTrusted() || consentHash == "" || consentHash != m.approvalFingerprint() {
					m.invalidateApproval("hands-free consent changed before launch")
					if m.qClaim != nil {
						m.pauseQueueClaim("hands-free consent changed before launch")
					}
					return m.setStatus("Hands-free consent changed — reconfirm approval before running")
				}
				m.tickSeq++
				return tea.Batch(m.setStatus("Hands-free setup — brief auto-approved; running"), m.startRun(m.tickSeq))
			}
			if err := cp.Validate(); err == nil && !m.isDemoExecution() && m.model == "" {
				if m.qClaim != nil {
					m.pauseQueueClaim("queued item needs a destination model")
				}
				return m.setError("Hands-free setup needs a destination model — press m to choose one, then approve")
			}
		}
		if m.qClaim != nil && m.handsFreeEnabled() && !m.running {
			m.pauseQueueClaim("hands-free queued brief could not auto-launch — review before resuming")
			return m.setError("Queue paused: hands-free queued brief could not auto-launch")
		}
		return m.setStatus(fmt.Sprintf("Brief ready (v%d) — review, edit, or approve", m.briefVersion))
	}
	m.mode = ModeHome
	return m.setError("planner returned an unexpected reply")
}

func (m *Model) updateThinking(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		if m.followUpActive() {
			return m.cancelFollowUpPlanning("Follow-up planning cancelled — draft preserved; source run unchanged")
		}
		m.cancelPlanningWorkload()
		m.planID++
		m.mode = ModeHome
		m.restoreTaskToComposer()
		if m.qClaim != nil {
			m.pauseQueueClaim("queued planning cancelled — review before resuming")
		}
		return m, m.setStatus("Planning cancelled — task restored to composer")
	}
	return m, nil
}

func (m *Model) viewThinking() string {
	spinner := []string{"◐", "◓", "◑", "◒"}
	frame := spinner[m.spinnerFrame%len(spinner)]
	elapsed := elapsedClock(m.now().Sub(m.planElapsed))
	title := frame + " Planning with " + m.planner + "…"
	if m.followUpActive() {
		title = frame + " Refining follow-up with " + m.planner + "…"
	}
	body := []string{
		m.st.Title.Render(title),
		"",
		m.st.Text.Render(fmt.Sprintf("Elapsed %s · read-only · tool-restricted · isolated directory", elapsed)),
		m.st.Muted.Render(fmt.Sprintf("Context: %d file(s) · %s copied into a clean temp dir", len(m.selected), humanSize(m.selectedBytes()))),
		m.st.Muted.Render("The planner never sees your working tree unless you selected files."),
	}
	if m.followUpActive() && m.pendingResume != nil {
		target := redact.SanitizeLine(m.pendingResume.ID)
		body = append(body, m.st.Accent.Render("Follow-up refinement uses sanitized evidence from run "+target+" (original intent, completed/remaining/failed/blocked, tests, Git paths)."))
		body = append(body, m.st.Muted.Render("Completed work is preserved; the refined brief stays editable before approval."))
	}
	body = append(body, m.planningLifecycleLines(max(10, m.w-2), m.now())...)
	if m.keepAwakeVisible() {
		body = append(body, m.st.Muted.Render(clipPlain(m.keepAwakeStatusLine(), max(10, m.w-2))))
	}
	if m.isDemoPlanner() {
		body = append(body, m.st.Accent.Render("Offline demo planner — deterministic scripted reply, no model call."))
	} else {
		body = append(body, m.st.Muted.Render("Exact payload is viewable from the composer with /preview."))
	}
	body = append(body, "")
	if len(m.planEvents) > 0 {
		body = append(body, m.st.Heading.Render("Observed planner activity"))
		for _, l := range m.planEvents {
			body = append(body, m.st.Subtle.Render(clipPlain(l, max(10, m.w-2))))
		}
	} else {
		body = append(body, m.st.Subtle.Render("Waiting for the first observed planner event…"))
	}
	return m.frame(body, "esc or ctrl+c cancel planning")
}

func (m *Model) updateQuestions(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "esc" {
		m.answer.Focus(false)
		if m.followUpActive() {
			return m.cancelFollowUpPlanning("Follow-up clarification cancelled — draft preserved; source run unchanged")
		}
		m.mode = ModeHome
		m.restoreTaskToComposer()
		if m.qClaim != nil {
			m.pauseQueueClaim("queued clarification cancelled — review before resuming")
		}
		return m, m.setStatus("Clarification cancelled — task restored to composer")
	}
	if m.answer.HandleKey(msg) {
		val := strings.TrimSpace(m.answer.Value())
		if val == "" {
			return m, nil
		}
		m.answer.Reset()
		m.answer.Focus(false)
		m.transcript = append(m.transcript, planner.Turn{Role: "user", Text: val})
		if m.run != nil && !m.followUpActive() {
			m.run.Planner = m.planner
		}
		return m, m.startPlanning(false, m.planTask())
	}
	return m, nil
}

func (m *Model) viewQuestions() string {
	title := "The planner needs a little context"
	if m.followUpActive() {
		title = "The planner needs a little context for your follow-up"
	}
	body := []string{m.st.Title.Render(title)}
	if m.questionsMsg != "" {
		body = append(body, m.st.Muted.Render(clipPlain(redact.Clean(m.questionsMsg), max(10, m.w-2))))
	}
	body = append(body, "")
	for i, q := range m.questions {
		for j, line := range wrapPlain(fmt.Sprintf("%d. %s", i+1, redact.Clean(q)), max(10, m.w-4)) {
			if j == 0 {
				body = append(body, m.st.Accent.Render("◆ ")+m.st.Text.Render(line))
			} else {
				body = append(body, "  "+m.st.Text.Render(line))
			}
		}
	}
	body = append(body, "")
	body = append(body, m.st.Muted.Render("Your answer (multiline paste supported; ctrl+j newline):"))
	compLines := strings.Split(m.answer.View(m.st), "\n")
	for i, l := range compLines {
		prefix := m.st.Subtle.Render("│ ")
		if m.answer.Focused() && i == 0 {
			prefix = m.st.Accent.Render("▸ ")
		}
		body = append(body, prefix+l)
	}
	return m.frame(body, "enter send answer · ctrl+j newline · esc cancel · ctrl+c cancel")
}

// ---- Brief ----

// briefSnapshot stores the editable brief and its provenance so undo restores
// both the exact text and the diff baseline it was compared against.
type briefSnapshot struct {
	Brief            *brief.Brief
	PlannerBrief     *brief.Brief
	PrevPlannerBrief *brief.Brief
	Label            string
}

func cloneBriefPtr(b *brief.Brief) *brief.Brief {
	if b == nil {
		return nil
	}
	c := b.Clone()
	return &c
}

func (m *Model) pushBriefUndo(label string) {
	if m.brief == nil {
		return
	}
	m.briefUndo = append(m.briefUndo, briefSnapshot{
		Brief:            cloneBriefPtr(m.brief),
		PlannerBrief:     cloneBriefPtr(m.plannerBrief),
		PrevPlannerBrief: cloneBriefPtr(m.prevPlannerBrief),
		Label:            label,
	})
	if len(m.briefUndo) > 20 {
		m.briefUndo = m.briefUndo[len(m.briefUndo)-20:]
	}
}

// executionPrompt returns the exact single prompt shown for approval, copied
// to the clipboard, saved, and passed to the executor. For a resume it wraps
// the current brief in the continuation instruction without double-wrapping.
func (m *Model) executionPrompt() string {
	if m.brief == nil {
		return redact.Clean(m.prompt)
	}
	rendered := redact.Clean(m.brief.Render())
	base := redact.Clean(m.appendDelegationGuidance(rendered))
	if m.pendingResume != nil {
		old := m.pendingResume
		basePrompt := redact.Clean(old.Prompt)
		if basePrompt == "" {
			if old.Brief != nil {
				basePrompt = redact.Clean(old.Brief.Render())
			} else {
				basePrompt = base
			}
		}
		// Re-render when the brief changed or delegation guidance is active so
		// the prompt/hash always reflect the current delegation configuration.
		if old.Brief == nil || rendered != redact.Clean(old.Brief.Render()) || base != rendered {
			basePrompt = base
		}
		if m.steerFollowUp != "" {
			resume := m.continuationMode == "session"
			return redact.Clean(app.SteerPrompt(base, m.steerFollowUp, resume, m.continuationReason))
		}
		if strings.HasPrefix(basePrompt, "Continue the approved brief") {
			return redact.Clean(basePrompt)
		}
		return redact.Clean(app.ResumePrompt(basePrompt, true))
	}
	return base
}

// syncBriefPrompt reconciles the brief, exact prompt, approval fingerprint,
// planning placeholder run/history, and copy/preview inputs after an edit.
func (m *Model) syncBriefPrompt() {
	if m.brief == nil {
		return
	}
	if m.pendingResume != nil && m.steerFollowUp != "" {
		m.syncSteeringContinuation()
	}
	m.prompt = m.executionPrompt()
	if m.run != nil && !m.running && m.pendingResume == nil {
		rb := m.brief.Clone()
		m.run.Brief = &rb
		m.run.Prompt = m.prompt
		m.run.PromptHash = event.Hash(m.prompt)
		m.run.Status = state.StatusReady
		m.run.UpdatedAt = m.now()
		m.saveRunQuiet()
	}
}

func (m *Model) undoBriefChange() (bool, string) {
	if len(m.briefUndo) == 0 {
		return false, "Nothing to undo"
	}
	entry := m.briefUndo[len(m.briefUndo)-1]
	m.briefUndo = m.briefUndo[:len(m.briefUndo)-1]
	m.brief = cloneBriefPtr(entry.Brief)
	m.plannerBrief = cloneBriefPtr(entry.PlannerBrief)
	m.prevPlannerBrief = cloneBriefPtr(entry.PrevPlannerBrief)
	m.briefVersion++
	m.invalidateApproval("brief undo: " + entry.Label)
	m.syncBriefPrompt()
	return true, fmt.Sprintf("Undid %s (brief v%d)", entry.Label, m.briefVersion)
}

func equalBrief(a, b *brief.Brief) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Render() == b.Render()
}

func (m *Model) updateBrief(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	fields := m.briefFields()
	switch msg.String() {
	case "up", "k":
		if m.fieldIdx > 0 {
			m.fieldIdx--
		}
	case "down", "j":
		if m.fieldIdx < len(fields)-1 {
			m.fieldIdx++
		}
	case "home":
		m.fieldIdx = 0
	case "end":
		m.fieldIdx = len(fields) - 1
	case "pgup":
		m.fieldIdx -= 3
		if m.fieldIdx < 0 {
			m.fieldIdx = 0
		}
	case "pgdown":
		m.fieldIdx += 3
		if m.fieldIdx >= len(fields) {
			m.fieldIdx = len(fields) - 1
		}
	case "e", "enter":
		if m.brief == nil {
			return m, nil
		}
		m.editField = fields[m.fieldIdx]
		m.editor.Reset()
		m.editor.SetValue(m.brief.Get(m.editField))
		m.editor.SetWidth(max(8, m.w-2))
		m.editor.SetMaxLines(12)
		m.editor.Focus(true)
		m.mode = ModeBriefEdit
		m.errMsg = ""
	case "a":
		if m.brief == nil {
			return m, nil
		}
		cp := m.brief.Clone()
		cp.Normalize()
		if err := cp.Validate(); err != nil {
			return m, m.setError(err.Error() + " — press e to edit the objective")
		}
		m.brief = &cp
		m.enterApproval()
		return m, nil
	case "u":
		if ok, msg := m.undoBriefChange(); ok {
			return m, m.setStatus(msg)
		} else {
			return m, m.setStatus(msg)
		}
	case "r":
		if m.brief == nil {
			return m, nil
		}
		m.revise.Reset()
		m.revise.SetWidth(max(8, m.w-2))
		m.revise.SetMaxLines(5)
		m.revise.Focus(true)
		m.mode = ModeRevise
		m.errMsg = ""
	case "d":
		m.openBriefDiff()
	case "c":
		if m.brief == nil {
			return m, nil
		}
		if err := app.CopyToClipboard(m.executionPrompt()); err != nil {
			return m, m.setError(err.Error())
		}
		return m, m.setStatus("Copied the exact execution prompt to the clipboard")
	case "s":
		if m.brief == nil {
			return m, nil
		}
		return m, m.saveBrief()
	case "p":
		return m.openPreview(ModeBrief)
	case "v":
		m.openExactPrompt(ModeBrief)
		return m, nil
	case "h":
		return m, m.setStatus(m.toggleHandsFree())
	case "esc":
		if m.followUpActive() {
			m.leaveFollowUpToSteer()
			if m.qClaim != nil {
				m.pauseQueueClaim("queued follow-up review cancelled — review before resuming")
			}
			return m, m.setStatus("Follow-up cancelled — draft preserved; source run unchanged")
		}
		m.brief = nil
		m.mode = ModeHome
		m.restoreTaskToComposer()
		return m, m.setStatus("Brief cancelled — task restored to composer")
	}
	return m, nil
}

func (m *Model) briefFields() []brief.Field {
	if m.brief == nil {
		return (&brief.Brief{}).Fields()
	}
	return m.brief.Fields()
}

func promptDiffText(fromText, toText string) string {
	var sb strings.Builder
	changes := 0
	for _, l := range brief.DiffLines(fromText, toText) {
		if l.Op == ' ' {
			continue
		}
		changes++
		fmt.Fprintf(&sb, "%c %s\n", l.Op, redact.SanitizeLine(l.Text))
	}
	if changes == 0 {
		sb.WriteString("(no changes)\n")
	}
	return sb.String()
}

func (m *Model) openBriefDiff() {
	if m.brief == nil {
		return
	}
	var from *brief.Brief
	title := "Brief diff"
	switch {
	case !equalBrief(m.brief, m.plannerBrief) && m.plannerBrief != nil:
		from = m.plannerBrief
		title = "Brief diff — edits since planner output ( - planner · + current )"
	case m.followUpActive() && strings.TrimSpace(m.followUpBaseline) != "":
		m.diffText = promptDiffText(m.followUpBaseline, m.executionPrompt())
		m.diffTitle = "Follow-up diff — changes vs approved source prompt ( - approved · + refined )"
		m.diffStyled = true
		m.diffReturn = ModeBrief
		m.diffScroll = 0
		m.mode = ModeDiff
		return
	case m.prevPlannerBrief != nil:
		from = m.prevPlannerBrief
		title = "Brief diff — planner revision ( - previous · + revised )"
	default:
		from = nil
		title = "Brief diff — initial brief (no previous version)"
	}
	m.diffText = brief.Diff(from, *m.brief)
	m.diffTitle = title
	m.diffStyled = true
	m.diffReturn = ModeBrief
	m.diffScroll = 0
	m.mode = ModeDiff
}

func (m *Model) saveBrief() tea.Cmd {
	if m.brief == nil {
		return nil
	}
	if m.run == nil {
		m.run = m.svc.NewRun(m.now(), m.isDemoPlanner(), m.task)
	}
	dir := filepath.Join(m.opt.Paths.DataDir, "briefs")
	id := m.run.ID
	if m.pendingResume != nil {
		// Never overwrite the source run's saved brief with continuation text.
		id = m.pendingResume.ID + "-follow-up"
	}
	path := filepath.Join(dir, id+".md")
	if err := storage.AtomicWriteFile(path, []byte(m.executionPrompt()), 0o600); err != nil {
		return m.setError("save brief: " + err.Error())
	}
	return m.setStatus("Brief saved: " + path)
}

func (m *Model) viewBrief() string {
	if m.brief == nil {
		return m.frame([]string{m.st.Muted.Render("No brief loaded.")}, "esc back")
	}
	body := []string{}
	meta := fmt.Sprintf("Planner: %s · brief v%d · editable copy", m.planner, m.briefVersion)
	if m.plannerUsage != nil && m.plannerUsage.Known() {
		meta += " · planner " + m.usageBrief(*m.plannerUsage)
	}
	body = append(body, m.st.Title.Render("Review the execution brief"))
	body = append(body, m.st.Muted.Render(clipPlain(meta, max(10, m.w-2))))
	if m.followUpActive() {
		width := max(10, m.w-2)
		prevApproval := "(none recorded)"
		srcID := "source run"
		if target := m.pendingResume; target != nil {
			srcID = redact.SanitizeLine(target.ID)
			if target.ApprovalHash != "" {
				prevApproval = shortHash(target.ApprovalHash)
			}
		}
		prov := []string{
			"Follow up of " + srcID + " · refined by " + m.planner + " from sanitized evidence",
			"Original follow-up: " + redact.Clean(m.steerFollowUp),
		}
		if m.continuationMode == "session" {
			prov = append(prov, "Continuation: resume recorded session (consent on approve) — "+redact.Clean(m.continuationReason))
		} else {
			prov = append(prov, "Continuation: fresh continuation — "+redact.Clean(m.continuationReason))
		}
		prov = append(prov, "Approval reset — source approval "+prevApproval+" is not reused; approve this refined prompt to launch")
		for _, p := range prov {
			for _, l := range wrapPlain(p, width) {
				body = append(body, m.st.Subtle.Render(l))
			}
		}
		delta, added, removed := steerDelta(m.followUpBaseline, m.prompt)
		line := fmt.Sprintf("Changes vs approved source prompt: +%d added · -%d removed line(s) · d full diff", added, removed)
		for _, l := range wrapPlain(line, width) {
			body = append(body, m.st.Muted.Render(l))
		}
		for i, l := range delta {
			if i >= 3 {
				for _, ml := range wrapPlain(fmt.Sprintf("… %d more changed line(s) — press d for full diff", len(delta)-3), width) {
					body = append(body, m.st.Muted.Render(ml))
				}
				break
			}
			style := m.st.Text.Render
			if strings.HasPrefix(l, "+ ") {
				style = m.st.Success.Render
			} else if strings.HasPrefix(l, "- ") {
				style = m.st.Warning.Render
			}
			for _, w := range wrapPlain(l, width) {
				body = append(body, style(clipANSI(w, width)))
			}
		}
	}
	body = append(body, "")
	fields := m.briefFields()
	changed := !equalBrief(m.brief, m.plannerBrief)
	var fieldLines []string
	var fieldRows []int
	selStart, selEnd := 0, 0
	for i, f := range fields {
		first := len(fieldLines)
		label := brief.Label(f)
		val := m.brief.Get(f)
		if f == brief.FieldCommitPolicy && val == "" {
			val = "(default: do not commit)"
		}
		if i == m.fieldIdx {
			selStart = len(fieldLines)
			fieldLines = append(fieldLines, m.st.Selected.Render("▸ "+label))
			wrapped := wrapPlain(val, max(8, m.w-4))
			if len(wrapped) > 5 {
				wrapped = append(wrapped[:5], "…")
			}
			if len(wrapped) == 1 && wrapped[0] == "" {
				wrapped = []string{"(empty — press e to edit)"}
			}
			for _, l := range wrapped {
				fieldLines = append(fieldLines, "    "+m.st.Text.Render(l))
			}
			selEnd = len(fieldLines)
		} else {
			one := strings.Join(strings.Fields(val), " ")
			if one == "" {
				one = "(empty)"
			}
			fieldLines = append(fieldLines, "  "+m.st.Muted.Render(fmt.Sprintf("%-17s ", label))+m.st.Subtle.Render(clipPlain(one, max(8, m.w-22))))
		}
		for row := first; row < len(fieldLines); row++ {
			fieldRows = append(fieldRows, i)
		}
	}
	// Window the field list around the selected field so every field stays
	// reachable on narrow/short terminals.
	avail := m.bodyHeight() - len(body) - 3
	if avail < 2 {
		avail = 2
	}
	start := 0
	if len(fieldLines) > avail {
		if selEnd > avail {
			start = selEnd - avail
		}
		if selStart < start {
			start = selStart
		}
		if start+avail > len(fieldLines) {
			start = len(fieldLines) - avail
		}
		if start < 0 {
			start = 0
		}
	}
	end := start + avail
	if end > len(fieldLines) {
		end = len(fieldLines)
	}
	for row, index := range fieldRows[start:end] {
		y := 2 + len(body) + row
		m.rowZones = append(m.rowZones, clickZone{X1: m.w - 1, Y0: y, Y1: y, Index: index})
	}
	body = append(body, fieldLines[start:end]...)
	body = append(body, "")
	traceNote := "Explicit requirements: objective, scope, constraints, steps, acceptance criteria, tests · assumptions are inferred defaults, not verified requirements."
	traceStyle := m.st.Subtle
	if len(m.brief.Assumptions) > 0 {
		traceNote = fmt.Sprintf("Explicit requirements vs %d inferred assumption(s) — assumptions are defaults, not verified requirements.", len(m.brief.Assumptions))
		traceStyle = m.st.Warning
	}
	for _, l := range wrapPlain(traceNote, max(8, m.w-2)) {
		body = append(body, traceStyle.Render(l))
	}
	note := "Generated text is data only; nothing is executed until you approve."
	noteStyle := m.st.Subtle
	if changed {
		note = "▲ Edited since planner output — approve to reconfirm the exact prompt."
		noteStyle = m.st.Warning
	}
	for _, l := range wrapPlain(note, max(8, m.w-2)) {
		body = append(body, noteStyle.Render(l))
	}
	hints := "↑↓ field · e edit · u undo · a approve · h hands-free · r revise · d diff · c copy · s save · p payload · esc cancel"
	if m.followUpActive() {
		hints = "↑↓ field · e edit · u undo · a approve refined follow-up · r revise · d diff vs approved · esc back to follow up"
	}
	return m.frame(body, hints)
}

func (m *Model) updateBriefEdit(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "esc" {
		m.editor.Focus(false)
		m.mode = ModeBrief
		return m, nil
	}
	if m.editor.HandleKey(msg) {
		val := m.editor.Value()
		cp := m.brief.Clone()
		cp.Set(m.editField, val)
		cp.Normalize()
		if err := cp.Validate(); err != nil {
			return m, m.setError(err.Error())
		}
		if !equalBrief(m.brief, &cp) {
			m.pushBriefUndo("edit " + string(m.editField))
			m.brief = &cp
			m.briefVersion++
			m.invalidateApproval("brief edited (" + string(m.editField) + ")")
			m.syncBriefPrompt()
		}
		m.editor.Focus(false)
		m.mode = ModeBrief
		return m, m.setStatus("Updated " + brief.Label(m.editField) + " (brief v" + fmt.Sprint(m.briefVersion) + ")")
	}
	return m, nil
}

func (m *Model) viewBriefEdit() string {
	body := []string{
		m.st.Title.Render("Edit " + brief.Label(m.editField)),
		m.st.Muted.Render("Enter saves · Ctrl+J or Alt+Enter inserts a newline · Esc cancels"),
	}
	if brief.IsList(m.editField) {
		body = append(body, m.st.Subtle.Render("One list item per line."))
	}
	body = append(body, "")
	compLines := strings.Split(m.editor.View(m.st), "\n")
	for i, l := range compLines {
		prefix := m.st.Subtle.Render("│ ")
		if i == 0 {
			prefix = m.st.Accent.Render("▸ ")
		}
		body = append(body, prefix+l)
	}
	return m.frame(body, "enter save · ctrl+j newline · esc cancel")
}

func (m *Model) updateRevise(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "esc" {
		m.revise.Focus(false)
		m.mode = ModeBrief
		return m, nil
	}
	if m.revise.HandleKey(msg) {
		val := strings.TrimSpace(m.revise.Value())
		if val == "" {
			return m, nil
		}
		m.revise.Reset()
		m.revise.Focus(false)
		m.transcript = append(m.transcript, planner.Turn{Role: "user", Text: val})
		return m, m.startPlanning(true, val)
	}
	return m, nil
}

func (m *Model) viewRevise() string {
	subtitle := "The planner receives the previous brief JSON plus your instruction."
	if m.followUpActive() {
		subtitle = "The planner receives the current refined brief, follow-up context, and your revision instruction."
	}
	body := []string{
		m.st.Title.Render("Revise the brief with " + m.planner),
		m.st.Muted.Render(subtitle),
		"",
	}
	if m.brief != nil {
		body = append(body, m.st.Subtle.Render("Current: "+clipPlain(m.brief.Summary(max(12, m.w-12)), max(10, m.w-11))))
		body = append(body, "")
	}
	compLines := strings.Split(m.revise.View(m.st), "\n")
	for i, l := range compLines {
		prefix := m.st.Subtle.Render("│ ")
		if i == 0 {
			prefix = m.st.Accent.Render("▸ ")
		}
		body = append(body, prefix+l)
	}
	return m.frame(body, "enter request revision · ctrl+j newline · esc back")
}

func (m *Model) usageBrief(u event.Usage) string {
	var parts []string
	if t := u.TokenTotal(); t != nil {
		parts = append(parts, fmt.Sprintf("%d tokens", *t))
	}
	if u.CostUSD != nil {
		parts = append(parts, fmt.Sprintf("$%.4f", *u.CostUSD))
	}
	if len(parts) == 0 {
		return "usage unknown"
	}
	return strings.Join(parts, " · ")
}

// ---- Context picker ----

func (m *Model) openContext(returnMod Mode) (tea.Model, tea.Cmd) {
	m.candidates = app.ListContextCandidates(context.Background(), m.workspace)
	m.ctxFilter = ""
	m.ctxIdx = 0
	m.ctxPreview = false
	m.ctxReturn = returnMod
	if m.ctxReturn == "" {
		m.ctxReturn = ModeHome
	}
	m.mode = ModeContext
	m.errMsg = ""
	return m, nil
}

func (m *Model) filteredCandidates() []app.Candidate {
	q := strings.ToLower(strings.TrimSpace(m.ctxFilter))
	if q == "" {
		return m.candidates
	}
	var out []app.Candidate
	for _, c := range m.candidates {
		if strings.Contains(strings.ToLower(c.Path), q) {
			out = append(out, c)
		}
	}
	return out
}

func (m *Model) clampCtxIdx() {
	n := len(m.filteredCandidates())
	if m.ctxIdx >= n {
		m.ctxIdx = n - 1
	}
	if m.ctxIdx < 0 {
		m.ctxIdx = 0
	}
}

func (m *Model) updateContext(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	filtered := m.filteredCandidates()
	switch key {
	case "esc":
		m.mode = m.ctxReturn
		if m.mode == ModeContext {
			m.mode = ModeHome
		}
		if m.mode == ModeHome {
			m.composer.Focus(true)
		}
		return m, nil
	case "up":
		m.ctxIdx--
	case "down":
		m.ctxIdx++
	case "pgup":
		m.ctxIdx -= 8
	case "pgdown":
		m.ctxIdx += 8
	case "home":
		m.ctxIdx = 0
	case "end":
		m.ctxIdx = len(filtered) - 1
	case "ctrl+p":
		m.ctxPreview = !m.ctxPreview
	case " ":
		if len(filtered) > 0 {
			c := filtered[m.ctxIdx]
			if m.selected[c.Path] {
				delete(m.selected, c.Path)
			} else {
				if len(m.selected) >= app.MaxContextFiles {
					return m, m.setError(fmt.Sprintf("At most %d context files", app.MaxContextFiles))
				}
				if m.selectedBytes()+c.Size > app.MaxContextBytes {
					return m, m.setError(fmt.Sprintf("Selected context would exceed %d KiB", app.MaxContextBytes/1024))
				}
				m.selected[c.Path] = true
			}
		}
	case "ctrl+a":
		for _, c := range filtered {
			if len(m.selected) >= app.MaxContextFiles {
				break
			}
			if m.selected[c.Path] {
				continue
			}
			if m.selectedBytes()+c.Size > app.MaxContextBytes {
				break
			}
			m.selected[c.Path] = true
		}
	case "ctrl+x":
		m.selected = map[string]bool{}
	case "enter":
		if _, err := app.ReadContextFiles(m.workspace, m.selectedContextPaths()); err != nil {
			return m, m.setError(err.Error())
		}
		ret := m.ctxReturn
		m.mode = ret
		if m.mode == ModeHome {
			m.composer.Focus(true)
		}
		if m.brief != nil {
			m.approvalDirty = true
			m.approvalReason = "planning context changed"
		}
		return m, m.setStatus(fmt.Sprintf("Context set: %d file(s) · %s", len(m.selected), humanSize(m.selectedBytes())))
	case "backspace", "ctrl+h":
		r := []rune(m.ctxFilter)
		if len(r) > 0 {
			m.ctxFilter = string(r[:len(r)-1])
			m.ctxIdx = 0
		}
	case "ctrl+u":
		m.ctxFilter = ""
		m.ctxIdx = 0
	default:
		if msg.Type == tea.KeySpace {
			m.ctxFilter += " "
			m.ctxIdx = 0
		} else if msg.Type == tea.KeyRunes && len(msg.Runes) > 0 {
			m.ctxFilter += string(msg.Runes)
			m.ctxIdx = 0
		}
	}
	m.clampCtxIdx()
	return m, nil
}

func (m *Model) readPreviewSnippet(path string, maxLines int) []string {
	data, err := app.ReadContextFile(m.workspace, path)
	if err != nil {
		return []string{"(unreadable: " + err.Error() + ")"}
	}
	if len(data) > 4096 {
		data = data[:4096]
	}
	lines := strings.Split(redact.Clean(string(data)), "\n")
	if len(lines) > maxLines {
		lines = append(lines[:maxLines], "…")
	}
	for i := range lines {
		lines[i] = clipPlain(strings.ReplaceAll(lines[i], "\t", "  "), max(8, m.w-4))
	}
	return lines
}

func (m *Model) viewContext() string {
	filtered := m.filteredCandidates()
	body := []string{
		m.st.Title.Render("Context for the planner"),
		m.st.Muted.Render(fmt.Sprintf("%d selected · %s of %d KiB budget · %d/%d files — copied into a clean isolated dir (read-only planning)",
			len(m.selected), humanSize(m.selectedBytes()), app.MaxContextBytes/1024, len(m.selected), app.MaxContextFiles)),
	}
	if m.ctxFilter == "" {
		body = append(body, m.st.Muted.Render("⌕ ")+m.st.Subtle.Render("type to filter project files…"))
	} else {
		body = append(body, m.st.Accent.Render("⌕ ")+m.st.Text.Render(m.ctxFilter))
	}
	body = append(body, "")
	avail := m.bodyHeight() - len(body)
	if m.ctxPreview {
		avail -= 8
	}
	if avail < 1 {
		avail = 1
	}
	if len(filtered) == 0 {
		body = append(body, m.st.Muted.Render("No matching files in this workspace."))
	}
	start := 0
	if m.ctxIdx >= avail {
		start = m.ctxIdx - avail + 1
	}
	for i := start; i < len(filtered) && i < start+avail; i++ {
		c := filtered[i]
		y := 2 + len(body)
		m.rowZones = append(m.rowZones, clickZone{X1: m.w - 1, Y0: y, Y1: y, Index: i})
		box := "[ ]"
		if m.selected[c.Path] {
			box = "[x]"
		}
		arrow := "  "
		if i == m.ctxIdx {
			arrow = "▸ "
		}
		row := fmt.Sprintf("%s%s %s  %s", arrow, box, clipPlain(c.Path, max(10, m.w-26)), humanSize(c.Size))
		if i == m.ctxIdx {
			body = append(body, m.st.Selected.Render(row))
		} else if m.selected[c.Path] {
			body = append(body, m.st.Accent.Render(row))
		} else {
			body = append(body, m.st.Text.Render(row))
		}
	}
	if m.ctxPreview && len(filtered) > 0 {
		body = append(body, "")
		body = append(body, m.st.Heading.Render("Preview: "+clipPlain(filtered[m.ctxIdx].Path, max(10, m.w-12))))
		snip := m.readPreviewSnippet(filtered[m.ctxIdx].Path, 6)
		for _, l := range snip {
			body = append(body, m.st.Subtle.Render("  "+l))
		}
	}
	hints := "type filter · space toggle · ctrl+a all · ctrl+x clear · ctrl+p preview · enter confirm · esc cancel"
	return m.frame(body, hints)
}

// ---- Planner payload preview ----

func (m *Model) computePreview() (string, error) {
	files, err := app.ReadContextFiles(m.workspace, m.selectedContextPaths())
	if err != nil {
		return "", err
	}
	req := planner.Request{
		Task:           m.task,
		Transcript:     append([]planner.Turn(nil), m.transcript...),
		IsolatedDir:    "(clean isolated planner directory)",
		Context:        files,
		GitPolicy:      gitPolicyLabel(m.svc.Settings),
		ProjectProfile: m.projectProfilePrompt(),
	}
	if m.brief != nil {
		// With a brief loaded, the next planner turn is a revision; include
		// the marshalled previous brief so the preview matches the request.
		req.Revision = true
		prev := m.brief.Clone()
		req.PreviousBrief = &prev
	}
	if !m.isDemoPlanner() {
		req.Model = m.plannerModel
	}
	return planner.BuildPrompt(req), nil
}

func (m *Model) openPreview(returnMod Mode) (tea.Model, tea.Cmd) {
	text, err := m.computePreview()
	if err != nil {
		return m, m.setError("preview: " + err.Error())
	}
	m.previewText = text
	m.previewReturn = returnMod
	if m.previewReturn == "" {
		m.previewReturn = ModeHome
	}
	m.previewScroll = 0
	m.mode = ModePreview
	return m, nil
}

func (m *Model) previewLines() []string {
	var out []string
	for _, l := range strings.Split(m.previewText, "\n") {
		out = append(out, wrapPlain(redact.Clean(l), max(8, m.w))...)
	}
	return out
}

func (m *Model) updatePreview(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	maxScroll := len(m.previewLines()) - m.bodyHeight()
	switch msg.String() {
	case "esc", "q", "enter":
		m.mode = m.previewReturn
	case "up", "k":
		m.previewScroll--
	case "down", "j":
		m.previewScroll++
	case "pgup":
		m.previewScroll -= 10
	case "pgdown", " ":
		m.previewScroll += 10
	case "g":
		m.previewScroll = 0
	case "G":
		m.previewScroll = maxScroll
	}
	if m.previewScroll < 0 {
		m.previewScroll = 0
	}
	if m.previewScroll > maxScroll {
		m.previewScroll = maxScroll
	}
	return m, nil
}

func (m *Model) viewPreview() string {
	lines := m.previewLines()
	wrapped := make([]string, 0, len(lines)+4)
	wrapped = append(wrapped, m.st.Title.Render("Exact planner payload (stdin to "+m.planner+")"))
	wrapped = append(wrapped, m.st.Muted.Render("The planner gets only this text plus your selected files in the isolated directory."))
	wrapped = append(wrapped, "")
	for _, l := range lines {
		if strings.HasPrefix(l, "#") {
			wrapped = append(wrapped, m.st.Accent.Render(l))
		} else {
			wrapped = append(wrapped, l)
		}
	}
	// The title block is 3 lines; adjust scroll to include it.
	mh := m.bodyHeight()
	scroll := m.previewScroll + 3
	win, off := viewport(wrapped, scroll, mh)
	// Allow scrolling up into the header block.
	if m.previewScroll == 0 {
		win, _ = viewport(wrapped, 0, mh)
	} else {
		m.previewScroll = off - 3
		if m.previewScroll < 0 {
			m.previewScroll = 0
		}
	}
	body := make([]string, mh)
	copy(body, win)
	return m.frame(body, "↑↓/pgup/pgdn scroll · esc back")
}

// ---- Exact prompt preview ----

func (m *Model) openExactPrompt(returnMod Mode) {
	if returnMod == "" {
		returnMod = ModeBrief
	}
	m.exactPromptReturn = returnMod
	m.exactPromptScroll = 0
	m.exactPromptText = m.executionPrompt()
	m.mode = ModeExactPrompt
	m.errMsg = ""
}

func (m *Model) exactPromptLines() []string {
	text := m.executionPrompt()
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if l == "" {
			out = append(out, "")
			continue
		}
		out = append(out, wrapPlain(redact.Clean(l), max(8, m.w-2))...)
	}
	return out
}

func (m *Model) exactPromptBody() []string {
	text := m.executionPrompt()
	hash := event.Hash(text)
	source := fmt.Sprintf("source: brief v%d · planner %s", m.briefVersion, m.planner)
	if m.pendingResume != nil {
		if m.steerFollowUp != "" {
			source += " · follow-up continuation"
		} else {
			source += " · resume continuation"
		}
	}
	width := max(8, m.w-2)
	body := []string{m.st.Title.Render("Exact prompt")}
	for _, l := range wrapPlain("These are the exact bytes saved, copied, approved, and sent to OpenCode as one data argument (never shell).", width) {
		body = append(body, m.st.Muted.Render(l))
	}
	for _, l := range wrapPlain(fmt.Sprintf("%s · hash %s · %d bytes", source, hash, len(text)), width) {
		body = append(body, m.st.Muted.Render(l))
	}
	body = append(body, "")
	return append(body, m.exactPromptLines()...)
}

func (m *Model) scrollExactPrompt(delta int) {
	maxScroll := len(m.exactPromptBody()) - m.bodyHeight()
	if maxScroll < 0 {
		maxScroll = 0
	}
	m.exactPromptScroll += delta
	if m.exactPromptScroll < 0 {
		m.exactPromptScroll = 0
	}
	if m.exactPromptScroll > maxScroll {
		m.exactPromptScroll = maxScroll
	}
}

func (m *Model) updateExactPrompt(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q":
		m.mode = m.exactPromptReturn
	case "c":
		if err := app.CopyToClipboard(m.executionPrompt()); err != nil {
			return m, m.setError(err.Error())
		}
		return m, m.setStatus("Copied the exact execution prompt to the clipboard")
	case "enter", "a":
		if m.exactPromptReturn == ModeApproval {
			m.mode = ModeApproval
			return m.updateApproval(tea.KeyMsg{Type: tea.KeyEnter})
		}
	case "up", "k":
		m.scrollExactPrompt(-1)
	case "down", "j":
		m.scrollExactPrompt(1)
	case "pgup":
		m.scrollExactPrompt(-max(1, m.bodyHeight()-2))
	case "pgdown", " ":
		m.scrollExactPrompt(max(1, m.bodyHeight()-2))
	case "home", "g":
		m.exactPromptScroll = 0
	case "end", "G":
		m.scrollExactPrompt(len(m.exactPromptBody()))
	}
	return m, nil
}

func (m *Model) viewExactPrompt() string {
	body := m.exactPromptBody()
	mh := m.bodyHeight()
	win, off := viewport(body, m.exactPromptScroll, mh)
	m.exactPromptScroll = off
	if len(win) > 0 && m.exactPromptScroll < len(body)-mh {
		win[len(win)-1] = m.st.Subtle.Render(clipPlain("↓ more below — pgdown to scroll", max(8, m.w)))
	}
	hints := "↑↓/pgup/pgdn scroll · c copy exact bytes · esc back"
	if m.exactPromptReturn == ModeApproval {
		hints = "enter approve & run · " + hints
	}
	return m.frame(win, hints)
}

// ---- Action overflow menu ----

func (m *Model) openActionMenu() {
	m.actionMenuReturn = m.mode
	m.actionMenuItems = append([]action(nil), m.actions()...)
	m.actionMenuIdx = 0
	m.actionMenuScroll = 0
	m.mode = ModeActionMenu
	m.errMsg = ""
}

func (m *Model) closeActionMenu() {
	ret := m.actionMenuReturn
	if ret == "" || ret == ModeActionMenu {
		ret = ModeHome
	}
	m.actionMenuReturn = ""
	m.actionMenuItems = nil
	m.actionMenuZones = nil
	m.mode = ret
}

func (m *Model) activateActionMenuItem() (tea.Model, tea.Cmd) {
	if m.actionMenuIdx < 0 || m.actionMenuIdx >= len(m.actionMenuItems) {
		return m, nil
	}
	item := m.actionMenuItems[m.actionMenuIdx]
	m.mode = m.actionMenuReturn
	if m.mode == "" || m.mode == ModeActionMenu {
		m.mode = ModeHome
	}
	m.actionMenuReturn = ""
	m.actionMenuItems = nil
	m.actionMenuZones = nil
	return m.activateButton(item.key)
}

func (m *Model) updateActionMenu(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q":
		m.closeActionMenu()
	case "up", "k":
		if m.actionMenuIdx > 0 {
			m.actionMenuIdx--
		}
	case "down", "j":
		if m.actionMenuIdx < len(m.actionMenuItems)-1 {
			m.actionMenuIdx++
		}
	case "home", "g":
		m.actionMenuIdx = 0
	case "end", "G":
		if len(m.actionMenuItems) > 0 {
			m.actionMenuIdx = len(m.actionMenuItems) - 1
		}
	case "enter":
		return m.activateActionMenuItem()
	}
	return m, nil
}

func modeDisplayName(mode Mode) string {
	switch mode {
	case ModeHome:
		return "compose"
	case ModeBrief:
		return "brief"
	case ModeApproval:
		return "approval"
	case ModeExactPrompt:
		return "exact prompt"
	case ModeRunning:
		return "run"
	case ModeSummary:
		return "summary"
	case ModeSettings:
		return "settings"
	case ModeModels:
		return "model picker"
	case ModeAgents:
		return "agent picker"
	case ModeRuns:
		return "runs"
	}
	return string(mode)
}

func (m *Model) viewActionMenu() string {
	m.actionMenuZones = nil
	title := m.actionMenuReturn
	if title == "" {
		title = m.mode
	}
	body := []string{
		m.st.Title.Render("Actions — " + modeDisplayName(title)),
		m.st.Muted.Render("Click a row or press enter · ↑↓ move · esc back"),
	}
	mh := m.bodyHeight()
	capRows := mh - len(body)
	if capRows < 1 {
		capRows = 1
	}
	maxScroll := len(m.actionMenuItems) - capRows
	if maxScroll < 0 {
		maxScroll = 0
	}
	if m.actionMenuIdx < m.actionMenuScroll {
		m.actionMenuScroll = m.actionMenuIdx
	}
	if m.actionMenuIdx >= m.actionMenuScroll+capRows {
		m.actionMenuScroll = m.actionMenuIdx - capRows + 1
	}
	if m.actionMenuScroll < 0 {
		m.actionMenuScroll = 0
	}
	if m.actionMenuScroll > maxScroll {
		m.actionMenuScroll = maxScroll
	}
	for i := m.actionMenuScroll; i < len(m.actionMenuItems) && i < m.actionMenuScroll+capRows; i++ {
		button := m.actionMenuItems[i]
		label := m.actionButtonLabel(button.label)
		style := m.st.Text
		roleNote := ""
		switch button.role {
		case actionPrimary:
			style = m.st.Accent.Bold(true)
			roleNote = "primary"
		case actionDestructive:
			style = m.st.Danger.Bold(true).Underline(true)
			roleNote = "destructive"
		default:
			roleNote = "secondary"
		}
		prefix := "  "
		if i == m.actionMenuIdx {
			prefix = m.st.Accent.Render("▸ ")
		}
		row := prefix + style.Render(label) + "  " + m.st.Key.Render(button.key) + "  " + m.st.Muted.Render(roleNote)
		line := len(body)
		body = append(body, row)
		m.actionMenuZones = append(m.actionMenuZones, clickZone{
			X0: 0, X1: m.w - 1, Y0: 2 + line, Y1: 2 + line, Index: i,
		})
	}
	if maxScroll > 0 {
		body[1] = m.st.Muted.Render(fmt.Sprintf("Click a row or press enter · %d/%d · esc back", m.actionMenuIdx+1, len(m.actionMenuItems)))
	}
	hints := "enter run selected action · ↑↓/home/end move · esc back · click any row"
	return m.frame(body, hints)
}

// ---- Approval ----

func (m *Model) enterApproval() {
	if m.pendingResume != nil && m.steerFollowUp != "" {
		m.syncSteeringContinuation()
	}
	// Refresh the discovered profile once per approval transition so preview
	// and approval agree while repeated frame renders reuse the cached copy.
	m.ensureProjectProfile()
	m.prompt = m.executionPrompt()
	m.approvalScroll = 0
	m.mode = ModeApproval
	m.errMsg = ""
	if m.approvalHash != "" && m.approvalHash != m.approvalFingerprint() && !m.approvalDirty {
		m.invalidateApproval("configuration changed since review")
	}
	m.approvalHash = m.approvalFingerprint()
	if m.run != nil && m.pendingResume == nil && m.brief != nil {
		rb := m.brief.Clone()
		m.run.Brief = &rb
		m.run.Prompt = m.prompt
		m.run.PromptHash = event.Hash(m.prompt)
		m.run.Workspace = m.workspace
		m.saveRunQuiet()
	}
}

func (m *Model) invalidateApproval(reason string) {
	m.approvalDirty = true
	m.approvalReason = reason
}

func (m *Model) approvalPromptLines() []string {
	var out []string
	for _, l := range strings.Split(m.prompt, "\n") {
		for _, w := range wrapPlain(l, max(8, m.w-2)) {
			out = append(out, w)
		}
	}
	return out
}

func (m *Model) metaWrapped(label, value, note string) []string {
	width := max(8, m.w-2)
	label = strings.TrimSpace(redact.SanitizeLine(label))
	value = strings.TrimSpace(redact.SanitizeLine(value))
	note = strings.TrimSpace(redact.SanitizeLine(note))
	parts := make([]string, 0, 3)
	for _, part := range []string{label, value, note} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	plain := strings.Join(parts, " ")
	var out []string
	for i, line := range wrapPlain(plain, width) {
		if i == 0 && label != "" && strings.HasPrefix(line, label) {
			out = append(out, m.st.Muted.Render(label)+m.st.Text.Render(strings.TrimPrefix(line, label)))
		} else {
			out = append(out, m.st.Text.Render(line))
		}
	}
	return out
}

func (m *Model) approvalMeta() []string {
	var out []string
	width := max(8, m.w-2)
	if m.approvalDirty {
		reason := m.approvalReason
		if reason == "" {
			reason = "something changed"
		}
		for _, l := range wrapPlain("▲ Changed since last review — reconfirm ("+reason+")", width) {
			out = append(out, m.st.Warning.Render(l))
		}
	}
	if m.pendingResume != nil {
		old := m.pendingResume
		if m.steerFollowUp != "" {
			if m.continuationMode == "session" {
				text := "Follow up " + redact.SanitizeLine(old.ID) + " → resume session " + redact.SanitizeLine(old.SessionID) + " (" + redact.SanitizeLine(m.continuationReason) + ")"
				for _, l := range wrapPlain(text, width) {
					out = append(out, m.st.Accent.Render(l))
				}
				for _, l := range wrapPlain("Resume consent: approving reuses recorded session "+redact.SanitizeLine(old.SessionID)+" in the same workspace/model; changing either falls back to fresh", width) {
					out = append(out, m.st.Subtle.Render(l))
				}
			} else {
				text := "▲ Follow up " + redact.SanitizeLine(old.ID) + " → fresh continuation (" + redact.SanitizeLine(m.continuationReason) + ")"
				for _, l := range wrapPlain(text, width) {
					out = append(out, m.st.Warning.Render(l))
				}
			}
			for _, l := range wrapPlain("Follow-up: "+redact.Clean(m.steerFollowUp)+" · refined by "+m.planner+" into the brief below", width) {
				out = append(out, m.st.Text.Render(l))
			}
			prev := old.ApprovalHash
			if prev == "" {
				prev = "(none recorded)"
			} else {
				prev = shortHash(prev)
			}
			reset := fmt.Sprintf("▲ Approval reset — previous approval %s is not reused; new approval binds this refined follow-up", prev)
			for _, l := range wrapPlain(reset, width) {
				out = append(out, m.st.Warning.Render(l))
			}
			oldPrompt := m.followUpBaseline
			if strings.TrimSpace(oldPrompt) == "" {
				oldPrompt = steerApprovedPrompt(old)
			}
			if lines, added, removed := steerDelta(oldPrompt, m.prompt); len(lines) > 0 {
				for _, l := range wrapPlain(fmt.Sprintf("Prompt delta vs approved source prompt: +%d added · -%d removed line(s)", added, removed), width) {
					out = append(out, m.st.Muted.Render(l))
				}
				for i, l := range lines {
					if i >= 8 {
						for _, ml := range wrapPlain(fmt.Sprintf("… %d more delta line(s) in exact prompt above", len(lines)-8), width) {
							out = append(out, m.st.Muted.Render(ml))
						}
						break
					}
					style := m.st.Text.Render
					if strings.HasPrefix(l, "+ ") {
						style = m.st.Success.Render
					} else if strings.HasPrefix(l, "- ") {
						style = m.st.Warning.Render
					}
					for _, wl := range wrapPlain(l, width) {
						out = append(out, style(wl))
					}
				}
			}
		} else if old.SessionID != "" {
			text := "Resume " + redact.SanitizeLine(old.ID) + " → session " + redact.SanitizeLine(old.SessionID) + " (continues without replaying completed mutations)"
			for _, l := range wrapPlain(text, width) {
				out = append(out, m.st.Accent.Render(l))
			}
		} else {
			text := "▲ Retry " + redact.SanitizeLine(old.ID) + " — no OpenCode session recorded; starts a fresh continuation"
			for _, l := range wrapPlain(text, width) {
				out = append(out, m.st.Warning.Render(l))
			}
		}
	}
	model := m.model
	if m.isDemoExecution() {
		model = "demo/synthetic (offline simulation — nothing is executed or written)"
	} else if model == "" {
		model = "▲ none selected — press m to choose a model"
	}
	route := m.currentRouting()
	agent, agentNote := routingAgentDisplay(m.agent, "demo/synthetic", route)
	// Keep the top summary compact so every material execution field remains
	// visible at 64x20; full routing rationale/evidence follows the prompt.
	switch {
	case route.Mode == routing.ModeAsk:
		agentNote = " · auto needs discovery"
	case route.Mode == routing.ModeFallback:
		agentNote = " · auto fallback"
	case routing.IsAuto(m.agent):
		agentNote = " · auto"
	default:
		agentNote = " · manual"
	}
	perm := m.svc.Settings.Permissions
	permNote := "standard · OpenCode non-interactive auto-rejects permission asks"
	if perm == settings.PermissionsAuto {
		permNote = "auto · --auto (tools run without asking)"
	}
	out = append(out, m.metaWrapped("Destination model  ", model, "")...)
	delegationNote := " · delegation on"
	if !m.delegationEnabled() {
		delegationNote = " · delegation off"
		if !m.isDemoExecution() {
			delegationNote = " · delegation off (primary only)"
		}
	}
	out = append(out, m.metaWrapped("Agent              ", agent, agentNote+delegationNote)...)
	out = append(out, m.metaWrapped("Working directory  ", m.workspace, "")...)
	out = append(out, m.metaWrapped("Permissions        ", permNote, "")...)
	policy := gitPolicyLabel(m.svc.Settings)
	policyNote := " (off by default; observe only — leaves changes uncommitted)"
	switch policy {
	case settings.GitPolicyEnd:
		policyNote = " (commits Git-observed changed paths after a completed run)"
	case settings.GitPolicyStep:
		policyNote = " (commits at explicit verified step boundaries plus trailing changes)"
	}
	if m.isDemoExecution() {
		policy = settings.GitPolicyOff
		policyNote = " (off by default; offline demo writes nothing)"
	}
	out = append(out, m.metaWrapped("Git policy         ", policy, policyNote)...)
	setupNote := m.handsFreeSummary()
	if m.approvalHash != "" {
		setupNote += " · approval " + m.shortApprovalHash(m.approvalHash)
	}
	out = append(out, m.metaWrapped("Setup mode         ", setupNote, " (opt-in auto-plan/approve/run; hash binds config)")...)
	out = append(out, m.metaWrapped("Planner            ", m.planner, fmt.Sprintf(" · context %d file(s)", len(m.selected)))...)
	if p := m.projectProfile; p != nil {
		summary := projectProfileSummary(p, m.selectedContextPaths())
		for _, l := range wrapPlain("Project profile    "+summary, width) {
			out = append(out, m.st.Subtle.Render(l))
		}
	}
	if !m.approvalDirty {
		for _, l := range wrapPlain("Exact prompt sent to OpenCode as one argument (data only, no shell):", width) {
			out = append(out, m.st.Muted.Render(l))
		}
	}
	return out
}
func projectProfileSummary(p *project.Profile, targets []string) string {
	if p == nil {
		return ""
	}
	parts := make([]string, 0, 5)
	if len(p.Languages) > 0 {
		parts = append(parts, "languages "+strings.Join(p.Languages, ", "))
	}
	if len(p.Frameworks) > 0 {
		parts = append(parts, "frameworks "+strings.Join(p.Frameworks, ", "))
	}
	if len(p.Commands) > 0 {
		names := make([]string, 0, len(p.Commands))
		seen := map[string]bool{}
		for _, c := range p.Commands {
			if !seen[c.Name] {
				seen[c.Name] = true
				names = append(names, c.Name+"="+redact.SanitizeLine(c.Value))
			}
		}
		parts = append(parts, "commands "+strings.Join(names, "; "))
	}
	if ins := p.ResolveInstructions(targets); len(ins) > 0 {
		parts = append(parts, fmt.Sprintf("instructions %d file(s)", len(ins)))
	}
	if len(p.DirtyPaths) > 0 {
		parts = append(parts, fmt.Sprintf("pre-existing dirty %d path(s)", len(p.DirtyPaths)))
	}
	if len(parts) == 0 {
		return "discovered · no conventions or commands observed"
	}
	return redact.SanitizeLine(strings.Join(parts, " · ")) + " (read-only, untrusted data)"
}

func (m *Model) approvalRoutingLines() []string {
	if m.brief == nil {
		return nil
	}
	width := max(8, m.w-2)
	route := m.currentRouting()
	out := []string{"", m.st.Heading.Render("Routing decision (proposed before execution)")}
	out = append(out, m.routingApprovalLines(width, route)...)
	return out
}

func (m *Model) updateApproval(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	promptLines := m.approvalPromptLines()
	// title (1) + metadata + blank (1) + prompt lines + routing details.
	maxScroll := 1 + len(m.approvalMeta()) + 1 + len(promptLines) + len(m.approvalRoutingLines()) - m.bodyHeight()
	if maxScroll < 0 {
		maxScroll = 0
	}
	switch msg.String() {
	case "enter", "a":
		if m.brief == nil {
			return m, nil
		}
		if m.pendingResume != nil && m.steerFollowUp != "" {
			m.syncSteeringContinuation()
			m.prompt = m.executionPrompt()
		}
		if err := m.brief.Validate(); err != nil {
			return m, m.setError(err.Error())
		}
		if !m.isDemoExecution() && m.model == "" {
			return m, m.setError("Choose a destination model first — press m")
		}
		if route := m.currentRouting(); route.Mode == routing.ModeAsk {
			// Auto routing never guesses when discovery is stale or only
			// subagent candidates exist: refresh and ask for a choice.
			m.invalidateApproval("auto agent routing needs fresh discovery")
			return m, tea.Batch(m.setError("Auto agent routing needs fresh discovery ("+route.Reason+") — press g to choose or refresh agents"), m.discoverAgentsCmd())
		}
		// Rebind the exact fingerprint the operator approved; startRun
		// persists it with the run.
		if m.approvalHash == "" || m.approvalHash != m.approvalFingerprint() {
			m.approvalDirty = false
			m.approvalReason = ""
			m.approvalHash = m.approvalFingerprint()
		}
		m.tickSeq++
		return m, m.startRun(m.tickSeq)
	case "u":
		if ok, msg := m.undoBriefChange(); ok {
			m.enterApproval()
			return m, m.setStatus(msg)
		} else {
			return m, m.setStatus(msg)
		}
	case "h":
		msg := m.toggleHandsFree()
		return m, m.setStatus(msg)
	case "m":
		m.openModelPicker(ModeApproval)
		return m, m.discoverModelsCmd()
	case "g":
		m.openAgentPicker(ModeApproval)
		return m, m.discoverAgentsCmd()
	case "w":
		m.editor.Reset()
		m.editor.SetValue(m.workspace)
		m.editor.SetWidth(max(8, m.w-2))
		m.editor.SetMaxLines(1)
		m.editor.Focus(true)
		m.mode = ModeWorkspace
		m.errMsg = ""
	case "p":
		return m.openPreview(ModeApproval)
	case "v":
		m.openExactPrompt(ModeApproval)
		return m, nil
	case "t":
		return m.openTrust(ModeApproval)
	case "b", "esc":
		m.mode = ModeBrief
	case "up", "k":
		m.approvalScroll--
	case "down", "j":
		m.approvalScroll++
	case "pgup":
		m.approvalScroll -= 8
	case "pgdown", " ":
		m.approvalScroll += 8
	}
	if m.approvalScroll < 0 {
		m.approvalScroll = 0
	}
	if m.approvalScroll > maxScroll {
		m.approvalScroll = maxScroll
	}
	return m, nil
}

func (m *Model) viewApproval() string {
	body := []string{m.st.Title.Render("Approve execution")}
	body = append(body, m.approvalMeta()...)
	body = append(body, "")
	for _, l := range m.approvalPromptLines() {
		body = append(body, l)
	}
	body = append(body, m.approvalRoutingLines()...)
	mh := m.bodyHeight()
	win, off := viewport(body, m.approvalScroll, mh)
	m.approvalScroll = off
	if len(win) > 0 && m.approvalScroll < len(body)-mh {
		// Keep the indicator inside the fixed-height frame instead of appending
		// a line that would be clipped away.
		win[len(win)-1] = m.st.Subtle.Render(clipPlain("↓ more below — pgdown to scroll", max(8, m.w)))
	}
	hints := "enter approve & run · v exact prompt · u undo · h hands-free · t trust · ↑↓/pgup/pgdn scroll · m model · g agent · w working dir · b brief · p payload · ? help · esc brief"
	return m.frame(win, hints)
}

func (m *Model) updateWorkspace(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "esc" {
		m.editor.Focus(false)
		m.mode = ModeApproval
		return m, nil
	}
	if m.editor.HandleKey(msg) {
		val := strings.TrimSpace(m.editor.Value())
		if val == "" {
			return m, m.setError("working directory cannot be empty")
		}
		if strings.HasPrefix(val, "~") {
			if home, err := os.UserHomeDir(); err == nil {
				if val == "~" {
					val = home
				} else if strings.HasPrefix(val, "~/") {
					val = filepath.Join(home, val[2:])
				}
			}
		}
		abs, err := filepath.Abs(val)
		if err != nil {
			return m, m.setError(err.Error())
		}
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			return m, m.setError("not a directory: " + abs)
		}
		changed := abs != m.workspace
		m.workspace = abs
		m.runBase = git.Observe(context.Background(), abs)
		if changed {
			// Context selections are workspace-relative; clear them so a
			// same-named file in the new directory is never silently used.
			m.selected = map[string]bool{}
			// Reload repository settings/trust for the new working directory so
			// approval and execution use its overlay, not the previous repo's.
			if svc, err := app.LoadService(m.opt.Paths, abs); err == nil {
				m.svc = svc
				m.plannerModel = svc.Settings.PlannerModel
				m.syncAllFromSettings()
				m.setProject, m.setHasProj, _ = settings.LoadProject(abs)
				if m.setProject.Version == 0 {
					m.setProject.Version = 1
				}
			} else {
				m.invalidateApproval("working directory changed")
				return m, m.setError("settings for new working directory: " + err.Error())
			}
			m.invalidateApproval("working directory changed")
		}
		if m.run != nil && m.pendingResume == nil {
			m.run.Workspace = abs
		}
		if m.pendingResume != nil && m.steerFollowUp != "" {
			m.syncSteeringContinuation()
			m.prompt = m.executionPrompt()
		}
		m.editor.Focus(false)
		m.mode = ModeApproval
		return m, m.setStatus("Working directory: " + abs)
	}
	return m, nil
}

func (m *Model) viewWorkspace() string {
	body := []string{
		m.st.Title.Render("Change working directory"),
		m.st.Muted.Render("OpenCode runs here. Git evidence is verified against this directory's repository."),
		"",
	}
	for i, l := range strings.Split(m.editor.View(m.st), "\n") {
		prefix := m.st.Subtle.Render("│ ")
		if i == 0 {
			prefix = m.st.Accent.Render("▸ ")
		}
		body = append(body, prefix+l)
	}
	return m.frame(body, "enter confirm · esc or ctrl+c cancel")
}

// ---- Execution ----

func (m *Model) startRun(tickSeq int) tea.Cmd {
	if m.running {
		return m.setError("A run is already in progress — press /run to view or /stop to cancel")
	}
	if m.brief == nil {
		return m.setError("no brief to execute")
	}
	if err := m.brief.Validate(); err != nil {
		return m.setError(err.Error())
	}
	if m.qClaim != nil {
		if ok, reason := m.queueRevalidateClaim(); !ok {
			m.pauseQueueClaim(reason)
			return m.setError("Queue item paused: " + reason + " — review in /queue and re-authorize")
		}
	}
	demo := m.isDemoExecution()
	if !demo && m.model == "" {
		return m.setError("choose a destination model first (press m)")
	}
	m.prompt = m.executionPrompt()
	now := m.now()
	var run *state.Run
	if old := m.pendingResume; old != nil {
		run = m.svc.NewRun(now, demo, old.Task)
		if m.brief != nil {
			rb := m.brief.Clone()
			run.Brief = &rb
		} else if old.Brief != nil {
			rb := old.Brief.Clone()
			run.Brief = &rb
		}
		run.Prompt = m.prompt
		if run.Prompt == "" {
			base := old.Prompt
			if base == "" && m.brief != nil {
				base = m.brief.Render()
			}
			if m.steerFollowUp != "" {
				run.Prompt = redact.Clean(app.SteerPrompt(base, m.steerFollowUp, m.continuationMode == "session", m.continuationReason))
			} else {
				run.Prompt = redact.Clean(app.ResumePrompt(base, true))
			}
		}
		run.ResumeOf = old.ID
		if m.steerFollowUp != "" {
			run.FollowUp = redact.Clean(m.steerFollowUp)
			run.Continuation = m.continuationMode
			if run.Continuation == "" {
				run.Continuation = "fresh"
			}
			run.ContinuationReason = redact.Clean(m.continuationReason)
			if m.continuationMode == "session" && old.SessionID != "" {
				run.SessionID = old.SessionID
				run.ResumedSession = true
			} else {
				// Fresh continuation: never pass the old session id, even if
				// the source run had one that is no longer compatible.
				run.SessionID = ""
				run.ResumedSession = false
			}
		} else {
			run.SessionID = old.SessionID
			run.ResumedSession = old.SessionID != ""
		}
	} else {
		if m.run != nil && m.run.Status == state.StatusReady && !m.running && m.run.Brief != nil {
			// Reuse the planning placeholder so /runs has one entry per task
			// rather than a stale READY row plus the executed run.
			run = m.run
			run.ResumedSession = false
			run.ResumeOf = ""
		} else {
			run = m.svc.NewRun(now, demo, m.task)
		}
		rb := m.brief.Clone()
		run.Brief = &rb
		run.Prompt = m.prompt
		if run.Prompt == "" {
			run.Prompt = m.executionPrompt()
		}
	}
	run.Prompt = redact.Clean(run.Prompt)
	run.Workspace = m.workspace
	run.Planner = m.planner
	run.PlannerModel = m.plannerModel
	run.ExecutorModel = m.model
	if demo && run.ExecutorModel == "" {
		run.ExecutorModel = "demo/synthetic"
	}
	prov, _, _ := executor.ParseModelID(run.ExecutorModel)
	run.Provider = prov
	route := m.currentRouting()
	applyRoutingToRun(run, m.agent, route)
	run.Permissions = m.svc.Settings.Permissions
	run.Concurrency = m.svc.Settings.Concurrency
	run.GitPolicy = gitPolicyLabel(m.svc.Settings)
	run.AutoCommit = run.GitPolicy != settings.GitPolicyOff && !demo
	run.HandsFree = m.handsFreeEnabled()
	run.Delegation = m.delegationEnabled()
	run.ApprovalHash = m.approvalHash
	if run.ApprovalHash == "" {
		run.ApprovalHash = m.approvalFingerprint()
	}
	run.Demo = demo
	run.Task = m.task
	run.PromptHash = event.Hash(run.Prompt)
	m.queueOnClaimAttached(run)
	run.ApprovedAt = now
	run.StartedAt = now
	run.Status = state.StatusRunning
	run.UpdatedAt = now
	steeringLaunch := m.steerFollowUp != "" || m.steerTarget != nil || m.steerWaitRunID != ""
	m.runBase = git.Snapshot{}
	m.stepBase = git.Snapshot{}
	if m.stepBases == nil {
		m.stepBases = map[string]git.Snapshot{}
	}
	// Preserve snapshots for any other run whose step evidence is still
	// draining while this run launches; refresh only this run's baseline.
	delete(m.stepBases, run.ID)
	if m.stepStarts != nil {
		prefix := run.ID + ":"
		for k := range m.stepStarts {
			if strings.HasPrefix(k, prefix) {
				delete(m.stepStarts, k)
			}
		}
	}
	if !demo {
		m.runBase = git.Observe(context.Background(), run.Workspace)
		m.stepBase = m.runBase
		m.stepBases[run.ID] = m.runBase
		run.BaseHead = m.runBase.HeadFull
		if run.BaseHead == "" {
			run.BaseHead = m.runBase.Head
		}
		run.Branch = m.runBase.Branch
		run.Preexisting = m.runBase.Paths()
	}
	rootName := run.AgentName
	if rootName == "" {
		rootName = "executor"
	}
	run.RootAgentID = "executor:" + rootName
	run.EnsureAgent(state.Agent{
		ID:        run.RootAgentID,
		Name:      rootName,
		Role:      "executor",
		Task:      m.brief.Summary(120),
		Status:    state.AgentActive,
		StartedAt: now,
	}, now)
	m.run = run
	m.syncCollapsedFromRun(run)
	m.activeRun = run
	m.pendingResume = nil
	if steeringLaunch {
		m.clearSteeringState()
	}
	m.approvalDirty = false
	m.approvalReason = ""
	m.eventsClosed = false
	m.pendingResult = nil
	m.running = true
	m.runPersistTick = 0
	m.selAgent = ""
	m.agentIdx = 0
	m.activityFocus = 0
	m.timelineScroll = 0
	m.narrowTopScroll = 0
	m.eventFilter = "all"
	m.fromRuns = false
	m.mode = ModeRunning
	m.errMsg = ""
	m.status = "Running OpenCode…"
	m.beginKeepAwakeWorkload("run:" + run.ID)
	m.saveRunQuiet()

	ch := make(chan event.Event, 1024)
	m.runEvCh = ch
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelRun = cancel
	req := executor.RunRequest{
		RunID:             run.ID,
		Prompt:            run.Prompt,
		Workspace:         run.Workspace,
		Model:             run.ExecutorModel,
		Agent:             run.AgentName,
		Permissions:       run.Permissions,
		Concurrency:       run.Concurrency,
		DisableDelegation: !run.Delegation,
		FollowUp:          run.FollowUp,
		ResumeOf:          run.ResumeOf,
		OnEvent: func(e event.Event) {
			select {
			case ch <- e:
			case <-ctx.Done():
			}
		},
	}
	if run.ResumedSession {
		req.SessionID = run.SessionID
		req.Resume = true
	}
	runID := run.ID
	runCmd := func() tea.Msg {
		var res executor.RunResult
		if demo {
			res = executor.DemoRun(ctx, req)
		} else {
			caps := executor.Probe(ctx)
			if !caps.Installed {
				res = executor.RunResult{ExitCode: -1, Error: "OpenCode CLI missing — " + executor.ExecutorSetup, StartedAt: time.Now().UTC()}
			} else {
				runner := executor.NewRunner(caps)
				res = runner.Run(ctx, req)
			}
		}
		close(ch)
		return execDoneMsg{res: res, runID: runID}
	}
	return tea.Batch(m.waitRunEvent(ch, runID), runCmd, m.tickCmd(tickSeq))
}

func (m *Model) cancelActiveRun() {
	if m.cancelRun != nil {
		m.cancelRun()
		m.status = "Cancelling run — stopping process group…"
		m.errMsg = ""
		// Stopping an active run disarms the queue so no pending follow-up
		// launches later without fresh explicit review/authorization.
		m.queueDisarmQuiet()
	}
}

func (m *Model) ingestEvent(run *state.Run, e event.Event) tea.Cmd {
	if run == nil {
		return nil
	}
	maxEvents := m.svc.Settings.Retention.MaxEvents
	if maxEvents <= 0 {
		maxEvents = 2000
	}
	added := run.Append(e, maxEvents)
	if !added {
		return nil
	}
	if e.Type == event.PermissionAsked && e.Status == "auto-rejected" {
		m.status = "▲ Permission auto-rejected by non-interactive OpenCode — enable permissions=auto in /settings to allow tools"
		m.errMsg = ""
	}
	var stepCmd tea.Cmd
	if (e.Type == event.StepCompleted || e.Type == event.StepStarted) && !run.Demo && !state.IsModelTurn(e) {
		// Completed boundaries queue Git evidence. A late explicit start that
		// upgrades an already-completed implicit boundary reopens it in state,
		// so it is also eligible for evidence collection. Active delegated
		// subagents defer the evidence pass until their work is terminal.
		if step := completedStepFor(run, e); step != nil {
			stepCmd = m.enqueueStepEvidence(run, step)
		}
	}
	if stepCmd == nil && e.Type == event.AgentCompleted && !run.Demo {
		// Child completion/failure makes deferred boundaries eligible again.
		stepCmd = m.flushDeferredStepEvidence(run)
	}
	important := e.Type == event.AgentStarted || e.Type == event.AgentCompleted || e.Type == event.Error ||
		e.Type == event.Retry || e.Type == event.PermissionAsked || e.Type == event.StepStarted || e.Type == event.StepCompleted
	if important || run.EventsTotal%8 == 0 {
		m.saveRunQuiet()
	}
	return stepCmd
}

// completedStepFor resolves the not-yet-finalized planned step boundary just
// closed (or reopened by an explicit start) by an event. Explicit numeric
// indices are authoritative; malformed indices never fall back to an implicit
// boundary and therefore cannot finalize a different step.
func completedStepFor(run *state.Run, e event.Event) *state.StepBoundary {
	if run == nil || len(run.Steps) == 0 {
		return nil
	}
	idx, explicit, malformed := state.StepIndexFromEvent(e)
	if malformed {
		return nil
	}
	if explicit {
		if step := run.StepByIndex(idx); step != nil && step.Status == "completed" && step.FinalizedAt.IsZero() {
			return step
		}
		return nil
	}
	for i := len(run.Steps) - 1; i >= 0; i-- {
		if run.Steps[i].Status == "completed" && !run.Steps[i].Explicit && run.Steps[i].FinalizedAt.IsZero() {
			return &run.Steps[i]
		}
	}
	return nil
}

func stepKey(runID string, index int) string {
	return fmt.Sprintf("%s:%d", runID, index)
}

func (m *Model) enqueueStepEvidence(run *state.Run, step *state.StepBoundary) tea.Cmd {
	if run == nil || step == nil {
		return nil
	}
	key := stepKey(run.ID, step.Index)
	if m.stepPendingKeys == nil {
		m.stepPendingKeys = map[string]bool{}
	}
	if m.stepPendingKeys[key] {
		return nil
	}
	m.stepPendingKeys[key] = true
	m.stepQueue = append(m.stepQueue, stepEvidenceTask{runID: run.ID, index: step.Index})
	if m.stepEvidenceBusy || len(run.ActiveDelegatedSubagents()) > 0 {
		return nil
	}
	return m.startNextStepEvidence()
}

// flushDeferredStepEvidence releases queued/pending completed boundaries once
// no delegated subagent is still active. It returns a command only when an
// evidence pass can start immediately.
func (m *Model) flushDeferredStepEvidence(run *state.Run) tea.Cmd {
	if run == nil || run.Demo || len(run.ActiveDelegatedSubagents()) > 0 {
		return nil
	}
	return m.enqueuePendingStepEvidence(run)
}

// startNextStepEvidence collects Git evidence off the UI goroutine, one step
// boundary at a time so each starts from the previous boundary's snapshot.
func (m *Model) startNextStepEvidence() tea.Cmd {
	if m.stepEvidenceBusy || len(m.stepQueue) == 0 {
		return nil
	}
	task := m.stepQueue[0]
	var run *state.Run
	switch {
	case m.activeRun != nil && m.activeRun.ID == task.runID:
		run = m.activeRun
	case m.run != nil && m.run.ID == task.runID:
		run = m.run
	default:
		if loaded, err := m.svc.Store.LoadRun(task.runID); err == nil {
			run = loaded
		}
	}
	if run == nil {
		m.stepQueue = m.stepQueue[1:]
		delete(m.stepPendingKeys, stepKey(task.runID, task.index))
		return m.startNextStepEvidence()
	}
	// Required delegated work must be terminal before a stage is verified or
	// committed. Keep the task queued; a child completion/failure flushes it.
	if len(run.ActiveDelegatedSubagents()) > 0 {
		return nil
	}
	key := stepKey(task.runID, task.index)
	step := run.StepByIndex(task.index)
	if step == nil {
		m.stepQueue = m.stepQueue[1:]
		delete(m.stepPendingKeys, key)
		return m.startNextStepEvidence()
	}
	m.stepQueue = m.stepQueue[1:]
	m.stepEvidenceBusy = true
	// Reopened boundaries (for example an implicit boundary upgraded by a
	// late explicit marker) reuse the baseline observed before the boundary
	// first started, so their changes are not lost to the earlier skip pass.
	if m.stepStarts == nil {
		m.stepStarts = map[string]git.Snapshot{}
	}
	before, ok := m.stepStarts[key]
	if !ok {
		before, ok = m.stepBases[run.ID]
		if !ok {
			before = m.stepBase
		}
		m.stepStarts[key] = before
	}
	preexisting := make(map[string]bool, len(run.Preexisting))
	for _, p := range run.Preexisting {
		if p != "" {
			preexisting[p] = true
		}
	}
	spec := app.StepSpec{
		Workspace:            run.Workspace,
		BaseHead:             run.BaseHead,
		Subject:              runSubjectForUI(run),
		Policy:               runGitPolicy(run),
		StepIndex:            step.Index,
		StepLabel:            step.Label,
		Explicit:             step.Explicit,
		AllowAuto:            run.Status == state.StatusRunning || run.Status == state.StatusApproved || m.isActiveRun(run),
		DelegationFailures:   append([]string(nil), step.DelegationFailures...),
		VerificationFailures: run.StepVerificationFailures(step),
		PreexistingPaths:     preexisting,
		Before:               before,
		Now:                  m.now(),
	}
	runID, idx := task.runID, task.index
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		ev := app.CollectStepEvidence(ctx, spec)
		return stepEvidenceMsg{runID: runID, index: idx, ev: ev}
	}
}

func runSubjectForUI(r *state.Run) string {
	if r != nil && r.Brief != nil {
		if r.Brief.Title != "" {
			return r.Brief.Title
		}
		if r.Brief.Objective != "" {
			return r.Brief.Objective
		}
	}
	if r != nil {
		return r.Task
	}
	return ""
}

func (m *Model) applyStepEvidenceMsg(msg stepEvidenceMsg) tea.Cmd {
	m.stepEvidenceBusy = false
	key := stepKey(msg.runID, msg.index)
	delete(m.stepPendingKeys, key)
	var run *state.Run
	switch {
	case m.activeRun != nil && m.activeRun.ID == msg.runID:
		run = m.activeRun
	case m.run != nil && m.run.ID == msg.runID:
		run = m.run
	default:
		if loaded, err := m.svc.Store.LoadRun(msg.runID); err == nil {
			run = loaded
		}
	}
	if run != nil {
		if step := run.StepByIndex(msg.index); step != nil {
			if !msg.ev.Explicit && step.Explicit && step.Commit == "" {
				// The boundary was explicitly correlated while this implicit
				// evidence pass was in flight. Discard the skip observation,
				// keep the original baseline, and re-collect as explicit ahead
				// of any later queued boundaries.
				m.stepPendingKeys[key] = true
				task := stepEvidenceTask{runID: run.ID, index: step.Index}
				m.stepQueue = append([]stepEvidenceTask{task}, m.stepQueue...)
				next := m.startNextStepEvidence()
				var cmds []tea.Cmd
				if next != nil {
					cmds = append(cmds, next)
				}
				if cmd := m.resumeRunEventsAfterStepEvidence(msg.runID); cmd != nil {
					cmds = append(cmds, cmd)
				}
				return tea.Batch(cmds...)
			}
			app.ApplyStepEvidence(run, step, msg.ev)
			if m.stepBases == nil {
				m.stepBases = map[string]git.Snapshot{}
			}
			m.stepBases[run.ID] = msg.ev.After
			if m.activeRun != nil && m.activeRun.ID == run.ID {
				m.stepBase = msg.ev.After
			}
			if step.Explicit && m.stepStarts != nil && !step.RetryableFailure() {
				delete(m.stepStarts, key)
			}
			run.Summary = run.BuildSummary(m.now())
			if m.run != nil && m.run.ID == run.ID {
				m.saveRunQuiet()
			} else {
				_ = m.svc.SaveRun(run, nil)
			}
		}
	}
	var cmds []tea.Cmd
	if next := m.startNextStepEvidence(); next != nil {
		cmds = append(cmds, next)
	} else if m.pendingResult != nil && m.eventsClosed {
		if fin := m.maybeFinalizeRun(); fin != nil {
			cmds = append(cmds, fin)
		}
	}
	// When stream reads were paused behind this step boundary commit, resume
	// only after every queued boundary evidence pass has completed. This keeps
	// an observed boundary's commit ordered before the next step's events are
	// ingested (and prevents an empty commit if the boundary had no changes).
	if cmd := m.resumeRunEventsAfterStepEvidence(msg.runID); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

// resumeRunEventsAfterStepEvidence restarts the event read loop paused while
// step evidence was pending. A still-queued boundary (for example one deferred
// behind an active delegated child) also needs stream reads resumed so the
// child's completion can release it.
func (m *Model) resumeRunEventsAfterStepEvidence(runID string) tea.Cmd {
	if m.stepEvidenceBusy || m.runEvCh == nil || m.eventsClosed {
		return nil
	}
	if active := m.activeRun; active != nil && active.ID == runID {
		return m.waitRunEvent(m.runEvCh, active.ID)
	}
	return nil
}

func cloneRunForFinalize(r *state.Run) *state.Run {
	if r == nil {
		return nil
	}
	data, err := json.Marshal(r)
	if err != nil {
		cp := *r
		return &cp
	}
	var cp state.Run
	if err := json.Unmarshal(data, &cp); err != nil {
		out := *r
		return &out
	}
	cp.PrepareLoaded()
	return &cp
}

// enqueuePendingStepEvidence queues every completed boundary that still needs
// evidence collection, preserving observed slice order so snapshots chain in the
// order boundaries were observed.
func (m *Model) enqueuePendingStepEvidence(run *state.Run) tea.Cmd {
	if run == nil {
		return nil
	}
	var first tea.Cmd
	for i := range run.Steps {
		step := &run.Steps[i]
		if step.Status != "completed" || !step.FinalizedAt.IsZero() {
			continue
		}
		if cmd := m.enqueueStepEvidence(run, step); cmd != nil && first == nil {
			first = cmd
		}
	}
	if first == nil && !m.stepEvidenceBusy && len(m.stepQueue) > 0 {
		first = m.startNextStepEvidence()
	}
	return first
}

func (m *Model) maybeFinalizeRun() tea.Cmd {
	if m.finalizing {
		return nil
	}
	if m.pendingResult == nil || !m.eventsClosed {
		return nil
	}
	run := m.activeRun
	if run == nil {
		run = m.run
	}
	if run == nil {
		return nil
	}
	// The stream is closed, so any delegated subagent still active never
	// reported a terminal outcome. Fail it explicitly before verifying steps or
	// finalizing so unfinished work cannot be committed as verified.
	if !run.Demo && len(run.ActiveDelegatedSubagents()) > 0 {
		run.FailActiveDelegatedSubagents(m.now(), "did not report completion before run ended")
	}
	// Serialize any completed-but-unfinalized boundaries before finalization
	// so per-step evidence and commits always precede trailing-run commits,
	// even if a boundary was reopened or its event was missed by the queue.
	if !run.Demo {
		if cmd := m.enqueuePendingStepEvidence(run); cmd != nil {
			return cmd
		}
	}
	if m.stepEvidenceBusy || len(m.stepQueue) > 0 {
		return nil
	}
	res := *m.pendingResult
	m.pendingResult = nil
	m.eventsClosed = false
	m.running = false
	m.cancelRun = nil
	m.activeRun = nil
	m.finalizing = true
	m.finalizingRun = run
	m.runEvCh = nil
	before := m.runBase
	cloned := cloneRunForFinalize(run)
	if cloned == nil {
		m.finalizing = false
		m.endKeepAwakeWorkload("run:" + run.ID)
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		m.svc.FinalizeRunFrom(ctx, cloned, res, before)
		return finalizeDoneMsg{run: cloned}
	}
}

// finishRunStatus reports the finalized run outcome and attaches provider
// session evidence when available.
func (m *Model) finishRunStatus(run *state.Run) tea.Cmd {
	if run == nil {
		return nil
	}
	var msg string
	switch run.Status {
	case state.StatusCompleted:
		msg = "✓ Run completed"
		if run.AutoCommitted {
			msg += " · auto-committed changed paths"
		}
	case state.StatusIncomplete:
		msg = "▲ Run incomplete: " + redact.SanitizeLine(run.Error)
	case state.StatusCancelled:
		msg = "◆ Run cancelled — session saved for /resume"
	case state.StatusFailed:
		msg = "✕ Run failed: " + redact.SanitizeLine(run.Error)
	default:
		msg = "Run finished: " + string(run.Status)
	}
	if run.PermissionDenied && run.Status == state.StatusCompleted {
		msg += " · ▲ permission requests were auto-rejected"
	}
	setStatus := m.setStatus(msg)
	if sessCmd := m.sessionEvidenceCmd(run); sessCmd != nil {
		return tea.Batch(setStatus, sessCmd)
	}
	return setStatus
}

// ---- Slash command execution ----

func (m *Model) executeCommandFrom(id string, ret Mode) (tea.Model, tea.Cmd) {
	if ret == "" {
		ret = ModeHome
	}
	switch id {
	case "help":
		m.returnMod = ret
		m.helpScroll = 0
		m.mode = ModeHelp
	case "run":
		target := m.activeRun
		if target == nil {
			target = m.run
		}
		if target == nil {
			return m, m.setError("No run yet — submit a task first")
		}
		m.run = target
		m.syncCollapsedFromRun(target)
		m.fromRuns = false
		m.errMsg = ""
		m.mode = ModeRunning
	case "live":
		target := m.activeRun
		if target == nil {
			return m, m.setError("No live run is attached")
		}
		m.run = target
		m.syncCollapsedFromRun(target)
		m.fromRuns = false
		m.errMsg = ""
		m.runTab = "activity"
		m.mode = ModeRunning
		return m, m.setStatus("Returned to live run " + redact.SanitizeLine(target.ID))
	case "home":
		m.mode = ModeHome
		m.composer.Focus(true)
		m.layoutComposers()
	case "connect":
		m.connectIdx = m.plannerIndex()
		m.mode = ModeConnect
		return m, tea.Batch(m.probeCmd(), m.setStatus("Probing planners and OpenCode…"))
	case "context":
		m.composer.Focus(false)
		return m.openContext(ret)
	case "preview":
		return m.openPreview(ret)
	case "brief":
		if m.brief == nil {
			return m, m.setError("No brief yet — describe a task first")
		}
		m.mode = ModeBrief
		m.fieldIdx = 0
	case "revise":
		if m.brief == nil {
			return m, m.setError("No brief yet — describe a task first")
		}
		m.revise.Reset()
		m.revise.Focus(true)
		m.revise.SetWidth(max(8, m.w-2))
		m.revise.SetMaxLines(5)
		m.mode = ModeRevise
	case "approve":
		if m.brief == nil {
			return m, m.setError("No brief yet — describe a task first")
		}
		m.enterApproval()
	case "model":
		m.openModelPicker(ret)
		return m, m.discoverModelsCmd()
	case "agents":
		if ret == ModeRunning && m.run != nil {
			m.drillAgentIdx = 0
			m.drillScroll = 0
			m.drillFilter = "all"
			m.mode = ModeAgentDrill
		} else {
			m.openAgentPicker(ret)
			return m, m.discoverAgentsCmd()
		}
	case "runs":
		m.returnMod = ret
		m.reloadRuns()
		m.runIdx = 0
		m.mode = ModeRuns
	case "diff":
		dir := m.workspace
		switch ret {
		case ModeRunning:
			if m.run != nil && m.run.Workspace != "" {
				dir = m.run.Workspace
			}
		case ModeRuns:
			if m.runIdx >= 0 && m.runIdx < len(m.runs) && m.runs[m.runIdx] != nil && m.runs[m.runIdx].Workspace != "" {
				dir = m.runs[m.runIdx].Workspace
			}
		}
		m.returnMod = ret
		m.status = "Reading observed Git diff…"
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			text, err := git.WorkingDiff(ctx, dir, 256*1024)
			return diffDoneMsg{text: text, err: err}
		}
	case "hands-free", "handsfree", "setup":
		return m, m.setStatus(m.toggleHandsFree())
	case "logs":
		if m.run == nil {
			return m, m.setError("No run yet — submit a task first")
		}
		if ret == "" || ret == ModeLogs {
			ret = ModeRunning
		}
		m.logsReturn = ret
		m.logsScroll = 0
		m.logsText = ""
		if m.svc.Settings.Privacy.Transcripts {
			if data, err := m.svc.Store.LoadTranscript(m.run.ID); err == nil && len(data) > 0 {
				m.logsText = redact.Clean(string(data))
			}
		}
		if m.logsText == "" {
			m.logsText = redact.Clean(string(app.SanitizeTranscript(m.run)))
		}
		m.mode = ModeLogs
	case "summary":
		if m.run == nil {
			return m, m.setError("No run yet — submit a task first")
		}
		m.run.Summary = m.run.BuildSummary(m.now())
		m.saveRunQuiet()
		if ret == "" || ret == ModeSummary {
			ret = ModeRunning
		}
		m.summaryReturn = ret
		m.summaryScroll = 0
		m.summaryPinned = false
		m.mode = ModeSummary
	case "queue":
		return m.openQueue(ret)
	case "steer", "follow-up", "followup":
		if m.run == nil && m.activeRun == nil {
			return m, m.setError("No run to steer yet — run or open a task first")
		}
		return m.openSteer(ret)
	case "sessions":
		if ret == "" || ret == ModeSessions {
			ret = ModeHome
		}
		m.sessionsReturn = ret
		m.sessionsLoading = true
		m.sessionsErr = ""
		dir := m.sessionScopeDir()
		if dir != m.sessionsScope {
			m.sessions = nil
			m.sessionIdx = 0
			m.sessionsScope = dir
		}
		m.sessionIdx = 0
		m.mode = ModeSessions
		return m, m.discoverSessionsCmd(dir)
	case "settings":
		m.openSettings(ret)
	case "trust":
		return m.openTrust(ret)
	case "stop":
		return m.stopActiveWork()
	case "resume", "runs-resume":
		m.returnMod = ret
		m.reloadRuns()
		m.mode = ModeRuns
		m.runIdx = 0
	case "copy":
		if m.brief == nil {
			return m, m.setError("No brief to copy")
		}
		if err := app.CopyToClipboard(m.executionPrompt()); err != nil {
			return m, m.setError(err.Error())
		}
		return m, m.setStatus("Copied the exact execution prompt to the clipboard")
	case "save":
		if m.brief == nil {
			return m, m.setError("No brief to save")
		}
		return m, m.saveBrief()
	case "palette":
		m.openPalette()
	case "clear":
		m.brief = nil
		m.plannerBrief = nil
		m.prevPlannerBrief = nil
		m.briefUndo = nil
		m.pendingResume = nil
		m.clearSteeringState()
		m.transcript = nil
		m.questions = nil
		m.task = ""
		m.composer.Reset()
		m.composer.Focus(true)
		m.mode = ModeHome
		return m, m.setStatus("Cleared planning state")
	case "demo":
		m.planner = settings.PlannerDemo
		m.model = "demo/synthetic"
		if m.task == "" {
			m.task = "Add a safe divide helper to the calculator"
		}
		m.transcript = []planner.Turn{{Role: "user", Text: m.task}}
		m.plannerBrief = nil
		m.prevPlannerBrief = nil
		m.briefUndo = nil
		m.brief = nil
		m.questions = nil
		m.pendingResume = nil
		m.clearSteeringState()
		m.run = m.svc.NewRun(m.now(), true, m.task)
		m.run.Planner = settings.PlannerDemo
		m.run.ExecutorModel = m.model
		return m, m.startPlanning(false, m.task)
	case "quit":
		return m, m.quitModel()
	default:
		return m, m.setError("Unknown command /" + id + " — try /help or ctrl+k palette")
	}
	return m, nil
}

// openSettings opens the settings workspace from any screen, preserving the
// return destination and reloading repository overrides.
func (m *Model) openSettings(ret Mode) {
	m.settingsReturn = ret
	m.mode = ModeSettings
	m.setIdx = 0
	m.setScope = "global"
	m.setProject, m.setHasProj, _ = settings.LoadProject(m.workspace)
	if m.setProject.Version == 0 {
		m.setProject.Version = 1
	}
	m.errMsg = ""
}

func (m *Model) executeCommand(id string, arg string) (tea.Model, tea.Cmd) {
	return m.executeCommandFrom(id, ModeHome)
}

// saveRunSnapshot persists a run with an opt-in sanitized transcript.
func (m *Model) saveRunSnapshot(run *state.Run) {
	if run == nil {
		return
	}
	var transcript []byte
	if m.svc.Settings.Privacy.Transcripts {
		transcript = app.SanitizeTranscript(run)
	}
	_ = m.svc.SaveRun(run, transcript)
}

func (m *Model) saveRunQuiet() {
	saved := map[string]bool{}
	save := func(run *state.Run) {
		if run == nil || saved[run.ID] {
			return
		}
		saved[run.ID] = true
		var transcript []byte
		if m.svc.Settings.Privacy.Transcripts {
			transcript = app.SanitizeTranscript(run)
		}
		_ = m.svc.SaveRun(run, transcript)
	}
	save(m.run)
	if m.running && m.activeRun != nil {
		save(m.activeRun)
	}
}
