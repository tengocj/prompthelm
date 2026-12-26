package tui

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
)

func actionZoneByID(t *testing.T, m *Model, id string) clickZone {
	t.Helper()
	for _, z := range m.actionZones {
		if z.ID == id {
			return z
		}
	}
	t.Fatalf("missing action zone %q in %+v", id, m.actionZones)
	return clickZone{}
}

func clickActionZone(t *testing.T, m *Model, id string) tea.Cmd {
	t.Helper()
	z := actionZoneByID(t, m, id)
	_, cmd := m.Update(tea.MouseMsg{
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
		X:      z.X0,
		Y:      z.Y0,
	})
	return cmd
}

// TestVerificationResizeMatrixHitAreasAndSummaryPin drives the review screens
// through every inspected geometry in both directions, clicking the rendered
// action zones after each resize. It also verifies that shrinking discards
// stale wide hit zones and that a summary pinned at the end stays pinned at
// the end across resizes with long Unicode content.
func TestVerificationResizeMatrixHitAreasAndSummaryPin(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	m.Update(tea.WindowSizeMsg{Width: 250, Height: 32})
	_ = plainView(m)

	// Wide geometry uses padded action labels; narrow geometry uses compact
	// labels. The shared helper picks whichever is rendered.
	send(m, "ctrl+u")
	send(m, "Add café 除法 🚀 safe divide helper")
	pump(m, clickButton(t, m, m.actionButtonLabel("Plan")))
	if m.Mode() != ModeQuestions {
		t.Fatalf("wide Plan click mode=%s err=%q", m.Mode(), m.errMsg)
	}
	send(m, "Use table tests for café 除法 ✅")
	pump(m, clickButton(t, m, m.actionButtonLabel("Send answer")))
	if m.Mode() != ModeBrief {
		t.Fatalf("wide Send answer click mode=%s err=%q", m.Mode(), m.errMsg)
	}
	sendAndPump(m, "end")
	lastField := m.fieldIdx
	if lastField != len(m.briefFields())-1 {
		t.Fatalf("end field=%d want %d", lastField, len(m.briefFields())-1)
	}

	transitions := [][2]int{{64, 20}, {80, 24}, {120, 40}, {250, 32}, {64, 20}, {120, 40}, {250, 32}, {64, 20}}
	for _, sz := range transitions {
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		assertFrameBounds(t, m)
		view := plainView(m)
		if m.Mode() != ModeBrief {
			t.Fatalf("%dx%d mode=%s want brief", sz[0], sz[1], m.Mode())
		}
		if m.fieldIdx != lastField {
			t.Fatalf("%dx%d field selection changed to %d", sz[0], sz[1], m.fieldIdx)
		}
		if !strings.Contains(view, "Review the execution brief") || !strings.Contains(view, "Commit policy") {
			t.Fatalf("%dx%d selected field/brief missing:\n%s", sz[0], sz[1], view)
		}
		for _, z := range m.actionZones {
			if z.X0 < 0 || z.X1 >= sz[0] || z.Y0 != 1 || z.Y1 != 1 {
				t.Fatalf("%dx%d brief action zone out of bounds: %+v", sz[0], sz[1], z)
			}
		}

		pump(m, clickActionZone(t, m, "a"))
		if m.Mode() != ModeApproval {
			t.Fatalf("%dx%d Review click mode=%s err=%q", sz[0], sz[1], m.Mode(), m.errMsg)
		}
		assertFrameBounds(t, m)
		_ = plainView(m)
		for _, z := range m.actionZones {
			if z.X0 < 0 || z.X1 >= sz[0] || z.Y0 != 1 || z.Y1 != 1 {
				t.Fatalf("%dx%d approval action zone out of bounds: %+v", sz[0], sz[1], z)
			}
		}
		// Click the last cell of Back (not the same cell as Review) so the
		// deliberate navigation is not treated as a double-click.
		bz := actionZoneByID(t, m, "b")
		_, cmd := m.Update(tea.MouseMsg{
			Button: tea.MouseButtonLeft,
			Action: tea.MouseActionPress,
			X:      bz.X1,
			Y:      bz.Y0,
		})
		pump(m, cmd)
		if m.Mode() != ModeBrief {
			t.Fatalf("%dx%d Back click mode=%s err=%q", sz[0], sz[1], m.Mode(), m.errMsg)
		}
		_ = plainView(m)
	}

	// A wide frame's zones must not survive shrinking: a click in the old far
	// right area hits nothing and keeps the current screen/selection.
	m.Update(tea.WindowSizeMsg{Width: 250, Height: 32})
	_ = plainView(m)
	wideZones := append([]clickZone(nil), m.actionZones...)
	wideReach := 0
	for _, z := range wideZones {
		if z.X1 > wideReach {
			wideReach = z.X1
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	_ = plainView(m)
	if wideReach < 64 {
		t.Fatalf("expected wide action zones beyond 64 columns, got %d: %+v", wideReach, wideZones)
	}
	for _, z := range m.actionZones {
		if z.X1 >= 64 {
			t.Fatalf("stale wide action zone survived shrink: %+v", z)
		}
	}
	clickX := wideReach
	if clickX >= 64 {
		clickX = 62
	}
	_, _ = m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: clickX, Y: 1})
	if m.Mode() != ModeBrief || m.fieldIdx != lastField {
		t.Fatalf("click in stale wide area changed state: mode=%s field=%d", m.Mode(), m.fieldIdx)
	}

	// Summary pinned to the end stays pinned across all four sizes.
	r := newAgentsTestRun()
	r.Status = state.StatusCompleted
	r.Task = "alpha\tbeta 漢字 café 除法 🚀"
	r.Steps = nil
	for i := 0; i < 30; i++ {
		r.Steps = append(r.Steps, state.StepBoundary{
			Index: i + 1, Label: fmt.Sprintf("step %d café 除法 🚀", i+1), Status: "completed",
			StartedAt: r.StartedAt, CompletedAt: r.StartedAt.Add(time.Second),
		})
	}
	r.Events = append(r.Events, event.Event{
		ID: "long", RunID: r.ID, Time: r.StartedAt, Type: event.ToolCompleted,
		AgentID: "executor:main", Name: "bash", Text: strings.Repeat("long-command-output 漢字 ", 40),
	})
	r.Summary = r.BuildSummary(m.now())
	m2, _ := newTestModel(t, false)
	pump(m2, m2.Init())
	m2.run = r
	m2.mode = ModeSummary
	m2.summaryReturn = ModeRunning
	m2.summaryScroll = 0
	m2.summaryPinned = false
	m2.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	top := plainView(m2)
	if !strings.Contains(top, "café 除法") || !strings.Contains(top, "more below") {
		t.Fatalf("long summary top missing Unicode/clipping indicator:\n%s", top)
	}
	assertFrameBounds(t, m2)
	sendAndPump(m2, "end")
	if !m2.summaryPinned {
		t.Fatal("end did not pin summary to the bottom")
	}
	bottom := plainView(m2)
	if !strings.Contains(bottom, "Actions") || strings.Contains(bottom, "more below") {
		t.Fatalf("summary end not at bottom:\n%s", bottom)
	}
	for _, sz := range [][2]int{{250, 32}, {120, 40}, {80, 24}, {64, 20}, {250, 32}, {64, 20}} {
		m2.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		assertFrameBounds(t, m2)
		view := plainView(m2)
		if !strings.Contains(strings.ToLower(view), "run summary") || !strings.Contains(view, "Actions") {
			t.Fatalf("%dx%d pinned summary lost header/actions:\n%s", sz[0], sz[1], view)
		}
		if strings.Contains(view, "more below") {
			t.Fatalf("%dx%d pinned summary jumped off the bottom:\n%s", sz[0], sz[1], view)
		}
		if !m2.summaryPinned {
			t.Fatalf("%dx%d resize cleared summary pin", sz[0], sz[1])
		}
	}

	// Long Unicode event in the run view clips to every frame without raw
	// tabs/escapes or width overflow.
	r.Status = state.StatusRunning
	m2.mode = ModeRunning
	m2.run = r
	m2.selAgent = "executor:main"
	m2.Update(tea.WindowSizeMsg{Width: 250, Height: 32})
	_ = plainView(m2)
	for _, sz := range [][2]int{{64, 20}, {80, 24}, {120, 40}, {250, 32}, {64, 20}} {
		m2.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		assertFrameBounds(t, m2)
		view := plainView(m2)
		if strings.Contains(view, "\t") || strings.Contains(view, "^[") {
			t.Fatalf("%dx%d run frame has raw tab/escape: %q", sz[0], sz[1], view)
		}
		if !strings.Contains(view, "TIMELINE") {
			t.Fatalf("%dx%d run frame missing TIMELINE:\n%s", sz[0], sz[1], view)
		}
	}
}

