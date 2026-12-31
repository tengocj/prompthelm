package tui

import (
	"context"
	"fmt"
	"sort"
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
		ret := m.summaryReturn
		if ret == "" || ret == ModeSummary {
			ret = ModeRunning
		}
		return m.executeCommandFrom("diff", ret)
	case "u":
		return m.openSteer(ModeSummary)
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
	case "up", "k":
		m.summaryPinned = false
		if m.summaryScroll > 0 {
			m.summaryScroll--
		}
	case "down", "j":
		m.summaryPinned = false
		m.summaryScroll++
	case "pgup":
		m.summaryPinned = false
		m.summaryScroll -= 6
	case "pgdown", " ":
		m.summaryPinned = false
		m.summaryScroll += 6
	case "g":
		m.summaryPinned = false
		m.summaryScroll = 0
	case "end", "G":
		m.summaryPinned = true
	}
	if m.summaryScroll < 0 {
		m.summaryScroll = 0
	}
	return m, nil
}

func summaryText(run *state.Run) string {
	if run == nil || run.Summary == nil {
		return ""
	}
	clean := redact.SanitizeLine
	s := run.Summary
	var b strings.Builder
	fmt.Fprintf(&b, "%s — %s\n", clean(run.ID), clean(s.Headline))
	fmt.Fprintf(&b, "status: %s\n", clean(s.Status))
	if run.ResumeOf != "" {
		kind := "continuation"
		if run.FollowUp != "" {
			kind = "follow up"
		}
		fmt.Fprintf(&b, "%s of: %s", kind, clean(run.ResumeOf))
		if run.Continuation != "" {
			fmt.Fprintf(&b, " (%s)", clean(run.Continuation))
		}
		b.WriteString("\n")
		if run.FollowUp != "" {
			fmt.Fprintf(&b, "follow-up: %s\n", clean(run.FollowUp))
		}
	}
	if s.Outcome != "" {
		fmt.Fprintf(&b, "outcome: %s\n", clean(s.Outcome))
	}
	for _, n := range s.NextActions {
		fmt.Fprintf(&b, "next: %s\n", clean(n))
	}
	if s.Usage != "" {
		fmt.Fprintf(&b, "usage summary: %s\n", clean(s.Usage))
	}
	if s.Elapsed != "" {
		fmt.Fprintf(&b, "elapsed: %s\n", clean(s.Elapsed))
	}
	fmt.Fprintf(&b, "changed %d · tests reported %d (pass %d · fail %d) · failed agents %d · commits %d\n",
		s.ChangedFiles, s.TestsReported, s.TestsPassed, s.TestsFailed, s.FailedAgents, len(s.Commits))
	for _, l := range s.Completed {
		fmt.Fprintf(&b, "completed: %s\n", clean(l))
	}
	for _, l := range s.Remaining {
		fmt.Fprintf(&b, "remaining: %s\n", clean(l))
	}
	for _, l := range s.Failed {
		fmt.Fprintf(&b, "failed: %s\n", clean(l))
	}
	for _, l := range s.Blocked {
		fmt.Fprintf(&b, "blocked: %s\n", clean(l))
	}
	for _, l := range s.TestResults {
		fmt.Fprintf(&b, "tests: %s\n", clean(l))
	}
	for _, l := range s.GitPaths {
		fmt.Fprintf(&b, "git path: %s\n", clean(l))
	}
	for _, l := range s.Commits {
		fmt.Fprintf(&b, "commit: %s\n", clean(l))
	}
	for _, l := range s.Uncommitted {
		fmt.Fprintf(&b, "uncommitted: %s\n", clean(l))
	}
	for _, l := range s.Evidence {
		fmt.Fprintf(&b, "evidence: %s\n", clean(l))
	}
	if s.RequirementCoverage != "" {
		fmt.Fprintf(&b, "requirements coverage: %s\n", clean(s.RequirementCoverage))
	}
	for _, l := range s.Requirements {
		fmt.Fprintf(&b, "requirement: %s\n", clean(l))
	}
	if s.Recovery != "" {
		fmt.Fprintf(&b, "recovery: %s\n", clean(s.Recovery))
	}
	for _, l := range s.RecoverySteps {
		fmt.Fprintf(&b, "recovery step: %s\n", clean(l))
	}
	if s.SafeRetry != "" {
		fmt.Fprintf(&b, "safe retry: %s\n", clean(s.SafeRetry))
	}
	if run.Usage.Known() {
		fmt.Fprintf(&b, "usage: %s · source %s\n", clean(strings.Join(usageBreakdown(run.Usage), " · ")), clean(orDash(run.Usage.Source)))
	} else {
		fmt.Fprintf(&b, "usage: tokens unknown · cost unknown (provider supplied none)\n")
	}
	if run.SessionUsage != nil && run.SessionUsage.Known() {
		src := run.SessionSource
		if src == "" {
			src = "session"
		}
		fmt.Fprintf(&b, "session usage: %s · source %s (separate from streamed usage)\n", clean(strings.Join(usageBreakdown(*run.SessionUsage), " · ")), clean(src))
	}
	for _, t := range run.Tests {
		status := clean(t.Status)
		if !strings.Contains(strings.ToLower(status), "reported") {
			status += " (reported)"
		}
		fmt.Fprintf(&b, "test: %s — %s\n", clean(t.Name), status)
	}
	return b.String()
}

