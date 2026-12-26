package planner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
)

const fakeClaudeScript = `#!/bin/sh
case "$1" in
  --version)
    printf '%s\n' '2.1.334 (Claude Code)'
    exit 0
    ;;
  --help)
    cat "${CLAUDE_HELP_FIXTURE:-testdata/claude_help.txt}"
    exit 0
    ;;
  auth)
    if [ "$2" = "status" ]; then
      if [ -n "$CLAUDE_AUTH_TEXT" ]; then
        cat "$CLAUDE_AUTH_TEXT"
      else
        printf '%s\n' '{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty","email":"person@example.com","projectsDirectory":"/tmp/example-home/.claude/projects","apiKeySource":"/login managed key"}'
      fi
      exit "${CLAUDE_AUTH_EXIT:-0}"
    fi
    ;;
  -p|--print)
    if [ -n "$CLAUDE_ARGS_FILE" ]; then
      printf '%s\n' "$@" > "$CLAUDE_ARGS_FILE"
    fi
    if [ -n "$CLAUDE_PROMPT_FILE" ]; then
      cat > "$CLAUDE_PROMPT_FILE"
    else
      cat > /dev/null
    fi
    FORMAT=text
    prev=""
    for a in "$@"; do
      if [ "$prev" = "--output-format" ]; then
        FORMAT="$a"
      fi
      prev="$a"
    done
    scenario="${CLAUDE_SCENARIO:-questions}"
    case "$scenario" in
      error)
        printf '\033[31mclaude boom\033[0m on stderr\n' >&2
        exit 4
        ;;
      cancel)
        printf '%s\n' '{"type":"system","subtype":"init","session_id":"sess_cancel"}'
        sleep 30
        exit 0
        ;;
    esac
    if [ "$FORMAT" = "json" ]; then
      if [ "$scenario" = "brief" ]; then
        printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"kind\":\"brief\",\"brief\":{\"title\":\"JSON fallback brief\",\"objective\":\"Use single JSON output.\",\"steps\":[\"Step one\"],\"acceptance_criteria\":[\"Parsed\"],\"commit_policy\":\"Do not commit. Leave changes in the working tree for review.\"}}","session_id":"sess_json_1","num_turns":1,"total_cost_usd":0.02,"usage":{"input_tokens":80,"output_tokens":15,"cache_read_input_tokens":5,"cache_creation_input_tokens":2}}'
      elif [ "$scenario" = "malformed" ]; then
        printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"not json at all","session_id":"sess_json_bad"}'
      elif [ "$scenario" = "result-error" ]; then
        printf '%s\n' '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"result failed hard","session_id":"sess_json_err","usage":{"input_tokens":3,"output_tokens":1}}'
      else
        printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"kind\":\"questions\",\"questions\":[\"JSON question?\"]}","session_id":"sess_json_q","total_cost_usd":0.01}'
      fi
      exit 0
    fi
    if [ "$FORMAT" = "text" ]; then
      if [ "$scenario" = "brief" ]; then
        printf '%s\n' '{"kind":"brief","brief":{"title":"Text fallback brief","objective":"Use text output.","steps":["Step one"],"acceptance_criteria":["Parsed"],"commit_policy":"Do not commit. Leave changes in the working tree for review."}}'
      else
        printf '%s\n' '{"kind":"questions","questions":["Text question?"]}'
      fi
      exit 0
    fi
    if [ "$scenario" = "malformed" ]; then
      printf '%s\n' '{"type":"system","subtype":"init","session_id":"sess_bad"}'
      printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"not json at all","session_id":"sess_bad"}'
      exit 0
    fi
    if [ "$scenario" = "result-error" ]; then
      printf '%s\n' '{"type":"system","subtype":"init","session_id":"sess_err"}'
      printf '%s\n' '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"result failed hard","session_id":"sess_err","usage":{"input_tokens":3,"output_tokens":1}}'
      exit 0
    fi
    if [ "$scenario" = "brief" ]; then
      printf '%s\n' '{"type":"system","subtype":"init","session_id":"sess_fake_2","model":"planner-model-synthetic","tools":["Read","Glob","Grep"]}'
      printf '%s\n' '{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_2","name":"Read","input":{"file_path":"main.go"}}]},"session_id":"sess_fake_2"}'
      printf '%s\n' '{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_2","content":"package main","is_error":false}]},"session_id":"sess_fake_2"}'
      printf '%s\n' '{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_3","name":"Grep","input":{"pattern":"TODO"}}]},"session_id":"sess_fake_2"}'
      printf '%s\n' '{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_3","content":[{"type":"text","text":"no matches"}],"is_error":true}]},"session_id":"sess_fake_2"}'
      printf '%s\n' '{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"{\"kind\":\"brief\",\"brief\":{\"title\":\"Claude brief\",\"objective\":\"Implement the change.\",\"scope\":[\"internal/planner\"],\"constraints\":[\"Read-only\"],\"steps\":[\"Read files\",\"Write brief\"],\"acceptance_criteria\":[\"Tests pass\"],\"tests\":[\"go test ./internal/planner\"],\"commit_policy\":\"Do not commit. Leave changes in the working tree for review.\"}}"}]},"session_id":"sess_fake_2"}'
      printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"kind\":\"brief\",\"brief\":{\"title\":\"Claude brief\",\"objective\":\"Implement the change.\",\"scope\":[\"internal/planner\"],\"constraints\":[\"Read-only\"],\"steps\":[\"Read files\",\"Write brief\"],\"acceptance_criteria\":[\"Tests pass\"],\"tests\":[\"go test ./internal/planner\"],\"commit_policy\":\"Do not commit. Leave changes in the working tree for review.\"}}","session_id":"sess_fake_2","num_turns":2,"total_cost_usd":0.0345,"usage":{"input_tokens":220,"output_tokens":45,"cache_read_input_tokens":15,"cache_creation_input_tokens":8}}'
      exit 0
    fi
    printf '%s\n' '{"type":"system","subtype":"init","session_id":"sess_fake_1","model":"planner-model-synthetic","tools":["Read","Glob","Grep"]}'
    printf '%s\n' '{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"main.go"}}]},"session_id":"sess_fake_1"}'
    printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"partial"}}}'
    printf '%s\n' '{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":[{"type":"text","text":"package main"}],"is_error":false}]},"session_id":"sess_fake_1"}'
    printf '%s\n' '{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"{\"kind\":\"questions\",\"questions\":[\"Which package should change?\"]}"}]},"session_id":"sess_fake_1"}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"kind\":\"questions\",\"questions\":[\"Which package should change?\"]}","session_id":"sess_fake_1","num_turns":1,"total_cost_usd":0.0123,"usage":{"input_tokens":100,"output_tokens":20,"cache_read_input_tokens":10,"cache_creation_input_tokens":5}}'
    exit 0
    ;;
esac
exit 0
`

