//go:build unix

package proc

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
)

type lineCollector struct {
	mu     sync.Mutex
	stdout []string
	stderr []string
}

func (c *lineCollector) addStdout(line string) {
	c.mu.Lock()
	c.stdout = append(c.stdout, line)
	c.mu.Unlock()
}

func (c *lineCollector) addStderr(line string) {
	c.mu.Lock()
	c.stderr = append(c.stderr, line)
	c.mu.Unlock()
}

func (c *lineCollector) snapshot() ([]string, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := append([]string(nil), c.stdout...)
	errOut := append([]string(nil), c.stderr...)
	return out, errOut
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestEchoStdin(t *testing.T) {
	input := "hello\nworld\n"
	var col lineCollector
	res := Run(context.Background(), Spec{
		Path:         "/bin/sh",
		Args:         []string{"-c", "cat"},
		Stdin:        []byte(input),
		OnStdoutLine: col.addStdout,
		OnStderrLine: col.addStderr,
	})
	if !res.IsSuccess() {
		t.Fatalf("expected success, got %+v", res)
	}
	if res.ExitCode != 0 || res.Signal != "" || res.Err != nil || res.Cancelled {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.StartedAt.IsZero() || res.EndedAt.Before(res.StartedAt) {
		t.Fatalf("bad timestamps: start=%v end=%v", res.StartedAt, res.EndedAt)
	}
	out, errOut := col.snapshot()
	if !equalStrings(out, []string{"hello", "world"}) {
		t.Fatalf("stdout lines = %q", out)
	}
	if len(errOut) != 0 {
		t.Fatalf("stderr lines = %q", errOut)
	}
	if res.StdoutTail != input {
		t.Fatalf("stdout tail = %q, want %q", res.StdoutTail, input)
	}
	if res.StderrTail != "" {
		t.Fatalf("stderr tail = %q, want empty", res.StderrTail)
	}
	if res.LineCount != 2 {
		t.Fatalf("line count = %d, want 2", res.LineCount)
	}
}

func TestEmptyNonNilStdinGetsEOF(t *testing.T) {
	var col lineCollector
	res := Run(context.Background(), Spec{
		Path:         "/bin/sh",
		Args:         []string{"-c", "cat; echo done"},
		Stdin:        []byte{},
		OnStdoutLine: col.addStdout,
	})
	if !res.IsSuccess() {
		t.Fatalf("expected success, got %+v", res)
	}
	out, _ := col.snapshot()
	if !equalStrings(out, []string{"done"}) {
		t.Fatalf("stdout lines = %q", out)
	}
}

func TestLargeStdinNotReadByChild(t *testing.T) {
	input := make([]byte, 1<<20)
	for i := range input {
		input[i] = 'x'
	}
	start := time.Now()
	var col lineCollector
	res := Run(context.Background(), Spec{
		Path:         "/bin/sh",
		Args:         []string{"-c", "echo ok; sleep 0.05"},
		Stdin:        input,
		OnStdoutLine: col.addStdout,
	})
	if !res.IsSuccess() {
		t.Fatalf("expected success, got %+v", res)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("Run took too long with unread stdin: %v", time.Since(start))
	}
	out, _ := col.snapshot()
	if !equalStrings(out, []string{"ok"}) {
		t.Fatalf("stdout lines = %q", out)
	}
}

func TestNonzeroExit(t *testing.T) {
	var col lineCollector
	res := Run(context.Background(), Spec{
		Path:         "/bin/sh",
		Args:         []string{"-c", "echo oops >&2; exit 7"},
		OnStdoutLine: col.addStdout,
		OnStderrLine: col.addStderr,
	})
	if res.IsSuccess() {
		t.Fatalf("expected failure, got %+v", res)
	}
	if res.ExitCode != 7 {
		t.Fatalf("exit code = %d, want 7 (%+v)", res.ExitCode, res)
	}
	if res.Err != nil {
		t.Fatalf("non-zero exit should not set Err, got %v", res.Err)
	}
	if res.Signal != "" || res.Cancelled {
		t.Fatalf("unexpected signal/cancel: %+v", res)
	}
	out, errOut := col.snapshot()
	if len(out) != 0 || !equalStrings(errOut, []string{"oops"}) {
		t.Fatalf("stdout=%q stderr=%q", out, errOut)
	}
	if res.StderrTail != "oops\n" {
		t.Fatalf("stderr tail = %q", res.StderrTail)
	}
}

func TestLineCallbacksNoTrailingNewlineAndCRLF(t *testing.T) {
	var col lineCollector
	res := Run(context.Background(), Spec{
		Path:         "/bin/sh",
		Args:         []string{"-c", "printf 'first\\r\\nsecond\\n\\nlast-no-newline'"},
		OnStdoutLine: col.addStdout,
	})
	if !res.IsSuccess() {
		t.Fatalf("expected success, got %+v", res)
	}
	out, _ := col.snapshot()
	want := []string{"first", "second", "", "last-no-newline"}
	if !equalStrings(out, want) {
		t.Fatalf("stdout lines = %q, want %q", out, want)
	}
	if res.LineCount != len(want) {
		t.Fatalf("line count = %d, want %d", res.LineCount, len(want))
	}
}

func TestLargeLineChunked(t *testing.T) {
	giant := strings.Repeat("abcdefghij", 500) // 5000 bytes
	input := giant + "\nend"
	const maxLine = 64
	var col lineCollector
	res := Run(context.Background(), Spec{
		Path:         "/bin/sh",
		Args:         []string{"-c", "cat"},
		Stdin:        []byte(input),
		MaxLineBytes: maxLine,
		OnStdoutLine: col.addStdout,
	})
	if !res.IsSuccess() {
		t.Fatalf("expected success, got %+v", res)
	}
	out, _ := col.snapshot()
	if len(out) < 2 {
		t.Fatalf("expected chunked callbacks, got %d", len(out))
	}
	for i, chunk := range out {
		if len(chunk) > maxLine {
			t.Fatalf("chunk %d has %d bytes, max %d", i, len(chunk), maxLine)
		}
	}
	if out[len(out)-1] != "end" {
		t.Fatalf("last callback = %q, want end", out[len(out)-1])
	}
	if got := strings.Join(out[:len(out)-1], ""); got != giant {
		t.Fatalf("reconstructed giant line mismatch: got len %d want len %d", len(got), len(giant))
	}
	if res.LineCount != len(out) {
		t.Fatalf("line count = %d, callbacks = %d", res.LineCount, len(out))
	}
}

func TestLargeLineWithoutTrailingNewline(t *testing.T) {
	giant := strings.Repeat("z", 1000)
	const maxLine = 33
	var col lineCollector
	res := Run(context.Background(), Spec{
		Path:         "/bin/sh",
		Args:         []string{"-c", "cat"},
		Stdin:        []byte(giant),
		MaxLineBytes: maxLine,
		OnStdoutLine: col.addStdout,
	})
	if !res.IsSuccess() {
		t.Fatalf("expected success, got %+v", res)
	}
	out, _ := col.snapshot()
	var b strings.Builder
	for _, chunk := range out {
		if len(chunk) > maxLine {
			t.Fatalf("chunk too large: %d", len(chunk))
		}
		b.WriteString(chunk)
	}
	if b.String() != giant {
		t.Fatalf("reconstructed line mismatch: got %d want %d", b.Len(), len(giant))
	}
}

func TestTailTruncation(t *testing.T) {
	res := Run(context.Background(), Spec{
		Path:         "/bin/sh",
		Args:         []string{"-c", "printf '0123456789abcdef'; printf 'ABCDEFGHIJKLMNOP' >&2"},
		MaxTailBytes: 8,
	})
	if !res.IsSuccess() {
		t.Fatalf("expected success, got %+v", res)
	}
	if res.StdoutTail != "89abcdef" {
		t.Fatalf("stdout tail = %q, want %q", res.StdoutTail, "89abcdef")
	}
	if res.StderrTail != "IJKLMNOP" {
		t.Fatalf("stderr tail = %q, want %q", res.StderrTail, "IJKLMNOP")
	}
}

func TestTailUTF8Boundary(t *testing.T) {
	res := Run(context.Background(), Spec{
		Path:         "/bin/sh",
		Args:         []string{"-c", "printf 'éaé'"},
		MaxTailBytes: 4,
	})
	if !res.IsSuccess() {
		t.Fatalf("expected success, got %+v", res)
	}
	if !utf8.ValidString(res.StdoutTail) {
		t.Fatalf("tail is not valid UTF-8: %q", res.StdoutTail)
	}
	if res.StdoutTail != "aé" {
		t.Fatalf("stdout tail = %q, want %q", res.StdoutTail, "aé")
	}
}

func TestStdoutStderrConcurrentCallbacks(t *testing.T) {
	outSeen := make(chan struct{})
	errSeen := make(chan struct{})
	var timedOut atomic.Bool
	waitFor := func(other <-chan struct{}) {
		select {
		case <-other:
		case <-time.After(2 * time.Second):
			timedOut.Store(true)
		}
	}
	res := Run(context.Background(), Spec{
		Path: "/bin/sh",
		Args: []string{"-c", "echo out; echo err >&2"},
		OnStdoutLine: func(string) {
			close(outSeen)
			waitFor(errSeen)
		},
		OnStderrLine: func(string) {
			close(errSeen)
			waitFor(outSeen)
		},
	})
	if !res.IsSuccess() {
		t.Fatalf("expected success, got %+v", res)
	}
	if timedOut.Load() {
		t.Fatal("stdout and stderr callbacks did not run concurrently")
	}
	if res.LineCount != 2 {
		t.Fatalf("line count = %d, want 2", res.LineCount)
	}
}

func TestStdoutStderrStress(t *testing.T) {
	var col lineCollector
	const n = 200
	script := "i=0; while [ $i -lt 200 ]; do echo out$i; echo err$i >&2; i=$((i+1)); done"
	res := Run(context.Background(), Spec{
		Path:         "/bin/sh",
		Args:         []string{"-c", script},
		OnStdoutLine: col.addStdout,
		OnStderrLine: col.addStderr,
	})
	if !res.IsSuccess() {
		t.Fatalf("expected success, got %+v", res)
	}
	out, errOut := col.snapshot()
	if len(out) != n || len(errOut) != n {
		t.Fatalf("got %d stdout lines, %d stderr lines, want %d each", len(out), len(errOut), n)
	}
	if res.LineCount != 2*n {
		t.Fatalf("line count = %d, want %d", res.LineCount, 2*n)
	}
	if out[0] != "out0" || out[n-1] != "out199" || errOut[0] != "err0" || errOut[n-1] != "err199" {
		t.Fatalf("unexpected stream contents: first out=%q last out=%q first err=%q last err=%q",
			out[0], out[n-1], errOut[0], errOut[n-1])
	}
}

func TestCancellationKillsProcessTree(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var grandPID atomic.Int64
	var childPID, childPGID atomic.Int64
	var col lineCollector

	start := time.Now()
	res := Run(ctx, Spec{
		Path:        "/bin/sh",
		Args:        []string{"-c", "trap '' INT TERM; sleep 30 & echo $!; wait"},
		CancelGrace: 100 * time.Millisecond,
		OnStart: func(pid, pgid int) {
			childPID.Store(int64(pid))
			childPGID.Store(int64(pgid))
		},
		OnStdoutLine: func(line string) {
			col.addStdout(line)
			if pid, err := strconv.Atoi(strings.TrimSpace(line)); err == nil && pid > 1 {
				if grandPID.CompareAndSwap(0, int64(pid)) {
					cancel()
				}
			}
		},
	})
	elapsed := time.Since(start)
	if !res.Cancelled {
		t.Fatalf("expected Cancelled, got %+v", res)
	}
	if res.TimedOut {
		t.Fatalf("expected TimedOut=false, got %+v", res)
	}
	if res.ExitCode != -1 {
		t.Fatalf("exit code = %d, want -1", res.ExitCode)
	}
	if res.Signal != "killed" {
		t.Fatalf("signal = %q, want killed (%+v)", res.Signal, res)
	}
	if res.IsSuccess() || res.Err != nil {
		t.Fatalf("unexpected success/err: %+v", res)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("cancellation took too long: %v", elapsed)
	}
	pid := int(childPID.Load())
	pgid := int(childPGID.Load())
	gpid := int(grandPID.Load())
	if pid <= 1 || pgid <= 1 {
		t.Fatalf("bad child pid/pgid: pid=%d pgid=%d", pid, pgid)
	}
	if pgid != pid {
		t.Fatalf("expected pgid == pid, got pid=%d pgid=%d", pid, pgid)
	}
	if gpid <= 1 {
		t.Fatalf("did not capture grandchild pid, lines=%v", res.StdoutTail)
	}
	if err := syscall.Kill(gpid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("grandchild %d still exists: kill(0) err=%v", gpid, err)
	}
	if err := syscall.Kill(-pgid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("process group %d still exists: kill(0) err=%v", pgid, err)
	}
}

func TestContextTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	var started atomic.Bool
	start := time.Now()
	res := Run(ctx, Spec{
		Path:        "/bin/sh",
		Args:        []string{"-c", "sleep 30"},
		CancelGrace: 50 * time.Millisecond,
		OnStart: func(pid, pgid int) {
			started.Store(pid > 1 && pgid > 1)
		},
	})
	if !started.Load() {
		t.Fatal("OnStart did not report a valid pid/pgid")
	}
	if !res.Cancelled || !res.TimedOut {
		t.Fatalf("expected Cancelled and TimedOut, got %+v", res)
	}
	if res.ExitCode != -1 || res.Signal == "" {
		t.Fatalf("expected signalled exit, got %+v", res)
	}
	if res.Err != nil {
		t.Fatalf("expected Err=nil, got %v", res.Err)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatalf("timeout cancellation took too long: %v", time.Since(start))
	}
}

func TestStartFailure(t *testing.T) {
	res := Run(context.Background(), Spec{
		Path: "/definitely/not/a/real/binary",
	})
	if res.Err == nil {
		t.Fatalf("expected start error, got %+v", res)
	}
	if res.IsSuccess() || res.ExitCode != -1 || res.Cancelled || res.Signal != "" {
		t.Fatalf("unexpected start failure result: %+v", res)
	}
	if res.StartedAt.IsZero() || res.EndedAt.Before(res.StartedAt) {
		t.Fatalf("bad timestamps: %+v", res)
	}
}

func TestAlreadyCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var started atomic.Bool
	res := Run(ctx, Spec{
		Path: "/bin/sh",
		Args: []string{"-c", "echo should-not-run"},
		OnStart: func(pid, pgid int) {
			started.Store(true)
		},
	})
	if !res.Cancelled || res.IsSuccess() {
		t.Fatalf("expected cancelled failure, got %+v", res)
	}
	if res.ExitCode != -1 {
		t.Fatalf("exit code = %d, want -1", res.ExitCode)
	}
	if started.Load() {
		t.Fatal("process should not be started when ctx is already cancelled")
	}
	if !errors.Is(res.Err, context.Canceled) {
		t.Fatalf("Err = %v, want context.Canceled", res.Err)
	}
}

