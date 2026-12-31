package recovery

import (
	"strings"
	"testing"
)

func TestClassifyFailureCategoriesAndSafeRetry(t *testing.T) {
	cases := []struct {
		text    string
		cat     string
		safe    bool
		advice  string
		nextSub string
	}{
		{"Error: 429 Too Many Requests rate limit exceeded", CategoryRateLimit, true, "backoff", "rate limit"},
		{"unauthorized: invalid api key", CategoryAuth, false, "refresh credentials", "authenticate"},
		{"unknown model selected for executor", CategoryModel, false, "available model", "model"},
		{"permission request auto-rejected by OpenCode", CategoryConfig, false, "permissions=auto", "permissions=auto"},
		{"write failed: no space left on device", CategoryPersistence, true, "free disk space", "disk space"},
		{"dial tcp: lookup api.example.com: no such host", CategoryNetwork, true, "connectivity", "network"},
		{"go: cannot find package github.com/x/y", CategoryDependency, true, "missing dependency", "dependency"},
		{"unknown flag --future-capability", CategoryCapability, false, "capability", "capability"},
		{"invalid config value in settings", CategoryConfig, false, "configuration", "configuration"},
		{"go test failed: exit status 1", CategoryCommand, true, "failing command", "failing command"},
		{"subagent failed: tool crashed with panic", CategoryAgent, true, "failed agent", "failed agent"},
		{"something odd happened", CategoryUnknown, true, "inspect the error", "review the error"},
	}
	for _, tc := range cases {
		got := Classify(tc.text)
		if got.Category != tc.cat || got.SafeRetry != tc.safe {
			t.Errorf("%q: got cat=%s safe=%v want cat=%s safe=%v", tc.text, got.Category, got.SafeRetry, tc.cat, tc.safe)
		}
		if !strings.Contains(strings.ToLower(got.RetryAdvice), strings.ToLower(tc.advice)) {
			t.Errorf("%q: advice %q missing %q", tc.text, got.RetryAdvice, tc.advice)
		}
		if len(got.NextSteps) == 0 || !strings.Contains(strings.ToLower(strings.Join(got.NextSteps, " ")), strings.ToLower(tc.nextSub)) {
			t.Errorf("%q: next steps %v missing %q", tc.text, got.NextSteps, tc.nextSub)
		}
		if got.Format() == "" || len(got.Evidence) == 0 {
			t.Errorf("%q: missing formatted guidance/evidence: %+v", tc.text, got)
		}
	}
	empty := Classify("")
	if empty.Category != CategoryUnknown || empty.SafeRetry {
		t.Fatalf("empty classification wrong: %+v", empty)
	}
}
