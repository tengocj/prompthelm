package executor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/state"
)

func TestParseModelIDAndModels(t *testing.T) {
	p, n, v := ParseModelID("provider-b/team/model-b#high")
	if p != "provider-b" || n != "team/model-b" || v != "high" {
		t.Fatalf("parse: %q %q %q", p, n, v)
	}
	p, n, v = ParseModelID("simple/model")
	if p != "simple" || n != "model" || v != "" {
		t.Fatalf("parse simple: %q %q %q", p, n, v)
	}
	stdout := "\x1b[32mprovider-a/model-a\x1b[0m\n# comment\n\nbad line without slash\nhas space/x\ndup/x\nprovider-a/model-a\na/b/c#d\n"
	models := ParseModels(stdout)
	if len(models) != 3 {
		t.Fatalf("models=%+v", models)
	}
	if models[0].ID != "provider-a/model-a" || models[0].Provider != "provider-a" {
		t.Fatalf("first=%+v", models[0])
	}
	if models[2].ID != "a/b/c#d" || models[2].Name != "b/c" || models[2].Variant != "d" {
		t.Fatalf("multi slash=%+v", models[2])
	}
}

func TestParseAgentsTolerant(t *testing.T) {
	data := []byte("INFO loading agents\n[{\"id\":\"build\",\"name\":\"Build\",\"description\":\"d\",\"mode\":\"primary\"},{\"id\":\"build\",\"name\":\"dup\"},{\"id\":\"\",\"name\":\"empty\"},{\"id\":\"review\",\"hidden\":true}]\n")
	agents, err := ParseAgents(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 2 || agents[0].ID != "build" || agents[1].ID != "review" || agents[1].Name != "review" {
		t.Fatalf("agents=%+v", agents)
	}
	if _, err := ParseAgents([]byte("no array")); err == nil {
		t.Fatal("expected error")
	}
}

func TestBuildRunArgsFailClosed(t *testing.T) {
	all := map[string]bool{"--format": true, "--model": true, "-m": true, "--agent": true, "--session": true, "-s": true, "--auto": true}
	req := RunRequest{Prompt: "line one\nline two", Model: "p/m/with/slash#v", Agent: "build", SessionID: "sess-1", Permissions: "standard"}
	args, err := BuildRunArgs(req, all)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, "|")
	if !strings.Contains(joined, "run|--format|json") || !strings.Contains(joined, "--model|p/m/with/slash#v") || !strings.Contains(joined, "--agent|build") || !strings.Contains(joined, "--session|sess-1") {
		t.Fatalf("args=%v", args)
	}
	if strings.Contains(joined, "--auto") {
		t.Fatalf("standard must not pass --auto: %v", args)
	}
	if args[len(args)-1] != req.Prompt || args[len(args)-2] != "--" {
		t.Fatalf("prompt must be one final argument after --: %q", args)
	}
	req.Permissions = "auto"
	args, err = BuildRunArgs(req, all)
	if err != nil || args[len(args)-3] != "--auto" || args[len(args)-2] != "--" {
		t.Fatalf("auto args=%v err=%v", args, err)
	}
	// Leading-dash option values and prompts are unambiguous.
	req = RunRequest{Prompt: "--auto do it", Model: "-bad", Agent: "build", Permissions: "auto"}
	if _, err := BuildRunArgs(req, all); err == nil {
		t.Fatal("leading-dash model must fail closed")
	}
	req.Model, req.SessionID = "p/m", "-bad"
	if _, err := BuildRunArgs(req, all); err == nil {
		t.Fatal("leading-dash session must fail closed")
	}
	req.SessionID = "sess-1"
	req.Prompt = "--auto do it"
	args, err = BuildRunArgs(req, all)
	if err != nil || args[len(args)-1] != req.Prompt || args[len(args)-2] != "--" {
		t.Fatalf("dash prompt args=%v err=%v", args, err)
	}
	if _, err := BuildRunArgs(req, map[string]bool{"--format": true, "--model": true, "--agent": true, "--session": true}); err == nil {
		t.Fatal("auto without --auto must fail closed")
	}
	if _, err := BuildRunArgs(req, map[string]bool{}); err == nil {
		t.Fatal("missing --format must fail closed")
	}
	if _, err := BuildRunArgs(RunRequest{Prompt: ""}, all); err == nil {
		t.Fatal("empty prompt must fail")
	}
	if _, err := BuildRunArgs(RunRequest{Prompt: "x", Model: "m"}, map[string]bool{"--format": true}); err == nil {
		t.Fatal("model without --model must fail closed")
	}
}

func writeFakeOpenCode(t *testing.T, body string) (dir, path string) {
	t.Helper()
	dir = t.TempDir()
	path = filepath.Join(dir, "opencode")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, path
}

func fakeCapabilities() map[string]bool {
	return map[string]bool{"--format": true, "--model": true, "-m": true, "--agent": true, "--session": true, "-s": true, "--auto": true}
}

