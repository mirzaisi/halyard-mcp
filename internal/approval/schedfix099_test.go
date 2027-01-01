package approval

import (
	"context"
	"testing"
	"time"
)

// Review 099: the clock's last steps before a send (schedule.go sendDue,
// claim, finishRow). Fake sender and made-up numbers only.

// dueRig is a rig with one message to Alice (a chat on the list, so the
// clock asks OnList between its checks and the claim) scheduled at at, the
// clock set to that moment. during runs where OnList is asked, after the
// connection was checked and before the claim.
func dueRig(t *testing.T, text string, during func(g *rig)) (*rig, string) {
	g := newRig(t)
	g.setOnList(alice, true)
	at := g.at(10 * time.Minute)
	x := g.schedule(g.draft(alice, text).ID, at)
	if g.row(x).state != SchedScheduled {
		t.Fatal("not scheduled")
	}
	g.setClock(at)
	g.m.o.OnList = func(ctx context.Context, jid string) (bool, error) {
		during(g)
		return true, nil
	}
	return g, x
}

// N3: WhatsApp disconnects between the clock's check and the send: the row
// says the connection was lost (offline), not that WhatsApp refused it, and
// the message is not tried again by itself.
func TestScheduleConnectionLostAtTheMoment(t *testing.T) {
	g, x := dueRig(t, "lost at the moment", func(g *rig) { g.conn = false })
	g.m.ClockTick(ctx())
	if r := g.row(x); r.state != SchedNotSent || r.reason != SchedOffline || g.sentCount() != 0 {
		t.Fatalf("after the drop: %+v sent %d", r, g.sentCount())
	}
	g.conn = true
	g.m.o.OnList = func(context.Context, string) (bool, error) { return true, nil }
	g.m.ClockTick(ctx())
	if r := g.row(x); r.state != SchedNotSent || g.sentCount() != 0 {
		t.Fatalf("tried again by itself: %+v sent %d", r, g.sentCount())
	}
	if l := g.listed(x); l == nil || l.Reason != SchedOffline {
		t.Fatalf("listed: %+v", l)
	}
	// WhatsApp's own refusal keeps its reason
	g2, y := dueRig(t, "refused at the moment", func(*rig) {})
	g2.send.err = ErrNotSent
	g2.m.ClockTick(ctx())
	if r := g2.row(y); r.state != SchedNotSent || r.reason != SchedWhatsApp {
		t.Fatalf("refused: %+v", r)
	}
}

// N4: the checks before the claim (here the readable list; for tags a
// members request to WhatsApp) take so long that the message is more than
// ScheduleMaxLate late by the claim: it is never sent, and the next tick
// makes it missed (late). Just inside the limit it is still sent.
func TestScheduleLateAtTheClaim(t *testing.T) {
	g, x := dueRig(t, "slow checks", func(g *rig) { g.clk.add(ScheduleMaxLate + time.Second) })
	g.m.ClockTick(ctx())
	if r := g.row(x); r.state != SchedScheduled || g.sentCount() != 0 || g.clockClaims() != 0 {
		t.Fatalf("claimed late: %+v sent %d", r, g.sentCount())
	}
	g.m.ClockTick(ctx())
	if r := g.row(x); r.state != SchedMissed || r.reason != SchedLate || g.sentCount() != 0 {
		t.Fatalf("next tick: %+v sent %d", r, g.sentCount())
	}
	g2, y := dueRig(t, "just in time", func(g *rig) { g.clk.add(ScheduleMaxLate) })
	g2.m.ClockTick(ctx())
	if r := g2.row(y); r.state != SchedSent || g2.sentCount() != 1 {
		t.Fatalf("at the limit: %+v sent %d", r, g2.sentCount())
	}
}

// clockClaims counts the approval.accepted rows the clock's claims wrote.
func (g *rig) clockClaims() int {
	n := 0
	for _, f := range g.auditRows(AuditAccepted) {
		if f["place"] == PlaceClock {
			n++
		}
	}
	return n
}

// N3 across a restart: Halyard stopped after it wrote that the send did not
// happen and before the row was finished. RecoverSchedules keeps the reason
// the audit row gives: offline for a lost connection, whatsapp otherwise.
func TestScheduleConnectionLostThenRestart(t *testing.T) {
	for reason, want := range map[string]string{notConnected: SchedOffline, "WhatsApp refused it": SchedWhatsApp} {
		g := newRig(t)
		at := g.at(10 * time.Minute)
		x := g.schedule(g.draft(alice, "cut short").ID, at)
		g.setClock(at)
		// what the clock wrote before the stop: the claim, then not_sent
		if _, err := g.db.ExecContext(ctx(), `UPDATE scheduled SET state = ? WHERE id = ?`, SchedSending, x); err != nil {
			t.Fatal(err)
		}
		if err := g.m.audit(ctx(), AuditNotSent, map[string]any{"action": x, "reason": reason}); err != nil {
			t.Fatal(err)
		}
		g.restart()
		if err := g.m.RecoverSchedules(ctx()); err != nil {
			t.Fatal(err)
		}
		if r := g.row(x); r.state != SchedNotSent || r.reason != want || g.sentCount() != 0 {
			t.Fatalf("%q: %+v sent %d", reason, r, g.sentCount())
		}
	}
}
