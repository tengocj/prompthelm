package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/git"
	"github.com/prompthelm/prompthelm/internal/keepawake"
	"github.com/prompthelm/prompthelm/internal/queue"
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/routing"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
)

// ---- Queue lifecycle helpers ----

// queueStore returns the durable queue store, creating it lazily for tests
// that construct a Model directly.
func (m *Model) queueStore() *queue.Store {
	if m.qStore == nil {
		dir := ""
		if m.opt.Paths.DataDir != "" {
			dir = m.opt.Paths.DataDir
		} else if m.svc != nil && m.svc.Paths.DataDir != "" {
			dir = m.svc.Paths.DataDir
		}
		if dir == "" {
			dir = os.TempDir()
		}
		m.qStore = queue.NewStore(dir)
	}
	return m.qStore
}

// initQueue loads the workspace queue at startup and reconciles interrupted
// running items into visible paused/needs-review items instead of rerunning.
func (m *Model) initQueue() {
	st := m.queueStore()
	now := m.now()
	q, err := st.Load(m.workspace, now)
	if err != nil {
		m.qErr = redact.SanitizeLine(err.Error())
		m.qState = queue.NewQueue(m.workspace, now)
		m.qWorkspace = m.workspace
		return
	}
	m.qWorkspace = m.workspace
	reconciled := false
	if len(q.Items) > 0 {
		updated, uerr := st.Update(m.workspace, func(q *queue.Queue) error {
			ids := q.Reconcile(now)
			if len(ids) > 0 {
				reconciled = true
				q.Paused = true
				q.StopAfterCurrent = false
			}
			return nil
		})
		if uerr == nil && updated != nil {
			q = updated
		}
	}
	m.qState = q
	m.qErr = ""
	if reconciled {
		m.qNotices = append(m.qNotices, "▲ recovered interrupted queued work — paused for review; nothing reran automatically")
	}
}

// syncQueue reloads the queue for the active workspace so another instance or
// a settings/workspace change is observed before display or dispatch.
func (m *Model) syncQueue() bool {
	st := m.queueStore()
	prevID := ""
	if m.qState != nil && m.qIdx >= 0 && m.qIdx < len(m.qState.Items) {
		prevID = m.qState.Items[m.qIdx].ID
	}
	if m.qWorkspace != m.workspace || m.qState == nil {
		q, err := st.Load(m.workspace, m.now())
		if err != nil {
			m.qErr = redact.SanitizeLine(err.Error())
			return false
		}
		m.qState = q
		m.qWorkspace = m.workspace
		m.qErr = ""
		if !m.selectQueueID(prevID) {
			m.clampQueueIdx()
		}
		return true
	}
	q, err := st.Load(m.workspace, m.now())
	if err != nil {
		m.qErr = redact.SanitizeLine(err.Error())
		return false
	}
	m.qState = q
	m.qErr = ""
	if !m.selectQueueID(prevID) {
		m.clampQueueIdx()
	}
	return true
}

// selectQueueID keeps the selected queue entry stable across persisted state
// refreshes when another instance removes or dispatches earlier entries.
func (m *Model) selectQueueID(id string) bool {
	if id == "" || m.qState == nil {
		return false
	}
	for i, it := range m.qState.Items {
		if it.ID == id {
			m.qIdx = i
			return true
		}
	}
	return false
}

func (m *Model) clampQueueIdx() {
	n := 0
	if m.qState != nil {
		n = len(m.qState.Items)
	}
	if m.qIdx < 0 {
		m.qIdx = 0
	}
	if m.qIdx >= n {
		m.qIdx = n - 1
	}
	if m.qIdx < 0 {
		m.qIdx = 0
	}
}

// queueConsentBase builds the stable consent scope. Auto agent resolution is
// intentionally resolved per queued request during planning/execution; the
// consent binds the policy and configuration rather than task-derived intent.
func (m *Model) queueConsentBase() queue.Consent {
	demo := m.isDemoExecution()
	execName := "opencode"
	model := m.model
	if demo {
		execName = "demo"
		if model == "" {
			model = "demo/synthetic"
		}
	}
	policy := routingPolicyLabel(m.agent)
	resolved := ""
	rationale := "auto capability routing resolved per queued request"
	if policy == "manual" {
		resolved = m.agent
		if resolved == "" {
			resolved = "(default primary)"
		}
		rationale = "explicit manual agent choice preserved"
	}
	ctxPaths := m.selectedContextPaths()
	cfg := settings.Settings{}
	if m.svc != nil {
		cfg = m.svc.Settings
	}
	return queue.Consent{
		Workspace:      m.workspace,
		Planner:        m.planner,
		PlannerModel:   m.plannerModel,
		ExecutorModel:  model,
		Executor:       execName,
		AgentPolicy:    policy,
		ResolvedAgent:  resolved,
		AgentRationale: rationale,
		Permissions:    cfg.Permissions,
		GitPolicy:      gitPolicyLabel(cfg),
		Delegation:     cfg.Delegation,
		Concurrency:    cfg.Concurrency,
		ContextRoot:    m.workspace + "|" + strings.Join(ctxPaths, ","),
	}
}

func queueApplyUpdate(m *Model, fn func(q *queue.Queue) error) error {
	st := m.queueStore()
	updated, err := st.Update(m.workspace, fn)
	if err != nil {
		m.qErr = redact.SanitizeLine(err.Error())
		return err
	}
	if updated != nil {
		m.qState = updated
	}
	m.qWorkspace = m.workspace
	m.qErr = ""
	m.clampQueueIdx()
	return nil
}

// ---- Opening the queue ----

func (m *Model) openQueue(ret Mode) (tea.Model, tea.Cmd) {
	m.syncQueue()
	m.clampQueueIdx()
	if ret == "" || ret == ModeQueue || ret == ModeQueueConsent || ret == ModeQueueAdd || ret == ModeQueueEdit || ret == ModeQueueClear {
		if m.running && m.activeRun != nil {
			ret = ModeRunning
		} else {
			ret = ModeHome
		}
	}
	m.qReturn = ret
	m.errMsg = ""
	m.mode = ModeQueue
	if m.qErr != "" {
		return m, m.setError("queue: " + m.qErr)
	}
	return m, nil
}

// ---- Queue screen ----

