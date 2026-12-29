package planner

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/redact"
)

const demoAgentID = "planner:demo"

// Demo is the fully offline, deterministic guided planner. It never runs a
// subprocess or touches the network.
type Demo struct{}

// NewDemo returns the offline demo planner.
func NewDemo() *Demo { return &Demo{} }

// Name implements Adapter.
func (d *Demo) Name() string { return DemoName }

// Probe implements Adapter; the demo is always available.
func (d *Demo) Probe(ctx context.Context) Capabilities {
	return Capabilities{
		Name:       DemoName,
		Path:       "(built in)",
		Version:    "offline",
		Installed:  true,
		AuthOK:     true,
		AuthStatus: "offline demo ready",
		Flags:      map[string]bool{},
		Setup:      "Built in: no CLI, account, or network required.",
	}
}

// LoginCommand implements Adapter; the demo needs no login.
func (d *Demo) LoginCommand() (string, []string, bool) { return "", nil, false }

// Plan implements Adapter with a scripted two-turn clarification flow.
func (d *Demo) Plan(ctx context.Context, req Request) (Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now()
	lc := newPlannerLifecycle(req, demoAgentID)
	if err := ctx.Err(); err != nil {
		lc.Cancel(err)
		return Response{}, err
	}
	emit := func(e event.Event) {
		if req.OnEvent == nil {
			return
		}
		if e.Source == "" {
			e.Source = "demo"
		}
		if e.Time.IsZero() {
			e.Time = time.Now().UTC()
		}
		e.Reported = true
		req.OnEvent(e)
	}
	emit(event.Event{Type: event.AgentStarted, AgentID: demoAgentID, Name: "demo planner", Status: "active", Text: "offline planning turn", Data: map[string]any{"role": "planner"}})

	baseTask := req.Task
	for _, t := range req.Transcript {
		if t.Role == "user" && strings.TrimSpace(t.Text) != "" {
			baseTask = t.Text
			break
		}
	}
	sessionID := "demo-" + event.Hash(baseTask)[:12]

	pace := demoPaceDuration()
	cancel := func() (Response, error) {
		err := ctx.Err()
		if err == nil {
			err = context.Canceled
		}
		lc.Cancel(err)
		return Response{}, err
	}
	waitStep := func() bool {
		if err := ctx.Err(); err != nil {
			return false
		}
		if pace <= 0 {
			return true
		}
		return waitDemoPace(ctx, pace)
	}

	lc.ContextReady(len(req.Context), req.Revision, req.FollowUp != nil)
	if !waitStep() {
		return cancel()
	}
	lc.Launching("offline demo planner")
	if !waitStep() {
		return cancel()
	}
	lc.BuiltinStarted("Offline demo planner")
	if !waitStep() {
		return cancel()
	}
	lc.WaitingFirstResponse()
	if !waitStep() {
		return cancel()
	}
	lc.SessionStarted("Offline demo", sessionID)
	if !waitStep() {
		return cancel()
	}
	lc.TurnStarted("Offline demo")
	if !waitStep() {
		return cancel()
	}
	for _, tool := range []string{"inspect_context", "draft_reply"} {
		lc.Dispatch(event.Event{
			Type:   event.ToolStarted,
			Name:   tool,
			Status: "in_progress",
			Text:   tool + " started",
			Data:   map[string]any{"synthetic": true},
		})
		if !waitStep() {
			return cancel()
		}
		lc.Dispatch(event.Event{
			Type:   event.ToolCompleted,
			Name:   tool,
			Status: "completed",
			Text:   tool + " completed",
			Data:   map[string]any{"synthetic": true},
		})
		if !waitStep() {
			return cancel()
		}
	}

	var reply brief.PlannerReply
	rawPreview := ""
	if req.FollowUp != nil && req.Revision && req.PreviousBrief != nil {
		b := req.PreviousBrief.Clone()
		change := strings.TrimSpace(req.Task)
		if change == "" {
			change = "Refine wording and tighten acceptance criteria."
		}
		change = redact.SanitizeLine(change)
		demoApplyRevision(&b, change, req.GitPolicy)
		b.Normalize()
		reply = brief.PlannerReply{Kind: "brief", Brief: &b, Message: "Demo follow-up brief revised offline."}
		rawPreview = "demo follow-up revision"
	} else if req.FollowUp != nil {
		var base *brief.Brief
		if req.PreviousBrief != nil {
			cloned := req.PreviousBrief.Clone()
			base = &cloned
		}
		followUp := redact.SanitizeLine(strings.TrimSpace(req.Task))
		if followUp == "" {
			followUp = "Continue the remaining approved work."
		}
		b := demoFollowUpBrief(base, followUp, req.FollowUp, req.GitPolicy)
		b.Normalize()
		reply = brief.PlannerReply{Kind: "brief", Brief: &b, Message: "Demo follow-up refined offline."}
		rawPreview = "demo follow-up"
	} else if req.Revision && req.PreviousBrief != nil {
		b := req.PreviousBrief.Clone()
		change := strings.TrimSpace(req.Task)
		if change == "" {
			change = "Refine wording and tighten acceptance criteria."
		}
		change = redact.SanitizeLine(change)
		demoApplyRevision(&b, change, req.GitPolicy)
		b.Normalize()
		reply = brief.PlannerReply{Kind: "brief", Brief: &b, Message: "Demo brief revised offline."}
		rawPreview = "demo revision"
	} else if !hasUserAnswer(req.Transcript) {
		reply = brief.PlannerReply{
			Kind: "questions",
			Questions: []string{
				"What is the most important edge case or constraint for this task?",
				"How should the change be verified (which tests or commands)?",
			},
		}
		rawPreview = "demo questions"
	} else {
		answer := lastUserAnswer(req.Transcript)
		paths := make([]string, 0, len(req.Context))
		for _, cf := range req.Context {
			if p := strings.TrimSpace(cf.Path); p != "" {
				paths = append(paths, p)
			}
		}
		b := demoBrief(baseTask, answer, paths, req.GitPolicy)
		reply = brief.PlannerReply{Kind: "brief", Brief: &b, Message: "Demo brief generated offline."}
		rawPreview = "demo brief"
	}
	emit(event.Event{Type: event.AgentCompleted, AgentID: demoAgentID, Name: "demo planner", Status: "done", Text: "offline planning reply ready", Data: map[string]any{"role": "planner"}})
	lc.ValidatingReply()
	if !waitStep() {
		return cancel()
	}
	lc.Ready(map[string]any{"reply_kind": string(reply.Kind)})
	usage := event.Usage{
		InputTokens:  event.Int64(420),
		OutputTokens: event.Int64(180),
		Source:       "demo (synthetic)",
	}
	return Response{
		Reply:     reply,
		Raw:       rawPreview,
		SessionID: sessionID,
		Usage:     &usage,
		Duration:  time.Since(started),
	}, nil
}

