package approval

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/i18n"
	"halyard/internal/ipc"
	"halyard/internal/tools"
)

const (
	own    = "15550100@s.whatsapp.net"
	alice  = "15550101@s.whatsapp.net"
	bob    = "15550102@s.whatsapp.net"
	groupA = "120363000000000001@g.us"
	// testClient is the AI client of every rig's pipe connection; card_test.go
	// puts it in card.Checked, so the card is on for it until switched
	testClient = "Example AI"
)

// fakeSender records what it was asked to send.
type fakeSender struct {
	mu    sync.Mutex
	sent  []SendPayload
	err   error
	calls atomic.Int32
	block chan struct{}
}

func (f *fakeSender) SendApproved(ctx context.Context, p *Approved) (Receipt, error) {
	f.calls.Add(1)
	if f.block != nil {
		<-f.block
	}
	pl, err := p.TakeSend()
	if err != nil {
		return Receipt{}, fmt.Errorf("%w: %v", ErrNotSent, err)
	}
	if f.err != nil {
		return Receipt{}, f.err
	}
	f.mu.Lock()
	f.sent = append(f.sent, pl)
	n := len(f.sent)
	f.mu.Unlock()
	return Receipt{MsgID: fmt.Sprintf("3EB0TEST%04d", n), TS: time.Unix(1_800_000_000, 0)}, nil
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type rig struct {
	t      *testing.T
	db     *archive.DB
	path   string
	key    []byte
	clk    *clock
	send   *fakeSender
	m      *Manager
	conn   bool
	execed []Kind
	// read policy (policystore_test.go): nil ps means no policy store
	ps      *PolicyStore
	legacy  *config.ReadPolicy
	account string // "" means own
	link    string // the link state (tools.State*); "" counts as connected
	// onList: chats on the readable list (nil: OnList not wired)
	listMu sync.Mutex
	onList map[string]bool
	// members per group (tags_test.go); membersErr fails every lookup
	members    map[string][]Member
	membersErr error
	// nat: a sender that can also hand messages to WhatsApp's own
	// scheduling (native_test.go); nil: the plain fake sender
	nat *nativeFake
}

func newRig(t *testing.T) *rig {
	t.Helper()
	g := &rig{t: t, clk: &clock{t: time.Unix(1_800_000_000, 0)}, send: &fakeSender{}, conn: true}
	g.key = make([]byte, 32)
	_, _ = rand.Read(g.key)
	g.path = filepath.Join(t.TempDir(), "store.db")
	g.open()
	g.m = g.manager()
	t.Cleanup(func() { g.db.Close() })
	return g
}

func (g *rig) open() {
	db, err := archive.Open(g.path, g.key, true)
	if err != nil {
		g.t.Fatal(err)
	}
	g.db = db
}

func (g *rig) setOnList(jid string, on bool) {
	g.listMu.Lock()
	defer g.listMu.Unlock()
	if g.onList == nil {
		g.onList = map[string]bool{}
	}
	g.onList[jid] = on
}

func (g *rig) manager() *Manager {
	o := Options{DB: g.db, Now: g.clk.now,
		Sender: func() Sender {
			if !g.conn {
				return nil
			}
			if g.nat != nil {
				return g.nat
			}
			return g.send
		},
		Account: func() string {
			if g.account != "" {
				return g.account
			}
			return own
		},
		Link:   func() string { return g.link },
		Client: func(context.Context) string { return testClient },
		Resolve: func(ctx context.Context, to string) (Recipient, error) {
			switch to {
			case alice, "+1 555 0101", "Alice":
				return Recipient{JID: alice, Name: "Alice Example", NameSource: "address book", ChatType: "person", WrittenBefore: true}, nil
			case bob:
				return Recipient{JID: bob, Name: "Bob Example", NameSource: "address book", ChatType: "person"}, nil
			case groupA:
				return Recipient{JID: groupA, Name: "Test Group", NameSource: "group subject", ChatType: "group", WrittenBefore: true}, nil
			}
			return Recipient{}, errors.New("no such chat")
		},
		OnList: func(ctx context.Context, jid string) (bool, error) {
			g.listMu.Lock()
			defer g.listMu.Unlock()
			return g.onList[jid], nil
		},
		Members: func(ctx context.Context, group string) ([]Member, error) {
			g.listMu.Lock()
			defer g.listMu.Unlock()
			if g.membersErr != nil {
				return nil, g.membersErr
			}
			ms, ok := g.members[group]
			if !ok {
				return nil, errors.New("not a member of this group")
			}
			return append([]Member(nil), ms...), nil
		},
		Policy: g.ps,
		Legacy: func() *config.ReadPolicy { return g.legacy },
		Exec: map[Kind]func(context.Context, *Approved) error{
			KindResume: func(ctx context.Context, p *Approved) error {
				g.execed = append(g.execed, KindResume)
				_, err := p.take(KindResume)
				return err
			},
			KindDisconnect: func(ctx context.Context, p *Approved) error {
				g.execed = append(g.execed, KindDisconnect)
				_, err := p.TakeDisconnect()
				return err
			},
		},
	}
	return New(o)
}

// restart simulates a daemon restart on the same store.
func (g *rig) restart() {
	g.db.Close()
	g.open()
	if g.ps != nil {
		g.ps = NewPolicyStore(g.db)
	}
	g.m = g.manager()
	if err := g.m.Recover(context.Background()); err != nil {
		g.t.Fatal(err)
	}
}

func (g *rig) draft(to, text string) *View {
	g.t.Helper()
	v, err := g.m.CreateDraft(context.Background(), DraftIn{To: to, Text: text})
	if err != nil {
		g.t.Fatal(err)
	}
	return v
}

// open opens an action as a view at place and returns the press it would
// make: the exact id, the hash it was shown and its one-time value.
func (g *rig) openAt(id, place string) Press {
	g.t.Helper()
	v, err := g.m.Open(context.Background(), id, place)
	if err != nil {
		g.t.Fatalf("open %s: %v", id, err)
	}
	if v.Token == "" || v.Hash == "" {
		g.t.Fatalf("open gave no hash or value: %+v", v)
	}
	p := Press{ID: id, Hash: v.Hash, Token: v.Token, Place: place}
	if place == PlaceCard && v.Kind == KindSend { // a card sends back what it showed
		p.Shown = &Shown{Recipient: v.Recipient, Name: v.Name, Text: v.Text, FileSHA256: v.FileSHA256, MentionAll: v.MentionAll}
		for _, mv := range v.Mentions {
			p.Shown.Mentions = append(p.Shown.Mentions, mv.JID)
		}
	}
	return p
}

// press opens an action in the window and returns its press.
func (g *rig) press(id string) Press { g.t.Helper(); return g.openAt(id, PlaceWindow) }

// approve opens and presses at once (the person pressed Send in the window).
func (g *rig) approve(id string) (*Outcome, error) {
	g.t.Helper()
	return g.m.Approve(ctx(), g.press(id))
}

// owner presses an owner action exactly as its request opened it.
func ownerPress(v *View) Press {
	return Press{ID: v.ID, Hash: v.Hash, Token: v.Token, Place: PlaceWindow}
}

// action returns the pending action behind a view.
func (g *rig) action(id string) *Action {
	g.t.Helper()
	g.m.mu.Lock()
	defer g.m.mu.Unlock()
	p := g.m.pending[id]
	if p == nil {
		g.t.Fatalf("no pending %s", id)
	}
	a := *p.act
	a.Fields = append([]string{}, p.act.Fields...)
	return &a
}

func (g *rig) auditKinds() []string {
	rows, err := g.db.Read.Query(`SELECT kind FROM audit ORDER BY id`)
	if err != nil {
		g.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		_ = rows.Scan(&k)
		out = append(out, k)
	}
	return out
}

func (g *rig) auditText() string {
	rows, err := g.db.Read.Query(`SELECT kind || ' ' || COALESCE(detail, '') FROM audit ORDER BY id`)
	if err != nil {
		g.t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		b.WriteString(s + "\n")
	}
	return b.String()
}

func (g *rig) sentCount() int {
	g.send.mu.Lock()
	defer g.send.mu.Unlock()
	return len(g.send.sent)
}

func ctx() context.Context { return context.Background() }

func contains(s []string, x string) bool {
	for _, v := range s {
		if v == x {
			return true
		}
	}
	return false
}

func expectNotSent(t *testing.T, g *rig, what string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: accepted", what)
	}
	if g.send.calls.Load() != 0 {
		t.Fatalf("%s: the sender was called", what)
	}
}

