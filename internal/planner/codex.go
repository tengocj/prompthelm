package planner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/proc"
)

const (
	codexAgentID     = "planner:codex"
	plannerSource    = "planner"
	maxStreamLine    = 4 << 20
	maxStreamTail    = 64 << 10
	maxErrorTailRune = 2000
)

// Codex is the read-only planning adapter for the Codex CLI.
type Codex struct {
	// Path overrides executable lookup when non-empty. Useful for tests.
	Path string
}

// NewCodex returns a Codex adapter that resolves "codex" on PATH.
func NewCodex() *Codex { return &Codex{} }

// Name returns the adapter identifier.
func (c *Codex) Name() string { return "codex" }

// Probe inspects the installed Codex CLI using its official commands.
func (c *Codex) Probe(ctx context.Context) Capabilities {
	caps := Capabilities{
		Name:      "codex",
		LoginHint: "codex login",
		Setup:     CodexSetup,
	}
	path, err := findExecutable(c.Path, "codex")
	if err != nil {
		caps.Err = "codex executable not found on PATH"
		return caps
	}
	caps.Path = path
	caps.Installed = true

	ver := runProbe(ctx, probeVersionTimeout, path, "--version")
	if ver.Err != nil {
		caps.Err = "codex --version failed: " + probeErrText(ver)
	} else {
		caps.Version = extractVersion(ver.Combined)
	}

	help := runProbe(ctx, probeHelpTimeout, path, "exec", "--help")
	helpText := helpOutput(help)
	if strings.TrimSpace(helpText) == "" {
		alt := runProbe(ctx, probeHelpTimeout, path, "--help")
		altText := helpOutput(alt)
		if strings.TrimSpace(altText) != "" {
			helpText = altText
		} else if caps.Err == "" {
			caps.Err = "codex exec --help failed: " + probeErrText(help)
		}
	}
	if strings.TrimSpace(helpText) != "" {
		caps.Flags = ParseFlags(helpText)
	}

	caps.AuthOK, caps.AuthStatus = probeCodexAuth(ctx, path)
	return caps
}

// LoginCommand returns the official interactive `codex login` command.
func (c *Codex) LoginCommand() (string, []string, bool) {
	path, ok := loginCommandPath(c.Path, "codex")
	if !ok {
		return "", nil, false
	}
	return path, []string{"login"}, true
}

