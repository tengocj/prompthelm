package planner

import (
	"strings"
	"testing"
)

func BenchmarkBuildPromptMedium(b *testing.B) {
	req := Request{
		Task: "Refactor the calculator arithmetic helpers to return errors on divide by zero and update callers.",
		Context: []ContextFile{
			{Path: "README.md", Size: 4000, Content: []byte(strings.Repeat("readme line\n", 300))},
			{Path: "internal/calc/calc.go", Size: 2000, Content: []byte(strings.Repeat("func Add(a,b int) int { return a+b }\n", 80))},
			{Path: "internal/calc/calc_test.go", Size: 2000, Content: []byte(strings.Repeat("func TestAdd(t *testing.T) {}\n", 80))},
		},
		Transcript: []Turn{{Role: "user", Text: "Refactor the calculator arithmetic helpers to return errors on divide by zero and update callers."}},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = BuildPrompt(req)
	}
}
