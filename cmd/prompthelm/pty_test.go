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
	bin := buildTestBinary(t)
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "calc.go"), []byte("package calc\n\nfunc Add(a, b int) int { return a + b }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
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
	s := &ptySession{t: t, ptmx: ptmx, cmd: cmd}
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
			runWants := []string{"TIMELINE", "Evidence", "synthetic"}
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
			s.waitForSince("Run summary", from, 4*time.Second)
			summaryWants := []string{"Completed (observed)", "Remaining / unresolved"}
			waitLabels(from, 4*time.Second, summaryWants...)
			summary := s.output()[from:]
			for _, want := range summaryWants {
				if !strings.Contains(summary, want) {
					t.Fatalf("summary frame missing %q at %dx%d:\n%s", want, size.cols, size.rows, s.tail(2000))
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
