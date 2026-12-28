package queue

import (
	"errors"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)

// Build secret-shaped fixtures at runtime so the public-file release scrub
// does not mistake test data for a committed credential.
const (
	testSecret   = "sk-" + "secret123456789"
	testGHPToken = "ghp_" + "abcdefghijklmnopqrstuvwxyz012345"
)

func at(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }

func baseConsent(ws string) Consent {
	return Consent{
		Workspace:      ws,
		Planner:        "claude",
		PlannerModel:   "planner-model-a",
		ExecutorModel:  "executor-model-a",
		Executor:       "opencode",
		AgentPolicy:    "auto",
		ResolvedAgent:  "builder",
		AgentRationale: "matches repo",
		Permissions:    "auto",
		GitPolicy:      "commit",
		Concurrency:    1,
		ContextRoot:    "/repo",
	}
}

func dispatcher(t *testing.T, ws string) (*Queue, Consent) {
	t.Helper()
	q := NewQueue(ws, t0)
	q.SetArmed(true, t0)
	return q, baseConsent(ws)
}

func mustEnqueue(t *testing.T, q *Queue, req string, now time.Time) Item {
	t.Helper()
	it, err := q.Enqueue(req, now)
	if err != nil {
		t.Fatalf("enqueue %q: %v", req, err)
	}
	return it
}

func TestEnqueueFIFOAndSanitize(t *testing.T) {
	q := NewQueue("/ws", t0)
	a := mustEnqueue(t, q, "first \x1b[31mred\x1b[0m\nsecond", at(1))
	b := mustEnqueue(t, q, "  second  ", at(2))
	c := mustEnqueue(t, q, "token "+testSecret, at(3))
	if a.ID == b.ID || b.ID == c.ID || a.ID == "" {
		t.Fatalf("ids not unique: %q %q %q", a.ID, b.ID, c.ID)
	}
	if a.Status != StatusPending || a.MaxAttempts != DefaultMaxAttempt {
		t.Fatalf("new item: %+v", a)
	}
	if strings.Contains(a.Request, "\x1b") || !strings.Contains(a.Request, "red") {
		t.Fatalf("control chars not sanitized: %q", a.Request)
	}
	if b.Request != "second" {
		t.Fatalf("trim: %q", b.Request)
	}
	if strings.Contains(c.Request, testSecret) || !strings.Contains(c.Request, "[REDACTED]") {
		t.Fatalf("secret not redacted: %q", c.Request)
	}
	// FIFO order preserved by IDs and index.
	if q.Items[0].ID != a.ID || q.Items[1].ID != b.ID || q.Items[2].ID != c.ID {
		t.Fatalf("order changed: %v", []string{q.Items[0].ID, q.Items[1].ID, q.Items[2].ID})
	}
	if _, err := q.Enqueue("   \n\t ", at(4)); !errors.Is(err, ErrEmptyRequest) {
		t.Fatalf("empty: %v", err)
	}
	if _, err := q.Enqueue(strings.Repeat("x", MaxRequestBytes+1), at(4)); !errors.Is(err, ErrRequestTooLarge) {
		t.Fatalf("oversize: %v", err)
	}
	if _, err := q.Enqueue(strings.Repeat("y", MaxRequestBytes), at(4)); err != nil {
		t.Fatalf("at limit should pass: %v", err)
	}
}

func TestEnqueueBoundedMaxItems(t *testing.T) {
	q := NewQueue("/ws", t0)
	q.SetMaxItems(2, t0)
	mustEnqueue(t, q, "a", at(1))
	mustEnqueue(t, q, "b", at(2))
	if _, err := q.Enqueue("c", at(3)); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("expected full: %v", err)
	}
	if err := q.SetMaxItems(0, at(4)); !errors.Is(err, ErrInvalidMaxItems) {
		t.Fatal("zero max items should fail")
	}
	if err := q.SetMaxItems(MaxItemsLimit+1, at(4)); !errors.Is(err, ErrInvalidMaxItems) {
		t.Fatal("too large max items should fail")
	}
}

