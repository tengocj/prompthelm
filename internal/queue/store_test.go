package queue

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStorePersistencePermissionsAndRedaction(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	ws := "/tmp/project"
	q, err := s.Update(ws, func(q *Queue) error {
		q.SetArmed(true, t0)
		_, err := q.Enqueue("follow up with sk-secret123456789", at(1))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	item := q.Items[0]
	if strings.Contains(item.Request, "sk-secret") {
		t.Fatalf("request not redacted: %q", item.Request)
	}
	if _, err := s.Update(ws, func(q *Queue) error {
		q.Authorize(baseConsent(ws), at(2))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	claim, err := s.ClaimNext(ws, at(3), baseConsent(ws))
	if err != nil || claim.ItemID != item.ID {
		t.Fatalf("claim: %+v %v", claim, err)
	}
	if err := s.Complete(ws, claim.ItemID, claim.RunID, Result{
		Outcome:      "done with token ghp_abcdefghijklmnopqrstuvwxyz012345",
		Summary:      "summary password=hunter2secret",
		Error:        "err sk-ant-abcdefghijklmno",
		TestsSummary: "tests: 2 passed\x1b[31m",
		GitSummary:   "commit abc123",
		TokenSummary: "tokens 42",
		PromptHash:   "ph-1",
	}, at(4)); err != nil {
		t.Fatal(err)
	}
	// Restrictive permissions on queue file and directory, no temp files.
	path := s.QueueFile(ws)
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("queue file mode: %v %v", fi, err)
	}
	di, err := os.Stat(filepath.Dir(path))
	if err != nil || di.Mode().Perm() != 0o700 {
		t.Fatalf("queue dir mode: %v %v", di, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("unexpected files (lock/temp left behind): %v", entries)
	}
	if _, err := os.Stat(s.LockFile(ws)); !os.IsNotExist(err) {
		t.Fatalf("lock file left behind: %v", err)
	}
	// Reload sanitizes and redacts at the display boundary too.
	loaded, err := s.Load(ws, at(5))
	if err != nil {
		t.Fatal(err)
	}
	it := loaded.Items[0]
	if it.Status != StatusSucceeded || loaded.Armed != true {
		t.Fatalf("loaded state: %+v %+v", it, loaded)
	}
	if strings.Contains(it.Outcome, "ghp_") || strings.Contains(it.Summary, "hunter2") || strings.Contains(it.Error, "sk-ant") {
		t.Fatalf("loaded secrets not redacted: %q %q %q", it.Outcome, it.Summary, it.Error)
	}
	if strings.Contains(it.TestsSummary, "\x1b") {
		t.Fatalf("loaded control chars: %q", it.TestsSummary)
	}
	if it.TestsSummary != "tests: 2 passed" || it.GitSummary != "commit abc123" || it.TokenSummary != "tokens 42" || it.PromptHash != "ph-1" {
		t.Fatalf("summary fields lost: %+v", it)
	}
	// Missing workspace yields a fresh unarmed queue.
	fresh, err := s.Load("/tmp/other", at(6))
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Armed || fresh.Paused || len(fresh.Items) != 0 || fresh.Workspace != "/tmp/other" {
		t.Fatalf("fresh queue: %+v", fresh)
	}
	// Save sanitizes too.
	bad := NewQueue("/tmp/bad", t0)
	bad.Items = []Item{{ID: "q-1", Request: "x sk-secret123456789", Status: StatusPending, Attempts: 99, MaxAttempts: 99}}
	if err := s.Save(bad); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load("/tmp/bad", at(7))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.Items[0].Request, "sk-secret") || got.Items[0].Attempts != MaxAttemptsLimit {
		t.Fatalf("save not sanitized: %+v", got.Items[0])
	}
	// Round-trip preserves authorized state so dispatch still works after load.
	s2 := NewStore(t.TempDir())
	if err := s2.Save(q2Authorized(t)); err != nil {
		t.Fatal(err)
	}
}

func q2Authorized(t *testing.T) *Queue {
	t.Helper()
	ws := "/tmp/roundtrip"
	q, c := dispatcher(t, ws)
	mustEnqueue(t, q, "one", at(1))
	q.Authorize(c, at(2))
	return q
}

func TestStoreRoundTripAuthorizationStable(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	ws := "/tmp/roundtrip"
	q, c := dispatcher(t, ws)
	mustEnqueue(t, q, "one", at(1))
	mustEnqueue(t, q, "two", at(2))
	q.Authorize(c, at(3))
	if err := s.Save(q); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.Load(ws, at(4))
	if err != nil {
		t.Fatal(err)
	}
	if ok, reason := loaded.CanDispatch(loaded.Items[0].ID, c); !ok {
		t.Fatalf("authorization lost across persistence: %q", reason)
	}
	if loaded.Authorization.AuthorizedFingerprint != q.Authorization.AuthorizedFingerprint {
		t.Fatal("authorized fingerprint changed across sanitize/load")
	}
	claim, err := s.ClaimNext(ws, at(5), c)
	if err != nil || claim.ItemID != loaded.Items[0].ID {
		t.Fatalf("claim after load: %+v %v", claim, err)
	}
}

func TestStoreLoadValidationCapsAndErrors(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	ws := "/tmp/validate"
	path := s.QueueFile(ws)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(ws, t0); !errors.Is(err, ErrCorruptQueue) {
		t.Fatalf("corrupt: %v", err)
	}
	// Oversized file rejected.
	if err := os.WriteFile(path, make([]byte, MaxFileBytes+10), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(ws, t0); !errors.Is(err, ErrQueueTooLarge) {
		t.Fatalf("oversize: %v", err)
	}
	// Load caps items, attempts and redacts raw on-disk content.
	raw := `{"version":1,"workspace":"/tmp/validate","armed":true,"max_items":2,"items":[
		{"id":"q-1","request":"a sk-secret123456789","status":"pending","max_attempts":99,"attempts":99},
		{"id":"q-2","request":"b","status":"bogus"},
		{"id":"q-3","request":"c","status":"pending"}]}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	q, err := s.Load(ws, t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Items) != 2 {
		t.Fatalf("items not capped: %d", len(q.Items))
	}
	if strings.Contains(q.Items[0].Request, "sk-secret") {
		t.Fatalf("raw secret not redacted: %q", q.Items[0].Request)
	}
	if q.Items[0].Attempts != MaxAttemptsLimit || q.Items[0].MaxAttempts != MaxAttemptsLimit {
		t.Fatalf("attempts not capped: %+v", q.Items[0])
	}
	if q.Items[1].Status != StatusPending || q.Items[1].MaxAttempts != DefaultMaxAttempt {
		t.Fatalf("status/default not normalized: %+v", q.Items[1])
	}
	// Store.MaxItems override caps on load.
	s.MaxItems = 1
	q, err = s.Load(ws, t0)
	if err != nil || len(q.Items) != 1 {
		t.Fatalf("Store.MaxItems cap: %d %v", len(q.Items), err)
	}
	// Store.Update enforces MaxItems on enqueue as well.
	s2 := NewStore(t.TempDir())
	s2.MaxItems = 1
	if _, err := s2.Enqueue("/tmp/max", "one", at(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Enqueue("/tmp/max", "two", at(2)); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("store max items: %v", err)
	}
	if err := s.Save(&Queue{}); err == nil {
		t.Fatal("save without workspace should fail")
	}
	if _, err := s.Update("/tmp/x", func(*Queue) error { return errors.New("nope") }); err == nil {
		t.Fatal("update fn error should surface")
	}
}

func TestWorkspaceLockContentionReleaseAndStaleRecovery(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "ws.lock")
	l1, err := AcquireWorkspaceLock(lockPath, t0, time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(lockPath)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("lock mode: %v %v", fi, err)
	}
	if _, err := AcquireWorkspaceLock(lockPath, t0, time.Minute, 20*time.Millisecond); !errors.Is(err, ErrLocked) {
		t.Fatalf("contention: %v", err)
	}
	if err := l1.Release(); err != nil {
		t.Fatal(err)
	}
	if err := l1.Release(); err != nil {
		t.Fatalf("double release: %v", err)
	}
	l2, err := AcquireWorkspaceLock(lockPath, t0, time.Minute, 0)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	// Stale lock is recovered by age; l2 is superseded and its Release must not
	// remove the new owner's file.
	l3, err := AcquireWorkspaceLock(lockPath, t0.Add(2*time.Minute), 30*time.Second, 0)
	if err != nil {
		t.Fatalf("stale recovery: %v", err)
	}
	if err := l2.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatal("old owner removed new lock")
	}
	if err := l3.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatal("lock file not removed on release")
	}
	// Corrupt/unreadable payload falls back to mtime age.
	if err := os.WriteFile(lockPath, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(lockPath, old, old); err != nil {
		t.Fatal(err)
	}
	l4, err := AcquireWorkspaceLock(lockPath, time.Now(), 30*time.Minute, 0)
	if err != nil {
		t.Fatalf("stale by mtime: %v", err)
	}
	_ = l4.Release()
}

func TestConcurrentStaleLockRecoverySingleOwner(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "ws.lock")
	const workers = 6
	for round := 0; round < 30; round++ {
		_ = os.Remove(lockPath)
		if _, err := AcquireWorkspaceLock(lockPath, t0, time.Minute, 0); err != nil {
			t.Fatalf("seed stale lock: %v", err)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		errs := make(chan error, workers)
		overlaps := make(chan string, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				l, err := AcquireWorkspaceLock(lockPath, t0.Add(2*time.Minute), 30*time.Second, 2*time.Second)
				if err != nil {
					errs <- err
					return
				}
				check := func() bool {
					data, rerr := os.ReadFile(lockPath)
					if rerr != nil {
						return false
					}
					var rec lockRecord
					return json.Unmarshal(data, &rec) == nil && rec.Token == l.Token
				}
				if !check() {
					overlaps <- "lock file not owned by acquirer"
				}
				time.Sleep(3 * time.Millisecond)
				if !check() {
					overlaps <- "lock stolen while held"
				}
				if err := l.Release(); err != nil {
					errs <- err
				}
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		close(overlaps)
		for err := range errs {
			t.Fatalf("round %d acquire: %v", round, err)
		}
		for msg := range overlaps {
			t.Fatalf("round %d concurrent stale recovery: %s", round, msg)
		}
	}
}

func TestStoreUpdatePinsLockedWorkspace(t *testing.T) {
	s := NewStore(t.TempDir())
	ws := "/tmp/pinned-workspace"
	other := "/tmp/other-workspace"
	q, err := s.Update(ws, func(q *Queue) error {
		q.Workspace = other
		_, err := q.Enqueue("pinned request", at(1))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if q.Workspace != ws {
		t.Fatalf("returned workspace=%q want %q", q.Workspace, ws)
	}
	if _, err := os.Stat(s.QueueFile(ws)); err != nil {
		t.Fatalf("locked workspace file missing: %v", err)
	}
	if _, err := os.Stat(s.QueueFile(other)); !os.IsNotExist(err) {
		t.Fatalf("callback-mutated workspace file was written: %v", err)
	}
	loaded, err := s.Load(ws, at(2))
	if err != nil || len(loaded.Items) != 1 || loaded.Workspace != ws || loaded.Items[0].Request != "pinned request" {
		t.Fatalf("pinned load=%+v err=%v", loaded, err)
	}

	// A workspace longer than the sanitized payload cap still persists and
	// reloads at the locked workspace path rather than a truncated hash.
	long := "/tmp/" + strings.Repeat("x", 2000)
	if _, err := s.Update(long, func(q *Queue) error {
		_, err := q.Enqueue("long workspace request", at(3))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.QueueFile(long)); err != nil {
		t.Fatalf("long workspace file missing: %v", err)
	}
	loaded, err = s.Load(long, at(4))
	if err != nil || len(loaded.Items) != 1 || loaded.Items[0].Request != "long workspace request" {
		t.Fatalf("long workspace load=%+v err=%v", loaded, err)
	}
}

func TestStoreLockBlocksSecondInstance(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	ws := "/tmp/blocked"
	held, err := AcquireWorkspaceLock(s.LockFile(ws), time.Now(), time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	s.LockWait = 20 * time.Millisecond
	if _, err := s.Enqueue(ws, "blocked", at(1)); !errors.Is(err, ErrLocked) {
		t.Fatalf("expected locked, got %v", err)
	}
	if err := held.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Enqueue(ws, "unblocked", at(2)); err != nil {
		t.Fatalf("after release: %v", err)
	}
	// WithLock releases on fn error.
	s.LockWait = time.Second
	if err := s.WithLock(ws, func() error { return errors.New("boom") }); err == nil {
		t.Fatal("expected error")
	}
	if _, err := os.Stat(s.LockFile(ws)); !os.IsNotExist(err) {
		t.Fatal("lock leaked after fn error")
	}
	if err := s.WithLock(ws, func() error { return nil }); err != nil {
		t.Fatalf("lock leaked: %v", err)
	}
}

func TestConcurrentStoreUpdatesNoLostWrites(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	ws := "/tmp/concurrent"
	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		req := strings.Repeat("x", i+1)
		go func() {
			defer wg.Done()
			_, err := s.Enqueue(ws, req, at(1))
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("enqueue: %v", err)
		}
	}
	q, err := s.Load(ws, at(2))
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Items) != n {
		t.Fatalf("lost writes: %d/%d items", len(q.Items), n)
	}
}

func TestConcurrentClaimNextExactlyOnce(t *testing.T) {
	dir := t.TempDir()
	ws := "/tmp/claims"
	s := NewStore(dir)
	c := baseConsent(ws)
	const total = 10
	const racers = 8
	var ids []string
	for i := 0; i < total; i++ {
		it, err := s.Enqueue(ws, strings.Repeat("r", i+1), at(1))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, it.ID)
	}
	if _, err := s.Update(ws, func(q *Queue) error {
		q.SetArmed(true, at(2))
		q.Authorize(c, at(2))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stores := make([]*Store, racers)
	for i := range stores {
		stores[i] = NewStore(dir)
		stores[i].LockWait = 3 * time.Second
	}
	claimedOrder := make([]string, 0, total)
	for round := 0; round < total; round++ {
		type res struct {
			claim Claim
			err   error
		}
		out := make(chan res, racers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < racers; i++ {
			wg.Add(1)
			go func(st *Store) {
				defer wg.Done()
				<-start
				cl, err := st.ClaimNext(ws, at(3), c)
				out <- res{cl, err}
			}(stores[i])
		}
		close(start)
		wg.Wait()
		close(out)
		var winners []Claim
		for r := range out {
			if r.err == nil {
				winners = append(winners, r.claim)
				continue
			}
			if !errors.Is(r.err, ErrNoEligibleItem) {
				t.Fatalf("round %d unexpected claim error: %v", round, r.err)
			}
		}
		if len(winners) != 1 {
			t.Fatalf("round %d winners=%d, want exactly 1", round, len(winners))
		}
		w := winners[0]
		if w.ItemID != ids[round] {
			t.Fatalf("round %d claimed %s want FIFO %s", round, w.ItemID, ids[round])
		}
		claimedOrder = append(claimedOrder, w.ItemID)
		if err := stores[0].Complete(ws, w.ItemID, w.RunID, Result{Outcome: "ok"}, at(4)); err != nil {
			t.Fatalf("round %d complete: %v", round, err)
		}
	}
	q, err := s.Load(ws, at(5))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for i, it := range q.Items {
		if it.ID != ids[i] {
			t.Fatal("FIFO order changed")
		}
		if it.Status != StatusSucceeded || it.Attempts != 1 {
			t.Fatalf("item %s status=%s attempts=%d", it.ID, it.Status, it.Attempts)
		}
		seen[it.ID]++
		if it.RunID == "" {
			t.Fatal("missing run id")
		}
	}
	if len(seen) != total {
		t.Fatalf("claimed distinct=%d", len(seen))
	}
	if len(claimedOrder) != total {
		t.Fatal("claim count")
	}
}

func TestStoreReconcileStaleAndRetry(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	ws := "/tmp/reconcile"
	c := baseConsent(ws)
	q, err := s.Update(ws, func(q *Queue) error {
		q.SetArmed(true, at(1))
		if _, err := q.Enqueue("a", at(1)); err != nil {
			return err
		}
		if _, err := q.Enqueue("b", at(1)); err != nil {
			return err
		}
		q.Authorize(c, at(2))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := s.ClaimNext(ws, at(3), c)
	if err != nil {
		t.Fatal(err)
	}
	// Simulated crash: a new Store instance reconciles.
	s2 := NewStore(dir)
	ids, err := s2.Reconcile(ws, at(4))
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != claim.ItemID {
		t.Fatalf("reconcile ids: %v", ids)
	}
	loaded, err := s2.Load(ws, at(5))
	if err != nil {
		t.Fatal(err)
	}
	it := loaded.Items[0]
	if it.Status != StatusPaused || !it.NeedsReview || it.NeedsReviewReason == "" || it.Attempts != 1 {
		t.Fatalf("reconciled item: %+v", it)
	}
	if loaded.Armed != true || loaded.ActiveItemID != "" {
		t.Fatalf("queue after reconcile: %+v", loaded)
	}
	// No blind rerun.
	if ok, _ := loaded.CanDispatch(it.ID, c); ok {
		t.Fatal("reconciled item dispatchable before resume")
	}
	// Stale completion recorded and persisted.
	if err := s2.Complete(ws, it.ID, claim.RunID, Result{Outcome: "late"}, at(6)); !errors.Is(err, ErrStaleCompletion) {
		t.Fatalf("stale complete: %v", err)
	}
	loaded, _ = s2.Load(ws, at(7))
	if len(loaded.Stale) != 1 || loaded.Stale[0].ItemID != it.ID {
		t.Fatalf("stale notice not persisted: %+v", loaded.Stale)
	}
	if loaded.ItemStatus(it.ID) != StatusPaused {
		t.Fatal("stale completion changed reconciled item")
	}
	// Resume via Update, claim again, fail, retry bounded.
	if _, err := s2.Update(ws, func(q *Queue) error {
		if err := q.ResumeItem(it.ID, at(8)); err != nil {
			return err
		}
		return q.SetMaxAttempts(it.ID, 2, at(8))
	}); err != nil {
		t.Fatal(err)
	}
	claim2, err := s2.ClaimNext(ws, at(9), c)
	if err != nil || claim2.ItemID != it.ID || claim2.Attempt != 2 {
		t.Fatalf("reclaim: %+v %v", claim2, err)
	}
	if err := s2.Fail(ws, it.ID, claim2.RunID, Result{Error: "bad"}, at(10)); err != nil {
		t.Fatal(err)
	}
	if err := s2.Retry(ws, it.ID, at(11)); !errors.Is(err, ErrAttemptsExhaust) {
		t.Fatalf("bounded retry: %v", err)
	}
	loaded, _ = s2.Load(ws, at(12))
	if loaded.ItemStatus(it.ID) != StatusFailed || loaded.Items[0].Attempts != 2 {
		t.Fatalf("failed item: %+v", loaded.Items[0])
	}
	// Second item is still authorized and runnable after all this.
	claimB, err := s2.ClaimNext(ws, at(13), c)
	if err != nil || claimB.ItemID != q.Items[1].ID {
		t.Fatalf("claim b: %+v %v", claimB, err)
	}
	if err := s2.Disarm(ws, at(14)); err != nil {
		t.Fatal(err)
	}
	loaded, _ = s2.Load(ws, at(15))
	if loaded.Armed {
		t.Fatal("disarm not persisted")
	}
}

func TestWorkspaceHashStableAndDistinct(t *testing.T) {
	a := WorkspaceHash("/tmp/a")
	b := WorkspaceHash("/tmp/a/")
	if a != b {
		t.Fatalf("trailing slash changed hash: %s %s", a, b)
	}
	if a == WorkspaceHash("/tmp/b") {
		t.Fatal("distinct workspaces collided")
	}
	if WorkspaceHash("") == "" {
		t.Fatal("empty hash")
	}
	if len(a) != 32 {
		t.Fatalf("hash len=%d", len(a))
	}
}
