package queue

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestRemovePendingFirstMiddleLastOnlyAndOrder(t *testing.T) {
	q, c := dispatcher(t, "/ws")
	var items []Item
	for _, req := range []string{"first", "second", "third", "fourth"} {
		items = append(items, mustEnqueue(t, q, req, at(1)))
	}
	q.Authorize(c, at(2))

	// Remove first.
	if err := q.RemovePending(items[0].ID, at(3)); err != nil {
		t.Fatalf("remove first: %v", err)
	}
	wantIDs := []string{items[1].ID, items[2].ID, items[3].ID}
	assertQueueIDs(t, q, wantIDs)
	if ok, reason := q.CanDispatch(items[1].ID, c); !ok {
		t.Fatalf("remaining authorized item lost eligibility after first removal: %q", reason)
	}

	// Remove middle and last.
	if err := q.RemovePending(items[2].ID, at(4)); err != nil {
		t.Fatalf("remove middle: %v", err)
	}
	if err := q.RemovePending(items[3].ID, at(5)); err != nil {
		t.Fatalf("remove last: %v", err)
	}
	assertQueueIDs(t, q, []string{items[1].ID})

	// Remove only remaining pending item leaves a valid empty queue.
	if err := q.RemovePending(items[1].ID, at(6)); err != nil {
		t.Fatalf("remove only: %v", err)
	}
	if len(q.Items) != 0 {
		t.Fatalf("empty queue has items: %+v", q.Items)
	}
	if cp := q.Sanitize(); cp == nil || len(cp.Items) != 0 || cp.Version != Version {
		t.Fatalf("empty queue invalid after removal: %+v", cp)
	}
}

func TestRemovePendingIdenticalContentUsesStableIdentity(t *testing.T) {
	q, _ := dispatcher(t, "/ws")
	a := mustEnqueue(t, q, "same follow-up", at(1))
	b := mustEnqueue(t, q, "same follow-up", at(2))
	c := mustEnqueue(t, q, "same follow-up", at(3))
	if a.ID == b.ID || b.ID == c.ID || a.ID == c.ID {
		t.Fatalf("identities not unique: %q %q %q", a.ID, b.ID, c.ID)
	}
	if err := q.RemovePending(b.ID, at(4)); err != nil {
		t.Fatalf("remove middle duplicate: %v", err)
	}
	assertQueueIDs(t, q, []string{a.ID, c.ID})
	if q.Items[0].Request != "same follow-up" || q.Items[1].Request != "same follow-up" {
		t.Fatalf("remaining duplicate content changed: %+v", q.Items)
	}
	// Repeated removal of the same identity is rejected and does not remove
	// another item even when content is identical.
	if err := q.RemovePending(b.ID, at(5)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("repeated remove: %v", err)
	}
	assertQueueIDs(t, q, []string{a.ID, c.ID})
}

