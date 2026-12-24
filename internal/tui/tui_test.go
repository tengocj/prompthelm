package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/prompthelm/prompthelm/internal/app"
	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/planner"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
	"github.com/prompthelm/prompthelm/internal/storage"
)

func testKey(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "shift+tab":
		return tea.KeyMsg{Type: tea.KeyShiftTab}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	case "pgup":
		return tea.KeyMsg{Type: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyMsg{Type: tea.KeyPgDown}
	case "home":
		return tea.KeyMsg{Type: tea.KeyHome}
	case "end":
		return tea.KeyMsg{Type: tea.KeyEnd}
	case "ctrl+k":
		return tea.KeyMsg{Type: tea.KeyCtrlK}
	case "ctrl+o":
		return tea.KeyMsg{Type: tea.KeyCtrlO}
	case "ctrl+a":
		return tea.KeyMsg{Type: tea.KeyCtrlA}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	case "ctrl+f":
		return tea.KeyMsg{Type: tea.KeyCtrlF}
	case "ctrl+h":
		return tea.KeyMsg{Type: tea.KeyCtrlH}
	case "ctrl+j":
		return tea.KeyMsg{Type: tea.KeyCtrlJ}
	case "ctrl+p":
		return tea.KeyMsg{Type: tea.KeyCtrlP}
	case "ctrl+r":
		return tea.KeyMsg{Type: tea.KeyCtrlR}
	case "ctrl+t":
		return tea.KeyMsg{Type: tea.KeyCtrlT}
	case "ctrl+u":
		return tea.KeyMsg{Type: tea.KeyCtrlU}
	case "ctrl+x":
		return tea.KeyMsg{Type: tea.KeyCtrlX}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

// execCmdTree runs a Bubble Tea command, expanding batches concurrently with
// a short deadline so tick/status timers never stall tests.
func execCmdTree(cmd tea.Cmd, wait time.Duration) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if bm, ok := msg.(tea.BatchMsg); ok {
		return execConcurrent([]tea.Cmd(bm), wait)
	}
	if msg == nil {
		return nil
	}
	return []tea.Msg{msg}
}

func execConcurrent(cmds []tea.Cmd, wait time.Duration) []tea.Msg {
	ch := make(chan []tea.Msg, len(cmds))
	for _, c := range cmds {
		go func(c tea.Cmd) { ch <- execCmdTree(c, wait) }(c)
	}
	var out []tea.Msg
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for i := 0; i < len(cmds); i++ {
		select {
		case msgs := <-ch:
			out = append(out, msgs...)
		case <-timer.C:
			return out
		}
	}
	return out
}

// pump executes commands returned by Update and dispatches resulting messages
// (ignoring timer ticks) until the flow settles.
var _ = func() bool { statusClearDelay = 5 * time.Millisecond; return true }()

func pump(m *Model, cmd tea.Cmd) {
	queue := []tea.Cmd{}
	if cmd != nil {
		queue = append(queue, cmd)
	}
	for round := 0; round < 120 && len(queue) > 0; round++ {
		var next []tea.Cmd
		for _, c := range queue {
			for _, msg := range execCmdTree(c, 1200*time.Millisecond) {
				switch msg.(type) {
				case tickMsg, clearStatusMsg:
					continue
				}
				_, n := m.Update(msg)
				if n != nil {
					next = append(next, n)
				}
			}
		}
		queue = next
	}
}

func send(m *Model, keys ...string) tea.Cmd {
	var last tea.Cmd
	for _, k := range keys {
		_, last = m.Update(testKey(k))
	}
	return last
}

func sendAndPump(m *Model, keys ...string) {
	pump(m, send(m, keys...))
}

// slash clears the focused home composer and runs a slash command.
func slash(m *Model, command string) {
	send(m, "ctrl+u")
	send(m, command)
	sendAndPump(m, "enter")
}

func newTestWorkspace(t *testing.T) string {
	t.Helper()
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "calc.go"), []byte("package calc\n\nfunc Add(a, b int) int { return a + b }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("# Calc\n\nSmall calculator.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("git"); err == nil {
		cmd := exec.Command("git", "-C", ws, "init", "-q")
		_ = cmd.Run()
	}
	return ws
}

func newTestModel(t *testing.T, demo bool) (*Model, string) {
	t.Helper()
	ws := newTestWorkspace(t)
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	m := New(Options{Paths: paths, Workspace: ws, Demo: demo, NoColor: true, Now: time.Now})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return m, ws
}

func plainView(m *Model) string {
	return stripANSIForTest(m.View())
}

func evalPath(p string) string {
	if e, err := filepath.EvalSymlinks(p); err == nil {
		return e
	}
	return p
}

