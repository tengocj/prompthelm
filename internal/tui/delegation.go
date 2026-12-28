package tui

import (
	"fmt"
	"strings"

	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/routing"
)

// delegationEnabled resolves the effective delegation toggle. Settings loaded
// through Defaults/LoadService default to true; a nil service keeps the shipped
// default for lightweight fixtures.
func (m *Model) delegationEnabled() bool {
	if m.svc == nil {
		return true
	}
	return m.svc.Settings.Delegation
}

// delegationConcurrency returns the effective subagent concurrency limit
// (0 means use the OpenCode default).
func (m *Model) delegationConcurrency() int {
	if m.svc == nil {
		return 0
	}
	return m.svc.Settings.Concurrency
}

// delegationGuidance renders the capability-based delegation section appended
// to the execution prompt. It only emits a section when delegation is disabled
// or when routing has actionable guidance/specialists, so briefs executed in
// offline demo mode keep their historical prompt bytes.
func (m *Model) delegationGuidance() string {
	if !m.delegationEnabled() {
		return redact.Clean("## Delegation\n" +
			"Delegation is disabled for this run: execute directly with the primary agent only. " +
			"Do not spawn or delegate to subagents (do not call task or subagent tools). " +
			"Mark each step complete only from your own verified work.\n")
	}
	route := m.currentRouting()
	var roles []routing.ProposedRole
	seen := map[string]bool{}
	for _, r := range route.ProposedRoles {
		if r.Kind != "subagent" || strings.TrimSpace(r.AgentID) == "" {
			continue
		}
		key := r.Role + "\x00" + r.AgentID
		if seen[key] {
			continue
		}
		seen[key] = true
		roles = append(roles, r)
	}
	routingGuidance := strings.TrimSpace(route.ParallelGuidance)
	if len(roles) == 0 && routingGuidance == "" {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## Delegation\n")
	sb.WriteString("Capability-based delegation is enabled. Assign work only to matching discovered specialists and keep the primary agent responsible for integration and verification. ")
	sb.WriteString("Skip delegation for simple tasks that the primary agent can finish directly; avoid unnecessary subagents.\n")
	if len(roles) > 0 {
		sb.WriteString("Proposed specialist role assignments (from discovered OpenCode capabilities; proposed, not observed):\n")
		for _, r := range roles {
			line := fmt.Sprintf("- %s → %s", r.Role, r.AgentID)
			if name := strings.TrimSpace(r.AgentName); name != "" && !strings.EqualFold(name, r.AgentID) {
				line += " (" + name + ")"
			}
			if r.ReadOnly {
				line += " [read-only]"
			}
			sb.WriteString(redact.SanitizeLine(line) + "\n")
		}
		sb.WriteString("Use the matching specialist subagent for work that fits its role, keep distinct subagents on non-overlapping files or scopes, and do not delegate pre-existing uncommitted changes. ")
		sb.WriteString("If a listed specialist is unavailable, falls back, or fails to start, continue gracefully with the primary agent and report the fallback; never invent agents or roles.\n")
	} else {
		sb.WriteString("No matching specialist subagents were discovered. If delegation is unavailable, continue gracefully with the primary agent rather than guessing agent names.\n")
	}
	if routingGuidance != "" {
		sb.WriteString("Routing guidance: " + redact.SanitizeLine(routingGuidance) + "\n")
	}
	if conc := m.delegationConcurrency(); conc > 0 {
		fmt.Fprintf(&sb, "Run at most %d delegated subagent(s) concurrently (configured concurrency). ", conc)
	} else {
		sb.WriteString("No explicit subagent concurrency cap is configured (use the OpenCode default). ")
	}
	sb.WriteString("Wait for required delegated subagents to finish or fail explicitly before marking their step complete; emit [[PROMPTHELM_STEP_COMPLETE:<n>]] only after that step's required delegated work is terminal.\n")
	return redact.Clean(sb.String())
}

// appendDelegationGuidance appends the delegation section to an already
// rendered brief when applicable.
func (m *Model) appendDelegationGuidance(base string) string {
	guidance := m.delegationGuidance()
	if guidance == "" {
		return base
	}
	return strings.TrimRight(base, "\n") + "\n\n" + guidance
}
