package tui

import (
	"context"
	"os"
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
)

func TestSteeringDemoFlowInspectDeltaApprovalResetAndPersistence(t *testing.T) {
	m, ws := newTestModel(t, true)
	m.svc.Trusted = true
	pump(m, m.Init())
	slash(m, "/hands-free")
	send(m, "Add a safe divide helper to the calculator")
	sendAndPump(m, "enter")
	old := m.Run()
	if old == nil || old.Status != state.StatusCompleted || old.Summary == nil {
		t.Fatalf("demo run did not complete: %+v", old)
	}
	oldID := old.ID
	oldApprovalHash := old.ApprovalHash
	oldPrompt := old.Prompt
	oldOutcome := old.Summary.Outcome
	if oldOutcome == "" || len(old.Summary.NextActions) == 0 || old.Summary.Usage == "" {
		t.Fatalf("original run summary missing persisted outcome fields: %+v", old.Summary)
	}
	if _, err := m.svc.Store.LoadTranscript(oldID); err == nil {
		t.Fatal("transcript stored while privacy transcript opt-in was off")
	}

	// u from the run screen opens steering. The approved prompt is inspected
	// read-only, with a visible fresh-continuation explanation and reset note.
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	sendAndPump(m, "u")
	if m.Mode() != ModeSteer {
		t.Fatalf("u from run mode=%s err=%q", m.Mode(), m.errMsg)
	}
	view := plainView(m)
	for _, want := range []string{"Follow up ·", "Verified work", "Continuation plan", "Fresh continuation", "Approval reset", "Follow up: describe", "Approved prompt", "Next actions"} {
		if !strings.Contains(view, want) {
			t.Errorf("steer view missing %q:\n%s", want, view)
		}
	}
	sendAndPump(m, "ctrl+p")
	promptView := plainView(m)
	if !strings.Contains(promptView, "Approved prompt") || !strings.Contains(promptView, "pgup/pgdn scroll") {
		t.Fatalf("prompt inspect missing headings/hints:\n%s", promptView)
	}
	if !strings.Contains(promptView, strings.Split(oldPrompt, "\n")[0]) {
		t.Fatalf("prompt inspect missing approved prompt text:\n%s", promptView)
	}
	if m.Mode() != ModeSteer {
		t.Fatalf("prompt inspect changed mode=%s", m.Mode())
	}
	sendAndPump(m, "esc")
	if m.Mode() != ModeSteer {
		t.Fatalf("esc from prompt inspect mode=%s want steer", m.Mode())
	}

	follow := "Focus on divide-by-zero edge cases API_TOKEN=supersecret123"
	send(m, follow)
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("steer submit mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	if m.pendingResume == nil || m.pendingResume.ID != oldID {
		t.Fatalf("pending resume missing source: %+v", m.pendingResume)
	}
	if strings.Contains(m.steerFollowUp, "supersecret123") || !strings.Contains(m.steerFollowUp, "[REDACTED]") {
		t.Fatalf("follow-up secret not redacted: %q", m.steerFollowUp)
	}
	if m.continuationMode != "fresh" {
		t.Fatalf("demo continuation mode=%q want fresh", m.continuationMode)
	}
	if !strings.HasPrefix(m.prompt, "Start a fresh continuation") || !strings.Contains(m.prompt, "Focus on divide") {
		t.Fatalf("continuation prompt mismatch: %q", m.prompt)
	}
	if strings.Contains(m.prompt, "supersecret123") {
		t.Fatalf("secret leaked into prompt: %q", m.prompt)
	}
	bview := plainView(m)
	for _, want := range []string{"Follow up of " + oldID, "Original follow-up:", "Approval reset", "Changes vs approved source prompt", "fresh continuation", "[REDACTED]"} {
		if !strings.Contains(bview, want) {
			t.Errorf("brief view missing %q:\n%s", want, bview)
		}
	}
	if strings.Contains(bview, "supersecret123") {
		t.Fatalf("secret displayed in brief view:\n%s", bview)
	}
	// Approval is still a separate explicit step: press a to review the
	// refined exact prompt, hash binding, and launch metadata.
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("brief approve mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	if m.approvalHash == "" || m.approvalHash == oldApprovalHash || m.approvalHash != m.approvalFingerprint() {
		t.Fatalf("approval did not reset/new-bind: old=%q new=%q fingerprint=%q", oldApprovalHash, m.approvalHash, m.approvalFingerprint())
	}
	aview := plainView(m)
	for _, want := range []string{"Follow up " + oldID, "Follow-up:", "Approval reset", "Prompt delta", "fresh continuation", "[REDACTED]"} {
		if !strings.Contains(aview, want) {
			t.Errorf("approval view missing %q:\n%s", want, aview)
		}
	}
	if strings.Contains(aview, "supersecret123") {
		t.Fatalf("secret displayed in approval view:\n%s", aview)
	}

	// The original run is preserved untouched before and after continuation.
	loadedOld, err := m.svc.Store.LoadRun(oldID)
	if err != nil {
		t.Fatal(err)
	}
	if loadedOld.Status != state.StatusCompleted || loadedOld.Prompt != oldPrompt || loadedOld.ApprovalHash != oldApprovalHash || loadedOld.Summary == nil || loadedOld.Summary.Outcome != oldOutcome {
		t.Fatalf("original run mutated by steering preparation: %+v", loadedOld)
	}

	// Enable transcript opt-in for the continuation only. Check the started
	// run before pumping completion so the fresh launch carries no old session.
	m.svc.Settings.Privacy.Transcripts = true
	cmd := send(m, "enter")
	cont := m.Run()
	if cont == nil || cont.ID == oldID {
		t.Fatalf("continuation did not start a new run: %+v", cont)
	}
	if cont.ResumeOf != oldID || cont.Continuation != "fresh" || cont.ResumedSession || cont.SessionID != "" {
		t.Fatalf("continuation provenance wrong: resumeOf=%q mode=%q resumed=%v session=%q", cont.ResumeOf, cont.Continuation, cont.ResumedSession, cont.SessionID)
	}
	pump(m, cmd)
	if strings.Contains(cont.FollowUp, "supersecret123") || !strings.Contains(cont.FollowUp, "[REDACTED]") {
		t.Fatalf("persisted follow-up not redacted: %q", cont.FollowUp)
	}
	if cont.Status != state.StatusCompleted {
		t.Fatalf("continuation status=%s err=%q", cont.Status, cont.Error)
	}
	if cont.Summary == nil || cont.Summary.Outcome == "" || len(cont.Summary.NextActions) == 0 || cont.Summary.Usage == "" {
		t.Fatalf("continuation summary missing outcome/next actions/usage: %+v", cont.Summary)
	}
	if m.steerFollowUp != "" || m.continuationMode != "" || m.steerTarget != nil || m.pendingResume != nil {
		t.Fatalf("steering state leaked after launch: follow=%q mode=%q target=%v pending=%v", m.steerFollowUp, m.continuationMode, m.steerTarget, m.pendingResume)
	}
	savedCont, err := m.svc.Store.LoadRun(cont.ID)
	if err != nil {
		t.Fatal(err)
	}
	if savedCont.ResumeOf != oldID || savedCont.Continuation != "fresh" || !strings.Contains(savedCont.FollowUp, "[REDACTED]") {
		t.Fatalf("saved continuation missing steering provenance: %+v", savedCont)
	}
	if savedCont.Summary == nil || savedCont.Summary.Outcome == "" || len(savedCont.Summary.NextActions) == 0 || savedCont.Summary.Usage == "" {
		t.Fatalf("saved summary missing persisted outcome: %+v", savedCont.Summary)
	}
	// The synthetic demo evolves tasks, surfaces nested verifier work and a
	// resolved approval blocker, and runs a distinct follow-up script that
	// preserves prior work.
	if got := old.Agents[old.RootAgentID].Task; !strings.Contains(got, "verify recovery") {
		t.Fatalf("demo root task did not evolve: %q", got)
	}
	if len(cont.Agents) < 2 || len(cont.Tests) == 0 || !strings.Contains(cont.Tests[0].Status, "pass") {
		t.Fatalf("demo follow-up nested verification missing: agents=%d tests=%+v", len(cont.Agents), cont.Tests)
	}
	sawFollowUp := false
	for _, e := range cont.Events {
		if strings.Contains(e.Text, "demo follow-up") {
			sawFollowUp = true
			break
		}
	}
	if !sawFollowUp || len(cont.Events) < 10 || len(cont.Steps) < 2 {
		t.Fatalf("demo follow-up script not observed: events=%d steps=%d", len(cont.Events), len(cont.Steps))
	}
	tr, err := m.svc.Store.LoadTranscript(cont.ID)
	if err != nil {
		t.Fatalf("opted-in continuation transcript missing: %v", err)
	}
	if !strings.Contains(string(tr), "Focus on divide") || strings.Contains(string(tr), "supersecret123") {
		t.Fatalf("transcript not sanitized or missing follow-up: %s", tr)
	}
	loadedOldAgain, err := m.svc.Store.LoadRun(oldID)
	if err != nil {
		t.Fatal(err)
	}
	if loadedOldAgain.Status != state.StatusCompleted || loadedOldAgain.Prompt != oldPrompt || loadedOldAgain.Summary == nil || loadedOldAgain.Summary.Outcome != oldOutcome {
		t.Fatalf("original run changed after continuation: %+v", loadedOldAgain)
	}
	runs, err := m.svc.Store.ListRuns()
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("expected exactly original+continuation runs, got %d", len(runs))
	}
	_ = ws
}

