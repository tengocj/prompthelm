package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/app"
	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/git"
	"github.com/prompthelm/prompthelm/internal/planner"
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
	"github.com/prompthelm/prompthelm/internal/storage"
)

// Mode identifies the active TUI screen.
type Mode string

const (
	ModeOnboarding Mode = "onboarding"
	ModeHome       Mode = "home"
	ModeQuestions  Mode = "questions"
	ModeThinking   Mode = "thinking"
	ModeBrief      Mode = "brief"
	ModeBriefEdit  Mode = "brief-edit"
	ModeRevise     Mode = "revise"
	ModeContext    Mode = "context"
	ModePreview    Mode = "preview"
	ModeApproval   Mode = "approval"
	ModeWorkspace  Mode = "workspace"
	ModeRunning    Mode = "run"
	ModeModels     Mode = "models"
	ModeAgents     Mode = "agents"
	ModeAgentDrill Mode = "agent-drill"
	ModeRunSearch  Mode = "run-search"
	ModeSettings   Mode = "settings"
	ModeSetEdit    Mode = "settings-edit"
	ModeRuns       Mode = "runs"
	ModeDiff       Mode = "diff"
	ModeHelp       Mode = "help"
	ModePalette    Mode = "palette"
	ModeConnect    Mode = "connect"
	ModeTrust      Mode = "trust"
)

// Options configures the TUI model.
type Options struct {
	Paths       storage.Paths
	Workspace   string
	Demo        bool // guided offline demo
	InitialMode string
	NoColor     bool
	Version     string
	Now         func() time.Time
}

type probeDoneMsg struct {
	caps     map[string]planner.Capabilities
	openCode executor.Capabilities
	err      error
}

type loginDoneMsg struct {
	planner string
	err     error
}

type planEventMsg struct {
	ev    event.Event
	reqID int
}
type planDoneMsg struct {
	resp     planner.Response
	err      error
	reqID    int
	revision bool
}

type execEventMsg struct {
	ev    event.Event
	runID string
}
type execClosedMsg struct{ runID string }
type execDoneMsg struct {
	res   executor.RunResult
	runID string
}

type modelsDoneMsg struct {
	models []executor.Model
	err    error
}
type agentsDoneMsg struct {
	agents []executor.AgentInfo
	err    error
}
type diffDoneMsg struct {
	text string
	err  error
}
type tickMsg struct{ seq int }
type clearStatusMsg struct{ seq int }

type settingDef struct {
	Key   string
	Label string
	Kind  string // cycle, bool, text, int
	Cycle []string
	Hint  string
}

// Model is the Bubble Tea model for the PromptHelm terminal workspace.
type Model struct {
	opt       Options
	svc       *app.Service
	st        Styles
	w, h      int
	mode      Mode
	returnMod Mode
	status    string
	errMsg    string
	statusSeq int

	// planning
	planner      string
	caps         map[string]planner.Capabilities
	openCode     executor.Capabilities
	probeErr     error
	task         string
	transcript   []planner.Turn
	questions    []string
	questionsMsg string
	plannerUsage *event.Usage
	planEvents   []string
	planCh       chan event.Event
	planID       int
	cancelPlan   context.CancelFunc
	planElapsed  time.Time
	tickSeq      int
	spinnerFrame int

	// context picker
	candidates []app.Candidate
	selected   map[string]bool
	ctxFilter  string
	ctxIdx     int
	ctxPreview bool

	plannerModel string

	// brief
	brief            *brief.Brief
	plannerBrief     *brief.Brief
	prevPlannerBrief *brief.Brief
	briefVersion     int
	fieldIdx         int
	editField        brief.Field
	editor           Composer
	composer         Composer
	answer           Composer
	revise           Composer

	// approval / execution
	model          string
	agent          string
	workspace      string
	prompt         string
	approvalDirty  bool
	approvalReason string
	approvalScroll int
	pendingResume  *state.Run
	run            *state.Run // currently viewed run
	activeRun      *state.Run // live run receiving events, may differ from viewed
	runBase        git.Snapshot
	runEvCh        chan event.Event
	cancelRun      context.CancelFunc
	running        bool
	eventsClosed   bool
	pendingResult  *executor.RunResult
	fromRuns       bool
	runPersistTick int

	// activity view
	selAgent       string
	agentIdx       int
	activityFocus  int // 0 agents, 1 timeline
	timelineScroll int
	eventFilter    string
	eventQuery     string
	searchBuf      string
	searchReturn   Mode
	drillAgentIdx  int
	drillScroll    int
	drillFilter    string
	drillQuery     string

	// discovery pickers
	models         []executor.Model
	modelsErr      string
	modelsLoading  bool
	modelFilter    string
	modelIdx       int
	modelFavOnly   bool
	agents         []executor.AgentInfo
	agentsErr      string
	agentsLoading  bool
	agentFilterStr string
	agentPickIdx   int
	pickerReturn   Mode

	// runs / diff / help
	runs          []*state.Run
	runIdx        int
	diffText      string
	diffTitle     string
	diffStyled    bool
	diffReturn    Mode
	diffScroll    int
	helpScroll    int
	previewText   string
	previewReturn Mode
	previewScroll int
	ctxReturn     Mode

	// palette
	paletteFilter string
	paletteIdx    int

	// connect / onboarding
	connectIdx int

	// settings
	setScope    string // "global" or "repo"
	setIdx      int
	setEditKey  string
	setEditBuf  string
	setProject  settings.Project
	setHasProj  bool
	settingsVer int

	// trust
	trustReturn Mode
}

