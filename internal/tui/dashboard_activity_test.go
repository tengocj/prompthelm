package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/queue"
	"github.com/prompthelm/prompthelm/internal/state"
)

func TestHomeDashboardIdleActiveSuccessFailureHistoryAndQueue(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	m.mode = ModeHome
	m.runs = nil
	m.run = nil
	m.running = false
	m.activeRun = nil
	m.qState = nil
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	// Idle: no active run or saved history, with the normal action bar.
	view := plainView(m)
	if !strings.Contains(view, "○ Idle — no active run or saved history · submit a task to begin") {
		t.Fatalf("idle home missing status line:\n%s", view)
	}
	if !strings.Contains(view, "Plan") {
		t.Fatalf("idle home lost Plan action:\n%s", view)
	}
	assertFrameBounds(t, m)

	// Active: multiple concurrent operations are grouped with glyphs + words,
	// and the primary action switches to Live run.
	r := newAgentsTestRun()
	r.Status = state.StatusRunning
	r.Agents["child:extra-active"] = &state.Agent{
		ID: "child:extra-active", ParentID: "executor:main", Name: "extra-active", Role: "subagent",
		Status: state.AgentActive, Task: "second active worker", StartedAt: r.StartedAt.Add(2 * time.Second),
		LastActivityAt: r.StartedAt.Add(12 * time.Second), LastAction: "bash: go vet ./...",
	}
	r.ApprovalWaits = append(r.ApprovalWaits, state.ApprovalWait{ID: "perm-2", AgentID: "", Status: "waiting", Text: "detached approval", Time: r.StartedAt.Add(11 * time.Second)})
	m.running = true
	m.activeRun = r
	m.run = r
	ops := m.runOperations(r)
	if len(ops) != 5 {
		t.Fatalf("runOperations count=%d want 5: %+v", len(ops), ops)
	}
	summary := strings.Join(m.operationsSummaryLines(r, "operations", 240, 4), "\n")
	for _, want := range []string{
		"● 2 running — extra-active, reviewer (approval)",
		"✕ 1 failed — test-runner",
		"◐ 2 waiting — lint: go vet (job), approval request (approval)",
		"✓ 2 done",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("operations summary missing %q:\n%s", want, summary)
		}
	}
	if strings.Contains(summary, "\x1b[") {
		t.Errorf("operations summary relied on ANSI color in no-color mode: %q", summary)
	}

	view = plainView(m)
	for _, want := range []string{
		"● Active run run-agents", "phase waiting for approval",
		"● 2 running", "✕ 1 failed", "◐ 2 waiting", "✓ 2 done",
		"reviewer (approval)", "test-runner", "lint: go vet",
		"Live run",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("active home missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "○ Idle") {
		t.Errorf("active home still shows idle:\n%s", view)
	}
	assertFrameBounds(t, m)

	// The active run dashboard shows the grouped operations overview when
	// height allows, while compact 64x20 keeps its header counts/tree budget.
	m.mode = ModeRunning
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	runView := plainView(m)
	for _, want := range []string{
		"Run run-agents", "phase waiting for approval", "operations:",
		"● 2 running", "✕ 1 failed", "◐ 2 waiting", "✓ 2 done",
	} {
		if !strings.Contains(runView, want) {
			t.Errorf("active run dashboard missing %q:\n%s", want, runView)
		}
	}
	assertFrameBounds(t, m)
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	narrow := plainView(m)
	if strings.Contains(narrow, "operations:") {
		t.Errorf("64x20 run view unexpectedly spent a row on operations:\n%s", narrow)
	}
	for _, want := range []string{"live 2 · waiting 1 · done 2 · failed 1", "approval waits 2 open", "extra-active", "test-runner"} {
		if !strings.Contains(narrow, want) {
			t.Errorf("64x20 active run view missing %q:\n%s", want, narrow)
		}
	}
	assertFrameBounds(t, m)

	// Completed and failed latest runs report distinct status cues; multi-run
	// history summarizes outcomes and remains reachable through /runs.
	m.mode = ModeHome
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	r.Status = state.StatusCompleted
	m.running = false
	m.activeRun = nil
	m.run = nil
	m.runs = []*state.Run{r}
	view = plainView(m)
	for _, want := range []string{"✓ Last run run-agents completed — /runs to review", "Plan"} {
		if !strings.Contains(view, want) {
			t.Errorf("completed home missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Live run") {
		t.Errorf("idle completed home unexpectedly shows Live run:\n%s", view)
	}
	assertFrameBounds(t, m)

	failed := state.NewRun("run-failed", r.StartedAt)
	failed.Status = state.StatusFailed
	cancelled := state.NewRun("run-cancelled", r.StartedAt)
	cancelled.Status = state.StatusCancelled
	m.runs = []*state.Run{r, failed, cancelled}
	view = plainView(m)
	for _, want := range []string{
		"History: 3 saved · ✓ 1 completed · ✕ 1 failed · ◆ 1 other · /runs",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("home history missing %q:\n%s", want, view)
		}
	}

	// Latest-run states use text labels/glyphs rather than color alone.
	latestCases := []struct {
		name   string
		status state.Status
		want   string
	}{
		{"failed", state.StatusFailed, "✕ Attention · last run run-check failed — /runs to inspect"},
		{"incomplete", state.StatusIncomplete, "✕ Attention · last run run-check incomplete — /runs to inspect"},
		{"cancelled", state.StatusCancelled, "◆ Last run run-check cancelled — /runs to inspect"},
		{"interrupted", state.StatusInterrupted, "◆ Last run run-check interrupted — /runs to inspect"},
		{"running-not-attached", state.StatusRunning, "○ Last run run-check marked running (not attached) — /runs to inspect"},
		{"ready", state.StatusReady, "○ Last run run-check ready — /runs to review"},
		{"saved-unknown", "", "○ Last run run-check saved — /runs to inspect"},
	}
	for _, tc := range latestCases {
		latest := state.NewRun("run-check", r.StartedAt)
		latest.Status = tc.status
		m.runs = []*state.Run{latest}
		got := strings.Join(m.homeStatusLines(240, false), "\n")
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s latest status missing %q: %q", tc.name, tc.want, got)
		}
	}

	// Follow-up queue status is surfaced on home only while live work exists.
	frozen := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	m.runs = nil
	m.run = nil
	m.qState = &queue.Queue{
		Workspace: m.workspace,
		Armed:     true,
		CreatedAt: frozen,
		UpdatedAt: frozen,
		Items: []queue.Item{
			{ID: "q1", Request: "first follow-up", Status: queue.StatusPending},
			{ID: "q2", Request: "second follow-up", Status: queue.StatusPending},
		},
	}
	got := strings.Join(m.homeStatusLines(240, false), "\n")
	for _, want := range []string{"Follow-ups:", "2 waiting in order: #1 first follow-up → #2 second follow-up", "authorized"} {
		if !strings.Contains(got, want) {
			t.Errorf("home follow-up status missing %q: %q", want, got)
		}
	}
	m.qState.Items[0].Status = queue.StatusSucceeded
	m.qState.Items[1].Status = queue.StatusSucceeded
	got = strings.Join(m.homeStatusLines(240, false), "\n")
	if strings.Contains(got, "Follow-ups:") {
		t.Errorf("terminal-only queue still surfaced as live on home: %q", got)
	}
}

