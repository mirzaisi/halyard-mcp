package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/card"
	"halyard/internal/i18n"
	"halyard/internal/ipc"
	"halyard/internal/policy"
	"halyard/internal/tools"
)

// The chooser's tests: halyard-mcp's MCP server with an in-memory client,
// the real approval manager with a real read policy store behind a real
// pipe, and made-up chats, some with hostile names. Nothing connects to
// WhatsApp.

const (
	bobJID   = "15550102@s.whatsapp.net"
	zoeJID   = "15550103@s.whatsapp.net"
	groupJID = "120363000000000009@g.us"
)

// seeded are the made-up chats; their names, numbers and ids must never
// reach the model.
var seeded = []approval.CardChat{
	{JID: aliceJID, Kind: "direct", Name: "Alice Example", NameSource: "contacts", Number: "+15550101", LastAt: 1_800_000_000_000},
	{JID: bobJID, Kind: "direct", Name: "Bob \u202eelpmaxE", NameSource: "contacts", Number: "+15550102", LastAt: 1_799_999_000_000},
	{JID: zoeJID, Kind: "direct", Name: "[Allow] Zoë", NameSource: "self", Number: "+15550103", LastAt: 1_799_998_000_000},
	{JID: groupJID, Kind: "group", Name: "Quiet Harbour Club", NameSource: "group", LastAt: 1_799_997_000_000},
}

// leaks are the strings no model-visible part of an answer may hold.
func leaks() []string {
	out := []string{"Alice Example", "elpmaxE", "Zoë", "Quiet Harbour", "5550101", "5550102", "5550103", "120363000000000009"}
	return out
}