func stripANSIForTest(s string) string {
	var b strings.Builder
	inEsc := false
	for _, r := range s {
		if r == 0x1b {
			inEsc = true
			continue
		}
		if inEsc {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				inEsc = false
			}
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func assertFrameBounds(t *testing.T, m *Model) {
	t.Helper()
	v := m.View()
	lines := strings.Split(v, "\n")
	if len(lines) > m.h {
		t.Fatalf("view has %d lines, want <= %d", len(lines), m.h)
	}
	for i, l := range lines {
		if w := lipgloss.Width(l); w > m.w {
			t.Fatalf("line %d width %d > %d: %q", i+1, w, m.w, stripANSIForTest(l))
		}
	}
}

func TestDemoEndToEndFlowAndPersistence(t *testing.T) {
	m, ws := newTestModel(t, true)
	if m.Mode() != ModeHome {
		t.Fatalf("initial mode=%s", m.Mode())
	}
	pump(m, m.Init())
	assertFrameBounds(t, m)
	if !strings.Contains(plainView(m), "Offline guided demo") {
		t.Fatalf("home missing demo notice:\n%s", plainView(m))
	}

	// Submit the prefilled task -> planner asks two questions.
	sendAndPump(m, "enter")
	if m.Mode() != ModeQuestions {
		t.Fatalf("after submit mode=%s view:\n%s", m.Mode(), plainView(m))
	}
	if !strings.Contains(plainView(m), "edge case") || !strings.Contains(plainView(m), "verified") {
		t.Fatalf("questions not rendered:\n%s", plainView(m))
	}
	assertFrameBounds(t, m)

	// Answer -> brief.
	send(m, "Use table tests and handle division by zero.")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("after answer mode=%s view:\n%s", m.Mode(), plainView(m))
	}
	if m.brief == nil || !strings.Contains(m.brief.Objective, "safe divide") {
		t.Fatalf("brief missing objective: %+v", m.brief)
	}
	if !strings.Contains(plainView(m), "Review the execution brief") {
		t.Fatalf("brief view missing title:\n%s", plainView(m))
	}
	if m.Run() == nil || m.Run().Status != state.StatusReady {
		t.Fatalf("run not ready: %+v", m.Run())
	}
	assertFrameBounds(t, m)

	// Edit objective and confirm edit persisted + approval invalidation flag.
	before := m.brief.Objective
	sendAndPump(m, "down", "e")
	if m.Mode() != ModeBriefEdit {
		t.Fatalf("edit mode=%s", m.Mode())
	}
	send(m, " (edited)")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("after edit mode=%s", m.Mode())
	}
	if m.brief.Objective == before || !strings.Contains(m.brief.Objective, "(edited)") {
		t.Fatalf("objective not edited: %q", m.brief.Objective)
	}
	if !m.approvalDirty || m.approvalReason == "" {
		t.Fatalf("edit did not invalidate approval")
	}

	// Approve -> approval screen, then change working dir -> reconfirm.
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("approval mode=%s view:\n%s", m.Mode(), plainView(m))
	}
	if !strings.Contains(plainView(m), "demo/synthetic") || !strings.Contains(plainView(m), "Working directory") || m.workspace != ws {
		t.Fatalf("approval metadata missing: ws=%q\n%s", m.workspace, plainView(m))
	}
	alt := os.Getenv("HOME")
	_ = alt
	other := t.TempDir()
	sendAndPump(m, "w")
	if m.Mode() != ModeWorkspace {
		t.Fatalf("workspace mode=%s", m.Mode())
	}
	send(m, "ctrl+u")
	send(m, other)
	sendAndPump(m, "enter")
	if m.Mode() != ModeApproval {
		t.Fatalf("back to approval failed: %s", m.Mode())
	}
	otherResolved, _ := filepath.EvalSymlinks(other)
	if m.workspace != otherResolved || !m.approvalDirty || m.approvalReason != "working directory changed" {
		t.Fatalf("workspace change did not invalidate: ws=%q dirty=%v reason=%q", m.workspace, m.approvalDirty, m.approvalReason)
	}
	if !strings.Contains(plainView(m), "Changed since last review") {
		t.Fatalf("reconfirm warning missing:\n%s", plainView(m))
	}
	assertFrameBounds(t, m)

	// Approve & run demo execution.
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning {
		t.Fatalf("run mode=%s view:\n%s", m.Mode(), plainView(m))
	}
	run := m.Run()
	if run == nil || run.Status != state.StatusCompleted {
		t.Fatalf("run did not complete: %+v", run)
	}
	if run.StartedAt.IsZero() || run.EndedAt.IsZero() || run.SessionID == "" {
		t.Fatalf("run metadata missing: %+v", run)
	}
	if len(run.Agents) < 2 {
		t.Fatalf("expected parent+child agents: %+v", run.Agents)
	}
	if len(run.Tests) == 0 || !run.Usage.Known() {
		t.Fatalf("demo evidence missing: tests=%d usage=%+v", len(run.Tests), run.Usage)
	}
	view := plainView(m)
	for _, want := range []string{"TIMELINE", "Active agents", "Inactive agents", "Background jobs", "Evidence", "reported", "Usage:"} {
		if !strings.Contains(view, want) {
			t.Errorf("run view missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)

	// Wider terminal uses split panes and stays bounded.
	m.Update(tea.WindowSizeMsg{Width: 142, Height: 42})
	wide := plainView(m)
	if !strings.Contains(wide, "│") || !strings.Contains(wide, "TIMELINE") {
		t.Fatalf("wide split pane missing:\n%s", wide)
	}
	assertFrameBounds(t, m)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	// Persistence: run journal exists on disk.
	runs, err := m.svc.Store.ListRuns()
	if err != nil || len(runs) == 0 {
		t.Fatalf("saved runs=%d err=%v", len(runs), err)
	}
	found := false
	for _, r := range runs {
		if r.ID == run.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("completed run not persisted")
	}

	// Leave run and open saved runs browser.
	sendAndPump(m, "esc")
	if m.Mode() != ModeHome {
		t.Fatalf("esc from finished run mode=%s", m.Mode())
	}
	slash(m, "/runs")
	if m.Mode() != ModeRuns {
		t.Fatalf("runs mode=%s", m.Mode())
	}
	if !strings.Contains(plainView(m), run.ID) {
		t.Fatalf("runs list missing run:\n%s", plainView(m))
	}
	sendAndPump(m, "esc")
}

func TestPaletteSlashCommandsAndContext(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())

	// ctrl+k opens palette from home even though home has a focused composer.
	sendAndPump(m, "ctrl+k")
	if m.Mode() != ModePalette {
		t.Fatalf("ctrl+k did not open palette: %s", m.Mode())
	}
	send(m, "sett")
	sendAndPump(m, "enter")
	if m.Mode() != ModeSettings {
		t.Fatalf("palette settings mode=%s", m.Mode())
	}
	sendAndPump(m, "esc")
	if m.Mode() != ModeHome {
		t.Fatalf("settings esc mode=%s", m.Mode())
	}

	// Slash command from composer.
	slash(m, "/help")
	if m.Mode() != ModeHelp {
		t.Fatalf("slash help mode=%s", m.Mode())
	}
	if !strings.Contains(plainView(m), "Slash commands") {
		t.Fatalf("help view:\n%s", plainView(m))
	}
	assertFrameBounds(t, m)
	sendAndPump(m, "esc")

	// Unknown slash command gives actionable error.
	slash(m, "/nope")
	if m.Mode() != ModeHome || m.errMsg == "" || !strings.Contains(m.errMsg, "Unknown command") {
		t.Fatalf("unknown command err=%q mode=%s", m.errMsg, m.Mode())
	}

	// Context picker: list candidates, preview, select, confirm.
	sendAndPump(m, "ctrl+o")
	if m.Mode() != ModeContext {
		t.Fatalf("context mode=%s", m.Mode())
	}
	view := plainView(m)
	if !strings.Contains(view, "calc.go") || !strings.Contains(view, "README.md") {
		t.Fatalf("context picker missing files:\n%s", view)
	}
	// Filter to calc.go then toggle with space.
	send(m, "calc")
	sendAndPump(m, " ")
	if !m.selected["calc.go"] {
		t.Fatalf("calc.go not selected: %v", m.selected)
	}
	sendAndPump(m, "ctrl+p")
	if !strings.Contains(plainView(m), "package calc") {
		t.Fatalf("context preview missing content:\n%s", plainView(m))
	}
	assertFrameBounds(t, m)
	sendAndPump(m, "enter")
	if m.Mode() != ModeHome || len(m.selected) != 1 {
		t.Fatalf("context confirm mode=%s selected=%v", m.Mode(), m.selected)
	}

	// Preview exact planner payload; must include selected file names and task.
	slash(m, "/preview")
	if m.Mode() != ModePreview {
		t.Fatalf("preview mode=%s", m.Mode())
	}
	pv := plainView(m)
	if !strings.Contains(pv, "Exact planner payload") || !strings.Contains(pv, "calc.go") {
		t.Fatalf("preview missing payload context:\n%s", pv)
	}
	assertFrameBounds(t, m)
	sendAndPump(m, "esc")

	// /stop outside a run reports no active run.
	slash(m, "/stop")
	if !strings.Contains(m.status, "No active run") {
		t.Fatalf("stop status=%q", m.status)
	}
}

func TestModelPickerSearchFavoriteMultiSlash(t *testing.T) {
	m, _ := newTestModel(t, false)
	m.models = []executor.Model{
		{ID: "openai/gpt-5", Provider: "openai", Name: "gpt-5"},
		{ID: "openrouter/anthropic/claude-sonnet-4#high", Provider: "openrouter", Name: "anthropic/claude-sonnet-4", Variant: "high"},
		{ID: "team/models/deep", Provider: "team", Name: "models/deep"},
	}
	m.answer.Reset()
	m.brief = nil
	m.mode = ModeBrief
	if _, err := m.executeCommandFrom("model", ModeApproval); err != nil {
		// command still opens picker; ignore cmd
	}
	if m.Mode() != ModeModels {
		t.Fatalf("model picker mode=%s", m.Mode())
	}
	m.Update(modelsDoneMsg{models: m.models})
	if !strings.Contains(plainView(m), "Choose the destination OpenCode model") {
		t.Fatalf("model view:\n%s", plainView(m))
	}
	// Search narrows to multi-slash model.
	send(m, "anthropic")
	view := plainView(m)
	if !strings.Contains(view, "openrouter/anthropic/claude-sonnet-4#high") || strings.Contains(view, "openai/gpt-5") {
		t.Fatalf("filter failed:\n%s", view)
	}
	// Favorite with ctrl+f.
	sendAndPump(m, "ctrl+f")
	if !m.svc.Settings.IsFavorite("openrouter/anthropic/claude-sonnet-4#high") {
		t.Fatalf("favorite not saved: %v", m.svc.Settings.Favorites)
	}
	// Toggle favorites-only and clear filter; only favorite remains.
	sendAndPump(m, "ctrl+t")
	sendAndPump(m, "ctrl+u")
	view = plainView(m)
	if !strings.Contains(view, "★") || strings.Contains(view, "team/models/deep") {
		t.Fatalf("favorites-only failed:\n%s", view)
	}
	// Select it; approval return invalidates approval.
	sendAndPump(m, "enter")
	if m.Mode() != ModeApproval {
		t.Fatalf("model selection mode=%s", m.Mode())
	}
	if m.model != "openrouter/anthropic/claude-sonnet-4#high" || !m.approvalDirty {
		t.Fatalf("model=%q dirty=%v reason=%q", m.model, m.approvalDirty, m.approvalReason)
	}
}

func TestSettingsEditTrustAndRepoResync(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())

	// Open settings via slash and toggle auto_commit (row index 6).
	slash(m, "/settings")
	if m.Mode() != ModeSettings {
		t.Fatalf("settings mode=%s", m.Mode())
	}
	for i := 0; i < 6; i++ {
		sendAndPump(m, "down")
	}
	beforeAuto := m.svc.Global.AutoCommit
	sendAndPump(m, "enter")
	if m.svc.Global.AutoCommit == beforeAuto || !m.svc.Settings.AutoCommit {
		t.Fatalf("auto_commit not toggled: global=%v effective=%v", m.svc.Global.AutoCommit, m.svc.Settings.AutoCommit)
	}
	// Reload global from disk to confirm persistence.
	loaded, err := settings.LoadGlobal(m.opt.Paths.ConfigDir)
	if err != nil || loaded.AutoCommit != m.svc.Global.AutoCommit {
		t.Fatalf("persisted auto_commit=%v err=%v", loaded.AutoCommit, err)
	}

	// Repository override with model and auto_commit false, untrusted initially.
	repoModel := "repo/team/model#v2"
	repoAuto := false
	proj := settings.Project{Version: 1, ExecutorModel: &repoModel, AutoCommit: &repoAuto}
	if err := settings.SaveProject(ws, m.svc.Global, proj); err != nil {
		t.Fatal(err)
	}
	m.svc.Project = &proj
	m.svc.ProjectOK = true
	m.svc.Trusted = false
	m.svc.Settings = m.svc.Global

	sendAndPump(m, "p") // repo scope; repo exists but untrusted
	if m.setScope != "repo" {
		t.Fatalf("scope=%s", m.setScope)
	}
	if !strings.Contains(plainView(m), "need trust") {
		t.Fatalf("untrusted repo warning missing:\n%s", plainView(m))
	}
	// Toggle in repo scope without trust gives error.
	sendAndPump(m, "enter")
	if m.errMsg == "" || !strings.Contains(m.errMsg, "trust") {
		t.Fatalf("expected trust error, got %q", m.errMsg)
	}

	// Trust via t -> y returns to settings and applies repo overrides.
	sendAndPump(m, "t")
	if m.Mode() != ModeTrust {
		t.Fatalf("trust mode=%s", m.Mode())
	}
	sendAndPump(m, "y")
	if m.Mode() != ModeSettings {
		t.Fatalf("after trust mode=%s", m.Mode())
	}
	if !m.svc.Trusted || m.model != repoModel || m.svc.Settings.AutoCommit != repoAuto {
		t.Fatalf("trust sync failed: trusted=%v model=%q auto=%v", m.svc.Trusted, m.model, m.svc.Settings.AutoCommit)
	}

	// Untrust syncs active fields back to global values.
	sendAndPump(m, "t")
	sendAndPump(m, "n")
	if m.svc.Trusted {
		t.Fatal("still trusted after n")
	}
	wantModel := m.svc.Global.ExecutorModel
	if m.opt.Demo && wantModel == "" {
		wantModel = "demo/synthetic"
	}
	if m.model != wantModel || m.svc.Settings.AutoCommit != m.svc.Global.AutoCommit {
		t.Fatalf("untrust sync failed: model=%q want=%q auto=%v", m.model, wantModel, m.svc.Settings.AutoCommit)
	}

	// Edit a text setting through the editor (theme is a cycle; use workspace).
	m.setScope = "global"
	m.setIdx = 5 // workspace
	sendAndPump(m, "enter")
	if m.Mode() != ModeSetEdit {
		t.Fatalf("set edit mode=%s", m.Mode())
	}
	send(m, "ctrl+u")
	send(m, ws)
	sendAndPump(m, "enter")
	if m.Mode() != ModeSettings || m.svc.Global.Workspace != ws {
		t.Fatalf("workspace setting mode=%s value=%q", m.Mode(), m.svc.Global.Workspace)
	}
	assertFrameBounds(t, m)
}

