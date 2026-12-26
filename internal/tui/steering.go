package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/app"
	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/git"
	"github.com/prompthelm/prompthelm/internal/planner"
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
)

// clearSteeringState resets continuation-specific workflow state so a new task
// never inherits a prior follow-up or waiting marker.
// steerContextSnapshot preserves the operator's active workspace/planner
// context while a historical run's follow-up is refined, so cancelling the
// follow-up cannot leak context changes into a live run or the main screen.
type steerContextSnapshot struct {
	svc          *app.Service
	plannerModel string
	setProject   settings.Project
	setHasProj   bool
	selected     map[string]bool
	runBase      git.Snapshot
	workspace    string
	planner      string
	model        string
	agent        string
	task         string
	st           Styles
}

func (m *Model) captureSteerContext() {
	if m.followUpPrevContext != nil {
		return
	}
	m.followUpPrevContext = &steerContextSnapshot{
		svc:          m.svc,
		plannerModel: m.plannerModel,
		setProject:   m.setProject,
		setHasProj:   m.setHasProj,
		selected:     m.selected,
		runBase:      m.runBase,
		workspace:    m.workspace,
		planner:      m.planner,
		model:        m.model,
		agent:        m.agent,
		task:         m.task,
		st:           m.st,
	}
}

func (m *Model) restoreSteerContext() {
	snap := m.followUpPrevContext
	if snap == nil {
		return
	}
	m.svc = snap.svc
	m.plannerModel = snap.plannerModel
	m.setProject = snap.setProject
	m.setHasProj = snap.setHasProj
	m.selected = snap.selected
	m.runBase = snap.runBase
	m.workspace = snap.workspace
	m.planner = snap.planner
	m.model = snap.model
	m.agent = snap.agent
	m.task = snap.task
	m.st = snap.st
	m.followUpPrevContext = nil
}

func (m *Model) clearSteeringState() {
	m.followUpPrevContext = nil
	m.steerFollowUp = ""
	m.followUpOriginal = ""
	m.followUpBaseline = ""
	m.followUpSourceBrief = nil
	m.followUpContext = nil
	m.continuationMode = ""
	m.continuationReason = ""
	m.steerTarget = nil
	m.steerWaitRunID = ""
	m.steerShowPrompt = false
	m.steerDetailed = false
	m.steerReturn = ""
	m.steerScroll = 0
	m.steerComposer.Reset()
	m.steerComposer.Focus(false)
}

// followUpActive reports whether the current planning flow is refining an
// operator follow-up for a previous run rather than a fresh task.
func (m *Model) followUpActive() bool {
	return m.pendingResume != nil && strings.TrimSpace(m.steerFollowUp) != ""
}

// planTask returns the task text attached to the current planner request.
func (m *Model) planTask() string {
	if m.followUpActive() {
		return m.steerFollowUp
	}
	return m.task
}

func sanitizeSummaryLines(items []string, limit int) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		line := strings.TrimSpace(redact.SanitizeLine(it))
		if line == "" {
			continue
		}
		out = append(out, line)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// buildFollowUpContext assembles bounded, sanitized evidence from a source run
// for the selected planner so a follow-up preserves original intent, skips
// completed work, and addresses remaining/failed/blocked items.
func (m *Model) buildFollowUpContext(target *state.Run) *planner.FollowUpContext {
	if target == nil {
		return nil
	}
	sum := m.steerSummary(target)
	intent := strings.TrimSpace(target.Task)
	if intent == "" && target.Brief != nil {
		intent = strings.TrimSpace(target.Brief.Objective)
		if intent == "" {
			intent = target.Brief.Title
		}
	}
	fc := &planner.FollowUpContext{
		SourceRunID:    redact.SanitizeLine(target.ID),
		SourceStatus:   redact.SanitizeLine(string(target.Status)),
		OriginalIntent: redact.Clean(intent),
		ApprovedPrompt: redact.Clean(steerApprovedPrompt(target)),
	}
	evidence := []string{"status: " + string(target.Status)}
	if target.Error != "" {
		evidence = append(evidence, "error: "+redact.SanitizeLine(target.Error))
	}
	if target.PermissionDenied {
		evidence = append(evidence, "permission requests were auto-rejected")
	}
	if target.GitEvidenceError != "" {
		evidence = append(evidence, "Git evidence: "+redact.SanitizeLine(target.GitEvidenceError))
	}
	if sum == nil {
		fc.Evidence = sanitizeSummaryLines(evidence, 16)
		return fc
	}
	if sum.Elapsed != "" {
		evidence = append(evidence, "elapsed: "+sum.Elapsed)
	}
	if sum.Usage != "" {
		evidence = append(evidence, "tokens: "+sum.Usage)
	}
	evidence = append(evidence, sum.Evidence...)
	for _, t := range sum.TestResults {
		evidence = append(evidence, "test: "+t)
	}
	for _, p := range sum.GitPaths {
		evidence = append(evidence, "git: "+p)
	}
	for _, c := range sum.Commits {
		evidence = append(evidence, "commit: "+c)
	}
	fc.Evidence = sanitizeSummaryLines(evidence, 32)
	fc.Completed = sanitizeSummaryLines(sum.Completed, 24)
	fc.Remaining = sanitizeSummaryLines(sum.Remaining, 24)
	fc.Failed = sanitizeSummaryLines(sum.Failed, 16)
	fc.Blocked = sanitizeSummaryLines(sum.Blocked, 16)
	return fc
}

