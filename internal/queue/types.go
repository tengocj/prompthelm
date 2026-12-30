// Package queue implements a durable, atomic, FIFO follow-up queue for user
// requests. It is independent of the TUI's transient step queue.
//
// The package has two layers:
//
//   - Queue is a pure in-memory state machine. Methods validate and mutate the
//     queue and never touch the filesystem.
//   - Store persists a Queue per workspace using atomic writes and an exclusive
//     workspace lock. Store.Update loads, mutates, sanitizes and writes while
//     holding the lock, so callers can persist a transition (for example a
//     claim) before performing side effects.
//
// Consent is an explicit snapshot of the exact pending requests plus the
// execution scope (workspace, planner/executor, policy...). Authorization binds
// an exact finite batch; dispatch revalidates both scope and request hashes.
package queue

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Status is the lifecycle state of a queued follow-up item.
type Status string

const (
	StatusPending   Status = "pending"
	StatusRunning   Status = "running"
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
	StatusSkipped   Status = "skipped"
	StatusPaused    Status = "paused"
	StatusCancelled Status = "cancelled"
)

// Terminal reports whether the status is final for batch display purposes.
func (s Status) Terminal() bool {
	switch s {
	case StatusSucceeded, StatusFailed, StatusSkipped, StatusCancelled:
		return true
	}
	return false
}

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	switch s {
	case StatusPending, StatusRunning, StatusSucceeded, StatusFailed, StatusSkipped, StatusPaused, StatusCancelled:
		return true
	}
	return false
}

// Bounds and defaults.
const (
	Version           = 1
	DefaultMaxItems   = 50
	MaxItemsLimit     = 200
	DefaultMaxAttempt = 3
	MaxAttemptsLimit  = 10
	MaxRequestBytes   = 8 * 1024
	MaxTextBytes      = 4 * 1024
	MaxSummaryBytes   = 4 * 1024
	MaxFileBytes      = 1 << 20 // 1 MiB persisted queue file cap
	MaxStaleNotices   = 20
)

// Sentinel errors returned by queue operations.
var (
	ErrEmptyRequest    = errors.New("queue: request is empty")
	ErrRequestTooLarge = errors.New("queue: request too large")
	ErrQueueFull       = errors.New("queue: queue is full")
	ErrNotFound        = errors.New("queue: item not found")
	ErrItemRunning     = errors.New("queue: item is running")
	ErrInvalidStatus   = errors.New("queue: invalid item status for operation")
	ErrNotAuthorized   = errors.New("queue: item not authorized")
	ErrConsentMismatch = errors.New("queue: consent changed since authorization")
	ErrAttemptsExhaust = errors.New("queue: max attempts reached")
	ErrStaleCompletion = errors.New("queue: stale completion (run id mismatch)")
	ErrNoEligibleItem  = errors.New("queue: no eligible item")
	ErrLocked          = errors.New("queue: workspace locked")
	ErrCorruptQueue    = errors.New("queue: corrupt queue file")
	ErrQueueTooLarge   = errors.New("queue: file exceeds size limit")
	ErrInvalidItemID   = errors.New("queue: invalid item id")
	ErrMoveOutOfRange  = errors.New("queue: move out of range")
	ErrInvalidMaxItems = errors.New("queue: invalid max items")
)

// PendingRequest is one exact pending request captured in a consent snapshot.
type PendingRequest struct {
	ID      string `json:"id"`
	Request string `json:"request"`
	Hash    string `json:"hash"`
}

// Consent is the execution scope + exact pending request bytes that a user
// authorizes. Pending/PendingFingerprint are filled by Queue.Snapshot; callers
// typically build the base scope fields and let the queue complete the rest.
type Consent struct {
	Workspace          string           `json:"workspace"`
	Planner            string           `json:"planner"`
	PlannerModel       string           `json:"planner_model"`
	ExecutorModel      string           `json:"executor_model"`
	Executor           string           `json:"executor"`
	AgentPolicy        string           `json:"agent_policy"`
	ResolvedAgent      string           `json:"resolved_agent"`
	AgentRationale     string           `json:"agent_rationale"`
	Permissions        string           `json:"permissions"`
	GitPolicy          string           `json:"git_policy"`
	Delegation         bool             `json:"delegation"`
	Concurrency        int              `json:"concurrency"`
	ContextRoot        string           `json:"context_root,omitempty"`
	RunRoot            string           `json:"run_root,omitempty"`
	ConsentGeneration  uint64           `json:"consent_generation,omitempty"`
	Pending            []PendingRequest `json:"pending"`
	PendingCount       int              `json:"pending_count"`
	PendingFingerprint string           `json:"pending_fingerprint"`
}