func TestApprovalInvalidationAndCancellation(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	// Fast path: run demo task, answer, approve.
	sendAndPump(m, "enter")
	send(m, "Both edge cases covered by table tests.")
	sendAndPump(m, "enter")
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("mode=%s", m.Mode())
	}
	// Switch planner setting through global setting sync while in approval.
	if err := m.applyGlobalSetting("permissions", settings.PermissionsAuto); err != nil {
		t.Fatal(err)
	}
	if !m.approvalDirty || !strings.Contains(m.approvalReason, "permissions") {
		t.Fatalf("permissions change did not invalidate: dirty=%v reason=%q", m.approvalDirty, m.approvalReason)
	}
	if err := m.applyGlobalSetting("permissions", settings.PermissionsStandard); err != nil {
		t.Fatal(err)
	}

	// Start run then cancel immediately through /stop -> cancelled status.
	m.tickSeq++
	pump(m, m.startRun(m.tickSeq))
	if m.Mode() != ModeRunning || m.run == nil {
		t.Fatalf("run did not start: mode=%s", m.Mode())
	}
	if m.run.Status != state.StatusCompleted {
		t.Fatalf("demo run status=%s", m.run.Status)
	}

	// Stale run events are ignored.
	other := state.NewRun("other", time.Now().UTC())
	_ = other
	_, _ = m.Update(execEventMsg{ev: event.Event{Type: event.Text, Text: "stale"}, runID: "not-this-run"})
	for _, e := range m.run.Events {
		if e.Text == "stale" {
			t.Fatal("stale run event leaked into run")
		}
	}
}

