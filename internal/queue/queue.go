package queue

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/prompthelm/prompthelm/internal/redact"
)

// NewQueue creates an empty, unarmed queue for workspace.
func NewQueue(workspace string, now time.Time) *Queue {
	return &Queue{
		Version:   Version,
		Workspace: redact.SanitizeLine(workspace),
		CreatedAt: now,
		UpdatedAt: now,
		MaxItems:  DefaultMaxItems,
		Items:     []Item{},
	}
}

// Clone returns a deep copy safe for callers to retain.
func (q *Queue) Clone() *Queue {
	if q == nil {
		return nil
	}
	cp := *q
	cp.Items = append([]Item(nil), q.Items...)
	cp.Stale = append([]StaleNotice(nil), q.Stale...)
	cp.Authorization.AuthorizedIDs = append([]string(nil), q.Authorization.AuthorizedIDs...)
	if q.Authorization.ItemHashes != nil {
		cp.Authorization.ItemHashes = make(map[string]string, len(q.Authorization.ItemHashes))
		for k, v := range q.Authorization.ItemHashes {
			cp.Authorization.ItemHashes[k] = v
		}
	}
	cp.Authorization.Consent.Pending = append([]PendingRequest(nil), q.Authorization.Consent.Pending...)
	cp.LastConsent.Pending = append([]PendingRequest(nil), q.LastConsent.Pending...)
	return &cp
}

func (q *Queue) effectiveMaxItems() int {
	m := q.MaxItems
	if m <= 0 {
		m = DefaultMaxItems
	}
	if m > MaxItemsLimit {
		m = MaxItemsLimit
	}
	return m
}

// SetMaxItems changes the bounded retention limit (default 50, max 200).
func (q *Queue) SetMaxItems(max int, now time.Time) error {
	if max <= 0 || max > MaxItemsLimit {
		return wrap(ErrInvalidMaxItems, "must be 1..%d", MaxItemsLimit)
	}
	if len(q.Items) > max {
		return wrap(ErrQueueFull, "%d items exceed max %d", len(q.Items), max)
	}
	q.MaxItems = max
	q.touch(now)
	return nil
}

func (q *Queue) touch(now time.Time) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	q.UpdatedAt = now
}

// Find returns the item index and pointer for id, or -1, nil.
func (q *Queue) Find(id string) (int, *Item) {
	for i := range q.Items {
		if q.Items[i].ID == id {
			return i, &q.Items[i]
		}
	}
	return -1, nil
}

// Item returns a copy of the item with id.
func (q *Queue) Item(id string) (Item, bool) {
	_, it := q.Find(id)
	if it == nil {
		return Item{}, false
	}
	return *it, true
}

// ItemStatus returns the status of id, or "" when missing.
func (q *Queue) ItemStatus(id string) Status {
	_, it := q.Find(id)
	if it == nil {
		return ""
	}
	return it.Status
}

func cleanRequest(request string) (string, error) {
	cleaned := strings.TrimSpace(redact.Clean(request))
	if cleaned == "" {
		return "", ErrEmptyRequest
	}
	if len(cleaned) > MaxRequestBytes {
		return "", wrap(ErrRequestTooLarge, "%d bytes exceeds %d", len(cleaned), MaxRequestBytes)
	}
	return cleaned, nil
}

