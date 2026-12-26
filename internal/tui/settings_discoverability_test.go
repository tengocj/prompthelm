package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/settings"
)

func settingRowIndex(t *testing.T, defs []settingDef, key string) int {
	t.Helper()
	for i, d := range defs {
		if d.Key == key {
			return i
		}
	}
	t.Fatalf("missing setting row %q", key)
	return -1
}

func TestSettingsDiscoverabilityChoicesCurrentDefaultRangeAndRecovery(t *testing.T) {
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	slash(m, "/settings")
	if m.Mode() != ModeSettings {
		t.Fatalf("settings mode=%s", m.Mode())
	}
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 50})
	defs := m.settingDefs()
	for i, def := range defs {
		m.setIdx = i
		m.errMsg = ""
		view := plainView(m)
		if !strings.Contains(view, "· default") {
			t.Errorf("%s fresh row lacks default marker:\n%s", def.Key, view)
		}
		spec, ok := settings.FieldSpecFor(def.Key)
		if !ok {
			t.Errorf("%s missing authoritative FieldSpec", def.Key)
			continue
		}
		switch def.Kind {
		case "cycle", "bool":
			labels := make([]string, 0)
			for _, c := range settingChoicesFor(def) {
				labels = append(labels, c.Label)
			}
			wantChoices := "Choices: " + strings.Join(labels, " · ")
			if !strings.Contains(view, wantChoices) {
				t.Errorf("%s help missing %q:\n%s", def.Key, wantChoices, view)
			}
			for _, c := range setChoiceValues(def) {
				if !containsStringFold(spec.Choices, c) {
					t.Errorf("%s TUI choice %q missing from authoritative spec %v", def.Key, c, spec.Choices)
				}
			}
			for _, c := range spec.Choices {
				if !containsStringFold(setChoiceValues(def), c) {
					t.Errorf("%s authoritative choice %q absent from TUI chooser", def.Key, c)
				}
			}
		case "int":
			want := fmt.Sprintf("Range: %d..%d (integer) · Default: %s", spec.Min, spec.Max, settingDefaultDisplay(def.Key))
			if !strings.Contains(view, want) {
				t.Errorf("%s help missing %q:\n%s", def.Key, want, view)
			}
		case "text":
			if !strings.Contains(view, "Format: "+spec.Format) {
				t.Errorf("%s help missing format guidance %q:\n%s", def.Key, spec.Format, view)
			}
		case "model", "agent":
			if !strings.Contains(view, "Format: "+spec.Format) {
				t.Errorf("%s help missing format guidance %q:\n%s", def.Key, spec.Format, view)
			}
			if !strings.Contains(view, "Choices:") {
				t.Errorf("%s help missing dynamic choices line:\n%s", def.Key, view)
			}
		}
		if !strings.Contains(view, "Default: "+settingDefaultDisplay(def.Key)) {
			t.Errorf("%s help missing default %q:\n%s", def.Key, settingDefaultDisplay(def.Key), view)
		}
	}

	// Planner chooser lists all authoritative choices and marks current/default.
	m.setIdx = settingRowIndex(t, defs, "planner")
	sendAndPump(m, "enter")
	if !m.setChoiceOpen || m.setChoiceKey != "planner" {
		t.Fatalf("planner chooser open=%v key=%q", m.setChoiceOpen, m.setChoiceKey)
	}
	chooser := plainView(m)
	for _, want := range []string{
		"Choose Planner", "Current: (auto → demo) · Default: (auto → demo)",
		"1 codex", "2 claude", "3 demo", "4 (auto → demo) · current · default",
		"↑↓ or 1-9 move · enter apply · esc cancel", "↑↓/1-9 move · esc cancel · enter apply · click a row",
	} {
		if !strings.Contains(chooser, want) {
			t.Errorf("planner chooser missing %q:\n%s", want, chooser)
		}
	}
	for _, size := range interfaceSizes {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		assertFrameBounds(t, m)
	}
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 50})
	sendAndPump(m, "1", "enter")
	if m.setChoiceOpen || m.svc.Global.Planner != settings.PlannerCodex {
		t.Fatalf("planner choice not applied: open=%v planner=%q", m.setChoiceOpen, m.svc.Global.Planner)
	}
	view := plainView(m)
	if !strings.Contains(view, "codex · custom") {
		t.Errorf("planner custom marker missing after save:\n%s", view)
	}

	// Set permissions custom, then verify current vs default distinction and
	// escape cancellation in the chooser.
	if err := m.applyGlobalSetting("permissions", settings.PermissionsAuto); err != nil {
		t.Fatal(err)
	}
	defs = m.settingDefs()
	m.setIdx = settingRowIndex(t, defs, "permissions")
	view = plainView(m)
	if !strings.Contains(view, "auto · custom") || !strings.Contains(view, "Default: standard") {
		t.Errorf("permissions custom/default state not distinguished:\n%s", view)
	}
	sendAndPump(m, "enter")
	chooser = plainView(m)
	for _, want := range []string{"Current: auto · Default: standard", "1 standard · default", "2 auto · current"} {
		if !strings.Contains(chooser, want) {
			t.Errorf("permissions chooser missing %q:\n%s", want, chooser)
		}
	}
	sendAndPump(m, "esc")
	if m.setChoiceOpen || m.svc.Global.Permissions != settings.PermissionsAuto {
		t.Fatalf("sheet escape mutated permissions: open=%v value=%q", m.setChoiceOpen, m.svc.Global.Permissions)
	}
	sendAndPump(m, "enter")
	sendAndPump(m, "1", "enter")
	if m.svc.Global.Permissions != settings.PermissionsStandard || !strings.Contains(plainView(m), "standard · default") {
		t.Errorf("permissions default apply failed: value=%q\n%s", m.svc.Global.Permissions, plainView(m))
	}

	// Bool rows show explicit false/true choices instead of toggling invisibly.
	defs = m.settingDefs()
	m.setIdx = settingRowIndex(t, defs, "hands_free")
	view = plainView(m)
	if !strings.Contains(view, "Choices: off (false) · on (true)") || !strings.Contains(view, "off · default") {
		t.Errorf("hands_free choices/default not visible:\n%s", view)
	}
	sendAndPump(m, "enter")
	chooser = plainView(m)
	for _, want := range []string{"1 off (false) · current · default", "2 on (true)"} {
		if !strings.Contains(chooser, want) {
			t.Errorf("hands_free chooser missing %q:\n%s", want, chooser)
		}
	}
	sendAndPump(m, "2", "enter")
	if !m.svc.Global.HandsFree || !strings.Contains(plainView(m), "on · custom") {
		t.Errorf("hands_free true not saved/marked: hands_free=%v\n%s", m.svc.Global.HandsFree, plainView(m))
	}
	assertFrameBounds(t, m)

	// Integer range validation keeps the editor open, explains recovery, and
	// accepts a corrected value.
	defs = m.settingDefs()
	m.setIdx = settingRowIndex(t, defs, "retention_max_runs")
	view = plainView(m)
	if !strings.Contains(view, "Range: 1..10000 (integer) · Default: 50") || !strings.Contains(view, "50 · default") {
		t.Errorf("retention range/default not visible:\n%s", view)
	}
	sendAndPump(m, "enter")
	if m.Mode() != ModeSetEdit {
		t.Fatalf("int row mode=%s", m.Mode())
	}
	send(m, "ctrl+u")
	send(m, "0")
	sendAndPump(m, "enter")
	if m.Mode() != ModeSetEdit || !strings.Contains(m.errMsg, "between 1 and 10000") {
		t.Fatalf("out-of-range edit mode=%s err=%q", m.Mode(), m.errMsg)
	}
	editView := plainView(m)
	for _, want := range []string{"✕ retention_max_runs must be between 1 and 10000", "Current saved: 50 · Default: 50", "Range: 1..10000 (integer)"} {
		if !strings.Contains(editView, want) {
			t.Errorf("invalid edit recovery missing %q:\n%s", want, editView)
		}
	}
	send(m, "ctrl+u")
	send(m, "7")
	sendAndPump(m, "enter")
	if m.Mode() != ModeSettings || m.svc.Global.Retention.MaxRuns != 7 {
		t.Fatalf("corrected int edit mode=%s value=%d", m.Mode(), m.svc.Global.Retention.MaxRuns)
	}
	if !strings.Contains(plainView(m), "7 · custom") {
		t.Errorf("custom int marker missing:\n%s", plainView(m))
	}
	loaded, err := settings.LoadGlobal(m.opt.Paths.ConfigDir)
	if err != nil || loaded.Retention.MaxRuns != 7 {
		t.Fatalf("persisted retention=%d err=%v", loaded.Retention.MaxRuns, err)
	}

	// Text validation shows format/key-conflict guidance and recovery.
	if err := m.applyGlobalSetting("key_palette", "x"); err != nil {
		t.Fatal(err)
	}
	defs = m.settingDefs()
	m.setIdx = settingRowIndex(t, defs, "key_help")
	view = plainView(m)
	for _, want := range []string{"Restriction: must differ from Palette key (currently x)", "Format: ctrl+h, ?"} {
		if !strings.Contains(view, want) {
			t.Errorf("key_help help missing %q:\n%s", want, view)
		}
	}
	sendAndPump(m, "enter")
	send(m, "ctrl+u")
	send(m, "x")
	sendAndPump(m, "enter")
	if m.Mode() != ModeSetEdit || !strings.Contains(m.errMsg, "must differ") {
		t.Fatalf("key conflict mode=%s err=%q", m.Mode(), m.errMsg)
	}
	conflictView := plainView(m)
	for _, want := range []string{"keys.palette and keys.help must differ", "Restriction: must differ from Palette key"} {
		if !strings.Contains(conflictView, want) {
			t.Errorf("key conflict recovery missing %q:\n%s", want, conflictView)
		}
	}
	send(m, "ctrl+u")
	send(m, "?")
	sendAndPump(m, "enter")
	if m.Mode() != ModeSettings || m.svc.Global.Keys.Help != "?" {
		t.Fatalf("key_help recovery mode=%s help=%q", m.Mode(), m.svc.Global.Keys.Help)
	}

	// Repository scope explains inheritance/override state and clearing.
	sendAndPump(m, "p")
	if m.setScope != "repo" {
		t.Fatalf("scope=%s", m.setScope)
	}
	m.svc.Trusted = true
	defs = m.settingDefs()
	m.setIdx = settingRowIndex(t, defs, "permissions")
	view = plainView(m)
	for _, want := range []string{"(inherit: standard)", "Repository: choose a value to override; press u to clear the override and inherit global"} {
		if !strings.Contains(view, want) {
			t.Errorf("repo inherit guidance missing %q:\n%s", want, view)
		}
	}
	sendAndPump(m, "enter")
	chooser = plainView(m)
	for _, want := range []string{"Inheriting global value:", "Default (inherit): standard"} {
		if !strings.Contains(chooser, want) {
			t.Errorf("repo chooser missing %q:\n%s", want, chooser)
		}
	}
	sendAndPump(m, "2", "enter")
	repoView := plainView(m)
	for _, want := range []string{"auto · override", "Repository: choose a value to override; press u to clear the override and inherit global"} {
		if !strings.Contains(repoView, want) {
			t.Errorf("repo override view missing %q:\n%s", want, repoView)
		}
	}
	sendAndPump(m, "u")
	repoCleared := plainView(m)
	if !strings.Contains(repoCleared, "(inherit: standard)") || strings.Contains(repoCleared, "auto · override") {
		t.Errorf("clearing repo override did not restore inheritance:\n%s", repoCleared)
	}
}