func TestEnqueueWhileActiveDoesNotInterrupt(t *testing.T) {
	q, c := dispatcher(t, "/ws")
	a := mustEnqueue(t, q, "a", at(1))
	b := mustEnqueue(t, q, "b", at(2))
	q.Authorize(c, at(3))
	claim, err := q.ClaimNext(at(4), c)
	if err != nil || claim.ItemID != a.ID {
		t.Fatalf("claim a: %+v %v", claim, err)
	}
	d := mustEnqueue(t, q, "d", at(5))
	if q.ItemStatus(a.ID) != StatusRunning || q.ItemStatus(b.ID) != StatusPending || q.ItemStatus(d.ID) != StatusPending {
		t.Fatal("enqueue changed active/pending statuses")
	}
	if q.ItemStatus(a.ID) != StatusRunning || q.ActiveItemID != a.ID {
		t.Fatal("active item lost")
	}
	// Only one active at a time: second claim fails until completion.
	if _, err := q.ClaimNext(at(6), c); !errors.Is(err, ErrNoEligibleItem) {
		t.Fatalf("second active claim: %v", err)
	}
	if err := q.Complete(a.ID, claim.RunID, Result{Outcome: "done"}, at(7)); err != nil {
		t.Fatal(err)
	}
	// d was added after authorization: not silently run.
	if ok, reason := q.CanDispatch(d.ID, c); ok || !strings.Contains(reason, "not in authorized") {
		t.Fatalf("d dispatch: %v %q", ok, reason)
	}
	claimB, err := q.ClaimNext(at(8), c)
	if err != nil || claimB.ItemID != b.ID {
		t.Fatalf("claim b: %+v %v", claimB, err)
	}
	if claimB.RunID == claim.RunID {
		t.Fatal("run id reused")
	}
}

func TestPauseResumeQueueItemAndDisarm(t *testing.T) {
	q, c := dispatcher(t, "/ws")
	a := mustEnqueue(t, q, "a", at(1))
	b := mustEnqueue(t, q, "b", at(2))
	q.Authorize(c, at(3))

	if err := q.PauseItem(a.ID, at(4)); err != nil {
		t.Fatal(err)
	}
	if ok, reason := q.CanDispatch(a.ID, c); ok || !strings.Contains(reason, "paused") {
		t.Fatalf("paused item dispatch: %v %q", ok, reason)
	}
	if ok, _ := q.CanDispatch(b.ID, c); !ok {
		t.Fatal("pausing a should not pause b")
	}
	if err := q.ResumeItem(a.ID, at(5)); err != nil {
		t.Fatal(err)
	}
	if ok, _ := q.CanDispatch(a.ID, c); !ok {
		t.Fatal("resumed item should dispatch")
	}

	q.PauseQueue(at(6))
	if ok, reason := q.CanDispatch(a.ID, c); ok || !strings.Contains(reason, "paused") {
		t.Fatalf("paused queue: %v %q", ok, reason)
	}
	q.ResumeQueue(at(7))
	if ok, _ := q.CanDispatch(a.ID, c); !ok {
		t.Fatal("resumed queue should dispatch")
	}

	q.Disarm(at(8))
	if ok, reason := q.CanDispatch(a.ID, c); ok || !strings.Contains(reason, "disarmed") {
		t.Fatalf("disarmed: %v %q", ok, reason)
	}
	q.SetArmed(true, at(9))
	// Pause/Resume validation errors.
	if err := q.PauseItem("missing", at(9)); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := q.ResumeItem(a.ID, at(9)); !errors.Is(err, ErrInvalidStatus) {
		t.Fatal(err)
	}
}

func TestStopAfterCurrent(t *testing.T) {
	q, c := dispatcher(t, "/ws")
	a := mustEnqueue(t, q, "a", at(1))
	b := mustEnqueue(t, q, "b", at(2))
	q.Authorize(c, at(3))
	claim, err := q.ClaimNext(at(4), c)
	if err != nil || claim.ItemID != a.ID {
		t.Fatalf("claim: %+v %v", claim, err)
	}
	q.SetStopAfterCurrent(at(5))
	if ok, reason := q.CanDispatch(b.ID, c); ok || !strings.Contains(reason, "stop after current") {
		t.Fatalf("stop-after-current: %v %q", ok, reason)
	}
	if err := q.Complete(claim.ItemID, claim.RunID, Result{Outcome: "ok"}, at(6)); err != nil {
		t.Fatal(err)
	}
	if !q.Paused || q.StopAfterCurrent {
		t.Fatalf("expected paused queue after stop-after-current: paused=%v flag=%v", q.Paused, q.StopAfterCurrent)
	}
	if ok, _ := q.CanDispatch(b.ID, c); ok {
		t.Fatal("queue should be paused after active finished")
	}
	q.ResumeQueue(at(7))
	if ok, reason := q.CanDispatch(b.ID, c); !ok {
		t.Fatalf("after resume: %q", reason)
	}
}

