package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/app"
	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/git"
	"github.com/prompthelm/prompthelm/internal/keepawake"
	"github.com/prompthelm/prompthelm/internal/planner"
	"github.com/prompthelm/prompthelm/internal/project"
	"github.com/prompthelm/prompthelm/internal/queue"
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
	"github.com/prompthelm/prompthelm/internal/storage"
)

// Mode identifies the active TUI screen.
type Mode string

const (
	ModeOnboarding   Mode = "onboarding"
	ModeHome         Mode = "home"
	ModeQuestions    Mode = "questions"
	ModeThinking     Mode = "thinking"
	ModeBrief        Mode = "brief"
	ModeBriefEdit    Mode = "brief-edit"
	ModeRevise       Mode = "revise"
	ModeContext      Mode = "context"
	ModePreview      Mode = "preview"
	ModeExactPrompt  Mode = "exact-prompt"
	ModeActionMenu   Mode = "action-menu"
	ModeApproval     Mode = "approval"
	ModeWorkspace    Mode = "workspace"
	ModeRunning      Mode = "run"
	ModeModels       Mode = "models"
	ModeAgents       Mode = "agents"
	ModeAgentDrill   Mode = "agent-drill"
	ModeRunSearch    Mode = "run-search"
	ModeSettings     Mode = "settings"
	ModeSetEdit      Mode = "settings-edit"
	ModeRuns         Mode = "runs"
	ModeDiff         Mode = "diff"
	ModeHelp         Mode = "help"
	ModePalette      Mode = "palette"
	ModeConnect      Mode = "connect"
	ModeTrust        Mode = "trust"
	ModeSummary      Mode = "summary"
	ModeSessions     Mode = "sessions"
	ModeLogs         Mode = "logs"
	ModeSteer        Mode = "steer"
	ModeQueue        Mode = "queue"
	ModeQueueConsent Mode = "queue-consent"
	ModeQueueAdd     Mode = "queue-add"
	ModeQueueEdit    Mode = "queue-edit"
	ModeQueueClear   Mode = "queue-clear"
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
	caps       map[string]planner.Capabilities
	openCode   executor.Capabilities
	err        error
	agents     []executor.AgentInfo
	agentsErr  error
	agentsDone bool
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
	reqID  int
}
type agentsDoneMsg struct {
	agents []executor.AgentInfo
	err    error
	reqID  int
}
type diffDoneMsg struct {
	text string
	err  error
}
type sessionsDoneMsg struct {
	sessions []executor.SessionInfo
	err      error
	reqID    int
}
type sessionEvidenceMsg struct {
	runID string
	reqID int
	info  executor.SessionInfo
	err   error
}
type stepEvidenceMsg struct {
	runID string
	index int
	ev    app.StepEvidence
}
type finalizeDoneMsg struct {
	run     *state.Run
	persist bool
}