func TestRemovePendingEligibilityRejectsExecutingAndCompleted(t *testing.T) {
	t.Run("pending and unstarted paused are removable", func(t *testing.T) {
		q, _ := dispatcher(t, "/ws")
		p := mustEnqueue(t, q, "pending", at(1))
		pu := mustEnqueue(t, q, "paused before start", at(2))
		if err := q.PauseItem(pu.ID, at(3)); err != nil {
			t.Fatal(err)
		}
		if err := q.RemovePending(p.ID, at(4)); err != nil {
			t.Fatalf("remove pending: %v", err)
		}
		if err := q.RemovePending(pu.ID, at(4)); err != nil {
			t.Fatalf("remove unstarted paused: %v", err)
		}
		if len(q.Items) != 0 {
			t.Fatalf("expected empty queue: %+v", q.Items)
		}
	})

	t.Run("running then succeeded rejected without affecting execution", func(t *testing.T) {
		q, c := dispatcher(t, "/ws")
		it := mustEnqueue(t, q, "running item", at(1))
		q.Authorize(c, at(2))
		claim, err := q.ClaimNext(at(3), c)
		if err != nil {
			t.Fatal(err)
		}
		if err := q.RemovePending(it.ID, at(4)); !errors.Is(err, ErrItemRunning) {
			t.Fatalf("remove running: %v", err)
		}
		if q.ItemStatus(it.ID) != StatusRunning || q.ActiveItemID != it.ID || q.ActiveRunID != claim.RunID {
			t.Fatalf("running removal rejection disturbed execution: %+v", q)
		}
		if err := q.Complete(it.ID, claim.RunID, Result{Outcome: "done"}, at(5)); err != nil {
			t.Fatalf("execution after rejected removal failed: %v", err)
		}
		if err := q.RemovePending(it.ID, at(6)); !errors.Is(err, ErrInvalidStatus) {
			t.Fatalf("remove completed: %v", err)
		}
		if q.ItemStatus(it.ID) != StatusSucceeded {
			t.Fatalf("completed removal rejection changed history: %+v", q.Items)
		}
	})

	t.Run("started paused failed skipped cancelled rejected", func(t *testing.T) {
		cases := []struct {
			name string
			set  func(t *testing.T, q *Queue, c Consent, it Item) string
		}{
			{
				name: "paused after start",
				set: func(t *testing.T, q *Queue, c Consent, it Item) string {
					t.Helper()
					claim, err := q.ClaimNext(at(3), c)
					if err != nil {
						t.Fatal(err)
					}
					if err := q.PauseOnCondition(it.ID, claim.RunID, "review", Result{}, at(4)); err != nil {
						t.Fatal(err)
					}
					return it.ID
				},
			},
			{
				name: "failed",
				set: func(t *testing.T, q *Queue, c Consent, it Item) string {
					t.Helper()
					claim, err := q.ClaimNext(at(3), c)
					if err != nil {
						t.Fatal(err)
					}
					if err := q.Fail(it.ID, claim.RunID, Result{Error: "boom"}, at(4)); err != nil {
						t.Fatal(err)
					}
					return it.ID
				},
			},
			{
				name: "skipped",
				set: func(t *testing.T, q *Queue, c Consent, it Item) string {
					t.Helper()
					if err := q.SkipItem(it.ID, "not needed", at(3)); err != nil {
						t.Fatal(err)
					}
					return it.ID
				},
			},
			{
				name: "cancelled",
				set: func(t *testing.T, q *Queue, c Consent, it Item) string {
					t.Helper()
					if err := q.Cancel(CancelItem, it.ID, at(3)); err != nil {
						t.Fatal(err)
					}
					return it.ID
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				q, c := dispatcher(t, "/ws")
				it := mustEnqueue(t, q, "item", at(1))
				q.Authorize(c, at(2))
				id := tc.set(t, q, c, it)
				before := q.ItemStatus(id)
				if err := q.RemovePending(id, at(5)); !errors.Is(err, ErrInvalidStatus) {
					t.Fatalf("remove %s: %v", tc.name, err)
				}
				if q.ItemStatus(id) != before {
					t.Fatalf("%s item changed after rejected removal: %s -> %s", tc.name, before, q.ItemStatus(id))
				}
				if err := q.RemovePending(id, at(6)); !errors.Is(err, ErrInvalidStatus) {
					t.Fatalf("repeated remove %s: %v", tc.name, err)
				}
			})
		}
	})
}

func TestRemovePendingPreservesRemainingAuthorizedOrder(t *testing.T) {
	q, c := dispatcher(t, "/ws")
	a := mustEnqueue(t, q, "a", at(1))
	b := mustEnqueue(t, q, "b", at(2))
	cc := mustEnqueue(t, q, "c", at(3))
	q.Authorize(c, at(4))
	if err := q.RemovePending(b.ID, at(5)); err != nil {
		t.Fatalf("remove middle: %v", err)
	}
	for _, id := range []string{a.ID, cc.ID} {
		if ok, reason := q.CanDispatch(id, c); !ok {
			t.Fatalf("remaining item %s not dispatchable: %q", id, reason)
		}
	}
	if _, it := q.Find(b.ID); it != nil {
		t.Fatal("removed item still resolvable")
	}
	if q.authorized(b.ID) {
		t.Fatal("removed item still referenced in authorized batch")
	}
	if _, ok := q.Authorization.ItemHashes[b.ID]; ok {
		t.Fatal("removed item hash still referenced in authorized batch")
	}
	claim, err := q.ClaimNext(at(6), c)
	if err != nil || claim.ItemID != a.ID {
		t.Fatalf("claim after removal = %+v %v, want first remaining", claim, err)
	}
	if err := q.Complete(a.ID, claim.RunID, Result{Outcome: "ok"}, at(7)); err != nil {
		t.Fatal(err)
	}
	claim, err = q.ClaimNext(at(8), c)
	if err != nil || claim.ItemID != cc.ID {
		t.Fatalf("second claim after removal = %+v %v, want last remaining", claim, err)
	}
}

