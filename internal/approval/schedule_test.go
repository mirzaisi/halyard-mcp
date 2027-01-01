package approval

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	_ "time/tzdata" // the zones of the summer time tests, also where the system has none

	"halyard/internal/archive"
	"halyard/internal/tools"
)

// Send later (schedule.go). Every test uses the fake sender, made-up numbers
// and a clock the test moves (g.clk is the wall clock the manager reads).

// prepareAt opens draft id at place and asks for a send-later action at at,
// naming the way the view showed for that moment, as the window and the
// card do (WhatsApp's way is taken only when named: native.go pressWay);
// it returns the press that view would make on it.
func (g *rig) prepareAt(id string, at int64, place string) (Press, *View) {
	g.t.Helper()
	op := g.openAt(id, place)
	way := ""
	if g.m.ScheduleWay(ctx(), id, "", at, "") == WayWhatsApp {
		way = WayWhatsApp
	}
	v, err := g.m.SchedulePrepare(ctx(), ScheduleIn{ID: id, Hash: op.Hash, Token: op.Token, Place: place, At: at, Way: way})
	if err != nil {
		g.t.Fatalf("prepare %s: %v", id, err)
	}
	if v.Kind != KindSendLater || v.Token == "" || v.SendAt != at || v.Local == nil {
		g.t.Fatalf("prepare gave %+v", v)
	}
	return laterPressOf(v, place), v
}

func laterPressOf(v *View, place string) Press {
	p := Press{ID: v.ID, Hash: v.Hash, Token: v.Token, Place: place, At: v.SendAt}
	if place == PlaceCard {
		p.Shown = &Shown{Recipient: v.Recipient, Name: v.Name, Text: v.Text, FileSHA256: v.FileSHA256, MentionAll: v.MentionAll}
		for _, mv := range v.Mentions {
			p.Shown.Mentions = append(p.Shown.Mentions, mv.JID)
		}
	}
	return p
}

// schedule presses Send later on draft id in the window for at and returns
// the stored schedule's id.
func (g *rig) schedule(id string, at int64) string {
	g.t.Helper()
	p, _ := g.prepareAt(id, at, PlaceWindow)
	out, err := g.m.Approve(ctx(), p)
	if err != nil || out.State != "scheduled" || out.At != at {
		g.t.Fatalf("schedule %s: %+v %v", id, out, err)
	}
	return out.Action
}

func (g *rig) row(id string) *schedRow {
	g.t.Helper()
	r, err := loadRow(ctx(), g.db, id)
	if err != nil {
		g.t.Fatalf("row %s: %v", id, err)
	}
	return r
}

func (g *rig) sentTexts() []string {
	g.send.mu.Lock()
	defer g.send.mu.Unlock()
	var out []string
	for _, s := range g.send.sent {
		out = append(out, s.Text)
	}
	return out
}

func (g *rig) auditRows(kind string) []map[string]any {
	g.t.Helper()
	rows, err := g.db.QueryContext(ctx(), `SELECT detail FROM audit WHERE kind = ? ORDER BY id`, kind)
	if err != nil {
		g.t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var d string
		var f map[string]any
		if rows.Scan(&d) == nil && json.Unmarshal([]byte(d), &f) == nil {
			out = append(out, f)
		}
	}
	return out
}

func (g *rig) at(d time.Duration) int64 { return g.clk.now().Add(d).Unix() }

func (g *rig) setClock(unix int64) {
	g.clk.mu.Lock()
	g.clk.t = time.Unix(unix, 0)
	g.clk.mu.Unlock()
}

// The press stores the message with its moment in the hash and ends the
// draft; the clock sends it once at its moment, and never again: not on the
// next tick, not with the clock set back, not after a restart.
func TestScheduleSendsOnceAtItsMoment(t *testing.T) {
	g := newRig(t)
	v := g.draft(alice, "See you at nine")
	at := g.at(10 * time.Minute)
	id := g.schedule(v.ID, at)
	if r := g.row(id); r.state != SchedScheduled || r.place != PlaceWindow || r.draft != v.ID || r.sendAt != at {
		t.Fatalf("row: %+v", r)
	}
	// the draft ended: a press on it now sends nothing, and it is no longer listed
	if _, err := g.m.Approve(ctx(), Press{ID: v.ID, Hash: v.Hash, Token: "x", Place: PlaceWindow}); !errors.Is(err, ErrScheduled) {
		t.Fatalf("press on the scheduled draft: %v", err)
	}
	for _, l := range g.m.List(ctx()) {
		t.Fatalf("listed: %+v", l)
	}
	if st := g.m.Status(ctx(), []string{v.ID}); st[0].State != SchedScheduled || st[0].Schedule != id || st[0].SendAt != at {
		t.Fatalf("status: %+v", st)
	}
	g.m.ClockTick(ctx())
	g.setClock(at - 1)
	g.m.ClockTick(ctx())
	if g.sentCount() != 0 {
		t.Fatal("sent before its moment")
	}
	g.setClock(at)
	g.m.ClockTick(ctx())
	g.m.ClockTick(ctx())
	if got := g.sentTexts(); len(got) != 1 || got[0] != "See you at nine" {
		t.Fatalf("sent: %v", got)
	}
	g.setClock(at - 3600) // the clock set back an hour
	g.m.ClockTick(ctx())
	g.setClock(at + 60)
	g.m.ClockTick(ctx())
	g.restart()
	if err := g.m.RecoverSchedules(ctx()); err != nil {
		t.Fatal(err)
	}
	g.m.ClockTick(ctx())
	if g.sentCount() != 1 {
		t.Fatalf("sent %d times", g.sentCount())
	}
	r := g.row(id)
	if r.state != SchedSent || r.fields.Valid || r.file != nil || r.saved.Valid {
		t.Fatalf("a sent row keeps its content: %+v", r)
	}
	if st := g.m.Status(ctx(), []string{v.ID}); st[0].State != SchedSent {
		t.Fatalf("status after: %+v", st)
	}
	// the audit table: who scheduled it, the clock's claim, the outcome; never the text
	var all []string
	rows, _ := g.db.QueryContext(ctx(), `SELECT kind, detail FROM audit ORDER BY id`)
	for rows.Next() {
		var k, d string
		_ = rows.Scan(&k, &d)
		if strings.Contains(d, "nine") {
			t.Fatalf("text in the audit table: %s %s", k, d)
		}
		all = append(all, k)
	}
	rows.Close()
	set := g.auditRows(AuditScheduleSet)
	if len(set) != 1 || set[0]["place"] != PlaceWindow || set[0]["draft"] != v.ID || set[0]["send_at"] != float64(at) {
		t.Fatalf("schedule.set: %v", set)
	}
	acc := g.auditRows(AuditAccepted)
	if len(acc) != 2 || acc[0]["place"] != PlaceWindow || acc[1]["place"] != PlaceClock || acc[1]["action"] != id {
		t.Fatalf("accepted rows: %v (%v)", acc, all)
	}
	if s := g.auditRows(AuditSent); len(s) != 1 || s[0]["action"] != id {
		t.Fatalf("sent rows: %v", s)
	}
}