// Plan runs Codex non-interactively in read-only mode and parses its JSONL
// event stream into a brief reply.
func (c *Codex) Plan(ctx context.Context, req Request) (resp Response, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	lc := newPlannerLifecycle(req, codexAgentID)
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
			return Response{}, fmt.Errorf("codex is not installed: %s (%s)", caps.Err, CodexSetup)
		}
		return Response{}, fmt.Errorf("codex is not installed: %s", CodexSetup)
	}
	if err := ctx.Err(); err != nil {
		return Response{}, fmt.Errorf("planning cancelled: %w", err)
	}
	if err := validateIsolatedDir(req.IsolatedDir); err != nil {
		return Response{}, err
	}

	args, err := codexArgs(caps, req)
	if err != nil {
		return Response{}, err
	}

	lc.ContextReady(len(req.Context), req.Revision, req.FollowUp != nil)
	lc.Launching("Codex CLI")

	stream := &codexStream{req: req, life: lc}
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

	snap := stream.snapshot()
	resp = Response{
		Raw:        snap.finalText,
		SessionID:  snap.threadID,
		Usage:      snap.usage,
		Duration:   duration,
		EventsSeen: snap.eventsSeen,
		StderrTail: tailString(res.StderrTail, maxErrorTailRune),
	}
	// Some process runners may not surface a final unterminated line through
	// OnStdoutLine. If no events were seen but a stdout tail exists, process it.
	if snap.eventsSeen == 0 && strings.TrimSpace(res.StdoutTail) != "" {
		for _, line := range strings.Split(res.StdoutTail, "\n") {
			stream.handleLine(line)
		}
		snap = stream.snapshot()
		resp.Raw = snap.finalText
		resp.SessionID = snap.threadID
		resp.Usage = snap.usage
		resp.EventsSeen = snap.eventsSeen
	}

	if res.Cancelled || ctx.Err() != nil {
		cancelErr := ctx.Err()
		if cancelErr == nil {
			cancelErr = errors.New("planning cancelled")
		}
		lc.Cancel(cancelErr)
		return resp, cancelError(cancelErr, resp.StderrTail)
	}
	if res.Err != nil || !res.IsSuccess() {
		detail := resp.StderrTail
		if detail == "" && snap.lastError != "" {
			detail = tailString(snap.lastError, maxErrorTailRune)
		}
		if res.Err != nil && !isExitError(res.Err) {
			return resp, fmt.Errorf("codex planning failed: %v%s", res.Err, formatDetail(detail))
		}
		if res.ExitCode != 0 {
			return resp, fmt.Errorf("codex planning failed (exit code %d)%s", res.ExitCode, formatDetail(detail))
		}
		return resp, fmt.Errorf("codex planning failed%s", formatDetail(detail))
	}
	if snap.turnFailed != "" {
		return resp, fmt.Errorf("codex planning failed: %s%s", tailString(snap.turnFailed, 500), formatDetail(resp.StderrTail))
	}
	if strings.TrimSpace(snap.finalText) == "" {
		if snap.lastError != "" {
			return resp, fmt.Errorf("codex planning failed: %s%s", tailString(snap.lastError, 500), formatDetail(resp.StderrTail))
		}
		detail := resp.StderrTail
		if detail == "" && len(snap.nonJSON) > 0 {
			detail = tailString(strings.Join(snap.nonJSON, " | "), 300)
		}
		return resp, fmt.Errorf("codex returned no agent_message%s", formatDetail(detail))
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

func codexArgs(caps Capabilities, req Request) ([]string, error) {
	if !caps.HasFlag("--json") {
		return nil, fmt.Errorf("codex exec does not advertise --json; upgrade the Codex CLI to a version with JSONL output (%s)", CodexSetup)
	}
	args := []string{"exec", "--json"}
	if caps.HasFlag("--color") {
		args = append(args, "--color", "never")
	}
	switch {
	case caps.HasFlag("--sandbox"):
		args = append(args, "--sandbox", "read-only")
	case caps.HasFlag("-s"):
		args = append(args, "-s", "read-only")
	default:
		return nil, fmt.Errorf("codex exec does not advertise --sandbox or -s; refusing to run without the read-only sandbox. Upgrade the Codex CLI (%s)", CodexSetup)
	}
	if caps.HasFlag("--ignore-user-config") {
		args = append(args, "--ignore-user-config")
	}
	if caps.HasFlag("--ephemeral") {
		args = append(args, "--ephemeral")
	}
	if caps.HasFlag("--skip-git-repo-check") {
		args = append(args, "--skip-git-repo-check")
	}
	if strings.TrimSpace(req.IsolatedDir) != "" {
		switch {
		case caps.HasFlag("-C"):
			args = append(args, "-C", req.IsolatedDir)
		case caps.HasFlag("--cd"):
			args = append(args, "--cd", req.IsolatedDir)
		}
	}
	if model := strings.TrimSpace(req.Model); model != "" {
		switch {
		case caps.HasFlag("-m"):
			args = append(args, "-m", model)
		case caps.HasFlag("--model"):
			args = append(args, "--model", model)
		default:
			return nil, fmt.Errorf("codex exec does not advertise -m or --model; cannot honor requested model %q", model)
		}
	}
	// "-" tells `codex exec` to read the prompt from stdin.
	args = append(args, "-")
	return args, nil
}

type codexEvent struct {
	Type     string          `json:"type"`
	ThreadID string          `json:"thread_id"`
	Message  string          `json:"message"`
	Error    json.RawMessage `json:"error"`
	Item     *codexItem      `json:"item"`
	Usage    *codexUsage     `json:"usage"`
}

type codexItem struct {
	ID       string          `json:"id"`
	Type     string          `json:"type"`
	Text     string          `json:"text"`
	Message  string          `json:"message"`
	Command  string          `json:"command"`
	ExitCode *int            `json:"exit_code"`
	Status   string          `json:"status"`
	Summary  json.RawMessage `json:"summary"`
	Server   string          `json:"server"`
	Tool     string          `json:"tool"`
	Argument json.RawMessage `json:"arguments"`
	Items    json.RawMessage `json:"items"`
}

type codexUsage struct {
	InputTokens           *int64 `json:"input_tokens"`
	CachedInputTokens     *int64 `json:"cached_input_tokens"`
	OutputTokens          *int64 `json:"output_tokens"`
	ReasoningOutputTokens *int64 `json:"reasoning_output_tokens"`
}

type codexSnapshot struct {
	threadID   string
	finalText  string
	lastError  string
	turnFailed string
	usage      *event.Usage
	eventsSeen int
	nonJSON    []string
}

type codexStream struct {
	mu                    sync.Mutex
	multiAgentNoticeShown bool
	life                  *plannerLifecycle

	req        Request
	seq        int
	threadID   string
	finalText  string
	lastError  string
	turnFailed string
	usage      *event.Usage
	eventsSeen int
	nonJSON    []string
}

func (s *codexStream) handleLine(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	var ev codexEvent
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		s.mu.Lock()
		if len(s.nonJSON) < 20 {
			s.nonJSON = append(s.nonJSON, truncateRunes(sanitizeText(line), 200))
		}
		s.mu.Unlock()
		return
	}

	s.mu.Lock()
	s.eventsSeen++
	events := s.applyLocked(&ev)
	s.mu.Unlock()

	switch ev.Type {
	case "thread.started":
		s.life.SessionStarted("Codex", ev.ThreadID)
	case "turn.started":
		s.life.TurnStarted("Codex")
	}
	for _, out := range events {
		s.dispatch(out)
	}
}

