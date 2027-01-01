package ipc

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func serveTest(t *testing.T, h Handler) string {
	t.Helper()
	addr := testAddr(t)
	l, err := Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = Serve(ctx, l, h); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("server did not stop")
		}
	})
	return addr
}

// At most MaxBusy requests are handled at once over all connections, and at
// most MaxBig long lines; every request is still answered.
func TestRequestsAtOnceAreLimited(t *testing.T) {
	var now, most, bigNow, bigMost atomic.Int32
	addr := serveTest(t, func(ctx context.Context, method string, params json.RawMessage) Response {
		n := now.Add(1)
		defer now.Add(-1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		if method == "big" {
			b := bigNow.Add(1)
			defer bigNow.Add(-1)
			for m := bigMost.Load(); b > m && !bigMost.CompareAndSwap(m, b); m = bigMost.Load() {
			}
		}
		time.Sleep(50 * time.Millisecond)
		return Response{Text: method}
	})
	var wg sync.WaitGroup
	var failed atomic.Int32
	big := strings.Repeat("b", BigLine+10)
	for i := 0; i < 3*MaxBusy; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, err := Dial(addr)
			if err != nil {
				failed.Add(1)
				return
			}
			defer c.Close()
			method, params := "small", any(nil)
			if i%3 == 0 {
				method, params = "big", map[string]string{"x": big}
			}
			if r, err := c.Call(context.Background(), method, params); err != nil || r.Text != method {
				failed.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if failed.Load() > 0 {
		t.Fatalf("%d requests failed", failed.Load())
	}
	if most.Load() > MaxBusy || bigMost.Load() > MaxBig {
		t.Fatalf("handled at once: %d (limit %d), long lines %d (limit %d)", most.Load(), MaxBusy, bigMost.Load(), MaxBig)
	}
	if most.Load() < 2 {
		t.Fatalf("requests were not handled in parallel at all (%d)", most.Load())
	}
}

// A connection that sends nothing is closed after IdleTimeout; the client
// redials on its next call and gets the answer once.
func TestIdleConnectionIsClosed(t *testing.T) {
	old := IdleTimeout
	IdleTimeout = 300 * time.Millisecond
	t.Cleanup(func() { IdleTimeout = old })
	var calls atomic.Int32
	addr := serveTest(t, func(ctx context.Context, method string, params json.RawMessage) Response {
		calls.Add(1)
		return Response{Text: "pong"}
	})
	c, err := Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if r, err := c.Call(context.Background(), "ping", nil); err != nil || r.Text != "pong" {
		t.Fatalf("first call: %v %q", err, r.Text)
	}
	// the server closes the idle connection: a raw read sees the end
	_ = c.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 1)
	start := time.Now()
	if _, err := c.conn.Read(buf); err == nil {
		t.Fatal("the idle connection was not closed")
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("closed only after %s", d)
	}
	if r, err := c.Call(context.Background(), "ping", nil); err != nil || r.Text != "pong" {
		t.Fatalf("call after the idle close: %v %q", err, r.Text)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("handler ran %d times for 2 calls", n)
	}
}
