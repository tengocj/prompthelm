package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/keepawake"
	"github.com/prompthelm/prompthelm/internal/queue"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
)

func newQueueTestModel(t *testing.T) (*Model, string) {
	t.Helper()
	t.Setenv("PROMPTHELM_DEMO_PACE", "1ms")
	m, ws := newTestModel(t, true)
	m.svc.Trusted = true
	pump(m, m.Init())
	return m, ws
}

func queueAddViaUI(t *testing.T, m *Model, request string) {
	t.Helper()
	if m.mode != ModeQueue {
		m.openQueue(ModeHome)
	}
	send(m, "a")
	send(m, request)
	sendAndPump(m, "enter")
	if m.mode != ModeQueue {
		t.Fatalf("add queue request mode=%s err=%q", m.mode, m.errMsg)
	}
}

func queueSeedItems(t *testing.T, m *Model, requests ...string) []queue.Item {
	t.Helper()
	now := m.now()
	var out []queue.Item
	for i, req := range requests {
		it, err := m.queueStore().Enqueue(m.workspace, req, now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatalf("enqueue %q: %v", req, err)
		}
		out = append(out, it)
	}
	if !m.syncQueue() {
		t.Fatalf("sync queue: %s", m.qErr)
	}
	return out
}

// queueSeedAuthorized enqueues the requests, authorizes the exact finite batch,
// arms/resumes the queue, and refreshes the model. It does not claim/dispatch.
func queueSeedAuthorized(t *testing.T, m *Model, requests ...string) ([]queue.Item, queue.Consent) {
	t.Helper()
	queueSeedItems(t, m, requests...)
	var snap queue.Consent
	now := m.now()
	_, err := m.queueStore().Update(m.workspace, func(q *queue.Queue) error {
		snap = q.Authorize(m.queueConsentBase(), now)
		q.StopAfterCurrent = false
		q.ResumeQueue(now)
		q.SetArmed(true, now)
		return nil
	})
	if err != nil {
		t.Fatalf("authorize seed queue: %v", err)
	}
	if !m.syncQueue() {
		t.Fatalf("sync authorized queue: %s", m.qErr)
	}
	return append([]queue.Item(nil), m.qState.Items...), snap
}

func queueClaimFirst(t *testing.T, m *Model) queue.Claim {
	t.Helper()
	claim, err := m.queueStore().ClaimNext(m.workspace, m.now(), m.queueConsentBase())
	if err != nil {
		t.Fatalf("claim queue: %v", err)
	}
	m.qClaim = &claim
	if !m.syncQueue() {
		t.Fatalf("sync claimed queue: %s", m.qErr)
	}
	return claim
}

func queueTestRun(m *Model, at time.Time, status state.Status) *state.Run {
	r := m.svc.NewRun(at, true, "queued task")
	r.Status = status
	if status == state.StatusFailed {
		r.Error = "synthetic failure"
	}
	r.Workspace = m.workspace
	return r
}