// Stopping and starting Halyard before the moment, after it, and in the
// middle of a send: it goes out once, and a send that was under way when
// Halyard stopped is "unknown" and never sent again by itself.
func TestScheduleAcrossRestarts(t *testing.T) {
	g := newRig(t)
	v := g.draft(alice, "before")
	at := g.at(5 * time.Minute)
	id := g.schedule(v.ID, at)
	g.restart() // before the moment
	if err := g.m.RecoverSchedules(ctx()); err != nil {
		t.Fatal(err)
	}
	g.setClock(at + 30)
	g.m.ClockTick(ctx())
	if g.sentCount() != 1 || g.row(id).state != SchedSent {
		t.Fatalf("after a restart before: %d %s", g.sentCount(), g.row(id).state)
	}

	// a crash while the send is under way: the sender takes the message and
	// blocks; Halyard "stops" (a new manager on a new handle of the store)
	v2 := g.draft(alice, "during")
	at2 := g.at(5 * time.Minute)
	id2 := g.schedule(v2.ID, at2)
	g.setClock(at2)
	block := make(chan struct{})
	g.send.block = block
	old := g.m
	done := make(chan struct{})
	go func() { old.ClockTick(ctx()); close(done) }()
	for g.send.calls.Load() < 2 {
		time.Sleep(time.Millisecond)
	}
	if r := g.row(id2); r.state != SchedSending {
		t.Fatalf("not claimed before the send: %s", r.state)
	}
	oldDB := g.db
	g.open()
	g.m = g.manager()
	if err := g.m.Recover(ctx()); err != nil {
		t.Fatal(err)
	}
	if err := g.m.RecoverSchedules(ctx()); err != nil {
		t.Fatal(err)
	}
	if r := g.row(id2); r.state != SchedUnknown || r.reason != SchedCrash {
		t.Fatalf("after the crash: %+v", r)
	}
	if u := g.auditRows(AuditUnknown); len(u) != 1 || u[0]["action"] != id2 {
		t.Fatalf("unknown rows: %v", u)
	}
	g.send.block = nil
	for range 3 {
		g.m.ClockTick(ctx())
		g.clk.add(time.Minute)
	}
	if n := g.send.calls.Load(); n != 2 {
		t.Fatalf("the new run sent again: %d calls", n)
	}
	close(block)
	<-done
	oldDB.Close()
	if g.row(id2).state != SchedUnknown {
		t.Fatalf("the old run's late outcome changed the row: %s", g.row(id2).state)
	}
	if n := g.send.calls.Load(); n != 2 {
		t.Fatalf("calls: %d", n)
	}
	// it is offered, never sent by itself: the window lists it
	ls, err := g.m.ScheduleList(ctx())
	if err != nil || len(ls) != 1 || ls[0].ID != id2 || ls[0].State != SchedUnknown {
		t.Fatalf("list: %+v %v", ls, err)
	}
	if g.m.ScheduleNeeds(ctx()) != 1 {
		t.Fatal("an unknown outcome does not count as needing the person")
	}
}