func (m *Model) viewSummary() string {
	run := m.run
	if run == nil {
		return m.frame([]string{m.st.Muted.Render("No run loaded.")}, "esc back")
	}
	if summaryNeedsRebuild(run.Summary) {
		run.Summary = run.BuildSummary(m.now())
		m.saveRunSnapshot(run)
	}
	s := run.Summary
	width := max(10, m.w)
	body := []string{m.st.Title.Render("Run summary")}
	body = append(body, clipANSI(m.st.Muted.Render(clipPlain(redact.SanitizeLine(run.ID)+" · "+string(run.Status), width)), width))
	if queueLines := m.queueStatusViewLines(width); len(queueLines) > 0 {
		style := m.st.Accent.Render
		if queueNeedsAttention(m.qState) {
			style = m.st.Warning.Render
		}
		for _, line := range queueLines {
			body = append(body, style(clipANSI(line, width)))
		}
		body = append(body, m.st.Subtle.Render(clipPlain("Review, edit, reorder, or remove queued follow-ups in /queue.", width)))
	}
	body = append(body, "")
	headline := redact.SanitizeLine(s.Headline)
	success := s.Status == string(state.StatusCompleted) && s.FailedAgents == 0 &&
		s.TestsFailed == 0 && len(s.Remaining) == 0 && !run.PermissionDenied && run.Error == ""
	if success {
		body = append(body, m.st.Success.Render(clipPlain(headline, width)))
	} else {
		body = append(body, m.st.Warning.Render(clipPlain(headline, width)))
	}
	elapsed := s.Elapsed
	if elapsed == "" {
		elapsed = "unknown"
	}
	for _, l := range wrapPlain(fmt.Sprintf("time %s · changed %d · tests reported %d (pass %d · fail %d) · failed agents %d · commits %d",
		redact.SanitizeLine(elapsed), s.ChangedFiles, s.TestsReported, s.TestsPassed, s.TestsFailed, s.FailedAgents, len(s.Commits)), width) {
		body = append(body, m.st.Muted.Render(l))
	}
	usageLine := "Usage: tokens unknown · cost unknown (provider supplied none)"
	if run.Usage.Known() {
		usageLine = "Usage: " + strings.Join(usageBreakdown(run.Usage), " · ") + " · source " + orDash(redact.SanitizeLine(run.Usage.Source))
	}
	for _, l := range wrapPlain(redact.SanitizeLine(usageLine), width) {
		body = append(body, m.st.Muted.Render(l))
	}
	if run.SessionUsage != nil && run.SessionUsage.Known() {
		src := redact.SanitizeLine(run.SessionSource)
		if src == "" {
			src = "session"
		}
		line := "Session (scoped): " + strings.Join(usageBreakdown(*run.SessionUsage), " · ") + " · source " + src + " · separate from streamed usage"
		for _, l := range wrapPlain(line, width) {
			body = append(body, m.st.Subtle.Render(l))
		}
	}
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
	addList("Failed", s.Failed, func(s string) string { return clipANSI(m.st.Danger.Render(s), width) })
	addList("Blocked", s.Blocked, func(s string) string { return clipANSI(m.st.Warning.Render(s), width) })
	tests := s.TestResults
	if len(tests) == 0 && len(run.Tests) > 0 {
		for _, t := range run.Tests {
			status := redact.SanitizeLine(t.Status)
			if !strings.Contains(strings.ToLower(status), "reported") {
				status += " (reported)"
			}
			tests = append(tests, redact.SanitizeLine(t.Name)+" — "+status)
		}
	}
	addList("Tests (reported)", tests, func(s string) string { return clipANSI(m.st.Text.Render(s), width) })
	preRequirements := len(body)
	if len(s.NextActions) > 0 {
		addList("Next actions", s.NextActions, func(s string) string { return clipANSI(m.st.Accent.Render(s), width) })
	}
	if run.ResumeOf != "" {
		kind := "Continuation of "
		if run.FollowUp != "" {
			kind = "Follow up of "
		}
		line := kind + redact.SanitizeLine(run.ResumeOf)
		if run.Continuation != "" {
			line += " (" + redact.SanitizeLine(run.Continuation) + ")"
		}
		if run.FollowUp != "" {
			line += " · follow-up: " + redact.Clean(run.FollowUp)
		}
		for _, l := range wrapPlain(line, width) {
			body = append(body, m.st.Subtle.Render(l))
		}
	}
	if len(s.GitPaths) > 0 || len(s.Commits) > 0 || len(s.Uncommitted) > 0 {
		body = append(body, clipANSI(m.st.Heading.Render("Git evidence · verified"), width))
		for _, p := range s.GitPaths {
			mark, style := "✓", m.st.Success
			switch {
			case strings.Contains(p, " · uncommitted"):
				mark, style = "Δ", m.st.Text
			case strings.Contains(p, " · cleaned"), strings.Contains(p, " · pre-existing"):
				mark, style = "•", m.st.Muted
			}
			for _, l := range wrapPlain("  "+mark+" "+redact.SanitizeLine(p), max(8, width)) {
				body = append(body, clipANSI(style.Render(l), width))
			}
		}
		for _, c := range s.Commits {
			for _, l := range wrapPlain("  ✓ "+redact.SanitizeLine(c), max(8, width)) {
				body = append(body, clipANSI(m.st.Success.Render(l), width))
			}
		}
		for _, f := range s.Uncommitted {
			for _, l := range wrapPlain("  Δ "+redact.SanitizeLine(f), max(8, width)) {
				body = append(body, clipANSI(m.st.Text.Render(l), width))
			}
		}
	} else {
		body = append(body, clipANSI(m.st.Heading.Render("Git evidence"), width))
		body = append(body, m.st.Muted.Render("  none observed"))
	}
	if len(s.Evidence) > 0 {
		addList("Evidence notes", s.Evidence, func(s string) string { return clipANSI(m.st.Subtle.Render(s), width) })
	}
	if s.Recovery != "" {
		for _, l := range wrapPlain("Recovery: "+redact.Clean(s.Recovery), width) {
			body = append(body, m.st.Warning.Render(clipANSI(l, width)))
		}
	}
	if s.Outcome != "" {
		for _, l := range wrapPlain("Outcome: "+redact.Clean(s.Outcome), width) {
			body = append(body, m.st.Text.Render(clipANSI(l, width)))
		}
	}
	body = append(body, clipANSI(m.st.Heading.Render("Actions"), width))
	for _, l := range wrapPlain("  enter/v view run · u follow up · d diff · r runs · n new task · c copy summary · esc back", width) {
		body = append(body, l)
	}
	mh := m.bodyHeight()
	if len(s.Requirements) > 0 {
		// Render traceability between the observed evidence lists and the
		// remaining summary. When the window is too short for every item,
		// prioritize unresolved/failed items and point at the full copied
		// summary rather than pushing Git evidence and Actions off screen.
		pre := append([]string{}, body[:preRequirements]...)
		post := append([]string{}, body[preRequirements:]...)
		heading := "Requirements traceability"
		if s.RequirementCoverage != "" {
			heading += " · " + s.RequirementCoverage
		}
		var headLines []string
		for _, l := range wrapPlain(redact.SanitizeLine(heading), width) {
			headLines = append(headLines, clipANSI(m.st.Heading.Render(l), width))
		}
		type reqLine struct {
			lines []string
			rank  int
			idx   int
		}
		priority := func(it string) int {
			switch {
			case strings.HasPrefix(it, "[failed]"):
				return 0
			case strings.HasPrefix(it, "[blocked]"):
				return 1
			case strings.HasPrefix(it, "[unverified]"):
				return 2
			case strings.HasPrefix(it, "[pending]"):
				return 3
			case strings.HasPrefix(it, "[skipped]"):
				return 4
			case strings.HasPrefix(it, "[reported]"):
				return 5
			default:
				return 6
			}
		}
		items := make([]reqLine, 0, len(s.Requirements))
		for i, it := range s.Requirements {
			style := m.st.Text.Render
			switch {
			case strings.HasPrefix(it, "[verified]"):
				style = m.st.Success.Render
			case strings.HasPrefix(it, "[failed]"):
				style = m.st.Danger.Render
			case strings.HasPrefix(it, "[unverified]"), strings.HasPrefix(it, "[pending]"), strings.HasPrefix(it, "[blocked]"):
				style = m.st.Warning.Render
			}
			var ls []string
			for _, l := range wrapPlain("  • "+redact.SanitizeLine(it), max(8, width)) {
				ls = append(ls, style(clipANSI(l, width)))
			}
			items = append(items, reqLine{lines: ls, rank: priority(it), idx: i})
		}
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].rank != items[j].rank {
				return items[i].rank < items[j].rank
			}
			return items[i].idx < items[j].idx
		})
		var full []string
		full = append(full, headLines...)
		for _, it := range items {
			full = append(full, it.lines...)
		}
		if len(pre)+len(full)+len(post) <= mh {
			body = append(pre, full...)
			body = append(body, post...)
		} else {
			budget := mh - len(pre) - len(post) - len(headLines) - 1 // reserve overflow line
			compact := append([]string{}, headLines...)
			shown := 0
			for _, it := range items {
				if len(it.lines) > budget {
					break
				}
				compact = append(compact, it.lines...)
				budget -= len(it.lines)
				shown++
			}
			hidden := len(items) - shown
			overflow := fmt.Sprintf("  +%d more requirement(s) — c copies complete traceability", hidden)
			for _, l := range wrapPlain(overflow, max(8, width)) {
				compact = append(compact, m.st.Subtle.Render(clipANSI(l, width)))
			}
			body = append(pre, compact...)
			body = append(body, post...)
		}
	}
	if m.summaryScroll < 0 {
		m.summaryScroll = 0
	}
	scroll := m.summaryScroll
	if m.summaryPinned {
		// Keep the user pinned to the end across terminal resizes instead of
		// clamping to an intermediate size and jumping back up.
		scroll = 1 << 20
	}
	win, off, showTop, showBottom := viewportReserved(body, scroll, mh, m.summaryPinned)
	m.summaryScroll = off
	viewLines := make([]string, 0, mh)
	if showTop {
		// Home is reserved for new-task navigation on this screen; g jumps to
		// the top of the summary.
		viewLines = append(viewLines, m.st.Subtle.Render(clipPlain("↑ more above — pgup/g", max(8, width))))
	}
	viewLines = append(viewLines, win...)
	if showBottom {
		viewLines = append(viewLines, m.st.Subtle.Render(clipPlain("↓ more below — pgdown/end", max(8, width))))
	}
	hints := "↑↓/pgup/pgdn · g top · G/end bottom · enter view run · u follow · d diff · r runs · n/home new task · c copy · esc back"
	return m.frame(viewLines, hints)
}

