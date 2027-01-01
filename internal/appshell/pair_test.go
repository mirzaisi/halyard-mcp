package appshell

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func (e *events) of(typ string) []Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []Event
	for _, ev := range e.all {
		if ev["type"] == typ {
			out = append(out, ev)
		}
	}
	return out
}

// Linking from the window against a real daemon that is not linked: the
// window opens the session on a connection of its own, gets the made-up
// code, and gives the page only its QR grid. Another connection gets no
// code and cannot open a second session; pairCancel ends the session.
func TestPairingThroughTheWindow(t *testing.T) {
	old := PairPoll
	PairPoll = 50 * time.Millisecond
	t.Cleanup(func() { PairPoll = old })
	e := newTestEnv(t)
	t.Setenv(envUnpaired, "1")
	sh, ev := newShell(e)
	startDaemon(t, e, sh)
	// The daemon starts as connecting, then finds it is not linked.
	waitFor(t, "not_linked", func() bool { return get(okData(t, page(t, sh, "state", nil)), "link", "state") == "not_linked" })
	if r := okData(t, page(t, sh, "pairStart", nil)); r["ok"] != true {
		t.Fatalf("pairStart: %v", r)
	}
	waitFor(t, "pair.code", func() bool { return len(ev.of("pair.code")) > 0 })
	c := ev.of("pair.code")[0]
	if !reflect.DeepEqual(c["grid"], qrGrid(testPairCode)) || c["n"] != 1 {
		t.Fatalf("pair.code event: n %v, grid of the code: %v", c["n"], reflect.DeepEqual(c["grid"], qrGrid(testPairCode)))
	}
	if exp, _ := c["expires_at"].(int64); exp <= time.Now().UnixMilli() {
		t.Fatalf("expires_at %v", c["expires_at"])
	}
	// A second start while the session runs opens nothing new.
	if r := okData(t, page(t, sh, "pairStart", nil)); r["ok"] != true {
		t.Fatalf("second pairStart: %v", r)
	}
	// Another program of the same user gets no code and no second session.
	if r := e.pipeCall("pair.status", nil); !r.IsError || strings.Contains(r.Text, "made-up") {
		t.Fatalf("another connection's pair.status: %+v", r)
	}
	if r := e.pipeCall("pair.begin", nil); !r.IsError {
		t.Fatalf("a second session opened beside the window's: %s", r.Text)
	}
	// The code text itself reaches the page in no event and no reply.
	ev.mu.Lock()
	b, _ := json.Marshal(ev.all)
	ev.mu.Unlock()
	st, _ := json.Marshal(okData(t, page(t, sh, "state", nil)))
	if strings.Contains(string(b)+string(st), "made-up-pairing-code") {
		t.Fatal("the pairing code text reached the page")
	}
	time.Sleep(200 * time.Millisecond)
	if n := len(ev.of("pair.code")); n != 1 {
		t.Fatalf("the same code was sent %d times", n)
	}
	// pairCancel closes the window's connection: the daemon ends the
	// session, so another connection may open one now. No error event.
	if r := okData(t, page(t, sh, "pairCancel", nil)); r["ok"] != true {
		t.Fatalf("pairCancel: %v", r)
	}
	waitFor(t, "session closed", func() bool { return !e.pipeCall("pair.begin", nil).IsError })
	if len(ev.of("pair.error")) != 0 {
		t.Fatal("a cancel by the window was shown as an error")
	}
}

// Disconnect, then link again in the same window without restarting
// anything: the code comes at once (a real person waited for it in vain).
func TestLinkAgainAfterDisconnect(t *testing.T) {
	old := PairPoll
	PairPoll = 50 * time.Millisecond
	t.Cleanup(func() { PairPoll = old })
	e := newTestEnv(t)
	sh, ev := newShell(e)
	startDaemon(t, e, sh)
	waitFor(t, "connected", func() bool {
		return get(okData(t, page(t, sh, "state", nil)), "link", "state") != "not_linked"
	})
	if r := confirmRes(t, sh, "device.disconnect", map[string]any{}); r["ok"] != true {
		t.Fatalf("disconnect: %v", r)
	}
	if st := get(okData(t, page(t, sh, "state", nil)), "link", "state"); st != "logged_out" {
		t.Fatalf("after Disconnect the window says %v", st)
	}
	if r := okData(t, page(t, sh, "pairStart", nil)); r["ok"] != true {
		t.Fatalf("pairStart: %v", r)
	}
	start := time.Now()
	waitFor(t, "a new code after Disconnect", func() bool { return len(ev.of("pair.code")) > 0 })
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("the new code took %s", d)
	}
}

// A computer that is already linked: pairStart moves the page on.
func TestPairStartWhenLinked(t *testing.T) {
	e := newTestEnv(t)
	sh, ev := newShell(e)
	startDaemon(t, e, sh)
	if r := okData(t, page(t, sh, "pairStart", nil)); r["ok"] != true {
		t.Fatalf("pairStart: %v", r)
	}
	if len(ev.of("pair.success")) != 1 || len(ev.of("pair.code")) != 0 {
		t.Fatalf("events %v", ev.all)
	}
}

func TestPairErrorCodes(t *testing.T) {
	for text, want := range map[string]string{
		"no connection to WhatsApp":                       "no_internet",
		"pairing failed: err-client-outdated":             "outdated",
		"the QR codes expired":                            "expired",
		"the pairing window of 5m0s ended":                "expired",
		"another pairing session is open; it closes...":   "busy",
		"WhatsApp ended the pairing":                      "refused",
		"anything else, with a path C:\\Users\\x\\y.html": "refused",
	} {
		if got := pairError(text); got != want {
			t.Errorf("%q: %s, want %s", text, got, want)
		}
	}
}