// resetFollowUpEdition clears the parsed follow-up brief state while leaving
// the operator's typed follow-up draft in the steering composer.
func (m *Model) resetFollowUpEdition() {
	m.steerFollowUp = ""
	m.followUpOriginal = ""
	m.followUpBaseline = ""
	m.followUpSourceBrief = nil
	m.followUpContext = nil
	m.continuationMode = ""
	m.continuationReason = ""
	m.pendingResume = nil
	m.brief = nil
	m.plannerBrief = nil
	m.prevPlannerBrief = nil
	m.briefUndo = nil
	m.approvalDirty = false
	m.approvalReason = ""
	m.approvalHash = ""
	m.approvalScroll = 0
	m.prompt = ""
}

// leaveFollowUpToSteer returns to the follow-up screen with the typed draft
// preserved and the source run untouched.
func (m *Model) leaveFollowUpToSteer() {
	m.restoreSteerContext()
	m.resetFollowUpEdition()
	m.mode = ModeSteer
	m.steerShowPrompt = false
	m.steerScroll = 0
	m.steerComposer.Focus(true)
	m.errMsg = ""
}

// cancelFollowUpPlanning aborts an in-flight follow-up planning turn and
// returns to the follow-up screen without touching the source run.
func (m *Model) cancelFollowUpPlanning(status string) (tea.Model, tea.Cmd) {
	if m.cancelPlan != nil {
		m.cancelPlan()
		m.cancelPlan = nil
	}
	m.planID++
	m.leaveFollowUpToSteer()
	if m.qClaim != nil {
		m.pauseQueueClaim("queued follow-up refinement cancelled — review before resuming")
	}
	return m, m.setStatus(status)
}

// steerApprovedPrompt returns the exact execution prompt approved for a run,
// falling back to the rendered brief for older journals without a prompt.
func steerApprovedPrompt(r *state.Run) string {
	if r == nil {
		return ""
	}
	if strings.TrimSpace(r.Prompt) != "" {
		return r.Prompt
	}
	if r.Brief != nil {
		return r.Brief.Render()
	}
	return ""
}

// openSteer opens the steering screen for the currently viewed run. Live
// injection is not supported by the runner, so follow-ups submitted while the
// run is active are queued without interrupting it and dispatch only after the
// predecessor run finalizes authoritatively.
func (m *Model) openSteer(ret Mode) (tea.Model, tea.Cmd) {
	target := m.run
	if target == nil {
		target = m.activeRun
	}
	if target == nil {
		return m, m.setError("No run to follow up on yet — run or open a task first")
	}
	if m.run == nil {
		m.run = target
	}
	if ret != ModeSummary && ret != ModeRunning && ret != ModeRuns {
		if m.run != nil {
			ret = ModeRunning
		} else {
			ret = ModeHome
		}
	}
	sameTarget := m.steerTarget != nil && m.steerTarget.ID == target.ID
	if !sameTarget {
		m.steerScroll = 0
		m.steerShowPrompt = false
		m.steerComposer.Reset()
		if m.steerWaitRunID != "" && m.steerWaitRunID != target.ID {
			m.steerWaitRunID = ""
		}
	}
	m.steerTarget = target
	m.steerReturn = ret
	m.steerComposer.SetWidth(max(8, m.w-2))
	m.steerComposer.SetMaxLines(4)
	m.steerComposer.Focus(true)
	m.errMsg = ""
	m.mode = ModeSteer
	switch {
	case m.steerWaitRunID == target.ID:
		return m, m.setStatus("Waiting for run " + redact.SanitizeLine(target.ID) + " to finalize before refining follow-up")
	case m.steerTargetLive(target):
		return m, m.setStatus("Active run continues — type a follow-up and press enter to queue it for after this run finalizes")
	default:
		return m, m.setStatus("Review approved prompt and verified work, then type a follow-up; the planner refines it into an editable brief")
	}
}

// steerTargetLive reports whether the target run still has a live process or
// in-flight finalization. Continuations never start until this is false.
func (m *Model) steerTargetLive(r *state.Run) bool {
	if r == nil {
		return false
	}
	if m.activeRun != nil && m.activeRun.ID == r.ID {
		if m.running || m.finalizing || m.pendingResult != nil || !m.eventsClosed ||
			m.stepEvidenceBusy || len(m.stepQueue) > 0 || m.steerWaitRunID == r.ID {
			return true
		}
	}
	if m.finalizing && m.finalizingRun != nil && m.finalizingRun.ID == r.ID {
		return true
	}
	if m.steerWaitRunID == r.ID {
		return true
	}
	return false
}