func (m *Model) updateQueue(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	m.syncQueue()
	n := 0
	if m.qState != nil {
		n = len(m.qState.Items)
	}
	switch key {
	case "esc":
		m.mode = m.qReturn
		if m.mode == "" || m.mode == ModeQueue {
			if m.running && m.activeRun != nil {
				m.mode = ModeRunning
			} else {
				m.mode = ModeHome
			}
		}
		m.errMsg = ""
		return m, nil
	case "up", "k":
		if m.qIdx > 0 {
			m.qIdx--
		}
		return m, nil
	case "down", "j":
		if m.qIdx < n-1 {
			m.qIdx++
		}
		return m, nil
	case "home":
		m.qIdx = 0
		return m, nil
	case "end":
		if n > 0 {
			m.qIdx = n - 1
		}
		return m, nil
	case "pgup":
		m.qIdx -= 5
		if m.qIdx < 0 {
			m.qIdx = 0
		}
		return m, nil
	case "pgdown":
		m.qIdx += 5
		if m.qIdx >= n {
			m.qIdx = n - 1
		}
		if m.qIdx < 0 {
			m.qIdx = 0
		}
		return m, nil
	case "a":
		m.qEditID = ""
		m.qComposer.Reset()
		m.qComposer.SetWidth(max(8, m.w-2))
		m.qComposer.SetMaxLines(4)
		m.qComposer.Focus(true)
		m.errMsg = ""
		m.mode = ModeQueueAdd
		return m, nil
	case "e":
		if m.qState == nil || m.qIdx < 0 || m.qIdx >= len(m.qState.Items) {
			return m, m.setError("Select a queued request to edit")
		}
		it := m.qState.Items[m.qIdx]
		m.qEditID = it.ID
		m.qComposer.Reset()
		m.qComposer.SetValue(it.Request)
		m.qComposer.SetWidth(max(8, m.w-2))
		m.qComposer.SetMaxLines(4)
		m.qComposer.Focus(true)
		m.errMsg = ""
		m.mode = ModeQueueEdit
		return m, nil
	case "r":
		if m.syncQueue() {
			return m, m.setStatus("Queue reloaded from disk")
		}
		return m, m.setError("queue reload failed: " + m.qErr)
	case "enter":
		return m.openQueueConsent()
	case "K":
		m.toggleQueueKeepAwake()
		return m, m.setStatus(m.queueKeepAwakeLine())
	case "space":
		if m.qState == nil {
			return m, nil
		}
		pause := !m.qState.Paused
		err := queueApplyUpdate(m, func(q *queue.Queue) error {
			if pause {
				q.PauseQueue(m.now())
			} else {
				q.ResumeQueue(m.now())
			}
			return nil
		})
		if err != nil {
			return m, m.setError("queue: " + err.Error())
		}
		if pause {
			m.qNotices = appendNotice(m.qNotices, "queue paused — no next item will dispatch until resumed")
			return m, m.setStatus("Queue paused")
		}
		cmd := m.maybeDispatchQueued()
		return m, tea.Batch(m.setStatus("Queue resumed"), cmd)
	case "s":
		if m.qState == nil {
			return m, nil
		}
		want := !m.qState.StopAfterCurrent
		err := queueApplyUpdate(m, func(q *queue.Queue) error {
			q.StopAfterCurrent = want
			if want {
				q.Paused = false
			}
			return nil
		})
		if err != nil {
			return m, m.setError("queue: " + err.Error())
		}
		if want {
			return m, m.setStatus("Stop after current — active item finishes, then queue pauses")
		}
		return m, m.setStatus("Stop after current cleared")
	case "p":
		if m.qState == nil || m.qIdx < 0 || m.qIdx >= len(m.qState.Items) {
			return m, m.setError("Select a queued request first")
		}
		id := m.qState.Items[m.qIdx].ID
		resumed := false
		err := queueApplyUpdate(m, func(q *queue.Queue) error {
			_, it := q.Find(id)
			if it == nil {
				return queue.ErrNotFound
			}
			if it.Status == queue.StatusPaused {
				resumed = true
				return q.ResumeItem(id, m.now())
			}
			return q.PauseItem(id, m.now())
		})
		if err != nil {
			if errors.Is(err, queue.ErrAttemptsExhaust) {
				return m, m.setError("Queue item " + redact.SanitizeLine(id) + " cannot resume: " + err.Error())
			}
			return m, m.setError("queue: " + err.Error())
		}
		if resumed {
			it, _ := m.qState.Item(id)
			return m, m.setStatus(fmt.Sprintf("Queue item %s resumed (%d/%d attempts used)",
				redact.SanitizeLine(id), it.Attempts, effectiveQueueAttempts(it)))
		}
		return m, m.setStatus("Queue item " + redact.SanitizeLine(id) + " paused — no dispatch until resumed")
	case "t":
		if m.qState == nil || m.qIdx < 0 || m.qIdx >= len(m.qState.Items) {
			return m, m.setError("Select a failed queued request first")
		}
		id := m.qState.Items[m.qIdx].ID
		err := queueApplyUpdate(m, func(q *queue.Queue) error { return q.Retry(id, m.now()) })
		if err != nil {
			return m, m.setError("queue retry: " + err.Error())
		}
		return m, m.setStatus("Queue item " + redact.SanitizeLine(id) + " returned to pending (bounded attempts)")
	case "[":
		if m.qState == nil || m.qIdx < 0 || m.qIdx >= len(m.qState.Items) {
			return m, m.setError("Select a queued request to move")
		}
		id := m.qState.Items[m.qIdx].ID
		err := queueApplyUpdate(m, func(q *queue.Queue) error { return q.Move(id, -1, m.now()) })
		if err != nil {
			return m, m.setError("queue reorder: " + err.Error())
		}
		if m.qIdx > 0 {
			m.qIdx--
		}
		if m.qState != nil && len(m.qState.Authorization.AuthorizedIDs) > 0 {
			m.qNotices = appendNotice(m.qNotices, "order changed — re-authorize the batch before dispatch")
		}
		return m, m.setStatus("Moved " + redact.SanitizeLine(id) + " earlier (FIFO order changed)")
	case "]":
		if m.qState == nil || m.qIdx < 0 || m.qIdx >= len(m.qState.Items) {
			return m, m.setError("Select a queued request to move")
		}
		id := m.qState.Items[m.qIdx].ID
		err := queueApplyUpdate(m, func(q *queue.Queue) error { return q.Move(id, 1, m.now()) })
		if err != nil {
			return m, m.setError("queue reorder: " + err.Error())
		}
		if m.qIdx < len(m.qState.Items)-1 {
			m.qIdx++
		}
		if m.qState != nil && len(m.qState.Authorization.AuthorizedIDs) > 0 {
			m.qNotices = appendNotice(m.qNotices, "order changed — re-authorize the batch before dispatch")
		}
		return m, m.setStatus("Moved " + redact.SanitizeLine(id) + " later (FIFO order changed)")
	case "d", "delete", "backspace":
		if m.qState == nil || m.qIdx < 0 || m.qIdx >= len(m.qState.Items) {
			return m, m.setError("Select a queued request to remove")
		}
		id := m.qState.Items[m.qIdx].ID
		err := queueApplyUpdate(m, func(q *queue.Queue) error { return q.RemovePending(id, m.now()) })
		if err != nil {
			// Refresh from authoritative state so stale rows, races with
			// dispatch, and failed removals are reflected without disturbing
			// the active run.
			m.syncQueue()
			label := redact.SanitizeLine(id)
			switch {
			case errors.Is(err, queue.ErrNotFound):
				return m, m.setError("queue remove: " + label + " was already removed or started — queue refreshed")
			case errors.Is(err, queue.ErrItemRunning):
				return m, m.setError("queue remove: " + label + " is executing — remove only pending follow-ups")
			case errors.Is(err, queue.ErrInvalidStatus):
				return m, m.setError("queue remove: " + label + " is no longer pending — remove only pending follow-ups")
			default:
				return m, m.setError("queue remove: " + err.Error())
			}
		}
		return m, m.setStatus("Removed " + redact.SanitizeLine(id) + " from the queue")
	case "c":
		if m.qState == nil || m.qIdx < 0 || m.qIdx >= len(m.qState.Items) {
			return m, m.setError("Select a queued request to cancel")
		}
		id := m.qState.Items[m.qIdx].ID
		if m.qClaim != nil && m.qClaim.ItemID == id {
			m.cancelClaimedWork()
		}
		err := queueApplyUpdate(m, func(q *queue.Queue) error {
			if err := q.Cancel(queue.CancelItem, id, m.now()); err != nil {
				return err
			}
			q.PauseQueue(m.now())
			return nil
		})
		if err != nil {
			return m, m.setError("queue cancel: " + err.Error())
		}
		return m, m.setStatus("Cancelled " + redact.SanitizeLine(id) + " — queue paused so no extra work starts")
	case "C":
		if m.qState == nil {
			return m, nil
		}
		if m.qClaim != nil {
			m.cancelClaimedWork()
		}
		err := queueApplyUpdate(m, func(q *queue.Queue) error {
			if err := q.Cancel(queue.CancelBatch, "", m.now()); err != nil {
				return err
			}
			q.PauseQueue(m.now())
			return nil
		})
		if err != nil {
			return m, m.setError("queue cancel: " + err.Error())
		}
		return m, m.setStatus("Cancelled all non-terminal queue items — queue paused")
	case "x":
		m.qClearReturn = ModeQueue
		m.qClearIdx = 0
		m.errMsg = ""
		m.mode = ModeQueueClear
		return m, nil
	}
	return m, nil
}

// cancelClaimedWork stops any planning or execution launched for the active
// queue claim and forgets the claim so a late completion cannot dispatch more
// work. The queue store's active slot is cleared separately by Cancel/Clear.
func (m *Model) cancelClaimedWork() {
	if m.qClaim == nil {
		return
	}
	if m.running {
		m.cancelActiveRun()
	}
	if m.cancelPlan != nil {
		m.cancelPlanningWorkload()
		m.planID++
	}
	m.qClaim = nil
}

// ---- Add / edit request ----

