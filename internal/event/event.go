// Package event defines the provider-neutral event and usage model shared by
// planners, the executor, run state, and the terminal UI.
package event

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Type classifies a normalized run event. Events describe what was observed;
// they never imply unreported progress percentages or hidden reasoning.
type Type string

const (
	RunStarted        Type = "run_started"
	RunCompleted      Type = "run_completed"
	RunFailed         Type = "run_failed"
	RunCancelled      Type = "run_cancelled"
	SessionStarted    Type = "session_started"
	StepStarted       Type = "step_started"
	StepCompleted     Type = "step_completed"
	AgentStarted      Type = "agent_started"
	AgentCompleted    Type = "agent_completed"
	Text              Type = "text"
	Reasoning         Type = "reasoning"
	ToolStarted       Type = "tool_started"
	ToolCompleted     Type = "tool_completed"
	ToolFailed        Type = "tool_failed"
	PermissionAsked   Type = "permission_asked"
	PermissionReplied Type = "permission_replied"
	Retry             Type = "retry"
	BackgroundWait    Type = "background_wait"
	TypeUsage         Type = "usage"
	Error             Type = "error"
	Info              Type = "info"
	FileChange        Type = "file_change"
	Commit            Type = "commit"
	TestResult        Type = "test_result"
)

// Event is one normalized item in a run's activity timeline.
type Event struct {
	ID       string         `json:"id,omitempty"`
	RunID    string         `json:"run_id,omitempty"`
	Seq      int            `json:"seq,omitempty"`
	Time     time.Time      `json:"time"`
	Type     Type           `json:"type"`
	Source   string         `json:"source,omitempty"`
	AgentID  string         `json:"agent_id,omitempty"`
	ParentID string         `json:"parent_id,omitempty"`
	Name     string         `json:"name,omitempty"`
	Status   string         `json:"status,omitempty"`
	Text     string         `json:"text,omitempty"`
	Data     map[string]any `json:"data,omitempty"`
	Usage    *Usage         `json:"usage,omitempty"`
	Reported bool           `json:"reported,omitempty"`
	Verified bool           `json:"verified,omitempty"`
}

// DedupKey returns a stable key used to drop duplicate provider events.
// Providers that supply an explicit event ID use it; otherwise a hash of the
// semantic event fields (including timestamp, payload data, and usage) is used
// so distinct observations that share visible text are not collapsed.
func (e Event) DedupKey() string {
	if id := strings.TrimSpace(e.ID); id != "" {
		return id
	}
	timeKey := ""
	if !e.Time.IsZero() {
		timeKey = e.Time.UTC().Format(time.RFC3339Nano)
	}
	dataKey := ""
	if len(e.Data) > 0 {
		if b, err := json.Marshal(e.Data); err == nil {
			dataKey = string(b)
		} else {
			dataKey = fmt.Sprintf("%v", e.Data)
		}
	}
	usageKey := ""
	if e.Usage != nil {
		if b, err := json.Marshal(e.Usage); err == nil {
			usageKey = string(b)
		} else {
			usageKey = fmt.Sprintf("%+v", *e.Usage)
		}
	}
	reported, verified := "0", "0"
	if e.Reported {
		reported = "1"
	}
	if e.Verified {
		verified = "1"
	}
	parts := []string{
		string(e.Type), e.Source, e.AgentID, e.ParentID, e.Name, e.Status, e.Text,
		timeKey, dataKey, usageKey, reported, verified,
	}
	return "h:" + Hash(parts...)
}

// StableID builds a deterministic identifier from parts.
func StableID(parts ...string) string {
	return Hash(parts...)
}

// Hash returns a short hex digest of the joined parts.
func Hash(parts ...string) string {
	h := sha256.New()
	for i, p := range parts {
		if i > 0 {
			h.Write([]byte{0})
		}
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))[:20]
}