// ---------- the happy path ----------

// Rule: one press on Send in a view that opened the draft sends it once,
// and the press is audited with its place.
func TestPressSendsOnce(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "Dinner at 8?")
	if v.Recipient != alice || v.Sender != own || v.Name != "Alice Example" || v.NameSource != "address book" || v.FirstSend {
		t.Fatalf("view: %+v", v)
	}
	if v.Token != "" {
		t.Fatal("the draft answer (what halyard-mcp gets) carries a one-time value")
	}
	if g.send.calls.Load() != 0 {
		t.Fatal("a draft was sent before the press")
	}
	out, err := g.m.Approve(ctx(), g.openAt(v.ID, PlaceCard))
	if err != nil || out.State != "sent" {
		t.Fatalf("approve: %+v %v", out, err)
	}
	if g.sentCount() != 1 || g.send.sent[0].Text != "Dinner at 8?" || g.send.sent[0].Recipient != alice || g.send.sent[0].Sender != own {
		t.Fatalf("sent: %+v", g.send.sent)
	}
	want := []string{AuditCreated, AuditAccepted, AuditSent}
	if got := g.auditKinds(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("audit %v, want %v", got, want)
	}
	if !strings.Contains(g.auditText(), `"place":"card"`) {
		t.Fatalf("the place of the press is not audited:\n%s", g.auditText())
	}
	var n int
	_ = g.db.Read.QueryRow(`SELECT COUNT(*) FROM messages WHERE chat_jid = ? AND from_me = 1 AND body = ?`, alice, "Dinner at 8?").Scan(&n)
	if n != 1 {
		t.Fatal("the sent message is not in the archive")
	}
	if st := g.m.Status(ctx(), []string{v.ID}); len(st) != 1 || st[0].State != "sent" {
		t.Fatalf("status: %+v", st)
	}
}

func TestPressSendsFrozenFile(t *testing.T) {
	g := newRig(t)
	pdf := []byte("%PDF-1.7 test report")
	v, err := g.m.CreateDraft(ctx(), DraftIn{To: groupA, Text: "the report", FileName: "report.pdf", FilePath: `C:\Users\Example\Documents\report.pdf`, File: pdf})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pdf)
	if v.FileSHA256 != hex.EncodeToString(sum[:]) || v.FileSize != int64(len(pdf)) || v.FileMIME != "application/pdf" {
		t.Fatalf("view: %+v", v)
	}
	pdf[0] = 'X' // the caller's buffer changing later changes nothing
	out, err := g.approve(v.ID)
	if err != nil || out.State != "sent" {
		t.Fatalf("%+v %v", out, err)
	}
	if s := g.send.sent[0]; !bytes.Equal(s.File, []byte("%PDF-1.7 test report")) || s.FileName != "report.pdf" {
		t.Fatalf("sent file: %q %q", s.FileName, s.File)
	}
}

// ---------- a press must name the exact draft ----------

