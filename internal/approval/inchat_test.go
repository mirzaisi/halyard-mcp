package approval

// Approval in the chat (inchat.go): every gate is in the daemon. Each test
// below fails without the check it names (docs/THREAT_MODEL.md T25-T28).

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

// inChat makes g's manager one that serves Claude Code name/version, with
// files allowed from root, and switches approval in the chat on.
func (g *rig) inChat(name, version, root string) {
	g.t.Helper()
	g.m.o.ClientInfo = func(context.Context) (string, string) { return name, version }
	g.m.o.Roots = func() []string { return []string{root} }
	if _, err := g.m.InChatSet(ctx(), true); err != nil {
		g.t.Fatal(err)
	}
}

// chatSend is send_whatsapp_message with what the question showed; id is
// the draft the test means (the input has no id: the daemon finds it).
func (g *rig) chatSend(id, to, text, file string) InChatSendOut {
	g.t.Helper()
	out := g.m.InChatSend(ctx(), InChatSendIn{To: to, Message: text, File: file})
	if out.Outcome != nil && out.Draft != id {
		g.t.Fatalf("sent draft %s, meant %s", out.Draft, id)
	}
	return out
}

// The switch is on by default (owner, 28 Dec 2026: no audit row is on, with
// since 0) and checked at every call; switching it on and off are audit
// rows, so a restart keeps it, and someone who switched it off keeps it off.
func TestInChatSwitch(t *testing.T) {
	g := newRig(t)
	g.m.o.ClientInfo = func(context.Context) (string, string) { return tools.InChatClient, tools.InChatMinVersion }
	if s := g.m.InChatGet(ctx()); !s.On || !s.Offered || s.Since != 0 {
		t.Fatalf("off by default: %+v", s)
	}
	if _, err := g.m.InChatSet(ctx(), false); err != nil {
		t.Fatal(err)
	}
	g.restart()
	g.m.o.ClientInfo = func(context.Context) (string, string) { return tools.InChatClient, tools.InChatMinVersion }
	if s := g.m.InChatGet(ctx()); s.On || s.Offered || s.Since == 0 {
		t.Fatalf("switched off, after a restart: %+v", s)
	}
	g.setOnList(alice, true)
	v := g.draft("Alice", "hi")
	if out := g.chatSend(v.ID, "Alice Example", "hi", ""); !strings.Contains(out.Error, ErrInChatOff.Error()) || g.sentCount() != 0 {
		t.Fatalf("switch off: %+v", out)
	}
	if _, err := g.m.InChatSet(ctx(), true); err != nil {
		t.Fatal(err)
	}
	g.restart()
	g.m.o.ClientInfo = func(context.Context) (string, string) { return tools.InChatClient, tools.InChatMinVersion }
	if s := g.m.InChatGet(ctx()); !s.On || !s.Offered || s.Since == 0 {
		t.Fatalf("after a restart: %+v", s)
	}
	v = g.draft("Alice", "hi")
	if _, err := g.m.InChatSet(ctx(), false); err != nil {
		t.Fatal(err)
	}
	if out := g.chatSend(v.ID, "Alice Example (number not known)", "hi", ""); !strings.Contains(out.Error, ErrInChatOff.Error()) || g.sentCount() != 0 {
		t.Fatalf("switched off after the draft: %+v", out)
	}
	if k := g.auditKinds(); !contains(k, AuditInChatOn) || !contains(k, AuditInChatOff) {
		t.Fatalf("audit: %v", k)
	}
}

// Switched off while send_whatsapp_message's press waits for a tagged
// group's member list (review 103, F3): nothing is sent, the answer is the
// plain sentence, and the draft ends as not sent for that reason, as for
// sending without asking (TestNoAskOffDuringMemberLookup).
func TestInChatOffDuringMemberLookup(t *testing.T) {
	g := newNoAskRig(t)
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
		if _, err := g.m.InChatSet(ctx, false); err != nil {
			t.Error(err)
		}
		return list(ctx, group)
	}
	out := g.chatSend(v.ID, l.To, v.Text, "")
	if g.sentCount() != 0 || g.send.calls.Load() != 0 || looked != 1 {
		t.Fatalf("sent after Off during the member lookup (lookups %d): %+v", looked, out)
	}
	if out.Outcome == nil || out.Outcome.State != "not_sent" || out.Outcome.Detail != ErrInChatOff.Error() {
		t.Fatalf("answer: %+v", out)
	}
	if kind, why, err := g.m.draftOutcome(ctx(), v.ID); err != nil || kind != AuditNotSent || why != ErrInChatOff.Error() {
		t.Fatalf("draft's end: %q %q %v", kind, why, err)
	}
}