type stepEvidenceTask struct {
	runID string
	index int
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
	opt            Options
	svc            *app.Service
	st             Styles
	w, h           int
	mode           Mode
	returnMod      Mode
	status         string
	errMsg         string
	statusSeq      int
	demoPrefill    bool
	settingsReturn Mode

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
	planSignals  map[string]bool
	planLastSig  time.Time
	planFirstSig time.Time
	planStage    map[string]string
	planStageOrd []string
	planWarnings []string
	planRetries  int
	planTools    int
	tickSeq      int
	spinnerFrame int

	// context picker
	candidates []app.Candidate
	selected   map[string]bool
	ctxFilter  string
	ctxIdx     int
	ctxPreview bool

	plannerModel   string
	projectProfile *project.Profile

	// brief
	brief            *brief.Brief
	plannerBrief     *brief.Brief
	prevPlannerBrief *brief.Brief
	briefUndo        []briefSnapshot
	briefVersion     int
	fieldIdx         int
	editField        brief.Field
	editor           Composer
	composer         Composer
	answer           Composer
	revise           Composer
	steerComposer    Composer

	// approval / execution
	model          string
	agent          string
	workspace      string
	prompt         string
	approvalDirty  bool
	approvalReason string
	approvalHash   string
	approvalScroll int
	pendingResume  *state.Run
	run            *state.Run // currently viewed run
	activeRun      *state.Run // live run receiving events, may differ from viewed
	runBase        git.Snapshot
	stepBase       git.Snapshot
	stepBases      map[string]git.Snapshot
	runEvCh        chan event.Event
	cancelRun      context.CancelFunc
	running        bool
	eventsClosed   bool
	pendingResult  *executor.RunResult
	fromRuns       bool
	runPersistTick int

	// activity view
	selAgent        string
	agentIdx        int
	revealSelAgent  bool
	followSelAgent  bool
	activityFocus   int // 0 agents, 1 timeline
	timelineScroll  int
	narrowTopScroll int
	eventFilter     string
	eventFilterOpen bool
	eventFilterIdx  int
	eventQuery      string
	searchBuf       string
	searchReturn    Mode
	drillAgentIdx   int
	drillScroll     int
	drillFilter     string
	drillFilterOpen bool
	drillFilterIdx  int
	drillQuery      string
	filterZones     []clickZone

	// monitor tabs, plan selection, and click targets
	runTab        string // activity, details, tests, changes, commits
	runTabScroll  map[string]int
	planIdx       int
	planCollapsed map[int]bool
	planFollow    bool
	runTabZones   []clickZone
	planZones     []clickZone

	// discovery pickers
	models         []executor.Model
	modelsErr      string
	modelsLoading  bool
	modelsReq      int
	modelFilter    string
	modelIdx       int
	modelFavOnly   bool
	actionZones    []clickZone
	actionMode     Mode
	rowZones       []clickZone
	modelZones     []clickZone
	agents         []executor.AgentInfo
	agentsErr      string
	agentsLoading  bool
	agentsReq      int
	agentsLoaded   bool
	agentsStale    bool
	agentsSig      string
	agentFilterStr string
	agentPickIdx   int
	agentPickZones []clickZone
	pickerReturn   Mode

	// setup mode (hands-free auto-plan + auto-approve + execute)
	handsFreeOverride int // 0 follow settings, 1 on for this session, -1 off
	handsFreeRounds   int
	autoAnswers       []string

	// agent tree collapse + click zones
	agentCollapsed map[string]bool
	agentZones     []clickZone
	lastClickY     int
	lastClickRow   int

	// runs / diff / help
	runs              []*state.Run
	runIdx            int
	diffText          string
	diffTitle         string
	diffStyled        bool
	diffReturn        Mode
	diffScroll        int
	helpScroll        int
	previewText       string
	previewReturn     Mode
	previewScroll     int
	ctxReturn         Mode
	exactPromptReturn Mode
	exactPromptText   string
	exactPromptScroll int
	actionMenuItems   []action
	actionMenuReturn  Mode
	actionMenuIdx     int
	actionMenuScroll  int
	actionMenuZones   []clickZone

	// palette
	paletteFilter string
	paletteIdx    int

	// connect / onboarding
	connectIdx int

	// settings
	setScope        string // "global" or "repo"
	setIdx          int
	setEditKey      string
	setEditBuf      string
	setProject      settings.Project
	setHasProj      bool
	settingsVer     int
	settingsZones   []clickZone
	setChoiceOpen   bool
	setChoiceKey    string
	setChoiceIdx    int
	setChoiceOpts   []settingChoice
	setChoiceOffset int

	runsZones []clickZone

	// trust
	trustReturn Mode

	// end summary / sessions
	summaryReturn       Mode
	logsReturn          Mode
	logsText            string
	logsScroll          int
	sessions            []executor.SessionInfo
	sessionsErr         string
	sessionsLoading     bool
	sessionsReq         int
	sessionIdx          int
	sessionsReturn      Mode
	sessionInfo         *executor.SessionInfo
	sessionErr          string
	sessionErrRunID     string
	sessionEvReq        int
	sessionsScope       string
	sessionZones        []clickZone
	summaryScroll       int
	summaryPinned       bool
	steerTarget         *state.Run
	steerReturn         Mode
	steerScroll         int
	steerShowPrompt     bool
	steerDetailed       bool
	steerWaitRunID      string
	steerFollowUp       string
	followUpOriginal    string
	followUpBaseline    string
	followUpSourceBrief *brief.Brief
	followUpContext     *planner.FollowUpContext
	followUpPrevContext *steerContextSnapshot
	continuationMode    string
	continuationReason  string
	lastButtonX         int
	lastButtonID        string
	lastClickAt         time.Time
	lastClickMode       Mode
	lastClickKind       string

	// durable follow-up queue (distinct from the step-evidence queue below)
	qStore         *queue.Store
	qState         *queue.Queue
	qWorkspace     string
	qErr           string
	qIdx           int
	qScroll        int
	qZones         []clickZone
	qClearZones    []clickZone
	qComposer      Composer
	qEditID        string
	qReturn        Mode
	qConsentScroll int
	qClearIdx      int
	qClearReturn   Mode
	qKeepAwake     bool
	qKeepAwakeCtl  *keepawake.Controller
	// Central keep-awake workload tracking (run/planning/finalization overlap).
	keepAwakeWorkloads    map[string]bool
	keepAwakeAcquireTried bool
	qClaim                *queue.Claim
	qLastRun              *state.Run
	qNotices              []string
	qBusy                 bool

	// async per-step Git evidence queue (serialized; never blocks Update)
	stepQueue        []stepEvidenceTask
	stepEvidenceBusy bool
	stepPendingKeys  map[string]bool
	stepStarts       map[string]git.Snapshot
	finalizing       bool
	finalizingRun    *state.Run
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
	m.caps[settings.PlannerDemo] = planner.Capabilities{Name: "demo", Installed: true, AuthOK: true, Version: "offline"}
	if opt.Version != "" {
		// buildinfo version is printed by the CLI; kept for tests if needed.
	}
	InitBackgroundDetection()
	m.st = m.stylesForTheme(svc.Settings.Display.Theme)
	m.composer = NewComposer("Describe the task, or type / for commands…")
	m.answer = NewComposer("Answer the planner's questions…")
	m.revise = NewComposer("Describe what to change in the brief…")
	m.steerComposer = NewComposer("Follow up: describe a correction or remaining work for this run…")
	m.qComposer = NewComposer("Queue a follow-up request…")
	m.qKeepAwakeCtl = keepawake.New()
	m.editor = NewComposer("")
	m.composer.Focus(true)
	m.layoutComposers()
	m.initQueue()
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
		m.demoPrefill = true
	} else if draft := storage.LoadDraft(opt.Paths); strings.TrimSpace(draft) != "" {
		m.composer.SetValue(draft)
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
		var agents []executor.AgentInfo
		var agentsErr error
		agentsDone := false
		if oc.Installed {
			agents, agentsErr = executor.DiscoverAgents(ctx)
			agentsDone = true
		}
		return probeDoneMsg{caps: caps, openCode: oc, agents: agents, agentsErr: agentsErr, agentsDone: agentsDone}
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
	m.statusSeq++
	return nil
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
		if m.followSelAgent && m.selAgent != "" {
			// Selection reveal follows the chosen agent across layout changes
			// until the user manually scrolls the summary/tree pane.
			m.revealSelAgent = true
		}
		m.layoutComposers()
		m.resetPointerState()
		return m, nil

	case clearStatusMsg:
		if msg.seq == m.statusSeq {
			m.status = ""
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
		if msg.agentsDone {
			m.applyAgentDiscovery(msg.agents, msg.agentsErr)
		} else if prev := m.agentsSig; prev != "" && prev != openCodeSignature(m.openCode) && len(m.agents) > 0 {
			// Binary/provider capabilities changed after the last discovery.
			m.agentsStale = true
		}
		return m, nil

	case loginDoneMsg:
		if msg.err != nil {
			m.errMsg = "Login flow for " + msg.planner + " failed: " + redact.SanitizeLine(msg.err.Error())
			m.status = ""
		} else {
			m.status = "Login flow for " + msg.planner + " finished; re-probing capabilities"
			m.errMsg = ""
		}
		return m, tea.Batch(m.probeCmd(), m.clearStatusSoon())

	case planEventMsg:
		if msg.reqID != m.planID {
			return m, nil
		}
		if m.mode != ModeThinking {
			// Late events arriving after completion/cancellation are ignored.
			return m, nil
		}
		m.observePlanningEvent(msg.ev)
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
		// Advance the request id so late stream events from this turn cannot
		// append to the next screen or a subsequent planning turn.
		m.endKeepAwakeWorkload("plan:" + strconv.Itoa(msg.reqID))
		m.planID++
		return m, m.handlePlanDone(msg)

	case execEventMsg:
		active := m.activeRun
		if active == nil {
			active = m.run
		}
		if active == nil || (msg.runID != "" && msg.runID != active.ID) {
			return m, nil
		}
		stepCmd := m.ingestEvent(active, msg.ev)
		var cmds []tea.Cmd
		if stepCmd != nil {
			cmds = append(cmds, stepCmd)
		}
		// While a completed step boundary is being committed, pause reading the
		// stream so the commit is applied before the next step's events enter
		// state; applyStepEvidenceMsg resumes the read loop when done.
		if m.runEvCh != nil && !m.stepEvidenceBusy {
			cmds = append(cmds, m.waitRunEvent(m.runEvCh, active.ID))
		}
		return m, tea.Batch(cmds...)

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
		// Request-ID guard: stale discovery responses from an older refresh
		// must not overwrite a newer list or clear an active loading state.
		if msg.reqID != 0 && msg.reqID != m.modelsReq {
			return m, nil
		}
		m.modelsLoading = false
		if msg.err != nil {
			m.modelsErr = msg.err.Error()
			if len(m.models) == 0 {
				m.models = nil
			}
		} else {
			m.modelsErr = ""
			m.models = msg.models
			m.modelIdx = 0
		}
		return m, nil

	case agentsDoneMsg:
		if msg.reqID != 0 && msg.reqID != m.agentsReq {
			return m, nil
		}
		m.agentsLoading = false
		m.applyAgentDiscovery(msg.agents, msg.err)
		m.agentPickIdx = 0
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

	case sessionsDoneMsg:
		if msg.reqID != 0 && msg.reqID != m.sessionsReq {
			return m, nil
		}
		m.sessionsLoading = false
		if msg.err != nil {
			m.sessionsErr = msg.err.Error()
			// Never leave a stale list from a different request/scope on
			// screen alongside a discovery error.
			m.sessions = nil
			m.sessionIdx = 0
			m.sessionZones = nil
		} else {
			m.sessionsErr = ""
			m.sessions = msg.sessions
			m.sessionIdx = 0
		}
		return m, nil

	case stepEvidenceMsg:
		return m, m.applyStepEvidenceMsg(msg)

	case finalizeDoneMsg:
		m.finalizing = false
		run := msg.run
		if run == nil {
			return m, nil
		}
		if m.finalizingRun != nil && m.finalizingRun.ID == run.ID {
			*m.finalizingRun = *run
			run = m.finalizingRun
			m.finalizingRun = nil
		} else if m.run != nil && m.run.ID == run.ID {
			*m.run = *run
			run = m.run
		} else if m.activeRun != nil && m.activeRun.ID == run.ID {
			*m.activeRun = *run
			run = m.activeRun
		}
		var transcript []byte
		if m.svc.Settings.Privacy.Transcripts {
			transcript = app.SanitizeTranscript(run)
		}
		_ = m.svc.SaveRun(run, transcript)
		m.reloadRuns()
		steerStopped := false
		if m.steerWaitRunID != "" && m.steerWaitRunID == run.ID {
			m.steerWaitRunID = ""
			steerStopped = true
		}
		if m.steerTarget != nil && m.steerTarget.ID == run.ID {
			m.steerTarget = run
		}
		cmd := m.finishRunStatus(run)
		if qCmd := m.queueAfterRunFinalized(run); qCmd != nil {
			cmd = tea.Batch(cmd, qCmd)
		}
		// Release this run's keep-awake workload only after finalization and
		// queue dispatch have settled so the next run (if any) is already
		// tracked before the assertion can be dropped.
		m.endKeepAwakeWorkload("run:" + run.ID)
		if steerStopped {
			if m.mode == ModeSteer {
				m.steerScroll = 0
			}
			steerMsg := "Run " + redact.SanitizeLine(run.ID) + " stopped and finalized — review verified work, then press enter to continue"
			return m, tea.Batch(cmd, m.setStatus(steerMsg))
		}
		return m, cmd

	case sessionEvidenceMsg:
		if msg.reqID != 0 && msg.reqID != m.sessionEvReq {
			// A newer session-evidence request superseded this response.
			return m, nil
		}
		if msg.err != nil {
			m.sessionErr = redact.SanitizeLine(msg.err.Error())
			m.sessionErrRunID = msg.runID
			return m, nil
		}
		if m.sessionErrRunID == "" || m.sessionErrRunID == msg.runID {
			m.sessionErr = ""
			m.sessionErrRunID = ""
		}
		info := msg.info
		m.sessionInfo = &info
		run := m.run
		if run == nil || run.ID != msg.runID {
			if loaded, err := m.svc.Store.LoadRun(msg.runID); err == nil {
				run = loaded
			}
		}
		if run != nil && run.ID == msg.runID {
			applySessionEvidence(run, info)
			run.Summary = run.BuildSummary(m.now())
			if m.run != nil && m.run.ID == run.ID {
				m.saveRunQuiet()
			} else {
				_ = m.svc.SaveRun(run, nil)
			}
			if m.mode == ModeSummary && m.run != nil && m.run.ID == run.ID {
				m.summaryScroll = 0
				m.summaryPinned = false
			}
		}
		return m, nil
	}

	if mm, ok := msg.(tea.MouseMsg); ok {
		return m.handleMouse(mm)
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
	m.steerComposer.SetWidth(w)
	m.steerComposer.SetMaxLines(4)
	m.qComposer.SetWidth(w)
	m.qComposer.SetMaxLines(4)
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
			if m.followUpActive() {
				return m.cancelFollowUpPlanning("Follow-up planning cancelled — draft preserved; source run unchanged")
			}
			m.cancelPlanningWorkload()
			m.mode = ModeHome
			m.planID++
			m.restoreTaskToComposer()
			if m.qClaim != nil {
				m.pauseQueueClaim("queued planning cancelled — review before resuming")
			}
			return m, m.setStatus("Planning cancelled — task restored to composer")
		case ModeQuestions:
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
		case ModeWorkspace:
			m.editor.Focus(false)
			m.mode = ModeApproval
			return m, m.setStatus("Working directory unchanged")
		case ModeBriefEdit, ModeSetEdit:
			m.mode = m.parentEditMode()
			return m, nil
		case ModeSteer:
			m.steerComposer.Focus(false)
			ret := m.steerReturn
			if ret == "" || ret == ModeSteer {
				if m.run != nil {
					ret = ModeRunning
				} else {
					ret = ModeHome
				}
			}
			m.mode = ret
			return m, nil
		default:
			return m, m.quitModel()
		}
	}

	// Global palette binding outside focused text editors.
	typing := m.mode == ModeHome || m.mode == ModeQuestions || m.mode == ModeBriefEdit ||
		m.mode == ModeRevise || m.mode == ModeContext || m.mode == ModeSetEdit ||
		m.mode == ModeWorkspace || m.mode == ModePalette || m.mode == ModeModels ||
		m.mode == ModeAgents || m.mode == ModeOnboarding || m.mode == ModeConnect ||
		m.mode == ModeRunSearch || m.mode == ModeSteer || m.mode == ModeQueueAdd || m.mode == ModeQueueEdit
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
	case ModeExactPrompt:
		return m.updateExactPrompt(msg)
	case ModeActionMenu:
		return m.updateActionMenu(msg)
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
	case ModeSummary:
		return m.updateSummary(msg)
	case ModeSessions:
		return m.updateSessions(msg)
	case ModeLogs:
		return m.updateLogs(msg)
	case ModeSteer:
		return m.updateSteer(msg)
	case ModeQueue:
		return m.updateQueue(msg)
	case ModeQueueConsent:
		return m.updateQueueConsent(msg)
	case ModeQueueAdd, ModeQueueEdit:
		return m.updateQueueInput(msg)
	case ModeQueueClear:
		return m.updateQueueClear(msg)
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
	case ModeExactPrompt:
		return "exact prompt"
	case ModeActionMenu:
		return "actions"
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
	case ModeSummary:
		return "run summary"
	case ModeSessions:
		return "OpenCode sessions"
	case ModeLogs:
		return "run logs"
	case ModeSteer:
		return "follow up"
	case ModeQueue:
		return "follow-up queue"
	case ModeQueueConsent:
		return "queue consent"
	case ModeQueueAdd:
		return "queue request"
	case ModeQueueEdit:
		return "edit queued request"
	case ModeQueueClear:
		return "clear queue scope"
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
	if !m.opt.Demo && !m.isDemoPlanner() && m.mode != ModeOnboarding {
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

// prioritizeEscapeHint moves a back/escape binding next to the first hint so
// narrow footers with a transient status line still surface the way out.
func prioritizeEscapeHint(parts []string) []string {
	esc := -1
	for i, p := range parts {
		if strings.Contains(p, "esc") {
			esc = i
			break
		}
	}
	if esc <= 1 {
		return parts
	}
	out := make([]string, 0, len(parts))
	out = append(out, parts[0], parts[esc])
	for i, p := range parts {
		if i == 0 || i == esc {
			continue
		}
		out = append(out, p)
	}
	return out
}

// footerHeight is 2 rows normally, and expands to 3 while a transient status
// message is visible so the status row never steals contextual shortcut rows.
func (m *Model) footerHeight() int {
	if m.errMsg == "" && m.status != "" {
		return 3
	}
	return 2
}

func (m *Model) renderFooter(hints string) []string {
	footerH := m.footerHeight()
	if m.errMsg != "" {
		// Errors stay visible until the next action or explicit dismissal.
		// Wrap them across both footer rows so long planner/OpenCode failures
		// are readable instead of disappearing or being cut to one line.
		wrapped := wrapPlain("✕ "+redact.SanitizeLine(m.errMsg), max(8, m.w-2))
		if len(wrapped) > 1 {
			if len(wrapped) > 2 {
				wrapped = wrapped[:2]
				wrapped[1] = clipPlain(wrapped[1]+"…", max(8, m.w-2))
			}
			lines := make([]string, 0, 2)
			for _, l := range wrapped {
				lines = append(lines, padANSI(m.st.Danger.Render(l), m.w))
			}
			for len(lines) < 2 {
				lines = append(lines, strings.Repeat(" ", m.w))
			}
			return lines
		}
	}
	status := ""
	switch {
	case m.errMsg != "":
		status = m.st.Danger.Render("✕ " + clipPlain(redact.SanitizeLine(m.errMsg), m.w-2))
	case m.status != "":
		status = m.st.Accent.Render("◆ " + clipPlain(m.status, m.w-2))
	}
	parts := prioritizeEscapeHint(strings.Split(hints, " · "))
	hintRows := footerH
	if status != "" {
		hintRows = footerH - 1
	}
	var packed []string
	if hints != "" && hintRows > 0 {
		packed, _ = packSegments(parts, m.w, hintRows)
	}
	lines := make([]string, 0, footerH)
	if status != "" {
		lines = append(lines, padANSI(status, m.w))
	}
	for i := 0; i < hintRows; i++ {
		if i < len(packed) {
			lines = append(lines, padANSI(m.st.Muted.Render(packed[i]), m.w))
		} else {
			lines = append(lines, strings.Repeat(" ", m.w))
		}
	}
	for len(lines) < footerH {
		lines = append(lines, strings.Repeat(" ", m.w))
	}
	if len(lines) > footerH {
		lines = lines[:footerH]
	}
	return lines
}

// bodyHeight reserves 1 header + 1 rule + footer rows.
func (m *Model) bodyHeight() int {
	h := m.h - 2 - m.footerHeight()

	if h < 3 {
		h = 3
	}
	return h
}

func (m *Model) frame(body []string, hints string) string {
	mh := m.bodyHeight()
	footerH := m.footerHeight()
	win, _ := viewport(body, 0, mh)
	lines := make([]string, 0, m.h)
	lines = append(lines, m.renderHeader())
	if buttons := m.actions(); len(buttons) > 0 {
		lines = append(lines, m.actionBar(buttons))
	} else {
		lines = append(lines, m.renderRule())
	}
	for _, l := range win {
		lines = append(lines, padANSI(l, m.w))
	}
	for len(lines) < m.h-footerH {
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
	m.rowZones = nil
	m.actionZones = nil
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
	case ModeExactPrompt:
		return m.viewExactPrompt()
	case ModeActionMenu:
		return m.viewActionMenu()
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
	case ModeSummary:
		return m.viewSummary()
	case ModeSessions:
		return m.viewSessions()
	case ModeLogs:
		return m.viewLogs()
	case ModeSteer:
		return m.viewSteer()
	case ModeQueue:
		return m.viewQueue()
	case ModeQueueConsent:
		return m.viewQueueConsent()
	case ModeQueueAdd, ModeQueueEdit:
		return m.viewQueueInput()
	case ModeQueueClear:
		return m.viewQueueClear()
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
	case "home":
		m.connectIdx = 0
	case "end":
		m.connectIdx = len(plannerOrder) - 1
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
		m.helpScroll = 0
	case "m":
		m.openModelPicker(ModeOnboarding)
		return m, m.discoverModelsCmd()
	case "s":
		m.openSettings(ModeOnboarding)
	case "h":
		return m, m.setStatus(m.toggleHandsFree())
	case "q":
		return m, m.quitModel()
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
			m.demoPrefill = true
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
	case "home":
		m.connectIdx = 0
	case "end":
		m.connectIdx = len(plannerOrder) - 1
	case "r":
		return m, tea.Batch(m.probeCmd(), m.setStatus("Re-probing planners and OpenCode…"))
	case "l":
		return m.startLogin(plannerOrder[m.connectIdx])
	case "enter":
		return m.choosePlanner(plannerOrder[m.connectIdx])
	case "t":
		if m.svc.ProjectOK && !m.svc.Trusted {
			return m.openTrust(ModeConnect)
		}
	case "?":
		m.returnMod = ModeConnect
		m.helpScroll = 0
		m.mode = ModeHelp
	case "esc":
		m.mode = ModeHome
	case "q":
		return m, m.quitModel()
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
	} else {
		if c.AuthStatus != "" {
			line += " · ▲ " + c.AuthStatus
		} else {
			line += " · ▲ auth unknown"
		}
		if c.LoginHint != "" {
			line += " · run `" + c.LoginHint + "`"
		}
		if c.Err != "" {
			line += " · " + c.Err
		}
		return "▲", "warning", line
	}
	if c.Err != "" {
		line += " · " + c.Err
	}
	return "✓", "success", line
}

func (m *Model) viewPlannerList(selected, baseY int) []string {
	var lines []string
	descs := map[string]string{
		settings.PlannerCodex:  "OpenAI via Codex · read-only plan mode, uses your existing `codex login`",
		settings.PlannerClaude: "Anthropic via Claude · read-only plan mode, uses your existing Claude auth",
		settings.PlannerDemo:   "Offline demo · built in, guided, no CLI, account, or network",
	}
	for i, name := range plannerOrder {
		y := baseY + len(lines)
		m.rowZones = append(m.rowZones, clickZone{X1: m.w - 1, Y0: y, Y1: y + 1, Index: i})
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
			if !c.AuthOK {
				glyph = "▲"
				st = m.st.Warning
			}
		} else if c.Name != "" {
			glyph = "✕"
			st = m.st.Danger
		}
		headPlain := arrow + glyph + " " + fmt.Sprintf("%-7s", name) + " "
		headStyled := m.st.Selected.Render(arrow) + st.Render(glyph) + " " + m.st.Title.Render(fmt.Sprintf("%-7s", name)) + " "
		descStyle := m.st.Muted
		if i == selected {
			descStyle = m.st.Text
		}
		descW := max(10, m.w-strWidth(headPlain))
		_, _, summary := m.capabilitySummary(name)
		if m.bodyHeight() < 20 {
			// On short terminals keep two rows per planner so the Executor
			// and Workspace sections remain on screen; use an ellipsis rather
			// than cutting mid-word.
			lines = append(lines, clipANSI(headStyled+descStyle.Render(clipPlain(descs[name], descW)), m.w))
			lines = append(lines, clipANSI("    "+m.st.Subtle.Render(clipPlain(summary, max(10, m.w-4))), m.w))
			continue
		}
		descLines := wrapPlain(descs[name], descW)
		if len(descLines) == 0 {
			descLines = []string{""}
		}
		lines = append(lines, clipANSI(headStyled+descStyle.Render(descLines[0]), m.w))
		indent := strings.Repeat(" ", strWidth(headPlain))
		for _, l := range descLines[1:] {
			lines = append(lines, clipANSI(indent+descStyle.Render(l), m.w))
		}
		for _, l := range wrapPlain(summary, max(10, m.w-4)) {
			lines = append(lines, clipANSI("    "+m.st.Subtle.Render(l), m.w))
		}
	}
	return lines
}

