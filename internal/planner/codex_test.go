package planner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
)

const fakeCodexScript = `#!/bin/sh
case "$1" in
  --version)
    printf '%s\n' 'codex-cli 0.177.3'
    exit 0
    ;;
  --help)
    cat "${CODEX_MAIN_HELP_FIXTURE:-testdata/codex_help.txt}"
    exit 0
    ;;
  login)
    if [ "$2" = "status" ]; then
      if [ -n "$CODEX_AUTH_TEXT" ]; then
        cat "$CODEX_AUTH_TEXT"
      else
        printf '%s\n' 'Logged in using ChatGPT'
      fi
      exit "${CODEX_AUTH_EXIT:-0}"
    fi
    ;;
  exec)
    if [ "$2" = "--help" ]; then
      cat "${CODEX_HELP_FIXTURE:-testdata/codex_exec_help.txt}"
      exit 0
    fi
    if [ -n "$CODEX_ARGS_FILE" ]; then
      printf '%s\n' "$@" > "$CODEX_ARGS_FILE"
    fi
    if [ -n "$CODEX_PROMPT_FILE" ]; then
      cat > "$CODEX_PROMPT_FILE"
    else
      cat > /dev/null
    fi
    case "${CODEX_SCENARIO:-questions}" in
      questions)
        printf '%s\n' '{"type":"thread.started","thread_id":"thr_fake_1"}'
        printf '%s\n' '{"type":"turn.started"}'
        printf '%s\n' '{"type":"item.started","item":{"id":"item_1","type":"reasoning","text":""}}'
        printf '%s\n' '{"type":"item.completed","item":{"id":"item_1","type":"reasoning","summary":[{"type":"summary_text","text":"Inspecting the selected context."}]}}'
        printf '%s\n' '{"type":"item.started","item":{"id":"item_2","type":"command_execution","command":"ls -la","status":"in_progress"}}'
        printf '%s\n' '{"type":"item.completed","item":{"id":"item_2","type":"command_execution","command":"ls -la","aggregated_output":"README.md\n","exit_code":0,"status":"completed"}}'
        printf '%s\n' '{"type":"item.completed","item":{"id":"item_3","type":"agent_message","text":"{\"kind\":\"questions\",\"questions\":[\"Which package should change?\",\"Do we need new tests?\"]}"}}'
        printf '%s\n' '{"type":"item.completed","item":{"id":"item_4","type":"todo_list","items":[{"text":"Plan","completed":true}]}}'
        printf '%s\n' '{"type":"turn.completed","usage":{"input_tokens":120,"cached_input_tokens":40,"output_tokens":30,"reasoning_output_tokens":10}}'
        ;;
      brief)
        printf '%s\n' '{"type":"thread.started","thread_id":"thr_fake_2"}'
        printf '%s\n' '{"type":"turn.started"}'
        printf '%s\n' '{"type":"future.event","payload":{"x":1}}'
        printf '%s\n' 'debug: non-json chatter from the CLI'
        printf '%s\n' '{"type":"item.started","item":{"id":"item_1","type":"file_change","status":"in_progress"}}'
        printf '%s\n' '{"type":"item.completed","item":{"id":"item_1","type":"file_change","status":"completed","items":[{"path":"main.go","kind":"update"}]}}'
        printf '%s\n' '{"type":"item.completed","item":{"id":"item_2","type":"agent_message","text":"{\"kind\":\"brief\",\"brief\":{\"title\":\"Add flag parsing\",\"objective\":\"Parse new flags safely.\",\"scope\":[\"internal/planner\"],\"out_of_scope\":[],\"constraints\":[\"No shell\"],\"steps\":[\"Inspect help\",\"Implement parser\"],\"acceptance_criteria\":[\"Flags detected\"],\"tests\":[\"go test ./internal/planner\"],\"commit_policy\":\"Do not commit. Leave changes in the working tree for review.\",\"assumptions\":[]}}"}}'
        printf '%s\n' '{"type":"turn.completed","usage":{"input_tokens":200,"cached_input_tokens":50,"output_tokens":60,"reasoning_output_tokens":15}}'
        ;;
      no-newline)
        printf '%s\n' '{"type":"thread.started","thread_id":"thr_nonl"}'
        printf '%s\n' '{"type":"turn.completed","usage":{"input_tokens":7,"output_tokens":3}}'
        printf '%s' '{"type":"item.completed","item":{"id":"item_1","type":"agent_message","text":"{\"kind\":\"questions\",\"questions\":[\"No newline?\"]}"}}'
        ;;
      malformed)
        printf '%s\n' '{"type":"thread.started","thread_id":"thr_bad"}'
        printf '%s\n' '{"type":"item.completed","item":{"id":"item_1","type":"agent_message","text":"this is not json"}}'
        printf '%s\n' '{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}'
        ;;
      failed)
        printf '%s\n' '{"type":"thread.started","thread_id":"thr_fail"}'
        printf '%s\n' '{"type":"turn.failed","error":{"message":"model overloaded"}}'
        ;;
      error)
        printf '\033[31mboom\033[0m: bad request\n' >&2
        exit 3
        ;;
      cancel)
        printf '%s\n' '{"type":"thread.started","thread_id":"thr_cancel"}'
        sleep 30
        ;;
    esac
    exit 0
    ;;
esac
exit 0
`

