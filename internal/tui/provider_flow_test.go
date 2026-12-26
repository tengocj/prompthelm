package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
	"github.com/prompthelm/prompthelm/internal/storage"
)

// These fake CLIs exercise the complete provider path (probe -> plan with
// questions -> brief -> approve -> execute -> persist -> resume) without
// accounts, network, or paid model calls. Each script logs its argv and stdin.
const fakeFlowCodexScript = `#!/bin/sh
case "$1" in
  --version)
    printf '%s\n' 'codex-cli 0.177.3'
    exit 0
    ;;
  --help)
    cat "$FLOW_CODEX_HELP"
    exit 0
    ;;
  login)
    if [ "$2" = "status" ]; then
      printf '%s\n' 'Logged in using ChatGPT'
      exit 0
    fi
    ;;
  exec)
    if [ "$2" = "--help" ]; then
      cat "$FLOW_CODEX_HELP"
      exit 0
    fi
    printf '%s\n' "$@" > "$FLOW_CODEX_ARGS"
    cat > "$FLOW_CODEX_PROMPT"
    printf '%s\n' '{"type":"thread.started","thread_id":"thr_flow_codex"}'
    if [ "$FLOW_PLANNER_STAGE" = "questions" ]; then
      printf '%s\n' '{"type":"item.completed","item":{"id":"i1","type":"agent_message","text":"{\"kind\":\"questions\",\"questions\":[\"Which edge cases should tests cover?\"]}"}}'
    else
      printf '%s\n' '{"type":"item.completed","item":{"id":"i2","type":"agent_message","text":"{\"kind\":\"brief\",\"brief\":{\"title\":\"Codex divide helper\",\"objective\":\"Add safe Divide to calc.go with a zero check.\",\"scope\":[\"calc.go\"],\"steps\":[\"Edit calc.go\",\"Run tests\"],\"acceptance_criteria\":[\"go test ./... passes\"],\"tests\":[\"go test ./...\"],\"commit_policy\":\"Do not commit.\"}}"}}'
    fi
    printf '%s\n' '{"type":"turn.completed","usage":{"input_tokens":20,"output_tokens":10}}'
    exit 0
    ;;
esac
exit 0
`

const fakeFlowClaudeScript = `#!/bin/sh
case "$1" in
  --version)
    printf '%s\n' '2.1.334 (Claude Code)'
    exit 0
    ;;
  --help)
    cat "$FLOW_CLAUDE_HELP"
    exit 0
    ;;
  auth)
    if [ "$2" = "status" ]; then
      printf '%s\n' '{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty","email":"flow@example.com"}'
      exit 0
    fi
    ;;
  -p|--print)
    printf '%s\n' "$@" > "$FLOW_CLAUDE_ARGS"
    cat > "$FLOW_CLAUDE_PROMPT"
    if [ "$FLOW_PLANNER_STAGE" = "questions" ]; then
      printf '%s\n' '{"type":"system","subtype":"init","session_id":"sess_flow_claude","model":"planner-model-synthetic"}'
      printf '%s\n' '{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"{\"kind\":\"questions\",\"questions\":[\"Should Divide return zero or an error?\"}]}"}]},"session_id":"sess_flow_claude"}'
      printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"kind\":\"questions\",\"questions\":[\"Should Divide return zero or an error?\"]}","session_id":"sess_flow_claude","total_cost_usd":0.01,"usage":{"input_tokens":30,"output_tokens":8}}'
    else
      printf '%s\n' '{"type":"system","subtype":"init","session_id":"sess_flow_claude","model":"planner-model-synthetic"}'
      printf '%s\n' '{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"{\"kind\":\"brief\",\"brief\":{\"title\":\"Claude divide helper\",\"objective\":\"Add Divide with a zero guard and table tests.\",\"scope\":[\"calc.go\"],\"steps\":[\"Edit calc.go\",\"Run tests\"],\"acceptance_criteria\":[\"go test ./... passes\"],\"tests\":[\"go test ./...\"],\"commit_policy\":\"Do not commit.\"}}"}]},"session_id":"sess_flow_claude"}'
      printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"kind\":\"brief\",\"brief\":{\"title\":\"Claude divide helper\",\"objective\":\"Add Divide with a zero guard and table tests.\",\"scope\":[\"calc.go\"],\"steps\":[\"Edit calc.go\",\"Run tests\"],\"acceptance_criteria\":[\"go test ./... passes\"],\"tests\":[\"go test ./...\"],\"commit_policy\":\"Do not commit.\"}}","session_id":"sess_flow_claude","total_cost_usd":0.02,"usage":{"input_tokens":40,"output_tokens":12}}'
    fi
    exit 0
    ;;
esac
exit 0
`

