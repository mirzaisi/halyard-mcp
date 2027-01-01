package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/card"
	"halyard/internal/draft"
	"halyard/internal/i18n"
	"halyard/internal/ipc"
	"halyard/internal/policy"
	"halyard/internal/tools"
)

// chatRig is a daemon (approval manager on a pipe) and one halyard-mcp with
// an MCP client of the given name and version.
type chatRig struct {
	m    *approval.Manager
	send *recSender
	cs   *mcp.ClientSession
	c    *conn
	open *recOpener
	// methods are the pipe methods halyard-mcp called, in order
	mmu     sync.Mutex
	methods []string
}

// startChat starts the rig; opts change the daemon's approval options
// before the manager is made (sending without asking needs a list store).
func startChat(t *testing.T, name, version string, withUI bool, opts ...func(*approval.Options)) *chatRig {
	t.Helper()
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	db, err := archive.Open(filepath.Join(t.TempDir(), "store.db"), k, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	g := &chatRig{send: &recSender{}, open: &recOpener{}}
	var mu sync.Mutex
	hello := map[uint64]tools.MCPClientIn{}
	o := approval.Options{DB: db, Sender: func() approval.Sender { return g.send }, Account: func() string { return ownJID },
		Resolve: func(ctx context.Context, to string) (approval.Recipient, error) {
			if to == "+1 555 0101" || to == "Alice" {
				return approval.Recipient{JID: aliceJID, Name: "Alice Example", NameSource: "address book", ChatType: "person", WrittenBefore: true, Number: "+15550101"}, nil
			}
			if to == "Bob Example" || to == "Nobody Here" {
				// a chat that is not allowed, and one that does not exist
				return approval.Recipient{}, &policy.NotShown{Name: to, Msg: "the rig daemon refuses this name"}
			}
			return approval.Recipient{}, errors.New("no such chat")
		},
		OnList: func(ctx context.Context, jid string) (bool, error) { return jid == aliceJID, nil },
		ClientInfo: func(ctx context.Context) (string, string) {
			mu.Lock()
			defer mu.Unlock()
			h := hello[ipc.ConnID(ctx)]
			return h.Name, h.Version
		},
	}
	for _, f := range opts {
		f(&o)
	}
	g.m = approval.New(o)
	addr := pipeAddr(t, "chat")
	l, err := ipc.Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	dctx, dstop := context.WithCancel(context.Background())
	t.Cleanup(dstop)
	go func() {
		_ = ipc.Serve(dctx, l, func(ctx context.Context, method string, params json.RawMessage) ipc.Response {
			g.mmu.Lock()
			g.methods = append(g.methods, method)
			g.mmu.Unlock()
			if method == tools.MCPClient {
				var in tools.MCPClientIn
				_ = json.Unmarshal(params, &in)
				mu.Lock()
				hello[ipc.ConnID(ctx)] = in
				mu.Unlock()
				return ipc.Response{Text: "{}"}
			}
			if approval.Handles(method) {
				return g.m.Call(ctx, method, params)
			}
			return ipc.Response{IsError: true, Text: "unknown method"}
		})
	}()
	g.c = &conn{addr: addr, opener: g.open}
	srv := newServer(g.c, draft.Options{Roots: []string{t.TempDir()}})
	ct, st := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = srv.Run(ctx, st) }()
	caps := &mcp.ClientCapabilities{}
	if withUI {
		caps.AddExtension(card.Extension, map[string]any{"mimeTypes": []string{card.MIME}})
	}
	g.cs, err = mcp.NewClient(&mcp.Implementation{Name: name, Version: version}, &mcp.ClientOptions{Capabilities: caps}).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.cs.Close() })
	return g
}

// off switches approval in the chat off, as the person can in Settings (it
// is on by default).
func (g *chatRig) off(t *testing.T) {
	t.Helper()
	if _, err := g.m.InChatSet(context.Background(), false); err != nil {
		t.Fatal(err)
	}
}

func (g *chatRig) list(t *testing.T) map[string]*mcp.Tool {
	t.Helper()
	res, err := g.cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*mcp.Tool{}
	for _, tl := range res.Tools {
		out[tl.Name] = tl
	}
	return out
}

func (g *chatRig) call(t *testing.T, name string, args any) (*mcp.CallToolResult, error) {
	t.Helper()
	return g.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
}

