package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/planner"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
)

func followUpSourceRun(t *testing.T, m *Model, ws, id string) *state.Run {
	t.Helper()
	now := time.Now().UTC()
	run := m.svc.NewRun(now.Add(-time.Minute), true, "follow-up source task")
	run.ID = id
	run.Status = state.StatusCompleted
	run.Workspace = ws
	run.Planner = settings.PlannerDemo
	run.ExecutorModel = "demo/synthetic"
	run.Prompt = "# Approved\n\nImplement safe divide."
	run.PromptHash = event.Hash(run.Prompt)
	run.Brief = steerTestBrief()
	run.Summary = run.BuildSummary(now)
	if err := m.svc.SaveRun(run, nil); err != nil {
		t.Fatal(err)
	}
	return run
}

func TestFollowUpPlannerFailureCancelAndBackPreserveDraftAndSource(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	old := followUpSourceRun(t, m, ws, "run-followup-source")
	oldPrompt, oldHash := old.Prompt, old.ApprovalHash
	m.run = old
	m.mode = ModeRunning
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	sendAndPump(m, "u")
	if m.Mode() != ModeSteer {
		t.Fatalf("open follow-up mode=%s err=%q", m.Mode(), m.errMsg)
	}

	// Planner setup failure returns to the follow-up screen with the draft
	// preserved and the source run untouched.
	send(m, "planner failure draft")
	old.Planner = "missing-planner"
	m.planner = "missing-planner"
	sendAndPump(m, "enter")
	if m.Mode() != ModeSteer {
		t.Fatalf("planner failure mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if m.steerComposer.Value() != "planner failure draft" {
		t.Fatalf("draft lost on planner failure: %q", m.steerComposer.Value())
	}
	if m.pendingResume != nil || m.steerFollowUp != "" || !strings.Contains(m.errMsg, "unknown planner") || !strings.Contains(m.errMsg, "missing-planner") {
		t.Fatalf("planner failure state leaked: pending=%v follow=%q err=%q", m.pendingResume, m.steerFollowUp, m.errMsg)
	}
	m.planner = settings.PlannerDemo
	old.Planner = settings.PlannerDemo
	m.errMsg = ""

	// Cancelling an in-flight refinement also preserves the draft and source.
	send(m, "ctrl+u")
	send(m, "cancel while refining")
	cmd := send(m, "enter")
	if m.Mode() != ModeThinking || !m.followUpActive() {
		t.Fatalf("enter did not start follow-up refinement: mode=%s active=%v err=%q", m.Mode(), m.followUpActive(), m.errMsg)
	}
	_ = cmd
	sendAndPump(m, "esc")
	if m.Mode() != ModeSteer || m.steerComposer.Value() != "cancel while refining" {
		t.Fatalf("cancel lost draft: mode=%s draft=%q", m.Mode(), m.steerComposer.Value())
	}
	if m.pendingResume != nil || m.followUpActive() {
		t.Fatalf("cancel left follow-up state: pending=%v active=%v", m.pendingResume, m.followUpActive())
	}

	// A planner clarification in the follow-up flow keeps the follow-up draft
	// when cancelled and does not mutate the original run.
	send(m, "ctrl+u")
	send(m, "clarify follow-up")
	_ = send(m, "enter")
	if m.Mode() != ModeThinking {
		t.Fatalf("clarification setup mode=%s", m.Mode())
	}
	m.Update(planDoneMsg{reqID: m.planID, resp: planner.Response{Reply: brief.PlannerReply{
		Kind:      "questions",
		Questions: []string{"Should negative divisors return an error?"},
		Message:   "One clarification is needed.",
	}}})
	if m.Mode() != ModeQuestions || !m.followUpActive() {
		t.Fatalf("follow-up questions mode=%s active=%v", m.Mode(), m.followUpActive())
	}
	if !strings.Contains(plainView(m), "follow-up") {
		t.Fatalf("follow-up question screen missing context:\n%s", plainView(m))
	}
	sendAndPump(m, "esc")
	if m.Mode() != ModeSteer || m.steerComposer.Value() != "clarify follow-up" {
		t.Fatalf("question cancel lost draft: mode=%s draft=%q", m.Mode(), m.steerComposer.Value())
	}
	if m.pendingResume != nil || m.followUpActive() {
		t.Fatalf("question cancel left follow-up state: pending=%v active=%v", m.pendingResume, m.followUpActive())
	}

	// Back/esc from the editable refined brief also returns to the follow-up
	// screen with the draft preserved and no pending continuation.
	send(m, "ctrl+u")
	send(m, "refine then back")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("refined brief mode=%s err=%q", m.Mode(), m.errMsg)
	}
	sendAndPump(m, "esc")
	if m.Mode() != ModeSteer || m.steerComposer.Value() != "refine then back" {
		t.Fatalf("brief back lost draft: mode=%s draft=%q", m.Mode(), m.steerComposer.Value())
	}
	if m.pendingResume != nil || m.followUpActive() {
		t.Fatalf("brief back left follow-up state: pending=%v active=%v", m.pendingResume, m.followUpActive())
	}

	loaded, err := m.svc.Store.LoadRun(old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Prompt != oldPrompt || loaded.ApprovalHash != oldHash || loaded.Status != state.StatusCompleted {
		t.Fatalf("source run mutated by cancelled follow-ups: %+v", loaded)
	}
}

func TestFollowUpHistoricalLineageSurvivesRestart(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	orig := followUpSourceRun(t, m, ws, "run-history-source")
	now := time.Now().UTC()
	cont := m.svc.NewRun(now, true, "follow-up continuation")
	cont.ID = "run-history-continuation"
	cont.Status = state.StatusCancelled
	cont.Workspace = ws
	cont.Planner = settings.PlannerDemo
	cont.ExecutorModel = "demo/synthetic"
	cont.Prompt = "# Approved continuation\n\nApply the follow-up."
	cont.PromptHash = event.Hash(cont.Prompt)
	cont.ResumeOf = orig.ID
	cont.FollowUp = "handle negative divisors explicitly"
	cont.Continuation = "session"
	cont.ContinuationReason = "same workspace and model"
	cont.ResumedSession = true
	cont.SessionID = "ses-history-1"
	cont.Brief = steerTestBrief()
	cont.Summary = cont.BuildSummary(now)
	if err := m.svc.SaveRun(cont, nil); err != nil {
		t.Fatal(err)
	}

	// Simulate a terminal restart with a fresh model reading the same stores.
	restarted := New(Options{Paths: m.opt.Paths, Workspace: ws, Demo: true, NoColor: true, Now: time.Now})
	restarted.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	pump(restarted, restarted.Init())
	restarted.reloadRuns()
	if len(restarted.runs) < 2 {
		t.Fatalf("restarted model did not load saved runs: %d", len(restarted.runs))
	}
	restarted.mode = ModeRuns
	restarted.returnMod = ModeHome
	found := false
	for i, r := range restarted.runs {
		if r.ID == cont.ID {
			restarted.runIdx = i
			found = true
		}
	}
	if !found {
		t.Fatal("continuation run missing from restarted history")
	}
	runsView := plainView(restarted)
	for _, want := range []string{"follow-up of " + cont.ResumeOf, "resumed session", "ses-history-1"} {
		if !strings.Contains(runsView, want) {
			t.Errorf("restarted runs view missing lineage %q:\n%s", want, runsView)
		}
	}
	sendAndPump(restarted, "u")
	if restarted.Mode() != ModeSteer {
		t.Fatalf("restarted history follow-up mode=%s err=%q", restarted.Mode(), restarted.errMsg)
	}
	steerView := plainView(restarted)
	for _, want := range []string{"Follow up · " + cont.ID, "Follow up of " + orig.ID, "handle negative divisors explicitly", "View: simple", "Run outcome", "Approval reset"} {
		if !strings.Contains(steerView, want) {
			t.Errorf("restarted follow-up view missing %q:\n%s", want, steerView)
		}
	}
	sendAndPump(restarted, "ctrl+d")
	detailed := plainView(restarted)
	for _, want := range []string{"View: detailed technical", "Verified work", "Approval reset"} {
		if !strings.Contains(detailed, want) {
			t.Errorf("restarted detailed follow-up view missing %q:\n%s", want, detailed)
		}
	}
	sendAndPump(restarted, "pgdown")
	detailedScrolled := plainView(restarted)
	for _, want := range []string{"Continuation plan", "Prompt delta", "Approved prompt"} {
		if !strings.Contains(detailedScrolled, want) {
			t.Errorf("restarted detailed follow-up view missing %q after scroll:\n%s", want, detailedScrolled)
		}
	}
}

func TestFollowUpSummaryRebuildSanitizationAndOrdinaryResumeLabel(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	now := time.Now().UTC()
	// Legacy cached summary has old Outcome/NextActions but no new fields.
	legacy := followUpSourceRun(t, m, ws, "run-legacy-summary")
	legacy.StartedAt = now.Add(-10 * time.Second)
	legacy.EndedAt = now.Add(-2 * time.Second)
	legacy.Summary = &state.RunSummary{
		Status:      string(state.StatusCompleted),
		Outcome:     "completed",
		NextActions: []string{"old next"},
	}
	legacy.ChangedFiles = []state.FileChange{{Path: "api.go", Status: "M", Verified: true, Committed: true, CommitHash: "abc1234"}}
	legacy.Tests = []state.TestResult{{Name: "TestLegacy", Status: "reported pass", Reported: true}}
	rebuilt := m.steerSummary(legacy)
	if rebuilt == nil || rebuilt.Elapsed == "" || rebuilt.Elapsed == "unknown" {
		t.Fatalf("legacy summary not rebuilt with elapsed: %+v", rebuilt)
	}
	if !strings.Contains(strings.Join(rebuilt.GitPaths, "|"), "api.go [M] · commit abc1234") {
		t.Fatalf("legacy summary rebuild missing git path/hash: %+v", rebuilt.GitPaths)
	}
	if len(rebuilt.TestResults) == 0 || !strings.Contains(strings.Join(rebuilt.TestResults, "|"), "TestLegacy") {
		t.Fatalf("legacy summary rebuild missing tests: %+v", rebuilt.TestResults)
	}

	// Follow-up context sanitizes secrets in evidence/tests/git/commits.
	src := followUpSourceRun(t, m, ws, "run-sanitize-context")
	src.Status = state.StatusFailed
	src.Error = "boom API_TOKEN=errsecret123"
	src.ChangedFiles = []state.FileChange{{Path: "p API_TOKEN=pathsecret123.go", Status: "M", Verified: true}}
	src.Tests = []state.TestResult{{Name: "TestToken API_TOKEN=testsecret123", Status: "reported fail", Reported: true}}
	src.Commits = []state.Commit{{Hash: "abc1234", Subject: "commit API_TOKEN=commitsecret123"}}
	src.Summary = src.BuildSummary(now)
	fc := m.buildFollowUpContext(src)
	all := strings.Join([]string{
		fc.SourceRunID, fc.SourceStatus, fc.OriginalIntent, fc.ApprovedPrompt,
		strings.Join(fc.Evidence, "|"), strings.Join(fc.Completed, "|"),
		strings.Join(fc.Remaining, "|"), strings.Join(fc.Failed, "|"), strings.Join(fc.Blocked, "|"),
	}, "|")
	for _, secret := range []string{"errsecret123", "pathsecret123", "testsecret123", "commitsecret123"} {
		if strings.Contains(all, secret) {
			t.Errorf("follow-up context leaked %q: %s", secret, all)
		}
	}
	if len(fc.Failed) == 0 || len(fc.Remaining) == 0 {
		t.Fatalf("failed target evidence missing: %+v", fc)
	}

	// Ordinary resume without a follow-up is labelled as a continuation, not
	// "Follow up of".
	resumed := m.svc.NewRun(now, true, "plain resume")
	resumed.ID = "run-plain-resume"
	resumed.Status = state.StatusCompleted
	resumed.Workspace = ws
	resumed.Planner = settings.PlannerDemo
	resumed.ExecutorModel = "demo/synthetic"
	resumed.ResumeOf = "run-parent"
	resumed.Continuation = "session"
	resumed.ResumedSession = true
	resumed.SessionID = "ses-plain"
	resumed.Brief = steerTestBrief()
	resumed.Prompt = "# resume"
	resumed.PromptHash = event.Hash(resumed.Prompt)
	resumed.Summary = resumed.BuildSummary(now)
	m.run = resumed
	m.mode = ModeRunning
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	view := plainView(m)
	if strings.Contains(view, "Follow up of ") {
		t.Fatalf("ordinary resume mislabelled as follow-up:\n%s", view)
	}
	if !strings.Contains(view, "Continuation of run-parent") {
		t.Fatalf("ordinary resume continuation label missing:\n%s", view)
	}
	// Approved-prompt inspect uses the same honest label.
	promptView := stripANSIForTest(m.viewSteerPrompt(resumed, resumed.Prompt, 90))
	if strings.Contains(promptView, "Follow up of ") || !strings.Contains(promptView, "Continuation of run-parent") {
		t.Fatalf("prompt inspect mislabelled ordinary resume:\n%s", promptView)
	}
}

func TestFollowUpCancelRestoresContextWhileAnotherRunActive(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	// A different live run owns the active operator context.
	active := followUpSourceRun(t, m, ws, "run-active-other")
	active.Status = state.StatusRunning
	active.Task = "active live task"
	m.running = true
	m.activeRun = active
	m.task = "active live task"
	m.planner = settings.PlannerDemo
	m.model = "demo/synthetic"
	m.agent = "main"

	historical := followUpSourceRun(t, m, ws, "run-historical-target")
	historical.Task = "historical task intent"
	historical.Planner = settings.PlannerDemo
	historical.ExecutorModel = "demo/synthetic"
	historical.AgentName = "build"
	m.run = historical
	m.mode = ModeRunning
	sendAndPump(m, "u")
	if m.Mode() != ModeSteer {
		t.Fatalf("open historical follow-up mode=%s err=%q", m.Mode(), m.errMsg)
	}
	send(m, "adjust historical task")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("refine historical follow-up mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if m.task != "historical task intent" {
		t.Fatalf("follow-up refinement did not adopt target context: task=%q", m.task)
	}
	sendAndPump(m, "esc")
	if m.Mode() != ModeSteer {
		t.Fatalf("cancel to steer mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if m.task != "active live task" || m.agent != "main" || m.model != "demo/synthetic" || m.planner != settings.PlannerDemo {
		t.Fatalf("cancel leaked historical context: task=%q planner=%q model=%q agent=%q", m.task, m.planner, m.model, m.agent)
	}
	if !m.running || m.activeRun == nil || m.activeRun.ID != active.ID {
		t.Fatalf("active run state disturbed: running=%v active=%v", m.running, m.activeRun)
	}
	if m.steerTarget == nil || m.steerTarget.ID != historical.ID {
		t.Fatalf("follow-up target lost: %+v", m.steerTarget)
	}
}