// TestVerificationMouseOnlyTypedFlowMatchesKeyboardAndNoColor runs the same
// planning/approval flow through mouse action clicks and through keyboard
// actions against fake Codex + OpenCode provider scripts. Both must deliver
// identical exact prompt bytes (including Unicode) as one OpenCode argument
// after "--" and persist the same outcome. The mouse flow also proves the
// wide (250x32) hit areas and no-color output.
func TestVerificationMouseOnlyTypedFlowMatchesKeyboardAndNoColor(t *testing.T) {
	type flowResult struct {
		prompt     string
		delivered  string
		hash       string
		status     state.Status
		invoked    string
		sawUnicode bool
	}
	runFlow := func(t *testing.T, mouse bool, width, height int) flowResult {
		t.Helper()
		m, _ := setupVerifyModel(t, settings.PlannerCodex, "planner-model-a", "provider-a/model-a", "build", func(s *settings.Settings) {
			s.GitPolicy = settings.GitPolicyOff
			s.AutoCommit = false
		})
		m.Update(tea.WindowSizeMsg{Width: width, Height: height})
		_ = plainView(m)
		const task = "Add café 除法 🚀 guarded divide helper"
		const answer = "Return zero or an explicit error; table tests."
		click := func(label string) tea.Cmd {
			t.Helper()
			cmd := clickButton(t, m, m.actionButtonLabel(label))
			return cmd
		}
		assertNoColor := func(stage string) {
			t.Helper()
			raw := m.View()
			if strings.Contains(raw, "\x1b[38;") || strings.Contains(raw, "\x1b[48;") {
				t.Fatalf("%s output contained color SGR sequences", stage)
			}
		}

		if mouse {
			send(m, task)
			assertNoColor("home")
			pump(m, click("Plan"))
			if m.Mode() != ModeQuestions {
				t.Fatalf("mouse Plan click mode=%s err=%q", m.Mode(), m.errMsg)
			}
			send(m, answer)
			assertNoColor("questions")
			pump(m, click("Send answer"))
			if m.Mode() != ModeBrief {
				t.Fatalf("mouse Send answer click mode=%s err=%q", m.Mode(), m.errMsg)
			}
			assertNoColor("brief")
			pump(m, click("Review"))
			if m.Mode() != ModeApproval {
				t.Fatalf("mouse Review click mode=%s err=%q", m.Mode(), m.errMsg)
			}
			assertNoColor("approval")
			runCmd := click("Approve & run")
			if m.Mode() != ModeRunning {
				t.Fatalf("mouse Approve click mode=%s running=%v err=%q", m.Mode(), m.running, m.errMsg)
			}
			pump(m, runCmd)
		} else {
			sendAndPump(m, task, "enter")
			if m.Mode() != ModeQuestions {
				t.Fatalf("keyboard submit mode=%s err=%q", m.Mode(), m.errMsg)
			}
			sendAndPump(m, answer, "enter")
			if m.Mode() != ModeBrief {
				t.Fatalf("keyboard answer mode=%s err=%q", m.Mode(), m.errMsg)
			}
			sendAndPump(m, "a")
			if m.Mode() != ModeApproval {
				t.Fatalf("keyboard approve mode=%s err=%q", m.Mode(), m.errMsg)
			}
			sendAndPump(m, "enter")
		}
		assertFrameBounds(t, m)
		run := m.Run()
		if run == nil || run.Status != state.StatusCompleted || run.Summary == nil {
			t.Fatalf("run incomplete: %+v", run)
		}
		if run.PromptHash != event.Hash(run.Prompt) || run.ApprovalHash == "" {
			t.Fatalf("prompt hash binding wrong: hash=%q approval=%q", run.PromptHash, run.ApprovalHash)
		}
		delivered := readFlowFile(t, os.Getenv("VERIFY_OC_PROMPT")+".1")
		if delivered != run.Prompt {
			t.Fatalf("delivered prompt bytes differ:\ndelivered=%q\napproved=%q", delivered, run.Prompt)
		}
		if !strings.Contains(run.Task, "café 除法 🚀") || !strings.Contains(run.Prompt, "café 除法 🚀") {
			t.Fatalf("Unicode task/prompt lost: task=%q prompt=%q", run.Task, run.Prompt)
		}
		args := readFlowFile(t, os.Getenv("VERIFY_OC_ARGS")+".1")
		for _, want := range []string{"--format\njson", "--model\nprovider-a/model-a", "--agent\nbuild"} {
			if !strings.Contains(args, want) {
				t.Fatalf("opencode argv missing %q:\n%s", want, args)
			}
		}
		if strings.Contains(args, "--auto") {
			t.Fatalf("standard permissions passed --auto:\n%s", args)
		}
		if len(run.Agents) < 2 || len(run.Tests) == 0 || !strings.Contains(run.Tests[0].Status, "pass") {
			t.Fatalf("nested activity/reported tests missing: agents=%d tests=%+v", len(run.Agents), run.Tests)
		}
		if run.Summary.Outcome == "" || len(run.Summary.NextActions) == 0 {
			t.Fatalf("summary outcome/next actions missing: %+v", run.Summary)
		}
		return flowResult{
			prompt:     run.Prompt,
			delivered:  delivered,
			hash:       run.PromptHash,
			status:     run.Status,
			invoked:    strings.TrimSpace(readFlowFile(t, os.Getenv("VERIFY_OC_COUNT"))),
			sawUnicode: strings.Contains(delivered, "café 除法 🚀"),
		}
	}

	var mouseRes, keyRes flowResult
	t.Run("mouse-250x32", func(t *testing.T) {
		mouseRes = runFlow(t, true, 250, 32)
	})
	t.Run("keyboard-64x20", func(t *testing.T) {
		keyRes = runFlow(t, false, 64, 20)
	})
	if mouseRes.invoked != "1" || keyRes.invoked != "1" {
		t.Fatalf("provider invocations mouse=%q keyboard=%q want 1", mouseRes.invoked, keyRes.invoked)
	}
	if mouseRes.status != state.StatusCompleted || keyRes.status != state.StatusCompleted {
		t.Fatalf("status mouse=%s keyboard=%s", mouseRes.status, keyRes.status)
	}
	if !mouseRes.sawUnicode || !keyRes.sawUnicode {
		t.Fatalf("Unicode missing from delivered prompt bytes: mouse=%v keyboard=%v", mouseRes.sawUnicode, keyRes.sawUnicode)
	}
	if mouseRes.prompt != keyRes.prompt || mouseRes.delivered != keyRes.delivered || mouseRes.hash != keyRes.hash {
		t.Fatalf("mouse/keyboard prompt parity broken:\nmouse=%q (%s)\nkeyboard=%q (%s)",
			mouseRes.prompt, mouseRes.hash, keyRes.prompt, keyRes.hash)
	}
}
