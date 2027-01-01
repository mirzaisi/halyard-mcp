// Package appshell is the native half of the Halyard window between the page
// (app/ui) and the daemon's owner-only pipe. It is independent of the window
// toolkit: the toolkit hands it each page message and shows what it emits.
//
// It decides nothing. Every protected action is a pending action in the
// daemon. The window opens a draft (action.open) and keeps the one-time
// value the daemon gives it; a press on Send hands the daemon the draft's id,
// the hash the page showed and that value, and the daemon checks them. An
// owner action (widen, resume, private reading off, codes shown, unlink) is
// asked for and pressed after the person confirmed it in the page's dialog.
// The one-time value never reaches the page.
//
// It logs nothing and keeps no page data on disk: names, texts, file names
// and the pairing code pass through memory only.
package appshell

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// Shell answers the page. The zero value is not usable; set Pipe.
type Shell struct {
	Pipe    string // the daemon's endpoint (paths.Paths.Pipe)
	Bin     string // folder holding halyard-daemon, for "Start Halyard"
	Version string // the window's version
	// Emit sends an event to the page. It must not block for long.
	Emit func(ev Event)
	// Poll is how often Watch asks the daemon for changes (default 2 s).
	Poll time.Duration
	// Now is for tests.
	Now func() time.Time
	// Setup registers AI clients on this computer (app.go). Nil: the client
	// operations answer not_available.
	Setup *Setup
	// Run runs a start-at-sign-in command (schtasks). Nil: the real
	// command, without a console window. Tests set a stand-in.
	Run func(argv []string) error
	// Open shows an address in the person's own browser (the toolkit's
	// OpenURL). It only ever gets one of downloadPages (open.go). Nil: the
	// "Get it" buttons answer not_available.
	Open func(url string) error
	// NoAutostart: this window never touches start at sign-in (the trial:
	// the task name is one per computer, so a trial would register its
	// temporary folder in the place of a real install).
	NoAutostart bool
	// ConfigPath is config.json, read here only while the daemon does not
	// answer. Empty: the page says the state is not known.
	ConfigPath string
	// DataDir is the data folder Settings shows. Empty: the page shows the
	// usual place.
	DataDir string
	// Procs finds and ends this install's daemon for "Restart Halyard"
	// (daemon.go). Nil: the system's processes.
	Procs Procs

	mu      sync.Mutex
	cli     *ipc.Client
	started *startState // the last "Start Halyard", nil: none
	// startMu: one Start at a time; startGen counts the daemons it started
	startMu  sync.Mutex
	startGen uint64
	// outcomes the window saw for drafts that are no longer pending, kept in
	// memory for the Approvals screen (the daemon lists only pending ones).
	outcomes map[string]draftOutcome
	pending  map[string]Draft  // last seen pending drafts, for outcomes
	opened   map[string]opened // drafts this window opened: what the page shows and the one-time value
	// asking: drafts the daemon is being asked about (how they ended); the
	// channel closes with the answer
	asking map[string]chan struct{}

	pairMu sync.Mutex
	pair   *pairRun // the open pairing session, nil: none

	tr testRead // the setup step's test read

	watchOnce sync.Once
	stop      chan struct{}
	autoOnce  sync.Once // start at sign-in brought up to date (status.go)

	rd readers // read-only calls on connections of their own (readOnly)
}

// Event goes to the page's watch listeners.
type Event map[string]any