func setupFakeClaude(t *testing.T) (bin, argsFile, promptFile string) {
	t.Helper()
	dir := t.TempDir()
	bin = filepath.Join(dir, "claude")
	writeExecutable(t, bin, fakeClaudeScript)
	argsFile = filepath.Join(dir, "args.txt")
	promptFile = filepath.Join(dir, "prompt.txt")
	t.Setenv("CLAUDE_HELP_FIXTURE", testdataPath(t, "claude_help.txt"))
	t.Setenv("CLAUDE_ARGS_FILE", argsFile)
	t.Setenv("CLAUDE_PROMPT_FILE", promptFile)
	t.Setenv("CLAUDE_SCENARIO", "questions")
	t.Setenv("CLAUDE_AUTH_TEXT", "")
	t.Setenv("CLAUDE_AUTH_EXIT", "0")
	return bin, argsFile, promptFile
}

func TestClaudeProbe(t *testing.T) {
	bin, _, _ := setupFakeClaude(t)
	c := &Claude{Path: bin}
	caps := c.Probe(context.Background())
	if !caps.Installed {
		t.Fatalf("Installed = false, Err = %q", caps.Err)
	}
	if caps.Name != "claude" {
		t.Errorf("Name = %q", caps.Name)
	}
	if caps.Version != "2.1.334" {
		t.Errorf("Version = %q, want 2.1.334", caps.Version)
	}
	if caps.Path != bin {
		t.Errorf("Path = %q, want %q", caps.Path, bin)
	}
	if !caps.AuthOK {
		t.Errorf("AuthOK = false, AuthStatus = %q", caps.AuthStatus)
	}
	if caps.AuthStatus != "logged in (api_key)" {
		t.Errorf("AuthStatus = %q", caps.AuthStatus)
	}
	for _, leaked := range []string{"/home", "secret", "person@example.com", "/login"} {
		if strings.Contains(caps.AuthStatus, leaked) {
			t.Errorf("AuthStatus %q leaks %q", caps.AuthStatus, leaked)
		}
	}
	for _, flag := range []string{"-p", "--print", "--output-format", "--verbose", "--permission-mode", "--tools", "--allowedTools", "--allowed-tools", "--no-session-persistence", "--model", "--resume", "-r"} {
		if !caps.HasFlag(flag) {
			t.Errorf("expected flag %s to be detected", flag)
		}
	}
	if caps.LoginHint != "claude auth login" {
		t.Errorf("LoginHint = %q", caps.LoginHint)
	}
	if !strings.Contains(caps.Setup, "https://docs.claude.com/en/docs/claude-code/overview") {
		t.Errorf("Setup missing docs URL: %q", caps.Setup)
	}
	if caps.Err != "" {
		t.Errorf("Err = %q, want empty", caps.Err)
	}

	loginPath, args, ok := c.LoginCommand()
	if !ok || loginPath != bin || strings.Join(args, " ") != "auth login" {
		t.Errorf("LoginCommand = (%q, %v, %v)", loginPath, args, ok)
	}
}

