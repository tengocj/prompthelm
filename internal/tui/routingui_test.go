package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/planner"
	"github.com/prompthelm/prompthelm/internal/routing"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/storage"
)

func routingTestPerm(action, resource, effect string) executor.Permission {
	return executor.Permission{Action: action, Resource: resource, Effect: effect}
}

func routingTestCatalog() []executor.AgentInfo {
	return []executor.AgentInfo{
		{ID: "build", Name: "Build", Description: "Default build agent", Mode: "primary", Permissions: []executor.Permission{
			routingTestPerm("edit", "*", "allow"), routingTestPerm("shell", "*", "allow"), routingTestPerm("read", "*", "allow"),
		}},
		{ID: "plan", Name: "Plan", Description: "Read-only agent for exploring and planning", Mode: "primary", Permissions: []executor.Permission{
			routingTestPerm("edit", "*", "deny"), routingTestPerm("shell", "*", "allow"), routingTestPerm("read", "*", "allow"),
		}},
		{ID: "explore", Name: "Explore", Description: "Read-only search agent", Mode: "subagent", Permissions: []executor.Permission{
			routingTestPerm("edit", "*", "deny"), routingTestPerm("read", "*", "allow"),
		}},
		{ID: "general", Name: "General", Description: "General implementation subagent", Mode: "subagent", Permissions: []executor.Permission{
			routingTestPerm("edit", "*", "allow"), routingTestPerm("shell", "*", "allow"),
		}},
	}
}

// newRoutingTestModel builds a non-demo model (so OpenCode routing applies)
// with a fake discovered catalog and the offline demo planner available for
// approval-screen setup. It never runs real CLIs unless a test executes a
// returned command.
func newRoutingTestModel(t *testing.T) (*Model, string) {
	t.Helper()
	ws := newTestWorkspace(t)
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	m := New(Options{Paths: paths, Workspace: ws, NoColor: true, Now: time.Now})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.planner = settings.PlannerDemo
	m.model = "acme/demo-model"
	m.agent = settings.AgentAuto
	m.caps[settings.PlannerDemo] = planner.Capabilities{Name: "demo", Installed: true, AuthOK: true, Version: "offline"}
	m.mode = ModeHome
	m.svc.Trusted = true
	m.agents = routingTestCatalog()
	m.agentsLoaded = true
	m.agentsErr = ""
	m.agentsStale = false
	m.agentsSig = openCodeSignature(m.openCode)
	return m, ws
}

func routingPrepareApproval(t *testing.T, m *Model, title, objective string) {
	t.Helper()
	b := &brief.Brief{
		Title:              title,
		Objective:          objective,
		Steps:              []string{"Complete the requested change"},
		AcceptanceCriteria: []string{"The requested behavior is verified"},
	}
	b.Normalize()
	if err := b.Validate(); err != nil {
		t.Fatalf("brief validate: %v", err)
	}
	m.brief = b
	m.task = title
	m.approvalDirty = false
	m.approvalReason = ""
	m.prompt = m.executionPrompt()
	m.mode = ModeBrief
	m.enterApproval()
	if m.mode != ModeApproval {
		t.Fatalf("enter approval mode=%s err=%q", m.mode, m.errMsg)
	}
}

// routingApprovalFullView scrolls through the approval screen and returns the
// concatenated frames so wrapped content below the fold is verified as visible.
func routingApprovalFullView(t *testing.T, m *Model) string {
	t.Helper()
	m.approvalScroll = 0
	prev := plainView(m)
	all := prev
	for i := 0; i < 40; i++ {
		send(m, "pgdown")
		cur := plainView(m)
		if cur == prev {
			break
		}
		all += "\n" + cur
		prev = cur
	}
	m.approvalScroll = 0
	return all
}

func routingRowForID(rows []agentPickRow, id string) int {
	for i, r := range rows {
		if r.ID == id {
			return i
		}
	}
	return -1
}

