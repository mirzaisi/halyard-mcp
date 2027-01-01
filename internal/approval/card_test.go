package approval

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"halyard/internal/card"
)

// This package's tests run as testClient, a checked AI client, so the card is
// on for them until a test switches it; TestCardSwitch and
// TestCardDefaultPerClient change the list themselves.
func init() { card.Checked = []string{testClient} }

// withChecked sets card.Checked for one test.
func withChecked(t *testing.T, names ...string) {
	old := card.Checked
	card.Checked = names
	t.Cleanup(func() { card.Checked = old })
}

// The shipped list of checked AI clients: a name is
// added in internal/card/card.go only after the card was tried in that real
// app. This test names the list, so adding one shows up here too.
func TestCheckedClientsShipped(t *testing.T) {
	if want := []string{"local-agent-mode-*"}; !slices.Equal(shippedChecked, want) {
		t.Fatalf("card.Checked is %q, want %q: add a name only with a CLAIMS row for its trial", shippedChecked, want)
	}
	// Claude Desktop: on by default whatever the person called the
	// server entry, and named "Claude Desktop" to the window
	withChecked(t, shippedChecked...)
	g := newRig(t)
	client := ""
	g.m.o.Client = func(context.Context) string { return client }
	for _, c := range []struct {
		client string
		on     bool
	}{{"local-agent-mode-halyard", true}, {"local-agent-mode-halyard-demo", true}, {"local-agent-mode-", false}, {"claude-ai", false}, {"", false}} {
		client = c.client
		if s := g.m.CardGet(ctx()); s.On != c.on || !slices.Equal(s.Checked, []string{"Claude Desktop"}) {
			t.Errorf("%q: %+v", c.client, s)
		}
	}
	client = "local-agent-mode-halyard"
	if v := g.draft("Alice", "Dinner at 8?"); v.Client != "Claude Desktop" {
		t.Fatalf("the draft names its client %q, want Claude Desktop", v.Client)
	}
}

// shippedChecked is card.Checked before init above changed it.
var shippedChecked = slices.Clone(card.Checked)

// While never switched, the card is on only for a checked client (exact
// name); switched on, for every client; switched off, for none.
func TestCardDefaultPerClient(t *testing.T) {
	withChecked(t, "Checked AI")
	g := newRig(t)
	client := "Checked AI"
	g.m.o.Client = func(context.Context) string { return client }
	for _, c := range []struct {
		client string
		on     bool
	}{{"Checked AI", true}, {"checked ai", false}, {"Other AI", false}, {"", false}} {
		client = c.client
		if s := g.m.CardGet(ctx()); s.On != c.on || s.Switch != CardSwitchNone || s.Since != 0 || !slices.Equal(s.Checked, []string{"Checked AI"}) {
			t.Fatalf("never switched, client %q: %+v", c.client, s)
		}
	}
	client = "Other AI"
	v := g.draft("Alice", "Dinner at 8?")
	if _, err := g.m.Open(ctx(), v.ID, PlaceCard); !errors.Is(err, ErrCardOff) {
		t.Fatalf("a card opened for an unchecked client: %v", err)
	}
	if _, err := g.m.CardSet(ctx(), true); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"Checked AI", "Other AI", ""} {
		client = c
		if s := g.m.CardGet(ctx()); !s.On || s.Switch != CardSwitchOn {
			t.Fatalf("switched on, client %q: %+v", c, s)
		}
	}
	client = "Other AI"
	g.openAt(v.ID, PlaceCard)
	if _, err := g.m.CardSet(ctx(), false); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"Checked AI", "Other AI"} {
		client = c
		if s := g.m.CardGet(ctx()); s.On || s.Switch != CardSwitchOff {
			t.Fatalf("switched off, client %q: %+v", c, s)
		}
	}
	// with an empty list (the shipped one) nobody gets the card by default
	withChecked(t)
	h := newRig(t)
	if s := h.m.CardGet(ctx()); s.On || s.Switch != CardSwitchNone {
		t.Fatalf("empty list: %+v", s)
	}
}

