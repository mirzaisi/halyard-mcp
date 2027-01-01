package approval

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

// Send now on a stored schedule (schedule.go, ScheduleRestore and
// settleRestored): the stored message is kept until its draft really went
// out. When it did not, the message is back where it was, with the reason;
// an outcome that is not known stays unknown; a restart in between loses
// nothing and sends nothing twice.

// restore presses Send now on stored schedule id in the window.
func (g *rig) restore(id string) *View {
	g.t.Helper()
	dv, err := g.m.ScheduleRestore(ctx(), ScheduleActIn{ID: id, Hash: g.row(id).hash, Place: PlaceWindow})
	if err != nil || dv.Kind != KindSend || dv.Token == "" {
		g.t.Fatalf("restore %s: %+v %v", id, dv, err)
	}
	return dv
}

func windowPress(v *View) Press { return Press{ID: v.ID, Hash: v.Hash, Token: v.Token, Place: PlaceWindow} }

// listed is stored schedule id as the window lists it, nil when it is not.
func (g *rig) listed(id string) *Scheduled {
	g.t.Helper()
	ls, err := g.m.ScheduleList(ctx())
	if err != nil {
		g.t.Fatal(err)
	}
	for i := range ls {
		if ls[i].ID == id {
			return &ls[i]
		}
	}
	return nil
}

// sendNowRows are the outcomes the schedule.send_now rows recorded for id.
func (g *rig) sendNowRows(id string) []string {
	var out []string
	for _, f := range g.auditRows(AuditScheduleSendNow) {
		if f["action"] == id {
			o, _ := f["outcome"].(string)
			out = append(out, o)
		}
	}
	return out
}

// Review 092, M1: Send now while WhatsApp is not connected.
func TestSendNowOfflineKeepsTheMessage(t *testing.T) {
	g := newRig(t)
	v := g.draft(alice, "hello later")
	at := g.at(10 * time.Minute)
	id := g.schedule(v.ID, at)
	g.conn = false // linked, but not connected right now
	dv := g.restore(id)
	if r := g.row(id); r.state != SchedRestored || !r.fields.Valid || g.listed(id) != nil {
		t.Fatalf("while the draft waits: %s fields %v listed %v", r.state, r.fields.Valid, g.listed(id) != nil)
	}
	g.m.ClockTick(ctx()) // the clock leaves it alone while the draft waits
	if r := g.row(id); r.state != SchedRestored {
		t.Fatalf("the clock moved it: %s", r.state)
	}
	out, err := g.m.Approve(ctx(), windowPress(dv))
	if err != nil || out.State != "not_sent" {
		t.Fatal(out, err)
	}
	r := g.row(id)
	if r.state != SchedScheduled || r.reason != "" || !r.fields.Valid {
		t.Fatalf("not back where it was: %+v", r)
	}
	if l := g.listed(id); l == nil || l.Text != "hello later" || l.State != SchedScheduled {
		t.Fatalf("listed: %+v", l)
	}
	// connected again: Send now goes out once; its moment sends nothing more
	g.conn = true
	out, err = g.m.Approve(ctx(), windowPress(g.restore(id)))
	if err != nil || out.State != "sent" {
		t.Fatal(out, err)
	}
	if r := g.row(id); r.state != SchedRestored || r.fields.Valid || r.saved.Valid || g.listed(id) != nil {
		t.Fatalf("after the send: %+v", r)
	}
	g.setClock(at)
	g.m.ClockTick(ctx())
	if g.sentCount() != 1 {
		t.Fatalf("sent %d times", g.sentCount())
	}
	if o := g.sendNowRows(id); len(o) != 2 || o[0] != AuditNotSent || o[1] != AuditSent {
		t.Fatalf("send_now rows: %v", o)
	}
}

// Review 092, M1: Send now on a message the clock stopped because its chat
// left the list, while the chat is still off the list.
func TestSendNowChatRemovedKeepsTheMessage(t *testing.T) {
	g := newRig(t)
	g.setOnList(alice, true)
	v := g.draft(alice, "to a chat that leaves the list")
	at := g.at(10 * time.Minute)
	id := g.schedule(v.ID, at)
	g.setOnList(alice, false)
	g.setClock(at)
	g.m.ClockTick(ctx())
	if r := g.row(id); r.state != SchedStopped || r.reason != SchedChatRemoved {
		t.Fatalf("at the moment: %+v", r)
	}
	if _, err := g.m.Approve(ctx(), windowPress(g.restore(id))); !errors.Is(err, ErrChatRemoved) {
		t.Fatalf("press: %v", err)
	}
	r := g.row(id)
	if r.state != SchedStopped || r.reason != SchedChatRemoved || !r.fields.Valid {
		t.Fatalf("not back where it was: %+v", r)
	}
	if l := g.listed(id); l == nil || l.Text != "to a chat that leaves the list" {
		t.Fatalf("listed: %+v", l)
	}
	if g.sentCount() != 0 {
		t.Fatal("sent")
	}
}