func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write executable %s: %v", path, err)
	}
}

func testdataPath(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("resolve testdata %s: %v", name, err)
	}
	return p
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func readArgLines(t *testing.T, path string) []string {
	t.Helper()
	raw := strings.TrimRight(readFileString(t, path), "\n")
	if raw == "" {
		return nil
	}
	return strings.Split(raw, "\n")
}

type eventCollector struct {
	mu     sync.Mutex
	events []event.Event
}

func (c *eventCollector) add(ev event.Event) {
	c.mu.Lock()
	c.events = append(c.events, ev)
	c.mu.Unlock()
}

func (c *eventCollector) snapshot() []event.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]event.Event(nil), c.events...)
}

func setupFakeCodex(t *testing.T) (bin, argsFile, promptFile string) {
	t.Helper()
	dir := t.TempDir()
	bin = filepath.Join(dir, "codex")
	writeExecutable(t, bin, fakeCodexScript)
	argsFile = filepath.Join(dir, "args.txt")
	promptFile = filepath.Join(dir, "prompt.txt")
	t.Setenv("CODEX_HELP_FIXTURE", testdataPath(t, "codex_exec_help.txt"))
	t.Setenv("CODEX_MAIN_HELP_FIXTURE", testdataPath(t, "codex_help.txt"))
	t.Setenv("CODEX_ARGS_FILE", argsFile)
	t.Setenv("CODEX_PROMPT_FILE", promptFile)
	t.Setenv("CODEX_SCENARIO", "questions")
	t.Setenv("CODEX_AUTH_TEXT", "")
	t.Setenv("CODEX_AUTH_EXIT", "0")
	return bin, argsFile, promptFile
}

func makeIsolatedDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatalf("seed isolated dir: %v", err)
	}
	return dir
}

func sampleRequest(isolated string, onEvent func(event.Event)) Request {
	return Request{
		Task: "Add a parser for CLI flags.",
		Transcript: []Turn{
			{Role: "user", Text: "Add a parser for CLI flags."},
		},
		IsolatedDir: isolated,
		Context: []ContextFile{
			{Path: "README.md", Size: 7, Content: []byte("# demo\n")},
			{Path: "internal/planner/probe.go", Size: 1234},
		},
		OnEvent: onEvent,
	}
}