func TestProbeAndDiscovery(t *testing.T) {
	dir, _ := writeFakeOpenCode(t, `
if [ "$1" = "--version" ]; then echo "fake-opencode 9.9"; exit 0; fi
if [ "$1" = "run" ] && [ "$2" = "--help" ]; then
  echo "Usage: opencode run [options]"
  echo "  --format <fmt>   output format"
  echo "  --model, -m      model"
  echo "  --agent          agent"
  echo "  --session, -s    session"
  echo "  --auto           auto approve"
  exit 0
fi
if [ "$1" = "models" ]; then printf 'provider-a/model-a\nfoo/bar/baz#x\n'; exit 0; fi
if [ "$1" = "debug" ]; then echo 'log line'; echo '[{"id":"build","name":"Build","mode":"primary"}]'; exit 0; fi
exit 1
`)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx := context.Background()
	c := Probe(ctx)
	if !c.Installed || c.Version != "fake-opencode 9.9" || !c.HasFlag("--format", "-m") || !c.Flags["--auto"] {
		t.Fatalf("probe=%+v flags=%v", c, c.Flags)
	}
	models, err := DiscoverModels(ctx)
	if err != nil || len(models) != 2 || models[1].Name != "bar/baz" {
		t.Fatalf("models=%+v err=%v", models, err)
	}
	agents, err := DiscoverAgents(ctx)
	if err != nil || len(agents) != 1 || agents[0].Name != "Build" {
		t.Fatalf("agents=%+v err=%v", agents, err)
	}
	t.Setenv("PATH", t.TempDir())
	if c := Probe(ctx); c.Installed || c.Setup == "" {
		t.Fatalf("missing probe=%+v", c)
	}
	if _, err := DiscoverModels(ctx); err == nil {
		t.Fatal("expected missing opencode error")
	}
	if _, err := DiscoverAgents(ctx); err == nil {
		t.Fatal("expected missing opencode error")
	}
}

func TestRunnerSuccessNormalizationAndPermission(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"step_start","timestamp":1700000000000,"sessionID":"ses-1","part":{"id":"p1","sessionID":"ses-1"}}`,
		`{"type":"text","timestamp":1700000000001,"sessionID":"ses-1","part":{"id":"t1","messageID":"m1","text":"hello \u001b[31mworld\u001b[0m","time":{"start":10}}}`,
		`{"type":"reasoning","timestamp":1700000000002,"sessionID":"ses-1","part":{"id":"r1","messageID":"m1","text":"thinking"}}`,
		`{"type":"tool_use","timestamp":1700000000003,"sessionID":"ses-1","part":{"id":"call-1","tool":"bash","state":{"status":"completed","input":{"command":"go test ./..."},"output":"--- PASS: TestX (0.00s)\nPASS\nok pkg\n","title":"go test"}}}`,
		`{"type":"tool_use","timestamp":1700000000004,"sessionID":"ses-1","part":{"id":"call-2","tool":"task","state":{"status":"completed","input":{"subagent_type":"tester","description":"run tests"},"output":"done","time":{"start":1700000000000,"end":1700000000004}}}}`,
		`{"type":"retry","timestamp":1700000000005,"attempt":1,"nextRetryAt":1700000000999,"error":{"type":"rate_limit","message":"rate limited"}}`,
		`{"type":"background_wait","timestamp":1700000000006,"jobs":[{"id":"job1","kind":"lint","title":"go vet"}]}`,
		`{"type":"future_event","timestamp":1700000000007}`,
		`plain stdout line`,
		`{"type":"step_finish","timestamp":1700000000008,"sessionID":"ses-1","part":{"id":"p1","reason":"stop","cost":0.25,"tokens":{"input":100,"output":20,"total":130,"cache":{"read":10}}}}`,
	}, "\n") + "\n"
	streamPath := filepath.Join(t.TempDir(), "stream.jsonl")
	if err := os.WriteFile(streamPath, []byte(stream), 0o600); err != nil {
		t.Fatal(err)
	}
	argsPath := filepath.Join(t.TempDir(), "args.txt")
	dir, _ := writeFakeOpenCode(t, `
