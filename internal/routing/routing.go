// Package routing implements deterministic Auto executor-agent routing from
// runtime OpenCode agent discovery and task intent.
//
// Resolve is pure: it never runs subprocesses, reads files, or consults the
// clock. Callers supply the discovered agents, any discovery error/staleness
// flag, the saved agent choice, and the task intent. Decisions distinguish
// proposed roles (pre-run suggestions derived from discovery) from observed
// activity.
package routing

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/redact"
)

// Decision modes. Auto routing returns "auto" when it selected a usable
// primary, "manual" when an explicit configured choice is preserved,
// "fallback" when discovery failed and OpenCode's default primary is used
// without --agent, and "ask" when fresh operator input/rediscovery is needed.
const (
	ModeAuto     = "auto"
	ModeManual   = "manual"
	ModeFallback = "fallback"
	ModeAsk      = "ask"
)

// Machine-readable incomplete/fallback reasons carried on Decision.Reason.
const (
	ReasonDiscoveryError         = "discovery_error"
	ReasonDiscoveryStale         = "discovery_stale"
	ReasonNoAgents               = "no_agents"
	ReasonOnlySubagentCandidates = "only_subagent_candidates"
	ReasonNoUsablePrimary        = "no_usable_primary"
	ReasonConfiguredMissing      = "configured_agent_missing"
	ReasonConfiguredHidden       = "configured_agent_hidden"
	ReasonConfiguredSubagent     = "configured_agent_subagent"
	ReasonReadOnlyFallback       = "read_only_fallback"
	ReasonBuildFallback          = "build_fallback"
)

// IntentKind classifies task intent for routing. Read-only intents prefer a
// read-only primary; implementation, testing, parallel, and unknown intents
// prefer a build-capable primary that advertises tool permissions.
type IntentKind string

// Task intent kinds inferred by Resolve.
const (
	IntentUnknown  IntentKind = "unknown"
	IntentReadOnly IntentKind = "read_only"
	IntentBuild    IntentKind = "implementation"
	IntentTest     IntentKind = "testing"
	IntentParallel IntentKind = "parallel"
)

// Request is the pure input to Resolve.
type Request struct {
	// ConfiguredAgent is the saved/manual executor agent choice. "auto"
	// (case-insensitive, trimmed) means Auto; empty means the manual OpenCode
	// default primary (no --agent passed).
	ConfiguredAgent string
	// Intent is free-form task intent (for example brief title, objective, or
	// steps) used to infer read-only vs build capability needs and a parallel
	// delegation preference.
	Intent string
	// Agents is the fresh OpenCode agent catalog from `opencode debug agents`.
	Agents []executor.AgentInfo
	// DiscoveryErr is non-nil when agent discovery failed. The catalog is
	// treated as untrusted even if partially populated.
	DiscoveryErr error
	// Stale is true when the caller detected that discovery data may be stale
	// (for example a provider/binary change after discovery). Auto routing
	// asks instead of binding --agent.
	Stale bool
}

// ProposedRole is a proposed role assignment for a run. Proposed roles are
// planning suggestions derived from discovery and task intent; they are never
// observed agent activity. Proposed is always true and Observed is always
// false for values produced by Resolve.
type ProposedRole struct {
	Role      string `json:"role"`
	AgentID   string `json:"agent_id,omitempty"`
	AgentName string `json:"agent_name,omitempty"`
	Kind      string `json:"kind"` // "primary" or "subagent"
	Proposed  bool   `json:"proposed"`
	Observed  bool   `json:"observed"`
	ReadOnly  bool   `json:"read_only,omitempty"`
	Rationale string `json:"rationale,omitempty"`
	Evidence  string `json:"evidence,omitempty"`
}

// Decision is the routing outcome shown before execution and bound into
// approval consent. ProposedRoles is deliberately separate from observed
// activity. ConsentFields/ConsentEvidence/ConsentHash let callers bind the
// exact resolved agent, mode, configured choice, and proposed roles into their
// existing approval hash alongside the caller-owned model and prompt bytes.
type Decision struct {
	Configured       string         `json:"configured"`
	Mode             string         `json:"mode"`
	AgentID          string         `json:"agent_id,omitempty"`
	AgentName        string         `json:"agent_name,omitempty"`
	Rationale        string         `json:"rationale"`
	Evidence         []string       `json:"evidence,omitempty"`
	ProposedRoles    []ProposedRole `json:"proposed_roles,omitempty"`
	ReadOnly         bool           `json:"read_only"`
	ParallelGuidance string         `json:"parallel_guidance,omitempty"`
	Incomplete       bool           `json:"incomplete,omitempty"`
	Reason           string         `json:"reason,omitempty"`
	Intent           IntentKind     `json:"intent,omitempty"`
}

// IsAuto reports whether a configured agent string means Auto routing:
// "auto" (case-insensitive, trimmed). An explicit empty string remains the
// manual "OpenCode default primary" choice (no --agent passed).
func IsAuto(configured string) bool {
	return strings.ToLower(strings.TrimSpace(configured)) == ModeAuto
}

