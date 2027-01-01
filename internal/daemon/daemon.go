// Package daemon keeps one WhatsApp linked-device connection open and writes
// every message into the append-only archive. It talks to WhatsApp only
// through waclient.Client, which has no presence method and sends, logs out
// or marks read only with a value internal/approval made (an approved
// action, or a read grant: see marks.go and docs/READ_RECEIPTS.md).
//
// Outbound traffic the daemon turns on (all to the owner's own phone or to
// WhatsApp servers, never visible to contacts):
//   - placeholder re-send requests to the own phone for messages that could
//     not be decrypted, so they are not lost
//   - history-sync acknowledgements, and re-upload requests for history chunks
//     that failed to download
//   - a joined-groups query at most every 12 hours (group names)
//   - a version check against web.whatsapp.com at start
//   - a privacy-settings query before a read receipt (marks.go)
//
// Visible to contacts, only with a read grant: read receipts after an
// approved send, and while private reading is switched off (signed).
//
// Sent by the library itself and not avoidable: inactive delivery receipts
// (not shown as ticks in WhatsApp apps), retry receipts, a passive=false query
// on connect, pre-key uploads, app-state fetches, media-connection queries and
// acknowledgements.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"time"

	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/paths"
	"halyard/internal/policy"
	"halyard/internal/seal"
	"halyard/internal/waclient"
)

// Daemon is the long-running archiver.
type Daemon struct {
	P     paths.Paths
	Cfg   *config.Cached
	DB    *archive.DB
	Log   *Logger
	Files *seal.Vault // media and history blobs on disk, encrypted
	// NewClient builds a client for one connection attempt.
	NewClient func(ctx context.Context, cfg *config.Config) (waclient.Client, error)
	// Now is replaceable in tests.
	Now func() time.Time
	// MediaPause is the pause between two media downloads.
	MediaPause time.Duration
	// Rules returns the readable-chat list from the store (with the pause
	// applied). store_policy "allowed_only" and transcription use the list
	// without the pause; nil or an error: store everything, transcribe
	// nothing.
	Rules func(ctx context.Context) (*policy.Rules, error)
	// ListSet reports whether a list was ever written to the store. Until
	// then (and when it is nil) "allowed_only" stores everything.
	ListSet func(ctx context.Context) bool
	// Unlinked is called when the daemon notices that this device is no
	// longer linked (connstate.go): logged out by the phone or WhatsApp,
	// unlinked from the app, or linked anew. Set before Run; nil: nothing.
	Unlinked func(ctx context.Context)
	// ScheduledPost takes WhatsApp's notice that a message scheduled with
	// WhatsApp's own scheduling went out (ok) or not, by its reveal key's id
	// (internal/approval/native.go). NativeMessage reports whether a message
	// id is one Halyard handed to WhatsApp's own scheduling: its archive copy
	// comes from that notice, so the sealed copy a history sync may bring is
	// not stored. Set before Run; nil: nothing.
	ScheduledPost func(ctx context.Context, rkid string, ok bool)
	NativeMessage func(ctx context.Context, waID string) bool

	mu      sync.Mutex
	stat    map[string]string
	pairReq chan struct{}
	pairS   *pairSession // the pairing session (pair.go), nil if none
	// identical unknown connect failures in a row (connstate.go)
	failCode, failCount int
	run                 *runner // current runner, nil between attempts
	// caught: WhatsApp's backlog from while this computer was off or
	// offline has arrived since the last connection (CaughtUp)
	caught bool
}

// CaughtUp reports whether WhatsApp's events from while this computer was
// off or offline have arrived since the last connection (the library's
// OfflineSyncCompleted). Until then a message handed to WhatsApp's own
// scheduling is not made "not known" for want of its notice
// (approval.Options.CaughtUp; review of job 108, m6).
func (d *Daemon) CaughtUp() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.caught
}

func (d *Daemon) setCaught(on bool) {
	d.mu.Lock()
	d.caught = on
	d.mu.Unlock()
}

