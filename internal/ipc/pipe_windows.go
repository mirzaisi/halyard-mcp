//go:build windows

package ipc

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Listen creates the named pipe. Only the current user's SID gets access
// (protected DACL), remote clients are rejected, and the first instance flag
// makes the call fail if any other process already owns the name.
func Listen(name string) (net.Listener, error) { return listen(name, false) }

// ListenAgain opens the pipe again after its listener broke (ServeOptions.
// Reopen). Connections of the broken listener may still hold instances of
// the name, so if the name is still in use the first-instance check is left
// out: the instances then belong to this process. A client talks only to a
// server of its own user in any case (checkServerOwner).
func ListenAgain(name string) (net.Listener, error) {
	l, err := listen(name, false)
	if errors.Is(err, ErrInUse) {
		return listen(name, true)
	}
	return l, err
}

func listen(name string, joining bool) (net.Listener, error) {
	sid, err := currentUserSID()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + sid + ")")
	if err != nil {
		return nil, err
	}
	l := &pipeListener{name: name, sa: &windows.SecurityAttributes{
		Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}}
	l.closeEv, err = windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	if l.aop, err = newPipeOp(0); err != nil {
		windows.CloseHandle(l.closeEv)
		return nil, err
	}
	h, err := l.instance(!joining)
	if err != nil {
		windows.CloseHandle(l.closeEv)
		l.aop.close()
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, ErrInUse
		}
		return nil, err
	}
	l.next = h
	return l, nil
}

func currentUserSID() (string, error) {
	tok := windows.GetCurrentProcessToken()
	u, err := tok.GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String(), nil
}

type pipeListener struct {
	name    string
	sa      *windows.SecurityAttributes
	mu      sync.Mutex
	next    windows.Handle
	closed  bool
	closeEv windows.Handle
	// acceptMu: one Accept at a time uses aop, the heap memory its
	// ConnectNamedPipe hands to the kernel (see pipeOp)
	acceptMu sync.Mutex
	aop      *pipeOp
}

func (l *pipeListener) instance(first bool) (windows.Handle, error) {
	n, err := windows.UTF16PtrFromString(l.name)
	if err != nil {
		return 0, err
	}
	flags := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED)
	if first {
		flags |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
	}
	return windows.CreateNamedPipe(n, flags,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		windows.PIPE_UNLIMITED_INSTANCES, 64<<10, 64<<10, 0, l.sa)
}

// gone reports a client that connected and went away again before the
// connection was accepted (ERROR_NO_DATA, 232, and its relatives). That
// is never a reason to stop listening: the instance is reset and waits for
// the next client.
func gone(err error) bool {
	return errors.Is(err, windows.ERROR_NO_DATA) || errors.Is(err, windows.ERROR_BROKEN_PIPE) ||
		errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED)
}

func (l *pipeListener) Accept() (net.Conn, error) {
	l.acceptMu.Lock()
	defer l.acceptMu.Unlock()
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil, net.ErrClosed
	}
	h := l.next
	l.next = 0
	l.mu.Unlock()
	if h == 0 {
		var err error
		if h, err = l.instance(false); err != nil {
			return nil, err
		}
	}
	op := l.aop
	for {
		err := windows.ConnectNamedPipe(h, &op.ov)
		if errors.Is(err, windows.ERROR_IO_PENDING) {
			r, werr := windows.WaitForMultipleObjects([]windows.Handle{op.ov.HEvent, l.closeEv}, false, windows.INFINITE)
			if werr != nil || r != windows.WAIT_OBJECT_0 {
				_ = windows.CancelIoEx(h, &op.ov)
				_ = windows.GetOverlappedResult(h, &op.ov, &op.n, true)
				windows.CloseHandle(h)
				return nil, net.ErrClosed
			}
			err = windows.GetOverlappedResult(h, &op.ov, &op.n, true)
		}
		if err == nil || errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			break
		}
		if gone(err) && !l.isClosed() {
			// the same instance serves the next client: there is no moment
			// without one to connect to
			_ = windows.DisconnectNamedPipe(h)
			continue
		}
		windows.CloseHandle(h)
		return nil, err
	}
	// The next client's instance exists before this one is handed out, so a
	// client never finds the name missing between two connections. If it
	// cannot be made now, the next Accept tries again.
	l.mu.Lock()
	if !l.closed && l.next == 0 {
		if nh, err := l.instance(false); err == nil {
			l.next = nh
		}
	}
	l.mu.Unlock()
	c, err := newPipeConn(h, true)
	if err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return c, nil
}

