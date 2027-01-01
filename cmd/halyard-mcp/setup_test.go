package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/card"
	"halyard/internal/i18n"
	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// The setup card's tests use the card rig (card_test.go): the real approval
// manager behind a real pipe, and a made-up daemon for the connection state,
// the read policy and the config state. No window is started: the window
// opener is a fake that records the pages.

// rigSetup is what the made-up daemon answers to the setup's questions.
type rigSetup struct {
	State   string // owner.state; "" answers it as an unknown method
	Mode    string // policy.get's mode
	Allow   []string
	Paused  bool
	Damaged bool
	Config  string // owner.config's state
	// Starting: the daemon still opens its store (internal/wire/front.go):
	// every call but the phase answers the starting sentence
	Starting bool
}

var readyRig = rigSetup{State: tools.StateConnected, Mode: "allowlist", Allow: []string{aliceJID}, Config: tools.ConfigOK}

func (g *cardRig) setRig(s rigSetup) { g.smu.Lock(); g.setup = s; g.smu.Unlock() }

func (g *cardRig) answerSetup(method string) (ipc.Response, bool) {
	g.smu.Lock()
	s := g.setup
	g.smu.Unlock()
	if s.Starting {
		if method == tools.DaemonPhase {
			return ipc.Response{Text: `{"phase":"starting","doing":"opening_store"}`}, true
		}
		return ipc.Response{IsError: true, Text: "Halyard is starting (test)"}, true
	}
	switch method {
	case tools.Status: // the reader's text, shortened
		return ipc.Response{Text: "State: " + s.State}, true
	case tools.OwnerState:
		if s.State == "" {
			return ipc.Response{IsError: true, Text: "unknown method"}, true
		}
		return ipc.Response{Text: s.State}, true
	case tools.OwnerConfig:
		return ipc.Response{Text: `{"state":"` + s.Config + `","path":"C:\\made-up\\config.json"}`}, true
	case tools.PolicyGet:
		b, _ := json.Marshal(map[string]any{"rules": map[string]any{"mode": s.Mode, "allow": s.Allow, "deny": []string{}}, "paused": s.Paused, "damaged": s.Damaged, "version": 3})
		return ipc.Response{Text: string(b)}, true
	}
	return ipc.Response{}, false
}

// recOpener is the window opener's fake.
type recOpener struct {
	mu    sync.Mutex
	pages []string
	err   error
}

func (o *recOpener) Open(page string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.err != nil {
		return o.err
	}
	o.pages = append(o.pages, page)
	return nil
}

// OpenQuiet records a start without the foreground as "quiet:" and the page.
func (o *recOpener) OpenQuiet(page string) error { return o.Open("quiet:" + page) }

func (o *recOpener) opened() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.pages...)
}

type setupMeta struct {
	Ready bool              `json:"ready"`
	Step  int               `json:"step"`
	Why   string            `json:"why"`
	Texts map[string]string `json:"texts"`
}

func setupOf(t *testing.T, res *mcp.CallToolResult) (setupMeta, bool) {
	t.Helper()
	v, ok := res.Meta[card.SetupMetaKey]
	if !ok {
		return setupMeta{}, false
	}
	var m setupMeta
	b, _ := json.Marshal(v)
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m, true
}

func textOf(res *mcp.CallToolResult) string { return resultText(res) }

func structured(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	m := map[string]any{}
	b, _ := json.Marshal(res.StructuredContent)
	_ = json.Unmarshal(b, &m)
	return m
}

