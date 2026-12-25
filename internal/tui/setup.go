package tui

import (
	"fmt"
	"strings"

	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/settings"
)

// clickZone records a clickable body row for mouse interaction. Y values are
// zero-based screen rows (header + rule occupy the first two rows).
type clickZone struct {
	Y0, Y1 int
	X0, X1 int
	Kind   string
	ID     string
	Index  int
}

func (m *Model) handsFreeEnabled() bool {
	switch m.handsFreeOverride {
	case 1:
		return true
	case -1:
		return false
	}
	return m.svc.Settings.HandsFree
}

func (m *Model) handsFreeScope() string {
	if m.handsFreeOverride != 0 {
		return "session"
	}
	if m.svc.Trusted && m.setProject.HandsFree != nil {
		return "repository"
	}
	return "global"
}

// gitPolicyLabel resolves the effective commit policy, keeping legacy
// auto_commit-only settings working.
func gitPolicyLabel(s settings.Settings) string {
	if s.GitPolicy != "" {
		return s.GitPolicy
	}
	if s.AutoCommit {
		return settings.GitPolicyEnd
	}
	return settings.GitPolicyOff
}

// handsFreeAssumption builds the explicit assumption used to auto-resolve a
// planned clarification round.
func (m *Model) handsFreeAssumption(questions []string) string {
	var clean []string
	for _, q := range questions {
		if t := strings.TrimSpace(redact.Clean(q)); t != "" {
			clean = append(clean, t)
		}
	}
	task := m.task
	if len(task) > 120 {
		task = task[:120] + "…"
	}
	if len(clean) == 0 {
		return "Use safe defaults, preserve existing behavior, and verify with the project's tests."
	}
	return fmt.Sprintf("Hands-free assumption for %q: use safe defaults for each question, preserve existing behavior, and verify with the project's tests. Questions: %s", task, strings.Join(clean, " | "))
}

func (m *Model) handsFreeSummary() string {
	stateLabel := onOff(m.handsFreeEnabled())
	return fmt.Sprintf("%s · scope %s", stateLabel, m.handsFreeScope())
}

// toggleHandsFree flips setup mode for the current session/run. When the
// toggled value matches the configured default, the session override clears
// so the visible scope returns to global/repository.
func (m *Model) toggleHandsFree() string {
	target := !m.handsFreeEnabled()
	override := 1
	if !target {
		override = -1
	}
	if target == m.svc.Settings.HandsFree {
		m.handsFreeOverride = 0
	} else {
		m.handsFreeOverride = override
	}
	if m.run != nil && !m.running {
		m.run.HandsFree = m.handsFreeEnabled()
	}
	if m.brief != nil {
		m.invalidateApproval("setup mode changed")
	}
	return "Setup mode: " + m.handsFreeSummary()
}