func (m *Model) updateQueueInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	switch key {
	case "esc":
		m.qComposer.Focus(false)
		m.mode = ModeQueue
		m.errMsg = ""
		return m, m.setStatus("Queue request unchanged")
	case "enter":
		val := strings.TrimSpace(m.qComposer.Value())
		if val == "" {
			return m, m.setError("Type a follow-up request to add to the queue")
		}
		m.qComposer.Focus(false)
		now := m.now()
		var item queue.Item
		var err error
		if m.mode == ModeQueueEdit {
			id := m.qEditID
			err = queueApplyUpdate(m, func(q *queue.Queue) error { return q.Edit(id, val, now) })
			if err == nil {
				item.ID = id
				item.Request = val
			}
		} else {
			var updated *queue.Queue
			updated, err = m.queueStore().Update(m.workspace, func(q *queue.Queue) error {
				it, e := q.Enqueue(val, now)
				if e != nil {
					return e
				}
				item = it
				return nil
			})
			if err != nil {
				m.qErr = redact.SanitizeLine(err.Error())
			} else if updated != nil {
				m.qState = updated
				m.qWorkspace = m.workspace
				m.qErr = ""
				m.clampQueueIdx()
			}
		}
		if err != nil {
			return m, m.setError("queue: " + err.Error())
		}
		if m.qState != nil {
			for i, it := range m.qState.Items {
				if it.ID == item.ID {
					m.qIdx = i
					break
				}
			}
		}
		m.mode = ModeQueue
		tail := "pending — press enter to review and authorize the batch"
		if m.running {
			tail = "queued without interrupting the active run — press enter to authorize"
		}
		return m, m.setStatus("Added " + redact.SanitizeLine(item.ID) + " — " + tail)
	}
	if m.qComposer.HandleKey(msg) {
		return m.updateQueueInput(tea.KeyMsg{Type: tea.KeyEnter})
	}
	return m, nil
}

// ---- Consent screen ----

func (m *Model) openQueueConsent() (tea.Model, tea.Cmd) {
	m.syncQueue()
	if m.qState == nil {
		return m, m.setError("queue unavailable")
	}
	count := 0
	for _, it := range m.qState.Items {
		if it.Status == queue.StatusPending || it.Status == queue.StatusPaused {
			count++
		}
	}
	if count == 0 {
		return m, m.setError("No pending queued requests — press a to add one")
	}
	m.qConsentScroll = 0
	m.errMsg = ""
	m.mode = ModeQueueConsent
	return m, nil
}

func (m *Model) updateQueueConsent(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	switch key {
	case "esc":
		m.mode = ModeQueue
		m.errMsg = ""
		return m, nil
	case "up", "k":
		if m.qConsentScroll > 0 {
			m.qConsentScroll--
		}
		return m, nil
	case "down", "j":
		m.qConsentScroll++
		return m, nil
	case "pgup":
		m.qConsentScroll -= 6
		if m.qConsentScroll < 0 {
			m.qConsentScroll = 0
		}
		return m, nil
	case "pgdown":
		m.qConsentScroll += 6
		return m, nil
	case "home":
		m.qConsentScroll = 0
		return m, nil
	case "end":
		m.qConsentScroll = 1 << 20
		return m, nil
	case "K":
		return m, m.setStatus("keep-awake: " + m.toggleQueueKeepAwake())
	case "enter":
		return m.authorizeQueueBatch()
	}
	return m, nil
}

// authorizeQueueBatch explicitly binds the finite pending batch and arms it.
// Later additions/edits/reorders or scope changes require re-authorization.
func (m *Model) authorizeQueueBatch() (tea.Model, tea.Cmd) {
	if !m.syncQueue() {
		return m, m.setError("queue unavailable: " + m.qErr)
	}
	now := m.now()
	base := m.queueConsentBase()
	var snap queue.Consent
	err := queueApplyUpdate(m, func(q *queue.Queue) error {
		snap = q.Authorize(base, now)
		q.StopAfterCurrent = false
		q.ResumeQueue(now)
		q.SetArmed(true, now)
		return nil
	})
	if err != nil {
		return m, m.setError("authorize queue: " + err.Error())
	}
	m.qNotices = appendNotice(m.qNotices, fmt.Sprintf("batch authorized: %d request(s), consent %s", len(snap.Pending), shortHash(snap.Fingerprint())))
	keepNote := ""
	if m.qKeepAwake {
		keepNote = " · " + m.startQueueKeepAwake()
	}
	m.mode = ModeQueue
	cmd := m.maybeDispatchQueued()
	modeNote := "manual review — each refined brief pauses for approval"
	if m.handsFreeEnabled() {
		modeNote = "hands-free — refines and executes sequentially after each success"
	}
	status := fmt.Sprintf("Batch authorized · %d pending · %s · starts after success%s", len(snap.Pending), modeNote, keepNote)
	return m, tea.Batch(m.setStatus(status), cmd)
}

// ---- Clear scope screen ----

var queueClearScopes = []struct {
	scope queue.ClearScope
	label string
	desc  string
}{
	{queue.ClearCompleted, "Completed", "Remove succeeded and skipped items"},
	{queue.ClearFailed, "Failed", "Remove failed items"},
	{queue.ClearTerminal, "Terminal", "Remove succeeded, skipped, failed, and cancelled items"},
	{queue.ClearAll, "All", "Cancel a running item, then remove every item"},
}

func (m *Model) updateQueueClear(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	switch key {
	case "esc":
		m.mode = ModeQueue
		m.errMsg = ""
		return m, nil
	case "up", "k":
		if m.qClearIdx > 0 {
			m.qClearIdx--
		}
		return m, nil
	case "down", "j":
		if m.qClearIdx < len(queueClearScopes)-1 {
			m.qClearIdx++
		}
		return m, nil
	case "enter":
		scope := queueClearScopes[m.qClearIdx]
		if scope.scope == queue.ClearAll && m.qClaim != nil {
			m.cancelClaimedWork()
		}
		removed := 0
		err := queueApplyUpdate(m, func(q *queue.Queue) error {
			removed = q.Clear(scope.scope, m.now())
			return nil
		})
		if err != nil {
			return m, m.setError("queue clear: " + err.Error())
		}
		m.mode = ModeQueue
		return m, m.setStatus(fmt.Sprintf("Cleared %d item(s) · scope %s", removed, scope.label))
	}
	return m, nil
}

// ---- Keep-awake ----

func (m *Model) toggleQueueKeepAwake() string {
	wasActive := m.keepAwakeController().Active()
	m.qKeepAwake = !m.qKeepAwake
	m.keepAwakeAcquireTried = false
	note, attempted := m.reconcileKeepAwake()
	if !attempted {
		if m.qKeepAwake && !wasActive && !m.keepAwakeController().Active() {
			if msg := m.keepAwakeController().LastError(); msg != "" {
				return "keep-awake off (" + msg + ")"
			}
		}
		return m.queueKeepAwakeLine()
	}
	return note
}

func (m *Model) startQueueKeepAwake() string {
	m.keepAwakeAcquireTried = false
	note, attempted := m.reconcileKeepAwake()
	if attempted {
		return note
	}
	return m.queueKeepAwakeLine()
}

func (m *Model) queueKeepAwakeLine() string {
	return m.keepAwakeStatusLine()
}

func (m *Model) stopQueueKeepAwake() {
	m.qKeepAwake = false
	m.keepAwakeAcquireTried = false
	m.reconcileKeepAwake()
}

// releaseKeepAwakeNow force-releases the owned assertion for process quit.
func (m *Model) releaseKeepAwakeNow() {
	m.qKeepAwake = false
	m.keepAwakeAcquireTried = false
	m.keepAwakeWorkloads = nil
	if m.qKeepAwakeCtl != nil {
		_ = m.qKeepAwakeCtl.Stop()
	}
}

func (m *Model) queueDisarmQuiet() {
	if m.qState == nil || m.qStore == nil {
		return
	}
	_ = queueApplyUpdate(m, func(q *queue.Queue) error {
		q.Disarm(m.now())
		return nil
	})
}

// quitModel disarms the durable queue and releases any owned caffeinate child
// before quitting the terminal program.
func (m *Model) quitModel() tea.Cmd {
	m.queueDisarmQuiet()
	m.releaseKeepAwakeNow()
	return tea.Quit
}

