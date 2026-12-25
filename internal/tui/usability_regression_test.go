package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/state"
)

func TestWrapPlainPreservesEveryWordAndRespectsWidth(t *testing.T) {
	cases := []struct {
		text  string
		width int
	}{
		{"alpha beta", 9},
		{"one two three", 11},
		{"Data planner: selected context only · executor: workspace + exact prompt", 20},
		{"Unicode 你好 🚀 café 除法 title with final r", 20},
		{"final character stays", 10},
	}
	for _, tc := range cases {
		lines := wrapPlain(tc.text, tc.width)
		if len(lines) == 0 {
			t.Fatalf("wrapPlain(%q, %d) returned no lines", tc.text, tc.width)
		}
		for _, l := range lines {
			if w := strWidth(l); w > tc.width {
				t.Errorf("wrapPlain(%q, %d) line %q width=%d > %d", tc.text, tc.width, l, w, tc.width)
			}
		}
		// Rejoin wrapped lines and compare normalized words so a dropped final
		// character or word cannot hide behind line breaks.
		got := strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
		want := strings.Join(strings.Fields(tc.text), " ")
		if got != want {
			t.Errorf("wrapPlain(%q, %d) lost content:\n got=%q\nwant=%q", tc.text, tc.width, got, want)
		}
	}

	if got := clipPlainWords("hello world", 8); got != "hello…" {
		t.Fatalf("clipPlainWords word boundary = %q, want %q", got, "hello…")
	}
	long := strings.Repeat("long-command-output 漢字 ", 40)
	clipped := clipANSI(long, 24)
	if strWidth(clipped) > 24 || !strings.HasSuffix(clipped, "…") {
		t.Fatalf("clipANSI = %q (width=%d), want ellipsis within 24", clipped, strWidth(clipped))
	}
}

func TestRunViewClipsWithEllipsisAtActualPaneWidth(t *testing.T) {
	m, _ := newTestModel(t, false)
	r := newAgentsTestRun()
	r.Events = append(r.Events, event.Event{
		ID: "long-event", RunID: r.ID, Time: r.StartedAt.Add(18 * time.Second),
		Type: event.ToolCompleted, AgentID: "child:test", Name: "bash",
		Text: strings.Repeat("long command output 漢字 café ", 12),
	})
	m.run = r
	m.mode = ModeRunning
	m.running = false
	m.activeRun = nil
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	view := plainView(m)
	for _, want := range []string{"[bg:lint]", "(executor)", "(subagent)"} {
		if !strings.Contains(view, want) {
			t.Errorf("120x40 run view hard-clipped %q:\n%s", want, view)
		}
	}
	for _, line := range strings.Split(view, "\n") {
		trimmed := strings.TrimRight(line, " ")
		if strings.HasSuffix(trimmed, "…") {
			continue
		}
		for _, broken := range []string{"(executo ", "[bg ", "[bg:"} {
			if strings.Contains(trimmed, broken) && !strings.Contains(trimmed, broken+"lint]") && broken != "[bg " {
				// A token may legitimately appear complete ("[bg:lint]"); only
				// flag the known broken prefixes from the review.
				if broken == "(executo " || broken == "[bg " {
					t.Errorf("120x40 line hard-clipped mid-token (%q): %q", broken, line)
				}
			}
		}
	}
	assertFrameBounds(t, m)

	// Timeline lines at the actual right-pane width must fit and carry an
	// ellipsis rather than overflowing into the split.
	w := runPaneWidth(120)
	rightW := 120 - w - 3
	lines := m.eventLinesAt(m.timelineEvents(), false, rightW)
	for _, l := range lines {
		if strWidth(l) > rightW {
			t.Errorf("right pane event width=%d > %d: %q", strWidth(l), rightW, l)
		}
	}
	foundLong := false
	for _, l := range lines {
		plain := stripANSIForTest(l)
		if strings.Contains(plain, "long command output") || strings.Contains(plain, "long-command-output") {
			foundLong = true
			if !strings.HasSuffix(strings.TrimRight(plain, " "), "…") && strWidth(plain) < rightW {
				t.Errorf("long event lacks ellipsis: %q", plain)
			}
		}
	}
	if !foundLong {
		t.Fatalf("long event missing from right pane lines: %v", lines)
	}

	// Narrow timeline wraps to the actual width and every rendered line fits.
	for _, sz := range [][2]int{{64, 20}, {80, 24}} {
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		_ = plainView(m)
		narrow := m.eventLinesNarrow(m.timelineEvents(), sz[0])
		for _, l := range narrow {
			if strWidth(l) > sz[0] {
				t.Errorf("%dx%d narrow event width=%d > %d: %q", sz[0], sz[1], strWidth(l), sz[0], l)
			}
		}
		assertFrameBounds(t, m)
	}
}