// steeringCompatibility decides whether a recorded OpenCode session can be
// resumed for a continuation using the given workspace and model. Every fresh
// fallback carries a visible reason so replay/compatibility is never silent.
func (m *Model) steeringCompatibilityFor(target *state.Run, workspace, model string) (bool, string) {
	if target == nil {
		return false, "no source run"
	}
	if target.Demo {
		return false, "offline demo run recorded only a synthetic session — fresh synthetic continuation, original run preserved"
	}
	session := strings.TrimSpace(target.SessionID)
	if session == "" {
		return false, "source run recorded no OpenCode session — fresh continuation, original run preserved"
	}
	if strings.HasPrefix(session, "-") || strings.ContainsAny(session, "\r\n") {
		return false, "recorded session id is not a valid OpenCode session argument — fresh continuation"
	}
	switch target.Status {
	case state.StatusRunning, state.StatusPlanning, state.StatusReady, state.StatusApproved:
		return false, "source run did not reach a terminal state (status " + string(target.Status) + ") — fresh continuation"
	}
	if strings.TrimSpace(target.Workspace) == "" {
		return false, "source run recorded no workspace — fresh continuation"
	}
	srcWS := filepath.Clean(target.Workspace)
	if info, err := os.Stat(srcWS); err != nil || !info.IsDir() {
		return false, "source workspace is unavailable — fresh continuation"
	}
	if filepath.Clean(workspace) != srcWS {
		return false, "workspace changed from " + redact.SanitizeLine(srcWS) + " to " + redact.SanitizeLine(filepath.Clean(workspace)) + " — fresh continuation"
	}
	srcModel := strings.TrimSpace(target.ExecutorModel)
	if srcModel == "" {
		return false, "source run recorded no executor model — fresh continuation"
	}
	if strings.TrimSpace(model) != srcModel {
		return false, "model changed from " + redact.SanitizeLine(srcModel) + " to " + redact.SanitizeLine(orDash(model)) + " — fresh continuation"
	}
	return true, "same workspace and model · session " + redact.SanitizeLine(session)
}

// syncSteeringContinuation refreshes the session-resume vs fresh-continuation
// decision for the pending steering continuation after config changes.
func (m *Model) syncSteeringContinuation() {
	if m.pendingResume == nil || m.steerFollowUp == "" {
		return
	}
	resume, reason := m.steeringCompatibilityFor(m.pendingResume, m.workspace, m.model)
	if resume {
		m.continuationMode = "session"
	} else {
		m.continuationMode = "fresh"
	}
	m.continuationReason = redact.Clean(reason)
}

// previewSteeringPrompt builds the prospective continuation brief/prompt and
// compatibility without mutating the pending approval state.
// settingsForWorkspace resolves effective settings for a workspace without
// changing the active model state.
func (m *Model) settingsForWorkspace(ws string) settings.Settings {
	if ws == "" || filepath.Clean(ws) == filepath.Clean(m.workspace) {
		return m.svc.Settings
	}
	svc, err := app.LoadService(m.opt.Paths, ws)
	if err != nil {
		return m.svc.Settings
	}
	return svc.Settings
}

func (m *Model) previewSteeringPrompt(target *state.Run, followUp string) (prompt string, resume bool, reason string, oldPrompt string) {
	oldPrompt = steerApprovedPrompt(target)
	ws := ""
	model := ""
	if target != nil {
		ws = target.Workspace
		model = target.ExecutorModel
	}
	if ws == "" {
		ws = m.workspace
	} else if info, err := os.Stat(ws); err != nil || !info.IsDir() {
		ws = m.workspace
	}
	if model == "" {
		model = m.model
	}
	resume, reason = m.steeringCompatibilityFor(target, ws, model)
	followUp = strings.TrimSpace(redact.Clean(followUp))
	if followUp == "" {
		return "", resume, reason, oldPrompt
	}
	eff := m.settingsForWorkspace(ws)
	if m.isDemoPlanner() {
		var base *brief.Brief
		if target != nil && target.Brief != nil {
			cloned := target.Brief.Clone()
			base = &cloned
		}
		refined := planner.DemoFollowUpBrief(base, followUp, m.buildFollowUpContext(target), gitPolicyLabel(eff))
		refined.Normalize()
		prompt = app.SteerPrompt(refined.Render(), followUp, resume, reason)
		return prompt, resume, reason, oldPrompt
	}
	b := m.buildSteerBriefWith(target, followUp, eff)
	prompt = app.SteerPrompt(b.Render(), followUp, resume, reason)
	return prompt, resume, reason, oldPrompt
}

// buildSteerBrief preserves the approved brief and clearly appends the
// follow-up / change of direction so the delta is auditable and scoped.
func (m *Model) buildSteerBrief(target *state.Run, followUp string) *brief.Brief {
	return m.buildSteerBriefWith(target, followUp, m.svc.Settings)
}

func (m *Model) buildSteerBriefWith(target *state.Run, followUp string, eff settings.Settings) *brief.Brief {
	followUp = strings.TrimSpace(redact.Clean(followUp))
	var b brief.Brief
	if target != nil && target.Brief != nil {
		b = target.Brief.Clone()
	} else {
		id := "run"
		task := ""
		if target != nil {
			id = target.ID
			task = target.Task
		}
		obj := strings.TrimSpace(steerApprovedPrompt(target))
		if obj == "" {
			obj = task
		}
		b = brief.Brief{
			Title:     "Follow-up to " + id,
			Objective: obj,
			Steps: []string{
				"Inspect the previous run output and current workspace state.",
				"Apply only the follow-up / change of direction without replaying completed work.",
				"Verify the result with relevant tests.",
			},
			AcceptanceCriteria: []string{"Follow-up work is completed and verified without replaying completed mutations."},
		}
	}
	if strings.TrimSpace(b.Title) == "" {
		id := "run"
		if target != nil {
			id = target.ID
		}
		b.Title = "Follow-up to " + id
	}
	line := "Follow-up / change of direction: " + followUp
	obj := strings.TrimSpace(b.Objective)
	if obj == "" {
		b.Objective = line
	} else if !strings.Contains(obj, followUp) {
		b.Objective = obj + "\n\n" + line
	}
	foundStep := false
	for _, s := range b.Steps {
		if strings.TrimSpace(s) == line {
			foundStep = true
			break
		}
	}
	if !foundStep {
		b.Steps = append([]string{line}, b.Steps...)
	}
	acc := "Follow-up is implemented and verified without replaying completed work."
	foundAcc := false
	for _, a := range b.AcceptanceCriteria {
		if strings.TrimSpace(a) == acc {
			foundAcc = true
			break
		}
	}
	if !foundAcc {
		b.AcceptanceCriteria = append(b.AcceptanceCriteria, acc)
	}
	if strings.TrimSpace(b.CommitPolicy) == "" {
		b.CommitPolicy = brief.CommitPolicyText(gitPolicyLabel(eff))
	}
	b.Normalize()
	return &b
}