func TestRoutingUIHomeAutoManualDefaultAndPicker(t *testing.T) {
	m, _ := newRoutingTestModel(t)

	// Auto + read-only intent selects the read-only primary and shows both the
	// compact and full Home Agent row plus the status line.
	m.task = "Review the architecture and report findings"
	route := m.currentRouting()
	if route.Mode != routing.ModeAuto || route.AgentID != "plan" {
		t.Fatalf("read-only auto route=%+v", route)
	}
	if status := m.routingStatusLine(); !strings.Contains(status, "Agent auto → plan") || !strings.Contains(status, string(routing.IntentReadOnly)) {
		t.Fatalf("routing status=%q", status)
	}
	home := plainView(m)
	if !strings.Contains(home, "auto → plan") || !strings.Contains(home, "policy auto") {
		t.Fatalf("home missing auto route:\n%s", home)
	}
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	assertFrameBounds(t, m)
	compact := plainView(m)
	if !strings.Contains(compact, "Agent") || !strings.Contains(compact, "auto → plan") || !strings.Contains(compact, "auto") {
		t.Fatalf("compact home missing auto route:\n%s", compact)
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	// Auto + implementation intent selects the build-capable primary.
	m.task = "Implement the feature and fix the bug"
	route = m.currentRouting()
	if route.Mode != routing.ModeAuto || route.AgentID != "build" {
		t.Fatalf("build auto route=%+v", route)
	}
	if home := plainView(m); !strings.Contains(home, "auto → build") {
		t.Fatalf("home missing build route:\n%s", home)
	}

	// Explicit manual override is preserved exactly, never auto-routed.
	m.agent = "plan"
	route = m.currentRouting()
	if route.Mode != routing.ModeManual || route.AgentID != "plan" {
		t.Fatalf("manual override route=%+v", route)
	}
	if status := m.routingStatusLine(); !strings.Contains(status, "Agent manual plan") || strings.Contains(status, "auto") {
		t.Fatalf("manual status=%q", status)
	}
	if home := plainView(m); !strings.Contains(home, "plan") || !strings.Contains(home, "policy manual") {
		t.Fatalf("home missing manual route:\n%s", home)
	}

	// Manual missing agent still preserves the exact ID with a warning.
	m.agent = "ghost"
	route = m.currentRouting()
	if route.Mode != routing.ModeManual || route.AgentID != "ghost" || !route.Incomplete || route.Reason != routing.ReasonConfiguredMissing {
		t.Fatalf("missing manual route=%+v", route)
	}
	if status := m.routingStatusLine(); !strings.Contains(status, "Agent manual ghost") || !strings.Contains(status, "configured_agent_missing") {
		t.Fatalf("missing manual status=%q", status)
	}

	// Empty is the manual OpenCode default primary (no --agent override).
	m.agent = ""
	route = m.currentRouting()
	if route.Mode != routing.ModeManual || route.AgentID != "" || route.AgentName != "default primary" {
		t.Fatalf("default primary route=%+v", route)
	}
	if home := plainView(m); !strings.Contains(home, "(default primary)") || !strings.Contains(home, "policy manual") {
		t.Fatalf("home missing default primary:\n%s", home)
	}

	// Picker rows lead with Auto and the manual default primary; choosing
	// persists empty distinctly from Auto and from an explicit agent.
	m.agent = settings.AgentAuto
	m.pickerReturn = ModeHome
	m.openAgentPicker(ModeHome)
	rows := m.agentPickRows()
	if len(rows) != 2+len(m.agents) || rows[0].ID != settings.AgentAuto || rows[1].ID != "" {
		t.Fatalf("picker rows=%+v", rows)
	}
	if !strings.Contains(rows[0].Name, "Auto") || !strings.Contains(rows[1].Name, "default primary") {
		t.Fatalf("picker row labels=%+v", rows[:2])
	}
	if m.agentPickIdx != 0 {
		t.Fatalf("auto row not selected: idx=%d", m.agentPickIdx)
	}
	pickerView := plainView(m)
	assertFrameBounds(t, m)
	if !strings.Contains(pickerView, "Auto (capability routing)") || !strings.Contains(pickerView, "(default primary)") {
		t.Fatalf("picker view missing Auto/default rows:\n%s", pickerView)
	}
	sendAndPump(m, "down", "enter")
	if m.mode != ModeHome || m.agent != "" {
		t.Fatalf("picker default choose mode=%s agent=%q status=%q err=%q", m.mode, m.agent, m.status, m.errMsg)
	}
	if m.svc.Settings.ExecutorAgent != "" {
		t.Fatalf("active setting=%q", m.svc.Settings.ExecutorAgent)
	}
	loaded, err := settings.LoadGlobal(m.opt.Paths.ConfigDir)
	if err != nil {
		t.Fatalf("reload settings: %v", err)
	}
	if loaded.ExecutorAgent != "" {
		t.Fatalf("explicit manual default did not round-trip: %q", loaded.ExecutorAgent)
	}
	if loadedJSON := settings.Defaults(); loadedJSON.ExecutorAgent != settings.AgentAuto {
		t.Fatalf("defaults agent=%q", loadedJSON.ExecutorAgent)
	}

	// Choose an explicit discovered agent; reopening the picker highlights it.
	m.pickerReturn = ModeHome
	m.openAgentPicker(ModeHome)
	rows = m.agentPickRows()
	buildIdx := routingRowForID(rows, "build")
	if buildIdx < 2 {
		t.Fatalf("build row missing: %+v", rows)
	}
	m.agentPickIdx = buildIdx
	if _, _ = m.chooseAgent(rows); m.agent != "build" || m.mode != ModeHome {
		t.Fatalf("choose build agent=%q mode=%s err=%q", m.agent, m.mode, m.errMsg)
	}
	loaded, err = settings.LoadGlobal(m.opt.Paths.ConfigDir)
	if err != nil {
		t.Fatalf("reload settings: %v", err)
	}
	if loaded.ExecutorAgent != "build" {
		t.Fatalf("explicit agent did not persist: %q", loaded.ExecutorAgent)
	}
	m.openAgentPicker(ModeHome)
	if m.agentPickIdx != buildIdx {
		t.Fatalf("reopen picker selected idx=%d want %d", m.agentPickIdx, buildIdx)
	}
}

func TestRoutingUIFreshApprovalEvidenceConsentAndLaunch(t *testing.T) {
	m, _ := newRoutingTestModel(t)
	m.task = "Review the architecture and report findings"
	routingPrepareApproval(t, m, "Architecture review", "Review the architecture and report findings")
	decision := m.currentRouting()
	if decision.Mode != routing.ModeAuto || decision.AgentID != "plan" {
		t.Fatalf("approval routing=%+v", decision)
	}
	view := routingApprovalFullView(t, m)
	if !strings.Contains(view, "Routing decision (proposed before execution)") ||
		!strings.Contains(view, "Routing:") ||
		!strings.Contains(view, "Evidence:") ||
		!strings.Contains(view, "Proposed roles (planning suggestions, not observed activity)") ||
		!strings.Contains(view, "Parallel guidance:") {
		t.Fatalf("approval view missing routing evidence:\n%s", view)
	}
	if !strings.Contains(view, "Agent auto → plan (Plan) · auto") {
		t.Fatalf("approval view missing resolved agent:\n%s", view)
	}
	if m.approvalHash == "" {
		t.Fatal("approval hash missing")
	}
	fp := m.approvalFingerprint()
	if fp != m.approvalHash {
		t.Fatalf("approval hash changed unexpectedly: hash=%s fp=%s", m.approvalHash, fp)
	}

	// Routing policy/evidence is bound into the fingerprint: discovery state
	// or a chosen agent invalidates the reviewed approval.
	m.agentsStale = true
	if m.approvalFingerprint() == fp {
		t.Fatal("stale discovery did not change approval fingerprint")
	}
	m.agentsStale = false
	m.agent = "build"
	if m.approvalFingerprint() == fp {
		t.Fatal("agent override did not change approval fingerprint")
	}
	m.agent = settings.AgentAuto
	if m.approvalFingerprint() != fp {
		t.Fatal("restoring auto route changed approval fingerprint")
	}

	// Picker change from the approval screen marks approval dirty and requires
	// reconfirmation; switching back and re-entering approval binds the route.
	m.pickerReturn = ModeApproval
	m.openAgentPicker(ModeApproval)
	rows := m.agentPickRows()
	m.agentPickIdx = routingRowForID(rows, "build")
	if _, _ = m.chooseAgent(rows); m.agent != "build" || m.mode != ModeApproval || !m.approvalDirty {
		t.Fatalf("approval picker change: agent=%q mode=%s dirty=%v reason=%q", m.agent, m.mode, m.approvalDirty, m.approvalReason)
	}
	if m.approvalReason != "executor agent changed" {
		t.Fatalf("invalidation reason=%q", m.approvalReason)
	}
	if !strings.Contains(plainView(m), "Changed since last review") {
		t.Fatalf("approval dirty notice missing:\n%s", plainView(m))
	}

	// Fresh approval + enter launches with the resolved agent and persists
	// routing rationale, evidence, proposed roles, and the consent hash.
	m.agent = settings.AgentAuto
	routingPrepareApproval(t, m, "Architecture review", "Review the architecture and report findings")
	approvedHash := m.approvalHash
	send(m, "enter")
	if !m.running || m.mode != ModeRunning || m.run == nil {
		t.Fatalf("approval did not launch: running=%v mode=%s run=%+v err=%q", m.running, m.mode, m.run, m.errMsg)
	}
	run := m.run
	if run.AgentName != "plan" || run.AgentPolicy != "auto" {
		t.Fatalf("run routing agent=%q policy=%q", run.AgentName, run.AgentPolicy)
	}
	if !strings.Contains(run.AgentRationale, "read-only") {
		t.Fatalf("run rationale=%q", run.AgentRationale)
	}
	if len(run.RoutingEvidence) == 0 || !strings.Contains(strings.Join(run.RoutingEvidence, "\n"), "selected plan") {
		t.Fatalf("run routing evidence=%v", run.RoutingEvidence)
	}
	if len(run.ProposedRoles) == 0 {
		t.Fatal("run proposed roles missing")
	}
	for _, role := range run.ProposedRoles {
		if !strings.Contains(role, "[proposed, not observed]") {
			t.Fatalf("proposed role missing disclaimer: %q", role)
		}
	}
	if run.ApprovalHash == "" || run.ApprovalHash != approvedHash {
		t.Fatalf("run approval hash=%q want %q", run.ApprovalHash, approvedHash)
	}
	if run.RootAgentID != "executor:plan" {
		t.Fatalf("root agent id=%q", run.RootAgentID)
	}
}

func TestRoutingUIAskNeverSilentlyLaunchesAndDiscoveryErrorFallsBack(t *testing.T) {
	t.Run("stale discovery blocks approval until fresh discovery", func(t *testing.T) {
		m, _ := newRoutingTestModel(t)
		m.agentsStale = true
		m.task = "Implement feature and add tests"
		routingPrepareApproval(t, m, "Implement feature", "Implement feature and add tests")
		route := m.currentRouting()
		if route.Mode != routing.ModeAsk || route.Reason != routing.ReasonDiscoveryStale {
			t.Fatalf("stale route=%+v", route)
		}
		before := m.approvalHash
		cmd := send(m, "enter")
		if cmd == nil {
			t.Fatal("expected discovery refresh command")
		}
		if m.running || m.run != nil && m.run.Status == "running" {
			t.Fatalf("stale auto route launched work: running=%v run=%+v", m.running, m.run)
		}
		if m.mode != ModeApproval || !m.approvalDirty || m.approvalReason != "auto agent routing needs fresh discovery" {
			t.Fatalf("stale approval state: mode=%s dirty=%v reason=%q", m.mode, m.approvalDirty, m.approvalReason)
		}
		if !strings.Contains(m.errMsg, "discovery_stale") || !strings.Contains(m.errMsg, "needs fresh discovery") {
			t.Fatalf("stale error=%q", m.errMsg)
		}
		if m.approvalHash != before {
			t.Fatalf("hash changed before fresh discovery: %q -> %q", before, m.approvalHash)
		}
		if home := plainView(m); !strings.Contains(home, "auto → needs fresh agent choice") {
			// Approval view, not home; check routing status helper directly.
			if status := m.routingStatusLine(); !strings.Contains(status, "needs fresh choice") || !strings.Contains(status, "discovery_stale") {
				t.Fatalf("stale status=%q", status)
			}
		}
	})

	t.Run("empty fresh catalog asks and refreshes before launching", func(t *testing.T) {
		m, _ := newRoutingTestModel(t)
		m.agents = nil
		m.agentsLoaded = true
		m.task = "Review the architecture"
		routingPrepareApproval(t, m, "Architecture review", "Review the architecture")
		route := m.currentRouting()
		if route.Mode != routing.ModeAsk || route.Reason != routing.ReasonNoAgents {
			t.Fatalf("empty catalog route=%+v", route)
		}
		_ = send(m, "enter")
		if m.running || m.mode != ModeApproval {
			t.Fatalf("empty catalog launched work: running=%v mode=%s err=%q", m.running, m.mode, m.errMsg)
		}
		if !strings.Contains(m.errMsg, "no_agents") {
			t.Fatalf("empty catalog error=%q", m.errMsg)
		}
		// Fresh discovery arrives (request-id matched): routing resolves and a
		// second explicit enter launches the resolved agent.
		m.Update(agentsDoneMsg{agents: routingTestCatalog(), reqID: m.agentsReq})
		if m.agentsErr != "" || m.agentsStale || !m.agentsLoaded {
			t.Fatalf("discovery not fresh: err=%q stale=%v loaded=%v", m.agentsErr, m.agentsStale, m.agentsLoaded)
		}
		if route := m.currentRouting(); route.Mode != routing.ModeAuto || route.AgentID != "plan" {
			t.Fatalf("fresh route=%+v", route)
		}
		m.enterApproval() // rebind reviewed decision
		send(m, "enter")
		if !m.running || m.run == nil || m.run.AgentName != "plan" || m.run.AgentPolicy != "auto" {
			t.Fatalf("fresh approval launch: running=%v run=%+v err=%q", m.running, m.run, m.errMsg)
		}
	})

	t.Run("subagent-only discovery asks and never forces subagent", func(t *testing.T) {
		m, _ := newRoutingTestModel(t)
		m.agents = []executor.AgentInfo{
			{ID: "explore", Name: "Explore", Description: "Read-only search", Mode: "subagent", Permissions: []executor.Permission{routingTestPerm("edit", "*", "deny")}},
			{ID: "general", Name: "General", Mode: "subagent", Permissions: []executor.Permission{routingTestPerm("edit", "*", "allow")}},
		}
		m.task = "Implement feature"
		routingPrepareApproval(t, m, "Feature", "Implement feature")
		route := m.currentRouting()
		if route.Mode != routing.ModeAsk || route.Reason != routing.ReasonOnlySubagentCandidates {
			t.Fatalf("subagent route=%+v", route)
		}
		_ = send(m, "enter")
		if m.running || m.mode != ModeApproval || !strings.Contains(m.errMsg, "only_subagent_candidates") {
			t.Fatalf("subagent-only launched: running=%v mode=%s err=%q", m.running, m.mode, m.errMsg)
		}
		if m.run != nil && (m.run.AgentName == "explore" || m.run.AgentName == "general") {
			t.Fatalf("subagent forced as primary: %q", m.run.AgentName)
		}
	})

	t.Run("discovery error falls back to default primary without --agent", func(t *testing.T) {
		m, _ := newRoutingTestModel(t)
		m.agentsErr = "opencode debug agents failed"
		m.task = "Implement feature"
		route := m.currentRouting()
		if route.Mode != routing.ModeFallback || route.AgentID != "" || route.Reason != routing.ReasonDiscoveryError {
			t.Fatalf("fallback route=%+v", route)
		}
		if status := m.routingStatusLine(); !strings.Contains(status, "default primary") || !strings.Contains(status, "discovery_error") {
			t.Fatalf("fallback status=%q", status)
		}
		if home := plainView(m); !strings.Contains(home, "auto → OpenCode default primary") || !strings.Contains(home, "auto fallback") {
			t.Fatalf("fallback home missing:\n%s", home)
		}
		routingPrepareApproval(t, m, "Feature", "Implement feature")
		view := routingApprovalFullView(t, m)
		if !strings.Contains(view, "discovery failed") && !strings.Contains(view, "opencode debug agents failed") {
			t.Fatalf("fallback approval evidence missing:\n%s", view)
		}
		send(m, "enter")
		if !m.running || m.run == nil {
			t.Fatalf("fallback launch failed: running=%v err=%q", m.running, m.errMsg)
		}
		if m.run.AgentName != "" || m.run.AgentPolicy != "auto" || m.run.RootAgentID != "executor:executor" {
			t.Fatalf("fallback run routing: agent=%q policy=%q root=%q", m.run.AgentName, m.run.AgentPolicy, m.run.RootAgentID)
		}
		if !strings.Contains(strings.Join(m.run.RoutingEvidence, "\n"), "opencode debug agents failed") {
			t.Fatalf("fallback run evidence=%v", m.run.RoutingEvidence)
		}
	})

	t.Run("provider change after discovery marks catalog stale", func(t *testing.T) {
		m, _ := newRoutingTestModel(t)
		m.agentsStale = false
		m.agentsSig = openCodeSignature(m.openCode)
		m.openCode = executor.Capabilities{Name: "opencode", Installed: true, Version: "1.0"}
		m.agentsSig = openCodeSignature(m.openCode)
		m.Update(probeDoneMsg{openCode: executor.Capabilities{Name: "opencode", Installed: true, Version: "2.0"}})
		if !m.agentsStale {
			t.Fatal("provider change did not mark discovery stale")
		}
		if route := m.currentRouting(); route.Mode != routing.ModeAsk || route.Reason != routing.ReasonDiscoveryStale {
			t.Fatalf("provider change route=%+v", route)
		}
	})
}

func TestRoutingUIMissingOpenCodeProviderFallsBackExplicitly(t *testing.T) {
	m, _ := newRoutingTestModel(t)
	m.openCode = executor.Capabilities{Name: "opencode", Installed: false, Err: "opencode not found on PATH"}
	m.agents = nil
	m.agentsLoaded = false
	m.agentsErr = ""
	m.task = "Implement the feature and add tests"
	route := m.currentRouting()
	if route.Mode != routing.ModeFallback || route.AgentID != "" || route.Reason != routing.ReasonDiscoveryError {
		t.Fatalf("missing provider route=%+v", route)
	}
	if home := plainView(m); !strings.Contains(home, "auto → OpenCode default primary") || !strings.Contains(home, "auto fallback") {
		t.Fatalf("missing provider home fallback absent:\n%s", home)
	}
	if !strings.Contains(m.routingStatusLine(), "default primary") {
		t.Fatalf("missing provider status=%q", m.routingStatusLine())
	}
	routingPrepareApproval(t, m, "Feature", "Implement the feature and add tests")
	view := routingApprovalFullView(t, m)
	if !strings.Contains(view, "OpenCode CLI not installed") {
		t.Fatalf("missing provider approval evidence absent:\n%s", view)
	}
	send(m, "enter")
	if !m.running || m.run == nil {
		t.Fatalf("fallback launch failed: running=%v err=%q", m.running, m.errMsg)
	}
	if m.run.AgentName != "" || m.run.AgentPolicy != "auto" || m.run.RootAgentID != "executor:executor" {
		t.Fatalf("missing provider run routing: agent=%q policy=%q root=%q", m.run.AgentName, m.run.AgentPolicy, m.run.RootAgentID)
	}
	if !strings.Contains(strings.Join(m.run.RoutingEvidence, "\n"), "OpenCode CLI not installed") {
		t.Fatalf("missing provider run evidence=%v", m.run.RoutingEvidence)
	}
}

func TestRoutingUIDemoBypassAndSmallFrames(t *testing.T) {
	t.Setenv("PROMPTHELM_DEMO_PACE", "1ms")
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	m.agent = settings.AgentAuto
	route := m.currentRouting()
	if route.Mode != routing.ModeFallback || route.Reason != "demo_simulator" || route.AgentID != "" {
		t.Fatalf("demo bypass route=%+v", route)
	}
	if status := m.routingStatusLine(); !strings.Contains(status, "default primary") || !strings.Contains(status, "demo_simulator") {
		t.Fatalf("demo status=%q", status)
	}
	home := plainView(m)
	if !strings.Contains(home, "auto → OpenCode default primary") || !strings.Contains(home, "demo_simulator") {
		t.Fatalf("demo home missing bypass:\n%s", home)
	}
	for _, size := range [][2]int{{64, 20}, {80, 24}, {120, 40}, {250, 32}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		assertFrameBounds(t, m)
		v := plainView(m)
		if !strings.Contains(v, "auto → OpenCode default primary") || !strings.Contains(v, "auto") {
			t.Fatalf("%dx%d demo home missing agent route:\n%s", size[0], size[1], v)
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	routingPrepareApproval(t, m, "Demo task", "Add a safe divide helper")
	view := routingApprovalFullView(t, m)
	if !strings.Contains(view, "Offline demo execution uses the synthetic simulator") ||
		!strings.Contains(view, "execution=demo simulator (no OpenCode call)") {
		t.Fatalf("demo approval view missing bypass evidence:\n%s", view)
	}
	// Demo launch records the routing policy and evidence but passes no agent.
	send(m, "enter")
	if !m.running || m.run == nil {
		t.Fatalf("demo approval did not launch: running=%v err=%q", m.running, m.errMsg)
	}
	if m.run.AgentPolicy != "auto" || m.run.AgentName != "" {
		t.Fatalf("demo run routing agent=%q policy=%q", m.run.AgentName, m.run.AgentPolicy)
	}
	if !strings.Contains(m.run.AgentRationale, "synthetic simulator") {
		t.Fatalf("demo run rationale=%q", m.run.AgentRationale)
	}
}

func TestRoutingUIManualDefaultPrimaryCopy(t *testing.T) {
	m, _ := newRoutingTestModel(t)
	m.agent = ""
	route := m.currentRouting()
	if route.Mode != routing.ModeManual || route.AgentID != "" || route.AgentName != "default primary" || route.Incomplete {
		t.Fatalf("default primary route=%+v", route)
	}
	value, note := routingAgentDisplay(m.agent, "demo/synthetic", route)
	if value != "(default primary)" || !strings.Contains(note, "policy manual") {
		t.Fatalf("routingAgentDisplay default primary value=%q note=%q", value, note)
	}
	if status := m.routingStatusLine(); status != "Agent manual (default primary)" {
		t.Fatalf("default primary status=%q", status)
	}
	home := plainView(m)
	if !strings.Contains(home, "(default primary)") || !strings.Contains(home, "policy manual") || strings.Contains(home, "(default agent)") {
		t.Fatalf("home default primary copy:\n%s", home)
	}
	routingPrepareApproval(t, m, "Default primary review", "Review the architecture")
	view := routingApprovalFullView(t, m)
	if !strings.Contains(view, "(default primary)") || strings.Contains(view, "(default agent)") {
		t.Fatalf("approval default primary copy:\n%s", view)
	}
	// Explicit missing manual choice keeps its warning copy.
	m.agent = "ghost"
	route = m.currentRouting()
	if value, note := routingAgentDisplay(m.agent, "demo/synthetic", route); value != "ghost" || !strings.Contains(note, "policy manual") {
		t.Fatalf("manual ghost display value=%q note=%q", value, note)
	}
	if status := m.routingStatusLine(); !strings.Contains(status, "Agent manual ghost") || !strings.Contains(status, "configured_agent_missing") {
		t.Fatalf("manual ghost status=%q", status)
	}
}

func TestRoutingUIDemoManualAgentBypassesDiscovery(t *testing.T) {
	t.Setenv("PROMPTHELM_DEMO_PACE", "1ms")
	for _, tc := range []struct {
		name        string
		agent       string
		wantAgentID string
		wantAgentNm string
		wantDisplay string
	}{
		{"explicit manual agent", "ghost", "ghost", "", "ghost"},
		{"manual default primary", "", "", "default primary", "(default primary)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := newTestModel(t, true)
			pump(m, m.Init())
			m.agent = tc.agent
			m.agents = nil
			m.agentsLoaded = false
			m.agentsErr = "discovery failed: boom"
			m.agentsStale = true
			m.openCode = executor.Capabilities{Name: "opencode", Installed: false, Err: "opencode not found"}
			route := m.currentRouting()
			if route.Mode != routing.ModeManual || route.AgentID != tc.wantAgentID ||
				route.AgentName != tc.wantAgentNm || route.Incomplete || route.Reason != "demo_simulator" {
				t.Fatalf("demo manual route=%+v", route)
			}
			joined := strings.Join(route.Evidence, "\n")
			if !strings.Contains(joined, "no OpenCode call") || strings.Contains(joined, "discovery failed") || strings.Contains(joined, "stale") {
				t.Fatalf("demo manual evidence used discovery: %v", route.Evidence)
			}
			value, note := routingAgentDisplay(m.agent, "demo/synthetic", route)
			if value != tc.wantDisplay || !strings.Contains(note, "policy manual") {
				t.Fatalf("demo manual display value=%q note=%q", value, note)
			}
			if status := m.routingStatusLine(); !strings.Contains(status, "Agent manual "+tc.wantDisplay) || strings.Contains(status, "demo_simulator") {
				t.Fatalf("demo manual status=%q", status)
			}
			home := plainView(m)
			if !strings.Contains(home, tc.wantDisplay) || !strings.Contains(home, "policy manual") || strings.Contains(home, "demo_simulator") {
				t.Fatalf("demo manual home:\n%s", home)
			}
			routingPrepareApproval(t, m, "Demo manual task", "Add a safe divide helper")
			view := routingApprovalFullView(t, m)
			if !strings.Contains(view, "Offline demo execution uses the synthetic simulator") ||
				strings.Contains(view, "discovery failed") || strings.Contains(view, "missing from fresh discovery") {
				t.Fatalf("demo manual approval leaked discovery warning:\n%s", view)
			}
			send(m, "enter")
			if !m.running || m.run == nil {
				t.Fatalf("demo manual approval did not launch: running=%v err=%q", m.running, m.errMsg)
			}
			if m.run.AgentPolicy != "manual" || m.run.AgentName != tc.wantAgentID {
				t.Fatalf("demo manual run agent=%q policy=%q", m.run.AgentName, m.run.AgentPolicy)
			}
			if runEv := strings.Join(m.run.RoutingEvidence, "\n"); !strings.Contains(runEv, "no OpenCode call") || strings.Contains(runEv, "discovery failed") {
				t.Fatalf("demo manual run evidence=%v", m.run.RoutingEvidence)
			}
		})
	}
}

func TestRoutingApprovalShowsAllBoundedEvidence(t *testing.T) {
	m, _ := newRoutingTestModel(t)
	m.task = "Review the architecture and report findings"
	routingPrepareApproval(t, m, "Architecture review", "Review the architecture and report findings")
	dec := m.currentRouting()
	if len(dec.Evidence) <= 2 {
		t.Fatalf("expected more than two evidence rows, got %v", dec.Evidence)
	}
	direct := strings.Join(m.routingApprovalLines(240, dec), "\n")
	for _, e := range dec.Evidence {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if !strings.Contains(direct, e) {
			t.Fatalf("routing evidence %q hidden from approval:\n%s", e, direct)
		}
	}
	if strings.Contains(direct, "more routing evidence item(s)") {
		t.Fatalf("unexpected evidence truncation for %d rows:\n%s", len(dec.Evidence), direct)
	}
	view := routingApprovalFullView(t, m)
	for _, want := range []string{"Evidence:", "selected plan: score=", "auto primary filter:"} {
		if !strings.Contains(view, want) {
			t.Fatalf("scrollable approval view missing %q:\n%s", want, view)
		}
	}
	many := dec
	many.Evidence = make([]string, 0, 30)
	for i := 0; i < 30; i++ {
		many.Evidence = append(many.Evidence, fmt.Sprintf("evidence-item-%02d", i))
	}
	lines := strings.Join(m.routingApprovalLines(240, many), "\n")
	for i := 0; i < 24; i++ {
		if want := fmt.Sprintf("evidence-item-%02d", i); !strings.Contains(lines, want) {
			t.Fatalf("bounded evidence %q missing:\n%s", want, lines)
		}
	}
	for i := 24; i < 30; i++ {
		if extra := fmt.Sprintf("evidence-item-%02d", i); strings.Contains(lines, extra) {
			t.Fatalf("evidence %q beyond bound rendered:\n%s", extra, lines)
		}
	}
	if !strings.Contains(lines, "… 6 more routing evidence item(s) recorded on the run") {
		t.Fatalf("evidence overflow indicator missing:\n%s", lines)
	}
	if len(many.Evidence) != 30 {
		t.Fatalf("rendering mutated evidence: %d", len(many.Evidence))
	}
}
