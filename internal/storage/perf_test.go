package storage

import (
	"fmt"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/state"
)

func benchRun(events int) *state.Run {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r := state.NewRun("run-bench", base)
	r.Workspace = "/tmp/workspace"
	r.RootAgentID = "executor:main"
	for n := 0; n < events; n++ {
		r.Append(event.Event{
			ID: fmt.Sprintf("e-%d", n), Time: base.Add(time.Duration(n) * time.Second),
			Type: event.ToolCompleted, AgentID: "executor:main", Name: "bash",
			Text: fmt.Sprintf("bash · go test ./pkg/%d → PASS", n%17),
		}, 0)
	}
	for n := 1; n <= 120; n++ {
		r.Steps = append(r.Steps, state.StepBoundary{Index: n, Label: fmt.Sprintf("step %d", n), Status: "completed"})
	}
	return r
}

func BenchmarkSaveRun1200Events(b *testing.B) {
	s := NewStore(b.TempDir())
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		r := benchRun(1200)
		b.StartTimer()
		if err := s.SaveRun(r, 2000, nil); err != nil {
			b.Fatal(err)
		}
	}
}
