package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/state"
)

var (
	testBinOnce sync.Once
	testBin     string
	testBinErr  error
)

func buildTestBinary(t *testing.T) string {
	t.Helper()
	testBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "prompthelm-pty-bin-*")
		if err != nil {
			testBinErr = err
			return
		}
		bin := filepath.Join(dir, "prompthelm")
		cmd := exec.Command("go", "build", "-o", bin, ".")
		out, err := cmd.CombinedOutput()
		if err != nil {
			testBinErr = fmt.Errorf("go build: %v\n%s", err, out)
			return
		}
		testBin = bin
	})
	if testBinErr != nil {
		t.Fatal(testBinErr)
	}
	return testBin
}

type ptySession struct {
	t    *testing.T
	ptmx *os.File
	cmd  *exec.Cmd
	root string
	ws   string

	mu  sync.Mutex
	buf bytes.Buffer
}

func startPTYSession(t *testing.T, cols, rows uint16) *ptySession {
	return startPTYSessionEnv(t, cols, rows, nil)
}

// ptyBaseEnv returns the current environment with terminal-autodetection
// variables removed so PTY tests exercise the same startup path as a plain
// terminal that never answers OSC background queries. Extra entries override
// or add to the result.
func ptyBaseEnv(extra []string) []string {
	drop := map[string]bool{
		"CI": true, "NO_COLOR": true, "COLORFGBG": true,
		"PROMPTHELM_DARK_BACKGROUND": true, "TERM": true, "COLORTERM": true,
	}
	var env []string
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if !drop[key] {
			env = append(env, kv)
		}
	}
	env = append(env, "TERM=xterm-256color", "COLORTERM=truecolor")
	return append(env, extra...)
}

func startPTYSessionEnv(t *testing.T, cols, rows uint16, extraEnv []string) *ptySession {
	t.Helper()
	return startPTYSessionArgs(t, cols, rows, []string{"--demo"}, extraEnv)
}

func startPTYSessionArgs(t *testing.T, cols, rows uint16, args, extraEnv []string) *ptySession {
	t.Helper()
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "calc.go"), []byte("package calc\n\nfunc Add(a, b int) int { return a + b }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return startPTYSessionAt(t, cols, rows, args, extraEnv, ws, t.TempDir())
}

// startPTYSessionAt runs the built binary in a PTY against a caller-provided
// workspace and config/data root. Provider PTY flows use it with isolated
// temporary Git workspaces and saved settings.
func startPTYSessionAt(t *testing.T, cols, rows uint16, args, extraEnv []string, ws, root string) *ptySession {
	t.Helper()
	bin := buildTestBinary(t)
	cmd := exec.Command(bin, append(append([]string{}, args...), "--dir", ws)...)
	env := []string{
		"PROMPTHELM_CONFIG_DIR=" + filepath.Join(root, "cfg"),
		"PROMPTHELM_DATA_DIR=" + filepath.Join(root, "data"),
	}
	cmd.Env = ptyBaseEnv(append(env, extraEnv...))
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: rows, Cols: cols})
	if err != nil {
		t.Fatalf("pty start: %v", err)
	}
	s := &ptySession{t: t, ptmx: ptmx, cmd: cmd, root: root, ws: ws}
	go func() {
		b := make([]byte, 8192)
		for {
			n, err := ptmx.Read(b)
			if n > 0 {
				s.mu.Lock()
				s.buf.Write(b[:n])
				s.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = ptmx.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})
	return s
}

func (s *ptySession) output() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func (s *ptySession) waitFor(sub string, timeout time.Duration) {
	s.t.Helper()
	s.waitForSince(sub, 0, timeout)
}

func (s *ptySession) waitForSince(sub string, from int, timeout time.Duration) {
	s.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		out := s.output()
		if from < 0 || from > len(out) {
			from = 0
		}
		if strings.Contains(out[from:], sub) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	s.t.Fatalf("timed out waiting for %q; output tail:\n%s", sub, s.tail(2000))
}