func TestClaudeProbeAuthVariants(t *testing.T) {
	bin, _, _ := setupFakeClaude(t)
	c := &Claude{Path: bin}
	dir := t.TempDir()

	cases := []struct {
		name     string
		content  string
		exit     string
		wantOK   bool
		wantStat string
	}{
		{
			name:     "json logged out",
			content:  `{"loggedIn":false,"authMethod":"none","projectsDirectory":"/tmp/private"}` + "\n",
			exit:     "0",
			wantOK:   false,
			wantStat: "not logged in",
		},
		{
			name:     "json oauth",
			content:  `{"loggedIn":true,"authMethod":"oauth_token","apiProvider":"firstParty","email":"x@example.com"}` + "\n",
			exit:     "0",
			wantOK:   true,
			wantStat: "logged in (oauth_token)",
		},
		{
			name:     "json provider fallback",
			content:  `{"loggedIn":true,"apiProvider":"bedrock"}` + "\n",
			exit:     "0",
			wantOK:   true,
			wantStat: "logged in (bedrock)",
		},
		{
			name:     "plain not logged in nonzero",
			content:  "Not logged in\n",
			exit:     "1",
			wantOK:   false,
			wantStat: "not logged in",
		},
		{
			name:     "plain logged in",
			content:  "Logged in as someone\n",
			exit:     "0",
			wantOK:   true,
			wantStat: "logged in",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".txt")
			if err := os.WriteFile(f, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CLAUDE_AUTH_TEXT", f)
			t.Setenv("CLAUDE_AUTH_EXIT", tc.exit)
			caps := c.Probe(context.Background())
			if caps.AuthOK != tc.wantOK || caps.AuthStatus != tc.wantStat {
				t.Errorf("AuthOK=%v AuthStatus=%q, want %v %q", caps.AuthOK, caps.AuthStatus, tc.wantOK, tc.wantStat)
			}
			for _, leaked := range []string{"/tmp/private", "x@example.com"} {
				if strings.Contains(caps.AuthStatus, leaked) {
					t.Errorf("AuthStatus %q leaks %q", caps.AuthStatus, leaked)
				}
			}
		})
	}
}

