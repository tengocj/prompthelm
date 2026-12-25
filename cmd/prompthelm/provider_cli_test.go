package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prompthelm/prompthelm/internal/app"
)

const cliFakeCodex = `#!/bin/sh
case "$1" in
  --version) printf '%s\n' 'codex-cli 0.177.3'; exit 0;;
  --help) cat "$CLI_CODEX_HELP"; exit 0;;
  login)
    if [ "$2" = "status" ]; then
      printf '%s\n' 'Logged in using ChatGPT'
    else
      printf '%s\n' "$@" > "$CLI_LOGIN_LOG"
    fi
    exit 0
    ;;
  exec)
    if [ "$2" = "--help" ]; then cat "$CLI_CODEX_HELP"; exit 0; fi
    exit 0
    ;;
esac
exit 0
`

const cliFakeClaude = `#!/bin/sh
case "$1" in
  --version) printf '%s\n' '2.1.334 (Claude Code)'; exit 0;;
  --help) cat "$CLI_CLAUDE_HELP"; exit 0;;
  auth)
    if [ "$2" = "status" ]; then
      printf '%s\n' '{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty","email":"person@example.com"}'
    else
      printf '%s\n' "$@" > "$CLI_LOGIN_LOG"
    fi
    exit 0
    ;;
esac
exit 0
`

const cliFakeOpenCode = `#!/bin/sh
case "$1" in
  --version) printf '%s\n' 'fake 1.0'; exit 0;;
  models) printf 'openai/gpt-5\nopenrouter/anthropic/claude-sonnet-4#high\n'; exit 0;;
  debug) printf '%s\n' '[{"id":"build","name":"Build","description":"primary builder","mode":"primary"}]'; exit 0;;
  run)
    if [ "$2" = "--help" ]; then
      printf 'Usage: opencode run\n  --format <fmt>\n  --model\n  --agent\n  --session\n  --auto\n'
      exit 0
    fi
    ;;
esac
exit 0
`