// Rule: a press needs the draft id, its hash and a one-time value from
// opening it; anything else sends nothing.
func TestPressNeedsHashAndValue(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "exact")
	other := g.draft(bob, "other")
	good := g.press(v.ID)
	fromOther := g.press(other.ID)
	cases := map[string]Press{
		"no value":                {ID: v.ID, Hash: good.Hash, Place: PlaceWindow},
		"no hash":                 {ID: v.ID, Token: good.Token, Place: PlaceWindow},
		"made-up value":           {ID: v.ID, Hash: good.Hash, Token: strings.Repeat("A", 43), Place: PlaceWindow},
		"wrong hash":              {ID: v.ID, Hash: strings.Repeat("0", 64), Token: good.Token, Place: PlaceWindow},
		"other draft's hash":      {ID: v.ID, Hash: fromOther.Hash, Token: good.Token, Place: PlaceWindow},
		"other draft's value":     {ID: v.ID, Hash: good.Hash, Token: fromOther.Token, Place: PlaceWindow},
		"no place":                {ID: v.ID, Hash: good.Hash, Token: good.Token},
		"made-up place":           {ID: v.ID, Hash: good.Hash, Token: good.Token, Place: "ai"},
		"value of draft, no id":   {Hash: good.Hash, Token: good.Token, Place: PlaceWindow},
		"hash in capitals":        {ID: v.ID, Hash: strings.ToUpper(good.Hash), Token: good.Token, Place: PlaceWindow},
		"value with a space":      {ID: v.ID, Hash: good.Hash, Token: good.Token + " ", Place: PlaceWindow},
		"the draft's id as value": {ID: v.ID, Hash: good.Hash, Token: v.ID, Place: PlaceWindow},
	}
	for name, p := range cases {
		_, err := g.m.Approve(ctx(), p)
		expectNotSent(t, g, name, err)
		g.m.mu.Lock() // each case alone: not the drop after MaxBadPresses
		if pd := g.m.pending[v.ID]; pd != nil {
			pd.bad = 0
		}
		g.m.mu.Unlock()
	}
	if strings.Contains(g.auditText(), good.Token) || strings.Contains(g.auditText(), fromOther.Token) {
		t.Fatal("a one-time value was written to the audit table")
	}
	if out, err := g.m.Approve(ctx(), good); err != nil || out.State != "sent" || g.send.sent[0].Recipient != alice {
		t.Fatalf("%+v %v", out, err)
	}
}

// Rule: a press works once, also after a restart.
func TestPressWorksOnce(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "once")
	p := g.press(v.ID)
	if out, err := g.m.Approve(ctx(), p); err != nil || out.State != "sent" {
		t.Fatal(out, err)
	}
	if _, err := g.m.Approve(ctx(), p); !errors.Is(err, ErrUsed) {
		t.Fatalf("second press: %v", err)
	}
	if _, err := g.m.Open(ctx(), v.ID, PlaceWindow); !errors.Is(err, ErrUsed) {
		t.Fatalf("open after the press: %v", err)
	}
	g.restart()
	if _, err := g.m.Approve(ctx(), p); !errors.Is(err, ErrNoAction) {
		t.Fatalf("press after restart: %v", err)
	}
	if g.sentCount() != 1 {
		t.Fatalf("sent %d times", g.sentCount())
	}
}

// Rule: of many presses at once only one sends.
func TestConcurrentPresses(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "race")
	p := g.press(v.ID)
	var wg sync.WaitGroup
	var ok atomic.Int32
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if out, err := g.m.Approve(ctx(), p); err == nil && out.State == "sent" {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 || g.sentCount() != 1 || g.send.calls.Load() != 1 {
		t.Fatalf("%d presses succeeded, %d sends", ok.Load(), g.sentCount())
	}
}

// Two views (the window and the chat card) open the same draft: each gets
// its own value, both press at once, it is sent once, and the other view is
// told in plain words.
func TestTwoViewsPressAtOnce(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "two views")
	win, card := g.openAt(v.ID, PlaceWindow), g.openAt(v.ID, PlaceCard)
	if win.Token == card.Token || win.Hash != card.Hash {
		t.Fatal("two views got the same value, or different hashes for one draft")
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, p := range []Press{win, card} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = g.m.Approve(ctx(), p)
		}()
	}
	wg.Wait()
	if g.sentCount() != 1 {
		t.Fatalf("sent %d times", g.sentCount())
	}
	if (errs[0] == nil) == (errs[1] == nil) || !(errors.Is(errs[0], ErrUsed) || errors.Is(errs[1], ErrUsed)) {
		t.Fatalf("outcomes: %v %v", errs[0], errs[1])
	}
}

// Rule: "Not now" in one view ends the draft; Send in the other then says so.
func TestDeclinedInOneViewRefusedInTheOther(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "declined elsewhere")
	card := g.openAt(v.ID, PlaceCard)
	_ = g.press(v.ID)
	if err := g.m.Decline(ctx(), v.ID); err != nil {
		t.Fatal(err)
	}
	_, err := g.m.Approve(ctx(), card)
	expectNotSent(t, g, "press after decline", err)
	if !errors.Is(err, ErrDeclined) || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("not said in plain words: %v", err)
	}
}

// Rule: a draft lives 24 hours (on the wall clock and on the real clock), a
// press after that is refused and says why.
func TestDraftLivesADay(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "tomorrow")
	if got := time.Unix(v.Expires, 0).Sub(g.clk.now()); got != DraftLifetime {
		t.Fatalf("lifetime %v, want %v", got, DraftLifetime)
	}
	p := g.press(v.ID)
	g.clk.add(23 * time.Hour)
	w := g.draft("Alice", "late but in time")
	if out, err := g.approve(w.ID); err != nil || out.State != "sent" {
		t.Fatalf("after 23 hours: %+v %v", out, err)
	}
	g.clk.add(time.Hour + time.Second)
	_, err := g.m.Approve(ctx(), p)
	if !errors.Is(err, ErrExpired) || g.sentCount() != 1 {
		t.Fatalf("after 24 hours: %v (sent %d)", err, g.sentCount())
	}
	if !contains(g.auditKinds(), AuditExpired) {
		t.Fatal("expiry not audited")
	}
	// the real clock: setting the computer clock back does not help
	real := &clock{t: time.Unix(1_900_000_000, 0)}
	g.m.o.Real = real.now
	x := g.draft("Alice", "clock")
	px := g.press(x.ID)
	g.clk.add(-48 * time.Hour)
	real.add(DraftLifetime + time.Second)
	if _, err := g.m.Approve(ctx(), px); !errors.Is(err, ErrExpired) {
		t.Fatalf("clock set back: %v", err)
	}
}

