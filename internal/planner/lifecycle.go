package planner

import (
	"strconv"
	"sync"
	"time"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/redact"
)

// Lifecycle stage names emitted on Request.OnEvent. Every lifecycle event
// carries Data["stage"], Data["state"], and Data["elapsed_ms"]. Events describe
// only what was actually observed; they never imply progress percentages.
const (
	StageContextReady         = "context_ready"
	StageLaunching            = "launching"
	StageCLIStarted           = "cli_started"
	StageWaitingFirstResponse = "waiting_first_response"
	StageSessionStarted       = "session_started"
	StageTurnStarted          = "turn_started"
	StageToolStarted          = "tool_started"
	StageToolCompleted        = "tool_completed"
	StageToolFailed           = "tool_failed"
	StageValidatingReply      = "validating_reply"
	StageReady                = "ready"
	StageError                = "error"
	StageCancelled            = "cancelled"
	StageRetry                = "retry"
	StageWarning              = "warning"
	StageStderr               = "stderr"
)

const (
	maxLifecycleTextRunes   = 400
	maxLifecycleDetailRunes = 400
	maxLifecycleStderrLines = 20
)

// plannerLifecycle serializes and deduplicates planner lifecycle events for
// one planning request. It is shared by the planning goroutine and the
// stdout/stderr reader goroutines, so all state is mutex-protected.
type plannerLifecycle struct {
	mu         sync.Mutex
	start      time.Time
	onEvent    func(event.Event)
	agentID    string
	seq        int
	once       map[string]bool
	terminal   bool
	stderrSeen int
}

func newPlannerLifecycle(req Request, agentID string) *plannerLifecycle {
	return &plannerLifecycle{
		start:   time.Now(),
		onEvent: req.OnEvent,
		agentID: agentID,
		once:    make(map[string]bool),
	}
}

func (l *plannerLifecycle) ContextReady(contextFiles int, revision, followUp bool) bool {
	data := map[string]any{
		"context_files": contextFiles,
		"revision":      revision,
		"follow_up":     followUp,
	}
	text := "Isolated context ready (" + strconv.Itoa(contextFiles) + " file(s))"
	return l.EmitOnce(StageContextReady, "ready", text, data)
}

func (l *plannerLifecycle) Launching(label string) bool {
	if label == "" {
		label = "planner"
	}
	return l.EmitOnce(StageLaunching, "started", "Launching "+label, nil)
}

func (l *plannerLifecycle) CLIStarted(pid, pgid int) bool {
	data := map[string]any{"pid": pid, "pgid": pgid}
	text := "Planner CLI started (pid " + strconv.Itoa(pid) + ")"
	return l.EmitOnce(StageCLIStarted, "started", text, data)
}

// BuiltinStarted reports the start of a planner that runs in-process (the
// offline demo) without inventing a process id.
func (l *plannerLifecycle) BuiltinStarted(label string) bool {
	if label == "" {
		label = "planner"
	}
	return l.EmitOnce(StageCLIStarted, "started", label+" started", map[string]any{"builtin": true})
}

func (l *plannerLifecycle) WaitingFirstResponse() bool {
	return l.EmitOnce(StageWaitingFirstResponse, "waiting", "Waiting for first planner response", nil)
}

func (l *plannerLifecycle) SessionStarted(label, sessionID string) bool {
	if label == "" {
		label = "Planner"
	}
	data := map[string]any{}
	sessionID = truncateRunes(redact.SanitizeLine(sessionID), 120)
	if sessionID != "" {
		data["session_id"] = sessionID
	}
	return l.EmitOnce(StageSessionStarted, "started", label+" session started", data)
}

func (l *plannerLifecycle) TurnStarted(label string) bool {
	if label == "" {
		label = "Planner"
	}
	return l.EmitOnce(StageTurnStarted, "started", label+" turn started", nil)
}

func (l *plannerLifecycle) ValidatingReply() bool {
	return l.EmitOnce(StageValidatingReply, "started", "Validating planner reply", nil)
}

func (l *plannerLifecycle) Ready(data map[string]any) bool {
	return l.emit(event.Info, "lifecycle", StageReady, "completed", "Planner reply ready", data, true, true)
}

func (l *plannerLifecycle) Fail(err error) bool {
	detail := boundedLifecycleDetail(err, maxLifecycleDetailRunes)
	text := "Planning failed"
	data := map[string]any{}
	if detail != "" {
		text += ": " + detail
		data["detail"] = detail
	}
	return l.emit(event.Error, "lifecycle", StageError, "failed", text, data, true, true)
}

func (l *plannerLifecycle) Cancel(err error) bool {
	detail := boundedLifecycleDetail(err, maxLifecycleDetailRunes)
	text := "Planning cancelled"
	data := map[string]any{}
	if detail != "" {
		text += ": " + detail
		data["detail"] = detail
	}
	return l.emit(event.Info, "lifecycle", StageCancelled, "cancelled", text, data, true, true)
}

func (l *plannerLifecycle) Warning(text string, data map[string]any) bool {
	return l.Emit(StageWarning, "warning", text, data)
}

func (l *plannerLifecycle) Retry(text string, data map[string]any) bool {
	return l.Emit(StageRetry, "retrying", text, data)
}

func (l *plannerLifecycle) Stderr(line string) bool {
	line = truncateRunes(redact.SanitizeLine(line), maxLifecycleTextRunes/2)
	if line == "" {
		return false
	}
	l.mu.Lock()
	if l.stderrSeen >= maxLifecycleStderrLines || l.terminal {
		l.mu.Unlock()
		return false
	}
	l.stderrSeen++
	l.mu.Unlock()
	return l.Emit(StageStderr, "observed", line, nil)
}

