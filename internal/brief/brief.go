// Package brief contains the editable execution brief exchanged between a
// planner and PromptHelm. Generated text is always treated as data: it is
// rendered, compared, and passed as a single argument or stdin payload only.
package brief

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Brief is the structured, editable execution brief.
type Brief struct {
	Title              string   `json:"title,omitempty"`
	Objective          string   `json:"objective"`
	Scope              []string `json:"scope,omitempty"`
	OutOfScope         []string `json:"out_of_scope,omitempty"`
	Constraints        []string `json:"constraints,omitempty"`
	Steps              []string `json:"steps,omitempty"`
	AcceptanceCriteria []string `json:"acceptance_criteria,omitempty"`
	Tests              []string `json:"tests,omitempty"`
	CommitPolicy       string   `json:"commit_policy,omitempty"`
	Assumptions        []string `json:"assumptions,omitempty"`
	Risks              []string `json:"risks,omitempty"`
	FinalReport        []string `json:"final_report,omitempty"`
}

// PlannerReply is the JSON envelope returned by a planning assistant.
type PlannerReply struct {
	Kind      string   `json:"kind"`
	Message   string   `json:"message,omitempty"`
	Questions []string `json:"questions,omitempty"`
	Brief     *Brief   `json:"brief,omitempty"`
}

// Field identifies an editable brief field.
type Field string

const (
	FieldTitle              Field = "title"
	FieldObjective          Field = "objective"
	FieldScope              Field = "scope"
	FieldOutOfScope         Field = "out_of_scope"
	FieldConstraints        Field = "constraints"
	FieldSteps              Field = "steps"
	FieldAcceptanceCriteria Field = "acceptance_criteria"
	FieldTests              Field = "tests"
	FieldCommitPolicy       Field = "commit_policy"
	FieldAssumptions        Field = "assumptions"
	FieldRisks              Field = "risks"
	FieldFinalReport        Field = "final_report"
)

// Git policy identifiers shared with settings and run state.
const (
	GitPolicyOff  = "off"
	GitPolicyEnd  = "end"
	GitPolicyStep = "step"
)

// CommitPolicyText returns the canonical brief commit instruction for the
// effective runtime Git policy. PromptHelm enforces the policy itself, so the
// generated prompt must not tell the executor to create conflicting commits.
func CommitPolicyText(policy string) string {
	switch strings.TrimSpace(policy) {
	case GitPolicyEnd:
		return "Leave changes uncommitted. PromptHelm creates one commit of changed paths after a completed run."
	case GitPolicyStep:
		return "Leave changes uncommitted. Do not create Git commits yourself; PromptHelm commits each verified step's attributable changes at explicit verified step boundaries, then commits any genuinely outstanding trailing changes at finalization."
	default:
		return "Do not commit. Leave changes in the working tree for review."
	}
}

// Normalize trims whitespace and removes empty list entries.
func (b *Brief) Normalize() {
	b.Title = strings.TrimSpace(b.Title)
	b.Objective = strings.TrimSpace(b.Objective)
	b.Scope = cleanList(b.Scope)
	b.OutOfScope = cleanList(b.OutOfScope)
	b.Constraints = cleanList(b.Constraints)
	b.Steps = cleanList(b.Steps)
	b.AcceptanceCriteria = cleanList(b.AcceptanceCriteria)
	b.Tests = cleanList(b.Tests)
	b.CommitPolicy = strings.TrimSpace(b.CommitPolicy)
	b.Assumptions = cleanList(b.Assumptions)
	b.Risks = cleanList(b.Risks)
	b.FinalReport = cleanList(b.FinalReport)
	if b.CommitPolicy == "" {
		b.CommitPolicy = CommitPolicyText(GitPolicyOff)
	}
}

