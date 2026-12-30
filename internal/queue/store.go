package queue

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/prompthelm/prompthelm/internal/storage"
)

// Default lock timings.
const (
	DefaultLockStale = 30 * time.Second
	DefaultLockWait  = 2 * time.Second
	lockPollInterval = 5 * time.Millisecond
)

// WorkspaceHash returns the stable file key for a workspace path.
func WorkspaceHash(workspace string) string {
	w := strings.TrimSpace(workspace)
	if w == "" {
		w = "default"
	}
	if abs, err := filepath.Abs(w); err == nil {
		w = abs
	}
	w = filepath.Clean(w)
	sum := sha256.Sum256([]byte(w))
	return hex.EncodeToString(sum[:16])
}

type lockRecord struct {
	PID   int       `json:"pid"`
	Token string    `json:"token"`
	Time  time.Time `json:"time"`
}

// FileLock is an exclusive lock file created with O_EXCL. Release removes the
// lock only if it still holds this owner's token.
type FileLock struct {
	Path  string
	Token string
	Since time.Time

	mu       sync.Mutex
	released bool
}

// AcquireWorkspaceLock atomically creates lockPath (0600, parent 0700). If the
// existing lock is older than staleAfter it is recovered. It retries until
// wait elapses, then returns ErrLocked.
func AcquireWorkspaceLock(lockPath string, now time.Time, staleAfter, wait time.Duration) (*FileLock, error) {
	if strings.TrimSpace(lockPath) == "" {
		return nil, errors.New("queue: empty lock path")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if staleAfter <= 0 {
		staleAfter = DefaultLockStale
	}
	if wait < 0 {
		wait = 0
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, err
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	token := hex.EncodeToString(b)
	payload, _ := json.Marshal(lockRecord{PID: os.Getpid(), Token: token, Time: now})
	deadline := time.Now().Add(wait)
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, werr := f.Write(payload)
			cerr := f.Close()
			if werr != nil || cerr != nil {
				_ = os.Remove(lockPath)
				if werr != nil {
					return nil, werr
				}
				return nil, cerr
			}
			return &FileLock{Path: lockPath, Token: token, Since: now}, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		if stale, ok := staleLock(lockPath, now, staleAfter); ok && stale {
			if recoverStaleLock(lockPath, now, staleAfter) {
				continue
			}
			if time.Now().After(deadline) {
				return nil, fmt.Errorf("%w: %s", ErrLocked, lockPath)
			}
			time.Sleep(lockPollInterval)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%w: %s", ErrLocked, lockPath)
		}
		time.Sleep(lockPollInterval)
	}
}

// recoverStaleLock removes a stale lock while holding a short-lived recovery
// guard file created with O_EXCL, then re-checks staleness under that guard.
// This prevents two contenders that both observed the old stale lock from
// removing one another's freshly created lock.
func recoverStaleLock(lockPath string, now time.Time, staleAfter time.Duration) bool {
	guardPath := lockPath + ".recover"
	f, err := os.OpenFile(guardPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if os.IsExist(err) {
			if fi, serr := os.Stat(guardPath); serr == nil && time.Since(fi.ModTime()) > staleAfter {
				// The recovery holder crashed; clear its orphaned guard.
				_ = os.Remove(guardPath)
			}
		}
		return false
	}
	_ = f.Close()
	defer func() { _ = os.Remove(guardPath) }()
	if stale, ok := staleLock(lockPath, now, staleAfter); ok && stale {
		_ = os.Remove(lockPath)
		return true
	}
	return false
}

// staleLock reports whether the lock is older than staleAfter. When age cannot
// be determined from the payload, file modification time is used.
func staleLock(lockPath string, now time.Time, staleAfter time.Duration) (stale bool, exists bool) {
	fi, err := os.Stat(lockPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, false
		}
		return false, false
	}
	created := fi.ModTime()
	if data, err := os.ReadFile(lockPath); err == nil {
		var rec lockRecord
		if json.Unmarshal(data, &rec) == nil && !rec.Time.IsZero() {
			created = rec.Time
		}
	}
	ref := now
	if ref.IsZero() {
		ref = time.Now()
	}
	return ref.Sub(created) > staleAfter, true
}

