package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/state"
)

func TestBriefRevisionPreservesEditsDiffAndUndo(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	sendAndPump(m, "enter")
	send(m, "safe defaults")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("mode=%s", m.Mode())
	}
	// Direct edit to the objective.
	sendAndPump(m, "down", "e")
	send(m, " Keep this edit.")
	sendAndPump(m, "enter")
	edited := m.brief.Objective
	if !strings.Contains(edited, "Keep this edit.") {
		t.Fatalf("edit missing: %q", edited)
	}
	if m.prompt != m.brief.Render() || m.Run().Prompt != m.prompt {
		t.Fatal("prompt/history run not reconciled after edit")
	}

	// Conversational revision; demo applies "focus on" as the new objective.
	sendAndPump(m, "r")
	send(m, "focus on handling negative numbers")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("after revision mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if m.brief.Objective == edited {
		t.Fatalf("revision did not change objective: %q", m.brief.Objective)
	}
	if len(m.briefUndo) == 0 {
		t.Fatal("revision did not record undo snapshot")
	}
	// The diff compares against the edited brief the planner actually revised.
	m.openBriefDiff()
	if m.Mode() != ModeDiff || !strings.Contains(m.diffTitle, "planner revision") {
		t.Fatalf("diff mode=%s title=%q", m.Mode(), m.diffTitle)
	}
	if !strings.Contains(m.diffText, "Keep this edit.") {
		t.Fatalf("revision diff lost previous edit:\n%s", m.diffText)
	}
	sendAndPump(m, "esc")

	// Undo restores the edited brief and reconciles prompt/run/approval.
	beforePrompt := m.prompt
	sendAndPump(m, "u")
	if m.brief.Objective != edited {
		t.Fatalf("undo objective=%q want %q", m.brief.Objective, edited)
	}
	if m.prompt != m.brief.Render() || m.prompt == beforePrompt || m.Run().Prompt != m.prompt {
		t.Fatal("undo did not reconcile prompt/run")
	}
	if !m.approvalDirty {
		t.Fatal("undo did not invalidate approval")
	}
	if !strings.Contains(m.status, "Undid planner revision") {
		t.Fatalf("undo status=%q", m.status)
	}
}

func TestFailedRevisionPreservesEditsAndPrompt(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	sendAndPump(m, "enter")
	send(m, "safe defaults")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("mode=%s", m.Mode())
	}
	m.brief.Objective = "Custom edited objective"
	m.syncBriefPrompt()
	before := m.brief.Clone()
	prompt := m.prompt
	m.mode = ModeThinking
	cmd := m.handlePlanDone(planDoneMsg{err: errors.New("planner unavailable"), revision: true})
	_ = cmd
	if m.Mode() != ModeBrief {
		t.Fatalf("failed revision mode=%s want brief", m.Mode())
	}
	if !equalBrief(m.brief, &before) || m.prompt != prompt {
		t.Fatalf("failed revision lost edits: brief=%+v prompt=%q", m.brief, m.prompt)
	}
	if m.errMsg == "" || !strings.Contains(m.errMsg, "planner unavailable") {
		t.Fatalf("failed revision error missing: %q", m.errMsg)
	}
}

func TestApprovalFingerprintBindsContextContentTrustAndResume(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	// Seed a context file and select it.
	path := filepath.Join(ws, "fingerprint.txt")
	if err := os.WriteFile(path, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.selected = map[string]bool{"fingerprint.txt": true}
	h1 := m.approvalFingerprint()
	if err := os.WriteFile(path, []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h2 := m.approvalFingerprint()
	if h1 == h2 {
		t.Fatal("context file content change did not alter approval fingerprint")
	}
	m.svc.Trusted = true
	if h3 := m.approvalFingerprint(); h3 == h2 {
		t.Fatal("trust state change did not alter approval fingerprint")
	}
	m.selected = map[string]bool{}
	base := m.approvalFingerprint()
	m.pendingResume = &state.Run{ID: "old-run", SessionID: "ses-one"}
	h4 := m.approvalFingerprint()
	m.pendingResume.SessionID = "ses-two"
	h5 := m.approvalFingerprint()
	if h4 == base || h4 == h5 {
		t.Fatalf("resume target not bound: base=%s h4=%s h5=%s", base, h4, h5)
	}
}

func TestBriefHandsFreeBeforeApprovalHasNoSpuriousDirtyWarning(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	sendAndPump(m, "enter")
	send(m, "safe defaults")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("mode=%s", m.Mode())
	}
	sendAndPump(m, "h")
	if !m.handsFreeEnabled() {
		t.Fatal("hands-free not toggled")
	}
	if m.approvalDirty {
		t.Fatalf("hands-free before first approval dirtied: %q", m.approvalReason)
	}
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if strings.Contains(plainView(m), "Changed since last review") {
		t.Fatalf("spurious dirty warning:\n%s", plainView(m))
	}
}

func TestDuplicateApprovalStartIsGuarded(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	sendAndPump(m, "enter")
	send(m, "safe defaults")
	sendAndPump(m, "enter")
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("mode=%s", m.Mode())
	}
	m.tickSeq++
	cmd1 := m.startRun(m.tickSeq)
	runID := m.activeRun.ID
	m.tickSeq++
	_ = m.startRun(m.tickSeq)
	if m.activeRun == nil || m.activeRun.ID != runID {
		t.Fatalf("duplicate start replaced run: %v -> %v", runID, m.activeRun)
	}
	if !strings.Contains(m.errMsg, "already in progress") {
		t.Fatalf("duplicate start error=%q", m.errMsg)
	}
	pump(m, cmd1)
}

func TestResumeApprovalBindsCurrentPromptAndFreshHash(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	old := m.svc.NewRun(time.Now().Add(-time.Minute), true, "resume hash task")
	old.Status = state.StatusCancelled
	old.Workspace = ws
	old.Prompt = "# Original\n\nKeep."
	b := &brief.Brief{Title: "Old", Objective: "Old objective", Steps: []string{"S"}, AcceptanceCriteria: []string{"A"}}
	b.Normalize()
	old.Brief = b
	old.SessionID = "ses-old-hash"
	if err := m.svc.SaveRun(old, nil); err != nil {
		t.Fatal(err)
	}
	// Give the model a stale hash from an unrelated prior review.
	m.approvalHash = strings.Repeat("a", 64)
	if _, _ = m.prepareResume(old); m.Mode() != ModeApproval {
		t.Fatalf("mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if m.approvalHash != m.approvalFingerprint() {
		t.Fatalf("resume kept stale approval hash: %q want %q", m.approvalHash, m.approvalFingerprint())
	}
	if m.prompt != m.executionPrompt() || !strings.HasPrefix(m.prompt, "Continue the approved brief") {
		t.Fatalf("resume prompt mismatch: %q", m.prompt)
	}
	// Editing the resumed brief invalidates consent and rebinds only on approval.
	before := m.approvalHash
	m.mode = ModeBriefEdit
	m.editField = brief.FieldObjective
	m.editor.Reset()
	m.editor.SetValue(m.brief.Objective + " edited")
	m.editor.Focus(true)
	m.Update(testKey("enter"))
	if !m.approvalDirty || m.approvalHash != before {
		t.Fatalf("resume edit did not invalidate: dirty=%v hash=%q", m.approvalDirty, m.approvalHash)
	}
	m.enterApproval()
	if m.prompt != m.executionPrompt() || !strings.Contains(m.prompt, "Old objective edited") {
		t.Fatalf("edited resume prompt mismatch: %q", m.prompt)
	}
}