func (l *pipeListener) isClosed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closed
}

func (l *pipeListener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	_ = windows.SetEvent(l.closeEv)
	if l.next != 0 {
		windows.CloseHandle(l.next)
		l.next = 0
	}
	l.mu.Unlock()
	// an Accept in progress sees closeEv, cancels and waits for its
	// operation; only then may its memory and event go
	l.acceptMu.Lock()
	l.aop.close()
	l.acceptMu.Unlock()
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr(l.name) }

type pipeAddr string

func (a pipeAddr) Network() string { return "pipe" }
func (a pipeAddr) String() string  { return string(a) }

func dial(name string, timeout time.Duration) (net.Conn, error) {
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	deadline := start.Add(timeout)
	for {
		// SECURITY_IDENTIFICATION: a fake server may identify us but never
		// act as us.
		h, err := windows.CreateFile(n, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
		if err == nil {
			// pipe names are shared by all users: talk only to a server
			// that runs as the current user
			if err := checkServerOwner(h); err != nil {
				windows.CloseHandle(h)
				return nil, err
			}
			c, err := newPipeConn(h, false)
			if err != nil {
				windows.CloseHandle(h)
				return nil, err
			}
			return c, nil
		}
		// ERROR_FILE_NOT_FOUND: no instance at all, which also happens for
		// a moment while the daemon opens the pipe again; it is tried again
		// briefly, so a short gap never reads as "not running"
		if errors.Is(err, windows.ERROR_PIPE_BUSY) && time.Now().After(deadline) {
			return nil, fmt.Errorf("%w (%v)", ErrBusy, err)
		}
		if time.Now().After(deadline) || !(errors.Is(err, windows.ERROR_PIPE_BUSY) ||
			errors.Is(err, windows.ERROR_FILE_NOT_FOUND) && time.Since(start) < GapWait) {
			return nil, err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func checkServerOwner(h windows.Handle) error {
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(h, &pid); err != nil {
		return err
	}
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ErrForeignServer // cannot even query it: not ours
	}
	defer windows.CloseHandle(p)
	var tok windows.Token
	if err := windows.OpenProcessToken(p, windows.TOKEN_QUERY, &tok); err != nil {
		return ErrForeignServer
	}
	defer tok.Close()
	u, err := tok.GetTokenUser()
	if err != nil {
		return ErrForeignServer
	}
	me, err := currentUserSID()
	if err != nil {
		return err
	}
	if u.User.Sid.String() != me {
		return ErrForeignServer
	}
	return nil
}

// pipeOp is the memory one overlapped operation hands to the kernel: the
// OVERLAPPED structure, the byte count and the data buffer. The kernel
// writes into all three after the call that started the operation has
// returned, so they must never move or be reused while it is pending: they
// live on the heap (Go never moves heap objects), owned by the connection or
// listener, and every operation is waited for before its pipeOp is used
// again. Before, they were locals the compiler kept on the goroutine stack;
// Go copies a stack when it grows, the kernel then wrote the result into
// memory the stack had left, and the process crashed ("unexpected signal"
// with 20 clients at once).
type pipeOp struct {
	ov  windows.Overlapped
	n   uint32
	buf []byte
}

// flushWait is how long Close waits for a client to read the last answer.
const flushWait = 5 * time.Second

// opBuf is the size of each direction's buffer: a read returns at most this
// much, a write is sent in pieces of this size.
const opBuf = 16 << 10

func newPipeOp(buf int) (*pipeOp, error) {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	op := &pipeOp{buf: make([]byte, buf)}
	op.ov.HEvent = ev
	return op, nil
}

func (op *pipeOp) close() { windows.CloseHandle(op.ov.HEvent) }

// pipeConn does overlapped I/O so deadlines work.
type pipeConn struct {
	h      windows.Handle
	server bool
	mu     sync.Mutex // deadlines
	rdl    time.Time
	wdl    time.Time
	// one operation at a time per direction; Close takes both to wait for
	// the operations in flight
	rmu, wmu sync.Mutex
	rop, wop *pipeOp
	closing  atomic.Bool
	once     sync.Once
}

func newPipeConn(h windows.Handle, server bool) (*pipeConn, error) {
	rop, err := newPipeOp(opBuf)
	if err != nil {
		return nil, err
	}
	wop, err := newPipeOp(opBuf)
	if err != nil {
		rop.close()
		return nil, err
	}
	return &pipeConn{h: h, server: server, rop: rop, wop: wop}, nil
}

// io runs one overlapped read or write of at most opBuf bytes through op's
// own buffer and waits until the kernel is done with op.
func (c *pipeConn) io(b []byte, write bool) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	op, mu := c.rop, &c.rmu
	if write {
		op, mu = c.wop, &c.wmu
	}
	mu.Lock()
	defer mu.Unlock()
	if c.closing.Load() {
		return 0, io.EOF
	}
	n := min(len(b), len(op.buf))
	op.n = 0
	var err error
	if write {
		copy(op.buf, b[:n])
		err = windows.WriteFile(c.h, op.buf[:n], &op.n, &op.ov)
	} else {
		err = windows.ReadFile(c.h, op.buf[:n], &op.n, &op.ov)
	}
	if err == nil || errors.Is(err, windows.ERROR_IO_PENDING) {
		// Close may have started after the check above and cancelled what
		// was pending before this operation began: cancel it here then.
		if c.closing.Load() {
			_ = windows.CancelIoEx(c.h, &op.ov)
		}
		c.mu.Lock()
		dl := c.rdl
		if write {
			dl = c.wdl
		}
		c.mu.Unlock()
		wait := uint32(windows.INFINITE)
		if !dl.IsZero() {
			d := time.Until(dl)
			if d < 0 {
				d = 0
			}
			wait = uint32(d / time.Millisecond)
		}
		r, _ := windows.WaitForSingleObject(op.ov.HEvent, wait)
		if r == uint32(windows.WAIT_TIMEOUT) {
			_ = windows.CancelIoEx(c.h, &op.ov)
			_ = windows.GetOverlappedResult(c.h, &op.ov, &op.n, true)
			if !write && op.n > 0 { // the read finished just before the cancel
				return copy(b, op.buf[:op.n]), nil
			}
			return int(op.n), os.ErrDeadlineExceeded
		}
		// waits for the operation in any case (also if the wait failed)
		err = windows.GetOverlappedResult(c.h, &op.ov, &op.n, true)
	}
	got := int(op.n)
	if !write {
		got = copy(b, op.buf[:op.n])
	}
	if err != nil {
		if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_NO_DATA) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) || errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
			return got, io.EOF
		}
		return got, err
	}
	if !write && got == 0 {
		return 0, io.EOF
	}
	return got, nil
}