// Resolve deterministically routes an executor agent from discovered runtime
// capabilities and task intent. It is pure and safe for nil/empty/malformed
// inputs and duplicate agent IDs; it never panics and returns a fully populated
// Decision with rationale and evidence.
//
// Decision matrix (fresh discovery):
//   - Explicit non-auto configured agent: Mode=manual, exact configured ID,
//     warning/Incomplete when missing from discovery or non-primary/hidden.
//   - Auto + read-only/review/research intent: pick the best scoring usable
//     read-only primary; if none exists, fall back to the best build-capable
//     primary and mark Incomplete with Reason=read_only_fallback.
//   - Auto + implementation/testing/parallel/unknown intent: pick the best
//     scoring usable write-capable primary that advertises tool permissions;
//     if all usable primaries are read-only, fall back and mark Incomplete
//     with Reason=build_fallback.
//   - Auto + missing/empty/stale/failed discovery: Ask (or Fallback to OpenCode
//     default without --agent on discovery error) with Incomplete and Reason.
//   - Auto + only subagent candidates or only hidden/compaction primaries:
//     never force a subagent as primary --agent; Mode=ask with Incomplete.
//
// Candidate scoring is deterministic: capability match (+40), allowed tool
// permissions (+20), explicit write permission (+5), mode=primary (+5) or
// mode=all (+2), canonical ID plan/build (+10), and capped allowed tool
// breadth (+0..+5, a deterministic throughput proxy, not a model speed claim).
// Ties break by agent ID ascending. Hidden and compaction agents are excluded
// from auto primary selection.
//
// An explicit non-auto choice is always Mode=manual with the exact configured
// ID (even when discovery is unavailable or the ID is missing); the warning is
// carried in Incomplete/Reason/Evidence/Rationale.
func Resolve(req Request) Decision {
	intent := classifyIntent(req.Intent)
	auto := IsAuto(req.ConfiguredAgent)
	configured := ModeAuto
	if !auto {
		// Empty is the manual OpenCode default primary (no --agent override),
		// not Auto capability routing.
		configured = redact.SanitizeLine(strings.TrimSpace(req.ConfiguredAgent))
	}
	dec := Decision{
		Configured: configured,
		Intent:     intent.kind,
	}
	catalog, dupNotes, emptyCount := normalizeCatalog(req.Agents)
	dec.Evidence = append(dec.Evidence, intent.evidence())
	dec.Evidence = append(dec.Evidence, discoveryEvidence(req, catalog, dupNotes, emptyCount)...)
	if auto {
		resolveAuto(&dec, req, catalog, intent)
	} else {
		resolveManual(&dec, req, catalog, intent)
	}

	dec.Rationale = redact.SanitizeLine(dec.Rationale)
	dec.ParallelGuidance = redact.SanitizeLine(dec.ParallelGuidance)
	for i := range dec.Evidence {
		dec.Evidence[i] = redact.SanitizeLine(dec.Evidence[i])
	}
	sortProposedRoles(dec.ProposedRoles)
	return dec
}

// ConsentFields returns deterministic "key=value" fields that canonically bind
// the routing decision into an approval fingerprint. Callers combine these
// with their own model/prompt/permissions fields; model and prompt handling is
// intentionally left to the caller. Values are sanitized to one line each.
func (d Decision) ConsentFields() []string {
	fields := []string{
		"routing_mode=" + consentValue(d.Mode),
		"routing_configured=" + consentValue(d.Configured),
		"routing_agent=" + consentValue(d.AgentID),
		"routing_agent_name=" + consentValue(d.AgentName),
		"routing_intent=" + consentValue(string(d.Intent)),
		"routing_read_only=" + strconv.FormatBool(d.ReadOnly),
		"routing_incomplete=" + strconv.FormatBool(d.Incomplete),
		"routing_reason=" + consentValue(d.Reason),
		"routing_rationale=" + consentValue(d.Rationale),
	}
	roles := append([]ProposedRole(nil), d.ProposedRoles...)
	sortProposedRoles(roles)
	for _, r := range roles {
		fields = append(fields, "routing_proposed_role="+
			consentValue(r.Role)+":"+
			consentValue(r.AgentID)+":"+
			consentValue(r.Kind)+
			":proposed="+strconv.FormatBool(r.Proposed)+
			":observed="+strconv.FormatBool(r.Observed)+
			":read_only="+strconv.FormatBool(r.ReadOnly))
	}
	fields = append(fields, "routing_parallel_guidance="+consentValue(d.ParallelGuidance))
	if len(d.Evidence) > 0 {
		ev := make([]string, len(d.Evidence))
		for i, e := range d.Evidence {
			ev[i] = consentValue(e)
		}
		fields = append(fields, "routing_evidence="+strings.Join(ev, " | "))
	}
	return fields
}

// ConsentEvidence returns the canonical newline-joined routing evidence string
// suitable for hashing as one approval-consent component.
func (d Decision) ConsentEvidence() string {
	return strings.Join(d.ConsentFields(), "\n")
}

// ConsentHash returns the first 20 hex characters of SHA-256 over
// ConsentEvidence. It is a deterministic routing fingerprint component; callers
// may instead feed ConsentFields into their existing approval hash function.
func (d Decision) ConsentHash() string {
	sum := sha256.Sum256([]byte(d.ConsentEvidence()))
	return hex.EncodeToString(sum[:])[:20]
}

func consentValue(s string) string {
	return redact.SanitizeLine(s)
}

// intentInfo is the deterministic classification of Request.Intent.
type intentInfo struct {
	kind     IntentKind
	readOnly bool
	parallel bool
	matched  []string
}