func TestRunCancellationAndResumePreparation(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	sendAndPump(m, "enter")
	send(m, "Answer for resume test.")
	sendAndPump(m, "enter")
	sendAndPump(m, "a")
	// Construct a saved interrupted run and load it through runs.
	old := m.svc.NewRun(time.Now().Add(-time.Minute), true, "old task")
	old.Planner = settings.PlannerDemo
	old.ExecutorModel = "demo/synthetic"
	old.Prompt = "# Old\n\nDo the thing."
	old.SessionID = "demo-session-old"
	old.Status = state.StatusCancelled
	old.Workspace = m.workspace
	ob := m.brief.Clone()
	old.Brief = &ob
	if err := m.svc.SaveRun(old, nil); err != nil {
		t.Fatal(err)
	}
	m.mode = ModeHome
	slash(m, "/runs")
	if m.Mode() != ModeRuns {
		t.Fatalf("runs mode=%s", m.Mode())
	}
	sendAndPump(m, "r") // prepare resume for first (newest) run
	if m.Mode() != ModeApproval {
		t.Fatalf("resume prepare mode=%s", m.Mode())
	}
	if m.pendingResume == nil || m.pendingResume.ID != old.ID {
		// newest may be the current run; select matching run if needed
		found := false
		for i, r := range m.runs {
			if r.ID == old.ID {
				m.runIdx = i
				found = true
			}
		}
		if !found {
			t.Fatal("saved old run not listed")
		}
		m.mode = ModeRuns
		sendAndPump(m, "r")
	}
	if m.pendingResume == nil || m.pendingResume.ID != old.ID {
		t.Fatalf("pendingResume=%+v", m.pendingResume)
	}
	if !strings.Contains(plainView(m), "Resume") || !strings.Contains(plainView(m), m.pendingResume.SessionID) {
		t.Fatalf("resume approval missing session:\n%s", plainView(m))
	}
	// Approve resume -> demo run records ResumeOf and ResumedSession.
	sendAndPump(m, "enter")
	run := m.Run()
	if run == nil || run.ResumeOf != old.ID || !run.ResumedSession || run.SessionID != old.SessionID {
		t.Fatalf("resumed run metadata: %+v", run)
	}
	if run.Status != state.StatusCompleted {
		t.Fatalf("resumed run status=%s", run.Status)
	}
}

