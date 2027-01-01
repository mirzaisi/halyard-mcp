package approval

// Send later after Claude's question (chatlater.go): schedule_whatsapp_message.
// Every check is in the daemon, and each test below fails without the check
// it names (docs/THREAT_MODEL.md T33). The rig's clock starts at 2027-01-15
// 08:00 UTC, a Friday, 09:00 in Berlin.

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"halyard/internal/i18n"
	"halyard/internal/tools"
)

// laterRig is the no-ask rig (Claude Code, approval in the chat on, Alice,
// Bob and a group on a readable list) with the computer in Berlin.
func laterRig(t *testing.T) *rig {
	t.Helper()
	g := newNoAskRig(t)
	g.berlin()
	return g
}

func (g *rig) berlin() {
	g.t.Helper()
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		g.t.Fatal(err)
	}
	g.m.o.Zone = func() *time.Location { return berlin }
}

// laterDraft is a draft the person wants at when ("YYYY-MM-DD HH:MM").
func (g *rig) laterDraft(to, text, when string) *View {
	g.t.Helper()
	v, err := g.m.CreateDraft(ctx(), DraftIn{To: to, Text: text, SuggestedTime: when})
	if err != nil {
		g.t.Fatal(err)
	}
	return v
}

func (g *rig) chatSchedule(to, text, goesOut string) InChatScheduleOut {
	g.t.Helper()
	return g.m.InChatSchedule(ctx(), InChatScheduleIn{To: to, Message: text, GoesOut: goesOut})
}

// scheduledRows is every stored schedule, any state.
func (g *rig) scheduledRows() []*schedRow {
	g.t.Helper()
	rs, err := loadRows(ctx(), g.db, []string{SchedScheduled, SchedSending, SchedSent, SchedNotSent, SchedUnknown, SchedMissed,
		SchedStopped, SchedCancelled, SchedChanged, SchedRestored})
	if err != nil {
		g.t.Fatal(err)
	}
	return rs
}

// laterAccepted are the presses recorded on send-later actions (the rig's
// own widening of the readable list is a press too).
func (g *rig) laterAccepted() []map[string]any {
	var out []map[string]any
	for _, f := range g.auditRows(AuditAccepted) {
		if f["kind"] == string(KindSendLater) {
			out = append(out, f)
		}
	}
	return out
}

// clockWay is how a goes_out line names Halyard's clock (native.go): the
// laterRig's sender cannot hand a message to WhatsApp. Switched off
// (NativeScheduling false) the line names no way, as before it existed.
var clockWay = func() string {
	if !NativeScheduling {
		return ""
	}
	return " - Halyard sends it; this computer must be on and awake then, with Halyard running"
}()

var evening = "Friday, 2027-01-15, 18:00 (CET, UTC+01:00)" + clockWay

