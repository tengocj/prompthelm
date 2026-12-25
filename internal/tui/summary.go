package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/app"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/state"
)

// updateSummary handles the persisted end-of-run summary and action menu.
func (m *Model) updateSummary(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q":
		ret := m.summaryReturn
		if ret == "" || ret == ModeSummary {
			ret = ModeRunning
		}
		m.mode = ret
		return m, nil
	case "enter", "v", "run":
		m.mode = ModeRunning
		return m, nil
	case "d":
		return m.executeCommandFrom("diff", ModeRunning)
	case "r":
		m.returnMod = ModeSummary
		m.reloadRuns()
		m.runIdx = 0
		m.mode = ModeRuns
		return m, nil
	case "n", "home":
		m.mode = ModeHome
		m.composer.Focus(true)
		return m, nil
	case "c":
		if m.run != nil && m.run.Summary != nil {
			if err := app.CopyToClipboard(summaryText(m.run)); err != nil {
				return m, m.setError(err.Error())
			}
			return m, m.setStatus("Copied the run summary to the clipboard")
		}
	}
	return m, nil
}

func summaryText(run *state.Run) string {
	if run == nil || run.Summary == nil {
		return ""
	}
	s := run.Summary
	var b strings.Builder
	fmt.Fprintf(&b, "%s — %s\n", run.ID, s.Headline)
	for _, l := range s.Completed {
		fmt.Fprintf(&b, "completed: %s\n", l)
	}
	for _, l := range s.Remaining {
		fmt.Fprintf(&b, "remaining: %s\n", l)
	}
	for _, l := range s.Commits {
		fmt.Fprintf(&b, "commit: %s\n", l)
	}
	for _, l := range s.Uncommitted {
		fmt.Fprintf(&b, "uncommitted: %s\n", l)
	}
	for _, l := range s.Evidence {
		fmt.Fprintf(&b, "evidence: %s\n", l)
	}
	return b.String()
}

func (m *Model) viewSummary() string {
	run := m.run
	if run == nil {
		return m.frame([]string{m.st.Muted.Render("No run loaded.")}, "esc back")
	}
	if run.Summary == nil {
		run.Summary = run.BuildSummary(m.now())
	}
	s := run.Summary
	width := max(10, m.w)
	body := []string{m.st.Title.Render("Run summary")}
	body = append(body, clipANSI(m.st.Muted.Render(clipPlain(run.ID+" · "+string(run.Status), width)), width))
	body = append(body, "")
	headline := redact.SanitizeLine(s.Headline)
	if s.Status == string(state.StatusCompleted) && s.FailedAgents == 0 {
		body = append(body, m.st.Success.Render(clipPlain(headline, width)))
	} else {
		body = append(body, m.st.Warning.Render(clipPlain(headline, width)))
	}
	body = append(body, m.st.Muted.Render(clipPlain(fmt.Sprintf("changed %d · tests reported %d (pass %d · fail %d) · failed agents %d · commits %d",
		s.ChangedFiles, s.TestsReported, s.TestsPassed, s.TestsFailed, s.FailedAgents, len(s.Commits)), width)))
	body = append(body, "")
	addList := func(heading string, items []string, style func(string) string) {
		body = append(body, clipANSI(m.st.Heading.Render(heading)+m.st.Muted.Render(fmt.Sprintf(" · %d", len(items))), width))
		if len(items) == 0 {
			body = append(body, m.st.Muted.Render("  none observed"))
			return
		}
		for _, it := range items {
			for _, l := range wrapPlain("  • "+redact.SanitizeLine(it), max(8, width)) {
				body = append(body, style(l))
			}
		}
	}
	addList("Completed (observed)", s.Completed, func(s string) string { return clipANSI(m.st.Text.Render(s), width) })
	addList("Remaining / unresolved", s.Remaining, func(s string) string { return clipANSI(m.st.Warning.Render(s), width) })
	if len(s.Commits) > 0 || len(s.Uncommitted) > 0 {
		body = append(body, clipANSI(m.st.Heading.Render("Git evidence · verified"), width))
		for _, c := range s.Commits {
			body = append(body, clipANSI(m.st.Success.Render("  ✓ "+clipPlain(redact.SanitizeLine(c), max(8, width-4))), width))
		}
		for _, f := range s.Uncommitted {
			body = append(body, clipANSI(m.st.Text.Render("  Δ "+clipPlain(redact.SanitizeLine(f), max(8, width-4))), width))
		}
	} else {
		body = append(body, clipANSI(m.st.Heading.Render("Git evidence"), width))
		body = append(body, m.st.Muted.Render("  none observed"))
	}
	if len(s.Evidence) > 0 {
		addList("Evidence notes", s.Evidence, func(s string) string { return clipANSI(m.st.Subtle.Render(s), width) })
	}
	body = append(body, "")
	body = append(body, clipANSI(m.st.Heading.Render("Actions"), width))
	body = append(body, clipPlain("  enter/v view run · d git diff · r saved runs · n new task · c copy summary · esc back", width))
	return m.frame(body, "enter view run · d diff · r runs · n new task · c copy · esc back")
}

