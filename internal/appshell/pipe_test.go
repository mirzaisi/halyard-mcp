package appshell

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"halyard/internal/ipc"
)

// testPipeSeq makes test pipe names unique (see the pipe helper).
var testPipeSeq atomic.Int64

// rawPipe is a stand-in for the daemon on a real owner-only pipe whose
// answer to each request line is chosen by the test, including broken ones.
func rawPipe(t *testing.T, answer func(req ipc.Request) string) string {
	t.Helper()
	var addr string
	if runtime.GOOS == "windows" {
		// a counter too: Windows' clock moves in steps of up to about 15 ms
		addr = fmt.Sprintf(`\\.\pipe\halyard-appshell-test-%d-%d`, time.Now().UnixNano(), testPipeSeq.Add(1))
	} else {
		addr = filepath.Join(t.TempDir(), "s.sock")
	}
	l, err := ipc.Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadBytes('\n')
					if err != nil {
						return
					}
					var req ipc.Request
					_ = json.Unmarshal(line, &req)
					out := answer(req)
					if out == "CLOSE" {
						return
					}
					if out == "SLOW" {
						time.Sleep(3 * time.Second)
						return
					}
					if _, err := c.Write([]byte(out + "\n")); err != nil {
						return
					}
				}
			}(c)
		}
	}()
	return addr
}

func answerText(id int64, text string, isErr bool) string {
	b, _ := json.Marshal(ipc.Response{ID: id, Text: text, IsError: isErr})
	return string(b)
}

func TestPipeErrors(t *testing.T) {
	for name, c := range map[string]struct {
		answer func(ipc.Request) string
		code   string
	}{
		"closed mid-call": {func(ipc.Request) string { return "CLOSE" }, codeStopped},
		"garbage line":    {func(ipc.Request) string { return "{not json" }, codeStopped},
		"wrong answer id": {func(r ipc.Request) string { return answerText(r.ID+5, "[]", false) }, codeStopped},
		"unknown error":   {func(r ipc.Request) string { return answerText(r.ID, "disk on fire: C:\\secret\\path", true) }, codeInternal},
		"not json data":   {func(r ipc.Request) string { return answerText(r.ID, "plain words", false) }, codeInternal},
		"unknown method":  {func(r ipc.Request) string { return answerText(r.ID, "unknown method", true) }, codeNotAvailable},
	} {
		t.Run(name, func(t *testing.T) {
			addr := rawPipe(t, c.answer)
			sh := &Shell{Pipe: addr}
			t.Cleanup(sh.Close)
			r := page(t, sh, "drafts", nil)
			if r.OK || r.Error.Code != c.code {
				t.Fatalf("got %+v", r.Error)
			}
			if r.Error.Reason != "" && r.Error.Reason != "bad_answer" {
				t.Fatalf("reason %q", r.Error.Reason)
			}
			// The state still answers whole, never with the daemon's text.
			st := okData(t, page(t, sh, "state", nil))
			if b, _ := json.Marshal(st); json.Valid(b) && containsAny(string(b), "secret", "disk on fire") {
				t.Fatalf("daemon text reached the page: %s", b)
			}
		})
	}
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

// A slow daemon cannot hang the page: the call ends with the page's context.
func TestSlowDaemon(t *testing.T) {
	addr := rawPipe(t, func(ipc.Request) string { return "SLOW" })
	sh := &Shell{Pipe: addr}
	t.Cleanup(sh.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	var r Reply
	_ = json.Unmarshal(sh.Handle(ctx, []byte(`{"id":1,"op":"drafts"}`)), &r)
	if r.OK || time.Since(start) > 2*time.Second {
		t.Fatalf("waited %v: %+v", time.Since(start), r)
	}
}

// The press hands the daemon exactly what the window opened: the id, the
// hash the page showed and the one-time value, which the page never sees.
// A view that is not a draft, or comes without a value, is never pressed.
func TestSendPressesOnlyWhatWasOpened(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	var mu sync.Mutex
	var approves []map[string]string
	kind, token := kindSend, "made-up-one-time-value"
	addr := rawPipe(t, func(r ipc.Request) string {
		switch r.Method {
		case "action.open":
			mu.Lock()
			v := view{ID: "a1", Kind: kind, Hash: hash, Token: token, Expires: time.Now().Add(time.Hour).Unix(), Recipient: "15550101@s.whatsapp.net", Text: "hi"}
			mu.Unlock()
			b, _ := json.Marshal(v)
			return answerText(r.ID, string(b), false)
		case "action.approve":
			var in map[string]string
			_ = json.Unmarshal(r.Params, &in)
			mu.Lock()
			approves = append(approves, in)
			mu.Unlock()
			return answerText(r.ID, `{"state":"sent"}`, false)
		}
		return answerText(r.ID, "[]", false)
	})
	sh := &Shell{Pipe: addr}
	t.Cleanup(sh.Close)
	r := page(t, sh, "draft", map[string]string{"id": "a1"})
	raw, _ := json.Marshal(r.Data)
	if !r.OK || !strings.Contains(string(raw), hash) || strings.Contains(string(raw), token) {
		t.Fatalf("draft for the page: %s", raw)
	}
	if res := okData(t, page(t, sh, "send", map[string]string{"id": "a1", "hash": hash})); res["ok"] != true {
		t.Fatalf("send: %v", res)
	}
	mu.Lock()
	got := approves
	mu.Unlock()
	if len(got) != 1 || got[0]["id"] != "a1" || got[0]["hash"] != hash || got[0]["token"] != token || got[0]["place"] != "window" {
		t.Fatalf("approve calls: %v", got)
	}
	// once pressed, the window holds no value for it any more
	if res := okData(t, page(t, sh, "send", map[string]string{"id": "a1", "hash": hash})); res["reason"] != "not_opened" {
		t.Fatalf("second send: %v", res)
	}
	// an answer that is not a draft, or has no value, is not kept
	for _, c := range []struct{ kind, token string }{{kindDisconnect, token}, {kindSend, ""}} {
		mu.Lock()
		kind, token = c.kind, c.token
		mu.Unlock()
		page(t, sh, "draft", map[string]string{"id": "a1"})
		if res := okData(t, page(t, sh, "send", map[string]string{"id": "a1", "hash": hash})); res["reason"] != "not_opened" {
			t.Fatalf("%s/%q: %v", c.kind, c.token, res)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(approves) != 1 {
		t.Fatalf("pressed %d times", len(approves))
	}
}
