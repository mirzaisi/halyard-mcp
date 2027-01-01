package approval

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"halyard/internal/i18n"
	"halyard/internal/ipc"
	"halyard/internal/tools"
)

type clientKey struct{}

// pickConn is one pipe connection of an AI client (one halyard-mcp process).
func pickConn(t *testing.T, client string) (context.Context, func()) {
	t.Helper()
	c, closed := ipc.WithConn(context.WithValue(context.Background(), clientKey{}, client))
	t.Cleanup(closed)
	return c, closed
}

// pickRig is a rig whose AI client is the one named on each call's context.
func pickRig(t *testing.T) *rig {
	t.Helper()
	g := newRig(t)
	g.m.o.Client = func(c context.Context) string { s, _ := c.Value(clientKey{}).(string); return s }
	return g
}

func newPick(t *testing.T, g *rig, c context.Context, text string) string {
	t.Helper()
	id, err := g.m.PickNew(c, PickDraft{To: "+1 555 0101", Text: text})
	if err != nil || id == "" {
		t.Fatalf("pick.new: %q %v", id, err)
	}
	return id
}

func done(text string) *PickResult {
	return &PickResult{Text: text, Meta: json.RawMessage(`{"draft_id":"d1","token":"t1"}`)}
}

// Two processes of one AI app (two pipe connections, one client name): the
// choice made through one is started and answered through the other, once.
func TestPickAcrossProcesses(t *testing.T) {
	g := pickRig(t)
	a, _ := pickConn(t, testClient)
	b, _ := pickConn(t, testClient)
	id := newPick(t, g, a, "Here it is")
	if s := g.m.PickState(b, id); s.Outcome != "idle" {
		t.Fatalf("before the press: %+v", s)
	}
	st := g.m.PickStart(b, id)
	if st.Outcome != "start" || st.Lease == "" || st.Draft == nil || st.Draft.Text != "Here it is" || st.Draft.To != "+1 555 0101" {
		t.Fatalf("start in the second process: %+v", st)
	}
	for _, c := range []context.Context{a, b} {
		if s := g.m.PickStart(c, id); s.Outcome != "open" || s.Lease != "" || s.Draft != nil {
			t.Fatalf("a second start opens no second dialog: %+v", s)
		}
		if s := g.m.PickState(c, id); s.Outcome != "open" {
			t.Fatalf("state while open: %+v", s)
		}
	}
	if s, err := g.m.PickEnd(a, PickEndIn{ID: id, Lease: "other", Outcome: "done", Result: done("x")}); err != nil || s.Outcome != "gone" {
		t.Fatalf("an end without the lease: %+v %v", s, err)
	}
	if s, err := g.m.PickEnd(b, PickEndIn{ID: id, Lease: st.Lease, Outcome: "done", Result: done("Draft waiting")}); err != nil || s.Outcome != "done" {
		t.Fatalf("end: %+v %v", s, err)
	}
	for _, c := range []context.Context{a, b} {
		for _, s := range []PickAnswer{g.m.PickState(c, id), g.m.PickStart(c, id)} {
			if s.Outcome != "done" || s.Result == nil || s.Result.Text != "Draft waiting" || string(s.Result.Meta) != `{"draft_id":"d1","token":"t1"}` {
				t.Fatalf("done in every process: %+v", s)
			}
		}
	}
	if s, _ := g.m.PickEnd(b, PickEndIn{ID: id, Lease: st.Lease, Outcome: "cancelled"}); s.Outcome != "gone" {
		t.Fatalf("a done choice ends once: %+v", s)
	}
}

// A choice of one AI client is gone for another one, even on the same
// daemon; an unknown id is gone.
func TestPickOtherClient(t *testing.T) {
	g := pickRig(t)
	a, _ := pickConn(t, testClient)
	o, _ := pickConn(t, "Other AI")
	g.m.CardSet(ctx(), true) // on for every client, so only the owner check refuses
	id := newPick(t, g, a, "")
	for _, s := range []PickAnswer{g.m.PickStart(o, id), g.m.PickState(o, id), g.m.PickStart(a, "0123")} {
		if s.Outcome != "gone" {
			t.Fatalf("another client or an unknown id: %+v", s)
		}
	}
	st := g.m.PickStart(a, id)
	if s, _ := g.m.PickEnd(o, PickEndIn{ID: id, Lease: st.Lease, Outcome: "cancelled"}); s.Outcome != "gone" {
		t.Fatalf("another client ends it: %+v", s)
	}
}

