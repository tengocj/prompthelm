package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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
	t.Helper()
	bin := buildTestBinary(t)
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "calc.go"), []byte("package calc\n\nfunc Add(a, b int) int { return a + b }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	cmd := exec.Command(bin, "--demo", "--dir", ws)
	cmd.Env = append(os.Environ(),
		"PROMPTHELM_CONFIG_DIR="+filepath.Join(root, "cfg"),
		"PROMPTHELM_DATA_DIR="+filepath.Join(root, "data"),
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
	)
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
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(s.output(), sub) {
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
			s.waitFor("What should we build?", 5*time.Second)
			s.send("\r")
			s.waitFor("planner needs a little context", 5*time.Second)
			s.send("Use table tests and handle division by zero.\r")
			s.waitFor("Review the execution brief", 5*time.Second)
			s.send("a")
			s.waitFor("Approve execution", 5*time.Second)
			s.send("\r")
			s.waitFor("Run completed", 6*time.Second)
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
