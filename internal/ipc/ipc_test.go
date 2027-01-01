package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// testPipeSeq makes test pipe names unique: Windows' clock moves in steps of
// up to about 15 ms, so two tests started in one step got the same name
// while the first one's pipe still existed ("ipc endpoint already in use").
var testPipeSeq atomic.Int64

func testAddr(t *testing.T) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`\\.\pipe\halyard-test-%d-%d`, time.Now().UnixNano(), testPipeSeq.Add(1))
	}
	// unix socket paths are limited to ~104 bytes (macOS): keep it short
	dir, err := os.MkdirTemp("", "ipc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "d.sock")
}

func TestPipeRoundTripAndExclusive(t *testing.T) {
	addr := testAddr(t)
	l, err := Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = Serve(ctx, l, func(ctx context.Context, method string, params json.RawMessage) Response {
			if method == "big" {
				return Response{Text: strings.Repeat("z", 3<<20)}
			}
			return Response{Text: method + ":" + string(params)}
		})
		close(done)
	}()
	if _, err := Listen(addr); !errors.Is(err, ErrInUse) {
		t.Fatalf("second listener on the same name: %v", err)
	}
	c, err := Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r, err := c.Call(context.Background(), "echo", map[string]int{"n": i})
			if err != nil || r.Text != fmt.Sprintf(`echo:{"n":%d}`, i) {
				t.Errorf("call %d: %v %q", i, err, r.Text)
			}
		}(i)
	}
	wg.Wait()
	r, err := c.Call(context.Background(), "big", nil)
	if err != nil || len(r.Text) != 3<<20 {
		t.Fatalf("big response: %v %d", err, len(r.Text))
	}
	c.Close()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
	if _, err := Dial(addr); err == nil {
		t.Fatal("dial after close succeeded")
	}
}

// Response.After runs only once the answer was written to the pipe, and
// never travels in the JSON.
func TestAfterRunsOnlyOnceWritten(t *testing.T) {
	addr := testAddr(t)
	l, err := Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ran := make(chan string, 4)
	go func() {
		_ = Serve(ctx, l, func(ctx context.Context, method string, params json.RawMessage) Response {
			return Response{Text: method, After: func() { ran <- method }, Record: func() { ran <- "record " + method }}
		})
	}()
	c, err := Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.Call(context.Background(), "shown", nil)
	if err != nil || r.Text != "shown" || r.After != nil {
		t.Fatalf("call: %+v %v", r, err)
	}
	select {
	case m := <-ran:
		if m != "shown" {
			t.Fatalf("ran %q", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("After did not run")
	}
	select {
	case m := <-ran:
		if m != "record shown" {
			t.Fatalf("ran %q", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Record did not run")
	}
	c.Close()
	b, _ := json.Marshal(Response{Text: "x", After: func() {}, Record: func() {}})
	if strings.Contains(string(b), "After") || strings.Contains(string(b), "after") || strings.Contains(strings.ToLower(string(b)), "record") {
		t.Fatalf("After or Record is encoded: %s", b)
	}
}