// Only Claude Code at the tried version or later: the name exactly, the
// version as three numbers compared as numbers; anything unreadable is no.
func TestInChatClientRule(t *testing.T) {
	for _, c := range []struct {
		name, version string
		ok            bool
	}{
		{"claude-code", "2.1.358", true}, {"claude-code", "2.1.359", true}, {"claude-code", "2.2.0", true}, {"claude-code", "10.0.0", true},
		{"claude-code", "2.1.357", false}, {"claude-code", "2.0.999", false}, {"claude-code", "2.1", false}, {"claude-code", "2.1.358-beta", false},
		{"claude-code", "", false}, {"claude-code", "v2.1.358", false}, {"claude-code", "2.1.+358", false}, {"Claude-Code", "2.1.358", false},
		{"claude-code ", "2.1.358", false}, {"claude-ai", "2.1.358", false}, {"", "2.1.358", false},
	} {
		if got := tools.ClientMayApproveInChat(c.name, c.version); got != c.ok {
			t.Errorf("%q %q: %v", c.name, c.version, got)
		}
	}
	g := newRig(t)
	g.inChat("claude-code", "2.1.357", t.TempDir())
	g.setOnList(alice, true)
	v := g.draft("Alice", "hi")
	if out := g.chatSend(v.ID, "Alice Example (number not known)", "hi", ""); !strings.Contains(out.Error, ErrInChatClient.Error()) || g.sentCount() != 0 {
		t.Fatalf("old client: %+v", out)
	}
	if out := g.m.InChatAllow(ctx(), InChatAllowIn{Names: []string{"+15550102"}, Effect: tools.AllowEffect}); !strings.Contains(out.Error, ErrInChatClient.Error()) {
		t.Fatalf("old client allows: %+v", out)
	}
}

// What the question shows must be the stored draft exactly; then it is sent
// once, recorded at place "chat", and of two calls at once only one sends.
func TestInChatSendExactlyOnce(t *testing.T) {
	g := newRig(t)
	g.inChat(tools.InChatClient, "2.1.358", t.TempDir())
	g.setOnList(alice, true)
	v := g.draft("Alice", "Dinner at 8?")
	lines := g.m.ChatLinesOf(v.ID)
	if lines == nil || lines.Why != "" || lines.To != "Alice Example (number not known)" {
		t.Fatalf("lines: %+v", lines)
	}
	for _, bad := range []InChatSendIn{
		{To: "Alice", Message: "Dinner at 8?"},
		{To: lines.To, Message: "Dinner at 9?"},
		{To: lines.To, Message: "Dinner at 8? "},
		{To: lines.To, Message: "Dinner at 8?", File: "x.pdf"},
	} {
		out := g.m.InChatSend(ctx(), bad)
		if out.Outcome != nil || out.Right == nil || out.Right.To != lines.To || out.Message == nil || *out.Message != "Dinner at 8?" || out.Draft != v.ID {
			t.Fatalf("%+v: %+v", bad, out)
		}
	}
	if g.sentCount() != 0 {
		t.Fatal("a different question sent")
	}
	var wg sync.WaitGroup
	outs := make([]InChatSendOut, 4)
	for i := range outs {
		wg.Add(1)
		go func() { defer wg.Done(); outs[i] = g.chatSend(v.ID, lines.To, "Dinner at 8?", "") }()
	}
	wg.Wait()
	sent := 0
	for _, o := range outs {
		if o.Outcome != nil && o.Outcome.State == "sent" {
			sent++
		}
	}
	if sent != 1 || g.sentCount() != 1 {
		t.Fatalf("sent %d times: %+v", sent, outs)
	}
	// sent: no waiting draft is that message any more
	if out := g.chatSend(v.ID, lines.To, "Dinner at 8?", ""); out.Outcome != nil || !strings.Contains(out.Error, ErrNoAction.Error()) {
		t.Fatalf("again: %+v", out)
	}
	if st := g.m.Status(ctx(), []string{v.ID}); len(st) != 1 || st[0].State != "sent" || st[0].Place != PlaceChat {
		t.Fatalf("status: %+v", st)
	}
	recs, err := g.m.InChatList(ctx())
	if err != nil || len(recs) == 0 || recs[0].Kind != "sent" || recs[0].To != lines.To || recs[0].State != "sent" {
		t.Fatalf("list: %+v %v", recs, err)
	}
}

