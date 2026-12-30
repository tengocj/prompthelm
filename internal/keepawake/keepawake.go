// Package keepawake manages an optional, owned macOS `caffeinate` process so
// an active PromptHelm workload does not idle-sleep while the terminal stays
// open.
//
// `caffeinate -i` creates kIOPMAssertionTypePreventUserIdleSystemSleep: it
// prevents idle system sleep only. The display may dim/sleep and screen locking
// and authentication continue to work. macOS may still sleep on lid close,
// Apple menu sleep, low battery, thermal protection, or other reasons; closed
// lid operation requires a supported closed-display configuration (typically
// power, an external display, and an external keyboard/mouse).
//
// `caffeinate -w <prompthelm-pid>` exits automatically when PromptHelm exits,
// including unexpected termination, so no helper process or persistent power
// setting is left behind. Stop additionally kills and reaps the child. On other
// platforms Start degrades gracefully and reports why.
package keepawake

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
)

// Guidance explains the mechanism, terminal requirement, and closed-lid limits
// to operators.
const Guidance = "keep-awake prevents idle sleep while the terminal stays open and PromptHelm runs — terminal must stay open; display may sleep and screen lock still work. Closed lid needs macOS closed-display mode (power + external display + external keyboard/mouse); lid-close, low-battery, and thermal sleep still apply. PromptHelm stops its owned caffeinate on quit/stop"

// Controller owns at most one caffeinate child process.
type Controller struct {
	mu       sync.Mutex
	stopMu   sync.Mutex
	GOOS     string
	LookPath func(string) (string, error)
	Command  func(name string, args ...string) *exec.Cmd
	PID      int

	cmd     *exec.Cmd
	done    chan struct{}
	active  bool
	path    string
	lastErr string
}

// New returns a controller bound to the current platform and process.
func New() *Controller {
	return &Controller{
		GOOS:     runtime.GOOS,
		LookPath: exec.LookPath,
		Command:  exec.Command,
		PID:      os.Getpid(),
	}
}

// Active reports whether an owned caffeinate process is currently running.
func (c *Controller) Active() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.active
}

// Path returns the discovered caffeinate executable path, if active/started.
func (c *Controller) Path() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.path
}

// LastError returns the most recent start or unexpected-exit failure (if any).
func (c *Controller) LastError() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastErr
}

// Start launches one owned caffeinate process if not already active. It
// returns true when keep-awake is active and a short operator-facing note.
// Non-macOS hosts and missing caffeinate degrade gracefully.
func (c *Controller) Start() (bool, string) {
	c.stopMu.Lock()
	defer c.stopMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active && c.cmd != nil {
		return true, Guidance
	}
	goos := c.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos != "darwin" {
		c.lastErr = "keep-awake unavailable on " + goos
		return false, "keep-awake unavailable on " + goos + " (work still runs; terminal must stay open)"
	}
	look := c.LookPath
	if look == nil {
		look = exec.LookPath
	}
	path, err := look("caffeinate")
	if err != nil {
		c.lastErr = "caffeinate not found on PATH"
		return false, "keep-awake unavailable (caffeinate not found); terminal must stay open"
	}
	pid := c.PID
	if pid <= 0 {
		pid = os.Getpid()
	}
	cmdFn := c.Command
	if cmdFn == nil {
		cmdFn = exec.Command
	}
	// `-i` prevents idle sleep only; `-w <pid>` makes caffeinate exit with
	// PromptHelm even if cleanup is skipped. Stop additionally kills/reaps it.
	cmd := cmdFn(path, "-i", "-w", strconv.Itoa(pid))
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		c.lastErr = err.Error()
		return false, "keep-awake failed to start caffeinate: " + err.Error()
	}
	done := make(chan struct{})
	c.cmd = cmd
	c.done = done
	c.path = path
	c.active = true
	c.lastErr = ""
	go c.monitor(cmd, done)
	return true, Guidance
}

// monitor reaps the child and clears active state when caffeinate exits on its
// own (for example because the owning process or terminal exited).
func (c *Controller) monitor(cmd *exec.Cmd, done chan struct{}) {
	err := cmd.Wait()
	c.mu.Lock()
	if c.cmd == cmd {
		c.cmd = nil
		c.done = nil
		c.active = false
		switch {
		case err == nil:
			c.lastErr = "caffeinate exited early"
		default:
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				c.lastErr = fmt.Sprintf("caffeinate exited early (status %d)", ee.ExitCode())
			} else {
				c.lastErr = "caffeinate exited early: " + err.Error()
			}
		}
	}
	c.mu.Unlock()
	close(done)
}

// Stop terminates and reaps the owned caffeinate process. It is idempotent,
// synchronized with the monitor goroutine, and safe to call from cleanup paths.
func (c *Controller) Stop() error {
	c.stopMu.Lock()
	defer c.stopMu.Unlock()
	c.mu.Lock()
	cmd := c.cmd
	done := c.done
	c.cmd = nil
	c.done = nil
	c.active = false
	c.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		if done != nil {
			<-done
		}
		return nil
	}
	killErr := cmd.Process.Kill()
	if done != nil {
		<-done
	}
	// A process that already exited (for example because -w observed our
	// parent exit) is not an error for cleanup.
	if killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
		return fmt.Errorf("stop caffeinate: %v", killErr)
	}
	return nil
}

// StatusLine is the operator-facing keep-awake status for queue/settings UI.
func (c *Controller) StatusLine() string {
	if c.Active() {
		return "keep-awake active (owned caffeinate -i) · terminal must stay open · display may sleep; closed lid needs macOS closed-display mode"
	}
	goos := c.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos != "darwin" {
		return "keep-awake unavailable on " + goos + " · terminal must stay open/awake"
	}
	if msg := c.LastError(); msg != "" {
		return "keep-awake off (" + msg + ") · terminal must stay open/awake"
	}
	return "keep-awake off · terminal must stay open/awake"
}
