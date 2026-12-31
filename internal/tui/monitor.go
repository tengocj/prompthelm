package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/state"
)

type runTabDef struct {
	id    string
	label string
}

// runTabDefs are the monitor surfaces. Activity is the calm primary view;
// lower-level detail and evidence live in the focused tabs so long commands and
// repeated events never crowd the overview.
var runTabDefs = []runTabDef{
	{id: "activity", label: "Activity/Logs"},
	{id: "details", label: "Details"},
	{id: "tests", label: "Tests"},
	{id: "changes", label: "Changes"},
	{id: "commits", label: "Commits"},
}

func validRunTab(id string) bool {
	for _, d := range runTabDefs {
		if d.id == id {
			return true
		}
	}
	return false
}

func (m *Model) effectiveRunTab() string {
	if validRunTab(m.runTab) {
		return m.runTab
	}
	return "activity"
}

func (m *Model) setRunTab(id string) {
	if !validRunTab(id) {
		id = "activity"
	}
	m.runTab = id
	m.planZones = nil
}

func (m *Model) runTabScrollValue(tab string) int {
	if m.runTabScroll == nil {
		return 0
	}
	v := m.runTabScroll[tab]
	if v < 0 {
		return 0
	}
	return v
}

func (m *Model) setRunTabScroll(tab string, v int) {
	if m.runTabScroll == nil {
		m.runTabScroll = map[string]int{}
	}
	if v < 0 {
		v = 0
	}
	m.runTabScroll[tab] = v
}

// tabStripLine renders the clickable monitor tabs and records hit zones. It
// replaces the old visual "All agents" row: the all-agents selection remains
// reachable by keyboard (up/down to row 0) and agent rows stay clickable.
func (m *Model) tabStripLine(width, baseY int) string {
	return m.tabStripLineWithNote(width, baseY, "")
}

// tabStripLineWithNote appends an optional summary scroll note to the tab
// strip. The note lives on the summary panel's own header row instead of the
// TIMELINE header so scroll ownership stays unambiguous when pgup/pgdown
// scroll the Agents summary.
func (m *Model) tabStripLineWithNote(width, baseY int, note string) string {
	if width < 10 {
		width = 10
	}
	short := width < 46
	var b strings.Builder
	b.WriteString(" ")
	x := 1
	for i, def := range runTabDefs {
		label := def.label
		if short && def.id == "activity" {
			label = "Activity"
		}
		if label == "" {
			continue
		}
		if i > 0 {
			b.WriteString(" ")
			x++
		}
		active := def.id == m.effectiveRunTab()
		textW := strWidth(label)
		if x+textW > width {
			break
		}
		start := x
		switch {
		case active:
			b.WriteString(m.st.Selected.Render("[" + label + "]"))
			x += textW + 2
		default:
			b.WriteString(m.st.Muted.Render(label))
			x += textW
		}
		m.runTabZones = append(m.runTabZones, clickZone{
			Y0: baseY, Y1: baseY, X0: start - 1, X1: min(width-1, x), Kind: "run-tab", ID: def.id,
		})
	}
	if note = redact.SanitizeLine(note); note != "" {
		candidates := []struct{ sep, text string }{
			{" · ", note},
			{" ", note},
		}
		if trimmed := strings.TrimPrefix(note, "Agents "); trimmed != note {
			candidates = append(candidates,
				struct{ sep, text string }{" · ", trimmed},
				struct{ sep, text string }{" ", trimmed},
			)
		}
		added := false
		for _, c := range candidates {
			if x+strWidth(c.sep)+strWidth(c.text) <= width {
				b.WriteString(m.st.Subtle.Render(c.sep + c.text))
				added = true
				break
			}
		}
		if !added {
			if avail := width - x - 1; avail >= 2 {
				b.WriteString(m.st.Subtle.Render(" " + clipPlainWords(note, avail)))
			}
		}
	}
	return clipANSI(b.String(), width)
}

// ---- plan model ----

type planItem struct {
	DisplayIndex int
	Index        int // planned step index (1-based) when available
	Label        string
	State        string
	Evidence     string
	Planned      bool
	Explicit     bool
	ObservedOnly bool
	Step         *state.StepBoundary
}

