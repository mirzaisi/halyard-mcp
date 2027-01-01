package daemon

// Pairing. The QR code links a device to the owner's WhatsApp
// account, so it is a secret like a password. It is held in memory only:
// never written to a file, a log, the state detail, an MCP answer or a
// browser. Linking happens only inside a pairing session that a pipe
// connection opens (the app, or `halyard-mcp pair` in a terminal). The
// session closes after PairWindow, when it succeeds or fails, or when that
// connection closes, and its codes are given only to the connection that
// opened it.
//
// The pipe cannot tell the app from another program of the same user. Such
// a program can therefore open a session itself while the device is not
// linked (docs/DESIGN.md, "What this does not stop").

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"halyard/internal/archive"
	"halyard/internal/ipc"
	"halyard/internal/tools"
	"halyard/internal/waclient"
)

// PairWindow is how long a pairing session stays open.
const PairWindow = 5 * time.Minute

var pairWindow = PairWindow // shorter in tests

// pairSession is the one open pairing session.
type pairSession struct {
	conn     uint64 // the pipe connection that opened it
	until    time.Time
	code     string // current QR code, memory only
	codeTTL  time.Time
	state    string // waiting, code, paired, closed, failed
	reason   string
	reasonID string        // stable name (tools.PairEnd*)
	done     chan struct{} // closed when the session ends
}

func (s *pairSession) open() bool {
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

// PairStatus is what pair.begin and pair.status answer, as JSON text. Code
// is set only for the connection that opened the session.
type PairStatus struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	// ReasonID is the stable name of why the session ended (tools.PairEnd*);
	// the window maps this, never Reason.
	ReasonID string `json:"reason_id,omitempty"`
	Code     string `json:"code,omitempty"`
	CodeTTL  int64  `json:"code_expires,omitempty"` // Unix seconds
	Until    int64  `json:"until,omitempty"`        // when the session closes
}

var (
	errNoConn        = errors.New("pairing is only possible over the daemon's pipe")
	errAlreadyPaired = errors.New("this computer is already linked; no new pairing is needed")
	errOtherSession  = errors.New("another pairing session is open; it closes by itself within a few minutes")
	errNoSession     = errors.New("no pairing session is open for this connection; start one with pair.begin")
)

// needsPairing reports whether this computer may be linked now.
func (d *Daemon) needsPairing(ctx context.Context) bool {
	st, _ := d.State()
	switch st {
	case tools.StateNeedsPairing, tools.StateLoggedOut, tools.StatePairing, tools.StateLocked, tools.StateBanned:
		return true
	}
	return archive.GetMeta(ctx, d.DB, "paired_as") == ""
}

// endPairLocked ends the session s (d.mu held).
func (d *Daemon) endPairLocked(s *pairSession, state, id, reason string) {
	if !s.open() {
		return
	}
	s.code, s.state, s.reasonID, s.reason = "", state, id, reason
	close(s.done)
}

// PairBegin opens a pairing session for the connection the call arrived on.
func (d *Daemon) PairBegin(ctx context.Context) (PairStatus, error) {
	id := ipc.ConnID(ctx)
	if id == 0 {
		return PairStatus{}, errNoConn
	}
	if _, refuse := d.blocked(ctx); refuse {
		return PairStatus{}, errBlocked
	}
	if !d.needsPairing(ctx) {
		return PairStatus{}, errAlreadyPaired
	}
	d.mu.Lock()
	if s := d.pairS; s != nil && s.open() {
		if d.Now().After(s.until) {
			d.endPairLocked(s, tools.PairClosed, tools.PairEndExpired, "the pairing window closed")
		} else if s.conn != id {
			d.mu.Unlock()
			return PairStatus{}, errOtherSession
		} else {
			st := d.pairStatusLocked(s, id)
			d.mu.Unlock()
			return st, nil
		}
	}
	s := &pairSession{conn: id, until: d.Now().Add(pairWindow), state: tools.PairWaiting, done: make(chan struct{})}
	d.pairS = s
	st := d.pairStatusLocked(s, id)
	d.mu.Unlock()
	// the session ends with its connection
	if !ipc.OnClose(ctx, func() { d.closePair(s, tools.PairEndConnClosed, "the connection that opened the session closed") }) {
		d.closePair(s, tools.PairEndConnClosed, "the connection closed")
		return PairStatus{}, errNoConn
	}
	select {
	case d.pairReq <- struct{}{}:
	default:
	}
	return st, nil
}

