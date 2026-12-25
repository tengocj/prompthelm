package tui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/routing"
	"github.com/prompthelm/prompthelm/internal/state"
)

// openCodeSignature identifies the probed OpenCode binary/capabilities so a
// later probe can mark a previously discovered agent catalog stale.
func openCodeSignature(oc executor.Capabilities) string {
	return strings.Join([]string{oc.Name, oc.Path, oc.Version, oc.Err}, "\x00")
}

// applyAgentDiscovery stores a fresh (or failed) agent catalog and records the
// OpenCode signature it belongs to. Failed discovery preserves any previous
// list for operator reference while marking the routing input as an error.
func (m *Model) applyAgentDiscovery(agents []executor.AgentInfo, err error) {
	m.agentsLoaded = true
	m.agentsStale = false
	m.agentsSig = openCodeSignature(m.openCode)
	if err != nil {
		m.agentsErr = redact.SanitizeLine(err.Error())
		if len(agents) > 0 {
			m.agents = agents
		} else if len(m.agents) == 0 {
			m.agents = nil
		}
		return
	}
	m.agentsErr = ""
	m.agents = agents
}

// routeIntent combines the approved brief intent (when available) with the
// task text so Auto routing classifies read-only vs build/parallel work from
// operator-authored intent rather than a hidden heuristic.
func (m *Model) routeIntent() string {
	var parts []string
	if m.brief != nil {
		if t := strings.TrimSpace(m.brief.Title); t != "" {
			parts = append(parts, t)
		}
		if o := strings.TrimSpace(m.brief.Objective); o != "" {
			parts = append(parts, o)
		}
		parts = append(parts, m.brief.Scope...)
		parts = append(parts, m.brief.Steps...)
		parts = append(parts, m.brief.Constraints...)
	}
	if len(parts) == 0 && strings.TrimSpace(m.task) != "" {
		parts = append(parts, m.task)
	}
	return redact.Clean(strings.Join(parts, "\n"))
}

// currentRouting resolves the effective executor agent decision deterministically
// from the saved choice, fresh discovery, and task intent. It never runs a
// subprocess. Offline/demo execution bypasses OpenCode discovery and routing
// entirely, including when a manual configured agent is preserved.
func (m *Model) currentRouting() routing.Decision {
	if m.isDemoExecution() {
		baseEvidence := []string{"execution=demo simulator (no OpenCode call)"}
		if routing.IsAuto(m.agent) {
			return routing.Decision{
				Configured: routing.ModeAuto,
				Mode:       routing.ModeFallback,
				Rationale:  "Offline demo execution uses the synthetic simulator; no OpenCode agent is invoked.",
				Evidence: append(baseEvidence,
					"configured agent=auto (capability routing bypassed for offline demo)"),
				Reason: "demo_simulator",
			}
		}
		configured := strings.TrimSpace(m.agent)
		dec := routing.Decision{
			Configured: configured,
			Mode:       routing.ModeManual,
			AgentID:    configured,
			Reason:     "demo_simulator",
		}
		if configured == "" {
			dec.AgentName = "default primary"
			dec.Evidence = append(baseEvidence,
				"configured agent=manual default primary (no --agent override; OpenCode not invoked for offline demo)")
			dec.Rationale = "Offline demo execution uses the synthetic simulator; manual OpenCode default primary preserved (no --agent override; OpenCode not invoked)."
		} else {
			safe := redact.SanitizeLine(configured)
			dec.Evidence = append(baseEvidence,
				"configured agent=manual "+safe+" (explicit choice preserved; OpenCode not invoked for offline demo)")
			dec.Rationale = "Offline demo execution uses the synthetic simulator; manual agent " + safe + " preserved (OpenCode not invoked)."
		}
		return dec
	}
	req := routing.Request{
		ConfiguredAgent: m.agent,
		Intent:          m.routeIntent(),
		Agents:          m.agents,
		Stale:           m.agentsStale,
	}
	if m.agentsErr != "" {
		req.DiscoveryErr = errors.New(m.agentsErr)
	} else if !m.agentsLoaded {
		if !m.openCode.Installed {
			req.DiscoveryErr = errors.New("OpenCode CLI not installed or not detected")
		} else {
			req.DiscoveryErr = errors.New("agent discovery has not completed yet")
		}
	}
	return routing.Resolve(req)
}

// routingPolicyLabel is the persisted run policy value ("auto" or "manual").
func routingPolicyLabel(configured string) string {
	if routing.IsAuto(configured) {
		return "auto"
	}
	return "manual"
}

// applyRoutingToRun records the routing decision and resolved agent on a run.
func applyRoutingToRun(run *state.Run, configured string, dec routing.Decision) {
	if run == nil {
		return
	}
	run.AgentName = dec.AgentID
	run.AgentPolicy = routingPolicyLabel(configured)
	run.AgentRationale = redact.Clean(dec.Rationale)
	run.RoutingEvidence = nil
	for _, e := range dec.Evidence {
		if t := strings.TrimSpace(redact.SanitizeLine(e)); t != "" {
			run.RoutingEvidence = append(run.RoutingEvidence, t)
		}
	}
	if len(run.RoutingEvidence) > 24 {
		run.RoutingEvidence = run.RoutingEvidence[:24]
	}
	run.ProposedRoles = nil
	for _, role := range dec.ProposedRoles {
		label := role.Role
		if role.AgentID != "" {
			label += "→" + role.AgentID
		}
		if role.Kind != "" {
			label += " (" + role.Kind
			if role.ReadOnly {
				label += ", read-only"
			}
			label += ")"
		}
		label += " [proposed, not observed]"
		run.ProposedRoles = append(run.ProposedRoles, redact.SanitizeLine(label))
	}
	if len(run.ProposedRoles) > 12 {
		run.ProposedRoles = run.ProposedRoles[:12]
	}
}