// EmitOnce emits a lifecycle event at most once per request. It is ignored
// after a terminal stage (ready/error/cancelled).
func (l *plannerLifecycle) EmitOnce(stage, state, text string, data map[string]any) bool {
	typ := event.Info
	if stage == StageSessionStarted {
		typ = event.SessionStarted
	}
	return l.emit(typ, "lifecycle", stage, state, text, data, true, isTerminalStage(stage))
}

// Emit emits a repeatable lifecycle diagnostic event (warning/retry/stderr).
func (l *plannerLifecycle) Emit(stage, state, text string, data map[string]any) bool {
	return l.emit(event.Info, "lifecycle", stage, state, text, data, false, isTerminalStage(stage))
}

// Dispatch forwards a parsed provider event (session/tool/error/reasoning)
// through the shared lifecycle stream. It adds machine-readable stage/state
// metadata where the event type maps to a lifecycle stage, and drops late
// events once a terminal stage has been emitted.
func (l *plannerLifecycle) Dispatch(ev event.Event) bool {
	if l == nil {
		return false
	}
	annotateProviderEvent(&ev)
	if ev.Source == "" {
		ev.Source = plannerSource
	}
	if ev.AgentID == "" {
		ev.AgentID = l.agentID
	}
	ev.Time = time.Now()
	if ev.Data == nil {
		ev.Data = make(map[string]any)
	}
	if _, ok := ev.Data["role"]; !ok {
		ev.Data["role"] = "planner"
	}

	l.mu.Lock()
	if l.terminal {
		l.mu.Unlock()
		return false
	}
	l.seq++
	ev.Seq = l.seq
	cb := l.onEvent
	start := l.start
	l.mu.Unlock()

	if _, ok := ev.Data["elapsed_ms"]; !ok {
		ev.Data["elapsed_ms"] = time.Since(start).Milliseconds()
	}
	if cb != nil {
		cb(ev)
	}
	return true
}

func (l *plannerLifecycle) emit(typ event.Type, name, stage, state, text string, data map[string]any, once, terminal bool) bool {
	if l == nil {
		return false
	}
	now := time.Now()
	text = truncateRunes(redact.SanitizeLine(text), maxLifecycleTextRunes)

	l.mu.Lock()
	if l.onEvent == nil || l.terminal {
		l.mu.Unlock()
		return false
	}
	if once && l.once[stage] {
		l.mu.Unlock()
		return false
	}
	if once {
		l.once[stage] = true
	}
	if terminal {
		l.terminal = true
	}
	l.seq++
	seq := l.seq
	start := l.start
	cb := l.onEvent
	agentID := l.agentID
	l.mu.Unlock()

	if typ == "" {
		typ = event.Info
	}
	if name == "" {
		name = "lifecycle"
	}
	evData := make(map[string]any, len(data)+4)
	for k, v := range data {
		evData[k] = v
	}
	evData["stage"] = stage
	evData["state"] = state
	evData["role"] = "planner"
	evData["elapsed_ms"] = now.Sub(start).Milliseconds()

	id := "planner:lifecycle:" + stage
	if !once {
		id += ":" + strconv.Itoa(seq)
	}
	cb(event.Event{
		ID:      id,
		Seq:     seq,
		Time:    now,
		Type:    typ,
		Source:  plannerSource,
		AgentID: agentID,
		Name:    name,
		Status:  state,
		Text:    text,
		Data:    evData,
	})
	return true
}

func isTerminalStage(stage string) bool {
	return stage == StageReady || stage == StageError || stage == StageCancelled
}

func boundedLifecycleDetail(err error, max int) string {
	if err == nil {
		return ""
	}
	return truncateRunes(redact.SanitizeLine(err.Error()), max)
}

// annotateProviderEvent adds lifecycle stage/state metadata and sanitizes
// provider event text/data. Existing event IDs and types are preserved.
func annotateProviderEvent(ev *event.Event) {
	if ev.Source == "" {
		ev.Source = plannerSource
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	if ev.Data == nil {
		ev.Data = make(map[string]any)
	}
	if _, ok := ev.Data["role"]; !ok {
		ev.Data["role"] = "planner"
	}
	if ev.Text != "" {
		ev.Text = redact.Clean(ev.Text)
	}
	switch ev.Type {
	case event.ToolStarted:
		setDefaultData(ev.Data, "stage", StageToolStarted)
		setDefaultData(ev.Data, "state", statusOr(ev.Status, "in_progress"))
	case event.ToolCompleted:
		setDefaultData(ev.Data, "stage", StageToolCompleted)
		setDefaultData(ev.Data, "state", statusOr(ev.Status, "completed"))
	case event.ToolFailed:
		setDefaultData(ev.Data, "stage", StageToolFailed)
		setDefaultData(ev.Data, "state", statusOr(ev.Status, "failed"))
	case event.SessionStarted:
		setDefaultData(ev.Data, "stage", StageSessionStarted)
		setDefaultData(ev.Data, "state", statusOr(ev.Status, "started"))
	case event.Error:
		// Provider error envelopes can be non-terminal diagnostics (for
		// example a turn warning followed by a valid reply), so they surface
		// as warnings; the adapter emits the single terminal "error" stage.
		setDefaultData(ev.Data, "stage", StageWarning)
		setDefaultData(ev.Data, "state", statusOr(ev.Status, "failed"))
	}
	for _, key := range []string{"command", "arguments", "input"} {
		if s, ok := ev.Data[key].(string); ok && s != "" {
			ev.Data[key] = truncateRunes(redact.SanitizeLine(s), 400)
		}
	}
}

func setDefaultData(data map[string]any, key string, value any) {
	if _, ok := data[key]; !ok {
		data[key] = value
	}
}

func statusOr(status, fallback string) string {
	if status != "" {
		return status
	}
	return fallback
}
