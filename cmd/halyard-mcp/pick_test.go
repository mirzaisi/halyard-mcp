package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/card"
	"halyard/internal/draft"
	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// fakePicker is the file dialog in these tests: it answers with what the
// test puts into answers, and blocks until then. No dialog is ever shown.
type fakePicker struct {
	answers chan dialogAnswer
	mu      sync.Mutex
	shown   int
	titles  []string
}

type dialogAnswer struct {
	path string
	ok   bool
}

func (f *fakePicker) Pick(ctx context.Context, title string) (string, bool, error) {
	f.mu.Lock()
	f.shown++
	f.titles = append(f.titles, title)
	f.mu.Unlock()
	select {
	case a := <-f.answers:
		return a.path, a.ok, nil
	case <-ctx.Done():
		return "", false, ctx.Err()
	}
}

func (f *fakePicker) count() int { f.mu.Lock(); defer f.mu.Unlock(); return f.shown }

// pickRig is a card rig whose server has the fake dialog.
func pickRig(t *testing.T, withUI bool) (*cardRig, *fakePicker) {
	t.Helper()
	g := startCard(t, withUI, "")
	f := &fakePicker{answers: make(chan dialogAnswer, 4)}
	g.pick = f
	g.cs = g.connect(t, withUI, "", "Example AI")
	return g, f
}

func choose(t *testing.T, g *cardRig, id string, start bool) (*mcp.CallToolResult, string) {
	t.Helper()
	res, err := g.call(t, card.ToolChoose, map[string]any{"pick_id": id, "start": start})
	if err != nil {
		t.Fatalf("choose: %v", err)
	}
	sc, _ := res.StructuredContent.(map[string]any)
	out, _ := sc["outcome"].(string)
	return res, out
}

// A bare file name, as the AI sees a file attached in the chat, is looked
// up in the allowed folders: one match (or identical copies) is used,
// several different ones are named with their folders and nothing is
// guessed, none points to choose_file.
func TestDraftByBareName(t *testing.T) {
	g := startCard(t, true, "")
	for _, d := range []string{"a", "b", "c"} {
		_ = os.MkdirAll(filepath.Join(g.docs, d), 0o700)
	}
	photo := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	_ = os.WriteFile(filepath.Join(g.docs, "a", "Holiday.png"), photo, 0o600)
	_, d := g.draft(t, map[string]any{"to": "+1 555 0101", "text": "the photo", "file": "Holiday.png"})
	if d.File == nil || d.File.Name != "Holiday.png" || d.File.Size != int64(len(photo)) {
		t.Fatalf("one match: %+v", d.File)
	}
	g.press(t, card.ToolDismiss, d)
	if runtime.GOOS == "windows" {
		if _, d := g.draft(t, map[string]any{"to": "+1 555 0101", "file": "holiday.PNG"}); d.File == nil || d.File.Name != "Holiday.png" {
			t.Fatalf("case-insensitive on Windows: %+v", d.File)
		}
	}
	// an identical copy elsewhere: still one file
	_ = os.WriteFile(filepath.Join(g.docs, "b", "Holiday.png"), photo, 0o600)
	if _, d := g.draft(t, map[string]any{"to": "+1 555 0101", "file": "Holiday.png"}); d.File == nil || d.File.Size != int64(len(photo)) {
		t.Fatalf("identical copies: %+v", d.File)
	}
	// a different file with the same name: nothing is guessed
	_ = os.WriteFile(filepath.Join(g.docs, "c", "Holiday.png"), append(photo, 1), 0o600)
	res, err := g.call(t, tools.DraftMessage, map[string]any{"to": "+1 555 0101", "file": "Holiday.png"})
	txt := text(res)
	if err != nil || !res.IsError || !strings.Contains(txt, `Several different files are named "Holiday.png"`) ||
		!strings.Contains(txt, filepath.Join(g.docs, "a")) || !strings.Contains(txt, filepath.Join(g.docs, "c")) || !strings.Contains(txt, "changed 20") {
		t.Fatalf("several: %v %s", err, txt)
	}
	if _, has := res.Meta[card.MetaKey]; has {
		t.Fatal("several: a card was made")
	}
	// none: say so and point to choose_file
	res, _ = g.call(t, tools.DraftMessage, map[string]any{"to": "+1 555 0101", "file": "missing.pdf"})
	if txt := text(res); !res.IsError || !strings.Contains(txt, `No file named "missing.pdf"`) || !strings.Contains(txt, "choose_file: true") {
		t.Fatalf("none: %s", txt)
	}
	// the refusals of internal/draft still apply to a name found
	_ = os.WriteFile(filepath.Join(g.docs, "a", "credentials.json"), []byte("{}"), 0o600)
	res, _ = g.call(t, tools.DraftMessage, map[string]any{"to": "+1 555 0101", "file": "credentials.json"})
	if txt := text(res); !res.IsError || !strings.Contains(txt, "credential") {
		t.Fatalf("secret by name: %s", txt)
	}
	// a relative path with a folder is still refused
	res, _ = g.call(t, tools.DraftMessage, map[string]any{"to": "+1 555 0101", "file": filepath.Join("a", "Holiday.png")})
	if txt := text(res); !res.IsError || !strings.Contains(txt, "full path") {
		t.Fatalf("relative path: %s", txt)
	}
}

