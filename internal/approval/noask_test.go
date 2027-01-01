package approval

// Sending without asking (noask.go): every check is in the daemon. Each test
// below fails without the check it names (docs/THREAT_MODEL.md T31).

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"halyard/internal/i18n"
	"halyard/internal/policy"
	"halyard/internal/tools"
)

// aliceTo and bobTo are the to lines the daemon makes for the rig's chats.
const (
	aliceTo = "Alice Example (number not known)"
	bobTo   = "Bob Example (number not known) - first message to this chat"
)

// newNoAskRig is a rig with a readable list that is a list (Alice, Bob and the
// group on it), Claude Code as the client and approval in the chat on.
// Sending without asking is not switched on.
func newNoAskRig(t *testing.T) *rig {
	t.Helper()
	g := newPolicyRig(t)
	g.noAskClient()
	g.setPressed(lst(policy.ModeAllowlist, []string{alice, bob, groupA}, nil))
	g.setOnList(alice, true)
	g.setOnList(bob, true)
	g.setOnList(groupA, true)
	return g
}

// noAskClient serves Claude Code on g's manager (also after a restart).
func (g *rig) noAskClient() {
	g.t.Helper()
	g.inChat(tools.InChatClient, tools.InChatMinVersion, filepath.Join(filepath.Dir(g.path), "files"))
}

// noAskOn switches sending without asking on as the window does: the
// request, then the press on exactly that action.
func (g *rig) noAskOn() {
	g.t.Helper()
	res, err := g.m.NoAskOnRequest(ctx())
	if err != nil || res.State != "needs_approval" || res.Pending == nil || res.Pending.Kind != KindNoAsk {
		g.t.Fatalf("request: %+v %v", res, err)
	}
	if out, err := g.approveView(res.Pending); err != nil || out.State != "done" {
		g.t.Fatalf("press: %+v %v", out, err)
	}
	if s := g.m.NoAskGet(ctx()); !s.On || !s.Offered || s.Since == 0 {
		g.t.Fatalf("not on after the press: %+v", s)
	}
}

func (g *rig) noAskSend(to, text string) NoAskSendOut {
	return g.m.NoAskSend(ctx(), NoAskSendIn{To: to, Message: text})
}

func sentOut(o NoAskSendOut) bool { return o.Outcome != nil && o.Outcome.State == "sent" }

func refusedWith(o NoAskSendOut, err error) bool {
	return o.Outcome == nil && o.Error == err.Error()
}

// Off by default: no row is off, also for a program that names itself Claude
// Code, also after a restart; nothing is sent and nothing is counted.
func TestNoAskOffByDefault(t *testing.T) {
	g := newNoAskRig(t)
	if s := g.m.NoAskGet(ctx()); s.On || s.Offered || s.Since != 0 || s.Blocked != "" {
		t.Fatalf("default: %+v", s)
	}
	g.draft("Alice", "hi")
	if out := g.noAskSend(aliceTo, "hi"); !refusedWith(out, ErrNoAskOff) || g.sentCount() != 0 {
		t.Fatalf("a program that claims to be Claude Code, switch never on: %+v", out)
	}
	g.restart()
	g.noAskClient()
	if s := g.m.NoAskGet(ctx()); s.On || s.Offered {
		t.Fatalf("after a restart: %+v", s)
	}
	if k := g.auditKinds(); contains(k, AuditNoAskSend) || contains(k, AuditNoAskOn) {
		t.Fatalf("audit: %v", k)
	}
}