// New constructs the TUI model, loading settings and observing the workspace.
func New(opt Options) *Model {
	if opt.Paths.ConfigDir == "" && opt.Paths.DataDir == "" {
		opt.Paths = storage.ResolvePaths()
	}
	if opt.Workspace == "" {
		if cwd, err := os.Getwd(); err == nil {
			opt.Workspace = cwd
		}
	}
	if abs, err := filepath.Abs(opt.Workspace); err == nil {
		opt.Workspace = abs
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	svc, loadErr := app.LoadService(opt.Paths, opt.Workspace)
	m := &Model{
		opt:         opt,
		svc:         svc,
		caps:        map[string]planner.Capabilities{},
		selected:    map[string]bool{},
		eventFilter: "all",
		drillFilter: "all",
		setScope:    "global",
		planner:     svc.Settings.Planner,
		model:       svc.Settings.ExecutorModel,
		agent:       svc.Settings.ExecutorAgent,
		workspace:   opt.Workspace,
		setProject:  settings.Project{},
	}
	if m.planner == "" {
		m.planner = settings.PlannerDemo
	}
	m.plannerModel = svc.Settings.PlannerModel
	if opt.Version != "" {
		// buildinfo version is printed by the CLI; kept for tests if needed.
	}
	InitBackgroundDetection()
	m.st = m.stylesForTheme(svc.Settings.Display.Theme)
	m.composer = NewComposer("Describe the task, or type / for commands…")
	m.answer = NewComposer("Answer the planner's questions…")
	m.revise = NewComposer("Describe what to change in the brief…")
	m.editor = NewComposer("")
	m.composer.Focus(true)
	m.layoutComposers()
	m.setProject, m.setHasProj, _ = settings.LoadProject(opt.Workspace)
	if m.setProject.Version == 0 {
		m.setProject.Version = 1
	}
	if loadErr != nil {
		m.errMsg = "config: " + redact.SanitizeLine(loadErr.Error())
	}
	if opt.Demo {
		m.planner = settings.PlannerDemo
		m.model = "demo/synthetic"
		m.task = "Add a safe divide helper to the calculator"
		m.composer.SetValue(m.task)
	}
	switch opt.InitialMode {
	case "settings":
		m.mode = ModeSettings
	case "connect":
		m.mode = ModeConnect
		m.connectIdx = m.plannerIndex()
	case "runs":
		m.mode = ModeRuns
		m.reloadRuns()
	case "help":
		m.mode = ModeHelp
	case "":
		if opt.Demo {
			m.mode = ModeHome
		} else if svc.Settings.Planner == "" {
			m.mode = ModeOnboarding
			m.connectIdx = 2
		} else {
			m.mode = ModeHome
		}
	default:
		m.mode = Mode(opt.InitialMode)
	}
	return m
}

func (m *Model) now() time.Time { return m.opt.Now() }

func (m *Model) stylesForTheme(name string) Styles {
	if m.opt.NoColor {
		return buildMonoStyles()
	}
	return NewStyles(name)
}

// Init starts async probes and (in demo mode) a tick.
func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.renderTick()}
	if !m.opt.Demo {
		cmds = append(cmds, m.probeCmd())
	} else {
		cmds = append(cmds, func() tea.Msg {
			return probeDoneMsg{
				caps:     map[string]planner.Capabilities{settings.PlannerDemo: planner.NewDemo().Probe(context.Background())},
				openCode: executor.Capabilities{Name: "opencode", Installed: true, Version: "offline demo", Flags: map[string]bool{}},
			}
		})
	}
	return tea.Batch(cmds...)
}

func (m *Model) probeCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		caps := map[string]planner.Capabilities{}
		caps[settings.PlannerCodex] = planner.NewCodex().Probe(ctx)
		caps[settings.PlannerClaude] = planner.NewClaude().Probe(ctx)
		caps[settings.PlannerDemo] = planner.NewDemo().Probe(ctx)
		oc := executor.Probe(ctx)
		return probeDoneMsg{caps: caps, openCode: oc}
	}
}

func (m *Model) renderTick() tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg {
		return tickMsg{seq: m.tickSeq}
	})
}

var statusClearDelay = 4 * time.Second

func (m *Model) clearStatusSoon() tea.Cmd {
	m.statusSeq++
	seq := m.statusSeq
	return tea.Tick(statusClearDelay, func(time.Time) tea.Msg { return clearStatusMsg{seq: seq} })
}

func (m *Model) setStatus(s string) tea.Cmd {
	m.status = s
	m.errMsg = ""
	return m.clearStatusSoon()
}

func (m *Model) setError(s string) tea.Cmd {
	m.errMsg = s
	m.status = ""
	return m.clearStatusSoon()
}

// Mode returns the current screen (useful for tests).
func (m *Model) Mode() Mode { return m.mode }

// Settings returns the effective settings.
func (m *Model) Settings() settings.Settings { return m.svc.Settings }

// Run returns the active or viewed run.
func (m *Model) Run() *state.Run { return m.run }

// ActiveRun returns the live run whose process is attached, if any.
func (m *Model) ActiveRun() *state.Run { return m.activeRun }

