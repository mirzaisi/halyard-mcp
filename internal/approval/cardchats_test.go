package approval

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"halyard/internal/policy"
)

const carol = "15550103@s.whatsapp.net"

// chooserRig is a policy rig whose chat list is made up: Alice, Bob, Carol
// (a name she chose), a group, and extra chats; readable is the list in
// force, Window a deny entry.
func chooserRig(t *testing.T, extra int) (*rig, map[string]string) {
	t.Helper()
	g := newPolicyRig(t)
	g.m.o.Real = g.clk.now // the values' lifetime follows the test clock
	names := map[string]string{alice: "Alice Example", bob: "Bob Example", carol: "Carol", groupA: "Test Group"}
	order := []string{alice, bob, carol, groupA}
	for i := range extra {
		j := fmt.Sprintf("1555020%03d@s.whatsapp.net", i)
		names[j], order = fmt.Sprintf("Extra %03d", i), append(order, j)
	}
	g.m.o.Chats = func(ctx context.Context) ([]CardChat, error) {
		st := g.ps.State(ctx)
		var out []CardChat
		for i, j := range order {
			c := CardChat{JID: j, Kind: "direct", Name: names[j], NameSource: "contacts", Number: "+" + strings.TrimSuffix(j, "@s.whatsapp.net"),
				LastAt: int64(1_800_000_000_000 - i*60_000)}
			if j == groupA {
				c.Kind, c.NameSource, c.Number = "group", "group", ""
			}
			if j == carol {
				c.NameSource = "self"
			}
			c.Readable = !st.Damaged && slices.Contains(st.Rules.Allow, j) && !slices.Contains(st.Rules.Deny, j)
			c.Window = !c.Readable && slices.Contains(st.Rules.Deny, j)
			out = append(out, c)
		}
		return out, nil
	}
	return g, names
}

// pick is the chosen chats as a card's second step shows them.
func pick(l CardChatsOut, jids ...string) []CardShownChat {
	var out []CardShownChat
	for _, j := range jids {
		for _, r := range l.Rows {
			if r.JID == j {
				out = append(out, CardShownChat{JID: r.JID, Name: r.Name, Number: r.Number})
			}
		}
	}
	return out
}

// A press on the card's Allow adds exactly the chosen chats, once, through a
// widening pressed at place "card"; the audit holds a count, never a name.
func TestCardChatsAllow(t *testing.T) {
	g, names := chooserRig(t, 0)
	g.setPressed(onlyAlice)
	l := g.m.CardChats(ctx(), CardChatsIn{})
	if l.Outcome != "list" || l.Token == "" || len(l.Hash) != 64 || len(l.Rows) != 4 || l.Max != MaxCardChatsPick {
		t.Fatalf("list: %+v", l)
	}
	if !l.Rows[0].Readable || l.Rows[1].Readable {
		t.Fatalf("readable marks: %+v", l.Rows)
	}
	in := CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, bob, groupA)}
	if out := g.m.CardAllow(ctx(), in); out.Outcome != "allowed" || out.Count != 2 {
		t.Fatalf("press: %+v", out)
	}
	if want := enc(lst(policy.ModeAllowlist, []string{alice, bob, groupA}, nil)); g.list() != want {
		t.Fatalf("list %s, want %s", g.list(), want)
	}
	// one use: the same press again changes nothing
	if out := g.m.CardAllow(ctx(), in); out.Outcome != "gone" {
		t.Fatalf("replayed: %+v", out)
	}
	if n := len(g.m.List(ctx())); n != 0 {
		t.Fatalf("%d actions wait after the card's press", n)
	}
	kinds := g.auditKinds()
	for _, k := range []string{AuditAccepted, AuditPolicyWidened, AuditDone, AuditCardChats} {
		if !slices.Contains(kinds, k) {
			t.Errorf("no %s row: %v", k, kinds)
		}
	}
	audit := g.auditText()
	for _, n := range names {
		if strings.Contains(audit, n) {
			t.Errorf("the audit table holds the name %q", n)
		}
	}
	if !strings.Contains(audit, AuditCardChats+` {"action":`) || !strings.Contains(audit, `"count":2`) || !strings.Contains(audit, `"place":"card"`) {
		t.Errorf("card row: %s", audit)
	}
}