// onboardMetaLine renders a labelled onboarding metadata row without cutting
// words in half. Compact values/phrases are chosen by the caller; if a value
// still exceeds the width it is clipped at a word boundary with an ellipsis.
func (m *Model) onboardMetaLine(label, value, note string) string {
	const labelW = 11
	label = strings.TrimRight(label, " ")
	pad := label
	if padW := strWidth(pad); padW < labelW {
		pad += strings.Repeat(" ", labelW-padW)
	}
	budget := max(8, m.w-labelW)
	if strWidth(value)+strWidth(note) <= budget {
		return m.st.Muted.Render(pad) + m.st.Text.Render(value) + m.st.Subtle.Render(note)
	}
	if strWidth(value) <= budget {
		rem := budget - strWidth(value)
		return m.st.Muted.Render(pad) + m.st.Text.Render(value) + m.st.Subtle.Render(clipPlainWords(note, rem))
	}
	return m.st.Muted.Render(pad) + m.st.Text.Render(clipPlainWords(value, budget))
}

func (m *Model) viewOnboarding() string {
	body := []string{}
	body = append(body, m.st.Title.Render("Turn a conversation into a reviewed coding brief."))
	for _, l := range wrapPlain("Plan read-only, edit the brief, approve the exact prompt, then run OpenCode.", max(10, m.w)) {
		body = append(body, m.st.Muted.Render(l))
	}
	body = append(body, "")
	body = append(body, m.st.Heading.Render("Choose a planner — only one is required"))
	body = append(body, m.viewPlannerList(m.connectIdx, 2+len(body))...)
	body = append(body, "")
	ocGlyph, _, ocLine := m.openCodeSummary()
	body = append(body, m.onboardMetaLine("Executor", "OpenCode", " · "+ocGlyph+" "+ocLine))
	model := m.model
	if model == "" {
		if m.w < 72 {
			model = "(choose m)"
		} else {
			model = "(choose with m)"
		}
	}
	body = append(body, m.onboardMetaLine("Setup", "model "+model+" · agent "+orDash(m.agent), " · "+m.svc.Settings.Permissions+" permissions"))
	policyNote := " · setup mode " + m.handsFreeSummary()
	if m.w < 72 {
		policyNote = strings.Replace(policyNote, " · scope ", " · ", 1)
	}
	body = append(body, m.onboardMetaLine("Policy", gitPolicyLabel(m.svc.Settings), policyNote))
	body = append(body, m.st.Muted.Render("Your workspace: ")+clipPlain(m.workspace, max(10, m.w-16)))
	if m.probeErr != nil {
		body = append(body, m.st.Warning.Render("▲ Probe: "+clipPlain(redact.SanitizeLine(m.probeErr.Error()), max(10, m.w-10))))
	}
	if m.svc.ProjectOK && !m.svc.Trusted {
		body = append(body, m.st.Warning.Render("▲ Repository settings detected — press t to review trust before they apply."))
	}
	hints := "↑↓ select · enter continue · m model · s settings · h hands-free · l login · r probe · t trust · ? help · q quit"
	return m.frame(body, hints)
}

