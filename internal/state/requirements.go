package state

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
)

// Requirement status vocabulary. A status never inflates evidence: only
// Git-verified step/commit evidence yields "verified"; agent output is
// "reported"; missing linkage stays "unverified" or "pending".
const (
	ReqVerified   = "verified"
	ReqReported   = "reported"
	ReqUnverified = "unverified"
	ReqFailed     = "failed"
	ReqSkipped    = "skipped"
	ReqPending    = "pending"
	ReqBlocked    = "blocked"
)

// RequirementEvidence records the provenance for one requirement status.
type RequirementEvidence struct {
	Kind     string    `json:"kind"` // step, git, test, agent, run
	Source   string    `json:"source,omitempty"`
	Detail   string    `json:"detail,omitempty"`
	Verified bool      `json:"verified,omitempty"`
	Status   string    `json:"status,omitempty"`
	Time     time.Time `json:"time,omitempty"`
}

// Requirement is one traceable requirement derived from the approved brief or
// task, its status, and the evidence that supports that status.
type Requirement struct {
	ID        string                `json:"id"`
	Text      string                `json:"text"`
	Kind      string                `json:"kind"`   // objective, requirement, constraint, acceptance, test, step, assumption
	Source    string                `json:"source"` // explicit_brief, explicit_task, inferred_brief
	StepIndex int                   `json:"step_index,omitempty"`
	Status    string                `json:"status"`
	Reason    string                `json:"reason,omitempty"`
	Evidence  []RequirementEvidence `json:"evidence,omitempty"`
}

// BuildRequirements derives deterministic requirement traceability from the
// brief (or task when no brief exists) and correlates each item with observed
// step, test, and Git evidence. It never invents progress.
func (r *Run) BuildRequirements() []Requirement {
	if r == nil {
		return nil
	}
	var reqs []Requirement
	seen := map[string]bool{}
	add := func(kind, source, text string) *Requirement {
		text = strings.TrimSpace(text)
		if text == "" {
			return nil
		}
		key := kind + "\x00" + text
		if seen[key] {
			return nil
		}
		seen[key] = true
		reqs = append(reqs, Requirement{
			ID:     fmt.Sprintf("R%d", len(reqs)+1),
			Text:   text,
			Kind:   kind,
			Source: source,
		})
		return &reqs[len(reqs)-1]
	}
	if b := r.Brief; b != nil {
		add("objective", "explicit_brief", b.Objective)
		for _, s := range b.Scope {
			add("requirement", "explicit_brief", s)
		}
		for _, s := range b.Constraints {
			add("constraint", "explicit_brief", s)
		}
		for _, s := range b.AcceptanceCriteria {
			add("acceptance", "explicit_brief", s)
		}
		for _, s := range b.Tests {
			add("test", "explicit_brief", s)
		}
		for i, s := range b.Steps {
			// Directly link planned step requirements to their observed
			// boundary by ordinal.
			if req := add("step", "explicit_brief", s); req != nil {
				req.StepIndex = i + 1
			}
		}
		for _, s := range b.Assumptions {
			add("assumption", "inferred_brief", s)
		}
	} else if strings.TrimSpace(r.Task) != "" {
		add("objective", "explicit_task", r.Task)
	}

	byStep := map[int]*StepBoundary{}
	for i := range r.Steps {
		byStep[r.Steps[i].Index] = &r.Steps[i]
	}
	for i := range reqs {
		req := &reqs[i]
		switch req.Kind {
		case "objective":
			req.Status, req.Reason, req.Evidence = resolveObjective(req, r)
		case "step":
			req.Status, req.Reason, req.Evidence = resolveStepRequirement(req, byStep[req.StepIndex], r.Demo)
		case "assumption":
			req.Status = ReqUnverified
			req.Reason = "inferred assumption; not directly verified by execution evidence"
			if step := bestMatchingStep(req.Text, r.Steps); step != nil {
				req.StepIndex = step.Index
				req.Status, req.Reason, req.Evidence = resolveStepRequirement(req, step, r.Demo)
			}
		case "test":
			req.Status, req.Reason, req.Evidence = resolveTestRequirement(req, r)
		default:
			req.Status, req.Reason, req.Evidence = resolveGeneralRequirement(req, r, byStep)
		}
	}
	return reqs
}

