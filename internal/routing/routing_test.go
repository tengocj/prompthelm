package routing

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/prompthelm/prompthelm/internal/executor"
)

func perm(action, resource, effect string) executor.Permission {
	return executor.Permission{Action: action, Resource: resource, Effect: effect}
}

func defaultCatalog() []executor.AgentInfo {
	return []executor.AgentInfo{
		{
			ID: "build", Name: "Build", Description: "Default build agent", Mode: "primary",
			Permissions: []executor.Permission{perm("edit", "*", "allow"), perm("shell", "*", "allow"), perm("read", "*", "allow")},
		},
		{
			ID: "plan", Name: "Plan", Description: "Read-only agent for exploring and planning", Mode: "primary",
			Permissions: []executor.Permission{perm("edit", "*", "deny"), perm("shell", "*", "allow"), perm("read", "*", "allow")},
		},
		{
			ID: "explore", Name: "Explore", Description: "Read-only search agent for exploring", Mode: "subagent",
			Permissions: []executor.Permission{perm("edit", "*", "deny"), perm("read", "*", "allow"), perm("grep", "*", "allow")},
		},
		{
			ID: "general", Name: "General", Description: "General implementation subagent", Mode: "subagent",
			Permissions: []executor.Permission{perm("edit", "*", "allow"), perm("shell", "*", "allow")},
		},
		{ID: "compaction", Name: "Compaction", Description: "Hidden compaction agent", Mode: "primary", Hidden: true},
		{ID: "summary", Name: "Summary", Mode: "primary", Hidden: true},
		{ID: "title", Name: "Title", Mode: "primary", Hidden: true},
	}
}