// applySessionEvidence records provider-supplied session totals separately
// from streamed per-step usage so they are never double counted.
func applySessionEvidence(run *state.Run, info executor.SessionInfo) {
	if run == nil {
		return
	}
	u := &event.Usage{Source: info.Source}
	if info.InputKnown || info.InputTokens != 0 {
		u.InputTokens = event.Int64(info.InputTokens)
	}
	if info.OutputKnown || info.OutputTokens != 0 {
		u.OutputTokens = event.Int64(info.OutputTokens)
	}
	if info.ReasoningKnown || info.ReasoningTokens != 0 {
		u.ReasoningTokens = event.Int64(info.ReasoningTokens)
	}
	if info.CacheReadKnown || info.CacheReadTokens != 0 {
		u.CacheReadTokens = event.Int64(info.CacheReadTokens)
	}
	if info.CacheWriteKnown || info.CacheWriteTokens != 0 {
		u.CacheWriteTokens = event.Int64(info.CacheWriteTokens)
	}
	if info.CostKnown || info.CostUSD != 0 {
		u.CostUSD = event.Float64(info.CostUSD)
	}
	if u.Known() {
		run.SessionUsage = u
	} else {
		// Do not keep stale figures from a previous session when the latest
		// provider response supplies only unknown fields.
		run.SessionUsage = nil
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
	m.sessionEvReq++
	reqID := m.sessionEvReq
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		info, err := executor.FetchSession(ctx, ws, sessionID)
		return sessionEvidenceMsg{runID: runID, reqID: reqID, info: info, err: err}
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
		return m.attachSelectedSession()
	}
	return m, nil
}