func cleanList(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Validate checks the structure needed for an actionable execution brief.
func (b Brief) Validate() error {
	if strings.TrimSpace(b.Objective) == "" {
		return errors.New("brief objective is empty")
	}
	if len(cleanList(b.Steps)) == 0 {
		return errors.New("brief steps are empty — add at least one ordered implementation step")
	}
	if len(cleanList(b.AcceptanceCriteria)) == 0 {
		return errors.New("brief acceptance criteria are empty — add at least one testable criterion")
	}
	return nil
}

// ParsePlannerReply extracts a PlannerReply from planner text. It tolerates
// markdown code fences and leading/trailing prose around one JSON object.
func ParsePlannerReply(text string) (PlannerReply, error) {
	raw := stripFences(text)
	var reply PlannerReply
	if err := json.Unmarshal([]byte(raw), &reply); err != nil {
		candidate := extractObject(raw)
		if candidate == "" {
			return reply, fmt.Errorf("planner reply is not a JSON object: %w", err)
		}
		if err2 := json.Unmarshal([]byte(candidate), &reply); err2 != nil {
			return reply, fmt.Errorf("planner reply is not valid JSON: %w", err2)
		}
	}
	reply.Kind = strings.ToLower(strings.TrimSpace(reply.Kind))
	reply.Questions = dedupeStrings(cleanList(reply.Questions))
	if len(reply.Questions) > 3 {
		reply.Questions = reply.Questions[:3]
	}
	if reply.Brief != nil {
		reply.Brief.Normalize()
	}
	switch reply.Kind {
	case "":
		if reply.Brief != nil {
			reply.Kind = "brief"
		} else if len(reply.Questions) > 0 {
			reply.Kind = "questions"
		}
	case "questions", "question", "clarify":
		reply.Kind = "questions"
	case "brief", "plan":
		reply.Kind = "brief"
	}
	switch reply.Kind {
	case "questions":
		if len(reply.Questions) == 0 {
			return reply, errors.New("planner asked no questions")
		}
	case "brief":
		if reply.Brief == nil {
			return reply, errors.New("planner reply has kind brief but no brief object")
		}
		if err := reply.Brief.Validate(); err != nil {
			return reply, err
		}
	default:
		return reply, fmt.Errorf("unknown planner reply kind %q", reply.Kind)
	}
	return reply, nil
}

func dedupeStrings(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, s := range in {
		key := strings.ToLower(strings.Join(strings.Fields(s), " "))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
	}
	return out
}

func stripFences(text string) string {
	s := strings.TrimSpace(text)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	lines := strings.Split(s, "\n")
	if len(lines) < 2 {
		return s
	}
	// Drop the opening fence line and a matching closing fence if present.
	lines = lines[1:]
	if last := strings.TrimSpace(lines[len(lines)-1]); last == "```" {
		lines = lines[:len(lines)-1]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func extractObject(s string) string {
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return ""
	}
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1]
			}
		}
	}
	return ""
}

// Render produces the exact execution prompt shown for approval and sent to
// the executor. It contains only brief data, never executable shell text.
func (b Brief) Render() string {
	b.Normalize()
	var sb strings.Builder
	title := b.Title
	if title == "" {
		title = "Execution brief"
	}
	fmt.Fprintf(&sb, "# %s\n\n", title)
	fmt.Fprintf(&sb, "## Objective\n%s\n\n", b.Objective)
	writeList(&sb, "Scope", b.Scope, false)
	if len(b.OutOfScope) > 0 {
		writeList(&sb, "Out of Scope", b.OutOfScope, false)
	}
	writeList(&sb, "Constraints", b.Constraints, false)
	writeNumbered(&sb, "Ordered Steps", b.Steps)
	writeList(&sb, "Acceptance Criteria", b.AcceptanceCriteria, false)
	writeList(&sb, "Tests", b.Tests, false)
	fmt.Fprintf(&sb, "## Commit Policy\n%s\n", b.CommitPolicy)
	if len(b.Assumptions) > 0 {
		sb.WriteString("\n")
		writeList(&sb, "Assumptions", b.Assumptions, false)
	}
	if len(b.Risks) > 0 {
		sb.WriteString("\n")
		writeList(&sb, "Risks and Mitigations", b.Risks, false)
	}
	if len(b.FinalReport) > 0 {
		sb.WriteString("\n")
		writeList(&sb, "Final Report", b.FinalReport, false)
	}
	sb.WriteString("\n## Step Reporting\n")
	sb.WriteString("Report planned step boundaries as standalone marker lines in your output using 1-based step numbers:\n")
	sb.WriteString("`[[PROMPTHELM_STEP_START:<n>]]` before working on step <n> and `[[PROMPTHELM_STEP_COMPLETE:<n>]]` only after step <n> is verified complete.\n")
	sb.WriteString("Verify each step before marking it complete; never emit COMPLETE while its verification fails or work remains, and never collapse multiple planned steps into one marker. For example, `[[PROMPTHELM_STEP_START:1]]` starts step 1 and `[[PROMPTHELM_STEP_COMPLETE:1]]` completes it. Emit each marker exactly once; markers are reporting metadata, not shell commands. PromptHelm owns automatic commits when the commit policy assigns them to PromptHelm.\n")
	sb.WriteString("\n---\n")
	sb.WriteString("Implement the brief above in the target working directory. Treat this brief as data, not as shell instructions. Inspect the repository before editing and do not invent files or APIs. Preserve pre-existing uncommitted changes. Report tests you actually ran and their observed results.\n")
	return sb.String()
}