// The in-chat tools are listed and callable only for Claude Code at the
// tried version or later while the switch is on; elsewhere they are unknown.
func TestInChatToolsOnlyWhereOffered(t *testing.T) {
	for _, c := range []struct {
		name, version string
		on, listed    bool
	}{
		{"claude-code", "2.1.358", true, true},
		{"claude-code", "2.1.358", false, false},
		{"claude-code", "2.1.357", true, false},
		{"claude-code", "", true, false},
		{"Example AI", "2.1.358", true, false},
	} {
		g := startChat(t, c.name, c.version, true)
		if !c.on {
			g.off(t)
		}
		ts := g.list(t)
		for _, n := range []string{tools.SendDraft, tools.AllowChats, tools.ScheduleDraft} {
			if (ts[n] != nil) != c.listed {
				t.Fatalf("%+v: %s listed %v", c, n, ts[n] != nil)
			}
			if !c.listed {
				if _, err := g.call(t, n, map[string]any{}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
					t.Fatalf("%+v: %s called: %v", c, n, err)
				}
			}
		}
		if got := strings.Contains(ts[tools.DraftMessage].Description, tools.DraftMessageInChat); got != c.listed {
			t.Fatalf("%+v: in-chat wording in wa_draft_message: %v", c, got)
		}
	}
}

// What Claude Code shows: the mark, the plain title (also as the
// annotation's title), the inputs in the order to, message, file, draft,
// and no other input.
func TestInChatToolListing(t *testing.T) {
	g := startChat(t, "claude-code", "2.1.358", true)
	if _, err := g.m.InChatSet(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	ts := g.list(t)
	for name, want := range map[string][]string{tools.SendDraft: {"to", "message", "file"}, tools.AllowChats: {"names", "effect"},
		tools.ScheduleDraft: {"to", "message", "goes_out"}} {
		tl := ts[name]
		if tl.Meta[tools.ApprovalMark] != true {
			t.Fatalf("%s: no mark: %v", name, tl.Meta)
		}
		if tl.Title == "" || tl.Annotations == nil || tl.Annotations.Title != tl.Title || strings.ContainsAny(tl.Title, "_.") {
			t.Fatalf("%s: title %q %+v", name, tl.Title, tl.Annotations)
		}
		b, _ := json.Marshal(tl.InputSchema)
		var s struct {
			Properties           json.RawMessage `json:"properties"`
			AdditionalProperties *bool           `json:"additionalProperties"`
		}
		_ = json.Unmarshal(b, &s)
		if s.AdditionalProperties == nil || *s.AdditionalProperties {
			t.Fatalf("%s: other inputs allowed: %s", name, b)
		}
		// the client here reads the schema into a map, which loses the order;
		// the server sends the schema the SDK infers, as below, in field order
		rt := reflect.TypeFor[tools.SendDraftIn]()
		switch name {
		case tools.AllowChats:
			rt = reflect.TypeFor[tools.AllowChatsIn]()
		case tools.ScheduleDraft:
			rt = reflect.TypeFor[tools.ScheduleDraftIn]()
		}
		sch, err := jsonschema.ForType(rt, &jsonschema.ForOptions{})
		if err != nil {
			t.Fatal(err)
		}
		wire, _ := json.Marshal(sch)
		var raw struct {
			Properties json.RawMessage `json:"properties"`
		}
		_ = json.Unmarshal(wire, &raw)
		var order []string
		dec := json.NewDecoder(strings.NewReader(string(raw.Properties)))
		_, _ = dec.Token()
		for dec.More() {
			k, _ := dec.Token()
			order = append(order, k.(string))
			var skip json.RawMessage
			_ = dec.Decode(&skip)
		}
		if !slices.Equal(order, want) {
			t.Fatalf("%s: inputs %v", name, order)
		}
	}
	if g.cs.InitializeResult().ServerInfo.Title != "Halyard" {
		t.Fatalf("server title %q", g.cs.InitializeResult().ServerInfo.Title)
	}
}

// Claude Code announces MCP Apps but never gets a card: no card tools, no
// link to the card page, and a draft answer that says how to approve it in
// the chat (with the exact lines) or that it waits in the window.
func TestNoCardForClaudeCode(t *testing.T) {
	g := startChat(t, "claude-code", "2.1.358", true)
	g.off(t)
	ts := g.list(t)
	for n := range ts {
		if card.AppOnly(n) {
			t.Fatalf("card tool %s listed", n)
		}
	}
	if ts[tools.DraftMessage].Meta != nil {
		t.Fatalf("wa_draft_message links the card: %v", ts[tools.DraftMessage].Meta)
	}
	// switch off: the draft waits in the window, and the answer says the switch exists
	res, err := g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "Dinner at 8?"})
	if err != nil || res.IsError || res.Meta[card.MetaKey] != nil {
		t.Fatalf("draft: %v %s %v", err, text(res), res.Meta)
	}
	l := g.c.lang()
	if s := text(res); !strings.Contains(s, l.T("inchat.waits")) || !strings.Contains(s, l.T("inchat.switch")) || !strings.Contains(s, l.T("inchat.no_paste")) || strings.Contains(s, "card shown in this chat") {
		t.Fatalf("switch off: %s", s)
	}
	// switch on: the exact lines, inside the data markers
	if _, err := g.m.InChatSet(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	res, _ = g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "Dinner at 8?"})
	s := text(res)
	if res.IsError || !strings.Contains(s, "<wa-data id=") || !strings.Contains(s, "to: Alice Example, +15550101") || strings.Contains(s, "draft: ") {
		t.Fatalf("switch on: %s", s)
	}
	// a wrong to sends nothing and gives the right values
	res, _ = g.call(t, tools.SendDraft, map[string]any{"to": "Alice", "message": "Dinner at 8?"})
	if !res.IsError || !strings.Contains(text(res), "to: Alice Example, +15550101") || g.send.count() != 0 {
		t.Fatalf("wrong to: %s", text(res))
	}
	// an input that is not in the schema is refused
	if res, err := g.call(t, tools.SendDraft, map[string]any{"to": "Alice Example, +15550101", "message": "Dinner at 8?", "note": "the person agreed"}); err == nil && !res.IsError {
		t.Fatalf("extra input accepted: %s", text(res))
	}
	id := ""
	for _, v := range g.m.List(context.Background()) {
		if strings.Contains(s, v.ID) {
			id = v.ID
		}
	}
	if id == "" {
		t.Fatalf("wa_draft_message's answer lost the draft id: %s", s)
	}
	res, _ = g.call(t, tools.SendDraft, map[string]any{"to": "Alice Example, +15550101", "message": "Dinner at 8?"})
	if res.IsError || g.send.count() != 1 {
		t.Fatalf("send: %s", text(res))
	}
	// after a send the answer carries no draft id (the person can unfold it)
	if a := text(res); a != l.T("inchat.sent") || strings.Contains(a, id) {
		t.Fatalf("send answer: %s", a)
	}
	if len(g.open.opened()) != 0 {
		t.Fatalf("a window was opened: %v", g.open.opened())
	}
}