// Item is one ordered follow-up request in the queue.
type Item struct {
	ID                string    `json:"id"`
	Request           string    `json:"request"`
	RequestHash       string    `json:"request_hash"`
	Status            Status    `json:"status"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
	StartedAt         time.Time `json:"started_at,omitempty"`
	EndedAt           time.Time `json:"ended_at,omitempty"`
	RunID             string    `json:"run_id,omitempty"`
	RunGeneration     uint64    `json:"run_generation,omitempty"`
	Outcome           string    `json:"outcome,omitempty"`
	Summary           string    `json:"summary,omitempty"`
	Error             string    `json:"error,omitempty"`
	Attempts          int       `json:"attempts,omitempty"`
	MaxAttempts       int       `json:"max_attempts"`
	NeedsReview       bool      `json:"needs_review,omitempty"`
	NeedsReviewReason string    `json:"needs_review_reason,omitempty"`
	SourceRunID       string    `json:"source_run_id,omitempty"`
	PlanHash          string    `json:"plan_hash,omitempty"`
	BriefHash         string    `json:"brief_hash,omitempty"`
	PromptHash        string    `json:"prompt_hash,omitempty"`
	TestsSummary      string    `json:"tests_summary,omitempty"`
	GitSummary        string    `json:"git_summary,omitempty"`
	TokenSummary      string    `json:"token_summary,omitempty"`
	ConsentHash       string    `json:"consent_hash,omitempty"`
	AuthorizedAt      time.Time `json:"authorized_at,omitempty"`
	LastClaimAt       time.Time `json:"last_claim_at,omitempty"`
}

// RequestHash hashes exact request bytes.
func RequestHash(request string) string {
	sum := sha256.Sum256([]byte(request))
	return hex.EncodeToString(sum[:])
}

func hashJSON(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Prepared returns a copy with derived fingerprint fields computed. It is used
// before hashing so callers cannot accidentally hash stale derived fields.
func (c Consent) Prepared() Consent {
	cp := c
	// Truncate base strings deterministically? Scope strings are hashed as-is;
	// callers are expected to pass clean values.
	cp.PendingCount = len(cp.Pending)
	cp.PendingFingerprint = hashJSON(cp.Pending)
	return cp
}

// Fingerprint returns the SHA-256 hex digest of the canonical JSON encoding of
// the consent, including its exact ordered pending requests.
func (c Consent) Fingerprint() string {
	return hashJSON(c.Prepared())
}

// ScopeFingerprint hashes the consent excluding pending items.
func (c Consent) ScopeFingerprint() string {
	cp := c.Prepared()
	cp.Pending = nil
	cp.PendingCount = 0
	cp.PendingFingerprint = ""
	return hashJSON(cp)
}

// Authorization records the exact finite batch approved by the user.
type Authorization struct {
	AuthorizedIDs         []string          `json:"authorized_ids,omitempty"`
	AuthorizedFingerprint string            `json:"authorized_fingerprint,omitempty"`
	AuthorizedAt          time.Time         `json:"authorized_at,omitempty"`
	ConsentHash           string            `json:"consent_hash,omitempty"`
	Consent               Consent           `json:"consent,omitempty"`
	ItemHashes            map[string]string `json:"item_hashes,omitempty"`
}

// StaleNotice records an ignored completion for a mismatched run id/gen.
type StaleNotice struct {
	ItemID       string    `json:"item_id"`
	RunID        string    `json:"run_id"`
	Generation   uint64    `json:"generation,omitempty"`
	ActiveRunID  string    `json:"active_run_id,omitempty"`
	ActiveItemID string    `json:"active_item_id,omitempty"`
	ReceivedAt   time.Time `json:"received_at"`
	Reason       string    `json:"reason"`
}

// Queue is the persisted per-workspace follow-up queue.
type Queue struct {
	Version          int           `json:"version"`
	Workspace        string        `json:"workspace"`
	CreatedAt        time.Time     `json:"created_at"`
	UpdatedAt        time.Time     `json:"updated_at"`
	Armed            bool          `json:"armed"`
	Paused           bool          `json:"paused"`
	StopAfterCurrent bool          `json:"stop_after_current,omitempty"`
	ActiveItemID     string        `json:"active_item_id,omitempty"`
	ActiveRunID      string        `json:"active_run_id,omitempty"`
	Generation       uint64        `json:"generation"`
	NextSeq          int64         `json:"next_seq"`
	MaxItems         int           `json:"max_items,omitempty"`
	Items            []Item        `json:"items"`
	Authorization    Authorization `json:"authorization,omitempty"`
	LastConsent      Consent       `json:"last_consent,omitempty"`
	Stale            []StaleNotice `json:"stale,omitempty"`
}

// CanRemovePending reports whether the item is still queued and has not
// started executing. Pending items and items paused before any attempt are
// removable; running and started/terminal items are not.
func (it Item) CanRemovePending() bool {
	switch it.Status {
	case StatusPending:
		return true
	case StatusPaused:
		return it.Attempts == 0 && it.RunID == "" && it.StartedAt.IsZero()
	}
	return false
}

// Result is the outcome supplied when a running item completes or fails.
type Result struct {
	Outcome      string
	Summary      string
	Error        string
	TestsSummary string
	GitSummary   string
	TokenSummary string
	PlanHash     string
	BriefHash    string
	PromptHash   string
	SourceRunID  string
}

// Claim describes the item atomically claimed for execution.
type Claim struct {
	ItemID      string `json:"item_id"`
	RunID       string `json:"run_id"`
	Generation  uint64 `json:"generation"`
	Attempt     int    `json:"attempt"`
	Request     string `json:"request"`
	RequestHash string `json:"request_hash"`
	ConsentHash string `json:"consent_hash"`
}

// CancelScope selects what Cancel cancels.
type CancelScope string

const (
	CancelItem  CancelScope = "item"
	CancelBatch CancelScope = "batch"
)

// ClearScope selects which items Clear removes.
type ClearScope string

const (
	ClearCompleted ClearScope = "completed" // succeeded + skipped
	ClearFailed    ClearScope = "failed"
	ClearTerminal  ClearScope = "terminal" // all terminal items
	ClearAll       ClearScope = "all"      // everything; running is cancelled first
)

// Counts aggregates item status counts.
type Counts struct {
	Total      int `json:"total"`
	Pending    int `json:"pending"`
	Running    int `json:"running"`
	Succeeded  int `json:"succeeded"`
	Failed     int `json:"failed"`
	Skipped    int `json:"skipped"`
	Paused     int `json:"paused"`
	Cancelled  int `json:"cancelled"`
	Authorized int `json:"authorized"`
}

// ItemSummary is the display projection of one item.
type ItemSummary struct {
	ID           string    `json:"id"`
	Request      string    `json:"request"`
	Status       Status    `json:"status"`
	Attempts     int       `json:"attempts"`
	MaxAttempts  int       `json:"max_attempts"`
	RunID        string    `json:"run_id,omitempty"`
	Outcome      string    `json:"outcome,omitempty"`
	Summary      string    `json:"summary,omitempty"`
	Error        string    `json:"error,omitempty"`
	NeedsReview  bool      `json:"needs_review,omitempty"`
	ReviewReason string    `json:"review_reason,omitempty"`
	TestsSummary string    `json:"tests_summary,omitempty"`
	GitSummary   string    `json:"git_summary,omitempty"`
	TokenSummary string    `json:"token_summary,omitempty"`
	Authorized   bool      `json:"authorized"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	EndedAt      time.Time `json:"ended_at,omitempty"`
}

// Summary is the batch/live/history display projection of a queue.
type Summary struct {
	Workspace        string        `json:"workspace"`
	GeneratedAt      time.Time     `json:"generated_at"`
	Armed            bool          `json:"armed"`
	Paused           bool          `json:"paused"`
	StopAfterCurrent bool          `json:"stop_after_current"`
	ActiveItemID     string        `json:"active_item_id,omitempty"`
	ActiveRunID      string        `json:"active_run_id,omitempty"`
	Counts           Counts        `json:"counts"`
	Items            []ItemSummary `json:"items"`
	Live             []ItemSummary `json:"live"`
	History          []ItemSummary `json:"history"`
	TestsSummary     string        `json:"tests_summary,omitempty"`
	GitSummary       string        `json:"git_summary,omitempty"`
	TokenSummary     string        `json:"token_summary,omitempty"`
	NextActions      []string      `json:"next_actions"`
}

// Err wraps a sentinel with context.
func wrap(sentinel error, format string, args ...any) error {
	return fmt.Errorf("%w: %s", sentinel, fmt.Sprintf(format, args...))
}