// A search stopped by its bounds that found one file does not use it: another
// file of that name may exist beyond the bounds.
func TestBareNameIncompleteSearch(t *testing.T) {
	g := startCard(t, true, "")
	p := filepath.Join(g.docs, "deep.pdf")
	_ = os.WriteFile(p, []byte("%PDF-1.7\n"), 0o600)
	old := findFiles
	findFiles = func(ctx context.Context, name string, o draft.Options) ([]draft.Found, bool) {
		f, _ := old(ctx, name, o)
		return f, false
	}
	t.Cleanup(func() { findFiles = old })
	res, _ := g.call(t, tools.DraftMessage, map[string]any{"to": "+1 555 0101", "file": "deep.pdf"})
	if txt := text(res); !res.IsError || !strings.Contains(txt, "did not look everywhere") || !strings.Contains(txt, p) || res.Meta[card.MetaKey] != nil {
		t.Fatalf("one match, search incomplete: %s", txt)
	}
}

// choose_file: a card with "Choose file" and no draft; its press opens the
// system's dialog (a fake here) and makes the draft from the chosen file,
// which the card shows and sends like any other. Cancelling changes
// nothing; refusals still apply to a file chosen outside the folders.
func TestChooseFile(t *testing.T) {
	g, f := pickRig(t, true)
	res, err := g.call(t, tools.DraftMessage, map[string]any{"to": "+1 555 0101", "text": "Here it is", "choose_file": true})
	if err != nil || res.IsError {
		t.Fatalf("choose_file: %v %s", err, text(res))
	}
	m, _ := res.Meta[card.MetaKey].(map[string]any)
	ch, _ := m["choose"].(map[string]any)
	id, _ := ch["pick_id"].(string)
	if id == "" || ch["to"] != "+1 555 0101" || ch["text"] != "Here it is" || m["token"] != nil {
		t.Fatalf("choose card data: %v", m)
	}
	if txt := text(res); !strings.Contains(txt, "No draft yet") || strings.Contains(txt, id) || res.StructuredContent != nil {
		t.Fatalf("the model's text: %s", txt)
	}
	if f.count() != 0 {
		t.Fatal("a dialog opened before the press")
	}
	// cancelled: nothing changes, the card can choose again
	f.answers <- dialogAnswer{}
	if _, out := choose(t, g, id, true); out != "cancelled" {
		t.Fatalf("cancel: %s", out)
	}
	if g.send.count() != 0 || len(g.m.List(context.Background())) != 0 {
		t.Fatal("cancel made a draft")
	}
	// a file outside the allowed folders, chosen by the person: accepted
	outside := filepath.Join(filepath.Dir(g.docs), "Elsewhere")
	_ = os.MkdirAll(filepath.Join(outside, ".ssh"), 0o700)
	pdf := append([]byte("%PDF-1.7\n"), make([]byte, 2048)...)
	_ = os.WriteFile(filepath.Join(outside, "plan.pdf"), pdf, 0o600)
	_ = os.WriteFile(filepath.Join(outside, ".ssh", "plan.pdf"), pdf, 0o600)
	// but a sensitive place is still refused, and the card can choose again
	f.answers <- dialogAnswer{filepath.Join(outside, ".ssh", "plan.pdf"), true}
	if r, out := choose(t, g, id, true); out != "refused" || !strings.Contains(text(r), "refused") {
		t.Fatalf("sensitive: %s %s", out, text(r))
	}
	f.answers <- dialogAnswer{filepath.Join(outside, "plan.pdf"), true}
	r, _ := choose(t, g, id, true)
	var d cardData
	var ok bool
	if d, ok = metaOf(r); !ok || d.DraftID == "" || d.Token == "" || d.File == nil || d.File.Name != "plan.pdf" || d.Text != "Here it is" {
		t.Fatalf("draft after choosing: %+v %s", d, text(r))
	}
	if f.titles[0] != "Choose the file to send on WhatsApp" {
		t.Fatalf("dialog title: %q", f.titles[0])
	}
	// asking again gives the same draft, and opens no second dialog
	if r2, _ := choose(t, g, id, true); text(r2) != text(r) || f.count() != 3 {
		t.Fatalf("asked again: %d dialogs", f.count())
	}
	if sc := g.press(t, card.ToolSend, d); sc["outcome"] != "sent" || g.send.count() != 1 || string(g.send.sent[0].File) != string(pdf) {
		t.Fatalf("send: %v", sc)
	}
	// an unknown or old card
	if _, out := choose(t, g, "0123", true); out != "gone" {
		t.Fatalf("unknown id: %s", out)
	}
	// file and choose_file together
	res, _ = g.call(t, tools.DraftMessage, map[string]any{"to": "+1 555 0101", "file": "x.pdf", "choose_file": true})
	if !res.IsError || !strings.Contains(text(res), "not both") {
		t.Fatalf("both: %s", text(res))
	}
}