func (g *cardRig) status(t *testing.T) *mcp.CallToolResult {
	t.Helper()
	res, err := g.call(t, tools.Status, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// Every state the daemon can be in gives the step and reason the card shows,
// and the window page the button opens; only codes reach the card, never a
// chat id or number from the readable list.
func TestSetupSteps(t *testing.T) {
	l := i18n.New("en")
	cases := []struct {
		name  string
		rig   rigSetup
		step  int
		why   string
		page  string
		ready bool
	}{
		{"ready", readyRig, 0, "", "start", true},
		{"reconnecting is linked", rigSetup{State: tools.StateReconnecting, Mode: "allowlist", Allow: []string{aliceJID}, Config: "ok"}, 0, "", "start", true},
		{"every chat but some", rigSetup{State: tools.StateConnected, Mode: "all_except_deny", Config: "missing"}, 0, "", "start", true},
		{"starting", rigSetup{State: tools.StateStarting}, 2, "starting", "start", false},
		{"never linked", rigSetup{State: tools.StateNeedsPairing}, 2, "not_linked", "link", false},
		{"pairing", rigSetup{State: tools.StatePairing}, 2, "not_linked", "link", false},
		{"unlinked", rigSetup{State: tools.StateLoggedOut}, 2, "logged_out", "link", false},
		{"locked", rigSetup{State: tools.StateLocked}, 2, "blocked", "start", false},
		{"banned", rigSetup{State: tools.StateBanned}, 2, "blocked", "start", false},
		{"daemon starting", rigSetup{Starting: true}, 1, "daemon_starting", "start", false},
		{"store error", rigSetup{State: tools.StateStoreError}, 1, "problem", "start", false},
		{"unknown state", rigSetup{}, 1, "problem", "start", false},
		{"no chat allowed", rigSetup{State: tools.StateConnected, Mode: "allowlist", Config: "ok"}, 3, "no_chats", "chats", false},
		{"list damaged", rigSetup{State: tools.StateConnected, Mode: "allowlist", Allow: []string{aliceJID}, Damaged: true, Config: "ok"}, 3, "list_broken", "chats", false},
		{"paused", rigSetup{State: tools.StateConnected, Mode: "allowlist", Allow: []string{aliceJID}, Paused: true, Config: "ok"}, 3, "paused", "settings", false},
		{"config broken", rigSetup{State: tools.StateConnected, Mode: "allowlist", Allow: []string{aliceJID}, Config: "broken"}, 3, "config_broken", "start", false},
	}
	g := startCard(t, true, "")
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g.setRig(c.rig)
			st := g.conns[0].setup(context.Background())
			if st.Ready != c.ready || st.Step != c.step || st.Why != c.why || st.Page != c.page {
				t.Fatalf("setup = %+v, want step %d why %q page %q ready %v", st, c.step, c.why, c.page, c.ready)
			}
			if _, ok := card.WindowURL(st.Page); !ok {
				t.Fatalf("page %q is not a window page", st.Page)
			}
			res := g.status(t)
			m, ok := setupOf(t, res)
			if !ok || m.Ready != c.ready || m.Step != c.step || m.Why != c.why || m.Texts["step1"] == "" {
				t.Fatalf("wa_status's card data: %+v (present %v)", m, ok)
			}
			b, _ := json.Marshal(res)
			if strings.Contains(string(b), "1555") || strings.Contains(string(b), "whatsapp.net") || strings.Contains(string(b), "made-up") {
				t.Fatalf("a chat id, number or path reached the result: %s", b)
			}
			told := strings.Contains(textOf(res), l.T("mcp.setup_card"))
			if told == c.ready {
				t.Fatalf("model told about the card: %v, ready %v: %q", told, c.ready, textOf(res))
			}
			if res.IsError {
				t.Fatalf("wa_status with the card is an error: %q", textOf(res))
			}
		})
	}
	// Halyard not running: step 1, and the status is still an answer for a chat with the card
	g.stop()
	time.Sleep(200 * time.Millisecond)
	res := g.status(t)
	if m, ok := setupOf(t, res); !ok || m.Step != 1 || m.Why != "not_running" || res.IsError {
		t.Fatalf("not running: %+v %v %q", m, ok, textOf(res))
	}
	if !strings.Contains(textOf(res), l.T("mcp.no_daemon")) {
		t.Fatalf("not running: the model is not told: %q", textOf(res))
	}
}