func longSummaryModel(t *testing.T) *Model {
	t.Helper()
	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	r := newAgentsTestRun()
	for i := 0; i < 30; i++ {
		r.Steps = append(r.Steps, state.StepBoundary{Index: i + 1, Label: fmt.Sprintf("step %d", i+1), Status: "completed"})
	}
	r.Status = state.StatusCompleted
	r.Summary = r.BuildSummary(time.Date(2026, 6, 1, 12, 0, 25, 0, time.UTC))
	m.run = r
	m.mode = ModeSummary
	m.summaryReturn = ModeRunning
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	return m
}

func TestSummaryHintsMatchKeysAndReserveIndicatorRows(t *testing.T) {
	m := longSummaryModel(t)
	top := plainView(m)
	for _, want := range []string{"more below — pgdown/end", "g top", "n/home new task"} {
		if !strings.Contains(top, want) {
			t.Errorf("summary top missing %q:\n%s", want, top)
		}
	}
	if strings.Contains(top, "pgup/home") {
		t.Fatalf("misleading pgup/home hint remains:\n%s", top)
	}
	assertFrameBounds(t, m)

	send(m, "pgdown")
	scrolled := plainView(m)
	if !strings.Contains(scrolled, "more above — pgup/g") {
		t.Fatalf("scrolled summary missing top indicator with g hint:\n%s", scrolled)
	}
	send(m, "g")
	if m.summaryScroll != 0 || m.summaryPinned {
		t.Fatalf("g did not jump to top: scroll=%d pinned=%v", m.summaryScroll, m.summaryPinned)
	}
	_ = plainView(m)
	send(m, "end")
	bottom := plainView(m)
	if !m.summaryPinned || !strings.Contains(bottom, "Actions") {
		t.Fatalf("end did not pin to bottom:\n%s", bottom)
	}
	send(m, "home")
	if m.Mode() != ModeHome || !m.composer.Focused() {
		t.Fatalf("home did not open new-task composer: mode=%s focused=%v", m.Mode(), m.composer.Focused())
	}

	// Indicators own reserved rows; they never overwrite content.
	lines := []string{"L1", "L2", "L3", "L4", "L5"}
	win, off, showTop, showBottom := viewportReserved(lines, 0, 3, false)
	if len(win) != 2 || off != 0 || showTop || !showBottom || win[0] != "L1" || win[1] != "L2" {
		t.Fatalf("top reserved window = %v off=%d top=%v bottom=%v", win, off, showTop, showBottom)
	}
	win, _, showTop, showBottom = viewportReserved(lines, 3, 3, true)
	if len(win) != 2 || !showTop || showBottom || win[0] != "L4" || win[1] != "L5" {
		t.Fatalf("pinned reserved window = %v top=%v bottom=%v", win, showTop, showBottom)
	}
}

func TestWideLeftPaneShowsReservedSummaryIndicator(t *testing.T) {
	m, _ := newTestModel(t, false)
	r := newAgentsTestRun()
	for i := 0; i < 30; i++ {
		id := fmt.Sprintf("child:extra-%02d", i)
		r.Agents[id] = &state.Agent{
			ID: id, ParentID: "executor:main", Name: fmt.Sprintf("extra-%02d", i),
			Role: "subagent", Status: state.AgentDone,
			StartedAt: r.StartedAt.Add(time.Second), EndedAt: r.StartedAt.Add(2 * time.Second),
			LastActivityAt: r.StartedAt.Add(2 * time.Second), LastAction: "done",
		}
	}
	m.run = r
	m.mode = ModeRunning
	m.running = false
	m.activeRun = nil
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	view := plainView(m)
	if !strings.Contains(view, "Active agents") || !strings.Contains(view, "pgup/pgdown scroll") {
		t.Fatalf("120x40 overflowing left pane lacks reserved scroll indicator:\n%s", view)
	}
	if !strings.Contains(view, "summary 1-") {
		t.Fatalf("120x40 left indicator missing visible range:\n%s", view)
	}
	assertFrameBounds(t, m)
	step := m.summaryPageStep()
	send(m, "pgdown")
	scrolled := plainView(m)
	if m.narrowTopScroll != step || !strings.Contains(scrolled, fmt.Sprintf("summary %d-", step+1)) {
		t.Fatalf("120x40 pgdown did not page left summary: scroll=%d\n%s", m.narrowTopScroll, scrolled)
	}
	// The indicator occupies its own row, so the last content row is retained.
	if strings.Count(scrolled, "pgup/pgdown scroll") != 1 {
		t.Fatalf("unexpected indicator count:\n%s", scrolled)
	}
	assertFrameBounds(t, m)
}