// demoPaceDuration reads PROMPTHELM_DEMO_PACE (a Go duration such as "250ms",
// or a plain integer interpreted as milliseconds). It defaults to zero so
// existing tests and interactive use stay fast unless pacing is requested.
func demoPaceDuration() time.Duration {
	raw := strings.TrimSpace(os.Getenv("PROMPTHELM_DEMO_PACE"))
	if raw == "" {
		return 0
	}
	var d time.Duration
	if parsed, err := time.ParseDuration(raw); err == nil {
		d = parsed
	} else if ms, err := strconv.Atoi(raw); err == nil {
		d = time.Duration(ms) * time.Millisecond
	} else {
		return 0
	}
	if d <= 0 {
		return 0
	}
	const maxDemoPace = 10 * time.Second
	if d > maxDemoPace {
		d = maxDemoPace
	}
	return d
}

// waitDemoPace sleeps for d while respecting context cancellation. It returns
// false when the context is cancelled before the timer fires.
func waitDemoPace(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

func hasUserAnswer(transcript []Turn) bool {
	userCount := 0
	for _, t := range transcript {
		if t.Role == "user" && strings.TrimSpace(t.Text) != "" {
			userCount++
		}
	}
	return userCount >= 2
}

func lastUserAnswer(transcript []Turn) string {
	for i := len(transcript) - 1; i >= 0; i-- {
		if transcript[i].Role == "user" && strings.TrimSpace(transcript[i].Text) != "" {
			return strings.TrimSpace(transcript[i].Text)
		}
	}
	return ""
}

func singleLine(s string, maxLen int) string {
	s = strings.Join(strings.Fields(s), " ")
	if maxLen > 0 && len([]rune(s)) > maxLen {
		r := []rune(s)
		return string(r[:maxLen-1]) + "…"
	}
	return s
}

func appendUniqueLine(list []string, line string) []string {
	line = strings.TrimSpace(line)
	if line == "" {
		return list
	}
	for _, existing := range list {
		if strings.TrimSpace(existing) == line {
			return list
		}
	}
	return append(list, line)
}

func prependUniqueLine(list []string, line string) []string {
	line = strings.TrimSpace(line)
	if line == "" {
		return list
	}
	for _, existing := range list {
		if strings.TrimSpace(existing) == line {
			return list
		}
	}
	return append([]string{line}, list...)
}

// DemoFollowUpBrief exposes the deterministic offline follow-up refinement so
// the UI live delta preview matches what the offline planner will produce.
func DemoFollowUpBrief(base *brief.Brief, followUp string, fc *FollowUpContext, gitPolicy string) brief.Brief {
	return demoFollowUpBrief(base, followUp, fc, gitPolicy)
}

// demoFollowUpBrief deterministically refines a follow-up into a new editable
// brief using the original brief/intent and sanitized prior-run evidence.
func demoFollowUpBrief(base *brief.Brief, followUp string, fc *FollowUpContext, gitPolicy string) brief.Brief {
	followUp = redact.SanitizeLine(strings.TrimSpace(followUp))
	var b brief.Brief
	if base != nil {
		b = base.Clone()
	} else {
		intent := ""
		source := "previous run"
		if fc != nil {
			intent = strings.TrimSpace(redact.Clean(fc.OriginalIntent))
			if fc.SourceRunID != "" {
				source = redact.SanitizeLine(fc.SourceRunID)
			}
		}
		if intent == "" {
			intent = "Continue the approved work from the previous run."
		}
		b = brief.Brief{
			Title:     "Follow-up to " + source,
			Objective: intent,
			Steps: []string{
				"Inspect the previous run output and current workspace state.",
				"Apply only the follow-up / change of direction without replaying completed work.",
				"Verify the result with relevant tests.",
			},
			AcceptanceCriteria: []string{"Follow-up work is completed and verified without replaying completed mutations."},
		}
	}
	if strings.TrimSpace(b.Title) == "" {
		source := "previous run"
		if fc != nil && fc.SourceRunID != "" {
			source = redact.SanitizeLine(fc.SourceRunID)
		}
		b.Title = "Follow-up to " + source
	}
	line := "Follow-up / change of direction: " + followUp
	obj := strings.TrimSpace(b.Objective)
	if obj == "" {
		b.Objective = line
	} else if !strings.Contains(obj, followUp) {
		b.Objective = obj + "\n\n" + line
	}
	b.Steps = prependUniqueLine(b.Steps, "Apply the follow-up refinement: "+followUp)
	b.AcceptanceCriteria = appendUniqueLine(b.AcceptanceCriteria, "Follow-up correction is implemented and verified: "+followUp)
	lower := strings.ToLower(followUp)
	if strings.Contains(lower, "test") || strings.Contains(lower, "verify") || strings.Contains(lower, "validat") || strings.Contains(lower, "acceptance") {
		b.Tests = appendUniqueLine(b.Tests, "Verify the follow-up correction: "+followUp)
	}
	if fc != nil {
		const maxEach = 6
		limit := func(in []string) []string {
			if len(in) > maxEach {
				return in[:maxEach]
			}
			return in
		}
		for _, item := range limit(fc.Completed) {
			b.Constraints = appendUniqueLine(b.Constraints, "Preserve completed work (do not replay): "+redact.SanitizeLine(item))
		}
		for _, item := range limit(fc.Remaining) {
			b.Steps = prependUniqueLine(b.Steps, "Address remaining work from evidence: "+redact.SanitizeLine(item))
		}
		for _, item := range limit(fc.Failed) {
			b.Constraints = appendUniqueLine(b.Constraints, "Address failed item from evidence: "+redact.SanitizeLine(item))
		}
		for _, item := range limit(fc.Blocked) {
			b.Constraints = appendUniqueLine(b.Constraints, "Resolve blocked item from evidence: "+redact.SanitizeLine(item))
		}
		for _, item := range limit(fc.Evidence) {
			line := strings.TrimSpace(redact.SanitizeLine(item))
			if line == "" {
				continue
			}
			b.Assumptions = appendUniqueLine(b.Assumptions, "Prior-run evidence: "+line)
		}
		if prompt := strings.TrimSpace(redact.Clean(fc.ApprovedPrompt)); prompt != "" {
			b.Scope = appendUniqueLine(b.Scope, "Prior approved prompt (preserve working behavior): "+singleLine(prompt, 240))
		}
		if fc.OriginalIntent != "" && !strings.Contains(strings.ToLower(b.Objective), strings.ToLower(strings.TrimSpace(redact.Clean(fc.OriginalIntent)))) {
			b.Scope = appendUniqueLine(b.Scope, "Original intent: "+strings.TrimSpace(redact.Clean(fc.OriginalIntent)))
		}
		b.Assumptions = appendUniqueLine(b.Assumptions, "Follow-up refined from sanitized prior-run evidence; unverified repository details are assumptions.")
	}
	b.CommitPolicy = brief.CommitPolicyText(gitPolicy)
	b.Normalize()
	return b
}

func demoApplyRevision(b *brief.Brief, change, gitPolicy string) {
	// Replace the previous demo revision note rather than accumulating
	// boilerplate on each turn, keeping the revision visible and actionable.
	const prefix = "Revision: "
	for i := len(b.Constraints) - 1; i >= 0; i-- {
		if strings.HasPrefix(b.Constraints[i], prefix) {
			b.Constraints = append(b.Constraints[:i], b.Constraints[i+1:]...)
		}
	}
	lower := strings.ToLower(change)
	if strings.HasPrefix(lower, "objective:") || strings.HasPrefix(lower, "focus on ") || strings.HasPrefix(lower, "change to ") {
		b.Objective = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(change, "Objective:"), "objective:"), "focus on "))
	}
	if strings.Contains(lower, "rename") || strings.Contains(lower, "instead") || strings.Contains(lower, "remove") || strings.Contains(lower, "without") || strings.Contains(lower, "don't") {
		b.Constraints = append(b.Constraints, "Correction: "+change)
	} else {
		b.Constraints = append(b.Constraints, "Revision: "+change)
	}
	if strings.Contains(lower, "test") || strings.Contains(lower, "verify") || strings.Contains(lower, "acceptance") {
		b.Tests = append(b.Tests, "Validate revision: "+change)
		b.AcceptanceCriteria = append(b.AcceptanceCriteria, "The revision is satisfied and verified: "+change)
	}
	if strings.Contains(lower, "commit") {
		b.CommitPolicy = brief.CommitPolicyText(gitPolicy)
	}
	if strings.TrimSpace(gitPolicy) == "" {
		gitPolicy = brief.GitPolicyOff
	}
	b.CommitPolicy = brief.CommitPolicyText(gitPolicy)
}

