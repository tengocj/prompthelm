package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/queue"
	"github.com/prompthelm/prompthelm/internal/state"
)

func TestQueueRemovePendingDuringActiveRunStableSelectionAndRestart(t *testing.T) {
	m, old := newLiveQueuedSteerModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	cancelCalls := 0
	m.cancelRun = func() { cancelCalls++ }
	sendAndPump(m, "u")
	for _, req := range []string{"first pending", "second pending", "third pending", "fourth pending"} {
		send(m, req)
		sendAndPump(m, "enter")
	}
	if len(m.qState.Items) != 4 {
		t.Fatalf("expected four queued follow-ups: %+v err=%q", m.qState, m.qErr)
	}
	m.openQueue(ModeSteer)
	if m.mode != ModeQueue {
		t.Fatalf("open queue mode=%s err=%q", m.mode, m.errMsg)
	}
	view := plainView(m)
	if got := strings.Count(view, "[d] remove"); got != 4 {
		t.Fatalf("expected a removal control on each of 4 pending cards, got %d:\n%s", got, view)
	}

	// Select the third entry by index, then remove the first entry from
	// another writer. The next refresh must keep the third entry selected by
	// stable ID so pressing d removes it rather than the shifted neighbor.
	third := m.qState.Items[2]
	m.qIdx = 2
	first := m.qState.Items[0]
	if err := m.queueStore().RemovePending(m.workspace, first.ID, m.now()); err != nil {
		t.Fatalf("external remove first: %v", err)
	}
	sendAndPump(m, "d")
	got := m.qState.Items
	if len(got) != 2 || got[0].Request != "second pending" || got[1].Request != "fourth pending" {
		t.Fatalf("stable-ID removal selected wrong item: %+v err=%q", got, m.errMsg)
	}
	for _, it := range got {
		if it.ID == third.ID {
			t.Fatalf("selected third entry was not the one removed: %+v", got)
		}
	}
	if !m.running || m.activeRun == nil || m.activeRun.ID != old.ID || cancelCalls != 0 {
		t.Fatalf("removal disturbed active run: running=%v active=%+v cancel=%d", m.running, m.activeRun, cancelCalls)
	}
	if m.qState.ActiveItemID != "" || m.qClaim != nil {
		t.Fatalf("removal claimed work: active=%q claim=%+v", m.qState.ActiveItemID, m.qClaim)
	}

	// Persisted state survives refresh and restart; removed entries never
	// reappear and the surviving order is preserved.
	if !m.syncQueue() {
		t.Fatalf("refresh queue: %s", m.qErr)
	}
	if len(m.qState.Items) != 2 || m.qState.Items[0].Request != "second pending" || m.qState.Items[1].Request != "fourth pending" {
		t.Fatalf("refresh resurrected/changed entries: %+v", m.qState.Items)
	}
	restarted := New(Options{Paths: m.opt.Paths, Workspace: m.workspace, Demo: true, NoColor: true, Now: time.Now})
	pump(restarted, restarted.Init())
	if restarted.qState == nil || len(restarted.qState.Items) != 2 {
		t.Fatalf("restart queue=%+v err=%q", restarted.qState, restarted.qErr)
	}
	if restarted.qState.Items[0].Request != "second pending" || restarted.qState.Items[1].Request != "fourth pending" {
		t.Fatalf("restart resurrected/changed removed entry: %+v", restarted.qState.Items)
	}
	for _, it := range restarted.qState.Items {
		if it.ID == first.ID || it.ID == third.ID {
			t.Fatalf("removed item reappeared after restart: %+v", restarted.qState.Items)
		}
		if !it.CanRemovePending() {
			t.Fatalf("surviving pending item not removable after restart: %+v", it)
		}
	}
}

