package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"halyard/internal/i18n"
	"halyard/internal/ipc"
	"halyard/internal/tools"
)

func answersAddr(t *testing.T) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`\\.\pipe\halyard-test-answers-%d`, time.Now().UnixNano())
	}
	dir, err := os.MkdirTemp("", "an")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "d.sock")
}

// serveStuck serves a pipe whose handler holds every call until the test
// ends; ping too unless pingOK.
func serveStuck(t *testing.T, pingOK bool) string {
	t.Helper()
	addr := answersAddr(t)
	l, err := ipc.Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = ipc.Serve(ctx, l, func(ctx context.Context, method string, _ json.RawMessage) ipc.Response {
			if pingOK && method == tools.Ping {
				return ipc.Response{Text: "pong test"}
			}
			<-ctx.Done()
			return ipc.Response{IsError: true, Text: "ended"}
		})
	}()
	t.Cleanup(func() { cancel(); <-done })
	return addr
}

// The AI is told three different things: nothing listens (not running), the
// pipe takes the call but nothing answers (not answering: Restart), and a
// call that ran out of time while a ping answers (busy, never "not running").
func TestTheAIToldNotRunningNotAnsweringOrBusy(t *testing.T) {
	old := pingWait
	pingWait = 300 * time.Millisecond
	defer func() { pingWait = old }()
	l := i18n.New("en")
	ask := func(addr string) error {
		c := &conn{addr: addr}
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_, err := c.call(ctx, tools.Status, tools.StatusIn{})
		res, _, _ := c.result(ipc.Response{}, err)
		if err != nil && text(res) == err.Error() && ownErrors[err] != "" && text(res) != l.T(ownErrors[err]) {
			t.Fatalf("English answer differs from mcp.* text: %q", text(res))
		}
		return err
	}
	if err := ask(filepath.Join(t.TempDir(), "no-daemon")); !errors.Is(err, errNoDaemon) {
		t.Fatalf("nothing listens: %v", err)
	}
	if err := ask(serveStuck(t, false)); !errors.Is(err, errNotAnswering) {
		t.Fatalf("nothing answers: %v", err)
	}
	if err := ask(serveStuck(t, true)); !errors.Is(err, errSlow) {
		t.Fatalf("busy, ping answers: %v", err)
	}
	for e, key := range ownErrors {
		if e.Error() != l.T(key) {
			t.Errorf("%s: English %q, locale %q", key, e.Error(), l.T(key))
		}
	}
	if st := notAsked(errNotAnswering); st.Step != 1 || st.Why != "not_answering" {
		t.Fatalf("setup card when not answering: %+v", st)
	}
	if st := notAsked(errSlow); st.Why == "not_running" {
		t.Fatalf("setup card calls a busy Halyard not running: %+v", st)
	}
}

// A dial that finds the pipe but gets no connection (ipc.ErrBusy) is a
// daemon that runs but does not answer, as the window says, never "not
// running"; any other dial error is no daemon.
func TestBusyDialIsNotAnswering(t *testing.T) {
	if err := dialFailed(fmt.Errorf("%w (test)", ipc.ErrBusy)); !errors.Is(err, errNotAnswering) {
		t.Fatalf("busy pipe: %v", err)
	}
	if err := dialFailed(errors.New("no such pipe")); !errors.Is(err, errNoDaemon) {
		t.Fatalf("no pipe: %v", err)
	}
}