func resolveObjective(req *Requirement, r *Run) (string, string, []RequirementEvidence) {
	if len(r.Steps) == 0 {
		return resolveGeneralRequirement(req, r, map[int]*StepBoundary{})
	}
	var evidence []RequirementEvidence
	allVerified := true
	pending, failed, blocked, skipped := 0, 0, 0, 0
	for i := range r.Steps {
		step := &r.Steps[i]
		status, reason, ev := resolveStepRequirement(req, step, r.Demo)
		evidence = append(evidence, ev...)
		switch status {
		case ReqVerified:
		case ReqFailed:
			failed++
			allVerified = false
		case ReqBlocked:
			blocked++
			allVerified = false
		case ReqSkipped:
			skipped++
			allVerified = false
		case ReqUnverified, ReqReported:
			allVerified = false
		default:
			pending++
			allVerified = false
		}
		_ = reason
	}
	if len(evidence) > 10 {
		evidence = evidence[:10]
	}
	switch {
	case failed > 0:
		return ReqFailed, fmt.Sprintf("%d step(s) failed", failed), evidence
	case blocked > 0:
		return ReqBlocked, fmt.Sprintf("%d step(s) blocked by delegated failures", blocked), evidence
	case pending > 0:
		return ReqPending, fmt.Sprintf("%d step(s) not observed complete", pending), evidence
	case allVerified:
		msg := "all observed steps Git-verified"
		if r.Demo {
			msg += " (offline demo synthetic)"
		}
		return ReqVerified, msg, evidence
	case skipped > 0:
		return ReqUnverified, fmt.Sprintf("%d step(s) skipped evidence", skipped), evidence
	default:
		return ReqUnverified, "all steps observed complete without full Git verification", evidence
	}
}

func resolveStepRequirement(req *Requirement, step *StepBoundary, demo bool) (string, string, []RequirementEvidence) {
	if step == nil {
		return ReqPending, "no observed step boundary yet", nil
	}
	label := strings.TrimSpace(step.Label)
	if label == "" {
		label = fmt.Sprintf("step %d", step.Index)
	}
	ev := RequirementEvidence{Kind: "step", Source: fmt.Sprintf("step %d", step.Index), Detail: label, Time: step.CompletedAt}
	if step.Source == "auto-commit failed" {
		ev.Status = "auto-commit failed"
		return ReqFailed, "auto-commit failed at this step", []RequirementEvidence{ev}
	}
	if strings.TrimSpace(step.SkipReason) != "" {
		ev.Status = "skipped"
		ev.Detail += ": " + step.SkipReason
		return ReqSkipped, "step evidence skipped: " + step.SkipReason, []RequirementEvidence{ev}
	}
	if len(step.DelegationFailures) > 0 {
		ev.Status = "delegated failure"
		ev.Detail += ": " + strings.Join(step.DelegationFailures, "; ")
		return ReqBlocked, "delegated subagent failed during this step", []RequirementEvidence{ev}
	}
	switch step.Status {
	case "completed":
		if step.VerificationFailed {
			ev.Status = "verification failed"
			return ReqFailed, "step completed with failed verification", []RequirementEvidence{ev}
		}
		if step.Verified {
			evidence := []RequirementEvidence{ev}
			detail := "Git evidence verified"
			if step.Commit != "" {
				evidence = append(evidence, RequirementEvidence{Kind: "git", Source: step.Commit, Detail: "step commit", Verified: true, Status: "committed", Time: step.CompletedAt})
				detail = "Git-verified commit " + step.Commit
			} else if len(step.ChangedFiles) > 0 {
				detail = fmt.Sprintf("Git-verified evidence · %d changed path(s)", len(step.ChangedFiles))
			}
			if demo {
				detail += " (offline demo synthetic)"
			}
			ev.Status = "completed"
			ev.Verified = true
			return ReqVerified, detail, evidence
		}
		ev.Status = "completed"
		// Reported tests for this step's window count as reported, never as
		// Git-verified. Without Git evidence the status stays honest.
		return ReqUnverified, "step observed complete without Git verification", []RequirementEvidence{ev}
	case "started":
		ev.Status = "started"
		return ReqPending, "step started but not observed complete", []RequirementEvidence{ev}
	default:
		ev.Status = step.Status
		return ReqPending, "step not started", []RequirementEvidence{ev}
	}
}

