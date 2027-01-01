//go:build windows

package ipc

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// A client that asks for a large answer and then never reads cannot hold a
// connection for good: closing waits at most flushWait for the client to
// read the last answer, then disconnects. Before, FlushFileBuffers waited
// for ever, so such a client kept the connection's goroutine and pipe
// instance, and Serve never returned after its context ended.
func TestClientThatNeverReadsCannotHoldTheServer(t *testing.T) {
	addr := fmt.Sprintf(`\\.\pipe\halyard-noread-%d`, time.Now().UnixNano())
	l, err := Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	big := strings.Repeat("x", 1<<20)
	go func() {
		_ = Serve(ctx, l, func(ctx context.Context, method string, params json.RawMessage) Response {
			return Response{Text: big}
		})
		close(done)
	}()
	c, err := dial(addr, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte(`{"id":1,"method":"x"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond) // the server is now blocked writing 1 MiB
	t0 := time.Now()
	cancel()
	select {
	case <-done:
		t.Logf("Serve returned %v after cancel", time.Since(t0))
	case <-time.After(20 * time.Second):
		t.Fatalf("Serve still running 20 s after its context ended (a client that does not read holds it)")
	}
}
