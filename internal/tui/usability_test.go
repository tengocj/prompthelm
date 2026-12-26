package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/state"
)

func TestDemoPrefillAllowsSlashCommandsAndHelp(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	if !m.demoPrefill || m.composer.Value() == "" {
		t.Fatalf("fresh demo should prefill a suggested task: prefill=%v value=%q", m.demoPrefill, m.composer.Value())
	}
	// Typing a slash command replaces the untouched suggestion rather than
	// appending to it (which previously produced an unknown command).
	sendAndPump(m, "/help", "enter")
	if m.Mode() != ModeHelp {
		t.Fatalf("demo prefill slash command mode=%s view:\n%s", m.Mode(), plainView(m))
	}
	if strings.Contains(m.composer.Value(), "Add a safe divide") {
		t.Fatalf("prefill survived slash command: %q", m.composer.Value())
	}

	// '?' opens Help even while the untouched demo suggestion is present.
	m2, _ := newTestModel(t, true)
	pump(m2, m2.Init())
	send(m2, "?")
	if m2.Mode() != ModeHelp {
		t.Fatalf("? with demo prefill mode=%s", m2.Mode())
	}
	sendAndPump(m2, "esc")
	if m2.Mode() != ModeHome {
		t.Fatalf("closing help mode=%s", m2.Mode())
	}
}

func TestCancelRestoresOriginalTaskAndAnswerDoesNotOverwriteIt(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	const original = "Fix the divide edge case without changing the API"
	m.composer.SetValue(original)
	m.demoPrefill = false
	sendAndPump(m, "enter")
	if m.Mode() != ModeQuestions {
		t.Fatalf("submit mode=%s view:\n%s", m.Mode(), plainView(m))
	}
	sendAndPump(m, "esc")
	if m.Mode() != ModeHome || m.task != original || m.composer.Value() != original {
		t.Fatalf("clarification cancel lost task: mode=%s task=%q composer=%q", m.Mode(), m.task, m.composer.Value())
	}
	if strings.Contains(plainView(m), "/brief reopens") {
		t.Fatalf("home advertised /brief without a brief:\n%s", plainView(m))
	}

	// Submitting again and answering must keep the original task separate
	// from the clarification answer, and cancelling the brief restores it.
	sendAndPump(m, "enter")
	if m.Mode() != ModeQuestions {
		t.Fatalf("second submit mode=%s", m.Mode())
	}
	send(m, "Use table tests, please.")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("answer mode=%s view:\n%s", m.Mode(), plainView(m))
	}
	if m.task != original {
		t.Fatalf("answer overwrote task: got %q want %q", m.task, original)
	}
	sendAndPump(m, "esc")
	if m.Mode() != ModeHome || m.task != original || m.composer.Value() != original {
		t.Fatalf("brief cancel lost task: mode=%s task=%q composer=%q", m.Mode(), m.task, m.composer.Value())
	}
	if strings.Contains(plainView(m), "/brief reopens") {
		t.Fatalf("home advertised /brief after cancel:\n%s", plainView(m))
	}

	// Cancelling during planning restores the task too.
	m.mode = ModeThinking
	m.cancelPlan = func() {}
	m.composer.Reset()
	m.task = "Keep this planning task"
	m.demoPrefill = false
	sendAndPump(m, "esc")
	if m.Mode() != ModeHome || m.composer.Value() != "Keep this planning task" || m.cancelPlan != nil {
		t.Fatalf("planning cancel restore failed: mode=%s composer=%q cancel=%v", m.Mode(), m.composer.Value(), m.cancelPlan != nil)
	}
}

func TestErrorsPersistWrapAndDismissAtHome(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	long := "Planner failed: " + strings.Repeat("detail ", 12) + "FINAL"
	m.setError(long)
	view := plainView(m)
	if !strings.Contains(view, "Planner failed") || !strings.Contains(view, "FINAL") {
		t.Fatalf("long error not wrapped across footer:\n%s", view)
	}
	assertFrameBounds(t, m)
	// Stale/expired status timers must not remove actionable errors.
	if _, _ = m.Update(clearStatusMsg{seq: m.statusSeq}); m.errMsg != long {
		t.Fatalf("error cleared by status timer: %q", m.errMsg)
	}
	if !strings.Contains(plainView(m), "FINAL") {
		t.Fatal("error disappeared after status timer")
	}
	// Esc with an empty composer dismisses the error.
	m.composer.Reset()
	m.demoPrefill = false
	send(m, "esc")
	if m.errMsg != "" {
		t.Fatalf("esc did not dismiss error: %q", m.errMsg)
	}
}