func TestSteeringLiveStopWaitBarrierAndNoDuplicateContinuation(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	now := time.Now().UTC()
	old := m.svc.NewRun(now.Add(-time.Minute), true, "live steering task")
	old.Status = state.StatusRunning
	old.Workspace = ws
	old.Planner = settings.PlannerDemo
	old.ExecutorModel = "demo/synthetic"
	old.ApprovalHash = strings.Repeat("b", 64)
	old.Prompt = "# Live\n\nOriginal approved prompt."
	old.PromptHash = event.Hash(old.Prompt)
	old.RootAgentID = "executor:main"
	old.EnsureAgent(state.Agent{ID: old.RootAgentID, Name: "main", Role: "executor", Status: state.AgentActive, StartedAt: now}, now)
	if err := m.svc.SaveRun(old, nil); err != nil {
		t.Fatal(err)
	}
	m.run = old
	m.activeRun = old
	m.running = true
	m.mode = ModeRunning
	m.workspace = ws
	m.planner = settings.PlannerDemo
	m.model = "demo/synthetic"
	m.steerComposer.SetWidth(max(8, m.w-2))
	cancelCalls := 0
	m.cancelRun = func() { cancelCalls++ }

	sendAndPump(m, "u")
	if m.Mode() != ModeSteer {
		t.Fatalf("u on live run mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if !strings.Contains(plainView(m), "Live injection unsupported") {
		t.Fatalf("live steer screen missing injection note:\n%s", plainView(m))
	}
	send(m, "change direction: handle zero divisor explicitly")
	sendAndPump(m, "enter")
	if cancelCalls != 1 {
		t.Fatalf("cancel calls=%d want 1", cancelCalls)
	}
	if m.steerWaitRunID != old.ID || !m.running {
		t.Fatalf("stop barrier not active: wait=%q running=%v", m.steerWaitRunID, m.running)
	}
	if m.pendingResume != nil || m.Mode() != ModeSteer {
		t.Fatalf("revision happened before termination: pending=%v mode=%s", m.pendingResume, m.Mode())
	}
	if !strings.Contains(plainView(m), "waiting") {
		t.Fatalf("waiting state not visible:\n%s", plainView(m))
	}
	// Repeated enter while the process/finalization is still live must not
	// launch or build a second continuation.
	sendAndPump(m, "enter")
	if cancelCalls != 1 || m.pendingResume != nil || m.Mode() != ModeSteer {
		t.Fatalf("duplicate enter launched early: cancel=%d pending=%v mode=%s", cancelCalls, m.pendingResume, m.Mode())
	}
	if runs, _ := m.svc.Store.ListRuns(); len(runs) != 1 {
		t.Fatalf("duplicate run created while waiting: %d", len(runs))
	}
	// Leaving and reopening steer for the same target preserves the waiting
	// barrier and the follow-up draft.
	sendAndPump(m, "esc")
	if m.Mode() != ModeRunning {
		t.Fatalf("esc waiting steer mode=%s", m.Mode())
	}
	sendAndPump(m, "u")
	if m.Mode() != ModeSteer || m.steerWaitRunID != old.ID {
		t.Fatalf("reopen steer mode=%s wait=%q", m.Mode(), m.steerWaitRunID)
	}
	if got := m.steerComposer.Value(); got != "change direction: handle zero divisor explicitly" {
		t.Fatalf("steer draft lost on reopen: %q", got)
	}

	// Simulate process cancellation completing finalization off-UI.
	m.pendingResult = &executor.RunResult{Cancelled: true}
	m.eventsClosed = true
	cmd := m.maybeFinalizeRun()
	if cmd == nil {
		t.Fatal("finalize command missing")
	}
	pump(m, cmd)
	if m.running || m.finalizing || m.finalizingRun != nil {
		t.Fatalf("run still live after finalization: running=%v finalizing=%v", m.running, m.finalizing)
	}
	if m.steerWaitRunID != "" {
		t.Fatalf("wait marker not cleared: %q", m.steerWaitRunID)
	}
	if m.steerTarget == nil || m.steerTarget.ID != old.ID || m.steerTarget.Status != state.StatusCancelled {
		t.Fatalf("steer target not finalized: %+v", m.steerTarget)
	}
	if m.steerTarget.Summary == nil || m.steerTarget.Summary.Outcome == "" || len(m.steerTarget.Summary.NextActions) == 0 || m.steerTarget.Summary.Usage == "" {
		t.Fatalf("cancelled finalization missing concise outcome: %+v", m.steerTarget.Summary)
	}
	if !strings.Contains(m.steerTarget.Summary.Outcome, "cancelled") {
		t.Fatalf("cancelled outcome not explicit: %q", m.steerTarget.Summary.Outcome)
	}
	if m.Mode() != ModeSteer {
		t.Fatalf("finalization left steer mode=%s", m.Mode())
	}
	view := plainView(m)
	if !strings.Contains(view, "cancelled") || !strings.Contains(view, "Next actions") {
		t.Fatalf("steer view after stop missing verified outcome:\n%s", view)
	}
	loaded, err := m.svc.Store.LoadRun(old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != state.StatusCancelled || loaded.Summary == nil || loaded.Summary.Outcome == "" || len(loaded.Summary.NextActions) == 0 || loaded.Summary.Usage == "" {
		t.Fatalf("cancelled summary not persisted: %+v", loaded)
	}

	// Only after termination does enter refine the continuation into an
	// editable brief; approval is still an explicit press of a.
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("continue after stop mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if m.pendingResume == nil || m.pendingResume.ID != old.ID {
		t.Fatalf("pending source missing: %+v", m.pendingResume)
	}
	if m.continuationMode != "fresh" || !strings.HasPrefix(m.prompt, "Start a fresh continuation") {
		t.Fatalf("fresh continuation not explicit: mode=%q prompt=%q", m.continuationMode, m.prompt)
	}
	if runs, _ := m.svc.Store.ListRuns(); len(runs) != 1 {
		t.Fatalf("continuation launched before approval: %d runs", len(runs))
	}
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("continue brief approval mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if m.approvalHash == "" || m.approvalHash == old.ApprovalHash || m.approvalHash != m.approvalFingerprint() {
		t.Fatalf("approval not reset: old=%q new=%q fingerprint=%q", old.ApprovalHash, m.approvalHash, m.approvalFingerprint())
	}
	sendAndPump(m, "enter")
	cont := m.Run()
	if cont == nil || cont.ID == old.ID || cont.ResumeOf != old.ID {
		t.Fatalf("continuation run wrong: %+v", cont)
	}
	if runs, _ := m.svc.Store.ListRuns(); len(runs) != 2 {
		t.Fatalf("expected original+continuation runs, got %d", len(runs))
	}
	kept, err := m.svc.Store.LoadRun(old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if kept.Status != state.StatusCancelled || kept.Prompt != old.Prompt || kept.Summary == nil || !strings.Contains(kept.Summary.Outcome, "cancelled") {
		t.Fatalf("original cancelled run not preserved: %+v", kept)
	}
}

func TestSteeringSessionCompatibilityAndFreshFallback(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	now := time.Now().UTC()
	old := m.svc.NewRun(now.Add(-2*time.Minute), false, "steer a recorded session")
	old.Status = state.StatusCancelled
	old.Workspace = ws
	old.Planner = settings.PlannerDemo
	old.ExecutorModel = "provider-a/model-a"
	old.SessionID = "ses-compatible-1"
	old.ApprovalHash = strings.Repeat("c", 64)
	old.Prompt = "# Approved brief\n\nImplement safe divide."
	old.PromptHash = event.Hash(old.Prompt)
	b := steerTestBrief()
	old.Brief = b
	if err := m.svc.SaveRun(old, nil); err != nil {
		t.Fatal(err)
	}
	m.run = old
	m.mode = ModeRunning

	// Direct compatibility table: only a terminal run with same workspace and
	// model plus a recorded session may resume; every fallback has a reason.
	checks := []struct {
		name       string
		mutate     func(*state.Run)
		workspace  string
		model      string
		wantResume bool
		wantReason string
	}{
		{"compatible", func(r *state.Run) {}, ws, "provider-a/model-a", true, "same workspace and model"},
		{"missing session", func(r *state.Run) { r.SessionID = "" }, ws, "provider-a/model-a", false, "recorded no OpenCode session"},
		{"invalid session arg", func(r *state.Run) { r.SessionID = "--flag" }, ws, "provider-a/model-a", false, "not a valid OpenCode session"},
		{"workspace changed", func(r *state.Run) {}, filepath.Join(ws, "other"), "provider-a/model-a", false, "workspace changed"},
		{"model changed", func(r *state.Run) {}, ws, "other/model", false, "model changed"},
		{"no recorded model", func(r *state.Run) { r.ExecutorModel = "" }, ws, "provider-a/model-a", false, "recorded no executor model"},
		{"demo synthetic", func(r *state.Run) { r.Demo = true; r.SessionID = "ses-demo" }, ws, "provider-a/model-a", false, "offline demo run"},
		{"still running", func(r *state.Run) { r.Status = state.StatusRunning }, ws, "provider-a/model-a", false, "did not reach a terminal state"},
	}
	for _, tc := range checks {
		cp := *old
		tc.mutate(&cp)
		// Ensure an otherwise-compatible workspace path exists for the check.
		wsp := ws
		if tc.workspace != ws {
			// A non-existent or distinct directory yields the same visible
			// workspace-changed explanation; the path string must differ.
			wsp = tc.workspace
		}
		resume, reason := m.steeringCompatibilityFor(&cp, wsp, tc.model)
		if resume != tc.wantResume || !strings.Contains(reason, tc.wantReason) {
			t.Errorf("%s: resume=%v reason=%q want %v/%q", tc.name, resume, reason, tc.wantResume, tc.wantReason)
		}
	}

	// Integration: compatible source shows session resume, approval reset, and
	// new binding including the follow-up.
	sendAndPump(m, "u")
	if m.Mode() != ModeSteer {
		t.Fatalf("open steer mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if !strings.Contains(plainView(m), "Session resume") || !strings.Contains(plainView(m), "ses-compatible-1") {
		t.Fatalf("compatible resume not visible:\n%s", plainView(m))
	}
	send(m, "add table-driven validation")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("steer submit mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if m.continuationMode != "session" {
		t.Fatalf("continuation mode=%q want session", m.continuationMode)
	}
	if !strings.HasPrefix(m.prompt, "Continue the approved brief from where the previous run stopped") || !strings.Contains(m.prompt, "add table-driven validation") {
		t.Fatalf("session resume prompt mismatch: %q", m.prompt)
	}
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("brief approve mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if plain := plainView(m); !strings.Contains(plain, "resume session ses-compatible-1") || !strings.Contains(plain, "Approval reset") {
		t.Fatalf("approval missing session/reset metadata:\n%s", plain)
	}
	if m.approvalHash == "" || m.approvalHash == old.ApprovalHash || m.approvalHash != m.approvalFingerprint() {
		t.Fatalf("approval hash not rebound: old=%q new=%q fp=%q", old.ApprovalHash, m.approvalHash, m.approvalFingerprint())
	}

	// Changing the destination model in approval invalidates consent and turns
	// this into an explicit fresh continuation with a visible reason.
	m.models = []executor.Model{{ID: "other/model", Provider: "other", Name: "model"}}
	m.modelIdx = 0
	m.pickerReturn = ModeApproval
	if _, _ = m.chooseModel(m.models); m.Mode() != ModeApproval {
		t.Fatalf("choose model mode=%s", m.Mode())
	}
	if m.continuationMode != "fresh" || !strings.Contains(m.continuationReason, "model changed") {
		t.Fatalf("model change did not fall back: mode=%q reason=%q", m.continuationMode, m.continuationReason)
	}
	if !strings.HasPrefix(m.prompt, "Start a fresh continuation") || !strings.Contains(m.prompt, "model changed") {
		t.Fatalf("fresh prompt missing reason: %q", m.prompt)
	}
	if plain := plainView(m); !strings.Contains(plain, "fresh continuation") {
		t.Fatalf("fresh approval metadata missing:\n%s", plain)
	}
	if !m.approvalDirty {
		t.Fatal("model change did not invalidate prior approval")
	}
	if plain := plainView(m); !strings.Contains(plain, "Changed since last review") || !strings.Contains(plain, "fresh continuation") {
		t.Fatalf("fresh fallback warning not shown:\n%s", plain)
	}
	// Approve the fresh continuation: it must not pass the old session id.
	cmd := send(m, "enter")
	cont := m.Run()
	if cont == nil || cont.ID == old.ID || cont.ResumeOf != old.ID {
		t.Fatalf("fresh continuation not new run: %+v", cont)
	}
	if cont.Continuation != "fresh" || cont.SessionID != "" || cont.ResumedSession {
		t.Fatalf("fresh continuation reused session: mode=%q session=%q resumed=%v", cont.Continuation, cont.SessionID, cont.ResumedSession)
	}
	// The original session run must remain untouched even after model choice
	// and new-run creation.
	keptBefore, err := m.svc.Store.LoadRun(old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if keptBefore.Status != state.StatusCancelled || keptBefore.SessionID != "ses-compatible-1" || keptBefore.ExecutorModel != "provider-a/model-a" || keptBefore.Prompt != old.Prompt {
		t.Fatalf("original session run mutated before continuation completed: %+v", keptBefore)
	}
	pump(m, cmd)
	if cont.SessionID == "ses-compatible-1" || cont.ResumedSession {
		t.Fatalf("fresh continuation finalization reused old session: session=%q resumed=%v", cont.SessionID, cont.ResumedSession)
	}
	if !strings.Contains(cont.Prompt, "model changed") || strings.Contains(cont.Prompt, "resume") && strings.Contains(cont.Prompt, "ses-compatible-1") {
		t.Fatalf("fresh prompt contains stale session/compat detail: %q", cont.Prompt)
	}
	kept, err := m.svc.Store.LoadRun(old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if kept.Status != state.StatusCancelled || kept.SessionID != "ses-compatible-1" || kept.Prompt != old.Prompt {
		t.Fatalf("original session run not preserved: %+v", kept)
	}
}

func steerTestBrief() *brief.Brief {
	b := &brief.Brief{
		Title:              "Safe divide",
		Objective:          "Implement safe divide helper",
		Steps:              []string{"Inspect calculator", "Add divide", "Run tests"},
		AcceptanceCriteria: []string{"Divide handles zero"},
	}
	b.Normalize()
	return b
}

func TestSteeringGeometryPromptInspectScrollAndBack(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	now := time.Now().UTC()
	old := m.svc.NewRun(now.Add(-time.Minute), true, "geometry steering task")
	old.Status = state.StatusCompleted
	old.Workspace = ws
	old.Planner = settings.PlannerDemo
	old.ExecutorModel = "demo/synthetic"
	old.Prompt = "# Approved\n\n" + strings.Repeat("Detailed approved instruction line.\n", 12)
	old.PromptHash = event.Hash(old.Prompt)
	old.Brief = steerTestBrief()
	old.Summary = old.BuildSummary(now)
	if err := m.svc.SaveRun(old, nil); err != nil {
		t.Fatal(err)
	}
	m.run = old
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	found := false
	for _, it := range paletteItems {
		if it.ID == "steer" && it.Name == "/steer" {
			found = true
		}
	}
	if !found {
		t.Fatal("palette missing /steer command")
	}
	slash(m, "/steer")
	if m.Mode() != ModeSteer {
		t.Fatalf("/steer mode=%s err=%q", m.Mode(), m.errMsg)
	}
	send(m, "review edge cases")
	for _, sz := range interfaceSizes {
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		assertFrameBounds(t, m)
		view := plainView(m)
		if !strings.Contains(view, "Follow up ·") {
			t.Errorf("steer %dx%d missing title:\n%s", sz[0], sz[1], view)
		}
		sendAndPump(m, "ctrl+p")
		assertFrameBounds(t, m)
		if m.steerShowPrompt && !strings.Contains(plainView(m), "Approved prompt") {
			t.Errorf("prompt inspect %dx%d missing heading:\n%s", sz[0], sz[1], plainView(m))
		}
		sendAndPump(m, "esc")
		if m.Mode() != ModeSteer {
			t.Fatalf("esc prompt inspect %dx%d mode=%s", sz[0], sz[1], m.Mode())
		}
	}
	// Wheel and keyboard page scrolling stay within bounds in steer mode.
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.steerScroll = 0
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if m.steerScroll <= 0 {
		t.Fatalf("wheel down did not scroll steer: %d", m.steerScroll)
	}
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress})
	sendAndPump(m, "pgdown")
	if m.steerScroll < 0 {
		t.Fatalf("negative steer scroll: %d", m.steerScroll)
	}
	assertFrameBounds(t, m)
	// Back returns to the originating screen.
	sendAndPump(m, "esc")
	if m.Mode() != ModeRunning {
		t.Fatalf("esc steer mode=%s want running", m.Mode())
	}
}

func TestSteeringOutcomePersistedOnFailureAndSanitized(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	run := m.svc.NewRun(time.Now().UTC(), true, "failing steered task")
	run.Status = state.StatusRunning
	run.Workspace = ws
	run.Prompt = "prompt API_TOKEN=promptsecret123"
	run.PromptHash = event.Hash(run.Prompt)
	run.FollowUp = "follow-up with API_TOKEN=followsecret123"
	run.Continuation = "fresh"
	run.ContinuationReason = "workspace changed API_TOKEN=reasonsecret123"
	run.ChangedFiles = []state.FileChange{
		{Path: "a.go", Status: "modified", Verified: true},
		{Path: "b.go", Status: "modified", Verified: true},
	}
	run.Tests = []state.TestResult{
		{Name: "TestA", Status: "reported pass", Reported: true},
		{Name: "TestB", Status: "reported fail", Reported: true},
	}
	run.Usage = event.Usage{InputTokens: event.Int64(100), OutputTokens: event.Int64(20), CostUSD: event.Float64(0.01), Source: "test"}
	m.svc.FinalizeRunFrom(context.Background(), run, executor.RunResult{Error: "tool crashed", ExitCode: 1}, git.Snapshot{})
	if run.Status != state.StatusFailed {
		t.Fatalf("status=%s want failed", run.Status)
	}
	if run.Summary == nil || run.Summary.Outcome == "" || len(run.Summary.NextActions) == 0 || run.Summary.Usage == "" {
		t.Fatalf("failed summary missing persisted outcome: %+v", run.Summary)
	}
	if !strings.Contains(run.Summary.Outcome, "failed") || !strings.Contains(run.Summary.Outcome, "tokens 120") || !strings.Contains(run.Summary.Outcome, "next:") {
		t.Fatalf("failed outcome incomplete: %q", run.Summary.Outcome)
	}
	if err := m.svc.SaveRun(run, nil); err != nil {
		t.Fatal(err)
	}
	saved, err := m.svc.Store.LoadRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Summary == nil || saved.Summary.Outcome == "" || len(saved.Summary.NextActions) == 0 || saved.Summary.Usage == "" {
		t.Fatalf("saved failed summary missing outcome: %+v", saved.Summary)
	}
	if strings.Contains(saved.FollowUp, "followsecret123") || !strings.Contains(saved.FollowUp, "[REDACTED]") {
		t.Fatalf("follow-up not sanitized: %q", saved.FollowUp)
	}
	if strings.Contains(saved.ContinuationReason, "reasonsecret123") || !strings.Contains(saved.ContinuationReason, "[REDACTED]") {
		t.Fatalf("continuation reason not sanitized: %q", saved.ContinuationReason)
	}
	if strings.Contains(saved.Prompt, "promptsecret123") {
		t.Fatalf("prompt secret not sanitized: %q", saved.Prompt)
	}
	if saved.Summary.Outcome == "" || strings.Contains(saved.Summary.Outcome, "followsecret123") {
		t.Fatalf("summary not sanitized: %+v", saved.Summary)
	}
	// Force summary sanitization checks with secrets injected into persisted fields.
	run.Summary.Headline = "headline API_TOKEN=headlinesecret123"
	run.Summary.Outcome = "outcome API_TOKEN=outcomesecret123"
	run.Summary.NextActions = []string{"next API_TOKEN=nextsecret123"}
	run.Summary.Evidence = []string{"evidence API_TOKEN=evidence secret123"}
	if err := m.svc.SaveRun(run, nil); err != nil {
		t.Fatal(err)
	}
	saved2, err := m.svc.Store.LoadRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"headlinesecret123", "outcomesecret123", "nextsecret123", "evidence secret123"} {
		if strings.Contains(saved2.Summary.Headline+saved2.Summary.Outcome+strings.Join(saved2.Summary.NextActions, " ")+strings.Join(saved2.Summary.Evidence, " "), secret) {
			t.Fatalf("summary field leaked secret %q: %+v", secret, saved2.Summary)
		}
	}
}

func intPtr(v int) *int           { return &v }
func floatPtr(v float64) *float64 { return &v }

func TestSteeringInspectReadOnlyEntryPointsVisibilityAndEmptyStop(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	now := time.Now().UTC()
	old := m.svc.NewRun(now.Add(-time.Minute), true, "inspect steering task")
	old.Status = state.StatusCompleted
	old.Workspace = ws
	old.Planner = settings.PlannerDemo
	old.ExecutorModel = "demo/synthetic"
	old.Prompt = "# Approved\n\nExact approved prompt line."
	old.PromptHash = event.Hash(old.Prompt)
	old.Brief = steerTestBrief()
	old.Summary = &state.RunSummary{Headline: "legacy summary"}
	if err := m.svc.SaveRun(old, nil); err != nil {
		t.Fatal(err)
	}
	m.run = old
	m.activeRun = nil
	m.running = false
	m.mode = ModeRunning
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	sendAndPump(m, "u")
	if m.Mode() != ModeSteer {
		t.Fatalf("u mode=%s", m.Mode())
	}
	// Composer is visible at 64x20 together with the title.
	view64 := plainView(m)
	if !strings.Contains(view64, "Follow up ·") || !strings.Contains(view64, "Follow up: describe") || !strings.Contains(view64, "▸") {
		t.Fatalf("64x20 steer missing title/composer:\n%s", view64)
	}
	// Legacy summaries are rebuilt and persisted with outcome/next actions.
	loaded, err := m.svc.Store.LoadRun(old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Summary == nil || loaded.Summary.Outcome == "" || len(loaded.Summary.NextActions) == 0 {
		t.Fatalf("legacy summary not persisted on steer: %+v", loaded.Summary)
	}
	// Prompt inspect is read-only: typing and enter do not edit/submit hidden draft.
	sendAndPump(m, "ctrl+p")
	if !m.steerShowPrompt {
		t.Fatal("ctrl+p did not open prompt inspect")
	}
	before := m.steerComposer.Value()
	sendAndPump(m, "typed")
	sendAndPump(m, "enter")
	if m.steerComposer.Value() != before || m.Mode() != ModeSteer || !m.steerShowPrompt || m.pendingResume != nil {
		t.Fatalf("inspect mutated draft/submitted: before=%q after=%q mode=%s show=%v pending=%v err=%q", before, m.steerComposer.Value(), m.Mode(), m.steerShowPrompt, m.pendingResume, m.errMsg)
	}
	// Closing inspect restores input; summary entry point returns to summary.
	sendAndPump(m, "esc")
	sendAndPump(m, "esc")
	if m.Mode() != ModeRunning {
		t.Fatalf("steer back mode=%s", m.Mode())
	}
	sendAndPump(m, "s")
	if m.Mode() != ModeSummary {
		t.Fatalf("summary mode=%s", m.Mode())
	}
	sendAndPump(m, "u")
	if m.Mode() != ModeSteer || m.steerReturn != ModeSummary {
		t.Fatalf("summary u mode=%s return=%s", m.Mode(), m.steerReturn)
	}
	sendAndPump(m, "esc")
	if m.Mode() != ModeSummary {
		t.Fatalf("esc from summary steer mode=%s", m.Mode())
	}

	// Live stop works with an empty draft: enter stops/waits first.
	live := m.svc.NewRun(now.Add(-30*time.Second), true, "live empty draft")
	live.Status = state.StatusRunning
	live.Workspace = ws
	live.Prompt = "live prompt"
	live.PromptHash = event.Hash(live.Prompt)
	m.run = live
	m.activeRun = live
	m.running = true
	m.eventsClosed = false
	m.pendingResult = nil
	m.mode = ModeRunning
	cancelled := 0
	m.cancelRun = func() { cancelled++ }
	sendAndPump(m, "u")
	if m.Mode() != ModeSteer {
		t.Fatalf("live open mode=%s", m.Mode())
	}
	if strings.TrimSpace(m.steerComposer.Value()) != "" {
		t.Fatalf("unexpected draft %q", m.steerComposer.Value())
	}
	sendAndPump(m, "enter")
	if cancelled != 1 || m.steerWaitRunID != live.ID || m.pendingResume != nil || m.Mode() != ModeSteer {
		t.Fatalf("empty live stop: cancel=%d wait=%q pending=%v mode=%s err=%q", cancelled, m.steerWaitRunID, m.pendingResume, m.Mode(), m.errMsg)
	}
}

func TestSteeringExecDoneBarrierWaitsForFinalizeBeforeRevising(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	now := time.Now().UTC()
	old := m.svc.NewRun(now.Add(-time.Minute), true, "exec done barrier")
	old.Status = state.StatusRunning
	old.Workspace = ws
	old.Planner = settings.PlannerDemo
	old.ExecutorModel = "demo/synthetic"
	old.ApprovalHash = strings.Repeat("d", 64)
	old.Prompt = "# Live\n\nWait for finalization."
	old.PromptHash = event.Hash(old.Prompt)
	if err := m.svc.SaveRun(old, nil); err != nil {
		t.Fatal(err)
	}
	m.run = old
	m.activeRun = old
	m.running = true
	m.eventsClosed = false
	m.mode = ModeRunning
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	cancelled := 0
	m.cancelRun = func() { cancelled++ }

	sendAndPump(m, "u")
	send(m, "revise after stop")
	sendAndPump(m, "enter")
	if cancelled != 1 || m.steerWaitRunID != old.ID {
		t.Fatalf("stop not requested: cancel=%d wait=%q", cancelled, m.steerWaitRunID)
	}
	// execDone arrives before events close: process ended but finalization is
	// still pending. Enter must wait, not open approval or clear the barrier.
	m.Update(execDoneMsg{runID: old.ID, res: executor.RunResult{Cancelled: true}})
	if m.running || m.pendingResult == nil {
		t.Fatalf("setup execDone state failed: running=%v pending=%v", m.running, m.pendingResult)
	}
	sendAndPump(m, "enter")
	if m.pendingResume != nil || m.Mode() != ModeSteer || m.steerWaitRunID != old.ID {
		t.Fatalf("revision escaped before finalization: pending=%v mode=%s wait=%q err=%q", m.pendingResume, m.Mode(), m.steerWaitRunID, m.errMsg)
	}
	// Closing events triggers finalization; only finalizeDone releases barrier.
	_, finCmd := m.Update(execClosedMsg{runID: old.ID})
	if finCmd == nil {
		t.Fatal("finalize command missing")
	}
	pump(m, finCmd)
	if m.steerWaitRunID != "" || m.steerTarget == nil || m.steerTarget.Status != state.StatusCancelled {
		t.Fatalf("finalization did not release barrier: wait=%q target=%+v", m.steerWaitRunID, m.steerTarget)
	}
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief || m.pendingResume == nil || m.pendingResume.ID != old.ID {
		t.Fatalf("continuation brief not prepared after finalize: mode=%s err=%q pending=%v", m.Mode(), m.errMsg, m.pendingResume)
	}
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("continuation approval not prepared: mode=%s err=%q", m.Mode(), m.errMsg)
	}
}

func TestSteeringCrossWorkspacePreviewMatchesApprovalAndPreservesBrief(t *testing.T) {
	m, wsA := newTestModel(t, true)
	pump(m, m.Init())
	wsB := t.TempDir()
	if err := os.MkdirAll(filepath.Join(wsB, ".prompthelm"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings.ProjectPath(wsB), []byte(`{"version":1,"git_policy":"step"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if m.svc.Global.TrustedRepos == nil {
		m.svc.Global.TrustedRepos = map[string]bool{}
	}
	m.svc.Global.TrustedRepos[wsB] = true
	if err := m.svc.SaveGlobal(m.svc.Global); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	old := m.svc.NewRun(now.Add(-time.Minute), true, "cross workspace steer")
	old.Status = state.StatusCompleted
	old.Workspace = wsB
	old.Planner = settings.PlannerDemo
	old.ExecutorModel = "demo/synthetic"
	old.Prompt = "# Approved\n\nWorkspace B brief."
	old.PromptHash = event.Hash(old.Prompt)
	old.Brief = steerTestBrief()
	if err := m.svc.SaveRun(old, nil); err != nil {
		t.Fatal(err)
	}
	m.workspace = wsA
	m.run = old
	m.activeRun = nil
	m.running = false
	m.mode = ModeRunning
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	sendAndPump(m, "u")
	if m.Mode() != ModeSteer {
		t.Fatalf("open steer mode=%s err=%q", m.Mode(), m.errMsg)
	}
	follow := "finish workspace B with step policy"
	preview, _, _, _ := m.previewSteeringPrompt(old, follow)
	if !strings.Contains(preview, settings.GitPolicyStep) {
		t.Fatalf("preview did not use target workspace settings:\n%s", preview)
	}
	send(m, follow)
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("steer submit mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if m.prompt != preview {
		t.Fatalf("refined prompt differs from preview:\npreview=%q\nrefined=%q", preview, m.prompt)
	}
	if m.workspace != wsB || m.svc.Workspace != wsB {
		t.Fatalf("workspace not adopted: m=%q svc=%q want %q", m.workspace, m.svc.Workspace, wsB)
	}
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval || m.prompt != preview {
		t.Fatalf("approval mode=%s prompt differs from preview:\npreview=%q\napproved=%q", m.Mode(), preview, m.prompt)
	}
	// Saving the brief during steering must not overwrite the source run's
	// brief artifact.
	briefDir := filepath.Join(m.opt.Paths.DataDir, "briefs")
	if err := os.MkdirAll(briefDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sourceBrief := filepath.Join(briefDir, old.ID+".md")
	if err := os.WriteFile(sourceBrief, []byte("ORIGINAL BRIEF"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = m.saveBrief()
	kept, err := os.ReadFile(sourceBrief)
	if err != nil || string(kept) != "ORIGINAL BRIEF" {
		t.Fatalf("source brief overwritten: %q err=%v", kept, err)
	}
	contBrief, err := os.ReadFile(filepath.Join(briefDir, old.ID+"-follow-up.md"))
	if err != nil || string(contBrief) != m.prompt {
		t.Fatalf("continuation brief not saved separately: %q err=%v", contBrief, err)
	}
}