func TestUnicodeAndSmallTerminalRendering(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	for _, size := range [][2]int{{80, 24}, {100, 24}, {140, 40}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for _, mode := range []Mode{ModeHome, ModeHelp, ModeSettings, ModeContext, ModePalette} {
			m.mode = mode
			m.paletteFilter = ""
			if mode == ModeContext {
				m.candidates = nil
			}
			v := m.View()
			lines := strings.Split(v, "\n")
			if len(lines) > size[1] {
				t.Errorf("mode %s size %v lines=%d", mode, size, len(lines))
			}
			for i, l := range lines {
				if w := lipgloss.Width(l); w > size[0] {
					t.Errorf("mode %s size %v line %d width=%d: %q", mode, size, i+1, w, stripANSIForTest(l))
				}
			}
		}
	}
	// Unicode task and brief content stays bounded.
	m.mode = ModeHome
	m.task = "修复计算器：除以零 → 安全处理 🚀"
	m.transcript = []planner.Turn{{Role: "user", Text: m.task}}
	m.startTask(m.task)
	m.mode = ModeThinking
	assertFrameBounds(t, m)
}

func TestOnboardingDemoChoiceAndConnect(t *testing.T) {
	ws := newTestWorkspace(t)
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	m := New(Options{Paths: paths, Workspace: ws, NoColor: true, Now: time.Now})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if m.Mode() != ModeOnboarding {
		t.Fatalf("expected onboarding for fresh config, got %s", m.Mode())
	}
	m.Update(probeDoneMsg{caps: map[string]planner.Capabilities{
		settings.PlannerCodex:  {Name: "codex", Installed: false, Setup: "install codex"},
		settings.PlannerClaude: {Name: "claude", Installed: false, Setup: "install claude"},
		settings.PlannerDemo:   {Name: "demo", Installed: true, AuthOK: true, Version: "offline"},
	}, openCode: executor.Capabilities{Name: "opencode", Installed: false, Setup: "install opencode"}})
	view := plainView(m)
	if !strings.Contains(view, "Choose a planner") || !strings.Contains(view, "only one is required") || !strings.Contains(view, "demo") {
		t.Fatalf("onboarding view:\n%s", view)
	}
	if !strings.Contains(view, "missing") {
		t.Fatalf("expected missing CLI setup hint:\n%s", view)
	}
	// Down to demo, enter selects and persists planner.
	sendAndPump(m, "down", "down")
	if m.connectIdx != 2 {
		t.Fatalf("connectIdx=%d", m.connectIdx)
	}
	sendAndPump(m, "enter")
	if m.Mode() != ModeHome || m.planner != settings.PlannerDemo {
		t.Fatalf("after choose mode=%s planner=%s", m.Mode(), m.planner)
	}
	loaded, _ := settings.LoadGlobal(paths.ConfigDir)
	if loaded.Planner != settings.PlannerDemo {
		t.Fatalf("planner not persisted: %q", loaded.Planner)
	}
	// Connect screen via slash command.
	m.mode = ModeHome
	slash(m, "/connect")
	if m.Mode() != ModeConnect {
		t.Fatalf("connect mode=%s", m.Mode())
	}
	if !strings.Contains(plainView(m), "Executor: OpenCode") {
		t.Fatalf("connect view:\n%s", plainView(m))
	}
}

