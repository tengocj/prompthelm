// Package proc runs subprocesses with argument arrays, stdin, bounded line
// streaming, output tails, and process-group cancellation.
package proc

import (
	"context"
	"time"
)

// Spec describes one subprocess invocation.
type Spec struct {
	Path         string
	Args         []string
	Dir          string
	Stdin        []byte
	Env          []string // nil means inherit the current environment
	MaxLineBytes int
	MaxTailBytes int
	CancelGrace  time.Duration
	OnStdoutLine func(line string)
	OnStderrLine func(line string)
	OnStart      func(pid, pgid int)
}

// Result describes the observed outcome of a subprocess.
type Result struct {
	StartedAt  time.Time
	EndedAt    time.Time
	ExitCode   int
	Signal     string
	Cancelled  bool
	TimedOut   bool
	StdoutTail string
	StderrTail string
	LineCount  int
	Err        error
}

// IsSuccess reports whether the process exited with status 0 without
// cancellation.
func (r Result) IsSuccess() bool { return r.Err == nil && !r.Cancelled && r.ExitCode == 0 }

// Run executes the process and waits for it to finish. Cancelling ctx sends
// SIGINT to the process group, then escalates to SIGTERM and SIGKILL.
func Run(ctx context.Context, s Spec) Result {
	return run(ctx, s)
}
