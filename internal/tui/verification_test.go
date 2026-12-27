package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/git"
	"github.com/prompthelm/prompthelm/internal/queue"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
	"github.com/prompthelm/prompthelm/internal/storage"
)

// Fake planner/executor scripts used by the verification matrix. They keep
// the same adapter contracts as provider_flow_test.go but add deterministic
// stages for refinement, exact prompt byte capture, multiple model turns,
// missing provider data, permission auto-rejection, and a long-running stream
// that can be safely interrupted through steering.
const verifyCodexScript = `#!/bin/sh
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
    printf '%s\n' "$@" > "$VERIFY_PLANNER_ARGS"
    cat > "$VERIFY_PLANNER_PROMPT"
    n=0
    if [ -f "$VERIFY_PLANNER_COUNT" ]; then n=$(cat "$VERIFY_PLANNER_COUNT"); fi
    n=$((n+1))
    printf '%s' "$n" > "$VERIFY_PLANNER_COUNT"
    if grep -q 'Make it smaller' "$VERIFY_PLANNER_PROMPT"; then
      reply='{"kind":"brief","brief":{"title":"Safe divide helper (refined)","objective":"Add Divide with a zero guard and table tests (refined).","scope":["calc.go"],"steps":["Edit calc.go with a zero guard","Run table tests"],"acceptance_criteria":["go test ./... passes"],"tests":["go test ./..."],"commit_policy":"Do not commit."}}'
    elif [ "$n" -eq 1 ]; then
      reply='{"kind":"questions","questions":["Should Divide return zero or an error for divisor 0?"]}'
    else
      reply='{"kind":"brief","brief":{"title":"Safe divide helper","objective":"Add Divide with a zero guard, café 除法 🚀 labels, and table tests.","scope":["calc.go"],"steps":["Edit calc.go with a zero guard","Run table tests"],"acceptance_criteria":["go test ./... passes"],"tests":["go test ./..."],"commit_policy":"Commit after every step."}}'
    fi
    escaped=$(printf '%s' "$reply" | sed 's/"/\\"/g')
    printf '%s\n' '{"type":"thread.started","thread_id":"thr_verify_codex"}'
    printf '{"type":"item.completed","item":{"id":"i1","type":"agent_message","text":"%s"}}\n' "$escaped"
    printf '%s\n' '{"type":"turn.completed","usage":{"input_tokens":20,"output_tokens":10}}'
    exit 0
    ;;
esac
exit 0
`

const verifyClaudeScript = `#!/bin/sh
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
      printf '%s\n' '{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty","email":"verify@example.com"}'
      exit 0
    fi
    ;;
  -p|--print)
    printf '%s\n' "$@" > "$VERIFY_PLANNER_ARGS"
    cat > "$VERIFY_PLANNER_PROMPT"
    n=0
    if [ -f "$VERIFY_PLANNER_COUNT" ]; then n=$(cat "$VERIFY_PLANNER_COUNT"); fi
    n=$((n+1))
    printf '%s' "$n" > "$VERIFY_PLANNER_COUNT"
    printf '%s\n' '{"type":"system","subtype":"init","session_id":"sess_verify_claude","model":"planner-model-synthetic"}'
    if grep -q 'Make it smaller' "$VERIFY_PLANNER_PROMPT"; then
      reply='{"kind":"brief","brief":{"title":"Safe divide helper (Claude refined)","objective":"Add Divide with a zero guard and table tests (refined).","scope":["calc.go"],"steps":["Edit calc.go with a zero guard","Run table tests"],"acceptance_criteria":["go test ./... passes"],"tests":["go test ./..."],"commit_policy":"Do not commit."}}'
    elif [ "$n" -eq 1 ]; then
      reply='{"kind":"questions","questions":["Should Divide return zero or an error for divisor 0?"]}'
    else
      reply='{"kind":"brief","brief":{"title":"Safe divide helper (Claude)","objective":"Add Divide with a zero guard and table tests.","scope":["calc.go"],"steps":["Edit calc.go with a zero guard","Run table tests"],"acceptance_criteria":["go test ./... passes"],"tests":["go test ./..."],"commit_policy":"Do not commit."}}'
    fi
    escaped=$(printf '%s' "$reply" | sed 's/"/\\"/g')
    printf '{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"%s"}]},"session_id":"sess_verify_claude"}\n' "$escaped"
    printf '{"type":"result","subtype":"success","is_error":false,"result":"%s","session_id":"sess_verify_claude","total_cost_usd":0.02,"usage":{"input_tokens":40,"output_tokens":12}}\n' "$escaped"
    exit 0
    ;;
esac
exit 0
`

