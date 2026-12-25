package planner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/proc"
)

const claudeAgentID = "planner:claude"

// Claude is the read-only planning adapter for Claude Code.
type Claude struct {
	// Path overrides executable lookup when non-empty. Useful for tests.
	Path string
}

// NewClaude returns a Claude adapter that resolves "claude" on PATH.
func NewClaude() *Claude { return &Claude{} }

// Name returns the adapter identifier.
func (c *Claude) Name() string { return "claude" }

// Probe inspects the installed Claude Code CLI using its official commands.
func (c *Claude) Probe(ctx context.Context) Capabilities {
	caps := Capabilities{
		Name:      "claude",
		LoginHint: "claude auth login",
		Setup:     ClaudeSetup,
	}
	path, err := findExecutable(c.Path, "claude")
	if err != nil {
		caps.Err = "claude executable not found on PATH"
		return caps
	}
	caps.Path = path
	caps.Installed = true

	ver := runProbe(ctx, probeVersionTimeout, path, "--version")
	if ver.Err != nil {
		caps.Err = "claude --version failed: " + probeErrText(ver)
	} else {
		caps.Version = extractVersion(ver.Combined)
	}

	help := runProbe(ctx, probeHelpTimeout, path, "--help")
	helpText := helpOutput(help)
	if strings.TrimSpace(helpText) == "" {
		if caps.Err == "" {
			caps.Err = "claude --help failed: " + probeErrText(help)
		}
	} else {
		caps.Flags = ParseFlags(helpText)
	}

	caps.AuthOK, caps.AuthStatus = probeClaudeAuth(ctx, path)
	return caps
}

// LoginCommand returns the official interactive `claude auth login` command.
func (c *Claude) LoginCommand() (string, []string, bool) {
	path, ok := loginCommandPath(c.Path, "claude")
	if !ok {
		return "", nil, false
	}
	return path, []string{"auth", "login"}, true
}