// The dialog may stay open longer than one tool call may wait: the card
// gets "open" and asks again; a second card meanwhile gets "busy".
func TestChooseFileWaitsAndOneDialog(t *testing.T) {
	old := pickWait
	pickWait = 200 * time.Millisecond
	t.Cleanup(func() { pickWait = old })
	g, f := pickRig(t, true)
	mk := func() string {
		res, err := g.call(t, tools.DraftMessage, map[string]any{"to": "+1 555 0101", "choose_file": true})
		if err != nil || res.IsError {
			t.Fatalf("choose_file: %v %s", err, text(res))
		}
		return res.Meta[card.MetaKey].(map[string]any)["choose"].(map[string]any)["pick_id"].(string)
	}
	a, b := mk(), mk()
	if _, out := choose(t, g, a, true); out != "open" {
		t.Fatalf("first wait: %s", out)
	}
	if _, out := choose(t, g, b, true); out != "busy" {
		t.Fatalf("second card: %s", out)
	}
	if _, out := choose(t, g, a, false); out != "open" {
		t.Fatalf("asked again: %s", out)
	}
	_ = os.WriteFile(filepath.Join(g.docs, "n.txt"), []byte("note"), 0o600)
	f.answers <- dialogAnswer{filepath.Join(g.docs, "n.txt"), true}
	var d cardData
	for i := 0; i < 20; i++ {
		r, _ := choose(t, g, a, false)
		if dd, ok := metaOf(r); ok {
			d = dd
			break
		}
	}
	if d.DraftID == "" || d.File == nil || d.File.Name != "n.txt" || f.count() != 1 {
		t.Fatalf("after the wait: %+v, %d dialogs", d, f.count())
	}
	// the second card can choose now
	f.answers <- dialogAnswer{}
	if _, out := choose(t, g, b, true); out != "cancelled" {
		t.Fatalf("second card after the first: %s", out)
	}
}