// adoptSteerContext aligns the operator settings with the source run so a
// compatible session is resumed only with its original workspace and model.
func (m *Model) adoptSteerContext(target *state.Run) error {
	if target == nil {
		return fmt.Errorf("no source run")
	}
	ws := target.Workspace
	if ws == "" {
		ws = m.workspace
	}
	if info, err := os.Stat(ws); err != nil || !info.IsDir() {
		ws = m.workspace
	}
	if ws != m.workspace {
		svc, err := app.LoadService(m.opt.Paths, ws)
		if err != nil {
			return err
		}
		m.svc = svc
		m.plannerModel = svc.Settings.PlannerModel
		m.setProject, m.setHasProj, _ = settings.LoadProject(ws)
		if m.setProject.Version == 0 {
			m.setProject.Version = 1
		}
		m.selected = map[string]bool{}
		m.runBase = git.Observe(context.Background(), ws)
		m.syncAllFromSettings()
	}
	m.workspace = ws
	if target.Planner != "" {
		m.planner = target.Planner
	} else if target.Demo {
		m.planner = settings.PlannerDemo
	} else if m.planner == "" {
		m.planner = m.plannerIndexName()
	}
	if strings.TrimSpace(target.ExecutorModel) != "" {
		m.model = target.ExecutorModel
	}
	m.agent = target.AgentName
	if target.Task != "" {
		m.task = target.Task
	}
	return nil
}

// handleSteerSubmit queues a follow-up when the target run is still active
// (without cancelling, pausing, or altering the active run) or prepares the
// continuation approval when the target has finalized.
func (m *Model) handleSteerSubmit() (tea.Model, tea.Cmd) {
	target := m.steerTarget
	if target == nil {
		return m, m.setError("No run selected to follow up on")
	}
	if m.run != nil && m.run.ID == target.ID {
		target = m.run
		m.steerTarget = target
	}
	if targetLive := m.activeRun; targetLive != nil && targetLive.ID == target.ID && m.steerTargetLive(targetLive) {
		target = targetLive
		m.steerTarget = target
	}
	val := strings.TrimSpace(m.steerComposer.Value())
	if m.steerTargetLive(target) {
		if val == "" {
			return m, m.setError("Type a follow-up first — enter queues it without interrupting the active run")
		}
		return m.queueLiveFollowUp(target, val)
	}
	if m.steerWaitRunID == target.ID {
		m.steerWaitRunID = ""
	}
	if val == "" {
		return m, m.setError("Type a follow-up or change of direction first")
	}
	return m.applySteerFollowUp(target, val)
}

// queueLiveFollowUp persists and authorizes a follow-up for an active run. It
// leaves execution, evidence collection, and Git finalization untouched and
// never runs planning until queueAfterRunFinalized sees the authoritative
// predecessor completion.
func (m *Model) queueLiveFollowUp(target *state.Run, val string) (tea.Model, tea.Cmd) {
	item, updated, _, err := m.enqueueAuthorizedLiveFollowUp(val)
	if err != nil {
		// Keep the draft so a transient store failure never loses typed work.
		return m, m.setError("Queue follow-up: " + err.Error())
	}
	m.steerWaitRunID = ""
	m.steerComposer.Reset()
	m.steerComposer.Focus(true)
	waiting := queuePendingCount(updated)
	label := redact.SanitizeLine(target.ID)
	phase := "after run " + label + " finalizes"
	if !m.isActiveRun(target) && m.finalizing {
		phase = "after finalization completes"
	}
	m.qNotices = appendNotice(m.qNotices, fmt.Sprintf("queued follow-up #%s — %d waiting; starts %s", redact.SanitizeLine(item.ID), waiting, phase))
	msg := fmt.Sprintf("Queued follow-up #%s — %d waiting; starts %s (active run continues unchanged)", redact.SanitizeLine(item.ID), waiting, phase)
	return m, m.setStatus(msg)
}