func TestClaudeProbeMissingExecutable(t *testing.T) {
	c := &Claude{Path: filepath.Join(t.TempDir(), "does-not-exist")}
	caps := c.Probe(context.Background())
	if caps.Installed {
		t.Fatalf("Installed = true for missing executable")
	}
	if caps.Err == "" || !strings.Contains(caps.Err, "not found") {
		t.Errorf("Err = %q, want not found", caps.Err)
	}
	if !strings.Contains(caps.Setup, "https://docs.claude.com/en/docs/claude-code/overview") {
		t.Errorf("Setup = %q", caps.Setup)
	}
	if caps.AuthOK {
		t.Errorf("AuthOK = true for missing executable")
	}
	if _, _, ok := c.LoginCommand(); ok {
		t.Errorf("LoginCommand ok = true for missing executable")
	}
	_, err := c.Plan(context.Background(), sampleRequest(makeIsolatedDir(t), nil))
	if err == nil || !strings.Contains(err.Error(), "claude") {
		t.Errorf("Plan error = %v, want actionable claude error", err)
	}
}

func TestClaudePlanQuestionsThenBrief(t *testing.T) {
	bin, argsFile, promptFile := setupFakeClaude(t)
	c := &Claude{Path: bin}
	isolated := makeIsolatedDir(t)

	var collector eventCollector
	req := sampleRequest(isolated, collector.add)

	t.Setenv("CLAUDE_SCENARIO", "questions")
	resp, err := c.Plan(context.Background(), req)
	if err != nil {
		t.Fatalf("Plan questions: %v", err)
	}
	if resp.Reply.Kind != "questions" || len(resp.Reply.Questions) != 1 || resp.Reply.Questions[0] != "Which package should change?" {
		t.Fatalf("Reply = %+v", resp.Reply)
	}
	if resp.SessionID != "sess_fake_1" {
		t.Errorf("SessionID = %q", resp.SessionID)
	}
	if resp.Usage == nil {
		t.Fatal("Usage = nil")
	}
	if resp.Usage.InputTokens == nil || *resp.Usage.InputTokens != 100 {
		t.Errorf("InputTokens = %v", resp.Usage.InputTokens)
	}
	if resp.Usage.OutputTokens == nil || *resp.Usage.OutputTokens != 20 {
		t.Errorf("OutputTokens = %v", resp.Usage.OutputTokens)
	}
	if resp.Usage.CacheReadTokens == nil || *resp.Usage.CacheReadTokens != 10 {
		t.Errorf("CacheReadTokens = %v", resp.Usage.CacheReadTokens)
	}
	if resp.Usage.CacheWriteTokens == nil || *resp.Usage.CacheWriteTokens != 5 {
		t.Errorf("CacheWriteTokens = %v", resp.Usage.CacheWriteTokens)
	}
	if resp.Usage.CostUSD == nil || *resp.Usage.CostUSD != 0.0123 {
		t.Errorf("CostUSD = %v", resp.Usage.CostUSD)
	}
	if resp.Usage.ReasoningTokens != nil || resp.Usage.TotalTokens != nil {
		t.Errorf("unexpected unsupplied usage: %+v", resp.Usage)
	}
	if resp.Usage.Source != "reported by claude" {
		t.Errorf("Usage.Source = %q", resp.Usage.Source)
	}
	if resp.Duration <= 0 {
		t.Errorf("Duration = %v", resp.Duration)
	}
	if resp.EventsSeen < 5 {
		t.Errorf("EventsSeen = %d, want >= 5", resp.EventsSeen)
	}

	wantArgs := []string{"-p", "--output-format", "stream-json", "--verbose", "--restricted", "--permission-mode", "plan", "--tools", "Read,Glob,Grep", "--permission-prompts", "none", "--no-session-persistence"}
	gotArgs := readArgLines(t, argsFile)
	if strings.Join(gotArgs, "\n") != strings.Join(wantArgs, "\n") {
		t.Errorf("args =\n%q\nwant\n%q", gotArgs, wantArgs)
	}
	if gotPrompt := readFileString(t, promptFile); gotPrompt != BuildPrompt(req) {
		t.Errorf("stdin prompt mismatch:\ngot:\n%s\nwant:\n%s", gotPrompt, BuildPrompt(req))
	}

	events := collector.snapshot()
	var sawStart, sawDone bool
	for _, ev := range events {
		if ev.Source != "planner" || ev.AgentID != "planner:claude" {
			t.Errorf("event source/agent = %q/%q", ev.Source, ev.AgentID)
		}
		if ev.Data == nil || ev.Data["role"] != "planner" {
			t.Errorf("event role data = %+v", ev.Data)
		}
		switch ev.Type {
		case event.ToolStarted:
			sawStart = true
			if ev.Name != "Read" {
				t.Errorf("tool_started Name = %q", ev.Name)
			}
		case event.ToolCompleted:
			sawDone = true
			if ev.Name != "Read" || ev.Status != "completed" {
				t.Errorf("tool_completed = %+v", ev)
			}
		}
	}
	if !sawStart || !sawDone {
		t.Errorf("missing tool events: start=%v done=%v (%+v)", sawStart, sawDone, events)
	}

	// Revision turn with model override.
	previous := &brief.Brief{
		Title:        "Old Claude brief",
		Objective:    "Old objective",
		Steps:        []string{"Step one"},
		CommitPolicy: "Do not commit. Leave changes in the working tree for review.",
	}
	req.Revision = true
	req.PreviousBrief = previous
	req.Model = "planner-model-b"
	req.Transcript = append(req.Transcript,
		Turn{Role: "planner", Text: "Which package should change?"},
		Turn{Role: "user", Text: "internal/planner only."},
	)
	collector = eventCollector{}

	t.Setenv("CLAUDE_SCENARIO", "brief")
	resp, err = c.Plan(context.Background(), req)
	if err != nil {
		t.Fatalf("Plan brief: %v", err)
	}
	if resp.Reply.Kind != "brief" || resp.Reply.Brief == nil {
		t.Fatalf("Reply = %+v", resp.Reply)
	}
	if resp.Reply.Brief.Title != "Claude brief" || resp.Reply.Brief.Objective != "Implement the change." {
		t.Errorf("Brief = %+v", resp.Reply.Brief)
	}
	if resp.Reply.Brief.CommitPolicy != "Do not commit. Leave changes in the working tree for review." {
		t.Errorf("CommitPolicy = %q", resp.Reply.Brief.CommitPolicy)
	}
	if resp.SessionID != "sess_fake_2" {
		t.Errorf("SessionID = %q", resp.SessionID)
	}
	if resp.Usage == nil || resp.Usage.CostUSD == nil || *resp.Usage.CostUSD != 0.0345 {
		t.Errorf("Usage = %+v", resp.Usage)
	}

	wantArgs = []string{"-p", "--output-format", "stream-json", "--verbose", "--restricted", "--permission-mode", "plan", "--tools", "Read,Glob,Grep", "--permission-prompts", "none", "--no-session-persistence", "--model", "planner-model-b"}
	gotArgs = readArgLines(t, argsFile)
	if strings.Join(gotArgs, "\n") != strings.Join(wantArgs, "\n") {
		t.Errorf("args =\n%q\nwant\n%q", gotArgs, wantArgs)
	}
	gotPrompt := readFileString(t, promptFile)
	if gotPrompt != BuildPrompt(req) {
		t.Errorf("stdin prompt mismatch on revision")
	}
	for _, want := range []string{"Previous brief JSON", "Old Claude brief", "internal/planner only.", "Which package should change?"} {
		if !strings.Contains(gotPrompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}

	events = collector.snapshot()
	var sawFailed bool
	for _, ev := range events {
		if ev.Type == event.ToolFailed {
			sawFailed = true
			if ev.Name != "Grep" || ev.Status != "failed" || !strings.Contains(ev.Text, "no matches") {
				t.Errorf("tool_failed = %+v", ev)
			}
		}
	}
	if !sawFailed {
		t.Errorf("expected ToolFailed for Grep, got %+v", events)
	}
}

func TestClaudeOutputFallbacks(t *testing.T) {
	t.Run("json fallback without verbose", func(t *testing.T) {
		bin, argsFile, _ := setupFakeClaude(t)
		c := &Claude{Path: bin}
		t.Setenv("CLAUDE_HELP_FIXTURE", testdataPath(t, "claude_help_no_verbose.txt"))
		t.Setenv("CLAUDE_SCENARIO", "brief")
		isolated := makeIsolatedDir(t)
		resp, err := c.Plan(context.Background(), sampleRequest(isolated, nil))
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		if resp.Reply.Kind != "brief" || resp.Reply.Brief == nil || resp.Reply.Brief.Title != "JSON fallback brief" {
			t.Fatalf("Reply = %+v", resp.Reply)
		}
		if resp.SessionID != "sess_json_1" {
			t.Errorf("SessionID = %q", resp.SessionID)
		}
		if resp.Usage == nil || resp.Usage.CostUSD == nil || *resp.Usage.CostUSD != 0.02 {
			t.Errorf("Usage = %+v", resp.Usage)
		}
		want := []string{"-p", "--output-format", "json", "--permission-mode", "plan", "--tools", "Read,Glob,Grep", "--no-session-persistence"}
		got := readArgLines(t, argsFile)
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("args = %q, want %q", got, want)
		}
	})

	t.Run("text fallback without output format", func(t *testing.T) {
		bin, argsFile, _ := setupFakeClaude(t)
		c := &Claude{Path: bin}
		t.Setenv("CLAUDE_HELP_FIXTURE", testdataPath(t, "claude_help_textonly.txt"))
		t.Setenv("CLAUDE_SCENARIO", "brief")
		isolated := makeIsolatedDir(t)
		resp, err := c.Plan(context.Background(), sampleRequest(isolated, nil))
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		if resp.Reply.Kind != "brief" || resp.Reply.Brief == nil || resp.Reply.Brief.Title != "Text fallback brief" {
			t.Fatalf("Reply = %+v", resp.Reply)
		}
		if resp.Usage != nil {
			t.Errorf("Usage = %+v, want nil for text output", resp.Usage)
		}
		want := []string{"-p", "--permission-mode", "plan", "--tools", "Read,Glob,Grep"}
		got := readArgLines(t, argsFile)
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("args = %q, want %q", got, want)
		}
	})
}

