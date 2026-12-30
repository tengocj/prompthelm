package tui

import (
	"strconv"
	"strings"

	"github.com/prompthelm/prompthelm/internal/keepawake"
)

// Keep-awake coordination
//
// PromptHelm may run overlapping workloads (a planner turn, a run, and its
// finalization) and also keeps the pre-existing manual queue `K` override.
// Workloads are tracked by stable IDs in a set so repeated start/end signals are
// idempotent and the owned caffeinate process is released only when no
// eligible workload needs it (or the preference is turned off).

func (m *Model) keepAwakeEnabled() bool {
	return m.svc != nil && m.svc.Settings.KeepAwake
}

func (m *Model) keepAwakeController() *keepawake.Controller {
	if m.qKeepAwakeCtl == nil {
		m.qKeepAwakeCtl = keepawake.New()
	}
	return m.qKeepAwakeCtl
}

func (m *Model) keepAwakeDesired() bool {
	if m.qKeepAwake {
		return true
	}
	return m.keepAwakeEnabled() && len(m.keepAwakeWorkloads) > 0
}

// reconcileKeepAwake brings the owned caffeinate process in line with the
// current preference, workload set, and manual override. It returns an
// operator note plus whether a start was attempted. Failures are attempted once
// per desired episode so a missing binary does not spawn/respawn in a loop.
func (m *Model) reconcileKeepAwake() (string, bool) {
	ctl := m.keepAwakeController()
	if m.keepAwakeDesired() {
		if ctl.Active() {
			m.keepAwakeAcquireTried = true
			return "", false
		}
		if m.keepAwakeAcquireTried {
			return "", false
		}
		ok, note := ctl.Start()
		m.keepAwakeAcquireTried = true
		if m.qKeepAwake && !ok {
			m.qKeepAwake = false
		}
		return note, true
	}
	m.keepAwakeAcquireTried = false
	if ctl.Active() {
		_ = ctl.Stop()
	}
	return "", false
}

// beginKeepAwakeWorkload registers an eligible workload. It is idempotent for
// repeated calls with the same ID. When automatic keep-awake is enabled and a
// start fails, the failure is surfaced in the persistent error line.
func (m *Model) beginKeepAwakeWorkload(id string) {
	if id == "" {
		return
	}
	if m.keepAwakeWorkloads == nil {
		m.keepAwakeWorkloads = map[string]bool{}
	}
	if m.keepAwakeWorkloads[id] {
		m.reconcileKeepAwake()
		return
	}
	m.keepAwakeWorkloads[id] = true
	note, attempted := m.reconcileKeepAwake()
	if attempted && m.keepAwakeEnabled() && !m.keepAwakeController().Active() && note != "" {
		m.errMsg = note
	}
}

// endKeepAwakeWorkload unregisters a workload and releases the assertion only
// after the last eligible workload has ended (unless a manual override holds).
func (m *Model) endKeepAwakeWorkload(id string) {
	if id == "" || m.keepAwakeWorkloads == nil {
		return
	}
	if !m.keepAwakeWorkloads[id] {
		return
	}
	delete(m.keepAwakeWorkloads, id)
	m.reconcileKeepAwake()
}

// cancelPlanningWorkload cancels an in-flight planning turn and releases its
// keep-awake workload entry. Callers that bump planID must do so after this.
func (m *Model) cancelPlanningWorkload() {
	if m.cancelPlan != nil {
		m.cancelPlan()
		m.cancelPlan = nil
	}
	if m.planID > 0 {
		m.endKeepAwakeWorkload("plan:" + strconv.Itoa(m.planID))
	}
}

// setKeepAwakeEnabled applies a runtime preference change and reconciles the
// assertion immediately, without restarting PromptHelm.
func (m *Model) setKeepAwakeEnabled(enabled bool) {
	if m.svc != nil {
		m.svc.Settings.KeepAwake = enabled
		m.svc.Global.KeepAwake = enabled
	}
	m.keepAwakeAcquireTried = false
	note, attempted := m.reconcileKeepAwake()
	if attempted && enabled && !m.keepAwakeController().Active() && note != "" {
		m.errMsg = note
	}
}

func (m *Model) keepAwakeVisible() bool {
	if m.keepAwakeEnabled() || m.qKeepAwake {
		return true
	}
	return m.qKeepAwakeCtl != nil && m.qKeepAwakeCtl.Active()
}

// keepAwakeStatusLine is the model-aware status text shown in settings, queue,
// and run views. It distinguishes automatic acquisition from the manual K
// override while preserving the controller's failure/unavailable diagnostics.
func (m *Model) keepAwakeStatusLine() string {
	ctl := m.keepAwakeController()
	line := ctl.StatusLine()
	if !ctl.Active() {
		return line
	}
	switch {
	case m.qKeepAwake:
		return strings.Replace(line, "keep-awake active (owned caffeinate -i)", "keep-awake active (manual · owned caffeinate -i)", 1)
	case m.keepAwakeEnabled() && len(m.keepAwakeWorkloads) > 0:
		return strings.Replace(line, "keep-awake active (owned caffeinate -i)", "keep-awake active (auto · owned caffeinate -i)", 1)
	}
	return line
}