// A cancel in the same instant as the moment: either the cancel wins and
// nothing goes out, or the send wins and the cancel says so; never both,
// never twice.
func TestScheduleCancelInTheSameInstant(t *testing.T) {
	g := newRig(t)
	sent, cancelled := 0, 0
	for i := range 30 {
		v := g.draft(alice, fmt.Sprintf("race %d", i))
		at := g.at(3 * time.Minute)
		id := g.schedule(v.ID, at)
		g.setClock(at)
		before := g.sentCount()
		var wg sync.WaitGroup
		var ans *ScheduleAnswer
		var cerr error
		wg.Add(2)
		go func() { defer wg.Done(); g.m.ClockTick(ctx()) }()
		go func() {
			defer wg.Done()
			ans, cerr = g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: id, Place: PlaceWindow})
		}()
		wg.Wait()
		if cerr != nil {
			t.Fatal(cerr)
		}
		n := g.sentCount() - before
		switch ans.Outcome {
		case SchedCancelled:
			cancelled++
			if n != 0 || g.row(id).state != SchedCancelled {
				t.Fatalf("cancelled and sent: %d %s", n, g.row(id).state)
			}
		case SchedSending, SchedSent:
			sent++
			if n != 1 || ans.Detail == "" {
				t.Fatalf("send won but %d went out (%+v)", n, ans)
			}
		default:
			t.Fatalf("answer: %+v", ans)
		}
		g.m.ClockTick(ctx())
		if g.sentCount()-before != n {
			t.Fatal("sent again after the race")
		}
	}
	t.Logf("cancel won %d, send won %d", cancelled, sent)

	// a cancel that comes while the message is being sent says so, and the
	// send goes on once
	v := g.draft(alice, "while sending")
	at := g.at(3 * time.Minute)
	id := g.schedule(v.ID, at)
	g.setClock(at)
	block := make(chan struct{})
	g.send.block = block
	calls := g.send.calls.Load()
	done := make(chan struct{})
	go func() { g.m.ClockTick(ctx()); close(done) }()
	for g.send.calls.Load() == calls {
		time.Sleep(time.Millisecond)
	}
	ans, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: id, Place: PlaceWindow})
	if err != nil || ans.Outcome != SchedSending || !strings.Contains(ans.Detail, "may already have arrived") {
		t.Fatalf("cancel while sending: %+v %v", ans, err)
	}
	before := g.sentCount()
	close(block)
	<-done
	g.send.block = nil
	if g.sentCount() != before+1 || g.row(id).state != SchedSent {
		t.Fatalf("after: %d %s", g.sentCount()-before, g.row(id).state)
	}
	if ans, _ := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: id, Place: PlaceWindow}); ans.Outcome != SchedSent {
		t.Fatalf("cancel after the send: %+v", ans)
	}
}

