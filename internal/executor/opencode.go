// Package executor integrates with the OpenCode CLI as a subprocess adapter:
// runtime model/agent discovery, argument-array invocation, JSON event
// normalization, deduplication, cancellation, and resumable sessions.
package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/proc"
	"github.com/prompthelm/prompthelm/internal/redact"
)

// Model is one OpenCode provider/model entry. IDs may contain multiple slashes:
// provider is the first path segment and Name is the remainder.
type Model struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Variant  string `json:"variant,omitempty"`
}

// ParseModelID splits provider/model#variant. Provider is the first segment;
// the rest may contain further slashes. Variant is an optional # suffix.
func ParseModelID(id string) (provider, name, variant string) {
	id = strings.TrimSpace(id)
	if i := strings.LastIndex(id, "#"); i >= 0 {
		variant = id[i+1:]
		id = id[:i]
	}
	if i := strings.Index(id, "/"); i >= 0 {
		provider = id[:i]
		name = id[i+1:]
	} else {
		name = id
	}
	return provider, name, variant
}

// ParseModels parses `opencode models` stdout. Lines are model IDs; blank
// lines, comments, and lines without a slash are ignored. ANSI is stripped.
func ParseModels(stdout string) []Model {
	seen := map[string]bool{}
	var out []Model
	for _, raw := range strings.Split(stdout, "\n") {
		line := strings.TrimSpace(redact.SanitizeLine(redact.StripANSI(raw)))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.ContainsAny(line, " \t") || !strings.Contains(line, "/") {
			continue
		}
		if seen[line] {
			continue
		}
		seen[line] = true
		p, n, v := ParseModelID(line)
		out = append(out, Model{ID: line, Provider: p, Name: n, Variant: v})
	}
	return out
}

// Permission is one OpenCode agent permission rule from `opencode debug
// agents`: an action (for example "edit" or "shell") on an optional resource
// with an effect of "allow", "ask", or "deny".
type Permission struct {
	Action   string `json:"action"`
	Resource string `json:"resource,omitempty"`
	Effect   string `json:"effect"`
}

// AgentInfo is one OpenCode agent discovered at runtime.
type AgentInfo struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	Mode        string       `json:"mode,omitempty"`
	Hidden      bool         `json:"hidden,omitempty"`
	Permissions []Permission `json:"permissions,omitempty"`
}

