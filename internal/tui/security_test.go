package tui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
	"github.com/prompthelm/prompthelm/internal/storage"
)

func TestWorkspaceSwitchAndResumeUseTargetPolicyAndClearContext(t *testing.T) {
	wsA := newProviderWorkspace(t)
	wsB := newProviderWorkspace(t)
	cfg := filepath.Join(t.TempDir(), "cfg")
	data := filepath.Join(t.TempDir(), "data")
	s := settings.Defaults()
	s.Planner = settings.PlannerDemo
	s.Trust(wsA)
	permAuto := settings.PermissionsAuto
	auto := true
	if err := settings.SaveProject(wsA, s, settings.Project{Version: 1, Permissions: &permAuto, AutoCommit: &auto}); err != nil {
		t.Fatal(err)
	}
	if err := settings.SaveGlobal(cfg, s); err != nil {
		t.Fatal(err)
	}
	m := New(Options{Paths: storage.Paths{ConfigDir: cfg, DataDir: data}, Workspace: wsA, NoColor: true, Now: time.Now})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	pump(m, m.Init())
	if m.svc.Settings.Permissions != settings.PermissionsAuto || !m.svc.Settings.AutoCommit {
		t.Fatalf("workspace A policy not loaded: %+v", m.svc.Settings)
	}

	// Resuming a run from workspace B must reload B's repository policy and
	// clear workspace-relative context selected for A.
	m.selected = map[string]bool{"calc.go": true}
	old := m.svc.NewRun(time.Now().Add(-time.Minute), true, "resume in B")
	old.Workspace = wsB
	old.Planner = settings.PlannerDemo
	old.ExecutorModel = "demo/synthetic"
	old.Prompt = "# Resume\n\nContinue."
	old.SessionID = "ses-b"
	old.Status = state.StatusCancelled
	old.Brief = &brief.Brief{Title: "Resume B", Objective: "Continue in B"}
	if _, _ = m.prepareResume(old); m.Mode() != ModeApproval {
		t.Fatalf("prepareResume mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if m.workspace != wsB {
		t.Fatalf("resume workspace=%q want %q", m.workspace, wsB)
	}
	if m.svc.Settings.Permissions != settings.PermissionsStandard || m.svc.Settings.AutoCommit {
		t.Fatalf("resume kept workspace A policy: %+v", m.svc.Settings)
	}
	if len(m.selected) != 0 {
		t.Fatalf("stale context selection survived workspace change: %+v", m.selected)
	}
	if view := plainView(m); !strings.Contains(strings.ToLower(view), "standard") || !strings.Contains(strings.ToLower(view), "git policy off (off by default") {
		t.Fatalf("approval does not show target workspace policy:\n%s", view)
	}

	// Switching back to A through the workspace editor clears selections and
	// restores A's trusted override policy.
	m.selected = map[string]bool{"calc.go": true}
	m.mode = ModeWorkspace
	m.editor.Reset()
	m.editor.SetValue(wsA)
	m.editor.Focus(true)
	sendAndPump(m, "enter")
	if m.Mode() != ModeApproval {
		t.Fatalf("workspace switch mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if m.workspace != wsA {
		t.Fatalf("switched workspace=%q want %q", m.workspace, wsA)
	}
	if len(m.selected) != 0 {
		t.Fatalf("context selection survived workspace switch: %+v", m.selected)
	}
	if m.svc.Settings.Permissions != settings.PermissionsAuto || !m.svc.Settings.AutoCommit {
		t.Fatalf("workspace A policy not restored: %+v", m.svc.Settings)
	}
}