// Twenty messages due within one minute go out once each; a twenty-first
// cannot be scheduled.
func TestScheduleTwentyInOneMinute(t *testing.T) {
	g := newRig(t)
	base := g.at(10 * time.Minute)
	var ids []string
	for i := range MaxScheduled {
		v := g.draft(alice, fmt.Sprintf("message %02d", i))
		ids = append(ids, g.schedule(v.ID, base+int64(i*3)))
	}
	v := g.draft(alice, "one too many")
	op := g.press(v.ID)
	if _, err := g.m.SchedulePrepare(ctx(), ScheduleIn{ID: v.ID, Hash: op.Hash, Token: op.Token, Place: PlaceWindow, At: base}); !errors.Is(err, ErrScheduleFull) {
		t.Fatalf("21st: %v", err)
	}
	g.setClock(base + 60)
	g.m.ClockTick(ctx())
	g.m.ClockTick(ctx())
	got := g.sentTexts()
	if len(got) != MaxScheduled {
		t.Fatalf("sent %d: %v", len(got), got)
	}
	seen := map[string]bool{}
	for _, s := range got {
		if seen[s] {
			t.Fatalf("twice: %s", s)
		}
		seen[s] = true
	}
	for _, id := range ids {
		if g.row(id).state != SchedSent {
			t.Fatalf("%s: %s", id, g.row(id).state)
		}
	}
	// the place is free again
	if _, err := g.m.SchedulePrepare(ctx(), ScheduleIn{ID: v.ID, Hash: op.Hash, Token: op.Token, Place: PlaceWindow, At: g.at(10 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
}

// A new time on a missed one makes it scheduled again, so it counts toward
// MaxScheduled like a new one: refused at the prepare when 20 are scheduled,
// and again in the store's transaction when the 20th came between the
// prepare and the press. A new time on one still scheduled only moves it.
func TestScheduleNewTimeKeepsTheCap(t *testing.T) {
	g := newRig(t)
	missed := g.schedule(g.draft(alice, "missed").ID, g.at(10*time.Minute))
	g.clk.add(time.Hour)
	g.m.ClockTick(ctx())
	if g.row(missed).state != SchedMissed {
		t.Fatalf("not missed: %s", g.row(missed).state)
	}
	base := g.at(time.Hour)
	var ids []string
	for i := range MaxScheduled - 1 {
		ids = append(ids, g.schedule(g.draft(alice, fmt.Sprintf("cap %02d", i)).ID, base+int64(i)))
	}
	// 19 scheduled: the new time is prepared, then the 20th comes first
	nv, err := g.m.SchedulePrepare(ctx(), ScheduleIn{Schedule: missed, Hash: g.row(missed).hash, Place: PlaceWindow, At: base})
	if err != nil {
		t.Fatal(err)
	}
	ids = append(ids, g.schedule(g.draft(alice, "the 20th").ID, base+100))
	if out, err := g.m.Approve(ctx(), laterPressOf(nv, PlaceWindow)); err == nil && out.State == "scheduled" {
		t.Fatalf("a 21st by a new time at the press: %+v", out)
	}
	if n, _ := g.m.countScheduled(ctx(), g.db); n != MaxScheduled || g.row(missed).state != SchedMissed {
		t.Fatalf("scheduled %d, missed row %s", n, g.row(missed).state)
	}
	// 20 scheduled: refused at the prepare
	if _, err := g.m.SchedulePrepare(ctx(), ScheduleIn{Schedule: missed, Hash: g.row(missed).hash, Place: PlaceWindow, At: base}); !errors.Is(err, ErrScheduleFull) {
		t.Fatalf("a 21st by a new time: %v", err)
	}
	// a scheduled one moves even with 20 scheduled
	mv, err := g.m.SchedulePrepare(ctx(), ScheduleIn{Schedule: ids[0], Hash: g.row(ids[0]).hash, Place: PlaceWindow, At: base + 600})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := g.m.Approve(ctx(), laterPressOf(mv, PlaceWindow)); err != nil || out.State != "scheduled" {
		t.Fatal(out, err)
	}
	// one cancelled: the missed one gets its new time
	if a, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: ids[1], Place: PlaceWindow}); err != nil || a.Outcome != SchedCancelled {
		t.Fatal(a, err)
	}
	nv, err = g.m.SchedulePrepare(ctx(), ScheduleIn{Schedule: missed, Hash: g.row(missed).hash, Place: PlaceWindow, At: base})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := g.m.Approve(ctx(), laterPressOf(nv, PlaceWindow)); err != nil || out.State != "scheduled" {
		t.Fatal(out, err)
	}
	if n, _ := g.m.countScheduled(ctx(), g.db); n != MaxScheduled {
		t.Fatalf("scheduled %d", n)
	}
}

// The clock and the lists read no stored file (it can be 16 MiB); the file
// is read when the message is sent, and goes out as it was frozen.
func TestScheduleFileReadOnlyToSend(t *testing.T) {
	g := newRig(t)
	pdf := []byte("%PDF-1.7 later report")
	v, err := g.m.CreateDraft(ctx(), DraftIn{To: alice, Text: "the report", FileName: "report.pdf", FilePath: `C:\Users\Example\Documents\report.pdf`, File: pdf})
	if err != nil {
		t.Fatal(err)
	}
	at := g.at(10 * time.Minute)
	id := g.schedule(v.ID, at)
	if r := g.row(id); !bytes.Equal(r.file, pdf) {
		t.Fatalf("stored file: %q", r.file)
	}
	rows, err := loadRows(ctx(), g.db, openStates)
	if err != nil || len(rows) != 1 || rows[0].file != nil {
		t.Fatalf("the list read the file: %v %+v", err, rows)
	}
	list, err := g.m.ScheduleList(ctx())
	if err != nil || len(list) != 1 || list[0].FileName != "report.pdf" || list[0].FileSize != int64(len(pdf)) || list[0].FileSHA256 != v.FileSHA256 {
		t.Fatalf("list: %+v %v", list, err)
	}
	g.m.ClockTick(ctx()) // not due: nothing
	if g.sentCount() != 0 {
		t.Fatal("sent early")
	}
	g.setClock(at)
	g.m.ClockTick(ctx())
	if g.sentCount() != 1 || g.row(id).state != SchedSent {
		t.Fatalf("sent %d, row %s", g.sentCount(), g.row(id).state)
	}
	if s := g.send.sent[0]; !bytes.Equal(s.File, pdf) || s.FileName != "report.pdf" || s.Text != "the report" {
		t.Fatalf("sent file: %q %q", s.FileName, s.File)
	}
}

// Two daemons on the same store (two handles, each with its own writer):
// each message is claimed by one of them only.
func TestScheduleTwoDaemons(t *testing.T) {
	g := newRig(t)
	at := g.at(5 * time.Minute)
	for i := range 6 {
		g.schedule(g.draft(alice, fmt.Sprintf("two %d", i)).ID, at)
	}
	db2, err := archive.Open(g.path, g.key, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	first := g.db
	g.db = db2
	m2 := g.manager()
	g.db = first
	g.setClock(at)
	var wg sync.WaitGroup
	for _, m := range []*Manager{g.m, m2, g.m, m2} {
		wg.Add(1)
		go func() { defer wg.Done(); m.ClockTick(ctx()) }()
	}
	wg.Wait()
	if got := g.sentTexts(); len(got) != 6 {
		t.Fatalf("sent %d: %v", len(got), got)
	}
	if n := len(g.auditRows(AuditAccepted)); n != 12 { // 6 presses, 6 claims
		t.Fatalf("accepted rows: %d", n)
	}
}

// Time itself: the computer asleep past the moment (just inside and just
// outside the allowed delay), the clock moved either way.
func TestScheduleLateAndClockMoves(t *testing.T) {
	g := newRig(t)
	// just inside: 4 minutes 59 seconds late, it still goes out
	v := g.draft(alice, "inside")
	at := g.at(5 * time.Minute)
	in := g.schedule(v.ID, at)
	g.setClock(at + int64((ScheduleMaxLate - time.Second).Seconds()))
	g.m.ClockTick(ctx())
	if g.row(in).state != SchedSent {
		t.Fatalf("just inside: %s", g.row(in).state)
	}
	// just outside: one second more than 5 minutes, it is missed and offered
	v = g.draft(alice, "outside")
	at = g.at(5 * time.Minute)
	out := g.schedule(v.ID, at)
	g.setClock(at + int64(ScheduleMaxLate.Seconds()) + 1)
	g.m.ClockTick(ctx())
	if r := g.row(out); r.state != SchedMissed || r.reason != SchedLate || !r.fields.Valid {
		t.Fatalf("just outside: %+v", r)
	}
	if g.sentCount() != 1 || g.m.ScheduleNeeds(ctx()) != 1 {
		t.Fatalf("sent %d, needs %d", g.sentCount(), g.m.ScheduleNeeds(ctx()))
	}
	// the clock set back before the moment: nothing until the moment comes
	// again on the clock, then once
	v = g.draft(alice, "back")
	at = g.at(30 * time.Minute)
	back := g.schedule(v.ID, at)
	g.setClock(at - 7200)
	g.m.ClockTick(ctx())
	if g.row(back).state != SchedScheduled {
		t.Fatal("the clock set back ended it")
	}
	g.setClock(at + 10)
	g.m.ClockTick(ctx())
	// the clock set forward far past the moment: never sent by itself
	v = g.draft(alice, "forward")
	at = g.at(30 * time.Minute)
	fwd := g.schedule(v.ID, at)
	g.setClock(at + 86400)
	g.m.ClockTick(ctx())
	if g.row(back).state != SchedSent || g.row(fwd).state != SchedMissed {
		t.Fatalf("back %s, forward %s", g.row(back).state, g.row(fwd).state)
	}
	if got := g.sentTexts(); len(got) != 2 || got[1] != "back" {
		t.Fatalf("sent: %v", got)
	}
}

// Summer time: a time that does not exist that day is moved forward and
// says so; one that happens twice gives both moments; the stored moment is
// absolute, so the list shows it in the computer's zone now, also after a
// change of time zone, and it goes out at that moment.
func TestScheduleSummerTimeAndZones(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	r, err := ResolveLocal("2027-03-28", "02:30", berlin) // the clock jumps from 02:00 to 03:00
	if err != nil || !r.Gap || r.Twice || len(r.Choices) != 1 || r.Choices[0].Local.Time != "03:30" || r.Choices[0].Local.Offset != "+02:00" ||
		r.Choices[0].At != time.Date(2027, 3, 28, 1, 30, 0, 0, time.UTC).Unix() {
		t.Fatalf("gap: %+v %v", r, err)
	}
	r, err = ResolveLocal("2027-10-31", "02:30", berlin) // 02:00 to 03:00 happens twice
	if err != nil || !r.Twice || len(r.Choices) != 2 || r.Choices[0].Local.Offset != "+02:00" || r.Choices[1].Local.Offset != "+01:00" ||
		r.Choices[1].At-r.Choices[0].At != 3600 || r.Choices[0].Local.Time != "02:30" || r.Choices[1].Local.Time != "02:30" {
		t.Fatalf("twice: %+v %v", r, err)
	}
	r, err = ResolveLocal("2027-03-14", "02:15", ny)
	if err != nil || !r.Gap || r.Choices[0].Local.Time != "03:15" || r.Choices[0].Local.Offset != "-04:00" {
		t.Fatalf("New York gap: %+v %v", r, err)
	}
	r, err = ResolveLocal("2027-06-02", "09:00", ny)
	if err != nil || r.Gap || r.Twice || len(r.Choices) != 1 || r.Choices[0].Local.Weekday != int(time.Wednesday) {
		t.Fatalf("plain: %+v %v", r, err)
	}
	for _, bad := range [][2]string{{"2027-02-30", "10:00"}, {"2027-06-02", "24:00"}, {"tomorrow", "9"}} {
		if _, err := ResolveLocal(bad[0], bad[1], ny); !errors.Is(err, ErrBadLocal) {
			t.Fatalf("%v: %v", bad, err)
		}
	}

	g := newRig(t)
	zone := berlin
	g.m.o.Zone = func() *time.Location { return zone }
	res, err := g.m.ScheduleResolve("2027-01-15", "09:00")
	if err != nil {
		t.Fatal(err)
	}
	g.setClock(res.Choices[0].At - 3600)
	v := g.draft(alice, "zones")
	_, pv := g.prepareAt(v.ID, res.Choices[0].At, PlaceWindow)
	if pv.Local.Time != "09:00" || pv.Local.Offset != "+01:00" || pv.Local.Date != "2027-01-15" || pv.Local.Weekday != int(time.Friday) {
		t.Fatalf("shown: %+v", pv.Local)
	}
	out, err := g.m.Approve(ctx(), laterPressOf(pv, PlaceWindow))
	if err != nil || out.State != "scheduled" {
		t.Fatal(out, err)
	}
	zone = ny // a flight: the computer is now in New York
	ls, _ := g.m.ScheduleList(ctx())
	if len(ls) != 1 || ls[0].Local.Time != "03:00" || ls[0].Local.Offset != "-05:00" || ls[0].SendAt != res.Choices[0].At {
		t.Fatalf("listed in the new zone: %+v", ls)
	}
	g.setClock(res.Choices[0].At)
	g.m.ClockTick(ctx())
	if g.sentCount() != 1 {
		t.Fatal("not sent at the absolute moment")
	}
}

// The moment must be to come and at most 14 days ahead (the pickers offer it
// from 2 minutes ahead; one that was shown counts until it passes), and it is
// part of the press: a press that names another moment than the one shown and hashed
// stores nothing.
func TestScheduleMomentBound(t *testing.T) {
	g := newRig(t)
	v := g.draft(alice, "bounds")
	op := g.press(v.ID)
	for at, want := range map[int64]error{g.at(0): ErrScheduleTooClose, g.at(-time.Minute): ErrScheduleTooClose, 0: ErrScheduleTooClose, g.at(ScheduleMaxAhead + time.Minute): ErrScheduleTime} {
		if _, err := g.m.SchedulePrepare(ctx(), ScheduleIn{ID: v.ID, Hash: op.Hash, Token: op.Token, Place: PlaceWindow, At: at}); !errors.Is(err, want) {
			t.Fatalf("%d: %v", at, err)
		}
	}
	p, _ := g.prepareAt(v.ID, g.at(ScheduleMaxAhead), PlaceWindow)
	moved := p
	moved.At += 3600
	if _, err := g.m.Approve(ctx(), moved); !errors.Is(err, ErrScheduleShown) {
		t.Fatalf("another moment: %v", err)
	}
	// a wrong one-time value, and one already used
	bad := p
	bad.Token = strings.Repeat("A", 43)
	if _, err := g.m.Approve(ctx(), bad); !errors.Is(err, ErrNotOpened) {
		t.Fatalf("wrong value: %v", err)
	}
	if out, err := g.m.Approve(ctx(), p); err != nil || out.State != "scheduled" {
		t.Fatal(out, err)
	}
	if _, err := g.m.Approve(ctx(), p); !errors.Is(err, ErrUsed) {
		t.Fatalf("pressed twice: %v", err)
	}
	if n, _ := g.m.countScheduled(ctx(), g.db); n != 1 {
		t.Fatalf("scheduled %d", n)
	}
	// a value of the window does not press on a card, a card's not in the window
	v = g.draft(alice, "places")
	cp, _ := g.prepareAt(v.ID, g.at(time.Hour), PlaceCard)
	wp := cp
	wp.Place, wp.Shown = PlaceWindow, nil
	if _, err := g.m.Approve(ctx(), wp); !errors.Is(err, ErrNotOpened) {
		t.Fatalf("card value in the window: %v", err)
	}
	// pressed half a minute before the moment it showed: it counts
	v = g.draft(alice, "just in time")
	jp, _ := g.prepareAt(v.ID, g.at(30*time.Second), PlaceWindow)
	if out, err := g.m.Approve(ctx(), jp); err != nil || out.State != "scheduled" {
		t.Fatalf("half a minute before: %+v %v", out, err)
	}
	// the press comes too late: its moment has passed
	g.clk.add(time.Hour)
	if _, err := g.m.Approve(ctx(), cp); err == nil {
		t.Fatal("pressed after its moment")
	}
	// a send-later action is never opened by action.open, nor pressed from the chat's places
	v = g.draft(alice, "no open")
	lp, _ := g.prepareAt(v.ID, g.at(time.Hour), PlaceWindow)
	if _, err := g.m.Open(ctx(), lp.ID, PlaceWindow); !errors.Is(err, ErrWrongPlace) {
		t.Fatalf("opened: %v", err)
	}
	for _, place := range []string{PlaceChat, PlaceNoAsk} {
		cp := lp
		cp.Place = place
		if _, err := g.m.Approve(ctx(), cp); err == nil {
			t.Fatalf("pressed at %s", place)
		}
	}
	if g.sentCount() != 0 {
		t.Fatal("sent")
	}
}

// Nothing goes out once its ground is gone: the device unlinked or another
// account linked (every scheduled message stops at once), the chat taken
// off the list, a tagged person gone, the stored text, file or hash changed
// on disk.
func TestScheduleGroundGone(t *testing.T) {
	g := newRig(t)
	a1 := g.schedule(g.draft(alice, "one").ID, g.at(time.Hour))
	a2 := g.schedule(g.draft(alice, "two").ID, g.at(2*time.Hour))
	g.link = tools.StateLoggedOut
	g.m.ClockTick(ctx())
	for _, id := range []string{a1, a2} {
		if r := g.row(id); r.state != SchedMissed || r.reason != SchedUnlinked {
			t.Fatalf("unlinked: %+v", r)
		}
	}
	g.link = ""
	b1 := g.schedule(g.draft(alice, "three").ID, g.at(time.Hour))
	g.account = "15550199@s.whatsapp.net"
	g.m.ClockTick(ctx())
	if r := g.row(b1); r.state != SchedMissed || r.reason != SchedAccount {
		t.Fatalf("other account: %+v", r)
	}
	// Send now of a message of the other account is refused
	if _, err := g.m.ScheduleRestore(ctx(), ScheduleActIn{ID: b1, Hash: g.row(b1).hash, Place: PlaceWindow}); !errors.Is(err, ErrScheduleAccount) {
		t.Fatalf("restore for another account: %v", err)
	}
	g.account = ""

	// the chat leaves the list
	g.setOnList(bob, true)
	c1 := g.schedule(g.draft(bob, "list").ID, g.at(10*time.Minute))
	g.setOnList(bob, false)
	g.setClock(g.row(c1).sendAt)
	g.m.ClockTick(ctx())
	if r := g.row(c1); r.state != SchedStopped || r.reason != SchedChatRemoved {
		t.Fatalf("off the list: %+v", r)
	}

	// a tagged person left the group
	g.setMembers(groupA, lidMembers(), nil)
	tv, err := g.tagDraft(DraftIn{To: groupA, Text: "Hi @Ada Example", Tags: []string{"Ada Example"}})
	if err != nil {
		t.Fatal(err)
	}
	d1 := g.schedule(tv.ID, g.at(10*time.Minute))
	g.setMembers(groupA, lidMembers()[1:], nil)
	g.setClock(g.row(d1).sendAt)
	g.m.ClockTick(ctx())
	if r := g.row(d1); r.state != SchedStopped || r.reason != SchedMemberLeft {
		t.Fatalf("member left: %+v", r)
	}

	// changed on disk: the text, the file, the text with a hash to match it
	alter := func(text string, q string, args ...any) {
		t.Helper()
		id := g.schedule(g.draft(alice, text).ID, g.at(10*time.Minute))
		if _, err := g.db.ExecContext(ctx(), q, append(args, id)...); err != nil {
			t.Fatal(err)
		}
		g.setClock(g.row(id).sendAt)
		g.m.ClockTick(ctx())
		if r := g.row(id); r.state != SchedStopped || r.reason != SchedAltered {
			t.Fatalf("%s: %+v", text, r)
		}
	}
	alter("text", `UPDATE scheduled SET fields = replace(fields, '"text"', '"other text"') WHERE id = ?`)
	alter("file", `UPDATE scheduled SET file = x'00' WHERE id = ?`)
	{
		id := g.schedule(g.draft(alice, "hash").ID, g.at(10*time.Minute))
		r := g.row(id)
		p, _ := rowPending(r)
		p.act.Fields[2] = "rewritten"
		h, _ := p.act.HashHex()
		f, _ := json.Marshal(p.act.Fields)
		if _, err := g.db.ExecContext(ctx(), `UPDATE scheduled SET fields = ?, hash = ? WHERE id = ?`, string(f), h, id); err != nil {
			t.Fatal(err)
		}
		g.setClock(r.sendAt)
		g.m.ClockTick(ctx())
		if r := g.row(id); r.state != SchedStopped || r.reason != SchedAltered {
			t.Fatalf("rewritten with its hash: %+v", r)
		}
	}
	if g.sentCount() != 0 {
		t.Fatalf("sent: %v", g.sentTexts())
	}
}

// Neither chat send tool reaches a scheduled message: once scheduled, the
// draft is no longer waiting, so send_whatsapp_message and
// send_whatsapp_message_without_asking with its exact lines find nothing.
func TestScheduleOutOfReachOfChatTools(t *testing.T) {
	g := newNoAskRig(t)
	g.noAskOn()
	v := g.draft("Alice", "Lunch tomorrow?")
	lines := g.m.ChatLinesOf(v.ID)
	if lines == nil || lines.Why != "" {
		t.Fatalf("lines: %+v", lines)
	}
	id := g.schedule(v.ID, g.at(time.Hour))
	if out := g.m.InChatSend(ctx(), InChatSendIn{To: lines.To, Message: "Lunch tomorrow?"}); out.Outcome != nil {
		t.Fatalf("in-chat send reached it: %+v", out)
	}
	if out := g.noAskSend(lines.To, "Lunch tomorrow?"); out.Outcome != nil {
		t.Fatalf("send without asking reached it: %+v", out)
	}
	// Send now makes a draft without chat lines: still out of their reach
	nv, err := g.m.ScheduleRestore(ctx(), ScheduleActIn{ID: id, Hash: g.row(id).hash, Place: PlaceWindow})
	if err != nil {
		t.Fatal(err)
	}
	if g.m.ChatLinesOf(nv.ID) != nil {
		t.Fatal("the draft made again has chat lines")
	}
	if out := g.noAskSend(lines.To, "Lunch tomorrow?"); out.Outcome != nil {
		t.Fatalf("send without asking reached the draft made again: %+v", out)
	}
	if g.sentCount() != 0 {
		t.Fatal("sent")
	}
}

// The window's acts on a stored schedule: Change time ends the old one and
// needs a new press; Send now makes it a draft again and presses it with the
// present checks; Cancel takes effect at once; each is an audit row with
// the place.
func TestScheduleChangeSendNowCancel(t *testing.T) {
	g := newRig(t)
	v := g.draft(alice, "move me")
	at := g.at(time.Hour)
	id := g.schedule(v.ID, at)
	r := g.row(id)
	// a new time, pressed like the first
	nv, err := g.m.SchedulePrepare(ctx(), ScheduleIn{Schedule: id, Hash: r.hash, Place: PlaceWindow, At: at + 1800})
	if err != nil {
		t.Fatal(err)
	}
	if bad, err := g.m.SchedulePrepare(ctx(), ScheduleIn{Schedule: id, Hash: "00", Place: PlaceWindow, At: at + 1800}); !errors.Is(err, ErrStale) {
		t.Fatalf("new time with a wrong hash: %v %v", bad, err)
	}
	if g.row(id).state != SchedScheduled {
		t.Fatal("asking for a new time ended the old one before the press")
	}
	out, err := g.m.Approve(ctx(), laterPressOf(nv, PlaceWindow))
	if err != nil || out.State != "scheduled" {
		t.Fatal(out, err)
	}
	moved := out.Action
	if g.row(id).state != SchedChanged || g.row(moved).replaces != id || g.row(moved).draft != v.ID {
		t.Fatalf("old %+v new %+v", g.row(id), g.row(moved))
	}
	if st := g.m.ScheduleStateOf(ctx(), v.ID); st.Current != moved || st.SendAt != at+1800 {
		t.Fatalf("state by draft: %+v", st)
	}
	if st := g.m.Status(ctx(), []string{v.ID}); st[0].Schedule != moved || st[0].State != SchedScheduled {
		t.Fatalf("status: %+v", st)
	}
	g.setClock(at)
	g.m.ClockTick(ctx())
	if g.sentCount() != 0 {
		t.Fatal("sent at the old time")
	}
	if ch := g.auditRows(AuditScheduleChanged); len(ch) != 1 || ch[0]["replaces"] != id || ch[0]["place"] != PlaceWindow {
		t.Fatalf("changed rows: %v", ch)
	}
	// Send now: a draft again, pressed at once; the schedule never fires
	dv, err := g.m.ScheduleRestore(ctx(), ScheduleActIn{ID: moved, Hash: g.row(moved).hash, Place: PlaceWindow})
	if err != nil || dv.Kind != KindSend || dv.Token == "" || dv.Text != "move me" {
		t.Fatalf("restore: %+v %v", dv, err)
	}
	o, err := g.m.Approve(ctx(), Press{ID: dv.ID, Hash: dv.Hash, Token: dv.Token, Place: PlaceWindow})
	if err != nil || o.State != "sent" {
		t.Fatal(o, err)
	}
	g.setClock(at + 1800)
	g.m.ClockTick(ctx())
	if g.sentCount() != 1 || g.row(moved).state != SchedRestored {
		t.Fatalf("sent %d, row %s", g.sentCount(), g.row(moved).state)
	}
	if _, err := g.m.ScheduleRestore(ctx(), ScheduleActIn{ID: moved, Hash: g.row(moved).hash, Place: PlaceWindow}); !errors.Is(err, ErrScheduleGone) {
		t.Fatalf("restored twice: %v", err)
	}
	// Cancel: at once, and a second cancel says it is gone
	c := g.schedule(g.draft(alice, "cancel me").ID, g.at(time.Hour))
	if a, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: c, Place: PlaceWindow}); err != nil || a.Outcome != SchedCancelled {
		t.Fatal(a, err)
	}
	if a, _ := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: c, Place: PlaceWindow}); a.Outcome != "gone" {
		t.Fatalf("second cancel: %+v", a)
	}
	if r := g.row(c); r.fields.Valid || r.saved.Valid {
		t.Fatal("a cancelled row keeps its content")
	}
	if cs := g.auditRows(AuditScheduleCancelled); len(cs) != 1 || cs[0]["place"] != PlaceWindow {
		t.Fatalf("cancelled rows: %v", cs)
	}
	// a missed one: Delete is the same cancel
	m := g.schedule(g.draft(alice, "missed").ID, g.at(10*time.Minute))
	g.clk.add(time.Hour)
	g.m.ClockTick(ctx())
	if a, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: m, Place: PlaceWindow}); err != nil || a.Outcome != SchedCancelled {
		t.Fatal(a, err)
	}
	if g.sentCount() != 1 {
		t.Fatal("sent")
	}
}