func resolveTestRequirement(req *Requirement, r *Run) (string, string, []RequirementEvidence) {
	if len(r.Tests) == 0 {
		for i := range r.Steps {
			step := &r.Steps[i]
			if step.VerificationFailed {
				return ReqFailed, "step verification failed but no test result named", []RequirementEvidence{{
					Kind: "step", Source: fmt.Sprintf("step %d", step.Index), Status: "verification failed", Detail: step.Label, Time: step.CompletedAt,
				}}
			}
		}
		return ReqPending, "no reported test result yet", nil
	}
	reqTokens := tokens(req.Text)
	var evidence []RequirementEvidence
	status := ReqPending
	reason := "no matching test result observed"
	for _, t := range r.Tests {
		nameTokens := tokens(t.Name)
		if len(reqTokens) > 0 && len(nameTokens) > 0 && !overlaps(reqTokens, nameTokens, 1) {
			// Still attach test results as evidence when the requirement text
			// itself names the command/name.
			if !strings.Contains(strings.ToLower(req.Text), strings.ToLower(strings.TrimSpace(t.Name))) {
				continue
			}
		}
		ev := RequirementEvidence{Kind: "test", Source: t.Name, Detail: t.Detail, Status: t.Status, Time: t.Time}
		evidence = append(evidence, ev)
		lower := strings.ToLower(t.Status)
		switch {
		case strings.Contains(lower, "fail"):
			status = ReqFailed
			reason = "reported test failing: " + t.Name
		case strings.Contains(lower, "pass") && status != ReqFailed:
			status = ReqReported
			reason = "reported test passing: " + t.Name + " (not Git-verified)"
		case status == ReqPending:
			status = ReqUnverified
			reason = "reported test status unknown: " + t.Name
		}
	}
	if len(evidence) == 0 {
		// Aggregate test coverage exists but did not identify this requirement.
		return ReqPending, "no matching test result for requirement", nil
	}
	return status, reason, evidence
}

func resolveGeneralRequirement(req *Requirement, r *Run, byStep map[int]*StepBoundary) (string, string, []RequirementEvidence) {
	if req.StepIndex > 0 {
		if step := byStep[req.StepIndex]; step != nil {
			return resolveStepRequirement(req, step, r.Demo)
		}
	}
	if step := bestMatchingStep(req.Text, r.Steps); step != nil {
		req.StepIndex = step.Index
		status, reason, ev := resolveStepRequirement(req, step, r.Demo)
		// A completed but unverified step cannot upgrade an acceptance
		// criterion past unverified. Reported passing tests stay reported.
		if status == ReqPending && step.Status == "completed" {
			status = ReqUnverified
		}
		return status, reason, ev
	}
	// No direct step linkage: correlate with matching reported tests.
	if status, reason, ev := resolveTestRequirement(req, r); status != ReqPending {
		return status, reason, ev
	}
	var evidence []RequirementEvidence
	// Check run-level blockers/failures honestly. A completed run may retain a
	// historical failed child that later recovered, so failed agents block
	// requirements only while the run itself is not completed.
	for _, a := range r.AgentList() {
		if a != nil && a.Status == AgentFailed {
			evidence = append(evidence, RequirementEvidence{Kind: "agent", Source: a.Name, Detail: a.Error, Status: "failed"})
		}
	}
	if len(evidence) > 0 && r.Status != StatusCompleted {
		return ReqBlocked, "related agent failed; requirement not directly verified", evidence
	}
	if r.PermissionDenied {
		return ReqBlocked, "permission requests were auto-rejected", []RequirementEvidence{{Kind: "run",
			Detail: "permission denied", Status: "blocked"}}
	}
	switch r.Status {
	case StatusCompleted:
		// Completion alone is reported/observed, not proof of this exact
		// requirement. Attach Git-verified run evidence when present.
		verified := false
		if len(r.Commits) > 0 || anyVerifiedFile(r.ChangedFiles) {
			verified = true
			evidence = append(evidence, RequirementEvidence{Kind: "git", Detail: "run changed/committed paths observed", Verified: true, Status: "observed"})
		}
		if len(r.Tests) > 0 {
			evidence = append(evidence, RequirementEvidence{Kind: "test", Detail: fmt.Sprintf("%d reported test result(s)", len(r.Tests)), Status: "reported"})
		}
		if verified {
			return ReqUnverified, "run Git evidence observed but no requirement-specific step evidence linked", evidence
		}
		return ReqUnverified, "run completed but requirement has no direct evidence linkage", evidence
	case StatusFailed, StatusIncomplete:
		msg := "run " + string(r.Status)
		if r.Error != "" {
			msg += ": " + r.Error
		}
		return ReqFailed, msg, []RequirementEvidence{{Kind: "run", Detail: msg, Status: string(r.Status)}}
	case StatusCancelled, StatusInterrupted:
		return ReqBlocked, "run " + string(r.Status), []RequirementEvidence{{Kind: "run", Detail: "run " + string(r.Status), Status: string(r.Status)}}
	default:
		return ReqPending, "run not finished", nil
	}
}

