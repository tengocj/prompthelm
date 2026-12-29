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
		"do not instruct the executor to create conflicting commits",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("planner prompt missing %q:\n%s", want, prompt)
		}
	}
}