func TestOperationGroupingTruncationAndNoActiveStates(t *testing.T) {
	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	base := time.Date(2026, 6, 1, 13, 0, 0, 0, time.UTC)
	r := state.NewRun("run-ops", base)
	r.RootAgentID = "root"
	r.Status = state.StatusRunning
	r.Agents["root"] = &state.Agent{ID: "root", Name: "main", Role: "executor", Status: state.AgentActive, StartedAt: base}
	for i, name := range []string{"alpha", "beta", "gamma", "delta"} {
		id := "child:" + name
		r.Agents[id] = &state.Agent{
			ID: id, ParentID: "root", Name: name, Role: "subagent", Status: state.AgentActive,
			StartedAt: base.Add(time.Duration(i+1) * time.Second), LastActivityAt: base.Add(5 * time.Second),
		}
	}
	ops := m.runOperations(r)
	if len(ops) != 5 {
		t.Fatalf("ops=%d want 5: %+v", len(ops), ops)
	}
	for _, op := range ops {
		if op.Status != state.AgentActive || op.Glyph != "●" || op.Background {
			t.Errorf("unexpected active op: %+v", op)
		}
	}
	summary := strings.Join(m.operationsSummaryLines(r, "operations", 240, 3), "\n")
	if want := "● 5 running — main, alpha, beta +2 more"; !strings.Contains(summary, want) {
		t.Errorf("truncated operations summary missing %q:\n%s", want, summary)
	}
	if strings.Contains(summary, "✕") || strings.Contains(summary, "◐") {
		t.Errorf("all-running summary emitted failed/waiting groups: %s", summary)
	}
	one := m.operationsSummaryLines(r, "operations", 24, 1)
	if len(one) != 1 || !strings.HasSuffix(strings.TrimSpace(one[0]), "…") {
		t.Errorf("narrow single-line operation summary not ellipsized: %v", one)
	}

	// Completed run with no active/failed operations.
	done := state.NewRun("run-done", base)
	done.Status = state.StatusCompleted
	done.Agents["root"] = &state.Agent{ID: "root", Name: "main", Role: "executor", Status: state.AgentDone, StartedAt: base}
	done.Agents["child:ok"] = &state.Agent{ID: "child:ok", ParentID: "root", Name: "tester", Role: "subagent", Status: state.AgentDone, StartedAt: base}
	if got := strings.Join(m.operationsSummaryLines(done, "operations", 200, 2), "\n"); !strings.Contains(got, "operations: ✓ completed — 2 done, no active or failed operations") {
		t.Errorf("completed operations summary wrong: %q", got)
	}

	// Failed run with no observed failed/active agent still reports failure.
	failed := state.NewRun("run-failed-empty", base)
	failed.Status = state.StatusFailed
	failed.Agents["root"] = &state.Agent{ID: "root", Name: "main", Role: "executor", Status: state.AgentDone, StartedAt: base}
	if got := strings.Join(m.operationsSummaryLines(failed, "operations", 200, 2), "\n"); !strings.Contains(got, "operations: ✕ failed — no active operations observed") {
		t.Errorf("failed operations summary wrong: %q", got)
	}

	// Ready/still work with no active agents reports a neutral observed state.
	waitingRun := state.NewRun("run-ready", base)
	waitingRun.Status = state.StatusReady
	waitingRun.Agents["root"] = &state.Agent{ID: "root", Name: "main", Role: "executor", Status: state.AgentInactive, StartedAt: base}
	if got := strings.Join(m.operationsSummaryLines(waitingRun, "operations", 200, 2), "\n"); !strings.Contains(got, "operations: ○ no active operations observed") {
		t.Errorf("neutral operations summary wrong: %q", got)
	}
}