// The draft's answer carries the moment in words; one call with the three
// lines the question showed stores the message through the present Send
// later press at place "chat_later", counts in the 20 an hour, and from then
// on it is any scheduled message: the clock sends it once at its moment.
func TestChatLaterSchedulesWithOnePress(t *testing.T) {
	g := laterRig(t)
	v := g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	at := time.Date(2027, 1, 15, 17, 0, 0, 0, time.UTC).Unix()
	l := g.m.ChatLinesOf(v.ID)
	if l == nil || l.Why != WhyLater || l.To != aliceTo || l.GoesOut != evening || l.Later != "" {
		t.Fatalf("lines: %+v", l)
	}
	out := g.chatSchedule(aliceTo, "Dinner at 8?", evening)
	if out.Error != "" || out.Outcome == nil || out.Outcome.State != "scheduled" || out.At != at || out.To != aliceTo || out.GoesOut != evening || out.Draft != v.ID {
		t.Fatalf("schedule: %+v", out)
	}
	rs := g.scheduledRows()
	if len(rs) != 1 || rs[0].state != SchedScheduled || rs[0].place != PlaceChatLater || rs[0].sendAt != at || rs[0].draft != v.ID || rs[0].proof != "" {
		t.Fatalf("rows: %+v", rs)
	}
	if g.sentCount() != 0 {
		t.Fatal("sent at the press")
	}
	// the draft ended: it is no longer waiting, and neither send tool finds it
	if g.m.ChatLinesOf(v.ID) != nil {
		t.Fatal("the draft still waits")
	}
	if st := g.m.Status(ctx(), []string{v.ID}); st[0].State != SchedScheduled || st[0].SendAt != at {
		t.Fatalf("status: %+v", st)
	}
	acc := g.laterAccepted()
	if len(acc) != 1 || acc[0]["place"] != PlaceChatLater || acc[0]["chat_to"] != aliceTo || acc[0]["client"] == nil {
		t.Fatalf("accepted: %v", acc)
	}
	if set := g.auditRows(AuditScheduleSet); len(set) != 1 || set[0]["place"] != PlaceChatLater || set[0]["send_at"] != float64(at) {
		t.Fatalf("schedule.set: %v", set)
	}
	if n, err := g.m.inChatCount(ctx()); err != nil || n != 1 {
		t.Fatalf("the hourly count: %d %v", n, err)
	}
	recs, err := g.m.InChatList(ctx())
	if err != nil || len(recs) == 0 || recs[0].Kind != "scheduled" || recs[0].To != aliceTo || recs[0].State != SchedScheduled ||
		recs[0].SendAt != at || recs[0].Local == nil || recs[0].Local.Time != "18:00" {
		t.Fatalf("list: %+v %v", recs, err)
	}
	// the window's list shows it like any other, and the window may cancel it
	if ls, err := g.m.ScheduleList(ctx()); err != nil || len(ls) != 1 {
		t.Fatalf("window list: %+v %v", ls, err)
	}
	g.setClock(at)
	g.m.ClockTick(ctx())
	g.m.ClockTick(ctx())
	if got := g.sentTexts(); len(got) != 1 || got[0] != "Dinner at 8?" {
		t.Fatalf("sent: %v", got)
	}
	if recs, _ := g.m.InChatList(ctx()); recs[0].State != "sent" {
		t.Fatalf("list after the send: %+v", recs[0])
	}
	// no row of the audit table holds the text
	rows, _ := g.db.QueryContext(ctx(), `SELECT detail FROM audit`)
	for rows.Next() {
		var d string
		_ = rows.Scan(&d)
		if strings.Contains(d, "Dinner") {
			t.Fatalf("text in the audit table: %s", d)
		}
	}
	rows.Close()
}

// Any difference between the three lines and the draft refuses: another
// time, another recipient line, another text. The answer gives the draft's
// right values, and nothing is stored.
func TestChatLaterRefusesWhatTheDraftIsNot(t *testing.T) {
	g := laterRig(t)
	v := g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	for _, bad := range []InChatScheduleIn{
		{To: aliceTo, Message: "Dinner at 8?", GoesOut: "Friday, 2027-01-15, 19:00 (CET, UTC+01:00)"},
		{To: aliceTo, Message: "Dinner at 8?", GoesOut: "Friday, 2027-01-15, 18:00"},
		{To: aliceTo, Message: "Dinner at 8?", GoesOut: "2027-01-15 18:00"},
		{To: aliceTo, Message: "Dinner at 8?", GoesOut: ""},
		{To: "Alice", Message: "Dinner at 8?", GoesOut: evening},
		{To: aliceTo, Message: "Dinner at 9?", GoesOut: evening},
		{To: aliceTo, Message: "Dinner at 8? ", GoesOut: evening},
	} {
		out := g.m.InChatSchedule(ctx(), bad)
		if out.Outcome != nil || out.Error != ErrChatLaterDiffers.Error() || out.Right == nil || out.Right.GoesOut != evening ||
			out.Right.To != aliceTo || out.Message == nil || *out.Message != "Dinner at 8?" || out.Draft != v.ID {
			t.Fatalf("%+v: %+v", bad, out)
		}
	}
	if len(g.scheduledRows()) != 0 || len(g.laterAccepted()) != 0 {
		t.Fatal("a different question scheduled")
	}
	// a draft without the wish is never scheduled by this tool, whatever the lines
	g2 := laterRig(t)
	w := g2.draft("Alice", "Dinner at 8?")
	if out := g2.chatSchedule(aliceTo, "Dinner at 8?", evening); out.Outcome != nil || out.Error != ErrChatLaterNotLater.Error() || out.Draft != w.ID {
		t.Fatalf("a draft without a time: %+v", out)
	}
	if out := g2.chatSchedule(aliceTo, "x", evening); out.Outcome != nil || out.Error != ErrChatLaterNotLater.Error() {
		t.Fatalf("nothing later waits: %+v", out)
	}
	if len(g2.scheduledRows()) != 0 {
		t.Fatal("a draft without a time was scheduled")
	}
}