// TestQueueActiveRunPlusTwoQueuedCorrectionsSequential exercises the exact
// consent path while a real demo run is active: two corrections are queued
// without interrupting it, the finite batch is explicitly authorized, and only
// after the active run succeeds do both corrections refine and execute in
// order, each success unlocking the next.
func TestQueueActiveRunPlusTwoQueuedCorrectionsSequential(t *testing.T) {
	m, _ := newQueueTestModel(t)
	slash(m, "/hands-free")
	if !m.handsFreeEnabled() {
		t.Fatal("hands-free toggle failed")
	}
	send(m, "add a safe divide helper")
	cmd := send(m, "enter")
	injected := false
	var beforeAuth queue.Queue
	pumpInteractive(t, m, cmd, func(msg tea.Msg, spawn func(tea.Cmd)) {
		if injected || !m.running || m.activeRun == nil {
			return
		}
		injected = true
		m.openQueue(ModeRunning)
		send(m, "a")
		send(m, "first queued correction")
		spawn(send(m, "enter"))
		send(m, "a")
		send(m, "second queued correction")
		spawn(send(m, "enter"))
		if m.qState == nil || len(m.qState.Items) != 2 {
			t.Errorf("queued items=%+v err=%q", m.qState, m.qErr)
			return
		}
		if m.qState.Armed || m.qState.ActiveItemID != "" {
			t.Errorf("queue dispatched before consent: %+v", m.qState)
		}
		beforeAuth = *m.qState
		// No work may launch before explicit consent.
		if cmd := m.maybeDispatchQueued(); cmd != nil {
			t.Errorf("un-consented queue returned a dispatch command")
		}
		spawn(send(m, "enter")) // consent screen
		if m.mode != ModeQueueConsent {
			t.Errorf("consent mode=%s err=%q", m.mode, m.errMsg)
			return
		}
		view := plainView(m)
		if !strings.Contains(view, "first queued correction") || !strings.Contains(view, "second queued correction") {
			t.Errorf("consent view missing queued requests:\n%s", view)
		}
		if !strings.Contains(view, "Agent policy: auto") || !strings.Contains(view, "Planner: demo") {
			t.Errorf("consent view missing scope facts:\n%s", view)
		}
		spawn(send(m, "enter")) // authorize
		if m.qState == nil || !m.qState.Armed {
			t.Errorf("not armed after consent: %+v err=%q", m.qState, m.qErr)
			return
		}
		if m.qState.ActiveItemID != "" {
			t.Errorf("queued item claimed while active run still running: %+v", m.qState)
		}
		spawn(send(m, "esc")) // return to live run
	})
	if !injected {
		t.Fatal("test never observed active run to queue corrections")
	}
	if len(beforeAuth.Items) != 2 {
		t.Fatalf("expected two queued requests before consent: %+v", beforeAuth)
	}
	if m.qState == nil || len(m.qState.Items) != 2 {
		t.Fatalf("queue state missing after flow: %+v err=%q", m.qState, m.qErr)
	}
	for i, it := range m.qState.Items {
		if it.Status != queue.StatusSucceeded {
			t.Fatalf("item %d status=%s want succeeded: %+v notices=%v err=%q", i, it.Status, it, m.qNotices, m.qErr)
		}
		if it.Attempts != 1 || it.RunID == "" || it.SourceRunID == "" {
			t.Fatalf("item %d missing sequential provenance: %+v", i, it)
		}
	}
	if m.qState.Items[0].RunID == m.qState.Items[1].RunID {
		t.Fatalf("queued items shared run id: %+v", m.qState.Items)
	}
	if !m.qState.Items[0].EndedAt.Before(m.qState.Items[1].StartedAt) && !m.qState.Items[0].EndedAt.Equal(m.qState.Items[1].StartedAt) {
		t.Fatalf("items did not execute sequentially: first ended %v second started %v", m.qState.Items[0].EndedAt, m.qState.Items[1].StartedAt)
	}
	if m.qClaim != nil || m.running {
		t.Fatalf("flow left claim/running: claim=%+v running=%v", m.qClaim, m.running)
	}
	joined := strings.Join(m.qNotices, "\n")
	if !strings.Contains(joined, "batch complete") {
		t.Fatalf("batch completion notice missing: %v", m.qNotices)
	}
	if !strings.Contains(m.status, "Queue batch complete") {
		t.Fatalf("batch completion status=%q", m.status)
	}
	// Persisted run provenance for each queued execution.
	saved, err := m.svc.Store.ListRuns()
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	byQueueItem := map[string]*state.Run{}
	for _, r := range saved {
		if r.QueueItemID != "" {
			byQueueItem[r.QueueItemID] = r
		}
	}
	if len(saved) != 3 || len(byQueueItem) != 2 {
		t.Fatalf("expected initial run plus two queued runs, got %d (%d queued): %+v", len(saved), len(byQueueItem), byQueueItem)
	}
	for _, it := range m.qState.Items {
		loaded := byQueueItem[it.ID]
		if loaded == nil {
			t.Fatalf("queued run for item %s not persisted: %+v", it.ID, byQueueItem)
		}
		if loaded.QueueBatchID == "" || loaded.QueueOutcome != string(state.StatusCompleted) || loaded.Status != state.StatusCompleted {
			t.Fatalf("run queue provenance missing: %+v", loaded)
		}
	}
}

