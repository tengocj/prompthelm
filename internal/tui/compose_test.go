package tui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/app"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/storage"
)

func TestComposeHomeShowsPlannerProductsDestinationAndPlanAtNarrowSize(t *testing.T) {
	m, ws := newTestModel(t, true)
	pump(m, m.Init())
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	view := plainView(m)
	for _, want := range []string{
		"What should we build?", "[Plan]", "Planner", "Executor", "OpenCode",
		"Workspace", "Model", "Agent", "Context", "Policy", "permissions", "Git mode", "Data",
		"enter plan", "Add a safe divide helper",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("home 64x20 missing %q:\n%s", want, view)
		}
	}
	if !strings.Contains(view, displayWorkspacePath(ws)) && !strings.Contains(view, filepath.Base(ws)) {
		t.Errorf("home does not show workspace %q:\n%s", ws, view)
	}
	assertFrameBounds(t, m)

	// Provider product labels are explicit for both real planners.
	m.planner = settings.PlannerCodex
	if got := plainView(m); !strings.Contains(got, "OpenAI via Codex") {
		t.Errorf("home missing OpenAI via Codex:\n%s", got)
	}
	m.planner = settings.PlannerClaude
	if got := plainView(m); !strings.Contains(got, "Anthropic via Claude") {
		t.Errorf("home missing Anthropic via Claude:\n%s", got)
	}

	// The visible Plan action is a real click target and starts planning.
	m.planner = settings.PlannerDemo
	m.mode = ModeHome
	m.composer.SetValue("Add a safe divide helper to the calculator")
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	_ = plainView(m)
	var planZone *clickZone
	for i := range m.actionZones {
		if m.actionZones[i].ID == "enter" {
			z := m.actionZones[i]
			planZone = &z
		}
	}
	if planZone == nil {
		t.Fatalf("Plan click target missing at 64x20: %+v", m.actionZones)
	}
	m.Update(tea.MouseMsg{X: planZone.X0 + 1, Y: planZone.Y0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.Mode() != ModeThinking && m.Mode() != ModeQuestions {
		t.Fatalf("clicking Plan mode=%s", m.Mode())
	}
}

func TestComposeDraftPreservedOnEscNavigationAndRestart(t *testing.T) {
	ws := newTestWorkspace(t)
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	m := New(Options{Paths: paths, Workspace: ws, NoColor: true, Now: time.Now})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.mode = ModeHome
	m.composer.Reset()
	m.composer.Focus(true)

	send(m, "keep this rough idea")
	if got := storage.LoadDraft(paths); !strings.Contains(got, "keep this rough idea") {
		t.Fatalf("draft not persisted while typing: %q", got)
	}
	sendAndPump(m, "esc")
	if m.Mode() != ModeHome || !strings.Contains(m.composer.Value(), "keep this rough idea") {
		t.Fatalf("esc discarded draft: mode=%s value=%q status=%q", m.Mode(), m.composer.Value(), m.status)
	}
	// Navigating away and back preserves the draft.
	sendAndPump(m, "/help", "enter")
	sendAndPump(m, "esc")
	if !strings.Contains(m.composer.Value(), "keep this rough idea") {
		t.Fatalf("navigation discarded draft: %q", m.composer.Value())
	}

	// A fresh process restores the draft.
	m2 := New(Options{Paths: paths, Workspace: ws, NoColor: true, Now: time.Now})
	if !strings.Contains(m2.composer.Value(), "keep this rough idea") {
		t.Fatalf("restart lost draft: %q", m2.composer.Value())
	}
	// Explicit clear removes the persisted draft.
	m2.mode = ModeHome
	m2.composer.Focus(true)
	send(m2, "ctrl+u")
	if got := m2.composer.Value(); got != "" {
		t.Fatalf("ctrl+u did not clear: %q", got)
	}
	if got := storage.LoadDraft(paths); got != "" {
		t.Fatalf("cleared draft persisted: %q", got)
	}
}

func TestComposeModelPickerFullIDsLiveFilterFavoritesClearRetry(t *testing.T) {
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	ws := newTestWorkspace(t)
	m := New(Options{Paths: paths, Workspace: ws, NoColor: true, Now: time.Now})
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	m.mode = ModeHome
	m.models = []executor.Model{
		{ID: "provider/multi/slash/Mega-Model#high", Provider: "provider", Name: "Mega-Model", Variant: "high"},
		{ID: "other/quick", Provider: "other", Name: "quick"},
	}
	m.modelsLoading = false
	m.openModelPicker(ModeHome)
	view := plainView(m)
	for _, want := range []string{
		"Choose the destination OpenCode model", "type to search", "Full ID:", "provider/multi/slash/Mega-Model#high",
		"variant high", "provider provider", "Clear", "Favorites", "Refresh",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("model picker missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)

	// Live filtering narrows the list while typing.
	send(m, "quick")
	if list := m.filteredModels(); len(list) != 1 || list[0].ID != "other/quick" {
		t.Fatalf("live filter = %+v", list)
	}
	if got := plainView(m); !strings.Contains(got, "Full ID: other/quick") {
		t.Errorf("filtered detail missing full ID:\n%s", got)
	}

	// Clickable action-bar controls: Clear, Favorites, Refresh.
	_ = plainView(m)
	var clearZ, favZ, refreshZ *clickZone
	for i := range m.actionZones {
		z := m.actionZones[i]
		switch z.ID {
		case "ctrl+u":
			c := z
			clearZ = &c
		case "ctrl+t":
			c := z
			favZ = &c
		case "ctrl+r":
			c := z
			refreshZ = &c
		}
	}
	if clearZ == nil || favZ == nil || refreshZ == nil {
		t.Fatalf("model picker controls missing at 64x20: %+v", m.actionZones)
	}
	click := func(z *clickZone) {
		m.Update(tea.MouseMsg{X: z.X0, Y: z.Y0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	}
	click(clearZ)
	if m.modelFilter != "" {
		t.Fatalf("clear click left filter %q", m.modelFilter)
	}
	click(favZ)
	if !m.modelFavOnly {
		t.Fatalf("favorites click did not toggle")
	}
	click(favZ)
	_ = plainView(m)
	for i := range m.actionZones {
		if m.actionZones[i].ID == "ctrl+r" {
			z := m.actionZones[i]
			refreshZ = &z
		}
	}
	click(refreshZ)
	if !m.modelsLoading || m.modelsReq == 0 {
		t.Fatalf("retry click did not start discovery: loading=%v req=%d", m.modelsLoading, m.modelsReq)
	}
}

func TestComposeReturningSettingsReused(t *testing.T) {
	ws := newTestWorkspace(t)
	paths := storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}
	svc, _ := app.LoadService(paths, ws)
	svc.Settings.Planner = settings.PlannerClaude
	svc.Settings.ExecutorModel = "provider-a/model-a"
	svc.Settings.ExecutorAgent = "build"
	svc.Settings.Permissions = "auto"
	svc.Settings.GitPolicy = settings.GitPolicyStep
	if err := svc.SaveGlobal(svc.Settings); err != nil {
		t.Fatal(err)
	}
	m := New(Options{Paths: paths, Workspace: ws, NoColor: true, Now: time.Now})
	if m.mode != ModeHome {
		t.Fatalf("returning session mode=%s, want home", m.mode)
	}
	view := plainView(m)
	for _, want := range []string{"Anthropic via Claude", "provider-a/model-a", "build", "permissions auto", "step (per verified step)"} {
		if !strings.Contains(view, want) {
			t.Errorf("returning home missing reused setting %q:\n%s", want, view)
		}
	}
}