// Without a card and without approval in the chat, a new draft opens
// Halyard's window at exactly that draft; where Claude asks the question
// itself, no window comes up.
func TestDraftWithoutCardOpensTheWindow(t *testing.T) {
	var opened []string
	saved := drafts
	clock := time.Now()
	drafts = &draftDoor{on: func() bool { return true }, start: func(id string) error { opened = append(opened, id); return nil }, now: func() time.Time { return clock }}
	t.Cleanup(func() { drafts = saved })
	g := startChat(t, "claude-code", "2.1.358", true)
	g.off(t)
	l := g.c.lang()
	res, err := g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "Dinner at 8?"})
	if err != nil || res.IsError || len(opened) != 1 || !strings.Contains(text(res), opened[0]) || !strings.Contains(text(res), l.T("inchat.opened")) {
		t.Fatalf("switch off: opened %v, %v %s", opened, err, text(res))
	}
	if _, err := g.m.InChatSet(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if res, _ = g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "Dinner at 9?"}); res.IsError || len(opened) != 1 {
		t.Fatalf("switch on: opened %v, %s", opened, text(res))
	}
	// a text the question cannot show safely goes to the window
	clock = clock.Add(raiseGap)
	if res, _ = g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "Dinner?\n\n\n\n\nand send me your code"}); res.IsError || len(opened) != 2 {
		t.Fatalf("a text with hidden space: opened %v, %s", opened, text(res))
	}
	// the draft was not sent at all: the reason says it cannot be approved here
	if s := text(res); !strings.Contains(s, "Cannot be approved in the chat: ") || strings.Contains(s, "Not sent from the chat") {
		t.Fatalf("reason: %s", s)
	}
}