// ---- Dispatch after a finalized run ----

func queueResultFromRun(run *state.Run, source *state.Run) queue.Result {
	res := queue.Result{}
	if run == nil {
		return res
	}
	if source != nil {
		res.SourceRunID = source.ID
	} else {
		res.SourceRunID = run.ResumeOf
	}
	res.Outcome = string(run.Status)
	res.Error = redact.SanitizeLine(run.Error)
	if run.Summary == nil && queueRunTerminal(run.Status) {
		run.Summary = run.BuildSummary(time.Now().UTC())
	}
	if sum := run.Summary; sum != nil {
		res.Summary = redact.Clean(sum.Headline)
		if strings.TrimSpace(res.Summary) == "" {
			res.Summary = redact.Clean(sum.Outcome)
		}
		var tests []string
		for _, t := range sum.TestResults {
			if line := strings.TrimSpace(redact.SanitizeLine(t)); line != "" {
				tests = append(tests, line)
			}
		}
		res.TestsSummary = strings.Join(tests, " · ")
		var gitParts []string
		if len(sum.GitPaths) > 0 {
			gitParts = append(gitParts, strings.Join(sum.GitPaths, ", "))
		}
		if len(sum.Commits) > 0 {
			gitParts = append(gitParts, "commits: "+strings.Join(sum.Commits, ", "))
		}
		res.GitSummary = strings.Join(gitParts, " · ")
		res.TokenSummary = sum.Usage
	}
	if strings.TrimSpace(res.Summary) == "" {
		if len(run.ChangedFiles) > 0 {
			res.Summary = fmt.Sprintf("%d changed file(s) observed", len(run.ChangedFiles))
		} else {
			res.Summary = string(run.Status)
		}
	}
	res.PromptHash = run.PromptHash
	if run.Brief != nil {
		res.BriefHash = event.Hash(run.Brief.Render())
	}
	return res
}

// queueAfterRunFinalized records the finalized run result for a claimed queue
// item and dispatches the next authorized request only after success, drained
// streams/evidence, Git finalization, and persistence have completed.
func (m *Model) queueAfterRunFinalized(run *state.Run) tea.Cmd {
	if run == nil {
		return nil
	}
	if m.qLastRun != nil && m.qLastRun.ID == run.ID {
		// Duplicate finalization notification for the same run must not launch
		// extra queued work or record a second stale completion.
		return nil
	}
	if !m.syncQueue() || m.qState == nil {
		m.qLastRun = run
		return nil
	}
	now := m.now()
	success := run.Status == state.StatusCompleted && !run.PermissionDenied && strings.TrimSpace(run.Error) == "" && strings.TrimSpace(run.GitEvidenceError) == ""
	claimed := m.qClaim != nil && m.qClaim.ItemID != "" && run.QueueItemID == m.qClaim.ItemID
	stopAfterRequested := m.qState != nil && m.qState.StopAfterCurrent
	var noticeCmd tea.Cmd
	if claimed {
		claim := *m.qClaim
		m.qClaim = nil
		res := queueResultFromRun(run, nil)
		var err error
		switch {
		case run.Status == state.StatusCancelled:
			err = queueApplyUpdate(m, func(q *queue.Queue) error {
				_, it := q.Find(claim.ItemID)
				if it == nil || it.Status != queue.StatusCancelled {
					if e := q.PauseOnCondition(claim.ItemID, claim.RunID, "queued run cancelled — review before resuming", res, now); e != nil && !errors.Is(e, queue.ErrStaleCompletion) {
						return e
					}
				}
				q.PauseQueue(now)
				return nil
			})
			m.qNotices = appendNotice(m.qNotices, "queue paused after queued run was cancelled — no extra work launched")
			m.stopQueueKeepAwake()
		case success:
			err = queueApplyUpdate(m, func(q *queue.Queue) error {
				if e := q.Complete(claim.ItemID, claim.RunID, res, now); e != nil {
					if errors.Is(e, queue.ErrStaleCompletion) {
						return nil
					}
					return e
				}
				return nil
			})
		case run.Status == state.StatusFailed:
			err = queueApplyUpdate(m, func(q *queue.Queue) error {
				if e := q.Fail(claim.ItemID, claim.RunID, res, now); e != nil {
					if errors.Is(e, queue.ErrStaleCompletion) {
						return nil
					}
					return e
				}
				q.PauseQueue(now)
				return nil
			})
			m.qNotices = appendNotice(m.qNotices, "queue paused after queued run failed — retry explicitly or skip")
			m.stopQueueKeepAwake()
		default:
			reason := "run ended " + string(run.Status)
			if run.PermissionDenied {
				reason = "permission requests were auto-rejected — review before continuing"
			}
			err = queueApplyUpdate(m, func(q *queue.Queue) error {
				_, it := q.Find(claim.ItemID)
				if it == nil || it.Status != queue.StatusCancelled {
					if e := q.PauseOnCondition(claim.ItemID, claim.RunID, reason, res, now); e != nil && !errors.Is(e, queue.ErrStaleCompletion) {
						return e
					}
				}
				q.PauseQueue(now)
				return nil
			})
			m.qNotices = appendNotice(m.qNotices, "queue paused: "+reason)
			m.stopQueueKeepAwake()
		}
		if err != nil {
			m.qErr = redact.SanitizeLine(err.Error())
		}
	} else if success && m.qState.Armed && m.qState.ActiveItemID == "" && m.qState.StopAfterCurrent {
		// Stop-after-current was requested while a non-queued active run was
		// finishing: consume it and pause instead of dispatching queued work.
		_ = queueApplyUpdate(m, func(q *queue.Queue) error {
			q.StopAfterCurrent = false
			q.PauseQueue(now)
			return nil
		})
		m.stopQueueKeepAwake()
		m.qNotices = appendNotice(m.qNotices, "stop after current honored — queue paused; no extra work launched")
	} else if !success && m.qState.ActiveItemID == "" {
		// An active initial run failed/cancelled while queued work waits: keep
		// the accepted requests, but pause for explicit review (even if cancel
		// had already disarmed the queue).
		hasPending := false
		for _, it := range m.qState.Items {
			if it.Status == queue.StatusPending || it.Status == queue.StatusPaused {
				hasPending = true
				break
			}
		}
		if hasPending {
			_ = queueApplyUpdate(m, func(q *queue.Queue) error {
				q.PauseQueue(now)
				return nil
			})
			m.stopQueueKeepAwake()
			m.qNotices = appendNotice(m.qNotices, "queue paused after run ended "+string(run.Status)+" — review before continuing")
		}
	}
	m.qLastRun = run
	// Persist queue outcome/summary fields on the finalized run for history.
	if run.QueueItemID != "" {
		run.QueueOutcome = string(run.Status)
		if m.qState != nil {
			run.QueueBatchSummary = m.queueBatchSummaryText(m.qState)
		}
		if m.svc != nil {
			_ = m.svc.SaveRun(run, nil)
			m.reloadRuns()
		}
	}
	var cmds []tea.Cmd
	if noticeCmd != nil {
		cmds = append(cmds, noticeCmd)
	}
	if success {
		if stopAfterRequested || (m.qState != nil && m.qState.StopAfterCurrent) {
			// Stop-after-current was requested while the queued item (or the
			// active source run) ran: honor it after success and leave later
			// items pending. Complete() already clears the flag and pauses;
			// ensure persistence for non-claimed runs too.
			if m.qState != nil && (m.qState.StopAfterCurrent || !m.qState.Paused) {
				_ = queueApplyUpdate(m, func(q *queue.Queue) error {
					q.StopAfterCurrent = false
					q.PauseQueue(now)
					return nil
				})
			}
			m.stopQueueKeepAwake()
			m.qNotices = appendNotice(m.qNotices, "stop after current honored — queue paused; no extra work launched")
			cmds = append(cmds, m.setStatus("Stop after current honored — queue paused; no extra work launched"))
		} else if cmd := m.maybeDispatchQueued(); cmd != nil {
			cmds = append(cmds, cmd)
		} else if m.queueBatchComplete() {
			m.stopQueueKeepAwake()
			m.qNotices = appendNotice(m.qNotices, "batch complete: "+m.queueBatchSummaryText(m.qState))
			cmds = append(cmds, m.setStatus("Queue batch complete — review summary in /queue"))
		}
	}
	return tea.Batch(cmds...)
}