func demoBrief(task, answer string, contextPaths []string, gitPolicy string) brief.Brief {
	task = strings.TrimSpace(task)
	if task == "" {
		task = "Improve the calculator module"
	}
	title := task
	if r := []rune(title); len(r) > 52 {
		title = string(r[:51]) + "…"
	}
	b := brief.Brief{
		Title:     title,
		Objective: task,
		Scope: []string{
			"Make the smallest coherent change that satisfies the objective.",
			"Keep existing public behavior unless the objective requires a change.",
		},
		OutOfScope: []string{
			"Unrelated refactors, formatting churn, or dependency upgrades.",
		},
		Constraints: []string{
			"Preserve pre-existing uncommitted changes.",
			"Do not run destructive Git commands or rewrite history.",
			"Follow-up answer: " + redact.SanitizeLine(answer),
		},
		Steps: []string{
			demoInspectStep(contextPaths),
			"Implement: " + singleLine(task, 120),
			"Add or update focused tests for: " + singleLine(task, 100) + " and edge cases.",
			"Run the project's tests and review the diff.",
		},
		AcceptanceCriteria: []string{
			"The objective is implemented and covered by tests.",
			"Existing tests still pass and no unrelated files are changed.",
		},
		Tests: []string{
			"Run the project's documented unit test command.",
			"Run the project's static checks or vet command if available.",
		},
		CommitPolicy: brief.CommitPolicyText(gitPolicy),
		Assumptions: []string{
			"The planner and executor are offline demo data; no real provider was called.",
			"Inferred default: keep the change minimal and preserve existing public behavior unless the objective says otherwise.",
		},
		Risks: []string{
			"Risk: repository details outside the selected context are unknown. Mitigation: inspect the workspace before editing and report mismatches.",
		},
		FinalReport: []string{
			"Summarize changed files and behavior.",
			"Report tests actually run and their observed results.",
			"List remaining issues, if any.",
		},
	}
	if len(contextPaths) > 0 {
		b.Scope = append([]string{"Selected context files: " + strings.Join(contextPaths, ", ")}, b.Scope...)
		b.Constraints = append(b.Constraints, "Use only the selected context for repository facts; inspect the workspace before editing.")
	} else {
		b.Assumptions = append(b.Assumptions, "No context files were selected; repository layout and APIs are unverified until the executor inspects them.")
	}
	b.Normalize()
	return b
}

func demoInspectStep(contextPaths []string) string {
	if len(contextPaths) == 0 {
		return "Inspect the relevant repository files and existing tests; note any assumptions."
	}
	return "Inspect these selected context files and related tests: " + strings.Join(contextPaths, ", ") + "."
}