func planStateForStep(run *state.Run, step *state.StepBoundary, active bool) (string, string) {
	if step == nil {
		return "pending", "no observed step boundary"
	}
	stamp := ""
	if !step.StartedAt.IsZero() {
		stamp = " " + step.StartedAt.Local().Format("15:04:05")
	}
	if step.Source == "auto-commit failed" {
		return "failed", "auto-commit failed at this step" + stamp
	}
	if strings.TrimSpace(step.SkipReason) != "" {
		return "skipped", "step evidence skipped: " + redact.SanitizeLine(step.SkipReason)
	}
	switch step.Status {
	case "completed":
		ev := "observed completed" + stamp
		if !step.CompletedAt.IsZero() {
			ev += " → " + step.CompletedAt.Local().Format("15:04:05")
		}
		if step.Commit != "" {
			ev += " · commit " + redact.SanitizeLine(step.Commit)
		}
		if step.Verified {
			ev += " · Git evidence verified"
		}
		if n := len(step.ChangedFiles); n > 0 {
			ev += fmt.Sprintf(" · %d changed path(s)", n)
		}
		return "completed", ev
	case "started":
		if active {
			if n := len(run.OpenApprovalWaits()); n > 0 {
				return "waiting", "started" + stamp + fmt.Sprintf(" · waiting for approval input (%d open)", n)
			}
			for _, a := range run.AgentList() {
				if a.Role != "background" && a.Status == state.AgentWaiting {
					return "waiting", "started" + stamp + " · waiting on " + redact.SanitizeLine(a.Name)
				}
			}
			return "running", "started" + stamp + " · in progress (observed)"
		}
		if run != nil && run.Status == state.StatusFailed {
			return "failed", "run failed while this step was in progress" + stamp
		}
		status := "unknown"
		if run != nil && run.Status != "" {
			status = string(run.Status)
		}
		return "unknown", "started" + stamp + " · run " + status + " · completion not observed"
	default:
		return "unknown", "observed boundary with unknown status"
	}
}

// runPlan derives the selectable plan solely from the approved brief steps and
// explicit matching step boundaries. Uncorrelated boundaries are appended as
// observed-only rows; model turns never become implementation steps.
func (m *Model) runPlan(run *state.Run) []planItem {
	if run == nil {
		return nil
	}
	active := m.isActiveRun(run)
	var out []planItem
	used := map[int]bool{}
	if run.Brief != nil && len(run.Brief.Steps) > 0 {
		for i, raw := range run.Brief.Steps {
			label := strings.TrimSpace(redact.SanitizeLine(raw))
			if label == "" {
				label = fmt.Sprintf("step %d", i+1)
			}
			item := planItem{DisplayIndex: i + 1, Index: i + 1, Label: label, Planned: true}
			var boundary *state.StepBoundary
			if b := run.StepByIndex(i + 1); b != nil && b.Explicit {
				boundary = b
				used[i+1] = true
			}
			item.Explicit = boundary != nil
			item.Step = boundary
			item.State, item.Evidence = planStateForStep(run, boundary, active)
			out = append(out, item)
		}
	}
	// Append explicit boundaries that did not match a planned step and all
	// non-explicit observed boundaries, in observed order.
	for i := range run.Steps {
		b := &run.Steps[i]
		if b.Explicit && used[b.Index] {
			continue
		}
		label := strings.TrimSpace(redact.SanitizeLine(b.Label))
		if label == "" {
			label = fmt.Sprintf("step %d", b.Index)
		}
		st, ev := planStateForStep(run, b, active)
		item := planItem{
			DisplayIndex: len(out) + 1,
			Index:        b.Index,
			Label:        label,
			State:        st,
			Evidence:     ev,
			Planned:      false,
			Explicit:     b.Explicit,
			ObservedOnly: true,
			Step:         b,
		}
		if b.Explicit {
			item.Evidence = fmt.Sprintf("observed explicit index %d (not in approved plan) · %s", b.Index, ev)
		} else {
			item.Evidence = "observed boundary (not correlated to planned step) · " + ev
		}
		out = append(out, item)
	}
	return out
}

// Plan grouping bounds large plans (100+ steps) into collapsible phases of 10.
const (
	planGroupSize      = 10
	planGroupThreshold = 20
)

func usePlanGroups(n int) bool { return n > planGroupThreshold }

type planDisplayRow struct {
	Group     bool
	GroupIdx  int
	PlanIdx   int
	Start     int
	End       int
	Collapsed bool
	Counts    map[string]int
}

func (m *Model) planGroupOf(idx int) int {
	if idx < 0 {
		idx = 0
	}
	return idx / planGroupSize
}

func (m *Model) planGroupBounds(group, total int) (int, int) {
	start := group * planGroupSize
	end := min(total, start+planGroupSize)
	return start, end
}

func (m *Model) planDisplayRows(plan []planItem, sel int) []planDisplayRow {
	if len(plan) == 0 {
		return nil
	}
	if !usePlanGroups(len(plan)) {
		rows := make([]planDisplayRow, 0, len(plan))
		for i := range plan {
			rows = append(rows, planDisplayRow{PlanIdx: i})
		}
		return rows
	}
	rows := make([]planDisplayRow, 0, len(plan)+len(plan)/planGroupSize+1)
	for start := 0; start < len(plan); start += planGroupSize {
		end := min(len(plan), start+planGroupSize)
		group := start / planGroupSize
		counts := map[string]int{}
		for i := start; i < end; i++ {
			counts[plan[i].State]++
		}
		collapsed := m.planCollapsed != nil && m.planCollapsed[group]
		rows = append(rows, planDisplayRow{Group: true, GroupIdx: group, Start: start, End: end, Collapsed: collapsed, Counts: counts})
		if collapsed {
			// A collapsed group hides rows except the selected one so
			// navigation never loses context.
			if sel >= start && sel < end {
				rows = append(rows, planDisplayRow{PlanIdx: sel})
			}
			continue
		}
		for i := start; i < end; i++ {
			rows = append(rows, planDisplayRow{PlanIdx: i})
		}
	}
	return rows
}