func (s *codexStream) applyLocked(ev *codexEvent) []event.Event {
	switch ev.Type {
	case "thread.started":
		if ev.ThreadID != "" {
			s.threadID = ev.ThreadID
		}
	case "turn.started":
		// Nothing to record beyond eventsSeen.
	case "item.started":
		if ev.Item == nil {
			return nil
		}
		if ev.Item.Type == "error" {
			return s.diagnosticLocked(codexItemError(ev.Item))
		}
		if isCodexToolItem(ev.Item.Type) {
			return []event.Event{codexToolEvent(event.ToolStarted, ev.Item)}
		}
	case "item.updated":
		if ev.Item == nil {
			return nil
		}
		switch ev.Item.Type {
		case "reasoning":
			if text := codexReasoningText(ev.Item); text != "" {
				return []event.Event{{Type: event.Reasoning, Name: "reasoning", Text: text}}
			}
		case "agent_message":
			// Only completed agent messages are authoritative; ignore drafts.
		}
	case "item.completed":
		if ev.Item == nil {
			return nil
		}
		switch ev.Item.Type {
		case "agent_message":
			if text := strings.TrimSpace(firstNonEmpty(ev.Item.Text, ev.Item.Message)); text != "" {
				s.finalText = text
			}
		case "reasoning":
			if text := codexReasoningText(ev.Item); text != "" {
				return []event.Event{{Type: event.Reasoning, Name: "reasoning", Text: text}}
			}
		case "command_execution", "mcp_tool_call", "file_change":
			return []event.Event{codexToolEvent(event.ToolCompleted, ev.Item)}
		case "todo_list":
			text := codexTodoText(ev.Item)
			return []event.Event{{Type: event.Info, Name: "todo_list", Text: text, Status: "completed"}}
		case "error":
			return s.diagnosticLocked(codexItemError(ev.Item))
		}
	case "turn.completed":
		if ev.Usage != nil {
			u := &event.Usage{
				InputTokens:     ev.Usage.InputTokens,
				OutputTokens:    ev.Usage.OutputTokens,
				ReasoningTokens: ev.Usage.ReasoningOutputTokens,
				CacheReadTokens: ev.Usage.CachedInputTokens,
				Source:          "reported by codex",
			}
			s.usage = u
		}
	case "turn.failed":
		msg := codexErrorText(ev.Error, ev.Message)
		if msg == "" {
			msg = "codex turn failed"
		}
		s.turnFailed = msg
		return []event.Event{{Type: event.Error, Name: "turn.failed", Text: msg, Status: "failed"}}
	case "error":
		msg := codexErrorText(ev.Error, ev.Message)
		if msg == "" {
			msg = "codex reported an error"
		}
		return s.diagnosticLocked(msg)
	}
	return nil
}

// Codex can send this configuration notice as both an item and a stream error.
// Keep terminal turn failures and process exit errors on their own failure paths.
func (s *codexStream) diagnosticLocked(msg string) []event.Event {
	if strings.HasPrefix(msg, "`[features].multi_agent` is deprecated.") {
		if s.multiAgentNoticeShown {
			return nil
		}
		s.multiAgentNoticeShown = true
		return []event.Event{{Type: event.Info, Name: "deprecation", Text: "Codex setting [features].multi_agent is deprecated."}}
	}
	s.lastError = msg
	return []event.Event{{Type: event.Error, Name: "error", Text: msg, Status: "failed"}}
}

func (s *codexStream) dispatch(ev event.Event) {
	ev.Source = plannerSource
	ev.AgentID = codexAgentID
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

func (s *codexStream) snapshot() codexSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return codexSnapshot{
		threadID:   s.threadID,
		finalText:  s.finalText,
		lastError:  s.lastError,
		turnFailed: s.turnFailed,
		usage:      s.usage,
		eventsSeen: s.eventsSeen,
		nonJSON:    append([]string(nil), s.nonJSON...),
	}
}

func isCodexToolItem(t string) bool {
	switch t {
	case "command_execution", "mcp_tool_call", "file_change":
		return true
	}
	return false
}