// routingAgentDisplay returns the compact Agent row value and a policy note.
func routingAgentDisplay(configured, demoModel string, dec routing.Decision) (value, note string) {
	agent := dec.AgentID
	name := ""
	if dec.AgentName != "" && dec.AgentName != dec.AgentID {
		name = " (" + dec.AgentName + ")"
	}
	if routing.IsAuto(configured) {
		switch dec.Mode {
		case routing.ModeAuto:
			return "auto → " + agent + name, " · policy auto (capability routing; change with g)"
		case routing.ModeFallback:
			if agent == "" {
				return "auto → OpenCode default primary" + name, " · policy auto fallback (" + dec.Reason + ")"
			}
			return "auto → " + agent + name, " · policy auto fallback (" + dec.Reason + ")"
		case routing.ModeAsk:
			return "auto → needs fresh agent choice", " · policy auto · " + dec.Reason
		default:
			if agent == "" {
				return "auto → (unresolved)", " · policy auto"
			}
			return "auto → " + agent + name, " · policy auto"
		}
	}
	if agent == "" {
		return "(default primary)", " · policy manual"
	}
	return agent + name, " · policy manual (explicit choice preserved)"
}

// routingApprovalLines renders the routing decision, rationale, evidence,
// proposed roles, and parallel guidance shown before execution. Proposed roles
// are labelled separately from observed activity.
func (m *Model) routingApprovalLines(width int, dec routing.Decision) []string {
	var out []string
	if strings.TrimSpace(dec.Rationale) != "" {
		lines := wrapPlain("Routing: "+redact.SanitizeLine(dec.Rationale), width)
		st := m.st.Text
		if dec.Incomplete {
			st = m.st.Warning
		}
		for _, l := range lines {
			out = append(out, st.Render(l))
		}
	}
	// Show all bounded evidence inline (the approval view scrolls); the same
	// 24-item bound is persisted on the run by applyRoutingToRun.
	const maxApprovalEvidence = 24
	cleanEv := make([]string, 0, len(dec.Evidence))
	for _, e := range dec.Evidence {
		if t := redact.SanitizeLine(strings.TrimSpace(e)); t != "" {
			cleanEv = append(cleanEv, t)
		}
	}
	shownEv := len(cleanEv)
	if shownEv > maxApprovalEvidence {
		shownEv = maxApprovalEvidence
	}
	for _, t := range cleanEv[:shownEv] {
		for _, l := range wrapPlain("Evidence: "+t, width) {
			out = append(out, m.st.Subtle.Render(l))
		}
	}
	if len(cleanEv) > shownEv {
		out = append(out, m.st.Subtle.Render(clipPlain(fmt.Sprintf("… %d more routing evidence item(s) recorded on the run", len(cleanEv)-shownEv), width)))
	}
	if len(dec.ProposedRoles) > 0 {
		parts := make([]string, 0, len(dec.ProposedRoles))
		for _, r := range dec.ProposedRoles {
			p := r.Role
			if r.AgentID != "" {
				p += "→" + r.AgentID
			}
			if r.Kind != "" {
				p += " (" + r.Kind + ")"
			}
			parts = append(parts, p)
		}
		for _, l := range wrapPlain("Proposed roles (planning suggestions, not observed activity): "+strings.Join(parts, " · "), width) {
			out = append(out, m.st.Muted.Render(l))
		}
	}
	if strings.TrimSpace(dec.ParallelGuidance) != "" {
		for _, l := range wrapPlain("Parallel guidance: "+redact.SanitizeLine(dec.ParallelGuidance), width) {
			out = append(out, m.st.Subtle.Render(l))
		}
	}
	return out
}

// routingStatusLine summarizes the routing decision for the home screen.
func (m *Model) routingStatusLine() string {
	if m.svc == nil {
		return ""
	}
	dec := m.currentRouting()
	if !routing.IsAuto(m.agent) {
		display := dec.AgentID
		if display == "" {
			display = "(default primary)"
		}
		if dec.Incomplete {
			return "Agent manual " + display + " · ▲ " + dec.Reason
		}
		return "Agent manual " + display
	}
	switch dec.Mode {
	case routing.ModeAuto:
		return "Agent auto → " + dec.AgentID + " · " + string(dec.Intent)
	case routing.ModeFallback:
		return "Agent auto → default primary · " + dec.Reason
	case routing.ModeAsk:
		return "Agent auto needs fresh choice · " + dec.Reason
	}
	return "Agent auto"
}

// routingRefreshNote explains discovery freshness for operators.
func routingRefreshNote(loaded, stale bool, errText string, at time.Time, now time.Time) string {
	if errText != "" {
		return "▲ discovery failed: " + redact.SanitizeLine(errText)
	}
	if !loaded {
		return "not discovered yet"
	}
	if stale {
		return "▲ discovery stale (OpenCode changed) — refresh before Auto routing"
	}
	if !at.IsZero() {
		return "discovered " + humanAge(now.Sub(at))
	}
	return "discovered"
}

func humanAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		return "just now"
	}
	return d.Round(time.Second).String() + " ago"
}
