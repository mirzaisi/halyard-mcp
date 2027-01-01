package approval

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"halyard/internal/i18n"
	"halyard/internal/tools"
)

// Part 2 of Send later (docs/DESIGN.md "Send later"): what the AI may give
// (a suggested time, which only fills a picker), what the chat's send tools
// do with such a draft (never send it), and what wa_draft_status says about
// scheduled messages (the draft, the stored message and its moment, no
// text). The rig's clock starts at 2027-01-15 08:00 UTC (09:00 in Berlin).

func berlinRig(t *testing.T) (*rig, *time.Location) {
	t.Helper()
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	g := newRig(t)
	g.m.o.Zone = func() *time.Location { return berlin }
	return g, berlin
}

func TestSuggestedAt(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0) // 2027-01-15 09:00 in Berlin
	evening := time.Date(2027, 1, 15, 17, 30, 0, 0, time.UTC).Unix()
	for _, c := range []struct {
		in   string
		want int64
	}{
		{"2027-01-15 18:30", evening},
		{"2027-01-15T18:30", evening},
		{"  2027-01-15 18:30 ", evening},
		{"2027-01-15T18:30:00+01:00", evening},
		{"2027-01-15T17:30:00Z", 0},                                               // not this computer's offset then (review 098, m2)
		{"2027-01-15T18:30:00+02:00", 0},                                          // nor this
		{"2027-01-29 09:00", time.Date(2027, 1, 29, 8, 0, 0, 0, time.UTC).Unix()}, // 14 days ahead
		{"2027-01-15 08:00", 0},                                                   // past
		{"2027-01-15 09:01", 0},                                                   // closer than 2 minutes
		{"2027-01-29 09:01", 0},                                                   // more than 14 days
		{"2027-02-30 10:00", 0},                                                   // no such day
		{"tomorrow at 9", 0},                                                      // not a day and a time
		{"2027-01-15", 0},                                                         // no time
		{"18:30", 0},                                                              // no day
		{"", 0},                                                                   // none
		{strings.Repeat("9", 60), 0},
	} {
		if got := SuggestedAt(c.in, now, berlin); got != c.want {
			t.Errorf("%q: %d, want %d", c.in, got, c.want)
		}
	}
	// a time the clock jumps over is moved forward, one that happens twice
	// is its first moment: the picker then shows which, as for the person's own
	spring := time.Date(2027, 3, 20, 12, 0, 0, 0, time.UTC)
	if got, want := SuggestedAt("2027-03-28 02:30", spring, berlin), time.Date(2027, 3, 28, 1, 30, 0, 0, time.UTC).Unix(); got != want {
		t.Errorf("gap: %d, want %d", got, want)
	}
	autumn := time.Date(2027, 10, 25, 12, 0, 0, 0, time.UTC)
	if got, want := SuggestedAt("2027-10-31 02:30", autumn, berlin), time.Date(2027, 10, 31, 0, 30, 0, 0, time.UTC).Unix(); got != want {
		t.Errorf("twice: %d, want %d", got, want)
	}
}