func setChoiceValues(def settingDef) []string {
	choices := settingChoicesFor(def)
	out := make([]string, 0, len(choices))
	for _, c := range choices {
		out = append(out, c.Value)
	}
	return out
}

func containsStringFold(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func TestDynamicPickerDiscoveryStatesAndSettingsCurrentDefault(t *testing.T) {
	m, _ := newTestModel(t, false)
	pump(m, m.Init())
	if err := m.applyGlobalSetting("executor_model", "provider/current"); err != nil {
		t.Fatal(err)
	}
	if err := m.applyGlobalSetting("executor_agent", "build"); err != nil {
		t.Fatal(err)
	}

	// Model picker opened from settings shows current/default, loading, empty,
	// and failure fallbacks.
	m.mode = ModeSettings
	m.pickerReturn = ModeSettings
	m.openModelPicker(ModeSettings)
	m.models = nil
	m.modelsLoading = true
	m.modelsErr = ""
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	view := plainView(m)
	for _, want := range []string{
		"Current provider/current · Default: (none)",
		"Discovering models via `opencode models`…",
		"refreshing…",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("model loading state missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	assertFrameBounds(t, m)

	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.modelsLoading = false
	m.modelsErr = "opencode missing"
	view = plainView(m)
	for _, want := range []string{"✕ opencode missing", "Ensure `opencode` is installed", "Press ctrl+r to retry"} {
		if !strings.Contains(view, want) {
			t.Errorf("model failure state missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)

	m.modelsErr = ""
	m.models = nil
	view = plainView(m)
	if !strings.Contains(view, "No models discovered yet") || !strings.Contains(view, "ctrl+r") {
		t.Errorf("model empty state:\n%s", view)
	}
	m.models = []executor.Model{
		{ID: "provider/current", Provider: "provider", Name: "current"},
		{ID: "other/x", Provider: "other", Name: "x"},
	}
	m.modelIdx = 0
	view = plainView(m)
	for _, want := range []string{"Current provider/current · Default: (none)", "Full ID: provider/current"} {
		if !strings.Contains(view, want) {
			t.Errorf("model list state missing %q:\n%s", want, view)
		}
	}
	sendAndPump(m, "down", "enter")
	if m.Mode() != ModeSettings || m.svc.Global.ExecutorModel != "other/x" {
		t.Fatalf("model choose from settings mode=%s model=%q", m.Mode(), m.svc.Global.ExecutorModel)
	}
	loaded, err := settings.LoadGlobal(m.opt.Paths.ConfigDir)
	if err != nil || loaded.ExecutorModel != "other/x" {
		t.Fatalf("chosen model not persisted: %q err=%v", loaded.ExecutorModel, err)
	}

	// Agent picker loading/error/empty states plus current/default row labels.
	m.mode = ModeSettings
	m.pickerReturn = ModeSettings
	m.openAgentPicker(ModeSettings)
	m.agents = nil
	m.agentsLoading = true
	m.agentsErr = ""
	m.agentFilterStr = ""
	view = plainView(m)
	for _, want := range []string{"current build · default auto", "Discovering agents via `opencode debug agents`…", "refreshing…"} {
		if !strings.Contains(view, want) {
			t.Errorf("agent loading state missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)

	m.agentsLoading = false
	m.agentsErr = "agents boom"
	view = plainView(m)
	for _, want := range []string{"✕ agents boom", "Verify `opencode` is installed", "ctrl+r to retry"} {
		if !strings.Contains(view, want) {
			t.Errorf("agent failure state missing %q:\n%s", want, view)
		}
	}

	m.agentsErr = ""
	m.agents = nil
	m.agentFilterStr = ""
	view = plainView(m)
	if !strings.Contains(view, "No OpenCode agents discovered yet") {
		t.Errorf("agent empty state:\n%s", view)
	}
	m.agentFilterStr = "zzz"
	view = plainView(m)
	if !strings.Contains(view, "No discovered agents match this filter.") {
		t.Errorf("agent empty filter state:\n%s", view)
	}
	m.agentFilterStr = ""
	m.agents = []executor.AgentInfo{{ID: "build", Name: "build", Description: "focused builder", Mode: "primary"}}
	view = plainView(m)
	for _, want := range []string{"current build · default auto", "· current", "· default"} {
		if !strings.Contains(view, want) {
			t.Errorf("agent list state missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)
	// Choosing "auto" from the picker applies the setting and returns to settings.
	sendAndPump(m, "home", "enter")
	if m.Mode() != ModeSettings || m.svc.Global.ExecutorAgent != settings.AgentAuto {
		t.Fatalf("agent choose from settings mode=%s agent=%q", m.Mode(), m.svc.Global.ExecutorAgent)
	}
}