func (m *Model) isActiveRun(r *state.Run) bool {
	return m.running && r != nil && m.activeRun != nil && r.ID == m.activeRun.ID
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		if m.w < 20 {
			m.w = 20
		}
		if m.h < 8 {
			m.h = 8
		}
		m.layoutComposers()
		return m, nil

	case clearStatusMsg:
		if msg.seq == m.statusSeq {
			m.status = ""
			m.errMsg = ""
		}
		return m, nil

	case tickMsg:
		if msg.seq != m.tickSeq {
			return m, nil
		}
		m.spinnerFrame++
		if m.running && m.activeRun != nil {
			// Periodically persist progress so an interrupted run keeps its
			// observed timeline even if the process dies without a close. This
			// runs regardless of which screen (palette/help/runs/diff) is open.
			m.runPersistTick++
			if m.runPersistTick%40 == 0 {
				m.activeRun.UpdatedAt = m.now()
				m.saveRunQuiet()
			}
		}
		if m.mode == ModeThinking || m.running || m.cancelPlan != nil {
			return m, m.renderTick()
		}
		return m, nil

	case probeDoneMsg:
		if msg.caps != nil {
			m.caps = msg.caps
		}
		m.openCode = msg.openCode
		m.probeErr = msg.err
		return m, nil

	case loginDoneMsg:
		m.status = "Login flow for " + msg.planner + " finished; re-probing capabilities"
		m.errMsg = ""
		return m, tea.Batch(m.probeCmd(), m.clearStatusSoon())

	case planEventMsg:
		if msg.reqID != m.planID {
			return m, nil
		}
		if msg.ev.Text != "" {
			m.planEvents = append(m.planEvents, formatClock(msg.ev.Time)+" "+string(msg.ev.Type)+" "+redact.SanitizeLine(msg.ev.Text))
			if len(m.planEvents) > 8 {
				m.planEvents = m.planEvents[len(m.planEvents)-8:]
			}
		}
		if m.planCh != nil {
			return m, m.waitPlanEvent(m.planCh, m.planID)
		}
		return m, nil

	case planDoneMsg:
		if msg.reqID != m.planID {
			return m, nil
		}
		m.planCh = nil
		m.cancelPlan = nil
		return m, m.handlePlanDone(msg)

	case execEventMsg:
		active := m.activeRun
		if active == nil {
			active = m.run
		}
		if active == nil || (msg.runID != "" && msg.runID != active.ID) {
			return m, nil
		}
		m.ingestEvent(active, msg.ev)
		if m.runEvCh != nil {
			return m, m.waitRunEvent(m.runEvCh, active.ID)
		}
		return m, nil

	case execClosedMsg:
		active := m.activeRun
		if active == nil {
			active = m.run
		}
		if active == nil || (msg.runID != "" && msg.runID != active.ID) {
			return m, nil
		}
		m.eventsClosed = true
		return m, m.maybeFinalizeRun()

	case execDoneMsg:
		active := m.activeRun
		if active == nil {
			active = m.run
		}
		if active == nil || (msg.runID != "" && msg.runID != active.ID) {
			return m, nil
		}
		res := msg.res
		m.pendingResult = &res
		m.running = false
		m.cancelRun = nil
		return m, m.maybeFinalizeRun()

	case modelsDoneMsg:
		m.modelsLoading = false
		if msg.err != nil {
			m.modelsErr = msg.err.Error()
			m.models = nil
		} else {
			m.modelsErr = ""
			m.models = msg.models
			m.modelIdx = 0
		}
		return m, nil

	case agentsDoneMsg:
		m.agentsLoading = false
		if msg.err != nil {
			m.agentsErr = msg.err.Error()
			m.agents = nil
		} else {
			m.agentsErr = ""
			m.agents = msg.agents
			m.agentPickIdx = 0
		}
		return m, nil

	case diffDoneMsg:
		m.diffReturn = m.returnMod
		if msg.err != nil {
			m.diffText = "(git diff unavailable: " + redact.SanitizeLine(msg.err.Error()) + ")"
		} else {
			m.diffText = redact.Clean(msg.text)
		}
		m.diffTitle = "Git working diff (observed — not an agent claim)"
		m.diffStyled = false
		m.diffScroll = 0
		m.mode = ModeDiff
		return m, nil
	}

	if km, ok := msg.(tea.KeyMsg); ok {
		return m.handleKey(km)
	}
	return m, nil
}

func formatClock(t time.Time) string {
	if t.IsZero() {
		return "--:--:--"
	}
	return t.Local().Format("15:04:05")
}