// wa_status links the setup card only for a client that shows cards, while
// the card is on and Halyard is not ready; the card's tools are app-only and
// exist only for such a client. A client without MCP Apps sees wa_status as
// before, and a call to the card's tools is refused as an unknown tool.
func TestSetupCardListing(t *testing.T) {
	linked := func(tl map[string]*mcp.Tool) bool {
		ui, _ := tl[tools.Status].Meta["ui"].(map[string]any)
		return ui["resourceUri"] == card.SetupURI && tl[tools.Status].Meta["ui/resourceUri"] == card.SetupURI
	}
	g := startCard(t, true, "")
	g.setRig(rigSetup{State: tools.StateNeedsPairing})
	tl := g.tools(t)
	if !linked(tl) {
		t.Fatalf("not ready: wa_status is not linked to the setup card: %v", tl[tools.Status].Meta)
	}
	for _, n := range []string{card.ToolSetupState, card.ToolSetupOpen} {
		ui, _ := tl[n].Meta["ui"].(map[string]any)
		vis, _ := ui["visibility"].([]any)
		if tl[n] == nil || len(vis) != 1 || vis[0] != "app" {
			t.Fatalf("%s is not app-only: %v", n, tl[n])
		}
	}
	g.setRig(readyRig)
	tl = g.tools(t)
	if linked(tl) || tl[tools.Status].Meta != nil {
		t.Fatalf("ready: wa_status still links the setup card: %v", tl[tools.Status].Meta)
	}
	if tl[card.ToolSend] == nil || tl[tools.DraftMessage].Meta == nil {
		t.Fatal("ready: the Send card went with the setup card")
	}
	if res := g.status(t); textOf(res) == "" {
		t.Fatal("ready: no status")
	} else if m, ok := setupOf(t, res); !ok || !m.Ready {
		// a host that kept the old link shows the compact Ready line
		t.Fatalf("ready: %+v %v", m, ok)
	}
	// switched off: no setup card at all
	if _, err := g.m.CardSet(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	g.setRig(rigSetup{State: tools.StateNeedsPairing})
	tl = g.tools(t)
	if linked(tl) || tl[card.ToolSetupState] != nil || tl[card.ToolSetupOpen] != nil {
		t.Fatal("switched off: the setup card is listed")
	}
	if _, ok := setupOf(t, g.status(t)); ok {
		t.Fatal("switched off: wa_status carries the card's data")
	}
	res, err := g.call(t, card.ToolSetupOpen, map[string]any{})
	if err != nil || structured(t, res)["outcome"] != "card_off" {
		t.Fatalf("switched off: open: %v %v", res, err)
	}
	if res, err := g.call(t, card.ToolSetupState, map[string]any{}); err != nil || structured(t, res)["off"] != true {
		t.Fatalf("switched off: state: %v %v", res, err)
	}

	for _, p := range protos {
		o := startCard(t, false, p)
		o.setRig(rigSetup{State: tools.StateNeedsPairing})
		tl := o.tools(t)
		if tl[tools.Status].Meta != nil || tl[card.ToolSetupState] != nil || tl[card.ToolSetupOpen] != nil {
			t.Fatalf("proto %q: a client without MCP Apps sees the setup card", p)
		}
		if _, ok := setupOf(t, o.status(t)); ok {
			t.Fatalf("proto %q: card data for a client without MCP Apps", p)
		}
		for _, n := range []string{card.ToolSetupState, card.ToolSetupOpen} {
			if _, err := o.call(t, n, map[string]any{}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
				t.Fatalf("proto %q: %s for a client without MCP Apps: %v", p, n, err)
			}
		}
	}
}

// The button opens Halyard's window at the page for the missing step, once
// per press (a quick second press starts nothing more), and works while
// Halyard is not running (the window starts it). A window that cannot be
// started is said so. It changes nothing in Halyard.
func TestSetupOpen(t *testing.T) {
	g := startCard(t, true, "")
	o := &recOpener{}
	g.conns[0].opener = o
	press := func() map[string]any {
		t.Helper()
		res, err := g.call(t, card.ToolSetupOpen, map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		return structured(t, res)
	}
	for i, c := range []struct {
		rig  rigSetup
		page string
	}{
		{rigSetup{State: tools.StateNeedsPairing}, "link"},
		{rigSetup{State: tools.StateConnected, Mode: "allowlist", Config: "ok"}, "chats"},
		{rigSetup{State: tools.StateConnected, Mode: "allowlist", Allow: []string{aliceJID}, Paused: true, Config: "ok"}, "settings"},
	} {
		g.setRig(c.rig)
		g.conns[0].og.last = time.Time{} // a press after the gap
		if sc := press(); sc["outcome"] != "opened" {
			t.Fatalf("%s: %v", c.page, sc)
		}
		if got := o.opened(); len(got) != i+1 || got[i] != c.page {
			t.Fatalf("opened %v, want %s last", got, c.page)
		}
	}
	if sc := press(); sc["outcome"] != "opened" || len(o.opened()) != 3 {
		t.Fatalf("a quick second press started another window: %v %v", sc, o.opened())
	}
	o.err = errors.New("no window program")
	g.conns[0].og.last = time.Time{}
	if sc := press(); sc["outcome"] != "failed" {
		t.Fatalf("a window that cannot start: %v", sc)
	}
	o.err = nil
	g.stop()
	time.Sleep(200 * time.Millisecond)
	if sc := press(); sc["outcome"] != "opened" || o.opened()[len(o.opened())-1] != "start" {
		t.Fatalf("not running: %v %v", sc, o.opened())
	}
	if got := g.send.count(); got != 0 {
		t.Fatalf("sent %d", got)
	}
}

// The card follows by itself: its state tool gives the step now, from either
// halyard-mcp process of the AI app.
func TestSetupStateFromEitherProcess(t *testing.T) {
	g := startCard(t, true, "")
	second := g.connect(t, true, "", "Example AI")
	g.setRig(rigSetup{State: tools.StateLoggedOut})
	for i, cs := range []*mcp.ClientSession{g.cs, second} {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: card.ToolSetupState, Arguments: map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		if sc := structured(t, res); sc["step"] != float64(2) || sc["why"] != "logged_out" || sc["ready"] != false {
			t.Fatalf("process %d: %v", i, sc)
		}
	}
	g.setRig(readyRig)
	res, _ := second.CallTool(context.Background(), &mcp.CallToolParams{Name: card.ToolSetupState, Arguments: map[string]any{}})
	if sc := structured(t, res); sc["ready"] != true {
		t.Fatalf("ready: %v", sc)
	}
}

// A tool that cannot work because a step is missing tells the AI to call
// wa_status (one sentence), in a chat that shows cards only; a ready Halyard
// and a chat without cards get the answer as before.
func TestSetupHint(t *testing.T) {
	l := i18n.New("en")
	hint := l.T("mcp.setup_hint")
	g := startCard(t, true, "")
	g.setRig(rigSetup{State: tools.StateNeedsPairing})
	res, err := g.call(t, tools.ListChats, map[string]any{})
	if err != nil || !strings.Contains(textOf(res), hint) {
		t.Fatalf("not linked: %q %v", textOf(res), err)
	}
	if strings.Count(textOf(res), hint) != 1 {
		t.Fatalf("hint more than once: %q", textOf(res))
	}
	g.setRig(readyRig)
	if res, _ := g.call(t, tools.ListChats, map[string]any{}); strings.Contains(textOf(res), hint) {
		t.Fatalf("ready: %q", textOf(res))
	}
	// a draft refused for a reason that is not setup: no hint
	if res, _ := g.call(t, tools.DraftMessage, map[string]any{"to": "nobody at all", "text": "hi"}); !res.IsError || strings.Contains(textOf(res), hint) {
		t.Fatalf("ready, unknown chat: %q", textOf(res))
	}
	g.stop()
	time.Sleep(200 * time.Millisecond)
	res, _ = g.call(t, tools.Read, map[string]any{"chat": "Alice"})
	if !strings.Contains(textOf(res), l.T("mcp.no_daemon")) || !strings.Contains(textOf(res), hint) {
		t.Fatalf("not running: %q", textOf(res))
	}
	res, _ = g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "hi"})
	if !strings.Contains(textOf(res), hint) {
		t.Fatalf("not running, draft: %q", textOf(res))
	}

	o := startCard(t, false, "")
	o.setRig(rigSetup{State: tools.StateNeedsPairing})
	if res, _ := o.call(t, tools.ListChats, map[string]any{}); strings.Contains(textOf(res), hint) {
		t.Fatalf("a chat without cards got the hint: %q", textOf(res))
	}
}

