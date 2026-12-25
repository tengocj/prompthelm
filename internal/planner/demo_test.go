package planner

import (
	"context"
	"strings"
	"testing"
)

func TestDemoClarifiesThenProducesActionableContextAwareBrief(t *testing.T) {
	d := NewDemo()
	base := Request{
		Task: "Add safe divide to the calculator",
		Context: []ContextFile{
			{Path: "calc/divide.go", Size: 120},
		},
	}
	first, err := d.Plan(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	if first.Reply.Kind != "questions" || len(first.Reply.Questions) == 0 || len(first.Reply.Questions) > 3 {
		t.Fatalf("first turn = %+v", first.Reply)
	}
	base.Transcript = []Turn{
		{Role: "user", Text: base.Task},
		{Role: "planner", Text: strings.Join(first.Reply.Questions, " ")},
		{Role: "user", Text: "Return zero for division by zero instead of panicking; test with table tests."},
	}
	second, err := d.Plan(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	b := second.Reply.Brief
	if second.Reply.Kind != "brief" || b == nil {
		t.Fatalf("second turn = %+v", second.Reply)
	}
	if b.Title == "" || b.Objective != base.Task {
		t.Fatalf("objective not preserved: %+v", b)
	}
	for name, list := range map[string][]string{
		"scope": b.Scope, "out of scope": b.OutOfScope, "constraints": b.Constraints,
		"steps": b.Steps, "acceptance": b.AcceptanceCriteria, "tests": b.Tests,
		"assumptions": b.Assumptions, "expected report": b.FinalReport,
	} {
		if len(list) == 0 {
			t.Errorf("brief missing %s", name)
		}
	}
	joined := b.Render()
	for _, want := range []string{
		"calc/divide.go",
		"Return zero for division by zero",
		"table tests",
		"Final Report",
		"Report tests actually run",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("brief missing %q:\n%s", want, joined)
		}
	}
}

func TestDemoRevisionPreservesCorrectionsAndAppliesLatest(t *testing.T) {
	d := NewDemo()
	base := Request{
		Task: "Add safe divide to the calculator",
		Transcript: []Turn{
			{Role: "user", Text: "Add safe divide to the calculator"},
			{Role: "planner", Text: "What edge case?"},
			{Role: "user", Text: "Return zero for division by zero"},
		},
	}
	first, err := d.Plan(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	prev := first.Reply.Brief
	if prev == nil {
		t.Fatal("no demo brief")
	}
	rev, err := d.Plan(context.Background(), Request{
		Task:     "Instead, return an error for division by zero and add a test",
		Revision: true, PreviousBrief: prev, GitPolicy: "off",
	})
	if err != nil {
		t.Fatal(err)
	}
	got := rev.Reply.Brief
	if got == nil {
		t.Fatal("no revised brief")
	}
	joined := strings.Join(got.Constraints, "\n")
	if !strings.Contains(joined, "Correction: Instead, return an error") {
		t.Fatalf("revision correction missing: %s", joined)
	}
	if !strings.Contains(joined, "Return zero for division by zero") {
		t.Fatalf("original clarification lost: %s", joined)
	}
	if !strings.Contains(strings.Join(got.Tests, "\n"), "Validate revision") {
		t.Fatalf("revision tests not updated: %v", got.Tests)
	}
	// A later revision replaces the previous Revision note rather than piling
	// up boilerplate, while still keeping corrections.
	rev2, err := d.Plan(context.Background(), Request{
		Task: "Also handle negative numbers", Revision: true, PreviousBrief: got, GitPolicy: "off",
	})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, c := range rev2.Reply.Brief.Constraints {
		if strings.HasPrefix(c, "Revision: ") {
			count++
		}
	}
	if count > 1 {
		t.Fatalf("revision notes accumulated: %v", rev2.Reply.Brief.Constraints)
	}
}