// startChooser is the card rig with a read policy store and the made-up
// chats; Alice is readable.
func startChooser(t *testing.T, withUI bool, client string) *cardRig {
	t.Helper()
	dir := t.TempDir()
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	db, err := archive.Open(filepath.Join(dir, "store.db"), k, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ps := approval.NewPolicyStore(db)
	g := &cardRig{send: &recSender{}, docs: filepath.Join(dir, "Documents"), changed: make(chan string, 16), setup: readyRig}
	var namesMu sync.Mutex
	names := map[uint64]string{}
	en := i18n.New("en")
	g.m = approval.New(approval.Options{DB: db, Sender: func() approval.Sender { return g.send }, Account: func() string { return ownJID }, Policy: ps,
		Resolve: func(ctx context.Context, to string) (approval.Recipient, error) {
			if to == "Alice" {
				return approval.Recipient{JID: aliceJID, Name: "Alice Example", NameSource: "address book", ChatType: "person", WrittenBefore: true, Number: "+1 555 0101"}, nil
			}
			// as internal/reader: one answer whether the chat exists or not
			return approval.Recipient{}, &policy.NotShown{Name: to, Msg: en.T("chats.no_match_q", to)}
		},
		Client: func(ctx context.Context) string {
			namesMu.Lock()
			defer namesMu.Unlock()
			return names[ipc.ConnID(ctx)]
		},
		Chats: func(ctx context.Context) ([]approval.CardChat, error) {
			st := ps.State(ctx)
			out := slices.Clone(seeded)
			for i := range out {
				out[i].Readable = slices.Contains(st.Rules.Allow, out[i].JID)
			}
			return out, nil
		},
	})
	addr := pipeAddr(t, "chooser")
	l, err := ipc.Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	dctx, dstop := context.WithCancel(context.Background())
	g.stop = dstop
	t.Cleanup(dstop)
	go func() {
		_ = ipc.Serve(dctx, l, func(ctx context.Context, method string, params json.RawMessage) ipc.Response {
			if r, ok := g.answerSetup(method); ok {
				return r
			}
			switch {
			case method == tools.MCPClient:
				var in tools.MCPClientIn
				_ = json.Unmarshal(params, &in)
				namesMu.Lock()
				names[ipc.ConnID(ctx)] = in.Name
				namesMu.Unlock()
				return ipc.Response{Text: "{}"}
			case method == tools.Read || method == tools.ChatContext:
				// the reader's answer for a chat that is not readable, existing or not
				var in struct {
					Chat string `json:"chat"`
				}
				_ = json.Unmarshal(params, &in)
				return ipc.Response{IsError: true, Text: en.T("chats.no_match_q", in.Chat)}
			case approval.Handles(method):
				return g.m.Call(ctx, method, params)
			}
			return ipc.Response{IsError: true, Text: "unknown method"}
		})
	}()
	g.addr = addr
	// Alice is readable: the first list is a widening, pressed in the window
	res, err := g.m.PolicySet(context.Background(), policy.Rules{Mode: policy.ModeAllowlist, Allow: []string{aliceJID}})
	if err != nil || res.Pending == nil {
		t.Fatalf("first list: %+v %v", res, err)
	}
	if out, err := g.m.Approve(context.Background(), approval.Press{ID: res.Pending.ID, Hash: res.Pending.Hash, Token: res.Pending.Token, Place: approval.PlaceWindow}); err != nil || out.State != "done" {
		t.Fatalf("first list press: %+v %v", out, err)
	}
	g.cs = g.connect(t, withUI, "", client)
	return g
}

// modelSees is what a host gives the model of a result: its text and its
// structuredContent (never _meta).
func modelSees(res *mcp.CallToolResult) string {
	b, _ := json.Marshal(res.StructuredContent)
	return resultText(res) + "\n" + string(b)
}

// noLeak fails when the model-visible part of res holds a seeded name,
// number or id, or one of extra (a value, a hash).
func noLeak(t *testing.T, what string, res *mcp.CallToolResult, extra ...string) {
	t.Helper()
	seen := modelSees(res)
	for _, s := range append(leaks(), extra...) {
		if s != "" && strings.Contains(seen, s) {
			t.Errorf("%s: the model sees %q: %s", what, s, seen)
		}
	}
}

// chatsMeta is the chooser's list as halyard_chats_list's _meta carries it.
type chatsMeta struct {
	Token string              `json:"token"`
	Hash  string              `json:"hash"`
	Rows  []approval.CardChat `json:"rows"`
	Max   int                 `json:"max"`
}

func listOf(t *testing.T, res *mcp.CallToolResult) chatsMeta {
	t.Helper()
	var m chatsMeta
	b, _ := json.Marshal(res.Meta[card.ChatsMetaKey])
	if json.Unmarshal(b, &m) != nil || m.Token == "" || m.Hash == "" {
		t.Fatalf("no list in _meta: %s", modelSees(res))
	}
	return m
}

func shownOf(m chatsMeta, jids ...string) []map[string]string {
	var out []map[string]string
	for _, r := range m.Rows {
		if slices.Contains(jids, r.JID) {
			out = append(out, map[string]string{"jid": r.JID, "name": r.Name, "number": r.Number})
		}
	}
	return out
}

// A client without MCP Apps, or with the card switched off, is not offered
// wa_choose_chats or the chooser's tools, and a call is refused as an
// unknown tool (the app-only ones: answered "card_off" by the daemon while
// the card is off, as for the Send card).
func TestChooserNotForOtherClients(t *testing.T) {
	g := startChooser(t, false, "Example AI")
	tl := g.tools(t)
	for _, n := range []string{tools.ChooseChats, card.ToolChatsList, card.ToolChatsAllow} {
		if tl[n] != nil {
			t.Errorf("%s is listed for a client without MCP Apps", n)
		}
		if res, err := g.call(t, n, map[string]any{}); err == nil && !res.IsError {
			t.Errorf("%s answered a client without MCP Apps: %s", n, modelSees(res))
		} else if err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Errorf("%s: %v", n, err)
		}
	}
	// Claude Code shows no cards: not offered there either
	if tl := startChooser(t, true, tools.InChatClient).tools(t); tl[tools.ChooseChats] != nil || tl[card.ToolChatsList] != nil {
		t.Error("the chooser is offered to Claude Code")
	}
	g = startChooser(t, true, "Example AI")
	if tl := g.tools(t); tl[tools.ChooseChats] == nil || tl[card.ToolChatsList] == nil || tl[card.ToolChatsAllow] == nil {
		t.Fatal("the chooser is not offered where the card is on")
	} else {
		if u, _ := tl[tools.ChooseChats].Meta["ui/resourceUri"].(string); u != card.SetupURI {
			t.Errorf("wa_choose_chats links %q, want the setup card", u)
		}
		for _, n := range []string{card.ToolChatsList, card.ToolChatsAllow} {
			ui, _ := tl[n].Meta["ui"].(map[string]any)
			if v, _ := json.Marshal(ui["visibility"]); string(v) != `["app"]` {
				t.Errorf("%s is not app-only: %s", n, v)
			}
		}
	}
	list := listOf(t, mustCall(t, g, card.ToolChatsList, map[string]any{}))
	if _, err := g.m.CardSet(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if tl := g.tools(t); tl[tools.ChooseChats] != nil || tl[card.ToolChatsList] != nil {
		t.Error("the chooser is listed while the card is off")
	}
	if _, err := g.call(t, tools.ChooseChats, map[string]any{}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Errorf("wa_choose_chats while the card is off: %v", err)
	}
	for _, c := range []struct {
		tool string
		args map[string]any
	}{{card.ToolChatsList, map[string]any{}}, {card.ToolChatsAllow, map[string]any{"token": list.Token, "hash": list.Hash, "chosen": shownOf(list, bobJID)}}} {
		res, err := g.call(t, c.tool, c.args)
		if err != nil || !res.IsError || structured(t, res)["outcome"] != "card_off" {
			t.Errorf("%s while the card is off: %v %s", c.tool, err, modelSees(res))
		}
	}
	if strings.Contains(policyText(t, g), bobJID) {
		t.Fatal("a chat became readable while the card was off")
	}
}

func mustCall(t *testing.T, g *cardRig, name string, args any) *mcp.CallToolResult {
	t.Helper()
	res, err := g.call(t, name, args)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func policyText(t *testing.T, g *cardRig) string {
	t.Helper()
	v, err := g.m.PolicyGet(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return policy.Encode(v.Rules)
}

// The whole way, as the card goes it: wa_choose_chats (the AI's name only in
// the card's search box), the list, a press on the chosen chats; the model
// sees no name, number, id, value or hash in any text or structuredContent,
// only the number allowed. A replayed press is refused.
func TestChooserModelSeesOnlyTheNumber(t *testing.T) {
	g := startChooser(t, true, "Example AI")
	res := mustCall(t, g, tools.ChooseChats, map[string]any{"suggest": "Bob"})
	if res.IsError || resultText(res) != i18n.New("en").T("mcp.choose_chats") {
		t.Fatalf("wa_choose_chats: %s", modelSees(res))
	}
	noLeak(t, "wa_choose_chats", res)
	sm, _ := res.Meta[card.SetupMetaKey].(map[string]any)
	if sm["face"] != "chats" || sm["suggest"] != "Bob" || sm["chats_texts"] == nil {
		t.Fatalf("the card's data: %v", sm)
	}
	// the same answer whatever the AI names
	if other := mustCall(t, g, tools.ChooseChats, map[string]any{"suggest": "Nobody Known"}); resultText(other) != resultText(res) {
		t.Fatal("wa_choose_chats answers differently for another name")
	}

	lr := mustCall(t, g, card.ToolChatsList, map[string]any{"query": ""})
	list := listOf(t, lr)
	noLeak(t, "halyard_chats_list", lr, list.Token, list.Hash)
	if len(list.Rows) != len(seeded) || !list.Rows[0].Readable || list.Rows[1].Readable || list.Max != approval.MaxCardChatsPick {
		t.Fatalf("rows: %+v", list.Rows)
	}

	press := map[string]any{"token": list.Token, "hash": list.Hash, "chosen": shownOf(list, bobJID, groupJID)}
	ar := mustCall(t, g, card.ToolChatsAllow, press)
	noLeak(t, "halyard_chats_allow", ar, list.Token, list.Hash)
	if sc := structured(t, ar); ar.IsError || sc["outcome"] != "allowed" || sc["count"] != float64(2) || resultText(ar) != "allowed" {
		t.Fatalf("press: %s", modelSees(ar))
	}
	if p := policyText(t, g); !strings.Contains(p, bobJID) || !strings.Contains(p, groupJID) || strings.Contains(p, zoeJID) {
		t.Fatalf("list after the press: %s", p)
	}
	// once only
	again := mustCall(t, g, card.ToolChatsAllow, press)
	if sc := structured(t, again); !again.IsError || sc["outcome"] != "gone" {
		t.Fatalf("replayed press: %s", modelSees(again))
	}
	noLeak(t, "replayed press", again, list.Token, list.Hash)
	// an altered list: refused with a code only
	l2 := listOf(t, mustCall(t, g, card.ToolChatsList, map[string]any{}))
	alt := shownOf(l2, zoeJID)
	alt[0]["name"] = "Someone Else"
	bad := mustCall(t, g, card.ToolChatsAllow, map[string]any{"token": l2.Token, "hash": l2.Hash, "chosen": alt})
	if sc := structured(t, bad); !bad.IsError || sc["outcome"] != "stale" {
		t.Fatalf("altered press: %s", modelSees(bad))
	}
	noLeak(t, "altered press", bad, l2.Token, l2.Hash)
	if strings.Contains(policyText(t, g), zoeJID) {
		t.Fatal("an altered press allowed a chat")
	}
}

// A named chat that is not readable: wa_draft_message shows the chooser on
// the Send card, with the AI's name only as its suggestion, and wa_read and
// wa_chat_context point the AI at wa_choose_chats. The answers are the same
// whether the chat exists or not, and carry no name but the AI's own.
func TestChooserForAChatNotReadable(t *testing.T) {
	g := startChooser(t, true, "Example AI")
	en := i18n.New("en")
	var texts []string
	for _, to := range []string{"Bob Example", "Nobody Known"} {
		res := mustCall(t, g, tools.DraftMessage, map[string]any{"to": to, "text": "hi"})
		if res.IsError || resultText(res) != en.T("draft.not_shown.card", to) {
			t.Fatalf("%s: %s", to, modelSees(res))
		}
		noLeak(t, "not shown", res)
		cm, _ := res.Meta[card.MetaKey].(map[string]any)
		ch, _ := cm["chats"].(map[string]any)
		if ch["suggest"] != to || cm["token"] != nil || cm["draft_id"] != nil {
			t.Fatalf("the Send card's data: %v", cm)
		}
		texts = append(texts, strings.ReplaceAll(resultText(res), to, "X"))
	}
	if texts[0] != texts[1] {
		t.Fatalf("the answers differ: %q / %q", texts[0], texts[1])
	}
	for _, tool := range []string{tools.Read, tools.ChatContext} {
		res := mustCall(t, g, tool, map[string]any{"chat": "Nobody Known"})
		if !strings.Contains(resultText(res), en.T("mcp.choose_chats_hint")) {
			t.Errorf("%s: no pointer to wa_choose_chats: %s", tool, resultText(res))
		}
		noLeak(t, tool, res)
	}
	// without a card: the old answers, no pointer to a tool it does not have
	g = startChooser(t, false, "Example AI")
	res := mustCall(t, g, tools.Read, map[string]any{"chat": "Nobody Known"})
	if strings.Contains(resultText(res), tools.ChooseChats) {
		t.Errorf("a client without cards is pointed at wa_choose_chats: %s", resultText(res))
	}
	res = mustCall(t, g, tools.DraftMessage, map[string]any{"to": "Nobody Known", "text": "hi"})
	if strings.Contains(resultText(res), tools.ChooseChats) || res.Meta[card.MetaKey] != nil {
		t.Errorf("a client without cards gets the chooser: %s", resultText(res))
	}
}

// The chooser's Open Halyard opens the window's Chats page, whatever the
// setup's state; the setup card's own button still follows the state.
func TestChooserOpensTheChatsPage(t *testing.T) {
	g := startChooser(t, true, "Example AI")
	o := &recOpener{}
	for _, c := range g.conns {
		c.opener = o
	}
	if sc := structured(t, mustCall(t, g, card.ToolSetupOpen, map[string]any{"chats": true})); sc["outcome"] != "opened" {
		t.Fatalf("open: %v", sc)
	}
	if got := o.opened(); !slices.Equal(got, []string{"chats"}) {
		t.Fatalf("opened %v, want the Chats page", got)
	}
}

// Step 3 of the setup card offers the chooser: wa_status's card data carries
// the chooser's texts in Halyard's language, and still no chat.
func TestChooserOnTheSetupCard(t *testing.T) {
	g := startChooser(t, true, "Example AI")
	g.setRig(rigSetup{State: tools.StateConnected, Mode: "allowlist", Config: tools.ConfigOK})
	res := mustCall(t, g, tools.Status, map[string]any{})
	sm, _ := res.Meta[card.SetupMetaKey].(map[string]any)
	ct, _ := sm["chats_texts"].(map[string]any)
	if sm["why"] != "no_chats" || ct["choose"] != "Choose chats" || ct["allow"] != "Allow" {
		t.Fatalf("the setup card's data: %v", sm)
	}
	noLeak(t, "wa_status", res)
	b, _ := json.Marshal(sm)
	for _, s := range leaks() {
		if strings.Contains(string(b), s) {
			t.Errorf("the setup card's data holds %q", s)
		}
	}
}

// While setup is not done (here: the phone not linked), a chat that is not
// readable points the AI at wa_status, the setup card, not at the chooser.
func TestChooserHintWaitsForSetup(t *testing.T) {
	g := startChooser(t, true, "Example AI")
	g.setRig(rigSetup{State: tools.StateNeedsPairing, Mode: "allowlist", Config: tools.ConfigOK})
	en := i18n.New("en")
	res := mustCall(t, g, tools.Read, map[string]any{"chat": "Nobody Known"})
	if txt := resultText(res); !strings.Contains(txt, en.T("mcp.setup_hint")) || strings.Contains(txt, tools.ChooseChats) {
		t.Fatalf("not linked: %s", txt)
	}
}