func (m *Model) attachSelectedSession() (tea.Model, tea.Cmd) {
	if len(m.sessions) == 0 || m.sessionIdx < 0 || m.sessionIdx >= len(m.sessions) {
		return m, nil
	}
	info := m.sessions[m.sessionIdx]
	if m.run == nil {
		return m, m.setError("No run loaded — select a session while a run is open")
	}
	m.sessionInfo = &info
	applySessionEvidence(m.run, info)
	m.run.Summary = m.run.BuildSummary(m.now())
	m.saveRunQuiet()
	m.mode = m.sessionsReturn
	if m.mode == "" || m.mode == ModeSessions {
		m.mode = ModeRunning
	}
	return m, m.setStatus("Session evidence attached: " + redact.SanitizeLine(info.ID) + " · " + redact.SanitizeLine(info.Source))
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
	body = append(body, clipANSI(m.st.Muted.Render("workspace-verified · "+clipPlain(redact.SanitizeLine(dir), max(10, width-22))), width))
	meta := fmt.Sprintf("%d discovered · limit 20", len(m.sessions))
	if m.sessionsLoading {
		meta += " · loading…"
	}
	body = append(body, m.st.Muted.Render(clipPlain(meta, max(10, width))))
	if m.sessionsErr != "" {
		body = append(body, clipANSI(m.st.Warning.Render("▲ "+clipPlain(redact.SanitizeLine(m.sessionsErr), max(10, width-4)))+m.st.Muted.Render(" · ctrl+r retry"), width))
	}
	body = append(body, "")
	var details []string
	if len(m.sessions) > 0 {
		if m.sessionIdx >= len(m.sessions) {
			m.sessionIdx = len(m.sessions) - 1
		}
		if m.sessionIdx < 0 {
			m.sessionIdx = 0
		}
		sel := m.sessions[m.sessionIdx]
		details = append(details, clipANSI(m.st.Heading.Render("Selected session"), width))
		for _, l := range wrapPlain("  ID "+redact.SanitizeLine(sel.ID)+" · source "+orDash(redact.SanitizeLine(sel.Source)), max(8, width)) {
			details = append(details, l)
		}
		for _, l := range wrapPlain("  "+sessionUsageLine(sel), max(8, width)) {
			details = append(details, m.st.Text.Render(l))
		}
		for _, l := range wrapPlain("  enter attach as session evidence for the open run · ctrl+r refresh · esc back", max(8, width)) {
			details = append(details, m.st.Muted.Render(l))
		}
	}
	m.sessionZones = nil
	switch {
	case m.sessionsLoading && len(m.sessions) == 0:
		body = append(body, m.st.Muted.Render("Discovering sessions via `opencode session list --format json`…"))
	case len(m.sessions) == 0:
		body = append(body, m.st.Muted.Render("No sessions discovered for this workspace. Press ctrl+r to retry."))
	default:
		avail := m.bodyHeight() - len(body) - len(details) - 1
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
			rowY := 2 + len(body)
			if i == m.sessionIdx {
				body = append(body, m.st.Selected.Render(line))
			} else {
				body = append(body, m.st.Text.Render(line))
			}
			m.sessionZones = append(m.sessionZones, clickZone{Y0: rowY, Y1: rowY, X0: 0, X1: max(4, width), Kind: "session", Index: i})
		}
		body = append(body, "")
		body = append(body, details...)
	}
	hints := "↑↓/wheel select · enter attach evidence · ctrl+r refresh · esc back"
	return m.frame(body, hints)
}