// Plan runs Claude Code in non-interactive read-only mode and parses its
// JSON/stream-json/text output into a brief reply.
func (c *Claude) Plan(ctx context.Context, req Request) (resp Response, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	lc := newPlannerLifecycle(req, claudeAgentID)
	defer func() {
		if err == nil {
			return
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			lc.Cancel(err)
			return
		}
		lc.Fail(err)
	}()
	caps := c.Probe(ctx)
	if !caps.Installed || caps.Path == "" {
		if caps.Err != "" {
			return Response{}, fmt.Errorf("claude is not installed: %s (%s)", caps.Err, ClaudeSetup)
		}
		return Response{}, fmt.Errorf("claude is not installed: %s", ClaudeSetup)
	}
	if err := ctx.Err(); err != nil {
		return Response{}, fmt.Errorf("planning cancelled: %w", err)
	}
	if err := validateIsolatedDir(req.IsolatedDir); err != nil {
		return Response{}, err
	}

	args, mode, err := claudeArgs(caps, req)
	if err != nil {
		return Response{}, err
	}

	lc.ContextReady(len(req.Context), req.Revision, req.FollowUp != nil)
	lc.Launching("Claude Code")

	stream := &claudeStream{req: req, mode: mode, toolNames: make(map[string]string), life: lc}
	spec := proc.Spec{
		Path:         caps.Path,
		Args:         args,
		Dir:          req.IsolatedDir,
		Stdin:        []byte(BuildPrompt(req)),
		MaxLineBytes: maxStreamLine,
		MaxTailBytes: maxStreamTail,
		OnStdoutLine: stream.handleLine,
		OnStderrLine: func(line string) { lc.Stderr(line) },
		OnStart: func(pid, pgid int) {
			lc.CLIStarted(pid, pgid)
			lc.WaitingFirstResponse()
		},
	}

	started := time.Now()
	res := proc.Run(ctx, spec)
	duration := res.EndedAt.Sub(res.StartedAt)
	if res.StartedAt.IsZero() || res.EndedAt.IsZero() || duration < 0 {
		duration = time.Since(started)
	}

	// Some process runners may not surface a final unterminated line through
	// OnStdoutLine. If no lines were observed but a stdout tail exists, use it.
	if stream.linesSeen() == 0 && strings.TrimSpace(res.StdoutTail) != "" {
		for _, line := range strings.Split(res.StdoutTail, "\n") {
			stream.handleLine(line)
		}
	}

	snap, parseErr := stream.finish()
	resp = Response{
		Raw:        snap.finalText,
		SessionID:  snap.sessionID,
		Usage:      snap.usage,
		Duration:   duration,
		EventsSeen: snap.eventsSeen,
		StderrTail: tailString(res.StderrTail, maxErrorTailRune),
	}

	if res.Cancelled || ctx.Err() != nil {
		cancelErr := ctx.Err()
		if cancelErr == nil {
			cancelErr = errors.New("planning cancelled")
		}
		lc.Cancel(cancelErr)
		return resp, cancelError(cancelErr, resp.StderrTail)
	}
	if parseErr == nil && (res.Err != nil || !res.IsSuccess()) {
		detail := resp.StderrTail
		if detail == "" && snap.lastError != "" {
			detail = tailString(snap.lastError, maxErrorTailRune)
		}
		if res.Err != nil && !isExitError(res.Err) {
			return resp, fmt.Errorf("claude planning failed: %v%s", res.Err, formatDetail(detail))
		}
		if res.ExitCode != 0 {
			return resp, fmt.Errorf("claude planning failed (exit code %d)%s", res.ExitCode, formatDetail(detail))
		}
		return resp, fmt.Errorf("claude planning failed%s", formatDetail(detail))
	}
	if parseErr != nil {
		return resp, fmt.Errorf("decode claude output: %w%s", parseErr, formatDetail(resp.StderrTail))
	}
	if snap.resultError != "" {
		return resp, fmt.Errorf("claude planning failed: %s%s", tailString(snap.resultError, 500), formatDetail(resp.StderrTail))
	}
	if strings.TrimSpace(snap.finalText) == "" {
		if snap.lastError != "" {
			return resp, fmt.Errorf("claude planning failed: %s%s", tailString(snap.lastError, 500), formatDetail(resp.StderrTail))
		}
		detail := resp.StderrTail
		if detail == "" && len(snap.nonJSON) > 0 {
			detail = tailString(strings.Join(snap.nonJSON, " | "), 300)
		}
		return resp, fmt.Errorf("claude returned no result%s", formatDetail(detail))
	}

	lc.ValidatingReply()
	reply, err := brief.ParsePlannerReply(snap.finalText)
	if err != nil {
		return resp, fmt.Errorf("parse planner reply: %w", err)
	}
	resp.Reply = reply
	lc.Ready(map[string]any{
		"reply_kind":  string(reply.Kind),
		"events_seen": resp.EventsSeen,
	})
	return resp, nil
}

func claudeArgs(caps Capabilities, req Request) ([]string, string, error) {
	args := make([]string, 0, 12)
	switch {
	case caps.HasFlag("-p"):
		args = append(args, "-p")
	case caps.HasFlag("--print"):
		args = append(args, "--print")
	default:
		return nil, "", fmt.Errorf("claude CLI does not advertise -p or --print; upgrade Claude Code (%s)", ClaudeSetup)
	}

	mode := claudeOutputText
	if caps.HasFlag("--output-format") {
		if caps.HasFlag("--verbose") {
			args = append(args, "--output-format", "stream-json", "--verbose")
			mode = claudeOutputStreamJSON
		} else {
			args = append(args, "--output-format", "json")
			mode = claudeOutputJSON
		}
	}

	permission := caps.HasFlag("--permission-mode")
	// --tools actually restricts the available tool set; --allowedTools only
	// pre-approves tools and would leave Bash/Edit available in read-only
	// planning. Require --tools so planning cannot mutate the workspace.
	if !caps.HasFlag("--tools") {
		return nil, "", fmt.Errorf("claude CLI does not advertise --tools; refusing to run without read-only tool restrictions (--permission-mode/--allowedTools alone are not enough). Upgrade Claude Code (%s)", ClaudeSetup)
	}
	if caps.HasFlag("--restricted") {
		args = append(args, "--restricted")
	}
	if permission {
		args = append(args, "--permission-mode", "plan")
	}
	args = append(args, "--tools", "Read,Glob,Grep")
	if caps.HasFlag("--permission-prompts") {
		args = append(args, "--permission-prompts", "none")
	}
	if caps.HasFlag("--no-session-persistence") {
		args = append(args, "--no-session-persistence")
	}
	if model := strings.TrimSpace(req.Model); model != "" {
		if !caps.HasFlag("--model") {
			return nil, "", fmt.Errorf("claude CLI does not advertise --model; cannot honor requested model %q", model)
		}
		args = append(args, "--model", model)
	}
	return args, mode, nil
}

