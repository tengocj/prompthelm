package event

import "testing"

func TestUsageLedgerIncrementalCumulativeDuplicate(t *testing.T) {
	l := NewUsageLedger()
	incremental := func(n int64, key string) Event {
		return Event{AgentID: "root", Type: TypeUsage, Usage: &Usage{InputTokens: Int64(n), OutputTokens: Int64(1), Source: "p", Key: key}}
	}
	total := func() int64 {
		u := l.TotalUsage()
		if u.TokenTotal() == nil {
			return 0
		}
		return *u.TokenTotal()
	}
	if _, ok := l.Observe(incremental(5, "k1")); !ok || total() != 6 {
		t.Fatalf("first incremental total=%d", total())
	}
	if _, ok := l.Observe(incremental(5, "k1")); ok || total() != 6 {
		t.Fatalf("duplicate key double counted: total=%d", total())
	}
	if _, ok := l.Observe(incremental(7, "k2")); !ok || total() != 14 {
		t.Fatalf("second incremental total=%d", total())
	}

	// Cumulative snapshots: 10 then 15 then duplicate 15 must total 15.
	c := NewUsageLedger()
	cum := func(n int64, key string) Event {
		return Event{AgentID: "root", Type: StepCompleted, Usage: &Usage{InputTokens: Int64(n), Reporting: "cumulative", Source: "p", Key: key}}
	}
	c.Observe(cum(10, "s1"))
	c.Observe(cum(15, "s2"))
	c.Observe(cum(15, "s3"))
	c.Observe(cum(15, "s2"))
	got := c.TotalUsage()
	if got.InputTokens == nil || *got.InputTokens != 15 {
		t.Fatalf("cumulative total = %+v", got)
	}
}

func TestUsageLedgerParentSubagentOverlap(t *testing.T) {
	l := NewUsageLedger()
	// Parent aggregate (100) includes child (40), reported in either order.
	parent := Event{AgentID: "root", Type: TypeUsage, Usage: &Usage{InputTokens: Int64(100), Reporting: "cumulative", IncludesChildren: true, Source: "p", Key: "p1"}}
	child := Event{AgentID: "child:1", ParentID: "root", Type: TypeUsage, Usage: &Usage{InputTokens: Int64(40), Reporting: "cumulative", Source: "p", Key: "c1"}}
	// Child first, then parent: total must be 100 not 140.
	l.Observe(child)
	l.Observe(parent)
	if got := l.TotalUsage(); got.InputTokens == nil || *got.InputTokens != 100 {
		t.Fatalf("parent-includes-child double counted: %+v", got)
	}
	// Parent updated to 120 after another 20 child tokens: total 120.
	parent2 := parent
	parent2.Usage = &Usage{InputTokens: Int64(120), Reporting: "cumulative", IncludesChildren: true, Source: "p", Key: "p2"}
	child2 := child
	child2.Usage = &Usage{InputTokens: Int64(50), Reporting: "cumulative", Source: "p", Key: "c2"}
	l.Observe(child2)
	l.Observe(parent2)
	if got := l.TotalUsage(); got.InputTokens == nil || *got.InputTokens != 120 {
		t.Fatalf("updated parent aggregate wrong: %+v", got)
	}

	// Parent and child are separate (parent does NOT include children): sum.
	sep := NewUsageLedger()
	sep.Observe(Event{AgentID: "root", Type: TypeUsage, Usage: &Usage{InputTokens: Int64(100), Source: "p"}})
	sep.Observe(Event{AgentID: "child:2", ParentID: "root", Type: TypeUsage, Usage: &Usage{InputTokens: Int64(40), Source: "p"}})
	if got := sep.TotalUsage(); got.InputTokens == nil || *got.InputTokens != 140 {
		t.Fatalf("separate parent+child total wrong: %+v", got)
	}

	// Unknown cost stays unknown; supplied cost deduplicates with snapshots.
	cost := NewUsageLedger()
	cost.Observe(Event{AgentID: "root", Type: TypeUsage, Usage: &Usage{CostUSD: Float64(0.5), Reporting: "cumulative", Key: "a"}})
	cost.Observe(Event{AgentID: "root", Type: TypeUsage, Usage: &Usage{CostUSD: Float64(0.5), Reporting: "cumulative", Key: "b"}})
	if got := cost.TotalUsage(); got.CostUSD == nil || *got.CostUSD != 0.5 {
		t.Fatalf("cumulative cost wrong: %+v", got)
	}
}