// Rule: a changed draft is a new revision with a new id, hash and value; the
// old one ends, and a press on it says it was replaced.
func TestChangedDraftIsANewRevision(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "first version")
	old := g.press(v.ID)
	card := g.openAt(v.ID, PlaceCard)
	n, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "second version", Replaces: v.ID})
	if err != nil {
		t.Fatal(err)
	}
	if n.ID == v.ID || n.Hash == v.Hash || n.Revision != 2 || n.Replaces != v.ID || n.Token != "" {
		t.Fatalf("revision: %+v", n)
	}
	for _, p := range []Press{old, card} {
		_, err := g.m.Approve(ctx(), p)
		expectNotSent(t, g, "press on the replaced draft", err)
		if !errors.Is(err, ErrReplaced) {
			t.Fatalf("not said in plain words: %v", err)
		}
	}
	// the old view's value does not serve the new revision
	if _, err := g.m.Approve(ctx(), Press{ID: n.ID, Hash: n.Hash, Token: old.Token, Place: PlaceWindow}); !errors.Is(err, ErrNotOpened) {
		t.Fatalf("old value on the new revision: %v", err)
	}
	// a revision of a revision; replacing one that is not waiting is refused
	third, err := g.m.CreateDraft(ctx(), DraftIn{To: bob, Text: "third version", Replaces: n.ID})
	if err != nil || third.Revision != 3 || third.Recipient != bob {
		t.Fatalf("third: %+v %v", third, err)
	}
	if _, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "x", Replaces: v.ID}); !errors.Is(err, ErrNoReplaced) {
		t.Fatalf("replacing an ended draft: %v", err)
	}
	if out, err := g.approve(third.ID); err != nil || out.State != "sent" || g.send.sent[0].Text != "third version" {
		t.Fatalf("%+v %v", out, err)
	}
	if st := g.m.Status(ctx(), []string{v.ID}); st[0].State != "replaced" || !strings.Contains(st[0].Detail, n.ID) {
		t.Fatalf("status of the replaced draft: %+v", st)
	}
	// replacing takes the old draft's slot: it works while all slots are full
	for i := 0; i < MaxPending; i++ {
		g.draft("Alice", fmt.Sprint("full ", i))
	}
	last := g.m.List(ctx())[0]
	if _, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "changed", Replaces: last.ID}); err != nil {
		t.Fatalf("replacing with all slots full: %v", err)
	}
}

// Rule: Send checks again at the press. A chat taken off the readable list
// after the draft was made is refused in plain words, also when the press
// comes from a second view. A chat that was never on the list (a number
// the AI was given) is not affected, and pausing reading changes nothing.
func TestChatTakenOffTheListIsRefused(t *testing.T) {
	g := newRig(t)
	g.setOnList(alice, true)
	v := g.draft("Alice", "to a readable chat")
	win, card := g.press(v.ID), g.openAt(v.ID, PlaceCard)
	g.setOnList(alice, false)
	_, err := g.m.Approve(ctx(), card)
	expectNotSent(t, g, "press after the chat left the list", err)
	if !errors.Is(err, ErrChatRemoved) || !strings.Contains(err.Error(), "taken off the readable list") {
		t.Fatalf("not said in plain words: %v", err)
	}
	if _, err := g.m.Approve(ctx(), win); !errors.Is(err, ErrChatRemoved) {
		t.Fatalf("second view: %v", err)
	}
	if g.sentCount() != 0 || !contains(g.auditKinds(), AuditDropped) {
		t.Fatalf("sent %d, audit %v", g.sentCount(), g.auditKinds())
	}
	// never on the list: sendable
	w := g.draft(bob, "to a number")
	if out, err := g.approve(w.ID); err != nil || out.State != "sent" {
		t.Fatalf("never-listed chat: %+v %v", out, err)
	}
	// back on the list before the press: sendable
	g.setOnList(alice, true)
	x := g.draft("Alice", "again")
	px := g.press(x.ID)
	g.setOnList(alice, false)
	g.setOnList(alice, true)
	if out, err := g.m.Approve(ctx(), px); err != nil || out.State != "sent" {
		t.Fatalf("chat back on the list: %+v %v", out, err)
	}
}

func TestTooManyBadPressesDropTheDraft(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "x")
	p := g.press(v.ID)
	for i := 0; i < MaxBadPresses; i++ {
		_, _ = g.m.Approve(ctx(), Press{ID: v.ID, Hash: p.Hash, Token: fmt.Sprint("guess", i), Place: PlaceWindow})
	}
	if _, err := g.m.Approve(ctx(), p); !errors.Is(err, ErrDropped) {
		t.Fatalf("draft survived %d bad presses: %v", MaxBadPresses, err)
	}
}

// At most MaxViews values are kept per draft; the oldest view must open again.
func TestOldestViewValueIsDropped(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "many views")
	first := g.press(v.ID)
	for i := 0; i < MaxViews; i++ {
		g.press(v.ID)
	}
	if _, err := g.m.Approve(ctx(), first); !errors.Is(err, ErrNotOpened) {
		t.Fatalf("the oldest value still works: %v", err)
	}
	if out, err := g.approve(v.ID); err != nil || out.State != "sent" {
		t.Fatalf("%+v %v", out, err)
	}
}

// ---------- the Approved type ----------