// PairStatusFor answers pair.status: the session's state, and its current
// code only to the connection that opened it.
func (d *Daemon) PairStatusFor(ctx context.Context) (PairStatus, error) {
	id := ipc.ConnID(ctx)
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.pairS
	if id == 0 || s == nil || s.conn != id {
		return PairStatus{}, errNoSession
	}
	if s.open() && d.Now().After(s.until) {
		d.endPairLocked(s, tools.PairClosed, tools.PairEndExpired, "the pairing window closed")
	}
	return d.pairStatusLocked(s, id), nil
}

func (d *Daemon) pairStatusLocked(s *pairSession, id uint64) PairStatus {
	st := PairStatus{State: s.state, Reason: s.reason, ReasonID: s.reasonID, Until: s.until.Unix()}
	if s.open() && s.conn == id && s.code != "" && d.Now().Before(s.codeTTL) {
		st.Code, st.CodeTTL = s.code, s.codeTTL.Unix()
	}
	return st
}

func (d *Daemon) closePair(s *pairSession, id, reason string) {
	d.mu.Lock()
	d.endPairLocked(s, tools.PairClosed, id, reason)
	d.mu.Unlock()
}

// openPair returns the open session, nil if there is none.
func (d *Daemon) openPair() *pairSession {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s := d.pairS; s != nil && s.open() && d.Now().Before(s.until) {
		return s
	}
	return nil
}

// PairCall answers the pairing pipe methods.
func (d *Daemon) PairCall(ctx context.Context, method string) ipc.Response {
	var st PairStatus
	var err error
	switch method {
	case tools.PairBegin:
		st, err = d.PairBegin(ctx)
	case tools.PairStatus:
		st, err = d.PairStatusFor(ctx)
	default:
		return ipc.Response{IsError: true, Text: "unknown method"}
	}
	if err != nil {
		return ipc.Response{IsError: true, Text: err.Error()}
	}
	b, _ := json.Marshal(st)
	return ipc.Response{Text: string(b)}
}

// removeOldQRPage deletes the QR page older versions wrote to data/pair and
// left behind after a crash.
func (d *Daemon) removeOldQRPage() {
	if d.P.Pair == "" {
		return
	}
	for _, n := range []string{"qr.html", "qr.html.tmp"} {
		_ = os.Remove(filepath.Join(d.P.Pair, n))
	}
	_ = os.Remove(d.P.Pair) // only if empty
}