func sessionUsageLine(s executor.SessionInfo) string {
	var parts []string
	add := func(label string, v int64, known bool) {
		if known || v != 0 {
			parts = append(parts, fmt.Sprintf("%s %d", label, v))
		} else {
			parts = append(parts, label+" unknown")
		}
	}
	add("in", s.InputTokens, s.InputKnown)
	add("out", s.OutputTokens, s.OutputKnown)
	add("reasoning", s.ReasoningTokens, s.ReasoningKnown)
	add("cache read", s.CacheReadTokens, s.CacheReadKnown)
	add("cache write", s.CacheWriteTokens, s.CacheWriteKnown)
	if s.CostKnown || s.CostUSD != 0 {
		parts = append(parts, fmt.Sprintf("$%.4f", s.CostUSD))
	} else {
		parts = append(parts, "cost unknown")
	}
	return "tokens " + strings.Join(parts, " · ")
}

// updateLogs handles the separate detailed sanitized run-log view. The log is
// built from the bounded run journal (and the opt-in stored transcript when
// present), so opening it never adds retention or exposes unsanitized text.
func (m *Model) updateLogs(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	maxScroll := m.logsMaxScroll()
	switch msg.String() {
	case "esc", "q", "enter":
		ret := m.logsReturn
		if ret == "" || ret == ModeLogs {
			ret = ModeRunning
		}
		m.mode = ret
		return m, nil
	case "up", "k":
		m.logsScroll--
	case "down", "j":
		m.logsScroll++
	case "pgup":
		m.logsScroll -= 10
	case "pgdown", " ":
		m.logsScroll += 10
	case "home", "g":
		m.logsScroll = 0
	case "end", "G":
		m.logsScroll = maxScroll
	}
	if m.logsScroll < 0 {
		m.logsScroll = 0
	}
	if m.logsScroll > maxScroll {
		m.logsScroll = maxScroll
	}
	return m, nil
}