func TestQueueRemovePendingLastLeavesValidEmptyQueueWhileActive(t *testing.T) {
	m, old := newLiveQueuedSteerModel(t)
	cancelCalls := 0
	m.cancelRun = func() { cancelCalls++ }
	sendAndPump(m, "u")
	for _, req := range []string{"only one", "only two"} {
		send(m, req)
		sendAndPump(m, "enter")
	}
	m.openQueue(ModeRunning)
	for len(m.qState.Items) > 0 {
		m.qIdx = 0
		sendAndPump(m, "d")
		if m.errMsg != "" {
			t.Fatalf("remove remaining item err=%q", m.errMsg)
		}
	}
	if m.qState == nil || len(m.qState.Items) != 0 {
		t.Fatalf("empty queue invalid: %+v", m.qState)
	}
	if !m.running || m.activeRun == nil || m.activeRun.ID != old.ID || cancelCalls != 0 {
		t.Fatalf("removing last pending disturbed active run: running=%v active=%+v cancel=%d", m.running, m.activeRun, cancelCalls)
	}
	if !strings.Contains(plainView(m), "No queued follow-ups yet") {
		t.Fatalf("empty queue view missing empty state:\n%s", plainView(m))
	}
	restarted := New(Options{Paths: m.opt.Paths, Workspace: m.workspace, Demo: true, NoColor: true, Now: time.Now})
	pump(restarted, restarted.Init())
	if restarted.qState == nil || len(restarted.qState.Items) != 0 || restarted.qState.Paused {
		t.Fatalf("empty queue not restored cleanly: %+v err=%q", restarted.qState, restarted.qErr)
	}
}

func TestQueueRemovePendingUnavailableForExecutingAndCompleted(t *testing.T) {
	m, _ := newQueueTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	items, _ := queueSeedAuthorized(t, m, "running item", "middle pending", "last pending")
	claim := queueClaimFirst(t, m)
	run := queueTestRun(m, m.now(), state.StatusRunning)
	run.QueueItemID = claim.ItemID
	m.run = run
	m.activeRun = run
	m.running = true
	cancelCalls := 0
	m.cancelRun = func() { cancelCalls++ }
	m.openQueue(ModeRunning)

	// Only the two pending cards expose a removal control.
	view := plainView(m)
	if got := strings.Count(view, "[d] remove"); got != 2 {
		t.Fatalf("removal controls = %d, want 2 pending cards:\n%s", got, view)
	}

	// Attempt removal of the executing item: rejected, state refreshed,
	// active execution and remaining queue untouched.
	m.qIdx = 0
	sendAndPump(m, "d")
	if !strings.Contains(m.errMsg, "executing") {
		t.Fatalf("running removal error=%q", m.errMsg)
	}
	if len(m.qState.Items) != 3 || m.qState.Items[0].Status != queue.StatusRunning {
		t.Fatalf("running removal changed queue: %+v", m.qState.Items)
	}
	if !m.running || m.activeRun == nil || m.activeRun.ID != run.ID || m.qClaim == nil || m.qClaim.ItemID != claim.ItemID || cancelCalls != 0 {
		t.Fatalf("running removal disturbed active execution: running=%v active=%+v claim=%+v cancel=%d", m.running, m.activeRun, m.qClaim, cancelCalls)
	}

	// Failed/stale removal of a stale pending display: another writer claims
	// the item before the UI press; authoritative rejection refreshes display
	// and does not remove a neighbor.
	m.qIdx = 1
	// Complete the running item so the next claim can proceed, then claim the
	// middle item externally without refreshing the model first.
	if err := m.queueStore().Complete(m.workspace, claim.ItemID, claim.RunID, queue.Result{Outcome: "done"}, m.now()); err != nil {
		t.Fatal(err)
	}
	if !m.syncQueue() {
		t.Fatalf("sync after complete: %s", m.qErr)
	}
	// Restore a stale model snapshot that still shows the middle item pending.
	stale := m.qState.Clone()
	stale.Items[1].Status = queue.StatusPending
	m.qState = stale
	m.qIdx = 1
	claimed, err := m.queueStore().ClaimNext(m.workspace, m.now(), m.queueConsentBase())
	if err != nil || claimed.ItemID != items[1].ID {
		t.Fatalf("external claim middle: %+v %v", claimed, err)
	}
	sendAndPump(m, "d")
	if !strings.Contains(m.errMsg, "executing") {
		t.Fatalf("stale removal error=%q", m.errMsg)
	}
	if len(m.qState.Items) != 3 || m.qState.Items[1].ID != items[1].ID || m.qState.Items[1].Status != queue.StatusRunning || m.qState.Items[2].Status != queue.StatusPending {
		t.Fatalf("stale removal corrupted queue: %+v", m.qState.Items)
	}

	// Completed item cannot be removed through this operation.
	if err := m.queueStore().Complete(m.workspace, claimed.ItemID, claimed.RunID, queue.Result{Outcome: "done"}, m.now()); err != nil {
		t.Fatal(err)
	}
	if !m.syncQueue() {
		t.Fatalf("sync after second complete: %s", m.qErr)
	}
	m.qIdx = 0
	sendAndPump(m, "d")
	if !strings.Contains(m.errMsg, "no longer pending") {
		t.Fatalf("completed removal error=%q", m.errMsg)
	}
	if len(m.qState.Items) != 3 || m.qState.Items[0].Status != queue.StatusSucceeded || m.qState.Items[1].Status != queue.StatusSucceeded || m.qState.Items[2].Status != queue.StatusPending {
		t.Fatalf("completed removal changed history/queue: %+v", m.qState.Items)
	}
	// The still-pending final item remains removable.
	m.qIdx = 2
	sendAndPump(m, "d")
	if len(m.qState.Items) != 2 || m.qState.Items[0].ID != items[0].ID || m.qState.Items[1].ID != items[1].ID {
		t.Fatalf("pending removal after rejected attempts failed: %+v err=%q", m.qState.Items, m.errMsg)
	}
}

