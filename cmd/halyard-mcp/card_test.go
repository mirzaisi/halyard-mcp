package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/card"
	"halyard/internal/draft"
	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// The card's tests drive halyard-mcp's MCP server with an in-memory client
// and the real approval manager behind a real pipe; only WhatsApp is a fake
// that records what it was asked to send. Made-up data only.

const (
	ownJID   = "15550100@s.whatsapp.net"
	aliceJID = "15550101@s.whatsapp.net"
)

type recSender struct {
	mu   sync.Mutex
	sent []approval.SendPayload
}

func (s *recSender) SendApproved(ctx context.Context, p *approval.Approved) (approval.Receipt, error) {
	pl, err := p.TakeSend()
	if err != nil {
		return approval.Receipt{}, fmt.Errorf("%w: %v", approval.ErrNotSent, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, pl)
	return approval.Receipt{MsgID: fmt.Sprintf("3EB0CARD%04d", len(s.sent)), TS: time.Now()}, nil
}

func (s *recSender) count() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.sent) }

// nativeRec is recSender with WhatsApp's own scheduling (approval.NativeSender):
// it records the hand-overs and takings back, or answers with schedErr and
// unschedErr (a *approval.WARefused, an error wrapping approval.ErrOffline,
// or any other error for "not known").
type nativeRec struct {
	*recSender
	nmu                    sync.Mutex
	schedErr, unschedErr   error
	scheduled, unscheduled int
}

func (s *nativeRec) ScheduleApproved(ctx context.Context, p *approval.Approved) error {
	if _, _, err := p.TakeSchedule(); err != nil {
		return fmt.Errorf("%w: %v", approval.ErrNotSent, err)
	}
	s.nmu.Lock()
	defer s.nmu.Unlock()
	if s.schedErr != nil {
		return s.schedErr
	}
	s.scheduled++
	return nil
}

func (s *nativeRec) UnscheduleApproved(ctx context.Context, p *approval.Approved) error {
	if _, err := p.TakeUnschedule(); err != nil {
		return fmt.Errorf("%w: %v", approval.ErrNotSent, err)
	}
	s.nmu.Lock()
	defer s.nmu.Unlock()
	if s.unschedErr != nil {
		return s.unschedErr
	}
	s.unscheduled++
	return nil
}

// answer sets what the next hand-overs and takings back answer.
func (s *nativeRec) answer(sched, unsched error) {
	s.nmu.Lock()
	s.schedErr, s.unschedErr = sched, unsched
	s.nmu.Unlock()
}

func (s *nativeRec) counts() (scheduled, unscheduled int) {
	s.nmu.Lock()
	defer s.nmu.Unlock()
	return s.scheduled, s.unscheduled
}

type cardRig struct {
	addr string
	m    *approval.Manager
	send *recSender
	cs   *mcp.ClientSession
	docs string
	stop func() // stops the daemon side (the pipe)
	// changed gets one value per notifications/tools/list_changed
	changed chan string
	// pick is the file dialog the servers get (a fake; nil: none set)
	pick picker
	// conns are the servers' halyard-mcp sides, in the order connected
	conns []*conn
	// setup is what the made-up daemon says for the setup card's questions
	// (owner.state, policy.get, owner.config); see setRig
	smu   sync.Mutex
	setup rigSetup
	// native, when set, is the sender instead of send: WhatsApp's own
	// scheduling (useNative, later_test.go)
	native atomic.Pointer[nativeRec]
}

func pipeAddr(t *testing.T, name string) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`\\.\pipe\halyard-%s-%d`, name, time.Now().UnixNano())
	}
	sd, err := os.MkdirTemp("", "cd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sd) })
	return filepath.Join(sd, "d.sock")
}

// protos: 2026-07-28 (capabilities in each request's _meta; the SDK's
// default) and 2025-11-25 (capabilities once, in initialize).
var protos = []string{"", "2025-11-25"}