func TestApprovedCannotBeForged(t *testing.T) {
	if _, err := (&Approved{}).TakeSend(); !errors.Is(err, ErrNotApproved) {
		t.Fatal("hand-made Approved accepted")
	}
	var nilA *Approved
	if _, err := nilA.TakeSend(); !errors.Is(err, ErrNotApproved) {
		t.Fatal("nil Approved accepted")
	}
	a, _ := NewAction(KindSend, time.Now(), own, alice, "hi", "", "", "", "", "", "0")
	ok, err := newApproved(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ok.TakeDisconnect(); !errors.Is(err, ErrNotApproved) {
		t.Fatal("a send approval allowed a disconnect")
	}
	if _, err := ok.TakeSend(); err != nil {
		t.Fatal(err)
	}
	if _, err := ok.TakeSend(); !errors.Is(err, ErrNotApproved) {
		t.Fatal("an approval was used twice")
	}
	// a file that is not the hashed one
	f, _ := NewAction(KindSend, time.Now(), own, alice, "", "a.txt", "text/plain", "3", hex.EncodeToString(func() []byte { s := sha256.Sum256([]byte("abc")); return s[:] }()), "", "0")
	if _, err := newApproved(f, []byte("abd")); err == nil {
		t.Fatal("approval made for different file bytes")
	}
	if _, err := newApproved(a, []byte("extra")); err == nil {
		t.Fatal("approval made with a file that is not in the draft")
	}
}

// ---------- canonical encoding ----------

func TestEncodingSeparatesKindsAndFields(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	a := &Action{Kind: KindDisconnect, ID: "id1", Expires: now, Fields: []string{own}}
	b := &Action{Kind: KindResume, ID: "id1", Expires: now, Fields: []string{own, ""}}
	ha, _ := a.Hash()
	hb, _ := b.Hash()
	if ha == hb {
		t.Fatal("two kinds share a hash")
	}
	// length prefixes: moving a byte between fields changes the encoding
	x := &Action{Kind: KindSend, ID: "id", Expires: now, Fields: []string{own, alice, "ab", "c", "", "", "", "", "0"}}
	y := &Action{Kind: KindSend, ID: "id", Expires: now, Fields: []string{own, alice, "a", "bc", "", "", "", "", "0"}}
	ex, _ := x.Encode()
	ey, _ := y.Encode()
	if bytes.Equal(ex, ey) {
		t.Fatal("field boundary ambiguity")
	}
	if _, err := (&Action{Kind: "halyard.other.v1", ID: "x", Expires: now}).Encode(); err == nil {
		t.Fatal("unknown kind encoded")
	}
	if _, err := (&Action{Kind: KindSend, ID: "x", Expires: now, Fields: []string{own}}).Encode(); err == nil {
		t.Fatal("wrong field count encoded")
	}
	for k := range fieldNames {
		if !strings.HasPrefix(string(k), "halyard.") || !strings.HasSuffix(string(k), ".v1") {
			t.Errorf("kind label %q", k)
		}
	}
}

// ---------- crash, restart, outcomes ----------

func TestRestartDropsPending(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "pending")
	p := g.press(v.ID)
	g.restart() // crash before sending
	if _, err := g.m.Approve(ctx(), p); !errors.Is(err, ErrNoAction) {
		t.Fatalf("pending draft survived a restart: %v", err)
	}
	if !contains(g.auditKinds(), AuditDropped) || g.send.calls.Load() != 0 {
		t.Fatalf("audit %v", g.auditKinds())
	}
	if st := g.m.Status(ctx(), []string{v.ID}); st[0].State != "dropped" {
		t.Fatalf("status %+v", st)
	}
}

func TestCrashDuringSendIsUnknown(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "in flight")
	g.send.block = make(chan struct{})
	done := make(chan struct{})
	p := g.press(v.ID)
	go func() {
		_, _ = g.m.Approve(ctx(), p)
		close(done)
	}()
	for g.send.calls.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	// the daemon dies here: "accepted" is on disk, no outcome yet. A new
	// daemon on the same store must record "unknown" and never resend.
	if k := g.auditKinds(); k[len(k)-1] != AuditAccepted {
		t.Fatalf("audit before the crash: %v", k)
	}
	second := &rig{t: t, path: g.path, key: g.key, clk: g.clk, send: &fakeSender{}, conn: true}
	second.open()
	second.m = second.manager()
	if err := second.m.Recover(ctx()); err != nil {
		t.Fatal(err)
	}
	if st := second.m.Status(ctx(), []string{v.ID}); st[0].State != "unknown" {
		t.Fatalf("status after crash: %+v", st)
	}
	if second.send.calls.Load() != 0 {
		t.Fatal("retried after a crash")
	}
	close(g.send.block)
	<-done
	second.db.Close()
}

func TestSendErrors(t *testing.T) {
	for name, c := range map[string]struct {
		err   error
		conn  bool
		state string
	}{
		"not connected":       {nil, false, "not_sent"},
		"refused before send": {fmt.Errorf("%w: upload failed", ErrNotSent), true, "not_sent"},
		"error after start":   {errors.New("websocket closed"), true, "unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t)
			g.conn, g.send.err = c.conn, c.err
			v := g.draft("Alice", "x")
			p := g.press(v.ID)
			out, err := g.m.Approve(ctx(), p)
			if err != nil || out.State != c.state {
				t.Fatalf("%+v %v", out, err)
			}
			// never retried, and the press is used up
			if _, err := g.m.Approve(ctx(), p); !errors.Is(err, ErrUsed) {
				t.Fatal(err)
			}
			if n := g.send.calls.Load(); n > 1 {
				t.Fatalf("sender called %d times", n)
			}
		})
	}
}

// ---------- flooding ----------

func TestDraftFlooding(t *testing.T) {
	g := newRig(t)
	var ids []string
	for i := 0; i < MaxPending; i++ {
		ids = append(ids, g.draft("Alice", fmt.Sprint("draft ", i)).ID)
	}
	if _, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "one too many"}); !errors.Is(err, ErrTooManyPending) {
		t.Fatalf("4th draft: %v", err)
	}
	for _, id := range ids {
		if err := g.m.Decline(ctx(), id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "after declines"}); !errors.Is(err, ErrPaused) {
		t.Fatalf("after %d declines: %v", DeclinesBeforePause, err)
	}
	g.clk.add(DeclinePause + time.Second)
	g.draft("Alice", "after the pause")
	if !contains(g.auditKinds(), AuditPaused) {
		t.Fatal("pause not audited")
	}
}