func (m *Model) planGroupHeaderLine(start, end int, counts map[string]int, collapsed bool) string {
	arrow := "▾"
	state := "expanded"
	if collapsed {
		arrow = "▸"
		state = "collapsed"
	}
	done := counts["completed"]
	running := counts["running"] + counts["waiting"]
	failed := counts["failed"]
	label := fmt.Sprintf("%s Phase %d · steps %d–%d · %d/%d completed", arrow, start/planGroupSize+1, start+1, end, done, end-start)
	if running > 0 {
		label += fmt.Sprintf(" · %d active", running)
	}
	if failed > 0 {
		label += fmt.Sprintf(" · %d failed", failed)
	}
	if counts["skipped"] > 0 {
		label += fmt.Sprintf(" · %d skipped", counts["skipped"])
	}
	label += " (" + state + ")"
	return label
}

// currentPlanIndex picks the observed active step, then failed, then first
// pending, then the last completed/known item. It never invents progress.
func (m *Model) currentPlanIndex(plan []planItem) int {
	if len(plan) == 0 {
		return 0
	}
	for i, it := range plan {
		if it.State == "running" || it.State == "waiting" {
			return i
		}
	}
	for i, it := range plan {
		if it.State == "failed" {
			return i
		}
	}
	for i, it := range plan {
		if it.State == "pending" {
			return i
		}
	}
	for i := len(plan) - 1; i >= 0; i-- {
		if plan[i].State != "unknown" {
			return i
		}
	}
	return len(plan) - 1
}

// planSelectedOffset returns the row offset of the selected plan item among
// the rendered display rows (0-based, excluding the plan heading).
func (m *Model) planSelectedOffset(plan []planItem, sel int) int {
	rows := m.planDisplayRows(plan, sel)
	for i, row := range rows {
		if !row.Group && row.PlanIdx == sel {
			return i
		}
	}
	return 0
}

// planScrollTargetFor picks a scroll offset that keeps the selected row and,
// for grouped plans, its phase header visible together.
func (m *Model) planScrollTargetFor(plan []planItem, idx int) int {
	offset := m.planSelectedOffset(plan, idx)
	target := offset
	if usePlanGroups(len(plan)) {
		group := m.planGroupOf(idx)
		rows := m.planDisplayRows(plan, idx)
		for i, row := range rows {
			if row.Group && row.GroupIdx == group {
				// Content row 0 is the PLAN heading; align the phase header
				// near the top so both header and selected item stay visible.
				if i < offset {
					target = i
				}
				break
			}
		}
	}
	if target < 0 {
		target = 0
	}
	return target
}

// positionPlanSelection reveals the selected plan item and scrolls the
// Details panel so it is visible near the top of the plan block.
func (m *Model) positionPlanSelection(plan []planItem, idx int) {
	if len(plan) == 0 {
		return
	}
	if idx < 0 {
		idx = 0
	}
	if idx >= len(plan) {
		idx = len(plan) - 1
	}
	m.planIdx = idx
	target := m.planScrollTargetFor(plan, idx)
	m.setRunTabScroll("details", target)
}

func (m *Model) clampPlanIdx(plan []planItem) int {
	if len(plan) == 0 {
		m.planIdx = 0
		return 0
	}
	if m.planIdx < 0 {
		m.planIdx = 0
	}
	if m.planIdx >= len(plan) {
		m.planIdx = len(plan) - 1
	}
	return m.planIdx
}

func (m *Model) planGlyph(item planItem) (string, string) {
	glyph := "○"
	status := item.State
	if status == "done" {
		status = "completed"
	}
	switch item.State {
	case "running":
		glyph = "◆"
	case "waiting":
		glyph = "▲"
	case "completed":
		glyph = "✓"
	case "failed":
		glyph = "✕"
	case "skipped":
		glyph = "○"
	case "unknown":
		glyph = "?"
	default:
		glyph = "○"
	}
	return glyph, status
}

func planSourceLabel(item planItem) string {
	if item.Planned {
		if item.Step == nil {
			return "planned"
		}
		if item.Explicit {
			return "planned·correlated"
		}
		return "planned·observed"
	}
	if item.ObservedOnly {
		return "observed"
	}
	return "observed"
}

func (m *Model) planRowLine(item planItem, selected bool, width int) string {
	g, stText := m.planGlyph(item)
	arrow := "  "
	if selected {
		arrow = "▸ "
	}
	idx := ""
	if item.Planned && item.Index > 0 {
		idx = fmt.Sprintf("%d. ", item.Index)
	}
	plain := fmt.Sprintf("%s%s %s [%s] %s%s · %s", arrow, g, planSourceLabel(item), stText, idx, redact.SanitizeLine(item.Label), redact.SanitizeLine(item.Evidence))
	if selected {
		return m.st.Selected.Render(clipPlain(plain, width))
	}
	style := m.st.Muted
	switch item.State {
	case "running":
		style = m.st.Accent
	case "waiting":
		style = m.st.Warning
	case "completed":
		style = m.st.Success
	case "failed":
		style = m.st.Danger
	case "unknown":
		style = m.st.Warning
	}
	return clipANSI(style.Render(clipPlain(plain, max(8, width))), width)
}