// These tests run as the AI client "Example AI", put in card.Checked here,
// so the card is on for it until a test switches it.
func init() { card.Checked = []string{"Example AI"} }

func startCard(t *testing.T, withUI bool, proto string) *cardRig {
	t.Helper()
	return startCardAs(t, withUI, proto, "Example AI")
}

// startCardAs is startCard for an AI client with the given name.
func startCardAs(t *testing.T, withUI bool, proto, client string) *cardRig {
	t.Helper()
	dir := t.TempDir()
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	db, err := archive.Open(filepath.Join(dir, "store.db"), k, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	g := &cardRig{send: &recSender{}, docs: filepath.Join(dir, "Documents"), changed: make(chan string, 16), setup: readyRig}
	_ = os.MkdirAll(g.docs, 0o700)
	var namesMu sync.Mutex
	names := map[uint64]string{}
	g.m = approval.New(approval.Options{DB: db, Sender: func() approval.Sender {
		if n := g.native.Load(); n != nil {
			return n
		}
		return g.send
	}, Account: func() string { return ownJID },
		Resolve: func(ctx context.Context, to string) (approval.Recipient, error) {
			if to == "me" { // internal/reader: the account's own chat
				return approval.Recipient{JID: ownJID, Name: "Sam", NameSource: "chosen by the contact", ChatType: "person", WrittenBefore: true, Number: "+1 555 0100"}, nil
			}
			if to == "+1 555 0101" || to == "Alice" || to == aliceJID {
				return approval.Recipient{JID: aliceJID, Name: "Alice Example", NameSource: "address book", ChatType: "person", WrittenBefore: true, Number: "+1 555 0101"}, nil
			}
			return approval.Recipient{}, errors.New("no such chat")
		},
		Client: func(ctx context.Context) string {
			namesMu.Lock()
			defer namesMu.Unlock()
			return names[ipc.ConnID(ctx)]
		},
	})
	addr := pipeAddr(t, "card")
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
			if method == tools.MCPClient {
				var in tools.MCPClientIn
				_ = json.Unmarshal(params, &in)
				namesMu.Lock()
				names[ipc.ConnID(ctx)] = in.Name
				namesMu.Unlock()
				return ipc.Response{Text: "{}"}
			}
			if approval.Handles(method) {
				return g.m.Call(ctx, method, params)
			}
			return ipc.Response{IsError: true, Text: "unknown method"}
		})
	}()
	g.addr = addr
	g.cs = g.connect(t, withUI, proto, client)
	return g
}

// connect starts one more halyard-mcp on the same daemon, as an AI app that
// runs the server once per window or feature does.
func (g *cardRig) connect(t *testing.T, withUI bool, proto, client string) *mcp.ClientSession {
	t.Helper()
	c := &conn{addr: g.addr, pick: g.pick}
	g.conns = append(g.conns, c)
	// the test's temporary folder lies in AppData on Windows: not checked for a picked file
	srv := newServer(c, draft.Options{Roots: []string{g.docs}, Unchecked: []string{filepath.Dir(g.docs)}})
	ct, st := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = srv.Run(ctx, st) }()
	caps := &mcp.ClientCapabilities{}
	if withUI {
		caps.AddExtension(card.Extension, map[string]any{"mimeTypes": []string{card.MIME}})
	}
	told := func(context.Context, *mcp.ToolListChangedRequest) {
		select {
		case g.changed <- client:
		default:
		}
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: client, Version: "1"}, &mcp.ClientOptions{Capabilities: caps, ToolListChangedHandler: told}).
		Connect(ctx, ct, &mcp.ClientSessionOptions{ProtocolVersion: proto})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	if proto != "" && cs.InitializeResult().ProtocolVersion != proto {
		t.Fatalf("negotiated %s, want %s", cs.InitializeResult().ProtocolVersion, proto)
	}
	return cs
}