var (
	buildIntentWords = []string{
		"implement", "implements", "implementation", "fix", "fixes", "fixed",
		"add", "adds", "create", "creates", "write", "writes", "refactor",
		"refactors", "build", "builds", "update", "updates", "modify",
		"modifies", "migrate", "migrates", "develop", "develops", "patch",
		"patches", "edit", "edits", "delete", "remove", "rename",
	}
	// strongBuildIntentWords are unambiguous mutating action verbs. "build" and
	// "builds" are deliberately omitted: "review build pipeline" is a read-only
	// review whose object happens to be a build pipeline. Strong build verbs
	// outrank read-only words ("fix and review"), while read-only words outrank
	// incidental test/build mentions ("review changes and run tests").
	strongBuildIntentWords = []string{
		"implement", "implements", "implementation", "fix", "fixes", "fixed",
		"add", "adds", "create", "creates", "write", "writes", "refactor",
		"refactors", "update", "updates", "modify", "modifies", "migrate",
		"migrates", "develop", "develops", "patch", "patches", "edit", "edits",
		"delete", "remove", "rename",
	}
	readIntentWords = []string{
		"review", "reviews", "audit", "audits", "inspect", "inspection",
		"research", "investigate", "investigation", "analyze", "analysis",
		"analyse", "explain", "explanation", "summarize", "summary", "read",
		"reading", "explore", "exploration", "plan", "planning", "understand",
		"question", "questions", "documentation", "docs", "report", "reports",
		"check",
	}
	testIntentWords = []string{
		"test", "tests", "testing", "verify", "verification", "spec", "specs",
		"qa", "coverage", "regression", "regressions",
	}
	parallelIntentWords = []string{
		"parallel", "concurrently", "concurrent", "simultaneously",
		"simultaneous", "batch", "batches", "specialists", "multiple",
		"independent",
	}
	testRoleWords = []string{
		"test", "tests", "testing", "tester", "qa", "e2e", "spec", "specs",
		"verify", "verification",
	}
	reviewRoleWords = []string{
		"review", "reviews", "reviewer", "audit", "auditor", "critic",
		"critique", "inspect", "inspection", "check", "checker",
	}
	exploreRoleWords = []string{
		"explore", "explorer", "exploration", "search", "research",
		"researcher", "scout", "locate", "find", "investigate",
		"investigation", "read",
	}
)

func classifyIntent(text string) intentInfo {
	words := wordSet(text)
	lower := strings.ToLower(text)
	buildMatches := matchingWords(words, buildIntentWords)
	strongBuildMatches := matchingWords(words, strongBuildIntentWords)
	testMatches := matchingWords(words, testIntentWords)
	readMatches := matchingWords(words, readIntentWords)
	parallelMatches := matchingWords(words, parallelIntentWords)
	for _, phrase := range []string{"in parallel", "at once", "fan out"} {
		if strings.Contains(lower, phrase) {
			parallelMatches = append(parallelMatches, phrase)
		}
	}
	// "read-only"/"read only" describes capability scope, not parallelism. It
	// is a strong read-only intent even without another review/research verb.
	for _, phrase := range []string{"read-only", "read only"} {
		if strings.Contains(lower, phrase) {
			readMatches = append(readMatches, phrase)
		}
	}
	parallel := len(parallelMatches) > 0
	it := intentInfo{parallel: parallel}
	switch {
	case len(readMatches) > 0 && len(strongBuildMatches) == 0:
		// Review/audit/read intent wins over incidental test/build mentions
		// unless an explicit mutating build verb is also present.
		it.kind = IntentReadOnly
		it.readOnly = true
	case len(buildMatches) > 0:
		it.kind = IntentBuild
	case len(testMatches) > 0:
		it.kind = IntentTest
	case parallel:
		it.kind = IntentParallel
	default:
		it.kind = IntentUnknown
	}
	all := map[string]bool{}
	for _, list := range [][]string{buildMatches, testMatches, readMatches, parallelMatches} {
		for _, w := range list {
			if w == "in parallel" || w == "at once" || w == "fan out" {
				continue
			}
			all[w] = true
		}
	}
	for w := range all {
		it.matched = append(it.matched, w)
	}
	sort.Strings(it.matched)
	return it
}

func (it intentInfo) evidence() string {
	matched := strings.Join(it.matched, ", ")
	if matched == "" {
		matched = "none"
	}
	var base string
	switch it.kind {
	case IntentReadOnly:
		base = "intent=read_only (matched: " + matched + "); prefer read-only primary capability"
	case IntentBuild:
		base = "intent=implementation (matched: " + matched + "); prefer build-capable primary that executes tools"
	case IntentTest:
		base = "intent=testing (matched: " + matched + "); prefer build-capable primary that executes tools"
	case IntentParallel:
		base = "intent=parallel (matched: " + matched + "); prefer build-capable primary and note parallel specialists"
	default:
		base = "intent=unknown (no intent keywords matched); defaulting to build-capable primary that executes tools"
	}
	if it.parallel && it.kind != IntentParallel {
		base += "; parallel preference detected"
	}
	return base
}

func wordSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, f := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		out[f] = true
	}
	return out
}

func matchingWords(words map[string]bool, candidates []string) []string {
	var out []string
	for _, w := range candidates {
		if words[w] {
			out = append(out, w)
		}
	}
	return out
}

func hasAnyWord(words map[string]bool, candidates []string) bool {
	for _, w := range candidates {
		if words[w] {
			return true
		}
	}
	return false
}

// agentCaps is normalized capability metadata for one discovered agent.
type agentCaps struct {
	info              executor.AgentInfo
	id                string
	name              string
	description       string
	mode              string
	hidden            bool
	primaryCapable    bool
	subagentCapable   bool
	missingMode       bool
	unknownMode       bool
	readOnly          bool
	readOnlyDetails   string
	explicitWrite     bool
	toolCapable       bool
	toolActions       []string
	denyWriteRules    []string
	permissionSummary string
}

