package state

import (
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/event"
)

func TestAppendNormalizesCumulativeDuplicateAndParentUsage(t *testing.T) {
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	r := NewRun("run-usage", now)
	parent := func(id string, n int64, key string) event.Event {
		return event.Event{ID: id, Time: now.Add(time.Second), Type: event.TypeUsage, AgentID: "root",
			Usage: &event.Usage{InputTokens: event.Int64(n), Reporting: "cumulative", IncludesChildren: true, Source: "p", Key: key}}
	}
	child := func(id string, n int64, key string) event.Event {
		return event.Event{ID: id, Time: now.Add(time.Second), Type: event.TypeUsage, AgentID: "child:1", ParentID: "root",
			Usage: &event.Usage{InputTokens: event.Int64(n), Reporting: "cumulative", Source: "p", Key: key}}
	}
	r.Append(child("c1", 40, "c1"), 100)
	r.Append(parent("p1", 100, "p1"), 100)
	r.Append(parent("p1-dup", 100, "p1"), 100) // duplicate snapshot key
	if r.Usage.InputTokens == nil || *r.Usage.InputTokens != 100 {
		t.Fatalf("parent/child usage inflated: %+v", r.Usage)
	}
	// Persist/reload rebuilds the ledger without double counting and continues
	// to normalize later cumulative updates.
	r.PrepareLoaded()
	if r.Usage.InputTokens == nil || *r.Usage.InputTokens != 100 {
		t.Fatalf("loaded usage wrong: %+v", r.Usage)
	}
	r.Append(child("c2", 55, "c2"), 100)
	r.Append(parent("p2", 115, "p2"), 100)
	if r.Usage.InputTokens == nil || *r.Usage.InputTokens != 115 {
		t.Fatalf("updated parent usage wrong: %+v", r.Usage)
	}
}