// Every press that is not exactly a fresh list, as shown, for this client,
// is refused, and nothing changes.
func TestCardChatsRefused(t *testing.T) {
	cases := []struct {
		name string
		do   func(g *rig, l CardChatsOut) CardAllowIn
		want string
	}{
		{"altered hash", func(g *rig, l CardChatsOut) CardAllowIn {
			return CardAllowIn{Token: l.Token, Hash: strings.Repeat("0", 64), Chosen: pick(l, bob)}
		}, "stale"},
		{"altered name", func(g *rig, l CardChatsOut) CardAllowIn {
			c := pick(l, bob)
			c[0].Name = "Alice Example"
			return CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: c}
		}, "stale"},
		{"not on the list", func(g *rig, l CardChatsOut) CardAllowIn {
			return CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: []CardShownChat{{JID: "15550199@s.whatsapp.net", Name: "Zed"}}}
		}, "stale"},
		{"twice", func(g *rig, l CardChatsOut) CardAllowIn {
			return CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, bob, bob)}
		}, "stale"},
		{"foreign value", func(g *rig, l CardChatsOut) CardAllowIn {
			return CardAllowIn{Token: "AAAA" + l.Token[4:], Hash: l.Hash, Chosen: pick(l, bob)}
		}, "gone"},
		{"no value", func(g *rig, l CardChatsOut) CardAllowIn { return CardAllowIn{Hash: l.Hash, Chosen: pick(l, bob)} }, "gone"},
		{"already readable", func(g *rig, l CardChatsOut) CardAllowIn {
			return CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, alice)}
		}, "readable"},
		{"denied", func(g *rig, l CardChatsOut) CardAllowIn {
			return CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, carol)}
		}, "window_only"},
		{"none", func(g *rig, l CardChatsOut) CardAllowIn { return CardAllowIn{Token: l.Token, Hash: l.Hash} }, "none"},
		{"stale after 10 minutes", func(g *rig, l CardChatsOut) CardAllowIn {
			g.clk.add(CardChatsTTL)
			return CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, bob)}
		}, "gone"},
		{"another AI client", func(g *rig, l CardChatsOut) CardAllowIn {
			g.m.o.Client = func(context.Context) string { return "Other AI" }
			_, _ = g.m.CardSet(ctx(), true) // the card is on for it too
			return CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, bob)}
		}, "gone"},
		{"policy changed in the window", func(g *rig, l CardChatsOut) CardAllowIn {
			g.set(lst(policy.ModeAllowlist, nil, []string{carol})) // a narrowing, applied at once
			return CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, bob)}
		}, "policy_changed"},
		{"account changed", func(g *rig, l CardChatsOut) CardAllowIn {
			g.account = "15550188@s.whatsapp.net"
			return CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, bob)}
		}, "account_changed"},
		{"name changed meanwhile", func(g *rig, l CardChatsOut) CardAllowIn {
			old := g.m.o.Chats
			g.m.o.Chats = func(ctx context.Context) ([]CardChat, error) {
				cs, err := old(ctx)
				for i := range cs {
					if cs[i].JID == bob {
						cs[i].Name = "Bob Renamed"
					}
				}
				return cs, err
			}
			return CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, bob)}
		}, "list_changed"},
		{"card switched off", func(g *rig, l CardChatsOut) CardAllowIn {
			_, _ = g.m.CardSet(ctx(), false)
			return CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, bob)}
		}, "card_off"},
		{"switched off and on again", func(g *rig, l CardChatsOut) CardAllowIn {
			_, _ = g.m.CardSet(ctx(), false)
			_, _ = g.m.CardSet(ctx(), true)
			return CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, bob)}
		}, "gone"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g, _ := chooserRig(t, 0)
			g.setPressed(lst(policy.ModeAllowlist, []string{alice}, []string{carol}))
			l := g.m.CardChats(ctx(), CardChatsIn{})
			before := g.list()
			in := c.do(g, l)
			if out := g.m.CardAllow(ctx(), in); out.Outcome != c.want {
				t.Fatalf("outcome %+v, want %s", out, c.want)
			}
			if slices.Contains(g.auditKinds(), AuditCardChats) || strings.Contains(g.list(), bob) {
				t.Fatalf("a refused press allowed something: %s", g.list())
			}
			if c.name != "policy changed in the window" && g.list() != before {
				t.Fatalf("the list changed: %s", g.list())
			}
			// the value is gone after any press that named it
			if c.want == "gone" && c.name != "stale after 10 minutes" && c.name != "another AI client" && c.name != "switched off and on again" {
				return
			}
			if out := g.m.CardAllow(ctx(), CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, bob)}); out.Outcome == "allowed" {
				t.Fatal("the value pressed again after a refusal")
			}
			if n := len(g.m.List(ctx())); n != 0 {
				t.Fatalf("%d actions wait", n)
			}
		})
	}
}