printf '%s\n' "$@" > "$FAKE_ARGS"
echo "permission requested but auto-rejected in non-interactive mode" >&2
cat "$FAKE_STREAM"
exit 0
`)
	t.Setenv("FAKE_ARGS", argsPath)
	t.Setenv("FAKE_STREAM", streamPath)
	ws := t.TempDir()
	var events []event.Event
	runner := &Runner{Path: filepath.Join(dir, "opencode"), Flags: fakeCapabilities()}
	res := runner.Run(context.Background(), RunRequest{RunID: "run-1", Prompt: "do it", Workspace: ws, Model: "p/m/x", Agent: "build", Permissions: "standard", OnEvent: func(e event.Event) { events = append(events, e) }})
	if !res.Completed || res.Incomplete || res.Error != "" || res.ExitCode != 0 {
		t.Fatalf("result=%+v", res)
	}
	if res.SessionID != "ses-1" || !res.PermissionDenied {
		t.Fatalf("session/permission: %+v", res)
	}
	if res.Usage.InputTokens == nil || *res.Usage.InputTokens != 100 || *res.Usage.OutputTokens != 20 || *res.Usage.TotalTokens != 130 || *res.Usage.CostUSD != 0.25 {
		t.Fatalf("usage=%+v", res.Usage)
	}
	// Check args include model/agent but NOT --auto.
	argsRaw, _ := os.ReadFile(argsPath)
	argsJoined := string(argsRaw)
	if !strings.Contains(argsJoined, "--model\np/m/x\n") || strings.Contains(argsJoined, "--auto") {
		t.Fatalf("args:\n%s", argsJoined)
	}
	// Feed events into state to verify dedupe, agent tracking, tests, usage.
	r := state.NewRun("run-1", time.Now().UTC())
	r.RootAgentID = "executor:build"
	counts := map[event.Type]int{}
	for _, e := range events {
		if r.Append(e, 1000) {
			counts[e.Type]++
		}
	}
	// duplicate event is rejected
	if r.Append(events[0], 1000) {
		t.Fatal("duplicate event accepted by state")
	}
	if counts[event.StepStarted] != 1 || counts[event.StepCompleted] != 1 || counts[event.Text] != 1 || counts[event.Reasoning] != 1 {
		t.Fatalf("event counts=%v", counts)
	}
	if counts[event.TestResult] != 1 || counts[event.Retry] != 1 || counts[event.PermissionAsked] != 1 || counts[event.Info] < 2 {
		t.Fatalf("derived counts=%v", counts)
	}
	if len(r.Tests) != 1 || !r.Tests[0].Reported || !strings.Contains(r.Tests[0].Status, "pass") {
		t.Fatalf("tests=%+v", r.Tests)
	}
	for _, e := range events {
		if e.Type != event.Retry {
			continue
		}
		if e.Data["attempt"] != 1.0 && e.Data["attempt"] != 1 {
			t.Fatalf("retry attempt data = %#v", e.Data["attempt"])
		}
		if e.Data["error"] != "rate limited" || e.Data["error_type"] != "rate_limit" || e.Data["next_retry_at"] != int64(1700000000999) {
			t.Fatalf("retry data = %#v", e.Data)
		}
	}
	child := r.Agents["child:call-2"]
	if child == nil || child.Role != "subagent" || child.ParentID != "executor:build" || child.Name != "tester" {
		t.Fatalf("child=%+v", child)
	}
	bg := r.Agents["bg:job1"]
	if bg == nil || bg.Role != "background" || bg.Status != state.AgentWaiting {
		t.Fatalf("bg=%+v", bg)
	}
	if len(events) > 0 && events[0].RunID != "run-1" {
		t.Fatalf("run id not scoped: %+v", events[0])
	}
	// Text control sequences are escaped/cleaned.
	for _, e := range events {
		if e.Type == event.Text && strings.Contains(e.Text, "\x1b") {
			t.Fatalf("text not sanitized: %q", e.Text)
		}
	}
}

func TestRunnerAccumulatesTextAndReasoningDeltas(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"step_start","timestamp":1700000000000,"sessionID":"ses-d","part":{"id":"p0","sessionID":"ses-d"}}`,
		`{"type":"text","timestamp":1700000000001,"sessionID":"ses-d","part":{"id":"p1","messageID":"m1","type":"text","text":"Hel","time":{"start":10,"end":11}}}`,
		`{"type":"text","timestamp":1700000000002,"sessionID":"ses-d","part":{"id":"p1","messageID":"m1","type":"text","text":"lo ","time":{"start":10,"end":12}}}`,
		`{"type":"text","timestamp":1700000000003,"sessionID":"ses-d","part":{"id":"p1","messageID":"m1","type":"text","text":"world","time":{"start":10,"end":13}}}`,
		`{"type":"reasoning","timestamp":1700000000004,"sessionID":"ses-d","part":{"id":"r1","messageID":"m1","type":"reasoning","text":"think ","time":{"start":14,"end":15}}}`,
		`{"type":"reasoning","timestamp":1700000000005,"sessionID":"ses-d","part":{"id":"r1","messageID":"m1","type":"reasoning","text":"more","time":{"start":14,"end":16}}}`,
		`{"type":"tool_use","timestamp":1700000000006,"sessionID":"ses-d","part":{"partID":"prt_tool","id":"call-1","tool":"bash","state":{"status":"completed","input":{"command":"true"},"output":"ok"}}}`,
		`{"type":"text","timestamp":1700000000007,"sessionID":"ses-d","part":{"id":"p2","messageID":"m1","type":"text","text":"Next part","time":{"start":20,"end":21}}}`,
		`{"type":"step_finish","timestamp":1700000000008,"sessionID":"ses-d","part":{"id":"p0","reason":"stop","tokens":{"input":5,"output":4}}}`,
	}, "\n") + "\n"
	streamPath := filepath.Join(t.TempDir(), "deltas.jsonl")
	if err := os.WriteFile(streamPath, []byte(stream), 0o600); err != nil {
		t.Fatal(err)
	}
	_, path := writeFakeOpenCode(t, `cat "$FAKE_STREAM"; exit 0`)
	t.Setenv("FAKE_STREAM", streamPath)
	var events []event.Event
	runner := &Runner{Path: path, Flags: fakeCapabilities()}
	res := runner.Run(context.Background(), RunRequest{RunID: "run-d", Prompt: "x", Workspace: t.TempDir(), OnEvent: func(e event.Event) { events = append(events, e) }})
	if !res.Completed || res.Error != "" {
		t.Fatalf("result=%+v", res)
	}
	var texts, reasonings []string
	ids := map[string]bool{}
	for _, e := range events {
		if e.ID != "" {
			if ids[e.ID] {
				t.Fatalf("duplicate event ID %q", e.ID)
			}
			ids[e.ID] = true
		}
		switch e.Type {
		case event.Text:
			texts = append(texts, e.Text)
		case event.Reasoning:
			reasonings = append(reasonings, e.Text)
		}
	}
	if len(texts) != 2 || texts[0] != "Hello world" || texts[1] != "Next part" {
		t.Fatalf("text events = %#v, want accumulated parts", texts)
	}
	if len(reasonings) != 1 || reasonings[0] != "think more" {
		t.Fatalf("reasoning events = %#v, want accumulated part", reasonings)
	}

	// Delta parts are flushed even when the stream ends without step_finish.
	noStep := filepath.Join(t.TempDir(), "nostep.jsonl")
	if err := os.WriteFile(noStep, []byte(`{"type":"text","timestamp":1700000000001,"sessionID":"ses-e","part":{"id":"p1","messageID":"m1","text":"tail "}}`+"\n"+`{"type":"text","timestamp":1700000000002,"sessionID":"ses-e","part":{"id":"p1","messageID":"m1","text":"emitted"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_STREAM", noStep)
	events = nil
	res = runner.Run(context.Background(), RunRequest{RunID: "run-e", Prompt: "x", Workspace: t.TempDir(), OnEvent: func(e event.Event) { events = append(events, e) }})
	if !res.Incomplete {
		t.Fatalf("incomplete result=%+v", res)
	}
	foundTail := false
	for _, e := range events {
		if e.Type == event.Text && e.Text == "tail emitted" {
			foundTail = true
		}
	}
	if !foundTail {
		t.Fatalf("pending text not flushed at EOF: %+v", events)
	}
}

func TestRunnerIncompleteErrorAndCancel(t *testing.T) {
	dir, path := writeFakeOpenCode(t, `
cat "$FAKE_STREAM"
echo "$FAKE_STDERR" >&2
if [ -n "$FAKE_SLEEP" ]; then sleep "$FAKE_SLEEP"; fi
exit "${FAKE_EXIT:-0}"
`)
	ws := t.TempDir()
	runner := &Runner{Path: path, Flags: fakeCapabilities()}
	// Incomplete stream: exits 0 without step_finish.
	sp := filepath.Join(t.TempDir(), "inc.jsonl")
	_ = os.WriteFile(sp, []byte(`{"type":"step_start","timestamp":1700000000000,"part":{"id":"p1"}}`+"\n"), 0o600)
	t.Setenv("FAKE_STREAM", sp)
	t.Setenv("FAKE_EXIT", "0")
	res := runner.Run(context.Background(), RunRequest{Prompt: "x", Workspace: ws})
	if !res.Incomplete || res.Completed || res.Error == "" {
		t.Fatalf("incomplete result=%+v", res)
	}
	// Error envelope with non-zero exit.
	ep := filepath.Join(t.TempDir(), "err.jsonl")
	_ = os.WriteFile(ep, []byte(`{"type":"error","timestamp":1700000000001,"error":{"message":"boom"}}`+"\n"), 0o600)
	t.Setenv("FAKE_STREAM", ep)
	t.Setenv("FAKE_EXIT", "3")
	res = runner.Run(context.Background(), RunRequest{Prompt: "x", Workspace: ws})
	if res.Error != "boom" || res.ExitCode != 3 {
		t.Fatalf("error result=%+v", res)
	}
	// Cancellation stops the process and marks cancelled.
	t.Setenv("FAKE_STREAM", "")
	t.Setenv("FAKE_EXIT", "0")
	t.Setenv("FAKE_SLEEP", "5")
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	res = runner.Run(ctx, RunRequest{Prompt: "x", Workspace: ws})
	if !res.Cancelled || res.Error != "cancelled" {
		t.Fatalf("cancel result=%+v", res)
	}
	// Missing flag capability fails closed without running.
	runner2 := &Runner{Path: path, Flags: map[string]bool{}}
	res = runner2.Run(context.Background(), RunRequest{Prompt: "x"})
	if res.ExitCode != -1 || !strings.Contains(res.Error, "--format") {
		t.Fatalf("fail closed result=%+v", res)
	}
	_ = dir
}

func TestDemoRunEmitsSyntheticStream(t *testing.T) {
	var events []event.Event
	res := DemoRun(context.Background(), RunRequest{RunID: "demo-1", Prompt: "p", OnEvent: func(e event.Event) { events = append(events, e) }})
	if !res.Completed || !res.Usage.Known() || res.SessionID == "" {
		t.Fatalf("demo res=%+v", res)
	}
	if len(events) < 10 {
		t.Fatalf("too few events: %d", len(events))
	}
	childAgents := map[string]bool{}
	tools := map[string]int{}
	tests := map[string]int{}
	approvalAsked, approvalReplied, retries := 0, 0, 0
	background := false
	for _, e := range events {
		if e.RunID != "demo-1" || e.Source != "demo" || !e.Reported || e.Verified {
			t.Fatalf("demo event not labelled synthetic: %+v", e)
		}
		switch e.Type {
		case event.AgentStarted:
			if e.ParentID != "" {
				childAgents[e.AgentID] = true
			}
			if role, _ := e.Data["role"].(string); role == "background" {
				background = true
			}
		case event.ToolCompleted:
			tools[e.Name]++
		case event.TestResult:
			tests[e.Status]++
		case event.PermissionAsked:
			approvalAsked++
		case event.PermissionReplied:
			approvalReplied++
		case event.Retry:
			retries++
		}
	}
	if len(childAgents) < 3 {
		t.Fatalf("expected concurrent delegated child agents, got %v", childAgents)
	}
	if tools["task"] < 3 {
		t.Fatalf("expected delegation task calls, got %v", tools)
	}
	if !background {
		t.Fatal("demo has no background job")
	}
	if approvalAsked != 1 || approvalReplied != 1 {
		t.Fatalf("approval demo asked=%d replied=%d", approvalAsked, approvalReplied)
	}
	if tests["reported fail"] < 1 || tests["reported pass"] < 1 || retries < 1 {
		t.Fatalf("demo failure/recovery missing: tests=%v retries=%d", tests, retries)
	}

	// The scripted stream applied to run state yields a consistent tree and
	// counts, with the failed first attempt preserved alongside recovery.
	run := state.NewRun("demo-1", events[0].Time)
	run.RootAgentID = "executor:executor"
	rootTasks := map[string]bool{}
	blockerSeen := false
	for _, e := range events {
		run.Append(e, 1000)
		if e.Type == event.AgentStarted && e.AgentID == "executor:executor" && e.Text != "" {
			rootTasks[e.Text] = true
		}
		if run.BlockerFor("child:demo-review-1") != "" {
			blockerSeen = true
		}
	}
	if len(rootTasks) < 3 {
		t.Fatalf("demo root task did not evolve: %v", rootTasks)
	}
	if !blockerSeen {
		t.Fatal("demo did not observe the approval blocker on the reviewer")
	}
	if got := run.Agents["executor:executor"].Task; !strings.Contains(got, "verify recovery") {
		t.Fatalf("final root task not recorded: %q", got)
	}
	tree := run.AgentTree()
	if len(tree) != len(run.Agents) || len(tree) < 5 {
		t.Fatalf("demo tree nodes=%d agents=%d", len(tree), len(run.Agents))
	}
	counts := run.AgentCounts()
	if counts.Failed < 1 || counts.Live != 0 || counts.Total != len(run.Agents) {
		t.Fatalf("demo counts unexpected: %+v", counts)
	}
	if children := run.ChildAgents("executor:executor"); len(children) < 4 {
		t.Fatalf("demo root children=%d", len(children))
	}
	// Follow-up demo script evolves the task, preserves prior work, resolves a
	// visible blocker, verifies through a nested child, and completes.
	var followEvents []event.Event
	followRes := DemoRun(context.Background(), RunRequest{
		RunID: "demo-follow", Prompt: "follow-up prompt", FollowUp: "Handle divisor zero at the caller too.", ResumeOf: "demo-1",
		OnEvent: func(e event.Event) { followEvents = append(followEvents, e) },
	})
	if !followRes.Completed || followRes.SessionID == res.SessionID || len(followEvents) < 10 {
		t.Fatalf("follow-up demo res=%+v events=%d", followRes, len(followEvents))
	}
	followRun := state.NewRun("demo-follow", followEvents[0].Time)
	followRun.RootAgentID = "executor:executor"
	followRootTasks := map[string]bool{}
	followBlocker := false
	followChild := false
	followPass := false
	for _, e := range followEvents {
		if e.RunID != "demo-follow" || e.Source != "demo" || !e.Reported || e.Verified {
			t.Fatalf("follow-up demo event not synthetic: %+v", e)
		}
		if e.Type == event.TestResult && e.Status == "reported pass" {
			followPass = true
		}
		followRun.Append(e, 1000)
		if e.Type == event.AgentStarted && e.AgentID == "executor:executor" && e.Text != "" {
			followRootTasks[e.Text] = true
		}
		if a := followRun.Agents[e.AgentID]; a != nil && a.ParentID != "" {
			followChild = true
		}
		if followRun.BlockerFor("child:demo-followup-verify-1") != "" {
			followBlocker = true
		}
	}
	if len(followRootTasks) < 2 || !followBlocker || !followChild || !followPass {
		t.Fatalf("follow-up demo coverage missing: tasks=%v blocker=%v child=%v pass=%v", followRootTasks, followBlocker, followChild, followPass)
	}
	sawRequest := false
	for task := range followRootTasks {
		if strings.Contains(task, "caller too") {
			sawRequest = true
		}
	}
	if !sawRequest {
		t.Fatalf("follow-up task evolution missing operator request: %v", followRootTasks)
	}
	if followRun.Status == "" {
		t.Fatal("follow-up events did not apply")
	}
	if len(followRun.Tests) == 0 || !strings.Contains(followRun.Tests[0].Status, "pass") {
		t.Fatalf("follow-up tests missing: %+v", followRun.Tests)
	}

	// Cancellation path.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res = DemoRun(ctx, RunRequest{RunID: "demo-2", Prompt: "p"})
	if !res.Cancelled {
		t.Fatalf("cancel demo=%+v", res)
	}
	// JSON encode safety check for RunResult.
	if _, err := json.Marshal(res); err != nil {
		t.Fatal(err)
	}
}

func TestParseHelpFlagsIgnoresProseAndParseAgentsToleratesBrackets(t *testing.T) {
	help := "Usage: opencode run [options]\n" +
		"  --format <fmt>   output format\n" +
		"  -m, --model      model (same as --auto mode when set)\n" +
		"  prose mentions --unsupported and [brackets]\n" +
		"\t--auto           auto approve\n"
	flags := parseHelpFlags(help)
	if !flags["--format"] || !flags["-m"] || !flags["--model"] || !flags["--auto"] {
		t.Fatalf("flags missing declarations: %v", flags)
	}
	if flags["--unsupported"] {
		t.Fatalf("prose flag accepted: %v", flags)
	}
	data := []byte("[INFO] loading [agents] {config}\nnoise [not json]\n" +
		`\[{"id":"build","name":"Build","description":"d","mode":"primary"}]` + "\n")
	data = []byte("[INFO] loading [agents] {config}\nnoise [not json]\n" + `[{"id":"build","name":"Build","description":"d","mode":"primary"}]` + "\n")
	agents, err := ParseAgents(data)
	if err != nil || len(agents) != 1 || agents[0].ID != "build" || agents[0].Name != "Build" {
		t.Fatalf("agents=%+v err=%v", agents, err)
	}
}

func TestRunnerPendingToolUpdateDoesNotDedupeTerminalResult(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"tool_use","timestamp":1700000000010,"sessionID":"ses-p","part":{"id":"call-p","tool":"bash","state":{"status":"running","input":{"command":"go test ./..."}}}}`,
		`{"type":"tool_use","timestamp":1700000000020,"sessionID":"ses-p","part":{"id":"call-p","tool":"bash","state":{"status":"completed","input":{"command":"go test ./..."},"output":"--- PASS: TestP (0.00s)\nPASS\n"}}}`,
		`{"type":"step_finish","timestamp":1700000000030,"sessionID":"ses-p","part":{"id":"p1","reason":"stop"}}`,
	}, "\n") + "\n"
	sp := filepath.Join(t.TempDir(), "stream.jsonl")
	if err := os.WriteFile(sp, []byte(stream), 0o600); err != nil {
		t.Fatal(err)
	}
	_, path := writeFakeOpenCode(t, `cat "$FAKE_STREAM"`)
	t.Setenv("FAKE_STREAM", sp)
	var events []event.Event
	runner := &Runner{Path: path, Flags: fakeCapabilities()}
	res := runner.Run(context.Background(), RunRequest{RunID: "run-p", Prompt: "x", Workspace: t.TempDir(), OnEvent: func(e event.Event) { events = append(events, e) }})
	if !res.Completed {
		t.Fatalf("result=%+v", res)
	}
	r := state.NewRun("run-p", time.Now().UTC())
	counts := map[event.Type]int{}
	for _, e := range events {
		if r.Append(e, 1000) {
			counts[e.Type]++
		}
	}
	if counts[event.ToolStarted] != 1 || counts[event.ToolCompleted] != 1 {
		t.Fatalf("pending tool suppressed terminal event: counts=%v events=%+v", counts, events)
	}
	if len(r.Tests) != 1 || !strings.Contains(r.Tests[0].Status, "pass") {
		t.Fatalf("terminal test output not derived: %+v", r.Tests)
	}
}