// Release removes the lock file if still owned by this lock.
func (l *FileLock) Release() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released {
		return nil
	}
	l.released = true
	data, err := os.ReadFile(l.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var rec lockRecord
	if json.Unmarshal(data, &rec) == nil && rec.Token != l.Token {
		// Another owner recovered the stale lock; leave it alone.
		return nil
	}
	if err := os.Remove(l.Path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Store persists one Queue per workspace under DataDir/queues.
type Store struct {
	DataDir   string
	MaxItems  int
	LockStale time.Duration
	LockWait  time.Duration

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// NewStore creates a queue store rooted at dataDir.
func NewStore(dataDir string) *Store {
	return &Store{
		DataDir:   dataDir,
		LockStale: DefaultLockStale,
		LockWait:  DefaultLockWait,
		locks:     map[string]*sync.Mutex{},
	}
}

func (s *Store) effectiveMaxItems() int {
	m := s.MaxItems
	if m <= 0 {
		return DefaultMaxItems
	}
	if m > MaxItemsLimit {
		return MaxItemsLimit
	}
	return m
}

// QueueFile returns the persisted queue path for workspace.
func (s *Store) QueueFile(workspace string) string {
	return filepath.Join(s.DataDir, "queues", WorkspaceHash(workspace)+".json")
}

// LockFile returns the lock path for workspace.
func (s *Store) LockFile(workspace string) string {
	return s.QueueFile(workspace) + ".lock"
}

func (s *Store) pathMutex(path string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locks == nil {
		s.locks = map[string]*sync.Mutex{}
	}
	m := s.locks[path]
	if m == nil {
		m = &sync.Mutex{}
		s.locks[path] = m
	}
	return m
}

// WithLock runs fn while holding both the in-process mutex and the exclusive
// workspace file lock. Use it when several operations must be grouped.
func (s *Store) WithLock(workspace string, fn func() error) error {
	if strings.TrimSpace(s.DataDir) == "" {
		return errors.New("queue: empty data dir")
	}
	m := s.pathMutex(s.LockFile(workspace))
	m.Lock()
	defer m.Unlock()
	lock, err := AcquireWorkspaceLock(s.LockFile(workspace), time.Now().UTC(), s.lockStale(), s.lockWait())
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	return fn()
}

func (s *Store) lockStale() time.Duration {
	if s.LockStale > 0 {
		return s.LockStale
	}
	return DefaultLockStale
}

func (s *Store) lockWait() time.Duration {
	if s.LockWait > 0 {
		return s.LockWait
	}
	return DefaultLockWait
}

// Load reads and sanitizes the queue for workspace. A missing queue yields a
// new unarmed queue. Running items are not reconciled automatically; call
// Reconcile explicitly.
func (s *Store) Load(workspace string, now time.Time) (*Queue, error) {
	return s.loadFile(s.QueueFile(workspace), workspace, now)
}

func (s *Store) loadFile(path, workspace string, now time.Time) (*Queue, error) {
	fi, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return NewQueue(workspace, now), nil
		}
		return nil, err
	}
	if fi.Size() > MaxFileBytes {
		return nil, wrap(ErrQueueTooLarge, "%d bytes exceeds %d", fi.Size(), MaxFileBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return NewQueue(workspace, now), nil
		}
		return nil, err
	}
	if len(data) > MaxFileBytes {
		return nil, wrap(ErrQueueTooLarge, "%d bytes exceeds %d", len(data), MaxFileBytes)
	}
	var q Queue
	if err := json.Unmarshal(data, &q); err != nil {
		return nil, wrap(ErrCorruptQueue, "%v", err)
	}
	if q.Version == 0 {
		q.Version = Version
	}
	if strings.TrimSpace(q.Workspace) == "" {
		q.Workspace = workspace
	}
	if q.CreatedAt.IsZero() {
		q.CreatedAt = now
	}
	if q.UpdatedAt.IsZero() {
		q.UpdatedAt = q.CreatedAt
	}
	if q.Items == nil {
		q.Items = []Item{}
	}
	if s.MaxItems > 0 {
		q.MaxItems = s.effectiveMaxItems()
	}
	return q.Sanitize(), nil
}

// Save sanitizes q and atomically persists it with 0600 permissions while
// holding the workspace lock.
func (s *Store) Save(q *Queue) error {
	if q == nil || strings.TrimSpace(q.Workspace) == "" {
		return errors.New("queue: workspace is required")
	}
	workspace := q.Workspace
	return s.WithLock(workspace, func() error {
		return s.saveLocked(q, workspace)
	})
}

// saveLocked persists q to the queue file for the locked workspace. The write
// path is derived from workspace rather than the sanitized payload so a long
// path or a callback-mutated Workspace field cannot redirect the write.
func (s *Store) saveLocked(q *Queue, workspace string) error {
	cp := q.Sanitize()
	if cp == nil {
		return errors.New("queue: nil state")
	}
	if s.MaxItems > 0 {
		cp.MaxItems = s.effectiveMaxItems()
	}
	if len(cp.Items) > cp.effectiveMaxItems() {
		cp.Items = cp.Items[:cp.effectiveMaxItems()]
	}
	data, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if len(data) > MaxFileBytes {
		return wrap(ErrQueueTooLarge, "%d bytes exceeds %d", len(data), MaxFileBytes)
	}
	if err := os.MkdirAll(filepath.Join(s.DataDir, "queues"), 0o700); err != nil {
		return err
	}
	return storage.AtomicWriteFile(s.QueueFile(workspace), data, 0o600)
}

// Update loads the queue under the workspace lock, applies fn, sanitizes and
// atomically persists the result. If fn returns an error nothing is written.
// The returned queue is the persisted state.
func (s *Store) Update(workspace string, fn func(*Queue) error) (*Queue, error) {
	if strings.TrimSpace(workspace) == "" {
		return nil, errors.New("queue: workspace is required")
	}
	var out *Queue
	err := s.WithLock(workspace, func() error {
		q, err := s.loadFile(s.QueueFile(workspace), workspace, time.Now().UTC())
		if err != nil {
			return err
		}
		// Pin the locked workspace so callbacks cannot redirect the save to a
		// different queue file or persist another workspace's identity.
		q.Workspace = workspace
		if s.MaxItems > 0 {
			q.MaxItems = s.effectiveMaxItems()
		}
		if err := fn(q); err != nil {
			return err
		}
		q.Workspace = workspace
		if err := s.saveLocked(q, workspace); err != nil {
			return err
		}
		out = q.Sanitize()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Enqueue atomically appends a request.
func (s *Store) Enqueue(workspace, request string, now time.Time) (Item, error) {
	var item Item
	_, err := s.Update(workspace, func(q *Queue) error {
		it, err := q.Enqueue(request, now)
		if err != nil {
			return err
		}
		item = it
		return nil
	})
	return item, err
}

// Authorize atomically binds the current pending/paused batch under consent.
func (s *Store) Authorize(workspace string, consent Consent, now time.Time) (Consent, error) {
	var snap Consent
	_, err := s.Update(workspace, func(q *Queue) error {
		snap = q.Authorize(consent, now)
		return nil
	})
	return snap, err
}

// ClaimNext atomically claims and persists the next eligible item before any
// side effects. Concurrent callers see serialized state and never claim the
// same item twice.
func (s *Store) ClaimNext(workspace string, now time.Time, consent Consent) (Claim, error) {
	var claim Claim
	_, err := s.Update(workspace, func(q *Queue) error {
		c, err := q.ClaimNext(now, consent)
		if err != nil {
			return err
		}
		claim = c
		return nil
	})
	if err != nil {
		return Claim{}, err
	}
	return claim, nil
}

// Complete atomically records success. Stale completions are ignored, recorded
// in Queue.Stale, persisted, and reported as ErrStaleCompletion.
func (s *Store) Complete(workspace, itemID, runID string, result Result, now time.Time) error {
	var stale error
	_, err := s.Update(workspace, func(q *Queue) error {
		if err := q.Complete(itemID, runID, result, now); err != nil {
			if errors.Is(err, ErrStaleCompletion) {
				stale = err
				return nil
			}
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	return stale
}

// Fail atomically records failure.
func (s *Store) Fail(workspace, itemID, runID string, result Result, now time.Time) error {
	var stale error
	_, err := s.Update(workspace, func(q *Queue) error {
		if err := q.Fail(itemID, runID, result, now); err != nil {
			if errors.Is(err, ErrStaleCompletion) {
				stale = err
				return nil
			}
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	return stale
}

// PauseOnCondition atomically pauses a running item for review.
func (s *Store) PauseOnCondition(workspace, itemID, runID, reason string, result Result, now time.Time) error {
	var stale error
	_, err := s.Update(workspace, func(q *Queue) error {
		if err := q.PauseOnCondition(itemID, runID, reason, result, now); err != nil {
			if errors.Is(err, ErrStaleCompletion) {
				stale = err
				return nil
			}
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	return stale
}

// Reconcile atomically marks interrupted running items paused/needs-review and
// returns their IDs.
func (s *Store) Reconcile(workspace string, now time.Time) ([]string, error) {
	var ids []string
	_, err := s.Update(workspace, func(q *Queue) error {
		ids = q.Reconcile(now)
		return nil
	})
	return ids, err
}

// RemovePending atomically removes one unstarted pending item by stable ID.
// Serialization with ClaimNext under the workspace lock ensures an item cannot
// be both successfully removed and claimed for execution.
func (s *Store) RemovePending(workspace, itemID string, now time.Time) error {
	_, err := s.Update(workspace, func(q *Queue) error {
		return q.RemovePending(itemID, now)
	})
	return err
}

// Retry atomically moves a failed item back to pending when attempts remain.
func (s *Store) Retry(workspace, itemID string, now time.Time) error {
	_, err := s.Update(workspace, func(q *Queue) error {
		return q.Retry(itemID, now)
	})
	return err
}

// Disarm atomically disarms the queue.
func (s *Store) Disarm(workspace string, now time.Time) error {
	_, err := s.Update(workspace, func(q *Queue) error {
		q.Disarm(now)
		return nil
	})
	return err
}
