package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/planner"
	"github.com/prompthelm/prompthelm/internal/redact"
)

// resetPlanningLifecycle clears per-turn observed planning state so no signal,
// warning, retry, or stage from a previous turn leaks into the next one.
func (m *Model) resetPlanningLifecycle() {
	m.planEvents = nil
	m.planSignals = map[string]bool{}
	m.planLastSig = time.Time{}
	m.planFirstSig = time.Time{}
	m.planStage = map[string]string{}
	m.planStageOrd = nil
	m.planWarnings = nil
	m.planRetries = 0
	m.planTools = 0
}

// observePlanningEvent folds one normalized planner stream event into the
// live lifecycle view. Duplicate provider events (same explicit ID or same
// semantic payload) are ignored rather than repeated; late events are already
// filtered by request ID before reaching here.
func (m *Model) observePlanningEvent(ev event.Event) {
	if m.planSignals == nil {
		m.planSignals = map[string]bool{}
	}
	key := strings.TrimSpace(ev.ID)
	if key == "" {
		key = string(ev.Type) + "\x00" + ev.Source + "\x00" + ev.Name + "\x00" + ev.Status + "\x00" + ev.Text
	}
	if m.planSignals[key] {
		return
	}
	m.planSignals[key] = true
	now := m.now()
	if m.planFirstSig.IsZero() {
		m.planFirstSig = now
	}
	m.planLastSig = now

	if ev.Type == event.Retry {
		m.planRetries++
	}
	if ev.Type == event.ToolStarted || ev.Type == event.ToolCompleted || ev.Type == event.ToolFailed {
		m.planTools++
	}
	if stage := dataString(ev.Data, "stage"); stage != "" {
		if m.planStage == nil {
			m.planStage = map[string]string{}
		}
		state := dataString(ev.Data, "state")
		if state == "" {
			state = ev.Status
		}
		if state == "" {
			state = "observed"
		}
		if _, ok := m.planStage[stage]; !ok {
			m.planStageOrd = append(m.planStageOrd, stage)
		}
		m.planStage[stage] = state
	}
	if ev.Type == event.Error || ev.Type == event.Retry || ev.Name == "deprecation" {
		text := strings.TrimSpace(redact.SanitizeLine(firstNonEmptyText(ev.Text, ev.Name, string(ev.Type))))
		if text != "" {
			dup := false
			for _, w := range m.planWarnings {
				if w == text {
					dup = true
					break
				}
			}
			if !dup {
				m.planWarnings = append(m.planWarnings, text)
				if len(m.planWarnings) > 4 {
					m.planWarnings = m.planWarnings[len(m.planWarnings)-4:]
				}
			}
		}
	}

	text := strings.TrimSpace(redact.SanitizeLine(ev.Text))
	if text == "" {
		text = strings.TrimSpace(redact.SanitizeLine(firstNonEmptyText(ev.Name, ev.Status, string(ev.Type))))
	}
	if text == "" {
		return
	}
	ts := ev.Time
	if ts.IsZero() {
		ts = now
	}
	line := formatClock(ts) + " " + string(ev.Type) + " " + text
	// Keep the newest observations while avoiding adjacent exact repeats.
	if n := len(m.planEvents); n > 0 && m.planEvents[n-1] == line {
		return
	}
	m.planEvents = append(m.planEvents, line)
	if len(m.planEvents) > 8 {
		m.planEvents = m.planEvents[len(m.planEvents)-8:]
	}
}