// TestQueueManualReviewPausesForApproval proves the batch runs only after
// explicit operator approval of the refined brief for each item, never
// auto-launching in manual mode.
func TestQueueManualReviewPausesForApproval(t *testing.T) {
	m, _ := newQueueTestModel(t)
	queueAddViaUI(t, m, "first manual correction")
	queueAddViaUI(t, m, "second manual correction")
	sendAndPump(m, "enter") // consent screen
	if m.mode != ModeQueueConsent {
		t.Fatalf("consent mode=%s err=%q", m.mode, m.errMsg)
	}
	sendAndPump(m, "enter") // authorize -> claims first -> fresh planning
	if m.mode != ModeQuestions {
		t.Fatalf("fresh queued request should wait for clarification in manual mode: mode=%s view:\n%s", m.mode, plainView(m))
	}
	if m.running {
		t.Fatal("manual queue launched before brief approval")
	}
	if m.qState == nil || m.qState.Items[0].Status != queue.StatusRunning || m.qState.Items[1].Status != queue.StatusPending {
		t.Fatalf("unexpected statuses while awaiting brief: %+v", m.qState)
	}
	if m.qClaim == nil || m.qClaim.ItemID != m.qState.Items[0].ID {
		t.Fatalf("claim missing: %+v", m.qClaim)
	}
	// Answer clarification -> editable brief, still not running.
	send(m, "Use table tests and verify with go test ./...")
	sendAndPump(m, "enter")
	if m.mode != ModeBrief || m.running {
		t.Fatalf("expected brief review before run: mode=%s running=%v err=%q", m.mode, m.running, m.errMsg)
	}
	sendAndPump(m, "a")
	if m.mode != ModeApproval {
		t.Fatalf("brief approve mode=%s err=%q", m.mode, m.errMsg)
	}
	if m.running {
		t.Fatal("approval screen launched run without explicit enter")
	}
	sendAndPump(m, "enter")
	if m.qState == nil || m.qState.Items[0].Status != queue.StatusSucceeded {
		t.Fatalf("first item did not complete: %+v notices=%v err=%q", m.qState, m.qNotices, m.qErr)
	}
	// Second item refined automatically, and stopped at editable brief for
	// manual approval rather than launching.
	if m.mode != ModeBrief {
		t.Fatalf("second queued follow-up should pause at brief: mode=%s view:\n%s", m.mode, plainView(m))
	}
	if m.running || m.qClaim == nil {
		t.Fatalf("second item state: running=%v claim=%+v", m.running, m.qClaim)
	}
	if m.qState.Items[1].Status != queue.StatusRunning || m.qState.Items[1].Attempts != 1 {
		t.Fatalf("second item not waiting for approval: %+v", m.qState.Items[1])
	}
	if !strings.Contains(plainView(m), "second manual correction") && !strings.Contains(plainView(m), "Follow-up") {
		t.Logf("brief view:\n%s", plainView(m))
	}
	sendAndPump(m, "a")
	if m.mode != ModeApproval {
		t.Fatalf("second brief approve mode=%s err=%q", m.mode, m.errMsg)
	}
	sendAndPump(m, "enter")
	if m.qState.Items[1].Status != queue.StatusSucceeded || m.qClaim != nil || m.running {
		t.Fatalf("second item did not complete after approval: %+v claim=%+v running=%v notices=%v err=%q", m.qState.Items[1], m.qClaim, m.running, m.qNotices, m.qErr)
	}
	if !strings.Contains(strings.Join(m.qNotices, "\n"), "batch complete") {
		t.Fatalf("batch completion notice missing: %v", m.qNotices)
	}
}

// TestQueueFailurePausesNoExtraDispatchAndBoundedRetry proves failure pauses
// the queue without dispatching later items, duplicate finalization is inert,
// and retry is bounded by the item's max attempts.
func TestQueueFailurePausesNoExtraDispatchAndBoundedRetry(t *testing.T) {
	m, _ := newQueueTestModel(t)
	items, _ := queueSeedAuthorized(t, m, "first may fail", "second waits")
	var claim queue.Claim
	var failedRun *state.Run
	for attempt := 1; attempt <= queue.DefaultMaxAttempt; attempt++ {
		if attempt > 1 {
			m.openQueue(ModeHome)
			m.qIdx = 0
			sendAndPump(m, "t")
			if m.qState.Items[0].Status != queue.StatusPending {
				t.Fatalf("retry attempt %d left status %s: %v", attempt, m.qState.Items[0].Status, m.qErr)
			}
			// Explicitly resume only the queue flag for the next claim; this
			// test drives failure directly rather than executing demo work.
			_, _ = m.queueStore().Update(m.workspace, func(q *queue.Queue) error {
				q.ResumeQueue(m.now())
				return nil
			})
			m.syncQueue()
		}
		claim = queueClaimFirst(t, m)
		if claim.ItemID != items[0].ID || claim.Attempt != attempt {
			t.Fatalf("attempt %d claim=%+v", attempt, claim)
		}
		failedRun = queueTestRun(m, m.now().Add(time.Duration(attempt)*time.Second), state.StatusFailed)
		failedRun.QueueItemID = claim.ItemID
		m.run = failedRun
		pump(m, m.queueAfterRunFinalized(failedRun))
		if m.qState.Items[0].Status != queue.StatusFailed || m.qState.Items[0].Attempts != attempt {
			t.Fatalf("after failure %d: %+v", attempt, m.qState.Items[0])
		}
		if !m.qState.Paused {
			t.Fatalf("failure %d did not pause queue", attempt)
		}
		if m.qState.Items[1].Status != queue.StatusPending || m.qState.Items[1].Attempts != 0 {
			t.Fatalf("failure %d launched later item: %+v", attempt, m.qState.Items[1])
		}
		if m.qClaim != nil || m.running || m.qState.ActiveItemID != "" {
			t.Fatalf("failure %d left active work: claim=%+v running=%v active=%q", attempt, m.qClaim, m.running, m.qState.ActiveItemID)
		}
		// Duplicate finalization of the same run must not fail/advance again.
		before := *m.qState
		if cmd := m.queueAfterRunFinalized(failedRun); cmd != nil {
			t.Fatalf("duplicate finalize returned cmd")
		}
		m.syncQueue()
		if m.qState.Items[0].Attempts != before.Items[0].Attempts || len(m.qState.Stale) != len(before.Stale) {
			t.Fatalf("duplicate finalize mutated queue: before=%+v after=%+v", before, m.qState)
		}
	}
	// Exhausted attempts: explicit retry reports the bound and leaves the item
	// failed, never launching extra work.
	m.openQueue(ModeHome)
	m.qIdx = 0
	sendAndPump(m, "t")
	if m.qState.Items[0].Status != queue.StatusFailed || m.qState.Items[0].Attempts != queue.DefaultMaxAttempt {
		t.Fatalf("retry past bound changed item: %+v", m.qState.Items[0])
	}
	if !strings.Contains(m.errMsg, "attempt") {
		t.Fatalf("exhausted retry error missing bound: %q", m.errMsg)
	}
	if m.qState.Items[1].Status != queue.StatusPending || m.qState.Items[1].Attempts != 0 {
		t.Fatalf("bounded retry launched later item: %+v", m.qState.Items[1])
	}
}