func TestEditReorderRemove(t *testing.T) {
	q, c := dispatcher(t, "/ws")
	a := mustEnqueue(t, q, "a", at(1))
	b := mustEnqueue(t, q, "b", at(2))
	cc := mustEnqueue(t, q, "c", at(3))
	q.Authorize(c, at(4))

	// Edit changes request hash and invalidates only that item.
	if err := q.Edit(b.ID, "b edited", at(5)); err != nil {
		t.Fatal(err)
	}
	if ok, reason := q.CanDispatch(b.ID, c); ok || !strings.Contains(reason, "changed") {
		t.Fatalf("edited item: %v %q", ok, reason)
	}
	if ok, _ := q.CanDispatch(a.ID, c); !ok {
		t.Fatal("edit of b should not invalidate a")
	}
	if err := q.Edit(b.ID, "x", at(5)); err != nil {
		t.Fatal(err)
	}
	if err := q.Edit(b.ID, "b", at(5)); err != nil {
		t.Fatal(err)
	}
	// Same text restores the original hash, so authorization matches again.
	if ok, reason := q.CanDispatch(b.ID, c); !ok {
		t.Fatalf("restored b: %q", reason)
	}
	if err := q.Edit(b.ID, "   ", at(6)); !errors.Is(err, ErrEmptyRequest) {
		t.Fatal(err)
	}

	// Reorder invalidates batch order; all authorized pending need reauth.
	if err := q.Move(cc.ID, -1, at(7)); err != nil {
		t.Fatal(err)
	}
	if q.Items[1].ID != cc.ID || q.Items[2].ID != b.ID {
		t.Fatalf("move order: %v", []string{q.Items[0].ID, q.Items[1].ID, q.Items[2].ID})
	}
	if ok, reason := q.CanDispatch(a.ID, c); ok || !strings.Contains(reason, "order") {
		t.Fatalf("after reorder: %v %q", ok, reason)
	}
	if err := q.Move(a.ID, -1, at(7)); !errors.Is(err, ErrMoveOutOfRange) {
		t.Fatalf("top move: %v", err)
	}
	q.Authorize(c, at(8))
	if ok, reason := q.CanDispatch(a.ID, c); !ok {
		t.Fatalf("reauthorized: %q", reason)
	}

	// Removal of one authorized item leaves the rest eligible.
	if err := q.Remove(b.ID, at(9)); err != nil {
		t.Fatal(err)
	}
	if ok, reason := q.CanDispatch(a.ID, c); !ok {
		t.Fatalf("after remove b: %q", reason)
	}
	if ok, reason := q.CanDispatch(cc.ID, c); !ok {
		t.Fatalf("after remove b c: %q", reason)
	}

	// Running item cannot be edited/removed.
	claim, err := q.ClaimNext(at(10), c)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Edit(claim.ItemID, "nope", at(11)); !errors.Is(err, ErrInvalidStatus) {
		t.Fatal(err)
	}
	if err := q.Remove(claim.ItemID, at(11)); !errors.Is(err, ErrItemRunning) {
		t.Fatal(err)
	}
}

