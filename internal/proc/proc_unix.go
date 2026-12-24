//go:build unix

package proc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	defaultMaxLineBytes = 4 << 20
	defaultMaxTailBytes = 64 << 10
	defaultCancelGrace  = 2 * time.Second

	terminateGrace     = time.Second
	normalDrainGrace   = 200 * time.Millisecond
	stubbornDrainGrace = time.Second
	stragglerKillWait  = 500 * time.Millisecond
	readBufferSize     = 32 << 10
)

func run(ctx context.Context, s Spec) Result {
	started := time.Now()
	res := Result{StartedAt: started, ExitCode: -1}

	if ctx == nil {
		ctx = context.Background()
	}
	maxLine := s.MaxLineBytes
	if maxLine <= 0 {
		maxLine = defaultMaxLineBytes
	}
	maxTail := s.MaxTailBytes
	if maxTail <= 0 {
		maxTail = defaultMaxTailBytes
	}
	cancelGrace := s.CancelGrace
	if cancelGrace <= 0 {
		cancelGrace = defaultCancelGrace
	}

	if err := ctx.Err(); err != nil {
		res.EndedAt = time.Now()
		res.Cancelled = true
		res.TimedOut = errors.Is(err, context.DeadlineExceeded)
		res.Err = err
		return res
	}

	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		res.EndedAt = time.Now()
		res.Err = err
		return res
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		closeFile(stdoutR)
		closeFile(stdoutW)
		res.EndedAt = time.Now()
		res.Err = err
		return res
	}
	var stdinR, stdinW *os.File
	if s.Stdin != nil {
		stdinR, stdinW, err = os.Pipe()
		if err != nil {
			closeFile(stdoutR)
			closeFile(stdoutW)
			closeFile(stderrR)
			closeFile(stderrW)
			res.EndedAt = time.Now()
			res.Err = err
			return res
		}
	}

	cmd := exec.Command(s.Path, s.Args...)
	cmd.Dir = s.Dir
	if s.Env != nil {
		cmd.Env = s.Env
	} else {
		cmd.Env = os.Environ()
	}
	if stdinR != nil {
		cmd.Stdin = stdinR
	}
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		closeFile(stdoutR)
		closeFile(stdoutW)
		closeFile(stderrR)
		closeFile(stderrW)
		closeFile(stdinR)
		closeFile(stdinW)
		res.EndedAt = time.Now()
		res.Err = err
		return res
	}

	// The child inherited the other ends; close our copies of the write ends
	// (and the read end of stdin).
	closeFile(stdoutW)
	closeFile(stderrW)
	closeFile(stdinR)

	pid := cmd.Process.Pid
	pgid := pid
	if s.OnStart != nil {
		s.OnStart(pid, pgid)
	}

	var stdinDone chan struct{}
	if stdinW != nil {
		stdinDone = make(chan struct{})
		data := s.Stdin
		w := stdinW
		go func() {
			defer close(stdinDone)
			if len(data) > 0 {
				_, _ = io.Copy(w, bytes.NewReader(data))
			}
			_ = w.Close()
		}()
	}

	var lineCount atomic.Int64
	stdoutTail := newTailBuffer(maxTail)
	stderrTail := newTailBuffer(maxTail)

	stdoutDone := make(chan struct{})
	stderrDone := make(chan struct{})
	go func() {
		defer close(stdoutDone)
		readStream(stdoutR, maxLine, stdoutTail, func(line string) {
			lineCount.Add(1)
			if s.OnStdoutLine != nil {
				s.OnStdoutLine(line)
			}
		})
	}()
	go func() {
		defer close(stderrDone)
		readStream(stderrR, maxLine, stderrTail, func(line string) {
			lineCount.Add(1)
			if s.OnStderrLine != nil {
				s.OnStderrLine(line)
			}
		})
	}()

	// Wait manually rather than with exec.CommandContext so we control the
	// process-group escalation.
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var waitErr error
	cancelled := false
	timedOut := false

	select {
	case waitErr = <-waitCh:
	case <-ctx.Done():
		cancelled = true
		timedOut = errors.Is(ctx.Err(), context.DeadlineExceeded)

		signalGroup(pgid, syscall.SIGINT)
		if err, ok := awaitExit(waitCh, cancelGrace); ok {
			waitErr = err
		} else {
			signalGroup(pgid, syscall.SIGTERM)
			if err, ok := awaitExit(waitCh, terminateGrace); ok {
				waitErr = err
			} else {
				signalGroup(pgid, syscall.SIGKILL)
				waitErr = <-waitCh
			}
		}
		// Whatever happened to the direct child, no member of its process
		// group may survive a cancelled run.
		killGroupStragglers(pgid, stragglerKillWait)
	}

	if stdinDone != nil {
		// Unblock a writer that is stuck because the child stopped reading.
		_ = stdinW.Close()
		<-stdinDone
	}

	// On normal exit survivors are intentionally left alone. They may still
	// hold the pipe write ends, so wait briefly for the readers and then
	// close the read ends to guarantee Run returns.
	if cancelled || !groupAlive(pgid) {
		if !waitBoth(stdoutDone, stderrDone, stubbornDrainGrace) {
			closeFile(stdoutR)
			closeFile(stderrR)
			<-stdoutDone
			<-stderrDone
		}
	} else {
		if !waitBoth(stdoutDone, stderrDone, normalDrainGrace) {
			closeFile(stdoutR)
			closeFile(stderrR)
			<-stdoutDone
			<-stderrDone
		}
	}
	closeFile(stdoutR)
	closeFile(stderrR)

	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
		if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			res.Signal = ws.Signal().String()
		}
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(waitErr, &exitErr) {
			res.Err = waitErr
		}
	}

	res.EndedAt = time.Now()
	res.Cancelled = cancelled
	res.TimedOut = timedOut
	res.LineCount = int(lineCount.Load())
	res.StdoutTail = stdoutTail.String()
	res.StderrTail = stderrTail.String()
	return res
}

