package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/git"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
	"github.com/prompthelm/prompthelm/internal/storage"
)

func TestHandsFreeDemoAutoFlowAndSummaryMenu(t *testing.T) {
	m, _ := newTestModel(t, true)
	m.svc.Trusted = true
	pump(m, m.Init())
	slash(m, "/hands-free")
	if !m.handsFreeEnabled() || m.handsFreeScope() != "session" {
		t.Fatalf("hands-free toggle: enabled=%v scope=%q status=%q", m.handsFreeEnabled(), m.handsFreeScope(), m.status)
	}
	if !strings.Contains(m.status, "scope session") {
		t.Fatalf("session override not visible in status: %q", m.status)
	}
	send(m, "Add a safe divide helper to the calculator")
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning {
		t.Fatalf("hands-free flow mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	run := m.Run()
	if run == nil || run.Status != state.StatusCompleted {
		t.Fatalf("hands-free run did not complete: %+v", run)
	}
	if !run.HandsFree || run.ApprovalHash == "" {
		t.Fatalf("hands-free provenance missing: handsfree=%v hash=%q", run.HandsFree, run.ApprovalHash)
	}
	if len(m.autoAnswers) == 0 || !strings.Contains(strings.Join(m.autoAnswers, " "), "Hands-free assumption") {
		t.Fatalf("auto-answer assumptions missing: %+v", m.autoAnswers)
	}
	sawAssumption := false
	for _, tr := range m.transcript {
		if strings.Contains(tr.Text, "Hands-free assumption") {
			sawAssumption = true
		}
	}
	if !sawAssumption {
		t.Fatalf("assumption not in transcript: %+v", m.transcript)
	}
	sawEvent := false
	for _, e := range run.Events {
		if e.Name == "hands-free" && e.Status == "assumption" {
			sawEvent = true
		}
	}
	if !sawEvent {
		t.Fatalf("hands-free assumption event missing: %+v", run.Events)
	}
	if len(run.Steps) < 2 || run.Summary == nil {
		t.Fatalf("steps/summary missing: steps=%d summary=%v", len(run.Steps), run.Summary)
	}
	if len(run.Summary.Completed) == 0 || len(run.Summary.Remaining) == 0 {
		t.Fatalf("demo summary should distinguish completed and remaining work: %+v", run.Summary)
	}

	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	sendAndPump(m, "s")
	if m.Mode() != ModeSummary {
		t.Fatalf("s in finished run mode=%s view:\n%s", m.Mode(), plainView(m))
	}
	view := plainView(m)
	for _, want := range []string{"Run summary", "Completed (observed)", "Remaining / unresolved", "Git evidence", "Actions", "enter view run"} {
		if !strings.Contains(view, want) {
			t.Errorf("summary view missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning {
		t.Fatalf("summary enter mode=%s want running", m.Mode())
	}
}

func TestApprovalBindingHashInvalidationAndPersistence(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	// Demo task -> questions -> brief -> approval.
	sendAndPump(m, "enter")
	if m.Mode() != ModeQuestions {
		t.Fatalf("mode=%s want questions", m.Mode())
	}
	send(m, "safe defaults")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("mode=%s want brief", m.Mode())
	}
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("mode=%s want approval", m.Mode())
	}
	if len(m.approvalHash) != 64 {
		t.Fatalf("approval hash=%q", m.approvalHash)
	}
	if !strings.Contains(plainView(m), "approval "+m.shortApprovalHash(m.approvalHash)) {
		t.Fatalf("approval screen missing binding hash:\n%s", plainView(m))
	}
	h1 := m.approvalHash

	// Hands-free toggle changes the material configuration and requires an
	// explicit reconfirmation before rebinding the hash.
	sendAndPump(m, "h")
	if !m.handsFreeEnabled() || !m.approvalDirty {
		t.Fatalf("approval h toggle: enabled=%v dirty=%v", m.handsFreeEnabled(), m.approvalDirty)
	}
	h2 := m.approvalFingerprint()
	if h2 == "" || h2 == h1 {
		t.Fatalf("hands-free did not alter approval fingerprint: %q -> %q", h1, h2)
	}
	if m.approvalHash != h1 {
		t.Fatalf("toggle silently rebound approval hash: %q -> %q", h1, m.approvalHash)
	}
	if !strings.Contains(plainView(m), "Changed since last review") {
		t.Fatalf("hands-free toggle missing reconfirm warning:\n%s", plainView(m))
	}

	// Destination model choice invalidates the reviewed approval.
	m.models = []executor.Model{{ID: "provider-a/model-a", Provider: "provider-a", Name: "model-a"}}
	m.modelIdx = 0
	m.pickerReturn = ModeApproval
	m.mode = ModeApproval
	if _, _ = m.chooseModel(m.models); m.mode != ModeApproval {
		t.Fatalf("model choice mode=%s", m.mode)
	}
	if !m.approvalDirty || m.approvalReason != "destination model changed" {
		t.Fatalf("model change did not invalidate: dirty=%v reason=%q", m.approvalDirty, m.approvalReason)
	}
	if !strings.Contains(plainView(m), "Changed since last review") {
		t.Fatalf("stale approval warning missing:\n%s", plainView(m))
	}
	if m.approvalFingerprint() == h2 {
		t.Fatal("model change did not alter fingerprint")
	}

	// Return to demo execution model and approve; the exact rebinding hash is
	// persisted with the run.
	m.model = "demo/synthetic"
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning {
		t.Fatalf("run mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	run := m.Run()
	if run == nil || run.Status != state.StatusCompleted {
		t.Fatalf("run incomplete: %+v", run)
	}
	if run.ApprovalHash == "" || run.ApprovalHash != m.approvalHash {
		t.Fatalf("run approval hash=%q m=%q", run.ApprovalHash, m.approvalHash)
	}
	if !run.HandsFree {
		t.Fatalf("run hands-free not persisted: %+v", run)
	}
	loaded, err := m.svc.Store.LoadRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ApprovalHash != run.ApprovalHash || !loaded.HandsFree || loaded.Summary == nil {
		t.Fatalf("persisted run missing approval/summary: %+v", loaded)
	}
}

func TestStepPolicyIngestCommitsAtBoundaryAndFinalizes(t *testing.T) {
	repo := t.TempDir()
	runGitCmd := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGitCmd("init", "-q")
	runGitCmd("config", "user.name", "Test")
	runGitCmd("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd("add", ".")
	runGitCmd("commit", "-q", "-m", "base")
	if err := os.WriteFile(filepath.Join(repo, "user.txt"), []byte("user preexisting\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	m := New(Options{Paths: paths, Workspace: repo, NoColor: true, Now: time.Now})
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	m.svc.Settings.GitPolicy = settings.GitPolicyStep
	m.svc.Settings.AutoCommit = true
	ws := m.workspace
	before := git.Observe(context.Background(), ws)
	if !before.IsRepo {
		t.Fatalf("temp workspace not a repo: %+v", before)
	}
	r := m.svc.NewRun(time.Now().UTC(), false, "step task")
	r.Workspace = ws
	r.Brief = &brief.Brief{Title: "Step task", Objective: "Step task"}
	r.BaseHead = before.HeadFull
	r.Preexisting = before.Paths()
	r.Status = state.StatusRunning
	r.GitPolicy = settings.GitPolicyStep
	r.AutoCommit = true
	m.run = r
	m.activeRun = r
	m.running = true
	m.mode = ModeRunning
	m.runBase = before
	m.stepBase = before

	m.ingestEvent(r, event.Event{Type: event.StepStarted, AgentID: "executor:main", Name: "implement", Status: "started", Data: map[string]any{"index": 1}})
	if err := os.WriteFile(filepath.Join(ws, "feature.txt"), []byte("new feature\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "user.txt"), []byte("user preexisting\nrun change\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pump(m, m.ingestEvent(r, event.Event{Type: event.StepCompleted, AgentID: "executor:main", Name: "implement", Status: "completed", Data: map[string]any{"index": 1}}))
	if len(r.Steps) != 1 || r.Steps[0].Status != "completed" || r.Steps[0].Commit == "" {
		t.Fatalf("step boundary commit missing: %+v", r.Steps)
	}
	if len(r.Commits) != 1 || r.Commits[0].Trigger != "auto-step" || r.Commits[0].Step != 1 {
		t.Fatalf("run commits wrong: %+v", r.Commits)
	}
	step := r.Steps[0]
	var featureCommitted, userCommitted bool
	for _, fc := range step.ChangedFiles {
		if fc.Path == "feature.txt" && fc.Committed {
			featureCommitted = true
		}
		if fc.Path == "user.txt" && fc.Committed {
			userCommitted = true
		}
	}
	if !featureCommitted || userCommitted {
		t.Fatalf("step changed flags: %+v", step.ChangedFiles)
	}
	status := runGitCmd("status", "--porcelain")
	if strings.Contains(status, "feature.txt") || !strings.Contains(status, "user.txt") {
		t.Fatalf("working tree after step commit: %q", status)
	}

	// Finalization reconciles the step commit and leaves pre-existing work
	// uncommitted, while persisting a summary.
	m.svc.FinalizeRunFrom(context.Background(), r, executor.RunResult{ExitCode: 0, Completed: true}, m.runBase)
	if r.Status != state.StatusCompleted || r.Summary == nil {
		t.Fatalf("finalize: status=%s summary=%v", r.Status, r.Summary)
	}
	if len(r.Commits) != 1 || r.Commits[0].Trigger != "auto-step" {
		t.Fatalf("step commit not reconciled cleanly: %+v", r.Commits)
	}
	if len(r.Summary.Commits) != 1 {
		t.Fatalf("summary commits missing: %+v", r.Summary)
	}
	status = runGitCmd("status", "--porcelain")
	if strings.Contains(status, "feature.txt") || !strings.Contains(status, "user.txt") {
		t.Fatalf("final status: %q", status)
	}
}

func TestAgentCollapseUsageEvidenceSessionsAndMouseZones(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	frozen := time.Date(2026, 6, 1, 12, 0, 25, 0, time.Local)
	m.opt.Now = func() time.Time { return frozen }
	r := newAgentsTestRun()
	r.Usage = event.Usage{InputTokens: event.Int64(100), OutputTokens: event.Int64(40), ReasoningTokens: event.Int64(10), CacheReadTokens: event.Int64(20), CacheWriteTokens: event.Int64(5), CostUSD: event.Float64(0.02), Source: "stream"}
	r.SessionUsage = &event.Usage{InputTokens: event.Int64(300), OutputTokens: event.Int64(80), ReasoningTokens: event.Int64(15), CacheReadTokens: event.Int64(60), CacheWriteTokens: event.Int64(8), CostUSD: event.Float64(0.05), Source: "export"}
	r.SessionSource = "export"
	m.run = r
	m.mode = ModeRunning
	m.running = false
	m.activeRun = nil
	m.selAgent = "executor:main"
	m.Update(tea.WindowSizeMsg{Width: 340, Height: 40})
	view := plainView(m)
	for _, want := range []string{
		"Usage: in 100 · out 40 · reasoning 10",
		"cache write 5 · total 175 · $0.0200",
		"Session (scoped): in 300 · out 80 · reasoning 15 ·",
		"cache read 60 · cache write 8 · total 463 · $0.0500",
		"source export", "separate from streamed usage", "Completed ·", "Remaining ·",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("run evidence missing %q:\n%s", want, view)
		}
	}
	if len(r.Steps) == 0 {
		r.Steps = []state.StepBoundary{{Index: 1, Label: "implement", Status: "completed"}}
	}
	completed := agentsCompletedRemaining(r, 120)
	if len(completed) == 0 || !strings.Contains(strings.Join(completed, "\n"), "Completed ·") || !strings.Contains(strings.Join(completed, "\n"), "Remaining ·") {
		t.Fatalf("completed/remaining split missing: %v", completed)
	}

	// Collapse the root subtree: descendants disappear from rows and re-expand
	// restores them.
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	_ = plainView(m)
	rowsBefore := len(m.agentRows())
	var toggleZone *clickZone
	for i := range m.agentZones {
		if m.agentZones[i].Kind == "agent-toggle" && m.agentZones[i].ID == "executor:main" {
			z := m.agentZones[i]
			toggleZone = &z
			break
		}
	}
	if toggleZone == nil {
		t.Fatalf("root toggle click zone missing: %+v", m.agentZones)
	}
	m.Update(tea.MouseMsg{X: toggleZone.X0, Y: toggleZone.Y0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if !m.agentCollapsed["executor:main"] {
		t.Fatal("mouse toggle did not collapse root")
	}
	if len(m.agentRows()) >= rowsBefore {
		t.Fatalf("collapse did not hide descendants: before=%d after=%d", rowsBefore, len(m.agentRows()))
	}
	sendAndPump(m, "right")
	if m.agentCollapsed["executor:main"] || len(m.agentRows()) != rowsBefore {
		t.Fatalf("expand did not restore rows: collapsed=%v rows=%d", m.agentCollapsed["executor:main"], len(m.agentRows()))
	}

	// Model picker mouse: single click selects, double click chooses; wheel
	// moves selection; star click toggles favorite.
	m.openModelPicker(ModeHome)
	m.models = []executor.Model{{ID: "provider-a/model-a", Provider: "provider-a", Name: "model-a"}, {ID: "provider-b/model-b", Provider: "provider-b", Name: "model-b"}}
	m.modelsLoading = false
	m.modelsErr = ""
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	_ = plainView(m)
	var rowZone *clickZone
	var starZone *clickZone
	for i := range m.modelZones {
		z := m.modelZones[i]
		if z.Kind == "model" && z.Index == 1 {
			rowZone = &z
		}
		if z.Kind == "model-star" && z.Index == 0 {
			starZone = &z
		}
	}
	if rowZone == nil || starZone == nil {
		t.Fatalf("model zones missing: %+v", m.modelZones)
	}
	click := tea.MouseMsg{X: rowZone.X0 + 4, Y: rowZone.Y0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft}
	m.Update(click)
	if m.modelIdx != 1 || m.Mode() != ModeModels {
		t.Fatalf("single click idx=%d mode=%s", m.modelIdx, m.Mode())
	}
	m.Update(click)
	if m.Mode() != ModeHome || m.model != "provider-b/model-b" {
		t.Fatalf("double click mode=%s model=%q", m.Mode(), m.model)
	}
	m.openModelPicker(ModeHome)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	_ = plainView(m)
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress})
	if m.modelIdx != 0 {
		t.Fatalf("wheel up idx=%d", m.modelIdx)
	}
	_ = plainView(m)
	for i := range m.modelZones {
		if m.modelZones[i].Kind == "model-star" && m.modelZones[i].Index == 0 {
			z := m.modelZones[i]
			starZone = &z
		}
	}
	m.Update(tea.MouseMsg{X: starZone.X0, Y: starZone.Y0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if !m.svc.Settings.IsFavorite("provider-a/model-a") {
		t.Fatalf("star click did not favorite: %+v", m.svc.Settings.Favorites)
	}

	// Sessions view renders provider totals and attaching one records it as
	// separate session evidence.
	m.run = newAgentsTestRun()
	m.run.SessionID = "ses-manual"
	m.sessions = []executor.SessionInfo{{ID: "ses-manual", Title: "Manual session", Source: "list", InputTokens: 42, OutputTokens: 7, ReasoningTokens: 3, CacheReadTokens: 5, CacheWriteTokens: 2, CostUSD: 0.01, UpdatedAt: frozen}}
	m.sessionsReturn = ModeRunning
	m.sessionsLoading = false
	m.sessionsErr = ""
	m.sessionIdx = 0
	m.mode = ModeSessions
	sessView := plainView(m)
	for _, want := range []string{"OpenCode sessions", "ses-manual", "Manual session", "tokens in 42 · out 7 · reasoning 3 · cache read 5 · cache write 2 · $0.0100"} {
		if !strings.Contains(sessView, want) {
			t.Errorf("sessions view missing %q:\n%s", want, sessView)
		}
	}
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning || m.run.SessionUsage == nil || *m.run.SessionUsage.InputTokens != 42 || m.run.SessionSource != "list" {
		t.Fatalf("session attach failed: mode=%s usage=%+v source=%q", m.Mode(), m.run.SessionUsage, m.run.SessionSource)
	}
}

func TestSessionsCommandFlowWithFakeOpenCode(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = \"session\" ] && [ \"$2\" = \"list\" ]; then cat \"$FAKE_LIST_FILE\"; exit 0; fi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "opencode"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	m, ws := newTestModel(t, true)
	listFile := filepath.Join(t.TempDir(), "sessions.json")
	fixture := `[{"id":"ses-alpha","title":"Alpha session","directory":"` + ws + `","updated":1700000000000,"tokens":{"input":42,"output":7,"reasoning":3,"cache":{"read":5,"write":2}},"cost":0.01},{"id":"ses-beta","title":"Beta session","directory":"` + ws + `","updated":1699999000000}]`
	if err := os.WriteFile(listFile, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_LIST_FILE", listFile)
	pump(m, m.Init())
	slash(m, "/sessions")
	if m.Mode() != ModeSessions {
		t.Fatalf("/sessions mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	if len(m.sessions) != 2 || m.sessions[0].ID != "ses-alpha" {
		t.Fatalf("sessions discovery: %+v err=%q", m.sessions, m.sessionsErr)
	}
	view := plainView(m)
	for _, want := range []string{"OpenCode sessions", "ses-alpha", "Alpha session", "tokens in 42 · out 7 · reasoning 3 · cache read 5 · cache write 2 · $0.0100"} {
		if !strings.Contains(view, want) {
			t.Errorf("sessions view missing %q:\n%s", want, view)
		}
	}

	r := state.NewRun("run-sessions", time.Now().UTC())
	r.Workspace = ws
	r.Status = state.StatusRunning
	m.run = r
	m.sessionsReturn = ModeRunning
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning {
		t.Fatalf("attach mode=%s want running", m.Mode())
	}
	if r.SessionUsage == nil || r.SessionUsage.InputTokens == nil || *r.SessionUsage.InputTokens != 42 || r.SessionSource != "list" {
		t.Fatalf("session evidence not attached: usage=%+v source=%q", r.SessionUsage, r.SessionSource)
	}
	if !strings.Contains(m.status, "Session evidence attached: ses-alpha") {
		t.Fatalf("attach status=%q", m.status)
	}
	if !strings.Contains(plainView(m), "Session (scoped)") {
		t.Fatalf("run view missing scoped session evidence:\n%s", plainView(m))
	}
}