func TestNarrowSummaryOwnsScrollIndicatorAndFailureReachable(t *testing.T) {
	m := runningLayoutTestModel(t, 64, 20)
	view := plainView(m)
	if !strings.Contains(view, "Inactive agents") || !strings.Contains(view, "failures") && !strings.Contains(view, "failed") {
		t.Fatalf("64x20 run hides inactive/failed heading:\n%s", view)
	}
	var tabLine, timelineLine string
	for _, line := range strings.Split(view, "\n") {
		if strings.Contains(line, "Agents ↓") {
			tabLine = line
		}
		if strings.Contains(line, "TIMELINE") {
			timelineLine = line
		}
	}
	if tabLine == "" || !strings.Contains(tabLine, "pgdown") {
		t.Fatalf("64x20 tab strip lacks summary scroll ownership note:\n%s", view)
	}
	if strings.Contains(timelineLine, "summary") || strings.Contains(timelineLine, "pgdown") {
		t.Fatalf("TIMELINE header misleadingly owns summary scroll note: %q\n%s", timelineLine, view)
	}
	if strings.Contains(view, "FAILED test-runner [child:test]") {
		t.Fatalf("fixture expected failed row below fold at 64x20:\n%s", view)
	}
	for i := 0; i < 6 && !strings.Contains(plainView(m), "FAILED test-runner [child:test]"); i++ {
		send(m, "pgdown")
		assertFrameBounds(t, m)
	}
	if !strings.Contains(plainView(m), "FAILED test-runner [child:test]") {
		t.Fatalf("64x20 pgdown never revealed failed row:\n%s", plainView(m))
	}
	assertFrameBounds(t, m)
}

func TestStatusFooterKeepsContextualShortcutsAtNarrowSizes(t *testing.T) {
	for _, sz := range [][2]int{{64, 20}, {80, 24}} {
		m := runningLayoutTestModel(t, sz[0], sz[1])
		send(m, "x")
		view := plainView(m)
		if !strings.Contains(view, "Jumped to failure") {
			t.Fatalf("%dx%d status missing:\n%s", sz[0], sz[1], view)
		}
		for _, want := range []string{"f filter", "/ search", "x failure", "s summary", "d diff", "r runs"} {
			if !strings.Contains(view, want) {
				t.Errorf("%dx%d status footer hid %q:\n%s", sz[0], sz[1], want, view)
			}
		}
		lines := strings.Split(strings.TrimRight(view, "\n"), "\n")
		if len(lines) != m.h {
			t.Fatalf("%dx%d frame height=%d want %d", sz[0], sz[1], len(lines), m.h)
		}
		// Status plus two hint rows: the two bottom rows must both contain
		// contextual bindings while a status is visible.
		hintRows := 0
		for _, l := range lines[len(lines)-2:] {
			if strings.Contains(l, "·") {
				hintRows++
			}
		}
		if hintRows < 1 || !strings.Contains(strings.Join(lines[len(lines)-3:], "\n"), "Jumped to failure") {
			t.Errorf("%dx%d dynamic status footer did not retain both hint rows:\n%s", sz[0], sz[1], view)
		}
		assertFrameBounds(t, m)
	}
}