func TestClaudePlanDriftedHelp(t *testing.T) {
	t.Run("drifted help without --tools fails safely", func(t *testing.T) {
		bin, argsFile, _ := setupFakeClaude(t)
		c := &Claude{Path: bin}
		t.Setenv("CLAUDE_HELP_FIXTURE", testdataPath(t, "claude_help_drifted.txt"))
		t.Setenv("CLAUDE_SCENARIO", "questions")
		caps := c.Probe(context.Background())
		if caps.HasFlag("--permission-mode") || caps.HasFlag("--tools") {
			t.Fatalf("drifted fixture unexpectedly advertises permission-mode/tools: %+v", caps.Flags)
		}
		if !caps.HasFlag("--allowedTools") || !caps.HasFlag("--allowed-tools") {
			t.Fatalf("drifted fixture missing allowedTools aliases: %+v", caps.Flags)
		}
		_ = os.Remove(argsFile)
		_, err := c.Plan(context.Background(), sampleRequest(makeIsolatedDir(t), nil))
		if err == nil {
			t.Fatal("expected safe failure without --tools")
		}
		if !strings.Contains(err.Error(), "--tools") || !strings.Contains(err.Error(), "read-only") {
			t.Errorf("error = %q", err)
		}
		if _, statErr := os.Stat(argsFile); statErr == nil {
			t.Errorf("claude should not have been executed when --tools is unavailable")
		}
	})

	t.Run("fails safely without any restriction flag", func(t *testing.T) {
		bin, argsFile, _ := setupFakeClaude(t)
		c := &Claude{Path: bin}
		t.Setenv("CLAUDE_HELP_FIXTURE", testdataPath(t, "claude_help_norestrict.txt"))
		_ = os.Remove(argsFile)
		_, err := c.Plan(context.Background(), sampleRequest(makeIsolatedDir(t), nil))
		if err == nil {
			t.Fatal("expected safe failure without read-only restriction flags")
		}
		if !strings.Contains(err.Error(), "--tools") || !strings.Contains(err.Error(), "read-only") {
			t.Errorf("error = %q", err)
		}
		if _, statErr := os.Stat(argsFile); statErr == nil {
			t.Errorf("claude should not have been executed when restrictions are unavailable")
		}
	})
}