// parseAgentPermissions tolerantly normalizes the permissions field of one
// discovered agent. Missing, null, non-array, and malformed entries are
// ignored rather than failing discovery for the whole agent. Action and
// effect are lower-cased and trimmed; all strings are redacted/sanitized.
func parseAgentPermissions(raw json.RawMessage) []Permission {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	out := make([]Permission, 0, len(items))
	for _, item := range items {
		var p struct {
			Action   string `json:"action"`
			Resource string `json:"resource"`
			Effect   string `json:"effect"`
		}
		if err := json.Unmarshal(item, &p); err != nil {
			continue
		}
		action := strings.ToLower(redact.SanitizeLine(p.Action))
		resource := redact.SanitizeLine(p.Resource)
		effect := strings.ToLower(redact.SanitizeLine(p.Effect))
		if action == "" && resource == "" && effect == "" {
			continue
		}
		out = append(out, Permission{Action: action, Resource: resource, Effect: effect})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ParseAgents parses `opencode debug agents` JSON. It tolerates leading log
// lines (even ones containing brackets) before the JSON array and objects
// wrapping an "agents" array. Agent mode is normalized to lower-case trimmed
// text (a missing mode is preserved as empty), and permissions are parsed
// safely with redaction.
func ParseAgents(data []byte) ([]AgentInfo, error) {
	s := redact.StripANSI(string(data))
	type rawAgent struct {
		ID          string          `json:"id"`
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Mode        string          `json:"mode"`
		Hidden      bool            `json:"hidden"`
		Permissions json.RawMessage `json:"permissions"`
	}
	normalize := func(raw []rawAgent) []AgentInfo {
		out := make([]AgentInfo, 0, len(raw))
		seen := map[string]bool{}
		for _, a := range raw {
			a.ID = redact.SanitizeLine(strings.TrimSpace(a.ID))
			if a.ID == "" || seen[a.ID] {
				continue
			}
			seen[a.ID] = true
			a.Name = redact.SanitizeLine(a.Name)
			if a.Name == "" {
				a.Name = a.ID
			}
			out = append(out, AgentInfo{
				ID:          a.ID,
				Name:        a.Name,
				Description: redact.SanitizeLine(a.Description),
				Mode:        strings.ToLower(redact.SanitizeLine(a.Mode)),
				Hidden:      a.Hidden,
				Permissions: parseAgentPermissions(a.Permissions),
			})
		}
		return out
	}
	decodeAgents := func(items []json.RawMessage) ([]AgentInfo, bool) {
		raw := make([]rawAgent, 0, len(items))
		for _, item := range items {
			var a rawAgent
			if err := json.Unmarshal(item, &a); err != nil {
				continue
			}
			raw = append(raw, a)
		}
		out := normalize(raw)
		if len(items) > 0 && len(out) == 0 {
			return out, false
		}
		return out, true
	}
	var lastErr error
	sawCandidate := false
	for i := 0; i < len(s); i++ {
		if s[i] != '[' && s[i] != '{' {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(s[i:]))
		if s[i] == '[' {
			sawCandidate = true
			var items []json.RawMessage
			if err := dec.Decode(&items); err == nil {
				if agents, ok := decodeAgents(items); ok {
					return agents, nil
				}
				lastErr = errors.New("agent discovery returned no usable agents")
			} else {
				lastErr = err
			}
		} else {
			var wrap struct {
				Agents []json.RawMessage `json:"agents"`
			}
			if err := dec.Decode(&wrap); err == nil && wrap.Agents != nil {
				if agents, ok := decodeAgents(wrap.Agents); ok {
					return agents, nil
				}
				lastErr = errors.New("agent discovery returned no usable agents")
			}
		}
	}
	if !sawCandidate {
		return nil, errors.New("agent discovery returned no JSON array")
	}
	if lastErr != nil {
		return nil, fmt.Errorf("parse agents JSON: %w", lastErr)
	}
	return nil, errors.New("agent discovery returned no usable JSON array")
}

// Capabilities is the probed OpenCode CLI surface.
type Capabilities struct {
	Name      string          `json:"name"`
	Path      string          `json:"path,omitempty"`
	Version   string          `json:"version,omitempty"`
	Installed bool            `json:"installed"`
	Flags     map[string]bool `json:"flags,omitempty"`
	Err       string          `json:"error,omitempty"`
	Setup     string          `json:"setup,omitempty"`
}

// HasFlag reports whether any given spelling was advertised by `run --help`.
func (c Capabilities) HasFlag(names ...string) bool {
	for _, n := range names {
		if c.Flags[n] {
			return true
		}
	}
	return false
}

// ExecutorSetup is shown when the OpenCode CLI is missing.
const ExecutorSetup = "Install OpenCode from https://opencode.ai/docs/ and ensure `opencode` is on PATH. Configure providers with `opencode auth login`, then verify with `opencode models`."

// probeTimeout bounds capability probes so the TUI never hangs.
const probeTimeout = 8 * time.Second

// Probe inspects the installed OpenCode CLI safely using help/version only.
func Probe(ctx context.Context) Capabilities {
	c := Capabilities{Name: "opencode", Flags: map[string]bool{}, Setup: ExecutorSetup}
	path, err := exec.LookPath("opencode")
	if err != nil {
		c.Err = "opencode not found on PATH"
		return c
	}
	c.Path = path
	c.Installed = true
	cctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	if r := proc.Run(cctx, proc.Spec{Path: path, Args: []string{"--version"}, MaxTailBytes: 4096, CancelGrace: 500 * time.Millisecond}); r.ExitCode == 0 {
		c.Version = strings.TrimSpace(redact.SanitizeLine(r.StdoutTail))
	}
	if r := proc.Run(cctx, proc.Spec{Path: path, Args: []string{"run", "--help"}, MaxTailBytes: 512 * 1024, CancelGrace: 500 * time.Millisecond}); r.ExitCode == 0 {
		c.Flags = parseHelpFlags(r.StdoutTail + "\n" + r.StderrTail)
	} else {
		c.Err = "opencode run --help failed: " + redact.SanitizeLine(r.StderrTail)
	}
	return c
}

var (
	helpFlagDeclRE = regexp.MustCompile(`^((?:--?[A-Za-z0-9][A-Za-z0-9_-]*)(?:\s*[,/]\s*(?:--?[A-Za-z0-9][A-Za-z0-9_-]*))*)(?:\s|=|$)`)
	helpFlagNameRE = regexp.MustCompile(`--?[A-Za-z0-9][A-Za-z0-9_-]*`)
)

// parseHelpFlags extracts flag declarations from CLI help text. Only flags at
// the start of a help line are accepted, so prose such as "same as --auto"
// cannot falsely advertise an unsupported flag.
func parseHelpFlags(help string) map[string]bool {
	flags := map[string]bool{}
	for _, line := range strings.Split(help, "\n") {
		trimmed := strings.TrimLeft(redact.StripANSI(line), " \t")
		if !strings.HasPrefix(trimmed, "-") {
			continue
		}
		decl := helpFlagDeclRE.FindStringSubmatch(trimmed)
		if len(decl) < 2 {
			continue
		}
		for _, name := range helpFlagNameRE.FindAllString(decl[1], -1) {
			if name == "-" || name == "--" {
				continue
			}
			flags[name] = true
		}
	}
	return flags
}

// DiscoverModels lists real models/providers via `opencode models`.
func DiscoverModels(ctx context.Context) ([]Model, error) {
	path, err := exec.LookPath("opencode")
	if err != nil {
		return nil, errors.New("opencode not found on PATH")
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r := proc.Run(cctx, proc.Spec{Path: path, Args: []string{"models"}, MaxTailBytes: 2 << 20, CancelGrace: time.Second})
	if !r.IsSuccess() {
		msg := redact.SanitizeLine(r.StderrTail)
		if msg == "" {
			msg = "exit code " + strconv.Itoa(r.ExitCode)
		}
		return nil, fmt.Errorf("opencode models failed: %s", msg)
	}
	models := ParseModels(r.StdoutTail)
	if len(models) == 0 {
		return nil, errors.New("opencode models returned no models; configure a provider with `opencode auth login`")
	}
	return models, nil
}

// DiscoverAgents lists real agents via `opencode debug agents`.
func DiscoverAgents(ctx context.Context) ([]AgentInfo, error) {
	path, err := exec.LookPath("opencode")
	if err != nil {
		return nil, errors.New("opencode not found on PATH")
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	r := proc.Run(cctx, proc.Spec{Path: path, Args: []string{"debug", "agents"}, MaxTailBytes: 2 << 20, CancelGrace: time.Second})
	if !r.IsSuccess() {
		msg := redact.SanitizeLine(r.StderrTail)
		if msg == "" {
			msg = "exit code " + strconv.Itoa(r.ExitCode)
		}
		return nil, fmt.Errorf("opencode debug agents failed: %s", msg)
	}
	agents, err := ParseAgents([]byte(r.StdoutTail))
	if err != nil {
		return nil, err
	}
	if len(agents) == 0 {
		return nil, errors.New("opencode returned no agents")
	}
	return agents, nil
}

// RunRequest is one approved execution request.
type RunRequest struct {
	RunID             string
	Prompt            string
	Workspace         string
	Model             string
	Agent             string
	Permissions       string // "standard" or "auto"
	SessionID         string // non-empty resumes that OpenCode session
	Resume            bool
	Concurrency       int
	DisableDelegation bool   // primary-only run (no delegated subagents in demo fixtures)
	FollowUp          string // sanitized operator follow-up for synthetic demo runs
	ResumeOf          string // source run ID for continuations/follow-ups
	OnEvent           func(event.Event)
}

// RunResult is the observed result of a subprocess run.
type RunResult struct {
	SessionID        string        `json:"session_id,omitempty"`
	ExitCode         int           `json:"exit_code"`
	Cancelled        bool          `json:"cancelled"`
	Completed        bool          `json:"completed"`
	Incomplete       bool          `json:"incomplete,omitempty"`
	Error            string        `json:"error,omitempty"`
	Usage            event.Usage   `json:"usage,omitempty"`
	StderrTail       string        `json:"stderr_tail,omitempty"`
	EventsSeen       int           `json:"events_seen"`
	EventsEmitted    int           `json:"events_emitted"`
	PermissionDenied bool          `json:"permission_denied,omitempty"`
	StartedAt        time.Time     `json:"started_at"`
	EndedAt          time.Time     `json:"ended_at"`
	PID              int           `json:"pid,omitempty"`
	PGID             int           `json:"pgid,omitempty"`
	Duration         time.Duration `json:"duration,omitempty"`
}

// Runner invokes a specific OpenCode binary. Path/Flags can be set by tests.
type Runner struct {
	Path  string
	Flags map[string]bool
}

// NewRunner builds a runner from probe capabilities.
func NewRunner(c Capabilities) *Runner {
	return &Runner{Path: c.Path, Flags: c.Flags}
}

// BuildRunArgs builds the OpenCode argument array for an approved request.
// It fails closed if a required capability is absent rather than silently
// dropping model/agent/session/permission intent.
func BuildRunArgs(req RunRequest, flags map[string]bool) ([]string, error) {
	has := func(names ...string) bool {
		for _, n := range names {
			if flags[n] {
				return true
			}
		}
		return false
	}
	if !has("--format") {
		return nil, errors.New("installed opencode does not advertise --format; structured run events are required")
	}
	args := []string{"run", "--format", "json"}
	if req.Model != "" {
		if !has("--model", "-m") {
			return nil, errors.New("installed opencode does not advertise --model")
		}
		if strings.HasPrefix(req.Model, "-") {
			return nil, fmt.Errorf("model ID %q must not start with '-'", req.Model)
		}
		args = append(args, "--model", req.Model)
	}
	if req.Agent != "" {
		if !has("--agent") {
			return nil, errors.New("installed opencode does not advertise --agent")
		}
		if strings.HasPrefix(req.Agent, "-") {
			return nil, fmt.Errorf("agent name %q must not start with '-'", req.Agent)
		}
		args = append(args, "--agent", req.Agent)
	}
	if req.SessionID != "" {
		if !has("--session", "-s") {
			return nil, errors.New("installed opencode does not advertise --session; cannot resume this session")
		}
		if strings.HasPrefix(req.SessionID, "-") {
			return nil, fmt.Errorf("session ID %q must not start with '-'", req.SessionID)
		}
		args = append(args, "--session", req.SessionID)
	}
	if req.Permissions == "auto" {
		if !has("--auto") {
			return nil, errors.New("installed opencode does not advertise --auto; cannot enable auto-approval")
		}
		args = append(args, "--auto")
	}
	if req.Prompt == "" {
		return nil, errors.New("approved prompt is empty")
	}
	// OpenCode run accepts the message as positional argument(s). Pass the
	// entire prompt as exactly one argument behind "--" so a prompt beginning
	// with a dash cannot be parsed as an option; no shell interpretation occurs.
	args = append(args, "--", req.Prompt)
	return args, nil
}

// Run executes an approved prompt with OpenCode and normalizes JSON events.
func (r *Runner) Run(ctx context.Context, req RunRequest) RunResult {
	res := RunResult{StartedAt: time.Now().UTC()}
	defer func() {
		res.EndedAt = time.Now().UTC()
		res.Duration = res.EndedAt.Sub(res.StartedAt)
	}()
	path := r.Path
	if path == "" {
		p, err := exec.LookPath("opencode")
		if err != nil {
			res.ExitCode = -1
			res.Error = "opencode not found on PATH"
			// Preserve a supplied session ID so a resume can retry the same
			// session once the CLI is available again.
			res.SessionID = req.SessionID
			return res
		}
		path = p
	}
	flags := r.Flags
	if flags == nil {
		flags = map[string]bool{"--format": true, "--model": true, "-m": true, "--agent": true, "--session": true, "-s": true, "--auto": true}
	}
	args, err := BuildRunArgs(req, flags)
	if err != nil {
		res.ExitCode = -1
		res.Error = err.Error()
		res.SessionID = req.SessionID
		return res
	}
	rootID := "executor"
	rootName := req.Agent
	if rootName == "" {
		rootName = "executor"
	}
	rootID = "executor:" + rootName
	var emitMu sync.Mutex
	emit := func(e event.Event) {
		if req.OnEvent == nil {
			return
		}
		if e.Source == "" {
			e.Source = "executor"
		}
		if e.RunID == "" {
			e.RunID = req.RunID
		}
		emitMu.Lock()
		defer emitMu.Unlock()
		res.EventsEmitted++
		req.OnEvent(e)
	}

	now := func(ts float64) time.Time {
		if ts > 0 {
			// OpenCode timestamps are Unix milliseconds.
			return time.UnixMilli(int64(ts)).UTC()
		}
		return time.Now().UTC()
	}

	var st runStreamState
	st.rootID = rootID
	st.res = &res
	st.emit = emit
	st.now = now
	st.req = req

	res.PID = 0
	pr := proc.Run(ctx, proc.Spec{
		Path:         path,
		Args:         args,
		Dir:          req.Workspace,
		Env:          nil,
		MaxLineBytes: 4 << 20,
		MaxTailBytes: 128 << 10,
		CancelGrace:  2 * time.Second,
		OnStart: func(pid, pgid int) {
			res.PID = pid
			res.PGID = pgid
		},
		OnStdoutLine: func(line string) {
			st.handleLine(line)
		},
		OnStderrLine: func(line string) {
			st.handleStderr(line)
		},
	})
	st.flushText()
	st.flushStepMarkers(time.Now().UTC())
	res.ExitCode = pr.ExitCode
	res.Cancelled = pr.Cancelled || ctx.Err() != nil
	res.StderrTail = redact.Truncate(redact.Clean(pr.StderrTail), 4000)
	res.EventsSeen = st.linesParsed
	if res.SessionID == "" {
		res.SessionID = req.SessionID
	}
	res.Usage = st.usage
	res.PermissionDenied = st.permissionDenied

	switch {
	case res.Cancelled:
		res.Error = "cancelled"
	case pr.Err != nil:
		res.Error = redact.SanitizeLine(pr.Err.Error())
		if res.Error == "" {
			res.Error = "failed to run opencode"
		}
	case pr.ExitCode != 0:
		msg := st.lastError
		if msg == "" {
			msg = redact.SanitizeLine(pr.StderrTail)
		}
		if msg == "" {
			msg = "opencode exited with code " + strconv.Itoa(pr.ExitCode)
		}
		res.Error = redact.Truncate(msg, 400)
		if st.sawStepFinish && res.Error != "" {
			// Steps ran before the failure; keep the error explicit.
		}
	default:
		if st.sawStepFinish {
			res.Completed = true
		} else {
			res.Incomplete = true
			res.Error = "incomplete stream: opencode exited 0 without a step_finish event"
		}
	}
	return res
}

type runStreamState struct {
	rootID           string
	req              RunRequest
	res              *RunResult
	emit             func(event.Event)
	now              func(float64) time.Time
	linesParsed      int
	usage            event.Usage
	lastError        string
	sawStepFinish    bool
	permissionDenied bool
	stepCount        int

	// OpenCode text/reasoning events carry incremental deltas that share a
	// message/part identity. Accumulate contiguous deltas and emit one
	// normalized event per part/segment instead of one row per token chunk.
	pendingText  *streamTextAccum
	textSegments map[string]int

	// stepMarkerBuf holds a bounded tail of streamed assistant text so
	// explicit planned-step markers can be recognized even when a provider
	// splits a marker across text deltas or part updates.
	stepMarkerBuf  string
	stepMarkerSeen map[string]bool
}

const (
	maxPendingTextBytes  = 64 * 1024
	maxStepMarkerBufTail = 2048
)

type stepMarkerPattern struct {
	re          *regexp.Regexp
	actionGroup int // submatch pair index for action
	indexGroup  int // submatch pair index for numeric step index
}

var stepMarkerActionPattern = `(START(?:ED|ING)?|BEGIN(?:NING)?|COMPLETE(?:D)?|DONE|END(?:ED|ING)?|FINISH(?:ED|ING)?|CLOSE(?:D)?|SUCCESS(?:FUL)?|IN[_\s-]?PROGRESS)`

var stepMarkerPatterns = []stepMarkerPattern{
	{
		// Canonical and common variants:
		// [[PROMPTHELM_STEP_START:1]], PROMPTHELM_STEP_COMPLETE 1,
		// PROMPTHELM:STEP:START:1, <!-- PROMPTHELM_STEP_COMPLETE:1 -->.
		re:          regexp.MustCompile(`(?i)PROMPTHELM[\s:_#=\-|/]*(?:STEP[\s:_#=\-|/]*)?` + stepMarkerActionPattern + `[\s:_#=\-|/]*(?:(?:INDEX|STEP)[\s:_#=\-|/]*)?#?(\d+)`),
		actionGroup: 2,
		indexGroup:  4,
	},
	{
		// Index-before-action variant: PROMPTHELM_STEP_1_START.
		re:          regexp.MustCompile(`(?i)PROMPTHELM[\s:_#=\-|/]*(?:STEP[\s:_#=\-|/]*)?#?(\d+)[\s:_#=\-|/]*` + stepMarkerActionPattern),
		actionGroup: 4,
		indexGroup:  2,
	},
	{
		// Bracket/wrapper variant without the product prefix:
		// [STEP_START:1], <<STEP_COMPLETE 1>>, {{STEP_DONE:1}}.
		re:          regexp.MustCompile(`(?i)(?:\[\[|\[|<<<|<<|<|<!--|@@|\{\{|\()[ \t]*STEP[\s:_#=\-|/]*` + stepMarkerActionPattern + `[\s:_#=\-|/]*(?:(?:INDEX|STEP)[\s:_#=\-|/]*)?#?(\d+)`),
		actionGroup: 2,
		indexGroup:  4,
	},
	{
		// A standalone line variant: STEP_START:1.
		re:          regexp.MustCompile(`(?im)(?:^|[\r\n])[ \t>*` + "`" + `#-]*STEP[\s:_#=\-|/]*` + stepMarkerActionPattern + `[\s:_#=\-|/]*(?:(?:INDEX|STEP)[\s:_#=\-|/]*)?#?(\d+)`),
		actionGroup: 2,
		indexGroup:  4,
	},
}

type streamTextAccum struct {
	kind      string
	key       string
	sessionID string
	messageID string
	partID    string
	start     string
	lastTime  time.Time
	text      strings.Builder
}

type ocEnvelope struct {
	Type        string   `json:"type"`
	Timestamp   float64  `json:"timestamp"`
	SessionID   string   `json:"sessionID"`
	Part        *ocPart  `json:"part"`
	Error       *ocError `json:"error"`
	Attempt     int      `json:"attempt"`
	NextRetryAt float64  `json:"nextRetryAt"`
	Jobs        []ocJob  `json:"jobs"`
}

type ocError struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	Message string `json:"message"`
}

type ocJob struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
}

type ocPart struct {
	ID        string       `json:"id"`
	PartID    string       `json:"partID"`
	SessionID string       `json:"sessionID"`
	MessageID string       `json:"messageID"`
	Type      string       `json:"type"`
	Text      string       `json:"text"`
	Tool      string       `json:"tool"`
	State     *ocToolState `json:"state"`
	Time      *ocTime      `json:"time"`
	Reason    string       `json:"reason"`
	Cost      *float64     `json:"cost"`
	Tokens    *ocTokens    `json:"tokens"`
}

type ocToolState struct {
	Status   string         `json:"status"`
	Input    map[string]any `json:"input"`
	Output   string         `json:"output"`
	Title    string         `json:"title"`
	Error    string         `json:"error"`
	Metadata map[string]any `json:"metadata"`
	Time     *ocTime        `json:"time"`
}

type ocTime struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

type ocTokens struct {
	Total     *int64 `json:"total"`
	Input     *int64 `json:"input"`
	Output    *int64 `json:"output"`
	Reasoning *int64 `json:"reasoning"`
	Cache     *struct {
		Read  *int64 `json:"read"`
		Write *int64 `json:"write"`
	} `json:"cache"`
}

func (s *runStreamState) handleLine(raw string) {
	line := strings.TrimSpace(raw)
	if line == "" {
		return
	}
	var env ocEnvelope
	if err := json.Unmarshal([]byte(line), &env); err != nil {
		// Non-JSON stdout is tolerated as sanitized info text. Also scan it
		// for standalone step markers so transports that relay helper output
		// do not lose explicit boundaries.
		s.flushText()
		now := time.Now().UTC()
		s.emitNormalized(event.Event{
			ID:       "oc:raw:" + event.Hash(line),
			Time:     now,
			Type:     event.Info,
			Text:     redact.Truncate(redact.Clean(line), 400),
			Source:   "executor",
			AgentID:  s.rootID,
			ParentID: "",
			Status:   "stdout",
		})
		s.consumeStepMarkerText(line+"\n", now)
		return
	}
	s.linesParsed++
	if env.SessionID != "" && s.res.SessionID == "" {
		s.res.SessionID = redact.SanitizeLine(env.SessionID)
	}
	ts := s.now(env.Timestamp)
	if env.Type != "text" && env.Type != "reasoning" {
		// Any non-delta event closes the current streaming text part. Finish
		// scanning any held marker before a following tool/model-turn event so
		// step boundaries stay ordered before the activity that follows them.
		s.flushText()
		s.flushStepMarkers(ts)
	}
	switch env.Type {
	case "step_start":
		s.stepCount++
		part := env.Part
		id := ""
		if part != nil {
			id = part.ID
		}
		if id == "" {
			id = "step-" + strconv.Itoa(s.stepCount)
		}
		if s.res.SessionID == "" && part != nil && part.SessionID != "" {
			s.res.SessionID = redact.SanitizeLine(part.SessionID)
		}
		s.emitNormalized(event.Event{
			ID:       "oc:step_start:" + id,
			Time:     ts,
			Type:     event.StepStarted,
			Source:   "executor",
			AgentID:  s.rootID,
			Name:     "step",
			Status:   "started",
			Text:     "step " + strconv.Itoa(s.stepCount) + " started",
			Data:     map[string]any{"kind": "model_turn", "turn": s.stepCount},
			Reported: true,
		})
	case "step_finish":
		s.sawStepFinish = true
		part := env.Part
		id := ""
		reason := ""
		var usage event.Usage
		if part != nil {
			id = part.ID
			reason = part.Reason
			if part.Tokens != nil {
				if part.Tokens.Input != nil {
					usage.InputTokens = event.Int64(*part.Tokens.Input)
				}
				if part.Tokens.Output != nil {
					usage.OutputTokens = event.Int64(*part.Tokens.Output)
				}
				if part.Tokens.Reasoning != nil {
					usage.ReasoningTokens = event.Int64(*part.Tokens.Reasoning)
				}
				if part.Tokens.Total != nil {
					usage.TotalTokens = event.Int64(*part.Tokens.Total)
				}
				if part.Tokens.Cache != nil {
					if part.Tokens.Cache.Read != nil {
						usage.CacheReadTokens = event.Int64(*part.Tokens.Cache.Read)
					}
					if part.Tokens.Cache.Write != nil {
						usage.CacheWriteTokens = event.Int64(*part.Tokens.Cache.Write)
					}
				}
				usage.Source = "reported by opencode"
			}
			if part.Cost != nil {
				usage.CostUSD = event.Float64(*part.Cost)
				if usage.Source == "" {
					usage.Source = "reported by opencode"
				}
			}
		}
		if id == "" {
			id = "step-" + strconv.Itoa(s.stepCount)
		}
		if usage.Known() {
			s.usage.Merge(usage)
			s.res.Usage = s.usage
		}
		var up *event.Usage
		if usage.Known() {
			u := usage
			up = &u
		}
		text := "step " + strconv.Itoa(s.stepCount) + " finished"
		if reason != "" {
			text += " (" + redact.SanitizeLine(reason) + ")"
		}
		s.emitNormalized(event.Event{
			ID:       "oc:step_finish:" + id,
			Time:     ts,
			Type:     event.StepCompleted,
			Source:   "executor",
			AgentID:  s.rootID,
			Name:     "step",
			Status:   sanitizeToken(reason),
			Text:     text,
			Data:     map[string]any{"kind": "model_turn", "turn": s.stepCount},
			Usage:    up,
			Reported: true,
		})
	case "text":
		s.handleTextDelta(env, ts, "text")
	case "reasoning":
		s.handleTextDelta(env, ts, "reasoning")
	case "tool_use":
		s.handleTool(env, ts)
	case "retry":
		msg := ""
		data := map[string]any{"attempt": env.Attempt, "error": msg}
		if env.Error != nil {
			msg = redact.SanitizeLine(env.Error.Message)
			data["error"] = msg
			if errType := redact.SanitizeLine(env.Error.Type); errType != "" {
				data["error_type"] = errType
			}
		}
		if env.NextRetryAt > 0 {
			data["next_retry_at"] = int64(env.NextRetryAt)
		}
		s.emitNormalized(event.Event{
			ID:       "oc:retry:" + strconv.FormatInt(int64(env.Timestamp), 10) + ":" + strconv.Itoa(env.Attempt),
			Time:     ts,
			Type:     event.Retry,
			Source:   "executor",
			AgentID:  s.rootID,
			Name:     "retry",
			Status:   "retrying",
			Text:     fmt.Sprintf("retry scheduled (attempt %d): %s", env.Attempt, msg),
			Data:     data,
			Reported: true,
		})
	case "background_wait":
		jobs := make([]string, 0, len(env.Jobs))
		for _, j := range env.Jobs {
			jobs = append(jobs, j.ID)
			title := redact.SanitizeLine(j.Title)
			if title == "" {
				title = redact.SanitizeLine(j.Kind)
			}
			name := title
			if j.Kind != "" && !strings.Contains(strings.ToLower(title), strings.ToLower(j.Kind)) {
				name = redact.SanitizeLine(j.Kind) + ": " + title
			}
			if name == "" {
				name = "background job"
			}
			// A background job is tracked as an observable wait, not an
			// active agent; its status is waiting until the run finishes.
			s.emitNormalized(event.Event{
				ID:       "oc:bg:" + j.ID + ":" + strconv.FormatInt(int64(env.Timestamp), 10),
				Time:     ts,
				Type:     event.AgentStarted,
				Source:   "executor",
				AgentID:  "bg:" + j.ID,
				ParentID: s.rootID,
				Name:     name,
				Status:   "waiting",
				Text:     "background job waiting: " + name,
				Data:     map[string]any{"role": "background", "kind": j.Kind, "job_id": j.ID},
				Reported: true,
			})
			// Mark waiting rather than active for background jobs.
			s.emit(event.Event{
				ID:       "oc:bgwait:" + j.ID + ":" + strconv.FormatInt(int64(env.Timestamp), 10),
				Time:     ts,
				Type:     event.BackgroundWait,
				Source:   "executor",
				AgentID:  "bg:" + j.ID,
				ParentID: s.rootID,
				Name:     name,
				Status:   "waiting",
				Text:     "waiting for " + name,
				Reported: true,
			})
		}
		_ = jobs
	case "error":
		msg := "opencode error"
		if env.Error != nil {
			if env.Error.Message != "" {
				msg = redact.SanitizeLine(env.Error.Message)
			} else if env.Error.Type != "" {
				msg = redact.SanitizeLine(env.Error.Type)
			}
		}
		s.lastError = msg
		s.emitNormalized(event.Event{
			ID:       "oc:error:" + strconv.FormatInt(int64(env.Timestamp), 10) + ":" + event.Hash(msg),
			Time:     ts,
			Type:     event.Error,
			Source:   "executor",
			AgentID:  s.rootID,
			Name:     "error",
			Status:   "error",
			Text:     msg,
			Data:     map[string]any{"error": msg},
			Reported: true,
		})
	default:
		// Unknown event types from future OpenCode versions are recorded as
		// info without failing the run.
		s.emitNormalized(event.Event{
			ID:       "oc:unknown:" + env.Type + ":" + strconv.FormatInt(int64(env.Timestamp), 10) + ":" + event.Hash(line),
			Time:     ts,
			Type:     event.Info,
			Source:   "executor",
			AgentID:  s.rootID,
			Name:     redact.SanitizeLine(env.Type),
			Status:   "unknown",
			Text:     "unhandled event type: " + redact.SanitizeLine(env.Type),
			Reported: true,
		})
	}
}

func (s *runStreamState) handleTextDelta(env ocEnvelope, ts time.Time, kind string) {
	part := env.Part
	if part == nil || part.Text == "" {
		return
	}
	if kind == "text" {
		// Feed raw text deltas even when a marker is split across part
		// identities or delayed chunks; marker emission is independent of the
		// coalesced display text events.
		s.consumeStepMarkerText(part.Text, ts)
	}
	start := ""
	if part.Time != nil {
		start = strconv.FormatInt(int64(part.Time.Start), 10)
	}
	key := strings.Join([]string{kind, env.SessionID, part.MessageID, part.ID, start}, "\x00")
	if s.pendingText != nil && s.pendingText.key != key {
		s.flushText()
	}
	if s.pendingText == nil {
		s.pendingText = &streamTextAccum{
			kind:      kind,
			key:       key,
			sessionID: env.SessionID,
			messageID: part.MessageID,
			partID:    part.ID,
			start:     start,
		}
	}
	if room := maxPendingTextBytes - s.pendingText.text.Len(); room > 0 {
		delta := part.Text
		if len(delta) > room {
			cut := room
			for cut > 0 && !utf8.RuneStart(delta[cut]) {
				cut--
			}
			if cut == 0 {
				cut = room
			}
			delta = delta[:cut]
		}
		s.pendingText.text.WriteString(delta)
	}
	s.pendingText.lastTime = ts
}

// flushText emits the accumulated contiguous text/reasoning part at a part,
// tool, step, error, or stream boundary.
func (s *runStreamState) flushText() {
	a := s.pendingText
	if a == nil {
		return
	}
	s.pendingText = nil
	text := redact.Clean(a.text.String())
	if text == "" {
		return
	}
	typ := event.Text
	name := "assistant"
	status := "stream"
	idPrefix := "oc:text"
	maxLen := 4000
	if a.kind == "reasoning" {
		typ = event.Reasoning
		name = "reasoning"
		status = "reported"
		idPrefix = "oc:reasoning"
		maxLen = 2000
	}
	if s.textSegments == nil {
		s.textSegments = map[string]int{}
	}
	seg := s.textSegments[a.key]
	s.textSegments[a.key] = seg + 1
	id := "oc:" + event.StableID(idPrefix, a.sessionID, a.messageID, a.partID, a.start)
	if seg > 0 {
		id += ":" + strconv.Itoa(seg+1)
	}
	ts := a.lastTime
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	s.emitNormalized(event.Event{
		ID:       id,
		Time:     ts,
		Type:     typ,
		Source:   "executor",
		AgentID:  s.rootID,
		Name:     name,
		Status:   status,
		Text:     redact.Truncate(text, maxLen),
		Reported: true,
	})
}

type stepMarkerMatch struct {
	start  int
	end    int
	action string
	index  int
}

func stepMarkerAction(raw string) string {
	upper := strings.ToUpper(strings.TrimSpace(raw))
	switch {
	case strings.Contains(upper, "START"), strings.Contains(upper, "BEGIN"),
		strings.Contains(upper, "PROGRESS"), strings.Contains(upper, "RUNNING"):
		return "start"
	case strings.Contains(upper, "COMPLET"), strings.Contains(upper, "DONE"),
		strings.Contains(upper, "END"), strings.Contains(upper, "FINISH"),
		strings.Contains(upper, "CLOSE"), strings.Contains(upper, "SUCCESS"):
		return "complete"
	}
	return ""
}

func findStepMarker(buf string) (stepMarkerMatch, bool) {
	var best stepMarkerMatch
	found := false
	for _, pat := range stepMarkerPatterns {
		pos := 0
		for pos < len(buf) {
			locs := pat.re.FindStringSubmatchIndex(buf[pos:])
			if locs == nil || len(locs) <= pat.indexGroup+1 || len(locs) <= pat.actionGroup+1 {
				break
			}
			action := stepMarkerAction(buf[pos+locs[pat.actionGroup] : pos+locs[pat.actionGroup+1]])
			idxStart := pos + locs[pat.indexGroup]
			idxEnd := pos + locs[pat.indexGroup+1]
			// A leading '-' that is not acting as a separator after the action
			// word (for example STEP_START:-1 or STEP_START -1) is a sign, not
			// a positive step index. A hyphen style separator (STEP_START-1)
			// is still tolerated.
			negative := idxStart > 0 && buf[idxStart-1] == '-' && (idxStart < 2 || !isASCIIWordByte(buf[idxStart-2]))
			idx, err := strconv.Atoi(buf[idxStart:idxEnd])
			if action == "" || negative || err != nil || idx <= 0 {
				// Skip only this occurrence; a later valid marker in the same
				// buffer must still be discoverable.
				advance := locs[0] + 1
				if advance <= 0 {
					advance = 1
				}
				pos += advance
				continue
			}
			cand := stepMarkerMatch{start: pos + locs[0], end: pos + locs[1], action: action, index: idx}
			if !found || cand.start < best.start || (cand.start == best.start && cand.end > best.end) {
				best = cand
				found = true
			}
			break
		}
	}
	return best, found
}

func isASCIIWordByte(b byte) bool {
	return b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// consumeStepMarkerText appends a sanitized text delta and emits any complete
// planned-step markers. A match ending at the buffer edge is held until the
// next delta or explicit flush because a split index ("1" then "2") must not be
// emitted as the wrong step.
func (s *runStreamState) consumeStepMarkerText(text string, ts time.Time) {
	if text == "" {
		return
	}
	s.stepMarkerBuf += redact.StripANSI(text)
	s.stepMarkerBuf = s.scanStepMarkers(s.stepMarkerBuf, ts, false)
}

// flushStepMarkers resolves a marker whose end coincides with a stream, text
// part, or event boundary.
func (s *runStreamState) flushStepMarkers(ts time.Time) {
	if s.stepMarkerBuf == "" {
		return
	}
	s.stepMarkerBuf = s.scanStepMarkers(s.stepMarkerBuf, ts, true)
	s.stepMarkerBuf = ""
}

func (s *runStreamState) scanStepMarkers(buf string, ts time.Time, final bool) string {
	for len(buf) > 0 {
		m, ok := findStepMarker(buf)
		if !ok {
			if len(buf) > maxStepMarkerBufTail {
				return buf[len(buf)-maxStepMarkerBufTail:]
			}
			return buf
		}
		if m.start > 0 {
			buf = buf[m.start:]
			m.end -= m.start
			m.start = 0
		}
		if !final && m.end == len(buf) {
			// The index may be split across deltas or followed by a closing
			// delimiter in the next chunk; keep the candidate buffered.
			return buf
		}
		if m.end < len(buf) && isASCIIWordByte(buf[m.end]) {
			// e.g. STEP_START:1x is not a valid marker; resume searching
			// after the start of this candidate.
			buf = buf[1:]
			continue
		}
		s.emitStepMarker(m.action, m.index, ts)
		buf = buf[m.end:]
	}
	return ""
}

func (s *runStreamState) emitStepMarker(action string, idx int, ts time.Time) {
	if idx <= 0 || action == "" {
		return
	}
	if s.stepMarkerSeen == nil {
		s.stepMarkerSeen = map[string]bool{}
	}
	key := action + ":" + strconv.Itoa(idx)
	if s.stepMarkerSeen[key] {
		return
	}
	s.stepMarkerSeen[key] = true
	typ := event.StepStarted
	status := "started"
	verb := "started"
	if action == "complete" {
		typ = event.StepCompleted
		status = "completed"
		verb = "completed"
	}
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	s.emitNormalized(event.Event{
		ID:       "oc:planned_step:" + action + ":" + strconv.Itoa(idx),
		Time:     ts,
		Type:     typ,
		Source:   "executor",
		AgentID:  s.rootID,
		Name:     "step",
		Status:   status,
		Text:     "planned step " + strconv.Itoa(idx) + " " + verb,
		Data:     map[string]any{"index": idx, "kind": "planned_step", "source": "executor_marker"},
		Reported: true,
	})
}

func (s *runStreamState) handleTool(env ocEnvelope, ts time.Time) {
	part := env.Part
	if part == nil || part.State == nil {
		return
	}
	st := part.State
	callID := part.ID
	if callID == "" {
		callID = part.PartID
	}
	if callID == "" {
		callID = event.Hash(part.Tool, st.Output, st.Error)
	}
	tool := redact.SanitizeLine(part.Tool)
	if tool == "" {
		tool = "tool"
	}
	// The JSON tool part may also carry the tool name under state.input/name.
	inputSummary := summarizeInput(st.Input)
	output := redact.Clean(st.Output)
	if output == "" && st.Error != "" {
		output = redact.Clean(st.Error)
	}
	eventTime := ts
	if st.Time != nil && st.Time.End > 0 {
		eventTime = s.now(st.Time.End)
	}
	failed := strings.EqualFold(st.Status, "error") || st.Error != ""
	terminal := st.Status == "" || failed ||
		strings.EqualFold(st.Status, "completed") || strings.EqualFold(st.Status, "done") ||
		strings.EqualFold(st.Status, "success")
	lowerTool := strings.ToLower(tool)
	isSubagent := lowerTool == "task" || lowerTool == "subagent" || lowerTool == "agent" || lowerTool == "delegate" || strings.Contains(lowerTool, "subagent")
	childID := "child:" + callID
	childName := ""
	task := ""
	startTime := eventTime
	if st.Time != nil && st.Time.Start > 0 {
		startTime = s.now(st.Time.Start)
	}
	if isSubagent {
		childName = firstInputString(st.Input, "subagent_type", "agent", "name", "description")
		if childName == "" {
			childName = "subagent"
		}
		task = firstInputString(st.Input, "description", "prompt", "task")
		if task == "" {
			task = inputSummary
		}
	}
	if !terminal {
		// OpenCode may emit pending/running updates before the terminal tool
		// state. Emit a distinct start event (never the terminal dedup ID) so a
		// later completed/error update with output is not dropped.
		startStatus := sanitizeToken(st.Status)
		if startStatus == "" {
			startStatus = "started"
		}
		s.emitNormalized(event.Event{
			ID:      "oc:tool_started:" + callID + ":" + startStatus,
			Time:    ts,
			Type:    event.ToolStarted,
			Source:  "executor",
			AgentID: s.rootID,
			Name:    tool,
			Status:  startStatus,
			Text:    "tool started: " + tool,
			Data: map[string]any{
				"tool": tool, "input": inputSummary, "title": redact.SanitizeLine(st.Title),
			},
			Reported: true,
		})
		if isSubagent {
			// Track delegated work as an active child from its running/pending
			// state so step verification waits for it to finish or fail.
			s.emitNormalized(event.Event{
				ID:       "oc:agent_started:" + childID,
				Time:     startTime,
				Type:     event.AgentStarted,
				Source:   "executor",
				AgentID:  childID,
				ParentID: s.rootID,
				Name:     redact.SanitizeLine(childName),
				Status:   "active",
				Text:     redact.Truncate(redact.SanitizeLine(task), 240),
				Data:     map[string]any{"role": "subagent", "tool": tool, "call_id": callID, "state": startStatus},
				Reported: true,
			})
		}
		return
	}
	evType := event.ToolCompleted
	status := "completed"
	if failed {
		evType = event.ToolFailed
		status = "error"
	}
	preOutcome := event.ClassifyToolOutcome(tool, status, st.Error, output)
	if failed && preOutcome.NotFailure {
		status = "observed"
	}
	if isSubagent {
		s.emitNormalized(event.Event{
			ID:       "oc:agent_started:" + childID,
			Time:     startTime,
			Type:     event.AgentStarted,
			Source:   "executor",
			AgentID:  childID,
			ParentID: s.rootID,
			Name:     redact.SanitizeLine(childName),
			Status:   "active",
			Text:     redact.Truncate(redact.SanitizeLine(task), 240),
			Data:     map[string]any{"role": "subagent", "tool": tool, "call_id": callID},
			Reported: true,
		})
		childEv := event.Event{
			ID:       "oc:tool:" + callID,
			Time:     eventTime,
			Type:     evType,
			Source:   "executor",
			AgentID:  childID,
			ParentID: s.rootID,
			Name:     tool,
			Status:   status,
			Text:     toolSummary(tool, inputSummary, output, st.Error),
			Data: map[string]any{
				"tool": tool, "input": inputSummary, "output": redact.Truncate(output, 2000),
				"error": redact.SanitizeLine(st.Error), "title": redact.SanitizeLine(st.Title),
				"subagent": true,
			},
			Reported: true,
		}
		event.ApplyOutcome(&childEv, tool)
		s.emitNormalized(childEv)
		childStatus := "done"
		if failed && !preOutcome.NotFailure {
			childStatus = "failed"
		}
		s.emitNormalized(event.Event{
			ID:       "oc:agent_completed:" + childID,
			Time:     eventTime,
			Type:     event.AgentCompleted,
			Source:   "executor",
			AgentID:  childID,
			ParentID: s.rootID,
			Name:     redact.SanitizeLine(childName),
			Status:   childStatus,
			Text:     redact.Truncate(redact.SanitizeLine(task), 240),
			Data:     map[string]any{"role": "subagent", "error": redact.SanitizeLine(st.Error)},
			Reported: true,
		})
		s.emitNormalized(event.Event{
			ID:       "oc:parenttool:" + callID,
			Time:     eventTime,
			Type:     event.Info,
			Source:   "executor",
			AgentID:  s.rootID,
			Name:     tool,
			Status:   status,
			Text:     "delegated to " + redact.SanitizeLine(childName) + " via " + tool,
			Reported: true,
		})
		return
	}

	toolEv := event.Event{
		ID:      "oc:tool:" + callID,
		Time:    eventTime,
		Type:    evType,
		Source:  "executor",
		AgentID: s.rootID,
		Name:    tool,
		Status:  status,
		Text:    toolSummary(tool, inputSummary, output, st.Error),
		Data: map[string]any{
			"tool": tool, "input": inputSummary, "output": redact.Truncate(output, 2000),
			"error": redact.SanitizeLine(st.Error), "title": redact.SanitizeLine(st.Title),
		},
		Reported: true,
	}
	event.ApplyOutcome(&toolEv, tool)
	s.emitNormalized(toolEv)
	if testName, testStatus, detail, ok := detectReportedTest(tool, inputSummary, st.Title, output, st.Error, failed); ok {
		s.emitNormalized(event.Event{
			ID:       "oc:test:" + callID,
			Time:     eventTime,
			Type:     event.TestResult,
			Source:   "executor",
			AgentID:  s.rootID,
			Name:     testName,
			Status:   testStatus,
			Text:     testName + " — " + testStatus,
			Data:     map[string]any{"detail": redact.Truncate(detail, 800)},
			Reported: true,
		})
	}
}

func (s *runStreamState) handleStderr(raw string) {
	line := strings.TrimSpace(redact.StripANSI(raw))
	if line == "" {
		return
	}
	lower := strings.ToLower(line)
	if strings.Contains(lower, "permission") && (strings.Contains(lower, "auto-reject") || strings.Contains(lower, "auto reject") || strings.Contains(lower, "rejected") || strings.Contains(lower, "requested")) {
		s.permissionDenied = true
		s.emitNormalized(event.Event{
			ID:      "oc:permission:" + event.Hash(line),
			Time:    time.Now().UTC(),
			Type:    event.PermissionAsked,
			Source:  "executor",
			AgentID: s.rootID,
			Name:    "permission",
			Status:  "auto-rejected",
			Text:    redact.Truncate(redact.Clean(line), 300),
			Data: map[string]any{
				"recovery": "OpenCode non-interactive run auto-rejects permission requests; set permissions to auto (--auto) in /settings or answer in OpenCode.",
			},
			Reported: true,
		})
	}
}

func (s *runStreamState) emitNormalized(e event.Event) {
	if e.RunID == "" {
		e.RunID = s.req.RunID
	}
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	}
	if e.Reported {
		e.Verified = false
	}
	s.emit(e)
}

func summarizeInput(m map[string]any) string {
	if len(m) == 0 {
		return ""
	}
	keys := []string{"command", "cmd", "filePath", "file_path", "path", "pattern", "query", "description", "prompt", "url", "subagent_type", "agent"}
	var parts []string
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if str := scalarString(v); str != "" {
				parts = append(parts, redact.SanitizeLine(str))
			}
		}
	}
	if len(parts) == 0 {
		// Stable summary of remaining keys.
		ks := make([]string, 0, len(m))
		for k := range m {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		for _, k := range ks {
			if str := scalarString(m[k]); str != "" {
				parts = append(parts, k+"="+redact.SanitizeLine(str))
			}
			if len(parts) >= 3 {
				break
			}
		}
	}
	return redact.Truncate(strings.Join(parts, " · "), 300)
}

func scalarString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case []any:
		var parts []string
		for _, item := range x {
			if s := scalarString(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, " ")
	}
	return ""
}