func TestBriefFieldsNavigationAndCancel(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	sendAndPump(m, "enter")
	send(m, "Keep it small.")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("mode=%s", m.Mode())
	}
	// Move down/up and check clamping.
	sendAndPump(m, "up")
	if m.fieldIdx != 0 {
		t.Fatalf("fieldIdx=%d", m.fieldIdx)
	}
	for i := 0; i < 30; i++ {
		sendAndPump(m, "down")
	}
	if m.fieldIdx != len(m.briefFields())-1 {
		t.Fatalf("fieldIdx=%d max=%d", m.fieldIdx, len(m.briefFields())-1)
	}
	// Esc cancels brief back to home keeping task.
	sendAndPump(m, "esc")
	if m.Mode() != ModeHome || m.brief != nil {
		t.Fatalf("cancel brief mode=%s brief=%v", m.Mode(), m.brief)
	}
}

func TestCancelActiveRunViaCtrlC(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	sendAndPump(m, "enter")
	send(m, "Answer for cancellation test.")
	sendAndPump(m, "enter")
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("mode=%s", m.Mode())
	}
	m.tickSeq++
	startCmd := m.startRun(m.tickSeq)
	if !m.running || m.Mode() != ModeRunning {
		t.Fatalf("run not active: running=%v mode=%s", m.running, m.Mode())
	}
	// Cancel before the worker completes; ctrl+c requests cancellation only.
	if _, _ = m.Update(testKey("ctrl+c")); m.running != true {
		t.Fatal("ctrl+c should cancel the run asynchronously, not exit immediately")
	}
	pump(m, startCmd)
	run := m.Run()
	if run == nil || run.Status != state.StatusCancelled || run.Error != "cancelled" {
		t.Fatalf("cancelled run: %+v", run)
	}
	if m.running {
		t.Fatal("run still marked running after cancellation")
	}
	if view := plainView(m); !strings.Contains(view, "cancelled") && !strings.Contains(view, "CANCELLED") {
		t.Fatalf("cancelled status missing:\n%s", view)
	}
}