func TestProviderCLIProbeConnectLoginAndDoctor(t *testing.T) {
	_, _, ws := setupEnv(t)
	bin := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("codex", cliFakeCodex)
	write("claude", cliFakeClaude)
	write("opencode", cliFakeOpenCode)
	helpDir, err := filepath.Abs(filepath.Join("..", "..", "internal", "planner", "testdata"))
	if err != nil {
		t.Fatal(err)
	}
	loginLog := filepath.Join(t.TempDir(), "login.log")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	t.Setenv("CLI_CODEX_HELP", filepath.Join(helpDir, "codex_exec_help.txt"))
	t.Setenv("CLI_CLAUDE_HELP", filepath.Join(helpDir, "claude_help.txt"))
	t.Setenv("CLI_LOGIN_LOG", loginLog)

	code, out, errOut := invoke("connect", "codex")
	if code != 0 || errOut != "" {
		t.Fatalf("connect codex code=%d out=%q err=%q", code, out, errOut)
	}
	for _, want := range []string{"codex installed", "0.177.3", "auth ok", "Logged in using ChatGPT", "codex login", "OpenCode installed"} {
		if !strings.Contains(out, want) {
			t.Fatalf("connect codex missing %q:\n%s", want, out)
		}
	}
	code, out, errOut = invoke("connect", "claude")
	if code != 0 || errOut != "" {
		t.Fatalf("connect claude code=%d out=%q err=%q", code, out, errOut)
	}
	for _, want := range []string{"claude installed", "2.1.334", "auth ok", "logged in (api_key)", "claude auth login", "OpenCode installed"} {
		if !strings.Contains(out, want) {
			t.Fatalf("connect claude missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "person@example.com") {
		t.Fatalf("connect claude leaked account email:\n%s", out)
	}

	// Explicit login invokes only the official fake login command (no network).
	code, out, errOut = invoke("connect", "codex", "--login")
	if code != 0 || !strings.Contains(out, "login flow finished") || errOut != "" {
		t.Fatalf("codex login code=%d out=%q err=%q", code, out, errOut)
	}
	if got := strings.TrimSpace(readTestFile(t, loginLog)); got != "login" {
		t.Fatalf("codex login argv = %q", got)
	}
	code, out, errOut = invoke("connect", "claude", "--login")
	if code != 0 || !strings.Contains(out, "login flow finished") || errOut != "" {
		t.Fatalf("claude login code=%d out=%q err=%q", code, out, errOut)
	}
	if got := readTestFile(t, loginLog); !strings.Contains(got, "auth\nlogin") {
		t.Fatalf("claude login argv = %q", got)
	}

	// Doctor reports all probe/discovery results from the fake CLIs in JSON.
	code, out, errOut = invoke("doctor", "--json", "--dir", ws)
	if code != 0 || errOut != "" {
		t.Fatalf("doctor code=%d out=%q err=%q", code, out, errOut)
	}
	var rep app.DoctorReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, out)
	}
	if !rep.SettingsOK || !rep.Planners["codex"].Installed || !rep.Planners["codex"].AuthOK || !rep.Planners["claude"].Installed || !rep.Planners["claude"].AuthOK {
		t.Fatalf("doctor planners=%+v", rep.Planners)
	}
	if !rep.OpenCode.Installed || rep.OpenCode.Version != "fake 1.0" {
		t.Fatalf("doctor opencode=%+v", rep.OpenCode)
	}
	if len(rep.Models) != 2 || rep.Models[0].ID != "openai/gpt-5" || len(rep.Agents) != 1 || rep.Agents[0].ID != "build" {
		t.Fatalf("doctor discovery models=%+v agents=%+v", rep.Models, rep.Agents)
	}

	// Settings CLI selects providers and enforces repository trust overrides.
	if code, _, errOut = invoke("settings", "set", "planner", "codex"); code != 0 {
		t.Fatalf("set planner code=%d err=%q", code, errOut)
	}
	if code, out, _ = invoke("settings", "get", "planner"); code != 0 || strings.TrimSpace(out) != "codex" {
		t.Fatalf("get planner code=%d out=%q", code, out)
	}
	if code, out, _ = invoke("settings", "set", "executor_model", "openrouter/anthropic/claude-sonnet-4#high"); code != 0 {
		t.Fatalf("set model code=%d", code)
	}
	if code, _, _ = invoke("settings", "trust", "--dir", ws); code != 0 {
		t.Fatalf("trust code=%d", code)
	}
	if code, out, errOut = invoke("settings", "set", "executor_agent", "build", "--project", "--dir", ws); code != 0 {
		t.Fatalf("set project agent code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, _ = invoke("settings", "get", "executor_agent", "--project", "--dir", ws); code != 0 || strings.TrimSpace(out) != "build" {
		t.Fatalf("get project agent code=%d out=%q", code, out)
	}
	code, out, errOut = invoke("settings", "list", "--json", "--dir", ws)
	if code != 0 || errOut != "" {
		t.Fatalf("settings list code=%d out=%q err=%q", code, out, errOut)
	}
	var listed struct {
		Settings struct {
			Planner       string `json:"planner"`
			ExecutorModel string `json:"executor_model"`
			ExecutorAgent string `json:"executor_agent"`
		} `json:"settings"`
		Trusted        bool `json:"trusted"`
		ProjectPresent bool `json:"project_present"`
	}
	if err := json.Unmarshal([]byte(out), &listed); err != nil {
		t.Fatal(err)
	}
	if !listed.Trusted || !listed.ProjectPresent || listed.Settings.Planner != "codex" || listed.Settings.ExecutorModel != "openrouter/anthropic/claude-sonnet-4#high" || listed.Settings.ExecutorAgent != "build" {
		t.Fatalf("effective settings mismatch: %+v\n%s", listed, out)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}