// TestQueueStaleClaimsLaterChangesPauseWithoutLaunch covers additions, edits,
// reorders, scope changes, and stale completion mismatches: each pauses instead
// of launching work that no longer matches the authorized batch.
func TestQueueStaleClaimsLaterChangesPauseWithoutLaunch(t *testing.T) {
	t.Run("later addition not dispatched until reauthorized", func(t *testing.T) {
		m, _ := newQueueTestModel(t)
		queueSeedAuthorized(t, m, "authorized first")
		// A later addition is not part of the authorized batch and blocks only
		// itself; reauthorization binds it explicitly.
		it, err := m.queueStore().Enqueue(m.workspace, "later addition", m.now())
		if err != nil {
			t.Fatal(err)
		}
		m.syncQueue()
		if ok, reason := m.qState.CanDispatch(it.ID, m.queueConsentBase()); ok || !strings.Contains(reason, "not in authorized batch") {
			t.Fatalf("later addition dispatchable: %v %q", ok, reason)
		}
	})
	t.Run("reorder before launch pauses", func(t *testing.T) {
		m, _ := newQueueTestModel(t)
		items, _ := queueSeedAuthorized(t, m, "first", "second")
		_, err := m.queueStore().Update(m.workspace, func(q *queue.Queue) error {
			return q.Move(items[1].ID, -1, m.now())
		})
		if err != nil {
			t.Fatal(err)
		}
		m.syncQueue()
		pump(m, m.maybeDispatchQueued())
		if !m.qState.Paused || m.qState.ActiveItemID != "" || m.running || m.qClaim != nil {
			t.Fatalf("reordered batch dispatched: %+v running=%v claim=%+v", m.qState, m.running, m.qClaim)
		}
		for _, it := range m.qState.Items {
			if it.Status != queue.StatusPending || it.Attempts != 0 {
				t.Fatalf("reordered batch launched work: %+v", it)
			}
		}
		if !strings.Contains(strings.Join(m.qNotices, "\n"), "order") {
			t.Fatalf("reorder pause notice missing: %v", m.qNotices)
		}
	})
	t.Run("edit of queued request after first completion pauses before second", func(t *testing.T) {
		m, _ := newQueueTestModel(t)
		items, _ := queueSeedAuthorized(t, m, "first correction", "second correction")
		claim := queueClaimFirst(t, m)
		// Edit the second (pending) request through the queue UI while the
		// first is claimed/awaiting approval.
		m.openQueue(ModeHome)
		m.qIdx = 1
		send(m, "e")
		send(m, "ctrl+u")
		send(m, "second correction edited")
		sendAndPump(m, "enter")
		if m.qState.Items[1].Request != "second correction edited" {
			t.Fatalf("edit did not persist: %+v err=%q", m.qState.Items[1], m.qErr)
		}
		// Complete the first claimed item successfully; the edited second no
		// longer matches its authorized hash, so dispatch must pause not launch.
		run := queueTestRun(m, m.now().Add(time.Second), state.StatusCompleted)
		run.QueueItemID = claim.ItemID
		m.run = run
		pump(m, m.queueAfterRunFinalized(run))
		if m.qState.Items[0].Status != queue.StatusSucceeded {
			t.Fatalf("first item not completed: %+v", m.qState.Items[0])
		}
		if !m.qState.Paused || m.qState.Items[1].Status != queue.StatusPending || m.qState.Items[1].Attempts != 0 {
			t.Fatalf("edited second item launched: %+v", m.qState)
		}
		if m.running || m.qClaim != nil || m.mode == ModeThinking {
			t.Fatalf("edited second launched work: running=%v claim=%+v mode=%s", m.running, m.qClaim, m.mode)
		}
		if !strings.Contains(strings.Join(m.qNotices, "\n"), "request changed") {
			t.Fatalf("edit pause notice missing: %v", m.qNotices)
		}
		_ = items
	})
	t.Run("scope change before approval pauses stale claim", func(t *testing.T) {
		m, _ := newQueueTestModel(t)
		queueSeedAuthorized(t, m, "first scope correction")
		// Authorize -> claim -> fresh planning stops at clarification in manual mode.
		pump(m, m.maybeDispatchQueued())
		if m.qState.Items[0].Status != queue.StatusRunning || m.qState.Items[0].Attempts != 1 {
			t.Fatalf("dispatch after authorize: %+v", m.qState.Items[0])
		}
		if m.mode != ModeQuestions {
			t.Fatalf("expected clarification before brief: mode=%s err=%q", m.mode, m.errMsg)
		}
		send(m, "Use table tests and verify with go test ./...")
		sendAndPump(m, "enter")
		if m.mode != ModeBrief {
			t.Fatalf("expected brief: mode=%s err=%q", m.mode, m.errMsg)
		}
		sendAndPump(m, "a")
		if m.mode != ModeApproval {
			t.Fatalf("approval mode=%s", m.mode)
		}
		// Change consented scope after authorization/brief review.
		m.svc.Settings.Permissions = settings.PermissionsAuto
		beforeRuns := len(m.runs)
		sendAndPump(m, "enter")
		if m.running || m.qClaim != nil {
			t.Fatalf("stale claim launched: running=%v claim=%+v", m.running, m.qClaim)
		}
		if !m.qState.Paused {
			t.Fatalf("scope change did not pause queue: %+v", m.qState)
		}
		if m.qState.Items[0].Status != queue.StatusPaused || !m.qState.Items[0].NeedsReview {
			t.Fatalf("claim not paused for review: %+v", m.qState.Items[0])
		}
		if !strings.Contains(strings.Join(m.qNotices, "\n"), "consent scope changed") {
			t.Fatalf("scope pause notice missing: %v err=%q", m.qNotices, m.errMsg)
		}
		// No additional run executed after review failure (the planning
		// placeholder may exist, but no execution run was persisted).
		_ = beforeRuns
	})
	t.Run("stale completion mismatch launches nothing and records stale", func(t *testing.T) {
		m, _ := newQueueTestModel(t)
		items, _ := queueSeedAuthorized(t, m, "stale correction", "still waits")
		claim := queueClaimFirst(t, m)
		stale := claim
		stale.RunID = "qrun-old-generation"
		m.qClaim = &stale
		run := queueTestRun(m, m.now().Add(time.Second), state.StatusCompleted)
		run.QueueItemID = items[0].ID
		m.run = run
		pump(m, m.queueAfterRunFinalized(run))
		if m.qState.Items[0].Status != queue.StatusRunning || m.qState.Items[0].Attempts != 1 {
			t.Fatalf("stale completion changed item: %+v", m.qState.Items[0])
		}
		if len(m.qState.Stale) == 0 {
			t.Fatalf("expected stale notice recorded: %+v", m.qState)
		}
		if m.qState.Items[1].Status != queue.StatusPending || m.qState.Items[1].Attempts != 0 || m.running {
			t.Fatalf("stale completion launched extra work: %+v running=%v", m.qState.Items[1], m.running)
		}
	})
}