func TestStoreRemovePendingPersistenceAndRepeatedRemoval(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	ws := "/tmp/remove-persist"
	c := baseConsent(ws)
	a, err := store.Enqueue(ws, "first", at(1))
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.Enqueue(ws, "middle", at(1))
	if err != nil {
		t.Fatal(err)
	}
	cc, err := store.Enqueue(ws, "last", at(1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(ws, func(q *Queue) error {
		q.Authorize(c, at(2))
		q.SetArmed(true, at(2))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.RemovePending(ws, b.ID, at(3)); err != nil {
		t.Fatalf("store remove pending: %v", err)
	}
	// A fresh Store instance restores the persisted state without resurrection.
	reopened := NewStore(dir)
	loaded, err := reopened.Load(ws, at(4))
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Items) != 2 || loaded.Items[0].ID != a.ID || loaded.Items[1].ID != cc.ID {
		t.Fatalf("persisted removal wrong order/contents: %+v", loaded.Items)
	}
	if ok, reason := loaded.CanDispatch(a.ID, c); !ok {
		t.Fatalf("persisted removal broke remaining authorization: %q", reason)
	}
	if err := reopened.RemovePending(ws, b.ID, at(5)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("repeated store removal: %v", err)
	}
	loaded, err = reopened.Load(ws, at(6))
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Items) != 2 || loaded.Items[0].ID != a.ID || loaded.Items[1].ID != cc.ID {
		t.Fatalf("repeated removal mutated queue: %+v", loaded.Items)
	}
	if err := reopened.RemovePending(ws, "missing", at(7)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing removal: %v", err)
	}
}

func TestStoreRemovePendingRacesWithClaimNext(t *testing.T) {
	store := NewStore(t.TempDir())
	for i := 0; i < 30; i++ {
		ws := fmt.Sprintf("/tmp/remove-race-%d", i)
		c := baseConsent(ws)
		a, err := store.Enqueue(ws, "same content", at(1))
		if err != nil {
			t.Fatal(err)
		}
		b, err := store.Enqueue(ws, "same content", at(1))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Authorize(ws, c, at(2)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Update(ws, func(q *Queue) error {
			q.SetArmed(true, at(2))
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		var remErr, claimErr error
		var claim Claim
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			remErr = store.RemovePending(ws, a.ID, at(3))
		}()
		go func() {
			defer wg.Done()
			<-start
			claim, claimErr = store.ClaimNext(ws, at(3), c)
		}()
		close(start)
		wg.Wait()

		loaded, err := store.Load(ws, at(4))
		if err != nil {
			t.Fatal(err)
		}
		_, aPresent := loaded.Item(a.ID)
		if remErr == nil {
			// Removal won: a must be gone and cannot also have been claimed.
			if aPresent {
				t.Fatalf("iter %d: removal succeeded but a remains: %+v", i, loaded.Items)
			}
			if claimErr != nil || claim.ItemID != b.ID {
				t.Fatalf("iter %d: removal won but claim = %+v %v", i, claim, claimErr)
			}
		} else {
			// Claim won: a remains running and removal was rejected safely.
			if !errors.Is(remErr, ErrItemRunning) {
				t.Fatalf("iter %d: removal error after claim = %v", i, remErr)
			}
			if claimErr != nil || claim.ItemID != a.ID {
				t.Fatalf("iter %d: claim lost without removal: %+v %v", i, claim, claimErr)
			}
			if !aPresent || loaded.ItemStatus(a.ID) != StatusRunning {
				t.Fatalf("iter %d: claimed item missing/not running after rejected removal: %+v", i, loaded.Items)
			}
		}
	}
}

func assertQueueIDs(t *testing.T, q *Queue, want []string) {
	t.Helper()
	got := make([]string, len(q.Items))
	for i, it := range q.Items {
		got[i] = it.ID
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("queue order = %v, want %v", got, want)
	}
}