func (m *Model) planDetailLines(item planItem, width int) []string {
	g, stText := m.planGlyph(item)
	var out []string
	head := fmt.Sprintf("Selected plan item · %s [%s] %s", planSourceLabel(item), stText, redact.SanitizeLine(item.Label))
	out = append(out, clipANSI(m.st.Title.Render(g)+" "+m.st.Text.Render(clipPlain(head, max(8, width-2))), width))
	for _, l := range wrapPlain("Evidence: "+redact.SanitizeLine(item.Evidence), max(8, width)) {
		out = append(out, clipANSI(m.st.Muted.Render(l), width))
	}
	if item.Step != nil {
		b := item.Step
		detail := fmt.Sprintf("Boundary index %d · status %s", b.Index, orDash(b.Status))
		if b.Explicit {
			detail += " · explicit correlation"
		} else {
			detail += " · not correlated to a planned step"
		}
		if !b.StartedAt.IsZero() {
			detail += " · started " + b.StartedAt.Local().Format("15:04:05")
		}
		if !b.CompletedAt.IsZero() {
			detail += " · completed " + b.CompletedAt.Local().Format("15:04:05")
		}
		for _, l := range wrapPlain(detail, max(8, width)) {
			out = append(out, clipANSI(m.st.Subtle.Render(l), width))
		}
		if b.Commit != "" {
			for _, l := range wrapPlain("Step commit (Git-verified): "+redact.SanitizeLine(b.Commit), max(8, width)) {
				out = append(out, clipANSI(m.st.Success.Render(l), width))
			}
		}
		if b.SkipReason != "" {
			for _, l := range wrapPlain("Skip note: "+redact.SanitizeLine(b.SkipReason), max(8, width)) {
				out = append(out, clipANSI(m.st.Warning.Render(l), width))
			}
		}
		for _, p := range b.ChangedFiles {
			line := fmt.Sprintf("Δ %s [%s] Git-verified", redact.SanitizeLine(p.Path), redact.SanitizeLine(p.Status))
			out = append(out, clipANSI(m.st.Text.Render(clipPlain(line, width)), width))
		}
		for _, c := range b.Commits {
			line := fmt.Sprintf("commit %s %s", redact.SanitizeLine(c.Hash), redact.SanitizeLine(c.Subject))
			out = append(out, clipANSI(m.st.Success.Render(clipPlain(line, width)), width))
		}
	}
	return out
}

// currentStepSummary reports the current planned or observed step without
// inventing percentages or mapping model turns to planned work.
func (m *Model) currentStepSummary(run *state.Run) string {
	plan := m.runPlan(run)
	if len(plan) == 0 {
		return "step none observed"
	}
	idx := -1
	for _, want := range [][]string{{"running", "waiting"}, {"failed"}, {"completed", "skipped", "unknown"}} {
		for i := len(plan) - 1; i >= 0; i-- {
			for _, st := range want {
				if plan[i].State == st {
					idx = i
					break
				}
			}
			if idx >= 0 {
				break
			}
		}
		if idx >= 0 {
			break
		}
	}
	if idx < 0 {
		planned, observed := 0, 0
		for _, it := range plan {
			if it.Planned {
				planned++
			} else {
				observed++
			}
		}
		return fmt.Sprintf("step none observed (%d planned · %d observed pending)", planned, observed)
	}
	it := plan[idx]
	if it.Planned {
		plannedTotal := len(plan)
		if run.Brief != nil && len(run.Brief.Steps) > 0 {
			plannedTotal = len(run.Brief.Steps)
		}
		stepNum := it.Index
		if stepNum <= 0 {
			stepNum = idx + 1
		}
		return fmt.Sprintf("step %d/%d %s (planned): %s", stepNum, plannedTotal, it.State, redact.SanitizeLine(it.Label))
	}
	return fmt.Sprintf("observed boundary %s: %s", it.State, redact.SanitizeLine(it.Label))
}

// clipZoneRows shifts click zones generated for a scrollable line block and
// keeps only rows that remain visible at topY..topY+height-1.
func clipZoneRows(zones []clickZone, start, height, topY int) []clickZone {
	if len(zones) == 0 {
		return nil
	}
	out := make([]clickZone, 0, len(zones))
	for _, z := range zones {
		z.Y0 -= start
		z.Y1 -= start
		if z.Y1 < topY || z.Y0 >= topY+height {
			continue
		}
		out = append(out, z)
	}
	return out
}

// navigatePlanGroup moves selection to the first item of the next/previous
// group. It returns false when the plan is not grouped or no group remains.
func (m *Model) navigatePlanGroup(plan []planItem, delta int) (int, bool) {
	if !usePlanGroups(len(plan)) || len(plan) == 0 {
		return 0, false
	}
	sel := m.clampPlanIdx(plan)
	group := m.planGroupOf(sel)
	next := group + delta
	groups := (len(plan) + planGroupSize - 1) / planGroupSize
	if next < 0 || next >= groups {
		return 0, false
	}
	start, _ := m.planGroupBounds(next, len(plan))
	return start, true
}

