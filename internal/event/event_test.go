package event

import (
	"testing"
	"time"
)

func TestDedupKeyExplicitAndHash(t *testing.T) {
	a := Event{ID: "e1", Type: Text, Text: "one"}
	b := Event{ID: "e1", Type: Text, Text: "different"}
	if a.DedupKey() != b.DedupKey() {
		t.Fatal("explicit ID should dedupe")
	}
	c := Event{Type: Text, AgentID: "a", Text: "hello"}
	d := Event{Type: Text, AgentID: "a", Text: "hello"}
	e := Event{Type: Text, AgentID: "a", Text: "other"}
	if c.DedupKey() != d.DedupKey() || c.DedupKey() == e.DedupKey() {
		t.Fatal("hash dedupe mismatch")
	}
	if Hash("a", "b") == Hash("a", "c") || len(Hash("x")) != 20 {
		t.Fatal("hash not stable/short")
	}
}

func TestUsageMergeKnownAndTotal(t *testing.T) {
	var u Usage
	if u.Known() || u.TokenTotal() != nil {
		t.Fatal("empty usage should be unknown")
	}
	u.Merge(Usage{InputTokens: Int64(10), OutputTokens: Int64(5), CostUSD: Float64(0.25), Source: "a"})
	u.Merge(Usage{InputTokens: Int64(2), CostUSD: Float64(0.5), Source: "b"})
	if !u.Known() || !u.HasTokens() || !u.TokensKnown() {
		t.Fatal("expected known usage")
	}
	if *u.InputTokens != 12 || *u.OutputTokens != 5 {
		t.Fatalf("tokens merged wrong: %+v", u)
	}
	if *u.CostUSD != 0.75 {
		t.Fatalf("cost=%v", *u.CostUSD)
	}
	if got := *u.TokenTotal(); got != 17 {
		t.Fatalf("total=%d", got)
	}
	if u.Source != "a, b" {
		t.Fatalf("source=%q", u.Source)
	}
	if TokenTotal := (Usage{TotalTokens: Int64(99)}).TokenTotal(); TokenTotal == nil || *TokenTotal != 99 {
		t.Fatal("explicit total not used")
	}
	var nilP *int64
	var nilF *float64
	AddInt64(&nilP, 1)
	AddFloat64(&nilF, 1.0)
	if nilP == nil || *nilP != 1 || nilF == nil || *nilF != 1.0 {
		t.Fatal("add helpers failed")
	}
	AddInt64(nil, 1)
	AddFloat64(nil, 1.0)
}

func TestDedupKeyDistinguishesPayloadTimeAndUsage(t *testing.T) {
	if (Event{ID: " e1 "}).DedupKey() != (Event{ID: "e1"}).DedupKey() {
		t.Fatal("explicit IDs should be trimmed before dedupe")
	}
	// Map insertion order must not change the key.
	a := Event{Type: Text, AgentID: "a", Text: "same", Data: map[string]any{"x": 1, "y": "two"}}
	b := Event{Type: Text, AgentID: "a", Text: "same", Data: map[string]any{"y": "two", "x": 1}}
	if a.DedupKey() != b.DedupKey() {
		t.Fatal("data map ordering changed dedup key")
	}
	base := Event{Type: Text, AgentID: "a", Text: "same"}
	variants := []Event{
		{Type: Text, AgentID: "a", Text: "same", Data: map[string]any{"detail": "one"}},
		{Type: Text, AgentID: "a", Text: "same", Usage: &Usage{InputTokens: Int64(1)}},
		{Type: Text, AgentID: "a", Text: "same", Reported: true},
		{Type: Text, AgentID: "a", Text: "same", Verified: true},
	}
	seen := map[string]bool{base.DedupKey(): true}
	for i, v := range variants {
		key := v.DedupKey()
		if key == base.DedupKey() || seen[key] {
			t.Fatalf("variant %d collapsed into another key: %s", i, key)
		}
		seen[key] = true
	}
	// Time is part of the key: same visible text at different observed times
	// are distinct observations.
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	t1 := Event{Type: Text, AgentID: "a", Text: "same", Time: now}
	t2 := Event{Type: Text, AgentID: "a", Text: "same", Time: now.Add(time.Second)}
	if t1.DedupKey() == t2.DedupKey() {
		t.Fatal("distinct timestamps collapsed")
	}
	if t1.DedupKey() != (Event{Type: Text, AgentID: "a", Text: "same", Time: now.In(time.FixedZone("x", 3600))}).DedupKey() {
		t.Fatal("same instant in another zone should dedupe")
	}
}

func TestUsageMergeSourceExactSegments(t *testing.T) {
	var u Usage
	u.Merge(Usage{InputTokens: Int64(1), Source: "provider"})
	u.Merge(Usage{InputTokens: Int64(1), Source: "provider-v2"})
	u.Merge(Usage{InputTokens: Int64(1), Source: "provider"})
	if u.Source != "provider, provider-v2" {
		t.Fatalf("source merge wrong: %q", u.Source)
	}
	if u.InputTokens == nil || *u.InputTokens != 3 {
		t.Fatalf("tokens wrong: %+v", u.InputTokens)
	}
}