// The card (part 2 uses these methods): the press at place "card" checks
// what the card showed, and only the card whose press stored a schedule can
// cancel it, give it a new time or send it now there; with the card off,
// nothing is done at place "card".
func TestScheduleOnACard(t *testing.T) {
	g := newRig(t)
	v := g.draft(alice, "from the card")
	p, _ := g.prepareAt(v.ID, g.at(time.Hour), PlaceCard)
	wrong := p
	sh := *p.Shown
	sh.Text = "something else"
	wrong.Shown = &sh
	if _, err := g.m.Approve(ctx(), wrong); !errors.Is(err, ErrShownChanged) {
		t.Fatalf("shown changed: %v", err)
	}
	out, err := g.m.Approve(ctx(), p)
	if err != nil || out.State != "scheduled" {
		t.Fatal(out, err)
	}
	id := out.Action
	r := g.row(id)
	if r.place != PlaceCard || r.proof == "" || strings.Contains(r.proof, p.Token) {
		t.Fatalf("proof: %+v", r)
	}
	for _, in := range []ScheduleActIn{
		{ID: id, Place: PlaceCard},
		{ID: id, Hash: r.hash, Place: PlaceCard},
		{ID: id, Hash: r.hash, Token: strings.Repeat("B", 43), Place: PlaceCard},
		{ID: id, Hash: "00", Token: p.Token, Place: PlaceCard},
	} {
		if _, err := g.m.ScheduleCancel(ctx(), in); err == nil {
			t.Fatalf("cancelled with %+v", in)
		}
		if _, err := g.m.ScheduleRestore(ctx(), in); err == nil {
			t.Fatalf("restored with %+v", in)
		}
	}
	if st := g.m.ScheduleStateOf(ctx(), v.ID); st.State != SchedScheduled || st.Place != PlaceCard || st.Current != id {
		t.Fatalf("state: %+v", st)
	}
	if _, err := g.m.CardSet(ctx(), false); err != nil {
		t.Fatal(err)
	}
	if _, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: id, Hash: r.hash, Token: p.Token, Place: PlaceCard}); !errors.Is(err, ErrCardOff) {
		t.Fatalf("card off: %v", err)
	}
	if _, err := g.m.CardSet(ctx(), true); err != nil {
		t.Fatal(err)
	}
	nv, err := g.m.SchedulePrepare(ctx(), ScheduleIn{Schedule: id, Hash: r.hash, Token: p.Token, Place: PlaceCard, At: g.at(2 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	o2, err := g.m.Approve(ctx(), laterPressOf(nv, PlaceCard))
	if err != nil || o2.State != "scheduled" {
		t.Fatal(o2, err)
	}
	r2 := g.row(o2.Action)
	if a, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: o2.Action, Hash: r2.hash, Token: nv.Token, Place: PlaceCard}); err != nil || a.Outcome != SchedCancelled {
		t.Fatal(a, err)
	}
	if g.sentCount() != 0 {
		t.Fatal("sent")
	}
}