// Usage captures token and cost figures only when supplied by a provider.
// Nil pointers mean "unknown" and are rendered explicitly as unknown.
type Usage struct {
	InputTokens      *int64   `json:"input_tokens,omitempty"`
	OutputTokens     *int64   `json:"output_tokens,omitempty"`
	ReasoningTokens  *int64   `json:"reasoning_tokens,omitempty"`
	CacheReadTokens  *int64   `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int64   `json:"cache_write_tokens,omitempty"`
	TotalTokens      *int64   `json:"total_tokens,omitempty"`
	CostUSD          *float64 `json:"cost_usd,omitempty"`
	Source           string   `json:"source,omitempty"`
	// Reporting declares how a provider reports usage: "incremental" (default
	// when empty) means each event adds new usage; "cumulative" means each
	// snapshot is a running total and only the positive delta is counted.
	Reporting string `json:"reporting,omitempty"`
	// IncludesChildren marks a parent aggregate snapshot that already includes
	// subagent usage, so child reports are not double counted.
	IncludesChildren bool `json:"includes_children,omitempty"`
	// Key identifies a provider usage snapshot for duplicate suppression.
	Key string `json:"key,omitempty"`
	// Scope overrides the accounting scope (defaults to the event agent ID).
	Scope string `json:"scope,omitempty"`
}

// Int64 returns a pointer to v, for marking supplied usage fields.
func Int64(v int64) *int64 { return &v }

// Float64 returns a pointer to v, for marking supplied cost fields.
func Float64(v float64) *float64 { return &v }

// AddInt64 adds v to *dst, allocating it when nil.
func AddInt64(dst **int64, v int64) {
	if dst == nil {
		return
	}
	if *dst == nil {
		n := v
		*dst = &n
		return
	}
	n := **dst + v
	*dst = &n
}

// AddFloat64 adds v to *dst, allocating it when nil.
func AddFloat64(dst **float64, v float64) {
	if dst == nil {
		return
	}
	if *dst == nil {
		n := v
		*dst = &n
		return
	}
	n := **dst + v
	*dst = &n
}

// Merge folds another usage snapshot into u.
func (u *Usage) Merge(o Usage) {
	if o.InputTokens != nil {
		AddInt64(&u.InputTokens, *o.InputTokens)
	}
	if o.OutputTokens != nil {
		AddInt64(&u.OutputTokens, *o.OutputTokens)
	}
	if o.ReasoningTokens != nil {
		AddInt64(&u.ReasoningTokens, *o.ReasoningTokens)
	}
	if o.CacheReadTokens != nil {
		AddInt64(&u.CacheReadTokens, *o.CacheReadTokens)
	}
	if o.CacheWriteTokens != nil {
		AddInt64(&u.CacheWriteTokens, *o.CacheWriteTokens)
	}
	if o.TotalTokens != nil {
		AddInt64(&u.TotalTokens, *o.TotalTokens)
	}
	if o.CostUSD != nil {
		AddFloat64(&u.CostUSD, *o.CostUSD)
	}
	if o.Source != "" {
		if u.Source == "" {
			u.Source = o.Source
		} else if !hasUsageSource(u.Source, o.Source) {
			u.Source += ", " + o.Source
		}
	}
}

func hasUsageSource(existing, add string) bool {
	for _, part := range strings.Split(existing, ",") {
		if strings.TrimSpace(part) == add {
			return true
		}
	}
	return false
}

// HasTokens reports whether any token counts were supplied.
func (u Usage) HasTokens() bool {
	return u.InputTokens != nil || u.OutputTokens != nil || u.ReasoningTokens != nil ||
		u.CacheReadTokens != nil || u.CacheWriteTokens != nil || u.TotalTokens != nil
}

// Known reports whether any usage or cost figure was supplied.
func (u Usage) Known() bool {
	return u.HasTokens() || u.CostUSD != nil
}

// TokensKnown reports whether token accounting was supplied.
func (u Usage) TokensKnown() bool {
	return u.HasTokens()
}

// TokenTotal returns a total token count when derivable from supplied fields.
// It returns nil when no token fields were supplied.
func (u Usage) TokenTotal() *int64 {
	if u.TotalTokens != nil {
		return u.TotalTokens
	}
	var sum int64
	any := false
	for _, p := range []*int64{u.InputTokens, u.OutputTokens, u.ReasoningTokens, u.CacheReadTokens, u.CacheWriteTokens} {
		if p != nil {
			sum += *p
			any = true
		}
	}
	if !any {
		return nil
	}
	return &sum
}