// A suggested time is not part of the message: it is not hashed, schedules
// nothing, only fills a view's picker while it is far enough ahead, and the
// assistant is told that the person presses Send later; a bad one is ignored
// and the draft is made anyway.
func TestDraftWithALaterWish(t *testing.T) {
	g, _ := berlinRig(t)
	plain := g.draft(alice, "Happy birthday!")
	if plain.Later || plain.Suggest != nil {
		t.Fatalf("no wish: %+v", plain)
	}
	v, err := g.m.CreateDraft(ctx(), DraftIn{To: alice, Text: "Happy birthday!", SuggestedTime: "2027-01-16 08:00"})
	if err != nil {
		t.Fatal(err)
	}
	if !v.Later || v.Suggest == nil || v.Suggest.At != time.Date(2027, 1, 16, 7, 0, 0, 0, time.UTC).Unix() ||
		v.Suggest.Local.Time != "08:00" || v.Suggest.Local.Date != "2027-01-16" || v.Suggest.Local.Offset != "+01:00" {
		t.Fatalf("suggestion: %+v %+v", v.Later, v.Suggest)
	}
	if a, b := g.action(plain.ID), g.action(v.ID); len(a.Fields) != len(b.Fields) || a.Field("text") != b.Field("text") {
		t.Fatalf("the suggestion is in the hashed fields: %v / %v", a.Fields, b.Fields)
	}
	l := i18n.New("en")
	card, window := draftText(l, v, true), draftText(l, v, false)
	if !strings.Contains(card, "Send later on the card") || !strings.Contains(card, "2027-01-16 08:00 UTC+01:00") ||
		!strings.Contains(window, "Send later in Halyard's window") || strings.Contains(window, "on the card") {
		t.Fatalf("texts:\n%s\n---\n%s", card, window)
	}
	// the card's picker and the window's start at the suggestion, named as the AI's (the window's sentence that it does
	// not take the time over is gone)
	if !strings.Contains(card, l.T("draft.suggest_used", "2027-01-16 08:00 UTC+01:00")) || strings.Contains(card, "does not fill in") ||
		!strings.Contains(window, l.T("draft.suggest_window", "2027-01-16 08:00 UTC+01:00")) || !strings.Contains(window, "Halyard's window") ||
		!strings.Contains(window, "shown there as your suggestion") || strings.Contains(window, "does not fill in") {
		t.Fatalf("the suggestion's sentence:\n%s\n---\n%s", card, window)
	}
	if strings.Contains(draftText(l, plain, true), "Send later") {
		t.Fatal("a draft without the wish speaks of Send later")
	}
	// the window and a card get it with the draft
	if op, err := g.m.Open(ctx(), v.ID, PlaceCard); err != nil || op.Suggest == nil || op.Suggest.At != v.Suggest.At {
		t.Fatalf("open: %+v %v", op, err)
	}
	// a bad or past suggestion: the wish stays, the picker is not filled
	for _, bad := range []string{"tomorrow at 9", "2027-01-15 07:00", "2027-03-01 09:00"} {
		w, err := g.m.CreateDraft(ctx(), DraftIn{To: bob, Text: "later", SuggestedTime: bad})
		if err != nil {
			t.Fatalf("%q refused the draft: %v", bad, err)
		}
		if !w.Later || w.Suggest != nil || !strings.Contains(draftText(l, w, true), "not used") {
			t.Fatalf("%q: %+v %+v", bad, w.Later, w.Suggest)
		}
		if err := g.m.Decline(ctx(), w.ID); err != nil {
			t.Fatal(err)
		}
	}
	// a suggestion that came too close no longer fills the picker
	g.setClock(v.Suggest.At - 60)
	if op, err := g.m.Open(ctx(), v.ID, PlaceWindow); err != nil || !op.Later || op.Suggest != nil {
		t.Fatalf("too close: %+v %v", op, err)
	}
	// the person may still press Send at once: that is their own press
	if out, err := g.approve(v.ID); err != nil || out.State != "sent" {
		t.Fatalf("Send: %+v %v", out, err)
	}
}

// Where there is no card (Claude Code, Claude projects), a draft the person
// wants later is never sent by a chat tool: send_whatsapp_message and the
// tool that sends without asking refuse it, by name, also when an identical
// draft without the wish waits and also for a suggestion that was not
// usable; the answer names Halyard's window.
func TestChatToolsNeverSendALaterDraft(t *testing.T) {
	g := newNoAskRig(t)
	g.noAskOn()
	accepted := func() (n int) {
		for _, k := range g.auditKinds() {
			if k == AuditAccepted || k == AuditNoAskSend {
				n++
			}
		}
		return n
	}
	before := accepted()
	v, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "Dinner at 8?", SuggestedTime: "2027-01-15 18:00"})
	if err != nil {
		t.Fatal(err)
	}
	if l := g.m.ChatLinesOf(v.ID); l == nil || l.Why != WhyLater || l.To != aliceTo {
		t.Fatalf("lines: %+v", l)
	}
	// refused; the answer gives schedule_whatsapp_message's lines (chatlater.go)
	if out := g.chatSend(v.ID, aliceTo, "Dinner at 8?", ""); out.Outcome != nil || out.Why != WhyLater || out.Draft != v.ID || out.Right == nil ||
		out.Right.GoesOut == "" || out.Error != ErrInChatWindow.Error() {
		t.Fatalf("send_whatsapp_message: %+v", out)
	}
	if out := g.noAskSend(aliceTo, "Dinner at 8?"); !refusedWith(out, ErrNoAskLater) || !strings.Contains(out.Error, "Halyard's window") {
		t.Fatalf("without asking: %+v", out)
	}
	g.draft("Alice", "Dinner at 8?") // the same message without the wish
	if out := g.chatSend(v.ID, aliceTo, "Dinner at 8?", ""); out.Outcome != nil || out.Why != WhyLater {
		t.Fatalf("with a twin: %+v", out)
	}
	if out := g.noAskSend(aliceTo, "Dinner at 8?"); !refusedWith(out, ErrNoAskLater) {
		t.Fatalf("without asking, with a twin: %+v", out)
	}
	w, err := g.m.CreateDraft(ctx(), DraftIn{To: bob, Text: "Lunch?", SuggestedTime: "soon"})
	if err != nil {
		t.Fatal(err)
	}
	if l := g.m.ChatLinesOf(w.ID); l == nil || l.Why != WhyLater {
		t.Fatalf("an unusable suggestion: %+v", l)
	}
	if out := g.noAskSend(bobTo, "Lunch?"); !refusedWith(out, ErrNoAskLater) {
		t.Fatalf("an unusable suggestion, without asking: %+v", out)
	}
	if g.sentCount() != 0 {
		t.Fatal("a chat tool sent a draft the person wants later")
	}
	if accepted() != before {
		t.Fatalf("a press was recorded: %v", g.auditKinds())
	}
	// the refusal in the person's language names the window too
	g.m.o.Lang = func() string { return "tr" }
	if out := g.noAskSend(bobTo, "Lunch?"); out.Outcome != nil || !strings.Contains(out.Error, "Halyard") || out.Error == ErrNoAskLater.Error() {
		t.Fatalf("Turkish: %+v", out)
	}
}