func (g *cardRig) tools(t *testing.T) map[string]*mcp.Tool {
	t.Helper()
	res, err := g.cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]*mcp.Tool{}
	for _, tl := range res.Tools {
		m[tl.Name] = tl
	}
	return m
}

func (g *cardRig) call(t *testing.T, name string, args any) (*mcp.CallToolResult, error) {
	t.Helper()
	return g.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
}

type cardData struct {
	DraftID  string `json:"draft_id"`
	Hash     string `json:"hash"`
	Token    string `json:"token"`
	To       string `json:"to"`
	ToName   string `json:"to_name"`
	ToNumber string `json:"to_number"`
	Text     string `json:"text"`
	Expires  int64  `json:"expires"`
	Off      bool   `json:"off"`
	Own      bool   `json:"own"`
	File     *struct {
		Name    string `json:"name"`
		MIME    string `json:"mime"`
		Size    int64  `json:"size"`
		SHA256  string `json:"sha256"`
		Preview string `json:"preview"`
	} `json:"file"`
	Texts map[string]string `json:"texts"`
}

func metaOf(res *mcp.CallToolResult) (cardData, bool) {
	var d cardData
	v, ok := res.Meta[card.MetaKey]
	if !ok {
		return d, false
	}
	b, _ := json.Marshal(v)
	_ = json.Unmarshal(b, &d)
	return d, true
}

func (g *cardRig) draft(t *testing.T, args map[string]any) (*mcp.CallToolResult, cardData) {
	t.Helper()
	res, err := g.call(t, tools.DraftMessage, args)
	if err != nil || res.IsError {
		t.Fatalf("draft: %v %s", err, text(res))
	}
	d, _ := metaOf(res)
	return res, d
}

func (g *cardRig) press(t *testing.T, tool string, d cardData) map[string]any {
	t.Helper()
	args := map[string]any{"draft_id": d.DraftID, "hash": d.Hash, "token": d.Token}
	if tool == card.ToolSend {
		sha := ""
		if d.File != nil {
			sha = d.File.SHA256
		}
		args["shown"] = map[string]any{"recipient": d.To, "name": d.ToName, "text": d.Text, "file_sha256": sha}
	}
	res, err := g.call(t, tool, args)
	if err != nil {
		t.Fatalf("press: %v", err)
	}
	sc, _ := res.StructuredContent.(map[string]any)
	if sc == nil {
		t.Fatalf("press without an outcome: %s", text(res))
	}
	return sc
}

// A client that does not announce MCP Apps, or any client while the card is
// switched off, never sees the card's tools, cannot call them and gets no
// one-time value; its answer says the draft waits in Halyard's window.
func TestCardNotForOtherClients(t *testing.T) {
	for _, p := range protos {
		t.Run("no extension, proto="+p, func(t *testing.T) { noCard(t, startCard(t, false, p), false) })
		t.Run("card off, proto="+p, func(t *testing.T) {
			g := startCard(t, true, p)
			if _, err := g.m.CardSet(context.Background(), false); err != nil {
				t.Fatal(err)
			}
			noCard(t, g, true)
		})
		// an AI client nobody checked the card in: no card while the person
		// has not chosen; switched on in the window, it gets one
		t.Run("unchecked client, proto="+p, func(t *testing.T) { noCard(t, startCardAs(t, true, p, "Unchecked AI"), true) })
		t.Run("unchecked client switched on, proto="+p, func(t *testing.T) {
			g := startCardAs(t, true, p, "Unchecked AI")
			if _, err := g.m.CardSet(context.Background(), true); err != nil {
				t.Fatal(err)
			}
			if tl := g.tools(t); tl[card.ToolSend] == nil {
				t.Fatal("no card after switching it on")
			}
			if _, d := g.draft(t, map[string]any{"to": "+1 555 0101", "text": "hi"}); d.Token == "" {
				t.Fatal("no card value after switching it on")
			}
		})
	}
}