// A draft the person changed in the window, or one the AI replaced, is not
// the one the question showed: nothing is scheduled.
func TestChatLaterChangedDraft(t *testing.T) {
	g := laterRig(t)
	v := g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	if a, err := g.edit(g.press(v.ID), "Dinner at 9?"); err != nil || a.Outcome != "edited" {
		t.Fatalf("edit: %+v %v", a, err)
	}
	if out := g.chatSchedule(aliceTo, "Dinner at 8?", evening); out.Outcome != nil || out.Error != ErrChatLaterWindow.Error() || out.Why != WhyEdited {
		t.Fatalf("changed by the person: %+v", out)
	}
	if out := g.chatSchedule(aliceTo, "Dinner at 9?", evening); out.Outcome != nil {
		t.Fatalf("the person's text through the question: %+v", out)
	}
	// replaced by the AI: the old lines name no waiting draft
	g2 := laterRig(t)
	old := g2.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	if _, err := g2.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "Dinner at 8?", SuggestedTime: "2027-01-15 19:00", Replaces: old.ID}); err != nil {
		t.Fatal(err)
	}
	out := g2.chatSchedule(aliceTo, "Dinner at 8?", evening)
	if out.Outcome != nil || out.Error != ErrChatLaterDiffers.Error() || out.Right == nil || !strings.Contains(out.Right.GoesOut, "19:00") {
		t.Fatalf("replaced: %+v", out)
	}
	if len(g.scheduledRows())+len(g2.scheduledRows()) != 0 {
		t.Fatal("a changed draft was scheduled")
	}
}

// The switch and the client are checked on every call, and again at the
// press: approval in the chat switched off, another client, an old version.
func TestChatLaterGates(t *testing.T) {
	g := laterRig(t)
	g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	for _, c := range []struct{ name, version string }{{"claude-ai", tools.InChatMinVersion}, {tools.InChatClient, "2.1.357"}, {tools.InChatClient, ""}} {
		g.m.o.ClientInfo = func(context.Context) (string, string) { return c.name, c.version }
		if out := g.chatSchedule(aliceTo, "Dinner at 8?", evening); out.Outcome != nil || out.Error != ErrInChatClient.Error() {
			t.Fatalf("%s %s: %+v", c.name, c.version, out)
		}
	}
	g.noAskClient()
	if _, err := g.m.InChatSet(ctx(), false); err != nil {
		t.Fatal(err)
	}
	if out := g.chatSchedule(aliceTo, "Dinner at 8?", evening); out.Outcome != nil || out.Error != ErrInChatOff.Error() {
		t.Fatalf("switched off: %+v", out)
	}
	if len(g.scheduledRows()) != 0 {
		t.Fatal("scheduled through a closed gate")
	}
	// at the press: a send-later action pressed at place "chat_later" after
	// the switch went off is refused before anything is looked up
	if _, err := g.m.Approve(ctx(), Press{ID: "any", Hash: "h", Token: "t", Place: PlaceChatLater, At: 1}); !errors.Is(err, ErrInChatOff) {
		t.Fatalf("press with the switch off: %v", err)
	}
}