func TestClaudeArgsVariants(t *testing.T) {
	req := Request{IsolatedDir: "/tmp/isolated"}
	cases := []struct {
		name     string
		flags    map[string]bool
		model    string
		wantArgs []string
		wantMode string
		wantErr  string
	}{
		{
			name:     "tools with permission mode and hardening",
			flags:    map[string]bool{"-p": true, "--tools": true, "--permission-mode": true, "--restricted": true, "--permission-prompts": true},
			wantArgs: []string{"-p", "--restricted", "--permission-mode", "plan", "--tools", "Read,Glob,Grep", "--permission-prompts", "none"},
			wantMode: claudeOutputText,
		},
		{
			name:     "tools without permission-mode",
			flags:    map[string]bool{"-p": true, "--tools": true},
			wantArgs: []string{"-p", "--tools", "Read,Glob,Grep"},
			wantMode: claudeOutputText,
		},
		{
			name:     "output-format without verbose uses json",
			flags:    map[string]bool{"-p": true, "--output-format": true, "--permission-mode": true, "--tools": true},
			wantArgs: []string{"-p", "--output-format", "json", "--permission-mode", "plan", "--tools", "Read,Glob,Grep"},
			wantMode: claudeOutputJSON,
		},
		{
			name:     "model supported",
			flags:    map[string]bool{"-p": true, "--permission-mode": true, "--tools": true, "--model": true},
			model:    "planner-model-b",
			wantArgs: []string{"-p", "--permission-mode", "plan", "--tools", "Read,Glob,Grep", "--model", "planner-model-b"},
			wantMode: claudeOutputText,
		},
		{
			name:    "model unsupported",
			flags:   map[string]bool{"-p": true, "--permission-mode": true, "--tools": true},
			model:   "planner-model-b",
			wantErr: "--model",
		},
		{
			name:    "allowedTools alias alone is insufficient",
			flags:   map[string]bool{"-p": true, "--allowedTools": true, "--allowed-tools": true},
			wantErr: "--tools",
		},
		{
			name:    "no print flag",
			flags:   map[string]bool{"--permission-mode": true, "--tools": true},
			wantErr: "--print",
		},
		{
			name:    "no restriction flags",
			flags:   map[string]bool{"-p": true},
			wantErr: "--tools",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			caps := Capabilities{Flags: tc.flags}
			r := req
			r.Model = tc.model
			args, mode, err := claudeArgs(caps, r)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("claudeArgs: %v", err)
			}
			if strings.Join(args, "\n") != strings.Join(tc.wantArgs, "\n") {
				t.Errorf("args = %q, want %q", args, tc.wantArgs)
			}
			if mode != tc.wantMode {
				t.Errorf("mode = %q, want %q", mode, tc.wantMode)
			}
		})
	}
}