func TestDraftInputRefusals(t *testing.T) {
	g := newRig(t)
	for name, in := range map[string]DraftIn{
		"unknown recipient": {To: "Nobody", Text: "x"},
		"empty":             {To: "Alice"},
		"invalid utf8":      {To: "Alice", Text: "\xff"},
		"too long":          {To: "Alice", Text: strings.Repeat("a", MaxTextBytes+1)},
		"private key text":  {To: "Alice", Text: "-----BEGIN PRIVATE KEY-----\nMII"},
		"bad file":          {To: "Alice", FileName: "x.exe", File: []byte("MZ")},
		// a file whose content is not what its name says never becomes a draft,
		// so no view (the window or a card) has a type mismatch to show
		"type mismatch": {To: "Alice", FileName: "photo.png", File: []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")},
	} {
		if _, err := g.m.CreateDraft(ctx(), in); err == nil {
			t.Errorf("%s: drafted", name)
		}
	}
	g.m.o.Account = func() string { return "" }
	if _, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "x"}); !errors.Is(err, ErrNotPaired) {
		t.Fatal(err)
	}
	if st := g.m.State(ctx()); st.Enabled {
		t.Fatal("sending on while not linked")
	}
}

// Rule: owner actions need a press in Halyard's window, never on a card, and
// a press of one kind never serves another.
func TestOwnerActionsNeedAPressInTheWindow(t *testing.T) {
	g := newRig(t)
	v, err := g.m.Request(ctx(), KindDisconnect, "disconnect", own)
	if err != nil {
		t.Fatal(err)
	}
	if v.Token == "" || v.Hash == "" {
		t.Fatalf("the request did not open the action for the window: %+v", v)
	}
	if _, err := g.m.Approve(ctx(), Press{ID: v.ID, Hash: v.Hash, Place: PlaceWindow}); err == nil || len(g.execed) != 0 {
		t.Fatal("disconnect without a value")
	}
	card := ownerPress(v)
	card.Place = PlaceCard
	if _, err := g.m.Approve(ctx(), card); !errors.Is(err, ErrWrongPlace) || len(g.execed) != 0 {
		t.Fatalf("owner action pressed on a card: %v", err)
	}
	if _, err := g.m.Open(ctx(), v.ID, PlaceCard); !errors.Is(err, ErrWrongPlace) {
		t.Fatalf("owner action opened on a card: %v", err)
	}
	// a hash of a send over the same id cannot serve
	a := g.action(v.ID)
	s := &Action{Kind: KindSend, ID: a.ID, Nonce: a.Nonce, Expires: a.Expires, Fields: []string{own, own, "", "", "", "", "", "", "0"}}
	sh, _ := s.HashHex()
	if _, err := g.m.Approve(ctx(), Press{ID: v.ID, Hash: sh, Token: v.Token, Place: PlaceWindow}); err == nil || len(g.execed) != 0 {
		t.Fatal("a hash of another kind served")
	}
	out, err := g.m.Approve(ctx(), ownerPress(v))
	if err != nil || out.State != "done" || len(g.execed) != 1 {
		t.Fatalf("%+v %v %v", out, err, g.execed)
	}
	if _, err := g.m.Request(ctx(), KindWiden, "widen", own, "", "{}"); !errors.Is(err, ErrKindNotAvailable) {
		t.Fatal("a kind without an executor was accepted")
	}
	if _, err := g.m.Request(ctx(), KindSend, "x", own, alice, "x", "", "", "", "", "", "0"); !errors.Is(err, ErrKindNotAvailable) {
		t.Fatal("send through Request")
	}
}

func TestVisibleCharacters(t *testing.T) {
	s, hidden := Visible("pay \u202eevil\u202c now\u200b")
	if !hidden || s != "pay <U+202E>evil<U+202C> now<U+200B>" {
		t.Fatalf("%q %v", s, hidden)
	}
	if _, hidden := Visible("plain\nline"); hidden {
		t.Fatal("newline counted as hidden")
	}
}

// The list gives views the content and hash, never a one-time value; only
// Open does.
func TestListHasHashButNoValue(t *testing.T) {
	g := newRig(t)
	v := g.draft(bob, "hi")
	if !v.FirstSend {
		t.Fatal("no first-send warning for a new recipient")
	}
	p := g.press(v.ID)
	b, _ := json.Marshal(g.m.List(ctx()))
	if !strings.Contains(string(b), `"hash":"`+p.Hash+`"`) || !strings.Contains(string(b), `"created_at"`) {
		t.Errorf("list lacks the hash: %s", b)
	}
	if strings.Contains(string(b), p.Token) || strings.Contains(string(b), `"token"`) {
		t.Errorf("list carries a one-time value: %s", b)
	}
	for _, k := range []string{"challenge", "rp_id", "credential", "encoding"} {
		if strings.Contains(string(b), `"`+k+`"`) {
			t.Errorf("list still has %s: %s", k, b)
		}
	}
}

// Declined or waiting drafts never block the owner's own
// actions (disconnect, widening), and those never block drafts.
func TestDraftLimitsDoNotBlockOwnerActions(t *testing.T) {
	g := newRig(t)
	for i := 0; i < DeclinesBeforePause; i++ {
		if err := g.m.Decline(ctx(), g.draft("Alice", fmt.Sprint("spam ", i)).ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "x"}); !errors.Is(err, ErrPaused) {
		t.Fatalf("drafts not paused: %v", err)
	}
	if _, err := g.m.Request(ctx(), KindDisconnect, "disconnect", own); err != nil {
		t.Fatalf("disconnect blocked by declined drafts: %v", err)
	}
	// declining owner actions does not pause or count
	g.clk.add(DeclinePause + time.Second)
	for _, v := range g.m.List(ctx()) {
		_ = g.m.Decline(ctx(), v.ID)
	}
	for i := 0; i < MaxPending; i++ {
		g.draft("Alice", fmt.Sprint("draft ", i))
	}
	if _, err := g.m.Request(ctx(), KindDisconnect, "disconnect", own); err != nil {
		t.Fatalf("full draft slots blocked a disconnect: %v", err)
	}
	for i := 1; i < MaxPending; i++ {
		_, _ = g.m.Request(ctx(), KindDisconnect, "disconnect", own)
	}
	if _, err := g.m.Request(ctx(), KindDisconnect, "disconnect", own); !errors.Is(err, ErrTooManyActions) {
		t.Fatalf("owner action slots unbounded: %v", err)
	}
}