// waitForSummarySection waits for a newly opened summary frame, then scrolls
// the summary when the requested section is below the viewport. A transient
// status row shrinks the body at small sizes, so the top frame can omit later
// sections until the status clears or the user scrolls. screenFrom must be
// captured before the key that opens the summary so matches cannot come from
// an earlier screen.
func (s *ptySession) waitForSummarySection(screenFrom int, timeout time.Duration, section string) string {
	s.t.Helper()
	s.waitForSince("Run summary", screenFrom, timeout)
	s.waitForSince("Completed (observed)", screenFrom, timeout)
	out := s.output()
	if screenFrom < 0 || screenFrom > len(out) {
		screenFrom = 0
	}
	if !strings.Contains(out[screenFrom:], section) {
		navFrom := len(out)
		s.send(" ") // pgdown scrolls the summary viewport
		s.waitForSince(section, navFrom, timeout)
	}
	out = s.output()
	if screenFrom > len(out) {
		screenFrom = 0
	}
	return out[screenFrom:]
}

func (s *ptySession) tail(n int) string {
	out := s.output()
	if len(out) > n {
		out = out[len(out)-n:]
	}
	// Make escapes visible enough for diagnostics.
	return strings.ReplaceAll(out, "\x1b", "\\e")
}

func (s *ptySession) send(keys string) {
	s.t.Helper()
	if _, err := s.ptmx.Write([]byte(keys)); err != nil {
		s.t.Fatalf("pty write: %v", err)
	}
}

func (s *ptySession) waitExit(timeout time.Duration) int {
	s.t.Helper()
	done := make(chan error, 1)
	go func() { done <- s.cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			return 0
		}
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		s.t.Fatalf("wait: %v", err)
	case <-time.After(timeout):
		s.t.Fatalf("process did not exit in %v; output tail:\n%s", timeout, s.tail(2000))
	}
	return -1
}

