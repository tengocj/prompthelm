package planner

import (
	"strings"
	"testing"
)

func TestBuildPromptRequiresExplicitVerifiedSubtasks(t *testing.T) {
	prompt := BuildPrompt(Request{Task: "Add twenty small features", GitPolicy: "step"})
	for _, want := range []string{
		"one explicit ordered step for every independently actionable subtask",
		"Do not collapse distinct subtasks",
		"concrete action-oriented label describing the actual work",
		"clear completion and verification boundary",
		"Scale the plan proportionally to task size",
		"Keep replanning bounded to parts affected by the latest evidence or correction",
		"do not instruct the executor to create conflicting commits",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("planner prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestBuildPromptIncludesUntrustedProjectProfileBeforeRevision(t *testing.T) {
	profile := "## Discovered project profile\n\n- Languages observed: Go\n"
	prompt := BuildPrompt(Request{
		Task:           "Add a helper",
		GitPolicy:      "off",
		ProjectProfile: profile,
		Revision:       true,
	})
	profileAt := strings.Index(prompt, "## Discovered project profile")
	revisionAt := strings.Index(prompt, "## Revision mode")
	if profileAt < 0 {
		t.Fatalf("profile block missing:\n%s", prompt)
	}
	if revisionAt < 0 || profileAt > revisionAt {
		t.Fatalf("profile should precede revision mode (profile=%d revision=%d)", profileAt, revisionAt)
	}
	if !strings.Contains(prompt, "- Languages observed: Go") {
		t.Fatalf("profile content altered:\n%s", prompt)
	}

	without := BuildPrompt(Request{Task: "Add a helper", GitPolicy: "off"})
	if strings.Contains(without, "## Discovered project profile") {
		t.Fatalf("empty profile leaked into prompt:\n%s", without)
	}
}
