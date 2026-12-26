package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
)

// Fake provider scripts for PTY integration flows. They follow the same
// adapter contracts as the TUI verification scripts but run inside a real
// child process driven through a pseudo-terminal.
const ptyFakeCodex = `#!/bin/sh
case "$1" in
  --version)
    printf '%s\n' 'codex-cli 0.177.3'
    exit 0
    ;;
  --help)
    cat "$PTY_CODEX_HELP"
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
      cat "$PTY_CODEX_HELP"
      exit 0
    fi
    printf '%s\n' "$@" > "$PTY_PLANNER_ARGS"
    cat > "$PTY_PLANNER_PROMPT"
    n=0
    if [ -f "$PTY_PLANNER_COUNT" ]; then n=$(cat "$PTY_PLANNER_COUNT"); fi
    n=$((n+1))
    printf '%s' "$n" > "$PTY_PLANNER_COUNT"
    if grep -q 'Make it smaller' "$PTY_PLANNER_PROMPT"; then
      reply='{"kind":"brief","brief":{"title":"Safe divide helper (refined)","objective":"Add Divide with a zero guard and table tests (refined).","scope":["calc.go"],"steps":["Edit calc.go with a zero guard","Run table tests"],"acceptance_criteria":["go test ./... passes"],"tests":["go test ./..."],"commit_policy":"Commit after every step."}}'
    elif [ "$n" -eq 1 ]; then
      reply='{"kind":"questions","questions":["Should Divide return zero or an error for divisor 0?"]}'
    else
      reply='{"kind":"brief","brief":{"title":"Safe divide helper","objective":"Add Divide with a zero guard and table tests.","scope":["calc.go"],"steps":["Edit calc.go with a zero guard","Run table tests"],"acceptance_criteria":["go test ./... passes"],"tests":["go test ./..."],"commit_policy":"Commit after every step."}}'
    fi
    escaped=$(printf '%s' "$reply" | sed 's/"/\\"/g')
    printf '%s\n' '{"type":"thread.started","thread_id":"thr_pty_codex"}'
    printf '{"type":"item.completed","item":{"id":"i1","type":"agent_message","text":"%s"}}\n' "$escaped"
    printf '%s\n' '{"type":"turn.completed","usage":{"input_tokens":20,"output_tokens":10}}'
    exit 0
    ;;
esac
exit 0
`

const ptyFakeClaude = `#!/bin/sh
case "$1" in
  --version)
    printf '%s\n' '2.1.334 (Claude Code)'
    exit 0
    ;;
  --help)
    cat "$PTY_CLAUDE_HELP"
    exit 0
    ;;
  auth)
    if [ "$2" = "status" ]; then
      printf '%s\n' '{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty","email":"pty@example.com"}'
      exit 0
    fi
    ;;
  -p|--print)
    printf '%s\n' "$@" > "$PTY_PLANNER_ARGS"
    cat > "$PTY_PLANNER_PROMPT"
    n=0
    if [ -f "$PTY_PLANNER_COUNT" ]; then n=$(cat "$PTY_PLANNER_COUNT"); fi
    n=$((n+1))
    printf '%s' "$n" > "$PTY_PLANNER_COUNT"
    printf '%s\n' '{"type":"system","subtype":"init","session_id":"sess_pty_claude","model":"planner-model-synthetic"}'
    if [ "$n" -eq 1 ]; then
      reply='{"kind":"questions","questions":["Should Divide return zero or an error for divisor 0?"]}'
    else
      reply='{"kind":"brief","brief":{"title":"Claude divide helper","objective":"Add Divide with a zero guard and table tests.","scope":["calc.go"],"steps":["Edit calc.go with a zero guard","Run table tests"],"acceptance_criteria":["go test ./... passes"],"tests":["go test ./..."],"commit_policy":"Do not commit."}}'
    fi
    escaped=$(printf '%s' "$reply" | sed 's/"/\\"/g')
    printf '{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"%s"}]},"session_id":"sess_pty_claude"}\n' "$escaped"
    printf '{"type":"result","subtype":"success","is_error":false,"result":"%s","session_id":"sess_pty_claude","total_cost_usd":0.02,"usage":{"input_tokens":40,"output_tokens":12}}\n' "$escaped"
    exit 0
    ;;
esac
exit 0
`