func buildAgentCaps(a executor.AgentInfo) *agentCaps {
	c := &agentCaps{
		info:        a,
		id:          redact.SanitizeLine(strings.TrimSpace(a.ID)),
		name:        redact.SanitizeLine(a.Name),
		description: redact.SanitizeLine(a.Description),
		mode:        strings.ToLower(redact.SanitizeLine(a.Mode)),
		hidden:      a.Hidden,
	}
	if c.name == "" {
		c.name = c.id
	}
	c.primaryCapable = c.mode != "subagent"
	c.subagentCapable = c.mode == "subagent" || c.mode == "all"
	c.missingMode = c.mode == ""
	c.unknownMode = c.mode != "" && c.mode != "primary" && c.mode != "subagent" && c.mode != "all"

	ruleSet := map[string]bool{}
	denyWrite := map[string]bool{}
	permitActions := map[string]bool{}
	var allowBroadWrite, explicitWrite bool
	for _, p := range a.Permissions {
		action := strings.ToLower(redact.SanitizeLine(p.Action))
		resource := redact.SanitizeLine(p.Resource)
		effect := strings.ToLower(redact.SanitizeLine(p.Effect))
		if action == "" && resource == "" && effect == "" {
			continue
		}
		rule := formatPermission(effect, action, resource)
		ruleSet[rule] = true
		isPermit := effect == "allow" || effect == "ask"
		if isPermit && action != "" {
			permitActions[action] = true
		}
		if isWriteAction(action) {
			if effect == "deny" {
				denyWrite[rule] = true
			} else if isPermit {
				explicitWrite = true
				if isBroadResource(resource) {
					allowBroadWrite = true
				}
			}
		}
	}
	c.toolActions = sortedKeys(permitActions)
	c.denyWriteRules = sortedKeys(denyWrite)
	c.toolCapable = len(c.toolActions) > 0
	c.explicitWrite = explicitWrite
	rules := sortedKeys(ruleSet)
	if len(rules) == 0 {
		c.permissionSummary = "none reported"
	} else {
		c.permissionSummary = redact.Truncate(strings.Join(rules, "; "), 300)
	}

	permReadOnly := len(c.denyWriteRules) > 0 && !allowBroadWrite
	descReadOnly := looksReadOnlyText(c.id, c.name, c.description)
	c.readOnly = permReadOnly || (descReadOnly && !allowBroadWrite)
	denyText := ""
	if len(c.denyWriteRules) > 0 {
		denyText = redact.Truncate(strings.Join(c.denyWriteRules, ", "), 160)
	}
	switch {
	case permReadOnly && descReadOnly:
		c.readOnlyDetails = "permissions deny write actions (" + denyText + ") with no broad write allow; description also marks read-only"
	case permReadOnly:
		c.readOnlyDetails = "permissions deny write actions (" + denyText + ") with no broad write allow"
	case descReadOnly && !allowBroadWrite:
		c.readOnlyDetails = "description identifies a read-only agent and no broad write permission was reported"
	case len(c.denyWriteRules) > 0 && allowBroadWrite:
		c.readOnlyDetails = "some write actions are denied but a broad write permission is allowed"
	}
	return c
}

func formatPermission(effect, action, resource string) string {
	if effect == "" {
		effect = "?"
	}
	if action == "" {
		action = "?"
	}
	if resource == "" {
		return effect + " " + action
	}
	return effect + " " + action + " " + resource
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func isWriteAction(action string) bool {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "edit", "write", "patch", "apply_patch", "multiedit", "create", "delete", "move", "rename":
		return true
	}
	return false
}

func isBroadResource(resource string) bool {
	r := strings.TrimSpace(resource)
	switch strings.ToLower(r) {
	case "", "*", "**", "**/*", "all", "any", "/":
		return true
	}
	return false
}

func looksReadOnlyText(parts ...string) bool {
	lower := strings.ToLower(strings.Join(parts, " "))
	return strings.Contains(lower, "read-only") || strings.Contains(lower, "read only") || strings.Contains(lower, "readonly")
}

func normalizeCatalog(agents []executor.AgentInfo) ([]*agentCaps, []string, int) {
	var catalog []*agentCaps
	var dups []string
	seen := map[string]bool{}
	empty := 0
	for _, a := range agents {
		c := buildAgentCaps(a)
		if c.id == "" {
			empty++
			continue
		}
		if seen[c.id] {
			dups = append(dups, fmt.Sprintf("duplicate agent ID %q ignored (first occurrence kept)", c.id))
			continue
		}
		seen[c.id] = true
		catalog = append(catalog, c)
	}
	return catalog, dups, empty
}

func discoveryEvidence(req Request, catalog []*agentCaps, dupNotes []string, emptyCount int) []string {
	var ev []string
	if req.DiscoveryErr != nil {
		ev = append(ev, "discovery error: "+redact.SanitizeLine(req.DiscoveryErr.Error()))
	}
	if req.Stale {
		ev = append(ev, "discovery marked stale by caller")
	}
	hidden, primaryCapable, subagentCapable, missingMode, unknownMode := 0, 0, 0, 0, 0
	for _, c := range catalog {
		if c.hidden {
			hidden++
		}
		if c.primaryCapable {
			primaryCapable++
		}
		if c.subagentCapable {
			subagentCapable++
		}
		if c.missingMode {
			missingMode++
		}
		if c.unknownMode {
			unknownMode++
		}
	}
	ev = append(ev, fmt.Sprintf("discovered %d unique agent(s): %d primary-capable, %d subagent-capable, %d hidden",
		len(catalog), primaryCapable, subagentCapable, hidden))
	if missingMode > 0 {
		ev = append(ev, fmt.Sprintf("%d agent(s) reported no mode; treated as primary-capable", missingMode))
	}
	if unknownMode > 0 {
		ev = append(ev, fmt.Sprintf("%d agent(s) reported an unrecognized mode; treated as primary-capable unless subagent", unknownMode))
	}
	if emptyCount > 0 {
		ev = append(ev, fmt.Sprintf("%d agent entr(ies) ignored for empty ID", emptyCount))
	}
	ev = append(ev, dupNotes...)
	return ev
}

