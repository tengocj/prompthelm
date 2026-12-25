package executor

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const fakeOpencodeScript = `#!/bin/sh
cmd="$1"
if [ -n "$cmd" ]; then shift; fi
case "$cmd" in
  session)
    if [ "${1:-}" = "list" ]; then
      if [ -n "${FAKE_ARGS_FILE:-}" ]; then
        printf '%s\n' "session" "$@" > "$FAKE_ARGS_FILE"
      fi
      if [ -n "${FAKE_ERROR:-}" ]; then
        printf '%s\n' "$FAKE_ERROR" >&2
        exit "${FAKE_EXIT:-1}"
      fi
      if [ -n "${FAKE_SLEEP:-}" ]; then
        sleep "$FAKE_SLEEP"
      fi
      cat "${FAKE_LIST_FILE:-/dev/null}"
      exit "${FAKE_EXIT:-0}"
    fi
    if [ "${1:-}" = "export" ]; then
      if [ -n "${FAKE_ARGS_FILE:-}" ]; then
        printf '%s\n' "session" "$@" > "$FAKE_ARGS_FILE"
      fi
      if [ -n "${FAKE_ERROR:-}" ]; then
        printf '%s\n' "$FAKE_ERROR" >&2
        exit "${FAKE_EXIT:-1}"
      fi
      if [ -n "${FAKE_EXPORT_SLEEP:-}" ]; then
        sleep "$FAKE_EXPORT_SLEEP"
      fi
      cat "${FAKE_EXPORT_FILE:-/dev/null}"
      exit "${FAKE_EXIT:-0}"
    fi
    ;;
  serve)
    port=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --port) shift; port="${1:-}"; shift ;;
        *) shift ;;
      esac
    done
    if [ -n "${FAKE_SERVE_PID_FILE:-}" ]; then
      printf '%s\n' "$$" > "$FAKE_SERVE_PID_FILE"
    fi
    if [ "${FAKE_SERVE_EXIT:-0}" = "1" ]; then
      printf '%s\n' "${FAKE_SERVE_ERROR:-serve failed}" >&2
      exit 1
    fi
    if [ "${FAKE_SERVE_NO_URL:-0}" != "1" ]; then
      printf 'opencode server listening on http://127.0.0.1:%s\n' "$port"
    fi
    if [ -n "${FAKE_SERVE_PASSWORD:-}" ]; then
      printf 'server password %s\n' "$FAKE_SERVE_PASSWORD"
    fi
    if [ "${FAKE_SERVE_STUBBORN:-0}" = "1" ]; then
      trap '' TERM
    fi
    while :; do
      sleep 1
    done
    ;;
esac
exit 0
`