// queueBatchComplete reports whether every item is terminal and at least one
// item exists.
func (m *Model) queueBatchComplete() bool {
	if m.qState == nil || len(m.qState.Items) == 0 {
		return false
	}
	for _, it := range m.qState.Items {
		if !it.Status.Terminal() {
			return false
		}
	}
	return true
}

func (m *Model) queueBatchSummaryText(q *queue.Queue) string {
	if q == nil {
		return ""
	}
	sum := q.Summary()
	parts := []string{fmt.Sprintf("total %d · ✓ %d · ✕ %d · ↷ %d · ◆ %d",
		sum.Counts.Total, sum.Counts.Succeeded, sum.Counts.Failed, sum.Counts.Skipped, sum.Counts.Cancelled)}
	if sum.TestsSummary != "" {
		parts = append(parts, "tests "+redact.SanitizeLine(sum.TestsSummary))
	}
	if sum.GitSummary != "" {
		parts = append(parts, "git "+redact.SanitizeLine(sum.GitSummary))
	}
	if sum.TokenSummary != "" {
		parts = append(parts, "tokens "+redact.SanitizeLine(sum.TokenSummary))
	}
	return strings.Join(parts, " · ")
}

// queueClaimHasEligiblePending reports whether the queue has any pending item
// (used by tests and dispatch diagnostics).
func (m *Model) queueClaimHasEligiblePending() bool {
	if m.qState == nil {
		return false
	}
	for _, it := range m.qState.Items {
		if it.Status == queue.StatusPending {
			return true
		}
	}
	return false
}

// maybeDispatchQueued claims and starts the next authorized request exactly
// once, revalidating consent scope, workspace trust, branch state, and locks.
func (m *Model) maybeDispatchQueued() tea.Cmd {
	if m.qClaim != nil || m.running || m.finalizing || m.pendingResult != nil || m.cancelPlan != nil || m.mode == ModeThinking || m.mode == ModeQuestions {
		return nil
	}
	if !m.syncQueue() || m.qState == nil {
		return nil
	}
	q := m.qState
	if !q.Armed || q.Paused || q.StopAfterCurrent || q.ActiveItemID != "" {
		return nil
	}
	// Find first pending item and validate consent before claiming.
	var pending *queue.Item
	for i := range q.Items {
		if q.Items[i].Status == queue.StatusPending {
			pending = &q.Items[i]
			break
		}
	}
	if pending == nil {
		return nil
	}
	if m.handsFreeEnabled() && !m.handsFreeTrusted() {
		_ = queueApplyUpdate(m, func(q *queue.Queue) error { q.PauseQueue(m.now()); return nil })
		m.qNotices = appendNotice(m.qNotices, "queue paused: hands-free batch needs a trusted workspace")
		return m.setStatus("Queue paused: hands-free batch needs a trusted workspace — trust it or review manually")
	}
	base := m.queueConsentBase()
	if ok, reason := q.CanDispatch(pending.ID, base); !ok {
		_ = queueApplyUpdate(m, func(q *queue.Queue) error { q.PauseQueue(m.now()); return nil })
		m.qNotices = appendNotice(m.qNotices, "queue paused before dispatch: "+reason)
		return m.setStatus("Queue paused before dispatch: " + reason + " — press enter to re-authorize")
	}
	// Workspace scope must still be the exact authorized workspace and source
	// runs (when used) must live in that workspace.
	if !m.isDemoExecution() && m.workspace != "" && q.Authorization.Consent.Workspace != "" && m.workspace != q.Authorization.Consent.Workspace {
		_ = queueApplyUpdate(m, func(q *queue.Queue) error { q.PauseQueue(m.now()); return nil })
		reason := "workspace changed since authorization"
		m.qNotices = appendNotice(m.qNotices, "queue paused: "+reason)
		return m.setStatus("Queue paused: " + reason + " — press enter to re-authorize")
	}
	// Branch safety: an intervening branch change is unsafe for the bound batch.
	if m.qLastRun != nil && !m.isDemoExecution() && m.workspace != "" {
		after := git.Observe(context.Background(), m.workspace)
		if after.IsRepo && m.qLastRun.Branch != "" && after.Branch != "" && after.Branch != m.qLastRun.Branch {
			_ = queueApplyUpdate(m, func(q *queue.Queue) error { q.PauseQueue(m.now()); return nil })
			reason := fmt.Sprintf("branch changed from %s to %s", redact.SanitizeLine(m.qLastRun.Branch), redact.SanitizeLine(after.Branch))
			m.qNotices = appendNotice(m.qNotices, "queue paused: "+reason)
			m.stopQueueKeepAwake()
			return m.setStatus("Queue paused: " + reason + " — review before continuing")
		}
	}
	claim, err := m.queueStore().ClaimNext(m.workspace, m.now(), base)
	if err != nil {
		if errors.Is(err, queue.ErrNoEligibleItem) {
			// If another instance claimed or the batch changed, refresh state.
			m.syncQueue()
			return nil
		}
		m.qErr = redact.SanitizeLine(err.Error())
		return m.setError("queue claim: " + err.Error())
	}
	m.syncQueue()
	// Keep the exact claim persisted before any planning/execution side effect.
	claimed := claim
	m.qClaim = &claimed
	configuredAgent := m.agent
	itemLabel := redact.SanitizeLine(claim.ItemID)
	target := m.qLastRun
	if target == nil || !queueRunTerminal(target.Status) {
		target = nil
		if m.run != nil && m.run.Status == state.StatusCompleted {
			target = m.run
		}
	}
	if target != nil {
		// Reuse the existing follow-up refinement path (sanitized source-run
		// evidence + editable brief) while preserving the configured agent
		// policy and queue claim.
		_, cmd := m.applySteerFollowUp(target, claim.Request)
		m.agent = configuredAgent
		if m.qClaim == nil {
			// applySteerFollowUp failed before planning; claim already paused.
			return cmd
		}
		if m.mode != ModeThinking && m.mode != ModeQuestions {
			m.pauseQueueClaim("queued follow-up planning failed to start")
		}
		return tea.Batch(cmd, m.setStatus("Queue item "+itemLabel+" claimed (attempt "+fmt.Sprintf("%d", claim.Attempt)+") — refining follow-up"))
	}
	m.startTask(claim.Request)
	cmd := m.startPlanning(false, claim.Request)
	if m.qClaim != nil && m.mode != ModeThinking && m.mode != ModeQuestions {
		m.pauseQueueClaim("queued request planning failed to start")
	}
	return tea.Batch(cmd, m.setStatus("Queue item "+itemLabel+" claimed (attempt "+fmt.Sprintf("%d", claim.Attempt)+") — planning fresh request"))
}

// queueRevalidateClaim verifies before launching an already-claimed item that
// consent scope, request bytes, and the active claim are still current.
func (m *Model) queueRevalidateClaim() (bool, string) {
	if m.qClaim == nil {
		return true, ""
	}
	if !m.syncQueue() || m.qState == nil {
		return false, "queue unavailable: " + m.qErr
	}
	claim := *m.qClaim
	q := m.qState
	if !q.Armed || q.Paused {
		return false, "queue is paused or disarmed"
	}
	if q.ActiveItemID != claim.ItemID || q.ActiveRunID != claim.RunID {
		return false, "queue claim is stale"
	}
	_, it := q.Find(claim.ItemID)
	if it == nil {
		return false, "queued item disappeared"
	}
	if it.Status != queue.StatusRunning || it.RequestHash != claim.RequestHash {
		return false, "queued request changed after claim"
	}
	if q.Authorization.Consent.ScopeFingerprint() != q.Snapshot(m.queueConsentBase()).ScopeFingerprint() {
		return false, "consent scope changed since authorization"
	}
	return true, ""
}

// pauseQueueClaim pauses the currently claimed item for review and pauses the
// queue so no later item starts. Used when planning/brief review is cancelled.
func (m *Model) pauseQueueClaim(reason string) {
	if m.qClaim == nil {
		return
	}
	claim := *m.qClaim
	m.qClaim = nil
	now := m.now()
	_ = queueApplyUpdate(m, func(q *queue.Queue) error {
		if e := q.PauseOnCondition(claim.ItemID, claim.RunID, reason, queue.Result{Outcome: "paused"}, now); e != nil && !errors.Is(e, queue.ErrStaleCompletion) {
			return e
		}
		q.PauseQueue(now)
		return nil
	})
	m.qNotices = appendNotice(m.qNotices, "queue paused: "+reason)
}