func firstInputString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s := redact.SanitizeLine(scalarString(v)); s != "" {
				return s
			}
		}
	}
	return ""
}

func toolSummary(tool, input, output, errMsg string) string {
	base := tool
	if input != "" {
		base += " · " + input
	}
	if errMsg != "" {
		base += " — " + redact.SanitizeLine(errMsg)
	} else if output != "" {
		first := firstNonEmptyLine(output)
		if first != "" {
			base += " → " + first
		}
	}
	return redact.Truncate(base, 400)
}

func firstNonEmptyLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			return redact.Truncate(t, 140)
		}
	}
	return ""
}

// isTestRunnerCommand reports whether a shell command segment actually runs a
// recognized test runner. It deliberately rejects read-only commands (cat,
// grep, echo, ...) that merely mention test names or the words "go test" in
// their arguments or output, so ordinary shell reads never become false pass
// labels.
func isTestRunnerCommand(command string) (string, bool) {
	cmd := strings.TrimSpace(redact.StripANSI(command))
	if cmd == "" {
		return "", false
	}
	// Split into simple shell command segments on common separators.
	segs := splitShellSegments(cmd)
	for _, raw := range segs {
		seg := strings.TrimSpace(raw)
		if seg == "" {
			continue
		}
		// Unwrap simple `sh -c "..."` / `bash -c '...'`.
		lower := strings.ToLower(seg)
		for _, prefix := range []string{"sh -c ", "bash -c ", "/bin/sh -c ", "/bin/bash -c ", "zsh -c "} {
			if strings.HasPrefix(lower, prefix) {
				inner := strings.TrimSpace(seg[len(prefix):])
				inner = strings.Trim(inner, `"'`)
				if inner != "" {
					if name, ok := isTestRunnerCommand(inner); ok {
						return name, true
					}
				}
			}
		}
		// Strip leading key=value env assignments and common wrappers.
		fields := strings.Fields(seg)
		for len(fields) > 0 {
			f := fields[0]
			if strings.Contains(f, "=") && !strings.HasPrefix(f, "-") && !strings.HasPrefix(f, "=") {
				fields = fields[1:]
				continue
			}
			switch strings.ToLower(f) {
			case "sudo", "env", "time", "command", "nohup", "nice", "stdbuf", "xvfb-run":
				fields = fields[1:]
				continue
			}
			break
		}
		if len(fields) == 0 {
			continue
		}
		norm := strings.Join(fields, " ")
		lower = strings.ToLower(norm)
		if strings.HasPrefix(lower, "command=") {
			lower = strings.TrimPrefix(lower, "command=")
			norm = strings.TrimPrefix(norm, "command=")
		}
		if strings.HasPrefix(lower, "cmd=") {
			lower = strings.TrimPrefix(lower, "cmd=")
			norm = strings.TrimPrefix(norm, "cmd=")
		}
		if isTestRunnerSegment(lower) {
			return redact.SanitizeLine(norm), true
		}
	}
	return "", false
}