// applySessionEvidence records provider-supplied session totals separately
// from streamed per-step usage so they are never double counted.
func applySessionEvidence(run *state.Run, info executor.SessionInfo) {
	if run == nil {
		return
	}
	u := &event.Usage{Source: info.Source}
	if info.InputTokens > 0 {
		u.InputTokens = event.Int64(info.InputTokens)
	}
	if info.OutputTokens > 0 {
		u.OutputTokens = event.Int64(info.OutputTokens)
	}
	if info.ReasoningTokens > 0 {
		u.ReasoningTokens = event.Int64(info.ReasoningTokens)
	}
	if info.CacheReadTokens > 0 {
		u.CacheReadTokens = event.Int64(info.CacheReadTokens)
	}
	if info.CacheWriteTokens > 0 {
		u.CacheWriteTokens = event.Int64(info.CacheWriteTokens)
	}
	if info.CostUSD > 0 {
		u.CostUSD = event.Float64(info.CostUSD)
	}
	if u.Known() {
		run.SessionUsage = u
	}
	if info.Source != "" {
		run.SessionSource = info.Source
	}
}

func (m *Model) sessionEvidenceCmd(run *state.Run) tea.Cmd {
	if run == nil || run.Demo || run.SessionID == "" {
		return nil
	}
	runID := run.ID
	ws := run.Workspace
	sessionID := run.SessionID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		info, err := executor.FetchSession(ctx, ws, sessionID)
		return sessionEvidenceMsg{runID: runID, info: info, err: err}
	}
}

func (m *Model) discoverSessionsCmd(dir string) tea.Cmd {
	m.sessionsReq++
	reqID := m.sessionsReq
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		sessions, err := executor.DiscoverSessions(ctx, dir, 20)
		return sessionsDoneMsg{sessions: sessions, err: err, reqID: reqID}
	}
}

func (m *Model) updateSessions(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q":
		ret := m.sessionsReturn
		if ret == "" || ret == ModeSessions {
			ret = ModeHome
		}
		m.mode = ret
		return m, nil
	case "up", "k":
		if m.sessionIdx > 0 {
			m.sessionIdx--
		}
	case "down", "j":
		if m.sessionIdx < len(m.sessions)-1 {
			m.sessionIdx++
		}
	case "home":
		m.sessionIdx = 0
	case "end":
		if len(m.sessions) > 0 {
			m.sessionIdx = len(m.sessions) - 1
		}
	case "r", "ctrl+r":
		m.sessionsLoading = true
		m.sessionsErr = ""
		return m, m.discoverSessionsCmd(m.sessionScopeDir())
	case "enter":
		if len(m.sessions) == 0 || m.sessionIdx >= len(m.sessions) {
			return m, nil
		}
		info := m.sessions[m.sessionIdx]
		m.sessionInfo = &info
		if m.run == nil {
			return m, m.setError("No run loaded — select a session while a run is open")
		}
		applySessionEvidence(m.run, info)
		m.saveRunQuiet()
		m.mode = m.sessionsReturn
		if m.mode == "" || m.mode == ModeSessions {
			m.mode = ModeRunning
		}
		return m, m.setStatus("Session evidence attached: " + info.ID + " · " + info.Source)
	}
	return m, nil
}