// applySteerFollowUp refines the operator's ordinary-language follow-up with
// the selected planner using sanitized source-run evidence and original
// intent, without mutating the source run. The refined brief lands in the
// editable brief screen; approval remains the only launch point.
func (m *Model) applySteerFollowUp(target *state.Run, followUp string) (tea.Model, tea.Cmd) {
	if target == nil {
		return m, m.setError("No run selected to follow up on")
	}
	followUp = strings.TrimSpace(redact.Clean(followUp))
	if followUp == "" {
		return m, m.setError("Type a follow-up or change of direction first")
	}
	prevPending := m.pendingResume
	prevBrief, prevPlannerBrief := m.brief, m.plannerBrief
	prevTranscript := m.transcript
	m.captureSteerContext()
	m.pendingResume = target
	if err := m.adoptSteerContext(target); err != nil {
		m.restoreSteerContext()
		m.pendingResume = prevPending
		return m, m.setError("prepare follow-up workspace: " + err.Error())
	}
	m.steerFollowUp = followUp
	m.followUpOriginal = followUp
	m.followUpBaseline = redact.Clean(steerApprovedPrompt(target))
	if target.Brief != nil {
		m.followUpSourceBrief = cloneBriefPtr(target.Brief)
	} else {
		m.followUpSourceBrief = nil
	}
	m.followUpContext = m.buildFollowUpContext(target)
	m.brief = nil
	m.plannerBrief = nil
	m.prevPlannerBrief = nil
	m.briefUndo = nil
	m.briefVersion++
	m.approvalScroll = 0
	// Reset stale approval: the new fingerprint will bind the refined brief,
	// follow-up, source run, and recomputed continuation decision.
	m.approvalHash = ""
	m.approvalDirty = false
	m.approvalReason = ""
	m.transcript = []planner.Turn{{Role: "user", Text: followUp}}
	m.syncSteeringContinuation()
	// Keep the typed draft in m.steerComposer so cancelling planning/brief
	// returns to the follow-up screen with the correction preserved.
	m.steerComposer.Focus(false)
	m.errMsg = ""
	cmd := m.startPlanning(false, followUp)
	if m.mode != ModeThinking {
		// Planner/context setup failed; preserve the draft and source state.
		m.restoreSteerContext()
		m.resetFollowUpEdition()
		m.pendingResume = prevPending
		m.brief, m.plannerBrief = prevBrief, prevPlannerBrief
		m.transcript = prevTranscript
		m.mode = ModeSteer
		m.steerComposer.Focus(true)
		return m, cmd
	}
	return m, tea.Batch(cmd, m.setStatus("Refining follow-up with "+m.planner+" from sanitized evidence…"))
}

// steerDelta returns added/removed prompt lines between the approved prompt
// and the prospective continuation prompt.
func steerDelta(oldText, newText string) (lines []string, added, removed int) {
	for _, l := range brief.DiffLines(oldText, newText) {
		switch l.Op {
		case '+':
			added++
			lines = append(lines, "+ "+redact.SanitizeLine(l.Text))
		case '-':
			removed++
			lines = append(lines, "- "+redact.SanitizeLine(l.Text))
		}
	}
	return lines, added, removed
}

// summaryNeedsRebuild detects missing or legacy cached summaries so the
// follow-up evidence view and refinement context get the current fields.
func summaryNeedsRebuild(s *state.RunSummary) bool {
	if s == nil {
		return true
	}
	if s.Outcome == "" && len(s.NextActions) == 0 {
		return true
	}
	return strings.TrimSpace(s.Elapsed) == ""
}

func (m *Model) steerSummary(target *state.Run) *state.RunSummary {
	if target == nil {
		return nil
	}
	if summaryNeedsRebuild(target.Summary) {
		target.Summary = target.BuildSummary(m.now())
		m.saveRunSnapshot(target)
	}
	return target.Summary
}

func (m *Model) scrollSteerBy(delta int) {
	m.steerScroll += delta
	if m.steerScroll < 0 {
		m.steerScroll = 0
	}
}

func (m *Model) updateSteer(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+d" {
		m.steerDetailed = !m.steerDetailed
		if m.steerDetailed {
			return m, m.setStatus("Detailed technical follow-up view — ctrl+d returns to the simple view")
		}
		return m, m.setStatus("Simple follow-up view — ctrl+d opens the detailed technical view")
	}
	if m.steerShowPrompt {
		// Prompt inspect is read-only: printable keys never edit the hidden
		// follow-up draft and enter never submits.
		switch key {
		case "esc", "ctrl+p":
			m.steerShowPrompt = false
			m.steerScroll = 0
			m.steerComposer.Focus(true)
			return m, m.setStatus("Approved prompt inspect closed — back to follow up")
		case "pgup":
			m.scrollSteerBy(-8)
		case "pgdown", " ":
			m.scrollSteerBy(8)
		case "up", "k":
			m.scrollSteerBy(-1)
		case "down", "j":
			m.scrollSteerBy(1)
		case "home":
			m.steerScroll = 0
		case "end":
			m.steerScroll = 1 << 20
		}
		return m, nil
	}
	switch key {
	case "esc":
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
		m.errMsg = ""
		return m, nil
	case "ctrl+p":
		m.steerShowPrompt = true
		m.steerScroll = 0
		return m, m.setStatus("Inspecting full approved prompt")
	case "pgup":
		m.scrollSteerBy(-8)
		return m, nil
	case "pgdown":
		m.scrollSteerBy(8)
		return m, nil
	case "up":
		m.scrollSteerBy(-1)
		return m, nil
	case "down":
		m.scrollSteerBy(1)
		return m, nil
	case "home":
		m.steerScroll = 0
		return m, nil
	case "end":
		m.steerScroll = 1 << 20
		return m, nil
	}
	if m.steerComposer.HandleKey(msg) {
		return m.handleSteerSubmit()
	}
	return m, nil
}

