package executor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/prompthelm/prompthelm/internal/proc"
	"github.com/prompthelm/prompthelm/internal/redact"
)

const (
	sessionListTimeout   = 15 * time.Second
	sessionExportTimeout = 20 * time.Second
	sessionHTTPTimeout   = 20 * time.Second
	sessionOutputLimit   = 4 << 20
	serverOutputLimit    = 64 << 10
	serverReadyTimeout   = 10 * time.Second
	serverTermGrace      = 2 * time.Second
	serverKillWait       = 5 * time.Second
	serverStartTermGrace = 1 * time.Second
	serverStartKillWait  = 3 * time.Second
	// The server prints its URL before its password line on stdout. Allow a
	// brief grace period after the URL so the following line is parsed before
	// handing the server to a caller that needs Basic auth credentials.
	serverPasswordGrace = 200 * time.Millisecond
)

// SessionInfo is one discovered or fetched OpenCode session with observed
// token usage and cost.
type SessionInfo struct {
	ID               string    `json:"id"`
	Title            string    `json:"title,omitempty"`
	Directory        string    `json:"directory,omitempty"`
	ParentID         string    `json:"parent_id,omitempty"`
	UpdatedAt        time.Time `json:"updated_at,omitempty"`
	InputTokens      int64     `json:"input_tokens,omitempty"`
	OutputTokens     int64     `json:"output_tokens,omitempty"`
	ReasoningTokens  int64     `json:"reasoning_tokens,omitempty"`
	CacheReadTokens  int64     `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64     `json:"cache_write_tokens,omitempty"`
	CostUSD          float64   `json:"cost_usd,omitempty"`
	Source           string    `json:"source,omitempty"`
	// Presence flags distinguish an observed zero from an absent field.
	InputKnown      bool `json:"-"`
	OutputKnown     bool `json:"-"`
	ReasoningKnown  bool `json:"-"`
	CacheReadKnown  bool `json:"-"`
	CacheWriteKnown bool `json:"-"`
	CostKnown       bool `json:"-"`
	// ScopeVerified reports that the session directory was observed and
	// matched the requested workspace.
	ScopeVerified bool `json:"scope_verified,omitempty"`
}

// ParseSessions tolerantly parses `opencode session list --format json`
// output. It accepts a JSON array, `{ "data": [...] }`, or
// `{ "sessions": [...] }`, ignores leading log lines, filters to workspace
// when both the workspace and a session directory are known, deduplicates by
// ID, and returns the newest sessions first in stable order.
func ParseSessions(data []byte, workspace string) ([]SessionInfo, error) {
	s := strings.TrimSpace(redact.StripANSI(string(data)))
	if s == "" {
		return []SessionInfo{}, nil
	}
	raw, ok, lastErr := parseSessionMaps(s)
	if !ok {
		if lastErr != nil {
			return nil, fmt.Errorf("parse sessions JSON: %w", lastErr)
		}
		return nil, errors.New("parse sessions JSON: no session list array found")
	}
	out := make([]SessionInfo, 0, len(raw))
	index := make(map[string]int, len(raw))
	for _, m := range raw {
		info, ok := sessionFromListMap(m)
		if !ok {
			continue
		}
		if workspace != "" {
			// Strict workspace scope: a session with a missing or different
			// directory cannot be verified as belonging to this workspace.
			if info.Directory == "" || normalizePath(info.Directory) != normalizePath(workspace) {
				continue
			}
			info.ScopeVerified = true
		}
		if i, dup := index[info.ID]; dup {
			if info.UpdatedAt.After(out[i].UpdatedAt) {
				out[i] = info
			}
			continue
		}
		index[info.ID] = len(out)
		out = append(out, info)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

func parseSessionMaps(s string) ([]map[string]any, bool, error) {
	var lastErr error
	attempts := 0
	for pos := 0; pos < len(s); {
		rel := strings.IndexAny(s[pos:], "[{")
		if rel < 0 {
			break
		}
		i := pos + rel
		attempts++
		if attempts > 4096 {
			break
		}
		dec := json.NewDecoder(strings.NewReader(s[i:]))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			if lastErr == nil {
				lastErr = err
			}
			pos = i + 1
			continue
		}
		if maps, ok := sessionsFromValue(v); ok {
			return maps, true, nil
		}
		lastErr = errors.New("unexpected session list shape")
		pos = i + 1
	}
	return nil, false, lastErr
}

func sessionsFromValue(v any) ([]map[string]any, bool) {
	switch x := v.(type) {
	case []any:
		maps, ok := rawSessionMaps(x)
		if !ok {
			return nil, false
		}
		if len(maps) > 0 && !looksLikeAnySession(maps) {
			return nil, false
		}
		return maps, true
	case map[string]any:
		for _, key := range []string{"data", "sessions"} {
			if arr, ok := x[key].([]any); ok {
				maps, ok := rawSessionMaps(arr)
				if !ok {
					continue
				}
				if len(maps) > 0 && !looksLikeAnySession(maps) {
					continue
				}
				return maps, true
			}
		}
		if looksLikeSessionMap(x) {
			return []map[string]any{x}, true
		}
	}
	return nil, false
}

func rawSessionMaps(arr []any) ([]map[string]any, bool) {
	maps := make([]map[string]any, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		maps = append(maps, m)
	}
	return maps, true
}

func looksLikeAnySession(maps []map[string]any) bool {
	for _, m := range maps {
		if looksLikeSessionMap(m) {
			return true
		}
	}
	return false
}

func looksLikeSessionMap(m map[string]any) bool {
	for _, k := range []string{"id", "sessionID", "session_id", "title", "directory", "parentID", "parent_id", "tokens", "updated", "updatedAt", "location", "time"} {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

func sessionFromListMap(m map[string]any) (SessionInfo, bool) {
	id := redact.SanitizeLine(firstString(m, "id", "sessionID", "session_id"))
	if id == "" {
		return SessionInfo{}, false
	}
	title := redact.SanitizeLine(firstString(m, "title"))
	dir := strings.TrimSpace(firstString(m, "directory"))
	if dir == "" {
		if loc, ok := asMapOK(m["location"]); ok {
			dir = strings.TrimSpace(firstString(loc, "directory"))
		}
	}
	if dir == "" {
		dir = strings.TrimSpace(findStringBFS(m, "directory"))
	}
	parent := redact.SanitizeLine(firstString(m, "parentID", "parent_id"))
	if parent == "" {
		parent = redact.SanitizeLine(findStringBFS(m, "parentID", "parent_id"))
	}
	info := SessionInfo{
		ID:        id,
		Title:     title,
		Directory: dir,
		ParentID:  parent,
		UpdatedAt: extractUpdated(m),
		Source:    "list",
	}
	applyUsage(&info, extractUsage(m))
	return info, true
}

type tokenUsage struct {
	input, output, reasoning int64
	cacheRead, cacheWrite    int64
	cost                     float64
	inputKnown, outputKnown  bool
	reasoningKnown           bool
	cacheReadKnown           bool
	cacheWriteKnown          bool
	costKnown                bool
	hasTokens                bool
	hasCost                  bool
}

func (u *tokenUsage) takeTokens(v tokenUsage) {
	if u.hasTokens || !v.hasTokens {
		return
	}
	u.input, u.output, u.reasoning = v.input, v.output, v.reasoning
	u.cacheRead, u.cacheWrite = v.cacheRead, v.cacheWrite
	u.inputKnown, u.outputKnown, u.reasoningKnown = v.inputKnown, v.outputKnown, v.reasoningKnown
	u.cacheReadKnown, u.cacheWriteKnown = v.cacheReadKnown, v.cacheWriteKnown
	u.hasTokens = true
}

func (u *tokenUsage) takeCost(v tokenUsage) {
	if u.hasCost || !v.hasCost {
		return
	}
	u.cost = v.cost
	u.costKnown = v.costKnown
	u.hasCost = true
}

func applyUsage(info *SessionInfo, u tokenUsage) {
	info.InputTokens = u.input
	info.OutputTokens = u.output
	info.ReasoningTokens = u.reasoning
	info.CacheReadTokens = u.cacheRead
	info.CacheWriteTokens = u.cacheWrite
	info.CostUSD = u.cost
	info.InputKnown = u.inputKnown
	info.OutputKnown = u.outputKnown
	info.ReasoningKnown = u.reasoningKnown
	info.CacheReadKnown = u.cacheReadKnown
	info.CacheWriteKnown = u.cacheWriteKnown
	info.CostKnown = u.costKnown
}

func usageFromDirect(m map[string]any) tokenUsage {
	var u tokenUsage
	if tv, ok := asMapOK(m["tokens"]); ok {
		if _, ok := tv["input"]; ok {
			u.input, u.inputKnown = asInt64(tv["input"]), true
		}
		if _, ok := tv["output"]; ok {
			u.output, u.outputKnown = asInt64(tv["output"]), true
		}
		if _, ok := tv["reasoning"]; ok {
			u.reasoning, u.reasoningKnown = asInt64(tv["reasoning"]), true
		}
		if cv, ok := asMapOK(tv["cache"]); ok {
			if _, ok := cv["read"]; ok {
				u.cacheRead, u.cacheReadKnown = asInt64(cv["read"]), true
			}
			if _, ok := cv["write"]; ok {
				u.cacheWrite, u.cacheWriteKnown = asInt64(cv["write"]), true
			}
		} else {
			if _, ok := tv["cache_read"]; ok {
				u.cacheRead, u.cacheReadKnown = asInt64(tv["cache_read"]), true
			} else if _, ok := tv["cacheRead"]; ok {
				u.cacheRead, u.cacheReadKnown = asInt64(tv["cacheRead"]), true
			}
			if _, ok := tv["cache_write"]; ok {
				u.cacheWrite, u.cacheWriteKnown = asInt64(tv["cache_write"]), true
			} else if _, ok := tv["cacheWrite"]; ok {
				u.cacheWrite, u.cacheWriteKnown = asInt64(tv["cacheWrite"]), true
			}
		}
		u.hasTokens = u.inputKnown || u.outputKnown || u.reasoningKnown || u.cacheReadKnown || u.cacheWriteKnown
	}
	for _, k := range []string{"cost", "cost_usd", "costUSD"} {
		if c, ok := asFloat64(m[k]); ok {
			u.cost, u.costKnown, u.hasCost = c, true, true
			break
		}
	}
	return u
}

// extractUsage prefers top-level tokens and cost, then searches nested
// info/session/message objects breadth-first in a deterministic order.
func extractUsage(root map[string]any) tokenUsage {
	var out tokenUsage
	walkJSONMaps(root, func(m map[string]any) bool {
		u := usageFromDirect(m)
		out.takeTokens(u)
		out.takeCost(u)
		return out.hasTokens && out.hasCost
	})
	return out
}

var priorityChildKeys = []string{"info", "session", "data", "result", "messages", "message", "parts", "part"}

func orderedChildKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	seen := make(map[string]bool, len(priorityChildKeys))
	for _, k := range priorityChildKeys {
		if _, ok := m[k]; ok {
			keys = append(keys, k)
			seen[k] = true
		}
	}
	rest := make([]string, 0, len(m))
	for k := range m {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	return append(keys, rest...)
}

func walkJSONMaps(root map[string]any, visit func(map[string]any) bool) {
	type node struct {
		val   any
		depth int
	}
	queue := []node{{val: root}}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		switch x := n.val.(type) {
		case map[string]any:
			if visit(x) {
				return
			}
			if n.depth >= 32 {
				continue
			}
			for _, k := range orderedChildKeys(x) {
				switch x[k].(type) {
				case map[string]any, []any:
					queue = append(queue, node{val: x[k], depth: n.depth + 1})
				}
			}
		case []any:
			if n.depth >= 32 {
				continue
			}
			for _, e := range x {
				switch e.(type) {
				case map[string]any, []any:
					queue = append(queue, node{val: e, depth: n.depth + 1})
				}
			}
		}
	}
}

func findStringBFS(root map[string]any, keys ...string) string {
	found := ""
	walkJSONMaps(root, func(m map[string]any) bool {
		for _, k := range keys {
			if s := strings.TrimSpace(asString(m[k])); s != "" {
				found = s
				return true
			}
		}
		return false
	})
	return found
}

func extractUpdated(root map[string]any) time.Time {
	check := func(m map[string]any) time.Time {
		for _, k := range []string{"updated", "updatedAt"} {
			if v, ok := m[k]; ok {
				if t := parseTimeValue(v); !t.IsZero() {
					return t
				}
			}
		}
		if tm, ok := asMapOK(m["time"]); ok {
			for _, k := range []string{"updated", "updatedAt"} {
				if v, ok := tm[k]; ok {
					if t := parseTimeValue(v); !t.IsZero() {
						return t
					}
				}
			}
		}
		return time.Time{}
	}
	if t := check(root); !t.IsZero() {
		return t
	}
	for _, k := range []string{"info", "session"} {
		if m, ok := asMapOK(root[k]); ok {
			if t := check(m); !t.IsZero() {
				return t
			}
		}
	}
	var found time.Time
	walkJSONMaps(root, func(m map[string]any) bool {
		for _, k := range []string{"updated", "updatedAt"} {
			if t := parseTimeValue(m[k]); !t.IsZero() {
				found = t
				return true
			}
		}
		return false
	})
	return found
}

func parseTimeValue(v any) time.Time {
	switch x := v.(type) {
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return unixMillisOrSeconds(n)
		}
		if f, err := x.Float64(); err == nil {
			return unixFromFloat(f)
		}
	case float64:
		return unixFromFloat(x)
	case int64:
		return unixMillisOrSeconds(x)
	case int:
		return unixMillisOrSeconds(int64(x))
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return time.Time{}
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UTC()
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return unixMillisOrSeconds(n)
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return unixFromFloat(f)
		}
	}
	return time.Time{}
}

func unixFromFloat(f float64) time.Time {
	if f <= 0 {
		return time.Time{}
	}
	return unixMillisOrSeconds(int64(f))
}

func unixMillisOrSeconds(n int64) time.Time {
	if n <= 0 {
		return time.Time{}
	}
	if n > 1e11 {
		return time.UnixMilli(n).UTC()
	}
	return time.Unix(n, 0).UTC()
}

func normalizePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return filepath.Clean(p)
}

func asMapOK(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := strings.TrimSpace(asString(m[k])); s != "" {
			return s
		}
	}
	return ""
}

func firstInt64(m map[string]any, keys ...string) int64 {
	for _, k := range keys {
		if n := asInt64(m[k]); n != 0 {
			return n
		}
	}
	return 0
}

func asInt64(v any) int64 {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		if f, err := x.Float64(); err == nil {
			return int64(f)
		}
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case string:
		s := strings.TrimSpace(x)
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int64(f)
		}
	}
	return 0
}

func asFloat64(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case float64:
		return x, true
	case int64:
		return float64(x), true
	case int:
		return float64(x), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	}
	return 0, false
}

// DiscoverSessions lists OpenCode sessions for workspace via
// `opencode session list --format json --max-count N`.
func DiscoverSessions(ctx context.Context, workspace string, limit int) ([]SessionInfo, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if ctx == nil {
		ctx = context.Background()
	}
	path, err := exec.LookPath("opencode")
	if err != nil {
		return nil, errors.New("opencode not found on PATH; install OpenCode from https://opencode.ai/docs/ and ensure `opencode` is on PATH")
	}
	cctx, cancel := context.WithTimeout(ctx, sessionListTimeout)
	defer cancel()
	r := proc.Run(cctx, proc.Spec{
		Path:         path,
		Args:         []string{"session", "list", "--format", "json", "--max-count", strconv.Itoa(limit)},
		Dir:          workspace,
		MaxLineBytes: sessionOutputLimit,
		MaxTailBytes: sessionOutputLimit,
		CancelGrace:  time.Second,
	})
	if !r.IsSuccess() {
		return nil, formatSessionCommandError("session list", r)
	}
	return ParseSessions([]byte(r.StdoutTail), workspace)
}

// FetchSession exports one OpenCode session via `opencode session export <id>`.
func FetchSession(ctx context.Context, workspace, sessionID string) (SessionInfo, error) {
	if err := validateSessionID(sessionID); err != nil {
		return SessionInfo{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	path, err := exec.LookPath("opencode")
	if err != nil {
		return SessionInfo{}, errors.New("opencode not found on PATH; install OpenCode from https://opencode.ai/docs/ and ensure `opencode` is on PATH")
	}
	cctx, cancel := context.WithTimeout(ctx, sessionExportTimeout)
	defer cancel()
	r := proc.Run(cctx, proc.Spec{
		Path:         path,
		Args:         []string{"session", "export", sessionID},
		Dir:          workspace,
		MaxLineBytes: sessionOutputLimit,
		MaxTailBytes: sessionOutputLimit,
		CancelGrace:  time.Second,
	})
	if !r.IsSuccess() {
		return SessionInfo{}, formatSessionCommandError("session export", r)
	}
	info, err := parseExportedSession([]byte(r.StdoutTail), sessionID, "export")
	if err != nil {
		return SessionInfo{}, err
	}
	if workspace != "" {
		if info.Directory == "" {
			return SessionInfo{}, fmt.Errorf("session %s has no directory; cannot verify workspace scope (%s)", info.ID, workspace)
		}
		if normalizePath(info.Directory) != normalizePath(workspace) {
			return SessionInfo{}, fmt.Errorf("session %s is scoped to another workspace (%s, expected %s)", info.ID, info.Directory, workspace)
		}
		info.ScopeVerified = true
	}
	return info, nil
}

func formatSessionCommandError(action string, r proc.Result) error {
	if r.Cancelled {
		if r.TimedOut {
			return fmt.Errorf("opencode %s timed out", action)
		}
		return fmt.Errorf("opencode %s cancelled", action)
	}
	raw := r.StderrTail
	if strings.TrimSpace(redact.StripANSI(raw)) == "" {
		raw = r.StdoutTail
	}
	msg := redact.SanitizeLine(redact.StripANSI(raw))
	if msg == "" && r.Err != nil {
		msg = redact.SanitizeLine(r.Err.Error())
	}
	if msg == "" {
		msg = "exit code " + strconv.Itoa(r.ExitCode)
	}
	return fmt.Errorf("opencode %s failed: %s", action, redact.Truncate(msg, 400))
}

func validateSessionID(id string) error {
	if id == "" {
		return errors.New("session ID is empty")
	}
	if strings.TrimSpace(id) != id {
		return fmt.Errorf("session ID %q must not contain leading/trailing whitespace", id)
	}
	if strings.HasPrefix(id, "-") {
		return fmt.Errorf("session ID %q must not start with '-'", id)
	}
	if strings.Contains(id, "..") {
		return fmt.Errorf("session ID %q must not contain '..'", id)
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("session ID %q contains control characters", id)
		}
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_' || r == '-' || r == '.' || r == ':':
		default:
			return fmt.Errorf("session ID %q contains unsupported character %q", id, r)
		}
	}
	return nil
}

func parseExportedSession(data []byte, fallbackID, source string) (SessionInfo, error) {
	s := strings.TrimSpace(redact.StripANSI(string(data)))
	if s == "" {
		return SessionInfo{}, errors.New("session export returned no JSON object")
	}
	root, err := parseExportObject(s)
	if err != nil {
		return SessionInfo{}, err
	}
	return sessionFromExportMap(root, fallbackID, source), nil
}

func parseExportObject(s string) (map[string]any, error) {
	// Fast path: the whole payload is one JSON object (the common case).
	decFast := json.NewDecoder(strings.NewReader(s))
	decFast.UseNumber()
	var fast map[string]any
	if err := decFast.Decode(&fast); err == nil && fast != nil {
		if looksLikeExportObject(fast) {
			return fast, nil
		}
	}
	var lastErr error
	saw := false
	attempts := 0
	for pos := 0; pos < len(s); {
		rel := strings.IndexByte(s[pos:], '{')
		if rel < 0 {
			break
		}
		i := pos + rel
		saw = true
		attempts++
		if attempts > 256 {
			break
		}
		dec := json.NewDecoder(strings.NewReader(s[i:]))
		dec.UseNumber()
		var obj map[string]any
		if err := dec.Decode(&obj); err != nil {
			if lastErr == nil {
				lastErr = err
			}
			// Skip to the next line-ish candidate instead of scanning every
			// byte/brace, avoiding quadratic decoding of large noisy logs.
			next := strings.IndexByte(s[i+1:], '\n')
			if next < 0 {
				break
			}
			pos = i + 1 + next
			continue
		}
		if looksLikeExportObject(obj) {
			return obj, nil
		}
		lastErr = errors.New("session export did not contain a session object")
		pos = i + 1
	}
	if lastErr != nil {
		return nil, fmt.Errorf("parse session export JSON: %w", lastErr)
	}
	if !saw {
		return nil, errors.New("session export returned no JSON object")
	}
	return nil, errors.New("session export did not contain a session object")
}

func looksLikeExportObject(m map[string]any) bool {
	for _, k := range []string{"id", "sessionID", "session_id", "title", "directory", "info", "session", "messages", "tokens"} {
		if _, ok := m[k]; ok {
			return true
		}
	}
	if data, ok := asMapOK(m["data"]); ok {
		for _, k := range []string{"id", "sessionID", "session_id", "title", "directory", "info", "session", "messages", "tokens"} {
			if _, ok := data[k]; ok {
				return true
			}
		}
	}
	return false
}

func sessionFromExportMap(root map[string]any, fallbackID, source string) SessionInfo {
	// OpenCode v2 session API wraps the session object in {"data": ...}.
	// Unwrap that envelope before reading direct fields and nested timestamps.
	for depth := 0; depth < 8; depth++ {
		if firstString(root, "id", "sessionID", "session_id", "title", "directory") != "" {
			break
		}
		if _, ok := root["info"]; ok {
			break
		}
		if _, ok := root["session"]; ok {
			break
		}
		data, ok := asMapOK(root["data"])
		if !ok {
			break
		}
		root = data
	}
	id := firstString(root, "id", "sessionID", "session_id")
	if id == "" {
		for _, k := range []string{"info", "session"} {
			if m, ok := asMapOK(root[k]); ok {
				if id = firstString(m, "id", "sessionID", "session_id"); id != "" {
					break
				}
			}
		}
	}
	if id == "" {
		id = findStringBFS(root, "sessionID", "session_id")
	}
	if id == "" {
		id = fallbackID
	}
	title := firstString(root, "title")
	if title == "" {
		for _, k := range []string{"info", "session"} {
			if m, ok := asMapOK(root[k]); ok {
				if title = firstString(m, "title"); title != "" {
					break
				}
			}
		}
	}
	if title == "" {
		title = findStringBFS(root, "title")
	}
	dir := strings.TrimSpace(firstString(root, "directory"))
	if dir == "" {
		dir = strings.TrimSpace(findStringBFS(root, "directory"))
	}
	parent := firstString(root, "parentID", "parent_id")
	if parent == "" {
		parent = findStringBFS(root, "parentID", "parent_id")
	}
	info := SessionInfo{
		ID:        redact.SanitizeLine(id),
		Title:     redact.SanitizeLine(title),
		Directory: dir,
		ParentID:  redact.SanitizeLine(parent),
		UpdatedAt: extractUpdated(root),
		Source:    source,
	}
	applyUsage(&info, extractUsage(root))
	return info
}

// FetchSessionHTTP fetches a session via the owned OpenCode server API. It
// validates the base URL is loopback HTTP(S), sends Basic auth when a password
// is configured via OPENCODE_PASSWORD or OPENCODE_SERVER_PASSWORD, and does not
// follow redirects.
func FetchSessionHTTP(ctx context.Context, baseURL, sessionID string) (SessionInfo, error) {
	return FetchSessionHTTPForWorkspace(ctx, baseURL, "", sessionID)
}

// FetchSessionHTTPWithPassword fetches a session using an explicit server
// password (for a server started by StartOwnedServer).
func FetchSessionHTTPWithPassword(ctx context.Context, baseURL, sessionID, password string) (SessionInfo, error) {
	return FetchSessionHTTPForWorkspaceWithPassword(ctx, baseURL, "", sessionID, password)
}

// FetchSessionHTTPForWorkspace fetches a session and verifies it belongs to
// workspace when workspace is non-empty.
func FetchSessionHTTPForWorkspace(ctx context.Context, baseURL, workspace, sessionID string) (SessionInfo, error) {
	return FetchSessionHTTPForWorkspaceWithPassword(ctx, baseURL, workspace, sessionID, "")
}

// FetchSessionHTTPForWorkspaceWithPassword fetches a session with an explicit
// OpenCode server password and verifies workspace scope when non-empty. An
// empty password falls back to OPENCODE_PASSWORD, then OPENCODE_SERVER_PASSWORD.
func FetchSessionHTTPForWorkspaceWithPassword(ctx context.Context, baseURL, workspace, sessionID, password string) (SessionInfo, error) {
	if err := validateSessionID(sessionID); err != nil {
		return SessionInfo{}, err
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return SessionInfo{}, errors.New("session API base URL is empty")
	}
	parsed, err := url.Parse(base)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return SessionInfo{}, fmt.Errorf("invalid session API base URL %q", baseURL)
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return SessionInfo{}, fmt.Errorf("session API base URL must be loopback, got %q", parsed.Hostname())
	}
	if ctx == nil {
		ctx = context.Background()
	}
	endpoint := base + "/api/session/" + url.PathEscape(sessionID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return SessionInfo{}, fmt.Errorf("build session API request: %w", err)
	}
	if pw := resolveSessionPassword(password); pw != "" {
		req.SetBasicAuth("opencode", pw)
	}
	client := &http.Client{
		Timeout: sessionHTTPTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return SessionInfo{}, fmt.Errorf("fetch session %s: %w", redact.SanitizeLine(sessionID), err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, sessionOutputLimit+1))
	if err != nil {
		return SessionInfo{}, fmt.Errorf("read session API response: %w", err)
	}
	if len(body) > sessionOutputLimit {
		return SessionInfo{}, fmt.Errorf("session API response exceeds %d bytes", sessionOutputLimit)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg := redact.Truncate(redact.SanitizeLine(string(body)), 300)
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return SessionInfo{}, fmt.Errorf("session API returned HTTP %d: %s", resp.StatusCode, msg)
	}
	info, err := parseExportedSession(body, sessionID, "api")
	if err != nil {
		return SessionInfo{}, err
	}
	if workspace != "" {
		if info.Directory == "" {
			return SessionInfo{}, fmt.Errorf("session %s has no directory; cannot verify workspace scope (%s)", info.ID, workspace)
		}
		if normalizePath(info.Directory) != normalizePath(workspace) {
			return SessionInfo{}, fmt.Errorf("session %s is scoped to another workspace (%s, expected %s)", info.ID, info.Directory, workspace)
		}
		info.ScopeVerified = true
	}
	return info, nil
}

// resolveSessionPassword matches OpenCode's own env precedence. Explicit
// passwords (for example from the server startup line) win.
func resolveSessionPassword(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if pw := os.Getenv("OPENCODE_PASSWORD"); pw != "" {
		return pw
	}
	return os.Getenv("OPENCODE_SERVER_PASSWORD")
}

// OwnedServer is a running `opencode serve` child process managed by this
// process group. Close must be called to reap it. Password is the server's
// Basic auth password when one was printed or inherited from the environment.
type OwnedServer struct {
	URL      string
	Password string
	cmd      *exec.Cmd
	pgid     int
	done     <-chan struct{}
	once     sync.Once
	close    error
}

var (
	serveURLRE      = regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+`)
	servePasswordRE = regexp.MustCompile(`(?im)(server password\s+)(\S+)`)
)

