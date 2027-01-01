package wire

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"

	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// Front is the daemon's pipe from its first moment. The daemon opens it
// before the store, which can take minutes on a busy disk: meanwhile it
// answers ping and tools.DaemonPhase ("starting", and what it does), and
// every other call with one plain sentence that Halyard is starting. So a
// starting daemon is never taken for one that is not running. Serve hands it
// the real handler once the store is open.
type Front struct {
	h     atomic.Pointer[ipc.Handler]
	doing atomic.Value // string: what a starting daemon does (tools.Doing*)
	o     FrontOptions
	stop  context.CancelFunc
	done  chan struct{}
	once  sync.Once
}

// FrontOptions are what the front needs before the rest of the daemon.
type FrontOptions struct {
	Version string
	// Starting is the sentence for any call while the daemon starts, in the
	// person's language. Nil: English.
	Starting func() string
	// Logf notes a failed Accept and a pipe opened again (ipc.ServeWith).
	Logf func(format string, args ...any)
	// Lost runs when the pipe broke and could not be opened again
	// (ipc.ReopenFor): the daemon then ends with tools.ExitPipeLost. It is
	// not run when the front is closed.
	Lost func(error)
}

// StartingText is the English sentence a starting daemon answers.
const StartingText = "Halyard is starting: it is opening the saved chats. Try again in a moment."

// Open opens the pipe and answers on it at once. An error is
// ErrPipeInUse when another program holds the name.
func Open(pipe string, o FrontOptions) (*Front, error) {
	l, err := ipc.Listen(pipe)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	f := &Front{o: o, stop: cancel, done: make(chan struct{})}
	f.doing.Store(tools.DoingStore)
	go func() {
		defer close(f.done)
		err := ipc.ServeWith(ctx, l, ipc.ServeOptions{Reopen: ipc.Reopener(pipe), Logf: o.Logf}, f.handle)
		if err != nil && ctx.Err() == nil && o.Lost != nil {
			o.Lost(err)
		}
	}()
	return f, nil
}

// Doing says what the starting daemon does now (tools.Doing*).
func (f *Front) Doing(what string) { f.doing.Store(what) }

// Ready hands the front the daemon's real handler.
func (f *Front) Ready(h ipc.Handler) { f.h.Store(&h) }

// Close ends the pipe and waits for its connections.
func (f *Front) Close() {
	f.once.Do(func() {
		f.stop()
		<-f.done
	})
}

func (f *Front) handle(ctx context.Context, method string, params json.RawMessage) ipc.Response {
	if h := f.h.Load(); h != nil {
		if method == tools.DaemonPhase {
			return phase(tools.Phase{Phase: tools.PhaseReady})
		}
		return (*h)(ctx, method, params)
	}
	switch method {
	case tools.Ping:
		return ipc.Response{Text: "pong " + f.o.Version}
	case tools.DaemonPhase:
		return phase(tools.Phase{Phase: tools.PhaseStarting, Doing: f.doing.Load().(string)})
	}
	text := StartingText
	if f.o.Starting != nil {
		text = f.o.Starting()
	}
	return ipc.Response{IsError: true, Text: text}
}

func phase(p tools.Phase) ipc.Response {
	b, _ := json.Marshal(p)
	return ipc.Response{Text: string(b)}
}