func TestCodexProbe(t *testing.T) {
	bin, _, _ := setupFakeCodex(t)
	c := &Codex{Path: bin}
	caps := c.Probe(context.Background())
	if !caps.Installed {
		t.Fatalf("Installed = false, Err = %q", caps.Err)
	}
	if caps.Name != "codex" {
		t.Errorf("Name = %q", caps.Name)
	}
	if caps.Version != "0.177.3" {
		t.Errorf("Version = %q, want 0.177.3", caps.Version)
	}
	if caps.Path != bin {
		t.Errorf("Path = %q, want %q", caps.Path, bin)
	}
	if !caps.AuthOK || !strings.Contains(caps.AuthStatus, "Logged in using ChatGPT") {
		t.Errorf("AuthOK = %v, AuthStatus = %q", caps.AuthOK, caps.AuthStatus)
	}
	for _, flag := range []string{"--json", "--sandbox", "-s", "--cd", "-C", "--ephemeral", "--skip-git-repo-check", "--model", "-m", "--color"} {
		if !caps.HasFlag(flag) {
			t.Errorf("expected flag %s to be detected", flag)
		}
	}
	if caps.LoginHint != "codex login" {
		t.Errorf("LoginHint = %q", caps.LoginHint)
	}
	if !strings.Contains(caps.Setup, "https://developers.openai.com/codex/cli/") {
		t.Errorf("Setup missing docs URL: %q", caps.Setup)
	}
	if caps.Err != "" {
		t.Errorf("Err = %q, want empty", caps.Err)
	}

	loginPath, args, ok := c.LoginCommand()
	if !ok || loginPath != bin || strings.Join(args, " ") != "login" {
		t.Errorf("LoginCommand = (%q, %v, %v)", loginPath, args, ok)
	}
}