func (m *Model) planFollowHint() string {
	if m.planFollow {
		return "follow on"
	}
	return "follow off"
}

func (m *Model) planSummaryLine(run *state.Run, width, baseY int) string {
	plan := m.runPlan(run)
	if len(plan) == 0 {
		return ""
	}
	planned, observed := 0, 0
	for _, it := range plan {
		if it.Planned {
			planned++
		} else {
			observed++
		}
	}
	idx := m.clampPlanIdx(plan)
	sel := plan[idx]
	text := fmt.Sprintf("Plan · %d planned · %d observed · selected %d/%d [%s] %s", planned, observed, idx+1, len(plan), sel.State, redact.SanitizeLine(sel.Label))
	if usePlanGroups(len(plan)) {
		text += fmt.Sprintf(" · phase %d/%d", m.planGroupOf(idx)+1, (len(plan)+planGroupSize-1)/planGroupSize)
		if m.planFollow {
			text += " · follow on"
		}
	}
	line := "▸ " + clipPlain(text, max(8, width-2))
	m.runTabZones = append(m.runTabZones, clickZone{Y0: baseY, Y1: baseY, X0: 0, X1: max(4, width-1), Kind: "run-tab", ID: "details"})
	return clipANSI(m.st.Muted.Render(line), width)
}

// ---- descendant counts ----

// descendantCounts returns unique descendant counts across all depths,
// cycle-safe. live counts non-background active/waiting descendants; spawned
// counts every unique descendant agent.
func descendantCounts(run *state.Run, id string) (live, spawned int) {
	if run == nil || id == "" {
		return 0, 0
	}
	children := map[string][]*state.Agent{}
	for _, a := range run.AgentList() {
		if a == nil || a.ID == "" || a.ParentID == "" || a.ParentID == a.ID {
			continue
		}
		children[a.ParentID] = append(children[a.ParentID], a)
	}
	visited := map[string]bool{id: true}
	queue := []string{id}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, ch := range children[cur] {
			if ch == nil || visited[ch.ID] {
				continue
			}
			visited[ch.ID] = true
			spawned++
			if ch.Role != "background" && (ch.Status == state.AgentActive || ch.Status == state.AgentWaiting) {
				live++
			}
			queue = append(queue, ch.ID)
		}
	}
	return live, spawned
}

// ---- tab panels ----

func (m *Model) usageLines(run *state.Run, width int) []string {
	if run == nil {
		return nil
	}
	var out []string
	wrap := func(text string, style func(...string) string) {
		for _, l := range wrapPlain(text, max(8, width)) {
			out = append(out, clipANSI(style(l), width))
		}
	}
	if run.Usage.Known() {
		wrap("Usage (streamed, deduplicated): "+strings.Join(usageBreakdown(run.Usage), " · ")+" · source "+orDash(redact.SanitizeLine(run.Usage.Source)), m.st.Text.Render)
	} else {
		out = append(out, clipANSI(m.st.Muted.Render("Usage: tokens unknown · cost unknown (provider supplied none)"), width))
	}
	if run.SessionUsage != nil && run.SessionUsage.Known() {
		src := redact.SanitizeLine(run.SessionSource)
		if src == "" {
			src = "session"
		}
		wrap("Session (scoped): "+strings.Join(usageBreakdown(*run.SessionUsage), " · ")+" · source "+src+" · separate from streamed usage", m.st.Subtle.Render)
	} else {
		out = append(out, clipANSI(m.st.Muted.Render("Session (scoped): none fetched yet · separate from streamed usage"), width))
	}
	if m.sessionErr != "" && (m.sessionErrRunID == "" || m.sessionErrRunID == run.ID) {
		wrap("Session fetch: "+redact.SanitizeLine(m.sessionErr), m.st.Warning.Render)
	}
	return out
}