func (m *Model) steerAddQueueLines(body []string, width int) []string {
	if m.qState == nil || !m.queueHasLiveWork(m.qState) {
		return body
	}
	lines := m.queueStatusViewLines(width)
	if len(lines) == 0 {
		return body
	}
	style := m.st.Text.Render
	if m.qState.Paused || queueNeedsAttention(m.qState) {
		style = m.st.Warning.Render
	}
	for _, l := range lines {
		body = append(body, style(clipANSI(l, width)))
	}
	body = append(body, m.st.Subtle.Render(clipPlain("Review, edit, reorder, or remove queued follow-ups in /queue.", width)))
	return body
}

func (m *Model) steerApprovalLines(target *state.Run, width int) []string {
	var lines []string
	resetLine := "Approval reset — a new approval is required before launch"
	if target.ApprovalHash != "" {
		resetLine = "Approval reset — previous approval " + shortHash(target.ApprovalHash) + " is not reused; a new approval is required before launch"
	}
	for _, l := range wrapPlain(resetLine, width) {
		lines = append(lines, m.st.Muted.Render(l))
	}
	modeNote := "Manual review — each refined follow-up pauses for your explicit approval before launch."
	if m.handsFreeEnabled() {
		modeNote = "Hands-free — each refined follow-up auto-approves under the authorized batch consent."
	}
	for _, l := range wrapPlain(modeNote, width) {
		lines = append(lines, m.st.Subtle.Render(l))
	}
	return lines
}

func (m *Model) steerSummaryInline(body []string, width int, heading string, items []string, limit int, style func(string) string) []string {
	clean := sanitizeSummaryLines(items, 0)
	if len(clean) == 0 {
		return body
	}
	extra := 0
	if limit > 0 && len(clean) > limit {
		extra = len(clean) - limit
		clean = clean[:limit]
	}
	text := "  " + heading + ": " + strings.Join(clean, "; ")
	if extra > 0 {
		text += fmt.Sprintf(" … +%d more (ctrl+d details)", extra)
	}
	for _, l := range wrapPlain(text, width) {
		body = append(body, style(clipANSI(l, width)))
	}
	return body
}