func anyVerifiedFile(files []FileChange) bool {
	for _, f := range files {
		if f.Verified && !f.Preexisting {
			return true
		}
	}
	return false
}

func bestMatchingStep(text string, steps []StepBoundary) *StepBoundary {
	rt := tokens(text)
	if len(rt) == 0 {
		return nil
	}
	var best *StepBoundary
	bestScore := 0
	for i := range steps {
		step := &steps[i]
		st := tokens(step.Label)
		if len(st) == 0 {
			continue
		}
		score := overlapCount(rt, st)
		if score > bestScore {
			bestScore = score
			best = step
		}
	}
	if bestScore == 1 && len(rt) > 2 && len(tokens(best.Label)) > 2 {
		return nil
	}
	return best
}

var reqStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true, "this": true,
	"from": true, "into": true, "all": true, "any": true, "are": true, "not": true,
	"must": true, "should": true, "when": true, "then": true, "only": true, "have": true,
	"has": true, "will": true, "can": true, "its": true, "your": true, "you": true,
	"use": true, "using": true, "add": true, "make": true, "ensure": true,
}

func tokens(s string) []string {
	seen := map[string]bool{}
	var out []string
	for _, field := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(field) < 3 || reqStopwords[field] || seen[field] {
			continue
		}
		seen[field] = true
		out = append(out, field)
	}
	return out
}

func overlaps(a, b []string, min int) bool {
	return overlapCount(a, b) >= min
}

func overlapCount(a, b []string) int {
	set := map[string]bool{}
	for _, t := range b {
		set[t] = true
	}
	n := 0
	for _, t := range a {
		if set[t] {
			n++
		}
	}
	return n
}

// RequirementCoverage summarizes requirement statuses for a completion
// summary without inflating verified counts.
func RequirementCoverage(reqs []Requirement) (lines []string, summary string) {
	if len(reqs) == 0 {
		return nil, ""
	}
	counts := map[string]int{}
	for _, req := range reqs {
		counts[req.Status]++
		line := fmt.Sprintf("[%s] %s: %s", req.Status, req.Kind, req.Text)
		if req.Reason != "" {
			line += " — " + req.Reason
		}
		if req.StepIndex > 0 {
			line += fmt.Sprintf(" (step %d)", req.StepIndex)
		}
		lines = append(lines, line)
	}
	order := []string{ReqVerified, ReqReported, ReqUnverified, ReqFailed, ReqSkipped, ReqBlocked, ReqPending}
	parts := make([]string, 0, len(order))
	for _, st := range order {
		if counts[st] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[st], st))
		}
	}
	summary = fmt.Sprintf("%d tracked · %s", len(reqs), strings.Join(parts, " · "))
	return lines, summary
}

// RequirementStatusCounts returns deterministic status counts.
func RequirementStatusCounts(reqs []Requirement) map[string]int {
	out := map[string]int{}
	for _, r := range reqs {
		out[r.Status]++
	}
	return out
}

// sortedRequirementKinds is a small helper used by tests/UI ordering.
func sortedRequirementKinds(reqs []Requirement) []string {
	set := map[string]bool{}
	for _, r := range reqs {
		set[r.Kind] = true
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