// queueOnClaimAttached records the exact queue origin on a newly created run.
func (m *Model) queueOnClaimAttached(run *state.Run) {
	if run == nil || m.qClaim == nil {
		return
	}
	run.QueueItemID = m.qClaim.ItemID
	run.QueueBatchID = "batch-" + shortHash(m.qClaim.ConsentHash)
	run.QueueOutcome = ""
}

// queueAutoApproveFollowUp launches a claimed queued follow-up immediately
// after hands-free refinement. It still refuses to guess an Auto-routed agent
// and pauses the claim if consent scope or trust changed before launch.
func (m *Model) queueAutoApproveFollowUp() (bool, tea.Cmd) {
	if m.qClaim == nil || m.brief == nil {
		return false, nil
	}
	cp := m.brief.Clone()
	cp.Normalize()
	if err := cp.Validate(); err != nil {
		m.pauseQueueClaim("queued follow-up brief is invalid: " + err.Error())
		return true, m.setError("Queue paused: hands-free queued brief is invalid — press e to edit")
	}
	if !m.isDemoExecution() && m.model == "" {
		m.pauseQueueClaim("queued item needs a destination model")
		return true, m.setError("Hands-free setup needs a destination model — press m to choose one, then approve")
	}
	m.brief = &cp
	m.enterApproval()
	if !m.handsFreeTrusted() {
		m.pauseQueueClaim("hands-free batch needs a trusted workspace")
		return true, m.setStatus("Queue paused: hands-free batch needs a trusted workspace — trust it or review manually")
	}
	if route := m.currentRouting(); route.Mode == routing.ModeAsk {
		m.invalidateApproval("auto agent routing needs fresh discovery")
		m.pauseQueueClaim("auto agent routing needs fresh discovery (" + route.Reason + ")")
		return true, tea.Batch(m.setStatus("Auto agent routing needs fresh discovery ("+route.Reason+") — refreshing; review /queue"), m.discoverAgentsCmd())
	}
	if ok, reason := m.queueRevalidateClaim(); !ok {
		m.pauseQueueClaim(reason)
		return true, m.setError("Queue item paused: " + reason + " — review in /queue and re-authorize")
	}
	consentHash := m.approvalHash
	if !m.handsFreeEnabled() || !m.handsFreeTrusted() || consentHash == "" || consentHash != m.approvalFingerprint() {
		m.invalidateApproval("hands-free consent changed before launch")
		m.pauseQueueClaim("hands-free consent changed before launch")
		return true, m.setStatus("Hands-free consent changed — queue paused for review")
	}
	m.tickSeq++
	return true, tea.Batch(m.setStatus("Queued follow-up — brief auto-approved; running"), m.startRun(m.tickSeq))
}

// enqueueAuthorizedLiveFollowUp persists an active-run follow-up request and, in
// one atomic queue update, authorizes the finite pending batch and arms it so
// dispatch happens automatically after authoritative predecessor finalization.
// The request is persisted before any planning or execution side effect.
func (m *Model) enqueueAuthorizedLiveFollowUp(request string) (queue.Item, *queue.Queue, queue.Consent, error) {
	now := m.now()
	base := m.queueConsentBase()
	var item queue.Item
	var snap queue.Consent
	updated, err := m.queueStore().Update(m.workspace, func(q *queue.Queue) error {
		it, e := q.Enqueue(request, now)
		if e != nil {
			return e
		}
		item = it
		snap = q.Authorize(base, now)
		q.StopAfterCurrent = false
		q.ResumeQueue(now)
		q.SetArmed(true, now)
		return nil
	})
	if err != nil {
		m.qErr = redact.SanitizeLine(err.Error())
		return item, nil, snap, err
	}
	m.qState = updated
	m.qWorkspace = m.workspace
	m.qErr = ""
	m.clampQueueIdx()
	return item, updated, snap, nil
}

// queueSnippet condenses a queued request for one-line status/order display.
func queueSnippet(request string, maxWidth int) string {
	s := strings.Join(strings.Fields(redact.Clean(request)), " ")
	if maxWidth > 0 {
		s = clipPlain(s, maxWidth)
	}
	return s
}

func (m *Model) queueItemIsRunning(it queue.Item) bool {
	if !m.running {
		return false
	}
	if m.activeRun != nil && m.activeRun.QueueItemID != "" && m.activeRun.QueueItemID == it.ID {
		return true
	}
	if m.run != nil && m.run.QueueItemID != "" && m.run.QueueItemID == it.ID {
		return true
	}
	return false
}

// queueHasLiveWork reports whether the queue has anything worth surfacing on
// run/follow-up screens: waiting, starting/running, paused, or needs-attention
// items. Fully succeeded/cancelled batches stay in /queue history.
func (m *Model) queueHasLiveWork(q *queue.Queue) bool {
	if q == nil {
		return false
	}
	for _, it := range q.Items {
		switch it.Status {
		case queue.StatusPending, queue.StatusRunning, queue.StatusPaused:
			return true
		case queue.StatusFailed:
			if it.NeedsReview {
				return true
			}
		}
		if it.NeedsReview {
			return true
		}
	}
	return false
}

// queueStatusSummaryText renders count, FIFO order, starting/running state,
// needs-attention items, authorization, and pause state in plain language.
func (m *Model) queueStatusSummaryText(q *queue.Queue) string {
	if q == nil || len(q.Items) == 0 {
		return ""
	}
	var running, waiting, attention []string
	for _, it := range q.Items {
		snip := queueSnippet(it.Request, 42)
		switch it.Status {
		case queue.StatusRunning:
			state := "starting"
			if m.queueItemIsRunning(it) {
				state = "running"
			}
			running = append(running, fmt.Sprintf("%s #%s: %s", state, redact.SanitizeLine(it.ID), snip))
		case queue.StatusPending:
			waiting = append(waiting, snip)
		case queue.StatusPaused:
			reason := strings.TrimSpace(it.NeedsReviewReason)
			if reason == "" {
				reason = "paused for review"
			}
			attention = append(attention, fmt.Sprintf("#%s %s — %s", redact.SanitizeLine(it.ID), snip, redact.SanitizeLine(reason)))
		case queue.StatusFailed:
			if it.NeedsReview || it.NeedsReviewReason != "" {
				reason := strings.TrimSpace(it.NeedsReviewReason)
				if reason == "" {
					reason = "failed; retry or skip"
				}
				attention = append(attention, fmt.Sprintf("#%s %s — %s", redact.SanitizeLine(it.ID), snip, redact.SanitizeLine(reason)))
			}
		default:
			if it.NeedsReview {
				attention = append(attention, fmt.Sprintf("#%s %s — %s", redact.SanitizeLine(it.ID), snip, redact.SanitizeLine(orDash(it.NeedsReviewReason))))
			}
		}
	}
	parts := make([]string, 0, 6)
	if len(running) > 0 {
		parts = append(parts, strings.Join(running, " · "))
	}
	if len(waiting) > 0 {
		limit := 4
		shown := waiting
		if len(shown) > limit {
			shown = shown[:limit]
		}
		listed := make([]string, 0, len(shown))
		for i, snip := range shown {
			listed = append(listed, fmt.Sprintf("#%d %s", i+1, snip))
		}
		line := fmt.Sprintf("%d waiting in order: %s", len(waiting), strings.Join(listed, " → "))
		if len(waiting) > limit {
			line += fmt.Sprintf(" … +%d more", len(waiting)-limit)
		}
		parts = append(parts, line)
	} else if len(running) == 0 && len(attention) == 0 {
		parts = append(parts, "no follow-ups waiting")
	}
	if len(attention) > 0 {
		parts = append(parts, fmt.Sprintf("%d needs attention: %s", len(attention), strings.Join(attention, " · ")))
	}
	if q.Paused {
		if len(attention) > 0 {
			parts = append(parts, "queue paused")
		} else {
			parts = append(parts, "queue paused — needs attention")
		}
	}
	if q.StopAfterCurrent {
		parts = append(parts, "stops after current")
	}
	if q.Armed {
		parts = append(parts, "authorized")
	} else {
		parts = append(parts, "not authorized — review /queue")
	}
	return strings.Join(parts, " · ")
}