func TestNarrowRunInspectorScrollsEvidenceAndShowsFocus(t *testing.T) {
	m, _ := newTestModel(t, false)
	frozen := time.Date(2026, 6, 1, 12, 0, 25, 0, time.Local)
	m.opt.Now = func() time.Time { return frozen }
	r := newAgentsTestRun()
	r.Status = state.StatusFailed
	r.Error = "synthetic failure marker for scroll test"
	for i := 0; i < 6; i++ {
		r.ChangedFiles = append(r.ChangedFiles, state.FileChange{Path: "dir/file-" + strings.Repeat("x", i+1) + ".go", Status: "M"})
	}
	m.run = r
	m.mode = ModeRunning
	m.activityFocus = 0
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	first := plainView(m)
	if !strings.Contains(first, "▸ Active agents") {
		t.Fatalf("agent focus marker missing:\n%s", first)
	}
	if !strings.Contains(first, "pgdown") {
		t.Fatalf("narrow summary scroll indicator missing:\n%s", first)
	}
	assertFrameBounds(t, m)

	// End/pgdown on the focused summary reaches the failure evidence/error.
	send(m, "end")
	bottom := plainView(m)
	if !strings.Contains(bottom, "synthetic failure marker") && !strings.Contains(bottom, "M]") {
		t.Fatalf("scrolled summary did not reveal later evidence:\n%s", bottom)
	}
	if !strings.Contains(bottom, "pgup") {
		t.Fatalf("scrolled summary missing above indicator:\n%s", bottom)
	}
	assertFrameBounds(t, m)

	// Tab switches the visible focus marker to the timeline.
	send(m, "tab")
	focused := plainView(m)
	if !strings.Contains(focused, "▸ TIMELINE") {
		t.Fatalf("timeline focus marker missing:\n%s", focused)
	}
}

func TestActiveRunEscDetachesWithReturnPathAndHints(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	now := m.now()
	active := state.NewRun("run-live-detach", now)
	active.Status = state.StatusRunning
	active.StartedAt = now
	active.UpdatedAt = now
	active.RootAgentID = "executor:main"
	active.EnsureAgent(state.Agent{ID: active.RootAgentID, Name: "main", Role: "executor", Status: state.AgentActive, StartedAt: now}, now)
	m.run = active
	m.activeRun = active
	m.running = true
	m.mode = ModeRunning
	m.activityFocus = 1
	m.status = "Running OpenCode…"

	view := plainView(m)
	for _, want := range []string{"r runs", "p payload", "tab focus", "esc detach"} {
		if !strings.Contains(view, want) {
			t.Fatalf("active run hints missing %q:\n%s", want, view)
		}
	}
	sendAndPump(m, "esc")
	if m.Mode() != ModeHome || !m.running || m.activeRun == nil {
		t.Fatalf("active esc did not detach to home: mode=%s running=%v", m.Mode(), m.running)
	}
	home := plainView(m)
	if !strings.Contains(home, "Active run") || !strings.Contains(home, "/run returns") {
		t.Fatalf("home lacks active run return path:\n%s", home)
	}
	slash(m, "/run")
	if m.Mode() != ModeRunning || m.Run() != active {
		t.Fatalf("/run did not return to active run: mode=%s run=%v", m.Mode(), m.Run() != nil)
	}
}

func TestRunsBrowserReusesPlannedRunAndRefreshesStatus(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	sendAndPump(m, "enter") // questions
	send(m, "Use table tests.")
	sendAndPump(m, "enter") // brief
	if m.Mode() != ModeBrief {
		t.Fatalf("brief mode=%s", m.Mode())
	}
	m.reloadRuns()
	if len(m.runs) != 1 || m.runs[0].Status != state.StatusReady {
		t.Fatalf("planning runs before execution=%d first=%+v", len(m.runs), m.runs)
	}
	sendAndPump(m, "a")     // approval
	sendAndPump(m, "enter") // execute demo
	if m.Mode() != ModeRunning || m.Run() == nil || m.Run().Status != state.StatusCompleted {
		t.Fatalf("run did not complete: mode=%s run=%+v", m.Mode(), m.Run())
	}
	saved, err := m.svc.Store.ListRuns()
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 {
		t.Fatalf("phantom READY run left behind: runs=%d", len(saved))
	}
	if saved[0].Status != state.StatusCompleted {
		t.Fatalf("saved run status=%s want completed", saved[0].Status)
	}
	sendAndPump(m, "r")
	if m.Mode() != ModeRuns || len(m.runs) != 1 || m.runs[0].Status != state.StatusCompleted {
		t.Fatalf("runs browser stale: mode=%s runs=%+v", m.Mode(), m.runs)
	}
	if strings.Contains(plainView(m), "READY") {
		t.Fatalf("completed run still shown READY:\n%s", plainView(m))
	}
}

