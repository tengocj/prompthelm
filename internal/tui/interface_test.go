package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/planner"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
	"github.com/prompthelm/prompthelm/internal/storage"
)

var interfaceSizes = [][2]int{{64, 20}, {80, 24}, {120, 40}, {250, 32}}

// checkAtSizes asserts frame bounds and required accessible labels for one
// screen across the inspected terminal geometries.
func checkAtSizes(t *testing.T, name string, m *Model, want ...string) {
	t.Helper()
	for _, size := range interfaceSizes {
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

func TestPackSegmentsKeepsBindingsWhole(t *testing.T) {
	parts := []string{"tab focus", "↑↓ select/scroll", "enter drill", "f filter", "/ search", "x failure", "d diff", "r runs", "esc back"}
	for _, width := range []int{30, 40, 64, 80} {
		lines, _ := packSegments(parts, width, 2)
		if len(lines) == 0 || len(lines) > 2 {
			t.Fatalf("width %d: lines=%v", width, lines)
		}
		for _, l := range lines {
			if strWidth(l) > width {
				t.Fatalf("width %d: line %q width=%d", width, l, strWidth(l))
			}
		}
		joined := strings.Join(lines, " · ")
		if !strings.Contains(joined, "tab focus") {
			t.Fatalf("width %d dropped leading binding: %q", width, joined)
		}
	}
	// Truncation marks omitted content with an ellipsis instead of cutting a
	// binding mid-token.
	one, truncated := packSegments(parts, 30, 1)
	if !truncated || len(one) != 1 || !strings.HasSuffix(one[0], "…") {
		t.Fatalf("single-line pack: %v truncated=%v", one, truncated)
	}
}

func TestInterfaceOnboardingConnectAndHelpGeometry(t *testing.T) {
	uniWS := filepath.Join(t.TempDir(), "café-除法-🚀")
	if err := os.MkdirAll(uniWS, 0o700); err != nil {
		t.Fatal(err)
	}
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	m := New(Options{Paths: paths, Workspace: uniWS, NoColor: true, Now: time.Now})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(probeDoneMsg{caps: map[string]planner.Capabilities{
		settings.PlannerCodex:  {Name: "codex", Installed: true, Version: "1.2.3", AuthOK: false, AuthStatus: "not logged in", LoginHint: "codex login"},
		settings.PlannerClaude: {Name: "claude", Installed: false, Setup: "install Claude Code"},
		settings.PlannerDemo:   {Name: "demo", Installed: true, AuthOK: true, Version: "offline"},
	}, openCode: executor.Capabilities{Name: "opencode", Installed: true, Version: "1.0"}})

	// Narrow onboarding keeps all shortcut bindings visible on two footer
	// rows and shows the workspace path clipped with an ellipsis.
	checkAtSizes(t, "onboarding", m, "Choose a planner", "only one is required", "Your workspace:", "q quit", "? help", "t trust")
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	on := plainView(m)
	for _, line := range strings.Split(on, "\n") {
		if strings.HasSuffix(strings.TrimRight(line, " "), "…") && !strings.Contains(line, "workspace") && !strings.Contains(line, "here") {
			// Clipped lines are allowed, but bindings must not be cut.
			if strings.Contains(line, "↑↓") || strings.Contains(line, "enter") {
				t.Fatalf("footer binding cut mid-token: %q", line)
			}
		}
	}

	// Connect screen reports planner status, OpenCode status, workspace, and
	// contextual shortcuts at every size.
	m.mode = ModeConnect
	m.connectIdx = 0
	checkAtSizes(t, "connect", m, "Connect a planner", "Executor: OpenCode", "installed 1.0", "Workspace", "re-probe", "t trust")

	// Help opens scrollable, keeps the command palette documented, and ends
	// with evidence honesty labels.
	m.returnMod = ModeConnect
	m.helpScroll = 0
	m.mode = ModeHelp
	checkAtSizes(t, "help", m, "PromptHelm help", "Slash commands", "/help", "scroll")
	sendAndPump(m, "end")
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	end := plainView(m)
	for _, want := range []string{"Evidence", "reported", "Git-verified", "usage"} {
		if !strings.Contains(strings.ToLower(end), strings.ToLower(want)) {
			t.Errorf("help end missing %q:\n%s", want, end)
		}
	}
	assertFrameBounds(t, m)
}

func TestInterfaceFlowScreensGeometryAndLabels(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	m.status = ""
	m.errMsg = ""

	// Home with a Unicode task in the composer.
	uniTask := "Add café 除法 🚀 support with table tests"
	m.composer.SetValue(uniTask)
	checkAtSizes(t, "home", m, "What should we build?", "Planner", "Executor", "Workspace", "Model", "Agent", "Context", "Policy", "Git mode", "Data", "Plan", "ctrl+o context")

	// Questions / clarification with a multiline Unicode answer.
	m.mode = ModeQuestions
	m.questions = []string{"Which café 除法 🚀 edge cases should the tests cover?"}
	m.questionsMsg = "The planner asked for details."
	m.answer.SetValue("Zero, negative, and missing values\nwith Unicode 你好 ✅")
	m.answer.Focus(true)
	checkAtSizes(t, "questions", m, "planner needs a little context", "Your answer", "enter send answer", "esc cancel")

	// Ctrl+C cancels the question instead of quitting.
	if _, _ = m.Update(testKey("ctrl+c")); m.Mode() != ModeHome {
		t.Fatalf("ctrl+c in questions mode=%s, want home", m.Mode())
	}

	// Planning / thinking progress.
	m.mode = ModeThinking
	m.planElapsed = m.now()
	m.planEvents = []string{"12:00:00 text reading café 除法 🚀 files"}
	checkAtSizes(t, "thinking", m, "Planning with demo", "read-only", "Observed planner activity", "cancel planning")

	// Brief screen created by the demo planner, with a long Unicode objective
	// and the selection moved to the last field to exercise field windowing.
	m.mode = ModeHome
	m.composer.Focus(true)
	sendAndPump(m, "enter")
	if m.Mode() != ModeQuestions {
		t.Fatalf("after submit mode=%s", m.Mode())
	}
	send(m, "Answer with Unicode 除法 🚀.")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("brief mode=%s", m.Mode())
	}
	cp := m.brief.Clone()
	cp.Objective = "Implement café 除法 🚀 handling including zero, negative, and very long descriptive requirements that must clip cleanly"
	cp.Constraints = []string{"Keep Unicode 你好 labels intact", "Do not regress existing tests"}
	cp.Normalize()
	m.brief = &cp
	m.briefVersion++
	m.fieldIdx = len(m.briefFields()) - 1
	checkAtSizes(t, "brief", m, "Review the execution brief", "Commit policy", "e edit", "a approve")

	sendAndPump(m, "home")
	if m.fieldIdx != 0 {
		t.Fatalf("home did not focus first brief field: %d", m.fieldIdx)
	}
	sendAndPump(m, "end")
	if m.fieldIdx != len(m.briefFields())-1 {
		t.Fatalf("end did not focus last brief field: %d", m.fieldIdx)
	}
	sendAndPump(m, "pgup")
	if m.fieldIdx >= len(m.briefFields())-1 {
		t.Fatalf("pgup did not move brief field: %d", m.fieldIdx)
	}

	// Brief field editor with Unicode content.
	m.mode = ModeBriefEdit
	m.editField = brief.FieldObjective
	m.editor.Reset()
	m.editor.SetValue(uniTask)
	m.editor.SetWidth(max(8, m.w-2))
	m.editor.SetMaxLines(12)
	m.editor.Focus(true)
	checkAtSizes(t, "brief-edit", m, "Edit Objective", "enter save", "esc cancel")

	// Revise with planner.
	m.mode = ModeRevise
	m.revise.Reset()
	m.revise.SetValue("Make it smaller — café ✅")
	m.revise.Focus(true)
	checkAtSizes(t, "revise", m, "Revise the brief", "enter request revision", "esc back")

	// Context picker with filter and preview.
	m.composer.Focus(false)
	if _, _ = m.openContext(ModeHome); m.Mode() != ModeContext {
		t.Fatalf("context mode=%s", m.Mode())
	}
	m.ctxFilter = "calc"
	m.ctxIdx = 0
	m.ctxPreview = true
	m.clampCtxIdx()
	checkAtSizes(t, "context", m, "Context for the planner", "Preview:", "type filter", "space toggle")

	// Planner payload preview.
	if _, _ = m.openPreview(ModeHome); m.Mode() != ModePreview {
		t.Fatalf("preview mode=%s", m.Mode())
	}
	checkAtSizes(t, "preview", m, "Exact planner payload", "esc back")

	// Approval: every material field plus exact prompt must be present.
	m.enterApproval()
	m.agent = "build"
	m.model = "demo/synthetic"
	m.invalidateApproval("")
	checkAtSizes(t, "approval", m, "Approve execution", "Destination model", "Agent", "Working directory", "Permissions", "Git policy", "Planner", "enter approve", "scroll")
	// Metadata notes keep a separating space after sanitization/trimming.
	for _, size := range interfaceSizes {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		view := plainView(m)
		for _, want := range []string{"Git policy off (off by default", "Planner demo · context 0 file(s)"} {
			if !strings.Contains(view, want) {
				t.Errorf("approval metadata %dx%d missing %q:\n%s", size[0], size[1], want, view)
			}
		}
	}

	// Working directory editor cancels with ctrl+c back to approval.
	m.mode = ModeWorkspace
	m.editor.Reset()
	m.editor.SetValue(ws)
	m.editor.Focus(true)
	checkAtSizes(t, "workspace", m, "Change working directory", "enter confirm", "esc or ctrl+c cancel")
	if _, _ = m.Update(testKey("ctrl+c")); m.Mode() != ModeApproval {
		t.Fatalf("ctrl+c in workspace mode=%s, want approval", m.Mode())
	}

	// Model picker with long multi-slash/variant IDs.
	m.pickerReturn = ModeApproval
	m.openModelPicker(ModeApproval)
	m.models = []executor.Model{
		{ID: "openai/gpt-5", Provider: "openai", Name: "gpt-5"},
		{ID: "openrouter/anthropic/claude-sonnet-4#high", Provider: "openrouter", Name: "anthropic/claude-sonnet-4", Variant: "high"},
	}
	m.modelsLoading = false
	m.modelsErr = ""
	checkAtSizes(t, "models", m, "Choose the destination OpenCode model", "Current", "openrouter/anthropic/claude-sonnet-4#high", "enter choose")

	// Agent picker with a long description.
	m.pickerReturn = ModeHome
	m.openAgentPicker(ModeHome)
	m.agents = []executor.AgentInfo{{ID: "build", Name: "build", Description: "Focused implementation agent for café 除法 🚀 changes", Mode: "primary"}}
	m.agentsLoading = false
	m.agentsErr = ""
	checkAtSizes(t, "agents-picker", m, "Choose the OpenCode agent", "build", "enter choose", "ctrl+r refresh")

	// Settings screen at the end of the list (scrolling) and text editor.
	m.mode = ModeSettings
	m.setScope = "global"
	m.setIdx = len(m.settingDefs()) - 1
	checkAtSizes(t, "settings", m, "Settings", "Global", "Retention: max disk MB", "u clear", "esc back")
	m.setIdx = 0
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if v := plainView(m); !strings.Contains(v, "Theme") {
		t.Errorf("settings top missing Theme:\n%s", v)
	}
	m.setIdx = len(m.settingDefs()) - 1
	m.mode = ModeSetEdit
	m.setEditKey = "workspace"
	m.editor.Reset()
	m.editor.SetValue(filepath.Join(ws, "café 除法"))
	m.editor.Focus(true)
	checkAtSizes(t, "settings-edit", m, "Edit Default workspace", "enter save", "esc cancel")

	// Trust screen with all repository overrides populated.
	m.setProject = settings.Project{Version: 1}
	if err := settings.SaveProject(ws, m.svc.Global, m.setProject); err != nil {
		t.Fatal(err)
	}
	m.svc.ProjectOK = true
	m.svc.Project = &m.setProject
	m.mode = ModeTrust
	m.trustReturn = ModeHome
	checkAtSizes(t, "trust", m, "Trust this repository's settings?", "Untrusted", "settings are never applied", "Preview of requested overrides", "trust")

	// Command palette and no-match state.
	m.openPalette()
	checkAtSizes(t, "palette", m, "Command palette", "type to filter", "enter run")
	m.paletteFilter = "zzzz"
	m.paletteIdx = 0
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if v := plainView(m); !strings.Contains(v, "No commands match") {
		t.Fatalf("palette empty state:\n%s", v)
	}
	assertFrameBounds(t, m)

	// Runs browser with Unicode summary.
	old := m.svc.NewRun(time.Now().Add(-time.Minute), true, uniTask)
	old.Status = state.StatusCancelled
	old.Workspace = ws
	old.Prompt = "# Old"
	old.SessionID = "ses-unicode-1"
	if err := m.svc.SaveRun(old, nil); err != nil {
		t.Fatal(err)
	}
	m.reloadRuns()
	m.returnMod = ModeHome
	m.mode = ModeRuns
	m.runIdx = 0
	for i, r := range m.runs {
		if r.ID == old.ID {
			m.runIdx = i
		}
	}
	checkAtSizes(t, "runs", m, "Saved runs", "session ses-unicode-1", "Selected", "r resume", "esc back")

	// Git diff screen with Unicode content.
	m.diffText = "diff --git a/calc.go b/calc.go\n+café 除法 🚀 guard\n-old"
	m.diffTitle = "Git working diff (observed — not an agent claim)"
	m.diffReturn = ModeHome
	m.diffScroll = 0
	m.mode = ModeDiff
	checkAtSizes(t, "diff", m, "Git working diff", "café 除法 🚀 guard", "g/G top/bottom", "esc back")
}

func TestInterfaceRunScreensGeometryAndLabels(t *testing.T) {
	m, _ := newTestModel(t, false)
	r := newAgentsTestRun()
	r.Agents["child:review"].Task = "Review café 除法 🚀 handling with a long description"
	r.Agents["child:review"].LastAction = "bash: go test ./... 日本語"
	r.Events = append(r.Events, event.Event{ID: "uni", RunID: r.ID, Time: r.StartedAt.Add(10 * time.Second), Type: event.Text, AgentID: "child:review", Text: "unicode 你好 🚀 \x1b[31mred\x1b[0m"})
	m.run = r
	m.mode = ModeRunning
	m.running = false
	m.activeRun = nil

	// Header stays complete across sizes: run identity, phase, elapsed, last
	// update, counts, approval state, workspace, and model.
	checkAtSizes(t, "running", m, "Run run-agents", "phase completed", "elapsed 00:00:20", "updated 14:00:20",
		"live 1 · waiting 1 · done 2 · failed 1 · approval waits 1 open",
		"workspace /tmp/agent-farm-demo", "model offline/demo")

	// Narrow tree shows blockers before detail gets clipped; 80x24 must also
	// include the failing row and background/approval separation.
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	narrow := plainView(m)
	for _, want := range []string{"Active agents", "blocked:", "Background jobs (separate", "Approval waits (separate", "TIMELINE", "tab focus"} {
		if !strings.Contains(narrow, want) {
			t.Errorf("64x20 run view missing %q:\n%s", want, narrow)
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	assertFrameBounds(t, m)

	// Drill-down at 64x20 keeps the scoped event list visible with Unicode.
	m.mode = ModeAgentDrill
	m.drillAgentIdx = 0
	m.drillScroll = 0
	m.drillFilter = "all"
	m.drillQuery = ""
	checkAtSizes(t, "drill", m, "Observed agents · drill-down", "Blocked waiting for approval", "café 除法", "Events · filter=all", "unicode 你好")
	sendAndPump(m, "end")
	if m.drillAgentIdx != len(m.drillAgents())-1 {
		t.Fatalf("drill end idx=%d", m.drillAgentIdx)
	}

	// Timeline search screen.
	m.mode = ModeRunning
	m.openRunSearch(ModeRunning)
	m.searchBuf = "café 除法"
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	search := plainView(m)
	for _, want := range []string{"Search observed events", "café 除法", "enter apply", "esc cancel"} {
		if !strings.Contains(search, want) {
			t.Errorf("run search missing %q:\n%s", want, search)
		}
	}
	assertFrameBounds(t, m)
}

func TestInterfaceModelAgentEmptyRecoveryStates(t *testing.T) {
	m, _ := newTestModel(t, false)
	pump(m, m.Init())

	// Empty discovery explains how to recover without claiming an error.
	m.openModelPicker(ModeHome)
	m.models = nil
	m.modelsLoading = false
	m.modelsErr = ""
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	view := plainView(m)
	for _, want := range []string{"No models discovered yet", "ctrl+r"} {
		if !strings.Contains(view, want) {
			t.Errorf("empty model picker missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)

	// Discovery failure shows error and recovery hint.
	m.modelsErr = "opencode not found on PATH"
	view = plainView(m)
	for _, want := range []string{"opencode not found on PATH", "Press ctrl+r to retry"} {
		if !strings.Contains(view, want) {
			t.Errorf("model error missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)

	// Agent picker failure likewise.
	m.openAgentPicker(ModeHome)
	m.agents = nil
	m.agentsLoading = false
	m.agentsErr = "opencode debug agents failed"
	view = plainView(m)
	for _, want := range []string{"opencode debug agents failed", "ctrl+r to retry"} {
		if !strings.Contains(view, want) {
			t.Errorf("agent error missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)
}

func TestInterfaceLoginErrorsAndNavigationKeys(t *testing.T) {
	m, _ := newTestModel(t, false)
	pump(m, m.Init())

	m.mode = ModeOnboarding
	m.connectIdx = 0
	sendAndPump(m, "end")
	if m.connectIdx != len(plannerOrder)-1 {
		t.Fatalf("onboarding end idx=%d", m.connectIdx)
	}
	sendAndPump(m, "home")
	if m.connectIdx != 0 {
		t.Fatalf("onboarding home idx=%d", m.connectIdx)
	}
	m.mode = ModeConnect
	sendAndPump(m, "end")
	if m.connectIdx != len(plannerOrder)-1 {
		t.Fatalf("connect end idx=%d", m.connectIdx)
	}
	sendAndPump(m, "home")
	if m.connectIdx != 0 {
		t.Fatalf("connect home idx=%d", m.connectIdx)
	}

	// Login failures are reported rather than silently treated as success.
	_, cmd := m.Update(loginDoneMsg{planner: settings.PlannerCodex, err: os.ErrPermission})
	if cmd == nil {
		t.Fatal("login completion should still re-probe capabilities")
	}
	if !strings.Contains(m.errMsg, "failed") || !strings.Contains(m.errMsg, "permission denied") {
		t.Fatalf("login error not surfaced: err=%q status=%q", m.errMsg, m.status)
	}

	// Trust screen describes repository overrides and stays bounded.
	m.setProject = settings.Project{Version: 1}
	modelOverride := "openrouter/anthropic/claude-sonnet-4#high"
	agentOverride := "build"
	plannerOverride := settings.PlannerDemo
	permOverride := settings.PermissionsAuto
	autoCommit := true
	concurrency := 4
	m.setProject.ExecutorModel = &modelOverride
	m.setProject.ExecutorAgent = &agentOverride
	m.setProject.Planner = &plannerOverride
	m.setProject.Permissions = &permOverride
	m.setProject.AutoCommit = &autoCommit
	m.setProject.Concurrency = &concurrency
	if err := settings.SaveProject(m.workspace, m.svc.Global, m.setProject); err != nil {
		t.Fatal(err)
	}
	m.svc.ProjectOK = true
	m.svc.Project = &m.setProject
	m.mode = ModeTrust
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	assertFrameBounds(t, m)
	v := plainView(m)
	for _, want := range []string{"Trust this repository", "executor_model", "auto_commit = true"} {
		if !strings.Contains(v, want) {
			t.Errorf("trust preview missing %q:\n%s", want, v)
		}
	}
}
