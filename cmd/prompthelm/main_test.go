package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/app"
	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
	"github.com/prompthelm/prompthelm/internal/storage"
)

func setupEnv(t *testing.T) (cfgDir, dataDir, ws string) {
	t.Helper()
	root := t.TempDir()
	cfgDir = filepath.Join(root, "cfg")
	dataDir = filepath.Join(root, "data")
	ws = filepath.Join(root, "ws")
	if err := os.MkdirAll(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\n"), 0o600)
	t.Setenv("PROMPTHELM_CONFIG_DIR", cfgDir)
	t.Setenv("PROMPTHELM_DATA_DIR", dataDir)
	// Keep PATH empty by default so tests are offline and deterministic.
	t.Setenv("PATH", filepath.Join(root, "bin"))
	os.MkdirAll(filepath.Join(root, "bin"), 0o755)
	return cfgDir, dataDir, ws
}

func invoke(args ...string) (int, string, string) {
	var out, err bytes.Buffer
	code := run(args, &out, &err)
	return code, out.String(), err.String()
}

func TestVersionHelpAndUnknownCommand(t *testing.T) {
	setupEnv(t)
	for _, flag := range []string{"version", "--version", "-v"} {
		code, out, _ := invoke(flag)
		if code != 0 || !strings.HasPrefix(out, "prompthelm 0.1.0") || !strings.Contains(out, "darwin") && !strings.Contains(out, "linux") {
			t.Fatalf("%s code=%d out=%q", flag, code, out)
		}
	}
	code, out, _ := invoke("help")
	if code != 0 || !strings.Contains(out, "USAGE") || !strings.Contains(out, "No telemetry") || !strings.Contains(out, "PLANNERS") {
		t.Fatalf("help code=%d out=%q", code, out)
	}
	for _, want := range []string{"/home", "/run", "--no-color", "--screen", "PROMPTHELM_DARK_BACKGROUND", "/hands-free", "/summary", "/sessions", "/steer", "/followup", "/queue", "--tools Read,Glob,Grep", "git_policy=end or step", "hands_free=true"} {
		if !strings.Contains(out, want) {
			t.Errorf("help missing %q", want)
		}
	}
	for _, flag := range []string{"--help", "-h"} {
		if code, out, _ := invoke(flag); code != 0 || !strings.Contains(out, "USAGE") {
			t.Fatalf("%s code=%d out=%q", flag, code, out)
		}
	}
	code, _, errOut := invoke("bogus")
	if code != 2 || !strings.Contains(errOut, "unknown command") {
		t.Fatalf("unknown code=%d err=%q", code, errOut)
	}
}

func TestDoctorOfflineJSONAndText(t *testing.T) {
	_, _, ws := setupEnv(t)
	code, out, errOut := invoke("doctor", "--json", "--dir", ws)
	if code != 0 || errOut != "" {
		t.Fatalf("doctor code=%d out=%q err=%q", code, out, errOut)
	}
	var rep app.DoctorReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, out)
	}
	if !rep.SettingsOK || rep.OpenCode.Installed || !rep.Planners["demo"].Installed {
		t.Fatalf("doctor report unexpected: %+v", rep)
	}
	code, text, _ := invoke("doctor", "--dir", ws)
	if code != 0 || !strings.Contains(text, "PromptHelm doctor") || !strings.Contains(text, "demo") {
		t.Fatalf("doctor text code=%d:\n%s", code, text)
	}
}

func TestDemoNoninteractiveOffline(t *testing.T) {
	setupEnv(t)
	code, out, errOut := invoke("demo")
	if code != 0 || errOut != "" {
		t.Fatalf("demo code=%d out=%q err=%q", code, out, errOut)
	}
	for _, want := range []string{"offline demo", "Planner asks 2", "Editable execution brief", "Approval gate", "binding hash", "hands-free", "Agents and sessions", "Git commit policy", "Completed (observed)", "synthetic", "Follow-up demo", "prompthelm demo --interactive"} {
		if !strings.Contains(out, want) {
			t.Errorf("demo output missing %q", want)
		}
	}
}