// At most 20 chats per press; a list holds at most MaxCardChatRows rows, and
// a search finds the rest; ticked chats stay on a new list.
func TestCardChatsLimits(t *testing.T) {
	g, _ := chooserRig(t, 120)
	g.setPressed(onlyAlice)
	l := g.m.CardChats(ctx(), CardChatsIn{})
	if len(l.Rows) != MaxCardChatRows || !l.More {
		t.Fatalf("%d rows, more %v", len(l.Rows), l.More)
	}
	var jids []string
	for _, r := range l.Rows[1:22] {
		jids = append(jids, r.JID)
	}
	if out := g.m.CardAllow(ctx(), CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, jids...)}); out.Outcome != "too_many" {
		t.Fatalf("21 chats: %+v", out)
	}
	if g.list() != enc(onlyAlice) {
		t.Fatalf("21 chats changed the list: %s", g.list())
	}
	s := g.m.CardChats(ctx(), CardChatsIn{Query: "extra 011", Keep: []string{bob}})
	if len(s.Rows) != 2 || s.Rows[0].JID != bob || s.Rows[1].Name != "Extra 011" || s.More {
		t.Fatalf("search: %+v", s.Rows)
	}
	if n := g.m.CardChats(ctx(), CardChatsIn{Query: "+1 555 0101"}); len(n.Rows) != 1 || n.Rows[0].JID != alice {
		t.Fatalf("number search: %+v", n.Rows)
	}
	if n := g.m.CardChats(ctx(), CardChatsIn{Query: "ALICE"}); len(n.Rows) != 1 {
		t.Fatalf("case: %+v", n.Rows)
	}
	jids = jids[:20]
	l = g.m.CardChats(ctx(), CardChatsIn{})
	if out := g.m.CardAllow(ctx(), CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, jids...)}); out.Outcome != "allowed" || out.Count != 20 {
		t.Fatalf("20 chats: %+v", out)
	}
	// MaxCardLists values at once: the oldest goes first
	var ls []CardChatsOut
	for range MaxCardLists + 1 {
		ls = append(ls, g.m.CardChats(ctx(), CardChatsIn{Query: "extra 099"}))
	}
	if out := g.m.CardAllow(ctx(), CardAllowIn{Token: ls[0].Token, Hash: ls[0].Hash, Chosen: pick(ls[0], ls[0].Rows[0].JID)}); out.Outcome != "gone" {
		t.Fatalf("oldest value: %+v", out)
	}
	last := ls[MaxCardLists]
	if out := g.m.CardAllow(ctx(), CardAllowIn{Token: last.Token, Hash: last.Hash, Chosen: pick(last, last.Rows[0].JID)}); out.Outcome != "allowed" {
		t.Fatalf("newest value: %+v", out)
	}
}