// wa_draft_status names a scheduled message by its draft, the stored
// message and its moment, never by its text; without ids it lists the
// scheduled and the missed ones too, and no longer the cancelled ones.
func TestStatusNamesScheduledMessages(t *testing.T) {
	g, _ := berlinRig(t)
	v := g.draft(alice, "a private line 4242")
	at := g.at(time.Hour)
	id := g.schedule(v.ID, at)
	w := g.draft(bob, "still waiting")
	st := g.m.Status(ctx(), nil)
	if len(st) != 2 {
		t.Fatalf("status: %+v", st)
	}
	var got DraftState
	for _, s := range st {
		if s.ID == v.ID {
			got = s
		}
	}
	if got.State != SchedScheduled || got.Schedule != id || got.SendAt != at {
		t.Fatalf("scheduled: %+v", got)
	}
	txt := statusText(i18n.New("en"), st)
	if !strings.Contains(txt, "scheduled message "+id) || !strings.Contains(txt, "2027-01-15 10:00 UTC+01:00") ||
		!strings.Contains(txt, w.ID) || strings.Contains(txt, "private line") || !strings.Contains(txt, "Halyard's window") {
		t.Fatalf("text:\n%s", txt)
	}
	// missed: still listed, as missed
	g.setClock(at + int64((ScheduleMaxLate + time.Minute).Seconds()))
	g.m.ClockTick(ctx())
	st = g.m.Status(ctx(), nil)
	found := false
	for _, s := range st {
		if s.ID == v.ID {
			found = s.State == SchedMissed && s.Schedule == id
		}
	}
	if !found || g.sentCount() != 0 {
		t.Fatalf("missed: %+v", st)
	}
	if a, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: id, Place: PlaceWindow}); err != nil || a.Outcome != SchedCancelled {
		t.Fatal(a, err)
	}
	for _, s := range g.m.Status(ctx(), nil) {
		if s.ID == v.ID {
			t.Fatalf("a cancelled message is still listed: %+v", s)
		}
	}
	// asked by id, it says how it ended
	if st := g.m.Status(ctx(), []string{v.ID}); len(st) != 1 || st[0].State != SchedCancelled {
		t.Fatalf("by id: %+v", st)
	}
}

// A card's Send now that the daemon refuses answers with a code, as a
// card's other acts do, so the card says why in the person's language.
func TestCardSendNowRefusalIsACode(t *testing.T) {
	g := newRig(t)
	v := g.draft(alice, "from the card")
	p, _ := g.prepareAt(v.ID, g.at(time.Hour), PlaceCard)
	out, err := g.m.Approve(ctx(), p)
	if err != nil || out.State != "scheduled" {
		t.Fatal(out, err)
	}
	r := g.row(out.Action)
	for in, want := range map[string]string{
		`{"id":"` + out.Action + `","hash":"` + r.hash + `","token":"` + strings.Repeat("B", 43) + `","place":"card"}`: "not_this_view",
		`{"id":"nothing","hash":"00","token":"x","place":"card"}`:                                                      "schedule_gone",
	} {
		resp := g.m.Call(ctx(), tools.ScheduleRestore, json.RawMessage(in))
		var a ScheduleAnswer
		if resp.IsError || json.Unmarshal([]byte(resp.Text), &a) != nil || a.Outcome != want {
			t.Fatalf("%s: %+v", in, resp)
		}
	}
	// the window still gets the error text
	if resp := g.m.Call(ctx(), tools.ScheduleRestore, json.RawMessage(`{"id":"nothing","place":"window"}`)); !resp.IsError {
		t.Fatalf("window: %+v", resp)
	}
	if g.sentCount() != 0 {
		t.Fatal("sent")
	}
}