func (m *Model) layoutComposers() {
	w := m.w - 2
	if w < 8 {
		w = 8
	}
	m.composer.SetWidth(w)
	m.composer.SetMaxLines(5)
	m.answer.SetWidth(w)
	m.answer.SetMaxLines(6)
	m.revise.SetWidth(w)
	m.revise.SetMaxLines(5)
	m.editor.SetWidth(w)
	m.editor.SetMaxLines(12)
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	// Quit/cancel globally. An active run is always cancelled, even when the
	// palette, help, runs, or diff screen is open on top of it.
	if key == "ctrl+c" {
		if m.running {
			m.cancelActiveRun()
			return m, nil
		}
		switch m.mode {
		case ModeThinking:
			if m.cancelPlan != nil {
				m.cancelPlan()
			}
			m.mode = ModeHome
			m.planID++
			return m, m.setStatus("Planning cancelled")
		case ModeBriefEdit, ModeSetEdit:
			m.mode = m.parentEditMode()
			return m, nil
		default:
			return m, tea.Quit
		}
	}

	// Global palette binding outside focused text editors.
	typing := m.mode == ModeHome || m.mode == ModeQuestions || m.mode == ModeBriefEdit ||
		m.mode == ModeRevise || m.mode == ModeContext || m.mode == ModeSetEdit ||
		m.mode == ModeWorkspace || m.mode == ModePalette || m.mode == ModeModels ||
		m.mode == ModeAgents || m.mode == ModeOnboarding || m.mode == ModeConnect ||
		m.mode == ModeRunSearch
	if !typing && key == m.svc.Settings.Keys.Palette {
		m.openPalette()
		return m, nil
	}
	// "/" opens slash-palette completion everywhere except run activity,
	// where it opens the observed-timeline search.
	if !typing && key == "/" && m.mode != ModeRunning && m.mode != ModeAgentDrill {
		m.openPalette()
		m.paletteFilter = "/"
		return m, nil
	}
	if !typing && key == m.svc.Settings.Keys.Help {
		m.returnMod = m.mode
		m.helpScroll = 0
		m.mode = ModeHelp
		return m, nil
	}

	switch m.mode {
	case ModeOnboarding:
		return m.updateOnboarding(msg)
	case ModeConnect:
		return m.updateConnect(msg)
	case ModeHome:
		return m.updateHome(msg)
	case ModeQuestions:
		return m.updateQuestions(msg)
	case ModeThinking:
		return m.updateThinking(msg)
	case ModeBrief:
		return m.updateBrief(msg)
	case ModeBriefEdit:
		return m.updateBriefEdit(msg)
	case ModeRevise:
		return m.updateRevise(msg)
	case ModeContext:
		return m.updateContext(msg)
	case ModePreview:
		return m.updatePreview(msg)
	case ModeApproval:
		return m.updateApproval(msg)
	case ModeWorkspace:
		return m.updateWorkspace(msg)
	case ModeRunning:
		return m.updateRunning(msg)
	case ModeModels:
		return m.updateModels(msg)
	case ModeAgents:
		return m.updateAgents(msg)
	case ModeAgentDrill:
		return m.updateAgentDrill(msg)
	case ModeRunSearch:
		return m.updateRunSearch(msg)
	case ModeSettings:
		return m.updateSettings(msg)
	case ModeSetEdit:
		return m.updateSetEdit(msg)
	case ModeRuns:
		return m.updateRuns(msg)
	case ModeDiff:
		return m.updateDiff(msg)
	case ModeHelp:
		return m.updateHelp(msg)
	case ModePalette:
		return m.updatePalette(msg)
	case ModeTrust:
		return m.updateTrust(msg)
	}
	return m, nil
}

func (m *Model) parentEditMode() Mode {
	switch m.mode {
	case ModeBriefEdit:
		return ModeBrief
	case ModeSetEdit:
		return ModeSettings
	case ModeWorkspace:
		return ModeApproval
	}
	return ModeHome
}

// ---- Header / footer ----

func (m *Model) modeLabel() string {
	switch m.mode {
	case ModeOnboarding:
		return "welcome"
	case ModeHome:
		return "compose"
	case ModeQuestions:
		return "clarify"
	case ModeThinking:
		return "planning"
	case ModeBrief:
		return "brief"
	case ModeBriefEdit:
		return "edit brief"
	case ModeRevise:
		return "revise brief"
	case ModeContext:
		return "context"
	case ModePreview:
		return "planner payload"
	case ModeApproval:
		return "approve"
	case ModeWorkspace:
		return "working dir"
	case ModeRunning:
		if m.isActiveRun(m.run) {
			return "running"
		}
		return "run activity"
	case ModeModels:
		return "model picker"
	case ModeAgents:
		return "agent picker"
	case ModeAgentDrill:
		return "agents"
	case ModeRunSearch:
		return "search"
	case ModeSettings:
		return "settings"
	case ModeSetEdit:
		return "edit setting"
	case ModeRuns:
		return "runs"
	case ModeDiff:
		return "diff"
	case ModeHelp:
		return "help"
	case ModePalette:
		return "commands"
	case ModeConnect:
		return "connect"
	case ModeTrust:
		return "trust repository"
	}
	return string(m.mode)
}

func (m *Model) renderHeader() string {
	if m.w <= 0 {
		m.w = 80
	}
	brand := m.st.Brand.Render(BrandGlyph + " " + BrandName)
	label := m.st.Accent.Render(m.modeLabel())
	left := brand + " " + m.st.Muted.Render("│") + " " + label
	right := m.st.Muted.Render("offline demo")
	if !m.opt.Demo && m.mode != ModeOnboarding {
		ws := filepath.Base(m.workspace)
		if ws == "" || ws == "." || ws == "/" {
			ws = m.workspace
		}
		right = m.st.Muted.Render(clipPlain(ws, 22)) + " " + m.st.Muted.Render("·") + " " + m.st.Muted.Render(m.planner)
	}
	lw := strWidth(left)
	rw := strWidth(right)
	gap := m.w - lw - rw
	if gap < 1 {
		return padANSI(clipANSI(left, m.w), m.w)
	}
	line := left + strings.Repeat(" ", gap) + right
	return padANSI(line, m.w)
}

func (m *Model) renderRule() string {
	return m.st.Rule.Render(strings.Repeat("─", m.w))
}

func (m *Model) renderFooter(hints string) []string {
	status := ""
	switch {
	case m.errMsg != "":
		status = m.st.Danger.Render("✕ " + clipPlain(m.errMsg, m.w-2))
	case m.status != "":
		status = m.st.Accent.Render("◆ " + clipPlain(m.status, m.w-2))
	}
	if status == "" {
		status = m.st.Subtle.Render(clipPlain(hints, m.w))
		hints = ""
	}
	lines := []string{padANSI(status, m.w)}
	if hints != "" {
		lines = append(lines, padANSI(m.st.Muted.Render(clipPlain(hints, m.w)), m.w))
	} else {
		lines = append(lines, "")
	}
	return lines
}