// Without a card there is no dialog: the answer says to give the name or path.
func TestChooseFileWithoutCard(t *testing.T) {
	g, f := pickRig(t, false)
	res, err := g.call(t, tools.DraftMessage, map[string]any{"to": "+1 555 0101", "choose_file": true})
	if err != nil || !res.IsError || !strings.Contains(text(res), "name or full path") || res.Meta[card.MetaKey] != nil || f.count() != 0 {
		t.Fatalf("no card: %v %s", err, text(res))
	}
	if _, err := g.call(t, card.ToolChoose, map[string]any{"pick_id": "x", "start": true}); err == nil {
		t.Fatal("the choose tool answered a client without the card")
	}
}

// pickID is the choice id of a choose_file card.
func pickID(t *testing.T, g *cardRig, text string) string {
	t.Helper()
	res, err := g.call(t, tools.DraftMessage, map[string]any{"to": "+1 555 0101", "text": text, "choose_file": true})
	if err != nil || res.IsError {
		t.Fatalf("choose_file: %v %s", err, text)
	}
	return res.Meta[card.MetaKey].(map[string]any)["choose"].(map[string]any)["pick_id"].(string)
}

// An AI app may start halyard-mcp twice and send the card's calls to the
// other process than the one that answered the model (Claude Desktop does).
// The card made by one process is started in the other, which shows the
// dialog; the card's questions may reach either process, and both answer
// with the same draft. Each process has its own dialog fake: no dialog
// opens in the process that did not get the start.
func TestChooseFileAcrossProcesses(t *testing.T) {
	oldWait := pickWait
	pickWait = 200 * time.Millisecond
	t.Cleanup(func() { pickWait = oldWait })
	for _, p := range protos {
		t.Run("proto="+p, func(t *testing.T) {
			g := startCard(t, true, p)
			fa := &fakePicker{answers: make(chan dialogAnswer, 4)}
			fb := &fakePicker{answers: make(chan dialogAnswer, 4)}
			g.pick = fa
			model := g.connect(t, true, p, "Example AI")
			g.pick = fb
			cardSide := g.connect(t, true, p, "Example AI")
			g.cs = model
			id := pickID(t, g, "Here it is")
			g.cs = cardSide
			if _, out := choose(t, g, id, true); out != "open" {
				t.Fatalf("the press in the card's process: %s", out)
			}
			g.cs = model
			if _, out := choose(t, g, id, true); out != "open" {
				t.Fatalf("a second start in the model's process: %s", out)
			}
			if fa.count() != 0 || fb.count() != 1 {
				t.Fatalf("dialogs: model's process %d, card's process %d", fa.count(), fb.count())
			}
			_ = os.WriteFile(filepath.Join(g.docs, "n.txt"), []byte("note"), 0o600)
			fb.answers <- dialogAnswer{filepath.Join(g.docs, "n.txt"), true}
			var d cardData
			var r *mcp.CallToolResult
			for i := 0; i < 40 && d.DraftID == ""; i++ {
				g.cs = []*mcp.ClientSession{model, cardSide}[i%2] // the card's questions alternate
				r, _ = choose(t, g, id, false)
				d, _ = metaOf(r)
			}
			if d.DraftID == "" || d.Token == "" || d.File == nil || d.File.Name != "n.txt" || d.Text != "Here it is" {
				t.Fatalf("the draft: %+v", d)
			}
			for _, cs := range []*mcp.ClientSession{model, cardSide} {
				g.cs = cs
				r2, _ := choose(t, g, id, false)
				if d2, _ := metaOf(r2); d2.Token != d.Token || d2.DraftID != d.DraftID || text(r2) != text(r) {
					t.Fatalf("both processes answer with the same draft: %+v", d2)
				}
			}
			g.cs = model
			if sc := g.press(t, card.ToolSend, d); sc["outcome"] != "sent" || g.send.count() != 1 {
				t.Fatalf("send: %v", sc)
			}
			if fa.count() != 0 || fb.count() != 1 {
				t.Fatalf("dialogs after: %d %d", fa.count(), fb.count())
			}
		})
	}
}