func TestPTYGuidedDemoFlowMultipleSizes(t *testing.T) {
	if testing.Short() {
		t.Skip("pty integration test")
	}
	sizes := []struct {
		cols, rows uint16
	}{
		{80, 24},
		{120, 40},
		{64, 20},
		{250, 32},
	}
	for _, size := range sizes {
		t.Run(fmt.Sprintf("%dx%d", size.cols, size.rows), func(t *testing.T) {
			s := startPTYSession(t, size.cols, size.rows)
			waitLabels := func(from int, timeout time.Duration, wants ...string) {
				t.Helper()
				for _, want := range wants {
					s.waitForSince(want, from, timeout)
				}
			}
			s.waitFor("What should we build?", 5*time.Second)
			homeWants := []string{"Offline guided demo", "ctrl+k palette", "ctrl+o context"}
			waitLabels(0, 5*time.Second, homeWants...)
			home := s.output()
			for _, want := range homeWants {
				if !strings.Contains(home, want) {
					t.Fatalf("home frame missing %q at %dx%d:\n%s", want, size.cols, size.rows, s.tail(2000))
				}
			}
			s.send("\r")
			s.waitFor("planner needs a little context", 5*time.Second)
			questionWants := []string{"Your answer", "enter send answer", "esc cancel"}
			waitLabels(0, 5*time.Second, questionWants...)
			questions := s.output()
			for _, want := range questionWants {
				if !strings.Contains(questions, want) {
					t.Fatalf("questions frame missing %q at %dx%d:\n%s", want, size.cols, size.rows, s.tail(2000))
				}
			}
			s.send("Use table tests and handle division by zero.\r")
			s.waitFor("Review the execution brief", 5*time.Second)
			briefWants := []string{"a approve", "e edit", "esc cancel"}
			waitLabels(0, 5*time.Second, briefWants...)
			brief := s.output()
			for _, want := range briefWants {
				if !strings.Contains(brief, want) {
					t.Fatalf("brief frame missing %q at %dx%d:\n%s", want, size.cols, size.rows, s.tail(2000))
				}
			}
			s.send("a")
			s.waitFor("Approve execution", 5*time.Second)
			approvalWants := []string{"Destination model", "Setup mode", "approval", "enter approve & run", "esc brief"}
			waitLabels(0, 5*time.Second, approvalWants...)
			approval := s.output()
			for _, want := range approvalWants {
				if !strings.Contains(approval, want) {
					t.Fatalf("approval frame missing %q at %dx%d:\n%s", want, size.cols, size.rows, s.tail(2000))
				}
			}
			s.send("\r")
			s.waitFor("Run completed", 6*time.Second)
			runWants := []string{
				"TIMELINE", "Evidence", "synthetic",
				"Active agents", "Background jobs (separate", "Approval waits (separate",
			}
			if size.cols >= 80 {
				runWants = append(runWants, "Inactive agents")
			}
			waitLabels(0, 6*time.Second, runWants...)
			runFrame := s.output()
			for _, want := range runWants {
				if !strings.Contains(strings.ToLower(runFrame), strings.ToLower(want)) {
					t.Fatalf("run frame missing %q at %dx%d:\n%s", want, size.cols, size.rows, s.tail(2000))
				}
			}
			// End-of-run summary opens from the run view and distinguishes
			// observed completion from remaining/unresolved evidence.
			from := len(s.output())
			s.send("s")
			summaryWants := []string{"Completed (observed)", "Remaining / unresolved"}
			summary := s.waitForSummarySection(from, 4*time.Second, "Remaining / unresolved")
			for _, want := range summaryWants {
				if !strings.Contains(summary, want) {
					t.Fatalf("summary frame missing %q at %dx%d:\n%s", want, size.cols, size.rows, s.tail(2000))
				}
			}
			from = len(s.output())
			s.send("\r")
			s.waitForSince("TIMELINE", from, 3*time.Second)

			// The demo run evolves root work, spawns nested children, waits on
			// and resolves an approval blocker, recovers from a failed test
			// pass, and finishes with a distinct follow-up session.
			runs := loadPTYRuns(t, filepath.Join(s.root, "data"))
			var original state.Run
			foundOriginal := false
			for _, r := range runs {
				if r.Status == state.StatusCompleted && r.ResumeOf == "" {
					original = r
					foundOriginal = true
				}
			}
			if !foundOriginal {
				t.Fatalf("demo run missing from saved runs: %+v", runs)
			}
			if original.Agents[original.RootAgentID] == nil ||
				!strings.Contains(original.Agents[original.RootAgentID].Task, "verify recovery") {
				t.Fatalf("demo root task did not evolve: %+v", original.Agents[original.RootAgentID])
			}
			if len(original.Agents) < 4 {
				t.Fatalf("demo nested/background agents missing: %+v", original.Agents)
			}
			sawAsked, sawReplied, sawPass, sawFail := false, false, false, false
			for _, e := range original.Events {
				switch e.Type {
				case event.PermissionAsked:
					sawAsked = true
				case event.PermissionReplied:
					sawReplied = true
				case event.TestResult:
					if strings.Contains(e.Status, "pass") {
						sawPass = true
					}
					if strings.Contains(e.Status, "fail") {
						sawFail = true
					}
				}
			}
			if !sawAsked || !sawReplied || !sawPass || !sawFail || original.PermissionDenied {
				t.Fatalf("demo blocker/recovery evidence incomplete: asked=%v replied=%v pass=%v fail=%v denied=%v",
					sawAsked, sawReplied, sawPass, sawFail, original.PermissionDenied)
			}
			originalPrompt, originalApproval := original.Prompt, original.ApprovalHash

			// Follow-up flow: u opens steering, typing plus enter refines the
			// brief, a opens approval with reset provenance, enter launches.
			from = len(s.output())
			s.send("u")
			s.waitForSince("Follow up ·", from, 4*time.Second)
			from = len(s.output())
			s.send("Make the zero guard return an explicit error\r")
			s.waitForSince("Review the execution brief", from, 4*time.Second)
			for _, want := range []string{"Follow up of " + original.ID, "Original follow-up:", "Approval reset"} {
				s.waitForSince(want, from, 4*time.Second)
			}
			from = len(s.output())
			s.send("a")
			s.waitForSince("Approve execution", from, 4*time.Second)
			from = len(s.output())
			s.send("\r")
			s.waitForSince("Run completed", from, 6*time.Second)
			from = len(s.output())
			s.send("s")
			summary = s.waitForSummarySection(from, 4*time.Second, "Remaining / unresolved")
			for _, want := range []string{"Completed (observed)", "Remaining / unresolved"} {
				if !strings.Contains(summary, want) {
					t.Fatalf("follow-up summary frame missing %q at %dx%d:\n%s", want, size.cols, size.rows, s.tail(2000))
				}
			}

			runs = loadPTYRuns(t, filepath.Join(s.root, "data"))
			var cont state.Run
			foundCont := false
			for _, r := range runs {
				if r.ResumeOf == original.ID {
					cont = r
					foundCont = true
				}
			}
			if !foundCont {
				t.Fatalf("demo follow-up run missing from saved runs: %+v", runs)
			}
			if cont.Status != state.StatusCompleted || cont.ID == original.ID || cont.FollowUp == "" ||
				!strings.Contains(cont.Prompt, "Start a fresh continuation") {
				t.Fatalf("demo follow-up provenance wrong: %+v", cont)
			}
			if len(cont.Agents) < 2 || len(cont.Tests) == 0 || !strings.Contains(cont.Tests[0].Status, "pass") {
				t.Fatalf("demo follow-up nested verification missing: agents=%d tests=%+v", len(cont.Agents), cont.Tests)
			}
			if len(cont.Steps) < 2 {
				t.Fatalf("demo follow-up steps missing: %+v", cont.Steps)
			}
			sawFollowUp := false
			for _, e := range cont.Events {
				if strings.Contains(e.Text, "demo follow-up") {
					sawFollowUp = true
					break
				}
			}
			if !sawFollowUp {
				t.Fatalf("demo follow-up script events missing: %d events", len(cont.Events))
			}
			for _, r := range runs {
				if r.ID == original.ID && (r.Prompt != originalPrompt || r.ApprovalHash != originalApproval || r.Status != state.StatusCompleted) {
					t.Fatalf("original demo run mutated by follow-up: %+v", r)
				}
			}

			from = len(s.output())
			s.send("\r")
			s.waitForSince("TIMELINE", from, 3*time.Second)
			s.send("\x03")
			code := s.waitExit(4 * time.Second)
			if code != 0 {
				t.Fatalf("exit code=%d", code)
			}
			out := s.output()
			if !strings.Contains(out, "\x1b[?1049h") || !strings.Contains(out, "\x1b[?1049l") {
				t.Fatalf("alt screen enter/leave sequences missing (terminal not restored)")
			}
			if !strings.Contains(out, "\x1b[?25h") {
				t.Fatalf("cursor show sequence missing on exit")
			}
		})
	}
}