const ptyFakeOpenCode = `#!/bin/sh
case "$1" in
  --version)
    printf '%s\n' 'pty-opencode 9.9'
    exit 0
    ;;
  run)
    if [ "$2" = "--help" ]; then
      cat "$PTY_OPENCODE_HELP"
      exit 0
    fi
    n=0
    if [ -f "$PTY_OC_COUNT" ]; then n=$(cat "$PTY_OC_COUNT"); fi
    n=$((n+1))
    printf '%s' "$n" > "$PTY_OC_COUNT"
    printf '%s\n' "$@" > "$PTY_OC_ARGS.$n"
    prev=""
    sid=""
    for a in "$@"; do
      if [ "$prev" = "--" ]; then printf '%s' "$a" > "$PTY_OC_PROMPT.$n"; fi
      if [ "$prev" = "--session" ] || [ "$prev" = "-s" ]; then sid="$a"; fi
      prev="$a"
    done
    mode="${PTY_OC_MODE:-normal}"
    if [ "$mode" = "recovery" ]; then
      if [ "$n" -eq 1 ]; then mode="denied"; elif [ "$n" -eq 2 ]; then mode="fail"; else mode="normal"; fi
    fi
    if [ "$mode" = "fail" ]; then
      printf 'Temporary provider failure\n' >&2
      exit 3
    fi
    if [ -z "$sid" ]; then sid="ses-pty-$n"; fi
    if [ "$mode" = "sleep" ]; then
      printf '\n// pty fake run %s\n' "$n" >> calc.go
      printf '{"type":"step_start","timestamp":1700000000000,"sessionID":"%s","part":{"id":"p1","sessionID":"%s"}}\n' "$sid" "$sid"
      printf '{"type":"text","timestamp":1700000000001,"sessionID":"%s","part":{"id":"t1","messageID":"m1","text":"working before interruption"}}\n' "$sid"
      printf '{"type":"tool_use","timestamp":1700000000002,"sessionID":"%s","part":{"id":"call-1","tool":"task","state":{"status":"completed","input":{"subagent_type":"reviewer","description":"review in progress"},"output":"reviewed","title":"review"}}}\n' "$sid"
      printf '{"type":"tool_use","timestamp":1700000000003,"sessionID":"%s","part":{"id":"call-2","tool":"bash","state":{"status":"running","input":{"command":"go test ./..."},"title":"go test ./..."}}}\n' "$sid"
      sleep 30
      exit 0
    fi
    if [ "$mode" = "denied" ]; then
      printf '\n// pty fake run %s\n' "$n" >> calc.go
      printf '%s\n' 'permission requested but auto-rejected in non-interactive mode' >&2
      printf '%s\n' '{"type":"step_start","timestamp":1700000000000,"part":{"id":"p1"}}'
      printf '%s\n' '{"type":"tool_use","timestamp":1700000000001,"part":{"id":"call-1","tool":"task","state":{"status":"completed","input":{"subagent_type":"tester","description":"verify tests"},"output":"done"}}}'
      printf '%s\n' '{"type":"tool_use","timestamp":1700000000002,"part":{"id":"call-2","tool":"bash","state":{"status":"completed","input":{"command":"go test ./..."},"output":"--- PASS: TestDivide (0.00s)\\nPASS\\nok calc\\n","title":"go test ./..."}}}'
      printf '%s\n' '{"type":"text","timestamp":1700000000003,"part":{"id":"t1","messageID":"m1","text":"implementation complete without usage figures"}}'
      printf '%s\n' '{"type":"step_finish","timestamp":1700000000004,"part":{"id":"p1","reason":"stop"}}'
      exit 0
    fi
    printf '\n// pty fake run %s\n' "$n" >> calc.go
    long=$(awk 'BEGIN { for (i=0; i<24; i++) printf "output-%02d ", i }')
    printf '{"type":"step_start","timestamp":1700000000000,"sessionID":"%s","part":{"id":"p1","sessionID":"%s"}}\n' "$sid" "$sid"
    printf '{"type":"tool_use","timestamp":1700000000001,"sessionID":"%s","part":{"id":"call-1","tool":"task","state":{"status":"completed","input":{"subagent_type":"tester","description":"verify tests"},"output":"done"}}}\n' "$sid"
    printf '{"type":"tool_use","timestamp":1700000000002,"sessionID":"%s","part":{"id":"call-2","tool":"bash","state":{"status":"completed","input":{"command":"go test ./... -v"},"output":"%s\\n--- PASS: TestDivide (0.00s)\\nPASS\\nok calc\\n","title":"go test ./..."}}}\n' "$sid" "$long"
    printf '{"type":"text","timestamp":1700000000003,"sessionID":"%s","part":{"id":"t1","messageID":"m1","text":"implementation complete run %s"}}\n' "$sid" "$n"
    printf '{"type":"step_finish","timestamp":1700000000004,"sessionID":"%s","part":{"id":"p1","reason":"stop","cost":0.02,"tokens":{"input":50,"output":10,"total":60}}}\n' "$sid"
    exit 0
    ;;
  export)
    printf '{"id":"%s","title":"pty","directory":"%s","tokens":{"input":111,"output":22},"cost":0.004}\n' "$2" "$PTY_WS"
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

const ptyFakeOpenCodeHelp = `Usage: opencode run [options] [message]