func findAgentByID(catalog []*agentCaps, id string) *agentCaps {
	for _, c := range catalog {
		if c.id == id {
			return c
		}
	}
	return nil
}

func appendAgentEvidence(ev []string, c *agentCaps) []string {
	ev = append(ev, fmt.Sprintf("agent %s: name=%q mode=%s hidden=%t read-only=%t permissions=%s",
		c.id, c.name, modeLabel(c), c.hidden, c.readOnly, c.permissionSummary))
	if c.readOnlyDetails != "" {
		ev = append(ev, fmt.Sprintf("agent %s read-only scope: %s", c.id, c.readOnlyDetails))
	}
	if c.missingMode {
		ev = append(ev, fmt.Sprintf("agent %s reported no mode; treated as primary-capable", c.id))
	}
	if c.unknownMode {
		ev = append(ev, fmt.Sprintf("agent %s reported unrecognized mode %q; treated as primary-capable unless subagent", c.id, c.mode))
	}
	if !c.toolCapable {
		ev = append(ev, fmt.Sprintf("agent %s reported no allow/ask tool permissions; tool execution capability unverified", c.id))
	}
	return ev
}

func modeLabel(c *agentCaps) string {
	if c.mode == "" {
		return "(missing)"
	}
	return c.mode
}

func resolveManual(dec *Decision, req Request, catalog []*agentCaps, intent intentInfo) {
	dec.Mode = ModeManual
	dec.AgentID = dec.Configured
	if strings.TrimSpace(dec.AgentID) == "" {
		// Explicit empty choice means OpenCode's default primary: no --agent
		// override is passed. It is manual, not Auto capability routing.
		dec.AgentName = "default primary"
		dec.Evidence = append(dec.Evidence, "explicit manual default primary (no --agent override); capability discovery not used for selection")
		dec.Rationale = "Manual default primary preserved from configured choice (no --agent override; not auto-routed)."
		dec.ParallelGuidance = "Subagent availability unknown (manual default primary selected)."
		dec.ProposedRoles = append(dec.ProposedRoles, primaryRole(
			"", "OpenCode default primary", false,
			"manual default primary (proposed only; not observed activity)",
			"explicit manual choice; no --agent flag passed"))
		return
	}
	found := findAgentByID(catalog, dec.AgentID)
	if found != nil {
		dec.AgentName = found.name
		dec.ReadOnly = found.readOnly
		dec.Evidence = appendAgentEvidence(dec.Evidence, found)
	} else {
		dec.Evidence = append(dec.Evidence, fmt.Sprintf("configured agent %q not found in discovered catalog (%d unique agent(s))",
			dec.AgentID, len(catalog)))
	}

	switch {
	case req.DiscoveryErr != nil:
		dec.Incomplete = true
		dec.Reason = ReasonDiscoveryError
		dec.Evidence = append(dec.Evidence, fmt.Sprintf("configured agent %q could not be verified: discovery failed; exact configured ID preserved", dec.AgentID))
	case req.Stale:
		dec.Incomplete = true
		dec.Reason = ReasonDiscoveryStale
		dec.Evidence = append(dec.Evidence, fmt.Sprintf("configured agent %q metadata may be stale: discovery marked stale by caller; exact configured ID preserved", dec.AgentID))
	case found == nil:
		dec.Incomplete = true
		dec.Reason = ReasonConfiguredMissing
		if len(catalog) == 0 {
			dec.Evidence = append(dec.Evidence, fmt.Sprintf("configured agent %q not found: discovery returned no agents; exact configured ID preserved", dec.AgentID))
		} else {
			dec.Evidence = append(dec.Evidence, fmt.Sprintf("configured agent %q missing from fresh discovery; exact configured ID preserved with fallback warning", dec.AgentID))
		}
	case found.hidden:
		dec.Incomplete = true
		dec.Reason = ReasonConfiguredHidden
		dec.Evidence = append(dec.Evidence, fmt.Sprintf("configured agent %q is hidden; explicit choice preserved", dec.AgentID))
	case !found.primaryCapable:
		dec.Incomplete = true
		dec.Reason = ReasonConfiguredSubagent
		dec.Evidence = append(dec.Evidence, fmt.Sprintf("configured agent %q is subagent-only; explicit choice preserved for --agent", dec.AgentID))
	}

	var rb strings.Builder
	fmt.Fprintf(&rb, "Manual agent %q preserved from configured choice (exact ID, not auto-routed).", dec.AgentID)
	if found != nil {
		if found.readOnly {
			rb.WriteString(" Read-only permission scope detected.")
		} else {
			rb.WriteString(" Build-capable scope (no read-only restriction detected).")
		}
	}
	switch dec.Reason {
	case ReasonDiscoveryError:
		fmt.Fprintf(&rb, " Fallback warning: discovery failed, so catalog capabilities are unverified; using exact configured ID.")
	case ReasonDiscoveryStale:
		fmt.Fprintf(&rb, " Fallback warning: discovery is stale, so capabilities may be outdated; using exact configured ID.")
	case ReasonConfiguredMissing:
		fmt.Fprintf(&rb, " Fallback warning: configured agent is not in the discovered list; using exact configured ID.")
	case ReasonConfiguredHidden:
		fmt.Fprintf(&rb, " Warning: configured agent is hidden; explicit choice preserved.")
	case ReasonConfiguredSubagent:
		fmt.Fprintf(&rb, " Warning: configured agent is subagent-only; explicit choice preserved.")
	}
	dec.Rationale = rb.String()

	if found != nil {
		dec.ProposedRoles = append(dec.ProposedRoles, primaryRole(
			dec.AgentID, dec.AgentName, dec.ReadOnly,
			"manual configured primary (proposed only; not observed activity)",
			fmt.Sprintf("configured choice; discovered mode=%s read-only=%t permissions=%s", modeLabel(found), found.readOnly, found.permissionSummary)))
	} else {
		ev := "configured ID not verified by discovery"
		switch {
		case req.DiscoveryErr != nil:
			ev = "discovery failed; exact configured ID used (proposed only; not observed activity)"
		case req.Stale:
			ev = "discovery stale; exact configured ID used (proposed only; not observed activity)"
		case len(catalog) > 0:
			ev = "configured ID not present in discovered catalog; exact configured ID used (proposed only; not observed activity)"
		}
		dec.ProposedRoles = append(dec.ProposedRoles, primaryRole(
			dec.AgentID, dec.AgentName, false,
			"manual configured primary (proposed only; not observed activity)", ev))
	}

	if req.DiscoveryErr == nil && !req.Stale && len(catalog) > 0 {
		subRoles := buildSubagentRoles(catalog, intent, dec.AgentID)
		dec.ProposedRoles = append(dec.ProposedRoles, subRoles...)
		if note := delegationRationale(subRoles, intent); note != "" {
			dec.Rationale = strings.TrimSpace(dec.Rationale + " " + note)
		}
	}
	switch {
	case req.DiscoveryErr != nil:
		dec.ParallelGuidance = "Subagent availability unknown (agent discovery failed)."
	case req.Stale:
		dec.ParallelGuidance = "Subagent availability unknown (agent discovery is stale)."
	default:
		dec.ParallelGuidance = buildParallelGuidance(dec.ProposedRoles, intent)
	}
}