// Place "chat_later" is reached only with the value InChatSchedule made: no
// view is handed one, a draft cannot be sent there, and a send-later action
// the window prepared cannot be pressed there.
func TestNothingElsePressesAtChatLater(t *testing.T) {
	g := laterRig(t)
	v := g.draft("Alice", "hi")
	if _, err := g.m.Open(ctx(), v.ID, PlaceChatLater); err == nil {
		t.Fatal("a view opened a draft at place chat_later")
	}
	p := g.press(v.ID)
	p.Place = PlaceChatLater
	if _, err := g.m.Approve(ctx(), p); !errors.Is(err, ErrWrongPlace) {
		t.Fatalf("a draft pressed at chat_later: %v", err)
	}
	w := g.draft(bob, "later")
	lp, _ := g.prepareAt(w.ID, g.at(time.Hour), PlaceWindow)
	lp.Place = PlaceChatLater
	if _, err := g.m.Approve(ctx(), lp); !errors.Is(err, ErrNotOpened) {
		t.Fatalf("the window's send-later action pressed at chat_later: %v", err)
	}
	if g.sentCount() != 0 || len(g.scheduledRows()) != 0 {
		t.Fatal("something went through")
	}
}

// The same call twice, also at once: the message is scheduled once; two
// equal waiting drafts: the newest is scheduled, the other ends as replaced.
func TestChatLaterOnce(t *testing.T) {
	g := laterRig(t)
	g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	newest := g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	var wg sync.WaitGroup
	outs := make([]InChatScheduleOut, 4)
	for i := range outs {
		wg.Add(1)
		go func() { defer wg.Done(); outs[i] = g.chatSchedule(aliceTo, "Dinner at 8?", evening) }()
	}
	wg.Wait()
	done := 0
	for _, o := range outs {
		if o.Outcome != nil && o.Outcome.State == "scheduled" {
			done++
			if o.Draft != newest.ID {
				t.Fatalf("scheduled %s, not the newest %s", o.Draft, newest.ID)
			}
		} else if o.Error != ErrChatLaterNone.Error() {
			t.Fatalf("the other calls: %+v", o)
		}
	}
	if rs := g.scheduledRows(); done != 1 || len(rs) != 1 {
		t.Fatalf("scheduled %d times, %d rows", done, len(rs))
	}
	if rep := g.auditRows(AuditReplaced); len(rep) != 2 { // the twin, and the draft the press took
		t.Fatalf("replaced rows: %v", rep)
	}
}

// Sending without asking never schedules: its tool refuses such a draft and
// cannot press a send-later action; this tool keeps asking.
func TestChatLaterWithSendingWithoutAskingOn(t *testing.T) {
	g := laterRig(t)
	g.noAskOn()
	g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	if out := g.noAskSend(aliceTo, "Dinner at 8?"); !refusedWith(out, ErrNoAskLater) {
		t.Fatalf("without asking: %+v", out)
	}
	if len(g.scheduledRows()) != 0 || len(g.laterAccepted()) != 0 {
		t.Fatal("sending without asking scheduled")
	}
	w := g.draft(bob, "later")
	lp, _ := g.prepareAt(w.ID, g.at(time.Hour), PlaceWindow)
	lp.Place = PlaceNoAsk
	if _, err := g.m.Approve(ctx(), lp); err == nil {
		t.Fatal("a send-later action pressed at place noask")
	}
	if out := g.chatSchedule(aliceTo, "Dinner at 8?", evening); out.Outcome == nil || out.Outcome.State != "scheduled" {
		t.Fatalf("schedule_whatsapp_message: %+v", out)
	}
}

// A restart between the question and the press: the draft died with the
// daemon, so nothing is scheduled. A restart after the press keeps it.
func TestChatLaterAcrossRestarts(t *testing.T) {
	g := laterRig(t)
	g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	g.restart()
	g.noAskClient()
	g.berlin()
	if out := g.chatSchedule(aliceTo, "Dinner at 8?", evening); out.Outcome != nil || out.Error != ErrChatLaterNone.Error() {
		t.Fatalf("after a restart: %+v", out)
	}
	if len(g.scheduledRows()) != 0 {
		t.Fatal("scheduled after a restart")
	}
	g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	if out := g.chatSchedule(aliceTo, "Dinner at 8?", evening); out.Outcome == nil || out.Outcome.State != "scheduled" {
		t.Fatalf("schedule: %+v", out)
	}
	g.restart()
	g.noAskClient()
	if err := g.m.RecoverSchedules(ctx()); err != nil {
		t.Fatal(err)
	}
	if rs := g.scheduledRows(); len(rs) != 1 || rs[0].state != SchedScheduled {
		t.Fatalf("after a restart: %+v", rs)
	}
	if recs, err := g.m.InChatList(ctx()); err != nil || recs[0].Kind != "scheduled" || recs[0].State != SchedScheduled {
		t.Fatalf("list after a restart: %+v %v", recs, err)
	}
}