func TestRunnerPreservesSessionIDOnMissingCLIAndFailClosed(t *testing.T) {
	// Missing CLI (explicit path that does not exist).
	runner := &Runner{Path: filepath.Join(t.TempDir(), "missing-opencode"), Flags: fakeCapabilities()}
	res := runner.Run(context.Background(), RunRequest{RunID: "r", Prompt: "x", SessionID: "ses-keep"})
	if res.Completed || res.Incomplete || res.Cancelled || res.ExitCode == 0 || res.Error == "" {
		t.Fatalf("missing CLI result=%+v", res)
	}
	if res.SessionID != "ses-keep" {
		t.Fatalf("missing CLI session=%q", res.SessionID)
	}
	// Missing --format capability fails closed before launch and keeps session.
	_, path := writeFakeOpenCode(t, "exit 0\n")
	runner = &Runner{Path: path, Flags: map[string]bool{}}
	res = runner.Run(context.Background(), RunRequest{RunID: "r", Prompt: "x", SessionID: "ses-keep"})
	if res.Completed || res.ExitCode != -1 || !strings.Contains(res.Error, "--format") {
		t.Fatalf("fail-closed result=%+v", res)
	}
	if res.SessionID != "ses-keep" {
		t.Fatalf("fail-closed session=%q", res.SessionID)
	}
	// A stream that supplies a new session overrides the supplied ID.
	sp := filepath.Join(t.TempDir(), "stream.jsonl")
	stream := `{"type":"step_start","timestamp":1700000000000,"sessionID":"ses-new","part":{"id":"p1"}}` + "\n" +
		`{"type":"step_finish","timestamp":1700000000001,"sessionID":"ses-new","part":{"id":"p1"}}` + "\n"
	if err := os.WriteFile(sp, []byte(stream), 0o600); err != nil {
		t.Fatal(err)
	}
	_, path = writeFakeOpenCode(t, `cat "$FAKE_STREAM"`)
	t.Setenv("FAKE_STREAM", sp)
	runner = &Runner{Path: path, Flags: fakeCapabilities()}
	res = runner.Run(context.Background(), RunRequest{RunID: "r", Prompt: "x", SessionID: "ses-old"})
	if !res.Completed || res.SessionID != "ses-new" {
		t.Fatalf("observed session override result=%+v", res)
	}
}