// bodyHeight reserves 1 header + 1 rule + 2 footer lines.
func (m *Model) bodyHeight() int {
	h := m.h - 4
	if h < 3 {
		h = 3
	}
	return h
}

func (m *Model) frame(body []string, hints string) string {
	mh := m.bodyHeight()
	win, _ := viewport(body, 0, mh)
	lines := make([]string, 0, m.h)
	lines = append(lines, m.renderHeader(), m.renderRule())
	for _, l := range win {
		lines = append(lines, padANSI(l, m.w))
	}
	for len(lines) < m.h-2 {
		lines = append(lines, strings.Repeat(" ", m.w))
	}
	lines = append(lines, m.renderFooter(hints)...)
	if len(lines) > m.h {
		lines = lines[:m.h]
	}
	return strings.Join(lines, "\n")
}

// View implements tea.Model.
func (m *Model) View() string {
	if m.w == 0 {
		m.w, m.h = 80, 24
	}
	switch m.mode {
	case ModeOnboarding:
		return m.viewOnboarding()
	case ModeConnect:
		return m.viewConnect()
	case ModeHome:
		return m.viewHome()
	case ModeQuestions:
		return m.viewQuestions()
	case ModeThinking:
		return m.viewThinking()
	case ModeBrief:
		return m.viewBrief()
	case ModeBriefEdit:
		return m.viewBriefEdit()
	case ModeRevise:
		return m.viewRevise()
	case ModeContext:
		return m.viewContext()
	case ModePreview:
		return m.viewPreview()
	case ModeApproval:
		return m.viewApproval()
	case ModeWorkspace:
		return m.viewWorkspace()
	case ModeRunning:
		return m.viewRunning()
	case ModeModels:
		return m.viewModels()
	case ModeAgents:
		return m.viewAgents()
	case ModeAgentDrill:
		return m.viewAgentDrill()
	case ModeRunSearch:
		return m.viewRunSearch()
	case ModeSettings:
		return m.viewSettings()
	case ModeSetEdit:
		return m.viewSetEdit()
	case ModeRuns:
		return m.viewRuns()
	case ModeDiff:
		return m.viewDiff()
	case ModeHelp:
		return m.viewHelp()
	case ModePalette:
		return m.viewPalette()
	case ModeTrust:
		return m.viewTrust()
	}
	return ""
}

// ---- Onboarding / Connect ----

var plannerOrder = []string{settings.PlannerCodex, settings.PlannerClaude, settings.PlannerDemo}

func (m *Model) plannerIndex() int {
	for i, p := range plannerOrder {
		if p == m.planner {
			return i
		}
	}
	return 2
}

func (m *Model) updateOnboarding(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.connectIdx > 0 {
			m.connectIdx--
		}
	case "down", "j":
		if m.connectIdx < len(plannerOrder)-1 {
			m.connectIdx++
		}
	case "r":
		return m, tea.Batch(m.probeCmd(), m.setStatus("Probing installed planners…"))
	case "l":
		return m.startLogin(plannerOrder[m.connectIdx])
	case "enter":
		return m.choosePlanner(plannerOrder[m.connectIdx])
	case "t":
		if m.svc.ProjectOK && !m.svc.Trusted {
			return m.openTrust(ModeOnboarding)
		}
	case "?":
		m.mode = ModeHelp
		m.returnMod = ModeOnboarding
	case "q":
		return m, tea.Quit
	}
	return m, nil
}

func (m *Model) choosePlanner(name string) (tea.Model, tea.Cmd) {
	m.planner = name
	m.approvalDirty = false
	if name == settings.PlannerDemo {
		if m.task == "" {
			m.task = "Add a safe divide helper to the calculator"
			m.composer.SetValue(m.task)
		}
	} else if m.composer.Value() == "" && m.task != "" {
		m.composer.SetValue(m.task)
	}
	g := m.svc.Global
	g.Planner = name
	if err := m.svc.SaveGlobal(g); err != nil {
		m.errMsg = "could not save planner: " + err.Error()
	}
	m.mode = ModeHome
	return m, m.setStatus("Planner set to " + name)
}

func (m *Model) updateConnect(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.connectIdx > 0 {
			m.connectIdx--
		}
	case "down", "j":
		if m.connectIdx < len(plannerOrder)-1 {
			m.connectIdx++
		}
	case "r":
		return m, tea.Batch(m.probeCmd(), m.setStatus("Re-probing planners and OpenCode…"))
	case "l":
		return m.startLogin(plannerOrder[m.connectIdx])
	case "enter":
		return m.choosePlanner(plannerOrder[m.connectIdx])
	case "esc":
		m.mode = ModeHome
	case "q":
		return m, tea.Quit
	}
	return m, nil
}

func (m *Model) startLogin(name string) (tea.Model, tea.Cmd) {
	adapter, err := app.PlannerFor(name)
	if err != nil {
		return m, m.setError(err.Error())
	}
	path, args, ok := adapter.LoginCommand()
	if !ok {
		return m, m.setStatus("Demo planner needs no login")
	}
	if path == "" {
		path, err = exec.LookPath(name)
		if err != nil {
			return m, m.setError(name + " is not installed — install it and ensure it is on PATH")
		}
	}
	cmd := exec.Command(path, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
		return loginDoneMsg{planner: name, err: err}
	})
}