// One dialog at a time across every process; how it ended is told to the
// card, which can choose again.
func TestPickOneDialog(t *testing.T) {
	g := pickRig(t)
	a, _ := pickConn(t, testClient)
	b, _ := pickConn(t, testClient)
	x, y := newPick(t, g, a, "x"), newPick(t, g, a, "y")
	sx := g.m.PickStart(a, x)
	if s := g.m.PickStart(b, y); sx.Outcome != "start" || s.Outcome != "busy" {
		t.Fatalf("second dialog: %+v %+v", sx, s)
	}
	if s, err := g.m.PickEnd(a, PickEndIn{ID: x, Lease: sx.Lease, Outcome: "refused", Detail: "The file was refused."}); err != nil || s.Outcome != "refused" {
		t.Fatalf("end: %+v %v", s, err)
	}
	if s := g.m.PickState(b, x); s.Outcome != "refused" || s.Detail != "The file was refused." {
		t.Fatalf("how it ended: %+v", s)
	}
	if s := g.m.PickStart(b, y); s.Outcome != "start" {
		t.Fatalf("the other card after the first: %+v", s)
	}
}

// The process that shows the dialog ends (its pipe connection closes): the
// choice is idle again at once and can be started in another process; the
// dead process's lease no longer counts after that start. A dialog whose
// process never says how it ended frees the choice after pickLease.
func TestPickDialogProcessGone(t *testing.T) {
	g := pickRig(t)
	a, _ := pickConn(t, testClient)
	b, closeB := pickConn(t, testClient)
	id := newPick(t, g, a, "x")
	old := g.m.PickStart(b, id)
	closeB()
	if s := g.m.PickState(a, id); s.Outcome != "cancelled" {
		t.Fatalf("after the process ended: %+v", s)
	}
	st := g.m.PickStart(a, id)
	if st.Outcome != "start" || st.Lease == old.Lease {
		t.Fatalf("start again: %+v", st)
	}
	if s, _ := g.m.PickEnd(a, PickEndIn{ID: id, Lease: old.Lease, Outcome: "done", Result: done("late")}); s.Outcome != "gone" {
		t.Fatalf("a lost dialog's late end after a new start: %+v", s)
	}
	// the lease runs out
	g.clk.add(pickLease + time.Second)
	if s := g.m.PickState(a, id); s.Outcome != "cancelled" {
		t.Fatalf("after the lease: %+v", s)
	}
	// a late end of the dialog that held the lease, before any new start, still counts
	if s, _ := g.m.PickEnd(a, PickEndIn{ID: id, Lease: st.Lease, Outcome: "done", Result: done("late but kept")}); s.Outcome != "done" {
		t.Fatalf("late end: %+v", s)
	}
	if s := g.m.PickState(a, id); s.Outcome != "done" || s.Result.Text != "late but kept" {
		t.Fatalf("after the late end: %+v", s)
	}
}

// The card switch: off, no choice is made or started, and questions say so.
func TestPickCardOff(t *testing.T) {
	g := pickRig(t)
	a, _ := pickConn(t, testClient)
	id := newPick(t, g, a, "x")
	if _, err := g.m.CardSet(ctx(), false); err != nil {
		t.Fatal(err)
	}
	if s := g.m.PickStart(a, id); s.Outcome != "card_off" {
		t.Fatalf("start while off: %+v", s)
	}
	if s := g.m.PickState(a, id); s.Outcome != "card_off" {
		t.Fatalf("state while off: %+v", s)
	}
	if _, err := g.m.PickNew(a, PickDraft{To: "+1 555 0101"}); !errors.Is(err, ErrCardOff) {
		t.Fatalf("new while off: %v", err)
	}
	// a client the card is not on for (never switched, not checked)
	g2 := pickRig(t)
	u, _ := pickConn(t, "Unchecked AI")
	if _, err := g2.m.PickNew(u, PickDraft{To: "+1 555 0101"}); !errors.Is(err, ErrCardOff) {
		t.Fatalf("new for an unchecked client: %v", err)
	}
}