// A halyard-mcp of 4c802a2 that an AI app still runs after the update sends
// wa_send_draft's input with the draft id (review 103, F2): the press goes
// through, found by its lines as always, once; a field nobody sends is
// still refused (test/update runs the real older helper against it).
func TestInChatSendFromAnOlderHelper(t *testing.T) {
	g := newRig(t)
	g.inChat(tools.InChatClient, "2.1.358", t.TempDir())
	g.setOnList(alice, true)
	v := g.draft("Alice", "Dinner at 8?")
	lines := g.m.ChatLinesOf(v.ID)
	if lines == nil || lines.Why != "" {
		t.Fatalf("lines: %+v", lines)
	}
	call := func(in map[string]string) (InChatSendOut, string) {
		raw, _ := json.Marshal(in)
		r := g.m.Call(ctx(), tools.InChatSend, raw)
		var out InChatSendOut
		_ = json.Unmarshal([]byte(r.Text), &out)
		return out, r.Text
	}
	if _, text := call(map[string]string{"to": lines.To, "message": "Dinner at 8?", "file": "", "drafts": v.ID}); !strings.Contains(text, "unknown field") || g.sentCount() != 0 {
		t.Fatalf("an unknown field: %s", text)
	}
	out, text := call(map[string]string{"to": lines.To, "message": "Dinner at 8?", "file": "", "draft": v.ID})
	if out.Outcome == nil || out.Outcome.State != "sent" || g.sentCount() != 1 {
		t.Fatalf("the older helper's send: %s", text)
	}
	if out, _ := call(map[string]string{"to": lines.To, "message": "Dinner at 8?", "file": "", "draft": v.ID}); out.Outcome != nil || g.sentCount() != 1 {
		t.Fatalf("sent twice: %+v", out)
	}
}

// No other way reaches place "chat": no view is handed a value for it, and
// a press there without the value InChatSend made is refused.
func TestNoViewPressesAtPlaceChat(t *testing.T) {
	g := newRig(t)
	g.inChat(tools.InChatClient, "2.1.358", t.TempDir())
	g.setOnList(alice, true)
	v := g.draft("Alice", "hi")
	if _, err := g.m.Open(ctx(), v.ID, PlaceChat); err == nil {
		t.Fatal("a view opened a draft at place chat")
	}
	win := g.press(v.ID)
	win.Place = PlaceChat
	if _, err := g.m.Approve(ctx(), win); !errors.Is(err, ErrNotOpened) || g.sentCount() != 0 {
		t.Fatalf("the window's value at place chat: %v", err)
	}
	if err := g.m.DeclineFrom(ctx(), DeclineIn{ID: v.ID, Place: PlaceChat}); err == nil {
		t.Fatal("declined at place chat")
	}
	// an owner action is never pressed from the chat
	ov, err := g.m.Request(ctx(), KindDisconnect, "unlink", own)
	if err != nil {
		t.Fatal(err)
	}
	if out := g.chatSend(ov.ID, "", "", ""); out.Outcome != nil || len(g.execed) != 0 {
		t.Fatalf("owner action from the chat: %+v", out)
	}
}