// The dialog's process keeps running, but its shared pipe connection is
// closed and redialled (what conn.call does after any failed call, such as
// another tool call's deadline): the choice stays open while the dialog is
// shown, no second dialog opens anywhere, and the first dialog's file makes
// the one draft.
func TestChooseFileSharedConnectionRecycled(t *testing.T) {
	oldWait := pickWait
	pickWait = 200 * time.Millisecond
	t.Cleanup(func() { pickWait = oldWait })
	g := startCard(t, true, "")
	fa := &fakePicker{answers: make(chan dialogAnswer, 4)}
	fb := &fakePicker{answers: make(chan dialogAnswer, 4)}
	g.pick = fa
	model := g.connect(t, true, "", "Example AI")
	g.pick = fb
	cardSide := g.connect(t, true, "", "Example AI")
	side := g.conns[len(g.conns)-1]
	g.cs = model
	id := pickID(t, g, "x")
	g.cs = cardSide
	if _, out := choose(t, g, id, true); out != "open" {
		t.Fatalf("press: %s", out)
	}
	side.mu.Lock()
	if side.c == nil || side.dlg == nil || side.dlg == side.c {
		side.mu.Unlock()
		t.Fatal("the dialog has no connection of its own")
	}
	side.c.Close()
	side.c = nil
	side.mu.Unlock()
	for _, cs := range []*mcp.ClientSession{cardSide, model, cardSide, model} {
		g.cs = cs
		if _, out := choose(t, g, id, false); out != "open" {
			t.Fatalf("after the shared connection was recycled: %s", out)
		}
		time.Sleep(20 * time.Millisecond)
	}
	g.cs = model
	if _, out := choose(t, g, id, true); out != "open" || fa.count() != 0 || fb.count() != 1 {
		t.Fatalf("a second press: %s, dialogs %d %d", out, fa.count(), fb.count())
	}
	_ = os.WriteFile(filepath.Join(g.docs, "k.txt"), []byte("kept"), 0o600)
	fb.answers <- dialogAnswer{filepath.Join(g.docs, "k.txt"), true}
	var d cardData
	for i := 0; i < 40 && d.DraftID == ""; i++ {
		r, _ := choose(t, g, id, false)
		d, _ = metaOf(r)
	}
	if d.File == nil || d.File.Name != "k.txt" || len(g.m.List(context.Background())) != 1 {
		t.Fatalf("the draft: %+v, %d waiting", d, len(g.m.List(context.Background())))
	}
	left := true
	for i := 0; i < 50 && left; i++ { // runDialog lets it go just after pick.end
		side.mu.Lock()
		left = side.dlg != nil
		side.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	if left {
		t.Fatal("the dialog's connection is kept after the dialog ended")
	}
}

// A dialog shown longer than the daemon keeps an idle connection: its own
// connection asks now and then, so the choice stays open.
func TestChooseFileDialogOutlivesIdleTimeout(t *testing.T) {
	oldWait, oldKeep, oldIdle := pickWait, pickKeep, ipc.IdleTimeout
	pickWait, pickKeep, ipc.IdleTimeout = 100*time.Millisecond, 50*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { pickWait, pickKeep, ipc.IdleTimeout = oldWait, oldKeep, oldIdle })
	g, f := pickRig(t, true)
	id := pickID(t, g, "x")
	if _, out := choose(t, g, id, true); out != "open" {
		t.Fatalf("press: %s", out)
	}
	time.Sleep(4 * ipc.IdleTimeout)
	if _, out := choose(t, g, id, false); out != "open" {
		t.Fatalf("after the idle time: %s", out)
	}
	_ = os.WriteFile(filepath.Join(g.docs, "i.txt"), []byte("idle"), 0o600)
	f.answers <- dialogAnswer{filepath.Join(g.docs, "i.txt"), true}
	var d cardData
	for i := 0; i < 40 && d.DraftID == ""; i++ {
		r, _ := choose(t, g, id, false)
		d, _ = metaOf(r)
	}
	if d.File == nil || d.File.Name != "i.txt" || f.count() != 1 {
		t.Fatalf("the draft: %+v, %d dialogs", d, f.count())
	}
}