func TestDashboardAndHomeActivityAcrossSizes(t *testing.T) {
	sizes := [][2]int{{64, 20}, {80, 24}, {120, 40}, {250, 32}}
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	m.mode = ModeHome
	m.runs = nil
	m.run = nil
	m.running = false
	m.activeRun = nil

	for _, size := range sizes {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		view := plainView(m)
		if !strings.Contains(view, "Idle") || !strings.Contains(view, "no active run") {
			t.Errorf("%dx%d idle home missing idle status:\n%s", size[0], size[1], view)
		}
		assertFrameBounds(t, m)
	}

	r := newAgentsTestRun()
	r.Status = state.StatusRunning
	r.Agents["child:extra-active"] = &state.Agent{
		ID: "child:extra-active", ParentID: "executor:main", Name: "extra-active", Role: "subagent",
		Status: state.AgentActive, StartedAt: r.StartedAt.Add(2 * time.Second),
	}
	m.running = true
	m.activeRun = r
	m.run = r
	m.runs = []*state.Run{r}

	for _, size := range sizes {
		m.mode = ModeHome
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		view := plainView(m)
		for _, want := range []string{"Active run", "run-agents", "Live run"} {
			if !strings.Contains(view, want) {
				t.Errorf("%dx%d active home missing %q:\n%s", size[0], size[1], want, view)
			}
		}
		assertFrameBounds(t, m)

		m.mode = ModeRunning
		view = plainView(m)
		for _, want := range []string{"Run ", "ACTIVE", "live 2 · waiting 1", "Now:", "blockers:"} {
			if !strings.Contains(view, want) {
				t.Errorf("%dx%d active run missing %q:\n%s", size[0], size[1], want, view)
			}
		}
		assertFrameBounds(t, m)
	}

	// Completed and failed run dashboards remain bounded and legible too.
	for _, status := range []state.Status{state.StatusCompleted, state.StatusFailed} {
		r.Status = status
		m.running = false
		m.activeRun = nil
		m.run = r
		m.runs = []*state.Run{r}
		for _, size := range sizes {
			m.mode = ModeRunning
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			view := plainView(m)
			for _, want := range []string{"Run run-agents", "phase " + string(status), "Now:"} {
				if !strings.Contains(view, want) {
					t.Errorf("%dx%d %s run missing %q:\n%s", size[0], size[1], status, want, view)
				}
			}
			assertFrameBounds(t, m)

			m.mode = ModeHome
			view = plainView(m)
			want := "Last run run-agents " + string(status)
			if status == state.StatusFailed {
				want = "Attention · last run run-agents failed"
			}
			if !strings.Contains(view, want) {
				t.Errorf("%dx%d %s home missing last-run status %q:\n%s", size[0], size[1], status, want, view)
			}
			assertFrameBounds(t, m)
		}
	}
}