func (m *Model) capabilitySummary(name string) (glyph string, styleKey string, line string) {
	c, ok := m.caps[name]
	if !ok && !m.opt.Demo {
		return "○", "muted", "not probed yet — press r to probe"
	}
	if !ok {
		c = planner.Capabilities{Name: name, Installed: true, AuthOK: true, Version: "offline"}
	}
	if !c.Installed {
		if name == settings.PlannerDemo {
			return "✓", "success", "built in · offline"
		}
		return "✕", "danger", "missing — " + c.Setup
	}
	line = "✓ installed"
	if c.Version != "" {
		line += " " + c.Version
	}
	if c.AuthOK {
		line += " · auth ok"
		if c.AuthStatus != "" {
			line += " (" + c.AuthStatus + ")"
		}
	} else if c.AuthStatus != "" {
		line += " · ▲ " + c.AuthStatus
	} else {
		line += " · ▲ auth unknown"
	}
	if c.LoginHint != "" && !c.AuthOK {
		line += " · run `" + c.LoginHint + "`"
	}
	if c.Err != "" {
		line += " · " + c.Err
	}
	return "✓", "success", line
}

func (m *Model) viewPlannerList(selected int) []string {
	var lines []string
	descs := map[string]string{
		settings.PlannerCodex:  "Codex CLI · read-only plan mode, uses your existing `codex login`",
		settings.PlannerClaude: "Claude Code · read-only plan mode, uses your existing Claude auth",
		settings.PlannerDemo:   "Built in · guided offline demo, no CLI, account, or network",
	}
	for i, name := range plannerOrder {
		arrow := "  "
		if i == selected {
			arrow = "▸ "
		}
		c, _ := m.caps[name]
		if !c.Installed && c.Name == "" && m.opt.Demo {
			c = planner.Capabilities{Installed: true, AuthOK: true, Version: "offline"}
		}
		glyph := "○"
		st := m.st.Muted
		if c.Installed {
			glyph = "✓"
			st = m.st.Success
		} else if c.Name != "" {
			glyph = "✕"
			st = m.st.Danger
		}
		row := arrow + st.Render(glyph) + " " + m.st.Title.Render(fmt.Sprintf("%-7s", name)) + " " + m.st.Muted.Render(descs[name])
		if i == selected {
			row = m.st.Selected.Render(arrow) + st.Render(glyph) + " " + m.st.Title.Render(fmt.Sprintf("%-7s", name)) + " " + m.st.Text.Render(descs[name])
		}
		lines = append(lines, clipANSI(row, m.w))
		_, _, summary := m.capabilitySummary(name)
		lines = append(lines, clipANSI("    "+m.st.Subtle.Render(summary), m.w))
	}
	return lines
}

func (m *Model) viewOnboarding() string {
	body := []string{}
	body = append(body, m.st.Title.Render("Turn a conversation into a reviewed coding brief."))
	body = append(body, m.st.Muted.Render("Plan read-only, edit the brief, approve the exact prompt, then run OpenCode."))
	body = append(body, "")
	body = append(body, m.st.Heading.Render("Choose a planner — only one is required"))
	body = append(body, m.viewPlannerList(m.connectIdx)...)
	body = append(body, "")
	body = append(body, m.st.Muted.Render("Your workspace: ")+clipPlain(m.workspace, max(10, m.w-16)))
	if m.svc.ProjectOK && !m.svc.Trusted {
		body = append(body, m.st.Warning.Render("▲ Repository settings detected — press t to review trust before they apply."))
	}
	hints := "↑↓ select · enter continue · l login · r probe · t trust · ? help · q quit"
	return m.frame(body, hints)
}

func (m *Model) viewConnect() string {
	body := []string{}
	body = append(body, m.st.Title.Render("Connect a planner"))
	body = append(body, m.st.Muted.Render("Auth is reused as-is. Login runs the official interactive CLI flow only when you press l."))
	body = append(body, "")
	body = append(body, m.viewPlannerList(m.connectIdx)...)
	body = append(body, "")
	oc := m.openCode
	ocGlyph := "✓"
	ocStyle := m.st.Success
	ocLine := "installed " + oc.Version
	if m.opt.Demo {
		ocLine = "offline demo simulation (no OpenCode call)"
	} else if oc.Name == "" {
		ocGlyph, ocStyle, ocLine = "○", m.st.Muted, "not probed yet — press r"
	} else if !oc.Installed {
		ocGlyph, ocStyle, ocLine = "✕", m.st.Danger, "missing — "+oc.Setup
	} else if oc.Err != "" {
		ocLine += " · " + oc.Err
	}
	body = append(body, m.st.Heading.Render("Executor: OpenCode"))
	body = append(body, ocStyle.Render(ocGlyph)+" "+m.st.Text.Render(clipPlain(ocLine, max(10, m.w-2))))
	if m.svc.ProjectOK && !m.svc.Trusted {
		body = append(body, m.st.Warning.Render("▲ Repository settings present and not trusted — /trust to review."))
	}
	hints := "↑↓ select · enter use planner · l official login · r re-probe · esc back"
	return m.frame(body, hints)
}

// ---- Palette / Help / Trust ----

type paletteItem struct {
	ID   string
	Name string
	Desc string
}

