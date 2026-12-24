package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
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