func noCard(t *testing.T, g *cardRig, off bool) {
	tl := g.tools(t)
	for _, n := range []string{card.ToolSend, card.ToolDismiss, card.ToolState, card.ToolEdit} {
		if tl[n] != nil {
			t.Fatalf("%s is listed", n)
		}
	}
	if len(tl) != 12 || tl[tools.DraftMessage].Meta != nil {
		t.Fatalf("tools: %d, draft meta %v", len(tl), tl[tools.DraftMessage].Meta)
	}
	res, _ := g.draft(t, map[string]any{"to": "+1 555 0101", "text": "hi"})
	// (protocol 2026-07-28: the SDK adds its own serverInfo to _meta)
	if _, ok := res.Meta[card.MetaKey]; ok || res.StructuredContent != nil || strings.Contains(fmt.Sprint(res.Meta), "token") {
		t.Fatalf("a draft result for a client without a card carries %v %v", res.Meta, res.StructuredContent)
	}
	if !strings.Contains(text(res), "Halyard's window") || strings.Contains(text(res), "card") {
		t.Fatalf("draft text: %s", text(res))
	}
	var waiting string
	for _, st := range g.m.Status(context.Background(), nil) {
		waiting = st.ID
	}
	for _, n := range []string{card.ToolSend, card.ToolDismiss, card.ToolEdit} {
		res, err := g.call(t, n, map[string]any{"draft_id": waiting, "hash": "x", "token": "x"})
		if off {
			// an MCP Apps client whose card was shown before the switch: the
			// daemon refuses, so the card can say it is switched off
			if sc, _ := res.StructuredContent.(map[string]any); err != nil || (sc["outcome"] != "card_off" && !(n == card.ToolEdit && sc["outcome"] == "refused")) {
				t.Fatalf("%s while off: %v %v", n, err, res.StructuredContent)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Fatalf("%s: %v", n, err)
		}
	}
	if g.send.count() != 0 {
		t.Fatal("sent")
	}
}

// For an MCP Apps client the card's tools are app-only, the value is only in
// result _meta, one press sends once and a replay is refused.
func TestCardValueOnlyInMetaAndOnePress(t *testing.T) {
	for _, p := range protos {
		t.Run("proto="+p, func(t *testing.T) {
			g := startCard(t, true, p)
			tl := g.tools(t)
			for _, n := range []string{card.ToolSend, card.ToolDismiss, card.ToolState} {
				b, _ := json.Marshal(tl[n].Meta)
				if tl[n] == nil || !strings.Contains(string(b), `"visibility":["app"]`) {
					t.Fatalf("%s: %s", n, b)
				}
			}
			if b, _ := json.Marshal(tl[tools.DraftMessage].Meta); !strings.Contains(string(b), card.URI) {
				t.Fatalf("draft tool meta: %s", b)
			}
			res, d := g.draft(t, map[string]any{"to": "+1 555 0101", "text": "I'll be there at 6."})
			if d.Token == "" || d.Hash == "" || d.To != aliceJID || d.ToName != "Alice Example" || d.Text != "I'll be there at 6." || d.Texts["send"] != "Send" {
				t.Fatalf("card data: %+v", d)
			}
			content, _ := json.Marshal(res.Content)
			if strings.Contains(string(content), d.Token) || res.StructuredContent != nil || strings.Contains(text(res), "I'll be there") || strings.Contains(text(res), "Alice Example") {
				t.Fatalf("the value, text or name reaches the model: %s %v", content, res.StructuredContent)
			}
			if !strings.Contains(text(res), "card shown in this chat") {
				t.Fatalf("draft text: %s", text(res))
			}
			if g.send.count() != 0 {
				t.Fatal("sent before the press")
			}
			// a model that calls the hidden tool with a guessed value
			if sc := g.press(t, card.ToolSend, cardData{DraftID: d.DraftID, Hash: d.Hash, Token: "guessed", To: d.To, ToName: d.ToName, Text: d.Text}); sc["outcome"] != "not_opened" {
				t.Fatalf("guessed value: %v", sc)
			}
			if sc := g.press(t, card.ToolSend, d); sc["outcome"] != "sent" || g.send.count() != 1 || g.send.sent[0].Text != "I'll be there at 6." || g.send.sent[0].Recipient != aliceJID {
				t.Fatalf("press: %v, sent %+v", sc, g.send.sent)
			}
			if sc := g.press(t, card.ToolSend, d); sc["outcome"] != "used" || sc["state"] != "sent" || sc["place"] != "card" || g.send.count() != 1 {
				t.Fatalf("replay: %v", sc)
			}
			res, err := g.call(t, card.ToolState, map[string]any{"draft_id": d.DraftID})
			if sc, _ := res.StructuredContent.(map[string]any); err != nil || sc["state"] != "sent" || sc["place"] != "card" {
				t.Fatalf("state: %v %v", err, res.StructuredContent)
			}
		})
	}
}

// Claude Desktop runs the server more than once and may make the draft through
// one process and send the card's calls to another: both reach the same
// daemon, so the card works, and one press still sends once.
func TestCardThroughASecondServerProcess(t *testing.T) {
	for _, second := range []string{"Example AI", "Example AI, second window"} {
		for _, p := range protos {
			t.Run(second+" proto="+p, func(t *testing.T) {
				g := startCard(t, true, p)
				if _, err := g.m.CardSet(context.Background(), true); err != nil { // the person's switch: on for every AI app
					t.Fatal(err)
				}
				_, d := g.draft(t, map[string]any{"to": "+1 555 0101", "text": "I'll be there at 7"})
				_, e := g.draft(t, map[string]any{"to": "+1 555 0101", "text": "Not this one"})
				first := g.cs
				g.cs = g.connect(t, true, p, second)
				res, err := g.call(t, card.ToolState, map[string]any{"draft_id": d.DraftID})
				if sc, _ := res.StructuredContent.(map[string]any); err != nil || sc["state"] != "waiting" {
					t.Fatalf("state in the second process: %v %v", err, res.StructuredContent)
				}
				if sc := g.press(t, card.ToolDismiss, e); sc["outcome"] != "declined" {
					t.Fatalf("Not now: %v", sc)
				}
				if sc := g.press(t, card.ToolSend, d); sc["outcome"] != "sent" || g.send.count() != 1 {
					t.Fatalf("Send: %v", sc)
				}
				g.cs = first
				if sc := g.press(t, card.ToolSend, d); sc["outcome"] != "used" || g.send.count() != 1 {
					t.Fatalf("Send again in the first process: %v", sc)
				}
			})
		}
	}
}

// The person switches the card in Halyard's window while the AI app is
// connected (the owner's case: the app had listed the tools before the card
// was switched on). halyard-mcp tells the app with
// notifications/tools/list_changed, on both protocols; the app's next list
// has the card's tools and wa_draft_message's link to the card page, or lacks
// them after switching off. It tells once per change, and never an app that
// cannot show the card.
func TestSwitchTellsTheApp(t *testing.T) {
	old := cardPoll
	cardPoll = 20 * time.Millisecond
	t.Cleanup(func() { cardPoll = old })
	quiet := func(t *testing.T, g *cardRig) {
		t.Helper()
		select {
		case c := <-g.changed:
			t.Fatalf("told %s with nothing changed", c)
		case <-time.After(300 * time.Millisecond):
		}
	}
	told := func(t *testing.T, g *cardRig) {
		t.Helper()
		select {
		case <-g.changed:
		case <-time.After(10 * time.Second):
			t.Fatal("the app was not told that the tool list changed")
		}
	}
	set := func(t *testing.T, g *cardRig, on bool) {
		t.Helper()
		if _, err := g.m.CardSet(context.Background(), on); err != nil {
			t.Fatal(err)
		}
	}
	hasCard := func(t *testing.T, g *cardRig) bool {
		t.Helper()
		tl := g.tools(t)
		on := tl[card.ToolSend] != nil
		if (tl[tools.DraftMessage].Meta != nil) != on || (tl[card.ToolDismiss] != nil) != on || (tl[card.ToolState] != nil) != on {
			t.Fatalf("half a card listed: %v", tl[tools.DraftMessage].Meta)
		}
		return on
	}
	for _, p := range protos {
		t.Run("proto="+p, func(t *testing.T) {
			g := startCardAs(t, true, p, "Unchecked AI")
			if hasCard(t, g) {
				t.Fatal("a card before the switch")
			}
			quiet(t, g)
			set(t, g, true)
			told(t, g)
			if !hasCard(t, g) {
				t.Fatal("no card in the list after the switch and the notification")
			}
			if _, d := g.draft(t, map[string]any{"to": "+1 555 0101", "text": "hi"}); d.Token == "" {
				t.Fatal("no card for the draft after the switch")
			}
			quiet(t, g)
			set(t, g, false)
			told(t, g)
			if hasCard(t, g) {
				t.Fatal("the card is still listed after switching it off")
			}
			quiet(t, g)
		})
	}
	t.Run("no extension", func(t *testing.T) {
		g := startCardAs(t, false, "2025-11-25", "Unchecked AI")
		if hasCard(t, g) {
			t.Fatal("card")
		}
		set(t, g, true)
		quiet(t, g)
	})
}

// Not now on a card needs the card's value; the draft text the model saw is
// enough for nothing.
func TestCardNotNow(t *testing.T) {
	g := startCard(t, true, "")
	_, d := g.draft(t, map[string]any{"to": "+1 555 0101", "text": "Can we move the call?"})
	if sc := g.press(t, card.ToolDismiss, cardData{DraftID: d.DraftID, Hash: d.Hash}); sc["outcome"] != "not_opened" {
		t.Fatalf("Not now without the value: %v", sc)
	}
	if sc := g.press(t, card.ToolDismiss, d); sc["outcome"] != "declined" {
		t.Fatalf("Not now: %v", sc)
	}
	if sc := g.press(t, card.ToolSend, d); sc["outcome"] != "declined_before" || sc["state"] != "declined" || sc["place"] != "card" || g.send.count() != 0 {
		t.Fatalf("Send after Not now: %v", sc)
	}
}

// A card shows a picture of a photo of any accepted size, made from the
// frozen bytes (a JPEG of at most draft.PreviewSide pixels), and a WebP's own
// bytes while they are small; every other file shows name, type and size.
// Send works for all of them, and what is sent is the frozen copy: changing
// the file on disk after the draft was made changes nothing.
func TestCardFilePreview(t *testing.T) {
	g := startCard(t, true, "")
	src := image.NewNRGBA(image.Rect(0, 0, 2000, 1500))
	seed := uint32(7)
	for i := range src.Pix {
		seed = seed*1664525 + 1013904223
		src.Pix[i] = byte(seed >> 24)
	}
	var pb bytes.Buffer
	_ = png.Encode(&pb, src)
	photo := pb.Bytes()
	if len(photo) <= card.PreviewMax {
		t.Fatalf("test photo too small: %d", len(photo))
	}
	sum := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
	files := map[string][]byte{
		"large.png":   photo,
		"damaged.png": append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 100)...),
		"small.webp":  []byte("RIFF\x10\x00\x00\x00WEBPVP8 body"),
		"large.webp":  append([]byte("RIFF\x10\x00\x00\x00WEBPVP8 "), make([]byte, card.PreviewMax)...),
		"plan.pdf":    append([]byte("%PDF-1.7\n"), make([]byte, 3<<20)...),
	}
	for name, want := range map[string]string{"large.png": "jpeg", "damaged.png": "", "small.webp": "webp", "large.webp": "", "plan.pdf": ""} {
		data := files[name]
		p := filepath.Join(g.docs, name)
		_ = os.WriteFile(p, data, 0o600)
		_, d := g.draft(t, map[string]any{"to": "+1 555 0101", "text": "the file", "file": p})
		if d.File == nil || d.File.Name != name || d.File.Size != int64(len(data)) || d.File.SHA256 != sum(data) {
			t.Fatalf("%s: %+v", name, d.File)
		}
		switch want {
		case "jpeg":
			b64, ok := strings.CutPrefix(d.File.Preview, "data:image/jpeg;base64,")
			jb, err := base64.StdEncoding.DecodeString(b64)
			im, err2 := jpeg.Decode(bytes.NewReader(jb))
			if !ok || err != nil || err2 != nil || im.Bounds().Dx() != draft.PreviewSide || len(jb) > draft.PreviewBytes {
				t.Fatalf("%s: preview %v %v %v", name, ok, err, err2)
			}
		case "webp":
			if d.File.Preview != "data:image/webp;base64,"+base64.StdEncoding.EncodeToString(data) {
				t.Fatalf("%s: preview %.60q", name, d.File.Preview)
			}
		default:
			if d.File.Preview != "" {
				t.Fatalf("%s: unexpected preview", name)
			}
		}
		// the file on disk changes after the draft: the press still sends
		// the frozen bytes whose SHA-256 the card showed
		_ = os.WriteFile(p, []byte("changed after the draft"), 0o600)
		n := g.send.count()
		if sc := g.press(t, card.ToolSend, d); sc["outcome"] != "sent" || g.send.count() != n+1 {
			t.Fatalf("%s: send: %v", name, sc)
		}
		g.send.mu.Lock()
		got := g.send.sent[n].File
		g.send.mu.Unlock()
		if !bytes.Equal(got, data) {
			t.Fatalf("%s: sent %d bytes, not the frozen %d", name, len(got), len(data))
		}
	}
}