// The card's widening is pressed only by the call that made it: no view
// opens it, no press at another place reaches it, and a refused press
// leaves nothing waiting in the window. A window widening is still refused
// at place card.
func TestCardChatsOnlyThisPress(t *testing.T) {
	g, _ := chooserRig(t, 0)
	g.setPressed(onlyAlice)
	res := g.set(aliceGroup)
	if _, err := g.m.Open(ctx(), res.Pending.ID, PlaceCard); err == nil {
		t.Fatal("a window widening opened for a card")
	}
	p := ownerPress(res.Pending)
	p.Place = PlaceCard
	if _, err := g.m.Approve(ctx(), p); err == nil {
		t.Fatal("a window widening pressed at place card")
	}
	// a widening made for a card is not opened or pressed in the window
	cur := g.ps.State(ctx())
	next := lst(policy.ModeAllowlist, []string{alice, bob}, nil)
	act, err := g.m.newAction(KindWiden, own, cur.SHA256, policy.Encode(next))
	if err != nil {
		t.Fatal(err)
	}
	pd := &pending{act: act, fromCard: true}
	if err := g.m.addPending(ctx(), pd, "", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := g.m.Open(ctx(), act.ID, PlaceWindow); err == nil {
		t.Fatal("the card's widening opened in the window")
	}
	for _, v := range g.m.List(ctx()) {
		if v.ID == act.ID {
			t.Fatal("the window lists the card's widening")
		}
	}
	pd.tokens = addToken(pd.tokens, viewToken{value: "x", place: PlaceWindow})
	if _, err := g.m.Approve(ctx(), Press{ID: act.ID, Hash: pd.hash, Token: "x", Place: PlaceWindow}); err == nil {
		t.Fatal("the card's widening pressed in the window")
	}
	if strings.Contains(g.list(), bob) {
		t.Fatal("bob became readable")
	}
	// an update is about to start: refused, and nothing waits
	l := g.m.CardChats(ctx(), CardChatsIn{})
	g.m.mu.Lock()
	g.m.holding = true
	g.m.mu.Unlock()
	if out := g.m.CardAllow(ctx(), CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, groupA)}); out.Outcome != "updating" {
		t.Fatalf("while updating: %+v", out)
	}
	g.m.Release()
	for _, v := range g.m.List(ctx()) {
		if strings.Contains(v.Summary, "card") {
			t.Fatalf("a refused card press waits: %+v", v)
		}
	}
}

// The list is refused while the card is off, the list in force is damaged,
// or no chat source is wired; paused reading is said.
func TestCardChatsListStates(t *testing.T) {
	g, _ := chooserRig(t, 0)
	if l := g.m.CardChats(ctx(), CardChatsIn{}); l.Outcome != "list" || l.Paused {
		t.Fatalf("new store: %+v", l)
	}
	if _, err := g.m.PauseReading(ctx()); err != nil {
		t.Fatal(err)
	}
	g.setPressed(onlyAlice)
	if _, err := g.m.PauseReading(ctx()); err != nil {
		t.Fatal(err)
	}
	l := g.m.CardChats(ctx(), CardChatsIn{})
	if !l.Paused {
		t.Fatalf("paused: %+v", l)
	}
	if out := g.m.CardAllow(ctx(), CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, bob)}); out.Outcome != "allowed" || !out.Paused || !g.paused() {
		t.Fatalf("allowed while paused: %+v (reading must stay paused)", out)
	}
	_, _ = g.m.CardSet(ctx(), false)
	if l := g.m.CardChats(ctx(), CardChatsIn{}); l.Outcome != "card_off" || l.Token != "" {
		t.Fatalf("card off: %+v", l)
	}
	_, _ = g.m.CardSet(ctx(), true)
	chats := g.m.o.Chats
	g.m.o.Chats = nil
	if l := g.m.CardChats(ctx(), CardChatsIn{}); l.Outcome != "no_chats_store" {
		t.Fatalf("no source: %+v", l)
	}
	g.m.o.Chats = chats
	l = g.m.CardChats(ctx(), CardChatsIn{})
	if _, err := g.db.Exec(`INSERT INTO read_policy (at, rules, rules_sha256, paused, paused_at, change) VALUES (1, 'x', 'y', 0, 0, 'widen')`); err != nil {
		t.Fatal(err)
	}
	g.ps.invalidate()
	if l := g.m.CardChats(ctx(), CardChatsIn{}); l.Outcome != "list_broken" {
		t.Fatalf("damaged: %+v", l)
	}
	if out := g.m.CardAllow(ctx(), CardAllowIn{Token: l.Token, Hash: l.Hash, Chosen: pick(l, groupA)}); out.Outcome != "list_broken" {
		t.Fatalf("press on a damaged list: %+v", out)
	}
}