// New fills defaults.
func New(p paths.Paths, cfg *config.Cached, db *archive.DB, lg *Logger, files *seal.Vault,
	newClient func(ctx context.Context, cfg *config.Config) (waclient.Client, error)) *Daemon {
	return &Daemon{P: p, Cfg: cfg, DB: db, Log: lg, Files: files, NewClient: newClient, Now: time.Now,
		MediaPause: 1500 * time.Millisecond,
		stat:       map[string]string{}, pairReq: make(chan struct{}, 1)}
}

// Run supervises the client until ctx ends.
func (d *Daemon) Run(ctx context.Context) {
	d.SetState("starting", "")
	_ = archive.SetMeta(ctx, d.DB, "daemon_started", d.Now().UTC().Format(time.RFC3339))
	go d.heartbeat(ctx)
	go d.backupLoop(ctx)
	go d.zoneWatcher(ctx)
	d.supervise(ctx)
	d.SetState("stopped", "")
}

// supervise runs the client forever, restarting it after errors with a
// growing back-off. Some outcomes need a longer pause (see fatalWait).
func (d *Daemon) supervise(ctx context.Context) {
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := d.runOnceSafe(ctx)
		if ctx.Err() != nil {
			return
		}
		wait := backoff
		var fw *fatalWait
		if errors.As(err, &fw) {
			wait = fw.wait
			if fw.stop {
				d.Log.Warnf("client stopped: %v; not trying again until the daemon is started again", err)
				<-ctx.Done()
				return
			}
		} else if time.Since(started) > 10*time.Minute {
			backoff = 5 * time.Second
			wait = backoff
		} else if backoff < 5*time.Minute {
			backoff *= 2
		}
		if err != nil {
			d.Log.Warnf("client stopped: %v; restarting in %s", err, wait)
		}
		var pairCh <-chan struct{} // nil channel never fires
		if fw != nil && fw.pairable {
			pairCh = d.pairReq
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		case <-pairCh: // a pairing session opened (pair.go)
		}
	}
}

func (d *Daemon) runOnceSafe(ctx context.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
			d.Log.Errorf("%v", err)
		}
	}()
	return d.runOnce(ctx)
}

// fatalWait asks the supervisor to wait longer before the next attempt.
type fatalWait struct {
	reason   string
	wait     time.Duration
	pairable bool // only these waits may be cut short by a pair request
	stop     bool // no more attempts until the daemon starts again
}

func (f *fatalWait) Error() string { return f.reason }

func (d *Daemon) heartbeat(ctx context.Context) {
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	for {
		_ = archive.SetMeta(ctx, d.DB, "heartbeat", d.Now().UTC().Format(time.RFC3339))
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// SetState records the connection state for wa_status.
func (d *Daemon) SetState(state, detail string) { d.setState(nil, state, detail) }

func (d *Daemon) setState(from *string, state, detail string) {
	now := d.Now().UTC().Format(time.RFC3339)
	d.mu.Lock()
	if from != nil && d.stat["state"] != *from {
		d.mu.Unlock()
		return
	}
	d.stat["state"] = state
	d.stat["state_detail"] = detail
	d.stat["state_at"] = now
	d.mu.Unlock()
	ctx := context.Background()
	_ = archive.SetMeta(ctx, d.DB, "state", state)
	_ = archive.SetMeta(ctx, d.DB, "state_detail", detail)
	_ = archive.SetMeta(ctx, d.DB, "state_at", now)
	d.Log.Infof("state: %s %s", state, detail)
}

// setStateFrom sets the state only while it is still from, so a slower
// caller cannot overwrite a newer state the library already reported.
func (d *Daemon) setStateFrom(from, state, detail string) {
	d.setState(&from, state, detail)
}

// State returns the current state and its detail.
func (d *Daemon) State() (string, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stat["state"], d.stat["state_detail"]
}