func TestPTYResizeRunAndSummaryFrames(t *testing.T) {
	if testing.Short() {
		t.Skip("pty integration test")
	}
	s := startPTYSession(t, 80, 24)
	s.waitFor("What should we build?", 5*time.Second)
	s.send("\r")
	s.waitFor("planner needs a little context", 5*time.Second)
	s.send("Use table tests and handle division by zero.\r")
	s.waitFor("Review the execution brief", 5*time.Second)
	s.send("a")
	s.waitFor("Approve execution", 5*time.Second)
	s.send("\r")
	s.waitFor("Run completed", 6*time.Second)

	resize := func(cols, rows uint16, want string) {
		t.Helper()
		from := len(s.output())
		if err := pty.Setsize(s.ptmx, &pty.Winsize{Rows: rows, Cols: cols}); err != nil {
			t.Fatalf("resize pty: %v", err)
		}
		if err := s.cmd.Process.Signal(syscall.SIGWINCH); err != nil {
			t.Fatalf("signal SIGWINCH: %v", err)
		}
		s.waitForSince(want, from, 3*time.Second)
	}
	for _, sz := range []struct{ cols, rows uint16 }{{64, 20}, {120, 40}, {250, 32}, {80, 24}, {64, 20}} {
		resize(sz.cols, sz.rows, "TIMELINE")
	}

	from := len(s.output())
	s.send("s")
	s.waitForSince("Run summary", from, 4*time.Second)
	for _, sz := range []struct{ cols, rows uint16 }{{250, 32}, {120, 40}, {80, 24}, {64, 20}, {250, 32}} {
		resize(sz.cols, sz.rows, "Completed (observed)")
	}
	// Pinned bottom summary remains usable after resizing back to narrow.
	resize(64, 20, "Run summary")
	s.send("\x1b[F")
	from = len(s.output())
	if err := pty.Setsize(s.ptmx, &pty.Winsize{Rows: 32, Cols: 250}); err != nil {
		t.Fatalf("resize pty: %v", err)
	}
	if err := s.cmd.Process.Signal(syscall.SIGWINCH); err != nil {
		t.Fatalf("signal SIGWINCH: %v", err)
	}
	s.waitForSince("Actions", from, 3*time.Second)
	from = len(s.output())
	s.send("\r")
	s.waitForSince("TIMELINE", from, 3*time.Second)
	s.send("\x03")
	if code := s.waitExit(4 * time.Second); code != 0 {
		t.Fatalf("exit code=%d", code)
	}
	out := s.output()
	if !strings.Contains(out, "\x1b[?1049h") || !strings.Contains(out, "\x1b[?1049l") || !strings.Contains(out, "\x1b[?25h") {
		t.Fatalf("terminal restore sequences missing after resize flow; tail:\n%s", s.tail(1500))
	}
}