func (m *Model) viewSteer() string {
	width := max(10, m.w)
	target := m.steerTarget
	if target == nil {
		target = m.run
	}
	if target == nil {
		return m.frame([]string{m.st.Muted.Render("No run loaded to steer.")}, "esc back")
	}
	if m.run != nil && m.run.ID == target.ID && m.run != target {
		target = m.run
		m.steerTarget = target
	}
	oldPrompt := steerApprovedPrompt(target)
	if m.steerShowPrompt {
		return m.viewSteerPrompt(target, oldPrompt, width)
	}
	followUp := strings.TrimSpace(m.steerComposer.Value())
	previewPrompt, resume, reason, _ := m.previewSteeringPrompt(target, followUp)
	live := m.steerTargetLive(target)
	waiting := m.steerWaitRunID == target.ID

	body := []string{m.st.Title.Render("Follow up · " + redact.SanitizeLine(target.ID))}
	status := string(target.Status)
	if live {
		status = "active (live — follow-up queues until finalization)"
	}
	body = append(body, clipANSI(m.st.Muted.Render(clipPlain(fmt.Sprintf("%s · model %s · workspace %s · prompt %s",
		redact.SanitizeLine(status), orDash(redact.SanitizeLine(target.ExecutorModel)),
		orDash(redact.SanitizeLine(target.Workspace)), orDash(shortHash(orEmpty(target.PromptHash, event.Hash(oldPrompt))))), width)), width))
	if target.ResumeOf != "" {
		line := "Continuation of " + redact.SanitizeLine(target.ResumeOf)
		if target.FollowUp != "" {
			line = "Follow up of " + redact.SanitizeLine(target.ResumeOf)
		}
		if target.Continuation != "" {
			line += " (" + redact.SanitizeLine(target.Continuation) + ")"
		}
		if target.FollowUp != "" {
			line += " · follow-up: " + redact.SanitizeLine(target.FollowUp)
		}
		for _, l := range wrapPlain(line, width) {
			body = append(body, m.st.Subtle.Render(l))
		}
	}
	viewToggle := "View: simple · ctrl+d detailed technical view"
	if m.steerDetailed {
		viewToggle = "View: detailed technical · ctrl+d simple view"
	}
	body = append(body, m.st.Subtle.Render(clipPlain(viewToggle, width)))
	body = m.steerAddQueueLines(body, width)

	if live {
		warn := "▲ Active run is still running — enter queues and authorizes this follow-up without interrupting it; it is dispatched only after process exit, stream drain, evidence, and Git finalization (manual approval still applies). The active run continues unchanged."
		if waiting && m.running {
			warn = "◆ Waiting for active run finalization — queued follow-ups start only after process exit, stream drain, evidence, and Git finalization; no early launch."
		} else if waiting {
			warn = "◆ Waiting for run finalization — queued follow-ups start only after termination and finalization complete."
		}
		for _, l := range wrapPlain(warn, width) {
			body = append(body, m.st.Warning.Render(l))
		}
	}

	// Follow-up composer stays near the top in both views.
	body = append(body, clipANSI(m.st.Heading.Render("Follow up · ordinary-language correction"), width))
	helper := "Planner " + m.planner + " refines sanitized evidence; changes shown before approval."
	if live {
		helper = "Queued without interrupting the active run; planner " + m.planner + " refines it after finalization and changes are shown before approval."
	}
	for _, l := range wrapPlain(helper, width) {
		body = append(body, m.st.Muted.Render(l))
	}
	compLines := strings.Split(m.steerComposer.View(m.st), "\n")
	for i, l := range compLines {
		prefix := m.st.Subtle.Render("│ ")
		if m.steerComposer.Focused() && i == 0 {
			prefix = m.st.Accent.Render("▸ ")
		}
		body = append(body, prefix+l)
	}

	modeLine := "Fresh continuation — " + reason
	modeStyle := m.st.Warning.Render
	if resume {
		modeLine = "Session resume — " + reason
		modeStyle = m.st.Accent.Render
	}
	sum := m.steerSummary(target)
	if !m.steerDetailed {
		// Concise plain-language default: outcome, unresolved items, the
		// continuation mode, and the critical approval requirement. Detailed
		// evidence stays one toggle away.
		// Keep the continuation mode and approval requirement visible without
		// scrolling; they are critical in both views.
		for _, l := range wrapPlain(modeLine, width) {
			body = append(body, modeStyle(l))
		}
		body = append(body, m.steerApprovalLines(target, width)...)
		if sum != nil {
			body = append(body, clipANSI(m.st.Heading.Render("Run outcome"), width))
			outcome := redact.SanitizeLine(sum.Outcome)
			if strings.TrimSpace(outcome) == "" {
				outcome = redact.SanitizeLine(sum.Headline)
			}
			for _, l := range wrapPlain(outcome, width) {
				body = append(body, m.st.Text.Render(l))
			}
			body = m.steerSummaryInline(body, width, "Remaining / unresolved", sum.Remaining, 2, func(s string) string { return m.st.Warning.Render(s) })
			body = m.steerSummaryInline(body, width, "Failed", sum.Failed, 2, func(s string) string { return m.st.Danger.Render(s) })
			body = m.steerSummaryInline(body, width, "Blocked", sum.Blocked, 2, func(s string) string { return m.st.Warning.Render(s) })
			body = m.steerSummaryInline(body, width, "Next actions", sum.NextActions, 2, func(s string) string { return m.st.Subtle.Render(s) })
		}
		body = append(body, m.st.Subtle.Render(clipPlain("ctrl+d shows verified Git paths/commits, continuation plan, prompt delta, and the approved prompt.", width)))
	} else {
		// Verified outcome of the original run: changes/tests/commits/remaining/
		// tokens/next actions. The original run itself is preserved.
		if sum != nil {
			body = append(body, clipANSI(m.st.Heading.Render("Verified work · original run preserved"), width))
			for _, l := range wrapPlain(redact.SanitizeLine(sum.Outcome), width) {
				body = append(body, m.st.Text.Render(l))
			}
			addInline := func(heading string, items []string, limit int, style func(string) string) {
				clean := sanitizeSummaryLines(items, 0)
				if len(clean) == 0 {
					body = append(body, m.st.Muted.Render(clipPlain("  "+heading+": none observed", width)))
					return
				}
				extra := 0
				if limit > 0 && len(clean) > limit {
					extra = len(clean) - limit
					clean = clean[:limit]
				}
				text := "  " + heading + ": " + strings.Join(clean, "; ")
				if extra > 0 {
					text += fmt.Sprintf(" … +%d more in /summary", extra)
				}
				for _, l := range wrapPlain(text, width) {
					body = append(body, style(clipANSI(l, width)))
				}
			}
			addInline("Completed (observed)", sum.Completed, 3, func(s string) string { return m.st.Text.Render(s) })
			addInline("Remaining / unresolved", sum.Remaining, 3, func(s string) string { return m.st.Warning.Render(s) })
			addInline("Failed", sum.Failed, 2, func(s string) string { return m.st.Danger.Render(s) })
			addInline("Blocked", sum.Blocked, 2, func(s string) string { return m.st.Warning.Render(s) })
			addInline("Tests (reported)", sum.TestResults, 3, func(s string) string { return m.st.Text.Render(s) })
			addInline("Git-verified paths & hashes", sum.GitPaths, 3, func(s string) string { return m.st.Subtle.Render(s) })
			if len(sum.Commits) > 0 {
				addInline("Commits", sum.Commits, 2, func(s string) string { return m.st.Subtle.Render(s) })
			}
			if len(sum.Uncommitted) > 0 {
				addInline("Uncommitted paths", sum.Uncommitted, 2, func(s string) string { return m.st.Subtle.Render(s) })
			}
			addInline("Next actions", sum.NextActions, 3, func(s string) string { return m.st.Subtle.Render(s) })
		}

		// Continuation plan and safe barrier.
		body = append(body, clipANSI(m.st.Heading.Render("Continuation plan"), width))
		if live && waiting && m.running {
			for _, l := range wrapPlain("◆ Waiting for active run — queued follow-ups start only after termination, stream drain, evidence, and Git finalization.", width) {
				body = append(body, m.st.Warning.Render(l))
			}
		} else if live && waiting {
			for _, l := range wrapPlain("◆ Waiting for run finalization — no revision or continuation starts before termination completes.", width) {
				body = append(body, m.st.Warning.Render(l))
			}
		}
		for _, l := range wrapPlain(modeLine, width) {
			body = append(body, modeStyle(l))
		}
		if resume {
			for _, l := range wrapPlain("Resume session "+redact.SanitizeLine(target.SessionID)+" — approving the refined prompt reuses it in the same workspace/model; changing either falls back to fresh.", width) {
				body = append(body, m.st.Subtle.Render(l))
			}
		}
		body = append(body, m.steerApprovalLines(target, width)...)

		// Live delta preview against the approved source prompt.
		body = append(body, clipANSI(m.st.Heading.Render("Prompt delta · vs approved source prompt"), width))
		if previewPrompt == "" {
			body = append(body, m.st.Muted.Render(clipPlain("Type a follow-up to preview added/removed lines against the approved prompt.", width)))
		} else {
			delta, added, removed := steerDelta(oldPrompt, previewPrompt)
			body = append(body, m.st.Muted.Render(clipPlain(fmt.Sprintf("+%d added · -%d removed line(s) (approval will show the exact prompt)", added, removed), width)))
			for i, l := range delta {
				if i >= 24 {
					body = append(body, m.st.Muted.Render(clipPlain(fmt.Sprintf("… %d more delta line(s) — approve to inspect the exact prompt", len(delta)-24), width)))
					break
				}
				style := m.st.Text.Render
				if strings.HasPrefix(l, "+ ") {
					style = m.st.Success.Render
				} else if strings.HasPrefix(l, "- ") {
					style = m.st.Warning.Render
				}
				for _, w := range wrapPlain(l, width) {
					body = append(body, style(clipANSI(w, width)))
				}
			}
		}

		// Inspectable approved prompt: ctrl+p opens the full scrollable prompt.
		promptLines := strings.Split(oldPrompt, "\n")
		body = append(body, clipANSI(m.st.Heading.Render(fmt.Sprintf("Approved prompt · %d line(s) · ctrl+p inspect full", len(promptLines))), width))
		shown := 0
		for _, l := range promptLines {
			if shown >= 4 {
				break
			}
			for _, w := range wrapPlain(redact.SanitizeLine(l), width) {
				if shown >= 4 {
					break
				}
				body = append(body, clipANSI(m.st.Text.Render(w), width))
				shown++
			}
		}
		if len(promptLines) > 4 {
			body = append(body, m.st.Muted.Render(clipPlain("… ctrl+p opens the full approved prompt", width)))
		}
	}

	mh := m.bodyHeight()
	if m.steerScroll < 0 {
		m.steerScroll = 0
	}
	win, off := viewport(body, m.steerScroll, mh)
	m.steerScroll = off
	if off > 0 && len(win) > 0 {
		win[0] = m.st.Subtle.Render(clipPlain("↑ more above — pgup", max(8, width)))
	}
	if off+mh < len(body) && len(win) > 0 {
		win[len(win)-1] = m.st.Subtle.Render(clipPlain("↓ more below — pgdown", max(8, width)))
	}
	viewLabel := "ctrl+d details"
	if m.steerDetailed {
		viewLabel = "ctrl+d simple view"
	}
	hints := "enter refine follow-up with planner · " + viewLabel + " · ctrl+p inspect prompt · ctrl+j newline · pgup/pgdn scroll · esc back"
	if live {
		hints = "enter queue follow-up (run continues) · " + viewLabel + " · ctrl+p inspect prompt · ctrl+j newline · pgup/pgdn scroll · esc back"
	}
	if live && waiting {
		hints = "waiting for finalization — no early launch · " + viewLabel + " · ctrl+p inspect prompt · pgup/pgdn scroll · esc back"
	}
	return m.frame(win, hints)
}