// The card switch: never switched until the window switches it; it
// survives a restart; switched off, no card opens, presses or sets aside,
// while the window works as before.
func TestCardSwitch(t *testing.T) {
	g := newRig(t)
	if s := g.m.CardGet(ctx()); !s.On || s.Switch != CardSwitchNone || s.Since != 0 {
		t.Fatalf("never switched, checked client: %+v", s)
	}
	v := g.draft("Alice", "Dinner at 8?")
	cardPress := g.openAt(v.ID, PlaceCard) // opened while on
	if r, err := g.m.CardSet(ctx(), false); err != nil || r.State != "off" {
		t.Fatalf("off: %+v %v", r, err)
	}
	g.restart() // the switch is stored, not only kept in memory
	v = g.draft("Alice", "Dinner at 8?")
	if s := g.m.CardGet(ctx()); s.On || s.Switch != CardSwitchOff || s.Since == 0 {
		t.Fatalf("after a restart: %+v", s)
	}
	if _, err := g.m.Open(ctx(), v.ID, PlaceCard); !errors.Is(err, ErrCardOff) {
		t.Fatalf("open for a card while off: %v", err)
	}
	_ = cardPress
	win := g.press(v.ID)
	cp := win
	cp.Place = PlaceCard
	cp.Shown = &Shown{Recipient: v.Recipient, Name: v.Name, Text: v.Text}
	if _, err := g.m.Approve(ctx(), cp); !errors.Is(err, ErrCardOff) {
		t.Fatalf("card press while off: %v", err)
	}
	if err := g.m.DeclineFrom(ctx(), DeclineIn{ID: v.ID, Place: PlaceCard, Hash: v.Hash, Token: win.Token}); !errors.Is(err, ErrCardOff) {
		t.Fatalf("card Not now while off: %v", err)
	}
	if out, err := g.m.Approve(ctx(), win); err != nil || out.State != "sent" || g.sentCount() != 1 {
		t.Fatalf("the window still sends: %+v %v", out, err)
	}
	if r, err := g.m.CardSet(ctx(), true); err != nil || r.State != "on" || !g.m.CardGet(ctx()).On {
		t.Fatalf("on: %+v %v", r, err)
	}
	if r, _ := g.m.CardSet(ctx(), true); r.State != "unchanged" {
		t.Fatalf("on twice: %+v", r)
	}
	a := g.auditText()
	if !strings.Contains(a, AuditCardOff) || !strings.Contains(a, AuditCardOn) {
		t.Fatal("switching the card off is not recorded")
	}
}

// Switching the card off drops every value handed to a card, so switching it
// on again does not bring back a card shown before;
// the window's value still presses.
func TestCardOffDropsCardValues(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "card shown in an app the person stopped trusting")
	old, win := g.openAt(v.ID, PlaceCard), g.press(v.ID)
	if _, err := g.m.CardSet(ctx(), false); err != nil {
		t.Fatal(err)
	}
	if _, err := g.m.CardSet(ctx(), true); err != nil {
		t.Fatal(err)
	}
	if out, err := g.m.Approve(ctx(), old); !errors.Is(err, ErrNotOpened) || g.sentCount() != 0 {
		t.Fatalf("a card value from before off and on: %+v %v, %d sent", out, err, g.sentCount())
	}
	// a card opened after switching on works
	if out, err := g.m.Approve(ctx(), g.openAt(v.ID, PlaceCard)); err != nil || out.State != "sent" {
		t.Fatalf("a new card: %+v %v", out, err)
	}
	_ = win
}

// A card press needs what the card showed to be the draft, byte for byte;
// it is recorded with its place and the AI client of the connection.
func TestCardPressChecksWhatTheCardShowed(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "Meet at 6")
	p := g.openAt(v.ID, PlaceCard)
	cases := []struct {
		name string
		s    *Shown
	}{
		{"nothing", nil},
		{"other text", &Shown{Recipient: alice, Name: "Alice Example", Text: "Meet at 9"}},
		{"other name", &Shown{Recipient: alice, Name: "Alice Exampel", Text: "Meet at 6"}},
		{"a file", &Shown{Recipient: alice, Name: "Alice Example", Text: "Meet at 6", FileSHA256: strings.Repeat("0", 64)}},
	}
	for _, c := range cases { // MaxBadPresses-1 wrong presses: the draft still waits
		q := p
		q.Shown = c.s
		if _, err := g.m.Approve(ctx(), q); !errors.Is(err, ErrShownChanged) {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
	if g.sentCount() != 0 {
		t.Fatal("sent what the card did not show")
	}
	if out, err := g.m.Approve(ctx(), p); err != nil || out.State != "sent" || g.sentCount() != 1 || g.send.sent[0].Text != "Meet at 6" {
		t.Fatalf("the right press: %+v %v", out, err)
	}
	if a := g.auditText(); !strings.Contains(a, `"client":"Example AI"`) {
		t.Fatalf("the press does not name the client: %s", a)
	}
	// a model guessing values can only end a draft, never send it
	v = g.draft("Alice", "Second")
	for i := range MaxBadPresses {
		_, err := g.m.Approve(ctx(), Press{ID: v.ID, Hash: v.Hash, Token: "guess", Place: PlaceCard,
			Shown: &Shown{Recipient: alice, Name: "Alice Example", Text: "Second"}})
		if !errors.Is(err, ErrNotOpened) {
			t.Fatalf("guess %d: %v", i, err)
		}
	}
	if st := g.m.CardState(ctx(), v.ID); st.State != "dropped" || g.sentCount() != 1 {
		t.Fatalf("after guesses: %+v, %d sent", st, g.sentCount())
	}
}

// The value of a window does not press on a card and the other way round;
// Not now on a card needs the card's own value and hash.
func TestCardValuesArePerPlace(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "Meet at 6")
	win, cp := g.press(v.ID), g.openAt(v.ID, PlaceCard)
	cross := cp
	cross.Place = PlaceWindow
	cross.Shown = nil
	if _, err := g.m.Approve(ctx(), cross); !errors.Is(err, ErrNotOpened) {
		t.Fatalf("a card's value pressed in the window's place: %v", err)
	}
	cross = win
	cross.Place = PlaceCard
	cross.Shown = cp.Shown
	if _, err := g.m.Approve(ctx(), cross); !errors.Is(err, ErrNotOpened) {
		t.Fatalf("a window's value pressed on a card: %v", err)
	}
	// an AI that knows the draft id cannot set it aside on a card
	if err := g.m.DeclineFrom(ctx(), DeclineIn{ID: v.ID, Place: PlaceCard}); !errors.Is(err, ErrStale) {
		t.Fatalf("Not now without hash and value: %v", err)
	}
	if err := g.m.DeclineFrom(ctx(), DeclineIn{ID: v.ID, Place: PlaceCard, Hash: v.Hash, Token: "guessed"}); !errors.Is(err, ErrNotOpened) {
		t.Fatalf("Not now with a guessed value: %v", err)
	}
	if st := g.m.CardState(ctx(), v.ID); st.State != "waiting" {
		t.Fatalf("after refused presses: %+v", st)
	}
	if err := g.m.DeclineFrom(ctx(), DeclineIn{ID: v.ID, Place: PlaceCard, Hash: cp.Hash, Token: cp.Token}); err != nil {
		t.Fatal(err)
	}
	st := g.m.CardState(ctx(), v.ID)
	if st.State != "declined" || st.Place != PlaceCard {
		t.Fatalf("state after Not now on a card: %+v", st)
	}
	if a := g.auditText(); !strings.Contains(a, `"client":"Example AI"`) || !strings.Contains(a, `"place":"card"`) {
		t.Fatalf("audit lacks place or client: %s", a)
	}
	// an old card asks again: the answer says where it ended
	out, err := g.m.Approve(ctx(), cp)
	ans := g.m.cardAnswer(ctx(), v.ID, out, err)
	if ans.Outcome != "declined_before" || ans.State != "declined" || ans.Place != PlaceCard {
		t.Fatalf("answer to an old card: %+v", ans)
	}
	if g.sentCount() != 0 {
		t.Fatal("sent")
	}
}