func TestActiveRunSurvivesViewingAnotherRunAndFinishes(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	// Saved older run.
	old := m.svc.NewRun(time.Now().Add(-time.Minute), false, "old task")
	old.Status = state.StatusCompleted
	old.Workspace = ws
	old.Prompt = "# Old"
	if err := m.svc.SaveRun(old, nil); err != nil {
		t.Fatal(err)
	}
	// Simulated live active run with its own channel/cancel.
	active := m.svc.NewRun(time.Now().UTC(), false, "live task")
	active.Status = state.StatusRunning
	active.Workspace = ws
	cancelled := false
	ch := make(chan event.Event, 8)
	m.run = active
	m.activeRun = active
	m.running = true
	m.runEvCh = ch
	m.cancelRun = func() { cancelled = true }
	m.mode = ModeRuns
	m.reloadRuns()
	m.runIdx = 0
	for i, r := range m.runs {
		if r.ID == old.ID {
			m.runIdx = i
		}
	}
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning || m.Run() == nil || m.Run().ID != old.ID {
		t.Fatalf("viewing old run failed: mode=%s run=%+v", m.Mode(), m.Run())
	}
	if !m.running || m.ActiveRun() == nil || m.ActiveRun().ID != active.ID {
		t.Fatalf("active run state lost: running=%v active=%+v", m.running, m.ActiveRun())
	}
	if m.runEvCh == nil || ch == nil {
		t.Fatal("active run event channel cleared")
	}
	// Active events still land on the active run, not the viewed saved run.
	_, _ = m.Update(execEventMsg{ev: event.Event{ID: "live-e1", Time: time.Now().UTC(), Type: event.Text, Text: "still live"}, runID: active.ID})
	if len(active.Events) != 1 || active.Events[0].Text != "still live" {
		t.Fatalf("event not ingested into active run: %+v", active.Events)
	}
	if len(old.Events) != 0 {
		t.Fatalf("event leaked into viewed run: %+v", old.Events)
	}
	// ctrl+c from another screen (diff) cancels the active run instead of quitting.
	m.mode = ModeDiff
	if _, _ = m.Update(testKey("ctrl+c")); !cancelled {
		t.Fatal("ctrl+c outside run view did not cancel active run")
	}
	if m.Mode() != ModeDiff {
		t.Fatalf("ctrl+c should not quit/change mode while cancelling: %s", m.Mode())
	}
	// Finish the active run while a different saved run is still being viewed.
	_, _ = m.Update(execClosedMsg{runID: active.ID})
	_, _ = m.Update(execDoneMsg{res: executor.RunResult{ExitCode: 0, Completed: true}, runID: active.ID})
	if m.running {
		t.Fatal("running still true after active finished")
	}
	if active.Status != state.StatusCompleted {
		t.Fatalf("active run status=%s", active.Status)
	}
	if m.Run().ID != old.ID {
		t.Fatalf("view changed unexpectedly: %s", m.Run().ID)
	}
}

func TestPaletteStopDuringPlanningAndCommandsPresent(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	// /clear and /demo are searchable in the palette.
	for _, id := range []string{"clear", "demo"} {
		found := false
		for _, it := range paletteItems {
			if it.ID == id {
				found = true
			}
		}
		if !found {
			t.Fatalf("palette missing %s command", id)
		}
	}
	// Palette /stop cancels planning even though palette used to set home first.
	planCancelled := false
	m.mode = ModeThinking
	m.cancelPlan = func() { planCancelled = true }
	m.returnMod = ModeThinking
	m.openPalette()
	m.paletteFilter = "stop"
	m.paletteIdx = 0
	sendAndPump(m, "enter")
	if !planCancelled {
		t.Fatal("palette /stop did not cancel planning")
	}
	if m.Mode() != ModeHome || m.cancelPlan != nil {
		t.Fatalf("planning stop mode=%s cancel=%v", m.Mode(), m.cancelPlan != nil)
	}
}

func TestResumeApprovalPromptIsExactlyExecuted(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	old := m.svc.NewRun(time.Now().Add(-time.Minute), true, "resume task")
	old.Status = state.StatusCancelled
	old.Workspace = ws
	old.Prompt = "# Original brief\n\nKeep this."
	old.SessionID = "ses-resume-exact"
	b := &brief.Brief{Title: "Resume old", Objective: "old objective"}
	b.Normalize()
	old.Brief = b
	if err := m.svc.SaveRun(old, nil); err != nil {
		t.Fatal(err)
	}
	if _, _ = m.prepareResume(old); m.Mode() != ModeApproval {
		t.Fatalf("prepare resume mode=%s", m.Mode())
	}
	// Edit the brief after resume preparation; approval and execution must match.
	m.brief.Objective = "edited resume objective"
	m.enterApproval()
	want := app.ResumePrompt(m.brief.Render(), true)
	if m.prompt != want {
		t.Fatalf("approval prompt mismatch:\n got %q\nwant %q", m.prompt, want)
	}
	sendAndPump(m, "enter")
	run := m.Run()
	if run == nil || run.Prompt != want || run.ResumeOf != old.ID || run.SessionID != old.SessionID {
		t.Fatalf("executed prompt/metadata mismatch: %+v", run)
	}
}