func (m *Model) detailPanelLines(run *state.Run, width int) ([]string, map[int]int) {
	var out []string
	planLine := map[int]int{}
	plan := m.runPlan(run)
	if len(plan) == 0 {
		out = append(out, clipANSI(m.st.Muted.Render("PLAN · no planned steps or observed boundaries yet"), width))
	} else {
		out = append(out, clipANSI(m.st.Heading.Render("PLAN · planned vs observed (selectable)"), width))
		selIdx := m.clampPlanIdx(plan)
		if m.planFollow {
			cur := m.currentPlanIndex(plan)
			if cur != selIdx {
				selIdx = cur
				m.planIdx = cur
			}
		}
		for _, row := range m.planDisplayRows(plan, selIdx) {
			if row.Group {
				text := m.planGroupHeaderLine(row.Start, row.End, row.Counts, row.Collapsed)
				style := m.st.Heading.Render
				if row.Collapsed {
					style = m.st.Muted.Render
				}
				out = append(out, clipANSI(style(clipPlain(text, max(8, width))), width))
				continue
			}
			i := row.PlanIdx
			planLine[i] = len(out)
			out = append(out, m.planRowLine(plan[i], i == selIdx, width))
		}
		if m.planFollow {
			m.setRunTabScroll("details", m.planScrollTargetFor(plan, selIdx))
		}
		out = append(out, "")
		out = append(out, m.planDetailLines(plan[selIdx], width)...)
		out = append(out, "")
	}
	out = append(out, clipANSI(m.st.Heading.Render("USAGE & SESSION"), width))
	out = append(out, m.usageLines(run, width)...)
	if strings.TrimSpace(run.SessionID) != "" || strings.TrimSpace(run.SessionSource) != "" {
		line := "Session ID " + orDash(redact.SanitizeLine(run.SessionID)) + " · scope workspace " + redact.SanitizeLine(run.Workspace)
		for _, l := range wrapPlain(line, max(8, width)) {
			out = append(out, clipANSI(m.st.Muted.Render(l), width))
		}
	}
	out = append(out, "")
	if a := m.selectedRunAgent(run); a != nil {
		out = append(out, clipANSI(m.st.Heading.Render("SELECTED AGENT · detail"), width))
		out = append(out, m.agentDetailLines(a, width)...)
	} else {
		counts := run.AgentCounts()
		out = append(out, clipANSI(m.st.Heading.Render("AGENTS · summary (select an agent in Activity)"), width))
		line := fmt.Sprintf("live %d · waiting %d · done %d · failed %d · inactive %d · total %d", counts.Live, counts.Waiting, counts.Done, counts.Failed, counts.Inactive, counts.Total)
		for _, l := range wrapPlain(line, max(8, width)) {
			out = append(out, clipANSI(m.st.Text.Render(l), width))
		}
		if root := run.Agents[run.RootAgentID]; root != nil {
			for _, l := range wrapPlain("Current task: "+orDash(redact.SanitizeLine(strings.TrimSpace(root.Task))), max(8, width)) {
				out = append(out, clipANSI(m.st.Muted.Render(l), width))
			}
		}
	}
	out = append(out, "")
	out = append(out, clipANSI(m.st.Heading.Render("RUN DETAILS"), width))
	meta := []string{
		"Run " + redact.SanitizeLine(run.ID) + " · status " + orDash(string(run.Status)) + " · phase " + m.runPhase(run),
		"Elapsed " + elapsedClock(m.runElapsed(run)) + " · updated " + formatRunStamp(run.UpdatedAt) + " · started " + formatRunStamp(run.StartedAt) + " · ended " + formatRunStamp(run.EndedAt),
		"Workspace " + redact.SanitizeLine(run.Workspace) + " · branch " + orDash(redact.SanitizeLine(run.Branch)) + " · base " + orDash(redact.SanitizeLine(run.BaseHead)),
		"Planner " + orDash(redact.SanitizeLine(run.Planner)) + " · planner model " + orDash(redact.SanitizeLine(run.PlannerModel)),
		"Executor model " + orDash(redact.SanitizeLine(run.ExecutorModel)) + " · agent " + orDash(redact.SanitizeLine(run.AgentName)) + " · provider " + orDash(redact.SanitizeLine(run.Provider)),
		"Permissions " + orDash(redact.SanitizeLine(run.Permissions)) + " · git policy " + orDash(redact.SanitizeLine(runGitPolicy(run))) + " · hands-free " + onOff(run.HandsFree),
		"Session " + orDash(redact.SanitizeLine(run.SessionID)) + " · source " + orDash(redact.SanitizeLine(run.SessionSource)) + " · model turns " + fmt.Sprintf("%d", run.ModelTurns),
	}
	if strings.TrimSpace(run.Task) != "" {
		meta = append(meta, "Task "+redact.SanitizeLine(run.Task))
	}
	if run.Brief != nil {
		meta = append(meta, "Brief "+orDash(redact.SanitizeLine(run.Brief.Title))+" · "+redact.SanitizeLine(run.Brief.Objective))
		meta = append(meta, "Planned steps "+fmt.Sprintf("%d", len(run.Brief.Steps))+" · acceptance "+fmt.Sprintf("%d", len(run.Brief.AcceptanceCriteria))+" · tests "+fmt.Sprintf("%d", len(run.Brief.Tests)))
	}
	if run.ResumeOf != "" {
		meta = append(meta, "Resume of "+redact.SanitizeLine(run.ResumeOf)+" · resumed session "+onOff(run.ResumedSession)+" · continuation "+orDash(redact.SanitizeLine(run.Continuation))+" · reason "+orDash(redact.SanitizeLine(run.ContinuationReason)))
	}
	if run.FollowUp != "" {
		meta = append(meta, "Follow-up "+redact.Clean(run.FollowUp))
	}
	if run.Error != "" {
		meta = append(meta, "Error "+redact.SanitizeLine(run.Error))
	}
	if run.GitEvidenceError != "" {
		meta = append(meta, "Git evidence error "+redact.SanitizeLine(run.GitEvidenceError))
	}
	if run.StepSkipNote != "" {
		meta = append(meta, "Step skip note "+redact.SanitizeLine(run.StepSkipNote))
	}
	if run.Demo {
		meta = append(meta, "Input: offline demo · synthetic events")
	}
	for _, line := range meta {
		for _, l := range wrapPlain(line, max(8, width)) {
			out = append(out, clipANSI(m.st.Muted.Render(l), width))
		}
	}
	return out, planLine
}