// Halyard's daemon gone: the press is not confirmed, the card may try again,
// and nothing was sent.
func TestCardDaemonGone(t *testing.T) {
	g := startCard(t, true, "")
	_, d := g.draft(t, map[string]any{"to": "+1 555 0101", "text": "Are you there?"})
	g.stop()
	time.Sleep(200 * time.Millisecond)
	if sc := g.press(t, card.ToolSend, d); sc["outcome"] != "no_answer" || g.send.count() != 0 {
		t.Fatalf("daemon gone: %v", sc)
	}
}

// What the window warns about reaches the card in _meta: the recipient's kind, where its name comes from, its number (never an
// id in its place), the revision and the draft it replaces, and whether the
// AI can read the chat. The model's text still carries none of it.
func TestCardDataCarriesTheWindowsWarnings(t *testing.T) {
	g := startCard(t, true, "")
	res, _ := g.draft(t, map[string]any{"to": "+1 555 0101", "text": "Meet at 6"})
	var m map[string]any
	b, _ := json.Marshal(res.Meta[card.MetaKey])
	_ = json.Unmarshal(b, &m)
	for k, want := range map[string]any{"chat_type": "person", "name_source": "address book", "to_number": "+1 555 0101", "revision": float64(1), "replaces": "", "readable": nil, "many_joiners": false} {
		if v, ok := m[k]; !ok || v != want {
			t.Errorf("%s: %v (present %v), want %v", k, v, ok, want)
		}
	}
	id, _ := m["draft_id"].(string)
	res2, _ := g.draft(t, map[string]any{"to": "+1 555 0101", "text": "Meet at 7", "replaces": id})
	b, _ = json.Marshal(res2.Meta[card.MetaKey])
	_ = json.Unmarshal(b, &m)
	if m["revision"] != float64(2) || m["replaces"] != id {
		t.Fatalf("a changed draft: revision %v replaces %v", m["revision"], m["replaces"])
	}
	// many joiners: the card is told, and leaves Send to the window
	res3, _ := g.draft(t, map[string]any{"to": "+1 555 0101", "text": string([]rune{0x0627, 0x200c, 0x062f, 0x200c, 0x0631, 0x200c, 0x0648})})
	b, _ = json.Marshal(res3.Meta[card.MetaKey])
	_ = json.Unmarshal(b, &m)
	if m["many_joiners"] != true {
		t.Fatalf("many joiners not in the card's data: %v", m["many_joiners"])
	}
	for _, r := range []*mcp.CallToolResult{res, res2} {
		if s := text(r); strings.Contains(s, "address book") || strings.Contains(s, "Alice") || strings.Contains(s, "Meet at") {
			t.Fatalf("the model's text: %s", s)
		}
	}
}