func (s *Shell) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Request is one page message.
type Request struct {
	ID     int64           `json:"id"`
	Op     string          `json:"op"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Reply answers one Request.
type Reply struct {
	ID    int64  `json:"id"`
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error *Error `json:"error,omitempty"`
}

// MaxMessage caps one page message; nothing the page sends is near it.
const MaxMessage = 64 << 10

// Handle answers one raw page message. It never panics into the caller.
func (s *Shell) Handle(ctx context.Context, raw []byte) (out []byte) {
	var req Request
	reply := func(r Reply) []byte {
		r.ID = req.ID
		b, err := json.Marshal(r)
		if err != nil {
			b, _ = json.Marshal(Reply{ID: req.ID, Error: fail(codeInternal, "")})
		}
		return b
	}
	defer func() {
		if p := recover(); p != nil {
			out = reply(Reply{Error: fail(codeInternal, "")})
		}
	}()
	if len(raw) > MaxMessage {
		return reply(Reply{Error: fail(codeInvalid, "too_large")})
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return reply(Reply{Error: fail(codeInvalid, "")})
	}
	op := ops[req.Op]
	if op == nil {
		return reply(Reply{Error: fail(codeInvalid, "unknown_op")})
	}
	v, e := op(s, ctx, req.Params)
	if e != nil {
		return reply(Reply{Error: e})
	}
	return reply(Reply{OK: true, Data: v})
}

type opFunc func(s *Shell, ctx context.Context, params json.RawMessage) (any, *Error)

// ops is the whole page interface (the source object app/ui/app.js uses).
// Nothing else reaches the pipe: the page cannot name a pipe method.
var ops map[string]opFunc

func init() {
	ops = map[string]opFunc{
		"state":       (*Shell).opState,
		"drafts":      (*Shell).opDrafts,
		"draft":       (*Shell).opDraft,
		"decline":     (*Shell).opDecline,
		"send":        (*Shell).opSend,
		"edit":        (*Shell).opEdit,
		"confirm":     (*Shell).opConfirm,
		"narrow":      (*Shell).opNarrow,
		"pause":       (*Shell).opPause,
		"privateOn":   (*Shell).opPrivateOn,
		"hidingOn":    (*Shell).opHidingOn,
		"pairStart":   (*Shell).opPairStart,
		"pairCancel":  (*Shell).opPairCancel,
		"startDaemon": (*Shell).opStartDaemon,
		"watch":       (*Shell).opWatch,
		// schedule.go: Send later
		"scheduled":       (*Shell).opScheduled,
		"scheduleResolve": (*Shell).opScheduleResolve,
		"scheduleSet":     (*Shell).opScheduleSet,
		"scheduleChange":  (*Shell).opScheduleChange,
		"scheduleCancel":  (*Shell).opScheduleCancel,
		"scheduleSendNow": (*Shell).opScheduleSendNow,
		// app.go: lists from the daemon's app.* methods, AI clients through
		// internal/setup in this process
		"chats":      (*Shell).opChats,
		"stats":      (*Shell).opStats,
		"history":    (*Shell).opHistory,
		"clients":    (*Shell).opClients,
		"register":   (*Shell).opRegister,
		"unregister": (*Shell).opUnregister,
		"snippet":    (*Shell).opSnippet,
		"testRead":   (*Shell).opTestRead,
		"aiReads":    (*Shell).opAIReads,
		// open.go: a maker's download page in the person's browser, by id
		"openPage": (*Shell).opOpenPage,
		// status.go: start at sign-in (this process) and the Send card
		"setAutostart": (*Shell).opSetAutostart,
		"card":         (*Shell).opCard,
		"setCard":      (*Shell).opSetCard,
		// frontops.go: open the window at a draft the AI app cannot show
		"front":    (*Shell).opFront,
		"setFront": (*Shell).opSetFront,
		// update.go: the update notice; asking GitHub is the daemon's
		"update":        (*Shell).opUpdate,
		"updateCheck":   (*Shell).opUpdateCheck,
		"updateSet":     (*Shell).opUpdateSet,
		"updateLater":   (*Shell).opUpdateLater,
		"updateInstall": (*Shell).opUpdateInstall,
		"updateSeen":    (*Shell).opUpdateSeen,
	}
}

func notAvailable(*Shell, context.Context, json.RawMessage) (any, *Error) {
	return nil, fail(codeNotAvailable, "")
}

// decode reads params strictly: unknown fields are refused.
func decode(raw json.RawMessage, v any) *Error {
	if len(raw) == 0 || string(raw) == "null" {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fail(codeInvalid, "")
	}
	return nil
}

// ---------- the pipe ----------

var errStopped = fail(codeStopped, "")

func (s *Shell) client() (*ipc.Client, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cli != nil {
		return s.cli, nil
	}
	c, err := ipc.Dial(s.Pipe)
	if err != nil {
		return nil, errStopped
	}
	s.cli = c
	return c, nil
}

func (s *Shell) drop(c *ipc.Client) {
	s.mu.Lock()
	if s.cli == c {
		s.cli = nil
	}
	s.mu.Unlock()
	_ = c.Close()
}

// readOnly are the daemon methods the window only reads with. They go over
// connections of their own, at most maxReaders at once, so a slow list (the
// chats, the statistics) never queues the state, the drafts or a press behind
// it on one connection, and the watch loop never holds up a screen. Owner
// actions, pairing and presses stay on the main connection: the daemon ties
// an owner action to the connection that asked for it.
var readOnly = map[string]bool{
	"ping": true, "owner.state": true, "app.link": true, tools.OwnerConfig: true, "policy.get": true,
	"reading.privacy_get": true, "hiding.get": true, tools.ActionList: true, tools.AppChats: true,
	tools.AppStats: true, tools.AppHistory: true, tools.AppAIReads: true, tools.CardGet: true,
}

// maxReaders caps the window's read-only connections. The daemon reads with
// 4 connections to the store and answers at most 8 calls at once (ipc.MaxBusy)
// for every program together.
const maxReaders = 3

type readers struct {
	once   sync.Once
	slots  chan struct{}    // one per call in progress
	idle   chan *ipc.Client // connections waiting for the next call
	closed atomic.Bool
}

func (s *Shell) readPool() *readers {
	s.rd.once.Do(func() {
		s.rd.slots = make(chan struct{}, maxReaders)
		s.rd.idle = make(chan *ipc.Client, maxReaders)
	})
	return &s.rd
}

// errNoDaemon: no read-only connection could be opened.
var errNoDaemon = errors.New("the daemon does not answer")

// callRead runs a read-only method on a connection of its own.
func (s *Shell) callRead(ctx context.Context, method string, params any) (ipc.Response, error) {
	p := s.readPool()
	select {
	case p.slots <- struct{}{}:
	case <-ctx.Done():
		return ipc.Response{}, ctx.Err()
	}
	defer func() { <-p.slots }()
	var c *ipc.Client
	select {
	case c = <-p.idle:
	default:
		var err error
		if c, err = ipc.Dial(s.Pipe); err != nil {
			return ipc.Response{}, errNoDaemon
		}
	}
	resp, err := c.Call(ctx, method, params)
	if err != nil || p.closed.Load() {
		_ = c.Close()
		return resp, err
	}
	select {
	case p.idle <- c:
	default:
		_ = c.Close()
	}
	return resp, nil
}

// closeReaders closes the idle read-only connections; a call still in
// progress closes its own when it ends.
func (s *Shell) closeReaders() {
	p := s.readPool()
	p.closed.Store(true)
	for {
		select {
		case c := <-p.idle:
			_ = c.Close()
		default:
			return
		}
	}
}

// call runs one pipe method and returns the answer text.
func (s *Shell) call(ctx context.Context, method string, params any) (string, *Error) {
	if params == nil {
		params = struct{}{}
	}
	var resp ipc.Response
	var err error
	if readOnly[method] {
		resp, err = s.callRead(ctx, method, params)
	} else {
		c, e := s.client()
		if e != nil {
			return "", e
		}
		if resp, err = c.Call(ctx, method, params); err != nil {
			s.drop(c)
		}
	}
	if err != nil {
		switch {
		case errors.Is(err, errNoDaemon):
			return "", errStopped
		case errors.Is(err, ipc.ErrRequestTooLarge):
			return "", fail(codeInvalid, "too_large")
		case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
			// the call ran out of time: the daemon is there but slow, and
			// what it did is not known; never "not running"
			return "", fail(codeSlow, "")
		case ctx.Err() != nil:
			return "", fail(codeCancelled, "")
		}
		return "", errStopped
	}
	if resp.IsError {
		return "", daemonError(resp.Text)
	}
	return resp.Text, nil
}

// callJSON runs a method whose answer is JSON.
func (s *Shell) callJSON(ctx context.Context, method string, params, out any) *Error {
	text, e := s.call(ctx, method, params)
	if e != nil {
		return e
	}
	if err := json.Unmarshal([]byte(text), out); err != nil {
		return fail(codeInternal, "bad_answer")
	}
	return nil
}

// Close ends the watch loop and the pipe connections.
func (s *Shell) Close() {
	s.mu.Lock()
	if s.stop != nil {
		select {
		case <-s.stop:
		default:
			close(s.stop)
		}
	}
	c := s.cli
	s.cli = nil
	s.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
	s.closeReaders()
	s.stopPair()
	s.tr.mu.Lock()
	if s.tr.stop != nil {
		close(s.tr.stop)
		s.tr.stop = nil
	}
	s.tr.mu.Unlock()
}

// Ops lists the page interface, for the window's checks.
func Ops() []string {
	out := make([]string, 0, len(ops))
	for k := range ops {
		out = append(out, k)
	}
	return out
}
