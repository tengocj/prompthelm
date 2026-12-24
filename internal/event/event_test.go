package event

import "testing"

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