// The process that shows the dialog ends: the card can choose again at once
// (the daemon sees its pipe connection close), in another process; the dead
// process's dialog no longer counts. Another AI client's process cannot use
// the choice.
func TestChooseFileDialogProcessGone(t *testing.T) {
	oldWait := pickWait
	pickWait = 200 * time.Millisecond
	t.Cleanup(func() { pickWait = oldWait })
	g := startCard(t, true, "")
	if _, err := g.m.CardSet(context.Background(), true); err != nil { // on for every AI app
		t.Fatal(err)
	}
	fa := &fakePicker{answers: make(chan dialogAnswer, 4)}
	fb := &fakePicker{answers: make(chan dialogAnswer, 4)}
	g.pick = fa
	model := g.connect(t, true, "", "Example AI")
	g.pick = fb
	cardSide := g.connect(t, true, "", "Example AI")
	dying := g.conns[len(g.conns)-1]
	g.pick = &fakePicker{answers: make(chan dialogAnswer, 4)}
	other := g.connect(t, true, "", "Other AI")
	g.cs = model
	id := pickID(t, g, "x")
	g.cs = other
	if _, out := choose(t, g, id, true); out != "gone" {
		t.Fatalf("another AI client: %s", out)
	}
	g.cs = cardSide
	if _, out := choose(t, g, id, true); out != "open" {
		t.Fatalf("press: %s", out)
	}
	// the card's process ends while its dialog is open: the system closes
	// both its pipe connections
	dying.mu.Lock()
	if dying.dlg == nil {
		dying.mu.Unlock()
		t.Fatal("the dialog has no connection of its own")
	}
	if dying.c != nil { // already dropped if a call on it failed (a busy PC)
		dying.c.Close()
	}
	dying.dlg.Close()
	dying.mu.Unlock()
	g.cs = model
	out := ""
	for i := 0; i < 50 && out != "cancelled"; i++ {
		_, out = choose(t, g, id, false)
		time.Sleep(20 * time.Millisecond)
	}
	if out != "cancelled" {
		t.Fatalf("after the process ended: %s", out)
	}
	if _, out := choose(t, g, id, true); out != "open" || fa.count() != 1 {
		t.Fatalf("choose again in the model's process: %s, %d dialogs", out, fa.count())
	}
	fb.answers <- dialogAnswer{} // the dead process's dialog closes late: it no longer counts
	_ = os.WriteFile(filepath.Join(g.docs, "m.txt"), []byte("memo"), 0o600)
	fa.answers <- dialogAnswer{filepath.Join(g.docs, "m.txt"), true}
	var d cardData
	for i := 0; i < 40 && d.DraftID == ""; i++ {
		r, _ := choose(t, g, id, false)
		d, _ = metaOf(r)
	}
	if d.File == nil || d.File.Name != "m.txt" {
		t.Fatalf("the draft after choosing again: %+v", d)
	}
}