// No goes_out line, and the draft waits in the window: a time a clock change
// skips or repeats, a file, no usable time. The moment is checked again at
// the call: 2 minutes to 14 days ahead.
func TestChatLaterOnlyAClearMoment(t *testing.T) {
	g := laterRig(t)
	g.setClock(time.Date(2027, 3, 20, 12, 0, 0, 0, time.UTC).Unix())
	gap := g.laterDraft("Alice", "spring", "2027-03-28 02:30")
	if l := g.m.ChatLinesOf(gap.ID); l == nil || l.Why != WhyLater || l.GoesOut != "" || l.Later != LaterClockChange {
		t.Fatalf("a skipped time: %+v", l)
	}
	if out := g.chatSchedule(aliceTo, "spring", ""); out.Outcome != nil || out.Why != LaterClockChange {
		t.Fatalf("schedule a skipped time: %+v", out)
	}
	g2 := laterRig(t)
	g2.setClock(time.Date(2027, 10, 25, 12, 0, 0, 0, time.UTC).Unix())
	tw := g2.laterDraft("Alice", "autumn", "2027-10-31 02:30")
	if l := g2.m.ChatLinesOf(tw.ID); l == nil || l.GoesOut != "" || l.Later != LaterClockChange {
		t.Fatalf("a time that happens twice: %+v", l)
	}
	// RFC 3339 runs through the same rule (review 098, m2): either moment of
	// a time that happens twice gets no line; another day's is clear
	for _, s := range []string{"2027-10-31T02:30:00+02:00", "2027-10-31T02:30:00+01:00"} {
		rfc := g2.laterDraft(bob, "autumn "+s, s)
		if l := g2.m.ChatLinesOf(rfc.ID); l == nil || l.GoesOut != "" || l.Later != LaterClockChange {
			t.Fatalf("RFC 3339 %s: %+v", s, l)
		}
	}
	// a fresh rig: at most 3 drafts wait from the chat at once
	g5 := laterRig(t)
	g5.setClock(time.Date(2027, 10, 25, 12, 0, 0, 0, time.UTC).Unix())
	rfc := g5.laterDraft(bob, "autumn", "2027-10-30T02:30:00+02:00")
	if l := g5.m.ChatLinesOf(rfc.ID); l == nil || l.GoesOut != "Saturday, 2027-10-30, 02:30 (CEST, UTC+02:00)"+clockWay {
		t.Fatalf("RFC 3339: %+v", l)
	}
	// an offset that is not the computer's at that moment is no usable time
	z := g5.laterDraft(bob, "zulu", "2027-10-30T02:30:00Z")
	if l := g5.m.ChatLinesOf(z.ID); l == nil || l.GoesOut != "" || l.Later != LaterNoTime {
		t.Fatalf("RFC 3339 Z: %+v", l)
	}
	g3 := laterRig(t)
	none := g3.laterDraft("Alice", "whenever", "soon")
	if l := g3.m.ChatLinesOf(none.ID); l == nil || l.GoesOut != "" || l.Later != LaterNoTime {
		t.Fatalf("no time: %+v", l)
	}
	if out := g3.chatSchedule(aliceTo, "whenever", ""); out.Outcome != nil || out.Why != LaterNoTime || out.Draft != none.ID {
		t.Fatalf("schedule without a time: %+v", out)
	}
	// the question waited until its moment had passed: nothing is stored or
	// sent, the draft waits on
	g4 := laterRig(t)
	v := g4.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	g4.setClock(time.Date(2027, 1, 15, 17, 0, 0, 0, time.UTC).Unix())
	if out := g4.chatSchedule(aliceTo, "Dinner at 8?", evening); out.Outcome != nil || out.Error != ErrChatLaterTime.Error() || out.Draft != v.ID {
		t.Fatalf("too close: %+v", out)
	}
	if len(g4.scheduledRows()) != 0 || g4.m.ChatLinesOf(v.ID) == nil {
		t.Fatal("too close: stored, or the draft ended")
	}
	// Allow half a minute before the moment the question showed: it counts
	near := laterRig(t)
	near.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	near.setClock(time.Date(2027, 1, 15, 16, 59, 30, 0, time.UTC).Unix())
	if out := near.chatSchedule(aliceTo, "Dinner at 8?", evening); out.Outcome == nil || out.Outcome.State != "scheduled" || len(near.scheduledRows()) != 1 {
		t.Fatalf("half a minute before: %+v", out)
	}
}

