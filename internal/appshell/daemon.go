package appshell

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// The daemon's exit codes (cmd/halyard-daemon on main) that the page has a
// screen for.
const (
	exitKeychain   = 5 // tools.ExitKeychain: the keychain cannot be used at all
	exitPipe       = 6 // tools.ExitPipe
	exitKeyMissing = 8 // tools.ExitKeyMissing: the keychain works, the store's key is not in it
)

// exitStates are the page's screens for the daemon's exit codes; any other
// code is "stopped".
var exitStates = map[int]string{exitKeychain: "keychain", exitPipe: "pipe_taken", exitKeyMissing: "key_missing"}

type startState struct {
	state string // starting, restarting, not_answering, pipe_taken, keychain, key_missing, stopped
}

// Proc is one running daemon process of this install: its number and when
// it started (both are checked again before it is ended).
type Proc struct {
	PID     int
	Started time.Time
}

// Procs finds and ends the daemon processes of exactly one program file.
// The window only ever passes DaemonPath(Bin): it never ends a process of
// another folder or another program.
type Procs interface {
	// Find lists the processes of exe; known is false where processes
	// cannot be listed (then none is ever ended).
	Find(exe string) (procs []Proc, known bool)
	// Kill ends p if it still is a process of exe, and waits until it ended.
	Kill(exe string, p Proc) error
}

type osProcs struct{}

func (osProcs) Find(exe string) ([]Proc, bool) { return findProcs(exe) }
func (osProcs) Kill(exe string, p Proc) error  { return killProc(exe, p) }

func (s *Shell) procs() Procs {
	if s.Procs != nil {
		return s.Procs
	}
	return osProcs{}
}

// Times of the three daemon states and of "Start Halyard"; tests lower them.
var (
	// StartWait is how long Start waits for a daemon it started to answer.
	StartWait = 20 * time.Second
	// NotAnswerWait is how long Start tries again (every second) to reach a
	// daemon of this install, or a pipe, that is there but does not answer,
	// before it restarts it.
	NotAnswerWait = 15 * time.Second
	// NotAnswerAfter: a daemon of this install running this long without
	// answering is "not answering"; a younger one is still starting.
	NotAnswerAfter = 15 * time.Second
	// probeWait bounds one ping.
	probeWait = 3 * time.Second
)

// probe is what one look at the pipe found.
type probe int

const (
	probeAbsent   probe = iota // nothing listens: not running
	probeSilent                // the pipe takes a connection but does not answer
	probeForeign               // the pipe is served by another user's process
	probeUp                    // the daemon answers and is ready
	probeStarting              // the daemon answers, but still opens its store
)

type probed struct {
	kind    probe
	version string
	doing   string // while starting: tools.Doing*
}

// probe pings the daemon on a connection of its own, with a short limit, and
// asks its phase. A daemon too old to know the phase is ready.
func (s *Shell) probe(ctx context.Context) probed {
	c, err := ipc.Dial(s.Pipe)
	if err != nil {
		if errors.Is(err, ipc.ErrForeignServer) {
			return probed{kind: probeForeign}
		}
		if errors.Is(err, ipc.ErrBusy) {
			return probed{kind: probeSilent}
		}
		return probed{kind: probeAbsent}
	}
	defer c.Close()
	pctx, cancel := context.WithTimeout(ctx, probeWait)
	defer cancel()
	r, err := c.Call(pctx, tools.Ping, struct{}{})
	if err != nil || r.IsError || !strings.HasPrefix(r.Text, "pong") {
		return probed{kind: probeSilent}
	}
	p := probed{kind: probeUp, version: strings.TrimSpace(strings.TrimPrefix(r.Text, "pong"))}
	if pr, err := c.Call(pctx, tools.DaemonPhase, struct{}{}); err == nil && !pr.IsError {
		var ph tools.Phase
		if json.Unmarshal([]byte(pr.Text), &ph) == nil && ph.Phase == tools.PhaseStarting {
			p.kind, p.doing = probeStarting, ph.Doing
		}
	}
	return p
}

// downState is what the page shows while the daemon does not answer: what
// the last Start found, or else not answering (a daemon of this install
// that runs for a while without answering), starting (a younger one),
// pipe_taken (another program holds the pipe and does not answer), or
// stopped (nothing there).
func (s *Shell) downState(p probed) string {
	s.mu.Lock()
	started := s.started
	s.mu.Unlock()
	if started != nil {
		return started.state
	}
	own, known := s.procs().Find(DaemonPath(s.Bin))
	if len(own) > 0 {
		for _, pr := range own {
			if time.Since(pr.Started) < NotAnswerAfter {
				return "starting"
			}
		}
		return "not_answering"
	}
	switch {
	case p.kind == probeForeign, p.kind == probeSilent && known:
		return "pipe_taken"
	case p.kind == probeSilent:
		return "not_answering"
	}
	return "stopped"
}

func (s *Shell) setStarted(state string) {
	s.mu.Lock()
	if state == "" {
		s.started = nil
	} else {
		s.started = &startState{state: state}
	}
	s.mu.Unlock()
}

// DaemonPath is halyard-daemon next to the window in the install's bin
// folder.
func DaemonPath(bin string) string {
	name := "halyard-daemon"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(bin, name)
}