const servePasswordPrefix = "server password "

type lockedTail struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (t *lockedTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	limit := t.max
	if limit <= 0 {
		limit = serverOutputLimit
	}
	if len(p) >= limit {
		t.buf = append(t.buf[:0], p[len(p)-limit:]...)
	} else {
		if len(t.buf)+len(p) > limit {
			keep := limit - len(p)
			copy(t.buf, t.buf[len(t.buf)-keep:])
			t.buf = t.buf[:keep]
		}
		t.buf = append(t.buf, p...)
	}
	return len(p), nil
}

func (t *lockedTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// StartOwnedServer starts `opencode serve` on a free loopback port in its own
// process group and waits for it to print a URL or open its port.
func StartOwnedServer(ctx context.Context, workspace string) (*OwnedServer, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := exec.LookPath("opencode")
	if err != nil {
		return nil, errors.New("opencode not found on PATH; install OpenCode from https://opencode.ai/docs/ and ensure `opencode` is on PATH")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("choose free port for opencode serve: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	cmd := exec.Command(path, "serve", "--hostname", "127.0.0.1", "--port", strconv.Itoa(port))
	cmd.Dir = workspace
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("start opencode serve: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdoutPipe.Close()
		return nil, fmt.Errorf("start opencode serve: %w", err)
	}
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		return nil, fmt.Errorf("start opencode serve: %w", err)
	}
	pgid := cmd.Process.Pid
	waitDone := make(chan struct{})
	var waitErr error
	var readWG sync.WaitGroup
	var stdoutTail, stderrTail lockedTail
	stdoutTail.max = serverOutputLimit
	stderrTail.max = serverOutputLimit

	var urlMu sync.Mutex
	foundURL := ""
	foundPassword := ""
	urlCh := make(chan struct{}, 1)
	passwordCh := make(chan struct{}, 1)
	onStdoutLine := func(line string) {
		cleanLine := strings.TrimSpace(redact.StripANSI(line))
		if strings.HasPrefix(cleanLine, servePasswordPrefix) {
			if pw := strings.TrimSpace(strings.TrimPrefix(cleanLine, servePasswordPrefix)); pw != "" {
				urlMu.Lock()
				had := foundPassword != ""
				foundPassword = pw
				urlMu.Unlock()
				if !had {
					select {
					case passwordCh <- struct{}{}:
					default:
					}
				}
			}
		}
		m := serveURLRE.FindString(line)
		if m == "" {
			return
		}
		urlMu.Lock()
		if foundURL == "" {
			foundURL = m
			select {
			case urlCh <- struct{}{}:
			default:
			}
		}
		urlMu.Unlock()
	}
	readWG.Add(2)
	go func() {
		defer readWG.Done()
		streamServerLines(stdoutPipe, &stdoutTail, onStdoutLine)
	}()
	go func() {
		defer readWG.Done()
		_, _ = io.Copy(&stderrTail, stderrPipe)
	}()
	// Wait immediately so WaitDelay can close pipes held by grandchildren;
	// otherwise waiting on reader goroutines first can deadlock forever.
	go func() {
		waitErr = cmd.Wait()
		close(waitDone)
	}()

	getURL := func() (string, string) {
		urlMu.Lock()
		defer urlMu.Unlock()
		return foundURL, foundPassword
	}
	cleanup := func() {
		_ = terminateGroup(pgid, waitDone, serverStartTermGrace, serverStartKillWait)
	}
	failOutput := func() string {
		raw := stderrTail.String()
		if strings.TrimSpace(redact.StripANSI(raw)) == "" {
			raw = stdoutTail.String()
		}
		msg := redact.SanitizeLine(redact.StripANSI(raw))
		msg = servePasswordRE.ReplaceAllString(msg, "${1}[REDACTED]")
		if msg == "" {
			msg = "no output"
		}
		return redact.Truncate(msg, 400)
	}
	ready := func(u, pw string) (*OwnedServer, error) {
		if pw == "" {
			pw = resolveSessionPassword("")
		}
		return &OwnedServer{URL: u, Password: pw, cmd: cmd, pgid: pgid, done: waitDone}, nil
	}

	timer := time.NewTimer(serverReadyTimeout)
	defer timer.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	var passwordDeadline <-chan time.Time
	for {
		if u, pw := getURL(); u != "" {
			if pw != "" || resolveSessionPassword("") != "" {
				return ready(u, pw)
			}
			if passwordDeadline == nil {
				grace := time.NewTimer(serverPasswordGrace)
				defer grace.Stop()
				passwordDeadline = grace.C
			}
		}
		select {
		case <-urlCh:
			continue
		case <-passwordCh:
			continue
		case <-passwordDeadline:
			passwordDeadline = nil
			if u, pw := getURL(); u != "" {
				return ready(u, pw)
			}
		case <-ctx.Done():
			cleanup()
			return nil, fmt.Errorf("start opencode serve: %w", ctx.Err())
		case <-waitDone:
			if u, pw := getURL(); u != "" {
				return ready(u, pw)
			}
			_ = terminateGroup(pgid, waitDone, serverStartTermGrace, serverStartKillWait)
			msg := failOutput()
			if waitErr != nil {
				msg = msg + ": " + redact.SanitizeLine(waitErr.Error())
			}
			return nil, fmt.Errorf("opencode serve exited before becoming ready: %s", msg)
		case <-ticker.C:
			if portOpen(port) && processAlive(pgid) {
				u, pw := getURL()
				// Once a printed URL is parsed, wait for its password line (or
				// the configured grace deadline) instead of racing ahead via port
				// readiness and freezing an empty password.
				if u == "" {
					return ready(fmt.Sprintf("http://127.0.0.1:%d", port), pw)
				}
			}
		case <-timer.C:
			cleanup()
			return nil, fmt.Errorf("timed out after %s waiting for opencode serve: %s", serverReadyTimeout, failOutput())
		}
	}
}

func streamServerLines(r io.Reader, tail *lockedTail, onLine func(string)) {
	br := bufio.NewReaderSize(r, 32*1024)
	var line []byte
	const maxLine = 1 << 20
	for {
		frag, err := br.ReadSlice('\n')
		if len(frag) > 0 {
			_, _ = tail.Write(frag)
			line = append(line, frag...)
			if len(line) > maxLine {
				line = append(line[:0], line[len(line)-maxLine:]...)
			}
			if frag[len(frag)-1] == '\n' {
				onLine(strings.TrimRight(string(line), "\r\n"))
				line = line[:0]
			}
		}
		if err != nil {
			if len(line) > 0 {
				onLine(strings.TrimRight(string(line), "\r\n"))
			}
			return
		}
	}
}

func processAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

func portOpen(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 100*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func terminateGroup(pgid int, done <-chan struct{}, termGrace, killWait time.Duration) error {
	if pgid <= 1 {
		return nil
	}
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	if done == nil {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		return nil
	}
	timer := time.NewTimer(termGrace)
	select {
	case <-done:
		timer.Stop()
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		return nil
	case <-timer.C:
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
	killTimer := time.NewTimer(killWait)
	defer killTimer.Stop()
	select {
	case <-done:
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		return nil
	case <-killTimer.C:
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		return errors.New("timed out waiting for process group to exit")
	}
}

// Close terminates the owned server process group and waits for it to exit.
// It is idempotent and safe for concurrent use.
func (s *OwnedServer) Close() error {
	if s == nil {
		return nil
	}
	s.once.Do(func() {
		if s.cmd == nil || s.cmd.Process == nil {
			return
		}
		s.close = terminateGroup(s.pgid, s.done, serverTermGrace, serverKillWait)
	})
	return s.close
}

// FetchSession fetches a session from this owned server using its Basic auth
// password, and verifies workspace scope when workspace is non-empty.
func (s *OwnedServer) FetchSession(ctx context.Context, workspace, sessionID string) (SessionInfo, error) {
	if s == nil {
		return SessionInfo{}, errors.New("owned server is nil")
	}
	return FetchSessionHTTPForWorkspaceWithPassword(ctx, s.URL, workspace, sessionID, s.Password)
}

// WithOwnedServer starts an owned server, runs fn with its base URL, closes the
// server, and joins callback and close errors.
func WithOwnedServer(ctx context.Context, workspace string, fn func(baseURL string) error) (err error) {
	return WithOwnedServerInfo(ctx, workspace, func(srv *OwnedServer) error {
		if fn != nil {
			return fn(srv.URL)
		}
		return nil
	})
}

// WithOwnedServerInfo is like WithOwnedServer but gives the callback the full
// OwnedServer, including its auth Password and FetchSession helper.
func WithOwnedServerInfo(ctx context.Context, workspace string, fn func(srv *OwnedServer) error) (err error) {
	srv, err := StartOwnedServer(ctx, workspace)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, srv.Close())
	}()
	if fn != nil {
		err = fn(srv)
	}
	return err
}