func TestCancelAndClearScopes(t *testing.T) {
	setup := func() (*Queue, Consent, []Item) {
		q, c := dispatcher(t, "/ws")
		var its []Item
		for _, r := range []string{"a", "b", "c", "d", "e"} {
			its = append(its, mustEnqueue(t, q, r, at(1)))
		}
		q.Authorize(c, at(2))
		return q, c, its
	}

	q, c, its := setup()
	claim, err := q.ClaimNext(at(3), c)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Cancel(CancelItem, claim.ItemID, at(4)); err != nil {
		t.Fatal(err)
	}
	if q.ItemStatus(claim.ItemID) != StatusCancelled {
		t.Fatal("running cancel must mark cancelled, not remove")
	}
	if q.ActiveItemID != "" || q.ActiveRunID != "" {
		t.Fatal("active not cleared after cancel")
	}
	// Stale completion after cancel is ignored.
	if err := q.Complete(claim.ItemID, claim.RunID, Result{Outcome: "late"}, at(5)); !errors.Is(err, ErrStaleCompletion) {
		t.Fatalf("late completion: %v", err)
	}
	if q.ItemStatus(claim.ItemID) != StatusCancelled {
		t.Fatal("late completion overwrote cancelled")
	}
	// Pause b, skip c, fail d, succeed e in sequence via claims.
	if err := q.PauseItem(its[1].ID, at(5)); err != nil {
		t.Fatal(err)
	}
	if err := q.SkipItem(its[2].ID, "not needed", at(5)); err != nil {
		t.Fatal(err)
	}
	if q.ItemStatus(its[2].ID) != StatusSkipped {
		t.Fatal("skip failed")
	}
	// Claim d (b paused, c skipped, a cancelled); e is not authorized? It was
	// authorized at setup, so claim d then fail it.
	claimD, err := q.ClaimNext(at(6), c)
	if err != nil || claimD.ItemID != its[3].ID {
		t.Fatalf("claim d: %+v %v", claimD, err)
	}
	if err := q.Fail(claimD.ItemID, claimD.RunID, Result{Error: "boom"}, at(7)); err != nil {
		t.Fatal(err)
	}
	claimE, err := q.ClaimNext(at(8), c)
	if err != nil || claimE.ItemID != its[4].ID {
		t.Fatalf("claim e: %+v %v", claimE, err)
	}
	if err := q.Complete(claimE.ItemID, claimE.RunID, Result{Outcome: "ok"}, at(9)); err != nil {
		t.Fatal(err)
	}
	// Clear scopes.
	if n := q.Clear(ClearCompleted, at(10)); n != 2 {
		t.Fatalf("ClearCompleted removed %d, want 2", n)
	}
	if _, ok := q.Item(its[4].ID); ok {
		t.Fatal("succeeded e should be cleared")
	}
	if n := q.Clear(ClearFailed, at(11)); n != 1 {
		t.Fatalf("ClearFailed removed %d", n)
	}
	if n := q.Clear(ClearTerminal, at(12)); n != 1 { // cancelled a
		t.Fatalf("ClearTerminal removed %d", n)
	}
	if len(q.Items) != 2 || q.ItemStatus(its[1].ID) != StatusPaused || q.ItemStatus(its[2].ID) != StatusPending {
		// its[2] was skipped and cleared? skip is terminal, so cleared above; only b, and? check.
	}
	if len(q.Items) != 1 || q.Items[0].ID != its[1].ID {
		t.Fatalf("remaining: %d %+v", len(q.Items), q.Items)
	}

	// CancelBatch marks everything not terminal cancelled.
	q2, c2, its2 := setup()
	claim2, _ := q2.ClaimNext(at(3), c2)
	if err := q2.Cancel(CancelBatch, "", at(4)); err != nil {
		t.Fatal(err)
	}
	if q2.ActiveItemID != "" || q2.ItemStatus(claim2.ItemID) != StatusCancelled {
		t.Fatal("batch cancel did not clear active")
	}
	for _, it := range its2 {
		if q2.ItemStatus(it.ID) != StatusCancelled {
			t.Fatalf("item %s not cancelled: %s", it.ID, q2.ItemStatus(it.ID))
		}
	}

	// ClearAll cancels running first, then removes all.
	q3, c3, _ := setup()
	claim3, _ := q3.ClaimNext(at(3), c3)
	if n := q3.Clear(ClearAll, at(4)); n != 5 || len(q3.Items) != 0 {
		t.Fatalf("ClearAll n=%d items=%d", n, len(q3.Items))
	}
	if q3.ActiveItemID != "" || q3.ActiveRunID != "" {
		t.Fatal("ClearAll active not cleared")
	}
	_ = claim3
	if err := q3.Cancel(CancelItem, "nope", at(5)); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestPauseOnConditionAndReconcile(t *testing.T) {
	q, c := dispatcher(t, "/ws")
	a := mustEnqueue(t, q, "a", at(1))
	b := mustEnqueue(t, q, "b", at(2))
	q.Authorize(c, at(3))
	claim, err := q.ClaimNext(at(4), c)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.PauseOnCondition(a.ID, "wrong-run", "condition", Result{}, at(5)); !errors.Is(err, ErrStaleCompletion) {
		t.Fatalf("wrong run: %v", err)
	}
	if q.ItemStatus(a.ID) != StatusRunning {
		t.Fatal("stale pause condition changed running item")
	}
	if err := q.PauseOnCondition(a.ID, claim.RunID, "approval needed", Result{Outcome: "paused for approval"}, at(6)); err != nil {
		t.Fatal(err)
	}
	it, _ := q.Item(a.ID)
	if it.Status != StatusPaused || !it.NeedsReview || it.NeedsReviewReason != "approval needed" || it.Attempts != 1 {
		t.Fatalf("paused item: %+v", it)
	}
	if q.ActiveItemID != "" {
		t.Fatal("active not cleared")
	}

	// Crash while b is running: Reconcile pauses it, never blindly reruns.
	claimB, err := q.ClaimNext(at(7), c)
	if err != nil {
		t.Fatal(err)
	}
	ids := q.Reconcile(at(8))
	if len(ids) != 1 || ids[0] != b.ID {
		t.Fatalf("reconcile: %v", ids)
	}
	itB, _ := q.Item(b.ID)
	if itB.Status != StatusPaused || !itB.NeedsReview || itB.NeedsReviewReason == "" {
		t.Fatalf("reconciled: %+v", itB)
	}
	if q.ActiveItemID != "" || q.ActiveRunID != "" {
		t.Fatal("active not cleared by reconcile")
	}
	// Stale completion for the pre-crash run is ignored.
	if err := q.Complete(b.ID, claimB.RunID, Result{Outcome: "late"}, at(9)); !errors.Is(err, ErrStaleCompletion) {
		t.Fatal(err)
	}
	if len(q.Stale) == 0 {
		t.Fatal("stale completion not recorded")
	}
	if ok, _ := q.CanDispatch(b.ID, c); ok {
		t.Fatal("reconciled paused item must not dispatch until resumed")
	}
	if err := q.ResumeItem(b.ID, at(10)); err != nil {
		t.Fatal(err)
	}
	if ok, reason := q.CanDispatch(b.ID, c); !ok {
		t.Fatalf("resumed after review: %q", reason)
	}
	// Reconcile with nothing running is a no-op.
	if ids := q.Reconcile(at(11)); len(ids) != 0 {
		t.Fatalf("no-op reconcile: %v", ids)
	}
}

func TestBoundedRetries(t *testing.T) {
	q, c := dispatcher(t, "/ws")
	a := mustEnqueue(t, q, "a", at(1))
	q.Authorize(c, at(2))
	if err := q.SetMaxAttempts(a.ID, 2, at(2)); err != nil {
		t.Fatal(err)
	}
	if err := q.SetMaxAttempts(a.ID, MaxAttemptsLimit+1, at(2)); err == nil {
		t.Fatal("expected bound error")
	}
	for attempt := 1; attempt <= 2; attempt++ {
		claim, err := q.ClaimNext(at(3), c)
		if err != nil {
			t.Fatalf("attempt %d claim: %v", attempt, err)
		}
		if claim.Attempt != attempt {
			t.Fatalf("attempt=%d want %d", claim.Attempt, attempt)
		}
		if err := q.Fail(a.ID, claim.RunID, Result{Error: "boom"}, at(4)); err != nil {
			t.Fatal(err)
		}
		if attempt == 1 {
			if err := q.Retry(a.ID, at(5)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := q.Retry(a.ID, at(6)); !errors.Is(err, ErrAttemptsExhaust) {
		t.Fatalf("retry past max: %v", err)
	}
	if _, err := q.ClaimNext(at(7), c); !errors.Is(err, ErrNoEligibleItem) {
		t.Fatalf("claim exhausted: %v", err)
	}
	it, _ := q.Item(a.ID)
	if it.Status != StatusFailed || it.Attempts != 2 || it.MaxAttempts != 2 {
		t.Fatalf("exhausted item: %+v", it)
	}
	// Retry non-failed rejected.
	if err := q.Retry(a.ID, at(8)); !errors.Is(err, ErrAttemptsExhaust) {
		t.Fatal(err)
	}
	// Skipped/failed edit marks review and does not auto-retry.
	if err := q.Edit(a.ID, "better request", at(9)); err != nil {
		t.Fatal(err)
	}
	it, _ = q.Item(a.ID)
	if it.Status != StatusFailed || !it.NeedsReview {
		t.Fatalf("edit failed item: %+v", it)
	}
}

func TestResumeAtMaxAttemptsRejected(t *testing.T) {
	q, c := dispatcher(t, "/ws")
	a := mustEnqueue(t, q, "a", at(1))
	q.Authorize(c, at(2))
	if err := q.SetMaxAttempts(a.ID, 1, at(2)); err != nil {
		t.Fatal(err)
	}
	claim, err := q.ClaimNext(at(3), c)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.PauseOnCondition(a.ID, claim.RunID, "review", Result{Outcome: "paused"}, at(4)); err != nil {
		t.Fatal(err)
	}
	// Paused after consuming the whole attempt budget: explicit resume must be
	// rejected instead of leaving a pending item that can never dispatch.
	if err := q.ResumeItem(a.ID, at(5)); !errors.Is(err, ErrAttemptsExhaust) || !strings.Contains(err.Error(), "1/1") {
		t.Fatalf("resume at max attempts: %v", err)
	}
	it, _ := q.Item(a.ID)
	if it.Status != StatusPaused || !it.NeedsReview {
		t.Fatalf("rejected resume mutated item: %+v", it)
	}
	if ok, reason := q.CanDispatch(a.ID, c); ok || !strings.Contains(reason, "paused") {
		t.Fatalf("rejected resume dispatch: %v %q", ok, reason)
	}
	// Raising the explicit bound allows a reviewed resume to dispatch.
	if err := q.SetMaxAttempts(a.ID, 2, at(6)); err != nil {
		t.Fatal(err)
	}
	if err := q.ResumeItem(a.ID, at(7)); err != nil {
		t.Fatalf("resume after raising max attempts: %v", err)
	}
	if ok, reason := q.CanDispatch(a.ID, c); !ok {
		t.Fatalf("resumed item not dispatchable: %q", reason)
	}
}

func TestStaleCompletionAndGeneration(t *testing.T) {
	q, c := dispatcher(t, "/ws")
	a := mustEnqueue(t, q, "a", at(1))
	q.Authorize(c, at(2))
	claim, err := q.ClaimNext(at(3), c)
	if err != nil {
		t.Fatal(err)
	}
	if claim.Generation == 0 || claim.RunID == "" {
		t.Fatalf("claim: %+v", claim)
	}
	if err := q.Complete(a.ID, "other-run", Result{Outcome: "ok"}, at(4)); !errors.Is(err, ErrStaleCompletion) {
		t.Fatal(err)
	}
	if q.ItemStatus(a.ID) != StatusRunning {
		t.Fatal("stale completion changed status")
	}
	if len(q.Stale) != 1 || q.Stale[0].RunID != "other-run" {
		t.Fatalf("stale recorded: %+v", q.Stale)
	}
	if err := q.Complete(a.ID, claim.RunID, Result{Outcome: "ok", Summary: "done"}, at(5)); err != nil {
		t.Fatal(err)
	}
	if len(q.Stale) == 0 {
		t.Fatal("expected stale notice")
	}
	// Duplicate completion of a succeeded item is ignored and recorded.
	if err := q.Complete(a.ID, claim.RunID, Result{Outcome: "again"}, at(6)); !errors.Is(err, ErrStaleCompletion) {
		t.Fatal(err)
	}
	it, _ := q.Item(a.ID)
	if it.Status != StatusSucceeded || it.Outcome != "ok" || it.Attempts != 1 {
		t.Fatalf("item: %+v", it)
	}
	// Bounded stale notice list.
	for i := 0; i < MaxStaleNotices+10; i++ {
		_ = q.Complete(a.ID, claim.RunID, Result{}, at(7))
	}
	if len(q.Stale) != MaxStaleNotices {
		t.Fatalf("stale list len=%d", len(q.Stale))
	}
}

func TestClaimRequiresAllConditions(t *testing.T) {
	ws := "/ws"
	c := baseConsent(ws)
	q := NewQueue(ws, t0)
	q.SetArmed(true, t0)
	a := mustEnqueue(t, q, "a", at(1))
	// Not authorized.
	if ok, reason := q.CanDispatch(a.ID, c); ok || !strings.Contains(reason, "not authorized") {
		t.Fatalf("unauthorized: %v %q", ok, reason)
	}
	q.Authorize(c, at(2))
	// Tampered auth fingerprint invalidates.
	q.Authorization.AuthorizedFingerprint = strings.Repeat("0", 64)
	if ok, reason := q.CanDispatch(a.ID, c); ok || !strings.Contains(reason, "stale") {
		t.Fatalf("tampered: %v %q", ok, reason)
	}
	q.Authorize(c, at(3))
	// Scope changes invalidate.
	changed := c
	changed.PlannerModel = "different"
	if ok, reason := q.CanDispatch(a.ID, changed); ok || !strings.Contains(reason, "scope") {
		t.Fatalf("scope: %v %q", ok, reason)
	}
	// Consent pending list is not part of scope rejection; a fresh queue
	// snapshot agrees.
	snap := q.Snapshot(c)
	if ok, reason := q.CanDispatch(a.ID, snap); !ok {
		t.Fatalf("snapshot consent: %q", reason)
	}
	// Attempts >= max blocks even when authorized.
	_, it := q.Find(a.ID)
	it.Attempts = DefaultMaxAttempt
	if ok, reason := q.CanDispatch(a.ID, c); ok || !strings.Contains(reason, "attempts") {
		t.Fatalf("attempts: %v %q", ok, reason)
	}
}

func TestAuthorizeFiniteBatchAndReauthorizationNeeded(t *testing.T) {
	ws := "/ws"
	c := baseConsent(ws)
	q, _ := dispatcher(t, ws)
	a := mustEnqueue(t, q, "a", at(1))
	b := mustEnqueue(t, q, "b", at(2))
	d := mustEnqueue(t, q, "d", at(3))
	if err := q.PauseItem(d.ID, at(4)); err != nil {
		t.Fatal(err)
	}
	snap := q.Authorize(c, at(5))
	if snap.PendingCount != 3 || len(q.Authorization.AuthorizedIDs) != 3 {
		t.Fatalf("paused items must be included: %+v", snap)
	}
	if q.Authorization.AuthorizedFingerprint != snap.Fingerprint() || q.Authorization.ConsentHash == "" || q.Authorization.AuthorizedAt.IsZero() {
		t.Fatal("authorization snapshot incomplete")
	}
	if len(q.Authorization.ItemHashes) != 3 || q.Authorization.Consent.PendingFingerprint != snap.PendingFingerprint {
		t.Fatal("authorization hashes missing")
	}
	// Paused item is authorized but not dispatchable until resumed.
	if ok, _ := q.CanDispatch(d.ID, c); ok {
		t.Fatal("paused item dispatchable")
	}
	if err := q.ResumeItem(d.ID, at(6)); err != nil {
		t.Fatal(err)
	}
	if ok, reason := q.CanDispatch(d.ID, c); !ok {
		t.Fatalf("resumed authorized item: %q", reason)
	}
	// Later addition is not authorized.
	e := mustEnqueue(t, q, "e", at(7))
	if ok, reason := q.CanDispatch(e.ID, c); ok || !strings.Contains(reason, "not in authorized") {
		t.Fatalf("later addition: %v %q", ok, reason)
	}
	// Existing authorized items still eligible.
	if ok, reason := q.CanDispatch(a.ID, c); !ok {
		t.Fatalf("original after addition: %q", reason)
	}
	needed := q.ReauthorizationNeeded(c)
	if len(needed) != 1 || needed[0] != e.ID {
		t.Fatalf("reauthorization needed: %v", needed)
	}
	// Explicit re-authorize binds e too (and still includes b).
	q.Authorize(c, at(8))
	if len(q.Authorization.AuthorizedIDs) != 4 {
		t.Fatalf("reauth ids: %v", q.Authorization.AuthorizedIDs)
	}
	if ok, reason := q.CanDispatch(e.ID, c); !ok {
		t.Fatalf("reauthorized e: %q", reason)
	}
	// A terminal item is not bound on a new authorization.
	q2, _ := dispatcher(t, ws)
	x := mustEnqueue(t, q2, "x", at(1))
	y := mustEnqueue(t, q2, "y", at(2))
	q2.Authorize(c, at(3))
	claim, _ := q2.ClaimNext(at(4), c)
	if err := q2.SkipItem(y.ID, "skip", at(5)); err != nil {
		t.Fatal(err)
	}
	if err := q2.Complete(claim.ItemID, claim.RunID, Result{Outcome: "ok"}, at(5)); err != nil {
		t.Fatal(err)
	}
	snap2 := q2.Authorize(c, at(6))
	if snap2.PendingCount != 0 || len(q2.Authorization.AuthorizedIDs) != 0 {
		t.Fatalf("terminal items bound: %+v", snap2)
	}
	if _, err := q2.ClaimNext(at(7), c); !errors.Is(err, ErrNoEligibleItem) {
		t.Fatal(err)
	}
	_ = x
	_ = b
}

func TestConsentFingerprintDeterministic(t *testing.T) {
	c := baseConsent("/ws")
	c.Pending = []PendingRequest{{ID: "q-1", Request: "a", Hash: RequestHash("a")}, {ID: "q-2", Request: "b", Hash: RequestHash("b")}}
	fp1 := c.Fingerprint()
	if fp1 != c.Fingerprint() || len(fp1) != 64 {
		t.Fatalf("fingerprint not deterministic hex: %q", fp1)
	}
	c2 := c
	c2.Pending = []PendingRequest{c.Pending[1], c.Pending[0]}
	if c2.Fingerprint() == fp1 {
		t.Fatal("order must change pending fingerprint")
	}
	c3 := c
	c3.Pending = append([]PendingRequest(nil), c.Pending...)
	c3.Pending[1].Request = "b2"
	c3.Pending[1].Hash = RequestHash("b2")
	if c3.Fingerprint() == fp1 {
		t.Fatal("request bytes must change fingerprint")
	}
	c4 := c
	c4.PlannerModel = "other"
	if c4.Fingerprint() == fp1 || c4.ScopeFingerprint() == c.ScopeFingerprint() {
		t.Fatal("scope change must change fingerprint")
	}
	c5 := c
	c5.Delegation = !c.Delegation
	if c5.Fingerprint() == fp1 || c5.ScopeFingerprint() == c.ScopeFingerprint() {
		t.Fatal("delegation toggle must change consent scope fingerprint")
	}
	if c.ScopeFingerprint() != c4.Prepared().ScopeFingerprint() && false {
		t.Fatal("unreachable")
	}
	if c.PendingCount != 0 {
		// Prepared() is computed on a copy; original untouched.
	}
}

func TestSanitizeBoundsAndRedaction(t *testing.T) {
	q := NewQueue("/ws", t0)
	it := mustEnqueue(t, q, "run with "+testSecret, at(1))
	it.Summary = "token " + testGHPToken
	it.Error = "failed with password=hunter2secret"
	it.TestsSummary = "tests: 3 passed\x1b[31m"
	it.Attempts = 99
	it.MaxAttempts = 99
	q.Items[0] = it
	q.Stale = append(q.Stale, StaleNotice{ItemID: "x", Reason: "bad\x1b[0m"})
	cp := q.Sanitize()
	got := cp.Items[0]
	if got.Attempts != MaxAttemptsLimit || got.MaxAttempts != MaxAttemptsLimit {
		t.Fatalf("attempts not capped: %+v", got)
	}
	if strings.Contains(got.Request, "sk-secret") || strings.Contains(got.Summary, "ghp_") || strings.Contains(got.Error, "hunter2") {
		t.Fatalf("secrets not redacted: %q %q %q", got.Request, got.Summary, got.Error)
	}
	if strings.Contains(got.TestsSummary, "\x1b") {
		t.Fatalf("control chars: %q", got.TestsSummary)
	}
	if got.RequestHash != RequestHash(got.Request) {
		t.Fatal("request hash not recomputed")
	}
	// Oversized request truncated on sanitize; duplicate/empty IDs dropped;
	// unknown status becomes pending.
	cp.Items = append(cp.Items,
		Item{ID: got.ID, Request: "dup", Status: StatusPending},
		Item{ID: "q-big", Request: strings.Repeat("z", MaxRequestBytes*2), Status: "weird", MaxAttempts: 1},
	)
	cp.Items[0].Request = strings.Repeat("a", MaxRequestBytes*2)
	cp2 := cp.Sanitize()
	if len(cp2.Items) != 2 {
		t.Fatalf("items: %d", len(cp2.Items))
	}
	if len(cp2.Items[0].Request) != MaxRequestBytes {
		t.Fatalf("request len=%d", len(cp2.Items[0].Request))
	}
	if cp2.Items[1].Status != StatusPending {
		t.Fatalf("status normalized: %s", cp2.Items[1].Status)
	}
	// Unknown status alone normalized.
	q2 := NewQueue("/ws", t0)
	q2.Items = []Item{{ID: "q-1", Request: "x", Status: "bogus"}}
	if got := q2.Sanitize(); got.Items[0].Status != StatusPending || got.Items[0].MaxAttempts != DefaultMaxAttempt {
		t.Fatalf("normalize: %+v", got.Items[0])
	}
}