func TestNormalExitLeavesBackgroundSurvivor(t *testing.T) {
	var grandPID atomic.Int64
	start := time.Now()
	res := Run(context.Background(), Spec{
		Path: "/bin/sh",
		Args: []string{"-c", "sleep 30 & echo $!"},
		OnStdoutLine: func(line string) {
			if pid, err := strconv.Atoi(strings.TrimSpace(line)); err == nil && pid > 1 {
				grandPID.Store(int64(pid))
			}
		},
	})
	elapsed := time.Since(start)
	if !res.IsSuccess() {
		t.Fatalf("expected success, got %+v", res)
	}
	if res.Cancelled || res.ExitCode != 0 || res.Signal != "" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("normal exit with background job took too long: %v", elapsed)
	}
	pid := int(grandPID.Load())
	if pid <= 1 {
		t.Fatalf("did not capture background pid, tail=%q", res.StdoutTail)
	}
	defer func() {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}()
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("background survivor %d was killed on normal exit: %v", pid, err)
	}
}

func TestRaceSafeCallbacksAcrossRuns(t *testing.T) {
	var mu sync.Mutex
	totalLines := 0
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cb := func(string) {
				mu.Lock()
				totalLines++
				mu.Unlock()
			}
			res := Run(context.Background(), Spec{
				Path:         "/bin/sh",
				Args:         []string{"-c", "echo a; echo b >&2; echo c; echo d >&2"},
				OnStdoutLine: cb,
				OnStderrLine: cb,
			})
			if !res.IsSuccess() || res.LineCount != 4 {
				t.Errorf("unexpected result: %+v", res)
			}
		}()
	}
	wg.Wait()
	if totalLines != 16 {
		t.Fatalf("total lines = %d, want 16", totalLines)
	}
}