func (m *Model) viewSteerPrompt(target *state.Run, prompt string, width int) string {
	body := []string{m.st.Title.Render("Approved prompt · " + redact.SanitizeLine(target.ID))}
	body = append(body, clipANSI(m.st.Muted.Render(clipPlain("Exact single execution prompt approved and sent; prompt hash "+orDash(shortHash(orEmpty(target.PromptHash, event.Hash(prompt))))+" · read-only inspect", width)), width))
	if target.ResumeOf != "" {
		prefix := "Continuation of "
		if target.FollowUp != "" {
			prefix = "Follow up of "
		}
		line := prefix + redact.SanitizeLine(target.ResumeOf)
		if target.Continuation != "" {
			line += " (" + redact.SanitizeLine(target.Continuation) + ")"
		}
		if target.FollowUp != "" {
			line += " · follow-up: " + redact.Clean(target.FollowUp)
		}
		for _, l := range wrapPlain(line, width) {
			body = append(body, m.st.Subtle.Render(l))
		}
	}
	body = append(body, "")
	for _, l := range strings.Split(prompt, "\n") {
		for _, w := range wrapPlain(redact.SanitizeLine(l), width) {
			body = append(body, clipANSI(m.st.Text.Render(w), width))
		}
	}
	mh := m.bodyHeight()
	if m.steerScroll < 0 {
		m.steerScroll = 0
	}
	win, off := viewport(body, m.steerScroll, mh)
	m.steerScroll = off
	if off > 0 && len(win) > 0 {
		win[0] = m.st.Subtle.Render(clipPlain("↑ more above — pgup", max(8, width)))
	}
	if off+mh < len(body) && len(win) > 0 {
		win[len(win)-1] = m.st.Subtle.Render(clipPlain("↓ more below — pgdown", max(8, width)))
	}
	return m.frame(win, "pgup/pgdn scroll · ctrl+p or esc back to steering")
}

func shortHash(h string) string {
	h = strings.TrimSpace(h)
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func orEmpty(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}