const fakeFlowOpenCodeScript = `#!/bin/sh
case "$1" in
  --version)
    printf '%s\n' 'flow-opencode 9.9'
    exit 0
    ;;
  run)
    if [ "$2" = "--help" ]; then
      cat "$FLOW_OPENCODE_HELP"
      exit 0
    fi
    n=0
    if [ -f "$FLOW_OC_COUNT" ]; then n=$(cat "$FLOW_OC_COUNT"); fi
    n=$((n+1))
    printf '%s' "$n" > "$FLOW_OC_COUNT"
    printf '%s\n' "$@" > "$FLOW_OC_ARGS.$n"
    printf '\n// fake opencode run %s\n' "$n" >> calc.go
    printf '%s\n' '{"type":"step_start","timestamp":1700000000000,"sessionID":"ses-flow-1","part":{"id":"p1","sessionID":"ses-flow-1"}}'
    printf '%s\n' '{"type":"tool_use","timestamp":1700000000001,"sessionID":"ses-flow-1","part":{"id":"call-1","tool":"bash","state":{"status":"completed","input":{"command":"go test ./..."},"output":"--- PASS: TestDivide (0.00s)\nPASS\nok calc\n","title":"go test"}}}'
    if [ "$n" -gt 1 ]; then
      printf '%s\n' '{"type":"text","timestamp":1700000000002,"sessionID":"ses-flow-1","part":{"id":"t-resume","messageID":"m1","text":"continued approved work"}}'
    else
      printf '%s\n' '{"type":"text","timestamp":1700000000002,"sessionID":"ses-flow-1","part":{"id":"t-done","messageID":"m1","text":"added Divide helper"}}'
      printf '%s\n' '{"type":"tool_use","timestamp":1700000000003,"sessionID":"ses-flow-1","part":{"id":"call-2","tool":"task","state":{"status":"completed","input":{"subagent_type":"tester","description":"verify tests"},"output":"done"}}}'
    fi
    printf '%s\n' '{"type":"step_finish","timestamp":1700000000004,"sessionID":"ses-flow-1","part":{"id":"p1","reason":"stop","cost":0.02,"tokens":{"input":50,"output":10,"total":60}}}'
    exit 0
    ;;
  models)
    printf 'provider-a/model-a\n'
    exit 0
    ;;
  debug)
    printf '%s\n' '[{"id":"build","name":"Build","mode":"primary"}]'
    exit 0
    ;;
esac
exit 0
`

const fakeFlowOpenCodeHelp = `Usage: opencode run [options] [message]

Options:
  --format <format>   output format (json)
  -m, --model <model> model ID
  --agent <agent>     agent ID
  -s, --session <id>  resume a session
  --auto              auto approve permissions
`

func writeFlowExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func newProviderWorkspace(t *testing.T) string {
	t.Helper()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", ws}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	runGit("config", "user.name", "Flow Test")
	runGit("config", "user.email", "flow@example.com")
	if err := os.WriteFile(filepath.Join(ws, "calc.go"), []byte("package calc\n\nfunc Add(a, b int) int { return a + b }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "calc.go")
	runGit("commit", "-q", "-m", "initial")
	return ws
}

func readFlowFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func TestProviderEndToEndFlowsWithFakeCLIs(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	helpDir, err := filepath.Abs(filepath.Join("..", "planner", "testdata"))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name         string
		planner      string
		plannerModel string
		model        string
		agent        string
		autoCommit   bool
		projectRepo  bool
		argsEnv      string
		argsSuffix   string
	}{
		{
			name:         "codex",
			planner:      settings.PlannerCodex,
			plannerModel: "planner-model-a",
			model:        "provider-b/team/model-b#high",
			agent:        "build",
			argsEnv:      "FLOW_CODEX_ARGS",
			argsSuffix:   "",
		},
		{
			name:         "claude-with-trusted-repo-override",
			planner:      settings.PlannerClaude,
			plannerModel: "planner-model-synthetic",
			model:        "provider-a/model-a",
			agent:        "reviewer",
			autoCommit:   true,
			projectRepo:  true,
			argsEnv:      "FLOW_CLAUDE_ARGS",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bin := t.TempDir()
			ws := newProviderWorkspace(t)
			writeFlowExecutable(t, filepath.Join(bin, "codex"), fakeFlowCodexScript)
			writeFlowExecutable(t, filepath.Join(bin, "claude"), fakeFlowClaudeScript)
			writeFlowExecutable(t, filepath.Join(bin, "opencode"), fakeFlowOpenCodeScript)
			helpFile := filepath.Join(t.TempDir(), "opencode_help.txt")
			if err := os.WriteFile(helpFile, []byte(fakeFlowOpenCodeHelp), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
			t.Setenv("FLOW_CODEX_HELP", filepath.Join(helpDir, "codex_exec_help.txt"))
			t.Setenv("FLOW_CLAUDE_HELP", filepath.Join(helpDir, "claude_help.txt"))
			t.Setenv("FLOW_OPENCODE_HELP", helpFile)
			t.Setenv("FLOW_PLANNER_STAGE", "questions")
			t.Setenv("FLOW_CODEX_ARGS", filepath.Join(t.TempDir(), "codex_args.txt"))
			t.Setenv("FLOW_CODEX_PROMPT", filepath.Join(t.TempDir(), "codex_prompt.txt"))
			t.Setenv("FLOW_CLAUDE_ARGS", filepath.Join(t.TempDir(), "claude_args.txt"))
			t.Setenv("FLOW_CLAUDE_PROMPT", filepath.Join(t.TempDir(), "claude_prompt.txt"))
			ocDir := t.TempDir()
			t.Setenv("FLOW_OC_COUNT", filepath.Join(ocDir, "count"))
			t.Setenv("FLOW_OC_ARGS", filepath.Join(ocDir, "args"))

			cfg := filepath.Join(t.TempDir(), "cfg")
			data := filepath.Join(t.TempDir(), "data")
			s := settings.Defaults()
			s.Planner = tc.planner
			s.PlannerModel = tc.plannerModel
			if tc.projectRepo {
				s.Trust(ws)
				model, agent, auto := tc.model, tc.agent, tc.autoCommit
				proj := settings.Project{Version: 1, ExecutorModel: &model, ExecutorAgent: &agent, AutoCommit: &auto}
				if err := settings.SaveProject(ws, s, proj); err != nil {
					t.Fatal(err)
				}
				// Global executor settings are intentionally different to prove
				// the trusted repository override is what the flow uses.
				s.ExecutorModel = "stale/global-model"
				s.ExecutorAgent = "stale-agent"
			} else {
				s.ExecutorModel = tc.model
				s.ExecutorAgent = tc.agent
				s.AutoCommit = tc.autoCommit
			}
			if err := settings.SaveGlobal(cfg, s); err != nil {
				t.Fatal(err)
			}

			m := New(Options{Paths: storage.Paths{ConfigDir: cfg, DataDir: data}, Workspace: ws, NoColor: true, Now: time.Now})
			m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
			pump(m, m.Init())
			if m.Mode() != ModeHome {
				t.Fatalf("initial mode=%s view:\n%s", m.Mode(), plainView(m))
			}
			if !m.svc.Trusted && tc.projectRepo {
				t.Fatalf("workspace not loaded as trusted: %+v", m.svc)
			}
			if m.model != tc.model || m.agent != tc.agent {
				t.Fatalf("effective model/agent = %q/%q, want %q/%q", m.model, m.agent, tc.model, tc.agent)
			}
			if !m.caps[tc.planner].Installed || !m.caps[tc.planner].AuthOK {
				t.Fatalf("planner probe failed: %+v", m.caps[tc.planner])
			}
			if !m.openCode.Installed || m.openCode.Version != "flow-opencode 9.9" {
				t.Fatalf("opencode probe failed: %+v", m.openCode)
			}

			const task = "Add a safe Divide helper to calc.go"
			send(m, task)
			sendAndPump(m, "enter")
			if m.Mode() != ModeQuestions {
				t.Fatalf("after task mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
			}
			questionsView := plainView(m)
			if !strings.Contains(questionsView, "edge cases") && !strings.Contains(questionsView, "zero or an error") {
				t.Fatalf("planner questions missing:\n%s", questionsView)
			}
			assertFrameBounds(t, m)
			plannerArgs := readFlowFile(t, os.Getenv(tc.argsEnv))
			plannerPrompt := readFlowFile(t, os.Getenv(map[string]string{
				settings.PlannerCodex:  "FLOW_CODEX_PROMPT",
				settings.PlannerClaude: "FLOW_CLAUDE_PROMPT",
			}[tc.planner]))
			if !strings.Contains(plannerPrompt, task) {
				t.Fatalf("planner stdin missing task:\n%s", plannerPrompt)
			}
			switch tc.planner {
			case settings.PlannerCodex:
				for _, want := range []string{"--json", "read-only", tc.plannerModel} {
					if !strings.Contains(plannerArgs, want) {
						t.Fatalf("codex argv missing %q:\n%s", want, plannerArgs)
					}
				}
			case settings.PlannerClaude:
				for _, want := range []string{"--output-format", "stream-json", "--permission-mode", "plan", "Read,Glob,Grep", tc.plannerModel} {
					if !strings.Contains(plannerArgs, want) {
						t.Fatalf("claude argv missing %q:\n%s", want, plannerArgs)
					}
				}
			}

			t.Setenv("FLOW_PLANNER_STAGE", "brief")
			send(m, "Return zero for now and cover table tests.")
			sendAndPump(m, "enter")
			if m.Mode() != ModeBrief {
				t.Fatalf("after answer mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
			}
			if m.brief == nil || m.brief.Objective == "" {
				t.Fatalf("planner brief missing: %+v", m.brief)
			}
			assertFrameBounds(t, m)

			sendAndPump(m, "a")
			if m.Mode() != ModeApproval {
				t.Fatalf("approval mode=%s err=%q", m.Mode(), m.errMsg)
			}
			approval := plainView(m)
			for _, want := range []string{tc.model, tc.agent, "Working directory", tc.planner, "standard"} {
				if !strings.Contains(approval, want) {
					t.Fatalf("approval missing %q:\n%s", want, approval)
				}
			}
			if m.workspace != ws {
				t.Fatalf("approval workspace=%q want %q", m.workspace, ws)
			}
			assertFrameBounds(t, m)

			sendAndPump(m, "enter")
			if m.Mode() != ModeRunning {
				t.Fatalf("run mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
			}
			first := m.Run()
			if first == nil || first.Status != state.StatusCompleted {
				t.Fatalf("run did not complete: %+v", first)
			}
			if first.SessionID != "ses-flow-1" || first.ExecutorModel != tc.model || first.AgentName != tc.agent || first.Planner != tc.planner {
				t.Fatalf("run metadata mismatch: %+v", first)
			}
			if len(first.Tests) == 0 || !first.Tests[0].Reported || !strings.Contains(first.Tests[0].Status, "pass") {
				t.Fatalf("reported tests missing: %+v", first.Tests)
			}
			if len(first.ChangedFiles) == 0 || first.ChangedFiles[0].Path != "calc.go" {
				t.Fatalf("git-verified changed files missing: %+v", first.ChangedFiles)
			}
			if tc.autoCommit {
				if len(first.Commits) == 0 || !first.AutoCommitted {
					t.Fatalf("auto-commit evidence missing: commits=%+v auto=%v", first.Commits, first.AutoCommitted)
				}
			} else if len(first.Commits) != 0 || first.AutoCommitted {
				t.Fatalf("unexpected commit with auto-commit off: %+v", first.Commits)
			}
			if len(first.Agents) < 2 {
				t.Fatalf("child agent evidence missing: %+v", first.Agents)
			}
			runView := plainView(m)
			for _, want := range []string{"TIMELINE", "Evidence", "reported", "calc.go"} {
				if !strings.Contains(runView, want) {
					t.Fatalf("run view missing %q:\n%s", want, runView)
				}
			}
			assertFrameBounds(t, m)

			ocArgs := readFlowFile(t, os.Getenv("FLOW_OC_ARGS")+".1")
			for _, want := range []string{"--format\njson", "--model\n" + tc.model, "--agent\n" + tc.agent} {
				if !strings.Contains(ocArgs, want) {
					t.Fatalf("opencode argv missing %q:\n%s", want, ocArgs)
				}
			}
			if strings.Contains(ocArgs, "--auto") {
				t.Fatalf("standard permissions passed --auto:\n%s", ocArgs)
			}
			if !strings.Contains(ocArgs, m.brief.Objective) {
				t.Fatalf("opencode argv missing approved prompt:\n%s", ocArgs)
			}

			loaded, err := m.svc.Store.LoadRun(first.ID)
			if err != nil {
				t.Fatalf("load saved run: %v", err)
			}
			if loaded.Status != state.StatusCompleted || len(loaded.Events) == 0 || loaded.Brief == nil {
				t.Fatalf("saved run incomplete: %+v", loaded)
			}

			// Resume the persisted session through the runs screen.
			sendAndPump(m, "esc")
			if m.Mode() != ModeHome {
				t.Fatalf("esc from run mode=%s", m.Mode())
			}
			slash(m, "/runs")
			if m.Mode() != ModeRuns {
				t.Fatalf("runs mode=%s", m.Mode())
			}
			found := false
			for i, r := range m.runs {
				if r.ID == first.ID {
					m.runIdx = i
					found = true
				}
			}
			if !found {
				t.Fatalf("saved run %s missing from runs browser", first.ID)
			}
			sendAndPump(m, "r")
			if m.Mode() != ModeApproval {
				t.Fatalf("resume approval mode=%s err=%q", m.Mode(), m.errMsg)
			}
			if !strings.Contains(plainView(m), "ses-flow-1") || m.pendingResume == nil {
				t.Fatalf("resume screen missing session:\n%s", plainView(m))
			}
			sendAndPump(m, "enter")
			if m.Mode() != ModeRunning {
				t.Fatalf("resumed run mode=%s err=%q", m.Mode(), m.errMsg)
			}
			second := m.Run()
			if second == nil || second.Status != state.StatusCompleted {
				t.Fatalf("resumed run did not complete: %+v", second)
			}
			if second.ID == first.ID || second.ResumeOf != first.ID || !second.ResumedSession || second.SessionID != first.SessionID {
				t.Fatalf("resume metadata mismatch: %+v", second)
			}
			if !strings.Contains(second.Prompt, "Continue the approved brief from where the previous run stopped") {
				t.Fatalf("resume prompt not continuation:\n%s", second.Prompt)
			}
			resumeArgs := readFlowFile(t, os.Getenv("FLOW_OC_ARGS")+".2")
			if !strings.Contains(resumeArgs, "--session\nses-flow-1") {
				t.Fatalf("resume argv missing session:\n%s", resumeArgs)
			}
			if !strings.Contains(resumeArgs, "Continue the approved brief") {
				t.Fatalf("resume argv missing continuation prompt:\n%s", resumeArgs)
			}
			if tc.autoCommit && len(second.ChangedFiles) == 0 {
				// The resumed run appends another change; git evidence must still work.
				t.Fatalf("resumed run lost changed-file evidence: %+v", second.ChangedFiles)
			}
		})
	}
}