// At most tools.InChatMaxPerHour an hour, counted from the audit table: a
// restart does not start the count again; after the hour it is free again.
func TestInChatHourlyLimitSurvivesRestart(t *testing.T) {
	g := newRig(t)
	g.inChat(tools.InChatClient, "2.1.358", t.TempDir())
	g.setOnList(alice, true)
	send := func() InChatSendOut {
		v := g.draft("Alice", "hi")
		return g.chatSend(v.ID, "Alice Example (number not known)", "hi", "")
	}
	for i := 0; i < tools.InChatMaxPerHour; i++ {
		if out := send(); out.Outcome == nil || out.Outcome.State != "sent" {
			t.Fatalf("send %d: %+v", i, out)
		}
	}
	if out := send(); out.Outcome != nil || !strings.Contains(out.Error, ErrInChatLimit.Error()) {
		t.Fatalf("over the limit: %+v", out)
	}
	g.restart()
	g.inChat(tools.InChatClient, "2.1.358", t.TempDir())
	if out := send(); out.Outcome != nil || !strings.Contains(out.Error, ErrInChatLimit.Error()) {
		t.Fatalf("over the limit after a restart: %+v", out)
	}
	if out := g.m.InChatAllow(ctx(), InChatAllowIn{Names: []string{"+15550102"}, Effect: tools.AllowEffect}); !strings.Contains(out.Error, ErrInChatLimit.Error()) {
		t.Fatalf("grants count too: %+v", out)
	}
	g.clk.add(61 * 60e9)
	if out := send(); out.Outcome == nil || out.Outcome.State != "sent" {
		t.Fatalf("an hour later: %+v", out)
	}
	if g.sentCount() != tools.InChatMaxPerHour+1 {
		t.Fatalf("sent %d", g.sentCount())
	}
}

// The to line carries the warnings the window shows; a chat the AI cannot
// read gets no line at all (and the answer no name), a draft that notifies
// everyone, a text that cannot be read in full in one question, and a file
// outside the allowed folders wait in the window.
func TestInChatLines(t *testing.T) {
	g := newRig(t)
	root := t.TempDir()
	g.inChat(tools.InChatClient, "2.1.358", root)
	g.setOnList(groupA, true)
	g.setMembers(groupA, []Member{{JID: alice, PN: alice, Name: "Alice Example"}, {JID: bob, PN: bob, Name: "Bob Example"}}, nil)
	v := g.draft(groupA, "hello all")
	if l := g.m.ChatLinesOf(v.ID); l == nil || l.To != "Test Group (group, 2 members)" {
		t.Fatalf("group: %+v", l)
	}
	// first message, and not readable: no name anywhere in the answer
	g.setOnList(bob, false)
	resp := g.m.Call(ctx(), tools.DraftCreate, json.RawMessage(`{"to":"`+bob+`","text":"hi","reply":"json"}`))
	if resp.IsError || strings.Contains(resp.Text, "Bob") || !strings.Contains(resp.Text, `"why":"`+WhyNotReadable+`"`) {
		t.Fatalf("not readable: %s", resp.Text)
	}
	g.setOnList(bob, true)
	if v := g.draft(bob, "hi"); g.m.ChatLinesOf(v.ID).To != "Bob Example (number not known) - first message to this chat" {
		t.Fatalf("first message: %+v", g.m.ChatLinesOf(v.ID))
	}
	g.m.mu.Lock()
	clear(g.m.pending)
	g.m.mu.Unlock()
	g.setOnList(alice, true)
	for name, text := range map[string]string{
		"long":     strings.Repeat("a", tools.InChatMaxText+1),
		"lines":    strings.Repeat("line\n", 20) + "line",
		"blanks":   "a\n\n\n\nb",
		"start":    "\nhi",
		"end":      "hi\n\n",
		"spaces":   "hi    there",
		"tab_run":  "hi \t \t there",
		"joiners":  strings.Repeat("a\u200d", 30),
		"rtl_mark": "pay \u202e1234",
	} {
		v, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: text})
		if err != nil {
			continue // refused as a draft already
		}
		g.setOnList(alice, true)
		if l := g.m.ChatLinesOf(v.ID); l == nil || l.Why != WhyText || l.To != "" {
			t.Errorf("%s: %+v", name, l)
		}
		g.m.mu.Lock()
		clear(g.m.pending)
		g.m.mu.Unlock()
	}
	g.setOnList(alice, true)
	for _, ok := range []string{"hi", "a\n\nb", "a\n\n\nb", "hi   there", strings.Repeat("a", tools.InChatMaxText), strings.Repeat("l\n", 19) + "l"} {
		v := g.draft("Alice", ok)
		if l := g.m.ChatLinesOf(v.ID); l == nil || l.Why != "" {
			t.Errorf("%q: %+v", ok, l)
		}
		g.m.mu.Lock()
		clear(g.m.pending)
		g.m.mu.Unlock()
	}
	// everyone in a group
	v, err := g.m.CreateDraft(ctx(), DraftIn{To: groupA, Text: "@all dinner", TagEveryone: true})
	if err != nil {
		t.Fatal(err)
	}
	if l := g.m.ChatLinesOf(v.ID); l == nil || l.Why != WhyEveryone {
		t.Fatalf("everyone: %+v", l)
	}
	if out := g.chatSend(v.ID, "", "@all dinner", ""); out.Outcome != nil || out.Why != WhyEveryone || g.sentCount() != 0 {
		t.Fatalf("everyone sent: %+v", out)
	}
	g.m.mu.Lock()
	clear(g.m.pending)
	g.m.mu.Unlock()
	// a file: its folder relative to the allowed folder, name, type, size
	in := DraftIn{To: "Alice", Text: "the plan", FileName: "plan.txt", FilePath: filepath.Join(root, "work", "plan.txt"), File: []byte("plan text")}
	v, err = g.m.CreateDraft(ctx(), in)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(filepath.Base(root), "work", "plan.txt") + " (" + v.FileMIME + ", 9 bytes)"
	if l := g.m.ChatLinesOf(v.ID); l == nil || l.File != want {
		t.Fatalf("file: %+v, want %q", l, want)
	}
	if out := g.chatSend(v.ID, "Alice Example (number not known)", "the plan", "plan.txt ("+v.FileMIME+", 9 bytes)"); out.Outcome != nil {
		t.Fatalf("a file line without its folder sent: %+v", out)
	}
	if out := g.chatSend(v.ID, "Alice Example (number not known)", "the plan", want); out.Outcome == nil || out.Outcome.State != "sent" {
		t.Fatalf("file: %+v", out)
	}
	in.FilePath = filepath.Join(t.TempDir(), "plan.txt")
	v, err = g.m.CreateDraft(ctx(), in)
	if err != nil {
		t.Fatal(err)
	}
	if l := g.m.ChatLinesOf(v.ID); l == nil || l.Why != WhyFile {
		t.Fatalf("a file outside the folders: %+v", l)
	}
}

