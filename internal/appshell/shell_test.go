package appshell

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

type events struct {
	mu  sync.Mutex
	all []Event
}

func (e *events) add(ev Event) { e.mu.Lock(); e.all = append(e.all, ev); e.mu.Unlock() }

func (e *events) has(typ, id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, ev := range e.all {
		if ev["type"] == typ && (id == "" || ev["id"] == id) {
			return true
		}
	}
	return false
}

func newShell(e *testEnv) (*Shell, *events) {
	ev := &events{}
	sh := &Shell{Pipe: e.pipe, Bin: e.bin, Version: testVersion, Emit: ev.add, Poll: 100 * time.Millisecond}
	e.t.Cleanup(sh.Close)
	return sh, ev
}

// page sends one page message and decodes the reply.
func page(t *testing.T, sh *Shell, op string, params any) Reply {
	t.Helper()
	p, _ := json.Marshal(params)
	raw, _ := json.Marshal(Request{ID: 9, Op: op, Params: p})
	var r struct {
		ID    int64           `json:"id"`
		OK    bool            `json:"ok"`
		Data  json.RawMessage `json:"data"`
		Error *Error          `json:"error"`
	}
	if err := json.Unmarshal(sh.Handle(context.Background(), raw), &r); err != nil {
		t.Fatal(err)
	}
	if r.ID != 9 {
		t.Fatalf("reply id %d", r.ID)
	}
	return Reply{ID: r.ID, OK: r.OK, Data: r.Data, Error: r.Error}
}

// okData returns the data of a successful reply as a map.
func okData(t *testing.T, r Reply) map[string]any {
	t.Helper()
	if !r.OK {
		t.Fatalf("not ok: %v", r.Error)
	}
	var m map[string]any
	if raw, ok := r.Data.(json.RawMessage); ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("data %s: %v", raw, err)
		}
	}
	return m
}

// confirmRes runs a confirmed owner action and returns {ok, error, reason}.
func confirmRes(t *testing.T, sh *Shell, action string, params any) map[string]any {
	t.Helper()
	p, _ := json.Marshal(params)
	return okData(t, page(t, sh, "confirm", map[string]any{"action": action, "params": json.RawMessage(p)}))
}

// openDraft opens a draft in the window as the page does.
func openDraft(t *testing.T, sh *Shell, id string) Draft {
	t.Helper()
	r := page(t, sh, "draft", map[string]string{"id": id})
	var d Draft
	if !r.OK || json.Unmarshal(r.Data.(json.RawMessage), &d) != nil {
		t.Fatalf("open draft %s: %+v", id, r)
	}
	return d
}

// sendRes presses Send on a draft the page showed with this hash.
func sendRes(t *testing.T, sh *Shell, id, hash string) map[string]any {
	t.Helper()
	return okData(t, page(t, sh, "send", map[string]string{"id": id, "hash": hash}))
}

func get(m map[string]any, path ...string) any {
	var v any = m
	for _, k := range path {
		mm, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = mm[k]
	}
	return v
}

// startDaemon starts the daemon through the page's "Start Halyard".
func startDaemon(t *testing.T, e *testEnv, sh *Shell) {
	t.Helper()
	e.installDaemon()
	t.Setenv(envDaemon, "1")
	t.Cleanup(e.stopDaemon)
	if r := okData(t, page(t, sh, "startDaemon", nil)); r["ok"] != true {
		t.Fatalf("start: %v", r)
	}
}

// Without a daemon every call still answers, and the state says stopped.
func TestDaemonNotRunning(t *testing.T) {
	e := newTestEnv(t)
	sh, _ := newShell(e)
	st := okData(t, page(t, sh, "state", nil))
	if get(st, "daemon", "state") != "stopped" {
		t.Fatalf("state %v", st["daemon"])
	}
	if get(st, "sending", "on") != false || st["credential"] != nil {
		t.Fatalf("sending or a credential shown while stopped: %v", st)
	}
	if r := page(t, sh, "drafts", nil); r.OK || r.Error.Code != codeStopped {
		t.Fatalf("drafts: %+v", r)
	}
	if r := sendRes(t, sh, "x", "00"); r["ok"] != false || r["error"] != codeNotPending || r["reason"] != "not_opened" {
		t.Fatalf("send: %v", r)
	}
	if r := confirmRes(t, sh, "reading.resume", map[string]any{}); r["ok"] != false || r["error"] != codeStopped {
		t.Fatalf("confirm: %v", r)
	}
	if r := okData(t, page(t, sh, "pause", nil)); r["ok"] != false || r["error"] != codeStopped {
		t.Fatalf("pause: %v", r)
	}
	// No daemon program installed: Start Halyard says so.
	if r := okData(t, page(t, sh, "startDaemon", nil)); r["error"] != codeNotAvailable || r["reason"] != "no_daemon" {
		t.Fatalf("start without a program: %v", r)
	}
}

