package daemon

// Regression tests for pairing. Fake client and made-up codes only.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"

	"halyard/internal/ipc"
	"halyard/internal/waclient"
)

const secretQR = "2@SECRETQRCODEFORTESTS,abcdef,ghijkl"

// leaks reports where the QR code appears under the data folder (files,
// logs) or in the state the assistant can read.
func leaks(t *testing.T, e *env) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(e.p.Data, func(p string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() {
			return nil
		}
		if strings.HasSuffix(p, "qr.html") {
			out = append(out, "file "+p)
		}
		if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), "SECRETQRCODE") {
			out = append(out, "content of "+p)
		}
		return nil
	})
	if st, detail := e.d.State(); strings.Contains(st+detail, "SECRETQRCODE") || strings.Contains(detail, "qr.html") {
		out = append(out, "state detail: "+detail)
	}
	return out
}

func unpaired(t *testing.T) *env {
	t.Helper()
	e := newEnv(t, "")
	e.cli.PN, e.cli.LoggedIn = types.EmptyJID, false
	e.cli.QR = []waclient.QRItem{{Event: "code", Code: secretQR, Timeout: time.Minute}}
	e.cli.QRHold = true
	return e
}

func waitState(t *testing.T, f func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatal("timed out")
}

// The codes go only to the connection that opened the session; nothing is
// written to disk or logs, no browser page; closing that connection ends
// the session and the linking attempt.
func TestPairSessionCodesOnlyToItsConnection(t *testing.T) {
	e := unpaired(t)
	if err := os.MkdirAll(e.p.Pair, 0o700); err != nil {
		t.Fatal(err)
	}
	// a page an older version left behind after a crash is removed
	if err := os.WriteFile(filepath.Join(e.p.Pair, "qr.html"), []byte("old SECRETQRCODE page"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a, closeA := ipc.WithConn(ctx)
	b, closeB := ipc.WithConn(ctx)
	defer closeB()
	if _, err := e.d.PairBegin(a); err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.PairBegin(b); !errors.Is(err, errOtherSession) {
		t.Fatalf("a second connection opened a session: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- e.d.runOnce(ctx) }()
	var st PairStatus
	waitState(t, func() bool { st, _ = e.d.PairStatusFor(a); return st.Code != "" })
	if st.Code != secretQR || st.State != "code" {
		t.Fatalf("opener got %+v", st)
	}
	if got, err := e.d.PairStatusFor(b); err == nil || got.Code != "" {
		t.Fatalf("another connection got the session: %+v %v", got, err)
	}
	if got, err := e.d.PairStatusFor(ctx); err == nil || got.Code != "" {
		t.Fatalf("a call without a connection got the session: %+v %v", got, err)
	}
	if l := leaks(t, e); len(l) > 0 {
		t.Fatalf("the QR code leaked: %v", l)
	}
	closeA()
	var fw *fatalWait
	select {
	case err := <-done:
		if !errors.As(err, &fw) || !fw.pairable {
			t.Fatalf("run after the session closed: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("linking went on after the connection that opened it closed")
	}
	if st, _ := e.d.State(); st != "needs_pairing" {
		t.Fatalf("state %s", st)
	}
	if got, _ := e.d.PairStatusFor(a); got.Code != "" || got.State != "closed" {
		t.Fatalf("closed session still answers a code: %+v", got)
	}
	if l := leaks(t, e); len(l) > 0 {
		t.Fatalf("the QR code leaked: %v", l)
	}
	e.d.Log.Close()
	if l := leaks(t, e); len(l) > 0 {
		t.Fatalf("the QR code leaked into the logs: %v", l)
	}
}

// Without a session the daemon does not try to link; a session closes by
// itself after its window; a paired computer opens none.
func TestPairOnlyInsideATimeLimitedSession(t *testing.T) {
	e := unpaired(t)
	ctx := context.Background()
	if err := e.d.runOnce(ctx); err == nil || e.cli.ConnectN != 0 {
		t.Fatalf("linking started without a session: %v (connects %d)", err, e.cli.ConnectN)
	}
	if _, err := e.d.PairBegin(ctx); !errors.Is(err, errNoConn) {
		t.Fatalf("a session without a pipe connection: %v", err)
	}
	if _, err := e.d.PairStatusFor(ctx); err == nil {
		t.Fatal("status without a session")
	}
	old := pairWindow
	pairWindow = 300 * time.Millisecond
	defer func() { pairWindow = old }()
	a, closeA := ipc.WithConn(ctx)
	defer closeA()
	if _, err := e.d.PairBegin(a); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	var fw *fatalWait
	if err := e.d.runOnce(ctx); !errors.As(err, &fw) || time.Since(start) > 5*time.Second {
		t.Fatalf("session window: %v after %s", err, time.Since(start))
	}
	if got, _ := e.d.PairStatusFor(a); got.Code != "" || got.State != "closed" {
		t.Fatalf("expired session: %+v", got)
	}
	// paired: no session
	p := newEnv(t, "")
	pa, closeP := ipc.WithConn(ctx)
	defer closeP()
	if err := p.d.runOnce(withCancel(t)); err != nil && !errors.Is(err, context.Canceled) {
		t.Logf("paired run: %v", err)
	}
	if _, err := p.d.PairBegin(pa); !errors.Is(err, errAlreadyPaired) {
		t.Fatalf("a paired computer opened a pairing session: %v", err)
	}
}

func withCancel(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	t.Cleanup(cancel)
	return ctx
}