func TestDemoRunNilContext(t *testing.T) {
	res := DemoRun(nil, RunRequest{RunID: "demo-nil", Prompt: "p"})
	if !res.Completed {
		t.Fatalf("nil context demo failed: %+v", res)
	}
}

func TestDetectReportedTestOnlyRecognizesRealTestRuns(t *testing.T) {
	passOut := "=== RUN   TestX\n--- PASS: TestX (0.00s)\nPASS\nok  \tpkg\t0.001s\n"
	failOut := "=== RUN   TestX\n--- FAIL: TestX (0.00s)\nFAIL\nFAIL\tpkg\t0.001s\n"

	reads := []struct {
		name   string
		tool   string
		input  string
		title  string
		output string
		errMsg string
	}{
		{"cat test file", "bash", "cat internal/tui/tui_test.go", "read test file", passOut, ""},
		{"grep pass lines", "bash", "grep -n '--- PASS' out.txt", "search output", passOut, ""},
		{"echo go test", "bash", `echo "go test ./..."`, "echo", passOut, ""},
		{"git grep", "bash", "git grep -n PASS tests/", "git grep", passOut, ""},
		{"pipeline read", "bash", "cat out.txt | grep -E 'PASS|FAIL'", "filter output", passOut, ""},
		{"sed read", "bash", "sed -n '1,20p' test.log", "read log", failOut, ""},
		{"describe command", "shell", "ls -la", "list files", "--- PASS: TestX\nFAIL\n", ""},
		{"go vet is not test", "bash", "go vet ./...", "vet", "go vet: clean", ""},
		{"make build", "bash", "make build", "build", passOut, ""},
		{"tool not shell", "read", "go test ./...", "go test", passOut, ""},
	}
	for _, tc := range reads {
		if name, status, _, ok := detectReportedTest(tc.tool, tc.input, tc.title, tc.output, tc.errMsg, false); ok {
			t.Errorf("%s falsely reported test: name=%q status=%q", tc.name, name, status)
		}
	}

	cases := []struct {
		name       string
		input      string
		title      string
		output     string
		errMsg     string
		failed     bool
		wantStatus string
		wantName   string
	}{
		{"go test pass", "go test ./...", "", passOut, "", false, "reported pass", "go test ./..."},
		{"go test fail", "go test ./...", "", failOut, "", false, "reported fail", "go test ./..."},
		{"go test error", "go test ./...", "", "", "exit status 1", true, "reported fail", "go test ./..."},
		{"go test stderr failure", "go test ./...", "", "FAIL\n", "", false, "reported fail", "go test ./..."},
		{"cd chain", "cd internal && go test ./... 2>&1", "", passOut, "", false, "reported pass", "go test ./... 2>&1"},
		{"env prefix", "GOFLAGS=-count=1 go test ./...", "", passOut, "", false, "reported pass", "go test ./..."},
		{"bare env prefix", "CGO_ENABLED=0 go test ./...", "", passOut, "", false, "reported pass", "go test ./..."},
		{"bash wrapper", `bash -c "go test ./..."`, "", passOut, "", false, "reported pass", "go test ./..."},
		{"read then test", "cat go.mod && go test ./...", "", passOut, "", false, "reported pass", "go test ./..."},
		{"pytest", "pytest -q", "", "3 passed\n", "", false, "reported pass", "pytest -q"},
		{"python pytest", "python -m pytest tests/", "", failOut, "", false, "reported fail", "python -m pytest tests/"},
		{"npm test", "npm test -- --run", "", "Tests: 2 passed\n", "", false, "reported pass", "npm test -- --run"},
		{"jest", "npx jest", "", failOut, "", false, "reported fail", "npx jest"},
		{"title fallback", "", "go test ./...", passOut, "", false, "reported pass", "go test ./..."},
	}
	for _, tc := range cases {
		name, status, detail, ok := detectReportedTest("bash", tc.input, tc.title, tc.output, tc.errMsg, tc.failed)
		if !ok {
			t.Errorf("%s: not reported", tc.name)
			continue
		}
		if status != tc.wantStatus || name != tc.wantName {
			t.Errorf("%s: name=%q status=%q, want %q/%q", tc.name, name, status, tc.wantName, tc.wantStatus)
		}
		if detail == "" {
			t.Errorf("%s: empty detail", tc.name)
		}
	}
}