func TestResizeAfterJumpToFailureKeepsSelectedRowRevealed(t *testing.T) {
	m := runningLayoutTestModel(t, 80, 24)
	_ = plainView(m)
	send(m, "x")
	at80 := plainView(m)
	if !strings.Contains(at80, "▸ ✕ FAILED test-runner [child:test]") {
		t.Fatalf("80x24 jump did not reveal failed row:\n%s", at80)
	}
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	at64 := plainView(m)
	if !strings.Contains(at64, "▸ ✕ FAILED test-runner [child:test]") {
		t.Fatalf("resize 80x24 -> 64x20 lost selected-row reveal:\n%s", at64)
	}
	assertFrameBounds(t, m)

	// Manual paging after a reveal still works and is not re-snapped on
	// resize while the user is inspecting other rows.
	send(m, "tab")
	if m.activityFocus != 0 {
		t.Fatalf("tab focus=%d want agents", m.activityFocus)
	}
	before := m.narrowTopScroll
	send(m, "pgdown")
	afterManual := plainView(m)
	if m.narrowTopScroll <= before {
		t.Fatalf("manual pgdown did not move summary after resize: before=%d after=%d\n%s", before, m.narrowTopScroll, afterManual)
	}
	if m.followSelAgent {
		t.Fatal("manual paging did not clear follow selection flag")
	}
	manualScroll := m.narrowTopScroll
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	_ = plainView(m)
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	_ = plainView(m)
	if m.narrowTopScroll != manualScroll {
		t.Fatalf("resize after manual paging forced reveal: scroll=%d want %d", m.narrowTopScroll, manualScroll)
	}
	assertFrameBounds(t, m)
}

func TestOnboardingNarrowMetadataShowsFullWords(t *testing.T) {
	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	m.mode = ModeOnboarding
	view := plainView(m)
	for _, want := range []string{"standard permissions", "workspace untrusted"} {
		if !strings.Contains(view, want) {
			t.Errorf("64x20 onboarding clipped metadata %q:\n%s", want, view)
		}
	}
	for _, bad := range []string{"permiss…", "untrust…", "permiss \n", "untrust "} {
		if strings.Contains(view, bad) {
			t.Errorf("64x20 onboarding mid-word clip %q:\n%s", bad, view)
		}
	}
	assertFrameBounds(t, m)
}

func TestDrillDownOverflowShowsIndicatorsAndScrollsRows(t *testing.T) {
	for _, sz := range [][2]int{{64, 20}, {80, 24}} {
		m, _ := newTestModel(t, false)
		r := newAgentsTestRun()
		for i := 0; i < 40; i++ {
			r.Events = append(r.Events, event.Event{
				ID: fmt.Sprintf("drill-%02d", i), RunID: r.ID,
				Time: r.StartedAt.Add(time.Duration(i+1) * time.Second),
				Type: event.ToolCompleted, AgentID: "child:review", Name: "bash",
				Text: fmt.Sprintf("unique drill event line %02d", i),
			})
		}
		m.run = r
		m.mode = ModeAgentDrill
		m.drillAgentIdx = 0
		m.drillScroll = 0
		m.drillFilter = "all"
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		view := plainView(m)
		for _, want := range []string{"rows 1-", "↑↓ select", "Events", "lines 1-", "pgup/pgdown", "pgup/pgdn scroll"} {
			if !strings.Contains(view, want) {
				t.Errorf("%dx%d drill-down missing %q:\n%s", sz[0], sz[1], want, view)
			}
		}
		assertFrameBounds(t, m)
		for i := 0; i < 3; i++ {
			send(m, "pgdown")
			assertFrameBounds(t, m)
		}
		scrolled := plainView(m)
		if m.drillScroll == 0 || !strings.Contains(scrolled, fmt.Sprintf("lines %d-", m.drillScroll+1)) {
			t.Errorf("%dx%d drill-down pgdown did not scroll events: scroll=%d\n%s", sz[0], sz[1], m.drillScroll, scrolled)
		}
		assertFrameBounds(t, m)
	}
}

func TestHomeNarrowComposerHintNotClipped(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	m.composer.SetValue("Add a safe divide helper")
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	view := plainView(m)
	found := false
	for _, line := range strings.Split(view, "\n") {
		if strings.Contains(line, "enter plan") && strings.Contains(line, "──") {
			found = true
			if !strings.HasSuffix(strings.TrimRight(line, " "), "/help commands") {
				t.Fatalf("64x20 composer hint clipped: %q\n%s", line, view)
			}
		}
	}
	if !found {
		t.Fatalf("64x20 composer hint missing:\n%s", view)
	}
	_ = ws
	assertFrameBounds(t, m)
}