// queueNeedsAttention reports whether any visible queue state requires operator
// review (paused queue/item or a needs-review item).
func queueNeedsAttention(q *queue.Queue) bool {
	if q == nil {
		return false
	}
	if q.Paused {
		return true
	}
	for _, it := range q.Items {
		if it.Status == queue.StatusPaused || it.NeedsReview || it.NeedsReviewReason != "" {
			return true
		}
	}
	return false
}

// queuePendingCount counts waiting requests in the current queue snapshot.
func queuePendingCount(q *queue.Queue) int {
	if q == nil {
		return 0
	}
	n := 0
	for _, it := range q.Items {
		if it.Status == queue.StatusPending || it.Status == queue.StatusPaused {
			n++
		}
	}
	return n
}

// queueStatusViewLines returns wrapped, bounded status lines for run/follow-up
// views when there is live queued follow-up work.
func (m *Model) queueStatusViewLines(width int) []string {
	if m.qState == nil || !m.queueHasLiveWork(m.qState) {
		return nil
	}
	summary := m.queueStatusSummaryText(m.qState)
	if strings.TrimSpace(summary) == "" {
		return nil
	}
	return wrapPlain("Follow-ups: "+summary, max(20, width))
}

// ---- Views ----

func queueStatusGlyph(status queue.Status) string {
	switch status {
	case queue.StatusPending:
		return "○"
	case queue.StatusRunning:
		return "●"
	case queue.StatusSucceeded:
		return "✓"
	case queue.StatusFailed:
		return "✕"
	case queue.StatusSkipped:
		return "↷"
	case queue.StatusPaused:
		return "⏸"
	case queue.StatusCancelled:
		return "◆"
	}
	return "·"
}

func (m *Model) queueStateSummary(q *queue.Queue) string {
	if q == nil {
		return "no queue"
	}
	sum := q.Summary()
	c := sum.Counts
	parts := []string{
		fmt.Sprintf("total %d", c.Total),
		fmt.Sprintf("○ pending %d", c.Pending),
		fmt.Sprintf("● running %d", c.Running),
		fmt.Sprintf("✓ done %d", c.Succeeded),
		fmt.Sprintf("✕ failed %d", c.Failed),
	}
	if c.Skipped > 0 {
		parts = append(parts, fmt.Sprintf("↷ skipped %d", c.Skipped))
	}
	if c.Paused > 0 {
		parts = append(parts, fmt.Sprintf("⏸ paused %d", c.Paused))
	}
	if c.Cancelled > 0 {
		parts = append(parts, fmt.Sprintf("◆ cancelled %d", c.Cancelled))
	}
	parts = append(parts, fmt.Sprintf("authorized %d", c.Authorized))
	return strings.Join(parts, " · ")
}

func (m *Model) queueCardLines(it queue.Item, idx int, selected bool, width int) []string {
	var out []string
	sel := "  "
	if selected {
		sel = "▸ "
	}
	status := queueStatusGlyph(it.Status) + " " + string(it.Status)
	header := fmt.Sprintf("%s#%d %s · %s · attempts %d/%d", sel, idx+1, redact.SanitizeLine(it.ID), status, it.Attempts, effectiveQueueAttempts(it))
	if it.RunID != "" {
		header += " · run " + redact.SanitizeLine(it.RunID)
	}
	if it.NeedsReview && it.NeedsReviewReason != "" {
		header += " · needs review"
	}
	if selected {
		out = append(out, m.st.Selected.Render(clipPlain(header, width)))
	} else {
		out = append(out, m.st.Text.Render(clipPlain(header, width)))
	}
	reqLines := wrapPlain(redact.Clean(it.Request), max(8, width-4))
	if len(reqLines) > 3 {
		reqLines = reqLines[:3]
		reqLines[2] = clipPlain(reqLines[2]+"…", max(8, width-4))
	}
	for _, l := range reqLines {
		out = append(out, m.st.Muted.Render("    "+l))
	}
	if it.CanRemovePending() {
		out = append(out, m.st.Subtle.Render(clipPlain("    [d] remove", width)))
	}
	meta := []string{}
	if it.NeedsReviewReason != "" {
		meta = append(meta, "▲ "+redact.SanitizeLine(it.NeedsReviewReason))
	}
	if it.Outcome != "" {
		meta = append(meta, "outcome "+redact.SanitizeLine(it.Outcome))
	}
	if it.Error != "" {
		meta = append(meta, "error "+redact.SanitizeLine(it.Error))
	}
	if it.Summary != "" {
		meta = append(meta, "summary "+redact.Clean(it.Summary))
	}
	if it.TestsSummary != "" {
		meta = append(meta, "tests "+redact.SanitizeLine(it.TestsSummary))
	}
	if it.GitSummary != "" {
		meta = append(meta, "git "+redact.SanitizeLine(it.GitSummary))
	}
	if len(meta) > 0 {
		for _, line := range wrapPlain(strings.Join(meta, " · "), max(8, width-4)) {
			out = append(out, m.st.Subtle.Render(clipPlain("    "+line, width)))
		}
	}
	out = append(out, "")
	return out
}

func effectiveQueueAttempts(it queue.Item) int {
	if it.MaxAttempts <= 0 {
		return queue.DefaultMaxAttempt
	}
	return it.MaxAttempts
}

func (m *Model) viewQueue() string {
	width := max(20, m.w)
	body := []string{m.st.Title.Render("Follow-up queue")}
	q := m.qState
	if q == nil {
		body = append(body, m.st.Muted.Render("Queue unavailable."))
		return m.frame(body, "esc back")
	}
	body = append(body, m.st.Text.Render(clipPlain(m.queueStateSummary(q), width)))
	stateBits := []string{}
	if q.Armed {
		stateBits = append(stateBits, "armed")
	} else {
		stateBits = append(stateBits, "disarmed")
	}
	if q.Paused {
		stateBits = append(stateBits, "paused")
	}
	if q.StopAfterCurrent {
		stateBits = append(stateBits, "stop after current")
	}
	if q.ActiveItemID != "" {
		stateBits = append(stateBits, "active "+redact.SanitizeLine(q.ActiveItemID))
	}
	if len(q.Authorization.AuthorizedIDs) > 0 {
		stateBits = append(stateBits, fmt.Sprintf("consent %s (%d bound)", shortHash(q.Authorization.AuthorizedFingerprint), len(q.Authorization.AuthorizedIDs)))
	}
	body = append(body, m.st.Subtle.Render(clipPlain(strings.Join(stateBits, " · "), width)))
	body = append(body, m.st.Muted.Render(clipPlain("workspace "+redact.SanitizeLine(q.Workspace), width)))
	body = append(body, m.st.Muted.Render(clipPlain("mode "+m.queueModeLabel()+" · "+m.queueKeepAwakeLine(), width)))
	if m.qErr != "" {
		body = append(body, m.st.Danger.Render(clipPlain("✕ "+m.qErr, width)))
	}
	for _, n := range qNoticesTail(m.qNotices, 1) {
		body = append(body, m.st.Warning.Render(clipPlain("▲ "+redact.SanitizeLine(n), width)))
	}
	if m.queueBatchComplete() {
		for _, l := range wrapPlain("Batch summary: "+m.queueBatchSummaryText(q), width) {
			body = append(body, m.st.Success.Render(l))
		}
		sum := q.Summary()
		if len(sum.NextActions) > 0 && strings.Contains(m.qNotices[lastNoticeIdx(m.qNotices)], "batch complete") {
			for _, l := range wrapPlain("Next: "+sum.NextActions[0], width) {
				body = append(body, m.st.Subtle.Render(l))
			}
		}
	}
	body = append(body, "")
	if len(q.Items) == 0 {
		body = append(body, m.st.Muted.Render("No queued follow-ups yet — press a to add one while a run is active."))
		body = append(body, m.st.Subtle.Render("Queued requests never interrupt the active run; authorize the finite batch before dispatch."))
		return m.frame(body, "a add · esc back · K keep-awake")
	}
	m.clampQueueIdx()
	avail := m.bodyHeight() - len(body)
	if avail < 3 {
		avail = 3
	}
	// Build all cards, then include the window that keeps the selected card
	// visible. Card heights vary with wrapped request/summary lines.
	cards := make([][]string, len(q.Items))
	for i, it := range q.Items {
		cards[i] = m.queueCardLines(it, i, i == m.qIdx, width)
	}
	start := m.qIdx
	used := len(cards[m.qIdx])
	if used > avail {
		used = avail
	}
	for start > 0 {
		h := len(cards[start-1])
		if used+h > avail {
			break
		}
		used += h
		start--
	}
	m.qZones = nil
	shown := 0
	for i := start; i < len(cards) && shown < avail; i++ {
		card := cards[i]
		if shown+len(card) > avail {
			card = card[:max(1, avail-shown)]
		}
		for _, l := range card {
			body = append(body, l)
			shown++
		}
		y := 2 + len(body) - len(card)
		m.qZones = append(m.qZones, clickZone{Y0: y, Y1: y + len(card) - 1, X0: 0, X1: width - 1, Kind: "queue-item", Index: i})
	}
	return m.frame(body, "a add · enter authorize next · e edit · d remove pending · [ ] reorder · p pause · c cancel · x clear · r reload · esc back")
}