func splitShellSegments(cmd string) []string {
	var out []string
	var cur strings.Builder
	inSingle, inDouble := false, false
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch c {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '\n', ';':
			if !inSingle && !inDouble {
				out = append(out, cur.String())
				cur.Reset()
				continue
			}
		case '&', '|':
			if !inSingle && !inDouble {
				// Keep `2>&1` and file redirections attached to the segment.
				if c == '&' && i > 0 && (cmd[i-1] == '>' || cmd[i-1] == '<') {
					cur.WriteByte(c)
					continue
				}
				if i+1 < len(cmd) && cmd[i+1] == c {
					i++
				}
				out = append(out, cur.String())
				cur.Reset()
				continue
			}
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func isTestRunnerSegment(lower string) bool {
	if lower == "" {
		return false
	}
	// Reject explicit file-reading commands even when their argument mentions
	// a test command. (Chains like `cat x && go test` are split above.)
	first := lower
	if i := strings.IndexAny(first, " \t"); i >= 0 {
		first = first[:i]
	}
	switch first {
	case "cat", "head", "tail", "less", "more", "grep", "egrep", "fgrep", "rg", "ag", "sed", "awk", "echo", "printf", "ls", "find", "file", "wc", "strings", "diff", "tree", "bat":
		return false
	case "git":
		rest := strings.TrimSpace(strings.TrimPrefix(lower, "git"))
		for _, sub := range []string{"grep", "show", "log", "diff", "status", "blame", "grep"} {
			if strings.HasPrefix(rest, sub) {
				return false
			}
		}
	}
	hasWord := func(word string) bool {
		for _, f := range strings.FieldsFunc(lower, func(r rune) bool {
			return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '_' && r != '-' && r != '/' && r != '.'
		}) {
			if f == word {
				return true
			}
		}
		return false
	}
	// Command-position patterns (after wrappers already stripped).
	switch {
	case strings.HasPrefix(lower, "go test "), lower == "go test", strings.HasPrefix(lower, "go test\t"):
		return true
	case strings.HasPrefix(lower, "gotestsum"):
		return true
	case strings.HasPrefix(lower, "pytest"), strings.HasPrefix(lower, "py.test"),
		strings.Contains(lower, " -m pytest"), strings.Contains(lower, " -m unittest"):
		return true
	case strings.HasPrefix(lower, "npm test"), strings.HasPrefix(lower, "npm t "), strings.HasPrefix(lower, "npm run test"),
		strings.HasPrefix(lower, "npm run test:"), strings.HasPrefix(lower, "yarn test"), strings.HasPrefix(lower, "yarn run test"),
		strings.HasPrefix(lower, "pnpm test"), strings.HasPrefix(lower, "pnpm run test"), strings.HasPrefix(lower, "bun test"),
		strings.HasPrefix(lower, "npx jest"), strings.HasPrefix(lower, "npx vitest"), strings.HasPrefix(lower, "jest"),
		strings.HasPrefix(lower, "vitest"):
		return true
	case strings.HasPrefix(lower, "cargo test"), strings.HasPrefix(lower, "make test"), strings.HasPrefix(lower, "ctest"),
		strings.HasPrefix(lower, "rspec"), strings.HasPrefix(lower, "dotnet test"), strings.HasPrefix(lower, "mix test"),
		strings.HasPrefix(lower, "swift test"), strings.HasPrefix(lower, "phpunit"), strings.HasPrefix(lower, "bats "):
		return true
	case hasWord("mvn") && hasWord("test"), hasWord("gradle") && hasWord("test"), hasWord("gradlew") && hasWord("test"):
		return true
	case hasWord("go") && hasWord("test") && strings.HasPrefix(lower, "go "):
		return true
	}
	return false
}

func testOutputFailed(output, errMsg string, failed bool) bool {
	if failed || strings.TrimSpace(errMsg) != "" {
		return true
	}
	for _, line := range strings.Split(output, "\n") {
		t := strings.TrimSpace(strings.ToLower(redact.StripANSI(line)))
		if t == "" {
			continue
		}
		switch {
		case strings.HasPrefix(t, "--- fail"), strings.HasPrefix(t, "--- error"):
			return true
		case strings.HasPrefix(t, "fail"), strings.HasPrefix(t, "failed"):
			// Covers `FAIL`, `FAIL\tpkg`, `FAILED tests/x.py`, `failed ...`.
			if t == "fail" || strings.HasPrefix(t, "fail\t") || strings.HasPrefix(t, "fail ") ||
				strings.HasPrefix(t, "fail:") || strings.HasPrefix(t, "failed") {
				return true
			}
		case strings.HasPrefix(t, "not ok "), strings.HasPrefix(t, "✗"), strings.HasPrefix(t, "✕"):
			return true
		case strings.Contains(t, " failed") && (strings.Contains(t, " passed") || strings.Contains(t, "tests:") || strings.Contains(t, "failures")):
			return true
		case strings.Contains(t, "tests failed") || strings.Contains(t, "test failed") || strings.Contains(t, "assertion failed") || strings.Contains(t, "snapshot failed"):
			return true
		case strings.HasPrefix(t, "failures:"):
			return true
		}
	}
	return false
}

func detectReportedTest(tool, input, title, output, errMsg string, failed bool) (name, status, detail string, ok bool) {
	lowerTool := strings.ToLower(tool)
	testTool := lowerTool == "bash" || lowerTool == "shell" || lowerTool == "execute" || lowerTool == "terminal" || strings.Contains(lowerTool, "bash") || strings.Contains(lowerTool, "shell")
	if !testTool {
		return "", "", "", false
	}
	// Only an actual test-runner command (from the command input or, when
	// absent, the tool title) counts as a reported test. Output text alone is
	// never enough: ordinary saves/reads routinely mention tests and PASS.
	cmd, hasCmd := isTestRunnerCommand(input)
	if !hasCmd {
		// Input summary may concatenate command with other description fields;
		// try each ` · ` part before falling back to title.
		for _, part := range strings.Split(input, " · ") {
			if c, ok := isTestRunnerCommand(part); ok {
				cmd, hasCmd = c, true
				break
			}
		}
	}
	if !hasCmd {
		if c, ok := isTestRunnerCommand(title); ok {
			cmd, hasCmd = c, true
		}
	}
	if !hasCmd {
		return "", "", "", false
	}
	name = redact.SanitizeLine(cmd)
	if name == "" {
		name = redact.SanitizeLine(title)
	}
	if name == "" {
		name = "test command"
	}
	name = redact.Truncate(name, 100)
	status = "reported pass"
	if testOutputFailed(output, errMsg, failed) {
		status = "reported fail"
	}
	return name, status, output + "\n" + errMsg, true
}

func sanitizeToken(s string) string {
	s = strings.ToLower(redact.SanitizeLine(s))
	if len(s) > 32 {
		s = s[:32]
	}
	return s
}