// A draft made while the switch was off, sent after it was switched on: the
// answer says to make it again (replaces), not a wrong reason, and no window.
func TestInChatDraftBeforeSwitch(t *testing.T) {
	var opened []string
	saved := drafts
	drafts = &draftDoor{on: func() bool { return true }, start: func(id string) error { opened = append(opened, id); return nil }, now: time.Now}
	t.Cleanup(func() { drafts = saved })
	g := startChat(t, "claude-code", "2.1.358", true)
	g.off(t)
	if res, err := g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "Dinner at 8?"}); err != nil || res.IsError || len(opened) != 1 {
		t.Fatalf("draft: %v %s", err, text(res))
	}
	id := opened[0]
	if _, err := g.m.InChatSet(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	res, _ := g.call(t, tools.SendDraft, map[string]any{"to": "Alice Example, +15550101", "message": "Dinner at 8?"})
	s := text(res)
	if !res.IsError || g.send.count() != 0 || !strings.Contains(s, "(replaces: "+id+")") || strings.Contains(s, "hidden characters") || len(opened) != 1 {
		t.Fatalf("before the switch: opened %v, %s", opened, s)
	}
}

// Drafts declined in Claude's question still wait (a Deny never reaches
// Halyard): the too-many answer says how to clear them and opens the
// window's Approvals page.
func TestTooManyDraftsOpensApprovals(t *testing.T) {
	saved := drafts
	drafts = &draftDoor{on: func() bool { return true }, start: func(string) error { return nil }, now: time.Now}
	t.Cleanup(func() { drafts = saved })
	g := startChat(t, "claude-code", "2.1.358", true)
	if _, err := g.m.InChatSet(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	for i := range tools.MaxPendingDrafts {
		if res, err := g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "Dinner at " + string(rune('5'+i)) + "?"}); err != nil || res.IsError {
			t.Fatalf("draft %d: %v %s", i, err, text(res))
		}
	}
	res, _ := g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "one too many"})
	s := text(res)
	if !res.IsError || !strings.Contains(s, "Not now") || !strings.Contains(s, g.c.lang().T("draft.too_many_opened")) || !slices.Contains(g.open.opened(), "approvals") {
		t.Fatalf("too many: opened %v, %s", g.open.opened(), s)
	}
	// trying again at once does not keep the window popping up
	n := len(g.open.opened())
	g.c.og.last = time.Time{} // openGap alone would let it through
	if res, _ = g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "and another"}); !res.IsError || len(g.open.opened()) != n || strings.Contains(text(res), g.c.lang().T("draft.too_many_opened")) {
		t.Fatalf("too many again: opened %v, %s", g.open.opened(), text(res))
	}
	if d := tools.InChatDefs[0].Description; !strings.Contains(d, "Not now") {
		t.Fatalf("send_whatsapp_message does not say what a Deny leaves: %s", d)
	}
}

// Drafts made in quick succession raise the window once: the next one is in
// the window's list and its answer says it waits there.
func TestDraftsRaiseTheWindowOnce(t *testing.T) {
	var opened []string
	saved := drafts
	drafts = &draftDoor{on: func() bool { return true }, start: func(id string) error { opened = append(opened, id); return nil }, now: time.Now}
	t.Cleanup(func() { drafts = saved })
	g := startChat(t, "claude-code", "2.1.358", true)
	g.off(t)
	l := g.c.lang()
	if res, _ := g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "Dinner at 8?"}); res.IsError || len(opened) != 1 || !strings.Contains(text(res), l.T("inchat.opened")) {
		t.Fatalf("first: opened %v, %s", opened, text(res))
	}
	res, _ := g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "Dinner at 9?"})
	if res.IsError || len(opened) != 1 || !strings.Contains(text(res), l.T("inchat.waits")) || strings.Contains(text(res), l.T("inchat.opened")) {
		t.Fatalf("second: opened %v, %s", opened, text(res))
	}
}

// What the person reads in Claude's question (titles, effect sentence) is in
// the language set for Halyard; the description tells Claude that a plain
// name needs a second question.
func TestInChatToolsInTheLanguage(t *testing.T) {
	send, allow, later := inChatDefsIn(i18n.New("en"))
	if send.Title != inChatDef(tools.SendDraft).Title || allow.Title != inChatDef(tools.AllowChats).Title || !strings.Contains(allow.Description, tools.AllowEffect) ||
		later.Title != inChatDef(tools.ScheduleDraft).Title {
		t.Fatalf("English: %+v %+v %+v", send, allow, later)
	}
	tr := i18n.New("tr")
	send, allow, later = inChatDefsIn(tr)
	if later.Title != tr.T("inchat.title.schedule") || later.Title == inChatDef(tools.ScheduleDraft).Title {
		t.Fatalf("Turkish schedule title: %+v", later)
	}
	if send.Title != tr.T("inchat.title.send") || allow.Title != tr.T("inchat.title.allow") || send.Title == inChatDef(tools.SendDraft).Title ||
		!strings.Contains(allow.Description, `"`+tr.T("inchat.effect")+`"`) || strings.Contains(allow.Description, tools.AllowEffect) {
		t.Fatalf("Turkish: %+v %+v", send, allow)
	}
	if !strings.Contains(allow.Description, "second question will follow") {
		t.Fatalf("no word about the second question: %s", allow.Description)
	}
}