func TestPTYQuitFromHomeRestoresTerminal(t *testing.T) {
	if testing.Short() {
		t.Skip("pty integration test")
	}
	s := startPTYSession(t, 80, 24)
	s.waitFor("What should we build?", 5*time.Second)
	s.send("\x03")
	if code := s.waitExit(3 * time.Second); code != 0 {
		t.Fatalf("exit code=%d", code)
	}
	out := s.output()
	if !strings.Contains(out, "\x1b[?1049l") || !strings.Contains(out, "\x1b[?25h") {
		t.Fatalf("terminal restore missing after quit; tail:\n%s", s.tail(1500))
	}
}

// TestPTYStartupWithoutTerminalResponse guards the startup hang where
// Bubble Tea's package initializer asked termenv for the terminal background
// and waited five seconds for an OSC reply that a plain PTY never sends.
func TestPTYStartupWithoutTerminalResponse(t *testing.T) {
	if testing.Short() {
		t.Skip("pty integration test")
	}
	start := time.Now()
	s := startPTYSession(t, 80, 24)
	s.waitFor("What should we build?", 2*time.Second)
	if elapsed := time.Since(start); elapsed > 2500*time.Millisecond {
		t.Fatalf("startup took %v; likely blocked on terminal background probe", elapsed)
	}
	out := s.output()
	if strings.Contains(out, "\x1b]11;?") || strings.Contains(out, "\x1b[6n") {
		t.Fatalf("startup emitted terminal status query:\n%s", s.tail(800))
	}
	s.send("\x03")
	if code := s.waitExit(3 * time.Second); code != 0 {
		t.Fatalf("exit code=%d", code)
	}
}

