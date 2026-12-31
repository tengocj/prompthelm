package event

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Tool outcome classes. An HTTP 404 (or other explicitly observed client
// response) is a factual observation, not automatically an execution failure.
const (
	OutcomeOK                = "ok"
	OutcomeNotFound          = "not_found"
	OutcomeClientObserved    = "client_observed"
	OutcomeServerFailure     = "server_failure"
	OutcomeCommandFailure    = "failure"
	OutcomeUnknown           = "unknown"
	OutcomeTreatmentObserved = "observable"
	OutcomeTreatmentFailure  = "failure"
)

// Outcome describes how a tool result should be interpreted.
type Outcome struct {
	Class      string `json:"class"`
	HTTPStatus int    `json:"http_status,omitempty"`
	Treatment  string `json:"treatment,omitempty"`
	NotFailure bool   `json:"not_failure,omitempty"`
	Summary    string `json:"summary,omitempty"`
}

var (
	reHTTPStatusPath = regexp.MustCompile(`(?i)\bHTTP/\d(?:\.\d)?\s+(\d{3})\b`)
	reHTTPStatusWord = regexp.MustCompile(`(?i)\b(?:status(?:\s+code)?|http\s+status|response\s+code|returned\s+error|error\s+code|curl:\s*\(\d+\)[^0-9]*)\s*[:=]?\s*(\d{3})\b`)
	reHTTPNotFound   = regexp.MustCompile(`(?i)\b(?:404\s+not\s+found|not\s+found\s*\(?404\)?)\b`)
)

// ClassifyToolOutcome classifies a tool result using the tool name, status,
// error text, and output. It is deterministic and never executes anything.
func ClassifyToolOutcome(tool, status, errText, output string) Outcome {
	lowerTool := strings.ToLower(strings.TrimSpace(tool))
	text := strings.TrimSpace(output)
	if text == "" {
		text = strings.TrimSpace(errText)
	}
	failed := strings.EqualFold(status, "error") || strings.EqualFold(status, "failed") ||
		strings.TrimSpace(errText) != ""

	httpStatus := detectHTTPStatus(text)
	if httpStatus == 0 && strings.TrimSpace(errText) != "" {
		httpStatus = detectHTTPStatus(errText)
	}
	if httpStatus == 0 {
		// Only trust a bare 404 keyword for HTTP-ish tools to avoid matching
		// unrelated numeric output from local commands.
		if isHTTPTool(lowerTool) && hasNotFoundText(text) {
			httpStatus = 404
		}
	}
	if httpStatus == 404 {
		return Outcome{
			Class:      OutcomeNotFound,
			HTTPStatus: 404,
			Treatment:  OutcomeTreatmentObserved,
			NotFailure: true,
			Summary:    "HTTP 404 observed (not_found — observable outcome, not automatically a failure)",
		}
	}
	if httpStatus >= 400 && httpStatus < 500 {
		return Outcome{
			Class:      OutcomeClientObserved,
			HTTPStatus: httpStatus,
			Treatment:  OutcomeTreatmentObserved,
			NotFailure: true,
			Summary:    fmt.Sprintf("HTTP %d observed (client response — observable outcome)", httpStatus),
		}
	}
	if httpStatus >= 500 && httpStatus < 600 {
		return Outcome{
			Class:      OutcomeServerFailure,
			HTTPStatus: httpStatus,
			Treatment:  OutcomeTreatmentFailure,
			Summary:    fmt.Sprintf("HTTP %d server error", httpStatus),
		}
	}
	if failed {
		return Outcome{Class: OutcomeCommandFailure, Treatment: OutcomeTreatmentFailure, Summary: "command reported failure"}
	}
	if strings.EqualFold(status, "completed") || strings.EqualFold(status, "success") || strings.EqualFold(status, "done") {
		return Outcome{Class: OutcomeOK, Treatment: OutcomeTreatmentObserved, Summary: "completed"}
	}
	return Outcome{Class: OutcomeUnknown, Treatment: OutcomeTreatmentObserved, Summary: "outcome unknown"}
}

func isHTTPTool(tool string) bool {
	switch tool {
	case "fetch", "web_fetch", "webfetch", "websearch", "web_search", "http", "curl", "wget":
		return true
	}
	return strings.Contains(tool, "web") || strings.Contains(tool, "http") || strings.Contains(tool, "fetch")
}

func detectHTTPStatus(text string) int {
	for _, re := range []*regexp.Regexp{reHTTPStatusPath, reHTTPStatusWord} {
		if m := re.FindStringSubmatch(text); len(m) > 1 {
			if n, err := strconv.Atoi(m[1]); err == nil && n >= 100 && n <= 599 {
				return n
			}
		}
	}
	return 0
}

func hasNotFoundText(text string) bool {
	if reHTTPNotFound.MatchString(text) {
		return true
	}
	lower := strings.ToLower(text)
	if strings.TrimSpace(lower) == "404" {
		return true
	}
	return strings.Contains(lower, "404") && (strings.Contains(lower, "status") ||
		strings.Contains(lower, "http") || strings.Contains(lower, "not found") || strings.Contains(lower, "error"))
}

// ApplyOutcome writes classification fields onto an event's Data map. It
// returns the outcome for callers that also need to adjust status/UI.
func ApplyOutcome(e *Event, tool string) Outcome {
	out := ClassifyToolOutcome(tool, e.Status, stringData(e.Data, "error"), stringData(e.Data, "output"))
	if e.Data == nil {
		e.Data = map[string]any{}
	}
	e.Data["outcome"] = out.Class
	e.Data["outcome_treatment"] = out.Treatment
	e.Data["outcome_summary"] = out.Summary
	if out.HTTPStatus != 0 {
		e.Data["http_status"] = out.HTTPStatus
	}
	if out.NotFailure {
		e.Data["not_failure"] = true
	}
	return out
}

// EventOutcome returns the classified outcome for an event, deriving it when
// older events (or tests) did not persist explicit classification fields.
func EventOutcome(e Event) Outcome {
	if e.Data != nil {
		if cls, ok := stringDataOK(e.Data, "outcome"); ok && cls != "" {
			out := Outcome{Class: cls}
			if t, ok := stringDataOK(e.Data, "outcome_treatment"); ok {
				out.Treatment = t
			}
			if s, ok := stringDataOK(e.Data, "outcome_summary"); ok {
				out.Summary = s
			}
			if nf, ok := e.Data["not_failure"].(bool); ok {
				out.NotFailure = nf
			}
			if n, ok := numberToInt(e.Data["http_status"]); ok {
				out.HTTPStatus = n
			}
			return out
		}
	}
	if e.Type != ToolCompleted && e.Type != ToolFailed {
		return Outcome{}
	}
	return ClassifyToolOutcome(e.Name, e.Status, stringData(e.Data, "error"), stringData(e.Data, "output"))
}

// IsObservableNonFailure reports whether an event is a tool outcome observed
// as a non-failure (for example HTTP 404 from a fetch).
func IsObservableNonFailure(e Event) bool {
	if e.Type != ToolCompleted && e.Type != ToolFailed {
		return false
	}
	return EventOutcome(e).NotFailure
}

func stringData(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

func stringDataOK(m map[string]any, key string) (string, bool) {
	if m == nil {
		return "", false
	}
	s, ok := m[key].(string)
	return s, ok
}

func numberToInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case jsonNumber:
		i, err := n.Int64()
		return int(i), err == nil
	default:
		return 0, false
	}
}

type jsonNumber interface {
	Int64() (int64, error)
}