// Once Halyard turns ready, an app that can show cards is told the tool list
// changed: its next list has no setup card for wa_status. It is told once.
func TestSetupReadyTellsTheApp(t *testing.T) {
	old := cardPoll
	cardPoll = 20 * time.Millisecond
	t.Cleanup(func() { cardPoll = old })
	g := startCard(t, true, "")
	g.setRig(rigSetup{State: tools.StateNeedsPairing})
	if g.tools(t)[tools.Status].Meta == nil {
		t.Fatal("not ready: no setup card")
	}
	select {
	case c := <-g.changed:
		t.Fatalf("told %s with nothing changed", c)
	case <-time.After(300 * time.Millisecond):
	}
	g.setRig(readyRig)
	select {
	case <-g.changed:
	case <-time.After(10 * time.Second):
		t.Fatal("not told that Halyard is ready")
	}
	if g.tools(t)[tools.Status].Meta != nil {
		t.Fatal("ready: wa_status still links the setup card")
	}
	select {
	case c := <-g.changed:
		t.Fatalf("told %s twice", c)
	case <-time.After(300 * time.Millisecond):
	}
}

// While the daemon does not answer, the card switch is what it said last:
// a person who switched the card on for a client still gets the setup card
// that says Halyard is not running.
func TestCardSwitchRememberedWhileDaemonGone(t *testing.T) {
	g := startCardAs(t, true, "", "Unchecked AI")
	if _, err := g.m.CardSet(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if !g.conns[0].cardOn(context.Background()) {
		t.Fatal("switched on: off")
	}
	g.stop()
	time.Sleep(200 * time.Millisecond)
	if !g.conns[0].cardOn(context.Background()) {
		t.Fatal("daemon gone: the switch was forgotten")
	}
	if m, ok := setupOf(t, g.status(t)); !ok || m.Why != "not_running" {
		t.Fatalf("daemon gone: %+v %v", m, ok)
	}
	// never asked: the client's default
	c := &conn{addr: pipeAddr(t, "none"), client: "Unchecked AI"}
	if c.cardOn(context.Background()) {
		t.Fatal("never asked, unchecked client: on")
	}
	c.client = "Example AI"
	if !c.cardOn(context.Background()) {
		t.Fatal("never asked, checked client: off")
	}
}