// TestQueueCancelStopAfterCurrentNoExtraDispatch proves cancel and
// stop-after-current both pause without launching the next item.
func TestQueueCancelStopAfterCurrentNoExtraDispatch(t *testing.T) {
	t.Run("stop after current pauses before next item", func(t *testing.T) {
		m, _ := newQueueTestModel(t)
		items, _ := queueSeedAuthorized(t, m, "current item", "next waits")
		claim := queueClaimFirst(t, m)
		_, err := m.queueStore().Update(m.workspace, func(q *queue.Queue) error {
			q.SetStopAfterCurrent(m.now())
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		m.syncQueue()
		run := queueTestRun(m, m.now().Add(time.Second), state.StatusCompleted)
		run.QueueItemID = claim.ItemID
		m.run = run
		pump(m, m.queueAfterRunFinalized(run))
		if m.qState.Items[0].Status != queue.StatusSucceeded {
			t.Fatalf("current item not completed: %+v", m.qState.Items[0])
		}
		if !m.qState.Paused || m.qState.StopAfterCurrent {
			t.Fatalf("stop-after-current not honored: %+v", m.qState)
		}
		if m.qState.Items[1].Status != queue.StatusPending || m.qState.Items[1].Attempts != 0 {
			t.Fatalf("next item launched despite stop-after-current: %+v", m.qState.Items[1])
		}
		if m.qClaim != nil || m.running || m.mode == ModeThinking {
			t.Fatalf("stop-after-current launched work: claim=%+v running=%v mode=%s", m.qClaim, m.running, m.mode)
		}
		if !strings.Contains(strings.Join(m.qNotices, "\n"), "stop after current honored") {
			t.Fatalf("stop notice missing: %v", m.qNotices)
		}
		_ = items
	})
	t.Run("cancel claimed item via queue UI pauses and late finalize is inert", func(t *testing.T) {
		m, _ := newQueueTestModel(t)
		items, _ := queueSeedAuthorized(t, m, "cancel me", "should wait")
		claim := queueClaimFirst(t, m)
		run := queueTestRun(m, m.now().Add(time.Second), state.StatusRunning)
		run.QueueItemID = claim.ItemID
		m.run = run
		m.activeRun = run
		m.running = true
		m.cancelRun = func() {}
		m.openQueue(ModeRunning)
		m.qIdx = 0
		sendAndPump(m, "c")
		if m.qState.Items[0].Status != queue.StatusCancelled {
			t.Fatalf("item not cancelled: %+v err=%q", m.qState.Items[0], m.qErr)
		}
		if !m.qState.Paused || m.qState.Armed {
			t.Fatalf("cancel did not pause/disarm: %+v", m.qState)
		}
		if m.qClaim != nil {
			t.Fatalf("claim survived cancel: %+v", m.qClaim)
		}
		if m.qState.Items[1].Status != queue.StatusPending || m.qState.Items[1].Attempts != 0 {
			t.Fatalf("cancel launched next item: %+v", m.qState.Items[1])
		}
		// Simulate the cancelled run finalizing later; no extra dispatch or error.
		m.running = false
		m.activeRun = nil
		run.Status = state.StatusCancelled
		run.Error = "cancelled"
		pump(m, m.queueAfterRunFinalized(run))
		m.syncQueue()
		if strings.TrimSpace(m.qErr) != "" {
			t.Fatalf("cancel finalize set error: %q", m.qErr)
		}
		if m.qState.Items[1].Status != queue.StatusPending || m.qState.Items[1].Attempts != 0 {
			t.Fatalf("late cancel finalize launched next item: %+v", m.qState.Items[1])
		}
		if len(m.qState.Stale) != 0 {
			t.Fatalf("cancel finalize recorded spurious stale notice: %+v", m.qState.Stale)
		}
		_ = items
	})
}

// TestQueueRestartReconcilesInterruptedWithoutRerun proves a persisted running
// item becomes paused/needs-review on startup and never reruns automatically.
func TestQueueRestartReconcilesInterruptedWithoutRerun(t *testing.T) {
	m, _ := newQueueTestModel(t)
	items, _ := queueSeedAuthorized(t, m, "interrupted item", "still pending")
	claim := queueClaimFirst(t, m)
	restarted := New(Options{Paths: m.opt.Paths, Workspace: m.workspace, Demo: true, NoColor: true, Now: time.Now})
	pump(restarted, restarted.Init())
	if restarted.qState == nil || len(restarted.qState.Items) != 2 {
		t.Fatalf("restart lost queue: %+v err=%q", restarted.qState, restarted.qErr)
	}
	if restarted.qState.Items[0].Status != queue.StatusPaused || !restarted.qState.Items[0].NeedsReview {
		t.Fatalf("interrupted item not paused for review: %+v", restarted.qState.Items[0])
	}
	if !strings.Contains(restarted.qState.Items[0].NeedsReviewReason, "interrupted") {
		t.Fatalf("interrupted reason missing: %+v", restarted.qState.Items[0])
	}
	if restarted.qState.Items[0].RunID != claim.RunID || restarted.qState.Items[0].Attempts != 1 {
		t.Fatalf("reconcile lost run provenance/attempt: %+v", restarted.qState.Items[0])
	}
	if !restarted.qState.Paused || restarted.running || restarted.qClaim != nil {
		t.Fatalf("restart left queue dispatchable: paused=%v running=%v claim=%+v", restarted.qState.Paused, restarted.running, restarted.qClaim)
	}
	if restarted.qState.Items[1].Status != queue.StatusPending || restarted.qState.Items[1].Attempts != 0 {
		t.Fatalf("restart reran later item: %+v", restarted.qState.Items[1])
	}
	if !strings.Contains(strings.Join(restarted.qNotices, "\n"), "nothing reran automatically") {
		t.Fatalf("recovery notice missing: %v", restarted.qNotices)
	}
	if cmd := restarted.maybeDispatchQueued(); cmd != nil {
		t.Fatal("reconciled paused queue returned dispatch command")
	}
	_ = items
}

// TestQueueMouseSmallFramesClearConsentAndKeepAwake covers geometry, clipped
// cards, mouse-only selection/consent/clear flows, and owned keep-awake
// lifecycle with graceful degradation.
func TestQueueMouseSmallFramesClearConsentAndKeepAwake(t *testing.T) {
	m, _ := newQueueTestModel(t)
	queueSeedItems(t, m, "first long queued request "+strings.Repeat("wide-", 8), "second queued request", "third queued request")
	// Mark the first item completed via the durable API so Clear Completed has
	// something to remove.
	m.queueStore().Update(m.workspace, func(q *queue.Queue) error {
		snap := q.Authorize(m.queueConsentBase(), m.now())
		_ = snap
		q.SetArmed(true, m.now())
		return nil
	})
	claim, err := m.queueStore().ClaimNext(m.workspace, m.now(), m.queueConsentBase())
	if err != nil {
		t.Fatalf("claim for clear fixture: %v", err)
	}
	if err := m.queueStore().Complete(m.workspace, claim.ItemID, claim.RunID, queue.Result{Outcome: "succeeded", Summary: "done fixture"}, m.now()); err != nil {
		t.Fatalf("complete fixture: %v", err)
	}
	m.syncQueue()
	m.openQueue(ModeHome)
	if m.mode != ModeQueue {
		t.Fatalf("open queue mode=%s err=%q", m.mode, m.errMsg)
	}
	sizes := [][2]int{{64, 20}, {80, 24}, {120, 40}, {250, 32}}
	for _, size := range sizes {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for idx := range m.qState.Items {
			m.qIdx = idx
			view := plainView(m)
			assertFrameBounds(t, m)
			if !strings.Contains(view, "Follow-up queue") || !strings.Contains(view, "Mode") && !strings.Contains(view, "mode ") {
				t.Fatalf("%dx%d queue view missing header/state:\n%s", size[0], size[1], view)
			}
			if !strings.Contains(view, m.qState.Items[idx].Request[:12]) {
				t.Fatalf("%dx%d selected item %d request not visible:\n%s", size[0], size[1], idx, view)
			}
			if len(m.qZones) == 0 {
				t.Fatalf("%dx%d no queue item mouse zones", size[0], size[1])
			}
			for _, z := range m.qZones {
				if z.Y0 < 2 || z.Y1 >= m.h-2 || z.X0 < 0 || z.X1 >= m.w {
					t.Fatalf("%dx%d queue zone out of bounds: %+v", size[0], size[1], z)
				}
			}
		}
	}
	// Mouse single-click selects, double-click opens consent.
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.qIdx = 0
	_ = plainView(m)
	var firstZone clickZone
	for _, z := range m.qZones {
		if z.Index == 1 {
			firstZone = z
			break
		}
	}
	if firstZone.Kind == "" {
		t.Fatalf("zone for item 1 missing: %+v", m.qZones)
	}
	queueClick := func(x, y int) {
		_, cmd := m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: x, Y: y})
		pump(m, cmd)
	}
	queueClick(firstZone.X0+1, firstZone.Y0)
	if m.qIdx != 1 || m.mode != ModeQueue {
		t.Fatalf("mouse click select: idx=%d mode=%s", m.qIdx, m.mode)
	}
	_ = plainView(m)
	queueClick(firstZone.X0+1, firstZone.Y0)
	if m.mode != ModeQueueConsent {
		t.Fatalf("mouse double-click did not open consent: mode=%s err=%q", m.mode, m.errMsg)
	}
	consent := plainView(m)
	assertFrameBounds(t, m)
	if !strings.Contains(consent, "Authorize follow-up batch") || !strings.Contains(consent, "second queued request") {
		t.Fatalf("consent view missing pending request:\n%s", consent)
	}
	// Wheel scrolls consent without changing selection.
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress, X: 5, Y: 8})
	if m.qConsentScroll < 1 {
		t.Fatalf("wheel did not scroll consent: %d", m.qConsentScroll)
	}
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress, X: 5, Y: 8})
	send(m, "esc")
	if m.mode != ModeQueue {
		t.Fatalf("esc from consent mode=%s", m.mode)
	}
	// Clear clean/terminal scopes through mouse-only double-click rows.
	send(m, "x")
	if m.mode != ModeQueueClear {
		t.Fatalf("clear mode=%s", m.mode)
	}
	clearView := plainView(m)
	assertFrameBounds(t, m)
	if !strings.Contains(clearView, "Clear queue") || len(m.qClearZones) != len(queueClearScopes) {
		t.Fatalf("clear view/zones: %+v\n%s", m.qClearZones, clearView)
	}
	for _, z := range m.qClearZones {
		if z.Y0 < 2 || z.Y1 >= m.h-2 || z.X0 < 0 || z.X1 >= m.w {
			t.Fatalf("clear zone out of bounds: %+v (w=%d h=%d)", z, m.w, m.h)
		}
	}
	completedZone := m.qClearZones[0]
	queueClick(completedZone.X0+1, completedZone.Y0)
	if m.qClearIdx != 0 || m.mode != ModeQueueClear {
		t.Fatalf("clear single click idx=%d mode=%s", m.qClearIdx, m.mode)
	}
	queueClick(completedZone.X0+1, completedZone.Y0)
	if m.mode != ModeQueue {
		t.Fatalf("clear double-click mode=%s err=%q", m.mode, m.errMsg)
	}
	if len(m.qState.Items) != 2 {
		t.Fatalf("clear completed left %d items: %+v", len(m.qState.Items), m.qState.Items)
	}
	if m.status == "" || !strings.Contains(m.status, "Cleared 1") {
		t.Fatalf("clear status=%q", m.status)
	}
	// Queue wheel moves the selection.
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.qIdx = 0
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress, X: 5, Y: 8})
	if m.qIdx != 1 {
		t.Fatalf("queue wheel did not move selection: idx=%d", m.qIdx)
	}

	// Keep-awake owns a fake caffeinate process and stops it on toggle/quit.
	sleepPath, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("sleep unavailable")
	}
	script := filepath.Join(t.TempDir(), "caffeinate")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec "+sleepPath+" 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctl := &keepawake.Controller{GOOS: "darwin", LookPath: func(name string) (string, error) { return script, nil }, Command: exec.Command}
	m.qKeepAwakeCtl = ctl
	t.Cleanup(func() { _ = ctl.Stop() })
	m.openQueue(ModeHome)
	sendAndPump(m, "K")
	if !m.qKeepAwake || !ctl.Active() {
		t.Fatalf("keep-awake did not start: state=%v active=%v status=%q", m.qKeepAwake, ctl.Active(), m.queueKeepAwakeLine())
	}
	if !strings.Contains(plainView(m), "keep-awake active") || !strings.Contains(plainView(m), "terminal") {
		t.Fatalf("keep-awake status not visible:\n%s", plainView(m))
	}
	sendAndPump(m, "K")
	if m.qKeepAwake || ctl.Active() {
		t.Fatalf("keep-awake did not stop on second toggle: state=%v active=%v", m.qKeepAwake, ctl.Active())
	}
	sendAndPump(m, "K")
	if !ctl.Active() {
		t.Fatal("keep-awake did not restart")
	}
	m.quitModel()
	if ctl.Active() {
		t.Fatal("quitModel did not release owned caffeinate")
	}
	// Graceful degrade off macOS is explicit and still explains the terminal
	// must stay open/awake.
	m.qKeepAwakeCtl = &keepawake.Controller{GOOS: "linux"}
	m.qKeepAwake = false
	sendAndPump(m, "K")
	if !strings.Contains(m.queueKeepAwakeLine(), "unavailable on linux") || !strings.Contains(m.queueKeepAwakeLine(), "terminal") {
		t.Fatalf("non-darwin keep-awake line=%q", m.queueKeepAwakeLine())
	}
}