func TestCodexProbeAuthVariants(t *testing.T) {
	bin, _, _ := setupFakeCodex(t)
	c := &Codex{Path: bin}

	notLogged := filepath.Join(t.TempDir(), "not_logged.txt")
	if err := os.WriteFile(notLogged, []byte("Not logged in\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_AUTH_TEXT", notLogged)
	t.Setenv("CODEX_AUTH_EXIT", "0")
	caps := c.Probe(context.Background())
	if caps.AuthOK || caps.AuthStatus != "not logged in" {
		t.Errorf("not logged in: AuthOK=%v AuthStatus=%q", caps.AuthOK, caps.AuthStatus)
	}

	t.Setenv("CODEX_AUTH_TEXT", "")
	t.Setenv("CODEX_AUTH_EXIT", "1")
	caps = c.Probe(context.Background())
	if caps.AuthOK || caps.AuthStatus != "not logged in" {
		t.Errorf("non-zero status: AuthOK=%v AuthStatus=%q", caps.AuthOK, caps.AuthStatus)
	}
}

func TestCodexProbeMissingExecutable(t *testing.T) {
	c := &Codex{Path: filepath.Join(t.TempDir(), "does-not-exist")}
	caps := c.Probe(context.Background())
	if caps.Installed {
		t.Fatalf("Installed = true for missing executable")
	}
	if caps.Err == "" || !strings.Contains(caps.Err, "not found") {
		t.Errorf("Err = %q, want not found", caps.Err)
	}
	if !strings.Contains(caps.Setup, "https://developers.openai.com/codex/cli/") {
		t.Errorf("Setup = %q", caps.Setup)
	}
	if caps.AuthOK {
		t.Errorf("AuthOK = true for missing executable")
	}
	if _, _, ok := c.LoginCommand(); ok {
		t.Errorf("LoginCommand ok = true for missing executable")
	}
	_, err := c.Plan(context.Background(), sampleRequest(makeIsolatedDir(t), nil))
	if err == nil || !strings.Contains(err.Error(), "codex") {
		t.Errorf("Plan error = %v, want actionable codex error", err)
	}
}

func TestCodexPlanQuestionsThenBrief(t *testing.T) {
	bin, argsFile, promptFile := setupFakeCodex(t)
	c := &Codex{Path: bin}
	isolated := makeIsolatedDir(t)

	var collector eventCollector
	req := sampleRequest(isolated, collector.add)

	// First turn: clarifying questions.
	t.Setenv("CODEX_SCENARIO", "questions")
	resp, err := c.Plan(context.Background(), req)
	if err != nil {
		t.Fatalf("Plan questions: %v", err)
	}
	if resp.Reply.Kind != "questions" || len(resp.Reply.Questions) != 2 {
		t.Fatalf("Reply = %+v", resp.Reply)
	}
	if resp.SessionID != "thr_fake_1" {
		t.Errorf("SessionID = %q", resp.SessionID)
	}
	if !strings.Contains(resp.Raw, `"kind":"questions"`) {
		t.Errorf("Raw = %q", resp.Raw)
	}
	if resp.Usage == nil {
		t.Fatal("Usage = nil, want reported usage")
	}
	if resp.Usage.InputTokens == nil || *resp.Usage.InputTokens != 120 {
		t.Errorf("InputTokens = %v", resp.Usage.InputTokens)
	}
	if resp.Usage.CacheReadTokens == nil || *resp.Usage.CacheReadTokens != 40 {
		t.Errorf("CacheReadTokens = %v", resp.Usage.CacheReadTokens)
	}
	if resp.Usage.OutputTokens == nil || *resp.Usage.OutputTokens != 30 {
		t.Errorf("OutputTokens = %v", resp.Usage.OutputTokens)
	}
	if resp.Usage.ReasoningTokens == nil || *resp.Usage.ReasoningTokens != 10 {
		t.Errorf("ReasoningTokens = %v", resp.Usage.ReasoningTokens)
	}
	if resp.Usage.CacheWriteTokens != nil || resp.Usage.CostUSD != nil {
		t.Errorf("unexpected unsupplied usage fields: %+v", resp.Usage)
	}
	if resp.Usage.Source != "reported by codex" {
		t.Errorf("Usage.Source = %q", resp.Usage.Source)
	}
	if resp.EventsSeen < 8 {
		t.Errorf("EventsSeen = %d, want >= 8", resp.EventsSeen)
	}
	if resp.Duration <= 0 {
		t.Errorf("Duration = %v, want > 0", resp.Duration)
	}

	wantArgs := []string{"exec", "--json", "--color", "never", "--sandbox", "read-only", "--ignore-user-config", "--ephemeral", "--skip-git-repo-check", "-C", isolated, "-"}
	gotArgs := readArgLines(t, argsFile)
	if strings.Join(gotArgs, "\n") != strings.Join(wantArgs, "\n") {
		t.Errorf("args =\n%q\nwant\n%q", gotArgs, wantArgs)
	}
	if gotPrompt := readFileString(t, promptFile); gotPrompt != BuildPrompt(req) {
		t.Errorf("stdin prompt mismatch:\ngot:\n%s\nwant:\n%s", gotPrompt, BuildPrompt(req))
	}

	events := collector.snapshot()
	var sawToolStart, sawToolDone, sawReasoning, sawInfo bool
	for _, ev := range events {
		if ev.Source != "planner" || ev.AgentID != "planner:codex" {
			t.Errorf("event source/agent = %q/%q", ev.Source, ev.AgentID)
		}
		if ev.Data == nil || ev.Data["role"] != "planner" {
			t.Errorf("event role data = %+v", ev.Data)
		}
		switch ev.Type {
		case event.ToolStarted:
			sawToolStart = true
			if ev.Name != "command_execution" || !strings.Contains(ev.Text, "ls -la") {
				t.Errorf("tool_started = %+v", ev)
			}
		case event.ToolCompleted:
			sawToolDone = true
			if ev.Status != "completed" {
				t.Errorf("tool_completed status = %q", ev.Status)
			}
		case event.Reasoning:
			sawReasoning = true
		case event.Info:
			if ev.Name != "lifecycle" {
				sawInfo = true
				if ev.Name != "todo_list" {
					t.Errorf("info name = %q", ev.Name)
				}
			}
		}
	}
	if !sawToolStart || !sawToolDone || !sawReasoning || !sawInfo {
		t.Errorf("missing events: start=%v done=%v reasoning=%v info=%v (%+v)", sawToolStart, sawToolDone, sawReasoning, sawInfo, events)
	}

	// Second turn: answer + revision with PreviousBrief and model override.
	previous := &brief.Brief{
		Title:        "Initial brief",
		Objective:    "Do the thing",
		Steps:        []string{"Step one"},
		CommitPolicy: "Do not commit. Leave changes in the working tree for review.",
	}
	req.Revision = true
	req.PreviousBrief = previous
	req.Model = "planner-model-a"
	req.Transcript = append(req.Transcript,
		Turn{Role: "planner", Text: "Which package should change?"},
		Turn{Role: "user", Text: "Only internal/planner."},
	)
	collector = eventCollector{}

	t.Setenv("CODEX_SCENARIO", "brief")
	resp, err = c.Plan(context.Background(), req)
	if err != nil {
		t.Fatalf("Plan brief: %v", err)
	}
	if resp.Reply.Kind != "brief" || resp.Reply.Brief == nil {
		t.Fatalf("Reply = %+v", resp.Reply)
	}
	if resp.Reply.Brief.Title != "Add flag parsing" {
		t.Errorf("title = %q", resp.Reply.Brief.Title)
	}
	if got := resp.Reply.Brief.Steps; len(got) != 2 {
		t.Errorf("steps = %v", got)
	}
	if resp.SessionID != "thr_fake_2" {
		t.Errorf("SessionID = %q", resp.SessionID)
	}
	if resp.Usage == nil || resp.Usage.InputTokens == nil || *resp.Usage.InputTokens != 200 {
		t.Errorf("usage = %+v", resp.Usage)
	}

	wantArgs = []string{"exec", "--json", "--color", "never", "--sandbox", "read-only", "--ignore-user-config", "--ephemeral", "--skip-git-repo-check", "-C", isolated, "-m", "planner-model-a", "-"}
	gotArgs = readArgLines(t, argsFile)
	if strings.Join(gotArgs, "\n") != strings.Join(wantArgs, "\n") {
		t.Errorf("args =\n%q\nwant\n%q", gotArgs, wantArgs)
	}
	gotPrompt := readFileString(t, promptFile)
	if gotPrompt != BuildPrompt(req) {
		t.Errorf("stdin prompt mismatch on revision")
	}
	for _, want := range []string{"Previous brief JSON", "Initial brief", "Only internal/planner.", "Which package should change?"} {
		if !strings.Contains(gotPrompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}

	events = collector.snapshot()
	var sawFileChange bool
	for _, ev := range events {
		if ev.Type == event.ToolStarted && ev.Name == "file_change" {
			sawFileChange = true
		}
		if ev.Type == event.ToolCompleted && ev.Name == "file_change" && ev.Status != "completed" {
			t.Errorf("file_change event = %+v", ev)
		}
	}
	if !sawFileChange {
		t.Errorf("expected file_change tool events, got %+v", events)
	}
}

func TestCodexPlanIncompleteFinalLine(t *testing.T) {
	bin, _, _ := setupFakeCodex(t)
	c := &Codex{Path: bin}
	t.Setenv("CODEX_SCENARIO", "no-newline")
	req := sampleRequest(makeIsolatedDir(t), nil)
	resp, err := c.Plan(context.Background(), req)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if resp.Reply.Kind != "questions" || len(resp.Reply.Questions) != 1 || resp.Reply.Questions[0] != "No newline?" {
		t.Errorf("Reply = %+v", resp.Reply)
	}
	if resp.SessionID != "thr_nonl" {
		t.Errorf("SessionID = %q", resp.SessionID)
	}
	if resp.Usage == nil || resp.Usage.InputTokens == nil || *resp.Usage.InputTokens != 7 || resp.Usage.OutputTokens == nil || *resp.Usage.OutputTokens != 3 {
		t.Errorf("Usage = %+v", resp.Usage)
	}
}

func TestCodexPlanErrors(t *testing.T) {
	bin, argsFile, promptFile := setupFakeCodex(t)
	c := &Codex{Path: bin}

	t.Run("non-zero exit sanitizes stderr", func(t *testing.T) {
		t.Setenv("CODEX_SCENARIO", "error")
		_, err := c.Plan(context.Background(), sampleRequest(makeIsolatedDir(t), nil))
		if err == nil {
			t.Fatal("expected error")
		}
		msg := err.Error()
		if !strings.Contains(msg, "exit code 3") || !strings.Contains(msg, "boom: bad request") {
			t.Errorf("error = %q", msg)
		}
		if strings.Contains(msg, "\x1b") {
			t.Errorf("error contains raw escape sequence: %q", msg)
		}
		if len(readArgLines(t, argsFile)) == 0 || readFileString(t, promptFile) == "" {
			t.Errorf("fake expected to receive args and prompt before failing")
		}
	})

	t.Run("malformed reply", func(t *testing.T) {
		t.Setenv("CODEX_SCENARIO", "malformed")
		resp, err := c.Plan(context.Background(), sampleRequest(makeIsolatedDir(t), nil))
		if err == nil || !strings.Contains(err.Error(), "parse planner reply") {
			t.Fatalf("error = %v", err)
		}
		if resp.Raw != "this is not json" {
			t.Errorf("Raw = %q", resp.Raw)
		}
		if resp.SessionID != "thr_bad" {
			t.Errorf("SessionID = %q", resp.SessionID)
		}
	})

	t.Run("turn failed", func(t *testing.T) {
		t.Setenv("CODEX_SCENARIO", "failed")
		_, err := c.Plan(context.Background(), sampleRequest(makeIsolatedDir(t), nil))
		if err == nil || !strings.Contains(err.Error(), "model overloaded") {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestCodexPlanCancellation(t *testing.T) {
	bin, _, _ := setupFakeCodex(t)
	c := &Codex{Path: bin}
	t.Setenv("CODEX_SCENARIO", "cancel")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Plan(ctx, sampleRequest(makeIsolatedDir(t), nil))
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if !strings.Contains(err.Error(), "cancelled") {
		t.Errorf("error = %v", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error does not wrap context deadline: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("cancellation took too long: %v", elapsed)
	}
}

func TestCodexPlanDriftedHelp(t *testing.T) {
	bin, argsFile, _ := setupFakeCodex(t)
	c := &Codex{Path: bin}

	t.Run("missing sandbox fails safely", func(t *testing.T) {
		t.Setenv("CODEX_HELP_FIXTURE", testdataPath(t, "codex_exec_help_drifted.txt"))
		caps := c.Probe(context.Background())
		if !caps.Installed || !caps.HasFlag("--json") {
			t.Fatalf("probe caps = %+v", caps)
		}
		if caps.HasFlag("--sandbox") || caps.HasFlag("-s") {
			t.Fatalf("drifted fixture unexpectedly advertises sandbox")
		}
		_ = os.Remove(argsFile)
		_, err := c.Plan(context.Background(), sampleRequest(makeIsolatedDir(t), nil))
		if err == nil {
			t.Fatal("expected safe failure without sandbox flag")
		}
		if !strings.Contains(err.Error(), "sandbox") || !strings.Contains(err.Error(), "read-only") {
			t.Errorf("error = %q", err)
		}
		if _, statErr := os.Stat(argsFile); statErr == nil {
			t.Errorf("codex should not have been executed when sandbox flag is missing")
		}
	})

	t.Run("missing json fails actionably", func(t *testing.T) {
		// Top-level codex help advertises no --json for exec.
		t.Setenv("CODEX_HELP_FIXTURE", testdataPath(t, "codex_help.txt"))
		_, err := c.Plan(context.Background(), sampleRequest(makeIsolatedDir(t), nil))
		if err == nil || !strings.Contains(err.Error(), "--json") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("optional flags omitted and short sandbox used", func(t *testing.T) {
		t.Setenv("CODEX_HELP_FIXTURE", testdataPath(t, "codex_exec_help_min.txt"))
		t.Setenv("CODEX_SCENARIO", "questions")
		_ = os.Remove(argsFile)
		isolated := makeIsolatedDir(t)
		req := sampleRequest(isolated, nil)
		resp, err := c.Plan(context.Background(), req)
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		if resp.Reply.Kind != "questions" {
			t.Errorf("Reply = %+v", resp.Reply)
		}
		want := []string{"exec", "--json", "-s", "read-only", "-C", isolated, "-"}
		got := readArgLines(t, argsFile)
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("args = %q, want %q", got, want)
		}
	})

	t.Run("model unsupported errors", func(t *testing.T) {
		t.Setenv("CODEX_HELP_FIXTURE", testdataPath(t, "codex_exec_help_min.txt"))
		// min fixture does advertise -m; construct a capabilities set without it.
		caps := Capabilities{Flags: map[string]bool{"--json": true, "--sandbox": true}}
		req := sampleRequest(makeIsolatedDir(t), nil)
		req.Model = "planner-model-a"
		if _, err := codexArgs(caps, req); err == nil || !strings.Contains(err.Error(), "model") {
			t.Errorf("codexArgs error = %v", err)
		}
	})
}

func TestCodexStreamNormalization(t *testing.T) {
	var collector eventCollector
	req := sampleRequest("", collector.add)
	stream := &codexStream{req: req}

	lines := []string{
		`{"type":"thread.started","thread_id":"thr_unit"}`,
		`{"type":"item.started","item":{"id":"m1","type":"mcp_tool_call","server":"docs","tool":"search","arguments":{"q":"x"},"status":"in_progress"}}`,
		`{"type":"item.completed","item":{"id":"m1","type":"mcp_tool_call","server":"docs","tool":"search","status":"failed"}}`,
		`{"type":"item.started","item":{"id":"c1","type":"command_execution","command":"false","status":"in_progress"}}`,
		`{"type":"item.completed","item":{"id":"c1","type":"command_execution","command":"false","exit_code":1,"status":"completed"}}`,
		`{"type":"item.completed","item":{"id":"e1","type":"error","message":"tool blew up"}}`,
		`{"type":"error","message":"top level oops"}`,
		`{"type":"item.completed","item":{"id":"a1","type":"agent_message","text":"{\"kind\":\"questions\",\"questions\":[\"Why?\"]}"}}`,
	}
	for _, line := range lines {
		stream.handleLine(line)
	}
	snap := stream.snapshot()
	if snap.threadID != "thr_unit" {
		t.Errorf("threadID = %q", snap.threadID)
	}
	if snap.finalText == "" {
		t.Errorf("finalText empty")
	}
	if snap.lastError != "top level oops" {
		t.Errorf("lastError = %q", snap.lastError)
	}
	events := collector.snapshot()
	var failedTools int
	var errorsSeen int
	for _, ev := range events {
		switch ev.Type {
		case event.ToolFailed:
			failedTools++
		case event.Error:
			errorsSeen++
			if ev.Status != "failed" {
				t.Errorf("error event status = %q", ev.Status)
			}
		}
	}
	if failedTools != 2 {
		t.Errorf("failed tool events = %d, want 2 (%+v)", failedTools, events)
	}
	if errorsSeen != 2 {
		t.Errorf("error events = %d, want 2", errorsSeen)
	}

	// Turn failure is exposed for the Plan error path.
	stream2 := &codexStream{req: req}
	stream2.handleLine(`{"type":"turn.failed","error":{"message":"rate limited"}}`)
	if got := stream2.snapshot().turnFailed; got != "rate limited" {
		t.Errorf("turnFailed = %q", got)
	}
	stream3 := &codexStream{req: req}
	stream3.handleLine(`{"type":"error","error":"plain failure"}`)
	if got := stream3.snapshot().lastError; got != "plain failure" {
		t.Errorf("lastError = %q, want plain failure", got)
	}
}

func TestCodexMultiAgentNotice(t *testing.T) {
	var events []event.Event
	stream := &codexStream{req: Request{OnEvent: func(e event.Event) {
		events = append(events, e)
	}}}
	const notice = "`[features].multi_agent` is deprecated. It still controls the V1 fallback."
	stream.handleLine(`{"type":"item.started","item":{"type":"error","message":"` + notice + `"}}`)
	stream.handleLine(`{"type":"item.completed","item":{"type":"error","message":"` + notice + `"}}`)
	stream.handleLine(`{"type":"error","message":"` + notice + `"}`)
	if len(events) != 1 || events[0].Type != event.Info || stream.snapshot().lastError != "" {
		t.Fatalf("unexpected deprecation handling: %+v", events)
	}
	stream.handleLine(`{"type":"error","message":"connection failed"}`)
	stream.handleLine(`{"type":"turn.failed","message":"` + notice + `"}`)
	if len(events) != 3 || events[1].Type != event.Error || events[2].Type != event.Error ||
		stream.snapshot().lastError != "connection failed" || stream.snapshot().turnFailed != notice {
		t.Fatalf("lost failure: %+v", events)
	}
}
