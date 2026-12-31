package event

import "testing"

func TestClassifyToolOutcomeHTTP404NotAutoFailure(t *testing.T) {
	cases := []struct {
		name       string
		tool       string
		status     string
		errText    string
		output     string
		class      string
		notFailure bool
	}{
		{"curl header", "bash", "completed", "", "HTTP/1.1 404 Not Found\ncontent-length: 0", OutcomeNotFound, true},
		{"status word", "bash", "completed", "", "status: 404", OutcomeNotFound, true},
		{"web fetch bare", "webfetch", "error", "fetch failed", "404", OutcomeNotFound, true},
		{"curl exit 22 with 404", "bash", "error", "curl: (22) The requested URL returned error: 404", "", OutcomeNotFound, true},
		{"client 403 observable", "bash", "completed", "", "HTTP/1.1 403 Forbidden", OutcomeClientObserved, true},
		{"server 500 failure", "bash", "completed", "", "HTTP/1.1 500 Internal Server Error", OutcomeServerFailure, false},
		{"command failure", "bash", "error", "exit status 1", "FAIL", OutcomeCommandFailure, false},
		{"ok command", "bash", "completed", "", "ok", OutcomeOK, false},
	}
	for _, tc := range cases {
		got := ClassifyToolOutcome(tc.tool, tc.status, tc.errText, tc.output)
		if got.Class != tc.class || got.NotFailure != tc.notFailure {
			t.Errorf("%s: got %+v want class=%s notFailure=%v", tc.name, got, tc.class, tc.notFailure)
		}
		if got.Summary == "" {
			t.Errorf("%s: missing summary", tc.name)
		}
	}
}

func TestApplyOutcomeAndEventHelpers(t *testing.T) {
	ev := Event{Type: ToolFailed, Name: "fetch", Status: "observed", Data: map[string]any{
		"error": "HTTP 404 Not Found", "output": "HTTP/1.1 404 Not Found",
	}}
	out := ApplyOutcome(&ev, "fetch")
	if out.HTTPStatus != 404 || !out.NotFailure {
		t.Fatalf("apply outcome wrong: %+v", out)
	}
	if !IsObservableNonFailure(ev) {
		t.Fatal("404 event should be observable non-failure")
	}
	if ev.Data["outcome"] != OutcomeNotFound || ev.Data["http_status"] != 404 {
		t.Fatalf("data not annotated: %+v", ev.Data)
	}
	// Derived classification for legacy events without persisted fields.
	legacy := Event{Type: ToolFailed, Name: "bash", Status: "error", Data: map[string]any{"error": "HTTP/1.1 404 Not Found"}}
	if !IsObservableNonFailure(legacy) {
		t.Fatal("legacy 404 event should derive observable non-failure")
	}
	plainFailure := Event{Type: ToolFailed, Name: "bash", Status: "error", Data: map[string]any{"error": "exit status 1"}}
	if IsObservableNonFailure(plainFailure) {
		t.Fatal("plain command failure misclassified as observable")
	}
}