func awaitExit(ch <-chan error, d time.Duration) (error, bool) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case err := <-ch:
		return err, true
	case <-timer.C:
		return nil, false
	}
}

// signalGroup signals the process group only when pgid is a real, non-init
// group created for this child.
func signalGroup(pgid int, sig syscall.Signal) {
	if pgid <= 1 {
		return
	}
	_ = syscall.Kill(-pgid, sig)
}

func groupAlive(pgid int) bool {
	if pgid <= 1 {
		return false
	}
	err := syscall.Kill(-pgid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func killGroupStragglers(pgid int, wait time.Duration) {
	if pgid <= 1 {
		return
	}
	deadline := time.Now().Add(wait)
	for {
		signalGroup(pgid, syscall.SIGKILL)
		if !groupAlive(pgid) || !time.Now().Before(deadline) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitBoth(a, b <-chan struct{}, timeout time.Duration) bool {
	if timeout <= 0 {
		<-a
		<-b
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for a != nil || b != nil {
		select {
		case <-a:
			a = nil
		case <-b:
			b = nil
		case <-timer.C:
			return false
		}
	}
	return true
}

func closeFile(f *os.File) {
	if f != nil {
		_ = f.Close()
	}
}

func readStream(r io.Reader, maxLine int, tail *tailBuffer, emit func(string)) {
	sp := newLineSplitter(maxLine, emit)
	buf := make([]byte, readBufferSize)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			tail.Write(buf[:n])
			sp.Feed(buf[:n])
		}
		if err != nil {
			break
		}
	}
	sp.Finish()
}

type lineSplitter struct {
	max      int
	line     []byte
	hadChunk bool
	pending  bool
	emit     func(string)
}

func newLineSplitter(max int, emit func(string)) *lineSplitter {
	if max <= 0 {
		max = defaultMaxLineBytes
	}
	capHint := max
	if capHint > readBufferSize {
		capHint = readBufferSize
	}
	return &lineSplitter{
		max:  max,
		line: make([]byte, 0, capHint),
		emit: emit,
	}
}

func (s *lineSplitter) Feed(p []byte) {
	for len(p) > 0 {
		if i := bytes.IndexByte(p, '\n'); i >= 0 {
			s.append(p[:i])
			p = p[i+1:]
			s.endLine()
		} else {
			s.append(p)
			return
		}
	}
}

func (s *lineSplitter) append(data []byte) {
	if len(data) > 0 {
		s.pending = true
	}
	for len(data) > 0 {
		if len(s.line) == s.max {
			s.emitChunk()
		}
		n := s.max - len(s.line)
		if n > len(data) {
			n = len(data)
		}
		s.line = append(s.line, data[:n]...)
		data = data[n:]
	}
}

func (s *lineSplitter) emitChunk() {
	s.emit(string(s.line))
	s.line = s.line[:0]
	s.hadChunk = true
}

func (s *lineSplitter) stripCR() {
	if len(s.line) > 0 && s.line[len(s.line)-1] == '\r' {
		s.line = s.line[:len(s.line)-1]
	}
}

func (s *lineSplitter) endLine() {
	s.stripCR()
	if len(s.line) > 0 || !s.hadChunk {
		s.emit(string(s.line))
	}
	s.line = s.line[:0]
	s.hadChunk = false
	s.pending = false
}

func (s *lineSplitter) Finish() {
	if !s.pending {
		return
	}
	s.stripCR()
	if len(s.line) > 0 || !s.hadChunk {
		s.emit(string(s.line))
	}
	s.line = s.line[:0]
	s.hadChunk = false
	s.pending = false
}

type tailBuffer struct {
	buf       []byte
	max       int
	truncated bool
}

func newTailBuffer(max int) *tailBuffer {
	return &tailBuffer{max: max}
}

func (t *tailBuffer) Write(p []byte) {
	if t.max <= 0 || len(p) == 0 {
		return
	}
	if len(p) >= t.max {
		t.buf = append(t.buf[:0], p[len(p)-t.max:]...)
		t.truncated = true
		return
	}
	if len(t.buf)+len(p) <= t.max {
		t.buf = append(t.buf, p...)
		return
	}
	keep := t.max - len(p)
	copy(t.buf, t.buf[len(t.buf)-keep:])
	t.buf = t.buf[:keep]
	t.buf = append(t.buf, p...)
	t.truncated = true
}

func (t *tailBuffer) String() string {
	if t.max <= 0 || len(t.buf) == 0 {
		return ""
	}
	b := t.buf
	if t.truncated {
		// A front truncation may cut into a multi-byte UTF-8 rune. Skip the
		// leading continuation bytes (at most three) so the result starts on
		// a rune boundary when possible.
		start := 0
		for start < len(b) && start < 3 && b[start]&0xC0 == 0x80 {
			start++
		}
		b = b[start:]
	}
	return string(b)
}
