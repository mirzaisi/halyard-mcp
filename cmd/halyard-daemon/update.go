package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"halyard/internal/approval"
	"halyard/internal/ipc"
	"halyard/internal/paths"
	"halyard/internal/update"
	"halyard/internal/wire"
)

// updating is how the update side reaches the rest of the daemon: the
// approval manager to hold presses while the setup starts, and the main
// loop, which ends once the setup runs (afterUpdate).
type updating struct {
	approvals atomic.Pointer[approval.Manager]
	stop      context.CancelFunc

	mu    sync.Mutex
	on    bool
	ended <-chan struct{}
}

func (u *updating) hold(ctx context.Context) bool {
	if m := u.approvals.Load(); m != nil {
		return m.Hold(ctx)
	}
	return true
}

func (u *updating) release() {
	if m := u.approvals.Load(); m != nil {
		m.Release()
	}
}

// started: the setup runs and will close this daemon. The main loop ends
// now, so the store is closed before that.
func (u *updating) started(ended <-chan struct{}) {
	u.mu.Lock()
	u.on, u.ended = true, ended
	u.mu.Unlock()
	u.stop()
}

// setup reports whether an update's setup runs, and the channel closed when
// it has ended.
func (u *updating) setup() (bool, <-chan struct{}) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.on, u.ended
}

// withUpdates starts the once-a-day check for a newer Halyard
// (internal/update) and gives the pipe the window's update methods and
// wa_status its line. The check runs by itself only once linked says a
// phone was ever linked here. When the folder cannot be made there is no
// update side; everything else runs as before.
func withUpdates(ctx context.Context, p paths.Paths, logf func(string, ...any), o wire.Options, u *updating, linked func() bool) wire.Options {
	s, err := update.New(update.Options{Dir: filepath.Join(p.Data, "update"), Current: o.Version, Logf: logf,
		Hold: u.hold, Release: u.release, Started: u.started, Linked: linked})
	if err != nil {
		logf("update: %v", err)
		return o
	}
	go s.Run(ctx)
	o.Updates = func(ctx context.Context, method string, params json.RawMessage) (ipc.Response, bool) {
		if !update.Handles(method) {
			return ipc.Response{}, false
		}
		return s.Call(ctx, method, params), true
	}
	o.UpdateNote = s.Note
	return o
}

// How long the closed daemon waits for the setup that closes it: when the
// end of the setup is not known, and at most.
var (
	setupWaitUnknown = 2 * time.Minute
	setupWaitMost    = 30 * time.Minute
)

// afterUpdate runs once the main loop ended for an update: no press is under
// way (update.Options.Hold), WhatsApp is disconnected. It closes the pipe
// and the store, so the setup ends a daemon that holds nothing open, and
// waits for it. The setup stops this program and starts the new version.
// A setup that ends without having stopped it (it failed early, or it
// installs into another folder) leaves it running: then it starts itself
// again (again) and ends, so Halyard is not left stopped.
func afterUpdate(logf func(string, ...any), closeAll func(), ended <-chan struct{}, release func(), again func() error) {
	closeAll()
	logf("update: the setup runs; the store is closed and this background program waits for the setup to end it")
	wait := setupWaitMost
	if ended == nil {
		wait = setupWaitUnknown
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ended:
		logf("update: the setup ended without stopping this background program; it starts again")
	case <-t.C:
		logf("update: the setup did not stop this background program within %v; it starts again", wait)
	}
	release() // the new copy takes the single-instance lock
	if err := again(); err != nil {
		logf("update: could not start again: %v", err)
	}
}