// Not now on the draft Send now made, and a change the person made to it:
// the stored message is back as it was stored.
func TestSendNowDeclinedOrChangedGoesBack(t *testing.T) {
	g := newRig(t)
	id := g.schedule(g.draft(alice, "missed one").ID, g.at(10*time.Minute))
	g.clk.add(time.Hour)
	g.m.ClockTick(ctx())
	if r := g.row(id); r.state != SchedMissed || r.reason != SchedLate {
		t.Fatalf("missed: %+v", r)
	}
	if err := g.m.Decline(ctx(), g.restore(id).ID); err != nil {
		t.Fatal(err)
	}
	if r := g.row(id); r.state != SchedMissed || r.reason != SchedLate || !r.fields.Valid {
		t.Fatalf("after Not now: %+v", r)
	}
	// changed in the window, then not sent: the stored text comes back
	dv := g.restore(id)
	a, err := g.edit(windowPress(dv), "changed text")
	if err != nil || a.Outcome != "edited" {
		t.Fatal(a, err)
	}
	g.m.ClockTick(ctx())
	if r := g.row(id); r.state != SchedRestored {
		t.Fatalf("while the changed draft waits: %s", r.state)
	}
	g.conn = false
	if out, err := g.m.Approve(ctx(), pressFor(a.View, PlaceWindow)); err != nil || out.State != "not_sent" {
		t.Fatal(out, err)
	}
	if l := g.listed(id); l == nil || l.State != SchedMissed || l.Text != "missed one" {
		t.Fatalf("listed: %+v", l)
	}
}