func (m *Model) logsLines() []string {
	var out []string
	for _, l := range strings.Split(m.logsText, "\n") {
		for _, w := range wrapPlain(l, max(8, m.w)) {
			out = append(out, m.st.Text.Render(w))
		}
	}
	return out
}

func (m *Model) logsMaxScroll() int {
	avail := m.bodyHeight() - 3 // viewLogs reserves a 3-line header
	if avail < 1 {
		avail = 1
	}
	n := len(m.logsLines()) - avail
	if n < 0 {
		n = 0
	}
	return n
}

func (m *Model) viewLogs() string {
	if m.run == nil {
		return m.frame([]string{m.st.Muted.Render("No run loaded.")}, "esc back")
	}
	width := max(10, m.w)
	source := "bounded journal (sanitized, transcripts off)"
	if !m.svc.Settings.Privacy.Transcripts {
		// Refresh from the bounded live journal so active runs stay current
		// without creating any additional persisted log.
		m.logsText = redact.Clean(string(app.SanitizeTranscript(m.run)))
	}
	if m.svc.Settings.Privacy.Transcripts {
		if data, err := m.svc.Store.LoadTranscript(m.run.ID); err == nil && len(data) > 0 {
			source = "stored transcript (sanitized, transcripts on)"
		}
	}
	header := []string{
		m.st.Title.Render("Run log"),
		clipANSI(m.st.Muted.Render(clipPlain(redact.SanitizeLine(m.run.ID)+" · "+source, width)), width),
		"",
	}
	lines := m.logsLines()
	if len(lines) == 0 {
		lines = []string{m.st.Muted.Render("No log entries observed.")}
	}
	avail := m.bodyHeight() - len(header)
	if avail < 1 {
		avail = 1
	}
	maxScroll := len(lines) - avail
	if maxScroll < 0 {
		maxScroll = 0
	}
	if m.logsScroll > maxScroll {
		m.logsScroll = maxScroll
	}
	if m.logsScroll < 0 {
		m.logsScroll = 0
	}
	win, off := viewport(lines, m.logsScroll, avail)
	m.logsScroll = off
	if off > 0 && len(win) > 0 {
		win[0] = m.st.Subtle.Render(clipPlain("↑ more above — pgup/home", width))
	}
	if off+avail < len(lines) && len(win) > 0 {
		win[len(win)-1] = m.st.Subtle.Render(clipPlain("↓ more below — pgdown/end", width))
	}
	body := append(header, win...)
	return m.frame(body, "↑↓/pgup/pgdn scroll · esc back")
}