// Fail closed: a row that does not check out, an unknown value and a store
// that cannot be read are off.
func TestNoAskStoreNotReadable(t *testing.T) {
	g := newNoAskRig(t)
	for _, detail := range []string{`{}`, `not json`, `{"action":"x"}`, `{"account":"` + own + `"}`, `{"action":"x","account":"15550199@s.whatsapp.net"}`} {
		if _, err := g.db.Exec(`INSERT INTO audit (at, kind, detail) VALUES (?, ?, ?)`, g.clk.now().Unix(), AuditNoAskOn, detail); err != nil {
			t.Fatal(err)
		}
		g.restart()
		g.noAskClient()
		if s := g.m.NoAskGet(ctx()); s.On || s.Offered {
			t.Fatalf("%s: %+v", detail, s)
		}
	}
	// the newest row decides: an older good row does not count
	if _, err := g.db.Exec(`INSERT INTO audit (at, kind, detail) VALUES (?, ?, ?)`, g.clk.now().Unix(), AuditNoAskOn, `{"action":"x","account":"`+own+`"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := g.db.Exec(`INSERT INTO audit (at, kind, detail) VALUES (?, ?, ?)`, g.clk.now().Unix(), "noask.maybe", `{}`); err != nil {
		t.Fatal(err)
	}
	if _, err := g.db.Exec(`INSERT INTO audit (at, kind, detail) VALUES (?, ?, ?)`, g.clk.now().Unix(), AuditNoAskOff, `{}`); err != nil {
		t.Fatal(err)
	}
	g.restart()
	g.noAskClient()
	if s := g.m.NoAskGet(ctx()); s.On {
		t.Fatalf("an off row after an on row: %+v", s)
	}
	g.noAskOn()
	g.draft("Alice", "hi")
	g.m.na.mu.Lock()
	g.m.na.row = nil // read again
	g.m.na.mu.Unlock()
	g.db.Close() // the store cannot be read
	if s := g.m.NoAskGet(ctx()); s.On || s.Offered {
		t.Fatalf("a store that cannot be read: %+v", s)
	}
	if out := g.noAskSend(aliceTo, "hi"); out.Outcome != nil || g.sentCount() != 0 {
		t.Fatalf("sent with a store that cannot be read: %+v", out)
	}
}

// Switching on is an owner action pressed in the window only, with the risk
// named in it; it needs approval in the chat, a linked account and a list of
// readable chats (not every chat). Nothing else switches it on.
func TestNoAskSwitchOnOnlyInTheWindow(t *testing.T) {
	g := newNoAskRig(t)
	res, err := g.m.NoAskOnRequest(ctx())
	if err != nil || res.Pending == nil {
		t.Fatal(res, err)
	}
	if !strings.Contains(res.Pending.Summary, "without asking") {
		t.Fatalf("summary: %q", res.Pending.Summary)
	}
	for _, place := range []string{PlaceCard, PlaceChat, PlaceNoAsk} {
		p := ownerPress(res.Pending)
		p.Place = place
		if _, err := g.m.Approve(ctx(), p); err == nil {
			t.Fatalf("pressed at place %q", place)
		}
	}
	if s := g.m.NoAskGet(ctx()); s.On {
		t.Fatal("switched on from another place")
	}
	// no view elsewhere opens it, and even with a value for another place the
	// press is refused: an owner action is pressed in the window only
	if _, err := g.m.Open(ctx(), res.Pending.ID, PlaceCard); !errors.Is(err, ErrWrongPlace) {
		t.Fatalf("opened on a card: %v", err)
	}
	for _, place := range []string{PlaceCard, PlaceChat} {
		g.m.mu.Lock()
		p := g.m.pending[res.Pending.ID]
		p.tokens = addToken(p.tokens, viewToken{value: "made-for-" + place, place: place})
		g.m.mu.Unlock()
		if _, err := g.m.Approve(ctx(), Press{ID: res.Pending.ID, Hash: res.Pending.Hash, Token: "made-for-" + place, Place: place}); !errors.Is(err, ErrWrongPlace) {
			t.Fatalf("pressed at place %q with its own value: %v", place, err)
		}
	}
	if s := g.m.NoAskGet(ctx()); s.On {
		t.Fatal("switched on from another place with its own value")
	}
	if _, err := g.m.Request(ctx(), KindNoAsk, "x", own); !errors.Is(err, ErrKindNotAvailable) {
		t.Fatalf("Request: %v", err)
	}
	// another kind's hash does not press it
	other, err := NewAction(KindCodesShown, g.clk.now(), own)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.m.Approve(ctx(), pressWith(res.Pending, other)); err == nil {
		t.Fatal("pressed with another kind's hash")
	}
	g.noAskOn()
	if _, err := g.m.NoAskOnRequest(ctx()); !errors.Is(err, ErrNoAskAlready) {
		t.Fatalf("again: %v", err)
	}

	// not with approval in the chat off, not unlinked, not with every chat readable
	g2 := newNoAskRig(t)
	if _, err := g2.m.InChatSet(ctx(), false); err != nil {
		t.Fatal(err)
	}
	if _, err := g2.m.NoAskOnRequest(ctx()); !errors.Is(err, ErrNoAskNoInChat) || g2.m.NoAskGet(ctx()).Blocked != NoAskInChatOff {
		t.Fatalf("approval in the chat off: %v %+v", err, g2.m.NoAskGet(ctx()))
	}
	g3 := newNoAskRig(t)
	g3.setPressed(lst(policy.ModeAllExceptDeny, nil, nil))
	if _, err := g3.m.NoAskOnRequest(ctx()); !errors.Is(err, ErrNoAskAllChats) || g3.m.NoAskGet(ctx()).Blocked != NoAskAllChats {
		t.Fatalf("every chat readable: %v %+v", err, g3.m.NoAskGet(ctx()))
	}
	g4 := newNoAskRig(t)
	g4.link = tools.StateNeedsPairing
	if _, err := g4.m.NoAskOnRequest(ctx()); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("not linked: %v", err)
	}
	// the list changed to every chat between the request and the press
	g5 := newNoAskRig(t)
	res, err = g5.m.NoAskOnRequest(ctx())
	if err != nil {
		t.Fatal(err)
	}
	g5.setPressed(lst(policy.ModeAllExceptDeny, nil, nil))
	if out, err := g5.approveView(res.Pending); err == nil && out.State == "done" || g5.m.NoAskGet(ctx()).On {
		t.Fatalf("switched on after the list opened to every chat: %+v %v", out, err)
	}
}

// What a send without asking needs, one check at a time: each case changes
// one thing from a send that works, and nothing is sent.
func TestNoAskEveryCheckAlone(t *testing.T) {
	g := newNoAskRig(t)
	g.noAskOn()
	clearPending := func() {
		g.m.mu.Lock()
		clear(g.m.pending)
		g.m.mu.Unlock()
	}
	// the send that works
	g.draft("Alice", "Dinner at 8?")
	if out := g.noAskSend(aliceTo, "Dinner at 8?"); !sentOut(out) || out.To != aliceTo || out.Message != "Dinner at 8?" || g.sentCount() != 1 {
		t.Fatalf("the send that works: %+v", out)
	}
	if st := g.m.Status(ctx(), nil); len(st) != 0 {
		t.Fatalf("still waiting: %+v", st)
	}
	n := 1
	for _, c := range []struct {
		name  string
		setup func() (to, text string)
		undo  func()
		want  error
	}{
		{"sent once", func() (string, string) { return aliceTo, "Dinner at 8?" }, nil, ErrNoAskNoDraft},
		{"another to line", func() (string, string) { g.draft("Alice", "hi"); return "Alice Example", "hi" }, clearPending, ErrNoAskNoDraft},
		{"another text by one space", func() (string, string) { g.draft("Alice", "hi"); return aliceTo, "hi " }, clearPending, ErrNoAskNoDraft},
		{"another client", func() (string, string) {
			g.draft("Alice", "hi")
			g.m.o.ClientInfo = func(context.Context) (string, string) { return "claude-ai", tools.InChatMinVersion }
			return aliceTo, "hi"
		}, func() { clearPending(); g.noAskClient() }, ErrNoAskClient},
		{"an older Claude Code", func() (string, string) {
			g.draft("Alice", "hi")
			g.m.o.ClientInfo = func(context.Context) (string, string) { return tools.InChatClient, "2.1.357" }
			return aliceTo, "hi"
		}, func() { clearPending(); g.noAskClient() }, ErrNoAskClient},
		{"the chat taken off the list after the draft", func() (string, string) {
			g.draft("Alice", "hi")
			g.setOnList(alice, false)
			return aliceTo, "hi"
		}, func() { clearPending(); g.setOnList(alice, true) }, ErrNoAskNoDraft},
		{"reading paused", func() (string, string) {
			g.draft("Alice", "hi")
			if _, err := g.m.PauseReading(ctx()); err != nil {
				t.Fatal(err)
			}
			return aliceTo, "hi"
		}, func() {
			clearPending()
			res, err := g.m.ResumeRequest(ctx())
			if err != nil {
				t.Fatal(err)
			}
			if out, err := g.approveView(res.Pending); err != nil || out.State != "done" {
				t.Fatalf("resume: %+v %v", out, err)
			}
		}, ErrNoAskNoDraft},
		{"a draft that notifies everyone", func() (string, string) {
			g.setMembers(groupA, []Member{{JID: alice, PN: alice, Name: "Alice Example"}}, nil)
			if _, err := g.m.CreateDraft(ctx(), DraftIn{To: groupA, Text: "@all dinner", TagEveryone: true}); err != nil {
				t.Fatal(err)
			}
			return "Test Group (group, 1 members)", "@all dinner"
		}, clearPending, ErrNoAskNoDraft},
		{"another account's draft", func() (string, string) {
			g.draft("Alice", "hi")
			g.account = "15550199@s.whatsapp.net"
			return aliceTo, "hi"
		}, func() { clearPending(); g.account = "" }, ErrNoAskOff}, // another account linked: it switched itself off
	} {
		to, text := c.setup()
		out := g.noAskSend(to, text)
		if !refusedWith(out, c.want) || g.sentCount() != n {
			t.Fatalf("%s: %+v (sent %d), want %v", c.name, out, g.sentCount(), c.want)
		}
		if c.undo != nil {
			c.undo()
		}
		if !g.m.NoAskGet(ctx()).On {
			g.noAskOn()
		}
		// and the send that works still works
		g.draft("Alice", "ok")
		if out := g.noAskSend(aliceTo, "ok"); !sentOut(out) {
			t.Fatalf("after %s: %+v", c.name, out)
		}
		n++
		if n >= tools.NoAskMaxPerChat {
			g.clk.add(61 * time.Minute) // the limits are tested on their own
		}
	}
}

// A chat the AI cannot read is answered like a chat that does not exist: the
// same sentence, nothing about the chat.
func TestNoAskUnreadableLikeUnknown(t *testing.T) {
	g := newNoAskRig(t)
	g.noAskOn()
	unknown := g.noAskSend("Nobody Example, +15550188", "hi")
	g.setOnList(bob, false)
	g.draft(bob, "hi") // made for a chat the AI cannot read: no lines
	notReadable := g.noAskSend(bobTo, "hi")
	g.setOnList(bob, true)
	g.draft(bob, "hello")
	g.setOnList(bob, false) // readable when made, not now
	notNow := g.noAskSend(bobTo, "hello")
	for _, o := range []NoAskSendOut{unknown, notReadable, notNow} {
		if !refusedWith(o, ErrNoAskNoDraft) || strings.Contains(o.Error, "Bob") || o.To != "" {
			t.Fatalf("%+v", o)
		}
	}
	if unknown.Error != notReadable.Error || unknown.Error != notNow.Error || g.sentCount() != 0 {
		t.Fatal("the answers differ")
	}
}

// A file, photo or voice message always goes the way with the question; a
// draft the person changed in the window waits there.
func TestNoAskTextOnlyAndUnedited(t *testing.T) {
	g := newNoAskRig(t)
	g.noAskOn()
	root := g.m.o.Roots()[0]
	in := DraftIn{To: "Alice", Text: "the plan", FileName: "plan.txt", FilePath: filepath.Join(root, "plan.txt"), File: []byte("plan text")}
	v, err := g.m.CreateDraft(ctx(), in)
	if err != nil {
		t.Fatal(err)
	}
	if l := g.m.ChatLinesOf(v.ID); l == nil || l.Why != "" || l.File == "" {
		t.Fatalf("the file draft has no question lines: %+v", l)
	}
	if out := g.noAskSend(aliceTo, "the plan"); !refusedWith(out, ErrNoAskFile) || g.sentCount() != 0 {
		t.Fatalf("a file draft: %+v", out)
	}
	// it still goes with the question
	if out := g.chatSend(v.ID, aliceTo, "the plan", g.m.ChatLinesOf(v.ID).File); out.Outcome == nil || out.Outcome.State != "sent" {
		t.Fatalf("the file with the question: %+v", out)
	}
	w := g.draft("Alice", "Dinner at 8?")
	ans, err := g.edit(g.press(w.ID), "Dinner at 10?")
	if err != nil || ans.View == nil {
		t.Fatalf("edit: %+v %v", ans, err)
	}
	if out := g.noAskSend(aliceTo, "Dinner at 10?"); !refusedWith(out, ErrNoAskEdited) {
		t.Fatalf("the person's change: %+v", out)
	}
	if out := g.noAskSend(aliceTo, "Dinner at 8?"); !refusedWith(out, ErrNoAskNoDraft) || g.sentCount() != 1 {
		t.Fatalf("the AI's text of a changed draft: %+v", out)
	}
}

// Switched off between the draft and the call, at once, also with the press
// already under way: nothing is sent.
func TestNoAskSwitchedOffMeanwhile(t *testing.T) {
	g := newNoAskRig(t)
	g.noAskOn()
	g.draft("Alice", "hi")
	if res, err := g.m.NoAskOff(ctx()); err != nil || res.State != "off" {
		t.Fatalf("off: %+v %v", res, err)
	}
	if out := g.noAskSend(aliceTo, "hi"); !refusedWith(out, ErrNoAskOff) || g.sentCount() != 0 {
		t.Fatalf("switched off between the draft and the call: %+v", out)
	}
	// the press itself checks again (a value made for place "noask", then off)
	g.noAskOn()
	v := g.draft("Alice", "hello")
	g.m.mu.Lock()
	p := g.m.pending[v.ID]
	p.tokens = addToken(p.tokens, viewToken{value: "made-for-noask", place: PlaceNoAsk})
	hash := p.hash
	g.m.mu.Unlock()
	if _, err := g.m.NoAskOff(ctx()); err != nil {
		t.Fatal(err)
	}
	if _, err := g.m.Approve(ctx(), Press{ID: v.ID, Hash: hash, Token: "made-for-noask", Place: PlaceNoAsk}); !errors.Is(err, ErrNoAskOff) || g.sentCount() != 0 {
		t.Fatalf("the press after the switch went off: %v", err)
	}
	if k := g.auditKinds(); !contains(k, AuditNoAskOff) {
		t.Fatalf("audit: %v", k)
	}
	// no view is given a value for place "noask", and the window's value does
	// not press there
	if _, err := g.m.Open(ctx(), v.ID, PlaceNoAsk); err == nil {
		t.Fatal("a view opened a draft at place noask")
	}
	g.noAskOn()
	win := g.press(v.ID)
	win.Place = PlaceNoAsk
	if _, err := g.m.Approve(ctx(), win); !errors.Is(err, ErrNotOpened) || g.sentCount() != 0 {
		t.Fatalf("the window's value at place noask: %v", err)
	}
	if err := g.m.DeclineFrom(ctx(), DeclineIn{ID: v.ID, Place: PlaceNoAsk}); err == nil {
		t.Fatal("declined at place noask")
	}
}

// Off pressed while the press waits for a tagged group's member list (the
// lock is let go then): the switch is checked again right before the send,
// so nothing is sent.
func TestNoAskOffDuringMemberLookup(t *testing.T) {
	g := newNoAskRig(t)
	g.noAskOn()
	g.setMembers(groupA, lidMembers(), nil)
	v, err := g.tagDraft(DraftIn{To: groupA, Text: "@Ada Example hi", Tags: []string{"Ada Example"}})
	if err != nil {
		t.Fatal(err)
	}
	l := g.m.ChatLinesOf(v.ID)
	if l == nil || l.Why != "" || l.To == "" {
		t.Fatalf("no question lines: %+v", l)
	}
	list := g.m.o.Members
	looked := 0
	g.m.o.Members = func(ctx context.Context, group string) ([]Member, error) {
		looked++
		if _, err := g.m.NoAskOff(ctx); err != nil {
			t.Error(err)
		}
		return list(ctx, group)
	}
	out := g.noAskSend(l.To, v.Text)
	if sentOut(out) || g.sentCount() != 0 || g.send.calls.Load() != 0 || looked != 1 {
		t.Fatalf("sent after Off during the member lookup (lookups %d): %+v", looked, out)
	}
	if recs, err := g.m.NoAskList(ctx()); err != nil || len(recs) != 3 || recs[0].Kind != "off" || recs[1].Kind != "sent" || recs[1].State != "not_sent" {
		t.Fatalf("list: %+v %v", recs, err)
	}
}

// Approval in the chat off, another account, an unlink, a list open to every
// chat: it switches itself off, durably (back again, it stays off).
func TestNoAskSwitchesItselfOff(t *testing.T) {
	for _, c := range []struct {
		name   string
		break_ func(g *rig)
		mend   func(g *rig)
		reason string
	}{
		{"approval in the chat off", func(g *rig) {
			if _, err := g.m.InChatSet(ctx(), false); err != nil {
				g.t.Fatal(err)
			}
		}, func(g *rig) {
			if _, err := g.m.InChatSet(ctx(), true); err != nil {
				g.t.Fatal(err)
			}
		}, NoAskInChatOff},
		{"another account", func(g *rig) { g.account = "15550199@s.whatsapp.net" }, func(g *rig) { g.account = "" }, NoAskAccount},
		{"unlinked", func(g *rig) { g.link = tools.StateLoggedOut }, func(g *rig) { g.link = "" }, NoAskNotPaired},
		{"every chat readable", func(g *rig) { g.setPressed(lst(policy.ModeAllExceptDeny, nil, nil)) },
			func(g *rig) { g.setPressed(lst(policy.ModeAllowlist, []string{alice, bob, groupA}, nil)) }, NoAskAllChats},
	} {
		g := newNoAskRig(t)
		g.noAskOn()
		g.draft("Alice", "hi")
		c.break_(g)
		if s := g.m.NoAskGet(ctx()); s.On || s.Offered {
			t.Fatalf("%s: still on: %+v", c.name, s)
		}
		c.mend(g)
		if s := g.m.NoAskGet(ctx()); s.On {
			t.Fatalf("%s: on again by itself: %+v", c.name, s)
		}
		g.restart()
		g.noAskClient()
		if s := g.m.NoAskGet(ctx()); s.On {
			t.Fatalf("%s: on again after a restart: %+v", c.name, s)
		}
		if !strings.Contains(g.auditText(), AuditNoAskOff+` {"reason":"`+c.reason+`"}`) {
			t.Fatalf("%s: audit:\n%s", c.name, g.auditText())
		}
		if g.sentCount() != 0 {
			t.Fatalf("%s: sent", c.name)
		}
	}
}

// At most tools.NoAskMaxPerHour an hour and tools.NoAskMaxPerChat to one chat,
// counted from the audit table: a restart does not start the count again;
// after the hour it is free again. They count towards approval in the chat's
// common limit too.
func TestNoAskLimitsSurviveRestart(t *testing.T) {
	g := newNoAskRig(t)
	g.noAskOn()
	send := func(to, line string) NoAskSendOut {
		g.draft(to, "hi")
		return g.noAskSend(line, "hi")
	}
	for i := 0; i < tools.NoAskMaxPerChat; i++ {
		if out := send("Alice", aliceTo); !sentOut(out) {
			t.Fatalf("Alice %d: %+v", i, out)
		}
	}
	if out := send("Alice", aliceTo); !refusedWith(out, ErrNoAskChat) {
		t.Fatalf("over the chat's limit: %+v", out)
	}
	for i := tools.NoAskMaxPerChat; i < tools.NoAskMaxPerHour; i++ {
		if out := send(bob, bobTo); !sentOut(out) {
			t.Fatalf("Bob %d: %+v", i, out)
		}
	}
	if out := send(bob, bobTo); !refusedWith(out, ErrNoAskLimit) {
		t.Fatalf("over the hour's limit: %+v", out)
	}
	if g.sentCount() != tools.NoAskMaxPerHour {
		t.Fatalf("sent %d", g.sentCount())
	}
	g.restart()
	g.noAskClient()
	if !g.m.NoAskGet(ctx()).On {
		t.Fatal("off after a restart")
	}
	if out := send("Alice", aliceTo); !refusedWith(out, ErrNoAskLimit) {
		t.Fatalf("over the limit after a restart: %+v", out)
	}
	// the common limit of approval in the chat counts these too
	if n, err := g.m.inChatCount(ctx()); err != nil || n != tools.NoAskMaxPerHour {
		t.Fatalf("common count %d %v", n, err)
	}
	g.m.mu.Lock()
	clear(g.m.pending)
	g.m.mu.Unlock()
	for i := tools.NoAskMaxPerHour; i < tools.InChatMaxPerHour; i++ {
		v := g.draft("Alice", "asked")
		if out := g.chatSend(v.ID, aliceTo, "asked", ""); out.Outcome == nil || out.Outcome.State != "sent" {
			t.Fatalf("with the question %d: %+v", i, out)
		}
	}
	v := g.draft("Alice", "asked")
	if out := g.chatSend(v.ID, aliceTo, "asked", ""); out.Outcome != nil || !strings.Contains(out.Error, ErrInChatLimit.Error()) {
		t.Fatalf("the common limit: %+v", out)
	}
	g.m.mu.Lock()
	clear(g.m.pending)
	g.m.mu.Unlock()
	g.clk.add(61 * time.Minute)
	if out := send("Alice", aliceTo); !sentOut(out) {
		t.Fatalf("an hour later: %+v", out)
	}
}

// The limit per chat counts one chat once, whether the drafts named it by
// its phone number or by its private id (LID).
func TestNoAskChatLimitAnyAddress(t *testing.T) {
	const aliceLID = "10000000000101@lid"
	g := newNoAskRig(t)
	g.noAskOn()
	resolve := g.m.o.Resolve
	g.m.o.Resolve = func(ctx context.Context, to string) (Recipient, error) {
		if to == aliceLID {
			return Recipient{JID: aliceLID, Name: "Alice Example", NameSource: "address book", ChatType: "person", WrittenBefore: true}, nil
		}
		return resolve(ctx, to)
	}
	g.m.o.ChatJIDs = func(ctx context.Context, jid string) ([]string, error) {
		if jid == alice || jid == aliceLID {
			return []string{alice, aliceLID}, nil
		}
		return []string{jid}, nil
	}
	g.setOnList(aliceLID, true)
	for i := 0; i < tools.NoAskMaxPerChat; i++ {
		g.draft("Alice", "hi")
		if out := g.noAskSend(aliceTo, "hi"); !sentOut(out) {
			t.Fatalf("Alice %d: %+v", i, out)
		}
	}
	g.draft(aliceLID, "hi")
	if out := g.noAskSend(aliceTo, "hi"); !refusedWith(out, ErrNoAskChat) || g.sentCount() != tools.NoAskMaxPerChat {
		t.Fatalf("the same chat by its LID: %+v", out)
	}
	// a chat whose addresses cannot be looked up is refused, never counted as new
	g.m.mu.Lock()
	clear(g.m.pending)
	g.m.mu.Unlock()
	g.m.o.ChatJIDs = func(context.Context, string) ([]string, error) { return nil, errors.New("archive closed") }
	g.draft(bob, "hi")
	if out := g.noAskSend(bobTo, "hi"); !refusedWith(out, ErrNoAskChat) {
		t.Fatalf("addresses not known: %+v", out)
	}
}

// The same draft twice, and by both tools at once: it goes out once.
func TestNoAskSentOnce(t *testing.T) {
	g := newNoAskRig(t)
	g.noAskOn()
	v := g.draft("Alice", "See you")
	var wg sync.WaitGroup
	no := make([]NoAskSendOut, 3)
	chat := make([]InChatSendOut, 3)
	for i := range no {
		wg.Add(2)
		go func() { defer wg.Done(); no[i] = g.noAskSend(aliceTo, "See you") }()
		go func() {
			defer wg.Done()
			chat[i] = g.m.InChatSend(ctx(), InChatSendIn{To: aliceTo, Message: "See you"})
		}()
	}
	wg.Wait()
	sent := 0
	for i := range no {
		if sentOut(no[i]) {
			sent++
		}
		if chat[i].Outcome != nil && chat[i].Outcome.State == "sent" {
			sent++
		}
	}
	if sent != 1 || g.sentCount() != 1 {
		t.Fatalf("sent %d times: %+v %+v", g.sentCount(), no, chat)
	}
	if st := g.m.Status(ctx(), []string{v.ID}); len(st) != 1 || st[0].State != "sent" {
		t.Fatalf("status: %+v", st)
	}
	// two waiting drafts equal in everything: the newest goes, the other ends
	older := g.draft("Alice", "Twice")
	g.clk.add(time.Second)
	newer := g.draft("Alice", "Twice")
	if out := g.noAskSend(aliceTo, "Twice"); !sentOut(out) || g.sentCount() != 2 {
		t.Fatalf("twins: %+v", out)
	}
	if st := g.m.Status(ctx(), []string{older.ID, newer.ID}); len(st) != 2 || st[0].State != "replaced" || st[1].State != "sent" || st[1].Place != PlaceNoAsk {
		t.Fatalf("twins' states: %+v", st)
	}
	if out := g.noAskSend(aliceTo, "Twice"); out.Outcome != nil || g.sentCount() != 2 {
		t.Fatalf("twins again: %+v", out)
	}
}

// Afterwards visible: its own audit kind and place, no text in them, and the
// window's list.
func TestNoAskAuditAndList(t *testing.T) {
	g := newNoAskRig(t)
	g.noAskOn()
	g.draft("Alice", "the secret plan 4711")
	if out := g.noAskSend(aliceTo, "the secret plan 4711"); !sentOut(out) {
		t.Fatal(out)
	}
	a := g.auditText()
	// only the fields that could carry the message's text or a number are
	// looked at: random ids and hashes may contain "4711" by chance
	if f := auditFieldsWith(t, g, "secret plan", "4711"); len(f) > 0 {
		t.Fatalf("text in the audit, fields %v:\n%s", f, a)
	}
	if !strings.Contains(a, AuditNoAskSend+" ") || !strings.Contains(a, `"place":"`+PlaceNoAsk+`"`) {
		t.Fatalf("no own kind or place:\n%s", a)
	}
	// the look itself: text in a field is found, "4711" inside a hash is not
	if _, err := g.db.Exec(`INSERT INTO audit (at, kind, detail) VALUES (?, 'probe', ?)`, g.clk.now().Unix(), `{"hash":"ab4711cd","reason":"the secret plan"}`); err != nil {
		t.Fatal(err)
	}
	if f := auditFieldsWith(t, g, "secret plan", "4711"); len(f) != 1 || f[0] != "probe.reason" {
		t.Fatalf("the look at the audit fields: %v", f)
	}
	if _, err := g.m.NoAskOff(ctx()); err != nil {
		t.Fatal(err)
	}
	recs, err := g.m.NoAskList(ctx())
	if err != nil || len(recs) != 3 || recs[0].Kind != "off" || recs[0].Reason != NoAskWindow || recs[1].Kind != "sent" ||
		recs[1].To != aliceTo || recs[1].State != "sent" || recs[1].Client != testClient || recs[2].Kind != "on" {
		t.Fatalf("list: %+v %v", recs, err)
	}
	// approval in the chat's own list does not show it as sent after Claude's question
	ic, err := g.m.InChatList(ctx())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range ic {
		if r.Kind == "sent" {
			t.Fatalf("listed as sent after Claude's question: %+v", r)
		}
	}
}

// A press in the window (or on a card) that sends the draft between the
// "noask.send" row and the press without asking is not listed as sent
// without asking; a refused press elsewhere does not end the record.
func TestNoAskListPressedElsewhere(t *testing.T) {
	g := newNoAskRig(t)
	row := func(kind, detail string) {
		t.Helper()
		if _, err := g.db.Exec(`INSERT INTO audit (at, kind, detail) VALUES (?, ?, ?)`, g.clk.now().Unix(), kind, detail); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"a1", "a2", "a3"} {
		row(AuditNoAskSend, `{"action":"`+id+`","recipient":"`+alice+`","chat_to":"x","place":"noask"}`)
	}
	row(AuditAccepted, `{"action":"a1","place":"window"}`) // the window pressed first
	row(AuditSent, `{"action":"a1"}`)
	row(AuditRefused, `{"action":"a1","place":"noask"}`)
	row(AuditRefused, `{"action":"a2","place":"card"}`) // a card's stale press
	row(AuditAccepted, `{"action":"a2","place":"noask"}`)
	row(AuditSent, `{"action":"a2"}`)
	row(AuditAccepted, `{"action":"a3","place":"card"}`)
	row(AuditUnknown, `{"action":"a3"}`)
	recs, err := g.m.NoAskList(ctx())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"a1": "not_sent", "a2": "sent", "a3": "not_sent"}
	for _, r := range recs {
		if r.Kind == "sent" && r.State != want[r.Action] {
			t.Errorf("%s: %s, want %s", r.Action, r.State, want[r.Action])
		}
	}
	if len(recs) != 3 {
		t.Fatalf("list: %+v", recs)
	}
}

// auditRandom are the audit fields that hold only a random id or a hash,
// never a text or a number from the message.
var auditRandom = map[string]bool{"action": true, "hash": true, "msg_id": true, "replaced_by": true,
	"file_sha256": true, "before_sha256": true, "after_sha256": true}

// auditFieldsWith lists "kind.field" for every audit field outside
// auditRandom whose value contains one of subs. A row that is not a JSON
// object is looked at whole.
func auditFieldsWith(t *testing.T, g *rig, subs ...string) []string {
	t.Helper()
	rows, err := g.db.Read.Query(`SELECT kind, COALESCE(detail, '') FROM audit ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	has := func(s string) bool {
		for _, x := range subs {
			if strings.Contains(s, x) {
				return true
			}
		}
		return false
	}
	for rows.Next() {
		var kind, detail string
		if err := rows.Scan(&kind, &detail); err != nil {
			t.Fatal(err)
		}
		var f map[string]any
		if json.Unmarshal([]byte(detail), &f) != nil {
			if has(detail) {
				out = append(out, kind)
			}
			continue
		}
		for k, v := range f {
			if auditRandom[k] {
				continue
			}
			b, _ := json.Marshal(v)
			if has(string(b)) {
				out = append(out, kind+"."+k)
			}
		}
	}
	return out
}

// The refusals follow the language set for Halyard; the English texts are
// the errors' own.
func TestNoAskTextsInTheLanguage(t *testing.T) {
	g := newNoAskRig(t)
	g.m.o.Lang = func() string { return "tr" }
	if out := g.noAskSend(aliceTo, "hi"); out.Error != i18n.New("tr").T("noask.err.off") || out.Error == ErrNoAskOff.Error() {
		t.Fatalf("off: %q", out.Error)
	}
	for _, e := range noAskErrKeys {
		if got := i18n.New("en").T(e.key, e.args...); got != e.err.Error() {
			t.Errorf("%s: English %q is not the error %q", e.key, got, e.err.Error())
		}
	}
}

// Equal lines for two different chats (a name changed between two drafts):
// sending without asking sends nothing and ends none as replaced, as
// send_whatsapp_message and schedule_whatsapp_message answer (review 098,
// m8; left open by job 097). Both wait in the window.
func TestNoAskTwinsOfAnotherChatWait(t *testing.T) {
	g := newNoAskRig(t)
	g.noAskOn()
	first := g.draft("Alice", "Dinner at 8?")
	g.clk.add(time.Second)
	second := g.draft("Alice", "Dinner at 8?")
	g.otherChat(second.ID)
	if out := g.noAskSend(aliceTo, "Dinner at 8?"); !refusedWith(out, ErrInChatWindow) {
		t.Fatalf("twins for two chats: %+v", out)
	}
	if g.sentCount() != 0 || len(g.auditRows(AuditReplaced)) != 0 || len(g.auditRows(AuditNoAskSend)) != 0 {
		t.Fatal("sent, counted, or a twin ended")
	}
	if st := g.m.Status(ctx(), []string{first.ID, second.ID}); len(st) != 2 || st[0].State != "waiting" || st[1].State != "waiting" {
		t.Fatalf("states: %+v", st)
	}
}