// Limits: PickMax choices (the oldest goes), PickLife, the sizes of what is
// kept.
func TestPickLimits(t *testing.T) {
	g := pickRig(t)
	a, _ := pickConn(t, testClient)
	first := newPick(t, g, a, "first")
	for i := 1; i < PickMax; i++ {
		newPick(t, g, a, "more")
	}
	if s := g.m.PickState(a, first); s.Outcome != "idle" {
		t.Fatalf("within the limit: %+v", s)
	}
	newPick(t, g, a, "one too many")
	if s := g.m.PickState(a, first); s.Outcome != "gone" {
		t.Fatalf("the oldest goes: %+v", s)
	}
	id := newPick(t, g, a, "old")
	g.clk.add(PickLife + time.Second)
	if s := g.m.PickStart(a, id); s.Outcome != "gone" {
		t.Fatalf("too old: %+v", s)
	}
	for _, d := range []PickDraft{{}, {To: "x", Text: strings.Repeat("a", MaxTextBytes+1)}, {To: "x", Text: "\xff"}, {To: "x", Tags: make([]string, MaxTags+1)}} {
		if _, err := g.m.PickNew(a, d); err == nil {
			t.Fatalf("accepted %d bytes of text, %d tags", len(d.Text), len(d.Tags))
		}
	}
	id = newPick(t, g, a, "x")
	st := g.m.PickStart(a, id)
	for _, in := range []PickEndIn{
		{ID: id, Lease: st.Lease, Outcome: "done"},
		{ID: id, Lease: st.Lease, Outcome: "done", Result: &PickResult{Meta: json.RawMessage(`{`)}},
		{ID: id, Lease: st.Lease, Outcome: "done", Result: &PickResult{Meta: json.RawMessage(`"` + strings.Repeat("a", pickResultMax) + `"`)}},
		{ID: id, Lease: st.Lease, Outcome: "sent"},
	} {
		if _, err := g.m.PickEnd(a, in); err == nil {
			t.Fatalf("accepted end %q", in.Outcome)
		}
	}
}

// The draft limits hold for a choose_file card before the person is asked
// for a file (review-4 m5): while new drafts are paused, or 3 wait, no choice
// is made, with draft.create's own errors; a replacement takes its old
// draft's slot, and one that names no waiting draft is refused as draft.create
// refuses it.
func TestPickDraftLimits(t *testing.T) {
	g := pickRig(t)
	a, _ := pickConn(t, testClient)
	var waiting []*View
	for i := 0; i < MaxPending; i++ {
		waiting = append(waiting, g.draft("Alice", "waiting"))
	}
	if _, err := g.m.PickNew(a, PickDraft{To: "+1 555 0101", Text: "x"}); !errors.Is(err, ErrTooManyPending) {
		t.Fatalf("a choice with %d drafts waiting: %v", MaxPending, err)
	}
	if _, err := g.m.CreateDraft(a, DraftIn{To: "Alice", Text: "x"}); !errors.Is(err, ErrTooManyPending) {
		t.Fatalf("the same error as draft.create: %v", err)
	}
	real := waiting[0].ID
	if _, err := g.m.PickNew(a, PickDraft{To: "+1 555 0101", Text: "x", Replaces: real}); err != nil {
		t.Fatalf("a replacement with %d drafts waiting: %v", MaxPending, err)
	}
	if _, err := g.m.PickNew(a, PickDraft{To: "+1 555 0101", Text: "x", Replaces: "no-such-draft"}); !errors.Is(err, ErrNoReplaced) {
		t.Fatalf("a choice replacing a draft that does not wait: %v", err)
	}
	if _, err := g.m.CreateDraft(a, DraftIn{To: "Alice", Text: "x", Replaces: "no-such-draft"}); !errors.Is(err, ErrNoReplaced) {
		t.Fatalf("the same error as draft.create: %v", err)
	}
	g.m.mu.Lock()
	g.m.pausedUntil = g.clk.now().Add(30 * time.Minute)
	g.m.mu.Unlock()
	for _, d := range []PickDraft{{To: "+1 555 0101", Text: "x"}, {To: "+1 555 0101", Text: "x", Replaces: real}} {
		if _, err := g.m.PickNew(a, d); !errors.Is(err, ErrPaused) {
			t.Fatalf("a choice while drafts are paused (replaces %q): %v", d.Replaces, err)
		}
	}
	// the pause ends and the waiting drafts expire: choices are made again,
	// and a replacement of an expired draft is refused
	g.clk.add(25 * time.Hour)
	newPick(t, g, a, "again")
	if _, err := g.m.PickNew(a, PickDraft{To: "+1 555 0101", Text: "x", Replaces: real}); !errors.Is(err, ErrNoReplaced) {
		t.Fatalf("a choice replacing an expired draft: %v", err)
	}
}