// A draft to the account's own chat: the card says "You (your own chat)"
// beside the number (its data carries own), the assistant's text says "your
// own chat (messages to yourself)", and Send on the card sends it once.
// Another chat is not marked.
func TestCardOwnChat(t *testing.T) {
	g := startCard(t, true, "")
	res, d := g.draft(t, map[string]any{"to": "me", "text": "note to self"})
	if !d.Own || d.To != ownJID || d.ToNumber != "+1 555 0100" || d.Token == "" {
		t.Fatalf("card data: %+v", d)
	}
	if !strings.Contains(text(res), "your own chat (messages to yourself)") {
		t.Fatalf("draft text: %s", text(res))
	}
	if sc := g.press(t, card.ToolSend, d); sc["outcome"] != "sent" || g.send.count() != 1 {
		t.Fatalf("Send: %v", sc)
	}
	if _, d := g.draft(t, map[string]any{"to": "Alice", "text": "hi"}); d.Own {
		t.Fatal("another chat is marked as the own chat")
	}
}

// The person changes the text on the card: the edit tool is app-only, its
// answer carries codes only (the new text and value travel in _meta), the old
// revision cannot be sent, a card that showed it is given the new one through
// its state call with its old hash and value, and Send sends the changed text.
func TestCardEdit(t *testing.T) {
	g := startCard(t, true, protos[0])
	if b, _ := json.Marshal(g.tools(t)[card.ToolEdit].Meta); !strings.Contains(string(b), `"visibility":["app"]`) {
		t.Fatalf("edit tool meta: %s", b)
	}
	_, d := g.draft(t, map[string]any{"to": "+1 555 0101", "text": "Dinner at 8?"})
	res, err := g.call(t, card.ToolEdit, map[string]any{"draft_id": d.DraftID, "hash": d.Hash, "token": d.Token, "text": "Dinner at 9?"})
	if err != nil || res.IsError {
		t.Fatalf("edit: %v %s", err, text(res))
	}
	n, ok := metaOf(res)
	sc, _ := json.Marshal(res.StructuredContent)
	content, _ := json.Marshal(res.Content)
	if !ok || n.DraftID == d.DraftID || n.Token == "" || n.Text != "Dinner at 9?" || !strings.Contains(string(sc), `"outcome":"edited"`) ||
		strings.Contains(string(sc), "Dinner") || strings.Contains(string(sc), n.Token) || strings.Contains(string(content), "Dinner") || strings.Contains(string(content), n.Token) {
		t.Fatalf("edit answer: meta %+v sc %s content %s", n, sc, content)
	}
	if sc := g.press(t, card.ToolSend, d); sc["outcome"] != "edited" || g.send.count() != 0 {
		t.Fatalf("press on the old text: %v", sc)
	}
	st, err := g.call(t, card.ToolState, map[string]any{"draft_id": d.DraftID, "hash": d.Hash, "token": d.Token})
	f, ok := metaOf(st)
	if err != nil || !ok || f.DraftID != n.DraftID || f.Text != "Dinner at 9?" || f.Token == "" {
		t.Fatalf("state of the old revision: %v %+v", err, f)
	}
	if sc := g.press(t, card.ToolSend, f); sc["outcome"] != "sent" || g.send.count() != 1 || g.send.sent[0].Text != "Dinner at 9?" {
		t.Fatalf("send: %v %+v", sc, g.send.sent)
	}
}
