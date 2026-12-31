package state

import (
	"fmt"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/event"
)

func BenchmarkAppendEvents(b *testing.B) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < b.N; i++ {
		r := NewRun("run-bench", base)
		for n := 0; n < 10000; n++ {
			r.Append(event.Event{
				ID: fmt.Sprintf("e-%d", n), Time: base.Add(time.Duration(n) * time.Millisecond),
				Type: event.ToolCompleted, AgentID: "executor:main", Name: "bash",
				Text: fmt.Sprintf("bash · go test ./pkg/%d → PASS", n%17),
			}, 2000)
		}
	}
}

func BenchmarkBuildSummaryLargeRun(b *testing.B) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r := NewRun("run-summary", base)
	r.RootAgentID = "executor:main"
	for n := 0; n < 2000; n++ {
		r.Append(event.Event{
			ID: fmt.Sprintf("e-%d", n), Time: base.Add(time.Duration(n) * time.Second),
			Type: event.ToolCompleted, AgentID: "executor:main", Text: "bash · go test ./... → PASS",
		}, 200000)
	}
	for n := 1; n <= 120; n++ {
		r.Steps = append(r.Steps, StepBoundary{Index: n, Label: fmt.Sprintf("step %d", n), Status: "completed", Explicit: true})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = r.BuildSummary(base.Add(time.Hour))
	}
}
