package brief

import (
	"strings"
	"testing"
)

func TestParsePlannerReplyFencedAndProse(t *testing.T) {
	text := "Here is the plan:\n```json\n{\"kind\":\"brief\",\"brief\":{\"objective\":\"  Add tests  \",\"scope\":[\" a \", \"\"]}}\n```\nthanks"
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
	for _, want := range []string{"# T", "## Objective", "## Scope", "1. a", "## Commit Policy", "data, not as shell instructions"} {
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
