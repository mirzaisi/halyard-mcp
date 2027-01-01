package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func echo(ctx context.Context, method string, params json.RawMessage) Response {
	return Response{Text: method}
}

// serveBG runs ServeWith until the test ends and returns its result channel.
func serveBG(t *testing.T, l net.Listener, o ServeOptions, h Handler) (chan error, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ServeWith(ctx, l, o, h) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("Serve did not end")
		}
	})
	return done, cancel
}

func callOnce(t *testing.T, addr, method string) {
	t.Helper()
	c, err := Dial(addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, err := c.Call(ctx, method, nil)
	if err != nil || r.Text != method {
		t.Fatalf("call %s: %v %q", method, err, r.Text)
	}
}

// flaky fails its first fails Accepts with an error that is not a closed
// listener.
type flaky struct {
	net.Listener
	fails atomic.Int32
}

func (f *flaky) Accept() (net.Conn, error) {
	if f.fails.Add(-1) >= 0 {
		return nil, errors.New("made-up accept failure")
	}
	return f.Listener.Accept()
}

// An Accept that fails with another error is noted and tried again; the
// next call answers.
func TestServeGoesOnAfterAFailedAccept(t *testing.T) {
	addr := testAddr(t)
	l, err := Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	f := &flaky{Listener: l}
	f.fails.Store(5)
	var mu sync.Mutex
	var notes []string
	done, _ := serveBG(t, f, ServeOptions{Logf: func(format string, a ...any) {
		mu.Lock()
		notes = append(notes, format)
		mu.Unlock()
	}}, echo)
	callOnce(t, addr, "after-failures")
	select {
	case err := <-done:
		t.Fatalf("Serve ended: %v", err)
	default:
	}
	mu.Lock()
	defer mu.Unlock()
	if len(notes) != 5 || !strings.Contains(notes[0], "trying again") {
		t.Fatalf("failed accepts not noted: %q", notes)
	}
}

// breaking reports a closed listener once, as a listener that broke under
// Serve would.
type breaking struct {
	net.Listener
	once sync.Once
}

func (b *breaking) Accept() (net.Conn, error) {
	var broke bool
	b.once.Do(func() { broke = true })
	if broke {
		b.Listener.Close()
		return nil, net.ErrClosed
	}
	return b.Listener.Accept()
}

// A listener that breaks is opened again, and the next call answers. Opening
// it fails a few times first.
func TestServeOpensABrokenListenerAgain(t *testing.T) {
	addr := testAddr(t)
	l, err := Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	var tries atomic.Int32
	reopen := func() (net.Listener, error) {
		if tries.Add(1) <= 3 {
			return nil, errors.New("made-up open failure")
		}
		return Listen(addr)
	}
	done, _ := serveBG(t, &breaking{Listener: l}, ServeOptions{Reopen: reopen}, echo)
	callOnce(t, addr, "after-reopen")
	if n := tries.Load(); n != 4 {
		t.Fatalf("opened %d times, want 4", n)
	}
	select {
	case err := <-done:
		t.Fatalf("Serve ended: %v", err)
	default:
	}
}

// A listener that cannot be opened again for ReopenFor ends Serve with an
// error (the daemon then exits and is started anew).
func TestServeGivesUpAfterReopenFor(t *testing.T) {
	old := ReopenFor
	ReopenFor = 200 * time.Millisecond
	defer func() { ReopenFor = old }()
	l, err := Listen(testAddr(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := time.Now()
	err = ServeWith(ctx, &breaking{Listener: l}, ServeOptions{Reopen: func() (net.Listener, error) {
		return nil, errors.New("made-up open failure")
	}}, echo)
	if err == nil || !strings.Contains(err.Error(), "made-up open failure") {
		t.Fatalf("Serve: %v", err)
	}
	if d := time.Since(start); d < ReopenFor || d > 10*time.Second {
		t.Fatalf("gave up after %v", d)
	}
}

// ping needs none of the MaxBusy slots: with all of them held by slow calls
// it still answers at once.
func TestPingAnswersWhileAllSlotsAreBusy(t *testing.T) {
	addr := testAddr(t)
	l, err := Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var started sync.WaitGroup
	started.Add(MaxBusy)
	serveBG(t, l, ServeOptions{}, func(ctx context.Context, method string, params json.RawMessage) Response {
		if method == "slow" {
			started.Done()
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return Response{Text: method}
	})
	var wg sync.WaitGroup
	for range MaxBusy {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := Dial(addr)
			if err != nil {
				t.Error(err)
				started.Done()
				return
			}
			defer c.Close()
			_, _ = c.Call(context.Background(), "slow", nil)
		}()
	}
	started.Wait()
	begin := time.Now()
	callOnce(t, addr, "ping")
	if d := time.Since(begin); d > 5*time.Second {
		t.Fatalf("ping waited %v", d)
	}
	close(release)
	wg.Wait()
}
