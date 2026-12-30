package keepawake

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNonDarwinDegradesGracefully(t *testing.T) {
	c := &Controller{GOOS: "linux", LookPath: func(string) (string, error) {
		t.Fatal("lookup should not run off darwin")
		return "", nil
	}}
	active, note := c.Start()
	if active || !strings.Contains(note, "unavailable on linux") || !strings.Contains(note, "terminal") {
		t.Fatalf("active=%v note=%q", active, note)
	}
	if err := c.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if !strings.Contains(c.StatusLine(), "unavailable on linux") {
		t.Fatalf("status: %q", c.StatusLine())
	}
}

func TestMissingCaffeinateDegradesGracefully(t *testing.T) {
	c := &Controller{GOOS: "darwin", LookPath: func(string) (string, error) {
		return "", os.ErrNotExist
	}}
	active, note := c.Start()
	if active || !strings.Contains(note, "caffeinate not found") || !strings.Contains(note, "terminal") {
		t.Fatalf("active=%v note=%q", active, note)
	}
	if c.LastError() == "" {
		t.Fatal("expected last error")
	}
}

func TestStartOwnsProcessAndStopReaps(t *testing.T) {
	path, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("sleep binary unavailable")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "caffeinate")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec "+path+" 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	c := &Controller{
		GOOS: "darwin",
		LookPath: func(name string) (string, error) {
			if name != "caffeinate" {
				t.Fatalf("lookup %q", name)
			}
			return script, nil
		},
		PID: os.Getpid(),
	}
	active, note := c.Start()
	if !active || !strings.Contains(note, "terminal must stay open") {
		t.Fatalf("active=%v note=%q", active, note)
	}
	if !c.Active() || c.Path() != script {
		t.Fatalf("controller not active: %+v", c)
	}
	// Start is idempotent and never leaks a second child.
	active2, _ := c.Start()
	if !active2 {
		t.Fatal("second start should keep active")
	}
	// Let the script exec.
	time.Sleep(30 * time.Millisecond)
	if err := c.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if c.Active() {
		t.Fatal("still active after stop")
	}
	if err := c.Stop(); err != nil {
		t.Fatalf("idempotent stop: %v", err)
	}
	if !strings.Contains(Guidance, "terminal stays open") {
		t.Fatalf("guidance: %q", Guidance)
	}
}

func TestStartFailureReported(t *testing.T) {
	c := &Controller{
		GOOS:     "darwin",
		LookPath: func(string) (string, error) { return "/nonexistent/caffeinate", nil },
	}
	active, note := c.Start()
	if active || !strings.Contains(note, "failed to start") {
		t.Fatalf("active=%v note=%q", active, note)
	}
}

func TestUnexpectedChildExitClearsActiveAndRecordsStatus(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "caffeinate")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 7\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	c := &Controller{
		GOOS: "darwin",
		LookPath: func(string) (string, error) {
			return script, nil
		},
		PID: os.Getpid(),
	}
	active, note := c.Start()
	if !active || !strings.Contains(note, "terminal must stay open") {
		t.Fatalf("active=%v note=%q", active, note)
	}
	// Child exec/exit can be delayed under heavily parallel test suites; wait
	// generously so this asserts monitor behavior rather than scheduler speed.
	deadline := time.Now().Add(15 * time.Second)
	for c.Active() {
		if time.Now().After(deadline) {
			t.Fatalf("early child exit left controller active (lastErr=%q)", c.LastError())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := c.LastError(); !strings.Contains(err, "exited early") || !strings.Contains(err, "status 7") {
		t.Fatalf("early exit lastErr=%q", err)
	}
	if status := c.StatusLine(); !strings.Contains(status, "caffeinate exited early") {
		t.Fatalf("status after early exit=%q", status)
	}
	// Stop after an unexpected exit is a clean no-op.
	if err := c.Stop(); err != nil {
		t.Fatalf("stop after early exit: %v", err)
	}
	if err := c.Stop(); err != nil {
		t.Fatalf("idempotent stop after early exit: %v", err)
	}
	// A second Start launches a fresh owned process cleanly.
	active, _ = c.Start()
	if !active || !c.Active() {
		t.Fatalf("restart after early exit failed: active=%v c=%+v", active, c)
	}
	deadline = time.Now().Add(15 * time.Second)
	for c.Active() {
		if time.Now().After(deadline) {
			t.Fatal("restarted fake child did not exit")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStartUsesIdleOnlyAssertionBoundToOwningPID(t *testing.T) {
	var gotName string
	var gotArgs []string
	c := &Controller{
		GOOS: "darwin",
		LookPath: func(name string) (string, error) {
			return "/usr/bin/caffeinate", nil
		},
		Command: func(name string, args ...string) *exec.Cmd {
			gotName = name
			gotArgs = append([]string(nil), args...)
			// Sleep long enough to observe the controller as active, then stop.
			return exec.Command("sleep", "30")
		},
		PID: 4242,
	}
	active, note := c.Start()
	lowerNote := strings.ToLower(note)
	if !active || !strings.Contains(lowerNote, "terminal must stay open") || !strings.Contains(lowerNote, "closed lid") || !strings.Contains(lowerNote, "display may sleep") {
		t.Fatalf("active=%v note=%q", active, note)
	}
	if gotName != "/usr/bin/caffeinate" {
		t.Fatalf("command name=%q", gotName)
	}
	if strings.Join(gotArgs, " ") != "-i -w 4242" {
		t.Fatalf("caffeinate args=%v want -i -w 4242", gotArgs)
	}
	status := c.StatusLine()
	if !strings.Contains(status, "caffeinate -i") || !strings.Contains(status, "display may sleep") || !strings.Contains(status, "closed lid") {
		t.Fatalf("status lacks idle/closed-lid details: %q", status)
	}
	if err := c.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
}