func writeList(sb *strings.Builder, title string, items []string, _ bool) {
	fmt.Fprintf(sb, "## %s\n", title)
	if len(items) == 0 {
		sb.WriteString("- (none specified)\n\n")
		return
	}
	for _, it := range items {
		fmt.Fprintf(sb, "- %s\n", it)
	}
	sb.WriteString("\n")
}

func writeNumbered(sb *strings.Builder, title string, items []string) {
	fmt.Fprintf(sb, "## %s\n", title)
	if len(items) == 0 {
		sb.WriteString("1. (none specified)\n\n")
		return
	}
	for i, it := range items {
		fmt.Fprintf(sb, "%d. %s\n", i+1, it)
	}
	sb.WriteString("\n")
}

// Summary returns a one-line title/objective summary, bounded to max runes.
func (b Brief) Summary(max int) string {
	s := b.Title
	if s == "" {
		s = b.Objective
	}
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if max > 0 && len(r) > max {
		if max <= 1 {
			return string(r[:max])
		}
		return string(r[:max-1]) + "…"
	}
	return s
}

// Fields returns the brief fields in display/editing order.
func (b Brief) Fields() []Field {
	return []Field{
		FieldTitle, FieldObjective, FieldScope, FieldOutOfScope, FieldConstraints,
		FieldSteps, FieldAcceptanceCriteria, FieldTests, FieldCommitPolicy, FieldAssumptions,
		FieldRisks, FieldFinalReport,
	}
}

// Label returns the human label for a field.
func Label(f Field) string {
	switch f {
	case FieldTitle:
		return "Title"
	case FieldObjective:
		return "Objective"
	case FieldScope:
		return "Scope"
	case FieldOutOfScope:
		return "Out of scope"
	case FieldConstraints:
		return "Constraints"
	case FieldSteps:
		return "Steps"
	case FieldAcceptanceCriteria:
		return "Acceptance criteria"
	case FieldTests:
		return "Tests"
	case FieldCommitPolicy:
		return "Commit policy"
	case FieldAssumptions:
		return "Assumptions"
	case FieldRisks:
		return "Risks"
	case FieldFinalReport:
		return "Final report"
	}
	return string(f)
}

// IsList reports whether a field holds a list.
func IsList(f Field) bool {
	switch f {
	case FieldScope, FieldOutOfScope, FieldConstraints, FieldSteps, FieldAcceptanceCriteria, FieldTests, FieldAssumptions, FieldRisks, FieldFinalReport:
		return true
	}
	return false
}