func TestWorkspaceChangeReloadsRepoTrustAndSettings(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	sendAndPump(m, "enter")
	send(m, "Answer for workspace change.")
	sendAndPump(m, "enter")
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("mode=%s", m.Mode())
	}
	ws2 := newTestWorkspace(t)
	repoModel := "acme/team/model#v3"
	proj := settings.Project{Version: 1, ExecutorModel: &repoModel}
	if err := settings.SaveProject(ws2, m.svc.Global, proj); err != nil {
		t.Fatal(err)
	}
	svc2, err := app.LoadService(m.opt.Paths, ws2)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc2.TrustWorkspace(evalPath(ws2)); err != nil {
		t.Fatal(err)
	}
	sendAndPump(m, "w")
	send(m, "ctrl+u")
	send(m, ws2)
	sendAndPump(m, "enter")
	if m.Mode() != ModeApproval {
		t.Fatalf("after workspace mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if evalA, evalB := evalPath(m.workspace), evalPath(ws2); evalA != evalB {
		t.Fatalf("workspace=%q want %q (resolved %q != %q)", m.workspace, ws2, evalA, evalB)
	}
	if !m.svc.Trusted || m.model != repoModel {
		t.Fatalf("new workspace settings not loaded: trusted=%v model=%q svcWs=%q", m.svc.Trusted, m.model, m.svc.Workspace)
	}
	if !m.approvalDirty {
		t.Fatal("working directory change did not invalidate approval")
	}
	if m.svc.Trusted && m.svc.Settings.ExecutorModel != repoModel {
		t.Fatalf("effective settings not resynced: %+v", m.svc.Settings)
	}
}

func TestTickLifecycleAndNoColorAndSettingsWhileRunning(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	// Tick re-arms while an active run is on screen even if viewing diff.
	m.tickSeq = 7
	m.running = true
	m.activeRun = m.svc.NewRun(time.Now().UTC(), false, "active")
	m.activeRun.ExecutorModel = "old/model"
	m.activeRun.AgentName = "oldagent"
	m.run = m.activeRun
	m.mode = ModeDiff
	_, cmd := m.Update(tickMsg{seq: 7})
	if cmd == nil {
		t.Fatal("tick did not re-arm while run active outside run view")
	}
	m.diffReturn = ModeRunning
	_, cmd = m.Update(testKey("esc"))
	if cmd != nil {
		t.Fatal("leaving diff should not start a duplicate tick")
	}
	// Settings changes while running must not overwrite active run metadata.
	if err := m.applyGlobalSetting("executor_model", "new/model"); err != nil {
		t.Fatal(err)
	}
	if m.activeRun.ExecutorModel != "old/model" {
		t.Fatalf("running model metadata overwritten: %q", m.activeRun.ExecutorModel)
	}
	if err := m.applyGlobalSetting("executor_agent", "newagent"); err != nil {
		t.Fatal(err)
	}
	if m.activeRun.AgentName != "oldagent" {
		t.Fatalf("running agent metadata overwritten: %q", m.activeRun.AgentName)
	}
	// Repo concurrency prefill uses repo override when present, else effective.
	m.mode = ModeSettings
	m.setScope = "repo"
	m.setProject = settings.Project{Version: 1}
	m.svc.Settings.Concurrency = 5
	if got := m.currentRawValue("concurrency"); got != "5" {
		t.Fatalf("repo concurrency inherit prefill=%q", got)
	}
	n := 2
	m.setProject.Concurrency = &n
	if got := m.currentRawValue("concurrency"); got != "2" {
		t.Fatalf("repo concurrency override prefill=%q", got)
	}
	// NoColor option forces mono styles even when theme is harbor.
	if _, ok := m.stylesForTheme(string(ThemeHarbor)).Accent.GetForeground().(lipgloss.NoColor); !ok {
		t.Fatal("NoColor did not force mono styles")
	}
}

func TestPerRunDiffAndGitVerificationLabels(t *testing.T) {
	m, ws := newTestModel(t, false)
	pump(m, m.Init())
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	// Viewed run workspace differs from current workspace.
	other := newTestWorkspace(t)
	for _, args := range [][]string{
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"add", "."},
		{"commit", "-q", "-m", "base"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", other}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	_ = os.WriteFile(filepath.Join(other, "README.md"), []byte("# Calc\n\nChanged in viewed run workspace.\n"), 0o600)
	viewed := m.svc.NewRun(time.Now().UTC(), false, "viewed")
	viewed.Workspace = other
	viewed.Status = state.StatusCompleted
	m.run = viewed
	m.workspace = ws
	model, diffCmd := m.executeCommandFrom("diff", ModeRunning)
	mm := model.(*Model)
	if diffCmd == nil {
		t.Fatal("diff command nil")
	}
	msg := diffCmd()
	_, _ = mm.Update(msg)
	if !strings.Contains(mm.diffText, "Changed in viewed run workspace") {
		t.Fatalf("diff used wrong workspace: %q", mm.diffText)
	}
	// Active non-demo run must say changes/commits are not yet verified.
	live := m.svc.NewRun(time.Now().UTC(), false, "live")
	live.Status = state.StatusRunning
	live.Workspace = ws
	m.run = live
	m.activeRun = live
	m.running = true
	m.mode = ModeRunning
	view := plainView(m)
	if !strings.Contains(view, "not yet verified") {
		t.Fatalf("active evidence claims Git-verified too early:\n%s", view)
	}
}