Options:
  --format <format>   output format (json)
  -m, --model <model> model ID
  --agent <agent>     agent ID
  -s, --session <id>  resume a session
  --auto              auto approve permissions
`

type ptyProviderEnv struct {
	envDir string
}

func setupPTYProviders(t *testing.T) ptyProviderEnv {
	t.Helper()
	bin := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("codex", ptyFakeCodex)
	write("claude", ptyFakeClaude)
	write("opencode", ptyFakeOpenCode)
	helpDir, err := filepath.Abs(filepath.Join("..", "..", "internal", "planner", "testdata"))
	if err != nil {
		t.Fatal(err)
	}
	opencodeHelp := filepath.Join(t.TempDir(), "opencode_help.txt")
	if err := os.WriteFile(opencodeHelp, []byte(ptyFakeOpenCodeHelp), 0o600); err != nil {
		t.Fatal(err)
	}
	envDir := t.TempDir()
	origPATH := os.Getenv("PATH")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin"+string(os.PathListSeparator)+origPATH)
	t.Setenv("PTY_CODEX_HELP", filepath.Join(helpDir, "codex_exec_help.txt"))
	t.Setenv("PTY_CLAUDE_HELP", filepath.Join(helpDir, "claude_help.txt"))
	t.Setenv("PTY_OPENCODE_HELP", opencodeHelp)
	t.Setenv("PTY_PLANNER_COUNT", filepath.Join(envDir, "planner_count"))
	t.Setenv("PTY_PLANNER_ARGS", filepath.Join(envDir, "planner_args.txt"))
	t.Setenv("PTY_PLANNER_PROMPT", filepath.Join(envDir, "planner_prompt.txt"))
	t.Setenv("PTY_OC_COUNT", filepath.Join(envDir, "oc_count"))
	t.Setenv("PTY_OC_ARGS", filepath.Join(envDir, "oc_args"))
	t.Setenv("PTY_OC_PROMPT", filepath.Join(envDir, "oc_prompt"))
	t.Setenv("PTY_OC_MODE", "normal")
	return ptyProviderEnv{envDir: envDir}
}

func newPTYGitWorkspace(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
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
	runGit("config", "user.name", "PTY Test")
	runGit("config", "user.email", "pty@example.com")
	for name, body := range map[string]string{
		"calc.go":    "package calc\n\nfunc Add(a, b int) int { return a + b }\n",
		"notes.txt":  "personal notes\n",
		"staged.txt": "staged base\n",
	} {
		if err := os.WriteFile(filepath.Join(ws, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", "calc.go", "notes.txt", "staged.txt")
	runGit("commit", "-q", "-m", "initial")
	t.Setenv("PTY_WS", ws)
	return ws
}

func configurePTYSettings(t *testing.T, root, ws, planner, plannerModel, model, agent, gitPolicy string) {
	t.Helper()
	s := settings.Defaults()
	s.Planner = planner
	s.PlannerModel = plannerModel
	s.ExecutorModel = model
	s.ExecutorAgent = agent
	s.Permissions = settings.PermissionsStandard
	s.GitPolicy = gitPolicy
	s.AutoCommit = gitPolicy != settings.GitPolicyOff
	s.Trust(ws)
	if err := settings.SaveGlobal(filepath.Join(root, "cfg"), s); err != nil {
		t.Fatal(err)
	}
}

func loadPTYRuns(t *testing.T, dataDir string) []state.Run {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dataDir, "runs"))
	if err != nil {
		t.Fatalf("read runs dir: %v", err)
	}
	var runs []state.Run
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dataDir, "runs", ent.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var r state.Run
		if err := json.Unmarshal(data, &r); err != nil {
			t.Fatalf("decode %s: %v", ent.Name(), err)
		}
		runs = append(runs, r)
	}
	if len(runs) == 0 {
		t.Fatalf("no run journals under %s", dataDir)
	}
	return runs
}

func runByStatus(t *testing.T, runs []state.Run, status state.Status) state.Run {
	t.Helper()
	for _, r := range runs {
		if r.Status == status {
			return r
		}
	}
	t.Fatalf("no run with status %s in %d runs", status, len(runs))
	return state.Run{}
}

func readPTYFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestPTYFakeProviderMouseFlowExactBytesNoColorAndSafeGit(t *testing.T) {
	if testing.Short() {
		t.Skip("pty integration test")
	}
	env := setupPTYProviders(t)
	ws := newPTYGitWorkspace(t)
	root := t.TempDir()
	configurePTYSettings(t, root, ws, settings.PlannerCodex, "planner-model-a", "provider-a/model-a", "build", settings.GitPolicyEnd)
	// Pre-existing user changes: one unstaged modification, one staged
	// modification, one untracked file. Auto-commit must leave all untouched.
	if err := os.WriteFile(filepath.Join(ws, "notes.txt"), []byte("personal notes edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "staged.txt"), []byte("staged base\nstaged user edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", ws, "add", "staged.txt").CombinedOutput(); err != nil {
		t.Fatalf("stage unrelated file: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(ws, "keep.txt"), []byte("untracked user file\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := startPTYSessionAt(t, 80, 24, []string{"--no-color"}, nil, ws, root)
	s.waitFor("What should we build?", 5*time.Second)
	s.waitFor("OpenAI via Codex", 5*time.Second)

	// Mouse-only action sequence with typed text (including Unicode). Buttons
	// live on row 2 in SGR coordinates; typed text is the only keyboard input.
	const task = "Add café 除法 safe divide helper"
	s.send(task)
	s.send("\x1b[<0;2;2M") // click [Plan]
	s.waitFor("planner needs a little context", 5*time.Second)
	s.send("Return zero ✅ and add table tests.")
	s.send("\x1b[<0;2;2M") // click [Send answer]
	s.waitFor("Review the execution brief", 5*time.Second)
	s.send("\x1b[<0;2;2M") // click [Review]
	s.waitFor("Approve execution", 5*time.Second)
	// Double-click Approve & run: the second press at the same cell must not
	// launch a second run or navigate on the running screen.
	s.send("\x1b[<0;12;2M\x1b[<0;12;2M")
	s.waitFor("Run completed", 8*time.Second)

	runs := loadPTYRuns(t, filepath.Join(root, "data"))
	if len(runs) != 1 {
		t.Fatalf("mouse flow wrote %d runs, want 1: %+v", len(runs), runs)
	}
	run := runs[0]
	if run.Status != state.StatusCompleted {
		t.Fatalf("run status=%s err=%q", run.Status, run.Error)
	}
	if run.Planner != settings.PlannerCodex || run.PlannerModel != "planner-model-a" ||
		run.ExecutorModel != "provider-a/model-a" || run.AgentName != "build" {
		t.Fatalf("run provenance wrong: %+v", run)
	}
	if !strings.Contains(run.Task, "café 除法") {
		t.Fatalf("Unicode task lost: %q", run.Task)
	}
	if run.PromptHash != event.Hash(run.Prompt) || run.ApprovalHash == "" || len(run.ApprovalHash) != 64 {
		t.Fatalf("prompt/approval hash mismatch: promptHash=%q approval=%q", run.PromptHash, run.ApprovalHash)
	}
	// Exact transmitted bytes after "--" equal the saved approved prompt.
	delivered := readPTYFile(t, filepath.Join(env.envDir, "oc_prompt.1"))
	if delivered != run.Prompt {
		t.Fatalf("transmitted prompt bytes differ:\ndelivered=%q\nsaved=%q", delivered, run.Prompt)
	}
	sawText, sawLong := false, false
	for _, e := range run.Events {
		if strings.Contains(e.Text, "implementation complete") {
			sawText = true
		}
		if strings.Contains(e.Text, "output-00") || strings.Contains(e.Text, "output-23") {
			sawLong = true
		}
	}
	if !sawText || !sawLong {
		t.Fatalf("completed run missing assistant text/long output: text=%v long=%v events=%d", sawText, sawLong, len(run.Events))
	}
	if got := strings.TrimSpace(readPTYFile(t, filepath.Join(env.envDir, "oc_count"))); got != "1" {
		t.Fatalf("opencode invocations=%q want 1", got)
	}
	args := readPTYFile(t, filepath.Join(env.envDir, "oc_args.1"))
	for _, want := range []string{"--format\njson", "--model\nprovider-a/model-a", "--agent\nbuild"} {
		if !strings.Contains(args, want) {
			t.Fatalf("opencode argv missing %q:\n%s", want, args)
		}
	}
	if strings.Contains(args, "--auto") {
		t.Fatalf("standard permissions passed --auto:\n%s", args)
	}
	// Safe Git: one auto-end commit containing only the run's file; staged,
	// unstaged and untracked user work stays intact.
	if !run.AutoCommitted || len(run.Commits) != 1 || run.Commits[0].Trigger != "auto-end" {
		t.Fatalf("auto-end commit evidence wrong: auto=%v commits=%+v", run.AutoCommitted, run.Commits)
	}
	show, err := exec.Command("git", "-C", ws, "show", "--name-only", "--pretty=format:", "HEAD").CombinedOutput()
	if err != nil {
		t.Fatalf("git show: %v\n%s", err, show)
	}
	changed := strings.Fields(string(show))
	if len(changed) != 1 || changed[0] != "calc.go" {
		t.Fatalf("auto-end commit touched unexpected paths: %v", changed)
	}
	statusOut, err := exec.Command("git", "-C", ws, "status", "--porcelain").CombinedOutput()
	if err != nil {
		t.Fatalf("git status: %v\n%s", err, statusOut)
	}
	status := string(statusOut)
	for _, want := range []string{" M notes.txt", "M  staged.txt", "?? keep.txt"} {
		if !strings.Contains(status, want) {
			t.Fatalf("pre-existing user work not preserved; missing %q in:\n%s", want, status)
		}
	}
	if strings.Contains(status, "calc.go") {
		t.Fatalf("run-changed file left dirty after auto-commit:\n%s", status)
	}
	cached, err := exec.Command("git", "-C", ws, "diff", "--cached", "--name-only").CombinedOutput()
	if err != nil {
		t.Fatalf("git cached diff: %v", err)
	}
	if strings.TrimSpace(string(cached)) != "staged.txt" {
		t.Fatalf("staged user change not preserved: %q", cached)
	}
	// No-color output contains no foreground/background color SGR sequences.
	out := s.output()
	if strings.Contains(out, "\x1b[38;") || strings.Contains(out, "\x1b[48;") {
		t.Fatalf("--no-color output contained color SGR sequences; tail:\n%s", s.tail(1200))
	}
	s.send("\x03")
	if code := s.waitExit(4 * time.Second); code != 0 {
		t.Fatalf("exit code=%d", code)
	}
	out = s.output()
	if !strings.Contains(out, "\x1b[?1049h") || !strings.Contains(out, "\x1b[?1049l") || !strings.Contains(out, "\x1b[?25h") {
		t.Fatalf("terminal restore sequences missing; tail:\n%s", s.tail(1200))
	}
}

func TestPTYFakeProviderKeyboardParityClaude(t *testing.T) {
	if testing.Short() {
		t.Skip("pty integration test")
	}
	env := setupPTYProviders(t)
	ws := newPTYGitWorkspace(t)
	root := t.TempDir()
	configurePTYSettings(t, root, ws, settings.PlannerClaude, "planner-model-synthetic", "provider-a/model-a", "reviewer", settings.GitPolicyOff)
	s := startPTYSessionAt(t, 120, 40, nil, nil, ws, root)
	s.waitFor("What should we build?", 5*time.Second)
	s.waitFor("Anthropic via Claude", 5*time.Second)
	s.send("add a guarded divide helper")
	s.send("\r")
	s.waitFor("planner needs a little context", 5*time.Second)
	s.send("Return zero for zero divisor; use table tests.\r")
	s.waitFor("Review the execution brief", 5*time.Second)
	s.send("a")
	s.waitFor("Approve execution", 5*time.Second)
	s.send("\r")
	s.waitFor("Run completed", 8*time.Second)
	s.waitFor("implementation complete", 8*time.Second)

	runs := loadPTYRuns(t, filepath.Join(root, "data"))
	if len(runs) != 1 {
		t.Fatalf("keyboard flow wrote %d runs, want 1", len(runs))
	}
	run := runs[0]
	if run.Status != state.StatusCompleted || run.Planner != settings.PlannerClaude ||
		run.PlannerModel != "planner-model-synthetic" || run.AgentName != "reviewer" {
		t.Fatalf("keyboard run provenance wrong: %+v", run)
	}
	if run.PromptHash != event.Hash(run.Prompt) {
		t.Fatalf("prompt hash mismatch: %q", run.PromptHash)
	}
	delivered := readPTYFile(t, filepath.Join(env.envDir, "oc_prompt.1"))
	if delivered != run.Prompt {
		t.Fatalf("keyboard prompt bytes differ:\ndelivered=%q\nsaved=%q", delivered, run.Prompt)
	}
	plannerArgs := readPTYFile(t, filepath.Join(env.envDir, "planner_args.txt"))
	for _, want := range []string{"--permission-mode", "plan", "planner-model-synthetic"} {
		if !strings.Contains(plannerArgs, want) {
			t.Fatalf("Claude planner argv missing %q:\n%s", want, plannerArgs)
		}
	}
	if len(run.Commits) != 0 || run.AutoCommitted {
		t.Fatalf("Git policy off committed: %+v auto=%v", run.Commits, run.AutoCommitted)
	}
	if len(run.ChangedFiles) == 0 || run.ChangedFiles[0].Path != "calc.go" || run.ChangedFiles[0].Committed {
		t.Fatalf("off-policy changed file evidence wrong: %+v", run.ChangedFiles)
	}
	if run.Summary == nil || run.Summary.Outcome == "" || len(run.Summary.Uncommitted) == 0 || len(run.Summary.NextActions) == 0 {
		t.Fatalf("keyboard run summary incomplete: %+v", run.Summary)
	}
	// The fake provider emitted a long tool output line; the saved journal
	// keeps it bounded/sanitized and the view remains usable.
	longSeen := false
	for _, e := range run.Events {
		if strings.Contains(e.Text, "output-00") {
			longSeen = true
			break
		}
	}
	if !longSeen {
		t.Fatalf("long provider output not recorded in run events")
	}
	s.send("\x03")
	if code := s.waitExit(4 * time.Second); code != 0 {
		t.Fatalf("exit code=%d", code)
	}
}

func TestPTYFakeProviderMissingEvidenceFailureAndResumeRecovery(t *testing.T) {
	if testing.Short() {
		t.Skip("pty integration test")
	}
	env := setupPTYProviders(t)
	t.Setenv("PTY_OC_MODE", "recovery")
	ws := newPTYGitWorkspace(t)
	root := t.TempDir()
	configurePTYSettings(t, root, ws, settings.PlannerCodex, "planner-model-a", "provider-a/model-a", "build", settings.GitPolicyOff)
	s := startPTYSessionAt(t, 100, 30, nil, nil, ws, root)
	s.waitFor("What should we build?", 5*time.Second)
	s.waitFor("OpenAI via Codex", 5*time.Second)

	// Run 1: completed but with permission auto-rejection and missing
	// session/usage evidence.
	s.send("add a guarded divide helper\r")
	s.waitFor("planner needs a little context", 5*time.Second)
	s.send("Return zero.\r")
	s.waitFor("Review the execution brief", 5*time.Second)
	s.send("a")
	s.waitFor("Approve execution", 5*time.Second)
	s.send("\r")
	s.waitFor("Run completed", 8*time.Second)
	s.waitFor("permission requests were auto-rejected", 8*time.Second)

	runs := loadPTYRuns(t, filepath.Join(root, "data"))
	denied := runByStatus(t, runs, state.StatusCompleted)
	if !denied.PermissionDenied || denied.SessionID != "" || denied.Usage.Known() {
		t.Fatalf("missing evidence invented or permission flag lost: denied=%v session=%q usage=%+v", denied.PermissionDenied, denied.SessionID, denied.Usage)
	}
	if denied.Summary == nil || !strings.Contains(denied.Summary.Outcome, "tokens unknown") ||
		!strings.Contains(summaryTextForPTY(denied), "permission requests were auto-rejected") {
		t.Fatalf("missing-evidence summary wrong: %+v", denied.Summary)
	}
	if got := readPTYFile(t, filepath.Join(env.envDir, "oc_prompt.1")); got != denied.Prompt {
		t.Fatalf("denied run prompt bytes differ:\ndelivered=%q\nsaved=%q", got, denied.Prompt)
	}

	// Run 2: provider exits nonzero -> failed run with actionable next steps.
	from := len(s.output())
	s.send("\x1b")
	s.waitForSince("What should we build?", from, 4*time.Second)
	from = len(s.output())
	s.send("\x15")
	s.send("add a guarded divide helper\r")
	s.waitForSince("Review the execution brief", from, 8*time.Second)
	from = len(s.output())
	s.send("a")
	s.waitForSince("Approve execution", from, 5*time.Second)
	from = len(s.output())
	s.send("\r")
	s.waitForSince("Run failed", from, 8*time.Second)

	runs = loadPTYRuns(t, filepath.Join(root, "data"))
	failed := runByStatus(t, runs, state.StatusFailed)
	if failed.ID == denied.ID || failed.Summary == nil || !strings.Contains(failed.Summary.Outcome, "failed") || len(failed.Summary.NextActions) == 0 {
		t.Fatalf("failed run summary wrong: %+v", failed.Summary)
	}

	// Recover from /runs: no session was recorded, so resume is labelled a
	// fresh continuation and the third OpenCode invocation completes.
	from = len(s.output())
	s.send("\x1b")
	s.waitForSince("What should we build?", from, 4*time.Second)
	from = len(s.output())
	s.send("\x15")
	s.send("/runs\r")
	s.waitForSince("Saved runs", from, 4*time.Second)
	from = len(s.output())
	s.send("r")
	s.waitForSince("Approve execution", from, 5*time.Second)
	s.waitForSince("no OpenCode session recorded; starts a fresh continuation", from, 5*time.Second)
	from = len(s.output())
	s.send("\r")
	s.waitForSince("Run completed", from, 8*time.Second)

	runs = loadPTYRuns(t, filepath.Join(root, "data"))
	if len(runs) != 3 {
		t.Fatalf("expected 3 saved runs, got %d", len(runs))
	}
	recovered := runByStatus(t, runs, state.StatusCompleted)
	for _, r := range runs {
		if r.ResumeOf == failed.ID && r.Status == state.StatusCompleted {
			recovered = r
		}
	}
	if recovered.ResumeOf != failed.ID || recovered.ResumedSession || recovered.ID == denied.ID {
		t.Fatalf("recovered run provenance wrong: %+v", recovered)
	}
	if !strings.Contains(recovered.Prompt, "Continue the approved brief from where the previous run stopped") {
		t.Fatalf("resume prompt missing continuation wording: %q", recovered.Prompt)
	}
	if got := readPTYFile(t, filepath.Join(env.envDir, "oc_prompt.3")); got != recovered.Prompt {
		t.Fatalf("recovered prompt bytes differ:\ndelivered=%q\nsaved=%q", got, recovered.Prompt)
	}
	args3 := readPTYFile(t, filepath.Join(env.envDir, "oc_args.3"))
	if strings.Contains(args3, "--session") {
		t.Fatalf("fresh continuation passed a stale session:\n%s", args3)
	}
	// Original failed run remains untouched in the journal.
	runs = loadPTYRuns(t, filepath.Join(root, "data"))
	if got := runByStatus(t, runs, state.StatusFailed); got.ID != failed.ID || got.Prompt != failed.Prompt {
		t.Fatalf("failed source run mutated during resume: %+v", got)
	}
	s.send("\x03")
	if code := s.waitExit(4 * time.Second); code != 0 {
		t.Fatalf("exit code=%d", code)
	}
}

// summaryTextForPTY renders a saved summary as plain text for assertions.
func summaryTextForPTY(r state.Run) string {
	var parts []string
	if r.Summary == nil {
		return ""
	}
	s := r.Summary
	parts = append(parts, s.Outcome)
	parts = append(parts, s.Completed...)
	parts = append(parts, s.Remaining...)
	parts = append(parts, s.Failed...)
	parts = append(parts, s.Blocked...)
	parts = append(parts, s.Evidence...)
	parts = append(parts, s.NextActions...)
	parts = append(parts, s.TestResults...)
	parts = append(parts, s.GitPaths...)
	parts = append(parts, s.Uncommitted...)
	parts = append(parts, s.Commits...)
	return fmt.Sprint(strings.Join(parts, "\n"))
}

func TestPTYFakeProviderCancellationPreservesTimeline(t *testing.T) {
	if testing.Short() {
		t.Skip("pty integration test")
	}
	setupPTYProviders(t)
	t.Setenv("PTY_OC_MODE", "sleep")
	ws := newPTYGitWorkspace(t)
	root := t.TempDir()
	configurePTYSettings(t, root, ws, settings.PlannerCodex, "planner-model-a", "provider-a/model-a", "build", settings.GitPolicyOff)
	s := startPTYSessionAt(t, 80, 24, nil, nil, ws, root)
	s.waitFor("What should we build?", 5*time.Second)
	s.waitFor("OpenAI via Codex", 5*time.Second)
	s.send("add a guarded divide helper\r")
	s.waitFor("planner needs a little context", 5*time.Second)
	s.send("Return zero.\r")
	s.waitFor("Review the execution brief", 5*time.Second)
	s.send("a")
	s.waitFor("Approve execution", 5*time.Second)
	s.send("\r")
	// Wait until all streamed events have been ingested (the narrow timeline
	// may only show the first row, so an older event label can be clipped).
	s.waitFor("7 event(s)", 8*time.Second)
	s.send("\x03")
	s.waitFor("Run cancelled", 8*time.Second)

	runs := loadPTYRuns(t, filepath.Join(root, "data"))
	if len(runs) != 1 {
		t.Fatalf("cancel flow wrote %d runs, want 1", len(runs))
	}
	run := runs[0]
	if run.Status != state.StatusCancelled {
		t.Fatalf("cancelled run status=%s err=%q", run.Status, run.Error)
	}
	if run.Prompt == "" || run.SessionID != "ses-pty-1" || len(run.Events) < 2 {
		t.Fatalf("cancelled run lost prompt/session/timeline: session=%q events=%d", run.SessionID, len(run.Events))
	}
	sawText := false
	for _, ev := range run.Events {
		if strings.Contains(ev.Text, "working before interruption") {
			sawText = true
			break
		}
	}
	if !sawText {
		t.Fatalf("cancelled run lost streamed provider text: %+v", run.Events)
	}
	if run.Summary == nil || !strings.Contains(run.Summary.Outcome, "cancelled") || len(run.Summary.NextActions) == 0 {
		t.Fatalf("cancelled summary incomplete: %+v", run.Summary)
	}
	if len(run.Agents) < 2 {
		t.Fatalf("nested activity missing on cancelled run: %+v", run.Agents)
	}
	s.send("\x03")
	if code := s.waitExit(4 * time.Second); code != 0 {
		t.Fatalf("exit code=%d", code)
	}
}