func (m *Model) openCodeSummary() (glyph, styleKey, line string) {
	oc := m.openCode
	glyph, styleKey, line = "✓", "success", "installed "+oc.Version
	if m.opt.Demo {
		line = "offline demo simulation (no OpenCode call)"
	} else if oc.Name == "" {
		glyph, styleKey, line = "○", "muted", "not probed yet — press r"
	} else if !oc.Installed {
		glyph, styleKey, line = "✕", "danger", "missing — "+oc.Setup
	} else if oc.Err != "" {
		line += " · " + oc.Err
	}
	return glyph, styleKey, line
}

func (m *Model) viewConnect() string {
	body := []string{}
	body = append(body, m.st.Title.Render("Connect a planner"))
	for _, l := range wrapPlain("Auth is reused as-is. Login runs the official interactive CLI flow only when you press l.", max(10, m.w)) {
		body = append(body, m.st.Muted.Render(l))
	}
	body = append(body, "")
	body = append(body, m.viewPlannerList(m.connectIdx, 2+len(body))...)
	body = append(body, "")
	ocGlyph, ocStyleKey, ocLine := m.openCodeSummary()
	ocStyle := m.st.Success
	if ocStyleKey == "muted" {
		ocStyle = m.st.Muted
	} else if ocStyleKey == "danger" {
		ocStyle = m.st.Danger
	}
	body = append(body, m.st.Heading.Render("Executor: OpenCode"))
	body = append(body, ocStyle.Render(ocGlyph)+" "+m.st.Text.Render(clipPlain(ocLine, max(10, m.w-2))))
	body = append(body, m.st.Muted.Render("Workspace ")+clipPlain(m.workspace, max(10, m.w-11)))
	if m.probeErr != nil {
		body = append(body, m.st.Warning.Render("▲ Probe: "+clipPlain(redact.SanitizeLine(m.probeErr.Error()), max(10, m.w-10))))
	}
	if m.svc.ProjectOK && !m.svc.Trusted {
		body = append(body, m.st.Warning.Render("▲ Repository settings present and not trusted — press t or /trust to review."))
	}
	hints := "↑↓ select · enter use · l login · r re-probe · t trust · ? help · esc back"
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
	{"run", "/run", "Return to the active or current run view"},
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
	{"settings", "/settings", "Edit settings with visible choices, ranges, formats, and current/default values"},
	{"hands-free", "/hands-free", "Toggle setup mode (auto-plan, auto-approve, execute) for this session"},
	{"summary", "/summary", "End-of-run summary, evidence, and action menu"},
	{"sessions", "/sessions", "Discover workspace-scoped OpenCode sessions and usage"},
	{"logs", "/logs", "Detailed sanitized run log (separate from run overview)"},
	{"steer", "/steer", "Follow up: queue live runs or inspect verified work and refine a continuation"},
	{"queue", "/queue", "Durable FIFO follow-up queue and hands-free batch consent"},
	{"trust", "/trust", "Trust or untrust this repository's settings"},
	{"stop", "/stop", "Cancel the active planning or execution"},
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
	items := m.filteredPalette()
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
		if m.paletteIdx < len(items)-1 {
			m.paletteIdx++
		}
	case "home":
		m.paletteIdx = 0
	case "end":
		if len(items) > 0 {
			m.paletteIdx = len(items) - 1
		}
	case "pgup":
		m.paletteIdx -= 6
		if m.paletteIdx < 0 {
			m.paletteIdx = 0
		}
	case "pgdown":
		m.paletteIdx += 6
		if len(items) > 0 && m.paletteIdx >= len(items) {
			m.paletteIdx = len(items) - 1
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
		if msg.Type == tea.KeySpace {
			m.paletteFilter += " "
			m.paletteIdx = 0
		} else if msg.Type == tea.KeyRunes && len(msg.Runes) > 0 {
			m.paletteFilter += string(msg.Runes)
			m.paletteIdx = 0
		}
	}
	return m, nil
}