func resolveAuto(dec *Decision, req Request, catalog []*agentCaps, intent intentInfo) {
	if req.DiscoveryErr != nil {
		dec.Mode = ModeFallback
		dec.Incomplete = true
		dec.Reason = ReasonDiscoveryError
		dec.Rationale = "Auto routing could not inspect discovered agents because discovery failed; falling back to OpenCode's default primary (no --agent) with unverified capabilities."
		dec.ParallelGuidance = "Subagent availability unknown (agent discovery failed)."
		return
	}
	if req.Stale {
		dec.Mode = ModeAsk
		dec.Incomplete = true
		dec.Reason = ReasonDiscoveryStale
		dec.Rationale = "Auto routing requires fresh agent discovery, but the catalog is marked stale; ask the operator to rediscover or choose an agent before binding --agent."
		dec.ParallelGuidance = "Subagent availability unknown (agent discovery is stale)."
		return
	}
	if len(catalog) == 0 {
		dec.Mode = ModeAsk
		dec.Incomplete = true
		dec.Reason = ReasonNoAgents
		dec.Rationale = "Auto routing found no discovered agents; ask the operator to rediscover agents or choose an agent explicitly."
		dec.ParallelGuidance = "Subagent availability unknown (no agents discovered)."
		return
	}

	var usable []*agentCaps
	hiddenExcluded, subagentExcluded, compactionExcluded := 0, 0, 0
	for _, c := range catalog {
		switch {
		case c.hidden:
			hiddenExcluded++
		case !c.primaryCapable:
			subagentExcluded++
		case strings.EqualFold(c.id, "compaction"):
			compactionExcluded++
		default:
			usable = append(usable, c)
		}
	}
	if len(usable) == 0 {
		dec.Mode = ModeAsk
		dec.Incomplete = true
		subIDs := visibleSubagentIDs(catalog, "")
		dec.ProposedRoles = buildSubagentRoles(catalog, intent, "")
		if len(subIDs) > 0 {
			dec.Reason = ReasonOnlySubagentCandidates
			dec.Rationale = fmt.Sprintf("Auto routing found only non-hidden subagent candidates (%s); subagents are never forced as primary --agent. Ask the operator to choose a primary.",
				strings.Join(subIDs, ", "))
		} else {
			dec.Reason = ReasonNoUsablePrimary
			dec.Rationale = "Auto routing found no usable primary agent (visible primary candidates excluding hidden/compaction agents are absent). Ask the operator to choose or rediscover agents."
		}
		dec.ParallelGuidance = buildParallelGuidance(dec.ProposedRoles, intent)
		return
	}

	var pool []*agentCaps
	for _, c := range usable {
		if intent.readOnly {
			if c.readOnly {
				pool = append(pool, c)
			}
		} else if !c.readOnly {
			pool = append(pool, c)
		}
	}
	fallback := false
	if len(pool) == 0 {
		pool = usable
		fallback = true
	}

	type scoredAgent struct {
		c       *agentCaps
		score   int
		reasons []string
	}
	scored := make([]scoredAgent, 0, len(pool))
	for _, c := range pool {
		score, reasons := scoreAgent(c, intent)
		scored = append(scored, scoredAgent{c: c, score: score, reasons: reasons})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].c.id < scored[j].c.id
	})
	best := scored[0]

	dec.Mode = ModeAuto
	dec.AgentID = best.c.id
	dec.AgentName = best.c.name
	dec.ReadOnly = best.c.readOnly
	dec.Evidence = appendAgentEvidence(dec.Evidence, best.c)
	dec.Evidence = append(dec.Evidence, fmt.Sprintf("selected %s: score=%d (%s); deterministic tie-break by agent ID ascending",
		best.c.id, best.score, strings.Join(best.reasons, ", ")))
	dec.Evidence = append(dec.Evidence, fmt.Sprintf("auto primary filter: usable=%d, hidden excluded=%d, subagent-only excluded=%d, compaction excluded=%d",
		len(usable), hiddenExcluded, subagentExcluded, compactionExcluded))

	var rb strings.Builder
	if intent.readOnly {
		fmt.Fprintf(&rb, "Auto-selected primary agent %q for read-only/review/research intent", best.c.id)
		if best.c.readOnly {
			rb.WriteString(" because its permission scope is read-only")
			if best.c.readOnlyDetails != "" {
				fmt.Fprintf(&rb, " (%s)", best.c.readOnlyDetails)
			}
		} else {
			rb.WriteString("; fallback: no read-only primary exists, so a build-capable primary is used and write scope is possible")
		}
	} else {
		switch intent.kind {
		case IntentBuild:
			fmt.Fprintf(&rb, "Auto-selected primary agent %q for implementation intent", best.c.id)
		case IntentTest:
			fmt.Fprintf(&rb, "Auto-selected primary agent %q for testing/verification intent", best.c.id)
		case IntentParallel:
			fmt.Fprintf(&rb, "Auto-selected primary agent %q for parallel work", best.c.id)
		default:
			fmt.Fprintf(&rb, "Auto-selected primary agent %q (no explicit intent keywords; defaulting to a build-capable tool primary)", best.c.id)
		}
		if best.c.readOnly {
			rb.WriteString("; fallback: no write-capable primary exists, so a read-only primary is used and write scope may be limited")
		} else {
			rb.WriteString(" because it is build-capable")
			if best.c.toolCapable {
				rb.WriteString(" and advertises allowed tool permissions")
			} else {
				rb.WriteString("; tool permission metadata is absent, so execution capability is unverified")
			}
		}
	}
	fmt.Fprintf(&rb, ". Selected by deterministic score %d (capability match, explicit tool evidence, write permission, mode preference, tool breadth; tie-break agent ID ascending).", best.score)
	if best.c.missingMode {
		rb.WriteString(" Mode was not reported by discovery; treated as primary-capable.")
	}
	if fallback {
		dec.Incomplete = true
		if intent.readOnly {
			dec.Reason = ReasonReadOnlyFallback
			rb.WriteString(" Fallback: no read-only primary candidate was discovered; ReadOnly=false is reported honestly.")
		} else {
			dec.Reason = ReasonBuildFallback
			rb.WriteString(" Fallback: no write-capable primary candidate was discovered; ReadOnly=true is reported honestly.")
		}
	}

	dec.ProposedRoles = append(dec.ProposedRoles, primaryRole(
		best.c.id, best.c.name, best.c.readOnly,
		primaryRoleRationale(best.c, intent, fallback),
		fmt.Sprintf("selected from fresh discovery; mode=%s read-only=%t permissions=%s", modeLabel(best.c), best.c.readOnly, best.c.permissionSummary)))
	subRoles := buildSubagentRoles(catalog, intent, best.c.id)
	dec.ProposedRoles = append(dec.ProposedRoles, subRoles...)
	if note := delegationRationale(subRoles, intent); note != "" {
		rb.WriteString(" ")
		rb.WriteString(note)
	} else if intent.parallel {
		rb.WriteString(" Parallel work requested but no non-hidden subagent specialists were discovered; primary-only execution.")
	}
	dec.Rationale = rb.String()
	dec.ParallelGuidance = buildParallelGuidance(dec.ProposedRoles, intent)
}