// A program of the same user cannot use up the owner's action slots: the
// slots are counted per pipe connection, and what a connection asked for
// stops counting when it closes, stays confirmable until it expires (a
// window whose connection broke redials), and at most MaxOrphans are kept.
func TestOwnerActionSlotsPerConnection(t *testing.T) {
	g := newRig(t)
	hostile, closeHostile := ipc.WithConn(ctx())
	window, closeWindow := ipc.WithConn(ctx())
	for i := 0; i < MaxPending; i++ {
		if _, err := g.m.Request(hostile, KindDisconnect, "disconnect", own); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.m.Request(hostile, KindDisconnect, "disconnect", own); !errors.Is(err, ErrTooManyActions) {
		t.Fatalf("one connection got more than %d owner actions: %v", MaxPending, err)
	}
	v, err := g.m.Request(window, KindDisconnect, "disconnect", own)
	if err != nil {
		t.Fatalf("another connection's requests blocked the owner's action: %v", err)
	}
	// the window's connection breaks; the redialled one still confirms what
	// the old one asked for
	closeWindow()
	window2, closeWindow2 := ipc.WithConn(ctx())
	defer closeWindow2()
	out, err := g.m.Approve(window2, ownerPress(v))
	if err != nil || out.State != "done" {
		t.Fatalf("press after the window redialled: %+v %v", out, err)
	}
	// a closed connection's requests stop counting: its next connection
	// gets new slots
	closeHostile()
	hostile2, closeHostile2 := ipc.WithConn(ctx())
	defer closeHostile2()
	if _, err := g.m.Request(hostile2, KindDisconnect, "disconnect", own); err != nil {
		t.Fatalf("a closed connection's requests still count: %v", err)
	}
	// opening and closing connections in a loop keeps at most MaxOrphans
	for i := 0; i < 10; i++ {
		c, done := ipc.WithConn(ctx())
		for j := 0; j < MaxPending; j++ {
			if _, err := g.m.Request(c, KindDisconnect, "disconnect", own); err != nil {
				t.Fatal(err)
			}
		}
		done()
	}
	g.m.mu.Lock()
	orphans := 0
	for _, p := range g.m.pending {
		if p.conn == orphanConn {
			orphans++
		}
	}
	g.m.mu.Unlock()
	if orphans != MaxOrphans {
		t.Fatalf("%d orphaned actions kept, want %d", orphans, MaxOrphans)
	}
	if !contains(g.auditKinds(), AuditDropped) {
		t.Fatal("dropping orphaned actions was not audited")
	}
	// a connection that is already closed gets nothing kept
	gone, closeGone := ipc.WithConn(ctx())
	closeGone()
	if _, err := g.m.Request(gone, KindDisconnect, "disconnect", own); err == nil {
		t.Fatal("an action was kept for a connection that is already closed")
	}
	// drafts (from halyard-mcp) keep one shared limit: a view presses Send on
	// another connection, and they never belong to one
	for i := 0; i < MaxPending; i++ {
		if _, err := g.m.CreateDraft(hostile2, DraftIn{To: "Alice", Text: fmt.Sprint("d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.m.CreateDraft(window2, DraftIn{To: "Alice", Text: "x"}); !errors.Is(err, ErrTooManyPending) {
		t.Fatalf("draft limit: %v", err)
	}
	closeHostile2()
	drafts := 0
	for _, v := range g.m.List(ctx()) {
		if v.Kind == KindSend {
			drafts++
		}
	}
	if drafts != MaxPending {
		t.Fatalf("%d drafts listed after their connection closed, want %d", drafts, MaxPending)
	}
}

// Names and paths reach a view in a visible form, file
// names with hidden characters are refused, and the path must name the file.
func TestHiddenCharactersInNamesAndPaths(t *testing.T) {
	g := newRig(t)
	pdf := []byte("%PDF-1.7 x")
	for _, name := range []string{"report\u202egpj.pdf", "a\u200bb.pdf", "x\u2066.pdf", "\u3164.pdf"} {
		if _, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", FileName: name, File: pdf}); err == nil {
			t.Errorf("file name %q accepted", name)
		}
	}
	for _, p := range []string{`C:\Users\Example\Documents\other.pdf`, `C:\Users\Example\Docu` + "\u202e" + `ments\r.pdf`, "relative\x00/r.pdf"} {
		if _, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", FileName: "r.pdf", FilePath: p, File: pdf}); !errors.Is(err, ErrBadPath) {
			t.Errorf("path %q: %v", p, err)
		}
	}
	if _, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "x", FilePath: `C:\x\r.pdf`}); !errors.Is(err, ErrBadPath) {
		t.Errorf("path without a file: %v", err)
	}
	g.m.o.Resolve = func(ctx context.Context, to string) (Recipient, error) {
		return Recipient{JID: bob, Name: "Bank\u202e Support", NameSource: "chosen by the contact", ChatType: "person"}, nil
	}
	v, err := g.m.CreateDraft(ctx(), DraftIn{To: bob, Text: "hi", FileName: "r.pdf", FilePath: `C:\Users\Example\Documents\r.pdf`, File: pdf})
	if err != nil {
		t.Fatal(err)
	}
	if !v.HasHidden || v.NameVisible != "Bank<U+202E> Support" || v.FileNameVis != "r.pdf" || v.FilePathVis != `C:\Users\Example\Documents\r.pdf` {
		t.Fatalf("view: %+v", v)
	}
}