func codexToolEvent(stage event.Type, item *codexItem) event.Event {
	ev := event.Event{
		ID:   "codex:" + item.ID + ":" + string(stage),
		Type: stage,
		Name: item.Type,
	}
	if item.ID == "" {
		ev.ID = ""
	}
	data := make(map[string]any)
	switch item.Type {
	case "command_execution":
		ev.Text = truncateRunes(item.Command, 200)
		data["command"] = item.Command
		if item.ExitCode != nil {
			data["exit_code"] = *item.ExitCode
		}
		failed := (item.ExitCode != nil && *item.ExitCode != 0) || strings.EqualFold(item.Status, "failed")
		if stage == event.ToolCompleted && failed {
			ev.Type = event.ToolFailed
			ev.Status = "failed"
		} else if stage == event.ToolCompleted {
			ev.Status = "completed"
		} else {
			ev.Status = "in_progress"
		}
	case "mcp_tool_call":
		name := strings.TrimSpace(strings.TrimPrefix(item.Server+"/"+item.Tool, "/"))
		if name != "" {
			ev.Text = name
		}
		if item.Server != "" {
			data["server"] = item.Server
		}
		if item.Tool != "" {
			data["tool"] = item.Tool
		}
		if len(item.Argument) > 0 {
			data["arguments"] = truncateRunes(string(item.Argument), 400)
		}
		if strings.EqualFold(item.Status, "failed") {
			ev.Type = event.ToolFailed
			ev.Status = "failed"
		} else if stage == event.ToolCompleted {
			ev.Status = "completed"
		} else {
			ev.Status = "in_progress"
		}
	case "file_change":
		if strings.EqualFold(item.Status, "failed") {
			ev.Type = event.ToolFailed
			ev.Status = "failed"
		} else if stage == event.ToolCompleted {
			ev.Status = "completed"
		} else {
			ev.Status = "in_progress"
		}
		if len(item.Items) > 0 {
			ev.Text = truncateRunes(string(item.Items), 200)
		}
	}
	ev.Data = data
	return ev
}

func codexReasoningText(item *codexItem) string {
	if t := strings.TrimSpace(item.Text); t != "" {
		return t
	}
	if t := strings.TrimSpace(item.Message); t != "" {
		return t
	}
	raw := strings.TrimSpace(string(item.Summary))
	if raw == "" || raw == "null" {
		return ""
	}
	var asString string
	if err := json.Unmarshal([]byte(raw), &asString); err == nil {
		return strings.TrimSpace(asString)
	}
	var parts []string
	var blocks []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(raw), &blocks); err == nil {
		for _, b := range blocks {
			if t := strings.TrimSpace(b.Text); t != "" {
				parts = append(parts, t)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	var strs []string
	if err := json.Unmarshal([]byte(raw), &strs); err == nil {
		for _, t := range strs {
			if t = strings.TrimSpace(t); t != "" {
				parts = append(parts, t)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	return truncateRunes(sanitizeText(raw), 400)
}

func codexTodoText(item *codexItem) string {
	if t := strings.TrimSpace(item.Text); t != "" {
		return t
	}
	raw := strings.TrimSpace(string(item.Items))
	if raw == "" || raw == "null" {
		return ""
	}
	return truncateRunes(sanitizeText(raw), 400)
}

func codexItemError(item *codexItem) string {
	msg := strings.TrimSpace(firstNonEmpty(item.Message, item.Text))
	if msg == "" {
		msg = "codex reported an error"
	}
	return msg
}

func codexErrorText(raw json.RawMessage, fallback string) string {
	s := strings.TrimSpace(string(raw))
	if s != "" && s != "null" {
		var asString string
		if err := json.Unmarshal([]byte(s), &asString); err == nil {
			if msg := strings.TrimSpace(asString); msg != "" {
				return msg
			}
		}
		var obj struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal([]byte(s), &obj); err == nil {
			if msg := strings.TrimSpace(obj.Message); msg != "" {
				return msg
			}
		}
	}
	return strings.TrimSpace(fallback)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func cancelError(cause error, stderrTail string) error {
	if cause == nil {
		cause = errors.New("planning cancelled")
	}
	return fmt.Errorf("planning cancelled: %w%s", cause, formatDetail(stderrTail))
}

func formatDetail(detail string) string {
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return ""
	}
	return " (stderr: " + tailString(detail, 300) + ")"
}

func isExitError(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr)
}

func probeErrText(res probeOutput) string {
	if res.Err != nil {
		if tail := tailString(res.Stderr, 200); tail != "" {
			return res.Err.Error() + ": " + tail
		}
		return res.Err.Error()
	}
	if tail := tailString(res.Stderr, 200); tail != "" {
		return tail
	}
	return "command failed"
}