// "Start Halyard" turns the daemon's exit codes into the page's screens.
func TestStartDaemonExitCodes(t *testing.T) {
	for code, want := range map[string]string{"6": "pipe_taken", "5": "keychain", "3": "stopped"} {
		t.Run(want, func(t *testing.T) {
			e := newTestEnv(t)
			sh, _ := newShell(e)
			e.installDaemon()
			t.Setenv(envDaemon, "1")
			t.Setenv(envExit, code)
			r := okData(t, page(t, sh, "startDaemon", nil))
			if r["ok"] != false || r["reason"] != want {
				t.Fatalf("exit %s: %v", code, r)
			}
			if st := okData(t, page(t, sh, "state", nil)); get(st, "daemon", "state") != want {
				t.Fatalf("state after exit %s: %v", code, st["daemon"])
			}
		})
	}
}

// The whole path against a real daemon process: start it, choose chats in
// the first run (a press), open a draft and press Send, and every way a
// press is refused.
func TestBridgeAgainstRealDaemon(t *testing.T) {
	e := newTestEnv(t)
	sh, ev := newShell(e)
	startDaemon(t, e, sh)

	st := okData(t, page(t, sh, "state", nil))
	if get(st, "daemon", "state") != "running" || get(st, "daemon", "version") != testVersion {
		t.Fatalf("daemon %v", st["daemon"])
	}
	if get(st, "setup", "done") != false || get(st, "sending", "on") != true || st["credential"] != nil {
		t.Fatalf("a new linked install must be in its first run with sending on and no credential: %v", st)
	}
	if okData(t, page(t, sh, "watch", nil))["ok"] != true {
		t.Fatal("watch")
	}
	for _, gone := range []string{"widen", "cancelConfirm", "mdsFetch"} {
		if r := page(t, sh, gone, nil); r.OK || r.Error.Code != codeInvalid {
			t.Fatalf("the page still has %s: %+v", gone, r)
		}
	}

	// First run: choosing chats is a press like any widening.
	if r := confirmRes(t, sh, "policy.widen", map[string]any{"add": []string{"15550101@s.whatsapp.net", "15550102@s.whatsapp.net"}}); r["ok"] != true {
		t.Fatalf("widen in the first run: %v", r)
	}
	if r := okData(t, page(t, sh, "narrow", map[string]any{"remove": []string{"15550102@s.whatsapp.net"}})); r["ok"] != true {
		t.Fatalf("narrow: %v", r)
	}
	if st := okData(t, page(t, sh, "state", nil)); get(st, "setup", "done") != true {
		t.Fatalf("first run not over after the chats were chosen: %v", st)
	}
	if strings.Contains(e.pipeCall("action.list", nil).Text, "policy-widen") {
		t.Fatal("the widening is still pending")
	}

	// A draft from the AI side, opened in the window.
	id := e.draft("Hello from a test")
	waitFor(t, "draft.new event", func() bool { return ev.has("draft.new", id) })
	d := openDraft(t, sh, id)
	if d.State != "pending" || d.Text != "Hello from a test" || d.To.Number != "+15550101" || d.To.Kind != "direct" || d.Hash == "" || d.From.Number == "" {
		t.Fatalf("draft %+v", d)
	}
	raw, _ := json.Marshal(d)
	if strings.Contains(string(raw), "token") {
		t.Fatalf("the page got a one-time value: %s", raw)
	}
	// every field the daemon hashes has a place on the page
	var lv []struct {
		Kind   string            `json:"kind"`
		Fields map[string]string `json:"fields"`
	}
	_ = json.Unmarshal([]byte(e.pipeCall("action.list", nil).Text), &lv)
	for _, n := range []string{"sender", "recipient", "text", "file_name", "file_mime", "file_size", "file_sha256", "mark_read_upto", "mark_read_count",
		"mentions", "mention_all"} {
		if SendDisplay[n] == "" {
			t.Errorf("the daemon hashes %q, which the page cannot show", n)
		}
	}

	// A press with another hash, or for a draft this window did not open,
	// sends nothing.
	if r := sendRes(t, sh, id, strings.Repeat("0", 64)); r["ok"] != false || r["reason"] != "changed" {
		t.Fatalf("other hash: %v", r)
	}
	if r := sendRes(t, sh, "deadbeef", d.Hash); r["ok"] != false || r["reason"] != "not_opened" {
		t.Fatalf("not opened: %v", r)
	}
	if e.sent() != 0 {
		t.Fatal("something was sent without a press")
	}
	// The press sends it once.
	if r := sendRes(t, sh, id, d.Hash); r["ok"] != true || r["outcome"] != "sent" {
		t.Fatalf("send: %v", r)
	}
	if e.sent() != 1 {
		t.Fatalf("sent %d, want 1", e.sent())
	}
	if r := sendRes(t, sh, id, d.Hash); r["ok"] != false || r["error"] != codeNotPending {
		t.Fatalf("send twice: %v", r)
	}
	if e.sent() != 1 {
		t.Fatal("sent twice")
	}
	// The outcome stays on the Approvals screen.
	var ds []Draft
	if err := json.Unmarshal(page(t, sh, "drafts", nil).Data.(json.RawMessage), &ds); err != nil || len(ds) != 1 || ds[0].State != "sent" {
		t.Fatalf("drafts after sending: %+v %v", ds, err)
	}

	// "Not now" sends nothing.
	id2 := e.draft("Second")
	openDraft(t, sh, id2)
	if r := okData(t, page(t, sh, "decline", map[string]string{"id": id2})); r["outcome"] != "declined" {
		t.Fatalf("decline: %v", r)
	}
	if e.sent() != 1 {
		t.Fatal("a declined draft was sent")
	}

	// The draft was declined in another view (the chat card): Send in the
	// window then says so and sends nothing.
	id3 := e.draft("Third")
	d3 := openDraft(t, sh, id3)
	if r := e.pipeCall("action.decline", map[string]string{"id": id3}); r.IsError {
		t.Fatal(r.Text)
	}
	if r := sendRes(t, sh, id3, d3.Hash); r["ok"] != false || r["reason"] != "declined" {
		t.Fatalf("send after a decline elsewhere: %v", r)
	}
	if d := openDraft(t, sh, id3); d.State != "declined" {
		t.Fatalf("the page shows %q for a draft declined elsewhere", d.State)
	}
	// The chat was taken off the list after the draft was made.
	id4 := e.draft("Fourth")
	d4 := openDraft(t, sh, id4)
	if r := okData(t, page(t, sh, "narrow", map[string]any{"remove": []string{"15550101@s.whatsapp.net"}})); r["ok"] != true {
		t.Fatalf("narrow: %v", r)
	}
	if r := sendRes(t, sh, id4, d4.Hash); r["ok"] != false || r["reason"] != "chat_removed" {
		t.Fatalf("send after the chat left the list: %v", r)
	}
	if e.sent() != 1 {
		t.Fatal("sent to a chat taken off the list")
	}
	if r := confirmRes(t, sh, "policy.widen", map[string]any{"add": []string{"15550101@s.whatsapp.net"}}); r["ok"] != true {
		t.Fatalf("widen again: %v", r)
	}

	// Widening, pause without a confirmation, resume with one.
	if r := confirmRes(t, sh, "policy.widen", map[string]any{"add": []string{"15550103@s.whatsapp.net"}}); r["ok"] != true {
		t.Fatalf("widening: %v", r)
	}
	if !strings.Contains(e.pipeCall("policy.get", nil).Text, "15550103@s.whatsapp.net") {
		t.Fatal("the widening did not apply")
	}
	if r := okData(t, page(t, sh, "pause", nil)); r["ok"] != true {
		t.Fatalf("pause: %v", r)
	}
	if st := okData(t, page(t, sh, "state", nil)); get(st, "reading", "paused") != true {
		t.Fatal("not paused")
	}
	if r := confirmRes(t, sh, "reading.resume", map[string]any{}); r["ok"] != true {
		t.Fatalf("resume: %v", r)
	}
	if st := okData(t, page(t, sh, "state", nil)); get(st, "reading", "paused") != false {
		t.Fatal("still paused after the resume")
	}

	// Private reading: on by default; switching it off is a
	// confirmed press; switching it back on needs none.
	private := func() any { return get(okData(t, page(t, sh, "state", nil)), "reading", "private") }
	if private() != true {
		t.Fatal("a new install must show private reading on")
	}
	if r := confirmRes(t, sh, "reading.private_off", map[string]any{}); r["ok"] != true {
		t.Fatalf("private_off: %v", r)
	}
	if private() != false {
		t.Fatal("still private after the switch-off")
	}
	if r := okData(t, page(t, sh, "privateOn", nil)); r["ok"] != true || private() != true {
		t.Fatalf("privateOn: %v", r)
	}

	// Codes and card numbers: hidden by default; showing them is a
	// confirmed press; hiding them again needs none.
	hidden := func() any { return get(okData(t, page(t, sh, "state", nil)), "reading", "hide_codes") }
	if hidden() != true {
		t.Fatal("a new install must hide codes and card numbers")
	}
	if r := confirmRes(t, sh, "hiding.off", map[string]any{}); r["ok"] != true {
		t.Fatalf("hiding.off: %v", r)
	}
	if hidden() != false {
		t.Fatal("still hidden after the switch-off")
	}
	if r := okData(t, page(t, sh, "hidingOn", nil)); r["ok"] != true || hidden() != true {
		t.Fatalf("hidingOn: %v", r)
	}
	if r := okData(t, page(t, sh, "aiReads", map[string]any{"group": "chat"})); r["group"] != "chat" || r["chats"] == nil {
		t.Fatalf("aiReads: %v", r)
	}
	if r := page(t, sh, "aiReads", map[string]any{"group": "other"}); r.OK || r.Error == nil || r.Error.Code != codeInvalid {
		t.Fatalf("aiReads with an unknown group: %+v", r)
	}
	if l := e.pipeCall("action.list", nil).Text; l != "null" && l != "[]" {
		t.Fatalf("owner actions left pending: %s", l)
	}

	// Unlinking is a confirmed press too.
	if r := confirmRes(t, sh, "device.disconnect", map[string]any{}); r["ok"] != true {
		t.Fatalf("disconnect: %v", r)
	}

	// The daemon stops: the page sees it, and the bridge reconnects to a
	// new daemon on the same pipe.
	e.stopDaemon()
	waitFor(t, "stopped", func() bool { return get(okData(t, page(t, sh, "state", nil)), "daemon", "state") == "stopped" })
	if r := okData(t, page(t, sh, "startDaemon", nil)); r["ok"] != true {
		t.Fatalf("restart: %v", r)
	}
	if st := okData(t, page(t, sh, "state", nil)); get(st, "daemon", "state") != "running" {
		t.Fatalf("after restart: %v", st["daemon"])
	}
}