// A draft with more zero-width non-joiners than
// Persian needs is made (the joiners are not refused), but its view says
// many_joiners, so the Send card leaves it to the window; an ordinary
// Persian draft does not.
func TestManyJoinersInView(t *testing.T) {
	g := newRig(t)
	// a non-joiner in every gap of a short word, and one in an ordinary sentence
	word := string([]rune{0x0627, 0x200c, 0x062f, 0x200c, 0x0631, 0x200c, 0x0648})
	ordinary := string([]rune{0x0645, 0x06cc, 0x200c, 0x0622, 0x06cc, 0x0645, ' ', 0x0641, 0x0631, 0x062f, 0x0627})
	for _, c := range []struct {
		text string
		many bool
	}{{word, true}, {ordinary, false}, {"plain", false}} {
		v, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: c.text})
		if err != nil {
			t.Fatalf("%+q: %v", c.text, err)
		}
		if v.ManyJoiners != c.many || v.HasHidden {
			t.Errorf("%+q: many joiners %v (want %v), hidden %v", c.text, v.ManyJoiners, c.many, v.HasHidden)
		}
	}
}

// An old store (a version that approved with Windows Hello or a security
// key) opens unchanged: its credential rows stay as they were, nothing new
// is written to them, and sending works with a press.
func TestOldStoreWithCredentialOpens(t *testing.T) {
	g := newRig(t)
	if _, err := g.db.Exec(`INSERT INTO credentials (cred_id, public_key, sign_count, format, att_type, enrolled_at, usable_from) VALUES (x'01', x'02', 7, 'tpm', 'attca', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	g.restart()
	v := g.draft("Alice", "after the upgrade")
	if out, err := g.approve(v.ID); err != nil || out.State != "sent" {
		t.Fatalf("%+v %v", out, err)
	}
	var n, count int
	_ = g.db.Read.QueryRow(`SELECT COUNT(*), MAX(sign_count) FROM credentials`).Scan(&n, &count)
	if n != 1 || count != 7 {
		t.Fatalf("old credential rows changed: %d rows, counter %d", n, count)
	}
}

// A draft with a character no chat message needs is refused with its own
// message naming it; text people write, with the joiners, marks and
// selectors real scripts and emoji use, is drafted.
// internal/draft's TestShownCases has the full table.
func TestDraftRefusesHiddenCarriers(t *testing.T) {
	g := newRig(t)
	for _, text := range []string{
		"Sounds good!\U000E0063\U000E006F\U000E0064\U000E0065",
		"ring\u0007", "a\rb", "a\u0085b", "a b", "a b", "aㅤb", "a⠀b", "￹a￺b￻", "a⁪b",
		"\U0001F3F4\U000E0067\U000E0062\U000E0078\U000E0078\U000E0078\U000E007F",
	} {
		_, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: text})
		var rc refusedChar
		if !errors.Is(err, ErrRefusedChar) || !errors.As(err, &rc) {
			t.Fatalf("%+q: %v", text, err)
		}
		if got := draftErrText(i18n.New("en"), err); !strings.Contains(got, fmt.Sprintf("U+%04X", rune(rc))) || !strings.Contains(got, "no chat message needs") {
			t.Fatalf("%+q: the assistant reads %q", text, got)
		}
	}
	for _, text := range []string{
		"Görüşürüz, ağabey!",
		"می‌خواهم", // Persian with a non-joiner
		"שלום‏",    // Hebrew with a right-to-left mark (shown as a box, not refused)
		"\U0001F468‍\U0001F469‍\U0001F467 ❤️ 1️⃣ \U0001F1F9\U0001F1F7",
		"Come on \U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F!",
		"line one\r\nline two\tend",
	} {
		v, err := newRig(t).m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: text}) // at most 3 waiting per chat
		if err != nil {
			t.Fatalf("%+q refused: %v", text, err)
		}
		if strings.Contains(v.Text, "\r") {
			t.Fatalf("a Windows line break was kept: %+q", v.Text)
		}
	}
	if g.sentCount() != 0 {
		t.Fatal("sent")
	}
}

// Whether the chat is on the readable list must be known when the draft is
// made; if it cannot be read, no draft is made, so a
// chat taken off the list later is still refused at the press.
func TestListUnknownRefusesTheDraft(t *testing.T) {
	g := newRig(t)
	g.setOnList(alice, true)
	fail := true
	g.m.o.OnList = func(ctx context.Context, jid string) (bool, error) {
		if fail {
			return false, errors.New("database is locked")
		}
		g.listMu.Lock()
		defer g.listMu.Unlock()
		return g.onList[jid], nil
	}
	if _, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "made while the list could not be read"}); !errors.Is(err, ErrListUnknown) {
		t.Fatalf("drafted while the list could not be read: %v", err)
	}
	if n := len(g.m.List(ctx())); n != 0 {
		t.Fatalf("%d drafts waiting", n)
	}
	fail = false
	v := g.draft("Alice", "made after")
	g.setOnList(alice, false)
	if _, err := g.approve(v.ID); err == nil || g.sentCount() != 0 {
		t.Fatalf("sent to a chat taken off the list: %v", err)
	}
}

// No new drafts while WhatsApp has logged the device out, locked or banned
// the account, or nothing is linked, each with its own message; a
// temporary ban or a lost connection still takes drafts.
func TestNoDraftsWhileSendingIsOff(t *testing.T) {
	g := newRig(t)
	for link, want := range map[string]error{
		tools.StateLoggedOut:    ErrLoggedOut,
		tools.StateLocked:       ErrLocked,
		tools.StateBanned:       ErrBanned,
		tools.StateNeedsPairing: ErrNotPaired,
		tools.StatePairing:      ErrNotPaired,
	} {
		g.link = link
		if _, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "x"}); !errors.Is(err, want) {
			t.Fatalf("%s: %v", link, err)
		}
		if st := g.m.State(ctx()); st.Enabled || st.Reason != want.Error() {
			t.Fatalf("%s: state %+v", link, st)
		}
		if on, why := g.m.SendingText(ctx()); on || why != want.Error() {
			t.Fatalf("%s: sending text %v %q", link, on, why)
		}
	}
	for _, link := range []string{tools.StateConnected, tools.StateTempBanned, tools.StateConnectStopped, ""} {
		h := newRig(t) // at most 3 waiting per chat
		h.link = link
		if _, err := h.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "x " + link}); err != nil {
			t.Fatalf("%s: %v", link, err)
		}
	}
}
