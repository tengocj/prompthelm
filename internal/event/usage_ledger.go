package event

import (
	"sort"
	"strings"
)

// UsageLedger normalizes incremental, cumulative, duplicate, and
// parent/subagent usage reports into a single non-inflated total. Callers feed
// every event in observed order and merge only the returned delta.
type UsageLedger struct {
	raw            map[string]Usage
	lastCumulative map[string]Usage
	includesKids   map[string]bool
	parent         map[string]string
	seenKeys       map[string]bool
	total          Usage
}

// NewUsageLedger creates an empty ledger.
func NewUsageLedger() *UsageLedger {
	return &UsageLedger{
		raw:            map[string]Usage{},
		lastCumulative: map[string]Usage{},
		includesKids:   map[string]bool{},
		parent:         map[string]string{},
		seenKeys:       map[string]bool{},
	}
}

func usageScope(e Event) string {
	if e.Usage != nil && strings.TrimSpace(e.Usage.Scope) != "" {
		return strings.TrimSpace(e.Usage.Scope)
	}
	if id := strings.TrimSpace(e.AgentID); id != "" {
		return id
	}
	return "root"
}

// Observe registers one event and returns the positive usage delta to add to
// the run total. It returns ok=false when the event carried no usage or added
// nothing (duplicate snapshot or child already covered by parent aggregate).
func (l *UsageLedger) Observe(e Event) (Usage, bool) {
	if l == nil {
		return Usage{}, false
	}
	if strings.TrimSpace(e.AgentID) != "" && strings.TrimSpace(e.ParentID) != "" && e.AgentID != e.ParentID {
		l.parent[e.AgentID] = e.ParentID
	}
	if e.Usage == nil || !e.Usage.Known() {
		return Usage{}, false
	}
	u := *e.Usage
	scope := usageScope(e)
	if key := strings.TrimSpace(u.Key); key != "" {
		dk := scope + "\x00" + key
		if l.seenKeys[dk] {
			return Usage{}, false
		}
		l.seenKeys[dk] = true
	}
	mode := strings.ToLower(strings.TrimSpace(u.Reporting))
	if mode == "" {
		if e.Data != nil {
			if m, ok := e.Data["usage_mode"].(string); ok {
				mode = strings.ToLower(strings.TrimSpace(m))
			}
		}
	}
	if u.IncludesChildren {
		l.includesKids[scope] = true
	}
	switch mode {
	case "cumulative", "snapshot", "total":
		prev := l.lastCumulative[scope]
		// A cumulative snapshot is authoritative for the scope. If a field is
		// omitted in a later snapshot preserve the prior value rather than
		// treating absence as zero.
		merged := mergeSnapshot(prev, u)
		l.lastCumulative[scope] = merged
		l.raw[scope] = merged
	case "incremental", "delta", "":
		if existing, ok := l.raw[scope]; ok {
			existing.Merge(u)
			// Preserve cumulative marker state if any snapshot was used.
			existing.IncludesChildren = existing.IncludesChildren || u.IncludesChildren
			existing.Reporting = ""
			existing.Key = ""
			existing.Scope = ""
			l.raw[scope] = existing
		} else {
			c := u
			c.Reporting = ""
			c.Key = ""
			c.Scope = ""
			l.raw[scope] = c
		}
	default:
		// Unknown reporting mode: treat as incremental rather than guessing
		// cumulative, which could undercount.
		if existing, ok := l.raw[scope]; ok {
			existing.Merge(u)
			existing.IncludesChildren = existing.IncludesChildren || u.IncludesChildren
			existing.Reporting = ""
			existing.Key = ""
			existing.Scope = ""
			l.raw[scope] = existing
		} else {
			c := u
			c.Reporting = ""
			c.Key = ""
			c.Scope = ""
			l.raw[scope] = c
		}
	}
	newTotal := l.recompute()
	delta := usageDelta(l.total, newTotal)
	l.total = newTotal
	if !delta.Known() {
		// Preserve source attribution when totals did not change but source is
		// new (e.g. first usage event with source only) is not needed.
		return Usage{}, false
	}
	return delta, true
}

// Total returns the normalized cumulative usage across all observed scopes.
func (l *UsageLedger) TotalUsage() Usage {
	if l == nil {
		return Usage{}
	}
	return l.total
}