// PickMax is per AI client: one client's new choices never evict another
// client's (review-4 m5).
func TestPickEvictsOnlyOwnChoices(t *testing.T) {
	g := pickRig(t)
	a, _ := pickConn(t, testClient)
	o, _ := pickConn(t, "Other AI")
	g.m.CardSet(ctx(), true)
	mine := newPick(t, g, a, "mine")
	var theirs []string
	for i := 0; i < PickMax+3; i++ {
		theirs = append(theirs, newPick(t, g, o, "theirs"))
	}
	if s := g.m.PickState(a, mine); s.Outcome != "idle" {
		t.Fatalf("another client's choices evicted this one: %+v", s)
	}
	for i, id := range theirs {
		want := "idle"
		if i < 3 {
			want = "gone"
		}
		if s := g.m.PickState(o, id); s.Outcome != want {
			t.Fatalf("the other client's choice %d: %+v, want %s", i, s, want)
		}
	}
	// the open one is never evicted: the oldest idle goes instead
	open := theirs[3]
	if st := g.m.PickStart(o, open); st.Outcome != "start" {
		t.Fatalf("start: %+v", st)
	}
	newPick(t, g, o, "one more")
	if s := g.m.PickState(o, open); s.Outcome != "open" {
		t.Fatalf("the open choice went: %+v", s)
	}
	if s := g.m.PickState(o, theirs[4]); s.Outcome != "gone" {
		t.Fatalf("the oldest idle one stays: %+v", s)
	}
}

// Never linked: a draft and a choose_file card are refused with what the
// person does to link the phone, in every language; the AI cannot do it.
func TestNotLinkedTellsHowToLink(t *testing.T) {
	for _, lang := range i18n.Languages() {
		g := pickRig(t)
		g.m.o.Lang = func() string { return lang }
		g.link = tools.StateNeedsPairing
		a, _ := pickConn(t, testClient)
		hint := i18n.New(lang).T("pair.hint")
		for method, in := range map[string]any{tools.DraftCreate: DraftIn{To: "Alice", Text: "x"}, tools.PickNew: PickDraft{To: "Alice"}} {
			b, _ := json.Marshal(in)
			r := g.m.Call(a, method, b)
			if !r.IsError || !strings.Contains(r.Text, i18n.New(lang).T("draft.err.not_paired")) || !strings.Contains(r.Text, hint) {
				t.Fatalf("%s %s: %+v", lang, method, r)
			}
		}
		g.link = tools.StateLoggedOut // linked once: the other message, no hint
		b, _ := json.Marshal(DraftIn{To: "Alice", Text: "x"})
		if r := g.m.Call(a, tools.DraftCreate, b); !r.IsError || strings.Contains(r.Text, hint) {
			t.Fatalf("%s logged out: %+v", lang, r)
		}
	}
}