// pair links this program as a new device, inside an open pairing session.
func (r *runner) pair(ctx context.Context) error {
	d := r.d
	d.removeOldQRPage()
	s := d.openPair()
	if s == nil {
		select {
		case <-d.pairReq: // a session opened while we were starting
			s = d.openPair()
		default:
		}
	}
	if s == nil {
		if st, _ := d.blocked(ctx); st != "" {
			// keep telling the person why (a lock or ban), not "link again"
			if cur, _ := d.State(); cur != st {
				d.SetState(st, "WhatsApp locked or banned this account. Open WhatsApp on the phone first.")
			}
			return &fatalWait{reason: "account " + st + "; waiting for a pairing session", wait: 24 * time.Hour, pairable: true}
		}
		d.SetState(tools.StateNeedsPairing, "Pairing needed: open the Halyard app on this computer to link it.")
		return &fatalWait{reason: "not paired; waiting for a pairing session", wait: 24 * time.Hour, pairable: true}
	}
	pctx, cancel := context.WithTimeout(ctx, s.until.Sub(d.Now())) // d.Now's clock
	defer cancel()
	go func() {
		select {
		case <-s.done:
			cancel()
		case <-pctx.Done():
		}
	}()
	end := func(state, id, reason string) {
		d.mu.Lock()
		d.endPairLocked(s, state, id, reason)
		d.mu.Unlock()
	}
	// Only the QR channel gets the session's time limit; when it ends, the
	// library disconnects the client by itself. The connection gets the
	// run's context: whatsmeow keeps that context for the whole connection
	// (the socket, the handlers and the reconnect it makes right after the
	// scan), so a context that ends with this function would cut the new
	// link off at once.
	qrChan, err := r.cli.QRChannel(pctx)
	if err != nil {
		end(tools.PairFailed, tools.PairEndStartFailed, "the pairing could not start")
		return fmt.Errorf("qr channel: %w", err)
	}
	if err := r.cli.Connect(ctx); err != nil {
		end(tools.PairFailed, tools.PairEndNoInternet, "no connection to WhatsApp")
		return fmt.Errorf("connect for pairing: %w", err)
	}
	closed := func(id, reason string) error {
		r.cli.Disconnect()
		end(tools.PairClosed, id, reason)
		d.SetState(tools.StateNeedsPairing, "The pairing session closed: "+reason+". Open the Halyard app on this computer to link it.")
		return &fatalWait{reason: "pairing session closed", wait: 24 * time.Hour, pairable: true}
	}
	failed := func(id, reason string) error {
		r.cli.Disconnect()
		end(tools.PairFailed, id, reason)
		d.SetState(tools.StateNeedsPairing, "Pairing failed: "+reason)
		return &fatalWait{reason: "pairing failed: " + reason, wait: 24 * time.Hour, pairable: true}
	}
	d.SetState(tools.StatePairing, "Waiting for the QR code to be scanned (shown only where the pairing was opened)")
	for {
		var item waclient.QRItem
		select {
		case <-pctx.Done():
			if ctx.Err() != nil {
				r.cli.Disconnect()
				end(tools.PairClosed, tools.PairEndStopped, "the daemon stopped")
				return ctx.Err()
			}
			if !s.open() {
				return closed(tools.PairEndConnClosed, "the connection that opened it closed")
			}
			return closed(tools.PairEndExpired, "the pairing window of "+pairWindow.String()+" ended")
		case it, ok := <-qrChan:
			if !ok {
				if pn, _ := r.cli.OwnID(); !pn.IsEmpty() {
					end(tools.PairPaired, "", "")
					d.noteUnlinked(ctx) // linked anew: maybe another account
					d.unblock(ctx)
					d.setStateFrom(tools.StatePairing, tools.StateConnecting, "Linked; connecting to WhatsApp")
					return nil
				}
				return closed(tools.PairEndPhoneEnded, "WhatsApp ended the pairing")
			}
			item = it
		}
		switch item.Event {
		case "code":
			d.mu.Lock()
			if s.open() {
				s.code, s.codeTTL, s.state = item.Code, d.Now().Add(item.Timeout), tools.PairCode
			}
			d.mu.Unlock()
		case "success":
			end(tools.PairPaired, "", "")
			d.noteUnlinked(ctx) // linked anew: maybe another account
			d.unblock(ctx)
			// "connected" comes only from the library's events.Connected,
			// after the reconnect that follows the scan.
			d.setStateFrom(tools.StatePairing, tools.StateConnecting, "Linked; connecting to WhatsApp")
			return nil
		case "timeout":
			return closed(tools.PairEndExpired, "the QR codes expired")
		default:
			if item.Err != nil {
				d.Log.Warnf("pairing event %s: %v", item.Event, item.Err)
			} else {
				d.Log.Infof("pairing event %s", item.Event)
			}
			switch item.Event {
			case "passkey-request", "passkey-confirmation":
				// WhatsApp asks for the account's passkey (or a code
				// compared with it) before it links a new device. Halyard
				// cannot answer that yet: end the session at once with its
				// own reason instead of waiting until it looks expired.
				return failed(tools.PairEndPasskey, "WhatsApp asks for this account's passkey to link a new device; Halyard cannot answer that yet")
			case "err-client-outdated":
				return failed(tools.PairEndOutdated, "err-client-outdated")
			case "err-scanned-without-multidevice":
				return failed(tools.PairEndNoMultiDev, "err-scanned-without-multidevice")
			case "error":
				return failed(tools.PairEndRefused, "error")
			}
		}
	}
}