func installFakeOpencode(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode")
	if err := os.WriteFile(path, []byte(fakeOpencodeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func writeTempFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.TrimRight(string(data), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("parse pid %q: %v", string(data), err)
	}
	return pid
}

func waitProcessGone(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d still alive (kill(0) err=%v)", pid, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestParseSessionsArray(t *testing.T) {
	ws := t.TempDir()
	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "ws-link")
	if err := os.Symlink(ws, link); err != nil {
		t.Fatal(err)
	}
	fixture := `INFO loading sessions
[
  {"id":"s1","title":"First","directory":"` + ws + `","parentID":"root","updated":1700000000000,"tokens":{"input":10,"output":20,"reasoning":5,"cache":{"read":3,"write":2}},"cost":0.0123},
  {"id":"s2","title":"Second","location":{"directory":"` + link + `"},"parent_id":"p1","updatedAt":"2024-01-02T03:04:05Z","tokens":{"input":1,"output":2}},
  {"id":"s3","title":"Other","directory":"/elsewhere","updated":1699999999000},
  {"id":"s4","title":"No dir","updated":1700000001000}
]`
	got, err := ParseSessions([]byte(fixture), ws)
	if err != nil {
		t.Fatalf("ParseSessions: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d sessions, want 2: %+v", len(got), got)
	}
	if got[0].ID != "s2" || got[1].ID != "s1" {
		t.Fatalf("order = %s,%s; want s2,s1", got[0].ID, got[1].ID)
	}
	if got[0].ParentID != "p1" || !got[0].UpdatedAt.Equal(time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Fatalf("s2 fields: %+v", got[0])
	}
	if got[0].Directory == "" || got[0].InputTokens != 1 || got[0].OutputTokens != 2 {
		t.Fatalf("s2 usage/directory: %+v", got[0])
	}
	s1 := got[1]
	if s1.Title != "First" || s1.ParentID != "root" || s1.InputTokens != 10 || s1.OutputTokens != 20 || s1.ReasoningTokens != 5 || s1.CacheReadTokens != 3 || s1.CacheWriteTokens != 2 || s1.CostUSD != 0.0123 {
		t.Fatalf("s1 fields: %+v", s1)
	}
	if !s1.UpdatedAt.Equal(time.UnixMilli(1700000000000).UTC()) {
		t.Fatalf("s1 updated = %v", s1.UpdatedAt)
	}
	if !got[0].ScopeVerified || !s1.ScopeVerified {
		t.Fatalf("workspace scope not verified: %+v %+v", got[0], s1)
	}
}

func TestParseSessionsWrappersDedupAndTies(t *testing.T) {
	fixture := `{"data":[
	  {"id":"dup","title":"old","updated":1000000000000},
	  {"id":"dup","title":"new","updated":1700000000000},
	  {"id":"tieA","title":"A","updated":1600000000000},
	  {"id":"tieB","title":"B","updated":1600000000000},
	  {"id":"old","title":"Old","updated":1500000000000}
	]}`
	got, err := ParseSessions([]byte(fixture), "")
	if err != nil {
		t.Fatalf("ParseSessions data: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("got %d sessions, want 4", len(got))
	}
	if got[0].ID != "dup" || got[0].Title != "new" {
		t.Fatalf("dedup/newest failed: %+v", got[0])
	}
	if got[1].ID != "tieA" || got[2].ID != "tieB" {
		t.Fatalf("stable tie order failed: %s,%s", got[1].ID, got[2].ID)
	}
	if got[3].ID != "old" {
		t.Fatalf("oldest = %+v", got[3])
	}

	wrapped := "\x1b[32m{\"sessions\":[{\"id\":\"w1\",\"title\":\"Wrapped\"}]}\x1b[0m"
	got, err = ParseSessions([]byte(wrapped), "")
	if err != nil || len(got) != 1 || got[0].ID != "w1" || got[0].Title != "Wrapped" {
		t.Fatalf("sessions wrapper: got=%+v err=%v", got, err)
	}

	empty, err := ParseSessions([]byte("not json at all"), "")
	if err == nil {
		t.Fatalf("invalid JSON should error, got %+v", empty)
	}
	blank, err := ParseSessions([]byte("  \n"), "")
	if err != nil || len(blank) != 0 || blank == nil {
		t.Fatalf("blank input: got=%#v err=%v", blank, err)
	}
}

func TestDiscoverSessionsArgsAndScope(t *testing.T) {
	installFakeOpencode(t)
	ws := t.TempDir()
	argsFile := filepath.Join(t.TempDir(), "args.txt")
	listFile := filepath.Join(t.TempDir(), "list.json")
	t.Setenv("FAKE_ARGS_FILE", argsFile)
	t.Setenv("FAKE_LIST_FILE", listFile)
	fixture := `[
	  {"id":"in-ws","title":"Workspace","directory":"` + ws + `","updated":1700000000000},
	  {"id":"via-dotdot","title":"Clean","directory":"` + filepath.Join(ws, "sub", "..") + `","updated":1700000001000},
	  {"id":"no-dir","title":"Missing dir","updated":1700000002000},
	  {"id":"other","title":"Other","directory":"/some/other/place","updated":1700000003000}
	]`
	if err := os.WriteFile(listFile, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := DiscoverSessions(context.Background(), ws, 7)
	if err != nil {
		t.Fatalf("DiscoverSessions: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d sessions, want 2: %+v", len(got), got)
	}
	if got[0].ID != "via-dotdot" || got[1].ID != "in-ws" {
		t.Fatalf("order/filter: %+v", got)
	}
	args := readLines(t, argsFile)
	want := []string{"session", "list", "--format", "json", "--max-count", "7"}
	if strings.Join(args, "|") != strings.Join(want, "|") {
		t.Fatalf("args = %v, want %v", args, want)
	}

	if err := os.WriteFile(listFile, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		limit int
		want  string
	}{
		{0, "20"},
		{-5, "20"},
		{1, "1"},
		{100, "100"},
		{250, "100"},
	}
	for _, tc := range cases {
		got, err := DiscoverSessions(context.Background(), ws, tc.limit)
		if err != nil {
			t.Fatalf("limit %d: %v", tc.limit, err)
		}
		if len(got) != 0 || got == nil {
			t.Fatalf("empty result for limit %d = %#v", tc.limit, got)
		}
		args := readLines(t, argsFile)
		if len(args) < 6 || args[4] != "--max-count" || args[5] != tc.want {
			t.Fatalf("limit %d args = %v, want max-count %s", tc.limit, args, tc.want)
		}
	}
}

func TestDiscoverSessionsErrors(t *testing.T) {
	t.Run("missing CLI", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		_, err := DiscoverSessions(context.Background(), t.TempDir(), 5)
		if err == nil || !strings.Contains(err.Error(), "opencode not found") {
			t.Fatalf("missing CLI err = %v", err)
		}
	})
	t.Run("nonzero exit sanitized", func(t *testing.T) {
		installFakeOpencode(t)
		t.Setenv("FAKE_ERROR", "boom token=supersecret123")
		t.Setenv("FAKE_EXIT", "3")
		_, err := DiscoverSessions(context.Background(), t.TempDir(), 5)
		if err == nil {
			t.Fatal("expected error")
		}
		msg := err.Error()
		if !strings.Contains(msg, "session list failed") || !strings.Contains(msg, "boom") {
			t.Fatalf("err = %q", msg)
		}
		if strings.Contains(msg, "supersecret123") || !strings.Contains(msg, "[REDACTED]") {
			t.Fatalf("error not redacted: %q", msg)
		}
	})
	t.Run("context timeout", func(t *testing.T) {
		installFakeOpencode(t)
		t.Setenv("FAKE_SLEEP", "5")
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := DiscoverSessions(ctx, t.TempDir(), 5)
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("timeout err = %v", err)
		}
		if time.Since(start) > 5*time.Second {
			t.Fatalf("cancellation took too long: %v", time.Since(start))
		}
	})
}

func TestFetchSession(t *testing.T) {
	installFakeOpencode(t)
	ws := t.TempDir()
	argsFile := filepath.Join(t.TempDir(), "args.txt")
	exportFile := filepath.Join(t.TempDir(), "export.json")
	t.Setenv("FAKE_ARGS_FILE", argsFile)
	t.Setenv("FAKE_EXPORT_FILE", exportFile)
	fixture := `{
	  "info": {
	    "id": "ses_abc",
	    "title": "Nested session",
	    "location": {"directory": "` + ws + `"},
	    "parentID": "parent_1",
	    "time": {"updated": 1700000000123},
	    "cost": 0.42,
	    "tokens": {"input": 100, "output": 50, "reasoning": 7, "cache": {"read": 10, "write": 3}}
	  },
	  "messages": [
	    {"id": "msg_1", "time": {"created": 1700000000000}, "text": "hello", "type": "assistant"},
	    {"id": "msg_2", "time": {"created": 1700000000001}, "text": "world", "type": "assistant"}
	  ]
	}`
	if err := os.WriteFile(exportFile, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := FetchSession(context.Background(), ws, "ses_abc")
	if err != nil {
		t.Fatalf("FetchSession: %v", err)
	}
	if info.ID != "ses_abc" || info.Title != "Nested session" || info.Directory != ws || info.ParentID != "parent_1" {
		t.Fatalf("fields: %+v", info)
	}
	if info.InputTokens != 100 || info.OutputTokens != 50 || info.ReasoningTokens != 7 || info.CacheReadTokens != 10 || info.CacheWriteTokens != 3 || info.CostUSD != 0.42 {
		t.Fatalf("usage fields: %+v", info)
	}
	if !info.UpdatedAt.Equal(time.UnixMilli(1700000000123).UTC()) {
		t.Fatalf("updated = %v", info.UpdatedAt)
	}
	if info.Source != "export" {
		t.Fatalf("source = %q", info.Source)
	}
	args := readLines(t, argsFile)
	if strings.Join(args, "|") != "session|export|ses_abc" {
		t.Fatalf("args = %v", args)
	}

	// Fallback ID is tolerated when the directory is verified.
	if err := os.WriteFile(exportFile, []byte(`{"info":{"title":"No id","directory":"`+ws+`","tokens":{"input":4}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err = FetchSession(context.Background(), ws, "ses_fallback")
	if err != nil {
		t.Fatalf("fallback export: %v", err)
	}
	if info.ID != "ses_fallback" || info.Title != "No id" || info.InputTokens != 4 || info.Directory != ws || !info.ScopeVerified {
		t.Fatalf("fallback fields: %+v", info)
	}
	// Missing directory cannot be verified as workspace-scoped.
	if err := os.WriteFile(exportFile, []byte(`{"info":{"title":"No dir","tokens":{"input":4}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := FetchSession(context.Background(), ws, "ses_nodir"); err == nil || !strings.Contains(err.Error(), "no directory") {
		t.Fatalf("missing directory err = %v", err)
	}

	// Different workspace is rejected.
	if err := os.WriteFile(exportFile, []byte(`{"id":"ses_other","info":{"title":"Other","directory":"/different/workspace"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = FetchSession(context.Background(), ws, "ses_other")
	if err == nil || !strings.Contains(err.Error(), "scoped to another workspace") {
		t.Fatalf("workspace mismatch err = %v", err)
	}

	// Real v2 API shape wraps the session object in {"data": ...}.
	if err := os.WriteFile(exportFile, []byte(`{"data":{"info":{"id":"ses_data","title":"Wrapped","location":{"directory":"`+ws+`"},"time":{"updated":1700000000456},"cost":0.5,"tokens":{"input":11,"output":12}},"messages":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err = FetchSession(context.Background(), ws, "ses_data")
	if err != nil {
		t.Fatalf("data wrapper export: %v", err)
	}
	if info.ID != "ses_data" || info.Title != "Wrapped" || info.Directory != ws || !info.ScopeVerified ||
		info.InputTokens != 11 || info.OutputTokens != 12 || info.CostUSD != 0.5 ||
		!info.UpdatedAt.Equal(time.UnixMilli(1700000000456).UTC()) {
		t.Fatalf("data wrapper fields: %+v", info)
	}
}

func TestFetchSessionValidationAndErrors(t *testing.T) {
	installFakeOpencode(t)
	ws := t.TempDir()
	argsFile := filepath.Join(t.TempDir(), "args.txt")
	t.Setenv("FAKE_ARGS_FILE", argsFile)
	for _, id := range []string{"", "   ", "-dash", "bad\nid", "bad\tid", "bad\x7fid", "bad id", "bad/id", "a..b", " ses"} {
		if err := os.Remove(argsFile); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if _, err := FetchSession(context.Background(), ws, id); err == nil {
			t.Fatalf("session ID %q should be rejected", id)
		}
		if _, err := os.Stat(argsFile); err == nil {
			t.Fatalf("session ID %q ran a command", id)
		}
	}

	t.Run("export failure", func(t *testing.T) {
		installFakeOpencode(t)
		t.Setenv("FAKE_ERROR", "export exploded")
		t.Setenv("FAKE_EXIT", "2")
		_, err := FetchSession(context.Background(), t.TempDir(), "ses_x")
		if err == nil || !strings.Contains(err.Error(), "export failed") || !strings.Contains(err.Error(), "export exploded") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("export timeout", func(t *testing.T) {
		installFakeOpencode(t)
		t.Setenv("FAKE_EXPORT_SLEEP", "5")
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		_, err := FetchSession(ctx, t.TempDir(), "ses_x")
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("timeout err = %v", err)
		}
	})
}

func TestFetchSessionHTTP(t *testing.T) {
	ws := t.TempDir()
	pathCh := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pathCh <- r.URL.EscapedPath()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"info":{"id":"ses_http-id","title":"HTTP session","directory":"`+ws+`","updated":1700000000000,"cost":1.5,"tokens":{"input":5,"output":6,"reasoning":1,"cache":{"read":2,"write":3}}},"messages":[]}`)
	}))
	defer srv.Close()

	info, err := FetchSessionHTTPForWorkspace(context.Background(), srv.URL+"/", ws, "ses_http-id")
	if err != nil {
		t.Fatalf("FetchSessionHTTPForWorkspace: %v", err)
	}
	if got := <-pathCh; got != "/api/session/ses_http-id" {
		t.Fatalf("escaped path = %q", got)
	}
	if info.ID != "ses_http-id" || info.Title != "HTTP session" || info.Directory != ws || info.Source != "api" || !info.ScopeVerified {
		t.Fatalf("fields: %+v", info)
	}
	if info.InputTokens != 5 || info.OutputTokens != 6 || info.ReasoningTokens != 1 || info.CacheReadTokens != 2 || info.CacheWriteTokens != 3 || info.CostUSD != 1.5 {
		t.Fatalf("usage: %+v", info)
	}
	if !info.UpdatedAt.Equal(time.UnixMilli(1700000000000).UTC()) {
		t.Fatalf("updated = %v", info.UpdatedAt)
	}

	if _, err := FetchSessionHTTP(context.Background(), srv.URL, "-bad"); err == nil {
		t.Fatal("invalid session ID should be rejected")
	}

	t.Run("non-2xx", func(t *testing.T) {
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "no such session")
		}))
		defer bad.Close()
		_, err := FetchSessionHTTP(context.Background(), bad.URL, "ses_missing")
		if err == nil || !strings.Contains(err.Error(), "HTTP 404") || !strings.Contains(err.Error(), "no such session") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("oversized", func(t *testing.T) {
		big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, strings.Repeat("x", sessionOutputLimit+8))
		}))
		defer big.Close()
		_, err := FetchSessionHTTP(context.Background(), big.URL, "ses_big")
		if err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		var wg sync.WaitGroup
		wg.Add(1)
		slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer wg.Done()
			<-r.Context().Done()
		}))
		defer slow.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancel()
		_, err := FetchSessionHTTP(ctx, slow.URL, "ses_slow")
		if err == nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("timeout err = %v", err)
		}
		wg.Wait()
	})
}

func TestFetchSessionHTTPAuthAndDataEnvelope(t *testing.T) {
	ws := t.TempDir()
	const password = "test-server-pass"
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		user, pass, ok := r.BasicAuth()
		if !ok || user != "opencode" || pass != password {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"_tag":"UnauthorizedError","message":"Authentication required"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":{"info":{"id":"ses_auth","title":"Auth session","location":{"directory":"`+ws+`"},"time":{"updated":1700000000789},"cost":0.75,"tokens":{"input":21,"output":22,"reasoning":3,"cache":{"read":4,"write":5}}},"messages":[]}}`)
	}))
	defer srv.Close()

	if _, err := FetchSessionHTTPForWorkspace(context.Background(), srv.URL, ws, "ses_auth"); err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("unauthenticated err = %v", err)
	}
	t.Setenv("OPENCODE_PASSWORD", password)
	info, err := FetchSessionHTTPForWorkspace(context.Background(), srv.URL, ws, "ses_auth")
	if err != nil {
		t.Fatalf("env auth fetch: %v", err)
	}
	if !strings.HasPrefix(gotAuth, "Basic ") {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if info.ID != "ses_auth" || info.Title != "Auth session" || info.Directory != ws || !info.ScopeVerified || info.Source != "api" ||
		info.InputTokens != 21 || info.OutputTokens != 22 || info.ReasoningTokens != 3 || info.CacheReadTokens != 4 || info.CacheWriteTokens != 5 ||
		info.CostUSD != 0.75 || !info.UpdatedAt.Equal(time.UnixMilli(1700000000789).UTC()) {
		t.Fatalf("auth data envelope fields: %+v", info)
	}

	// Explicit password works without environment variables and takes precedence.
	t.Setenv("OPENCODE_PASSWORD", "")
	t.Setenv("OPENCODE_SERVER_PASSWORD", "")
	info, err = FetchSessionHTTPWithPassword(context.Background(), srv.URL, "ses_auth", password)
	if err != nil {
		t.Fatalf("explicit auth fetch: %v", err)
	}
	if info.ID != "ses_auth" {
		t.Fatalf("explicit auth fields: %+v", info)
	}
	if _, err := FetchSessionHTTPWithPassword(context.Background(), srv.URL, "ses_auth", "wrong"); err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("wrong password err = %v", err)
	}
	// OPENCODE_SERVER_PASSWORD is the CLI's fallback env name.
	t.Setenv("OPENCODE_SERVER_PASSWORD", password)
	if info, err = FetchSessionHTTP(context.Background(), srv.URL, "ses_auth"); err != nil || info.ID != "ses_auth" {
		t.Fatalf("server password env fetch: info=%+v err=%v", info, err)
	}
}

func TestStartOwnedServerPasswordAndAuth(t *testing.T) {
	installFakeOpencode(t)
	const password = "owned-serve-pass"
	t.Setenv("FAKE_SERVE_PASSWORD", password)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv, err := StartOwnedServer(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("StartOwnedServer: %v", err)
	}
	defer func() { _ = srv.Close() }()
	if srv.Password != password {
		t.Fatalf("Password = %q, want %q", srv.Password, password)
	}

	// A real-like auth server verifies the owned server helper sends its password.
	ws := t.TempDir()
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "opencode" || pass != srv.Password {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"data":{"info":{"id":"ses_owned","title":"Owned","location":{"directory":"`+ws+`"},"time":{"updated":1700000000999},"tokens":{"input":8,"output":9}}}}`)
	}))
	defer authSrv.Close()
	srv.URL = authSrv.URL
	info, err := srv.FetchSession(context.Background(), ws, "ses_owned")
	if err != nil {
		t.Fatalf("OwnedServer.FetchSession: %v", err)
	}
	if info.ID != "ses_owned" || info.Title != "Owned" || info.Directory != ws || !info.ScopeVerified || info.InputTokens != 8 || info.OutputTokens != 9 {
		t.Fatalf("owned fetch fields: %+v", info)
	}
}

func TestStartOwnedServerAndClose(t *testing.T) {
	installFakeOpencode(t)
	ws := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "serve.pid")
	t.Setenv("FAKE_SERVE_PID_FILE", pidFile)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv, err := StartOwnedServer(ctx, ws)
	if err != nil {
		t.Fatalf("StartOwnedServer: %v", err)
	}
	if !strings.HasPrefix(srv.URL, "http://127.0.0.1:") {
		t.Fatalf("URL = %q", srv.URL)
	}
	port, err := strconv.Atoi(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	if err != nil || port <= 0 {
		t.Fatalf("URL port invalid: %q", srv.URL)
	}
	pid := readPID(t, pidFile)
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("serve process %d not alive: %v", pid, err)
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	waitProcessGone(t, pid, 2*time.Second)
}

func TestOwnedServerCloseStubborn(t *testing.T) {
	installFakeOpencode(t)
	pidFile := filepath.Join(t.TempDir(), "serve.pid")
	t.Setenv("FAKE_SERVE_PID_FILE", pidFile)
	t.Setenv("FAKE_SERVE_STUBBORN", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv, err := StartOwnedServer(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("StartOwnedServer: %v", err)
	}
	pid := readPID(t, pidFile)
	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	waitProcessGone(t, pid, 2*time.Second)
}

func TestStartOwnedServerErrorsAndReap(t *testing.T) {
	t.Run("missing CLI", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		_, err := StartOwnedServer(context.Background(), t.TempDir())
		if err == nil || !strings.Contains(err.Error(), "opencode not found") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("exits early", func(t *testing.T) {
		installFakeOpencode(t)
		pidFile := filepath.Join(t.TempDir(), "serve.pid")
		t.Setenv("FAKE_SERVE_PID_FILE", pidFile)
		t.Setenv("FAKE_SERVE_EXIT", "1")
		t.Setenv("FAKE_SERVE_ERROR", "serve boom token=supersecret123")
		_, err := StartOwnedServer(context.Background(), t.TempDir())
		if err == nil || !strings.Contains(err.Error(), "exited before becoming ready") || !strings.Contains(err.Error(), "serve boom") {
			t.Fatalf("err = %v", err)
		}
		if strings.Contains(err.Error(), "supersecret123") || !strings.Contains(err.Error(), "[REDACTED]") {
			t.Fatalf("error not redacted: %v", err)
		}
		pid := readPID(t, pidFile)
		waitProcessGone(t, pid, 2*time.Second)
	})
	t.Run("context timeout reaps process", func(t *testing.T) {
		installFakeOpencode(t)
		pidFile := filepath.Join(t.TempDir(), "serve.pid")
		t.Setenv("FAKE_SERVE_PID_FILE", pidFile)
		t.Setenv("FAKE_SERVE_NO_URL", "1")
		// Allow enough time for the shell fake to launch and write its PID
		// even under the race detector; the child never announces a URL.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := StartOwnedServer(ctx, t.TempDir())
		if err == nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
		pid := readPID(t, pidFile)
		waitProcessGone(t, pid, 3*time.Second)
	})
}

func TestWithOwnedServer(t *testing.T) {
	installFakeOpencode(t)
	pidFile := filepath.Join(t.TempDir(), "serve.pid")
	t.Setenv("FAKE_SERVE_PID_FILE", pidFile)
	sentinel := errors.New("callback failed")
	called := false
	err := WithOwnedServer(context.Background(), t.TempDir(), func(baseURL string) error {
		called = true
		if !strings.HasPrefix(baseURL, "http://127.0.0.1:") {
			t.Errorf("baseURL = %q", baseURL)
		}
		return sentinel
	})
	if !called {
		t.Fatal("callback not called")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("joined err = %v", err)
	}
	waitProcessGone(t, readPID(t, pidFile), 2*time.Second)

	err = WithOwnedServer(context.Background(), t.TempDir(), nil)
	if err != nil {
		t.Fatalf("nil callback err = %v", err)
	}
	waitProcessGone(t, readPID(t, pidFile), 2*time.Second)
}