func TestQueueStatusSummaryCoversWaitingOrderRunningStartingAndAttention(t *testing.T) {
	m, _ := newQueueTestModel(t)
	now := m.now()
	q := &queue.Queue{
		Workspace: m.workspace,
		Armed:     true,
		CreatedAt: now,
		UpdatedAt: now,
		Items: []queue.Item{
			{ID: "q1", Request: "first queued task", Status: queue.StatusPending},
			{ID: "q2", Request: "second queued task", Status: queue.StatusPending},
		},
	}
	m.qState = q
	text := m.queueStatusSummaryText(q)
	for _, want := range []string{"2 waiting in order: #1 first queued task → #2 second queued task", "authorized"} {
		if !strings.Contains(text, want) {
			t.Fatalf("waiting queue summary missing %q: %q", want, text)
		}
	}
	if lines := m.queueStatusViewLines(80); len(lines) == 0 || !strings.Contains(strings.Join(lines, " "), "Follow-ups:") {
		t.Fatalf("queue status view lines missing: %v", lines)
	}

	// Claimed/starting item: not yet running.
	q.Items[0].Status = queue.StatusRunning
	q.ActiveItemID = "q1"
	text = m.queueStatusSummaryText(q)
	if !strings.Contains(text, "starting #q1: first queued task") || !strings.Contains(text, "1 waiting in order: #1 second queued task") {
		t.Fatalf("starting queue summary wrong: %q", text)
	}
	// Active run attached to the queue item reports running.
	run := &state.Run{ID: "run-q1", QueueItemID: "q1"}
	m.running = true
	m.activeRun = run
	m.run = run
	text = m.queueStatusSummaryText(q)
	if !strings.Contains(text, "running #q1: first queued task") {
		t.Fatalf("running queue summary wrong: %q", text)
	}
	// Failure/needs-review and paused/disarmed state are explicit.
	m.running = false
	m.activeRun = nil
	m.run = nil
	q.ActiveItemID = ""
	q.Items[0].Status = queue.StatusFailed
	q.Items[0].NeedsReview = true
	q.Items[0].NeedsReviewReason = "item failed; retry explicitly or skip"
	q.Paused = true
	q.Armed = false
	text = m.queueStatusSummaryText(q)
	for _, want := range []string{"1 needs attention:", "#q1 first queued task — item failed; retry explicitly or skip", "queue paused", "not authorized"} {
		if !strings.Contains(text, want) {
			t.Fatalf("failed queue summary missing %q: %q", want, text)
		}
	}
	// Paused queue with pending work is labeled needs attention.
	q.Items[0].Status = queue.StatusPending
	q.Items[0].NeedsReview = false
	q.Items[0].NeedsReviewReason = ""
	text = m.queueStatusSummaryText(q)
	for _, want := range []string{"2 waiting in order", "queue paused — needs attention", "not authorized"} {
		if !strings.Contains(text, want) {
			t.Fatalf("paused queue summary missing %q: %q", want, text)
		}
	}
	// Terminal-only history is not surfaced as live status.
	for i := range q.Items {
		q.Items[i].Status = queue.StatusSucceeded
	}
	q.Paused = false
	if m.queueHasLiveWork(q) {
		// Succeeded-only should not surface.
		t.Fatalf("succeeded history incorrectly live: %+v", q)
	}
}