func formatRunStamp(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	return t.Local().Format("15:04:05")
}

func (m *Model) selectedRunAgent(run *state.Run) *state.Agent {
	if run == nil || m.selAgent == "" {
		return nil
	}
	return run.Agents[m.selAgent]
}

func (m *Model) testsPanelLines(run *state.Run, width int) []string {
	var out []string
	if len(run.Tests) == 0 {
		out = append(out, clipANSI(m.st.Muted.Render("No tests reported yet."), width))
		out = append(out, clipANSI(m.st.Subtle.Render("Reported results are labelled reported and are never called Git-verified."), width))
		out = append(out, clipANSI(m.st.Subtle.Render("Only recognized test-runner commands count; ordinary shell reads do not claim a pass."), width))
		return out
	}
	passed, failed, other := 0, 0, 0
	for _, t := range run.Tests {
		status := strings.ToLower(t.Status)
		switch {
		case strings.Contains(status, "pass"):
			passed++
		case strings.Contains(status, "fail"):
			failed++
		default:
			other++
		}
	}
	summary := fmt.Sprintf("Reported results: %d · pass %d · fail %d", len(run.Tests), passed, failed)
	if other > 0 {
		summary += fmt.Sprintf(" · unclassified %d", other)
	}
	out = append(out, clipANSI(m.st.Muted.Render(summary), width))
	for _, t := range run.Tests {
		glyph := "▲"
		st := m.st.Warning
		status := redact.SanitizeLine(t.Status)
		lower := strings.ToLower(t.Status)
		if strings.Contains(lower, "pass") {
			glyph, st = "✓", m.st.Success
		} else if strings.Contains(lower, "fail") {
			glyph, st = "✕", m.st.Danger
		}
		if !strings.Contains(lower, "reported") {
			status += " (reported)"
		}
		meta := ""
		if t.AgentID != "" {
			meta += " · agent " + m.shortAgentName(t.AgentID)
		}
		if !t.Time.IsZero() {
			meta += " · " + t.Time.Local().Format("15:04:15")
		}
		line := redact.SanitizeLine(t.Name) + " — " + status + meta
		for i, l := range wrapPlain(line, max(8, width-2)) {
			if i == 0 {
				out = append(out, clipANSI(st.Render(glyph)+" "+m.st.Text.Render(l), width))
			} else {
				out = append(out, clipANSI("  "+m.st.Text.Render(l), width))
			}
		}
		if strings.TrimSpace(t.Detail) != "" {
			for _, l := range wrapPlain(redact.SanitizeLine(t.Detail), max(8, width-4)) {
				out = append(out, clipANSI(m.st.Subtle.Render("    "+l), width))
			}
		}
	}
	out = append(out, clipANSI(m.st.Subtle.Render("Reported tests are not Git-verified and ordinary shell reads are not test runs."), width))
	return out
}

func (m *Model) changesPanelLines(run *state.Run, width int) []string {
	var out []string
	if len(run.ChangedFiles) > 0 {
		out = append(out, clipANSI(m.st.Heading.Render("GIT-VERIFIED WORKING CHANGES"), width))
		for _, f := range run.ChangedFiles {
			tags := []string{}
			if f.Committed {
				tags = append(tags, "committed")
			}
			if f.Preexisting {
				tags = append(tags, "pre-existing")
			}
			if !f.Verified {
				tags = append(tags, "not Git-verified")
			} else {
				tags = append(tags, "Git-verified")
			}
			line := fmt.Sprintf("Δ %s [%s] · %s", redact.SanitizeLine(f.Path), orDash(redact.SanitizeLine(f.Status)), strings.Join(tags, " · "))
			for _, l := range wrapPlain(line, max(8, width)) {
				out = append(out, clipANSI(m.st.Text.Render(l), width))
			}
		}
	} else {
		label := "Git-verified working changes: none observed (Git-verified)"
		if m.isActiveRun(run) || run.Status == state.StatusRunning {
			label = "Git-verified working changes: none observed yet (not yet verified)"
		}
		out = append(out, clipANSI(m.st.Muted.Render(label), width))
	}
	out = append(out, "")
	out = append(out, clipANSI(m.st.Heading.Render("REPORTED FILE EVENTS (not Git-verified)"), width))
	seen := map[string]int{}
	var order []string
	for _, e := range run.Events {
		if e.Type != event.FileChange {
			continue
		}
		name := strings.TrimSpace(redact.SanitizeLine(e.Name))
		if name == "" {
			name = strings.TrimSpace(redact.SanitizeLine(e.Text))
		}
		if name == "" {
			continue
		}
		if _, ok := seen[name]; !ok {
			order = append(order, name)
		}
		seen[name]++
	}
	if len(order) == 0 {
		out = append(out, clipANSI(m.st.Muted.Render("No reported file events observed."), width))
	} else {
		const limit = 24
		for i, name := range order {
			if i >= limit {
				out = append(out, clipANSI(m.st.Muted.Render(fmt.Sprintf("… %d more reported path(s) hidden (bounded)", len(order)-limit)), width))
				break
			}
			line := fmt.Sprintf("○ %s · reported %d event(s) (not Git-verified)", name, seen[name])
			if seen[name] > 1 {
				line += fmt.Sprintf(" (×%d)", seen[name])
			}
			for _, l := range wrapPlain(line, max(8, width)) {
				out = append(out, clipANSI(m.st.Warning.Render(l), width))
			}
		}
	}
	// Step-level skip notes and skipped paths.
	var skipNotes []string
	if run.StepSkipNote != "" {
		skipNotes = append(skipNotes, run.StepSkipNote)
	}
	for _, step := range run.Steps {
		label := strings.TrimSpace(redact.SanitizeLine(step.Label))
		if label == "" {
			label = fmt.Sprintf("step %d", step.Index)
		}
		if step.SkipReason != "" {
			skipNotes = append(skipNotes, label+": "+redact.SanitizeLine(step.SkipReason))
		}
		if len(step.SkippedPaths) > 0 {
			skipNotes = append(skipNotes, label+": skipped paths "+strings.Join(step.SkippedPaths, ", "))
		}
	}
	if len(run.SkippedPaths) > 0 {
		skipNotes = append(skipNotes, "skipped paths: "+strings.Join(run.SkippedPaths, ", "))
	}
	if len(skipNotes) > 0 {
		out = append(out, "")
		out = append(out, clipANSI(m.st.Heading.Render("SKIP NOTES · unrelated work left untouched"), width))
		for _, note := range skipNotes {
			for _, l := range wrapPlain("▲ "+redact.SanitizeLine(note), max(8, width)) {
				out = append(out, clipANSI(m.st.Warning.Render(l), width))
			}
		}
	}
	return out
}