func TestSettingsCLIRoundTripAndProjectTrust(t *testing.T) {
	cfgDir, _, ws := setupEnv(t)
	code, out, _ := invoke("settings", "path")
	if code != 0 || !strings.Contains(out, filepath.Join(cfgDir, "config.json")) {
		t.Fatalf("settings path code=%d out=%q", code, out)
	}
	code, out, errOut := invoke("settings", "set", "executor_model", "provider-b/team/model-b#high")
	if code != 0 || !strings.Contains(out, "saved executor_model") || errOut != "" {
		t.Fatalf("set model code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, _ = invoke("settings", "get", "executor_model")
	if code != 0 || strings.TrimSpace(out) != "provider-b/team/model-b#high" {
		t.Fatalf("get model code=%d out=%q", code, out)
	}
	if code, _, _ := invoke("settings", "set", "auto_commit", "true"); code != 0 {
		t.Fatal("set auto_commit failed")
	}
	code, out, _ = invoke("settings", "get", "auto_commit")
	if code != 0 || strings.TrimSpace(out) != "true" {
		t.Fatalf("auto_commit=%q", out)
	}
	// Legacy auto_commit=true upgrades to git_policy=end; policy and hands_free
	// round-trip through the CLI and stay synchronized.
	code, out, _ = invoke("settings", "get", "git_policy")
	if code != 0 || strings.TrimSpace(out) != "end" {
		t.Fatalf("legacy auto_commit did not upgrade git_policy: %q", out)
	}
	if code, out, errOut := invoke("settings", "set", "git_policy", "step"); code != 0 || !strings.Contains(out, "saved git_policy = step") || errOut != "" {
		t.Fatalf("set git_policy code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, _ = invoke("settings", "get", "git_policy")
	if code != 0 || strings.TrimSpace(out) != "step" {
		t.Fatalf("git_policy=%q", out)
	}
	code, out, _ = invoke("settings", "get", "auto_commit")
	if code != 0 || strings.TrimSpace(out) != "true" {
		t.Fatalf("auto_commit after step=%q", out)
	}
	if code, _, errOut := invoke("settings", "set", "hands_free", "true"); code != 0 || errOut != "" {
		t.Fatalf("set hands_free code=%d err=%q", code, errOut)
	}
	code, out, _ = invoke("settings", "get", "hands_free")
	if code != 0 || strings.TrimSpace(out) != "true" {
		t.Fatalf("hands_free=%q", out)
	}
	// Delegation defaults on, round-trips false explicitly, and can be
	// overridden per repository alongside the other execution settings.
	code, out, _ = invoke("settings", "get", "delegation")
	if code != 0 || strings.TrimSpace(out) != "true" {
		t.Fatalf("default delegation=%q code=%d", out, code)
	}
	if code, out, errOut := invoke("settings", "set", "delegation", "false"); code != 0 || !strings.Contains(out, "saved delegation = false") || errOut != "" {
		t.Fatalf("set delegation code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, _ = invoke("settings", "get", "delegation")
	if code != 0 || strings.TrimSpace(out) != "false" {
		t.Fatalf("delegation after false=%q code=%d", out, code)
	}
	if code, _, errOut := invoke("settings", "set", "delegation", "maybe"); code != 1 || !strings.Contains(errOut, "delegation") {
		t.Fatalf("invalid delegation code=%d err=%q", code, errOut)
	}
	if code, _, errOut := invoke("settings", "set", "git_policy", "sometimes"); code != 1 || !strings.Contains(errOut, "git_policy") {
		t.Fatalf("invalid git_policy code=%d err=%q", code, errOut)
	}
	// Invalid value rejected and existing file preserved.
	if code, _, errOut := invoke("settings", "set", "permissions", "yolo"); code != 1 || !strings.Contains(errOut, "permissions") {
		t.Fatalf("invalid set code=%d err=%q", code, errOut)
	}
	code, out, _ = invoke("settings", "list", "--json", "--dir", ws)
	if code != 0 {
		t.Fatalf("list code=%d out=%q", code, out)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil || parsed["settings"] == nil {
		t.Fatalf("list json: %v\n%s", err, out)
	}
	// Project override requires trust first.
	code, _, errOut = invoke("settings", "set", "auto_commit", "false", "--project", "--dir", ws)
	if code != 1 || !strings.Contains(errOut, "trust") {
		t.Fatalf("untrusted project set code=%d err=%q", code, errOut)
	}
	if code, out, errOut := invoke("settings", "trust", "--dir", ws); code != 0 || !strings.Contains(out, "trusted") {
		t.Fatalf("trust code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut := invoke("settings", "set", "auto_commit", "false", "--project", "--dir", ws); code != 0 || !strings.Contains(out, "repository override") {
		t.Fatalf("project set code=%d out=%q err=%q", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(ws, ".prompthelm", "config.json")); err != nil {
		t.Fatalf("project file missing: %v", err)
	}
	code, out, _ = invoke("settings", "get", "auto_commit", "--project", "--dir", ws)
	if code != 0 || strings.TrimSpace(out) != "false" {
		t.Fatalf("project get auto_commit=%q code=%d", out, code)
	}
	if code, out, errOut := invoke("settings", "set", "git_policy", "step", "--project", "--dir", ws); code != 0 || !strings.Contains(out, "repository override") {
		t.Fatalf("project set git_policy code=%d out=%q err=%q", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(ws, ".prompthelm", "config.json")); err != nil {
		t.Fatalf("project file missing: %v", err)
	}
	code, out, _ = invoke("settings", "get", "git_policy", "--project", "--dir", ws)
	if code != 0 || strings.TrimSpace(out) != "step" {
		t.Fatalf("project get git_policy=%q code=%d", out, code)
	}
	code, out, _ = invoke("settings", "get", "auto_commit", "--project", "--dir", ws)
	if code != 0 || strings.TrimSpace(out) != "true" {
		t.Fatalf("project auto_commit synced with git_policy=%q code=%d", out, code)
	}
	if code, _, errOut := invoke("settings", "set", "hands_free", "true", "--project", "--dir", ws); code != 0 || errOut != "" {
		t.Fatalf("project set hands_free code=%d err=%q", code, errOut)
	}
	code, out, _ = invoke("settings", "get", "hands_free", "--project", "--dir", ws)
	if code != 0 || strings.TrimSpace(out) != "true" {
		t.Fatalf("project get hands_free=%q code=%d", out, code)
	}
	if code, _, errOut := invoke("settings", "set", "delegation", "true", "--project", "--dir", ws); code != 0 || errOut != "" {
		t.Fatalf("project set delegation code=%d err=%q", code, errOut)
	}
	code, out, _ = invoke("settings", "get", "delegation", "--project", "--dir", ws)
	if code != 0 || strings.TrimSpace(out) != "true" {
		t.Fatalf("project get delegation=%q code=%d", out, code)
	}
	if code, _, errOut := invoke("settings", "set", "delegation", "false", "--project", "--dir", ws); code != 0 || errOut != "" {
		t.Fatalf("project set delegation false code=%d err=%q", code, errOut)
	}
	// Trust output lists the repository's new policy/setup/delegation overrides.
	if code, out, errOut := invoke("settings", "trust", "--dir", ws); code != 0 || !strings.Contains(out, "git_policy = step") || !strings.Contains(out, "hands_free = true") || !strings.Contains(out, "delegation = false") || !strings.Contains(out, "trusted") {
		t.Fatalf("trust listing code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, _ := invoke("settings", "untrust", "--dir", ws); code != 0 || !strings.Contains(out, "untrusted") {
		t.Fatalf("untrust code=%d out=%q", code, out)
	}
	// Unknown key errors cleanly.
	if code, _, errOut := invoke("settings", "get", "nope"); code != 1 || !strings.Contains(errOut, "unknown setting") {
		t.Fatalf("unknown key code=%d err=%q", code, errOut)
	}
}

func TestSettingsOptionsExposeAuthoritativeChoicesAndActionableErrors(t *testing.T) {
	setupEnv(t)

	// All options are discoverable in text form and agree with the shared
	// FieldSpecs used by validation.
	code, out, errOut := invoke("settings", "options")
	if code != 0 || errOut != "" {
		t.Fatalf("settings options code=%d out=%q err=%q", code, out, errOut)
	}
	for _, spec := range settings.FieldSpecs() {
		if !strings.Contains(out, spec.Key+" — "+spec.Label) {
			t.Errorf("settings options missing %q (%s)", spec.Key, spec.Label)
		}
	}
	for _, want := range []string{
		"planner — Planner [choice]",
		`choices: codex | claude | demo | "" (auto → demo)`,
		"permissions — Permissions [choice]",
		"choices: standard | auto",
		"default: standard",
		"git_policy — Git commit policy [choice]",
		"choices: off | end | step",
		"executor_agent — Executor agent [choice]",
		"discovered OpenCode agent names",
		"retention_max_runs — Retention: max runs [int]",
		"range: 1..10000 (integer)",
		"format: provider/model",
		"default: false (off)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("settings options missing %q:\n%s", want, out)
		}
	}

	// JSON single-key output carries the exact authoritative choices/default.
	code, out, errOut = invoke("settings", "options", "planner", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("settings options planner json code=%d err=%q out=%q", code, errOut, out)
	}
	var single settings.FieldSpec
	if err := json.Unmarshal([]byte(out), &single); err != nil {
		t.Fatalf("decode single option: %v\n%s", err, out)
	}
	if single.Key != "planner" || strings.Join(single.Choices, ",") != strings.Join(settings.PlannerChoices(), ",") || single.DefaultValue != "" {
		t.Fatalf("planner JSON spec drifted: %+v", single)
	}
	code, out, errOut = invoke("settings", "options", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("settings options json code=%d err=%q out=%q", code, errOut, out)
	}
	var all []settings.FieldSpec
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		t.Fatalf("decode all options: %v\n%s", err, out)
	}
	if len(all) != len(settings.FieldSpecs()) {
		t.Fatalf("JSON options count=%d want %d", len(all), len(settings.FieldSpecs()))
	}
	for _, spec := range all {
		got, ok := settings.FieldSpecFor(spec.Key)
		if !ok || got.DefaultValue != spec.DefaultValue || strings.Join(got.Choices, "|") != strings.Join(spec.Choices, "|") || got.Min != spec.Min || got.Max != spec.Max {
			t.Errorf("JSON spec %q drifted from FieldSpecFor: %+v vs %+v", spec.Key, spec, got)
		}
	}

	// Unknown keys and invalid values report expected values plus a recovery
	// command rather than only "invalid".
	if code, _, errOut := invoke("settings", "options", "nope"); code != 1 || !strings.Contains(errOut, "unknown setting") || !strings.Contains(errOut, "settings options") {
		t.Fatalf("unknown option key code=%d err=%q", code, errOut)
	}
	invalidCases := []struct {
		key, value string
		want       []string
	}{
		{"permissions", "yolo", []string{"permissions", "standard", "auto", "see: prompthelm settings options permissions"}},
		{"git_policy", "sometimes", []string{"off", "end", "step", "see: prompthelm settings options git_policy"}},
		{"retention_max_runs", "0", []string{"1..10000", "see: prompthelm settings options retention_max_runs"}},
		{"retention_max_disk_mb", "1025", []string{"1..1024", "see: prompthelm settings options retention_max_disk_mb"}},
		{"executor_model", "bad model", []string{"provider/model", "see: prompthelm settings options executor_model"}},
		{"hands_free", "maybe", []string{"one of false (off), true (on)", "see: prompthelm settings options hands_free"}},
	}
	for _, tc := range invalidCases {
		code, _, errOut := invoke("settings", "set", tc.key, tc.value)
		if code != 1 {
			t.Errorf("settings set %s %q code=%d err=%q", tc.key, tc.value, code, errOut)
			continue
		}
		for _, want := range append([]string{"expected " + tc.key}, tc.want...) {
			if !strings.Contains(errOut, want) {
				t.Errorf("settings set %s %q error missing %q:\n%s", tc.key, tc.value, want, errOut)
			}
		}
	}

	// Existing list --json shape remains intact alongside options.
	code, out, errOut = invoke("settings", "list", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("settings list json code=%d err=%q", code, errOut)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("list json decode: %v\n%s", err, out)
	}
	for _, key := range []string{"settings", "global", "trusted", "project_present"} {
		if _, ok := parsed[key]; !ok {
			t.Errorf("settings list --json lost %q", key)
		}
	}
}

func TestRunsListShowCLI(t *testing.T) {
	_, dataDir, ws := setupEnv(t)
	store := storage.NewStore(dataDir)
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	r := state.NewRun(storage.NewRunID(now), now)
	r.Workspace = ws
	r.Status = state.StatusCompleted
	r.ExecutorModel = "provider-a/x/y"
	r.Brief = &brief.Brief{Title: "CLI run", Objective: "Do CLI things"}
	r.Prompt = "prompt text"
	r.GitPolicy = settings.GitPolicyStep
	r.AutoCommit = true
	r.HandsFree = true
	r.Steps = []state.StepBoundary{{Index: 1, Label: "implement", Status: "completed", Commit: "abc1234", ChangedFiles: []state.FileChange{{Path: "a.txt", Status: "M", Verified: true, Committed: true}}}}
	r.ResumeOf = "run-prev"
	r.Continuation = "fresh"
	r.ContinuationReason = "model changed API_TOKEN=clireason123"
	r.FollowUp = "add tests API_TOKEN=clifollow123"
	r.Summary = r.BuildSummary(now)
	if err := store.SaveRun(r, 1000, nil); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := invoke("runs")
	if code != 0 || !strings.Contains(out, r.ID) || !strings.Contains(out, "completed") {
		t.Fatalf("runs list code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, _ = invoke("runs", "list", "--json")
	var runs []*state.Run
	if code != 0 || json.Unmarshal([]byte(out), &runs) != nil || len(runs) != 1 {
		t.Fatalf("runs json code=%d out=%q", code, out)
	}
	code, out, _ = invoke("runs", "show", r.ID)
	for _, want := range []string{"usage: unknown", "Do CLI things", "git policy: step (auto-commit true)", "setup mode: hands-free", "steps: 1 observed", "step 1 implement — completed · commit abc1234", "summary: Run completed", "completed: step completed: implement", "continuation of: run-prev (fresh)", "continuation reason: model changed", "follow-up: add tests"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("runs show code=%d missing %q out=%q", code, want, out)
		}
	}
	code, out, _ = invoke("runs", "show", r.ID, "--json")
	if code != 0 || !strings.Contains(out, `"id"`) {
		t.Fatalf("runs show json code=%d out=%q", code, out)
	}
	code, out, _ = invoke("runs", "show", r.ID)
	if strings.Contains(out, "clireason123") || strings.Contains(out, "clifollow123") || !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("runs show steering fields not sanitized: %q", out)
	}
	if code, _, errOut := invoke("runs", "show", "../bad"); code != 1 || !strings.Contains(errOut, "✕") {
		t.Fatalf("bad run id code=%d err=%q", code, errOut)
	}
}

func writeFakeOpenCode(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "opencode")
	script := `#!/bin/sh
if [ "$1" = "models" ]; then
  printf 'provider-a/model-a\nprovider-b/team/model-b#high\n'
  exit 0
fi
if [ "$1" = "debug" ]; then
  echo '[{"id":"build","name":"Build","description":"primary builder","mode":"primary"}]'
  exit 0
fi
if [ "$1" = "--version" ]; then echo "fake 1.0"; exit 0; fi
if [ "$1" = "run" ] && [ "$2" = "--help" ]; then echo "Usage: opencode run"; echo "  --format <fmt>"; echo "  --model"; echo "  --agent"; echo "  --session"; echo "  --auto"; exit 0; fi
exit 0
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestModelsAgentsAndConnectWithFakeOpenCode(t *testing.T) {
	setupEnv(t)
	bin := writeFakeOpenCode(t)
	t.Setenv("PATH", filepath.Dir(bin))
	code, out, errOut := invoke("models")
	if code != 0 || !strings.Contains(out, "provider-b/team/model-b#high") || errOut != "" {
		t.Fatalf("models code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, _ = invoke("models", "provider-b")
	if code != 0 || strings.TrimSpace(out) != "provider-b/team/model-b#high" {
		t.Fatalf("models filter code=%d out=%q", code, out)
	}
	code, out, _ = invoke("models", "--json")
	var mods []map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &mods) != nil || len(mods) != 2 {
		t.Fatalf("models json code=%d out=%q", code, out)
	}
	code, out, _ = invoke("agents")
	if code != 0 || !strings.Contains(out, "build") || !strings.Contains(out, "primary builder") {
		t.Fatalf("agents code=%d out=%q", code, out)
	}
	code, out, _ = invoke("agents", "--json")
	if code != 0 || !strings.Contains(out, `"id": "build"`) {
		t.Fatalf("agents json code=%d out=%q", code, out)
	}
	code, out, _ = invoke("connect", "demo")
	if code != 0 || !strings.Contains(out, "demo") || !strings.Contains(out, "OpenCode installed") || !strings.Contains(out, "Only one planner is required") {
		t.Fatalf("connect demo code=%d out=%q", code, out)
	}
	code, out, _ = invoke("connect", "demo", "--login")
	if code != 0 || !strings.Contains(out, "needs no login") {
		t.Fatalf("connect login demo code=%d out=%q", code, out)
	}
	if code, _, errOut := invoke("connect", "bogus"); code != 2 || !strings.Contains(errOut, "unknown planner") {
		t.Fatalf("connect bogus code=%d err=%q", code, errOut)
	}
}

func TestModelsCLIReportsMissingOpenCode(t *testing.T) {
	setupEnv(t)
	code, _, errOut := invoke("models")
	if code != 1 || !strings.Contains(errOut, "opencode") {
		t.Fatalf("models missing code=%d err=%q", code, errOut)
	}
	if code, _, errOut := invoke("agents"); code != 1 || !strings.Contains(errOut, "opencode") {
		t.Fatalf("agents missing code=%d err=%q", code, errOut)
	}
}

func TestSettingsCLIKeepAwakeDefaultPersistsAndDiscoverable(t *testing.T) {
	setupEnv(t)
	code, out, errOut := invoke("settings", "get", "keep_awake")
	if code != 0 || strings.TrimSpace(out) != "false" || errOut != "" {
		t.Fatalf("default keep_awake code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = invoke("settings", "set", "keep_awake", "true")
	if code != 0 || !strings.Contains(out, "saved keep_awake = true") || errOut != "" {
		t.Fatalf("set keep_awake code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, _ = invoke("settings", "get", "keep_awake")
	if code != 0 || strings.TrimSpace(out) != "true" {
		t.Fatalf("get keep_awake code=%d out=%q", code, out)
	}
	code, out, _ = invoke("settings", "list", "--json")
	if code != 0 {
		t.Fatalf("settings list json code=%d out=%q", code, out)
	}
	var parsed struct {
		Global   map[string]any `json:"global"`
		Settings map[string]any `json:"settings"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("decode list: %v\n%s", err, out)
	}
	if parsed.Global["keep_awake"] != true || parsed.Settings["keep_awake"] != true {
		t.Fatalf("keep_awake missing from list json: global=%v settings=%v", parsed.Global["keep_awake"], parsed.Settings["keep_awake"])
	}
	code, out, errOut = invoke("settings", "options", "keep_awake")
	if code != 0 || errOut != "" || !strings.Contains(out, "keep_awake — Keep-awake (macOS)") ||
		!strings.Contains(out, "default: false (off)") || !strings.Contains(out, "closed-display") {
		t.Fatalf("keep_awake options code=%d out=%q err=%q", code, out, errOut)
	}
	code, _, errOut = invoke("settings", "set", "keep_awake", "maybe")
	if code != 1 || !strings.Contains(errOut, "keep_awake must be true or false") ||
		!strings.Contains(errOut, "see: prompthelm settings options keep_awake") {
		t.Fatalf("invalid keep_awake code=%d err=%q", code, errOut)
	}
	code, out, errOut = invoke("help")
	if code != 0 || errOut != "" || !strings.Contains(out, "keep_awake=true") || !strings.Contains(out, "closed-display") {
		t.Fatalf("help missing keep_awake guidance code=%d out=%q err=%q", code, out, errOut)
	}
}