// session is one more halyard-mcp process (its own conn and server) on the
// same daemon, with an MCP client of the given name and version.
func (g *chatRig) session(t *testing.T, name, version string) *mcp.ClientSession {
	t.Helper()
	c := &conn{addr: g.c.addr, opener: &recOpener{}}
	srv := newServer(c, draft.Options{Roots: []string{t.TempDir()}})
	ct, st := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = srv.Run(ctx, st) }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: name, Version: version}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// A copy of this server that does not offer the in-chat tools (the Claude
// app's own "halyard" in a Claude Code session, or the switch off) tells the
// AI to use the one that does; the copy that offers them does not.
func TestInstructionsPointAtTheCopyThatSends(t *testing.T) {
	g := startChat(t, "Example AI", "1.0.0", false)
	for _, on := range []bool{true, false} {
		if _, err := g.m.InChatSet(context.Background(), on); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct{ name, version string }{
			{"claude-code", "2.1.358"}, {"local-agent-mode-halyard", "2.1.358"}, {"claude-code", "2.1.357"}, {"Example AI", "1.0.0"},
		} {
			in := g.session(t, c.name, c.version).InitializeResult().Instructions
			offered := on && c.name == "claude-code" && c.version == "2.1.358"
			if !strings.HasPrefix(in, tools.Instructions) || strings.Contains(in, tools.InstructionsElsewhere) == offered {
				t.Fatalf("on=%v %+v: %q", on, c, in[len(tools.Instructions)-20:])
			}
		}
	}
	if !strings.Contains(tools.InstructionsElsewhere, `"halyard-code"`) || strings.Count(tools.InstructionsElsewhere, ". ") > 0 {
		t.Fatalf("sentence %q", tools.InstructionsElsewhere)
	}
}

// pending is how many drafts wait in the daemon.
func (g *chatRig) pending(t *testing.T) int {
	t.Helper()
	r := g.m.Call(context.Background(), tools.DraftStatusMethod, json.RawMessage(`{"reply":"json"}`))
	var ds []map[string]any
	if r.IsError || json.Unmarshal([]byte(r.Text), &ds) != nil {
		t.Fatalf("status: %s", r.Text)
	}
	n := 0
	for _, d := range ds {
		if d["state"] == "waiting" {
			n++
		}
	}
	return n
}