func TestIsAuto(t *testing.T) {
	for _, s := range []string{"auto", "AUTO", " Auto ", "\tAuto\n"} {
		if !IsAuto(s) {
			t.Errorf("IsAuto(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"", "   ", "build", "plan", "auto1", "manual", "Auto Agent"} {
		if IsAuto(s) {
			t.Errorf("IsAuto(%q) = true, want false", s)
		}
	}
}

func TestAutoReadOnlyIntentSelectsReadOnlyPrimary(t *testing.T) {
	dec := Resolve(Request{ConfiguredAgent: "auto",
		Intent: "Review the architecture, research options, and report findings",
		Agents: defaultCatalog(),
	})
	if dec.Mode != ModeAuto || dec.AgentID != "plan" || dec.AgentName != "Plan" {
		t.Fatalf("decision=%+v", dec)
	}
	if !dec.ReadOnly || dec.Incomplete || dec.Reason != "" {
		t.Fatalf("expected clean read-only decision: %+v", dec)
	}
	if dec.Intent != IntentReadOnly {
		t.Fatalf("intent=%q", dec.Intent)
	}
	if !strings.Contains(dec.Rationale, "read-only") {
		t.Fatalf("rationale=%q", dec.Rationale)
	}
	if !strings.Contains(dec.Rationale, "Parallel specialist subagents available") {
		t.Fatalf("rationale should mention parallel specialists: %q", dec.Rationale)
	}
	joinedEv := strings.Join(dec.Evidence, "\n")
	if !strings.Contains(joinedEv, "deny edit *") || !strings.Contains(joinedEv, "read-only scope") {
		t.Fatalf("permission evidence missing: %q", joinedEv)
	}
	if len(dec.ProposedRoles) < 3 {
		t.Fatalf("proposed roles=%+v", dec.ProposedRoles)
	}
	if dec.ProposedRoles[0].Role != "primary" || dec.ProposedRoles[0].AgentID != "plan" || dec.ProposedRoles[0].Kind != "primary" {
		t.Fatalf("primary proposal=%+v", dec.ProposedRoles[0])
	}
	seenExplore := false
	for _, r := range dec.ProposedRoles {
		if !r.Proposed || r.Observed {
			t.Fatalf("proposed role must be marked proposed and not observed: %+v", r)
		}
		if r.AgentID == "compaction" || r.AgentID == "summary" || r.AgentID == "title" {
			t.Fatalf("hidden agent proposed: %+v", r)
		}
		if r.Role == "explore" && r.AgentID == "explore" {
			seenExplore = true
		}
	}
	if !seenExplore {
		t.Fatalf("explore role not proposed: %+v", dec.ProposedRoles)
	}
	if !strings.Contains(dec.ParallelGuidance, "not observed activity") {
		t.Fatalf("parallel guidance=%q", dec.ParallelGuidance)
	}
}

func TestIntentReadOnlyPrecedenceAndReadOnlyPhrase(t *testing.T) {
	cases := []struct {
		intent       string
		kind         IntentKind
		readOnly     bool
		wantParallel bool
	}{
		{"review build pipeline", IntentReadOnly, true, false},
		{"Review the build pipeline and summarize risks", IntentReadOnly, true, false},
		{"review changes and run tests", IntentReadOnly, true, false},
		{"audit the test suite", IntentReadOnly, true, false},
		{"do a read-only pass over the repository", IntentReadOnly, true, false},
		{"read only review", IntentReadOnly, true, false},
		{"implement and review the change", IntentBuild, false, false},
		{"fix bug and add tests", IntentBuild, false, false},
		{"test the change", IntentTest, false, false},
		{"parallel independent work", IntentParallel, false, true},
		{"review in parallel", IntentReadOnly, true, true},
	}
	for _, tc := range cases {
		it := classifyIntent(tc.intent)
		if it.kind != tc.kind || it.readOnly != tc.readOnly || it.parallel != tc.wantParallel {
			t.Errorf("classifyIntent(%q) = kind=%s readOnly=%v parallel=%v, want %s/%v/%v (matched=%v)",
				tc.intent, it.kind, it.readOnly, it.parallel, tc.kind, tc.readOnly, tc.wantParallel, it.matched)
		}
		if strings.Contains(it.evidence(), "parallel preference detected") && !tc.wantParallel {
			t.Errorf("classifyIntent(%q) falsely detected parallel preference: %q", tc.intent, it.evidence())
		}
	}
	// The reviewer examples route to the read-only primary even when "build" or
	// "tests" also appear in the brief.
	for _, intent := range []string{"review build pipeline", "review changes and run tests"} {
		dec := Resolve(Request{ConfiguredAgent: "auto", Intent: intent, Agents: defaultCatalog()})
		if dec.Mode != ModeAuto || dec.AgentID != "plan" || !dec.ReadOnly || dec.Intent != IntentReadOnly {
			t.Fatalf("%q routed %+v", intent, dec)
		}
		if strings.Contains(strings.Join(dec.Evidence, "\n"), "parallel preference detected") {
			t.Fatalf("%q falsely detected parallel preference: %v", intent, dec.Evidence)
		}
	}
}

func TestAutoBuildIntentSelectsToolCapableBuildPrimary(t *testing.T) {
	dec := Resolve(Request{ConfiguredAgent: "auto",
		Intent: "Implement the feature and add tests",
		Agents: defaultCatalog(),
	})
	if dec.Mode != ModeAuto || dec.AgentID != "build" || dec.ReadOnly || dec.Incomplete || dec.Reason != "" {
		t.Fatalf("decision=%+v", dec)
	}
	if dec.Intent != IntentBuild {
		t.Fatalf("intent=%q", dec.Intent)
	}
	if strings.Contains(dec.Rationale, "plan") && strings.Contains(dec.Rationale, "fallback") {
		t.Fatalf("unexpected fallback rationale: %q", dec.Rationale)
	}
	if !strings.Contains(strings.Join(dec.Evidence, "\n"), "selected build: score=") {
		t.Fatalf("selection score evidence missing: %v", dec.Evidence)
	}

	// A non-canonical primary with explicit allowed tools beats a canonical
	// primary whose permission metadata is missing.
	agents := []executor.AgentInfo{
		{ID: "build", Name: "Build", Mode: "primary"},
		{ID: "coder", Name: "Coder", Mode: "primary", Permissions: []executor.Permission{
			perm("edit", "*", "allow"), perm("write", "*", "allow"), perm("shell", "*", "allow"), perm("read", "*", "allow"),
		}},
	}
	dec = Resolve(Request{ConfiguredAgent: "auto", Intent: "fix bug", Agents: agents})
	if dec.AgentID != "coder" || dec.Mode != ModeAuto || dec.ReadOnly {
		t.Fatalf("expected tool-capable coder: %+v", dec)
	}
	if !strings.Contains(strings.Join(dec.Evidence, "\n"), "allowed tool permissions +20") {
		t.Fatalf("tool evidence missing: %v", dec.Evidence)
	}
}

func TestManualChoicePreservedAndWarned(t *testing.T) {
	// Explicit found read-only agent: exact ID, no auto routing.
	dec := Resolve(Request{ConfiguredAgent: "plan", Intent: "implement", Agents: defaultCatalog()})
	if dec.Mode != ModeManual || dec.AgentID != "plan" || dec.AgentName != "Plan" || !dec.ReadOnly || dec.Incomplete || dec.Reason != "" {
		t.Fatalf("manual plan=%+v", dec)
	}
	if dec.Configured != "plan" {
		t.Fatalf("configured=%q", dec.Configured)
	}
	if len(dec.ProposedRoles) == 0 || dec.ProposedRoles[0].Role != "primary" || dec.ProposedRoles[0].AgentID != "plan" {
		t.Fatalf("manual proposed roles=%+v", dec.ProposedRoles)
	}

	// Explicit missing agent: exact ID preserved with warning/Incomplete.
	dec = Resolve(Request{ConfiguredAgent: "ghost", Agents: defaultCatalog()})
	if dec.Mode != ModeManual || dec.AgentID != "ghost" {
		t.Fatalf("missing manual=%+v", dec)
	}
	if !dec.Incomplete || dec.Reason != ReasonConfiguredMissing {
		t.Fatalf("missing manual incomplete=%v reason=%q", dec.Incomplete, dec.Reason)
	}
	if !strings.Contains(strings.Join(dec.Evidence, "\n"), "missing from fresh discovery") {
		t.Fatalf("missing evidence=%v", dec.Evidence)
	}
	if !strings.Contains(dec.Rationale, "ghost") || !strings.Contains(dec.Rationale, "Fallback warning") {
		t.Fatalf("missing rationale=%q", dec.Rationale)
	}
	for _, r := range dec.ProposedRoles {
		if !r.Proposed || r.Observed {
			t.Fatalf("role flags=%+v", r)
		}
	}

	// Explicit non-primary / hidden agents preserve exact ID but warn.
	dec = Resolve(Request{ConfiguredAgent: "explore", Agents: defaultCatalog()})
	if dec.Mode != ModeManual || dec.AgentID != "explore" || !dec.Incomplete || dec.Reason != ReasonConfiguredSubagent {
		t.Fatalf("manual subagent=%+v", dec)
	}
	if !strings.Contains(strings.Join(dec.Evidence, "\n"), "subagent-only") {
		t.Fatalf("subagent evidence=%v", dec.Evidence)
	}
	dec = Resolve(Request{ConfiguredAgent: "compaction", Agents: defaultCatalog()})
	if dec.Mode != ModeManual || dec.AgentID != "compaction" || !dec.Incomplete || dec.Reason != ReasonConfiguredHidden {
		t.Fatalf("manual hidden=%+v", dec)
	}

	// Discovery failure/staleness never replaces an explicit choice.
	dec = Resolve(Request{ConfiguredAgent: "plan", Agents: defaultCatalog(), DiscoveryErr: errors.New("boom")})
	if dec.Mode != ModeManual || dec.AgentID != "plan" || !dec.Incomplete || dec.Reason != ReasonDiscoveryError {
		t.Fatalf("manual discovery error=%+v", dec)
	}
	if !strings.Contains(dec.Rationale, "Fallback warning") {
		t.Fatalf("manual error rationale=%q", dec.Rationale)
	}
	if !strings.Contains(dec.ParallelGuidance, "unknown") {
		t.Fatalf("manual error guidance=%q", dec.ParallelGuidance)
	}
	dec = Resolve(Request{ConfiguredAgent: "ghost", Agents: defaultCatalog(), Stale: true})
	if dec.Mode != ModeManual || dec.AgentID != "ghost" || !dec.Incomplete || dec.Reason != ReasonDiscoveryStale {
		t.Fatalf("manual stale=%+v", dec)
	}
}

func TestAutoDiscoveryIncompleteModes(t *testing.T) {
	// Failed discovery falls back to OpenCode default without --agent.
	dec := Resolve(Request{ConfiguredAgent: "auto", Intent: "fix bug", Agents: defaultCatalog(), DiscoveryErr: errors.New("opencode debug agents failed")})
	if dec.Mode != ModeFallback || dec.AgentID != "" || !dec.Incomplete || dec.Reason != ReasonDiscoveryError {
		t.Fatalf("discovery error=%+v", dec)
	}
	if !strings.Contains(dec.Rationale, "falling back") || !strings.Contains(dec.Rationale, "default primary") {
		t.Fatalf("fallback rationale=%q", dec.Rationale)
	}
	if !strings.Contains(strings.Join(dec.Evidence, "\n"), "opencode debug agents failed") {
		t.Fatalf("error evidence=%v", dec.Evidence)
	}

	// Stale discovery asks for rediscovery/operator input.
	dec = Resolve(Request{ConfiguredAgent: "auto", Intent: "fix bug", Agents: defaultCatalog(), Stale: true})
	if dec.Mode != ModeAsk || dec.AgentID != "" || !dec.Incomplete || dec.Reason != ReasonDiscoveryStale {
		t.Fatalf("stale=%+v", dec)
	}
	if !strings.Contains(dec.Rationale, "stale") {
		t.Fatalf("stale rationale=%q", dec.Rationale)
	}

	// Empty catalog asks.
	dec = Resolve(Request{ConfiguredAgent: "auto", Intent: "fix bug"})
	if dec.Mode != ModeAsk || dec.AgentID != "" || !dec.Incomplete || dec.Reason != ReasonNoAgents {
		t.Fatalf("no agents=%+v", dec)
	}
}

func TestAutoOnlySubagentsOrHiddenNeverForcedAsPrimary(t *testing.T) {
	subOnly := []executor.AgentInfo{
		{ID: "explore", Name: "Explore", Description: "Read-only search agent", Mode: "subagent", Permissions: []executor.Permission{perm("edit", "*", "deny"), perm("read", "*", "allow")}},
		{ID: "general", Name: "General", Description: "General implementation subagent", Mode: "subagent", Permissions: []executor.Permission{perm("edit", "*", "allow")}},
	}
	dec := Resolve(Request{ConfiguredAgent: "auto", Intent: "implement feature", Agents: subOnly})
	if dec.Mode != ModeAsk || dec.AgentID != "" || !dec.Incomplete || dec.Reason != ReasonOnlySubagentCandidates {
		t.Fatalf("only subagents=%+v", dec)
	}
	if !strings.Contains(dec.Rationale, "never forced as primary") {
		t.Fatalf("rationale=%q", dec.Rationale)
	}
	for _, r := range dec.ProposedRoles {
		if r.Kind != "subagent" || !r.Proposed || r.Observed {
			t.Fatalf("unexpected proposed role=%+v", r)
		}
	}
	if len(dec.ProposedRoles) != 2 {
		t.Fatalf("proposed roles=%+v", dec.ProposedRoles)
	}

	hiddenOnly := []executor.AgentInfo{
		{ID: "build", Name: "Build", Mode: "primary", Hidden: true},
		{ID: "compaction", Name: "Compaction", Mode: "primary", Hidden: true},
		{ID: "summary", Name: "Summary", Mode: "primary", Hidden: true},
	}
	dec = Resolve(Request{ConfiguredAgent: "auto", Intent: "fix bug", Agents: hiddenOnly})
	if dec.Mode != ModeAsk || dec.AgentID != "" || !dec.Incomplete || dec.Reason != ReasonNoUsablePrimary {
		t.Fatalf("hidden only=%+v", dec)
	}
	if !strings.Contains(dec.Rationale, "hidden/compaction") {
		t.Fatalf("rationale=%q", dec.Rationale)
	}

	// A hidden primary mixed with a visible subagent still does not promote
	// the subagent to primary --agent.
	mixed := []executor.AgentInfo{
		{ID: "compaction", Name: "Compaction", Mode: "primary", Hidden: true},
		{ID: "explore", Name: "Explore", Mode: "subagent", Permissions: []executor.Permission{perm("edit", "*", "deny")}},
	}
	dec = Resolve(Request{ConfiguredAgent: "auto", Intent: "fix bug", Agents: mixed})
	if dec.Mode != ModeAsk || dec.AgentID != "" || dec.Reason != ReasonOnlySubagentCandidates {
		t.Fatalf("hidden primary + subagent=%+v", dec)
	}
}

func TestCapabilityFallbacksAreExplicit(t *testing.T) {
	// Read-only intent, but only a build-capable primary exists.
	buildOnly := []executor.AgentInfo{
		{ID: "build", Name: "Build", Mode: "primary", Permissions: []executor.Permission{perm("edit", "*", "allow"), perm("shell", "*", "allow")}},
	}
	dec := Resolve(Request{ConfiguredAgent: "auto", Intent: "review the change", Agents: buildOnly})
	if dec.Mode != ModeAuto || dec.AgentID != "build" || dec.ReadOnly {
		t.Fatalf("read-only fallback=%+v", dec)
	}
	if !dec.Incomplete || dec.Reason != ReasonReadOnlyFallback {
		t.Fatalf("fallback incomplete=%v reason=%q", dec.Incomplete, dec.Reason)
	}
	if !strings.Contains(dec.Rationale, "fallback") || !strings.Contains(dec.Rationale, "ReadOnly=false") {
		t.Fatalf("fallback rationale=%q", dec.Rationale)
	}

	// Build intent, but only a read-only primary exists.
	planOnly := []executor.AgentInfo{
		{ID: "plan", Name: "Plan", Mode: "primary", Permissions: []executor.Permission{perm("edit", "*", "deny"), perm("shell", "*", "allow")}},
	}
	dec = Resolve(Request{ConfiguredAgent: "auto", Intent: "implement the change", Agents: planOnly})
	if dec.Mode != ModeAuto || dec.AgentID != "plan" || !dec.ReadOnly {
		t.Fatalf("build fallback=%+v", dec)
	}
	if !dec.Incomplete || dec.Reason != ReasonBuildFallback {
		t.Fatalf("fallback incomplete=%v reason=%q", dec.Incomplete, dec.Reason)
	}
	if !strings.Contains(dec.Rationale, "fallback") || !strings.Contains(dec.Rationale, "ReadOnly=true") {
		t.Fatalf("fallback rationale=%q", dec.Rationale)
	}
}

func TestPermissionReadOnlyDetection(t *testing.T) {
	check := func(name string, perms []executor.Permission, desc string, wantReadOnly bool, evidenceNeedles ...string) {
		t.Helper()
		agents := []executor.AgentInfo{{ID: "candidate", Name: "Candidate", Description: desc, Mode: "primary", Permissions: perms}}
		dec := Resolve(Request{ConfiguredAgent: "candidate", Agents: agents})
		if dec.Mode != ModeManual || dec.AgentID != "candidate" {
			t.Fatalf("%s: decision=%+v", name, dec)
		}
		if dec.ReadOnly != wantReadOnly {
			t.Fatalf("%s: ReadOnly=%v want %v (evidence=%v)", name, dec.ReadOnly, wantReadOnly, dec.Evidence)
		}
		joined := strings.Join(dec.Evidence, "\n")
		for _, needle := range evidenceNeedles {
			if !strings.Contains(joined, needle) {
				t.Fatalf("%s: evidence missing %q: %q", name, needle, joined)
			}
		}
	}

	check("deny edit", []executor.Permission{perm("edit", "*", "deny"), perm("read", "*", "allow")}, "", true, "deny edit *", "read-only scope")
	check("deny write", []executor.Permission{perm("write", "", "deny")}, "", true, "deny write")
	check("deny edit with narrow plan allow", []executor.Permission{
		perm("edit", "*", "deny"), perm("edit", "plans/*", "allow"), perm("read", "*", "allow"),
	}, "", true, "deny edit *")
	check("narrow deny but broad allow", []executor.Permission{
		perm("edit", "vendor/*", "deny"), perm("edit", "*", "allow"),
	}, "", false)
	check("broad allow with allow/ask effects", []executor.Permission{
		perm("edit", "*", "ask"), perm("shell", "*", "allow"),
	}, "", false)
	check("ask shell only is not proof of read-only", []executor.Permission{perm("shell", "*", "ask")}, "", false)
	check("no permission metadata", nil, "", false, "no allow/ask tool permissions")
	check("description read-only fallback", nil, "Read-only reviewer agent", true, "description identifies a read-only agent")
	check("description read-only but broad write", []executor.Permission{perm("edit", "*", "allow")}, "Read-only for some tasks", false)
	check("normalized case/spacing", []executor.Permission{{Action: " EDIT ", Resource: "*", Effect: " DENY "}}, "", true, "deny edit *")
}

func TestProposedSubagentRolesAreBasedOnDiscoveredCapabilities(t *testing.T) {
	agents := []executor.AgentInfo{
		{ID: "build", Name: "Build", Mode: "primary", Permissions: []executor.Permission{perm("edit", "*", "allow"), perm("shell", "*", "allow")}},
		{ID: "explore", Name: "Explore", Description: "Read-only search agent for exploring", Mode: "subagent", Permissions: []executor.Permission{perm("edit", "*", "deny"), perm("read", "*", "allow")}},
		{ID: "reviewer", Name: "Reviewer", Description: "Code review and audit specialist", Mode: "subagent", Permissions: []executor.Permission{perm("edit", "*", "deny"), perm("read", "*", "allow")}},
		{ID: "tester", Name: "Tester", Description: "Runs test suites and verification", Mode: "subagent", Permissions: []executor.Permission{perm("shell", "*", "allow")}},
		{ID: "helper", Name: "Helper", Description: "General implementation subagent", Mode: "subagent", Permissions: []executor.Permission{perm("edit", "*", "allow")}},
		{ID: "hidden-reviewer", Name: "Hidden Reviewer", Description: "review", Mode: "subagent", Hidden: true},
	}
	dec := Resolve(Request{ConfiguredAgent: "auto", Intent: "review and analyze", Agents: agents})
	if dec.AgentID != "build" {
		// No read-only primary exists, so build is the explicit fallback.
		t.Fatalf("expected fallback build primary, got %+v", dec)
	}
	if dec.Mode != ModeAuto || dec.Reason != ReasonReadOnlyFallback {
		t.Fatalf("decision=%+v", dec)
	}
	gotRoles := map[string]string{}
	var order []string
	for _, r := range dec.ProposedRoles {
		if !r.Proposed || r.Observed {
			t.Fatalf("proposed role flags=%+v", r)
		}
		if r.Kind == "subagent" {
			gotRoles[r.AgentID] = r.Role
			order = append(order, r.Role)
		}
	}
	if gotRoles["explore"] != "explore" || gotRoles["reviewer"] != "review" || gotRoles["tester"] != "test" || gotRoles["helper"] != "general" {
		t.Fatalf("subagent roles=%v", gotRoles)
	}
	if _, ok := gotRoles["hidden-reviewer"]; ok {
		t.Fatalf("hidden subagent proposed: %v", gotRoles)
	}
	wantOrder := []string{"explore", "review", "test", "general"}
	if !reflect.DeepEqual(order, wantOrder) {
		t.Fatalf("role order=%v want %v", order, wantOrder)
	}
}

func TestParallelIntentGuidanceAndNoSpeedClaims(t *testing.T) {
	dec := Resolve(Request{ConfiguredAgent: "auto", Intent: "Implement parallel changes across independent modules", Agents: defaultCatalog()})
	if dec.Mode != ModeAuto || dec.AgentID != "build" || dec.Intent != IntentBuild {
		t.Fatalf("decision=%+v", dec)
	}
	if !strings.Contains(dec.Rationale, "Parallel work requested") {
		t.Fatalf("rationale=%q", dec.Rationale)
	}
	if !strings.Contains(dec.Rationale, "proposed roles only") {
		t.Fatalf("rationale=%q", dec.Rationale)
	}
	if !strings.Contains(dec.ParallelGuidance, "Parallel work requested") {
		t.Fatalf("guidance=%q", dec.ParallelGuidance)
	}
	lower := strings.ToLower(dec.Rationale + " " + dec.ParallelGuidance)
	for _, claim := range []string{"faster", "fastest", "higher throughput", "more tokens/s"} {
		if strings.Contains(lower, claim) {
			t.Fatalf("unexpected speed claim %q in %q", claim, lower)
		}
	}

	// Parallel intent without discovered subagents notes primary-only execution.
	agents := []executor.AgentInfo{{ID: "build", Name: "Build", Mode: "primary", Permissions: []executor.Permission{perm("edit", "*", "allow")}}}
	dec = Resolve(Request{ConfiguredAgent: "auto", Intent: "parallel independent work", Agents: agents})
	if dec.Mode != ModeAuto || dec.AgentID != "build" {
		t.Fatalf("decision=%+v", dec)
	}
	if !strings.Contains(dec.ParallelGuidance, "unavailable") && !strings.Contains(dec.ParallelGuidance, "primary-only") {
		t.Fatalf("guidance=%q", dec.ParallelGuidance)
	}
	if !strings.Contains(dec.Rationale, "primary-only") {
		t.Fatalf("rationale=%q", dec.Rationale)
	}
}

func TestMissingModeAndMalformedDuplicatesAreTolerated(t *testing.T) {
	agents := []executor.AgentInfo{
		{ID: "", Name: "Empty"},
		{ID: "   ", Name: "Blank"},
		{ID: "legacy", Name: "Legacy"},
		{ID: "build", Name: "Build", Mode: " PRIMARY ", Permissions: []executor.Permission{{Action: " EDIT ", Resource: "*", Effect: "ALLOW"}}},
		{ID: "build", Name: "Duplicate", Mode: "subagent"},
		{ID: "weird", Name: "Weird", Mode: " CUSTOM ", Permissions: []executor.Permission{{}}},
	}
	dec := Resolve(Request{ConfiguredAgent: "auto", Intent: "fix bug", Agents: agents})
	if dec.Mode != ModeAuto || dec.AgentID != "build" || dec.AgentName != "Build" {
		t.Fatalf("decision=%+v", dec)
	}
	joined := strings.Join(dec.Evidence, "\n")
	if !strings.Contains(joined, "duplicate agent ID") {
		t.Fatalf("duplicate note missing: %q", joined)
	}
	if !strings.Contains(joined, "ignored for empty ID") {
		t.Fatalf("empty ID note missing: %q", joined)
	}
	if dec.Incomplete {
		t.Fatalf("unexpected incomplete: %+v", dec)
	}

	// Only a missing-mode primary: tolerated as primary-capable.
	dec = Resolve(Request{ConfiguredAgent: "auto", Intent: "fix bug", Agents: []executor.AgentInfo{{ID: "legacy", Name: "Legacy"}}})
	if dec.Mode != ModeAuto || dec.AgentID != "legacy" || dec.ReadOnly || dec.Incomplete {
		t.Fatalf("missing-mode decision=%+v", dec)
	}
	if !strings.Contains(strings.Join(dec.Evidence, "\n"), "reported no mode") {
		t.Fatalf("missing-mode evidence=%v", dec.Evidence)
	}

	// Unknown mode is tolerated as primary-capable (with evidence), and
	// nil input never panics.
	dec = Resolve(Request{ConfiguredAgent: "auto", Intent: "fix bug", Agents: []executor.AgentInfo{{ID: "weird", Name: "Weird", Mode: "custom"}}})
	if dec.Mode != ModeAuto || dec.AgentID != "weird" {
		t.Fatalf("unknown-mode decision=%+v", dec)
	}
	if !strings.Contains(strings.Join(dec.Evidence, "\n"), "unrecognized mode") {
		t.Fatalf("unknown-mode evidence=%v", dec.Evidence)
	}
	dec = Resolve(Request{ConfiguredAgent: "auto"})
	if dec.Mode != ModeAsk || !dec.Incomplete {
		t.Fatalf("nil agents decision=%+v", dec)
	}
}

func TestResolveDeterministicTieBreakAndConsentBinding(t *testing.T) {
	base := []executor.AgentInfo{
		{ID: "zeta", Name: "Zeta", Mode: "primary"},
		{ID: "alpha", Name: "Alpha", Mode: "primary"},
		{ID: "explore", Name: "Explore", Mode: "subagent", Permissions: []executor.Permission{perm("edit", "*", "deny")}},
	}
	req := Request{ConfiguredAgent: "auto", Intent: "fix bug", Agents: base}
	first := Resolve(req)
	if first.AgentID != "alpha" {
		t.Fatalf("tie-break expected alpha, got %+v", first)
	}
	for i := 0; i < 10; i++ {
		if got := Resolve(req); !reflect.DeepEqual(got, first) {
			t.Fatalf("non-deterministic decision:\nfirst=%+v\n got=%+v", first, got)
		}
	}
	reversed := []executor.AgentInfo{base[2], base[1], base[0]}
	if got := Resolve(Request{ConfiguredAgent: "auto", Intent: "fix bug", Agents: reversed}); !reflect.DeepEqual(got, first) {
		t.Fatalf("order-dependent decision:\nfirst=%+v\n got=%+v", first, got)
	}

	fields := first.ConsentFields()
	joined := strings.Join(fields, "\n")
	for _, needle := range []string{
		"routing_mode=auto",
		"routing_configured=auto",
		"routing_agent=alpha",
		"routing_proposed_role=primary:alpha:primary:proposed=true:observed=false:read_only=false",
	} {
		if !strings.Contains(joined, needle) {
			t.Fatalf("consent fields missing %q:\n%s", needle, joined)
		}
	}
	if first.ConsentEvidence() != joined {
		t.Fatalf("ConsentEvidence is not newline-joined ConsentFields")
	}
	hash := first.ConsentHash()
	if len(hash) != 20 {
		t.Fatalf("hash len=%d", len(hash))
	}
	if hasNonHex(hash) {
		t.Fatalf("hash not hex: %q", hash)
	}
	if hash != Resolve(req).ConsentHash() {
		t.Fatalf("consent hash not deterministic")
	}

	// Agent, mode, configured choice, and proposed roles all change the binding.
	var mutant Decision
	mutant = first
	mutant.AgentID = "zeta"
	if mutant.ConsentHash() == hash {
		t.Fatalf("agent change did not alter consent hash")
	}
	mutant = first
	mutant.Configured = "manual-other"
	if mutant.ConsentHash() == hash {
		t.Fatalf("configured change did not alter consent hash")
	}
	mutant = first
	mutant.Mode = ModeManual
	if mutant.ConsentHash() == hash {
		t.Fatalf("mode change did not alter consent hash")
	}
	mutant = first
	mutant.ProposedRoles = append([]ProposedRole(nil), first.ProposedRoles...)
	mutant.ProposedRoles[0].Observed = true
	if mutant.ConsentHash() == hash {
		t.Fatalf("proposed role observed flag did not alter consent hash")
	}

	// ConsentFields canonicalize proposed-role ordering even if a caller
	// constructs Decision with roles out of order.
	shuffled := first
	shuffled.ProposedRoles = []ProposedRole{first.ProposedRoles[1], first.ProposedRoles[0]}
	if shuffled.ConsentEvidence() != first.ConsentEvidence() {
		t.Fatalf("ConsentEvidence is not canonical over proposed role order")
	}

	// Manual missing configured ID still binds the exact ID in consent.
	manual := Resolve(Request{ConfiguredAgent: "ghost", Agents: defaultCatalog()})
	joinedManual := strings.Join(manual.ConsentFields(), "\n")
	if !strings.Contains(joinedManual, "routing_mode=manual") ||
		!strings.Contains(joinedManual, "routing_configured=ghost") ||
		!strings.Contains(joinedManual, "routing_agent=ghost") ||
		!strings.Contains(joinedManual, "routing_incomplete=true") {
		t.Fatalf("manual consent fields:\n%s", joinedManual)
	}
	if manual.ConsentHash() == hash {
		t.Fatalf("manual and auto decisions share hash")
	}
}

func TestManualEmptyConfiguredIsDefaultPrimaryNotAuto(t *testing.T) {
	dec := Resolve(Request{ConfiguredAgent: "", Intent: "implement feature", Agents: defaultCatalog()})
	if dec.Mode != ModeManual || dec.AgentID != "" || dec.AgentName != "default primary" {
		t.Fatalf("empty manual decision=%+v", dec)
	}
	if dec.Configured != "" {
		t.Fatalf("configured=%q", dec.Configured)
	}
	if dec.Incomplete || dec.Reason != "" {
		t.Fatalf("empty default primary should bind cleanly: %+v", dec)
	}
	if !strings.Contains(dec.Rationale, "Manual default primary") || !strings.Contains(dec.Rationale, "not auto-routed") {
		t.Fatalf("rationale=%q", dec.Rationale)
	}
	if !strings.Contains(strings.Join(dec.Evidence, "\n"), "no --agent override") {
		t.Fatalf("evidence=%v", dec.Evidence)
	}
	if len(dec.ProposedRoles) != 1 || !dec.ProposedRoles[0].Proposed || dec.ProposedRoles[0].Observed {
		t.Fatalf("proposed roles=%+v", dec.ProposedRoles)
	}
	joined := strings.Join(dec.ConsentFields(), "\n")
	if !strings.Contains(joined, "routing_mode=manual") || !strings.Contains(joined, "routing_agent_name=default primary") {
		t.Fatalf("consent fields:\n%s", joined)
	}
	// Whitespace-only is also the manual default primary, while trimmed
	// case-insensitive "auto" still routes automatically.
	if dec := Resolve(Request{ConfiguredAgent: "   ", Agents: defaultCatalog()}); dec.Mode != ModeManual || dec.AgentID != "" {
		t.Fatalf("whitespace manual=%+v", dec)
	}
	if dec := Resolve(Request{ConfiguredAgent: "  AUTO  ", Intent: "fix bug", Agents: defaultCatalog()}); dec.Mode != ModeAuto || dec.AgentID != "build" {
		t.Fatalf("trimmed auto=%+v", dec)
	}
}

func hasNonHex(s string) bool {
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return true
		}
	}
	return false
}