// A draft the person changed in the window is never sent from the chat,
// and a changed text needs a new draft: the old one can no longer be sent.
func TestInChatEditedAndReplaced(t *testing.T) {
	g := newRig(t)
	g.inChat(tools.InChatClient, "2.1.358", t.TempDir())
	g.setOnList(alice, true)
	v := g.draft("Alice", "Dinner at 8?")
	to := g.m.ChatLinesOf(v.ID).To
	w, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "Dinner at 9?", Replaces: v.ID})
	if err != nil {
		t.Fatal(err)
	}
	// the old text is no waiting draft: nothing is sent, and the right
	// values are the new draft's
	if out := g.chatSend(v.ID, to, "Dinner at 8?", ""); out.Outcome != nil || out.Right == nil || out.Message == nil || *out.Message != "Dinner at 9?" || out.Draft != w.ID {
		t.Fatalf("the replaced draft: %+v", out)
	}
	ans, err := g.edit(g.press(w.ID), "Dinner at 10?")
	if err != nil || ans.View == nil {
		t.Fatalf("edit: %+v %v", ans, err)
	}
	if out := g.chatSend(ans.View.ID, to, "Dinner at 10?", ""); out.Outcome != nil || out.Why != WhyEdited {
		t.Fatalf("the person's change sent from the chat: %+v", out)
	}
	if g.sentCount() != 0 {
		t.Fatal("sent")
	}
}