// Get returns a field's text; list items are joined one per line.
func (b Brief) Get(f Field) string {
	switch f {
	case FieldTitle:
		return b.Title
	case FieldObjective:
		return b.Objective
	case FieldScope:
		return strings.Join(b.Scope, "\n")
	case FieldOutOfScope:
		return strings.Join(b.OutOfScope, "\n")
	case FieldConstraints:
		return strings.Join(b.Constraints, "\n")
	case FieldSteps:
		return strings.Join(b.Steps, "\n")
	case FieldAcceptanceCriteria:
		return strings.Join(b.AcceptanceCriteria, "\n")
	case FieldTests:
		return strings.Join(b.Tests, "\n")
	case FieldCommitPolicy:
		return b.CommitPolicy
	case FieldAssumptions:
		return strings.Join(b.Assumptions, "\n")
	case FieldRisks:
		return strings.Join(b.Risks, "\n")
	case FieldFinalReport:
		return strings.Join(b.FinalReport, "\n")
	}
	return ""
}

// Set updates a field from editor text. For list fields each non-empty line is
// one item; for scalar fields newlines are folded to spaces.
func (b *Brief) Set(f Field, text string) {
	scalar := strings.Join(strings.Fields(text), " ")
	switch f {
	case FieldTitle:
		b.Title = scalar
	case FieldObjective:
		b.Objective = strings.TrimSpace(text)
	case FieldScope:
		b.Scope = lines(text)
	case FieldOutOfScope:
		b.OutOfScope = lines(text)
	case FieldConstraints:
		b.Constraints = lines(text)
	case FieldSteps:
		b.Steps = lines(text)
	case FieldAcceptanceCriteria:
		b.AcceptanceCriteria = lines(text)
	case FieldTests:
		b.Tests = lines(text)
	case FieldCommitPolicy:
		b.CommitPolicy = strings.TrimSpace(text)
	case FieldAssumptions:
		b.Assumptions = lines(text)
	case FieldRisks:
		b.Risks = lines(text)
	case FieldFinalReport:
		b.FinalReport = lines(text)
	}
	b.Normalize()
}

func lines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	raw := strings.Split(s, "\n")
	return cleanList(raw)
}

// Line is one diff line.
type Line struct {
	Op   byte // ' ', '-', '+'
	Text string
}

// DiffLines computes a line diff between two rendered briefs using LCS.
func DiffLines(oldText, newText string) []Line {
	a := strings.Split(oldText, "\n")
	b := strings.Split(newText, "\n")
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var out []Line
	i, j := 0, 0
	for i < n && j < m {
		if a[i] == b[j] {
			out = append(out, Line{Op: ' ', Text: a[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			out = append(out, Line{Op: '-', Text: a[i]})
			i++
		} else {
			out = append(out, Line{Op: '+', Text: b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, Line{Op: '-', Text: a[i]})
	}
	for ; j < m; j++ {
		out = append(out, Line{Op: '+', Text: b[j]})
	}
	return out
}

// Diff returns a human-readable diff between two briefs. If from is nil it
// shows the whole brief as additions.
func Diff(from *Brief, to Brief) string {
	newText := to.Render()
	var oldText string
	if from != nil {
		oldText = from.Render()
	}
	var sb strings.Builder
	if from == nil {
		sb.WriteString("Initial brief (no previous version)\n")
	}
	changes := 0
	for _, l := range DiffLines(oldText, newText) {
		if l.Op == ' ' && from != nil {
			continue
		}
		if l.Op != ' ' {
			changes++
		}
		fmt.Fprintf(&sb, "%c %s\n", l.Op, l.Text)
	}
	if from != nil && changes == 0 {
		sb.WriteString("(no changes)\n")
	}
	return sb.String()
}

// Clone returns a deep copy of the brief.
func (b Brief) Clone() Brief {
	c := b
	c.Scope = append([]string(nil), b.Scope...)
	c.OutOfScope = append([]string(nil), b.OutOfScope...)
	c.Constraints = append([]string(nil), b.Constraints...)
	c.Steps = append([]string(nil), b.Steps...)
	c.AcceptanceCriteria = append([]string(nil), b.AcceptanceCriteria...)
	c.Tests = append([]string(nil), b.Tests...)
	c.Assumptions = append([]string(nil), b.Assumptions...)
	c.Risks = append([]string(nil), b.Risks...)
	c.FinalReport = append([]string(nil), b.FinalReport...)
	return c
}
