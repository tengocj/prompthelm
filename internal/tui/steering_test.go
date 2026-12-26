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
	"github.com/prompthelm/prompthelm/internal/queue"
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
	for _, want := range []string{"Follow up ·", "View: simple", "Run outcome", "Fresh continuation", "Approval reset", "Follow up: describe", "Next actions"} {
		if !strings.Contains(view, want) {
			t.Errorf("simple steer view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Verified work") || strings.Contains(view, "Approved prompt") {
		t.Errorf("default steer view should stay concise:\n%s", view)
	}
	// The detailed technical view remains one clearly labeled toggle away.
	sendAndPump(m, "ctrl+d")
	if m.Mode() != ModeSteer {
		t.Fatalf("ctrl+d changed mode=%s", m.Mode())
	}
	dview := plainView(m)
	for _, want := range []string{"View: detailed technical", "Verified work", "Continuation plan", "Fresh continuation", "Approval reset", "Approved prompt", "Next actions"} {
		if !strings.Contains(dview, want) {
			t.Errorf("detailed steer view missing %q:\n%s", want, dview)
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

func TestSteeringLiveQueueWaitBarrierAndNoDuplicateContinuation(t *testing.T) {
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
	liveView := plainView(m)
	if !strings.Contains(liveView, "Active run is still running") || !strings.Contains(liveView, "continues unchanged") {
		t.Fatalf("live steer screen missing non-interrupting note:\n%s", liveView)
	}
	if !strings.Contains(liveView, "View: simple") || !strings.Contains(liveView, "Approval reset") {
		t.Fatalf("live simple steer view missing toggle/approval reset:\n%s", liveView)
	}
	send(m, "change direction: handle zero divisor explicitly")
	// Switching the follow-up view preserves the draft, target, and mode.
	sendAndPump(m, "ctrl+d")
	if m.Mode() != ModeSteer || m.steerComposer.Value() != "change direction: handle zero divisor explicitly" {
		t.Fatalf("view toggle lost draft/mode: mode=%s draft=%q", m.Mode(), m.steerComposer.Value())
	}
	if !strings.Contains(plainView(m), "Verified work") {
		t.Fatalf("detailed view missing verified work:\n%s", plainView(m))
	}
	sendAndPump(m, "ctrl+d")
	if m.steerComposer.Value() != "change direction: handle zero divisor explicitly" {
		t.Fatalf("toggle back lost draft: %q", m.steerComposer.Value())
	}
	// Leaving and reopening steer for the same target preserves the draft.
	sendAndPump(m, "esc")
	if m.Mode() != ModeRunning {
		t.Fatalf("esc steer mode=%s", m.Mode())
	}
	sendAndPump(m, "u")
	if m.Mode() != ModeSteer || m.steerTarget == nil || m.steerTarget.ID != old.ID {
		t.Fatalf("reopen steer mode=%s target=%+v", m.Mode(), m.steerTarget)
	}
	if got := m.steerComposer.Value(); got != "change direction: handle zero divisor explicitly" {
		t.Fatalf("steer draft lost on reopen: %q", got)
	}
	// Submitting while live queues without cancelling or altering the run.
	sendAndPump(m, "enter")
	if cancelCalls != 0 {
		t.Fatalf("live queue cancelled active run %d time(s)", cancelCalls)
	}
	if !m.running || m.activeRun == nil || m.activeRun.ID != old.ID || m.steerWaitRunID != "" {
		t.Fatalf("active run disturbed: running=%v active=%+v wait=%q", m.running, m.activeRun, m.steerWaitRunID)
	}
	if m.pendingResume != nil || m.Mode() != ModeSteer {
		t.Fatalf("revision happened before finalization: pending=%v mode=%s", m.pendingResume, m.Mode())
	}
	if m.qState == nil || len(m.qState.Items) != 1 {
		t.Fatalf("live follow-up queue=%+v err=%q", m.qState, m.qErr)
	}
	item := m.qState.Items[0]
	if item.Status != queue.StatusPending || item.Attempts != 0 || !m.qState.Armed || m.qState.ActiveItemID != "" {
		t.Fatalf("live follow-up not waiting/authorized: queue=%+v item=%+v", m.qState, item)
	}
	if strings.TrimSpace(m.steerComposer.Value()) != "" {
		t.Fatalf("queued draft not cleared: %q", m.steerComposer.Value())
	}
	queueView := plainView(m)
	if !strings.Contains(queueView, "Follow-ups:") || !strings.Contains(queueView, "1 waiting in order") || !strings.Contains(queueView, "authorized") {
		t.Fatalf("live queue confirmation/order missing:\n%s", queueView)
	}
	if !strings.Contains(queueView, "change direction: handle zero") {
		t.Fatalf("queued request snippet missing:\n%s", queueView)
	}
	// Repeated empty enter rejects without extra queue items or cancellation.
	sendAndPump(m, "enter")
	if cancelCalls != 0 || len(m.qState.Items) != 1 || !strings.Contains(m.errMsg, "Type a follow-up") {
		t.Fatalf("empty repeat submit changed state: cancel=%d items=%d err=%q", cancelCalls, len(m.qState.Items), m.errMsg)
	}
	if runs, _ := m.svc.Store.ListRuns(); len(runs) != 1 {
		t.Fatalf("extra run created while queueing: %d", len(runs))
	}

	// Authoritative finalization releases the queue: the first follow-up is
	// refined into an editable brief, and approval remains explicit.
	m.pendingResult = &executor.RunResult{ExitCode: 0, Completed: true}
	m.eventsClosed = true
	cmd := m.maybeFinalizeRun()
	if cmd == nil {
		t.Fatal("finalize command missing")
	}
	pump(m, cmd)
	if m.running || m.finalizing || m.finalizingRun != nil {
		t.Fatalf("run still live after finalization: running=%v finalizing=%v", m.running, m.finalizing)
	}
	completed, err := m.svc.Store.LoadRun(old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if completed.Status != state.StatusCompleted || completed.Prompt != old.Prompt || completed.PromptHash != event.Hash(old.Prompt) || completed.ApprovalHash != old.ApprovalHash {
		t.Fatalf("completed predecessor not preserved: %+v", completed)
	}
	if completed.Summary == nil || completed.Summary.Outcome == "" || len(completed.Summary.NextActions) == 0 || completed.Summary.Usage == "" {
		t.Fatalf("completed finalization missing concise outcome: %+v", completed.Summary)
	}
	if m.Mode() != ModeBrief {
		t.Fatalf("queued follow-up did not refine after finalization: mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	if m.pendingResume == nil || m.pendingResume.ID != old.ID {
		t.Fatalf("queued follow-up source missing: %+v", m.pendingResume)
	}
	if m.qClaim == nil || m.qClaim.ItemID != item.ID || m.qState.Items[0].Status != queue.StatusRunning {
		t.Fatalf("queued follow-up not claimed/starting: claim=%+v queue=%+v", m.qClaim, m.qState)
	}
	if m.running {
		t.Fatal("queued follow-up launched before explicit approval")
	}
	if runs, _ := m.svc.Store.ListRuns(); len(runs) != 1 {
		t.Fatalf("continuation launched before approval: %d runs", len(runs))
	}
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("continuation brief approval mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if m.approvalHash == "" || m.approvalHash == old.ApprovalHash || m.approvalHash != m.approvalFingerprint() {
		t.Fatalf("approval not reset: old=%q new=%q fingerprint=%q", old.ApprovalHash, m.approvalHash, m.approvalFingerprint())
	}
	sendAndPump(m, "enter")
	cont := m.Run()
	if cont == nil || cont.ID == old.ID || cont.ResumeOf != old.ID {
		t.Fatalf("continuation run wrong: %+v", cont)
	}
	if m.qState == nil || len(m.qState.Items) != 1 || m.qState.Items[0].Status != queue.StatusSucceeded {
		t.Fatalf("queued follow-up did not complete: %+v notices=%v err=%q", m.qState, m.qNotices, m.qErr)
	}
	if m.qClaim != nil || m.running {
		t.Fatalf("queue flow left active work: claim=%+v running=%v", m.qClaim, m.running)
	}
	if runs, _ := m.svc.Store.ListRuns(); len(runs) != 2 {
		t.Fatalf("expected original+continuation runs, got %d", len(runs))
	}
	kept, err := m.svc.Store.LoadRun(old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if kept.Status != state.StatusCompleted || kept.Prompt != old.Prompt || kept.Summary == nil || kept.Summary.Outcome == "" {
		t.Fatalf("original completed run not preserved: %+v", kept)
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
	if cancelled != 0 || m.steerWaitRunID != "" || m.pendingResume != nil || m.Mode() != ModeSteer {
		t.Fatalf("empty live submit: cancel=%d wait=%q pending=%v mode=%s err=%q", cancelled, m.steerWaitRunID, m.pendingResume, m.Mode(), m.errMsg)
	}
	if !strings.Contains(m.errMsg, "Type a follow-up") {
		t.Fatalf("empty live submit error=%q", m.errMsg)
	}
	if items := m.qState.Items; len(items) != 0 {
		t.Fatalf("empty live submit queued item: %+v", items)
	}
}

func TestSteeringExecDoneBarrierQueuesUntilFinalize(t *testing.T) {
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
	if cancelled != 0 {
		t.Fatalf("queueing cancelled active run: cancel=%d", cancelled)
	}
	if m.qState == nil || len(m.qState.Items) != 1 || m.qState.Items[0].Status != queue.StatusPending {
		t.Fatalf("first follow-up not queued: %+v err=%q", m.qState, m.qErr)
	}
	// execDone arrives before events close: process ended but finalization is
	// still pending. Nothing may dispatch yet; a rapid second submission is
	// accepted and both stay in FIFO order.
	m.Update(execDoneMsg{runID: old.ID, res: executor.RunResult{ExitCode: 0, Completed: true}})
	if m.running || m.pendingResult == nil {
		t.Fatalf("setup execDone state failed: running=%v pending=%v", m.running, m.pendingResult)
	}
	send(m, "second queued correction")
	sendAndPump(m, "enter")
	if cancelled != 0 || len(m.qState.Items) != 2 {
		t.Fatalf("rapid second queue: cancel=%d items=%+v err=%q", cancelled, m.qState.Items, m.errMsg)
	}
	if m.pendingResume != nil || m.qState.Items[0].Status != queue.StatusPending || m.qState.Items[1].Status != queue.StatusPending || m.qState.ActiveItemID != "" {
		t.Fatalf("revision escaped before finalization: pending=%v queue=%+v", m.pendingResume, m.qState)
	}
	if m.Mode() != ModeSteer {
		t.Fatalf("mode before finalization=%s", m.Mode())
	}
	// Closing events triggers finalization; only finalizeDone releases the
	// queue and prepares the first follow-up brief for explicit approval.
	_, finCmd := m.Update(execClosedMsg{runID: old.ID})
	if finCmd == nil {
		t.Fatal("finalize command missing")
	}
	pump(m, finCmd)
	if cancelled != 0 {
		t.Fatalf("finalization path cancelled active run: %d", cancelled)
	}
	if m.steerTarget == nil || m.steerTarget.ID != old.ID || m.steerTarget.Status != state.StatusCompleted {
		t.Fatalf("finalization did not update target: %+v", m.steerTarget)
	}
	if m.Mode() != ModeBrief || m.pendingResume == nil || m.pendingResume.ID != old.ID {
		t.Fatalf("first follow-up brief not prepared after finalize: mode=%s err=%q pending=%v", m.Mode(), m.errMsg, m.pendingResume)
	}
	if m.qState.Items[0].Status != queue.StatusRunning || m.qState.Items[1].Status != queue.StatusPending || m.qState.Items[1].Attempts != 0 {
		t.Fatalf("FIFO queue state after finalize: %+v", m.qState.Items)
	}
	if !strings.Contains(m.brief.Objective, "revise after stop") || strings.Contains(m.brief.Objective, "second queued correction") {
		t.Fatalf("first follow-up brief wrong objective: %q", m.brief.Objective)
	}
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("continuation approval not prepared: mode=%s err=%q", m.Mode(), m.errMsg)
	}
	sendAndPump(m, "enter")
	if m.qState.Items[0].Status != queue.StatusSucceeded {
		t.Fatalf("first queued follow-up did not complete: %+v notices=%v err=%q", m.qState.Items[0], m.qNotices, m.qErr)
	}
	// The second follow-up now refines against the latest finalized run.
	if m.Mode() != ModeBrief || m.pendingResume == nil || m.pendingResume.ID != m.Run().ID {
		t.Fatalf("second follow-up did not use latest predecessor: mode=%s pending=%+v run=%s", m.Mode(), m.pendingResume, m.Run().ID)
	}
	if !strings.Contains(m.brief.Objective, "second queued correction") {
		t.Fatalf("second follow-up brief wrong objective: %q", m.brief.Objective)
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

func findRunByQueueItem(t *testing.T, m *Model, itemID string) *state.Run {
	t.Helper()
	runs, err := m.svc.Store.ListRuns()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if r.QueueItemID == itemID {
			return r
		}
	}
	return nil
}

func newLiveQueuedSteerModel(t *testing.T) (*Model, *state.Run) {
	t.Helper()
	m, ws := newTestModel(t, true)
	m.svc.Trusted = true
	pump(m, m.Init())
	now := time.Now().UTC()
	old := m.svc.NewRun(now.Add(-time.Minute), true, "live queued steering task")
	old.Status = state.StatusRunning
	old.Workspace = ws
	old.Planner = settings.PlannerDemo
	old.ExecutorModel = "demo/synthetic"
	old.ApprovalHash = strings.Repeat("e", 64)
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
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	return m, old
}

func TestSteeringLiveRapidFollowUpsFIFOAndLatestPredecessorContext(t *testing.T) {
	m, old := newLiveQueuedSteerModel(t)
	cancelCalls := 0
	m.cancelRun = func() { cancelCalls++ }
	sendAndPump(m, "u")
	if m.Mode() != ModeSteer {
		t.Fatalf("u on live run mode=%s err=%q", m.Mode(), m.errMsg)
	}

	const firstReq = "first live correction"
	const secondReq = "second live correction"
	send(m, firstReq)
	sendAndPump(m, "enter")
	if m.Mode() != ModeSteer {
		t.Fatalf("first live submit mode=%s err=%q", m.Mode(), m.errMsg)
	}
	send(m, secondReq)
	sendAndPump(m, "enter")
	if cancelCalls != 0 {
		t.Fatalf("rapid live queueing cancelled active run %d time(s)", cancelCalls)
	}
	if !m.running || m.activeRun == nil || m.activeRun.ID != old.ID || m.pendingResume != nil {
		t.Fatalf("active run disturbed while queueing: running=%v active=%+v pending=%+v", m.running, m.activeRun, m.pendingResume)
	}
	if m.qState == nil || len(m.qState.Items) != 2 || !m.qState.Armed || m.qState.ActiveItemID != "" || m.qClaim != nil {
		t.Fatalf("rapid live queue state wrong: queue=%+v claim=%+v err=%q", m.qState, m.qClaim, m.qErr)
	}
	if m.qState.Items[0].Request != firstReq || m.qState.Items[1].Request != secondReq {
		t.Fatalf("live queue FIFO order wrong: %+v", m.qState.Items)
	}
	for i, it := range m.qState.Items {
		if it.Status != queue.StatusPending || it.Attempts != 0 {
			t.Fatalf("live queue item %d not waiting: %+v", i, it)
		}
	}
	view := plainView(m)
	flatView := strings.Join(strings.Fields(view), " ")
	for _, want := range []string{"Follow-ups:", "2 waiting in order", "first live correction", "second live correction", "authorized"} {
		if !strings.Contains(flatView, want) {
			t.Fatalf("live steer queue status missing %q:\n%s", want, view)
		}
	}
	// Queue status and frame bounds remain usable across supported terminal
	// geometries in simple view, detailed view, and the live run screen.
	for _, detailed := range []bool{false, true} {
		if m.steerDetailed != detailed {
			sendAndPump(m, "ctrl+d")
		}
		for _, size := range interfaceSizes {
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			assertFrameBounds(t, m)
			v := plainView(m)
			flat := strings.Join(strings.Fields(v), " ")
			if !strings.Contains(flat, "Follow-ups:") || !strings.Contains(flat, "2 waiting in order") {
				t.Errorf("steer detailed=%v %dx%d missing queue status:\n%s", detailed, size[0], size[1], v)
			}
		}
	}
	if m.steerDetailed {
		sendAndPump(m, "ctrl+d")
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	sendAndPump(m, "esc")
	if m.Mode() != ModeRunning {
		t.Fatalf("esc steer mode=%s", m.Mode())
	}
	for _, size := range interfaceSizes {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		assertFrameBounds(t, m)
		v := plainView(m)
		flat := strings.Join(strings.Fields(v), " ")
		if !strings.Contains(flat, "Follow-ups:") || !strings.Contains(flat, "2 waiting in order") {
			t.Errorf("running %dx%d missing queue status:\n%s", size[0], size[1], v)
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	// Finalizing the original run releases only the first queued follow-up.
	m.pendingResult = &executor.RunResult{ExitCode: 0, Completed: true}
	m.eventsClosed = true
	cmd := m.maybeFinalizeRun()
	if cmd == nil {
		t.Fatal("finalize command missing")
	}
	pump(m, cmd)
	if m.Mode() != ModeBrief || m.pendingResume == nil || m.pendingResume.ID != old.ID {
		t.Fatalf("first queued follow-up not prepared: mode=%s pending=%+v err=%q", m.Mode(), m.pendingResume, m.errMsg)
	}
	if m.qState.Items[0].Status != queue.StatusRunning || m.qState.Items[1].Status != queue.StatusPending || m.qState.Items[1].Attempts != 0 {
		t.Fatalf("queue after predecessor finalization wrong: %+v", m.qState.Items)
	}
	firstItemID := m.qState.Items[0].ID
	if m.qClaim == nil || m.qClaim.ItemID != firstItemID {
		t.Fatalf("first queue claim wrong: %+v", m.qClaim)
	}
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("first continuation approval mode=%s err=%q", m.Mode(), m.errMsg)
	}
	sendAndPump(m, "enter")
	firstCont := findRunByQueueItem(t, m, firstItemID)
	if firstCont == nil {
		t.Fatal("first continuation run not persisted")
	}
	if firstCont.ResumeOf != old.ID || firstCont.FollowUp != firstReq {
		t.Fatalf("first continuation lineage wrong: %+v", firstCont)
	}
	if m.qState.Items[0].Status != queue.StatusSucceeded || m.qState.Items[1].Status != queue.StatusRunning || m.qClaim == nil || m.qClaim.ItemID != m.qState.Items[1].ID {
		t.Fatalf("second queued follow-up not claimed after first success: queue=%+v claim=%+v err=%q", m.qState, m.qClaim, m.qErr)
	}
	secondItemID := m.qState.Items[1].ID
	// The second follow-up refines against the latest finalized predecessor
	// (the first continuation), not the original run.
	if m.Mode() != ModeBrief || m.pendingResume == nil || m.pendingResume.ID != firstCont.ID {
		t.Fatalf("second follow-up not based on latest predecessor: mode=%s pending=%+v latest=%s err=%q", m.Mode(), m.pendingResume, firstCont.ID, m.errMsg)
	}
	fc := m.followUpContext
	if fc == nil || fc.SourceRunID != firstCont.ID || fc.SourceStatus != string(state.StatusCompleted) {
		t.Fatalf("latest predecessor context wrong: %+v", fc)
	}
	if len(fc.Completed) == 0 || !strings.Contains(strings.Join(fc.Evidence, "|"), "status: completed") {
		t.Fatalf("latest predecessor completed evidence missing: %+v", fc)
	}
	if !strings.Contains(m.brief.Objective, secondReq) {
		t.Fatalf("second follow-up objective missing request: %q", m.brief.Objective)
	}
	if !strings.Contains(m.brief.Render(), "Preserve completed work (do not replay)") {
		t.Fatalf("second follow-up missing no-replay constraint:\n%s", m.brief.Render())
	}
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("second continuation approval mode=%s err=%q", m.Mode(), m.errMsg)
	}
	sendAndPump(m, "enter")
	if m.qState.Items[0].Status != queue.StatusSucceeded || m.qState.Items[1].Status != queue.StatusSucceeded {
		t.Fatalf("both queued follow-ups did not succeed: %+v notices=%v err=%q", m.qState.Items, m.qNotices, m.qErr)
	}
	if m.qClaim != nil || m.running {
		t.Fatalf("queue flow left active work: claim=%+v running=%v", m.qClaim, m.running)
	}
	secondCont := findRunByQueueItem(t, m, secondItemID)
	if secondCont == nil {
		t.Fatal("second continuation run not persisted")
	}
	if secondCont.ResumeOf != firstCont.ID || secondCont.FollowUp != secondReq {
		t.Fatalf("second continuation lineage wrong: %+v", secondCont)
	}
	if secondCont.ID == firstCont.ID || secondCont.ID == old.ID {
		t.Fatalf("continuations reused run IDs: %+v %+v", secondCont, firstCont)
	}
	runs, err := m.svc.Store.ListRuns()
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 3 {
		t.Fatalf("expected original plus two continuations, got %d", len(runs))
	}
	kept, err := m.svc.Store.LoadRun(old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if kept.Status != state.StatusCompleted || kept.Prompt != old.Prompt || kept.ApprovalHash != old.ApprovalHash {
		t.Fatalf("original run mutated by queued follow-ups: %+v", kept)
	}
	// A repeated completion notification for the final run dispatches nothing.
	if dup := m.queueAfterRunFinalized(secondCont); dup != nil {
		t.Fatal("duplicate finalization returned extra dispatch command")
	}
	if runs, _ := m.svc.Store.ListRuns(); len(runs) != 3 {
		t.Fatalf("duplicate finalization launched extra run: %d", len(runs))
	}
}

func TestSteeringLiveQueuePendingReviewCancelAndRestart(t *testing.T) {
	t.Run("pending tasks edit and remove without interrupting active run", func(t *testing.T) {
		m, old := newLiveQueuedSteerModel(t)
		cancelCalls := 0
		m.cancelRun = func() { cancelCalls++ }
		sendAndPump(m, "u")
		for _, req := range []string{"pending first", "pending second", "pending third"} {
			send(m, req)
			sendAndPump(m, "enter")
		}
		if len(m.qState.Items) != 3 {
			t.Fatalf("three live requests not queued: %+v err=%q", m.qState, m.qErr)
		}
		m.openQueue(ModeSteer)
		qview := plainView(m)
		for _, want := range []string{"pending first", "pending second", "pending third"} {
			if !strings.Contains(qview, want) {
				t.Fatalf("queue review view missing %q:\n%s", want, qview)
			}
		}
		m.qIdx = 1
		send(m, "e")
		send(m, "ctrl+u")
		send(m, "pending second edited")
		sendAndPump(m, "enter")
		if m.qState.Items[1].Request != "pending second edited" {
			t.Fatalf("pending edit not persisted: %+v err=%q", m.qState.Items[1], m.qErr)
		}
		if m.qState.Items[0].Request != "pending first" || m.qState.Items[2].Request != "pending third" {
			t.Fatalf("editing one task changed another: %+v", m.qState.Items)
		}
		if !m.running || m.activeRun == nil || m.activeRun.ID != old.ID || cancelCalls != 0 {
			t.Fatalf("editing pending task disturbed active run: running=%v active=%+v cancel=%d", m.running, m.activeRun, cancelCalls)
		}
		m.qIdx = 2
		sendAndPump(m, "d")
		if len(m.qState.Items) != 2 || m.qState.Items[0].Request != "pending first" || m.qState.Items[1].Request != "pending second edited" {
			t.Fatalf("removing one pending task changed others: %+v", m.qState.Items)
		}
		if strings.Contains(plainView(m), "pending third") {
			t.Fatalf("removed pending task still visible:\n%s", plainView(m))
		}
		if !m.running || m.activeRun == nil || m.activeRun.ID != old.ID || cancelCalls != 0 {
			t.Fatalf("removing pending task disturbed active run: running=%v active=%+v cancel=%d", m.running, m.activeRun, cancelCalls)
		}
		if runs, _ := m.svc.Store.ListRuns(); len(runs) != 1 {
			t.Fatalf("pending review launched extra run: %d", len(runs))
		}
	})

	t.Run("cancellation pauses without losing tasks and duplicates do not dispatch", func(t *testing.T) {
		m, old := newLiveQueuedSteerModel(t)
		cancelCalls := 0
		m.cancelRun = func() { cancelCalls++ }
		sendAndPump(m, "u")
		for _, req := range []string{"cancel-safe first", "cancel-safe second"} {
			send(m, req)
			sendAndPump(m, "enter")
		}
		if len(m.qState.Items) != 2 {
			t.Fatalf("live requests not queued: %+v err=%q", m.qState, m.qErr)
		}
		// Pending accepted work survives a restart even before the active run
		// finalizes; no daemon or extra model state is required.
		restarted := New(Options{Paths: m.opt.Paths, Workspace: m.workspace, Demo: true, NoColor: true, Now: time.Now})
		restarted.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		pump(restarted, restarted.Init())
		if restarted.qState == nil || len(restarted.qState.Items) != 2 || restarted.running || restarted.qClaim != nil {
			t.Fatalf("restart lost pending live queue: queue=%+v running=%v claim=%+v err=%q", restarted.qState, restarted.running, restarted.qClaim, restarted.qErr)
		}
		for i, want := range []string{"cancel-safe first", "cancel-safe second"} {
			if restarted.qState.Items[i].Status != queue.StatusPending || restarted.qState.Items[i].Request != want {
				t.Fatalf("restarted pending item %d wrong: %+v", i, restarted.qState.Items[i])
			}
		}
		restarted.openQueue(ModeHome)
		rv := plainView(restarted)
		for _, want := range []string{"cancel-safe first", "cancel-safe second"} {
			if !strings.Contains(rv, want) {
				t.Fatalf("restarted queue view missing %q:\n%s", want, rv)
			}
		}

		// Explicit cancellation disarms/pauses accepted tasks and never
		// dispatches them; finalization keeps them visible for review.
		m.cancelActiveRun()
		if cancelCalls != 1 || m.qState.Armed || len(m.qState.Items) != 2 {
			t.Fatalf("cancel state wrong: cancel=%d queue=%+v err=%q", cancelCalls, m.qState, m.qErr)
		}
		cancelled := *old
		cancelled.Status = state.StatusCancelled
		cancelled.Error = "cancelled"
		cancelled.Summary = cancelled.BuildSummary(m.now())
		m.running = false
		m.activeRun = nil
		m.run = &cancelled
		pump(m, m.queueAfterRunFinalized(&cancelled))
		if m.qClaim != nil || m.running || m.qState == nil || !m.qState.Paused || len(m.qState.Items) != 2 {
			t.Fatalf("cancelled finalization lost/pushed work: claim=%+v running=%v queue=%+v err=%q", m.qClaim, m.running, m.qState, m.qErr)
		}
		for i, it := range m.qState.Items {
			if it.Status != queue.StatusPending || it.Attempts != 0 {
				t.Fatalf("cancelled finalization changed item %d: %+v", i, it)
			}
		}
		if cmd := m.maybeDispatchQueued(); cmd != nil {
			t.Fatal("paused queue returned dispatch command after cancellation")
		}
		m.mode = ModeRunning
		statusView := plainView(m)
		flatStatus := strings.Join(strings.Fields(statusView), " ")
		for _, want := range []string{"Follow-ups:", "2 waiting in order", "cancel-safe first", "cancel-safe second", "queue paused — needs attention", "not authorized"} {
			if !strings.Contains(flatStatus, want) {
				t.Fatalf("cancelled run queue status missing %q:\n%s", want, statusView)
			}
		}
		m.mode = ModeSummary
		summaryView := plainView(m)
		flatSummary := strings.Join(strings.Fields(summaryView), " ")
		for _, want := range []string{"Run summary", "Follow-ups:", "2 waiting in order", "queue paused — needs attention"} {
			if !strings.Contains(flatSummary, want) {
				t.Fatalf("cancelled summary queue status missing %q:\n%s", want, summaryView)
			}
		}
		if dup := m.queueAfterRunFinalized(&cancelled); dup != nil {
			t.Fatal("duplicate cancelled finalization returned dispatch command")
		}
		if len(m.qState.Items) != 2 || m.qState.Items[0].Attempts != 0 || m.qState.Items[1].Attempts != 0 {
			t.Fatalf("duplicate cancelled finalization altered queue: %+v", m.qState.Items)
		}
		// A fresh restart sees the retained, paused tasks for review.
		restarted2 := New(Options{Paths: m.opt.Paths, Workspace: m.workspace, Demo: true, NoColor: true, Now: time.Now})
		pump(restarted2, restarted2.Init())
		if restarted2.qState == nil || len(restarted2.qState.Items) != 2 || !restarted2.qState.Paused {
			t.Fatalf("restart after cancellation lost paused queue: %+v err=%q", restarted2.qState, restarted2.qErr)
		}
	})
}