// A window that opens a draft many times over its day never pushes out the
// value a card holds.
func TestWindowViewsDoNotPushOutTheCard(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "Meet at 6")
	cp := g.openAt(v.ID, PlaceCard)
	for range 3 * MaxViews {
		g.press(v.ID)
	}
	g.m.mu.Lock()
	n := len(g.m.pending[v.ID].tokens)
	g.m.mu.Unlock()
	if n != MaxViews+1 {
		t.Fatalf("%d values kept", n)
	}
	if out, err := g.m.Approve(ctx(), cp); err != nil || out.State != "sent" {
		t.Fatalf("the card's press: %+v %v", out, err)
	}
	if st := g.m.CardState(ctx(), v.ID); st.State != "sent" || st.Place != PlaceCard {
		t.Fatalf("state: %+v", st)
	}
}

// A press in the window and on the card at the same moment: exactly one
// acts, the other is told it was already pressed and where.
func TestWindowAndCardAtTheSameMoment(t *testing.T) {
	for range 20 {
		g := newRig(t)
		v := g.draft("Alice", "Meet at 6")
		win, cp := g.press(v.ID), g.openAt(v.ID, PlaceCard)
		var wg sync.WaitGroup
		var outs [2]*Outcome
		var errs [2]error
		for i, p := range []Press{win, cp} {
			wg.Add(1)
			go func() { defer wg.Done(); outs[i], errs[i] = g.m.Approve(ctx(), p) }()
		}
		wg.Wait()
		sent := 0
		for i := range 2 {
			if errs[i] == nil && outs[i].State == "sent" {
				sent++
			} else if !errors.Is(errs[i], ErrUsed) {
				t.Fatalf("the other press: %+v %v", outs[i], errs[i])
			}
		}
		if sent != 1 || g.sentCount() != 1 {
			t.Fatalf("%d presses sent, %d messages", sent, g.sentCount())
		}
		st := g.m.CardState(ctx(), v.ID)
		if st.State != "sent" || (st.Place != PlaceCard && st.Place != PlaceWindow) {
			t.Fatalf("state: %+v", st)
		}
	}
}

// A card from before a restart: the draft is gone, the card is told so and
// nothing is sent.
func TestCardAfterRestart(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "Meet at 6")
	cp := g.openAt(v.ID, PlaceCard)
	g.restart()
	out, err := g.m.Approve(ctx(), cp)
	ans := g.m.cardAnswer(ctx(), v.ID, out, err)
	if !errors.Is(err, ErrNoAction) || ans.Outcome != "gone" || ans.State != "dropped" {
		t.Fatalf("after a restart: %+v %v", ans, err)
	}
	if g.sentCount() != 0 {
		t.Fatal("sent")
	}
}

// An expired draft: the daemon refuses whatever the card's clock says.
func TestCardExpired(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "Meet at 6")
	cp := g.openAt(v.ID, PlaceCard)
	g.clk.add(DraftLifetime + time.Second)
	out, err := g.m.Approve(ctx(), cp)
	if ans := g.m.cardAnswer(ctx(), v.ID, out, err); ans.Outcome != "expired" || ans.State != "expired" {
		t.Fatalf("expired: %+v %v", ans, err)
	}
}