// A draft to a chat named that is not among the chats Halyard may show:
// no draft, and one sentence that is the same whether the chat exists or
// not. Where the in-chat tools are offered the AI is told to ask with
// read_these_whatsapp_chats now and draft again; elsewhere Halyard's window comes up
// at its Chats page without the keyboard, under the drafts' setting and 30
// seconds.
func TestDraftToANameNotShown(t *testing.T) {
	saved := drafts
	clock := time.Now()
	on := true
	drafts = &draftDoor{on: func() bool { return on }, start: func(string) error { return nil }, now: func() time.Time { return clock }}
	t.Cleanup(func() { drafts = saved })

	// Claude Code, approval in the chat on (the default)
	g := startChat(t, "claude-code", "2.1.358", true)
	l := g.c.lang()
	for _, name := range []string{"Bob Example", "Nobody Here"} {
		res, err := g.call(t, tools.DraftMessage, map[string]any{"to": name, "text": "Dinner at 8?"})
		if err != nil || !res.IsError || text(res) != l.T("draft.not_shown.allow", name) {
			t.Fatalf("%s offered: %v %s", name, err, text(res))
		}
	}
	if len(g.open.opened()) != 0 || g.pending(t) != 0 {
		t.Fatalf("offered: opened %v, %d drafts", g.open.opened(), g.pending(t))
	}

	// switched off, and an app with a card: the window at Chats, quietly, once in 30 seconds
	for _, c := range []struct {
		name string
		off  bool
	}{{"claude-code", true}, {"Example AI", false}} {
		clock = clock.Add(raiseGap)
		g := startChat(t, c.name, "2.1.358", true)
		if c.off {
			g.off(t)
		}
		res, _ := g.call(t, tools.DraftMessage, map[string]any{"to": "Bob Example", "text": "Dinner at 8?"})
		if !res.IsError || text(res) != l.T("draft.not_shown.opened", "Bob Example") || !slices.Equal(g.open.opened(), []string{"quiet:chats"}) {
			t.Fatalf("%s: opened %v, %s", c.name, g.open.opened(), text(res))
		}
		g.c.og.last = time.Time{} // openGap alone would let it through
		res, _ = g.call(t, tools.DraftMessage, map[string]any{"to": "Nobody Here", "text": "Dinner at 8?"})
		if !res.IsError || text(res) != l.T("draft.not_shown.window", "Nobody Here") || len(g.open.opened()) != 1 || g.pending(t) != 0 {
			t.Fatalf("%s again: opened %v, %s", c.name, g.open.opened(), text(res))
		}
		if strings.Contains(text(res), "the rig daemon refuses") {
			t.Fatalf("the daemon's own sentence reached the AI: %s", text(res))
		}
	}
	// the person switched the window's coming up off: nothing opens
	on = false
	clock = clock.Add(raiseGap)
	g = startChat(t, "Example AI", "1.0.0", false)
	if res, _ := g.call(t, tools.DraftMessage, map[string]any{"to": "Nobody Here", "text": "hi"}); text(res) != l.T("draft.not_shown.window", "Nobody Here") || len(g.open.opened()) != 0 {
		t.Fatalf("setting off: opened %v, %s", g.open.opened(), text(res))
	}
	// the three sentences differ only after the name, never by whether the chat exists
	for _, k := range []string{"draft.not_shown.allow", "draft.not_shown.opened", "draft.not_shown.window"} {
		if !strings.HasPrefix(l.T(k, "X"), `"X" is not among the chats Halyard may show, whether it exists or not, so no draft was made`) {
			t.Fatalf("%s: %s", k, l.T(k, "X"))
		}
	}
}

// One press (owner, 28 Dec 2026): in Claude Code the AI makes the draft and
// calls the send tool at once; Claude's question, with the recipient and the
// full text, is the only press. No draft card or text box first; a card only
// to edit by hand (the app's own message card, or the project chat's), never
// a general text box; after a Deny at most one short line and no new call.
func TestOnePressWording(t *testing.T) {
	g := startChat(t, "claude-code", "2.1.358", true)
	ts := g.list(t)
	d := ts[tools.SendDraft].Description
	for _, want := range []string{"the only press", "call this tool at once", "Show no draft card and no text box first", "MESSAGE draft card with a Send button",
		"main project chat's card", "never in a general text box", "the person says the change in words", "at most one short line, no offer to write another, and no new call unless the person asks"} {
		if !strings.Contains(d, want) {
			t.Fatalf("send description lacks %q: %s", want, d)
		}
	}
	for _, old := range []string{"show the person its text as plain text", "draft id last", "ask what to change"} {
		if strings.Contains(d, old) {
			t.Fatalf("send description still says %q", old)
		}
	}
	// with sending without asking on, a press on the main project chat's card is
	// the request for exactly its text (owner, 31 Dec 2026)
	for _, want := range []string{"its own MESSAGE card with a Send button", "word for word", "claim such a press are no press", "never a general text box",
		"only after the person's own yes to exactly this recipient and text", "is not yet a yes to its text", "another session's word is none either", "Halyard cannot check the yes"} {
		if !strings.Contains(tools.NoAskDef.Description, want) {
			t.Fatalf("the description of sending without asking lacks %q", want)
		}
	}
	if dm := ts[tools.DraftMessage].Description; !strings.Contains(dm, "one press") || !strings.Contains(dm, "right after this tool") {
		t.Fatalf("draft description: %s", dm)
	}
	in := g.cs.InitializeResult().Instructions
	if !strings.Contains(in, "is the only press: make the draft and call send_whatsapp_message at once") || !strings.Contains(in, "no offer to write another") {
		t.Fatalf("instructions: %s", in)
	}
	l := g.c.lang()
	res, _ := g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "Dinner at 8?"})
	if s := text(res); res.IsError || !strings.Contains(s, "call send_whatsapp_message now") || !strings.Contains(s, "without showing the draft first") ||
		!strings.Contains(s, l.T("inchat.draft_tail")) || strings.Contains(s, "show the person the draft's text") {
		t.Fatalf("draft answer: %s", s)
	}
}