func (m *Model) commitsPanelLines(run *state.Run, width int) []string {
	var out []string
	line := fmt.Sprintf("Policy %s · no pushes", runGitPolicy(run))
	out = append(out, clipANSI(m.st.Muted.Render(line), width))
	out = append(out, clipANSI(m.st.Subtle.Render("Commits are based on explicit Git policy boundaries, never model-turn completion."), width))
	if len(run.Commits) == 0 {
		label := "Commits: none observed (Git-verified)"
		if m.isActiveRun(run) || run.Status == state.StatusRunning {
			label = "Commits: none observed yet (not yet verified)"
		}
		out = append(out, clipANSI(m.st.Muted.Render(label), width))
		return out
	}
	commits := append([]state.Commit(nil), run.Commits...)
	sort.SliceStable(commits, func(i, j int) bool {
		return commits[i].Time.Before(commits[j].Time)
	})
	for _, c := range commits {
		source := c.Source
		if source == "" {
			source = "git"
		}
		verify := "Git-verified"
		if source == "executor" {
			verify = "reported by executor"
		}
		meta := []string{"source " + redact.SanitizeLine(source) + " (" + verify + ")"}
		if c.Trigger != "" {
			meta = append(meta, "trigger "+redact.SanitizeLine(c.Trigger))
		}
		if c.Step > 0 {
			meta = append(meta, fmt.Sprintf("step %d", c.Step))
		}
		if !c.Time.IsZero() {
			meta = append(meta, c.Time.Local().Format("15:04:05"))
		}
		head := fmt.Sprintf("%s %s", redact.SanitizeLine(c.Hash), redact.SanitizeLine(c.Subject))
		for i, l := range wrapPlain(head+" · "+strings.Join(meta, " · "), max(8, width-2)) {
			if i == 0 {
				out = append(out, clipANSI(m.st.Success.Render("✓ ")+m.st.Text.Render(clipPlain(l, max(8, width-2))), width))
			} else {
				out = append(out, clipANSI("  "+m.st.Muted.Render(l), width))
			}
		}
	}
	return out
}

func (m *Model) runTabPanelLines(run *state.Run, tab string, width int) ([]string, map[int]int) {
	switch tab {
	case "details":
		return m.detailPanelLines(run, width)
	case "tests":
		return m.testsPanelLines(run, width), nil
	case "changes":
		return m.changesPanelLines(run, width), nil
	case "commits":
		return m.commitsPanelLines(run, width), nil
	}
	return nil, nil
}

func (m *Model) runTabHeading(tab, note string, width int) string {
	title := "DETAILS"
	sub := "plan · usage · selected agent · metadata"
	switch tab {
	case "tests":
		title = "TESTS"
		sub = "reported results (not Git-verified)"
	case "changes":
		title = "CHANGES"
		sub = "Git-verified paths + reported events"
	case "commits":
		title = "COMMITS"
		sub = "Git-verified metadata · no pushes"
	}
	text := title + " · " + sub
	if note != "" {
		text += " · " + note
	}
	return clipANSI(m.st.Heading.Render(title)+" "+m.st.Muted.Render(clipPlain(text[len(title):], max(8, width-strWidth(title)))), width)
}
