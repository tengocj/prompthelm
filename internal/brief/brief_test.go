package brief

import (
	"strings"
	"testing"
)

func TestParsePlannerReplyFencedAndProse(t *testing.T) {
	text := "Here is the plan:\n```json\n{\"kind\":\"brief\",\"brief\":{\"objective\":\"  Add tests  \",\"scope\":[\" a \", \"\"],\"steps\":[\"Write test\"],\"acceptance_criteria\":[\"Test passes\"]}}\n```\nthanks"
	r, err := ParsePlannerReply(text)
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != "brief" || r.Brief == nil || r.Brief.Objective != "Add tests" {
		t.Fatalf("unexpected reply: %+v", r)
	}
	if len(r.Brief.Scope) != 1 || r.Brief.Scope[0] != "a" {
		t.Fatalf("scope not normalized: %v", r.Brief.Scope)
	}
	if r.Brief.CommitPolicy == "" {
		t.Fatal("default commit policy missing")
	}
}

func TestParsePlannerReplyInfersKindAndRejectsBad(t *testing.T) {
	r, err := ParsePlannerReply(`{"questions":["why?"]}`)
	if err != nil || r.Kind != "questions" {
		t.Fatalf("questions inference: %+v %v", r, err)
	}
	if _, err := ParsePlannerReply(`{"kind":"questions"}`); err == nil {
		t.Fatal("expected error for empty questions")
	}
	if _, err := ParsePlannerReply(`{"kind":"brief","brief":{"objective":" "}}`); err == nil {
		t.Fatal("expected error for empty objective")
	}
	if _, err := ParsePlannerReply("not json"); err == nil {
		t.Fatal("expected error for non JSON")
	}
}

func TestBriefFieldsSetGetNormalize(t *testing.T) {
	b := &Brief{Objective: "obj", Scope: []string{"x"}}
	fields := b.Fields()
	if len(fields) < 8 || fields[1] != FieldObjective {
		t.Fatalf("unexpected fields: %v", fields)
	}
	b.Set(FieldSteps, "one\ntwo\n\nthree")
	if len(b.Steps) != 3 || b.Steps[2] != "three" {
		t.Fatalf("steps: %v", b.Steps)
	}
	if got := b.Get(FieldSteps); got != "one\ntwo\nthree" {
		t.Fatalf("get steps: %q", got)
	}
	b.Set(FieldObjective, "  changed  ")
	if b.Objective != "changed" {
		t.Fatalf("objective=%q", b.Objective)
	}
	cp := b.Clone()
	cp.Scope[0] = "mutated"
	if b.Scope[0] != "x" {
		t.Fatal("clone aliases slices")
	}
	if err := (&Brief{Objective: ""}).Validate(); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestBriefRenderDiffAndSummary(t *testing.T) {
	b := &Brief{Title: "T", Objective: "Objective", Scope: []string{"s"}, Steps: []string{"a", "b"}, Tests: []string{"go test"}}
	b.Normalize()
	out := b.Render()
	for _, want := range []string{"# T", "## Objective", "## Scope", "1. a", "## Commit Policy", "## Step Reporting", "[[PROMPTHELM_STEP_START:<n>]]", "[[PROMPTHELM_STEP_COMPLETE:<n>]]", "only after step <n> is verified complete", "never collapse multiple planned steps into one marker", "PromptHelm owns automatic commits", "data, not as shell instructions"} {
		if !strings.Contains(out, want) {
			t.Errorf("render missing %q:\n%s", want, out)
		}
	}
	prev := b.Clone()
	b.Objective = "New objective"
	diff := Diff(&prev, *b)
	if !strings.Contains(diff, "- Objective") || !strings.Contains(diff, "+ New objective") {
		t.Fatalf("unexpected diff:\n%s", diff)
	}
	if s := b.Summary(10); len([]rune(s)) > 11 {
		t.Fatalf("summary too long: %q", s)
	}
	if Diff(nil, *b) == "" {
		t.Fatal("expected initial diff")
	}
}

func TestPlannerReplyCapsAndDedupesQuestions(t *testing.T) {
	r, err := ParsePlannerReply(`{"kind":"questions","questions":["Why?","why?","  ","How?","When?","Which?","Who?"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Questions) != 3 {
		t.Fatalf("questions = %v, want capped at 3", r.Questions)
	}
	if r.Questions[0] != "Why?" || r.Questions[1] != "How?" || r.Questions[2] != "When?" {
		t.Fatalf("questions = %v", r.Questions)
	}
}

func TestBriefValidateRequiresActionableStructure(t *testing.T) {
	cases := []struct {
		name string
		b    Brief
		want string
	}{
		{"empty objective", Brief{Steps: []string{"s"}, AcceptanceCriteria: []string{"a"}}, "objective"},
		{"empty steps", Brief{Objective: "o", AcceptanceCriteria: []string{"a"}}, "steps"},
		{"empty acceptance", Brief{Objective: "o", Steps: []string{"s"}}, "acceptance"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.b.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() = %v, want containing %q", err, tc.want)
			}
		})
	}
	if err := (Brief{Objective: "o", Steps: []string{"s"}, AcceptanceCriteria: []string{"a"}}).Validate(); err != nil {
		t.Fatalf("valid brief rejected: %v", err)
	}
}

func TestBriefRisksAndFinalReportRoundTrip(t *testing.T) {
	in := Brief{
		Title: "T", Objective: "O", Steps: []string{"S"}, AcceptanceCriteria: []string{"A"},
		Risks: []string{"Risk: X"}, FinalReport: []string{"Report changes"},
	}
	in.Normalize()
	if !strings.Contains(in.Render(), "## Risks and Mitigations") || !strings.Contains(in.Render(), "## Final Report") {
		t.Fatalf("render missing new sections:\n%s", in.Render())
	}
	for _, f := range []Field{FieldRisks, FieldFinalReport} {
		out := in.Clone()
		out.Set(f, in.Get(f))
		if out.Get(f) != in.Get(f) {
			t.Errorf("field %s lost on round trip: %q vs %q", f, out.Get(f), in.Get(f))
		}
	}
	found := false
	for _, f := range in.Fields() {
		if f == FieldRisks || f == FieldFinalReport {
			found = true
		}
	}
	if !found {
		t.Fatal("Fields() missing risks/final_report")
	}
}

func TestCommitPolicyText(t *testing.T) {
	if got := CommitPolicyText("off"); !strings.Contains(got, "Do not commit") {
		t.Errorf("off policy = %q", got)
	}
	if got := CommitPolicyText("end"); !strings.Contains(got, "after a completed run") {
		t.Errorf("end policy = %q", got)
	}
	if got := CommitPolicyText("step"); !strings.Contains(got, "verified step boundaries") {
		t.Errorf("step policy = %q", got)
	}
	if got := CommitPolicyText("step"); !strings.Contains(got, "Do not create Git commits yourself") || !strings.Contains(got, "PromptHelm") {
		t.Errorf("step policy should keep commit ownership with PromptHelm = %q", got)
	}
}
