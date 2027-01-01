package appshell

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"rsc.io/qr"

	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// Linking follows the daemon (internal/daemon/pair.go): pair.begin opens a
// pairing session of at most five minutes for the pipe connection it
// arrives on, and pair.status gives the current code only to that
// connection. The window opens a connection of its own for each session,
// so the shared connection breaking or another call failing cannot end it,
// and closing that connection ends the session (pairCancel, leaving the
// step, closing the window).
//
// The code is a secret. It stays in this process's memory: it is turned
// into the QR module grid here and only the grid goes to the page (the
// page draws it into an SVG and drops it when the step is left; it never
// goes into the URL, a log or a file). Nothing here logs.

// pairStatus is daemon.PairStatus.
type pairStatus struct {
	State  string `json:"state"` // waiting, code, paired, closed, failed
	Reason string `json:"reason"`
	// ReasonID is the stable name of why it ended (tools.PairEnd*); the
	// human Reason is the fallback for an older daemon.
	ReasonID string `json:"reason_id"`
	Code     string `json:"code"`
	CodeTTL  int64  `json:"code_expires"` // Unix seconds
	Until    int64  `json:"until"`
}

// PairPoll is how often the window asks for the session's state.
var PairPoll = time.Second

type pairRun struct {
	cli  *ipc.Client
	stop chan struct{}
	done chan struct{}
}

// pairErrors maps the daemon's pairing texts to the page's pair.error
// codes (docs/APP_UI.md "Events"). The daemon has no codes for them yet.
var pairErrors = []struct{ part, code string }{
	{"no connection to WhatsApp", "no_internet"},
	{"err-client-outdated", "outdated"},
	{"the QR codes expired", "expired"},
	{"pairing window", "expired"},
	{"another pairing session is open", "busy"},
	{"locked or banned", "blocked"},
	{"passkey", "passkey"},
}

// pairReasons maps the daemon's stable reasons (tools.PairEnd*) to the
// page's pair.error codes.
var pairReasons = map[string]string{
	tools.PairEndExpired: "expired", tools.PairEndNoInternet: "no_internet", tools.PairEndOutdated: "outdated",
	tools.PairEndPasskey: "passkey",
}

func pairCodeOf(st pairStatus) string {
	if c := pairReasons[st.ReasonID]; c != "" {
		return c
	}
	return pairError(st.Reason)
}

func pairError(text string) string {
	for _, e := range pairErrors {
		if strings.Contains(text, e.part) {
			return e.code
		}
	}
	return "refused"
}

func (s *Shell) opPairStart(ctx context.Context, _ json.RawMessage) (any, *Error) {
	s.pairMu.Lock()
	defer s.pairMu.Unlock()
	if s.pair != nil {
		select {
		case <-s.pair.done:
			s.pair = nil
		default:
			return result(nil), nil // one session at a time; it is running
		}
	}
	c, err := ipc.Dial(s.Pipe)
	if err != nil {
		return result(errStopped), nil
	}
	resp, err := c.Call(ctx, "pair.begin", struct{}{})
	if err != nil {
		_ = c.Close()
		return result(errStopped), nil
	}
	if resp.IsError {
		_ = c.Close()
		if strings.HasPrefix(resp.Text, "this computer is already linked") {
			s.emit(Event{"type": "pair.success"})
			s.emit(Event{"type": "state"})
			return result(nil), nil
		}
		code := pairError(resp.Text)
		s.emit(Event{"type": "pair.error", "code": code})
		return result(fail(codeNotPending, code)), nil
	}
	p := &pairRun{cli: c, stop: make(chan struct{}), done: make(chan struct{})}
	s.pair = p
	go s.pairLoop(p)
	return result(nil), nil
}

// opPairCancel ends the session: closing its connection makes the daemon
// close it and forget the code.
func (s *Shell) opPairCancel(context.Context, json.RawMessage) (any, *Error) {
	s.stopPair()
	return result(nil), nil
}

func (s *Shell) stopPair() {
	s.pairMu.Lock()
	p := s.pair
	s.pair = nil
	s.pairMu.Unlock()
	if p == nil {
		return
	}
	select {
	case <-p.stop:
	default:
		close(p.stop)
	}
	_ = p.cli.Close()
	<-p.done
}

func (s *Shell) pairLoop(p *pairRun) {
	defer close(p.done)
	defer p.cli.Close()
	t := time.NewTicker(PairPoll)
	defer t.Stop()
	last, n := "", 0
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		resp, err := p.cli.Call(ctx, "pair.status", struct{}{})
		cancel()
		select {
		case <-p.stop:
			return // cancelled by the window: no event
		default:
		}
		if err != nil {
			s.emit(Event{"type": "state"}) // the daemon went away; the page shows it
			return
		}
		var st pairStatus
		if resp.IsError || json.Unmarshal([]byte(resp.Text), &st) != nil {
			s.emit(Event{"type": "pair.error", "code": "refused"})
			return
		}
		switch st.State {
		case "paired":
			s.emit(Event{"type": "pair.success"})
			s.emit(Event{"type": "state"})
			return
		case "closed", "failed":
			s.emit(Event{"type": "pair.error", "code": pairCodeOf(st)})
			return
		}
		if st.Code != "" && st.Code != last {
			if grid := qrGrid(st.Code); grid != nil {
				last, n = st.Code, n+1
				s.emit(Event{"type": "pair.code", "grid": grid, "expires_at": st.CodeTTL * 1000, "n": n})
			}
		}
		select {
		case <-p.stop:
			return
		case <-t.C:
		}
	}
}

// qrGrid is the module matrix of the code (1 dark, 0 light), without the
// quiet zone; the page adds it.
func qrGrid(code string) [][]int {
	q, err := qr.Encode(code, qr.L)
	if err != nil {
		return nil
	}
	g := make([][]int, q.Size)
	for y := range g {
		g[y] = make([]int, q.Size)
		for x := range g[y] {
			if q.Black(x, y) {
				g[y][x] = 1
			}
		}
	}
	return g
}