func primaryRoleRationale(c *agentCaps, intent intentInfo, fallback bool) string {
	if intent.readOnly {
		if fallback {
			return "proposed primary for read-only intent; fallback to non-read-only primary (proposed only; not observed activity)"
		}
		return "proposed primary for read-only/review/research intent with read-only scope (proposed only; not observed activity)"
	}
	if fallback {
		return "proposed primary for build intent; fallback to read-only primary (proposed only; not observed activity)"
	}
	return "proposed primary for build/test/parallel intent with write scope (proposed only; not observed activity)"
}

func scoreAgent(c *agentCaps, intent intentInfo) (int, []string) {
	score := 0
	var reasons []string
	if intent.readOnly {
		if c.readOnly {
			score += 40
			reasons = append(reasons, "read-only capability matches intent +40")
		} else {
			reasons = append(reasons, "non-read-only capability +0")
		}
	} else {
		if !c.readOnly {
			score += 40
			reasons = append(reasons, "build-capable matches intent +40")
		} else {
			reasons = append(reasons, "read-only capability +0")
		}
	}
	if c.toolCapable {
		score += 20
		reasons = append(reasons, "allowed tool permissions +20")
	} else {
		reasons = append(reasons, "tool permissions unverified +0")
	}
	if c.explicitWrite {
		score += 5
		reasons = append(reasons, "explicit write permission +5")
	}
	switch c.mode {
	case "primary":
		score += 5
		reasons = append(reasons, "mode=primary +5")
	case "all":
		score += 2
		reasons = append(reasons, "mode=all +2")
	case "":
		reasons = append(reasons, "mode missing +0")
	default:
		reasons = append(reasons, fmt.Sprintf("mode=%s +0", c.mode))
	}
	if preferredCanonicalID(c.id, intent) {
		score += 10
		reasons = append(reasons, "canonical agent ID +10")
	}
	breadth := len(c.toolActions)
	if breadth > 5 {
		breadth = 5
	}
	if breadth > 0 {
		score += breadth
		reasons = append(reasons, fmt.Sprintf("allowed tool breadth %d (+%d)", len(c.toolActions), breadth))
	}
	return score, reasons
}