var paletteItems = []paletteItem{
	{"help", "/help", "Commands, keys, and status symbol legend"},
	{"home", "/home", "Return to the task composer"},
	{"connect", "/connect", "Planner status, login, and OpenCode check"},
	{"context", "/context", "Choose project files to copy into the planner dir"},
	{"preview", "/preview", "Show the exact planner payload (stdin)"},
	{"brief", "/brief", "Open the editable brief"},
	{"revise", "/revise", "Ask the planner to revise the brief"},
	{"approve", "/approve", "Review exact prompt, model, and working dir"},
	{"model", "/model", "Discover and choose the destination OpenCode model"},
	{"agents", "/agents", "Pick executor agent or inspect observed agents"},
	{"runs", "/runs", "Browse saved runs and resume safely"},
	{"diff", "/diff", "Observed Git working diff"},
	{"settings", "/settings", "Edit all settings (global or repository)"},
	{"trust", "/trust", "Trust or untrust this repository's settings"},
	{"stop", "/stop", "Cancel the active planning or execution"},
	{"resume", "/resume", "Open runs and resume a session without replay"},
	{"copy", "/copy", "Copy the current brief prompt to the clipboard"},
	{"save", "/save", "Save the current brief into PromptHelm data"},
	{"clear", "/clear", "Clear the current planning state"},
	{"demo", "/demo", "Start the offline guided demo"},
	{"palette", "/palette", "Searchable command palette"},
	{"quit", "/quit", "Quit PromptHelm"},
}

func (m *Model) openPalette() {
	m.returnMod = m.mode
	m.mode = ModePalette
	m.paletteFilter = ""
	m.paletteIdx = 0
}

func (m *Model) filteredPalette() []paletteItem {
	q := strings.ToLower(strings.TrimSpace(m.paletteFilter))
	var out []paletteItem
	for _, it := range paletteItems {
		if q == "" || strings.Contains(strings.ToLower(it.Name), q) || strings.Contains(strings.ToLower(it.Desc), q) {
			out = append(out, it)
		}
	}
	return out
}

func (m *Model) updatePalette(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = m.returnMod
		if m.mode == "" {
			m.mode = ModeHome
		}
	case "up", "ctrl+p":
		if m.paletteIdx > 0 {
			m.paletteIdx--
		}
	case "down", "ctrl+n":
		items := m.filteredPalette()
		if m.paletteIdx < len(items)-1 {
			m.paletteIdx++
		}
	case "enter":
		items := m.filteredPalette()
		if len(items) == 0 {
			return m, nil
		}
		if m.paletteIdx >= len(items) {
			m.paletteIdx = len(items) - 1
		}
		id := items[m.paletteIdx].ID
		ret := m.returnMod
		if ret == "" || ret == ModePalette {
			ret = ModeHome
		}
		if id == "stop" {
			return m.stopActiveWork()
		}
		m.mode = ret
		return m.executeCommandFrom(id, ret)
	case "backspace", "ctrl+h":
		r := []rune(m.paletteFilter)
		if len(r) > 0 {
			m.paletteFilter = string(r[:len(r)-1])
			m.paletteIdx = 0
		}
	case "ctrl+u":
		m.paletteFilter = ""
		m.paletteIdx = 0
	default:
		if msg.Type == tea.KeyRunes && len(msg.Runes) > 0 {
			m.paletteFilter += string(msg.Runes)
			m.paletteIdx = 0
		}
	}
	return m, nil
}

func (m *Model) stopActiveWork() (tea.Model, tea.Cmd) {
	switch {
	case m.cancelPlan != nil:
		m.cancelPlan()
		m.planID++
		m.cancelPlan = nil
		m.planCh = nil
		m.mode = ModeHome
		return m, m.setStatus("Planning cancelled")
	case m.running:
		m.cancelActiveRun()
		return m, nil
	default:
		return m, m.setStatus("No active run to stop")
	}
}

func (m *Model) viewPalette() string {
	body := []string{m.st.Title.Render("Command palette")}
	filter := m.paletteFilter
	if filter == "" {
		body = append(body, m.st.Muted.Render("⌕ ")+m.st.Subtle.Render("type to search commands…"))
	} else {
		body = append(body, m.st.Accent.Render("⌕ ")+m.st.Text.Render(filter))
	}
	body = append(body, "")
	items := m.filteredPalette()
	if len(items) == 0 {
		body = append(body, m.st.Muted.Render("No commands match that search."))
	}
	maxRows := m.bodyHeight() - 4
	if maxRows < 1 {
		maxRows = 1
	}
	start := 0
	if m.paletteIdx >= maxRows {
		start = m.paletteIdx - maxRows + 1
	}
	for i := start; i < len(items) && i < start+maxRows; i++ {
		it := items[i]
		arrow := "  "
		if i == m.paletteIdx {
			arrow = "▸ "
			body = append(body, clipANSI(m.st.Selected.Render(arrow+fmt.Sprintf("%-10s", it.Name)), m.w)+" "+clipPlain(it.Desc, max(4, m.w-14)))
		} else {
			body = append(body, clipANSI(m.st.Accent.Render(arrow+fmt.Sprintf("%-10s", it.Name)), m.w)+" "+m.st.Muted.Render(clipPlain(it.Desc, max(4, m.w-14))))
		}
	}
	return m.frame(body, "type to filter · ↑↓ select · enter run · esc close")
}

func (m *Model) updateHelp(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "enter", "q", "?":
		m.mode = m.returnMod
		if m.mode == "" || m.mode == ModeHelp {
			m.mode = ModeHome
		}
	case "up", "k":
		if m.helpScroll > 0 {
			m.helpScroll--
		}
	case "down", "j":
		m.helpScroll++
	case "pgup":
		m.helpScroll -= 8
		if m.helpScroll < 0 {
			m.helpScroll = 0
		}
	case "pgdown", " ":
		m.helpScroll += 8
	}
	return m, nil
}