func TestPTYDocumentedLaunchFlags(t *testing.T) {
	if testing.Short() {
		t.Skip("pty integration test")
	}
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"screen-help", []string{"--screen", "help", "--no-color"}, []string{"PromptHelm help"}},
		{"screen-settings", []string{"--screen", "settings", "--no-color"}, []string{"Settings"}},
		{"screen-connect", []string{"--screen", "connect", "--no-color"}, []string{"Connect a planner"}},
		{"demo-interactive", []string{"demo", "--interactive"}, []string{"What should we build?", "Offline guided demo"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := startPTYSessionArgs(t, 80, 24, tc.args, nil)
			for _, want := range tc.want {
				s.waitFor(want, 5*time.Second)
			}
			s.send("\x03")
			if code := s.waitExit(3 * time.Second); code != 0 {
				t.Fatalf("exit code=%d", code)
			}
			out := s.output()
			if !strings.Contains(out, "\x1b[?1049h") || !strings.Contains(out, "\x1b[?1049l") || !strings.Contains(out, "\x1b[?25h") {
				t.Fatalf("terminal restore sequences missing for %v; tail:\n%s", tc.args, s.tail(1200))
			}
			noColor := false
			for _, a := range tc.args {
				if a == "--no-color" {
					noColor = true
				}
			}
			if noColor && (strings.Contains(out, "\x1b[38;") || strings.Contains(out, "\x1b[48;")) {
				t.Fatalf("--no-color output contained color SGR sequences for %v; tail:\n%s", tc.args, s.tail(1200))
			}
		})
	}
}

func TestPTYResizeHelpAndRestore(t *testing.T) {
	if testing.Short() {
		t.Skip("pty integration test")
	}
	s := startPTYSession(t, 80, 24)
	s.waitFor("What should we build?", 5*time.Second)
	for _, sz := range []struct{ cols, rows uint16 }{{120, 40}, {250, 32}, {64, 20}, {80, 24}} {
		from := len(s.output())
		if err := pty.Setsize(s.ptmx, &pty.Winsize{Rows: sz.rows, Cols: sz.cols}); err != nil {
			t.Fatalf("resize pty: %v", err)
		}
		if err := s.cmd.Process.Signal(syscall.SIGWINCH); err != nil {
			t.Fatalf("signal SIGWINCH: %v", err)
		}
		s.waitForSince("What should we build?", from, 3*time.Second)
	}
	from := len(s.output())
	if err := pty.Setsize(s.ptmx, &pty.Winsize{Rows: 20, Cols: 64}); err != nil {
		t.Fatalf("resize pty: %v", err)
	}
	if err := s.cmd.Process.Signal(syscall.SIGWINCH); err != nil {
		t.Fatalf("signal SIGWINCH: %v", err)
	}
	s.waitForSince("What should we build?", from, 3*time.Second)

	from = len(s.output())
	s.send("\x0b") // ctrl+k opens palette
	s.waitForSince("Command palette", from, 3*time.Second)
	s.send("\x1b")
	s.send("\x15") // ctrl+u clears the prefilled demo task
	from = len(s.output())
	s.send("/help\r")
	s.waitForSince("PromptHelm help", from, 3*time.Second)
	from = len(s.output())
	s.send("\x1b[F") // end: jump to the bottom of help
	s.waitForSince("Evidence", from, 3*time.Second)
	s.send("\x1b")
	from = len(s.output())
	s.waitForSince("What should we build?", from, 3*time.Second)
	s.send("\x03")
	if code := s.waitExit(3 * time.Second); code != 0 {
		t.Fatalf("exit code=%d", code)
	}
	out := s.output()
	if strings.Contains(out, "\x1b]11;?") || strings.Contains(out, "\x1b[6n") {
		t.Fatalf("unexpected terminal status query:\n%s", s.tail(800))
	}
	if !strings.Contains(out, "\x1b[?1049h") || !strings.Contains(out, "\x1b[?1049l") || !strings.Contains(out, "\x1b[?25h") {
		t.Fatalf("terminal restore sequences missing after resize/help flow; tail:\n%s", s.tail(1500))
	}
}