func preferredCanonicalID(id string, intent intentInfo) bool {
	if intent.readOnly {
		return strings.EqualFold(id, "plan")
	}
	return strings.EqualFold(id, "build")
}

func primaryRole(id, name string, readOnly bool, rationale, evidence string) ProposedRole {
	return ProposedRole{
		Role:      "primary",
		AgentID:   redact.SanitizeLine(id),
		AgentName: redact.SanitizeLine(name),
		Kind:      "primary",
		Proposed:  true,
		Observed:  false,
		ReadOnly:  readOnly,
		Rationale: redact.SanitizeLine(rationale),
		Evidence:  redact.SanitizeLine(evidence),
	}
}

func buildSubagentRoles(catalog []*agentCaps, intent intentInfo, excludeID string) []ProposedRole {
	var roles []ProposedRole
	for _, c := range catalog {
		if c.hidden || !c.subagentCapable || c.id == "" {
			continue
		}
		if excludeID != "" && c.id == excludeID {
			continue
		}
		role := classifySubagentRole(c)
		rationale := "proposed subagent role from discovered non-hidden subagent capabilities; not observed activity"
		if intent.parallel {
			rationale = "proposed parallel specialist from discovered non-hidden subagent capabilities; not observed activity"
		}
		evidence := fmt.Sprintf("discovered mode=%s read-only=%t permissions=%s",
			modeLabel(c), c.readOnly, c.permissionSummary)
		roles = append(roles, ProposedRole{
			Role:      role,
			AgentID:   c.id,
			AgentName: c.name,
			Kind:      "subagent",
			Proposed:  true,
			Observed:  false,
			ReadOnly:  c.readOnly,
			Rationale: redact.SanitizeLine(rationale),
			Evidence:  redact.SanitizeLine(evidence),
		})
	}
	sortProposedRoles(roles)
	return roles
}

func classifySubagentRole(c *agentCaps) string {
	words := wordSet(c.id + " " + c.name + " " + c.description)
	lower := strings.ToLower(c.id + " " + c.name + " " + c.description)
	switch {
	case hasAnyWord(words, testRoleWords):
		return "test"
	case hasAnyWord(words, reviewRoleWords):
		return "review"
	case hasAnyWord(words, exploreRoleWords) ||
		strings.Contains(lower, "read-only") ||
		strings.Contains(lower, "read only") ||
		strings.Contains(lower, "readonly") ||
		c.readOnly:
		return "explore"
	default:
		return "general"
	}
}

func visibleSubagentIDs(catalog []*agentCaps, excludeID string) []string {
	var ids []string
	for _, c := range catalog {
		if c.hidden || !c.subagentCapable || c.id == "" {
			continue
		}
		if excludeID != "" && c.id == excludeID {
			continue
		}
		ids = append(ids, c.id)
	}
	sort.Strings(ids)
	return ids
}

func describedRoleSummaries(roles []ProposedRole) []string {
	var subs []string
	for _, r := range roles {
		if r.Kind != "subagent" || r.AgentID == "" {
			continue
		}
		subs = append(subs, r.Role+"="+r.AgentID)
	}
	sort.Strings(subs)
	return subs
}

func delegationRationale(roles []ProposedRole, intent intentInfo) string {
	subs := describedRoleSummaries(roles)
	if len(subs) == 0 {
		return ""
	}
	prefix := "Parallel specialist subagents available for delegation: "
	if intent.parallel {
		prefix = "Parallel work requested; candidate specialist subagents available: "
	}
	return prefix + strings.Join(subs, ", ") + " (proposed roles only, not observed activity; no model-speed claim)."
}

func buildParallelGuidance(roles []ProposedRole, intent intentInfo) string {
	subs := describedRoleSummaries(roles)
	if len(subs) == 0 {
		if intent.parallel {
			return "Parallel specialist delegation requested, but no non-hidden subagent agents were discovered; primary-only execution (proposed roles only, not observed activity)."
		}
		return "No non-hidden subagent specialists discovered; delegation to subagents is unavailable."
	}
	prefix := "Parallel specialist subagents available for delegation"
	if intent.parallel {
		prefix = "Parallel work requested; candidate specialist subagents available"
	}
	return prefix + " (" + strings.Join(subs, ", ") + "); proposed roles only, not observed activity; no model-speed claim inferred."
}

func sortProposedRoles(roles []ProposedRole) {
	sort.SliceStable(roles, func(i, j int) bool {
		ri, rj := roleRank(roles[i].Role), roleRank(roles[j].Role)
		if ri != rj {
			return ri < rj
		}
		if roles[i].Role != roles[j].Role {
			return roles[i].Role < roles[j].Role
		}
		if roles[i].AgentID != roles[j].AgentID {
			return roles[i].AgentID < roles[j].AgentID
		}
		if roles[i].AgentName != roles[j].AgentName {
			return roles[i].AgentName < roles[j].AgentName
		}
		return roles[i].Kind < roles[j].Kind
	})
}

func roleRank(role string) int {
	switch role {
	case "primary":
		return 0
	case "explore":
		return 1
	case "review":
		return 2
	case "test":
		return 3
	case "general":
		return 4
	default:
		return 5
	}
}