func dataString(data map[string]any, key string) string {
	if data == nil {
		return ""
	}
	v, ok := data[key]
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func firstNonEmptyText(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// plannerLifecycleProfile names planner-specific execution distinctions so the
// operator can tell how Codex, Claude, and the offline demo differ while waiting.
func (m *Model) plannerLifecycleProfile() (headline, mode string) {
	switch m.planner {
	case "codex":
		return "Codex CLI", "codex exec --json · read-only sandbox · isolated directory · auth reused from existing login"
	case "claude":
		return "Claude Code", "claude -p · stream-json · read-only plan mode (Read/Glob/Grep) · isolated directory"
	case "demo":
		return "Demo planner", "offline deterministic script · no CLI, model call, or network"
	default:
		return m.planner, "read-only · isolated directory"
	}
}

// planningLifecycleLines renders observed planning stages without inventing
// percentages or hidden progress. Every state is derived from events or the
// local elapsed clock.
func (m *Model) planningLifecycleLines(width int, now time.Time) []string {
	width = max(12, width)
	elapsed := time.Duration(0)
	if !m.planElapsed.IsZero() {
		elapsed = now.Sub(m.planElapsed)
		if elapsed < 0 {
			elapsed = 0
		}
	}
	headline, mode := m.plannerLifecycleProfile()
	launchGlyph := m.st.Subtle.Render("○")
	launchText := "Launch " + headline + " — pending until observed"
	if m.planningLaunchObserved() {
		launchGlyph = m.st.Success.Render("✓")
		launchText = "Launch " + headline
	}
	lines := []string{
		m.st.Heading.Render("Planning lifecycle"),
		m.st.Success.Render("✓") + " " + m.st.Text.Render("Request prepared") + m.st.Subtle.Render(clipPlain(" · context "+fmt.Sprintf("%d file(s)", len(m.selected))+" · isolated read-only copy", max(8, width-22))),
		launchGlyph + " " + m.st.Text.Render(launchText) + m.st.Subtle.Render(clipPlain(" · "+mode, max(8, width-20-len(headline)))),
	}
	signalCount := len(m.planSignals)
	switch {
	case signalCount == 0:
		wait := elapsed.Round(time.Second)
		lines = append(lines, m.st.Accent.Render("●")+" "+m.st.Text.Render("Waiting for first observed planner signal")+m.st.Subtle.Render(fmt.Sprintf(" · %s since start", wait)))
		// Explicit silent-wait diagnostics: never pretend progress occurred.
		if elapsed >= 5*time.Second {
			lines = append(lines, m.st.Warning.Render("▲")+" "+m.st.Warning.Render(clipPlain(
				fmt.Sprintf("Silent wait %s — no planner output yet; may be reading context or waiting on auth/input · esc cancels, keeps draft", wait.Round(time.Second)),
				width-2)))
		}
	case m.mode == ModeThinking:
		since := now.Sub(m.planLastSig).Round(time.Second)
		if since < 0 {
			since = 0
		}
		detail := fmt.Sprintf("%d observed event(s)", signalCount)
		if m.planTools > 0 {
			detail += fmt.Sprintf(" · %d tool event(s)", m.planTools)
		}
		if m.planRetries > 0 {
			detail += fmt.Sprintf(" · %d retry notice(s)", m.planRetries)
		}
		detail += fmt.Sprintf(" · last signal %s ago", since)
		if since >= 5*time.Second {
			detail += " · waiting for next signal"
		}
		lines = append(lines, m.st.Accent.Render("●")+" "+m.st.Text.Render("Observing planner activity")+m.st.Subtle.Render(clipPlain(" · "+detail, max(8, width-30))))
	}
	if len(m.planStageOrd) > 0 {
		parts := make([]string, 0, len(m.planStageOrd))
		for _, st := range m.planStageOrd {
			parts = append(parts, st+": "+m.planStage[st])
		}
		lines = append(lines, m.st.Subtle.Render(clipPlain("Stages: "+strings.Join(parts, " · "), width)))
	}
	if len(m.planWarnings) > 0 {
		// Show every bounded unique warning/retry once, not one line per
		// duplicate event; the stored list is already capped at 4.
		for _, w := range m.planWarnings {
			lines = append(lines, m.st.Warning.Render(clipPlain("▲ "+w, width)))
		}
	}
	if _, ok := m.planStage[planner.StageValidatingReply]; !ok {
		// Parsing is implicit once the planner returns; only show it when the
		// adapter reports an explicit stage so short terminals keep activity visible.
		if m.bodyHeight() >= 24 {
			lines = append(lines, m.st.Subtle.Render("○ Parse structured reply — pending until the planner returns"))
		}
	}
	return lines
}

// planningLaunchObserved reports whether any planner lifecycle event proving
// the launch stage has been observed. Launch is never checked before evidence
// arrives.
func (m *Model) planningLaunchObserved() bool {
	for _, stage := range []string{
		planner.StageLaunching, planner.StageCLIStarted,
		planner.StageWaitingFirstResponse, planner.StageSessionStarted,
		planner.StageTurnStarted, planner.StageToolStarted,
		planner.StageToolCompleted, planner.StageToolFailed,
		planner.StageValidatingReply, planner.StageReady,
	} {
		if _, ok := m.planStage[stage]; ok {
			return true
		}
	}
	return false
}
