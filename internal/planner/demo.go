package planner

import (
	"context"
	"strings"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/redact"
)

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
	select {
	case <-ctx.Done():
		return Response{}, ctx.Err()
	default:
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
	emit(event.Event{Type: event.AgentStarted, AgentID: "planner:demo", Name: "demo planner", Status: "active", Text: "offline planning turn", Data: map[string]any{"role": "planner"}})

	baseTask := req.Task
	for _, t := range req.Transcript {
		if t.Role == "user" && strings.TrimSpace(t.Text) != "" {
			baseTask = t.Text
			break
		}
	}
	var reply brief.PlannerReply
	rawPreview := ""
	if req.Revision && req.PreviousBrief != nil {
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
	emit(event.Event{Type: event.AgentCompleted, AgentID: "planner:demo", Name: "demo planner", Status: "done", Text: "offline planning reply ready", Data: map[string]any{"role": "planner"}})
	usage := event.Usage{
		InputTokens:  event.Int64(420),
		OutputTokens: event.Int64(180),
		Source:       "demo (synthetic)",
	}
	return Response{
		Reply:     reply,
		Raw:       rawPreview,
		SessionID: "demo-" + event.Hash(baseTask)[:12],
		Usage:     &usage,
		Duration:  time.Since(started),
	}, nil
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
			"Implement the change described in the objective.",
			"Add or update focused tests for the new behavior and edge cases.",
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
