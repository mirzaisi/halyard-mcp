// Package ipc is the local channel between halyard-mcp and the daemon: a named
// pipe on Windows, a unix socket elsewhere, both restricted to the owner. No
// TCP port is ever opened.
//
// Protocol: one JSON request per line, one JSON response per line.
package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// MaxLine caps one request or response line. A draft attachment travels as
// base64 inside JSON (4/3 of its size plus a little), so the largest
// attachment (16 MiB, internal/draft.MaxFileBytes) needs about 21.4 MiB; a
// test pushes one through the pipe.
const MaxLine = 24 << 20

// ErrRequestTooLarge is returned by the client, without sending anything,
// for a request longer than MaxLine.
var ErrRequestTooLarge = errors.New("the request is larger than the pipe accepts")

// Request is one call.
type Request struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response is the text answer of one call.
type Response struct {
	ID      int64  `json:"id"`
	Text    string `json:"text"`
	IsError bool   `json:"is_error,omitempty"`
	// After runs on the daemon side once the response was written to the
	// pipe, never when writing failed (read receipts for what was shown).
	After func() `json:"-"`
	// Record runs after After, under the same rule: the daemon's own notes
	// about an answer that went out (the read log of the window's "What
	// your AI read"). It never causes anything another person sees.
	Record func() `json:"-"`
}

// Handler answers one call.
type Handler func(ctx context.Context, method string, params json.RawMessage) Response

// ErrForeignServer means the pipe is served by a process of another user
// (Windows; a unix socket is in a folder only its owner can enter).
var ErrForeignServer = errors.New("the pipe is served by a process of another user; refusing to talk to it")

// ErrBusy means the pipe is there but took no connection in time: a server
// that does not answer, not a missing one.
var ErrBusy = errors.New("the pipe is there but takes no connection")

// ErrInUse means another process already serves this endpoint.
var ErrInUse = errors.New("ipc endpoint already in use")

// Limits on the daemon side (BUGS_FOUND, weak points). Each connection is
// answered one request at a time. Over all connections at most MaxBusy
// requests are handled at once, and at most MaxBig request lines longer
// than BigLine are read or handled at once: a request near MaxLine takes
// about 7 times its size in memory while it is handled. A request over a
// limit waits; its sender's write blocks on the pipe meanwhile.
const (
	MaxBusy = 8
	MaxBig  = 2
	BigLine = 1 << 20
)

// IdleTimeout closes a connection that sends no complete request for this
// long, so idle connections do not keep a goroutine and a pipe instance
// for ever. Client.Call redials on its next call; a request the daemon did
// not read cannot have been carried out. Tests may lower it.
var IdleTimeout = 10 * time.Minute

// WriteTimeout bounds writing one response to a client that does not read.
const WriteTimeout = 2 * time.Minute

type limits struct {
	busy chan struct{}
	big  chan struct{}
}

// GapWait is how long a client tries again when it finds no pipe at all:
// the daemon may be opening it again after it broke.
var GapWait = 300 * time.Millisecond

// Times of Serve's recovery; tests lower them.
var (
	// MaxBackoff is the longest wait after a failed Accept.
	MaxBackoff = time.Second
	// BrokenAfter: Accept failing without a break for this long means the
	// listener itself is broken; it is opened again.
	BrokenAfter = 10 * time.Second
	// ReopenFor is how long Serve tries to open a broken listener again
	// before it gives up with an error (the daemon then ends, and the
	// start at sign-in starts it anew).
	ReopenFor = time.Minute
)

// Quick are the methods answered without waiting for one of the MaxBusy
// slots: they read nothing, so a daemon whose slots are all held by slow
// calls still says that it runs (tools.Ping and tools.DaemonPhase).
var Quick = map[string]bool{"ping": true, "daemon.phase": true}

// Reopener is ServeOptions.Reopen for the endpoint name (ListenAgain).
func Reopener(name string) func() (net.Listener, error) {
	return func() (net.Listener, error) { return ListenAgain(name) }
}

// ServeOptions are Serve's ways to recover. All may be nil.
type ServeOptions struct {
	// Reopen opens the listener again after it broke. Nil: a broken
	// listener ends Serve with its error.
	Reopen func() (net.Listener, error)
	// Logf notes an Accept that failed and a listener opened again.
	Logf func(format string, args ...any)
}

// Serve answers connections on l until ctx ends or l is closed.
func Serve(ctx context.Context, l net.Listener, h Handler) error {
	return ServeWith(ctx, l, ServeOptions{}, h)
}