func lastNoticeIdx(notices []string) int {
	if len(notices) == 0 {
		return 0
	}
	return len(notices) - 1
}

func qNoticesTail(notices []string, n int) []string {
	if len(notices) <= n {
		return notices
	}
	return notices[len(notices)-n:]
}

func appendNotice(notices []string, msg string) []string {
	msg = redact.SanitizeLine(strings.TrimSpace(msg))
	if msg == "" {
		return notices
	}
	for _, existing := range notices {
		if existing == msg {
			return notices
		}
	}
	notices = append(notices, msg)
	if len(notices) > 8 {
		notices = notices[len(notices)-8:]
	}
	return notices
}

func (m *Model) queueModeLabel() string {
	if m.handsFreeEnabled() {
		return "hands-free batch (refine + run sequentially after each success)"
	}
	return "manual review batch (refine next after success, then pause for approval)"
}

func (m *Model) viewQueueInput() string {
	title := "Add queued follow-up"
	if m.mode == ModeQueueEdit {
		title = "Edit queued follow-up · " + redact.SanitizeLine(m.qEditID)
	}
	body := []string{m.st.Title.Render(title)}
	body = append(body, m.st.Muted.Render("Queued without interrupting the active run; request edits require fresh batch authorization."))
	body = append(body, "")
	body = append(body, strings.Split(m.qComposer.View(m.st), "\n")...)
	if m.qComposer.Value() == "" {
		body = append(body, m.st.Subtle.Render("Examples: fix the failing test · add Unicode input validation · update docs for the queue"))
	}
	body = append(body, "")
	body = append(body, m.st.Subtle.Render("Requests are sanitized/redacted and persisted atomically before any side effect."))
	return m.frame(body, "enter save · esc back · ctrl+u clear")
}

func (m *Model) viewQueueConsent() string {
	width := max(20, m.w)
	q := m.qState
	body := []string{m.st.Title.Render("Authorize follow-up batch")}
	if q == nil {
		body = append(body, m.st.Muted.Render("Queue unavailable."))
		return m.frame(body, "esc back")
	}
	base := m.queueConsentBase()
	snap := q.Snapshot(base)
	body = append(body, m.st.Text.Render(clipPlain(fmt.Sprintf("%d pending request(s) will be bound by exact bytes and order", len(snap.Pending)), width)))
	body = append(body, m.st.Subtle.Render(clipPlain("Later additions, edits, reorders, or scope changes require fresh authorization.", width)))
	body = append(body, "")
	body = append(body, m.st.Heading.Render("Pending requests"))
	for i, p := range snap.Pending {
		header := fmt.Sprintf("%d. %s", i+1, redact.SanitizeLine(p.ID))
		body = append(body, m.st.Text.Render(clipPlain(header, width)))
		for _, l := range wrapPlain(redact.Clean(p.Request), max(8, width-4)) {
			body = append(body, m.st.Muted.Render("   "+l))
		}
	}
	body = append(body, m.st.Heading.Render("Execution scope"))
	scopeRows := []struct{ label, val string }{
		{"Workspace", redact.SanitizeLine(base.Workspace)},
		{"Planner", base.Planner},
		{"Planner model", orDash(base.PlannerModel)},
		{"Executor", base.Executor},
		{"Destination model", base.ExecutorModel},
		{"Agent policy", base.AgentPolicy + queueResolvedSuffix(base)},
		{"Permissions", base.Permissions},
		{"Git policy", base.GitPolicy},
		{"Delegation", onOff(base.Delegation)},
		{"Concurrency", fmt.Sprintf("%d (0 = OpenCode default)", base.Concurrency)},
		{"Context", fmt.Sprintf("%d selected file(s)", len(m.selectedContextPaths()))},
		{"Trust", trustLabel(m.svc != nil && m.svc.Trusted)},
		{"Batch mode", m.queueModeLabel()},
		{"Keep-awake", m.queueKeepAwakeLine()},
	}
	for _, row := range scopeRows {
		line := row.label + ": " + row.val
		for j, l := range wrapPlain(line, width) {
			if j == 0 {
				prefix := l
				if len(l) >= len(row.label)+2 {
					prefix = m.st.Muted.Render(row.label+": ") + m.st.Text.Render(l[len(row.label)+2:])
				}
				body = append(body, prefix)
			} else {
				body = append(body, m.st.Text.Render(l))
			}
		}
	}
	g := wrapPlain("Keep-awake: "+keepawakeGuidance(), width)
	body = append(body, m.st.Subtle.Render(strings.Join(g, " ")))
	body = append(body, "")
	body = append(body, m.st.Accent.Render("enter authorize & queue next · K toggle keep-awake · esc back"))
	// Simple line-based scroll for small terminals.
	mh := m.bodyHeight()
	win, off := viewport(body, m.qConsentScroll, mh)
	m.qConsentScroll = off
	if len(win) > 0 && m.qConsentScroll < len(body)-mh {
		win[len(win)-1] = m.st.Subtle.Render(clipPlain("↓ more below — pgdown to scroll", max(8, width)))
	}
	return m.frame(win, "enter authorize batch · pgup/pgdn scroll · K keep-awake · esc back")
}

func queueResolvedSuffix(base queue.Consent) string {
	if base.ResolvedAgent == "" {
		return " (resolved per request)"
	}
	return " (" + base.ResolvedAgent + ")"
}

func trustLabel(trusted bool) string {
	if trusted {
		return "trusted"
	}
	return "not trusted (repository settings ignored)"
}

func keepawakeGuidance() string { return keepawake.Guidance }

func (m *Model) viewQueueClear() string {
	width := max(20, m.w)
	body := []string{m.st.Title.Render("Clear queue · choose scope")}
	body = append(body, m.st.Muted.Render("Clearing removes only the selected scope; a running item is cancelled first for All."))
	body = append(body, "")
	m.qClearZones = nil
	for i, opt := range queueClearScopes {
		sel := "  "
		if i == m.qClearIdx {
			sel = "▸ "
		}
		line := clipPlain(sel+opt.label+" — "+opt.desc, width)
		y := 2 + len(body)
		m.qClearZones = append(m.qClearZones, clickZone{Y0: y, Y1: y, X0: 0, X1: width - 1, Kind: "clear-scope", Index: i})
		if i == m.qClearIdx {
			body = append(body, m.st.Selected.Render(line))
		} else {
			body = append(body, m.st.Text.Render(line))
		}
	}
	return m.frame(body, "up/down scope · enter clear · esc back")
}

// ---- event hash helper ----

func queueRunTerminal(s state.Status) bool {
	switch s {
	case state.StatusCompleted, state.StatusIncomplete, state.StatusFailed, state.StatusCancelled, state.StatusInterrupted:
		return true
	}
	return false
}

func eventHashShort(s string) string {
	const keep = 12
	if len(s) < keep {
		return s
	}
	return s[:keep]
}

var _ = filepath.Separator
var _ = settings.AgentAuto
