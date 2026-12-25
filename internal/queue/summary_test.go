package queue

import (
	"strings"
	"testing"
)

func TestSummaryCountsOutcomesAndNextActions(t *testing.T) {
	ws := "/ws"
	q, c := dispatcher(t, ws)
	ids := make([]string, 0, 6)
	for _, r := range []string{"one", "two", "three", "four", "five"} {
		ids = append(ids, mustEnqueue(t, q, r, at(1)).ID)
	}
	q.Authorize(c, at(2))

	// a succeeds.
	ca, err := q.ClaimNext(at(3), c)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Complete(ca.ItemID, ca.RunID, Result{
		Outcome:      "implemented feature",
		Summary:      "all good",
		TestsSummary: "tests: 5 passed",
		GitSummary:   "commit abc123",
		TokenSummary: "tokens 120",
		PromptHash:   "p1",
	}, at(4)); err != nil {
		t.Fatal(err)
	}
	// b fails.
	cb, err := q.ClaimNext(at(5), c)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Fail(cb.ItemID, cb.RunID, Result{
		Error:        "tests failed",
		TestsSummary: "tests: 1 failed",
		GitSummary:   "uncommitted: main.go",
		TokenSummary: "tokens 80",
	}, at(6)); err != nil {
		t.Fatal(err)
	}
	// c skipped, d paused, e edited (authorization invalidated).
	if err := q.SkipItem(ids[2], "duplicate", at(7)); err != nil {
		t.Fatal(err)
	}
	if err := q.PauseItem(ids[3], at(7)); err != nil {
		t.Fatal(err)
	}
	if err := q.Edit(ids[4], "five changed", at(8)); err != nil {
		t.Fatal(err)
	}

	s := q.Summary()
	if s.Workspace != ws || !s.Armed || s.Paused || s.StopAfterCurrent {
		t.Fatalf("summary header: %+v", s)
	}
	want := Counts{Total: 5, Pending: 1, Succeeded: 1, Failed: 1, Skipped: 1, Paused: 1, Authorized: 1}
	if s.Counts != want {
		t.Fatalf("counts=%+v want %+v", s.Counts, want)
	}
	if len(s.Items) != 5 {
		t.Fatalf("items=%d", len(s.Items))
	}
	for i, is := range s.Items {
		if is.ID != ids[i] {
			t.Fatalf("item order changed at %d: %s want %s", i, is.ID, ids[i])
		}
	}
	if len(s.History) != 3 || s.History[0].Status != StatusSucceeded || s.History[1].Status != StatusFailed || s.History[2].Status != StatusSkipped {
		t.Fatalf("history: %+v", s.History)
	}
	if len(s.Live) != 2 || s.Live[0].Status != StatusPaused || s.Live[1].Status != StatusPending {
		t.Fatalf("live: %+v", s.Live)
	}
	if s.Items[1].Outcome != "failed" || s.Items[1].Error != "tests failed" || !s.Items[1].NeedsReview {
		t.Fatalf("failed outcome: %+v", s.Items[1])
	}
	if !strings.Contains(s.TestsSummary, "tests: 5 passed") || !strings.Contains(s.TestsSummary, "tests: 1 failed") {
		t.Fatalf("tests summary: %q", s.TestsSummary)
	}
	if !strings.Contains(s.GitSummary, "commit abc123") || !strings.Contains(s.GitSummary, "uncommitted: main.go") {
		t.Fatalf("git summary: %q", s.GitSummary)
	}
	if !strings.Contains(s.TokenSummary, "tokens 120") || !strings.Contains(s.TokenSummary, "tokens 80") {
		t.Fatalf("token summary: %q", s.TokenSummary)
	}
	joined := strings.Join(s.NextActions, "; ")
	for _, wantAction := range []string{"retry failed items", "review paused item", "authorize"} {
		if !strings.Contains(joined, wantAction) {
			t.Fatalf("next actions missing %q: %q", wantAction, joined)
		}
	}
	// Live/History helpers agree with the summary projection.
	if len(q.Live()) != 2 || len(q.History()) != 3 {
		t.Fatalf("live/history helpers: %d %d", len(q.Live()), len(q.History()))
	}
}

func TestSummaryRunningAndStopAfterCurrent(t *testing.T) {
	ws := "/ws"
	q, c := dispatcher(t, ws)
	a := mustEnqueue(t, q, "a", at(1))
	mustEnqueue(t, q, "b", at(2))
	q.Authorize(c, at(3))
	if _, err := q.ClaimNext(at(4), c); err != nil {
		t.Fatal(err)
	}
	q.SetStopAfterCurrent(at(5))
	s := q.Summary()
	if s.Counts.Running != 1 || s.Counts.Pending != 1 || s.ActiveItemID != a.ID || !s.StopAfterCurrent {
		t.Fatalf("running summary: %+v", s)
	}
	if len(s.Live) != 2 || len(s.History) != 0 {
		t.Fatalf("live/history: %d/%d", len(s.Live), len(s.History))
	}
	if !strings.Contains(strings.Join(s.NextActions, "; "), "active item") {
		t.Fatalf("next actions: %v", s.NextActions)
	}
	// Empty queue gives an add-request action.
	empty := NewQueue("/empty", at(1)).Summary()
	if empty.Counts.Total != 0 || !strings.Contains(strings.Join(empty.NextActions, "; "), "add a follow-up") {
		t.Fatalf("empty summary: %+v", empty)
	}
}

func TestAuthorizeSanitizesConsentStableAcrossReload(t *testing.T) {
	ws := "/tmp/sanitize-consent"
	q, c := dispatcher(t, ws)
	c.AgentRationale = "chosen because sk-secret123456789\nline two"
	mustEnqueue(t, q, "one", at(1))
	q.Authorize(c, at(2))
	// Calling Authorize again with an equally dirty consent produces a stable
	// snapshot that survives queue sanitize (as done on save/load).
	sanitized := q.Sanitize()
	if ok, reason := sanitized.CanDispatch(sanitized.Items[0].ID, c); !ok {
		t.Fatalf("dirty consent after sanitize: %q", reason)
	}
	if !strings.Contains(c.AgentRationale, "sk-secret") {
		t.Fatal("test setup expected secret")
	}
}