func (m *Model) sessionScopeDir() string {
	if m.run != nil && m.run.Workspace != "" {
		return m.run.Workspace
	}
	return m.workspace
}

func (m *Model) viewSessions() string {
	width := max(10, m.w)
	dir := m.sessionScopeDir()
	body := []string{m.st.Title.Render("OpenCode sessions")}
	body = append(body, clipANSI(m.st.Muted.Render("workspace-scoped · "+clipPlain(dir, max(10, width-20))), width))
	meta := fmt.Sprintf("%d discovered · limit 20", len(m.sessions))
	if m.sessionsLoading {
		meta += " · loading…"
	}
	body = append(body, m.st.Muted.Render(meta))
	if m.sessionsErr != "" {
		body = append(body, clipANSI(m.st.Warning.Render("▲ "+clipPlain(redact.SanitizeLine(m.sessionsErr), max(10, width-4)))+m.st.Muted.Render(" · ctrl+r retry"), width))
	}
	body = append(body, "")
	switch {
	case m.sessionsLoading && len(m.sessions) == 0:
		body = append(body, m.st.Muted.Render("Discovering sessions via `opencode session list --format json`…"))
	case len(m.sessions) == 0:
		body = append(body, m.st.Muted.Render("No sessions discovered for this workspace. Press ctrl+r to retry."))
	default:
		if m.sessionIdx >= len(m.sessions) {
			m.sessionIdx = len(m.sessions) - 1
		}
		avail := m.bodyHeight() - len(body) - 6
		if avail < 1 {
			avail = 1
		}
		start := 0
		if m.sessionIdx >= avail {
			start = m.sessionIdx - avail + 1
		}
		for i := start; i < len(m.sessions) && i < start+avail; i++ {
			s := m.sessions[i]
			sel := "  "
			if i == m.sessionIdx {
				sel = "▸ "
			}
			title := redact.SanitizeLine(s.Title)
			if title == "" {
				title = "(untitled)"
			}
			parent := ""
			if s.ParentID != "" {
				parent = " · parent " + redact.SanitizeLine(s.ParentID)
			}
			updated := ""
			if !s.UpdatedAt.IsZero() {
				updated = " · " + s.UpdatedAt.Local().Format("01-02 15:04")
			}
			line := clipPlain(sel+redact.SanitizeLine(s.ID)+" · "+title+parent+updated, width)
			if i == m.sessionIdx {
				body = append(body, m.st.Selected.Render(line))
			} else {
				body = append(body, m.st.Text.Render(line))
			}
		}
		body = append(body, "")
		sel := m.sessions[m.sessionIdx]
		body = append(body, clipANSI(m.st.Heading.Render("Selected session"), width))
		body = append(body, clipPlain("  ID "+redact.SanitizeLine(sel.ID)+" · source "+orDash(sel.Source), width))
		body = append(body, clipPlain("  "+sessionUsageLine(sel), width))
		body = append(body, clipPlain("  enter attach as session evidence for the open run · ctrl+r refresh · esc back", width))
	}
	hints := "↑↓ select · enter attach evidence · ctrl+r refresh · esc back"
	return m.frame(body, hints)
}

func sessionUsageLine(s executor.SessionInfo) string {
	parts := []string{
		fmt.Sprintf("in %d", s.InputTokens),
		fmt.Sprintf("out %d", s.OutputTokens),
		fmt.Sprintf("reasoning %d", s.ReasoningTokens),
		fmt.Sprintf("cache read %d", s.CacheReadTokens),
		fmt.Sprintf("cache write %d", s.CacheWriteTokens),
		fmt.Sprintf("$%.4f", s.CostUSD),
	}
	return "tokens " + strings.Join(parts, " · ")
}