func TestRunnerParsesPlannedStepMarkersTolerantly(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"step_start","timestamp":1700000000000,"sessionID":"ses-m","part":{"id":"p0","sessionID":"ses-m"}}`,
		`{"type":"text","timestamp":1700000000001,"sessionID":"ses-m","part":{"id":"t1","messageID":"m1","text":"Starting [[PROMPTHELM_STEP_"}}`,
		`{"type":"text","timestamp":1700000000002,"sessionID":"ses-m","part":{"id":"t1","messageID":"m1","text":"START:1]] now"}}`,
		// Duplicate canonical start is suppressed.
		`{"type":"text","timestamp":1700000000003,"sessionID":"ses-m","part":{"id":"t1","messageID":"m1","text":"\n[[PROMPTHELM_STEP_START:1]]\n"}}`,
		// Malformed indices must be ignored rather than becoming step 0 or 1.
		`{"type":"text","timestamp":1700000000004,"sessionID":"ses-m","part":{"id":"t1","messageID":"m1","text":" [[STEP_START:0]] [[PROMPTHELM_STEP_START:-4]] [[STEP_START:1x]] "}}`,
		`{"type":"text","timestamp":1700000000005,"sessionID":"ses-m","part":{"id":"t1","messageID":"m1","text":"[[PROMPTHELM_STEP_COMPLETE:1]]"}}`,
		`{"type":"tool_use","timestamp":1700000000006,"sessionID":"ses-m","part":{"id":"call-1","tool":"bash","state":{"status":"completed","input":{"command":"true"},"output":"ok"}}}`,
		// Plain stdout marker lines are also explicit boundaries.
		`[[PROMPTHELM_STEP_START:4]] plain stdout`,
		// A marker split across deltas including a multi-digit index.
		`{"type":"text","timestamp":1700000000008,"sessionID":"ses-m","part":{"id":"t2","messageID":"m1","text":"step done [[prompthelm_step_complete:1"}}`,
		`{"type":"text","timestamp":1700000000009,"sessionID":"ses-m","part":{"id":"t2","messageID":"m1","text":"2]] trailing"}}`,
		// Index-before-action variant and a standalone line variant.
		`{"type":"text","timestamp":1700000000010,"sessionID":"ses-m","part":{"id":"t3","messageID":"m1","text":"PROMPTHELM_STEP_3_START\nSTEP_COMPLETE:3\n"}}`,
		// A marker at the very end of a text delta is held until the next
		// boundary/EOF so split indices are not emitted too early.
		`{"type":"text","timestamp":1700000000011,"sessionID":"ses-m","part":{"id":"t4","messageID":"m1","text":"[[PROMPTHELM_STEP_COMPLETE:5]]"}}`,
		`{"type":"step_finish","timestamp":1700000000012,"sessionID":"ses-m","part":{"id":"p0","reason":"stop","tokens":{"input":7,"output":3,"total":10}}}`,
	}, "\n") + "\n"
	streamPath := filepath.Join(t.TempDir(), "markers.jsonl")
	if err := os.WriteFile(streamPath, []byte(stream), 0o600); err != nil {
		t.Fatal(err)
	}
	_, path := writeFakeOpenCode(t, `cat "$FAKE_STREAM"; exit 0`)
	t.Setenv("FAKE_STREAM", streamPath)
	var events []event.Event
	runner := &Runner{Path: path, Flags: fakeCapabilities()}
	res := runner.Run(context.Background(), RunRequest{RunID: "run-markers", Prompt: "x", Workspace: t.TempDir(), OnEvent: func(e event.Event) { events = append(events, e) }})
	if !res.Completed || res.Error != "" || res.Incomplete {
		t.Fatalf("result=%+v", res)
	}
	type marker struct {
		action string
		index  int
	}
	var got []marker
	seenIDs := map[string]bool{}
	finishAt := -1
	for i, e := range events {
		if e.ID != "" {
			if seenIDs[e.ID] {
				t.Fatalf("duplicate event ID %q", e.ID)
			}
			seenIDs[e.ID] = true
		}
		if e.Type == event.StepCompleted && state.IsModelTurn(e) {
			finishAt = i
			continue
		}
		if e.Type != event.StepStarted && e.Type != event.StepCompleted {
			continue
		}
		if state.IsModelTurn(e) {
			continue
		}
		if got, _ := e.Data["kind"].(string); got != "planned_step" {
			t.Fatalf("non-model step without planned metadata: %+v", e)
		}
		idx, ok := e.Data["index"].(int)
		if !ok || idx <= 0 {
			t.Fatalf("marker index not a positive int: %#v", e.Data)
		}
		action := "start"
		if e.Type == event.StepCompleted {
			action = "complete"
		}
		got = append(got, marker{action: action, index: idx})
		// Marker events are emitted before the following model-turn finish.
		if finishAt >= 0 {
			t.Fatalf("marker emitted after model turn finish: %+v", e)
		}
	}
	want := []marker{
		{"start", 1},
		{"complete", 1},
		{"start", 4},
		{"complete", 12},
		{"start", 3},
		{"complete", 3},
		{"complete", 5},
	}
	// Ordering is by stream position: plain stdout step 4 occurs before the
	// split complete 12, and step 3 variants after that.
	if len(got) != len(want) {
		t.Fatalf("markers=%v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("markers=%v want %v", got, want)
		}
	}
	// Feed into state: explicit steps are recorded once and marked explicit.
	r := state.NewRun("run-markers", time.Now().UTC())
	for _, e := range events {
		r.Append(e, 1000)
	}
	for _, idx := range []int{1, 3, 4, 5, 12} {
		step := r.StepByIndex(idx)
		if step == nil || !step.Explicit {
			t.Fatalf("step %d not explicit in state: %+v", idx, step)
		}
	}
	r.Append(events[len(events)-1], 1000)
	if r.ModelTurns != 1 {
		t.Fatalf("model turns counted wrong: %d", r.ModelTurns)
	}
}

func TestRunnerRunningTaskEmitsEarlySubagentStart(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"step_start","timestamp":1700000000000,"sessionID":"ses-run","part":{"id":"p1"}}`,
		`{"type":"tool_use","timestamp":1700000000001,"sessionID":"ses-run","part":{"id":"call-3","tool":"task","state":{"status":"running","input":{"subagent_type":"tester","description":"run tests"},"time":{"start":1700000000001}}}}`,
		`{"type":"tool_use","timestamp":1700000000002,"sessionID":"ses-run","part":{"id":"call-3","tool":"task","state":{"status":"completed","input":{"subagent_type":"tester","description":"run tests"},"output":"passed","time":{"start":1700000000001,"end":1700000000002}}}}`,
		`{"type":"step_finish","timestamp":1700000000003,"sessionID":"ses-run","part":{"id":"p1","reason":"stop"}}`,
	}, "\n") + "\n"
	streamPath := filepath.Join(t.TempDir(), "stream.jsonl")
	if err := os.WriteFile(streamPath, []byte(stream), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, _ := writeFakeOpenCode(t, `
cat "$FAKE_STREAM"
exit 0
`)
	t.Setenv("FAKE_STREAM", streamPath)
	var events []event.Event
	runner := &Runner{Path: filepath.Join(dir, "opencode"), Flags: fakeCapabilities()}
	res := runner.Run(context.Background(), RunRequest{RunID: "run-early", Prompt: "delegate", Workspace: t.TempDir(), Model: "p/m", Agent: "build", Permissions: "standard", OnEvent: func(e event.Event) { events = append(events, e) }})
	if !res.Completed {
		t.Fatalf("result=%+v", res)
	}
	// A running task state must expose the child as started before the task
	// reaches its terminal completed state.
	sawStartBeforeComplete := false
	sawToolComplete := false
	for _, e := range events {
		if e.Type == event.AgentStarted && e.AgentID == "child:call-3" {
			sawStartBeforeComplete = !sawToolComplete
		}
		if e.Type == event.ToolCompleted && e.AgentID == "child:call-3" {
			sawToolComplete = true
		}
	}
	if !sawStartBeforeComplete {
		t.Fatalf("running task did not emit early child start: %+v", events)
	}
	if !sawToolComplete {
		t.Fatalf("terminal task completion missing: %+v", events)
	}
	// Feeding the raw stream into run state yields one active->done child.
	r := state.NewRun("run-early", time.Now().UTC())
	counts := map[event.Type]int{}
	for _, e := range events {
		if r.Append(e, 1000) {
			counts[e.Type]++
		}
	}
	child := r.Agents["child:call-3"]
	if child == nil || child.Role != "subagent" || child.Status != state.AgentDone {
		t.Fatalf("child lifecycle=%+v", child)
	}
	if counts[event.AgentStarted] != 1 {
		t.Fatalf("child start duplicated across running/terminal task states: %v", counts)
	}
	if agents := r.ActiveDelegatedSubagents(); len(agents) != 0 {
		t.Fatalf("terminal child still active: %+v", agents)
	}
}

func TestDemoRunDisabledDelegationEmitsNoSubagents(t *testing.T) {
	t.Setenv("PROMPTHELM_DEMO_PACE", "0")
	var events []event.Event
	res := DemoRun(context.Background(), RunRequest{RunID: "demo-off", Prompt: "demo", DisableDelegation: true, OnEvent: func(e event.Event) { events = append(events, e) }})
	if !res.Completed {
		t.Fatalf("demo result=%+v", res)
	}
	for _, e := range events {
		if e.Data != nil {
			if role, _ := e.Data["role"].(string); role == "subagent" {
				t.Fatalf("delegation disabled demo emitted subagent event: %+v", e)
			}
		}
		if strings.HasPrefix(e.AgentID, "child:") {
			t.Fatalf("delegation disabled demo emitted child agent: %+v", e)
		}
	}
}