// read_these_whatsapp_chats: the fixed effect sentence, 1 to 10 names, only lines are
// granted (by id, added only), a plain name is answered with its line.
func TestInChatAllow(t *testing.T) {
	g := newPolicyRig(t)
	g.inChat(tools.InChatClient, "2.1.358", t.TempDir())
	g.m.o.AllowLookup = func(_ context.Context, e string) (AllowMatch, error) {
		switch e {
		case "Bob Example, person, +15550102", "+15550102":
			return AllowMatch{State: "line", JID: bob, Line: "Bob Example, person, +15550102"}, nil
		case "Bob Example":
			return AllowMatch{State: "name", JID: bob, Line: "Bob Example, person, +15550102"}, nil
		}
		return AllowMatch{State: "unclear"}, nil
	}
	g.setPressed(lst(policy.ModeAllowlist, []string{alice}, []string{}))
	if out := g.m.InChatAllow(ctx(), InChatAllowIn{Names: []string{"+15550102"}, Effect: "Claude can read these."}); !strings.Contains(out.Error, ErrInChatEffect.Error()) {
		t.Fatalf("other effect: %+v", out)
	}
	if out := g.m.InChatAllow(ctx(), InChatAllowIn{Names: make([]string, 11), Effect: tools.AllowEffect}); !strings.Contains(out.Error, ErrInChatNames.Error()) {
		t.Fatalf("11 names: %+v", out)
	}
	out := g.m.InChatAllow(ctx(), InChatAllowIn{Names: []string{"Bob Example", "Mom"}, Effect: tools.AllowEffect})
	if out.Error != "" || len(out.Entries) != 2 || out.Entries[0].State != "call_with_line" || out.Entries[1].State != "unclear" || out.Entries[1].Line != "" {
		t.Fatalf("name and unclear: %+v", out)
	}
	if strings.Contains(g.list(), bob) {
		t.Fatal("a plain name was granted")
	}
	out = g.m.InChatAllow(ctx(), InChatAllowIn{Names: []string{"Bob Example, person, +15550102"}, Effect: tools.AllowEffect})
	if out.Error != "" || out.Entries[0].State != "allowed" {
		t.Fatalf("line: %+v", out)
	}
	st := g.ps.State(ctx())
	if st.Rules.Mode != policy.ModeAllowlist || !contains(st.Rules.Allow, alice) || !contains(st.Rules.Allow, bob) || len(st.Rules.Allow) != 2 {
		t.Fatalf("list: %s", g.list())
	}
	if k := g.auditKinds(); !contains(k, AuditInChatAllowed) || !contains(k, AuditPolicyWidened) {
		t.Fatalf("audit: %v", k)
	}
	// the answer with Bob's line and the grant
	if n, _ := g.m.inChatCount(ctx()); n != 2 {
		t.Fatalf("counted %d", n)
	}
	recs, _ := g.m.InChatList(ctx())
	if len(recs) == 0 || recs[0].Kind != "allowed" || len(recs[0].Chats) != 1 {
		t.Fatalf("list: %+v", recs)
	}
}

// An Allow that answers a plain name with its line (number or group size)
// counts towards the hourly limit like a grant.
func TestInChatNamedLinesCount(t *testing.T) {
	g := newPolicyRig(t)
	g.inChat(tools.InChatClient, "2.1.358", t.TempDir())
	g.m.o.AllowLookup = func(_ context.Context, e string) (AllowMatch, error) {
		return AllowMatch{State: "name", JID: bob, Line: "Bob Example, person, +15550102"}, nil
	}
	g.setPressed(lst(policy.ModeAllowlist, []string{alice}, []string{}))
	for i := 0; i < tools.InChatMaxPerHour; i++ {
		if out := g.m.InChatAllow(ctx(), InChatAllowIn{Names: []string{"Bob Example"}, Effect: tools.AllowEffect}); out.Error != "" || out.Entries[0].State != "call_with_line" {
			t.Fatalf("answer %d: %+v", i, out)
		}
	}
	if out := g.m.InChatAllow(ctx(), InChatAllowIn{Names: []string{"Bob Example"}, Effect: tools.AllowEffect}); !strings.Contains(out.Error, ErrInChatLimit.Error()) || len(out.Entries) != 0 {
		t.Fatalf("over the limit: %+v", out)
	}
}

// A name another chat's name looks like, or one that imitates the daemon's
// own words, never reaches Claude's question: the draft waits in the window.
func TestInChatNameLikeALine(t *testing.T) {
	g := newRig(t)
	g.inChat(tools.InChatClient, "2.1.358", t.TempDir())
	g.setOnList(groupA, true)
	for _, c := range []struct {
		name string
		twin bool
		why  string
	}{
		{"Family", false, ""}, {"Family", true, WhyName}, {"Mom, +1 555 0101", false, WhyName},
		{"Family (group, 12 members)", false, WhyName}, {"You (your own chat)", false, WhyName},
	} {
		g.m.o.Resolve = func(context.Context, string) (Recipient, error) {
			return Recipient{JID: groupA, Name: c.name, NameSource: "group subject", ChatType: "group", WrittenBefore: true, Twin: c.twin}, nil
		}
		v, err := g.m.CreateDraft(ctx(), DraftIn{To: groupA, Text: "hi"})
		if err != nil {
			t.Fatal(err)
		}
		if l := g.m.ChatLinesOf(v.ID); l == nil || l.Why != c.why {
			t.Errorf("%q twin %v: %+v", c.name, c.twin, l)
		}
		g.m.mu.Lock()
		clear(g.m.pending)
		g.m.mu.Unlock()
	}
}