func cleanBounded(s string, maxBytes int) string {
	if maxBytes > 0 && len(s) > maxBytes {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return redact.Clean(s)
}

func cleanLineBounded(s string, maxBytes int) string {
	s = redact.SanitizeLine(s)
	if maxBytes > 0 && len(s) > maxBytes {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return redact.SanitizeLine(s)
}

func (q *Queue) newID(now time.Time) string {
	base := now
	if base.IsZero() {
		base = time.Now().UTC()
	}
	for {
		q.NextSeq++
		id := fmt.Sprintf("q-%s-%04d", base.UTC().Format("20060102-150405"), q.NextSeq)
		if _, it := q.Find(id); it == nil {
			return id
		}
	}
}

// Enqueue appends a sanitized request preserving FIFO order. It rejects empty
// or oversized requests and queues already at MaxItems.
func (q *Queue) Enqueue(request string, now time.Time) (Item, error) {
	cleaned, err := cleanRequest(request)
	if err != nil {
		return Item{}, err
	}
	if len(q.Items) >= q.effectiveMaxItems() {
		return Item{}, wrap(ErrQueueFull, "max %d reached", q.effectiveMaxItems())
	}
	if q.NextSeq < int64(len(q.Items)) {
		q.NextSeq = int64(len(q.Items))
	}
	it := Item{
		ID:          q.newID(now),
		Request:     cleaned,
		RequestHash: RequestHash(cleaned),
		Status:      StatusPending,
		CreatedAt:   now,
		UpdatedAt:   now,
		MaxAttempts: DefaultMaxAttempt,
	}
	q.Items = append(q.Items, it)
	q.touch(now)
	return it, nil
}

// Edit replaces the request text. Running and succeeded/cancelled items cannot
// be edited. An edited item is no longer authorized for dispatch until the
// batch is authorized again.
func (q *Queue) Edit(id, request string, now time.Time) error {
	idx, it := q.Find(id)
	if it == nil {
		return wrap(ErrNotFound, "%s", id)
	}
	switch it.Status {
	case StatusPending, StatusPaused, StatusFailed, StatusSkipped:
	default:
		return wrap(ErrInvalidStatus, "cannot edit %s item", it.Status)
	}
	cleaned, err := cleanRequest(request)
	if err != nil {
		return err
	}
	it.Request = cleaned
	it.RequestHash = RequestHash(cleaned)
	it.AuthorizedAt = time.Time{}
	it.ConsentHash = ""
	if it.Status == StatusFailed || it.Status == StatusSkipped {
		// Editing a failed/skipped item does not silently retry it.
		it.NeedsReview = true
		it.NeedsReviewReason = "request edited; retry explicitly"
	}
	q.Items[idx] = *it
	q.touch(now)
	return nil
}

// Move reorders id by delta (-1 up, +1 down) among all items. Reordering
// invalidates the authorized order until Authorize is called again.
func (q *Queue) Move(id string, delta int, now time.Time) error {
	idx, it := q.Find(id)
	if it == nil {
		return wrap(ErrNotFound, "%s", id)
	}
	if delta == 0 {
		return nil
	}
	dst := idx + delta
	if dst < 0 || dst >= len(q.Items) {
		return ErrMoveOutOfRange
	}
	moved := q.Items[idx]
	if delta > 0 {
		copy(q.Items[idx:dst], q.Items[idx+1:dst+1])
	} else {
		copy(q.Items[dst+1:idx+1], q.Items[dst:idx])
	}
	q.Items[dst] = moved
	q.Items[dst].UpdatedAt = now
	q.touch(now)
	return nil
}

// pruneAuthorization removes id from the authorized batch bookkeeping so a
// deleted pending item cannot remain referenced by consent checks. The stored
// consent snapshot/fingerprint are intentionally left intact: the remaining
// authorized entries keep their relative order and stay dispatchable.
func (q *Queue) pruneAuthorization(id string) {
	if len(q.Authorization.AuthorizedIDs) > 0 {
		ids := make([]string, 0, len(q.Authorization.AuthorizedIDs))
		for _, aid := range q.Authorization.AuthorizedIDs {
			if aid != id {
				ids = append(ids, aid)
			}
		}
		q.Authorization.AuthorizedIDs = ids
	}
	if q.Authorization.ItemHashes != nil {
		delete(q.Authorization.ItemHashes, id)
	}
}

// Remove deletes an item. A running item must be cancelled first so it is
// never removed without a terminal cancelled record.
func (q *Queue) Remove(id string, now time.Time) error {
	idx, it := q.Find(id)
	if it == nil {
		return wrap(ErrNotFound, "%s", id)
	}
	if it.Status == StatusRunning {
		return wrap(ErrItemRunning, "cancel before removing %s", id)
	}
	q.Items = append(q.Items[:idx], q.Items[idx+1:]...)
	q.pruneAuthorization(id)
	q.touch(now)
	return nil
}

// RemovePending deletes one queued item that has not started executing. Only
// the exact stable ID is targeted; remaining items keep their FIFO order.
// Running, terminal, and already-started paused items are rejected. Repeated
// removal returns ErrNotFound without mutating the queue.
func (q *Queue) RemovePending(id string, now time.Time) error {
	idx, it := q.Find(id)
	if it == nil {
		return wrap(ErrNotFound, "%s", id)
	}
	if it.Status == StatusRunning {
		return wrap(ErrItemRunning, "cannot remove running item %s", id)
	}
	if !it.CanRemovePending() {
		return wrap(ErrInvalidStatus, "cannot remove %s item %s (only unstarted pending items are removable)", it.Status, id)
	}
	q.Items = append(q.Items[:idx], q.Items[idx+1:]...)
	q.pruneAuthorization(id)
	q.touch(now)
	return nil
}

// PauseItem pauses a pending item. Paused items keep their queue position but
// are not dispatchable until resumed.
func (q *Queue) PauseItem(id string, now time.Time) error {
	idx, it := q.Find(id)
	if it == nil {
		return wrap(ErrNotFound, "%s", id)
	}
	if it.Status != StatusPending {
		return wrap(ErrInvalidStatus, "cannot pause %s item", it.Status)
	}
	it.Status = StatusPaused
	it.UpdatedAt = now
	it.EndedAt = time.Time{}
	q.Items[idx] = *it
	q.touch(now)
	return nil
}

// ResumeItem returns a paused item to pending and marks it reviewed. Resuming
// never grants extra attempts: an item that already consumed its bounded
// attempt budget is rejected with ErrAttemptsExhaust so it cannot be resumed
// into a permanently undispatched pending state.
func (q *Queue) ResumeItem(id string, now time.Time) error {
	idx, it := q.Find(id)
	if it == nil {
		return wrap(ErrNotFound, "%s", id)
	}
	if it.Status != StatusPaused {
		return wrap(ErrInvalidStatus, "cannot resume %s item", it.Status)
	}
	if it.Attempts >= effectiveMaxAttempts(it) {
		return wrap(ErrAttemptsExhaust, "%d/%d attempts used — remove and re-add the request to run it again", it.Attempts, effectiveMaxAttempts(it))
	}
	it.Status = StatusPending
	it.UpdatedAt = now
	it.NeedsReview = false
	it.NeedsReviewReason = ""
	q.Items[idx] = *it
	q.touch(now)
	return nil
}

// PauseQueue prevents further dispatch without cancelling the running item.
func (q *Queue) PauseQueue(now time.Time) {
	q.Paused = true
	q.touch(now)
}

// ResumeQueue allows dispatch again unless item-level checks fail.
func (q *Queue) ResumeQueue(now time.Time) {
	q.Paused = false
	q.touch(now)
}

// SetArmed arms or disarms the queue.
func (q *Queue) SetArmed(armed bool, now time.Time) {
	q.Armed = armed
	q.touch(now)
}

// StopAfterCurrent requests that no further item is dispatched after the
// active item finishes. It is cleared (and the queue paused) when that item
// completes/fails.
func (q *Queue) SetStopAfterCurrent(now time.Time) {
	q.StopAfterCurrent = true
	q.touch(now)
}

// Disarm is called on quit/stop or when the current run is stopped. It prevents
// further dispatch; running items keep their status for reconciliation.
func (q *Queue) Disarm(now time.Time) {
	q.Armed = false
	q.StopAfterCurrent = false
	q.touch(now)
}

// SkipItem marks a non-running item skipped with a reason.
func (q *Queue) SkipItem(id, reason string, now time.Time) error {
	idx, it := q.Find(id)
	if it == nil {
		return wrap(ErrNotFound, "%s", id)
	}
	if it.Status == StatusRunning || it.Status.Terminal() {
		return wrap(ErrInvalidStatus, "cannot skip %s item", it.Status)
	}
	it.Status = StatusSkipped
	it.Outcome = "skipped"
	it.Error = cleanLineBounded(reason, MaxTextBytes)
	it.EndedAt = now
	it.UpdatedAt = now
	it.NeedsReview = false
	it.NeedsReviewReason = ""
	q.Items[idx] = *it
	q.touch(now)
	return nil
}

// Cancel cancels one item or the whole batch. A running item is marked
// cancelled (never silently dropped) and the active slot is released.
func (q *Queue) Cancel(scope CancelScope, id string, now time.Time) error {
	switch scope {
	case CancelItem:
		idx, it := q.Find(id)
		if it == nil {
			return wrap(ErrNotFound, "%s", id)
		}
		if it.Status.Terminal() {
			return wrap(ErrInvalidStatus, "item already %s", it.Status)
		}
		if it.Status == StatusRunning {
			q.clearActive(id)
			if q.StopAfterCurrent {
				q.StopAfterCurrent = false
			}
		}
		it.Status = StatusCancelled
		it.Outcome = "cancelled"
		it.EndedAt = now
		it.UpdatedAt = now
		it.NeedsReview = false
		q.Items[idx] = *it
	case CancelBatch:
		for i := range q.Items {
			it := &q.Items[i]
			if it.Status.Terminal() {
				continue
			}
			it.Status = StatusCancelled
			it.Outcome = "cancelled"
			it.EndedAt = now
			it.UpdatedAt = now
			it.NeedsReview = false
		}
		q.ActiveItemID = ""
		q.ActiveRunID = ""
		q.StopAfterCurrent = false
	default:
		return wrap(ErrInvalidStatus, "unknown cancel scope %q", scope)
	}
	q.touch(now)
	return nil
}

// CancelRunningOrQueue is an alias for Cancel covering the active run and queue.
func (q *Queue) CancelRunningOrQueue(scope CancelScope, itemID string, now time.Time) error {
	return q.Cancel(scope, itemID, now)
}

// Clear removes items selected by scope. ClearAll cancels a running item
// before removing it so the transition is explicit.
func (q *Queue) Clear(scope ClearScope, now time.Time) int {
	if scope == ClearAll {
		for i := range q.Items {
			if q.Items[i].Status == StatusRunning {
				q.Items[i].Status = StatusCancelled
				q.Items[i].Outcome = "cancelled"
				q.Items[i].EndedAt = now
				q.Items[i].UpdatedAt = now
			}
		}
		q.ActiveItemID = ""
		q.ActiveRunID = ""
		q.StopAfterCurrent = false
		n := len(q.Items)
		q.Items = []Item{}
		q.touch(now)
		return n
	}
	keep := make([]Item, 0, len(q.Items))
	removed := 0
	for _, it := range q.Items {
		match := false
		switch scope {
		case ClearCompleted:
			match = it.Status == StatusSucceeded || it.Status == StatusSkipped
		case ClearFailed:
			match = it.Status == StatusFailed
		case ClearTerminal:
			match = it.Status.Terminal()
		}
		if match {
			removed++
			continue
		}
		keep = append(keep, it)
	}
	q.Items = keep
	if removed > 0 {
		q.touch(now)
	}
	return removed
}

// Snapshot builds a consent snapshot from base scope fields plus the queue's
// exact ordered pending/paused requests.
func (q *Queue) Snapshot(base Consent) Consent {
	if strings.TrimSpace(base.Workspace) == "" {
		base.Workspace = q.Workspace
	}
	cp := sanitizeConsent(base)
	cp.Workspace = q.Workspace
	cp.Pending = make([]PendingRequest, 0, len(q.Items))
	for _, it := range q.Items {
		if it.Status != StatusPending && it.Status != StatusPaused {
			continue
		}
		cp.Pending = append(cp.Pending, PendingRequest{
			ID:      it.ID,
			Request: it.Request,
			Hash:    it.RequestHash,
		})
	}
	return cp.Prepared()
}

// Authorize binds the exact items currently pending/paused (in current order)
// under the consent snapshot. Later additions are not authorized; edits change
// the item hash; reorders change the authorized order; scope changes fail the
// scope fingerprint comparison. Any of these require explicit re-authorization.
func (q *Queue) Authorize(base Consent, now time.Time) Consent {
	snap := q.Snapshot(base)
	q.Authorization = Authorization{
		AuthorizedIDs:         make([]string, 0, len(snap.Pending)),
		AuthorizedFingerprint: snap.Fingerprint(),
		AuthorizedAt:          now,
		ConsentHash:           snap.Fingerprint(),
		Consent:               snap,
		ItemHashes:            make(map[string]string, len(snap.Pending)),
	}
	for _, p := range snap.Pending {
		q.Authorization.AuthorizedIDs = append(q.Authorization.AuthorizedIDs, p.ID)
		q.Authorization.ItemHashes[p.ID] = p.Hash
	}
	for i := range q.Items {
		it := &q.Items[i]
		if _, ok := q.Authorization.ItemHashes[it.ID]; ok && (it.Status == StatusPending || it.Status == StatusPaused) {
			it.AuthorizedAt = now
			it.ConsentHash = q.Authorization.ConsentHash
		} else if it.Status == StatusPending || it.Status == StatusPaused {
			it.AuthorizedAt = time.Time{}
			it.ConsentHash = ""
		}
	}
	q.LastConsent = snap
	q.touch(now)
	return snap
}

func (q *Queue) authorized(id string) bool {
	for _, aid := range q.Authorization.AuthorizedIDs {
		if aid == id {
			return true
		}
	}
	return false
}

// authorizedOrderOK verifies that the pending/paused authorized items still
// appear in the same relative order as at authorization time.
func (q *Queue) authorizedOrderOK() bool {
	expected := make([]string, 0, len(q.Authorization.AuthorizedIDs))
	for _, id := range q.Authorization.AuthorizedIDs {
		if _, it := q.Find(id); it != nil && (it.Status == StatusPending || it.Status == StatusPaused) {
			expected = append(expected, id)
		}
	}
	actual := make([]string, 0, len(expected))
	for i := range q.Items {
		it := &q.Items[i]
		if (it.Status == StatusPending || it.Status == StatusPaused) && q.authorized(it.ID) {
			actual = append(actual, it.ID)
		}
	}
	if len(expected) != len(actual) {
		return false
	}
	for i := range expected {
		if expected[i] != actual[i] {
			return false
		}
	}
	return true
}

func (q *Queue) normalizedConsent(base Consent) Consent {
	cp := base
	if strings.TrimSpace(cp.Workspace) == "" {
		cp.Workspace = q.Workspace
	}
	return cp.Prepared()
}

// CanDispatch reports whether itemID may be claimed right now under current
// consent, plus a human-readable reason when it may not be.
func (q *Queue) CanDispatch(id string, current Consent) (bool, string) {
	_, it := q.Find(id)
	if it == nil {
		return false, "item not found"
	}
	if it.Status != StatusPending {
		return false, fmt.Sprintf("item is %s, not pending", it.Status)
	}
	if !q.Armed {
		return false, "queue is disarmed"
	}
	if q.Paused {
		return false, "queue is paused"
	}
	if q.StopAfterCurrent {
		return false, "stop after current requested"
	}
	if q.ActiveItemID != "" || q.hasRunning() {
		return false, "another item is already running/claimed"
	}
	if it.Attempts >= effectiveMaxAttempts(it) {
		return false, "max attempts reached"
	}
	auth := q.Authorization
	if len(auth.AuthorizedIDs) == 0 || auth.AuthorizedFingerprint == "" {
		return false, "batch not authorized"
	}
	if auth.AuthorizedFingerprint != auth.Consent.Fingerprint() {
		return false, "authorization snapshot is stale"
	}
	if !q.authorized(id) {
		return false, "item not in authorized batch"
	}
	if want := auth.ItemHashes[id]; want == "" || want != it.RequestHash {
		return false, "request changed since authorization"
	}
	cur := sanitizeConsent(q.normalizedConsent(current))
	if cur.ScopeFingerprint() != auth.Consent.ScopeFingerprint() {
		return false, "consent scope changed since authorization"
	}
	if !q.authorizedOrderOK() {
		return false, "pending order changed since authorization"
	}
	return true, ""
}

func effectiveMaxAttempts(it *Item) int {
	if it.MaxAttempts <= 0 {
		return DefaultMaxAttempt
	}
	if it.MaxAttempts > MaxAttemptsLimit {
		return MaxAttemptsLimit
	}
	return it.MaxAttempts
}

func (q *Queue) hasRunning() bool {
	for i := range q.Items {
		if q.Items[i].Status == StatusRunning {
			return true
		}
	}
	return false
}

func (q *Queue) clearActive(id string) {
	if q.ActiveItemID == id || q.ActiveItemID == "" {
		q.ActiveItemID = ""
		q.ActiveRunID = ""
	}
}

// SetMaxAttempts bounds retries for an item (1..10, default 3).
func (q *Queue) SetMaxAttempts(id string, max int, now time.Time) error {
	idx, it := q.Find(id)
	if it == nil {
		return wrap(ErrNotFound, "%s", id)
	}
	if max <= 0 || max > MaxAttemptsLimit {
		return wrap(ErrInvalidStatus, "max attempts must be 1..%d", MaxAttemptsLimit)
	}
	it.MaxAttempts = max
	it.UpdatedAt = now
	q.Items[idx] = *it
	q.touch(now)
	return nil
}

// ClaimNext authorizes and transitions the first eligible pending item to
// running. Callers must persist the returned claim (Store.ClaimNext does so
// atomically) before any side effects.
func (q *Queue) ClaimNext(now time.Time, consent Consent) (Claim, error) {
	if q.hasRunning() || q.ActiveItemID != "" {
		return Claim{}, wrap(ErrNoEligibleItem, "an item is already running")
	}
	for i := range q.Items {
		it := &q.Items[i]
		if ok, _ := q.CanDispatch(it.ID, consent); !ok {
			continue
		}
		q.Generation++
		it.Status = StatusRunning
		it.Attempts++
		it.RunID = fmt.Sprintf("qrun-%d", q.Generation)
		it.RunGeneration = q.Generation
		it.StartedAt = now
		it.LastClaimAt = now
		it.UpdatedAt = now
		it.EndedAt = time.Time{}
		it.Error = ""
		it.Outcome = ""
		it.NeedsReview = false
		it.NeedsReviewReason = ""
		if it.ConsentHash == "" {
			it.ConsentHash = q.Authorization.ConsentHash
		}
		q.ActiveItemID = it.ID
		q.ActiveRunID = it.RunID
		q.touch(now)
		return Claim{
			ItemID:      it.ID,
			RunID:       it.RunID,
			Generation:  it.RunGeneration,
			Attempt:     it.Attempts,
			Request:     it.Request,
			RequestHash: it.RequestHash,
			ConsentHash: it.ConsentHash,
		}, nil
	}
	return Claim{}, ErrNoEligibleItem
}

func (q *Queue) activeMatches(it *Item, runID string) bool {
	return it.Status == StatusRunning && it.RunID == runID && q.ActiveItemID == it.ID
}

func (q *Queue) recordStale(it *Item, runID string, now time.Time, reason string) {
	if it == nil {
		return
	}
	q.Stale = append(q.Stale, StaleNotice{
		ItemID:       it.ID,
		RunID:        runID,
		Generation:   it.RunGeneration,
		ActiveRunID:  q.ActiveRunID,
		ActiveItemID: q.ActiveItemID,
		ReceivedAt:   now,
		Reason:       reason,
	})
	if len(q.Stale) > MaxStaleNotices {
		q.Stale = append([]StaleNotice(nil), q.Stale[len(q.Stale)-MaxStaleNotices:]...)
	}
}

// finishActive applies result fields and releases the active slot. It handles
// stop-after-current by pausing the queue once the active item is done.
func (q *Queue) finishActive(it *Item, result Result, now time.Time) {
	it.Outcome = cleanBounded(result.Outcome, MaxTextBytes)
	it.Summary = cleanBounded(result.Summary, MaxSummaryBytes)
	it.Error = cleanLineBounded(result.Error, MaxTextBytes)
	it.TestsSummary = cleanLineBounded(result.TestsSummary, MaxTextBytes)
	it.GitSummary = cleanLineBounded(result.GitSummary, MaxTextBytes)
	it.TokenSummary = cleanLineBounded(result.TokenSummary, MaxTextBytes)
	if result.PlanHash != "" {
		it.PlanHash = cleanLineBounded(result.PlanHash, 128)
	}
	if result.BriefHash != "" {
		it.BriefHash = cleanLineBounded(result.BriefHash, 128)
	}
	if result.PromptHash != "" {
		it.PromptHash = cleanLineBounded(result.PromptHash, 128)
	}
	if result.SourceRunID != "" {
		it.SourceRunID = cleanLineBounded(result.SourceRunID, 128)
	}
	it.EndedAt = now
	it.UpdatedAt = now
	if q.ActiveItemID == it.ID {
		q.ActiveItemID = ""
		q.ActiveRunID = ""
	}
	if q.StopAfterCurrent {
		q.StopAfterCurrent = false
		q.Paused = true
	}
}

// Complete records a successful completion for the running item. A completion
// whose runID does not match the current claim is recorded as stale and
// ignored (ErrStaleCompletion).
func (q *Queue) Complete(id, runID string, result Result, now time.Time) error {
	idx, it := q.Find(id)
	if it == nil {
		return wrap(ErrNotFound, "%s", id)
	}
	if !q.activeMatches(it, runID) {
		q.recordStale(it, runID, now, "completion did not match active run")
		q.touch(now)
		return wrap(ErrStaleCompletion, "item %s run %q", id, runID)
	}
	it.Status = StatusSucceeded
	if strings.TrimSpace(result.Outcome) == "" {
		result.Outcome = "succeeded"
	}
	q.finishActive(it, result, now)
	it.NeedsReview = false
	it.NeedsReviewReason = ""
	q.Items[idx] = *it
	q.touch(now)
	return nil
}

// Fail records a failed completion for the running item. It is terminal and
// requires explicit Retry (bounded by MaxAttempts) to run again.
func (q *Queue) Fail(id, runID string, result Result, now time.Time) error {
	idx, it := q.Find(id)
	if it == nil {
		return wrap(ErrNotFound, "%s", id)
	}
	if !q.activeMatches(it, runID) {
		q.recordStale(it, runID, now, "failure did not match active run")
		q.touch(now)
		return wrap(ErrStaleCompletion, "item %s run %q", id, runID)
	}
	it.Status = StatusFailed
	it.NeedsReview = true
	it.NeedsReviewReason = "item failed; retry explicitly or skip"
	if strings.TrimSpace(result.Outcome) == "" {
		result.Outcome = "failed"
	}
	if strings.TrimSpace(result.Error) == "" {
		result.Error = "failed"
	}
	q.finishActive(it, result, now)
	q.Items[idx] = *it
	q.touch(now)
	return nil
}

// PauseOnCondition transitions the running item to paused (needs review)
// without losing its attempt count or request. The caller resumes explicitly.
func (q *Queue) PauseOnCondition(id, runID, reason string, result Result, now time.Time) error {
	idx, it := q.Find(id)
	if it == nil {
		return wrap(ErrNotFound, "%s", id)
	}
	if !q.activeMatches(it, runID) {
		q.recordStale(it, runID, now, "pause condition did not match active run")
		q.touch(now)
		return wrap(ErrStaleCompletion, "item %s run %q", id, runID)
	}
	it.Status = StatusPaused
	it.NeedsReview = true
	it.NeedsReviewReason = cleanLineBounded(reason, MaxTextBytes)
	if it.NeedsReviewReason == "" {
		it.NeedsReviewReason = "paused on condition; review before resuming"
	}
	q.finishActive(it, result, now)
	q.Items[idx] = *it
	q.touch(now)
	return nil
}

// Retry explicitly moves a failed item back to pending if attempts remain.
func (q *Queue) Retry(id string, now time.Time) error {
	idx, it := q.Find(id)
	if it == nil {
		return wrap(ErrNotFound, "%s", id)
	}
	if it.Status != StatusFailed {
		return wrap(ErrInvalidStatus, "cannot retry %s item", it.Status)
	}
	if it.Attempts >= effectiveMaxAttempts(it) {
		return wrap(ErrAttemptsExhaust, "%d/%d attempts", it.Attempts, effectiveMaxAttempts(it))
	}
	it.Status = StatusPending
	it.Error = ""
	it.Outcome = ""
	it.RunID = ""
	it.RunGeneration = 0
	it.EndedAt = time.Time{}
	it.NeedsReview = false
	it.NeedsReviewReason = ""
	it.UpdatedAt = now
	q.Items[idx] = *it
	q.touch(now)
	return nil
}

// Reconcile marks every running item paused/needs-review after a crash or
// restart instead of blindly rerunning it. It returns the reconciled IDs.
func (q *Queue) Reconcile(now time.Time) []string {
	var ids []string
	for i := range q.Items {
		it := &q.Items[i]
		if it.Status != StatusRunning {
			continue
		}
		it.Status = StatusPaused
		it.NeedsReview = true
		it.NeedsReviewReason = "interrupted by restart; review before resuming"
		it.Outcome = "interrupted"
		it.UpdatedAt = now
		it.EndedAt = now
		ids = append(ids, it.ID)
	}
	if len(ids) > 0 {
		q.ActiveItemID = ""
		q.ActiveRunID = ""
		q.StopAfterCurrent = false
		q.touch(now)
	}
	return ids
}

// ReauthorizationNeeded returns the IDs of pending items that would fail
// CanDispatch under current consent.
func (q *Queue) ReauthorizationNeeded(current Consent) []string {
	var out []string
	for i := range q.Items {
		it := &q.Items[i]
		if it.Status != StatusPending {
			continue
		}
		if ok, _ := q.CanDispatch(it.ID, current); !ok {
			out = append(out, it.ID)
		}
	}
	return out
}

// Sanitize returns a bounded, redacted deep copy suitable for persistence and
// display. Timestamps/status/IDs are normalized; attempts and items are capped.
func (q *Queue) Sanitize() *Queue {
	if q == nil {
		return nil
	}
	cp := q.Clone()
	cp.Version = Version
	cp.Workspace = cleanLineBounded(cp.Workspace, 1024)
	cp.ActiveItemID = cleanLineBounded(cp.ActiveItemID, 128)
	cp.ActiveRunID = cleanLineBounded(cp.ActiveRunID, 128)
	if cp.MaxItems <= 0 {
		cp.MaxItems = DefaultMaxItems
	}
	if cp.MaxItems > MaxItemsLimit {
		cp.MaxItems = MaxItemsLimit
	}
	seen := map[string]bool{}
	items := make([]Item, 0, len(cp.Items))
	for _, it := range cp.Items {
		it.ID = cleanLineBounded(it.ID, 128)
		if it.ID == "" || seen[it.ID] {
			continue
		}
		seen[it.ID] = true
		it.Request = cleanBounded(it.Request, MaxRequestBytes)
		it.Request = strings.TrimSpace(it.Request)
		it.RequestHash = RequestHash(it.Request)
		if !it.Status.Valid() {
			it.Status = StatusPending
		}
		if it.MaxAttempts <= 0 {
			it.MaxAttempts = DefaultMaxAttempt
		}
		if it.MaxAttempts > MaxAttemptsLimit {
			it.MaxAttempts = MaxAttemptsLimit
		}
		if it.Attempts < 0 {
			it.Attempts = 0
		}
		if it.Attempts > it.MaxAttempts {
			it.Attempts = it.MaxAttempts
		}
		it.RunID = cleanLineBounded(it.RunID, 128)
		it.Outcome = cleanBounded(it.Outcome, MaxTextBytes)
		it.Summary = cleanBounded(it.Summary, MaxSummaryBytes)
		it.Error = cleanLineBounded(it.Error, MaxTextBytes)
		it.NeedsReviewReason = cleanLineBounded(it.NeedsReviewReason, MaxTextBytes)
		it.SourceRunID = cleanLineBounded(it.SourceRunID, 128)
		it.PlanHash = cleanLineBounded(it.PlanHash, 128)
		it.BriefHash = cleanLineBounded(it.BriefHash, 128)
		it.PromptHash = cleanLineBounded(it.PromptHash, 128)
		it.TestsSummary = cleanLineBounded(it.TestsSummary, MaxTextBytes)
		it.GitSummary = cleanLineBounded(it.GitSummary, MaxTextBytes)
		it.TokenSummary = cleanLineBounded(it.TokenSummary, MaxTextBytes)
		it.ConsentHash = cleanLineBounded(it.ConsentHash, 128)
		items = append(items, it)
	}
	if len(items) > cp.effectiveMaxItems() {
		items = items[:cp.effectiveMaxItems()]
	}
	cp.Items = items
	// Normalize permissions snapshot strings and pending requests.
	cp.Authorization.AuthorizedIDs = cleanIDs(cp.Authorization.AuthorizedIDs)
	cp.Authorization.AuthorizedFingerprint = cleanLineBounded(cp.Authorization.AuthorizedFingerprint, 128)
	cp.Authorization.ConsentHash = cleanLineBounded(cp.Authorization.ConsentHash, 128)
	cp.Authorization.Consent = sanitizeConsent(cp.Authorization.Consent)
	if cp.Authorization.ItemHashes != nil {
		m := make(map[string]string, len(cp.Authorization.ItemHashes))
		for k, v := range cp.Authorization.ItemHashes {
			k = cleanLineBounded(k, 128)
			if k != "" {
				m[k] = cleanLineBounded(v, 128)
			}
		}
		cp.Authorization.ItemHashes = m
	}
	cp.LastConsent = sanitizeConsent(cp.LastConsent)
	if len(cp.Stale) > MaxStaleNotices {
		cp.Stale = append([]StaleNotice(nil), cp.Stale[len(cp.Stale)-MaxStaleNotices:]...)
	}
	for i := range cp.Stale {
		cp.Stale[i].ItemID = cleanLineBounded(cp.Stale[i].ItemID, 128)
		cp.Stale[i].RunID = cleanLineBounded(cp.Stale[i].RunID, 128)
		cp.Stale[i].ActiveRunID = cleanLineBounded(cp.Stale[i].ActiveRunID, 128)
		cp.Stale[i].ActiveItemID = cleanLineBounded(cp.Stale[i].ActiveItemID, 128)
		cp.Stale[i].Reason = cleanLineBounded(cp.Stale[i].Reason, MaxTextBytes)
	}
	if cp.ActiveItemID != "" {
		if it, ok := cp.Item(cp.ActiveItemID); !ok || it.Status != StatusRunning {
			cp.ActiveItemID = ""
			cp.ActiveRunID = ""
		}
	}
	return cp
}

func cleanIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = cleanLineBounded(id, 128)
		if id != "" {
			out = append(out, id)
		}
	}
	return out
}