// opStartDaemon is "Start Halyard" and "Restart Halyard". Every way out
// says what is true afterwards: ok (the daemon answers, ready or starting),
// or the reason the page has a sentence and a next step for. A daemon of
// this install that holds Halyard's place without answering for
// NotAnswerWait is ended (exactly that program file, nothing else) and
// started again.
func (s *Shell) opStartDaemon(ctx context.Context, _ json.RawMessage) (any, *Error) {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	waited := false
	if p := s.probe(ctx); p.kind == probeUp {
		return s.started0(), nil
	} else if p.kind == probeStarting {
		return s.waitReady(ctx), nil
	} else if p.kind == probeSilent {
		// the pipe is there: it may still be starting (a busy disk), or
		// answer a moment later; it gets its time first
		if r, ok := s.waitAnswer(ctx); ok {
			return r, nil
		}
		waited = true
	}
	exe := DaemonPath(s.Bin)
	if st, err := os.Stat(exe); err != nil || !st.Mode().IsRegular() {
		return result(fail(codeNotAvailable, "no_daemon")), nil
	}
	own, _ := s.procs().Find(exe)
	if len(own) > 0 {
		// a daemon of this install without a pipe gets the same time
		if !waited {
			if r, ok := s.waitAnswer(ctx); ok {
				return r, nil
			}
		}
		if ctx.Err() != nil {
			return result(fail(codeCancelled, "")), nil
		}
		// "Halyard is running but does not answer. Restarting it."
		s.setStarted("restarting")
		s.emit(Event{"type": "state"})
		own, _ = s.procs().Find(exe)
		for _, p := range own {
			if err := s.procs().Kill(exe, p); err != nil && stillRuns(s.procs(), exe, p) {
				s.setStarted("not_answering")
				s.emit(Event{"type": "state"})
				return result(fail(codeStopped, "restart_failed")), nil
			}
		}
	}
	return s.launch(ctx, exe)
}

// stillRuns reports whether p is still among exe's processes.
func stillRuns(ps Procs, exe string, p Proc) bool {
	now, _ := ps.Find(exe)
	for _, q := range now {
		if q.PID == p.PID && q.Started.Equal(p.Started) {
			return true
		}
	}
	return false
}

// started0 is the answer once the daemon answers: Start is over.
func (s *Shell) started0() map[string]any {
	s.setStarted("")
	s.emit(Event{"type": "state"})
	return result(nil)
}

// waitAnswer tries the pipe every second for NotAnswerWait; ok once the
// daemon answers (ready or starting).
func (s *Shell) waitAnswer(ctx context.Context) (map[string]any, bool) {
	deadline := time.Now().Add(NotAnswerWait)
	for {
		switch s.probe(ctx).kind {
		case probeUp:
			return s.started0(), true
		case probeStarting:
			return s.waitReady(ctx), true
		}
		left := time.Until(deadline)
		if left <= 0 || ctx.Err() != nil {
			return nil, false
		}
		select {
		case <-ctx.Done():
			return nil, false
		case <-time.After(min(time.Second, left)):
		}
	}
}

// waitReady waits, up to StartWait, while the daemon answers but still
// opens its store. It answers ok in any case once the daemon answered: a
// store that takes longer to open is shown as starting by the state.
func (s *Shell) waitReady(ctx context.Context) map[string]any {
	deadline := time.Now().Add(StartWait)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		if p := s.probe(ctx); p.kind != probeStarting {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
	return s.started0()
}

// launch starts the daemon and waits until its pipe answers (it answers
// while it still opens the store, so this is quick), it exits, or StartWait
// passes. An exit code the page knows becomes its screen. A daemon that
// exits later, while it starts, still gets its screen.
func (s *Shell) launch(ctx context.Context, exe string) (any, *Error) {
	cmd := exec.Command(exe)
	cmd.Dir = s.Bin
	detach(cmd)
	if err := cmd.Start(); err != nil {
		s.setStarted("stopped")
		s.emit(Event{"type": "state"})
		return result(fail(codeStopped, "start")), nil
	}
	s.setStarted("starting")
	s.emit(Event{"type": "state"})
	s.mu.Lock()
	s.startGen++
	gen := s.startGen
	s.mu.Unlock()
	exited := make(chan int, 1)
	returned := make(chan struct{})
	defer close(returned)
	go func() {
		err := cmd.Wait()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		exited <- code
		// it ended after Start returned (say, the store could not be
		// opened while it started): the page gets the screen for its code,
		// unless another Start came since or the exit was already told
		<-returned
		s.mu.Lock()
		same := s.startGen == gen && (s.started == nil || s.started.state == "not_answering")
		s.mu.Unlock()
		if same && s.probe(context.Background()).kind == probeAbsent {
			s.setStarted(exitState(code))
			s.emit(Event{"type": "state"})
		}
	}()
	deadline := time.NewTimer(StartWait)
	defer deadline.Stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	answers := false // it answers, but still opens its store
	for {
		select {
		case <-ctx.Done():
			s.setStarted("")
			return result(fail(codeCancelled, "")), nil
		case code := <-exited:
			// Exit 0 means another copy holds Halyard's lock (it exits
			// quietly): the pipe should answer now.
			if p := s.probe(ctx); code == 0 && (p.kind == probeUp || p.kind == probeStarting) {
				return s.started0(), nil
			}
			state := exitState(code)
			if code == 0 {
				// the lock is held by a copy that is not of this folder or
				// does not answer: something else is in Halyard's way
				state = "pipe_taken"
			}
			s.setStarted(state)
			s.emit(Event{"type": "state"})
			return result(fail(codeStopped, state)), nil
		case <-tick.C:
			switch s.probe(ctx).kind {
			case probeUp:
				return s.started0(), nil
			case probeStarting:
				answers = true
			}
		case <-deadline.C:
			if answers {
				// a store that takes longer to open: the state shows starting
				return s.started0(), nil
			}
			// it runs but does not answer: Restart is the next step
			s.setStarted("not_answering")
			s.emit(Event{"type": "state"})
			return result(fail(codeStopped, "not_answering")), nil
		}
	}
}

func exitState(code int) string {
	if st := exitStates[code]; st != "" {
		return st
	}
	return "stopped"
}