// Review 098, M1: Settings' list says "sent" only when Send now really sent
// the message; a Send now that was not sent shows the state the stored
// schedule went back to.
func TestInChatListSendNowOutcome(t *testing.T) {
	g := laterRig(t)
	g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	if out := g.chatSchedule(aliceTo, "Dinner at 8?", evening); out.Outcome == nil || out.Outcome.State != "scheduled" {
		t.Fatalf("schedule: %+v", out)
	}
	id := g.scheduledRows()[0].id
	state := func() string {
		t.Helper()
		recs, err := g.m.InChatList(ctx())
		if err != nil || len(recs) == 0 || recs[0].Kind != "scheduled" {
			t.Fatalf("list: %+v %v", recs, err)
		}
		return recs[0].State
	}
	g.conn = false
	dv := g.restore(id)
	if st := state(); st != SchedRestored {
		t.Fatalf("Send now pressed: %s", st)
	}
	if out, err := g.m.Approve(ctx(), windowPress(dv)); err != nil || out.State != "not_sent" {
		t.Fatal(out, err)
	}
	if st := state(); st != SchedScheduled {
		t.Fatalf("Send now not sent: %s", st)
	}
	g.conn = true
	if out, err := g.m.Approve(ctx(), windowPress(g.restore(id))); err != nil || out.State != "sent" {
		t.Fatal(out, err)
	}
	if st := state(); st != "sent" {
		t.Fatalf("Send now sent: %s", st)
	}
}

// Review 098, m1: the answer was lost and the AI asks again with a new
// draft: the same message to the same chat for the same moment is not
// stored twice. The person's own Send later in the window stays free to.
func TestChatLaterNoSecondIdentical(t *testing.T) {
	g := laterRig(t)
	g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	if out := g.chatSchedule(aliceTo, "Dinner at 8?", evening); out.Outcome == nil || out.Outcome.State != "scheduled" {
		t.Fatalf("schedule: %+v", out)
	}
	again := g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	out := g.chatSchedule(aliceTo, "Dinner at 8?", evening)
	if out.Outcome != nil || out.Error != ErrChatLaterAlready.Error() || out.Draft != again.ID {
		t.Fatalf("the second: %+v", out)
	}
	if rs := g.scheduledRows(); len(rs) != 1 || len(g.laterAccepted()) != 1 {
		t.Fatalf("stored twice: %d rows", len(rs))
	}
	if g.m.ChatLinesOf(again.ID) == nil {
		t.Fatal("the second draft no longer waits")
	}
	// another moment or another text is another message
	other := g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:30")
	if out := g.chatSchedule(aliceTo, "Dinner at 8?", g.m.ChatLinesOf(other.ID).GoesOut); out.Outcome == nil || out.Outcome.State != "scheduled" {
		t.Fatalf("another moment: %+v", out)
	}
	// the person's own Send later in the window may repeat it
	lp, _ := g.prepareAt(again.ID, time.Date(2027, 1, 15, 17, 0, 0, 0, time.UTC).Unix(), PlaceWindow)
	if o, err := g.m.Approve(ctx(), lp); err != nil || o.State != "scheduled" {
		t.Fatalf("the window: %+v %v", o, err)
	}
	if rs := g.scheduledRows(); len(rs) != 3 {
		t.Fatalf("rows: %d", len(rs))
	}
}