// The store: a new table on an archive that has none, rows never deleted,
// and an older Halyard's Recover (which knows no send-later action) finds
// every action of a schedule closed, so it neither drops nor reports one.
func TestScheduleStoreAndOlderHalyard(t *testing.T) {
	g := newRig(t)
	// an archive of an older Halyard: the same store without the table
	if _, err := g.db.ExecContext(ctx(), `DROP TABLE scheduled`); err != nil {
		t.Fatal(err)
	}
	g.restart()
	v := g.draft(alice, "old store")
	at := g.at(10 * time.Minute)
	id := g.schedule(v.ID, at)
	if _, err := g.db.ExecContext(ctx(), `DELETE FROM scheduled WHERE id = ?`, id); err == nil {
		t.Fatal("a scheduled row can be deleted")
	}
	olderOpen := func() []string {
		// the audit kinds an older Recover reads, and its terminal kinds
		rows, err := g.db.QueryContext(ctx(), `SELECT kind, detail FROM audit WHERE kind IN (?,?,?,?,?,?,?,?,?,?,?,?) ORDER BY id`,
			AuditCreated, AuditAccepted, AuditDeclined, AuditExpired, AuditDropped, AuditReplaced, AuditSent, AuditNotSent, AuditUnknown, AuditDone, AuditFailed, AuditActionUnknown)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		last := map[string]string{}
		for rows.Next() {
			var k, d string
			var f map[string]any
			_ = rows.Scan(&k, &d)
			_ = json.Unmarshal([]byte(d), &f)
			if a, _ := f["action"].(string); a != "" {
				last[a] = k
			}
		}
		var open []string
		for a, k := range last {
			if !terminal[k] {
				open = append(open, a+" "+k)
			}
		}
		return open
	}
	if o := olderOpen(); len(o) != 0 {
		t.Fatalf("open for an older Halyard while scheduled: %v", o)
	}
	g.setClock(at)
	g.m.ClockTick(ctx())
	if o := olderOpen(); len(o) != 0 || g.sentCount() != 1 {
		t.Fatalf("open after the send: %v", o)
	}
	// a send-later action prepared and never pressed ends at the restart
	v2 := g.draft(alice, "never pressed")
	g.prepareAt(v2.ID, g.at(time.Hour), PlaceWindow)
	g.restart()
	if o := olderOpen(); len(o) != 0 {
		t.Fatalf("open after the restart: %v", o)
	}
}