func TestQueueRemovedFollowUpNeverExecutesRemainingRunInOrder(t *testing.T) {
	m, _ := newQueueTestModel(t)
	slash(m, "/hands-free")
	if !m.handsFreeEnabled() {
		t.Fatal("hands-free toggle failed")
	}
	send(m, "add a safe divide helper")
	cmd := send(m, "enter")
	injected := false
	injectedBeforeAuth := false
	var removedID string
	var remainingIDs []string
	pumpInteractive(t, m, cmd, func(msg tea.Msg, spawn func(tea.Cmd)) {
		if injected || !m.running || m.activeRun == nil {
			return
		}
		injected = true
		m.openQueue(ModeRunning)
		for _, req := range []string{"kept first", "removed middle", "kept last"} {
			send(m, "a")
			send(m, req)
			spawn(send(m, "enter"))
		}
		if m.qState == nil || len(m.qState.Items) != 3 {
			t.Errorf("queued items=%+v err=%q", m.qState, m.qErr)
			return
		}
		removedID = m.qState.Items[1].ID
		remainingIDs = []string{m.qState.Items[0].ID, m.qState.Items[2].ID}
		m.qIdx = 1
		spawn(send(m, "d"))
		if m.qState == nil || len(m.qState.Items) != 2 {
			t.Errorf("middle removal failed: %+v err=%q", m.qState, m.qErr)
			return
		}
		if m.qState.Items[0].Request != "kept first" || m.qState.Items[1].Request != "kept last" {
			t.Errorf("remaining order after removal wrong: %+v", m.qState.Items)
			return
		}
		spawn(send(m, "enter")) // consent screen
		if m.mode != ModeQueueConsent {
			t.Errorf("consent mode=%s err=%q", m.mode, m.errMsg)
			return
		}
		spawn(send(m, "enter")) // authorize
		injectedBeforeAuth = m.qState != nil && m.qState.Armed && m.qState.ActiveItemID == ""
		spawn(send(m, "esc"))
	})
	if !injected {
		t.Fatal("test never observed active run to queue follow-ups")
	}
	if !injectedBeforeAuth {
		t.Fatal("queue was not armed before the active run finalized")
	}
	if m.qState == nil || len(m.qState.Items) != 2 {
		t.Fatalf("queue after flow=%+v err=%q", m.qState, m.qErr)
	}
	for i, it := range m.qState.Items {
		if it.ID != remainingIDs[i] || it.Status != queue.StatusSucceeded || it.Attempts != 1 || it.RunID == "" {
			t.Fatalf("remaining item %d did not execute normally: %+v", i, it)
		}
	}
	if m.qState.Items[0].EndedAt.After(m.qState.Items[1].StartedAt) {
		t.Fatalf("remaining items did not execute in original order: first ended %v second started %v",
			m.qState.Items[0].EndedAt, m.qState.Items[1].StartedAt)
	}
	saved, err := m.svc.Store.ListRuns()
	if err != nil {
		t.Fatal(err)
	}
	byQueueItem := map[string]*state.Run{}
	for _, r := range saved {
		if r.QueueItemID != "" {
			byQueueItem[r.QueueItemID] = r
		}
	}
	if len(saved) != 3 || len(byQueueItem) != 2 {
		t.Fatalf("expected initial run plus two remaining queued runs, got %d (%d queued): %+v", len(saved), len(byQueueItem), byQueueItem)
	}
	if byQueueItem[removedID] != nil {
		t.Fatalf("removed follow-up executed: %+v", byQueueItem[removedID])
	}
	for _, it := range m.qState.Items {
		run := byQueueItem[it.ID]
		if run == nil || run.Status != state.StatusCompleted || run.QueueOutcome != string(state.StatusCompleted) {
			t.Fatalf("remaining queued run provenance wrong for %s: %+v", it.ID, run)
		}
	}
}