func (m *Model) stopActiveWork() (tea.Model, tea.Cmd) {
	switch {
	case m.cancelPlan != nil:
		m.cancelPlanningWorkload()
		m.planID++
		m.planCh = nil
		m.mode = ModeHome
		m.queueDisarmQuiet()
		m.stopQueueKeepAwake()
		if m.qClaim != nil {
			m.pauseQueueClaim("queued planning stopped — review before resuming")
		}
		return m, m.setStatus("Planning cancelled")
	case m.running:
		m.cancelActiveRun()
		m.stopQueueKeepAwake()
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
	return m.frame(body, "type to filter · ↑↓/pgup/pgdn · enter run · esc close")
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
	case "home":
		m.helpScroll = 0
	case "end":
		m.helpScroll = 1 << 20
	}
	return m, nil
}

func (m *Model) viewHelp() string {
	body := []string{m.st.Title.Render("PromptHelm help")}
	add := func(line string) {
		leading := len(line) - len(strings.TrimLeft(line, " "))
		cont := leading + 2
		if cont > 12 {
			cont = 12
		}
		wrapped := wrapPlain(line, max(16, m.w))
		if len(wrapped) == 0 {
			body = append(body, "")
			return
		}
		body = append(body, wrapped[0])
		pad := strings.Repeat(" ", cont)
		for _, l := range wrapped[1:] {
			body = append(body, pad+strings.TrimLeft(l, " "))
		}
	}
	body = append(body, m.st.Heading.Render("Flow"))
	add("  compose → clarify → brief → approve → run → summary")
	add("  Planning: read-only isolated dir; live observed lifecycle.")
	add("  Approval binds prompt/model/agent/routing/dir/permissions/Git.")
	add("  Any material change re-binds; hash shown on approval.")
	add("  Hands-free (h or /hands-free): opt-in auto-plan/approve/run.")
	add("  Git policy: off observe-only; end after run; step per boundary.")
	add("  Follow up: u or /steer; live enter queues; completed refines.")
	add("  ctrl+d toggles concise/detailed view; approval always resets.")
	add("  Queue: run/follow-up show count/order/state; /queue edits.")
	add("  Resume session only if compatible (same workspace/model consent).")
	body = append(body, m.st.Heading.Render("Slash commands (type at home composer)"))
	for _, it := range paletteItems {
		prefix := fmt.Sprintf("  %-10s ", it.Name)
		descW := max(12, m.w-strWidth(prefix))
		lines := wrapPlain(it.Desc, descW)
		body = append(body, prefix+lines[0])
		for _, l := range lines[1:] {
			body = append(body, strings.Repeat(" ", strWidth(prefix))+l)
		}
	}
	add("  / outside a message opens the searchable palette; ctrl+k works from the composer too.")
	body = append(body, "")
	body = append(body, m.st.Heading.Render("Keys"))
	add("  enter submit · ctrl+j or alt+enter newline in a message · esc backs out")
	paletteKey := m.svc.Settings.Keys.Palette
	if paletteKey == "ctrl+k" {
		paletteKey = ""
	} else {
		paletteKey = " / " + paletteKey
	}
	add("  ctrl+k" + paletteKey + " command palette · " + m.svc.Settings.Keys.Help + " help (at Home when composer is empty)")
	add("  ctrl+c cancels active planning/run, or quits outside a run")
	add("  brief: ↑↓ field · e edit · u undo · a approve · h hands-free · r revise · d diff · c copy · s save · p payload")
	add("  approval: enter approve · u undo · h hands-free · m model · g agent · w dir · b brief · p payload · ↑↓/pg scroll")
	add("       routing: auto=uses fresh OpenCode capabilities; manual=exact; stale=ask; missing=default primary")
	add("       approval/runs show rationale, evidence, proposed roles and fallbacks; proposed roles are not observed")
	add("  planning lifecycle: profile/stages/tools/retries/warnings; silent wait hint; duplicate/late events ignored; no invented progress")
	add("  run: tab focus · ↑↓ select/scroll · enter drill · ←→/h/l fold agents · f filter chooser · / search · x failure")
	add("       s summary · u follow up · d git diff · r runs · p payload · ctrl+c cancel · esc back")
	add("       filter chooser: ↑↓/1-5 highlight · enter apply · esc cancel · 1/All resets; click rows/actions")
	add("  settings: ↑↓ rows · enter/space chooses or edits · p scope · u clear repo override · t trust · esc back")
	add("       choice/bool rows open a chooser with current/default labels; text/numeric rows show format/range and recovery")
	add("  overview: Home shows idle/active/last-run/history + operations + follow-ups; run header groups running/failed/waiting")
	add("  summary: ↑↓/pg scroll · enter/v run · u follow up · d diff · r runs · n home · c copy · esc back")
	add("  follow up: type correction · enter queues during an active run (run continues) or refines a completed run with the planner · ctrl+d simple/detailed view · ctrl+p prompt · esc back")
	add("  queued follow-ups: run screen and follow-up view show count/order/status; review, edit, or remove in /queue · automatic FIFO dispatch starts only after the predecessor run finalizes")
	add("  queue (/queue): a add · enter consent · e edit · [ ] reorder · p pause · t retry · d remove pending · c/C cancel")
	add("       space pause queue · s stop after current · x clear · K keep-awake · r reload · esc back")
	add("  queue consent: enter authorize finite batch · K keep-awake · pgup/pgdn scroll · esc back")
	add("       keep-awake (macOS): keep_awake=on auto-owns caffeinate -i during active workloads; K toggles a manual override")
	add("       idle sleep only (display may sleep; screen lock works); closed lid needs macOS closed-display mode (power + external display + keyboard/mouse)")
	add("  runs: u follow up on selected historical run (lineage preserved) · enter view · r resume")
	add("  sessions: ↑↓ select · enter attach evidence to current run · r refresh · esc back")
	add("  logs: ↑↓/pg scroll sanitized detailed log · esc back")
	add("  lists: type to filter · ↑↓/pgup/pgdn/home/end move · enter select · esc back")
	add("  mouse: click selects · double-click opens/chooses · star toggles favorite · wheel scrolls")
	add("  onboarding: m model · s settings · h hands-free · l login · r probe · t trust")
	add("  help: ↑↓/pgup/pgdn/home/end scroll · esc close")
	body = append(body, "")
	body = append(body, m.st.Heading.Render("Status symbols (always paired with text)"))
	add("  ✓ done / ok / completed      ◆ active / running")
	add("  ● running operation          ◐ waiting operation / job")
	add("  ▲ waiting / incomplete       ✕ failed / missing / denied")
	add("  ○ inactive / unknown         ★ favorite model")
	body = append(body, "")
	body = append(body, m.st.Heading.Render("Evidence"))
	add("  Test results are labelled reported unless run by Git/PromptHelm.")
	add("  Commits and working-tree changes are Git-verified observations; step commits carry their step. Model turns ≠ planned steps.")
	add("  Usage/cost show unknown when the provider supplies none; step usage and scoped session totals are separate.")
	add("  /sessions discovers workspace-verified OpenCode sessions; attaching one records session evidence apart from streamed usage.")
	add("  /logs shows the detailed sanitized log separately within retention/privacy limits.")
	add("  Summaries separate Completed (observed) from Remaining / unresolved; every finished summary")
	add("  persists outcome + next actions (incl. failure/cancel). No telemetry; opt-in transcripts sanitized.")
	var wrapped []string
	for _, l := range body {
		if strWidth(stripANSI(l)) > max(20, m.w) {
			for _, part := range wrapPlain(stripANSI(l), max(20, m.w)) {
				wrapped = append(wrapped, clipPlain(part, max(20, m.w)))
			}
			continue
		}
		wrapped = append(wrapped, clipANSI(l, max(20, m.w)))
	}
	mh := m.bodyHeight()
	win, off, showTop, showBottom := viewportReserved(wrapped, m.helpScroll, mh, false)
	m.helpScroll = off
	filled := make([]string, 0, mh)
	if showTop {
		filled = append(filled, m.st.Subtle.Render(clipPlain("↑ more above — home/pgup", max(8, m.w))))
	}
	filled = append(filled, win...)
	if showBottom {
		filled = append(filled, m.st.Subtle.Render(clipPlain("↓ more below — pgdown/end", max(8, m.w))))
	}
	hints := "↑↓/pgup/pgdn/home/end scroll · esc close"
	return m.frame(filled, hints)
}
func (m *Model) openTrust(returnMod Mode) (tea.Model, tea.Cmd) {
	m.trustReturn = returnMod
	m.setProject, m.setHasProj, _ = settings.LoadProject(m.workspace)
	if m.setProject.Version == 0 {
		m.setProject.Version = 1
	}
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
	}
	for _, l := range wrapPlain("The repository file may override planner, destination model, agent, permissions, concurrency, and auto-commit. Untrusted settings are never applied.", max(10, m.w)) {
		body = append(body, m.st.Text.Render(l))
	}
	body = append(body, "")
	// Re-read the repository file so the preview is never stale if it changed
	// or appeared after startup.
	p, hasProj, projErr := settings.LoadProject(m.workspace)
	if projErr != nil {
		for _, l := range wrapPlain("✕ Invalid repository settings: "+redact.SanitizeLine(projErr.Error()), max(10, m.w)) {
			body = append(body, m.st.Warning.Render(l))
		}
		body = append(body, m.st.Muted.Render("Fix .prompthelm/config.json before trusting; trust will not be recorded."))
	} else if hasProj {
		body = append(body, m.st.Muted.Render("Preview of requested overrides:"))
		trim := func(v string) string { return clipPlain(redact.SanitizeLine(v), max(10, m.w-20)) }
		if p.AutoCommit != nil {
			body = append(body, fmt.Sprintf("  auto_commit = %v", *p.AutoCommit))
		}
		if p.Permissions != nil {
			body = append(body, "  permissions = "+trim(*p.Permissions))
		}
		if p.ExecutorModel != nil {
			body = append(body, "  executor_model = "+trim(*p.ExecutorModel))
		}
		if p.ExecutorAgent != nil {
			body = append(body, "  executor_agent = "+trim(*p.ExecutorAgent))
		}
		if p.Planner != nil {
			body = append(body, "  planner = "+trim(*p.Planner))
		}
		if p.Concurrency != nil {
			body = append(body, fmt.Sprintf("  concurrency = %d", *p.Concurrency))
		}
	} else {
		body = append(body, m.st.Muted.Render("No .prompthelm/config.json found in this workspace."))
	}
	body = append(body, "", m.st.Muted.Render(clipPlain("Trusted repos: "+strings.Join(m.svc.Global.TrustedList(), ", "), max(10, m.w))))
	return m.frame(body, "y trust · n untrust · esc cancel")
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