// ServeWith answers connections on l until ctx ends. No single connection
// ends it: a failed Accept is noted and tried again after a short wait
// (growing, at most MaxBackoff). A listener that is closed by something
// else than ctx, or whose Accept keeps failing for BrokenAfter, is opened
// again with o.Reopen; if that fails for ReopenFor, ServeWith returns the
// error.
func ServeWith(ctx context.Context, l net.Listener, o ServeOptions, h Handler) error {
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	var mu sync.Mutex
	cur := l
	stop := context.AfterFunc(ctx, func() {
		mu.Lock()
		cur.Close()
		mu.Unlock()
	})
	defer stop()
	lim := &limits{busy: make(chan struct{}, MaxBusy), big: make(chan struct{}, MaxBig)}
	var wg sync.WaitGroup
	defer wg.Wait()
	wait := func(d time.Duration) bool {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		}
	}
	backoff := time.Duration(0)
	var failingSince time.Time
	for {
		c, err := l.Accept()
		if err == nil {
			backoff, failingSince = 0, time.Time{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				serveConn(ctx, c, h, lim)
			}()
			continue
		}
		if ctx.Err() != nil {
			return nil
		}
		if failingSince.IsZero() {
			failingSince = time.Now()
		}
		broken := errors.Is(err, net.ErrClosed) || time.Since(failingSince) >= BrokenAfter
		if !broken {
			logf("pipe: accepting a connection failed, trying again: %v", err)
			backoff = min(max(2*backoff, 5*time.Millisecond), MaxBackoff)
			if !wait(backoff) {
				return nil
			}
			continue
		}
		if o.Reopen == nil {
			return err
		}
		logf("pipe: the listener broke, opening it again: %v", err)
		l.Close()
		nl, rerr := reopen(ctx, o.Reopen, wait, logf)
		if rerr != nil {
			if ctx.Err() != nil {
				return nil
			}
			return rerr
		}
		mu.Lock()
		cur, l = nl, nl
		mu.Unlock()
		if ctx.Err() != nil {
			nl.Close()
			return nil
		}
		logf("pipe: opened again")
		backoff, failingSince = 0, time.Time{}
	}
}

// reopen tries open until it succeeds or ReopenFor has passed.
func reopen(ctx context.Context, open func() (net.Listener, error), wait func(time.Duration) bool, logf func(string, ...any)) (net.Listener, error) {
	since := time.Now()
	backoff := time.Duration(0)
	for {
		nl, err := open()
		if err == nil {
			return nl, nil
		}
		if time.Since(since) >= ReopenFor {
			return nil, fmt.Errorf("the pipe could not be opened again for %v: %w", ReopenFor, err)
		}
		logf("pipe: opening it again failed, trying again: %v", err)
		backoff = min(max(2*backoff, 5*time.Millisecond), MaxBackoff)
		if !wait(backoff) {
			return nil, ctx.Err()
		}
	}
}

// conn identifies one accepted connection to handlers (ConnID, OnClose), so
// something a connection opened can be answered to that connection only,
// such as a pairing session's QR codes.
type conn struct {
	id      uint64
	mu      sync.Mutex
	onClose []func()
	closed  bool
}

type connKey struct{}

var connIDs atomic.Uint64

// ConnID returns the id of the connection a call arrived on, 0 outside Serve.
// Ids are never reused while the daemon runs.
func ConnID(ctx context.Context) uint64 {
	if c, ok := ctx.Value(connKey{}).(*conn); ok {
		return c.id
	}
	return 0
}

