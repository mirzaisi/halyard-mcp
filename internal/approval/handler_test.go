package approval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"halyard/internal/draft"
	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// testPipeSeq makes test pipe names unique (see the pipe helper).
var testPipeSeq atomic.Int64

// pipe serves the manager on a real owner-only pipe and returns a client.
func (g *rig) pipe(t *testing.T) *ipc.Client {
	t.Helper()
	var addr string
	if runtime.GOOS == "windows" {
		// a counter too: Windows' clock moves in steps of up to about 15 ms
		addr = fmt.Sprintf(`\\.\pipe\halyard-approval-test-%d-%d`, time.Now().UnixNano(), testPipeSeq.Add(1))
	} else {
		d, _ := os.MkdirTemp("", "ap")
		t.Cleanup(func() { os.RemoveAll(d) })
		addr = filepath.Join(d, "s.sock")
	}
	l, err := ipc.Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		_ = ipc.Serve(c, l, func(ctx context.Context, method string, params json.RawMessage) ipc.Response {
			if Handles(method) {
				return g.m.Call(ctx, method, params)
			}
			return ipc.Response{IsError: true, Text: "unknown method"}
		})
	}()
	cl, err := ipc.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	return cl
}

func call(t *testing.T, cl *ipc.Client, method string, in any) ipc.Response {
	t.Helper()
	r, err := cl.Call(context.Background(), method, in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// openPipe opens an action over the pipe, as a view does.
func openPipe(t *testing.T, cl *ipc.Client, id, place string) View {
	t.Helper()
	var v View
	r := call(t, cl, MethodOpen, map[string]any{"id": id, "place": place})
	if r.IsError || json.Unmarshal([]byte(r.Text), &v) != nil || v.Token == "" {
		t.Fatalf("open over the pipe: %s", r.Text)
	}
	return v
}

func pressPipe(v View, place string) map[string]any {
	p := map[string]any{"id": v.ID, "hash": v.Hash, "token": v.Token, "place": place}
	if place == PlaceCard { // a card sends back what it showed
		p["shown"] = map[string]any{"recipient": v.Recipient, "name": v.Name, "text": v.Text, "file_sha256": v.FileSHA256}
	}
	return p
}

// Every pipe method, called directly by "another program of the same user"
// with missing, empty, made-up or hostile arguments: nothing is ever sent.
// (A program that first opens the draft itself can press; that is the
// documented limit, see docs/THREAT_MODEL.md.)
func TestDirectPipeCallsWithoutOpeningCannotAct(t *testing.T) {
	g := newRig(t)
	cl := g.pipe(t)
	r := call(t, cl, tools.DraftCreate, map[string]any{"to": alice, "text": "hello"})
	if r.IsError || !strings.Contains(r.Text, "NOT been sent") {
		t.Fatalf("draft: %s", r.Text)
	}
	var list []View
	_ = json.Unmarshal([]byte(call(t, cl, tools.ActionList, nil).Text), &list)
	if len(list) != 1 || list[0].Hash == "" {
		t.Fatalf("list: %+v", list)
	}
	id, hash := list[0].ID, list[0].Hash
	hostile := []any{nil, map[string]any{}, map[string]any{"id": id}, map[string]any{"id": id, "hash": hash},
		map[string]any{"id": id, "hash": hash, "token": ""}, map[string]any{"id": id, "hash": hash, "token": "approve", "place": "window"},
		map[string]any{"id": id, "hash": hash, "token": id, "place": "card"}, map[string]any{"id": id, "hash": hash, "token": hash, "place": "window"}, map[string]any{"id": id, "hash": hash, "token": "", "place": "card"},
		map[string]any{"id": id, "hash": "0", "token": "x", "place": "window"},
		map[string]any{"id": id, "approved": true}, map[string]any{"id": id, "force": true}, map[string]any{"id": "*"},
		map[string]any{"id": id, "assertion": map[string]any{}}, map[string]any{"ids": []string{id}}}
	for _, m := range []string{tools.DraftCreate, tools.DraftStatusMethod, tools.ActionList, tools.ActionFile, tools.ActionApprove,
		tools.ActionDecline + "-not", "credential.state", "credential.enrol_begin", "credential.enrol_finish",
		tools.DisconnectRequest, "action.send", "send", "approve", "draft.send", "action.approve_all"} {
		for _, in := range hostile {
			_ = call(t, cl, m, in)
		}
	}
	if g.send.calls.Load() != 0 || len(g.execed) != 0 {
		t.Fatalf("a direct pipe call acted: %d sends, %v", g.send.calls.Load(), g.execed)
	}
	// the flood of invalid presses dropped that draft; a new one is opened
	// and pressed over the pipe, once
	if r := call(t, cl, tools.DraftStatusMethod, map[string]any{"ids": []string{id}}); !strings.Contains(r.Text, "dropped") {
		t.Fatalf("hostile presses did not drop the draft: %s", r.Text)
	}
	// the hostile calls also filled the pending slots with disconnect
	// requests (they act only when pressed); the person declines them
	var reqs []View
	_ = json.Unmarshal([]byte(call(t, cl, tools.ActionList, nil).Text), &reqs)
	for _, v := range reqs {
		if v.Kind != KindDisconnect {
			t.Fatalf("unexpected pending %s", v.Kind)
		}
		_ = call(t, cl, tools.ActionDecline, map[string]any{"id": v.ID})
	}
	g.m.mu.Lock()
	g.m.pausedUntil = time.Time{}
	g.m.mu.Unlock()
	r = call(t, cl, tools.DraftCreate, map[string]any{"to": alice, "text": "hello again"})
	list = nil
	_ = json.Unmarshal([]byte(call(t, cl, tools.ActionList, nil).Text), &list)
	if r.IsError || len(list) != 1 {
		t.Fatalf("%s %+v", r.Text, list)
	}
	v := openPipe(t, cl, list[0].ID, PlaceWindow)
	r = call(t, cl, tools.ActionApprove, pressPipe(v, PlaceWindow))
	if r.IsError || !strings.Contains(r.Text, `"state":"sent"`) {
		t.Fatalf("press over the pipe: %s", r.Text)
	}
	r = call(t, cl, tools.ActionApprove, pressPipe(v, PlaceWindow))
	if !r.IsError || !strings.Contains(r.Text, "already pressed") {
		t.Fatalf("second press over the pipe: %s", r.Text)
	}
	if g.sentCount() != 1 {
		t.Fatalf("sent %d", g.sentCount())
	}
	if s := call(t, cl, tools.DraftStatusMethod, map[string]any{"ids": []string{v.ID}}).Text; !strings.Contains(s, "sent") {
		t.Fatalf("status: %s", s)
	}
	// the window asks for the same record as JSON (reply "json"), with no
	// one-time value either
	var st []DraftState
	r = call(t, cl, tools.DraftStatusMethod, map[string]any{"ids": []string{v.ID}, "reply": "json"})
	if r.IsError || json.Unmarshal([]byte(r.Text), &st) != nil || len(st) != 1 || st[0].ID != v.ID || st[0].State != "sent" ||
		st[0].Place != PlaceWindow || strings.Contains(r.Text, v.Token) {
		t.Fatalf("status as JSON: %s", r.Text)
	}
	if r = call(t, cl, tools.DraftStatusMethod, map[string]any{"ids": []string{"no-such-draft"}, "reply": "json"}); r.IsError ||
		json.Unmarshal([]byte(r.Text), &st) != nil || len(st) != 1 || st[0].State != "unknown id" {
		t.Fatalf("status of an unknown id as JSON: %s", r.Text)
	}
}

// The assistant's answers (draft.create, draft.status, errors) carry no
// name, no copy of the text and never a one-time value.
func TestAnswersForTheAssistantCarryNoValue(t *testing.T) {
	g := newRig(t)
	cl := g.pipe(t)
	r := call(t, cl, tools.DraftCreate, map[string]any{"to": "Alice", "text": "secret plan"})
	if r.IsError || strings.Contains(r.Text, "Alice Example") || strings.Contains(r.Text, "secret plan") || !strings.Contains(r.Text, alice) {
		t.Fatalf("%s", r.Text)
	}
	var list []View
	_ = json.Unmarshal([]byte(call(t, cl, tools.ActionList, nil).Text), &list)
	v := openPipe(t, cl, list[0].ID, PlaceCard)
	w := openPipe(t, cl, list[0].ID, PlaceWindow)
	texts := []string{
		call(t, cl, tools.DraftStatusMethod, nil).Text,
		call(t, cl, tools.DraftStatusMethod, map[string]any{"ids": []string{v.ID}}).Text,
		call(t, cl, tools.DraftCreate, map[string]any{"to": "Alice", "text": "changed plan", "replaces": v.ID}).Text,
		call(t, cl, tools.DraftCreate, map[string]any{"to": "Alice", "text": "x", "replaces": v.ID}).Text,
		call(t, cl, tools.ActionList, nil).Text,
		call(t, cl, tools.ActionApprove, pressPipe(v, PlaceCard)).Text,
		call(t, cl, tools.DraftStatusMethod, map[string]any{"ids": []string{v.ID}}).Text,
	}
	for _, s := range texts {
		if strings.Contains(s, v.Token) || strings.Contains(s, w.Token) {
			t.Fatalf("an answer carries a one-time value: %s", s)
		}
	}
	if !strings.Contains(texts[5], "replaced") || !strings.Contains(texts[6], "replaced") {
		t.Fatalf("a press on the replaced draft: %q, status %q", texts[5], texts[6])
	}
}

// The pipe must carry the largest allowed attachment, both
// as a draft and as the app's preview, and the approved send gets it whole.
func TestLargestAttachmentThroughThePipe(t *testing.T) {
	g := newRig(t)
	cl := g.pipe(t)
	big := []byte(strings.Repeat("abcdefgh", draft.MaxFileBytes/8))
	if len(big) != draft.MaxFileBytes {
		t.Fatalf("setup: %d", len(big))
	}
	r := call(t, cl, tools.DraftCreate, map[string]any{"to": alice, "file_name": "big.txt", "file_path": `C:\Users\Example\Documents\big.txt`, "file": big})
	if r.IsError {
		t.Fatalf("16 MiB draft over the pipe: %s", r.Text)
	}
	var list []View
	_ = json.Unmarshal([]byte(call(t, cl, tools.ActionList, nil).Text), &list)
	if len(list) != 1 || list[0].FileSize != int64(len(big)) {
		t.Fatalf("list: %+v", list)
	}
	var prev struct{ File []byte }
	if r := call(t, cl, tools.ActionFile, map[string]any{"id": list[0].ID}); r.IsError || json.Unmarshal([]byte(r.Text), &prev) != nil || !bytes.Equal(prev.File, big) {
		t.Fatalf("preview over the pipe: error=%v, %d bytes", r.IsError, len(prev.File))
	}
	if r := call(t, cl, tools.ActionApprove, pressPipe(openPipe(t, cl, list[0].ID, PlaceWindow), PlaceWindow)); r.IsError {
		t.Fatal(r.Text)
	}
	if g.sentCount() != 1 || !bytes.Equal(g.send.sent[0].File, big) {
		t.Fatal("the large file was not sent whole")
	}
	// one byte more is refused by the daemon's own check, with a clear error
	r = call(t, cl, tools.DraftCreate, map[string]any{"to": alice, "file_name": "big.txt", "file": append(big, 'x')})
	if !r.IsError || !strings.Contains(r.Text, "limited to 16 MiB") {
		t.Fatalf("over the limit: %s", r.Text)
	}
	// a request beyond the pipe's cap is refused by the client without
	// sending, and the connection stays usable
	huge := strings.Repeat("a", ipc.MaxLine)
	if _, err := cl.Call(context.Background(), tools.DraftCreate, map[string]any{"to": alice, "text": huge}); !errors.Is(err, ipc.ErrRequestTooLarge) {
		t.Fatalf("oversize request: %v", err)
	}
	if r := call(t, cl, tools.ActionList, nil); r.IsError {
		t.Fatalf("connection broken after an oversize request: %s", r.Text)
	}
}