func sanitizeConsent(c Consent) Consent {
	c.Workspace = cleanLineBounded(c.Workspace, 1024)
	c.Planner = cleanLineBounded(c.Planner, 128)
	c.PlannerModel = cleanLineBounded(c.PlannerModel, 256)
	c.ExecutorModel = cleanLineBounded(c.ExecutorModel, 256)
	c.Executor = cleanLineBounded(c.Executor, 128)
	c.AgentPolicy = cleanLineBounded(c.AgentPolicy, 256)
	c.ResolvedAgent = cleanLineBounded(c.ResolvedAgent, 256)
	c.AgentRationale = cleanBounded(c.AgentRationale, MaxTextBytes)
	c.Permissions = cleanLineBounded(c.Permissions, 256)
	c.GitPolicy = cleanLineBounded(c.GitPolicy, 256)
	c.ContextRoot = cleanLineBounded(c.ContextRoot, 1024)
	c.RunRoot = cleanLineBounded(c.RunRoot, 1024)
	pending := make([]PendingRequest, 0, len(c.Pending))
	for _, p := range c.Pending {
		p.ID = cleanLineBounded(p.ID, 128)
		p.Request = cleanBounded(p.Request, MaxRequestBytes)
		p.Hash = RequestHash(p.Request)
		pending = append(pending, p)
	}
	c.Pending = pending
	c = c.Prepared()
	return c
}