func (l *UsageLedger) recompute() Usage {
	scopes := make([]string, 0, len(l.raw))
	for s := range l.raw {
		scopes = append(scopes, s)
	}
	sort.Strings(scopes)
	effective := map[string]Usage{}
	var calc func(scope string, visiting map[string]bool) Usage
	calc = func(scope string, visiting map[string]bool) Usage {
		if u, ok := effective[scope]; ok {
			return u
		}
		if visiting[scope] {
			return Usage{}
		}
		visiting[scope] = true
		u := l.raw[scope]
		if l.includesKids[scope] {
			var childSum Usage
			for _, child := range scopes {
				if l.parent[child] != scope {
					continue
				}
				if _, ok := l.raw[child]; !ok {
					continue
				}
				cu := calc(child, visiting)
				childSum.Merge(cu)
			}
			u = subtractUsage(u, childSum)
		}
		delete(visiting, scope)
		effective[scope] = u
		return u
	}
	var total Usage
	for _, scope := range scopes {
		total.Merge(calc(scope, map[string]bool{}))
	}
	return total
}

func mergeSnapshot(prev, next Usage) Usage {
	out := prev
	if next.InputTokens != nil {
		out.InputTokens = copyInt(next.InputTokens)
	}
	if next.OutputTokens != nil {
		out.OutputTokens = copyInt(next.OutputTokens)
	}
	if next.ReasoningTokens != nil {
		out.ReasoningTokens = copyInt(next.ReasoningTokens)
	}
	if next.CacheReadTokens != nil {
		out.CacheReadTokens = copyInt(next.CacheReadTokens)
	}
	if next.CacheWriteTokens != nil {
		out.CacheWriteTokens = copyInt(next.CacheWriteTokens)
	}
	if next.TotalTokens != nil {
		out.TotalTokens = copyInt(next.TotalTokens)
	}
	if next.CostUSD != nil {
		out.CostUSD = copyFloat(next.CostUSD)
	}
	if next.Source != "" {
		out.Source = next.Source
	}
	out.IncludesChildren = out.IncludesChildren || next.IncludesChildren
	out.Reporting = ""
	out.Key = ""
	out.Scope = ""
	return out
}

func copyInt(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func copyFloat(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func usageDelta(prev, next Usage) Usage {
	var d Usage
	d.InputTokens = intDelta(prev.InputTokens, next.InputTokens)
	d.OutputTokens = intDelta(prev.OutputTokens, next.OutputTokens)
	d.ReasoningTokens = intDelta(prev.ReasoningTokens, next.ReasoningTokens)
	d.CacheReadTokens = intDelta(prev.CacheReadTokens, next.CacheReadTokens)
	d.CacheWriteTokens = intDelta(prev.CacheWriteTokens, next.CacheWriteTokens)
	d.TotalTokens = intDelta(prev.TotalTokens, next.TotalTokens)
	if next.CostUSD != nil {
		var old float64
		if prev.CostUSD != nil {
			old = *prev.CostUSD
		}
		if diff := *next.CostUSD - old; diff > 0 {
			d.CostUSD = &diff
		}
	}
	if next.Source != "" && next.Source != prev.Source {
		d.Source = next.Source
	}
	return d
}

func intDelta(prev, next *int64) *int64 {
	if next == nil {
		return nil
	}
	var old int64
	if prev != nil {
		old = *prev
	}
	diff := *next - old
	if diff <= 0 {
		// If the normalized total decreased (e.g. parent aggregate adjusted),
		// do not emit a negative delta; the ledger keeps the authoritative
		// total for future normalization.
		return nil
	}
	return &diff
}

func subtractUsage(a, b Usage) Usage {
	sub := func(x, y *int64) *int64 {
		if x == nil {
			return nil
		}
		var yv int64
		if y != nil {
			yv = *y
		}
		v := *x - yv
		if v < 0 {
			v = 0
		}
		return &v
	}
	out := a
	out.InputTokens = sub(a.InputTokens, b.InputTokens)
	out.OutputTokens = sub(a.OutputTokens, b.OutputTokens)
	out.ReasoningTokens = sub(a.ReasoningTokens, b.ReasoningTokens)
	out.CacheReadTokens = sub(a.CacheReadTokens, b.CacheReadTokens)
	out.CacheWriteTokens = sub(a.CacheWriteTokens, b.CacheWriteTokens)
	out.TotalTokens = sub(a.TotalTokens, b.TotalTokens)
	if a.CostUSD != nil {
		var bv float64
		if b.CostUSD != nil {
			bv = *b.CostUSD
		}
		v := *a.CostUSD - bv
		if v < 0 {
			v = 0
		}
		out.CostUSD = &v
	}
	return out
}
