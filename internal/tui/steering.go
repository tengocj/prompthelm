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
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
)

// clearSteeringState resets continuation-specific workflow state so a new task
// never inherits a prior follow-up or waiting marker.
func (m *Model) clearSteeringState() {
	m.steerFollowUp = ""
	m.continuationMode = ""
	m.continuationReason = ""
	m.steerTarget = nil
	m.steerWaitRunID = ""
	m.steerShowPrompt = false
	m.steerReturn = ""
	m.steerScroll = 0
	m.steerComposer.Reset()
	m.steerComposer.Focus(false)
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
// injection is not supported by the runner, so an active run is stopped and
// waited on explicitly before any revision or continuation is prepared.
func (m *Model) openSteer(ret Mode) (tea.Model, tea.Cmd) {
	target := m.run
	if target == nil {
		target = m.activeRun
	}
	if target == nil {
		return m, m.setError("No run to steer yet — run or open a task first")
	}
	if m.run == nil {
		m.run = target
	}
	if ret != ModeSummary && ret != ModeRunning {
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
		return m, m.setStatus("Waiting for run " + redact.SanitizeLine(target.ID) + " to terminate before revising")
	case m.steerTargetLive(target):
		return m, m.setStatus("Live injection unsupported — enter stops this run and waits for termination before continuing")
	default:
		return m, m.setStatus("Review the approved prompt and verified work, then enter a follow-up to continue")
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
	return true, "same workspace and model; resumes recorded OpenCode session " + redact.SanitizeLine(session) + " without replay"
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
	b := m.buildSteerBriefWith(target, followUp, m.settingsForWorkspace(ws))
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

// handleSteerSubmit either stops/waits for a live target run or prepares the
// continuation approval. Repeated enter while waiting never launches a second
// run or revises before termination.
func (m *Model) handleSteerSubmit() (tea.Model, tea.Cmd) {
	target := m.steerTarget
	if target == nil {
		return m, m.setError("No run selected to steer")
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
		// enter stops and waits even before a follow-up is typed; revision and
		// launch always wait for termination/finalization.
		if m.steerWaitRunID != target.ID {
			m.steerWaitRunID = target.ID
			m.errMsg = ""
			note := "enter waits for termination before revising"
			if val == "" {
				note = "type a follow-up after termination, then press enter to continue"
			}
			if m.running && m.activeRun != nil && m.activeRun.ID == target.ID {
				m.cancelActiveRun()
				m.status = "Stopping run " + redact.SanitizeLine(target.ID) + " — live injection unsupported; waiting for termination (" + note + ")"
				return m, nil
			}
			m.status = "Waiting for run " + redact.SanitizeLine(target.ID) + " to finish finalizing before revising (" + note + ")"
			return m, nil
		}
		return m, m.setStatus("Waiting for run " + redact.SanitizeLine(target.ID) + " to terminate — enter will not launch early")
	}
	if m.steerWaitRunID == target.ID {
		m.steerWaitRunID = ""
	}
	if val == "" {
		return m, m.setError("Type a follow-up or change of direction first")
	}
	return m.applySteerFollowUp(target, val)
}

// applySteerFollowUp builds a new continuation from the target run without
// mutating the original run, resets stale approval, and opens fresh approval.
func (m *Model) applySteerFollowUp(target *state.Run, followUp string) (tea.Model, tea.Cmd) {
	if target == nil {
		return m, m.setError("No run selected to steer")
	}
	followUp = strings.TrimSpace(redact.Clean(followUp))
	if followUp == "" {
		return m, m.setError("Type a follow-up or change of direction first")
	}
	prevPending := m.pendingResume
	m.pendingResume = target
	if err := m.adoptSteerContext(target); err != nil {
		m.pendingResume = prevPending
		return m, m.setError("prepare steering workspace: " + err.Error())
	}
	m.steerFollowUp = followUp
	m.brief = m.buildSteerBrief(target, followUp)
	m.plannerBrief = cloneBriefPtr(m.brief)
	m.prevPlannerBrief = nil
	m.briefUndo = nil
	m.briefVersion++
	m.approvalScroll = 0
	// Reset stale approval: the new fingerprint binds the follow-up, the
	// source run, and the recomputed session/fresh continuation decision.
	m.approvalHash = ""
	m.approvalDirty = false
	m.approvalReason = ""
	m.syncSteeringContinuation()
	m.prompt = m.executionPrompt()
	m.steerComposer.Reset()
	m.steerComposer.Focus(false)
	m.enterApproval()
	if m.mode != ModeApproval {
		return m, m.setError("could not open approval for the steering continuation")
	}
	return m, m.setStatus("Steering follow-up prepared — previous approval reset; review and approve the new exact prompt")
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

func (m *Model) steerSummary(target *state.Run) *state.RunSummary {
	if target == nil {
		return nil
	}
	if target.Summary == nil || (target.Summary.Outcome == "" && len(target.Summary.NextActions) == 0) {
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
	if m.steerShowPrompt {
		// Prompt inspect is read-only: printable keys never edit the hidden
		// follow-up draft and enter never submits.
		switch key {
		case "esc", "ctrl+p":
			m.steerShowPrompt = false
			m.steerScroll = 0
			m.steerComposer.Focus(true)
			return m, m.setStatus("Approved prompt inspect closed — back to steering")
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

	body := []string{m.st.Title.Render("Steer run " + redact.SanitizeLine(target.ID))}
	status := string(target.Status)
	if live {
		status = "running (live — no injection channel)"
	}
	body = append(body, clipANSI(m.st.Muted.Render(clipPlain(fmt.Sprintf("%s · model %s · workspace %s · prompt %s",
		redact.SanitizeLine(status), orDash(redact.SanitizeLine(target.ExecutorModel)),
		orDash(redact.SanitizeLine(target.Workspace)), orDash(shortHash(orEmpty(target.PromptHash, event.Hash(oldPrompt))))), width)), width))
	if target.ResumeOf != "" {
		line := "Continuation of " + redact.SanitizeLine(target.ResumeOf)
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

	// Follow-up composer.
	body = append(body, clipANSI(m.st.Heading.Render("Follow-up / change of direction"), width))
	body = append(body, m.st.Muted.Render(clipPlain("Appended to the approved brief; completed work is not replayed.", width)))
	compLines := strings.Split(m.steerComposer.View(m.st), "\n")
	for i, l := range compLines {
		prefix := m.st.Subtle.Render("│ ")
		if m.steerComposer.Focused() && i == 0 {
			prefix = m.st.Accent.Render("▸ ")
		}
		body = append(body, prefix+l)
	}

	// Verified outcome of the original run: changes/tests/commits/remaining/
	// tokens/next actions. The original run itself is preserved.
	sum := m.steerSummary(target)
	if sum != nil {
		body = append(body, clipANSI(m.st.Heading.Render("Verified work · original run preserved"), width))
		for _, l := range wrapPlain(redact.SanitizeLine(sum.Outcome), width) {
			body = append(body, m.st.Text.Render(l))
		}
		addSteerList := func(heading string, items []string, limit int, style func(string) string) {
			if len(items) == 0 {
				body = append(body, m.st.Muted.Render(clipPlain("  "+heading+": none observed", width)))
				return
			}
			body = append(body, clipANSI(m.st.Subtle.Render(clipPlain("  "+heading+":", width)), width))
			for i, it := range items {
				if i >= limit {
					body = append(body, clipANSI(m.st.Muted.Render(clipPlain(fmt.Sprintf("    … %d more in /summary", len(items)-limit), width)), width))
					break
				}
				for _, l := range wrapPlain("    • "+redact.SanitizeLine(it), width) {
					body = append(body, style(clipANSI(l, width)))
				}
			}
		}
		addSteerList("Completed (observed)", sum.Completed, 6, func(s string) string { return m.st.Text.Render(s) })
		addSteerList("Remaining / unresolved", sum.Remaining, 6, func(s string) string { return m.st.Warning.Render(s) })
		if sum.Usage != "" {
			for _, l := range wrapPlain("  Tokens: "+redact.SanitizeLine(sum.Usage), width) {
				body = append(body, m.st.Muted.Render(clipPlain(l, width)))
			}
		}
		addSteerList("Next actions", sum.NextActions, 4, func(s string) string { return m.st.Subtle.Render(s) })
	}

	// Continuation plan and safe stop barrier.
	body = append(body, clipANSI(m.st.Heading.Render("Continuation plan"), width))
	switch {
	case live && waiting && m.running:
		for _, l := range wrapPlain("◆ Stopping run — live injection unsupported; waiting for process termination and finalization before revising. Original run is being preserved as its own record.", width) {
			body = append(body, m.st.Warning.Render(l))
		}
	case live && waiting:
		for _, l := range wrapPlain("◆ Waiting for run finalization — no revision or continuation starts before termination completes.", width) {
			body = append(body, m.st.Warning.Render(l))
		}
	case live:
		for _, l := range wrapPlain("▲ Live injection unsupported — enter stops this run and waits for termination before revising/continuing.", width) {
			body = append(body, m.st.Warning.Render(l))
		}
	}
	modeLine := "Fresh continuation — " + reason
	modeStyle := m.st.Warning.Render
	if resume {
		modeLine = "Session resume — " + reason
		modeStyle = m.st.Accent.Render
	}
	for _, l := range wrapPlain(modeLine, width) {
		body = append(body, modeStyle(l))
	}
	resetLine := "Approval reset — previous approval is not reused; a new approval is required before launch"
	if target.ApprovalHash != "" {
		resetLine = "Approval reset — previous approval " + shortHash(target.ApprovalHash) + " is not reused; a new approval is required before launch"
	}
	for _, l := range wrapPlain(resetLine, width) {
		body = append(body, m.st.Muted.Render(l))
	}

	// Live delta preview against the approved prompt.
	body = append(body, clipANSI(m.st.Heading.Render("Prompt delta · vs approved prompt"), width))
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
	hints := "enter stop & wait / prepare follow-up · ctrl+j newline · ctrl+p inspect prompt · pgup/pgdn scroll · esc back"
	if live && waiting {
		hints = "waiting for termination · ctrl+p inspect prompt · pgup/pgdn scroll · esc back"
	}
	return m.frame(win, hints)
}

func (m *Model) viewSteerPrompt(target *state.Run, prompt string, width int) string {
	body := []string{m.st.Title.Render("Approved prompt · " + redact.SanitizeLine(target.ID))}
	body = append(body, clipANSI(m.st.Muted.Render(clipPlain("Exact single execution prompt approved and sent; prompt hash "+orDash(shortHash(orEmpty(target.PromptHash, event.Hash(prompt))))+" · read-only inspect", width)), width))
	if target.ResumeOf != "" {
		line := "Continuation of " + redact.SanitizeLine(target.ResumeOf)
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