// OnClose runs f once the connection a call arrived on is closed. It
// reports false (and does not keep f) outside Serve or after the close.
func OnClose(ctx context.Context, f func()) bool {
	c, ok := ctx.Value(connKey{}).(*conn)
	if !ok {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	c.onClose = append(c.onClose, f)
	return true
}

// WithConn gives ctx a connection identity like Serve does (tests).
func WithConn(ctx context.Context) (context.Context, func()) {
	c := &conn{id: connIDs.Add(1)}
	return context.WithValue(ctx, connKey{}, c), c.close
}

func (c *conn) close() {
	c.mu.Lock()
	fs := c.onClose
	c.onClose, c.closed = nil, true
	c.mu.Unlock()
	for _, f := range fs {
		f()
	}
}

func serveConn(ctx context.Context, c net.Conn, h Handler, lim *limits) {
	defer c.Close()
	// a connection blocked in a read ends with the server
	defer context.AfterFunc(ctx, func() { c.Close() })()
	ctx, closed := WithConn(ctx)
	defer closed()
	r := bufio.NewReaderSize(c, 64<<10)
	enc := json.NewEncoder(c)
	enc.SetEscapeHTML(false)
	for {
		_ = c.SetReadDeadline(time.Now().Add(IdleTimeout))
		line, big, err := lim.readRequest(ctx, r)
		if err != nil {
			return
		}
		var req Request
		var resp Response
		perr := json.Unmarshal(line, &req)
		// a quick method needs no slot: "it runs" is answered also while
		// slow calls hold all of them
		quick := perr == nil && Quick[req.Method]
		if !quick {
			select {
			case lim.busy <- struct{}{}:
			case <-ctx.Done():
				if big {
					<-lim.big
				}
				return
			}
		}
		if perr != nil {
			resp = Response{IsError: true, Text: "bad request"}
		} else {
			cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			resp = h(cctx, req.Method, req.Params)
			cancel()
			resp.ID = req.ID
		}
		line, req.Params = nil, nil
		_ = c.SetWriteDeadline(time.Now().Add(WriteTimeout))
		err = enc.Encode(resp)
		if !quick {
			<-lim.busy
		}
		if big {
			<-lim.big
		}
		if err != nil {
			return
		}
		if resp.After != nil {
			resp.After()
		}
		if resp.Record != nil {
			resp.Record()
		}
	}
}

// readRequest reads one request line. Once the line passes BigLine it
// waits for one of the MaxBig slots for long lines and keeps it (big =
// true); the caller gives it back after the answer.
func (lim *limits) readRequest(ctx context.Context, r *bufio.Reader) (line []byte, big bool, err error) {
	defer func() {
		if err != nil && big {
			<-lim.big
			big = false
		}
	}()
	var buf []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return nil, big, err
		}
		buf = append(buf, chunk...)
		if len(buf) > MaxLine {
			return nil, big, errors.New("line too long")
		}
		if !big && len(buf) > BigLine {
			select {
			case lim.big <- struct{}{}:
				big = true
			case <-ctx.Done():
				return nil, big, ctx.Err()
			}
		}
		if !isPrefix {
			return buf, big, nil
		}
	}
}

func readLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		buf = append(buf, chunk...)
		if len(buf) > MaxLine {
			return nil, errors.New("line too long")
		}
		if !isPrefix {
			return buf, nil
		}
	}
}

// Client is one connection to the daemon. It is safe for concurrent use;
// calls are serialized.
type Client struct {
	mu   sync.Mutex
	conn net.Conn
	r    *bufio.Reader
	next int64
	addr string
	// hello is sent first on every new connection Call dials by itself
	// (SetHello), so what the daemon keeps per connection survives a redial
	hello       string
	helloParams json.RawMessage
}

// SetHello names a request that Call sends first on every connection it
// redials by itself after a broken one, before the request that found it
// broken. Its answer is not looked at. halyard-mcp uses it to name the AI
// client again after the daemon restarted.
func (c *Client) SetHello(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.hello, c.helloParams = method, raw
	c.mu.Unlock()
	return nil
}

// Dial connects to the daemon's endpoint.
func Dial(addr string) (*Client, error) {
	c, err := dial(addr, 3*time.Second)
	if err != nil {
		return nil, err
	}
	return &Client{conn: c, r: bufio.NewReaderSize(c, 64<<10), addr: addr}, nil
}

// Close closes the connection.
func (c *Client) Close() error { return c.conn.Close() }

// Call sends one request and waits for its response. On a broken connection
// it redials once (the daemon may have restarted).
func (c *Client) Call(ctx context.Context, method string, params any) (Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	raw, err := json.Marshal(params)
	if err != nil {
		return Response{}, err
	}
	resp, err := c.call(ctx, method, raw)
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, ErrRequestTooLarge) {
		if nc, derr := dial(c.addr, 3*time.Second); derr == nil {
			c.conn.Close()
			c.conn, c.r = nc, bufio.NewReaderSize(nc, 64<<10)
			if c.hello != "" {
				_, _ = c.call(ctx, c.hello, c.helloParams)
			}
			resp, err = c.call(ctx, method, raw)
		}
	}
	return resp, err
}

func (c *Client) call(ctx context.Context, method string, raw json.RawMessage) (Response, error) {
	c.next++
	req := Request{ID: c.next, Method: method, Params: raw}
	b, _ := json.Marshal(req)
	if len(b) >= MaxLine {
		return Response{}, ErrRequestTooLarge
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = c.conn.SetDeadline(dl)
	} else {
		_ = c.conn.SetDeadline(time.Now().Add(3 * time.Minute))
	}
	if _, err := c.conn.Write(append(b, '\n')); err != nil {
		return Response{}, err
	}
	line, err := readLine(c.r)
	if err != nil {
		if err == io.EOF {
			return Response{}, errors.New("daemon closed the connection")
		}
		return Response{}, err
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return Response{}, err
	}
	if resp.ID != req.ID {
		return Response{}, fmt.Errorf("response id %d for request %d", resp.ID, req.ID)
	}
	return resp, nil
}