// A restart while the draft Send now made waits: nothing is lost, nothing
// is sent. A restart while its send is under way: the outcome is not known,
// it is never offered as not sent, and it is never sent again by itself.
func TestSendNowAcrossARestart(t *testing.T) {
	g := newRig(t)
	id := g.schedule(g.draft(alice, "before the restart").ID, g.at(10*time.Minute))
	g.clk.add(time.Hour)
	g.m.ClockTick(ctx())
	g.restore(id)
	g.restart()
	if err := g.m.RecoverSchedules(ctx()); err != nil {
		t.Fatal(err)
	}
	if r := g.row(id); r.state != SchedMissed || r.reason != SchedLate || !r.fields.Valid {
		t.Fatalf("after a restart: %+v", r)
	}
	if g.sentCount() != 0 {
		t.Fatal("sent")
	}

	// the send under way when Halyard stops
	dv := g.restore(id)
	block := make(chan struct{})
	g.send.block = block
	old := g.m
	done := make(chan struct{})
	go func() { _, _ = old.Approve(ctx(), windowPress(dv)); close(done) }()
	for g.send.calls.Load() < 1 {
		time.Sleep(time.Millisecond)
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
	if r := g.row(id); r.state != SchedUnknown || r.reason != SchedCrash || !r.fields.Valid {
		t.Fatalf("after the crash: %+v", r)
	}
	g.send.block = nil
	for range 3 {
		g.m.ClockTick(ctx())
		g.clk.add(time.Minute)
	}
	close(block)
	<-done
	oldDB.Close()
	if r := g.row(id); r.state != SchedUnknown {
		t.Fatalf("the old run's late outcome changed the row: %s", r.state)
	}
	if n := g.send.calls.Load(); n != 1 {
		t.Fatalf("calls: %d", n)
	}
	if l := g.listed(id); l == nil || l.State != SchedUnknown || l.Reason != SchedCrash {
		t.Fatalf("listed: %+v", l)
	}
}

// A Send now that WhatsApp did not answer: not known, never "not sent".
func TestSendNowNoAnswerIsUnknown(t *testing.T) {
	g := newRig(t)
	id := g.schedule(g.draft(alice, "no answer").ID, g.at(time.Hour))
	g.send.err = errors.New("context deadline exceeded")
	if out, err := g.m.Approve(ctx(), windowPress(g.restore(id))); err != nil || out.State != "unknown" {
		t.Fatal(out, err)
	}
	r := g.row(id)
	if r.state != SchedUnknown || r.reason != SchedNoAnswer || !r.fields.Valid {
		t.Fatalf("row: %+v", r)
	}
	g.send.err = nil
	g.setClock(r.sendAt)
	g.m.ClockTick(ctx())
	if n := g.send.calls.Load(); n != 1 {
		t.Fatalf("sent again by itself: %d calls", n)
	}
}

// Review 094: a message under Send now that was scheduled before it keeps its
// place among the MaxScheduled while its draft is open, so a Send now that
// fails cannot leave 21 scheduled. A new one is refused as full, at the
// prepare and at the press; the message that comes back is not refused and
// not lost, and each of the 20 goes out once at its moment.
func TestSendNowKeepsItsPlaceAmongTheTwenty(t *testing.T) {
	g := newRig(t)
	base := g.at(time.Hour)
	var ids []string
	for i := range MaxScheduled - 1 {
		ids = append(ids, g.schedule(g.draft(alice, fmt.Sprintf("place %02d", i)).ID, base+int64(i)))
	}
	// 19 scheduled: a 21st is prepared, then the 20th comes first
	late, _ := g.prepareAt(g.draft(alice, "one too many").ID, base+100, PlaceWindow)
	ids = append(ids, g.schedule(g.draft(alice, "the 20th").ID, base+50))
	g.conn = false // linked, but not connected right now
	dv := g.restore(ids[0])
	if n, err := g.m.countScheduled(ctx(), g.db); err != nil || n != MaxScheduled {
		t.Fatalf("with Send now open: %d %v", n, err)
	}
	v := g.draft(alice, "a new one")
	op := g.press(v.ID)
	if _, err := g.m.SchedulePrepare(ctx(), ScheduleIn{ID: v.ID, Hash: op.Hash, Token: op.Token, Place: PlaceWindow, At: base}); !errors.Is(err, ErrScheduleFull) {
		t.Fatalf("a new one at the prepare: %v", err)
	}
	if out, err := g.m.Approve(ctx(), late); err == nil && out.State == "scheduled" {
		t.Fatalf("a new one at the press: %+v", out)
	} else if err == nil && out.Detail != ErrScheduleFull.Error() {
		t.Fatalf("not the usual full reason: %+v", out)
	} else if err != nil && !errors.Is(err, ErrScheduleFull) {
		t.Fatalf("a new one at the press: %v", err)
	}
	// Send now fails offline: the first one is back, scheduled, with its text
	if out, err := g.m.Approve(ctx(), windowPress(dv)); err != nil || out.State != "not_sent" {
		t.Fatal(out, err)
	}
	if r := g.row(ids[0]); r.state != SchedScheduled || !r.fields.Valid {
		t.Fatalf("not back: %+v", r)
	}
	if l := g.listed(ids[0]); l == nil || l.Text != "place 00" || l.State != SchedScheduled {
		t.Fatalf("listed: %+v", l)
	}
	if n, _ := g.m.countScheduled(ctx(), g.db); n != MaxScheduled {
		t.Fatalf("scheduled %d", n)
	}
	if _, err := g.m.SchedulePrepare(ctx(), ScheduleIn{ID: v.ID, Hash: op.Hash, Token: op.Token, Place: PlaceWindow, At: base}); !errors.Is(err, ErrScheduleFull) {
		t.Fatalf("a 21st after the failed Send now: %v", err)
	}
	g.conn = true
	g.setClock(base + 60)
	g.m.ClockTick(ctx())
	g.m.ClockTick(ctx())
	if got := g.sentTexts(); len(got) != MaxScheduled {
		t.Fatalf("sent %d: %v", len(got), got)
	}
	for _, id := range ids {
		if g.row(id).state != SchedSent {
			t.Fatalf("%s: %s", id, g.row(id).state)
		}
	}
}

// A Send now that went out frees its place; one on a missed message never
// held one.
func TestSendNowPlaceFreedOrNeverHeld(t *testing.T) {
	g := newRig(t)
	missed := g.schedule(g.draft(alice, "missed").ID, g.at(10*time.Minute))
	g.clk.add(time.Hour)
	g.m.ClockTick(ctx())
	sched := g.schedule(g.draft(alice, "scheduled").ID, g.at(time.Hour))
	g.restore(missed)
	if n, _ := g.m.countScheduled(ctx(), g.db); n != 1 {
		t.Fatalf("a missed one under Send now counted: %d", n)
	}
	if out, err := g.m.Approve(ctx(), windowPress(g.restore(sched))); err != nil || out.State != "sent" {
		t.Fatal(out, err)
	}
	if n, _ := g.m.countScheduled(ctx(), g.db); n != 0 {
		t.Fatalf("a sent Send now still counted: %d", n)
	}
}

// Review 099, N1 (probe P1): Send later on the draft Send now made again
// is refused with its own reason, as the window and the card say it; the
// person gives the stored message a new time instead. The old row settles
// as before when that draft ends (Not now, or a restart): back under
// Scheduled with its message and its one place, never held for ever.
func TestSendNowDraftRefusesSendLater(t *testing.T) {
	for _, restart := range []bool{false, true} {
		g := newRig(t)
		x := g.schedule(g.draft(alice, "first moment").ID, g.at(10*time.Minute))
		dv := g.restore(x)
		_, err := g.m.SchedulePrepare(ctx(), ScheduleIn{ID: dv.ID, Hash: dv.Hash, Token: dv.Token, Place: PlaceWindow, At: g.at(20 * time.Minute)})
		if !errors.Is(err, ErrScheduleMadeAgain) || ReasonCode(err) != "made_again" {
			t.Fatalf("Send later on the made-again draft: %v", err)
		}
		g.m.ClockTick(ctx())
		if r := g.row(x); r.state != SchedRestored || !r.fields.Valid {
			t.Fatalf("while the draft waits: %+v", r)
		}
		if !g.m.draftWaits(dv.ID) {
			t.Fatal("the refusal ended the draft")
		}
		if n, _ := g.m.countScheduled(ctx(), g.db); n != 1 {
			t.Fatalf("places held: %d", n)
		}
		if restart {
			g.restart()
			if err := g.m.RecoverSchedules(ctx()); err != nil {
				t.Fatal(err)
			}
		} else if err := g.m.Decline(ctx(), dv.ID); err != nil {
			t.Fatal(err)
		}
		g.m.ClockTick(ctx())
		r := g.row(x)
		if r.state != SchedScheduled || !r.fields.Valid || g.listed(x) == nil {
			t.Fatalf("restart %v: the old row did not settle: %+v", restart, r)
		}
		if n, _ := g.m.countScheduled(ctx(), g.db); n != 1 {
			t.Fatalf("restart %v: places held: %d", restart, n)
		}
		// New time on the stored message works as for any scheduled one
		nv, err := g.m.SchedulePrepare(ctx(), ScheduleIn{Schedule: x, Hash: r.hash, Place: PlaceWindow, At: g.at(20 * time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		out, err := g.m.Approve(ctx(), laterPressOf(nv, PlaceWindow))
		if err != nil || out.State != "scheduled" || g.row(x).state != SchedChanged {
			t.Fatal(out, err)
		}
		if n, _ := g.m.countScheduled(ctx(), g.db); n != 1 || g.sentCount() != 0 {
			t.Fatalf("restart %v: places %d, sent %d", restart, n, g.sentCount())
		}
	}
}

// Review 099, N2 (probe P2): Not now on the draft Send now made, after the
// stored moment passed while it waited: the message is missed (late) and
// waits for the person, never sent by the clock seconds after Not now. The
// same for a made-again draft that expired, and across a restart. Before
// its moment it goes back to scheduled, as before.
func TestSendNowNotNowAfterTheMoment(t *testing.T) {
	for _, end := range []string{"not_now", "restart"} {
		g := newRig(t)
		at := g.at(10 * time.Minute)
		x := g.schedule(g.draft(alice, "not now please").ID, at)
		g.setClock(at - 30)
		dv := g.restore(x)
		g.setClock(at + 60)
		if end == "restart" {
			g.restart()
			if err := g.m.RecoverSchedules(ctx()); err != nil {
				t.Fatal(err)
			}
		} else if err := g.m.Decline(ctx(), dv.ID); err != nil {
			t.Fatal(err)
		}
		if r := g.row(x); r.state != SchedMissed || r.reason != SchedLate || !r.fields.Valid {
			t.Fatalf("%s after the moment: %+v", end, r)
		}
		g.m.ClockTick(ctx())
		if g.sentCount() != 0 || g.row(x).state != SchedMissed {
			t.Fatalf("%s: sent %d, state %s", end, g.sentCount(), g.row(x).state)
		}
		if l := g.listed(x); l == nil || l.State != SchedMissed || l.Reason != SchedLate {
			t.Fatalf("%s: listed %+v", end, l)
		}
	}
	// expired while it waited (the moment long past)
	g := newRig(t)
	at := g.at(10 * time.Minute)
	x := g.schedule(g.draft(alice, "expired one").ID, at)
	g.setClock(at - 30)
	g.restore(x)
	g.clk.add(DraftLifetime + time.Minute)
	g.m.Sweep(ctx()) // the daemon's sweep ends the expired draft
	g.m.ClockTick(ctx())
	if r := g.row(x); r.state != SchedMissed || r.reason != SchedLate || g.sentCount() != 0 {
		t.Fatalf("expired: %+v sent %d", r, g.sentCount())
	}
	// Not now before the moment: scheduled again, sent at its moment
	g = newRig(t)
	at = g.at(10 * time.Minute)
	x = g.schedule(g.draft(alice, "before the moment").ID, at)
	if err := g.m.Decline(ctx(), g.restore(x).ID); err != nil {
		t.Fatal(err)
	}
	if r := g.row(x); r.state != SchedScheduled || r.reason != "" {
		t.Fatalf("before the moment: %+v", r)
	}
	g.setClock(at)
	g.m.ClockTick(ctx())
	if g.sentCount() != 1 || g.row(x).state != SchedSent {
		t.Fatalf("at its moment: sent %d, %s", g.sentCount(), g.row(x).state)
	}
}