// otherChat makes waiting draft id go to Bob while its lines still read as
// Alice's: what a name changed between two drafts would leave.
func (g *rig) otherChat(id string) {
	g.t.Helper()
	g.m.mu.Lock()
	defer g.m.mu.Unlock()
	p := g.m.pending[id]
	if p == nil || p.act.Field("recipient") != alice {
		g.t.Fatalf("draft %s", id)
	}
	p.act.Fields[1] = bob
}

// Review 098, m8: waiting drafts with equal lines count as the same message
// only when they go to the same chat; otherwise which chat the question
// meant is not clear: nothing is sent or scheduled, none ends as replaced,
// and they wait in the window (reason "name").
func TestTwinsOfAnotherChatWaitInTheWindow(t *testing.T) {
	g := laterRig(t)
	g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	g.otherChat(g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00").ID)
	if out := g.chatSchedule(aliceTo, "Dinner at 8?", evening); out.Outcome != nil || out.Error != ErrChatLaterWindow.Error() || out.Why != WhyName {
		t.Fatalf("schedule: %+v", out)
	}
	if len(g.scheduledRows()) != 0 || len(g.laterAccepted()) != 0 || len(g.auditRows(AuditReplaced)) != 0 {
		t.Fatal("scheduled, or a twin ended")
	}
	g2 := laterRig(t)
	first := g2.draft("Alice", "hi")
	g2.otherChat(g2.draft("Alice", "hi").ID)
	if out := g2.chatSend(first.ID, aliceTo, "hi", ""); out.Outcome != nil || out.Error != ErrInChatWindow.Error() || out.Why != WhyName {
		t.Fatalf("send: %+v", out)
	}
	if g2.sentCount() != 0 || len(g2.auditRows(AuditReplaced)) != 0 {
		t.Fatal("sent, or a twin ended")
	}
}

// A draft with a file has no goes_out line: the question has no row for it.
func TestChatLaterNoFile(t *testing.T) {
	g := laterRig(t)
	p := &pending{act: &Action{Kind: KindSend, Fields: []string{"s", alice, "hi", "a.pdf", "application/pdf", "3", "abc", "", "0"}}, later: true,
		suggestAt: g.at(time.Hour), suggestClear: true}
	if line, why := g.m.goesOut(p); line != "" || why != LaterFile {
		t.Fatalf("file: %q %q", line, why)
	}
}

// send_whatsapp_message refuses a draft with a time and names the new tool
// with its lines; the weekday of goes_out is in Halyard's language.
func TestSendNamesTheScheduleTool(t *testing.T) {
	g := laterRig(t)
	v := g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	out := g.chatSend(v.ID, aliceTo, "Dinner at 8?", "")
	if out.Outcome != nil || out.Why != WhyLater || out.Right == nil || out.Right.GoesOut != evening || out.Message == nil || *out.Message != "Dinner at 8?" {
		t.Fatalf("send_whatsapp_message: %+v", out)
	}
	tr := i18n.New("tr")
	if got := laterLine(tr, time.Unix(time.Date(2027, 1, 15, 17, 0, 0, 0, time.UTC).Unix(), 0), mustZone(t, "Europe/Berlin")); got != tr.T("day.5")+", 2027-01-15, 18:00 (CET, UTC+01:00)" {
		t.Fatalf("Turkish: %q", got)
	}
	// right to left: the weekday after the zone (review 098, m3)
	ar := i18n.New("ar")
	if got := laterLine(ar, time.Unix(time.Date(2027, 1, 15, 17, 0, 0, 0, time.UTC).Unix(), 0), mustZone(t, "Europe/Berlin")); got != "2027-01-15, 18:00 (CET, UTC+01:00), "+ar.T("day.5") {
		t.Fatalf("Arabic: %q", got)
	}
}

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}