func (c *pipeConn) Read(b []byte) (int, error) { return c.io(b, false) }

func (c *pipeConn) Write(b []byte) (int, error) {
	total := 0
	for total < len(b) {
		n, err := c.io(b[total:], true)
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// Close stops the connection. Pending operations are cancelled and waited
// for before the handle is closed, so no operation ever runs on a closed
// handle, whose number Windows may already have given to another one.
func (c *pipeConn) Close() error {
	c.once.Do(func() {
		c.closing.Store(true)
		if c.server {
			// The last answer should reach the client, but FlushFileBuffers
			// waits until the client has read everything: a client that
			// never reads would hold this connection, its goroutine and its
			// pipe instance for good. Wait a little, then disconnect, which
			// ends a flush still waiting; the handle is closed only after
			// the flush returned.
			flushed := make(chan struct{})
			go func() {
				_ = windows.FlushFileBuffers(c.h)
				close(flushed)
			}()
			select {
			case <-flushed:
			case <-time.After(flushWait):
			}
			_ = windows.DisconnectNamedPipe(c.h)
			<-flushed
		}
		_ = windows.CancelIoEx(c.h, nil)
		c.rmu.Lock()
		c.wmu.Lock()
		windows.CloseHandle(c.h)
		c.rop.close()
		c.wop.close()
		c.wmu.Unlock()
		c.rmu.Unlock()
	})
	return nil
}

func (c *pipeConn) LocalAddr() net.Addr  { return pipeAddr("local") }
func (c *pipeConn) RemoteAddr() net.Addr { return pipeAddr("remote") }

func (c *pipeConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.rdl, c.wdl = t, t
	c.mu.Unlock()
	return nil
}

func (c *pipeConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.rdl = t
	c.mu.Unlock()
	return nil
}

func (c *pipeConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.wdl = t
	c.mu.Unlock()
	return nil
}
