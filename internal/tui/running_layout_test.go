package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func runningLayoutTestModel(t *testing.T, width, height int) *Model {
	t.Helper()
	m, _ := newTestModel(t, false)
	m.opt.Now = func() time.Time { return time.Date(2026, 6, 1, 12, 0, 25, 0, time.Local) }
	r := newAgentsTestRun()
	m.run = r
	m.mode = ModeRunning
	m.running = false
	m.activeRun = nil
	m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return m
}

func TestInlineSectionsStayReadableWhenHeadingLeavesLittleRoom(t *testing.T) {
	// A heading wider than the pane must not drop its items.
	m := runningLayoutTestModel(t, 80, 24)
	layout := m.inlineSection("Background jobs (separate from active agents)", []string{"first job", "second job"}, 20)
	if len(layout.lines) != 3 || len(layout.rows) != 2 || len(layout.shifts) != 2 {
		t.Fatalf("narrow stacked layout = %+v", layout)
	}
	joined := stripANSI(strings.Join(layout.lines, "\n"))
	for _, want := range []string{"first job", "second job"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("narrow stacked section dropped %q:\n%s", want, joined)
		}
	}
	if layout.rows[0] != 1 || layout.rows[1] != 2 || layout.shifts[0] != 2 || layout.shifts[1] != 2 {
		t.Fatalf("narrow stacked item positions = %+v", layout)
	}

	// Wide split-pane left width (52 cells) stacks headings above the full
	// background job and approval wait rows instead of clipping them to a
	// couple of cells after the heading.
	m = runningLayoutTestModel(t, 120, 40)
	view := plainView(m)
	for _, want := range []string{
		"Background jobs (separate)",
		"lint: go vet [bg:lint]",
		"Approval waits (separate)",
		"WAITING reviewer · bash: go test ./...",
		"Inactive agents · done / failed",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("120x40 left pane missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)
	lines := strings.Split(view, "\n")
	for _, z := range m.agentZones {
		if z.Kind == "agent" && z.ID == "bg:lint" {
			if z.Y0 >= len(lines) || !strings.Contains(lines[z.Y0], "WAITING lint: go vet") {
				t.Fatalf("background job click zone row %d does not match rendered row: %+v\n%s", z.Y0, z, view)
			}
		}
	}

	// Narrow 64x20 keeps the compact headings on one row so both Background
	// jobs and Approval waits remain in the first summary window, while the
	// item text (status, name, and approval actor) is still readable.
	m = runningLayoutTestModel(t, 64, 20)
	view = plainView(m)
	for _, want := range []string{
		"Background jobs (separate)",
		"WAITING lint: go vet",
		"Approval waits (separate)",
		"WAITING reviewer · bash: go test",
		"TIMELINE",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("64x20 run view missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)
}

func TestSelectionRevealScrollsSelectedAgentIntoView(t *testing.T) {
	m := runningLayoutTestModel(t, 64, 20)
	initial := plainView(m)
	if strings.Contains(initial, "FAILED test-runner [child:test]") {
		t.Fatalf("fixture expected failing inactive row below fold initially:\n%s", initial)
	}
	// x jumps to the failing agent; the narrow summary must scroll to show the
	// selected row instead of leaving it offscreen.
	send(m, "x")
	view := plainView(m)
	if m.selAgent != "child:test" || m.narrowTopScroll == 0 {
		t.Fatalf("jump selection=%q scroll=%d", m.selAgent, m.narrowTopScroll)
	}
	if !strings.Contains(view, "▸ ✕ FAILED test-runner [child:test]") {
		t.Fatalf("64x20 jump did not reveal selected failing agent:\n%s", view)
	}
	assertFrameBounds(t, m)

	// The reveal is one-shot so manual paging can still inspect evidence.
	scrollAfterJump := m.narrowTopScroll
	send(m, "tab") // return focus to the agents summary from error-scoped timeline
	if m.activityFocus != 0 {
		t.Fatalf("tab focus=%d, want agents summary", m.activityFocus)
	}
	send(m, "pgdown")
	_ = plainView(m)
	if m.narrowTopScroll <= scrollAfterJump {
		t.Fatalf("manual pgdown did not scroll after reveal: before=%d after=%d", scrollAfterJump, m.narrowTopScroll)
	}

	// Wide split-pane layouts scroll the left pane for offscreen selections too.
	m = runningLayoutTestModel(t, 120, 14)
	_ = plainView(m)
	send(m, "x")
	wide := plainView(m)
	if !strings.Contains(wide, "▸ ✕ FAILED test-runner [child:test]") {
		t.Fatalf("120x14 jump did not reveal selected failing agent:\n%s", wide)
	}
	assertFrameBounds(t, m)
}