// The page cannot name a pipe method, and malformed messages are refused.
func TestPageMessagesAreChecked(t *testing.T) {
	e := newTestEnv(t)
	sh, _ := newShell(e)
	for name, raw := range map[string]string{
		"not json":    `{"id":9,`,
		"pipe method": `{"id":9,"op":"action.approve","params":{}}`,
		"mcp method":  `{"id":9,"op":"draft.create","params":{}}`,
		"empty op":    `{"id":9}`,
		"extra field": `{"id":9,"op":"decline","params":{"id":"a","force":true}}`,
		"bad action":  `{"id":9,"op":"confirm","params":{"action":"draft.send","params":{}}}`,
		"too large":   `{"id":9,"op":"state","params":"` + strings.Repeat("a", MaxMessage) + `"}`,
	} {
		var r Reply
		var raw2 struct {
			OK    bool            `json:"ok"`
			Data  json.RawMessage `json:"data"`
			Error *Error          `json:"error"`
		}
		if err := json.Unmarshal(sh.Handle(context.Background(), []byte(raw)), &raw2); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		r.OK, r.Error = raw2.OK, raw2.Error
		if r.OK || r.Error == nil || r.Error.Code != codeInvalid {
			t.Errorf("%s: %+v", name, r)
		}
	}
	// without a daemon the lists say stopped; without Setup the AI-client
	// operations are not available; a test read needs a chat
	for op, want := range map[string]string{"chats": codeStopped, "stats": codeStopped, "history": codeStopped,
		"clients": codeNotAvailable, "snippet": codeNotAvailable, "register": codeNotAvailable, "unregister": codeNotAvailable, "testRead": codeInvalid} {
		if r := page(t, sh, op, nil); r.OK || r.Error.Code != want {
			t.Errorf("%s: %+v, want %s", op, r, want)
		}
	}
	for _, op := range []string{"register", "unregister"} {
		if r := page(t, sh, op, map[string]any{"id": "cursor"}); r.OK || r.Error.Code != codeNotAvailable {
			t.Errorf("%s without setup: %+v", op, r)
		}
	}
}
