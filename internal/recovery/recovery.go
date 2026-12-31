// Package recovery classifies observed execution failures into actionable
// categories with safe retry boundaries. Classification is heuristic over
// already-sanitized error text and never claims a cause that was not observed.
package recovery

import (
	"fmt"
	"strings"
)

// Categories.
const (
	CategoryAuth        = "auth"
	CategoryDependency  = "dependency"
	CategoryModel       = "model"
	CategoryCapability  = "capability"
	CategoryConfig      = "config"
	CategoryRateLimit   = "rate-limit"
	CategoryNetwork     = "network"
	CategoryCommand     = "command"
	CategoryAgent       = "agent"
	CategoryPersistence = "persistence"
	CategoryUnknown     = "unknown"
)

// Classification is one deterministic failure diagnosis.
type Classification struct {
	Category    string   `json:"category"`
	Summary     string   `json:"summary"`
	NextSteps   []string `json:"next_steps,omitempty"`
	SafeRetry   bool     `json:"safe_retry"`
	RetryAdvice string   `json:"retry_advice,omitempty"`
	Evidence    []string `json:"evidence,omitempty"`
}

// Classify inspects error text and optional failing test/agent details.
// Matching is ordered from most specific/actionable to generic.
func Classify(text string) Classification {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return Classification{Category: CategoryUnknown, Summary: "no error text observed"}
	}
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(lower, s) {
				return true
			}
		}
		return false
	}
	ev := firstEvidence(text)
	base := func(cat, summary string, safe bool, advice string, steps ...string) Classification {
		return Classification{Category: cat, Summary: summary, SafeRetry: safe, RetryAdvice: advice, NextSteps: steps, Evidence: ev}
	}
	switch {
	case has("rate limit", "rate-limit", "too many requests", "429", "quota exceeded", "overloaded", "temporarily unavailable"):
		return base(CategoryRateLimit, "provider rate limit or quota observed", true,
			"safe to retry after backoff from the last incomplete step; avoid immediate tight loops",
			"wait briefly for the provider rate limit to reset, then retry or resume the run")
	case has("unauthorized", "unauthenticated", "401", "403 forbidden", "invalid api key", "api key", "not logged in", "login required", "token expired", "no credentials", "authentication"):
		return base(CategoryAuth, "authentication or credentials rejected", false,
			"not safe to blind-retry; refresh credentials first",
			"authenticate the planner/executor (login or update credentials) before retrying")
	case has("model not found", "unknown model", "model unavailable", "model required", "no model selected", "context length", "context window", "provider error", "invalid model"):
		return base(CategoryModel, "model selection or provider model error", false,
			"retry after choosing an available model; completed work is preserved",
			"choose an available planner/executor model in /settings or the picker, then resume")
	case has("permission denied", "permissions=auto", "auto-rejected", "approval required", "not permitted", "permission request"):
		return base(CategoryConfig, "permission or approval configuration blocked execution", false,
			"retry after enabling permissions=auto or approving the request",
			"enable permissions=auto or approve the pending tool request, then resume")
	case has("no space left", "disk full", "read-only file system", "cannot write", "save failed", "atomic write", "persistence"):
		return base(CategoryPersistence, "persistence or disk write failure", true,
			"free disk space or fix directory permissions, then retry the failed step",
			"free disk space or fix workspace/persistence permissions, then resume")
	case has("no such host", "connection refused", "connection reset", "timeout", "timed out", "network is unreachable", "dns", "tls handshake", "econnrefused", "econnreset", "temporary failure in name resolution"):
		return base(CategoryNetwork, "network connectivity failure", true,
			"safe to retry after connectivity recovers; resume from the last incomplete step",
			"check network connectivity, then retry or resume the run")
	case has("cannot find package", "no such file or directory", "module not found", "missing dependency", "package not found", "is not installed", "command not found", "not found in path", "import error", "cannot find module", "run npm install", "go: downloading"):
		return base(CategoryDependency, "missing dependency or executable", true,
			"retry after installing the missing dependency/binary",
			"install the missing dependency or executable, then retry the failed step")
	case has("unknown flag", "unsupported", "not supported", "does not support", "capability", "missing capability"):
		return base(CategoryCapability, "planner/executor capability mismatch", false,
			"retry after updating or reconfiguring the CLI/agent for the missing capability",
			"update or reconfigure the planner/executor for the required capability, then retry")
	case has("invalid config", "invalid settings", "parse config", "configuration error", "no planner configured", "invalid json", "malformed"):
		return base(CategoryConfig, "configuration error", false,
			"retry after fixing the reported configuration",
			"fix the reported configuration in /settings, then retry")
	case has("exit status", "exit code", "command failed", "build failed", "test failed", "tests failed", "compilation failed", "syntax error"):
		return base(CategoryCommand, "command, build, or test failed", true,
			"safe to retry the failed command/step after addressing the failing command output",
			"review the failing command output, fix the reported issue, then resume from the failed step")
	case has("agent failed", "subagent failed", "tool crashed", "tool error", "delegated", "crashed", "panic"):
		return base(CategoryAgent, "agent or tool execution failure", true,
			"inspect the failed agent/tool output before retrying the affected step",
			"inspect the failed agent/tool output, then retry or resume from the affected step")
	}
	return base(CategoryUnknown, "unclassified execution failure", true,
		"inspect the error before retrying; a resume/replay may repeat work",
		"review the error and transcript, then resume or steer with a follow-up")
}

// Format renders a concise recovery line for summaries/UI.
func (c Classification) Format() string {
	if c.Category == "" {
		return ""
	}
	out := fmt.Sprintf("%s: %s", c.Category, c.Summary)
	if c.RetryAdvice != "" {
		out += " — " + c.RetryAdvice
	}
	return out
}

func firstEvidence(text string) []string {
	line := strings.TrimSpace(strings.SplitN(strings.TrimSpace(text), "\n", 2)[0])
	if line == "" {
		return nil
	}
	if len(line) > 200 {
		line = line[:200] + "…"
	}
	return []string{line}
}
