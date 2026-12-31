package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/state"
)

func TestAtomicWritePermissionsAndOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "file.json")
	if err := AtomicWriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWriteFile(path, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", fi, err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "two" {
		t.Fatalf("data=%q", data)
	}
	di, _ := os.Stat(filepath.Dir(path))
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode=%v", di.Mode().Perm())
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("temp files left behind: %v", entries)
	}
}

func TestSaveLoadListTranscriptAndPrune(t *testing.T) {
	store := NewStore(t.TempDir())
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ids := []string{}
	for i := 0; i < 5; i++ {
		id := NewRunID(base.Add(time.Duration(i) * time.Minute))
		if i > 0 {
			id = id + "-" + string(rune('a'+i))
		}
		ids = append(ids, id)
		r := state.NewRun(id, base.Add(time.Duration(i)*time.Minute))
		r.Status = state.StatusCompleted
		r.Events = []event.Event{}
		for j := 0; j < 3; j++ {
			r.Append(event.Event{ID: id + "-e" + string(rune('0'+j)), Time: base, Type: event.Text, Text: "x"}, 100)
		}
		var tr []byte
		if i == 4 {
			tr = []byte("transcript for latest")
		}
		if err := store.SaveRun(r, 2, tr); err != nil {
			t.Fatal(err)
		}
	}
	// maxEvents bounds stored events.
	latest, err := store.LoadRun(ids[4])
	if err != nil {
		t.Fatal(err)
	}
	if len(latest.Events) != 2 || latest.EventsTotal != 3 {
		t.Fatalf("bounded save: len=%d total=%d", len(latest.Events), latest.EventsTotal)
	}
	tr, err := store.LoadTranscript(ids[4])
	if err != nil || string(tr) != "transcript for latest" {
		t.Fatalf("transcript: %q %v", tr, err)
	}
	if _, err := store.LoadTranscript(ids[0]); err == nil {
		t.Fatal("expected missing transcript error")
	}
	runs, err := store.ListRuns()
	if err != nil || len(runs) != 5 {
		t.Fatalf("list: %d %v", len(runs), err)
	}
	if runs[0].ID != ids[4] {
		t.Fatalf("newest first expected %s got %s", ids[4], runs[0].ID)
	}
	if err := store.Prune(Retention{MaxRuns: 2, MaxDiskMB: 8, KeepID: ids[1]}); err != nil {
		t.Fatal(err)
	}
	runs, _ = store.ListRuns()
	if len(runs) != 2 {
		t.Fatalf("prune left %d runs: %v", len(runs), []string{runs[0].ID, runs[1].ID})
	}
	keepFound := false
	for _, r := range runs {
		if r.ID == ids[1] {
			keepFound = true
		}
	}
	if !keepFound {
		t.Fatal("KeepID was pruned")
	}
	// Corrupt journals are skipped; path traversal IDs rejected.
	if err := os.WriteFile(filepath.Join(store.DataDir, "runs", "bad.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	runs, err = store.ListRuns()
	if err != nil || len(runs) != 2 {
		t.Fatalf("corrupt journal broke list: %d %v", len(runs), err)
	}
	if _, err := store.LoadRun("../x"); err == nil {
		t.Fatal("expected invalid run id")
	}
	if err := store.SaveRun(&state.Run{}, 10, nil); err == nil {
		t.Fatal("expected missing id error")
	}
	if err := store.SaveRun(&state.Run{ID: "../escape"}, 10, nil); err == nil {
		t.Fatal("expected invalid save id error")
	}
}

func TestSaveRunSanitizesAndRedactsBoundary(t *testing.T) {
	store := NewStore(t.TempDir())
	r := state.NewRun("run-san", time.Now().UTC())
	r.Status = state.StatusCompleted
	r.Task = `task with "api_key": "abcdef" and \x1b[31mred\x1b[0m`
	r.Prompt = `API_KEY=supersecretvalue`
	r.Brief = &brief.Brief{
		Title:     "Title\x1b[2J",
		Objective: `objective "token":"abcdefgh"`,
		Steps:     []string{`step "password": "hunter2"`},
	}
	r.Events = []event.Event{{ID: "e1", Type: event.Text, Text: "event\x1b[31m text Bearer abcdefghijklmnop", Name: "na\x1bme"}}
	r.Agents = map[string]*state.Agent{"executor:x": {ID: "executor:x", Name: "ro\x1bot", Task: `agent "api_key":"zzzzzz"`}}
	r.Tests = []state.TestResult{{Name: "test\x1b", Status: "pass", Detail: "API_KEY=supersecretvalue"}}
	r.Commits = []state.Commit{{Hash: "abc", Subject: "sub\x1b"}}
	r.ChangedFiles = []state.FileChange{{Path: "a\x1b", Status: "M"}}
	if err := store.SaveRun(r, 100, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(store.DataDir, "runs", "run-san.json"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, secret := range []string{"supersecretvalue", "hunter2", "zzzzzz", "abcdefghijklmnop"} {
		if strings.Contains(text, secret) {
			t.Fatalf("secret %q persisted in run journal:\n%s", secret, text)
		}
	}
	if strings.ContainsRune(text, 0x1b) {
		t.Fatalf("escape persisted in run journal:\n%s", text)
	}
	loaded, err := store.LoadRun("run-san")
	if err != nil {
		t.Fatal(err)
	}
	if loaded == nil || loaded.Brief == nil || loaded.Events[0].Text == "" {
		t.Fatalf("loaded sanitized run: %+v", loaded)
	}
}

func TestSaveRunRecomputesPromptHashAndCleansBriefLists(t *testing.T) {
	store := NewStore(t.TempDir())
	r := state.NewRun("run-canon", time.Now().UTC())
	r.Prompt = "API_KEY=supersecretvalue\twith\x1b[31m control\r\nnext"
	r.PromptHash = "stale-hash"
	r.Brief = &brief.Brief{
		Title:       "Canonical",
		Objective:   "Do the thing",
		Risks:       []string{"Risk token: abcdefghijklmnop\x1b[2J"},
		FinalReport: []string{"Report password: hunter2"},
	}
	if err := store.SaveRun(r, 100, nil); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.LoadRun("run-canon")
	if err != nil {
		t.Fatal(err)
	}
	want := redact.Clean(r.Prompt)
	if loaded.Prompt != want {
		t.Fatalf("prompt=%q want %q", loaded.Prompt, want)
	}
	if loaded.PromptHash != event.Hash(want) || loaded.PromptHash == "stale-hash" {
		t.Fatalf("prompt hash=%q want %q", loaded.PromptHash, event.Hash(want))
	}
	if loaded.Brief == nil || len(loaded.Brief.Risks) != 1 || loaded.Brief.Risks[0] != redact.Clean(r.Brief.Risks[0]) {
		t.Fatalf("risks not cleaned: %+v", loaded.Brief)
	}
	if len(loaded.Brief.FinalReport) != 1 || loaded.Brief.FinalReport[0] != redact.Clean(r.Brief.FinalReport[0]) {
		t.Fatalf("final report not cleaned: %+v", loaded.Brief)
	}
	if strings.Contains(loaded.Brief.Risks[0], "abcdefghijklmnop") || strings.Contains(loaded.Brief.FinalReport[0], "hunter2") || strings.ContainsRune(loaded.Prompt, 0x1b) {
		t.Fatalf("secret/control persisted: %+v prompt=%q", loaded.Brief, loaded.Prompt)
	}
	// Saving the sanitized copy again is idempotent for prompt, hash, and lists.
	if err := store.SaveRun(loaded, 100, nil); err != nil {
		t.Fatal(err)
	}
	reloaded, err := store.LoadRun("run-canon")
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Prompt != loaded.Prompt || reloaded.PromptHash != loaded.PromptHash ||
		reloaded.Brief.Risks[0] != loaded.Brief.Risks[0] || reloaded.Brief.FinalReport[0] != loaded.Brief.FinalReport[0] {
		t.Fatalf("sanitized run not idempotent: before=%+v after=%+v", loaded, reloaded)
	}
}

func TestSaveRunSanitizesStepsAndGitEvidence(t *testing.T) {
	store := NewStore(t.TempDir())
	r := state.NewRun("run-steps", time.Now().UTC())
	r.Prompt = "API_KEY=supersecretvalue\twith\x1b[31m control"
	r.PromptHash = event.Hash(r.Prompt)
	r.GitEvidenceError = "git Bearer abcdefghijklmnop\x1b[2J"
	r.SkippedPaths = []string{"path\x1b[2J/API_KEY=supersecretvalue"}
	r.StepSkipNote = "skipped password=hunter2\x1b[31m"
	r.CollapsedAgents = []string{"agent\x1b[2J"}
	r.SessionSource = "demo\x1b[2J"
	r.SessionUsage = &event.Usage{Source: "usage\x1b[2J\x1b[31m"}
	r.Steps = []state.StepBoundary{{
		Index:        1,
		Label:        "step\x1b[2J Bearer abcdefghijklmnop",
		Status:       "completed\x1b[31m",
		Commit:       "abc\x1b[2J",
		Source:       "git\x1b[2J",
		SkipReason:   "API_KEY=supersecretvalue",
		ChangedFiles: []state.FileChange{{Path: "src/API_KEY=supersecretvalue.go\x1b[2J", Status: "M\x1b", CommitHash: "def\x1b"}},
		Commits:      []state.Commit{{Hash: "123\x1b", Subject: "fix Bearer abcdefghijklmnop\x1b[2J", Source: "git\x1b", Trigger: "auto\x1b"}},
		SkippedPaths: []string{"skip\x1b[2J password=hunter2"},
	}}
	if err := store.SaveRun(r, 100, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(store.DataDir, "runs", "run-steps.json"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, secret := range []string{"supersecretvalue", "abcdefghijklmnop", "hunter2"} {
		if strings.Contains(text, secret) {
			t.Fatalf("secret %q persisted:\n%s", secret, text)
		}
	}
	if strings.ContainsRune(text, 0x1b) {
		t.Fatalf("escape persisted:\n%s", text)
	}
	loaded, err := store.LoadRun("run-steps")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.PromptHash != r.PromptHash {
		t.Fatalf("approved prompt hash not preserved: got %q want %q", loaded.PromptHash, r.PromptHash)
	}
	if loaded.PromptHash == event.Hash(loaded.Prompt) {
		t.Fatalf("expected redacted prompt to differ from approved prompt hash")
	}
	st := loaded.Steps[0]
	for _, field := range []string{
		loaded.GitEvidenceError, loaded.StepSkipNote, loaded.SessionSource, loaded.SessionUsage.Source,
		st.Label, st.Status, st.Commit, st.Source, st.SkipReason,
		st.ChangedFiles[0].Path, st.ChangedFiles[0].Status, st.ChangedFiles[0].CommitHash,
		st.Commits[0].Hash, st.Commits[0].Subject, st.Commits[0].Source, st.Commits[0].Trigger,
	} {
		if strings.ContainsRune(field, 0x1b) {
			t.Fatalf("escape remained in loaded field: %q", field)
		}
	}
	// Re-saving the loaded run keeps the approved hash stable.
	if err := store.SaveRun(loaded, 100, nil); err != nil {
		t.Fatal(err)
	}
	reloaded, err := store.LoadRun("run-steps")
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.PromptHash != r.PromptHash {
		t.Fatalf("approved prompt hash drifted on reload: %q", reloaded.PromptHash)
	}
}

func TestPruneAccountsForTranscriptsAndOrphans(t *testing.T) {
	store := NewStore(t.TempDir())
	base := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	// Two old tiny runs with large transcripts, one newer run. Disk budget
	// must consider transcript bytes and prune oldest transcripts with runs.
	for i := 0; i < 2; i++ {
		id := NewRunID(base.Add(time.Duration(i) * time.Minute))
		if i == 1 {
			id += "-b"
		}
		r := state.NewRun(id, base.Add(time.Duration(i)*time.Minute))
		if err := store.SaveRun(r, 10, []byte(strings.Repeat("t", 600*1024))); err != nil {
			t.Fatal(err)
		}
	}
	newID := NewRunID(base.Add(3 * time.Minute))
	r := state.NewRun(newID, base.Add(3*time.Minute))
	if err := store.SaveRun(r, 10, nil); err != nil {
		t.Fatal(err)
	}
	// Write an orphan transcript not referenced by any journal.
	_ = os.MkdirAll(filepath.Join(store.DataDir, "transcripts"), 0o700)
	_ = os.WriteFile(filepath.Join(store.DataDir, "transcripts", "orphan.json"), []byte("x"), 0o600)
	if err := store.Prune(Retention{MaxRuns: 10, MaxDiskMB: 1}); err != nil {
		t.Fatal(err)
	}
	runs, _ := store.ListRuns()
	if len(runs) == 0 || runs[0].ID != newID {
		t.Fatalf("newest run pruned: %+v", runs)
	}
	if len(runs) >= 3 {
		t.Fatalf("transcripts ignored by disk retention: %d runs remain", len(runs))
	}
	if _, err := os.Stat(filepath.Join(store.DataDir, "transcripts", "orphan.json")); err == nil {
		t.Fatal("orphan transcript not cleaned")
	}
}

func TestResolvePathsOverrides(t *testing.T) {
	t.Setenv("PROMPTHELM_CONFIG_DIR", "/tmp/cfg-x")
	t.Setenv("PROMPTHELM_DATA_DIR", "/tmp/data-x")
	p := ResolvePaths()
	if p.ConfigDir != "/tmp/cfg-x" || p.DataDir != "/tmp/data-x" {
		t.Fatalf("overrides: %+v", p)
	}
	t.Setenv("PROMPTHELM_CONFIG_DIR", "")
	t.Setenv("PROMPTHELM_DATA_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "/tmp/xdg")
	t.Setenv("XDG_DATA_HOME", "/tmp/xdgd")
	p = ResolvePaths()
	if p.ConfigDir != "/tmp/xdg/prompthelm" || p.DataDir != "/tmp/xdgd/prompthelm" {
		t.Fatalf("xdg: %+v", p)
	}
}

func TestSaveRunSanitizesAllIdentifiersAndNestedData(t *testing.T) {
	store := NewStore(t.TempDir())
	r := state.NewRun("run-fields", time.Now().UTC())
	r.SessionID = "ses-\x1b[2J-secret"
	r.Workspace = "/tmp/work\x1b[31m-red"
	r.Branch = "main\x1b[0m"
	r.BaseHead = "abc\x1b"
	r.Planner = "codex\x1b"
	r.PlannerModel = "model\x1b"
	r.ExecutorModel = "p/m\x1b"
	r.Provider = "prov\x1b"
	r.AgentName = "build\x1b"
	r.Permissions = "standard\x1b"
	r.ResumeOf = "r-old\x1b"
	r.RootAgentID = "executor:build\x1b"
	r.Usage.Source = "provider\x1b"
	r.Events = []event.Event{{
		ID: "e\x1b", RunID: "run\x1b", Type: event.Info, Source: "executor\x1b",
		AgentID: "a\x1b", ParentID: "p\x1b", Name: "n\x1b", Status: "s\x1b",
		Text: "text",
		Data: map[string]any{
			"skip": "keep", // non-string value must survive
			"nested": map[string]any{
				"secret": "API_KEY=supersecretvalue",
				"list":   []any{"Bearer abcdefghijklmnop", map[string]any{"x": "tok\x1b"}},
			},
		},
	}}
	r.Agents = map[string]*state.Agent{
		"a\x1b": {
			ID: "a\x1b", ParentID: "p\x1b", Name: "n\x1b", Role: "role\x1b",
			Task: "task", Status: state.AgentActive, SessionID: "sess\x1b",
			LastTool: "tool\x1b", LastAction: "act\x1b", Blocker: "blk\x1b", Error: "err\x1b",
		},
	}
	r.Tests = []state.TestResult{{Name: "t\x1b", Status: "pass\x1b", Detail: "d\x1b", AgentID: "a\x1b"}}
	r.Commits = []state.Commit{{Hash: "h\x1b", Subject: "s\x1b", Source: "git\x1b"}}
	r.ChangedFiles = []state.FileChange{{Path: "f\x1b", Status: "M\x1b"}}
	r.ApprovalWaits = []state.ApprovalWait{{ID: "w\x1b", AgentID: "a\x1b", Status: "waiting\x1b", Text: "perm\x1b"}}
	if err := store.SaveRun(r, 100, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(store.DataDir, "runs", "run-fields.json"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.ContainsRune(text, 0x1b) {
		t.Fatalf("escape persisted:\n%s", text)
	}
	for _, secret := range []string{"supersecretvalue", "abcdefghijklmnop"} {
		if strings.Contains(text, secret) {
			t.Fatalf("nested secret %q persisted:\n%s", secret, text)
		}
	}
	loaded, err := store.LoadRun("run-fields")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.SessionID == "" || strings.ContainsRune(loaded.SessionID, 0x1b) || loaded.Workspace == "" {
		t.Fatalf("loaded fields not sanitized: %+v", loaded)
	}
	if got := loaded.Events[0].Data["skip"]; got != "keep" {
		t.Fatalf("non-string nested data lost: %#v", got)
	}
	if len(loaded.ApprovalWaits) != 1 || loaded.ApprovalWaits[0].ID == "" || strings.ContainsRune(loaded.ApprovalWaits[0].Text, 0x1b) {
		t.Fatalf("approval waits sanitized: %+v", loaded.ApprovalWaits)
	}
	for id, a := range loaded.Agents {
		if strings.ContainsRune(id, 0x1b) || strings.ContainsRune(a.Role, 0x1b) || strings.ContainsRune(a.SessionID, 0x1b) {
			t.Fatalf("agent not sanitized: key=%q agent=%+v", id, a)
		}
	}
}

func TestSaveRunSanitizesSteeringFieldsAndSummary(t *testing.T) {
	store := NewStore(t.TempDir())
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	r := state.NewRun("run-steer-sanitize", now)
	r.Status = state.StatusFailed
	r.ResumeOf = "run\x1bprev"
	r.FollowUp = "follow-up API_TOKEN=followsecret123\x1b"
	r.Continuation = "fresh\x1b"
	r.ContinuationReason = "model changed API_TOKEN=reasonsecret123"
	r.Summary = &state.RunSummary{
		Status:              "failed\x1b",
		Headline:            "headline API_TOKEN=headlinesecret123\x1b",
		Outcome:             "failed API_TOKEN=outcomesecret123\x1b",
		Usage:               "tokens 5 API_TOKEN=usagesecret123",
		Elapsed:             "12s API_TOKEN=elapsedsecret123\x1b",
		Completed:           []string{"done API_TOKEN=completedsecret123\x1b"},
		Remaining:           []string{"todo API_TOKEN=remainingsecret123"},
		Failed:              []string{"failed API_TOKEN=failedsecret123\x1b"},
		Blocked:             []string{"blocked API_TOKEN=blockedsecret123"},
		Evidence:            []string{"evidence API_TOKEN=evidencesecret123"},
		Commits:             []string{"commit API_TOKEN=commitsecret123"},
		Uncommitted:         []string{"path API_TOKEN=uncommittedsecret123"},
		TestResults:         []string{"go test API_TOKEN=testsecret123\x1b"},
		GitPaths:            []string{"a.go API_TOKEN=gitpathsecret123"},
		NextActions:         []string{"next API_TOKEN=nextsecret123\x1b"},
		RequirementCoverage: "1 tracked API_TOKEN=coverage123",
		Requirements:        []string{"[verified] requirement API_TOKEN=reqline123\x1b"},
		Recovery:            "command API_TOKEN=recovery123\x1b",
		RecoverySteps:       []string{"step API_TOKEN=recoverystep123"},
		SafeRetry:           "retry API_TOKEN=saferetry123",
	}
	r.Requirements = []state.Requirement{{
		ID: "R1\x1b", Text: "requirement API_TOKEN=reqtext123", Kind: "objective", Source: "explicit_brief",
		Status: "verified", Reason: "reason API_TOKEN=reqreason123\x1b",
		Evidence: []state.RequirementEvidence{{Kind: "git", Source: "abc API_TOKEN=reqsource123", Detail: "detail API_TOKEN=reqdetail123\x1b", Status: "committed"}},
	}}
	if err := store.SaveRun(r, 100, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(store.DataDir, "runs", "run-steer-sanitize.json"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.ContainsRune(text, 0x1b) {
		t.Fatalf("control escape persisted:\n%s", text)
	}
	for _, secret := range []string{"followsecret123", "reasonsecret123", "headlinesecret123", "outcomesecret123", "usagesecret123", "elapsedsecret123", "completedsecret123", "remainingsecret123", "failedsecret123", "blockedsecret123", "evidencesecret123", "commitsecret123", "uncommittedsecret123", "testsecret123", "gitpathsecret123", "nextsecret123", "coverage123", "reqline123", "recovery123", "recoverystep123", "saferetry123", "reqtext123", "reqreason123", "reqsource123", "reqdetail123"} {
		if strings.Contains(text, secret) {
			t.Fatalf("secret %q leaked:\n%s", secret, text)
		}
	}
	loaded, err := store.LoadRun("run-steer-sanitize")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.FollowUp == "" || !strings.Contains(loaded.FollowUp, "[REDACTED]") || strings.ContainsRune(loaded.FollowUp, 0x1b) {
		t.Fatalf("follow-up not cleaned: %q", loaded.FollowUp)
	}
	if loaded.ContinuationReason == "" || !strings.Contains(loaded.ContinuationReason, "[REDACTED]") {
		t.Fatalf("continuation reason not cleaned: %q", loaded.ContinuationReason)
	}
	if loaded.Summary == nil {
		t.Fatal("summary lost")
	}
	s := loaded.Summary
	if strings.ContainsRune(s.Headline+s.Outcome+s.Usage+s.Elapsed, 0x1b) || s.Outcome == "" || s.Elapsed == "" || len(s.NextActions) != 1 {
		t.Fatalf("summary fields not cleaned: %+v", s)
	}
	for _, list := range [][]string{s.Completed, s.Remaining, s.Failed, s.Blocked, s.Evidence, s.Commits, s.Uncommitted, s.TestResults, s.GitPaths, s.NextActions, s.Requirements, s.RecoverySteps} {
		for _, v := range list {
			if !strings.Contains(v, "[REDACTED]") || strings.ContainsRune(v, 0x1b) {
				t.Fatalf("summary list entry not cleaned: %q", v)
			}
		}
	}
	if s.Recovery == "" || !strings.Contains(s.Recovery, "[REDACTED]") || s.SafeRetry == "" || !strings.Contains(s.SafeRetry, "[REDACTED]") || s.RequirementCoverage == "" || !strings.Contains(s.RequirementCoverage, "[REDACTED]") {
		t.Fatalf("recovery/requirement summary fields not cleaned: %+v", s)
	}
	if len(loaded.Requirements) != 1 || loaded.Requirements[0].Text == "" || !strings.Contains(loaded.Requirements[0].Text, "[REDACTED]") || strings.ContainsRune(loaded.Requirements[0].ID+loaded.Requirements[0].Reason, 0x1b) {
		t.Fatalf("run requirements not cleaned: %+v", loaded.Requirements)
	}
}

func TestDraftRoundTripBoundsUTF8AndClear(t *testing.T) {
	paths := Paths{ConfigDir: t.TempDir(), DataDir: t.TempDir()}
	if got := LoadDraft(paths); got != "" {
		t.Fatalf("missing draft = %q", got)
	}
	text := "Add café 除法 🚀 support\nwith two lines"
	if err := SaveDraft(paths, text); err != nil {
		t.Fatal(err)
	}
	if got := LoadDraft(paths); got != text {
		t.Fatalf("draft round trip = %q", got)
	}
	info, err := os.Stat(filepath.Join(paths.DataDir, "draft.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("draft mode = %v", info.Mode().Perm())
	}
	// Oversized multi-byte drafts are truncated without splitting a rune.
	big := strings.Repeat("🚀", MaxDraftBytes)
	if err := SaveDraft(paths, big); err != nil {
		t.Fatal(err)
	}
	got := LoadDraft(paths)
	if len(got) == 0 || len(got) > MaxDraftBytes || !utf8.ValidString(got) {
		t.Fatalf("bounded draft len=%d valid=%v", len(got), utf8.ValidString(got))
	}
	if err := SaveDraft(paths, ""); err != nil {
		t.Fatal(err)
	}
	if got := LoadDraft(paths); got != "" {
		t.Fatalf("cleared draft = %q", got)
	}
}