func (m *Model) viewHelp() string {
	lines := []string{
		m.st.Title.Render("PromptHelm help"),
		"",
		m.st.Heading.Render("Flow"),
		"  compose → clarify → brief → approve → run → review",
		"  Planning is read-only in a clean isolated directory with only selected context.",
		"  Execution requires approval of the exact prompt, destination model, and working dir.",
		"  Any change invalidates approval and asks you to reconfirm.",
		"",
		m.st.Heading.Render("Slash commands"),
		"  /help      this help                 /connect  planner login & status",
		"  /context   choose context files      /preview  exact planner payload",
		"  /brief     open editable brief       /revise   ask planner to revise",
		"  /approve   review & approve prompt   /model    choose destination model",
		"  /agents    pick/inspect agents       /runs     saved runs & resume",
		"  /diff      observed Git diff         /settings all settings",
		"  /stop      cancel active work        /resume   resume a saved run",
		"  /trust     trust repository settings /copy /save /clear /palette /quit",
		"",
		m.st.Heading.Render("Keys"),
		"  enter submit · ctrl+j or alt+enter newline in a message",
		"  ctrl+k / " + m.svc.Settings.Keys.Palette + "  command palette",
		"  ctrl+c cancel active planning/run, or quit outside a run",
		"  brief: ↑↓ field · e edit · a approve · r revise · d diff · c copy · s save",
		"  run: tab focus panes · ↑↓ select/scroll · enter drill down · f filter",
		"       d git diff · r runs · /stop cancel · esc back",
		"  pickers: type to filter · ↑↓ move · enter select",
		"",
		m.st.Heading.Render("Status symbols (always paired with text)"),
		"  ✓ done / ok / completed      ◆ active / running",
		"  ▲ waiting / incomplete       ✕ failed / missing / denied",
		"  ○ inactive / unknown         ★ favorite model",
		"",
		m.st.Heading.Render("Evidence"),
		"  Test results are labelled reported unless run by Git/PromptHelm.",
		"  Commits and working-tree changes are Git-verified observations.",
		"  Usage/cost show unknown when the provider supplies none.",
		"  No telemetry is sent; transcripts are opt-in.",
	}
	maxW := max(20, m.w)
	var wrapped []string
	for _, l := range lines {
		// Preserve alignment for plain lines; clip instead of wrap.
		wrapped = append(wrapped, clipANSI(l, maxW))
	}
	mh := m.bodyHeight()
	win, off := viewport(wrapped, m.helpScroll, mh)
	m.helpScroll = off
	body := make([]string, mh)
	copy(body, win)
	hints := "↑↓/pgup/pgdn scroll · esc close"
	return m.frame(body, hints)
}

func (m *Model) openTrust(returnMod Mode) (tea.Model, tea.Cmd) {
	m.trustReturn = returnMod
	m.mode = ModeTrust
	return m, nil
}

func (m *Model) updateTrust(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "y", "Y", "enter":
		if err := m.svc.TrustWorkspace(m.workspace); err != nil {
			return m, m.setError("trust failed: " + err.Error())
		}
		m.syncAllFromSettings()
		if m.brief != nil {
			m.invalidateApproval("repository trust/settings changed")
		}
		m.mode = m.trustReturn
		if m.mode == "" {
			m.mode = ModeHome
		}
		return m, m.setStatus("Repository trusted — .prompthelm/config.json now applies")
	case "n", "N", "u":
		g := m.svc.Global
		delete(g.TrustedRepos, m.workspace)
		if err := m.svc.SaveGlobal(g); err != nil {
			return m, m.setError(err.Error())
		}
		m.svc.Trusted = false
		m.svc.Settings = m.svc.Global
		m.syncAllFromSettings()
		if m.brief != nil {
			m.invalidateApproval("repository trust/settings changed")
		}
		m.mode = m.trustReturn
		if m.mode == "" {
			m.mode = ModeHome
		}
		return m, m.setStatus("Repository untrusted — repository settings ignored")
	case "esc":
		m.mode = m.trustReturn
		if m.mode == "" {
			m.mode = ModeHome
		}
	}
	return m, nil
}

func (m *Model) viewTrust() string {
	body := []string{
		m.st.Title.Render("Trust this repository's settings?"),
		"",
		m.st.Text.Render("File: ") + clipPlain(settings.ProjectPath(m.workspace), max(10, m.w-8)),
		"",
		"The repository file may override planner, destination model, agent,",
		"permissions, concurrency, and auto-commit. Untrusted settings are never applied.",
		"",
	}
	if m.svc.ProjectOK {
		body = append(body, m.st.Muted.Render("Preview of requested overrides:"))
		p := m.setProject
		if p.AutoCommit != nil {
			body = append(body, fmt.Sprintf("  auto_commit = %v", *p.AutoCommit))
		}
		if p.Permissions != nil {
			body = append(body, "  permissions = "+*p.Permissions)
		}
		if p.ExecutorModel != nil {
			body = append(body, "  executor_model = "+*p.ExecutorModel)
		}
		if p.ExecutorAgent != nil {
			body = append(body, "  executor_agent = "+*p.ExecutorAgent)
		}
		if p.Planner != nil {
			body = append(body, "  planner = "+*p.Planner)
		}
		if p.Concurrency != nil {
			body = append(body, fmt.Sprintf("  concurrency = %d", *p.Concurrency))
		}
	} else {
		body = append(body, m.st.Muted.Render("No .prompthelm/config.json found in this workspace."))
	}
	body = append(body, "", m.st.Muted.Render("Trusted repos: "+strings.Join(m.svc.Global.TrustedList(), ", ")))
	return m.frame(body, "y trust · n untrust · esc cancel")
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