func TestResumeFallbackWordingAndSettingsReturn(t *testing.T) {
	m, ws := newTestModel(t, false)
	old := state.NewRun("run-retry-old", m.now().Add(-time.Minute))
	old.Workspace = ws
	old.Demo = true
	old.Status = state.StatusCancelled
	old.Task = "retry me"
	old.Prompt = "# Brief\n\nRetry."
	if _, _ = m.prepareResume(old); m.Mode() != ModeApproval {
		t.Fatalf("retry prepare mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if m.planner != "demo" || !strings.Contains(m.status, "retry prompt") {
		t.Fatalf("retry fallback planner=%q status=%q", m.planner, m.status)
	}
	old2 := state.NewRun("run-resume-old", m.now().Add(-2*time.Minute))
	old2.Workspace = ws
	old2.Demo = true
	old2.Status = state.StatusCancelled
	old2.Task = "resume me"
	old2.Prompt = "# Brief\n\nContinue."
	old2.SessionID = "ses-resume-old"
	if _, _ = m.prepareResume(old2); !strings.Contains(m.status, "resume prompt") {
		t.Fatalf("session resume wording=%q", m.status)
	}

	// Settings opened over approval return to approval, and theme changes do
	// not falsely invalidate an already reviewed prompt.
	if m.brief == nil {
		t.Fatal("prepareResume did not produce a brief for approval")
	}
	m.approvalDirty = false
	m.approvalReason = ""
	m.executeCommandFrom("settings", ModeApproval)
	if m.Mode() != ModeSettings {
		t.Fatalf("settings mode=%s", m.Mode())
	}
	if err := m.applySetting("theme", "contrast"); err != nil {
		t.Fatal(err)
	}
	if m.approvalDirty {
		t.Fatalf("theme change invalidated approval: %q", m.approvalReason)
	}
	sendAndPump(m, "esc")
	if m.Mode() != ModeApproval {
		t.Fatalf("settings return mode=%s want approval", m.Mode())
	}
}

func TestRunSearchUsesDrillScopeAndWrapsNarrow(t *testing.T) {
	m, _ := newTestModel(t, false)
	r := newAgentsTestRun()
	m.run = r
	m.mode = ModeAgentDrill
	m.drillAgentIdx = 0
	m.drillQuery = "old drill"
	m.eventQuery = "timeline untouched"
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	m.openRunSearch(ModeAgentDrill)
	view := plainView(m)
	if !strings.Contains(view, "agent drill-down") || !strings.Contains(view, "old drill") {
		t.Fatalf("drill search context missing:\n%s", view)
	}
	if strings.Contains(view, "timeline untouched") {
		t.Fatalf("drill search showed timeline query:\n%s", view)
	}
	assertFrameBounds(t, m)
	send(m, "ctrl+u")
	send(m, "beta")
	sendAndPump(m, "enter")
	if m.Mode() != ModeAgentDrill {
		t.Fatalf("return mode=%s", m.Mode())
	}
	if m.drillQuery != "beta" || m.eventQuery != "timeline untouched" {
		t.Fatalf("search scoped wrong: drill=%q timeline=%q", m.drillQuery, m.eventQuery)
	}
	if !strings.Contains(m.status, "Agent search") {
		t.Fatalf("search status=%q", m.status)
	}
}

func TestFreshOnboardingDemoReadyAndDescriptionsWrapped(t *testing.T) {
	m, _ := newTestModel(t, false)
	if m.Mode() != ModeOnboarding {
		t.Fatalf("fresh mode=%s want onboarding", m.Mode())
	}
	if m.connectIdx != 2 {
		t.Fatalf("fresh planner selection=%d want demo", m.connectIdx)
	}
	view := plainView(m)
	for _, want := range []string{"✓ demo", "offline", "no CLI, account, or network", "Your workspace:"} {
		if !strings.Contains(view, want) {
			t.Fatalf("fresh onboarding missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)

	// Agent picker footer no longer advertises the unimplemented ctrl+f.
	m.mode = ModeAgents
	agentsView := plainView(m)
	if strings.Contains(agentsView, "ctrl+f") {
		t.Fatalf("agent picker advertises ctrl+f:\n%s", agentsView)
	}
}