// The refusals and the effect sentence follow the language set for Halyard
// (the person may read them in Claude's chat); English stays accepted.
func TestInChatTextsInTheLanguage(t *testing.T) {
	g := newPolicyRig(t)
	g.m.o.Lang = func() string { return "tr" }
	g.m.o.ClientInfo = func(context.Context) (string, string) { return tools.InChatClient, tools.InChatMinVersion }
	tr := i18n.New("tr")
	if _, err := g.m.InChatSet(ctx(), false); err != nil {
		t.Fatal(err)
	}
	if out := g.chatSend("x", "", "", ""); out.Error != tr.T("inchat.err.off") || out.Error == ErrInChatOff.Error() {
		t.Fatalf("off: %q", out.Error)
	}
	g.inChat(tools.InChatClient, "2.1.358", t.TempDir())
	g.m.o.AllowLookup = func(context.Context, string) (AllowMatch, error) { return AllowMatch{State: "unclear"}, nil }
	for _, eff := range []string{tools.AllowEffect, tr.T("inchat.effect")} {
		if out := g.m.InChatAllow(ctx(), InChatAllowIn{Names: []string{"Mom"}, Effect: eff}); out.Error != "" {
			t.Fatalf("%q: %+v", eff, out)
		}
	}
	if out := g.m.InChatAllow(ctx(), InChatAllowIn{Names: []string{"Mom"}, Effect: "Claude can read these."}); out.Error != tr.T("inchat.err.effect") {
		t.Fatalf("other effect: %q", out.Error)
	}
	for _, e := range inChatErrKeys {
		if got := i18n.New("en").T(e.key, e.args...); got != e.err.Error() {
			t.Errorf("%s: English %q is not the error %q", e.key, got, e.err.Error())
		}
	}
}

// send_whatsapp_message has no draft id: the daemon finds the waiting draft
// of this account whose to line, text and file line are the input exactly.
// Two waiting drafts equal in everything: the newest is sent and the other
// ends as replaced, so the message goes out once. Another account's draft
// is never found.
func TestInChatSendFindsTheDraft(t *testing.T) {
	g := newRig(t)
	g.inChat(tools.InChatClient, "2.1.358", t.TempDir())
	g.setOnList(alice, true)
	a := g.draft("Alice", "Dinner at 8?")
	b := g.draft("Alice", "Lunch at 1?")
	to := g.m.ChatLinesOf(a.ID).To
	if out := g.chatSend(a.ID, to, "Dinner at 8?", ""); out.Outcome == nil || out.Outcome.State != "sent" || out.Draft != a.ID {
		t.Fatalf("the older of two different drafts: %+v", out)
	}
	if st := g.m.Status(ctx(), []string{b.ID}); len(st) != 1 || st[0].State != "waiting" {
		t.Fatalf("the other draft: %+v", st)
	}
	g.m.mu.Lock()
	clear(g.m.pending)
	g.m.mu.Unlock()

	older := g.draft("Alice", "See you")
	g.clk.add(time.Second)
	newer := g.draft("Alice", "See you")
	out := g.chatSend(newer.ID, to, "See you", "")
	if out.Outcome == nil || out.Outcome.State != "sent" || g.sentCount() != 2 {
		t.Fatalf("twins: %+v, sent %d", out, g.sentCount())
	}
	if st := g.m.Status(ctx(), []string{older.ID}); len(st) != 1 || st[0].State != "replaced" {
		t.Fatalf("the older twin: %+v", st)
	}
	if out := g.chatSend(newer.ID, to, "See you", ""); out.Outcome != nil || g.sentCount() != 2 {
		t.Fatalf("twins again: %+v", out)
	}
	if _, err := g.m.Open(ctx(), older.ID, "window"); err == nil {
		t.Fatal("the older twin can still be opened and sent in the window")
	}

	// another account's draft is not this account's
	c := g.draft("Alice", "From the other account")
	g.account = "15550199@s.whatsapp.net"
	if out := g.chatSend(c.ID, to, "From the other account", ""); out.Outcome != nil || out.Draft != "" || g.sentCount() != 2 {
		t.Fatalf("another account's draft: %+v", out)
	}
}