const (
	claudeOutputStreamJSON = "stream-json"
	claudeOutputJSON       = "json"
	claudeOutputText       = "text"
)

type claudeEnvelope struct {
	Type            string          `json:"type"`
	Subtype         string          `json:"subtype"`
	SessionID       string          `json:"session_id"`
	Model           string          `json:"model"`
	Tools           []string        `json:"tools"`
	ParentToolUseID string          `json:"parent_tool_use_id"`
	Message         json.RawMessage `json:"message"`
	Result          string          `json:"result"`
	IsError         bool            `json:"is_error"`
	TotalCostUSD    *float64        `json:"total_cost_usd"`
	Usage           *claudeUsage    `json:"usage"`
	Error           json.RawMessage `json:"error"`
}

type claudeUsage struct {
	InputTokens              *int64 `json:"input_tokens"`
	OutputTokens             *int64 `json:"output_tokens"`
	CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
}

type claudeMessage struct {
	Role    string        `json:"role"`
	Content []claudeBlock `json:"content"`
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type claudeSnapshot struct {
	sessionID   string
	finalText   string
	resultError string
	lastError   string
	usage       *event.Usage
	eventsSeen  int
	nonJSON     []string
}

type claudeStream struct {
	mu   sync.Mutex
	life *plannerLifecycle

	req    Request
	mode   string
	seq    int
	lines  int
	sawRaw bool
	raw    strings.Builder

	sessionID         string
	finalResultText   string
	lastAssistantText string
	plainText         string
	resultError       string
	lastError         string
	usage             *event.Usage
	eventsSeen        int
	nonJSON           []string
	toolNames         map[string]string
}

func (s *claudeStream) handleLine(line string) {
	rawLine := strings.TrimRight(line, "\r\n")
	if strings.TrimSpace(rawLine) == "" {
		return
	}
	s.mu.Lock()
	s.lines++
	switch s.mode {
	case claudeOutputText:
		if s.raw.Len() > 0 {
			s.raw.WriteByte('\n')
		}
		s.raw.WriteString(rawLine)
		s.mu.Unlock()
		return
	case claudeOutputJSON:
		if s.raw.Len() > 0 {
			s.raw.WriteByte('\n')
		}
		s.raw.WriteString(rawLine)
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	line = strings.TrimSpace(rawLine)
	var env claudeEnvelope
	if err := json.Unmarshal([]byte(line), &env); err != nil {
		s.mu.Lock()
		if len(s.nonJSON) < 20 {
			s.nonJSON = append(s.nonJSON, truncateRunes(sanitizeText(line), 200))
		}
		s.mu.Unlock()
		return
	}

	s.mu.Lock()
	s.eventsSeen++
	events := s.applyEnvelopeLocked(&env)
	s.mu.Unlock()

	switch env.Type {
	case "system":
		if env.Subtype == "init" || env.SessionID != "" {
			s.life.SessionStarted("Claude", env.SessionID)
		}
	case "assistant", "stream_event":
		s.life.TurnStarted("Claude")
	case "result":
		if env.SessionID != "" {
			s.life.SessionStarted("Claude", env.SessionID)
		}
	}
	for _, out := range events {
		s.dispatch(out)
	}
}

func (s *claudeStream) linesSeen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lines
}

func (s *claudeStream) applyEnvelopeLocked(env *claudeEnvelope) []event.Event {
	switch env.Type {
	case "system":
		if env.SessionID != "" && (env.Subtype == "init" || s.sessionID == "") {
			s.sessionID = env.SessionID
		}
	case "assistant":
		if env.SessionID != "" && s.sessionID == "" {
			s.sessionID = env.SessionID
		}
		var msg claudeMessage
		if len(env.Message) > 0 {
			if err := json.Unmarshal(env.Message, &msg); err != nil {
				return nil
			}
		}
		var text strings.Builder
		var out []event.Event
		for _, block := range msg.Content {
			switch block.Type {
			case "text":
				if t := block.Text; t != "" {
					if text.Len() > 0 {
						text.WriteByte('\n')
					}
					text.WriteString(t)
				}
			case "tool_use":
				if block.Name != "" && block.ID != "" {
					s.toolNames[block.ID] = block.Name
				}
				ev := event.Event{
					Type:   event.ToolStarted,
					Name:   block.Name,
					Text:   truncateRunes(sanitizeToolInput(block.Input), 200),
					Status: "in_progress",
				}
				if block.ID != "" {
					ev.ID = "claude:" + block.ID + ":started"
				}
				if env.ParentToolUseID != "" {
					ev.ParentID = env.ParentToolUseID
				}
				ev.Data = map[string]any{"tool_use_id": block.ID}
				if len(block.Input) > 0 {
					ev.Data["input"] = truncateRunes(string(block.Input), 400)
				}
				out = append(out, ev)
			}
		}
		if text.Len() > 0 {
			s.lastAssistantText = text.String()
		}
		return out
	case "user":
		if env.SessionID != "" && s.sessionID == "" {
			s.sessionID = env.SessionID
		}
		var msg claudeMessage
		if len(env.Message) > 0 {
			if err := json.Unmarshal(env.Message, &msg); err != nil {
				return nil
			}
		}
		var out []event.Event
		for _, block := range msg.Content {
			if block.Type != "tool_result" {
				continue
			}
			typ := event.ToolCompleted
			status := "completed"
			if block.IsError {
				typ = event.ToolFailed
				status = "failed"
			}
			name := s.toolNames[block.ToolUseID]
			ev := event.Event{
				Type:   typ,
				Name:   name,
				Text:   truncateRunes(claudeToolResultText(block.Content), 1000),
				Status: status,
			}
			if block.ToolUseID != "" {
				suffix := ":completed"
				if block.IsError {
					suffix = ":failed"
				}
				ev.ID = "claude:" + block.ToolUseID + suffix
			}
			if env.ParentToolUseID != "" {
				ev.ParentID = env.ParentToolUseID
			}
			ev.Data = map[string]any{
				"tool_use_id": block.ToolUseID,
				"is_error":    block.IsError,
			}
			out = append(out, ev)
		}
		return out
	case "result":
		return s.applyResultLocked(env, true)
	case "stream_event":
		// Partial message chunks are ignored; the final assistant/result
		// messages carry the complete text.
	case "error":
		msg := claudeErrorMessage(env.Error, "")
		if msg == "" {
			msg = claudeErrorMessage(env.Message, "")
		}
		if msg == "" {
			msg = strings.TrimSpace(env.Result)
		}
		if msg == "" {
			msg = "claude reported an error"
		}
		s.lastError = msg
		return []event.Event{{Type: event.Error, Name: "error", Text: msg, Status: "failed"}}
	}
	return nil
}

func (s *claudeStream) applyResultLocked(env *claudeEnvelope, emit bool) []event.Event {
	if env.SessionID != "" {
		s.sessionID = env.SessionID
	}
	if strings.TrimSpace(env.Result) != "" {
		s.finalResultText = env.Result
	}
	if env.Usage != nil || env.TotalCostUSD != nil {
		u := &event.Usage{CostUSD: env.TotalCostUSD, Source: "reported by claude"}
		if env.Usage != nil {
			u.InputTokens = env.Usage.InputTokens
			u.OutputTokens = env.Usage.OutputTokens
			u.CacheReadTokens = env.Usage.CacheReadInputTokens
			u.CacheWriteTokens = env.Usage.CacheCreationInputTokens
		}
		s.usage = u
	}
	if env.IsError || (env.Subtype != "" && env.Subtype != "success") {
		msg := strings.TrimSpace(env.Result)
		if msg == "" {
			msg = claudeErrorMessage(env.Error, "")
		}
		if msg == "" {
			if env.Subtype != "" && env.Subtype != "success" {
				msg = "claude result subtype " + env.Subtype
			} else {
				msg = "claude reported an error result"
			}
		}
		s.resultError = msg
		if emit {
			return []event.Event{{Type: event.Error, Name: "result." + env.Subtype, Text: msg, Status: "failed"}}
		}
	}
	return nil
}

func (s *claudeStream) dispatch(ev event.Event) {
	ev.Source = plannerSource
	ev.AgentID = claudeAgentID
	ev.Time = time.Now()
	if ev.Data == nil {
		ev.Data = make(map[string]any)
	}
	ev.Data["role"] = "planner"
	annotateProviderEvent(&ev)
	if s.life != nil {
		s.life.Dispatch(ev)
		return
	}

	s.mu.Lock()
	s.seq++
	ev.Seq = s.seq
	cb := s.req.OnEvent
	s.mu.Unlock()

	if cb != nil {
		cb(ev)
	}
}

func (s *claudeStream) finish() (claudeSnapshot, error) {
	s.mu.Lock()
	mode := s.mode
	raw := strings.TrimSpace(s.raw.String())
	s.mu.Unlock()

	switch mode {
	case claudeOutputJSON:
		if raw != "" {
			var env claudeEnvelope
			if err := json.Unmarshal([]byte(raw), &env); err != nil {
				return s.snapshot(), err
			}
			s.mu.Lock()
			s.eventsSeen++
			events := s.applyResultLocked(&env, true)
			if env.Type == "" || env.Type == "result" {
				// result fields already applied
			} else {
				events = append(events, s.applyEnvelopeLocked(&env)...)
			}
			s.mu.Unlock()
			if env.SessionID != "" {
				s.life.SessionStarted("Claude", env.SessionID)
			}
			for _, out := range events {
				s.dispatch(out)
			}
		}
	case claudeOutputText:
		if raw != "" {
			s.mu.Lock()
			s.plainText = raw
			s.mu.Unlock()
		}
	}
	return s.snapshot(), nil
}

func (s *claudeStream) snapshot() claudeSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	finalText := s.finalResultText
	if strings.TrimSpace(finalText) == "" {
		finalText = s.lastAssistantText
	}
	if strings.TrimSpace(finalText) == "" {
		finalText = s.plainText
	}
	return claudeSnapshot{
		sessionID:   s.sessionID,
		finalText:   finalText,
		resultError: s.resultError,
		lastError:   s.lastError,
		usage:       s.usage,
		eventsSeen:  s.eventsSeen,
		nonJSON:     append([]string(nil), s.nonJSON...),
	}
}

func sanitizeToolInput(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	return sanitizeText(s)
}

func claudeToolResultText(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	var str string
	if err := json.Unmarshal([]byte(s), &str); err == nil {
		return sanitizeText(str)
	}
	var blocks []claudeBlock
	if err := json.Unmarshal([]byte(s), &blocks); err == nil {
		var parts []string
		for _, b := range blocks {
			if t := strings.TrimSpace(b.Text); t != "" {
				parts = append(parts, t)
			}
		}
		if len(parts) > 0 {
			return sanitizeText(strings.Join(parts, "\n"))
		}
	}
	return sanitizeText(s)
}

func claudeErrorMessage(raw json.RawMessage, fallback string) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return strings.TrimSpace(fallback)
	}
	var asString string
	if err := json.Unmarshal([]byte(s), &asString); err == nil {
		return strings.TrimSpace(asString)
	}
	var obj struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	}
	if err := json.Unmarshal([]byte(s), &obj); err == nil {
		if msg := strings.TrimSpace(obj.Message); msg != "" {
			return msg
		}
		if typ := strings.TrimSpace(obj.Type); typ != "" {
			return typ
		}
	}
	return strings.TrimSpace(fallback)
}