func TestClaudePlanErrors(t *testing.T) {
	bin, argsFile, promptFile := setupFakeClaude(t)
	c := &Claude{Path: bin}

	t.Run("non-zero exit sanitizes stderr", func(t *testing.T) {
		t.Setenv("CLAUDE_SCENARIO", "error")
		_, err := c.Plan(context.Background(), sampleRequest(makeIsolatedDir(t), nil))
		if err == nil {
			t.Fatal("expected error")
		}
		msg := err.Error()
		if !strings.Contains(msg, "exit code 4") || !strings.Contains(msg, "claude boom on stderr") {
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
		t.Setenv("CLAUDE_SCENARIO", "malformed")
		resp, err := c.Plan(context.Background(), sampleRequest(makeIsolatedDir(t), nil))
		if err == nil || !strings.Contains(err.Error(), "parse planner reply") {
			t.Fatalf("error = %v", err)
		}
		if resp.Raw != "not json at all" {
			t.Errorf("Raw = %q", resp.Raw)
		}
		if resp.SessionID != "sess_bad" {
			t.Errorf("SessionID = %q", resp.SessionID)
		}
	})

	t.Run("error result", func(t *testing.T) {
		t.Setenv("CLAUDE_SCENARIO", "result-error")
		resp, err := c.Plan(context.Background(), sampleRequest(makeIsolatedDir(t), nil))
		if err == nil || !strings.Contains(err.Error(), "result failed hard") {
			t.Fatalf("error = %v", err)
		}
		if resp.Usage == nil || resp.Usage.InputTokens == nil || *resp.Usage.InputTokens != 3 {
			t.Errorf("Usage = %+v", resp.Usage)
		}
	})
}

func TestClaudePlanCancellation(t *testing.T) {
	bin, _, _ := setupFakeClaude(t)
	c := &Claude{Path: bin}
	t.Setenv("CLAUDE_SCENARIO", "cancel")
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

func TestClaudeStreamNormalization(t *testing.T) {
	var collector eventCollector
	req := sampleRequest("", collector.add)
	stream := &claudeStream{req: req, mode: claudeOutputStreamJSON, toolNames: make(map[string]string)}

	lines := []string{
		`{"type":"system","subtype":"init","session_id":"sess_unit","model":"planner-model-synthetic"}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu1","name":"Glob","input":{"pattern":"*.go"}}]}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"no files","is_error":true}]},"parent_tool_use_id":"tu_parent"}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"fallback assistant text"}]}}`,
		`{"type":"error","error":{"type":"api_error","message":"temporary hiccup"}}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"","session_id":"sess_unit","total_cost_usd":0.5,"usage":{"output_tokens":9}}`,
		`{"type":"future.event"}`,
	}
	for _, line := range lines {
		stream.handleLine(line)
	}
	snap := stream.snapshot()
	if snap.sessionID != "sess_unit" {
		t.Errorf("sessionID = %q", snap.sessionID)
	}
	if snap.finalText != "fallback assistant text" {
		t.Errorf("finalText = %q", snap.finalText)
	}
	if snap.lastError != "temporary hiccup" {
		t.Errorf("lastError = %q", snap.lastError)
	}
	if snap.resultError != "" {
		t.Errorf("resultError = %q", snap.resultError)
	}
	if snap.usage == nil || snap.usage.CostUSD == nil || *snap.usage.CostUSD != 0.5 {
		t.Errorf("usage = %+v", snap.usage)
	}
	if snap.usage.InputTokens != nil {
		t.Errorf("InputTokens = %v, want nil (unsupplied)", snap.usage.InputTokens)
	}
	if snap.usage.OutputTokens == nil || *snap.usage.OutputTokens != 9 {
		t.Errorf("OutputTokens = %v", snap.usage.OutputTokens)
	}
	if snap.usage.Source != "reported by claude" {
		t.Errorf("Usage.Source = %q", snap.usage.Source)
	}

	events := collector.snapshot()
	var started, failed, errored bool
	for _, ev := range events {
		switch ev.Type {
		case event.ToolStarted:
			started = true
			if ev.Name != "Glob" {
				t.Errorf("tool_started = %+v", ev)
			}
		case event.ToolFailed:
			failed = true
			if ev.Name != "Glob" || ev.ParentID != "tu_parent" || ev.Text != "no files" {
				t.Errorf("tool_failed = %+v", ev)
			}
		case event.Error:
			errored = true
			if !strings.Contains(ev.Text, "temporary hiccup") {
				t.Errorf("error event = %+v", ev)
			}
		}
	}
	if !started || !failed || !errored {
		t.Errorf("missing events: started=%v failed=%v errored=%v (%+v)", started, failed, errored, events)
	}

	// A result with is_error and no text falls back to the error field text.
	stream2 := &claudeStream{req: req, mode: claudeOutputStreamJSON, toolNames: make(map[string]string)}
	stream2.handleLine(`{"type":"result","subtype":"error_during_execution","is_error":true,"error":{"message":"quota exceeded"},"session_id":"sess_err"}`)
	snap2 := stream2.snapshot()
	if snap2.resultError != "quota exceeded" {
		t.Errorf("resultError = %q, want quota exceeded", snap2.resultError)
	}

	// A top-level error with a plain message string is captured.
	stream3 := &claudeStream{req: req, mode: claudeOutputStreamJSON, toolNames: make(map[string]string)}
	stream3.handleLine(`{"type":"error","message":"plain claude failure"}`)
	if got := stream3.snapshot().lastError; got != "plain claude failure" {
		t.Errorf("lastError = %q", got)
	}
}