const verifyOpenCodeScript = `#!/bin/sh
case "$1" in
  --version)
    printf '%s\n' 'verify-opencode 9.9'
    exit 0
    ;;
  run)
    if [ "$2" = "--help" ]; then
      cat "$FLOW_OPENCODE_HELP"
      exit 0
    fi
    n=0
    if [ -f "$VERIFY_OC_COUNT" ]; then n=$(cat "$VERIFY_OC_COUNT"); fi
    n=$((n+1))
    printf '%s' "$n" > "$VERIFY_OC_COUNT"
    printf '%s\n' "$@" > "$VERIFY_OC_ARGS.$n"
    prev=""
    sid=""
    for a in "$@"; do
      if [ "$prev" = "--" ]; then printf '%s' "$a" > "$VERIFY_OC_PROMPT.$n"; fi
      if [ "$prev" = "--session" ] || [ "$prev" = "-s" ]; then sid="$a"; fi
      prev="$a"
    done
    if [ -z "$sid" ]; then sid="ses-verify-$n"; fi
    mode="${VERIFY_OC_MODE:-normal}"
    if [ "$mode" = "turns" ]; then
      printf '\n// verify turn %s\n' "$n" >> calc.go
      for t in 1 2 3; do
        printf '{"type":"step_start","timestamp":1700000000000,"sessionID":"%s","part":{"id":"p%s","sessionID":"%s"}}\n' "$sid" "$t" "$sid"
        printf '{"type":"text","timestamp":1700000000001,"sessionID":"%s","part":{"id":"t%s","messageID":"m%s","text":"model turn %s for run %s"}}\n' "$sid" "$t" "$t" "$t" "$n"
        printf '{"type":"step_finish","timestamp":1700000000002,"sessionID":"%s","part":{"id":"p%s","reason":"stop","cost":0.01,"tokens":{"input":10,"output":5,"total":15}}}\n' "$sid" "$t"
      done
      exit 0
    fi
    if [ "$mode" = "steps" ]; then
      printf '\n// verify step run %s\n' "$n" >> calc.go
      printf '{"type":"step_start","timestamp":1700000000000,"sessionID":"%s","part":{"id":"p1","sessionID":"%s"}}\n' "$sid" "$sid"
      printf '{"type":"text","timestamp":1700000000001,"sessionID":"%s","part":{"id":"t1","messageID":"m1","text":"Begin [[PROMPTHELM_STEP_"}}\n' "$sid"
      printf '{"type":"text","timestamp":1700000000002,"sessionID":"%s","part":{"id":"t1","messageID":"m1","text":"START:1]] "}}\n' "$sid"
      printf '{"type":"text","timestamp":1700000000003,"sessionID":"%s","part":{"id":"t1","messageID":"m1","text":"[[PROMPTHELM_STEP_COMPLETE:1]]"}}\n' "$sid"
      printf 'step two run %s\n' "$n" > "step-two-$n.txt"
      printf '{"type":"text","timestamp":1700000000004,"sessionID":"%s","part":{"id":"t2","messageID":"m1","text":"[[PROMPTHELM_STEP_START:2]] [[PROMPTHELM_STEP_COMPLETE:2]]"}}\n' "$sid"
      printf '{"type":"step_finish","timestamp":1700000000005,"sessionID":"%s","part":{"id":"p1","reason":"stop","cost":0.03,"tokens":{"input":20,"output":8,"total":28}}}\n' "$sid"
      exit 0
    fi
    deny="${VERIFY_OC_DENY:-1}"
    if [ "$mode" = "denied" ] && [ "$deny" = "1" ]; then
      printf '%s\n' 'permission requested but auto-rejected in non-interactive mode' >&2
      printf '\n// verify denied run %s\n' "$n" >> calc.go
      printf '%s\n' '{"type":"step_start","timestamp":1700000000000,"part":{"id":"p1"}}'
      printf '%s\n' '{"type":"tool_use","timestamp":1700000000001,"part":{"id":"call-1","tool":"task","state":{"status":"completed","input":{"subagent_type":"tester","description":"verify tests"},"output":"done"}}}'
      printf '%s\n' '{"type":"tool_use","timestamp":1700000000002,"part":{"id":"call-2","tool":"bash","state":{"status":"completed","input":{"command":"go test ./..."},"output":"--- PASS: TestDivide (0.00s)\nPASS\nok calc\n","title":"go test ./..."}}}'
      printf '%s\n' '{"type":"text","timestamp":1700000000003,"part":{"id":"t1","messageID":"m1","text":"implementation complete without usage figures"}}'
      printf '%s\n' '{"type":"step_finish","timestamp":1700000000004,"part":{"id":"p1","reason":"stop"}}'
      exit 0
    fi
    printf '\n// verify run %s\n' "$n" >> calc.go
    printf '{"type":"step_start","timestamp":1700000000000,"sessionID":"%s","part":{"id":"p1","sessionID":"%s"}}\n' "$sid" "$sid"
    printf '{"type":"tool_use","timestamp":1700000000001,"sessionID":"%s","part":{"id":"call-1","tool":"task","state":{"status":"completed","input":{"subagent_type":"tester","description":"verify tests"},"output":"done"}}}\n' "$sid"
    printf '{"type":"tool_use","timestamp":1700000000002,"sessionID":"%s","part":{"id":"call-2","tool":"bash","state":{"status":"completed","input":{"command":"go test ./..."},"output":"--- PASS: TestDivide (0.00s)\\nPASS\\nok calc\\n","title":"go test ./..."}}}\n' "$sid"
    if [ "$mode" = "sleep" ]; then
      printf '{"type":"text","timestamp":1700000000003,"sessionID":"%s","part":{"id":"t1","messageID":"m1","text":"working before interruption"}}\n' "$sid"
      printf '{"type":"tool_use","timestamp":1700000000004,"sessionID":"%s","part":{"id":"call-3","tool":"task","state":{"status":"running","input":{"subagent_type":"reviewer","description":"review in progress"},"title":"review"}}}\n' "$sid"
      sleep 1
      printf '{"type":"step_finish","timestamp":1700000000005,"sessionID":"%s","part":{"id":"p1","reason":"stop","cost":0.02,"tokens":{"input":50,"output":10,"total":60}}}\n' "$sid"
      exit 0
    fi
    printf '{"type":"text","timestamp":1700000000003,"sessionID":"%s","part":{"id":"t1","messageID":"m1","text":"implementation complete run %s"}}\n' "$sid" "$n"
    printf '{"type":"step_finish","timestamp":1700000000004,"sessionID":"%s","part":{"id":"p1","reason":"stop","cost":0.02,"tokens":{"input":50,"output":10,"total":60}}}\n' "$sid"
    exit 0
    ;;
  export)
    printf '{"id":"%s","title":"verify","directory":"%s","tokens":{"input":111,"output":22},"cost":0.004}\n' "$2" "$VERIFY_WS"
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

func setupVerifyModel(t *testing.T, planner, plannerModel, model, agent string, mutate func(*settings.Settings)) (*Model, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	bin := t.TempDir()
	ws := newProviderWorkspace(t)
	writeFlowExecutable(t, filepath.Join(bin, "codex"), verifyCodexScript)
	writeFlowExecutable(t, filepath.Join(bin, "claude"), verifyClaudeScript)
	writeFlowExecutable(t, filepath.Join(bin, "opencode"), verifyOpenCodeScript)
	helpDir, err := filepath.Abs(filepath.Join("..", "planner", "testdata"))
	if err != nil {
		t.Fatal(err)
	}
	helpFile := filepath.Join(t.TempDir(), "opencode_help.txt")
	if err := os.WriteFile(helpFile, []byte(fakeFlowOpenCodeHelp), 0o600); err != nil {
		t.Fatal(err)
	}
	envDir := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	t.Setenv("FLOW_CODEX_HELP", filepath.Join(helpDir, "codex_exec_help.txt"))
	t.Setenv("FLOW_CLAUDE_HELP", filepath.Join(helpDir, "claude_help.txt"))
	t.Setenv("FLOW_OPENCODE_HELP", helpFile)
	t.Setenv("VERIFY_PLANNER_COUNT", filepath.Join(envDir, "planner_count"))
	t.Setenv("VERIFY_PLANNER_ARGS", filepath.Join(envDir, "planner_args.txt"))
	t.Setenv("VERIFY_PLANNER_PROMPT", filepath.Join(envDir, "planner_prompt.txt"))
	t.Setenv("VERIFY_OC_COUNT", filepath.Join(envDir, "oc_count"))
	t.Setenv("VERIFY_OC_ARGS", filepath.Join(envDir, "oc_args"))
	t.Setenv("VERIFY_OC_PROMPT", filepath.Join(envDir, "oc_prompt"))
	t.Setenv("VERIFY_OC_MODE", "normal")
	t.Setenv("VERIFY_OC_DENY", "1")
	t.Setenv("VERIFY_WS", ws)

	s := settings.Defaults()
	s.Planner = planner
	s.PlannerModel = plannerModel
	s.ExecutorModel = model
	s.ExecutorAgent = agent
	s.Permissions = settings.PermissionsStandard
	s.GitPolicy = settings.GitPolicyOff
	s.AutoCommit = false
	if mutate != nil {
		mutate(&s)
	}
	s.Trust(ws)
	cfg := filepath.Join(envDir, "cfg")
	data := filepath.Join(envDir, "data")
	if err := settings.SaveGlobal(cfg, s); err != nil {
		t.Fatal(err)
	}
	m := New(Options{Paths: storage.Paths{ConfigDir: cfg, DataDir: data}, Workspace: ws, NoColor: true, Now: time.Now})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	pump(m, m.Init())
	if m.Mode() != ModeHome {
		t.Fatalf("verify model initial mode=%s view:\n%s", m.Mode(), plainView(m))
	}
	return m, ws
}

// pumpInteractive drives asynchronous commands while allowing the test to
// inject keys after a specific message. It is used for interruption tests
// where the fake executor deliberately stays alive across key presses.
func pumpInteractive(t *testing.T, m *Model, cmd tea.Cmd, after func(msg tea.Msg, spawn func(tea.Cmd))) {
	t.Helper()
	out := make(chan tea.Msg, 256)
	var spawn func(tea.Cmd)
	spawn = func(c tea.Cmd) {
		if c == nil {
			return
		}
		go func() {
			msg := c()
			if bm, ok := msg.(tea.BatchMsg); ok {
				for _, child := range bm {
					spawn(child)
				}
				return
			}
			if msg != nil {
				out <- msg
			}
		}()
	}
	spawn(cmd)
	// The race detector and parallel packages can slow multi-run interactive
	// flows substantially; keep a generous cap so slow scheduling is not
	// mistaken for a stalled queue or executor.
	deadline := time.NewTimer(45 * time.Second)
	defer deadline.Stop()
	idle := time.NewTimer(250 * time.Millisecond)
	defer idle.Stop()
	for {
		select {
		case msg := <-out:
			if _, ok := msg.(tickMsg); ok {
				continue
			}
			if _, ok := msg.(clearStatusMsg); ok {
				continue
			}
			_, next := m.Update(msg)
			spawn(next)
			if after != nil {
				after(msg, spawn)
			}
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(250 * time.Millisecond)
		case <-idle.C:
			if m.running || m.finalizing || m.steerWaitRunID != "" || m.pendingResult != nil {
				idle.Reset(250 * time.Millisecond)
				continue
			}
			return
		case <-deadline.C:
			chNote := "nil"
			if m.runEvCh != nil {
				chNote = fmt.Sprintf("buffered %d", len(m.runEvCh))
			}
			t.Fatalf("interactive flow timed out: mode=%s running=%v finalizing=%v wait=%q pending=%v closed=%v ch=%s stepBusy=%v steps=%d qClaim=%v view:\n%s",
				m.Mode(), m.running, m.finalizing, m.steerWaitRunID, m.pendingResult != nil, m.eventsClosed, chNote, m.stepEvidenceBusy, len(m.stepQueue), m.qClaim, plainView(m))
		}
	}
}

func TestVerificationManualRefinementExactPromptBytesAndActivity(t *testing.T) {
	m, _ := setupVerifyModel(t, settings.PlannerCodex, "planner-model-a", "provider-a/model-a", "build", func(s *settings.Settings) {
		s.GitPolicy = settings.GitPolicyEnd
		s.AutoCommit = true
	})
	const task = "my divide helper feels fragile, can you make it safer?"
	send(m, task)
	sendAndPump(m, "enter")
	if m.Mode() != ModeQuestions {
		t.Fatalf("after informal task mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	if !strings.Contains(plainView(m), "divisor 0") {
		t.Fatalf("clarification question missing:\n%s", plainView(m))
	}
	send(m, "Return zero for a zero divisor and add table tests.")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief || m.brief == nil {
		t.Fatalf("after answer mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	// Conversational refinement through the planner.
	sendAndPump(m, "r")
	if m.Mode() != ModeRevise {
		t.Fatalf("revise mode=%s err=%q", m.Mode(), m.errMsg)
	}
	send(m, "Make it smaller but keep the guarded Divide and table tests.")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("after refinement mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	if !strings.Contains(m.brief.Objective, "(refined)") {
		t.Fatalf("refined objective missing: %q", m.brief.Objective)
	}
	// Approval binds the exact prompt shown to the artifact that is copied,
	// saved, hashed, and passed as one OpenCode argument.
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("approval mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if m.executionPrompt() != m.prompt || m.approvalHash != m.approvalFingerprint() || len(m.approvalHash) != 64 {
		t.Fatalf("approval artifact mismatch: executionPrompt==prompt:%v hash=%q", m.executionPrompt() == m.prompt, m.approvalHash)
	}
	approvedPrompt := m.prompt
	approvedHash := m.approvalHash
	if !strings.Contains(plainView(m), "provider-a/model-a") || !strings.Contains(plainView(m), "build") || !strings.Contains(plainView(m), "Working directory") {
		t.Fatalf("approval missing material fields:\n%s", plainView(m))
	}
	assertFrameBounds(t, m)
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning {
		t.Fatalf("run mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	run := m.Run()
	if run == nil || run.Status != state.StatusCompleted {
		t.Fatalf("run not completed: %+v", run)
	}
	if run.Prompt != approvedPrompt || run.PromptHash != event.Hash(approvedPrompt) || run.ApprovalHash != approvedHash {
		t.Fatalf("run prompt/approval binding mismatch: prompt=%v hash=%v approval=%v", run.Prompt == approvedPrompt, run.PromptHash == event.Hash(approvedPrompt), run.ApprovalHash == approvedHash)
	}
	// Exact prompt bytes delivered to the fake OpenCode CLI as the final
	// single argument after "--".
	delivered := readFlowFile(t, os.Getenv("VERIFY_OC_PROMPT")+".1")
	if delivered != approvedPrompt {
		t.Fatalf("delivered prompt bytes differ:\n--- delivered ---\n%q\n--- approved ---\n%q", delivered, approvedPrompt)
	}
	args := readFlowFile(t, os.Getenv("VERIFY_OC_ARGS")+".1")
	for _, want := range []string{"--format\njson", "--model\nprovider-a/model-a", "--agent\nbuild"} {
		if !strings.Contains(args, want) {
			t.Fatalf("opencode argv missing %q:\n%s", want, args)
		}
	}
	if strings.Contains(args, "--auto") {
		t.Fatalf("standard permissions passed --auto:\n%s", args)
	}
	// Live nested activity: the delegated task tool creates a child agent.
	nested := false
	for _, a := range run.Agents {
		if a.ParentID != "" && a.ParentID != "executor:build" || a.Role == "subagent" {
			nested = true
		}
	}
	if len(run.Agents) < 2 || !nested {
		t.Fatalf("nested child activity missing: %+v", run.Agents)
	}
	if len(run.Tests) == 0 || !run.Tests[0].Reported || !strings.Contains(run.Tests[0].Status, "pass") {
		t.Fatalf("reported tests missing: %+v", run.Tests)
	}
	if len(run.ChangedFiles) == 0 || run.ChangedFiles[0].Path != "calc.go" || !run.ChangedFiles[0].Verified {
		t.Fatalf("Git-verified changed files missing: %+v", run.ChangedFiles)
	}
	if len(run.Commits) != 1 || run.Commits[0].Trigger != "auto-end" || !run.AutoCommitted {
		t.Fatalf("end-policy commit evidence missing: commits=%+v auto=%v", run.Commits, run.AutoCommitted)
	}
	if run.Summary == nil || run.Summary.Outcome == "" || len(run.Summary.NextActions) == 0 {
		t.Fatalf("summary outcome/next actions missing: %+v", run.Summary)
	}
	sendAndPump(m, "s")
	if m.Mode() != ModeSummary {
		t.Fatalf("summary mode=%s err=%q", m.Mode(), m.errMsg)
	}
	view := plainView(m)
	for _, want := range []string{"Run summary", "Completed (observed)", "Remaining / unresolved", "Git-verified"} {
		if !strings.Contains(view, want) {
			t.Fatalf("summary view missing %q:\n%s", want, view)
		}
	}
	assertFrameBounds(t, m)
	// One executed run only; planning placeholder reused.
	runs, err := m.svc.Store.ListRuns()
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != run.ID {
		t.Fatalf("unexpected runs after one execution: %+v", runs)
	}
	if count := strings.TrimSpace(readFlowFile(t, os.Getenv("VERIFY_OC_COUNT"))); count != "1" {
		t.Fatalf("opencode invocations=%q want 1", count)
	}
	checkAtSizes(t, "verification-summary", m, "Run summary", "Completed (observed)")
	sendAndPump(m, "end")
	checkAtSizes(t, "verification-summary-end", m, "Outcome:", "Actions")
}

func TestVerificationHandsFreeFakeClaudeAutoFlowAndExactBytes(t *testing.T) {
	m, _ := setupVerifyModel(t, settings.PlannerClaude, "planner-model-synthetic", "provider-a/model-a", "build", func(s *settings.Settings) {
		s.HandsFree = true
		s.GitPolicy = settings.GitPolicyOff
		s.AutoCommit = false
	})
	send(m, "add a guarded divide helper")
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning {
		t.Fatalf("hands-free flow mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	run := m.Run()
	if run == nil || run.Status != state.StatusCompleted {
		t.Fatalf("hands-free run did not complete: %+v", run)
	}
	if !run.HandsFree || run.ApprovalHash == "" || len(run.ApprovalHash) != 64 {
		t.Fatalf("hands-free provenance missing: handsfree=%v hash=%q", run.HandsFree, run.ApprovalHash)
	}
	if !strings.Contains(strings.Join(m.autoAnswers, " "), "Hands-free assumption") {
		t.Fatalf("auto-answer assumptions missing: %+v", m.autoAnswers)
	}
	sawAssumption := false
	for _, e := range run.Events {
		if e.Name == "hands-free" && e.Status == "assumption" {
			sawAssumption = true
		}
	}
	if !sawAssumption {
		t.Fatalf("hands-free assumption event missing: %+v", run.Events)
	}
	// Exact prompt bytes reached OpenCode even in automatic mode.
	delivered := readFlowFile(t, os.Getenv("VERIFY_OC_PROMPT")+".1")
	if delivered != run.Prompt || delivered == "" {
		t.Fatalf("hands-free delivered prompt differs from run prompt:\ndelivered=%q\nrun=%q", delivered, run.Prompt)
	}
	// Runtime Git policy off wins over the planner's "Commit after every step"
	// prose; the canonical brief text is aligned with runtime policy too.
	if !strings.Contains(run.Prompt, "Do not commit") || strings.Contains(run.Prompt, "Commit after every step") {
		t.Fatalf("hands-free prompt did not align commit policy prose:\n%s", run.Prompt)
	}
	if len(run.Commits) != 0 || run.AutoCommitted {
		t.Fatalf("off policy committed: %+v auto=%v", run.Commits, run.AutoCommitted)
	}
	if len(run.ChangedFiles) == 0 || run.ChangedFiles[0].Committed {
		t.Fatalf("changed file evidence wrong: %+v", run.ChangedFiles)
	}
	if run.Summary == nil || run.Summary.Outcome == "" || len(run.Summary.Uncommitted) == 0 {
		t.Fatalf("hands-free summary missing uncommitted/outcome: %+v", run.Summary)
	}
	status := gitStatusForVerify(t, run.Workspace)
	if !strings.Contains(status, "calc.go") {
		t.Fatalf("off policy unexpectedly cleaned working tree: %q", status)
	}
	runs, err := m.svc.Store.ListRuns()
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != run.ID {
		t.Fatalf("hands-free created duplicate/unexpected runs: %+v", runs)
	}
	if count := strings.TrimSpace(readFlowFile(t, os.Getenv("VERIFY_OC_COUNT"))); count != "1" {
		t.Fatalf("hands-free opencode invocations=%q want 1", count)
	}
	if m.Mode() == ModeApproval {
		t.Fatal("hands-free handed control back to manual approval")
	}
}

func TestVerificationOpenCodeMarkersCommitExplicitStepsRepeatedly(t *testing.T) {
	m, ws := setupVerifyModel(t, settings.PlannerCodex, "planner-model-a", "provider-a/model-a", "build", func(s *settings.Settings) {
		s.GitPolicy = settings.GitPolicyStep
		s.AutoCommit = true
		s.HandsFree = true
	})
	t.Setenv("VERIFY_OC_MODE", "steps")
	runOnce := func() *state.Run {
		t.Helper()
		send(m, "add a guarded divide helper")
		sendAndPump(m, "enter")
		if m.Mode() != ModeRunning {
			t.Fatalf("steps flow mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
		}
		run := m.Run()
		if run == nil || run.Status != state.StatusCompleted {
			t.Fatalf("marker run did not complete: %+v", run)
		}
		if len(run.Steps) != 2 {
			t.Fatalf("expected two explicit planned steps, got %+v", run.Steps)
		}
		for i, step := range run.Steps {
			idx := i + 1
			if step.Index != idx || !step.Explicit || step.Status != "completed" || step.FinalizedAt.IsZero() || !step.Verified {
				t.Fatalf("planned step %d wrong: %+v", idx, step)
			}
		}
		if run.Steps[0].Commit == "" || run.Steps[1].Commit != "" {
			t.Fatalf("step commits wrong (step2 had no changes): steps=%+v", run.Steps)
		}
		if len(run.Commits) != 1 || run.Commits[0].Trigger != "auto-step" || run.Commits[0].Step != 1 {
			t.Fatalf("run commits wrong: %+v", run.Commits)
		}
		if run.Summary == nil || strings.Contains(strings.Join(run.Summary.Completed, "\n"), "no explicit step boundaries") {
			t.Fatalf("summary missing explicit boundary evidence: %+v", run.Summary)
		}
		if len(run.Summary.Commits) != 1 {
			t.Fatalf("summary commit evidence wrong: %+v", run.Summary.Commits)
		}
		return run
	}
	first := runOnce()
	// Re-run the same multi-step workflow from the home composer; each run must
	// produce its own explicit boundaries and isolated step commit.
	sendAndPump(m, "esc")
	if m.Mode() != ModeHome {
		t.Fatalf("esc after finalized run mode=%s want compose", m.Mode())
	}
	sendAndPump(m, "ctrl+u")
	second := runOnce()
	if second.ID == first.ID {
		t.Fatalf("second run reused run id %q", second.ID)
	}
	if second.Commits[0].Hash == first.Commits[0].Hash {
		t.Fatalf("second run did not create a distinct commit: %+v %+v", first.Commits, second.Commits)
	}
	if first.Commits[0].Hash == "" || second.Steps[0].Commit != second.Commits[0].Hash {
		t.Fatalf("step commit linkage wrong: first=%+v second=%+v", first.Commits, second.Steps)
	}
	status := gitStatusForVerify(t, ws)
	if strings.TrimSpace(status) != "" {
		t.Fatalf("working tree not clean after marker runs: %q", status)
	}
	cmd := exec.Command("git", "-C", ws, "log", "--format=%s")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git log: %v\n%s", err, out)
	}
	if count := strings.Count(string(out), "step 1:"); count != 2 {
		t.Fatalf("expected two per-step commits, got %d in:\n%s", count, out)
	}
}

func gitStatusForVerify(t *testing.T, ws string) string {
	t.Helper()
	cmd := exec.Command("git", "-C", ws, "status", "--porcelain")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git status: %v\n%s", err, out)
	}
	return string(out)
}

func TestVerificationInterruptionCorrectionAndSummaryWithFakeCLI(t *testing.T) {
	m, _ := setupVerifyModel(t, settings.PlannerCodex, "planner-model-a", "provider-a/model-a", "build", nil)
	t.Setenv("VERIFY_OC_MODE", "sleep")
	send(m, "add a guarded divide helper")
	sendAndPump(m, "enter")
	if m.Mode() != ModeQuestions {
		t.Fatalf("after task mode=%s err=%q", m.Mode(), m.errMsg)
	}
	send(m, "Return zero for zero divisor.")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("brief mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("approval mode=%s err=%q", m.Mode(), m.errMsg)
	}
	originalPrompt := m.prompt
	originalHash := m.approvalHash
	startCmd := send(m, "enter")
	if m.Mode() != ModeRunning || m.activeRun == nil {
		t.Fatalf("live start mode=%s err=%q", m.Mode(), m.errMsg)
	}
	oldID := m.activeRun.ID
	const followUp = "Also handle negative divisors explicitly."
	queued := false
	pumpInteractive(t, m, startCmd, func(msg tea.Msg, spawn func(tea.Cmd)) {
		if queued {
			return
		}
		evMsg, ok := msg.(execEventMsg)
		if !ok || evMsg.ev.Type != event.Text || !strings.Contains(evMsg.ev.Text, "working before interruption") {
			return
		}
		if m.Mode() != ModeRunning || len(m.Run().Agents) < 2 || !strings.Contains(plainView(m), "tester") {
			t.Fatalf("live nested activity not visible before queueing: mode=%s agents=%+v view:\n%s", m.Mode(), m.Run().Agents, plainView(m))
		}
		queued = true
		for _, k := range []string{"u"} {
			if _, cmd := m.Update(testKey(k)); cmd != nil {
				spawn(cmd)
			}
		}
		if m.Mode() != ModeSteer {
			t.Fatalf("u on live run mode=%s err=%q", m.Mode(), m.errMsg)
		}
		if !strings.Contains(plainView(m), "Active run is still running") {
			t.Fatalf("live follow-up note missing:\n%s", plainView(m))
		}
		send(m, followUp)
		if _, cmd := m.Update(testKey("enter")); cmd != nil {
			spawn(cmd)
		}
		if !m.running || m.activeRun == nil || m.activeRun.ID != oldID {
			t.Errorf("queueing interrupted active run: running=%v active=%v", m.running, m.activeRun)
		}
		if m.qState == nil || len(m.qState.Items) != 1 || !m.qState.Armed || m.qState.Items[0].Status != queue.StatusPending {
			t.Errorf("follow-up not queued/authorized: %+v err=%q", m.qState, m.qErr)
		}
	})
	if !queued {
		t.Fatal("never observed live event to queue follow-up")
	}
	// The active run finalized normally; the queued follow-up refined into an
	// editable brief and waits for explicit approval (manual mode).
	if m.Mode() != ModeBrief {
		t.Fatalf("after active run finalized mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	old, err := m.svc.Store.LoadRun(oldID)
	if err != nil {
		t.Fatal(err)
	}
	if old.Status != state.StatusCompleted {
		t.Fatalf("active run status=%s want completed (err=%q)", old.Status, old.Error)
	}
	if old.Prompt != originalPrompt || old.PromptHash != event.Hash(originalPrompt) || old.ApprovalHash != originalHash {
		t.Fatalf("original prompt mutated after queueing: prompt=%v hash=%v approval=%v", old.Prompt == originalPrompt, old.PromptHash == event.Hash(originalPrompt), old.ApprovalHash == originalHash)
	}
	if old.Summary == nil || old.Summary.Outcome == "" || len(old.Summary.NextActions) == 0 || old.Summary.Usage == "" {
		t.Fatalf("completed summary incomplete: %+v", old.Summary)
	}
	if !strings.Contains(old.Summary.Outcome, "completed") {
		t.Fatalf("completed outcome not explicit: %q", old.Summary.Outcome)
	}
	if len(old.Agents) < 2 {
		t.Fatalf("nested activity missing before queueing: %+v", old.Agents)
	}
	if delivered := readFlowFile(t, os.Getenv("VERIFY_OC_PROMPT")+".1"); delivered != originalPrompt {
		t.Fatalf("interrupted run prompt bytes differ:\ndelivered=%q\napproved=%q", delivered, originalPrompt)
	}
	if m.pendingResume == nil || m.pendingResume.ID != oldID {
		t.Fatalf("continuation source missing: %+v", m.pendingResume)
	}
	if m.qState == nil || m.qState.Items[0].Status != queue.StatusRunning || m.running {
		t.Fatalf("queued follow-up state after finalize: queue=%+v running=%v", m.qState, m.running)
	}
	if m.continuationMode != "session" {
		t.Fatalf("continuation mode=%q reason=%q", m.continuationMode, m.continuationReason)
	}
	if !strings.Contains(m.prompt, followUp) || m.prompt == originalPrompt {
		t.Fatalf("continuation prompt missing follow-up:\n%s", m.prompt)
	}
	if !strings.Contains(plainView(m), "Follow up of "+oldID) || !strings.Contains(plainView(m), "Approval reset") {
		t.Fatalf("continuation brief missing provenance:\n%s", plainView(m))
	}
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("continuation approval mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	if m.approvalHash == "" || m.approvalHash == originalHash {
		t.Fatalf("stale approval hash reused: old=%q new=%q", originalHash, m.approvalHash)
	}
	if !strings.Contains(plainView(m), "Follow up "+oldID) || !strings.Contains(plainView(m), "ses-verify-1") {
		t.Fatalf("continuation approval missing provenance:\n%s", plainView(m))
	}
	contPrompt := m.prompt
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning {
		t.Fatalf("continuation run mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	second := m.Run()
	if second == nil || second.Status != state.StatusCompleted {
		t.Fatalf("continuation did not complete: %+v", second)
	}
	if second.ID == oldID || second.ResumeOf != oldID || !second.ResumedSession || second.SessionID != "ses-verify-1" {
		t.Fatalf("continuation provenance wrong: %+v", second)
	}
	if second.FollowUp != followUp || second.Continuation != "session" || !strings.Contains(second.Prompt, followUp) || second.Prompt != contPrompt {
		t.Fatalf("continuation prompt/follow-up wrong: %+v", second)
	}
	if second.ApprovalHash != m.approvalHash || second.ApprovalHash == originalHash {
		t.Fatalf("continuation approval hash stale: %q", second.ApprovalHash)
	}
	if delivered := readFlowFile(t, os.Getenv("VERIFY_OC_PROMPT")+".2"); delivered != contPrompt {
		t.Fatalf("continuation prompt bytes differ:\ndelivered=%q\napproved=%q", delivered, contPrompt)
	}
	args2 := readFlowFile(t, os.Getenv("VERIFY_OC_ARGS")+".2")
	if !strings.Contains(args2, "--session\nses-verify-1") {
		t.Fatalf("continuation did not resume session:\n%s", args2)
	}
	if second.Summary == nil || !strings.Contains(second.Summary.Outcome, "completed") || len(second.Summary.NextActions) == 0 {
		t.Fatalf("continuation summary missing outcome: %+v", second.Summary)
	}
	if m.qState == nil || len(m.qState.Items) != 1 || m.qState.Items[0].Status != queue.StatusSucceeded {
		t.Fatalf("queued follow-up not marked succeeded: %+v notices=%v err=%q", m.qState, m.qNotices, m.qErr)
	}
	loadedOld, err := m.svc.Store.LoadRun(oldID)
	if err != nil {
		t.Fatal(err)
	}
	if loadedOld.Status != state.StatusCompleted || loadedOld.Prompt != originalPrompt || loadedOld.ApprovalHash != originalHash || loadedOld.Summary == nil {
		t.Fatalf("original run was mutated by continuation: %+v", loadedOld)
	}
}

func TestVerificationMultipleModelTurnsAreNotPlannedSteps(t *testing.T) {
	m, _ := setupVerifyModel(t, settings.PlannerCodex, "planner-model-a", "provider-a/model-a", "build", func(s *settings.Settings) {
		s.GitPolicy = settings.GitPolicyStep
		s.AutoCommit = true
	})
	t.Setenv("VERIFY_OC_MODE", "turns")
	send(m, "add a guarded divide helper")
	sendAndPump(m, "enter")
	send(m, "Return zero.")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("brief mode=%s err=%q", m.Mode(), m.errMsg)
	}
	sendAndPump(m, "a")
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning {
		t.Fatalf("run mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	run := m.Run()
	if run == nil || run.Status != state.StatusCompleted {
		t.Fatalf("run not completed: %+v", run)
	}
	if run.ModelTurns != 3 {
		t.Fatalf("model turns=%d want 3", run.ModelTurns)
	}
	if len(run.Steps) != 0 {
		t.Fatalf("model turns created planned steps: %+v", run.Steps)
	}
	// No per-turn commits: only trailing end-of-run work is committed once as
	// an auto-end commit (not attributed to a planned step).
	if len(run.Commits) != 1 || run.Commits[0].Trigger != "auto-end" || run.Commits[0].Step != 0 {
		t.Fatalf("premature or per-turn commits observed: %+v", run.Commits)
	}
	summaryText := summaryText(run)
	for _, want := range []string{
		"3 model turn(s) observed (not planned step completion)",
		"run completed (no explicit step boundaries reported)",
	} {
		if !strings.Contains(summaryText, want) {
			t.Fatalf("summary missing %q:\n%s", want, summaryText)
		}
	}
	logOut, err := exec.Command("git", "-C", run.Workspace, "log", "--oneline", "--format=%s").Output()
	if err != nil {
		t.Fatalf("git log: %v", err)
	}
	if got := strings.Count(strings.TrimSpace(string(logOut)), "\n") + 1; got != 2 {
		t.Fatalf("expected base + one auto-end commit, got %d:\n%s", got, logOut)
	}
}

func TestVerificationDeniedPermissionsMissingDataAndRecovery(t *testing.T) {
	m, _ := setupVerifyModel(t, settings.PlannerCodex, "planner-model-a", "provider-a/model-a", "build", func(s *settings.Settings) {
		s.Permissions = settings.PermissionsStandard
	})
	t.Setenv("VERIFY_OC_MODE", "denied")
	t.Setenv("VERIFY_OC_DENY", "1")
	send(m, "add a guarded divide helper")
	sendAndPump(m, "enter")
	send(m, "Return zero.")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("brief mode=%s err=%q", m.Mode(), m.errMsg)
	}
	sendAndPump(m, "a")
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning {
		t.Fatalf("run mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	first := m.Run()
	if first == nil || first.Status != state.StatusCompleted {
		t.Fatalf("denied-permission run not completed: %+v", first)
	}
	if !first.PermissionDenied {
		t.Fatal("permission auto-rejection not recorded")
	}
	if first.SessionID != "" {
		t.Fatalf("missing session ID was invented: %q", first.SessionID)
	}
	if first.Usage.Known() {
		t.Fatalf("missing usage was invented: %+v", first.Usage)
	}
	if first.Summary == nil || !strings.Contains(first.Summary.Outcome, "tokens unknown") {
		t.Fatalf("unknown usage not in outcome: %+v", first.Summary)
	}
	text := summaryText(first)
	for _, want := range []string{
		"permission requests were auto-rejected",
		"enable permissions=auto or approve tool requests",
		"streamed usage: tokens/cost unknown (provider supplied none)",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("denied/missing-data summary missing %q:\n%s", want, text)
		}
	}
	if !strings.Contains(plainView(m), "permission requests were auto-rejected") {
		t.Fatalf("run view/status missing permission warning:\n%s", plainView(m))
	}
	// Recovery: enable permissions=auto, confirm approval invalidation, and
	// re-run with a clean provider response that now includes session/usage.
	args1 := readFlowFile(t, os.Getenv("VERIFY_OC_ARGS")+".1")
	if strings.Contains(args1, "--auto") {
		t.Fatalf("standard run passed --auto:\n%s", args1)
	}
	sendAndPump(m, "esc")
	if m.Mode() != ModeHome {
		t.Fatalf("esc from run mode=%s", m.Mode())
	}
	t.Setenv("VERIFY_OC_MODE", "normal")
	t.Setenv("VERIFY_OC_DENY", "0")
	send(m, "add a guarded divide helper")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("recovery task mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	if err := m.applyGlobalSetting("permissions", settings.PermissionsAuto); err != nil {
		t.Fatal(err)
	}
	if m.svc.Settings.Permissions != settings.PermissionsAuto {
		t.Fatalf("permissions setting not updated: %q", m.svc.Settings.Permissions)
	}
	if !m.approvalDirty || !strings.Contains(m.approvalReason, "permissions") {
		t.Fatalf("permission change did not invalidate approval (dirty=%v reason=%q)", m.approvalDirty, m.approvalReason)
	}
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("recovery approval mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if !strings.Contains(plainView(m), "Permissions auto") {
		t.Fatalf("recovery approval missing auto permission:\n%s", plainView(m))
	}
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning {
		t.Fatalf("recovery run mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	second := m.Run()
	if second == nil || second.Status != state.StatusCompleted || second.ID == first.ID {
		t.Fatalf("recovery run missing/failed: %+v", second)
	}
	if second.Permissions != settings.PermissionsAuto || second.PermissionDenied {
		t.Fatalf("recovery permissions provenance wrong: %+v", second)
	}
	args2 := readFlowFile(t, os.Getenv("VERIFY_OC_ARGS")+".2")
	if !strings.Contains(args2, "--auto") {
		t.Fatalf("auto recovery run missing --auto:\n%s", args2)
	}
	if second.SessionID != "ses-verify-2" || !second.Usage.Known() {
		t.Fatalf("recovered session/usage missing: session=%q usage=%+v", second.SessionID, second.Usage)
	}
	text2 := summaryText(second)
	if strings.Contains(text2, "permission requests were auto-rejected") || strings.Contains(text2, "enable permissions=auto") || !strings.Contains(text2, "tokens 60") {
		t.Fatalf("recovered summary still reports denied/unknown data:\n%s", text2)
	}
	if loaded, err := m.svc.Store.LoadRun(first.ID); err != nil || loaded.Status != state.StatusCompleted || !loaded.PermissionDenied {
		t.Fatalf("first denied run changed after recovery: %+v err=%v", loaded, err)
	}
}

func TestVerificationMissingOpenCodeFailureAndResumeRecovery(t *testing.T) {
	m, _ := setupVerifyModel(t, settings.PlannerCodex, "planner-model-a", "provider-a/model-a", "build", nil)
	goodPath := os.Getenv("PATH")
	send(m, "add a guarded divide helper")
	sendAndPump(m, "enter")
	send(m, "Return zero.")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("brief mode=%s err=%q", m.Mode(), m.errMsg)
	}
	sendAndPump(m, "a")
	// Remove OpenCode from PATH only after planning/approval, then start.
	t.Setenv("PATH", t.TempDir())
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning {
		t.Fatalf("failed run mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	failed := m.Run()
	if failed == nil || failed.Status != state.StatusFailed {
		t.Fatalf("missing OpenCode run not failed: %+v", failed)
	}
	if !strings.Contains(failed.Error, "OpenCode CLI missing") {
		t.Fatalf("missing CLI error not actionable: %q", failed.Error)
	}
	if failed.Summary == nil || !strings.Contains(failed.Summary.Outcome, "failed") || len(failed.Summary.NextActions) == 0 {
		t.Fatalf("failed summary outcome/next actions missing: %+v", failed.Summary)
	}
	if !strings.Contains(summaryText(failed), "review the error, then resume or steer with a follow-up") {
		t.Fatalf("failed summary missing recovery action:\n%s", summaryText(failed))
	}
	// Restore OpenCode and resume from saved runs; no session existed, so a
	// fresh continuation is clearly labelled and completes.
	t.Setenv("PATH", goodPath)
	sendAndPump(m, "esc")
	if m.Mode() != ModeHome {
		t.Fatalf("esc from failed run mode=%s", m.Mode())
	}
	slash(m, "/runs")
	if m.Mode() != ModeRuns {
		t.Fatalf("runs mode=%s err=%q", m.Mode(), m.errMsg)
	}
	found := false
	for i, r := range m.runs {
		if r.ID == failed.ID {
			m.runIdx = i
			found = true
		}
	}
	if !found {
		t.Fatalf("failed run %s missing from saved runs: %+v", failed.ID, m.runs)
	}
	sendAndPump(m, "r")
	if m.Mode() != ModeApproval {
		t.Fatalf("resume approval mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	if m.pendingResume == nil || m.pendingResume.ID != failed.ID {
		t.Fatalf("resume target missing: %+v", m.pendingResume)
	}
	if !strings.Contains(plainView(m), "no OpenCode session recorded; starts a fresh continuation") {
		t.Fatalf("fresh continuation fallback not visible:\n%s", plainView(m))
	}
	if !strings.Contains(m.prompt, "Continue the approved brief from where the previous run stopped") {
		t.Fatalf("resume prompt missing continuation wording: %q", m.prompt)
	}
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning {
		t.Fatalf("resumed run mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	recovered := m.Run()
	if recovered == nil || recovered.Status != state.StatusCompleted || recovered.ResumeOf != failed.ID {
		t.Fatalf("resume recovery failed: %+v", recovered)
	}
	if recovered.Summary == nil || recovered.Summary.Outcome == "" || len(recovered.Summary.NextActions) == 0 {
		t.Fatalf("recovered summary missing: %+v", recovered.Summary)
	}
	if delivered := readFlowFile(t, os.Getenv("VERIFY_OC_PROMPT")+".1"); delivered != recovered.Prompt {
		t.Fatalf("recovered prompt bytes differ:\ndelivered=%q\napproved=%q", delivered, recovered.Prompt)
	}
	if args := readFlowFile(t, os.Getenv("VERIFY_OC_ARGS")+".1"); strings.Contains(args, "--session") {
		t.Fatalf("fresh continuation passed stale --session:\n%s", args)
	}
}

func TestVerificationStepBoundaryWaitsForExplicitCompletion(t *testing.T) {
	ws := newProviderWorkspace(t)
	m := New(Options{Paths: storage.Paths{ConfigDir: filepath.Join(t.TempDir(), "cfg"), DataDir: filepath.Join(t.TempDir(), "data")}, Workspace: ws, NoColor: true, Now: time.Now})
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	m.svc.Settings.GitPolicy = settings.GitPolicyStep
	m.svc.Settings.AutoCommit = true
	before := git.Observe(context.Background(), ws)
	if !before.IsRepo {
		t.Fatalf("verify workspace not a repo: %+v", before)
	}
	r := m.svc.NewRun(time.Now().UTC(), false, "step boundary with multiple turns")
	r.Workspace = ws
	r.Brief = &brief.Brief{Title: "Step boundary", Objective: "Step boundary with multiple model turns"}
	r.Status = state.StatusRunning
	r.GitPolicy = settings.GitPolicyStep
	r.AutoCommit = true
	r.BaseHead = before.HeadFull
	r.Preexisting = before.Paths()
	m.run = r
	m.activeRun = r
	m.running = true
	m.mode = ModeRunning
	m.runBase = before
	m.stepBase = before
	m.stepBases = map[string]git.Snapshot{r.ID: before}

	m.ingestEvent(r, event.Event{Type: event.StepStarted, AgentID: "executor:main", Name: "implement", Status: "started", Data: map[string]any{"index": 1}})
	if err := os.WriteFile(filepath.Join(ws, "feature.txt"), []byte("step one work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Two model turns occur inside the same planned step. Neither is a planned
	// step completion and neither may trigger a commit.
	for turn := 1; turn <= 2; turn++ {
		m.ingestEvent(r, event.Event{ID: fmt.Sprintf("turn-%d-start", turn), Type: event.StepStarted, AgentID: "executor:main", Name: "turn", Status: "started", Data: map[string]any{"kind": "model_turn", "turn": turn}})
		m.ingestEvent(r, event.Event{ID: fmt.Sprintf("turn-%d-end", turn), Type: event.StepCompleted, AgentID: "executor:main", Name: "turn", Status: "completed", Data: map[string]any{"kind": "model_turn", "turn": turn}, Usage: &event.Usage{InputTokens: event.Int64(5), OutputTokens: event.Int64(2), Source: "stream"}})
	}
	if len(r.Steps) != 1 || r.Steps[0].Commit != "" || len(r.Commits) != 0 {
		t.Fatalf("model turns prematurely committed or completed step: steps=%+v commits=%+v", r.Steps, r.Commits)
	}
	if r.ModelTurns != 2 || r.Usage.InputTokens == nil || *r.Usage.InputTokens != 10 {
		t.Fatalf("model turn usage not merged separately: turns=%d usage=%+v", r.ModelTurns, r.Usage)
	}
	if err := os.WriteFile(filepath.Join(ws, "verify_test.go"), []byte("package calc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := m.ingestEvent(r, event.Event{Type: event.StepCompleted, AgentID: "executor:main", Name: "implement", Status: "completed", Data: map[string]any{"index": 1}})
	pump(m, cmd)
	step := r.StepByIndex(1)
	if step == nil || step.Commit == "" || len(r.Commits) != 1 {
		t.Fatalf("explicit boundary did not commit once: step=%+v commits=%+v", step, r.Commits)
	}
	if r.Commits[0].Trigger != "auto-step" || r.Commits[0].Step != 1 {
		t.Fatalf("explicit step commit metadata wrong: %+v", r.Commits[0])
	}
	committed := 0
	for _, fc := range step.ChangedFiles {
		if (fc.Path == "feature.txt" || fc.Path == "verify_test.go") && fc.Committed {
			committed++
		}
	}
	if committed != 2 {
		t.Fatalf("step did not isolate both newly created paths: %+v", step.ChangedFiles)
	}
	status := gitStatusForVerify(t, ws)
	if strings.Contains(status, "feature.txt") || strings.Contains(status, "verify_test.go") {
		t.Fatalf("explicit step left created paths dirty: %q", status)
	}
	// Finalization reconciles the already-committed step without duplicating it.
	m.svc.FinalizeRunFrom(context.Background(), r, executor.RunResult{ExitCode: 0, Completed: true}, before)
	if r.Status != state.StatusCompleted || len(r.Commits) != 1 || r.Summary == nil || len(r.Summary.Commits) != 1 {
		t.Fatalf("finalization duplicated step evidence: commits=%+v summary=%+v", r.Commits, r.Summary)
	}
}

func TestVerificationRepeatedEnterNeverLaunchesDuplicateRuns(t *testing.T) {
	// Manual approval: two rapid enters must launch OpenCode exactly once.
	m, _ := setupVerifyModel(t, settings.PlannerCodex, "planner-model-a", "provider-a/model-a", "build", nil)
	send(m, "add a guarded divide helper")
	sendAndPump(m, "enter")
	send(m, "Return zero.")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief {
		t.Fatalf("manual brief mode=%s err=%q", m.Mode(), m.errMsg)
	}
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("manual approval mode=%s err=%q", m.Mode(), m.errMsg)
	}
	cmd1 := send(m, "enter")
	cmd2 := send(m, "enter")
	if m.activeRun == nil {
		t.Fatalf("manual repeated enter lost active run: mode=%s err=%q", m.Mode(), m.errMsg)
	}
	runID := m.activeRun.ID
	pump(m, cmd1)
	pump(m, cmd2)
	if m.Run() == nil || m.Run().ID != runID || m.Run().Status != state.StatusCompleted {
		t.Fatalf("manual run changed after rapid enter: %+v", m.Run())
	}
	runs, err := m.svc.Store.ListRuns()
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("manual rapid enter created %d runs: %+v", len(runs), runs)
	}
	if count := strings.TrimSpace(readFlowFile(t, os.Getenv("VERIFY_OC_COUNT"))); count != "1" {
		t.Fatalf("manual rapid enter opencode invocations=%q want 1", count)
	}

	// Hands-free: repeated enter while planning/launching must also submit once.
	hm, _ := setupVerifyModel(t, settings.PlannerClaude, "planner-model-synthetic", "provider-a/model-a", "build", func(s *settings.Settings) {
		s.HandsFree = true
	})
	send(hm, "add a guarded divide helper")
	hc1 := send(hm, "enter")
	hc2 := send(hm, "enter")
	pump(hm, hc1)
	pump(hm, hc2)
	if hm.Mode() != ModeRunning {
		t.Fatalf("hands-free repeated enter mode=%s err=%q", hm.Mode(), hm.errMsg)
	}
	hr := hm.Run()
	if hr == nil || hr.Status != state.StatusCompleted || !hr.HandsFree {
		t.Fatalf("hands-free repeated enter run wrong: %+v", hr)
	}
	hruns, err := hm.svc.Store.ListRuns()
	if err != nil {
		t.Fatal(err)
	}
	if len(hruns) != 1 {
		t.Fatalf("hands-free repeated enter created %d runs: %+v", len(hruns), hruns)
	}
	if count := strings.TrimSpace(readFlowFile(t, os.Getenv("VERIFY_OC_COUNT"))); count != "1" {
		t.Fatalf("hands-free repeated enter opencode invocations=%q want 1", count)
	}
}

func TestVerificationClaudeManualRefinementAndConflictingGitProse(t *testing.T) {
	m, _ := setupVerifyModel(t, settings.PlannerClaude, "planner-model-synthetic", "provider-a/model-a", "build", func(s *settings.Settings) {
		s.GitPolicy = settings.GitPolicyEnd
		s.AutoCommit = true
	})
	send(m, "my divide helper feels fragile, can you make it safer?")
	sendAndPump(m, "enter")
	if m.Mode() != ModeQuestions {
		t.Fatalf("after informal task mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	if !strings.Contains(plainView(m), "divisor 0") {
		t.Fatalf("clarification question missing:\n%s", plainView(m))
	}
	send(m, "Return zero for a zero divisor and add table tests.")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief || m.brief == nil {
		t.Fatalf("after answer mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	// Planner prose said "Do not commit." while runtime policy is end; the
	// canonical brief text and runtime enforcement must both follow end.
	if !strings.Contains(m.brief.CommitPolicy, "creates one commit") || strings.Contains(m.brief.CommitPolicy, "Do not commit") {
		t.Fatalf("Claude brief commit policy not aligned with runtime end policy: %q", m.brief.CommitPolicy)
	}
	sendAndPump(m, "r")
	if m.Mode() != ModeRevise {
		t.Fatalf("revise mode=%s err=%q", m.Mode(), m.errMsg)
	}
	send(m, "Make it smaller but keep the guarded Divide and table tests.")
	sendAndPump(m, "enter")
	if m.Mode() != ModeBrief || m.brief == nil {
		t.Fatalf("after Claude refinement mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	if !strings.Contains(m.brief.Objective, "(refined)") || !strings.Contains(m.brief.Title, "Claude refined") {
		t.Fatalf("Claude refined brief missing: %+v", m.brief)
	}
	if !strings.Contains(m.brief.CommitPolicy, "creates one commit") {
		t.Fatalf("refined Claude brief lost canonical end policy: %q", m.brief.CommitPolicy)
	}
	sendAndPump(m, "a")
	if m.Mode() != ModeApproval {
		t.Fatalf("approval mode=%s err=%q", m.Mode(), m.errMsg)
	}
	approvedPrompt := m.prompt
	if !strings.Contains(approvedPrompt, "creates one commit") || strings.Contains(approvedPrompt, "Do not commit.") {
		t.Fatalf("approved prompt has conflicting Git prose:\n%s", approvedPrompt)
	}
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning {
		t.Fatalf("run mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	run := m.Run()
	if run == nil || run.Status != state.StatusCompleted {
		t.Fatalf("Claude manual run not completed: %+v", run)
	}
	if run.Planner != settings.PlannerClaude || run.ExecutorModel != "provider-a/model-a" {
		t.Fatalf("Claude run provenance wrong: %+v", run)
	}
	if len(run.Commits) != 1 || run.Commits[0].Trigger != "auto-end" || !run.AutoCommitted {
		t.Fatalf("runtime end policy did not commit despite planner prose: commits=%+v auto=%v", run.Commits, run.AutoCommitted)
	}
	if delivered := readFlowFile(t, os.Getenv("VERIFY_OC_PROMPT")+".1"); delivered != approvedPrompt {
		t.Fatalf("Claude manual delivered prompt bytes differ:\ndelivered=%q\napproved=%q", delivered, approvedPrompt)
	}
}
