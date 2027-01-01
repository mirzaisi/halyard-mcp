package approval

import (
	"errors"
	"testing"
	"time"
)

// The fixes of the independent review of WhatsApp's own scheduling (job
// 108): one test per point. Made-up numbers, the fake client; nothing
// connects to WhatsApp.

// M1: WhatsApp's way only when the view named it. A halyard-mcp from before
// WhatsApp's own scheduling prepares with no way (its card showed that the
// computer must be on): it gets Halyard's clock and nothing is handed over.
func TestNativeWayOnlyWhenNamed(t *testing.T) {
	g := nativeRigAny(t)
	v := g.draft(alice, "See you at nine")
	at := g.at(time.Hour)
	if w := g.m.ScheduleWay(ctx(), v.ID, "", at, ""); w != WayWhatsApp && NativeScheduling {
		t.Fatalf("the moment is not WhatsApp's: %s", w)
	}
	// the older card's form: id, hash, token, place "card", at; no way
	op := g.openAt(v.ID, PlaceCard)
	cv, err := g.m.SchedulePrepare(ctx(), ScheduleIn{ID: v.ID, Hash: op.Hash, Token: op.Token, Place: PlaceCard, At: at})
	if err != nil || cv.Way != WayClock {
		t.Fatalf("older card: %+v %v", cv, err)
	}
	if a := g.action(cv.ID); a.Field("way") != "" || len(a.Fields) != 12 {
		t.Fatalf("older card's action names a way: %v", a.Fields)
	}
	// the window's press with no way: the clock, nothing handed over
	op = g.openAt(v.ID, PlaceWindow)
	wv, err := g.m.SchedulePrepare(ctx(), ScheduleIn{ID: v.ID, Hash: op.Hash, Token: op.Token, Place: PlaceWindow, At: at})
	if err != nil || wv.Way != WayClock {
		t.Fatalf("no way named: %+v %v", wv, err)
	}
	out, err := g.m.Approve(ctx(), laterPressOf(wv, PlaceWindow))
	if err != nil || out.State != "scheduled" || out.Way != WayClock {
		t.Fatalf("press: %+v %v", out, err)
	}
	if len(g.nat.handOvers()) != 0 {
		t.Fatal("handed to WhatsApp without the way being shown")
	}
	// a new time for a stored message with no way named: the clock too
	if !NativeScheduling {
		return
	}
	h := nativeRig(t)
	id, _ := h.native("Lunch?")
	r := h.row(id)
	lv, err := h.m.SchedulePrepare(ctx(), ScheduleIn{Schedule: id, Hash: r.hash, Place: PlaceWindow, At: h.at(2 * time.Hour)})
	if !takeBackProven {
		// a new time for one WhatsApp holds is refused (TestNativeSendNowHeld)
		if !errors.Is(err, ErrSendNowHeld) {
			t.Fatalf("new time while taking back is not proven: %+v %v", lv, err)
		}
		return
	}
	if err != nil || lv.Way != WayClock {
		t.Fatalf("new time, no way named: %+v %v", lv, err)
	}
}

// m2: WhatsApp says a message went out whose hand-over was taken as not
// sent: the row becomes sent, archived once, and is not offered again.
func TestNativeNotSentThenPosted(t *testing.T) {
	if !NativeScheduling {
		t.Skip("WhatsApp's own scheduling is switched off")
	}
	g := nativeRig(t)
	g.nat.set(&WARefused{Code: 500}, nil)
	v := g.draft(alice, "See you at nine")
	out := g.handTo(v.ID, g.at(time.Hour))
	if out.State != "not_sent" || g.m.ScheduleNeeds(ctx()) != 1 {
		t.Fatalf("hand-over: %+v", out)
	}
	g.m.NativePosted(ctx(), g.rkidOf(out.Action), true)
	g.m.NativePosted(ctx(), g.rkidOf(out.Action), true)
	if r := g.row(out.Action); r.state != SchedSent || r.fields.Valid {
		t.Fatalf("row: %s", r.state)
	}
	if len(g.archived(alice)) != 1 || g.m.ScheduleNeeds(ctx()) != 0 || g.sentCount() != 0 {
		t.Fatal("not archived once, still offered, or sent by Halyard")
	}
	if f := g.auditRows(AuditSchedulePosted); len(f) != 2 || f[0]["outcome"] != nativeOutcomeAfterNotSent {
		t.Fatalf("posted: %v", f)
	}
}

// m3: a refusal after an earlier request whose answer is not known, or
// after a request whose answer was never written (a crash), says "not
// known", never that the message still goes out. A first refusal still says
// that it goes out.
func TestNativeRefusalAfterAnEarlierRequest(t *testing.T) {
	if !NativeScheduling {
		t.Skip("WhatsApp's own scheduling is switched off")
	}
	g := nativeRig(t)
	id, _ := g.native("See you at nine")
	g.nat.set(nil, &WARefused{Code: 404})
	if a, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: id, Place: PlaceWindow}); err != nil || a.Outcome != "kept" {
		t.Fatalf("first refusal: %+v %v", a, err)
	}
	g.nat.set(nil, errors.New("timed out"))
	if a, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: id, Place: PlaceWindow}); err != nil || a.Outcome != "not_known" {
		t.Fatalf("not known: %+v %v", a, err)
	}
	g.nat.set(nil, &WARefused{Code: 404})
	if a, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: id, Place: PlaceWindow}); err != nil || a.Outcome != "not_known" {
		t.Fatalf("refusal after a request not known: %+v %v", a, err)
	}
	g.conn = false
	if a, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: id, Place: PlaceWindow}); err != nil || a.Outcome != "not_known" {
		t.Fatalf("offline after a request not known: %+v %v", a, err)
	}
	g.conn = true
	if g.row(id).state != SchedWithWhatsApp {
		t.Fatal("the row moved")
	}

	// a crash between WhatsApp's answer and the row's move: the request is
	// written, its answer is not
	c := nativeRig(t)
	cid, _ := c.native("Lunch?")
	if err := c.m.audit(ctx(), AuditScheduleTakeBackAsked, map[string]any{"action": cid, "kind": string(KindSendLater), "why": "cancel"}); err != nil {
		t.Fatal(err)
	}
	c.nat.set(nil, &WARefused{Code: 404})
	if a, err := c.m.ScheduleCancel(ctx(), ScheduleActIn{ID: cid, Place: PlaceWindow}); err != nil || a.Outcome != "not_known" {
		t.Fatalf("refusal after a crash: %+v %v", a, err)
	}
	// the requests of another row do not count
	d := nativeRig(t)
	did, _ := d.native("Tea?")
	if err := d.m.audit(ctx(), AuditScheduleTakeBackAsked, map[string]any{"action": "other", "kind": string(KindSendLater), "why": "cancel"}); err != nil {
		t.Fatal(err)
	}
	d.nat.set(nil, &WARefused{Code: 404})
	if a, err := d.m.ScheduleCancel(ctx(), ScheduleActIn{ID: did, Place: PlaceWindow}); err != nil || a.Outcome != "kept" {
		t.Fatalf("another row's request: %+v %v", a, err)
	}
}

// m4: a hand-over whose answer is not known, its chat taken off the list
// before its moment: Halyard asks WhatsApp to take it back too.
func TestNativeUnknownChatOffTheList(t *testing.T) {
	if !NativeScheduling {
		t.Skip("WhatsApp's own scheduling is switched off")
	}
	g := nativeRig(t)
	g.setOnList(alice, true)
	g.nat.set(errors.New("timed out waiting for message send response"), nil)
	v := g.draft(alice, "See you at nine")
	out := g.handTo(v.ID, g.at(time.Hour))
	if out.State != "unknown" {
		t.Fatalf("hand-over: %+v", out)
	}
	g.nat.set(nil, nil)
	g.m.ClockTick(ctx())
	if len(g.nat.takeBacks()) != 0 {
		t.Fatal("taken back while its chat is on the list")
	}
	g.setOnList(alice, false)
	g.m.ClockTick(ctx())
	if tb := g.nat.takeBacks(); len(tb) != 1 {
		t.Fatalf("take backs: %+v", tb)
	}
	if r := g.row(out.Action); r.state != SchedStopped || r.reason != SchedChatRemoved {
		t.Fatalf("row: %s %s", r.state, r.reason)
	}
	if g.sentCount() != 0 || len(g.nat.handOvers()) != 0 {
		t.Fatal("sent or handed over")
	}
}

// m5: a new time whose storing fails after WhatsApp accepted to give the old
// message back says where the message is now: under Missed, not sent.
func TestNativeChangeFailsAfterTheTakeBack(t *testing.T) {
	if !NativeScheduling || !takeBackProven {
		// unproven, a new time for one WhatsApp holds is refused before any
		// taking back (TestNativeSendNowHeld), so this cannot happen
		t.Skip("WhatsApp's own scheduling is off, or taking back is not proven")
	}
	g := nativeRig(t)
	id, _ := g.native("See you at nine")
	r := g.row(id)
	lv, err := g.m.SchedulePrepare(ctx(), ScheduleIn{Schedule: id, Hash: r.hash, Place: PlaceWindow, At: g.at(2 * time.Hour), Way: WayWhatsApp})
	if err != nil {
		t.Fatal(err)
	}
	// the store refuses the new row (a full disk, a broken file)
	if _, err := g.db.ExecContext(ctx(), `CREATE TRIGGER no_new_row BEFORE INSERT ON scheduled BEGIN SELECT RAISE(ABORT, 'test: no new row'); END`); err != nil {
		t.Fatal(err)
	}
	out, err := g.m.Approve(ctx(), laterPressOf(lv, PlaceWindow))
	if err != nil || out.State != "failed" || out.Detail != ErrChangeTakenBack.Error() {
		t.Fatalf("press: %+v %v", out, err)
	}
	if ReasonCode(ErrChangeTakenBack) != "change_taken_back" {
		t.Fatal("no code for the card")
	}
	if row := g.row(id); row.state != SchedMissed || row.reason != SchedTakenBack || !row.fields.Valid {
		t.Fatalf("row: %s %s", row.state, row.reason)
	}
	l, err := g.m.ScheduleList(ctx())
	if err != nil || len(l) != 1 || l[0].State != SchedMissed || l[0].Reason != shownReason(SchedTakenBack) {
		t.Fatalf("list: %+v %v", l, err)
	}
	if len(g.nat.handOvers()) != 1 || g.sentCount() != 0 {
		t.Fatal("handed over again or sent")
	}
	// the clock's way gives no take-back, so a failure there says the usual
	c := nativeRig(t)
	cv := c.draft(alice, "x")
	cid := c.schedule(cv.ID, c.at(5*time.Minute))
	cr := c.row(cid)
	clv, err := c.m.SchedulePrepare(ctx(), ScheduleIn{Schedule: cid, Hash: cr.hash, Place: PlaceWindow, At: c.at(6 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.ExecContext(ctx(), `CREATE TRIGGER no_new_row BEFORE INSERT ON scheduled BEGIN SELECT RAISE(ABORT, 'test: no new row'); END`); err != nil {
		t.Fatal(err)
	}
	if out, err := c.m.Approve(ctx(), laterPressOf(clv, PlaceWindow)); err != nil || out.State != "failed" || out.Detail == ErrChangeTakenBack.Error() {
		t.Fatalf("clock: %+v %v", out, err)
	}
}

// m6: after this computer was off, a message whose moment passed long ago is
// made "not known" only once WhatsApp's notices of that time have arrived.
func TestNativeNoWordWaitsForTheBacklog(t *testing.T) {
	if !NativeScheduling {
		t.Skip("WhatsApp's own scheduling is switched off")
	}
	g := nativeRig(t)
	caught := false
	g.m.o.CaughtUp = func() bool { return caught }
	id, at := g.native("See you at nine")
	g.setClock(at + int64(2*nativeNoWord/time.Second))
	g.m.ClockTick(ctx())
	if r := g.row(id); r.state != SchedWithWhatsApp {
		t.Fatalf("before the backlog: %s %s", r.state, r.reason)
	}
	// the backlog brings the notice: sent, never "not known"
	g.m.NativePosted(ctx(), g.rkidOf(id), true)
	caught = true
	g.m.ClockTick(ctx())
	if r := g.row(id); r.state != SchedSent {
		t.Fatalf("after the notice: %s", r.state)
	}
	// without a notice in the backlog: not known once it has arrived
	h := nativeRig(t)
	hc := false
	h.m.o.CaughtUp = func() bool { return hc }
	hid, hat := h.native("Lunch?")
	h.setClock(hat + int64(2*nativeNoWord/time.Second))
	h.m.ClockTick(ctx())
	if h.row(hid).state != SchedWithWhatsApp {
		t.Fatal("not known before the backlog")
	}
	hc = true
	h.m.ClockTick(ctx())
	if r := h.row(hid); r.state != SchedUnknown || r.reason != SchedNoWord {
		t.Fatalf("after the backlog: %s %s", r.state, r.reason)
	}
}

// B1: while taking back is not proven, Send now on a message WhatsApp holds
// (or may hold) is refused with one sentence, and nothing is asked of
// WhatsApp; a message on Halyard's clock is sent now as before.
func TestNativeSendNowHeld(t *testing.T) {
	if !NativeScheduling || takeBackProven {
		t.Skip("WhatsApp's own scheduling is off, or taking back is proven")
	}
	g := nativeRig(t)
	id, _ := g.native("See you at nine")
	r := g.row(id)
	if _, err := g.m.ScheduleRestore(ctx(), ScheduleActIn{ID: id, Hash: r.hash, Place: PlaceWindow}); !errors.Is(err, ErrSendNowHeld) {
		t.Fatalf("with WhatsApp: %v", err)
	}
	if ReasonCode(ErrSendNowHeld) != "send_now_held" {
		t.Fatal("no code for the card")
	}
	if g.row(id).state != SchedWithWhatsApp || len(g.nat.takeBacks()) != 0 || g.sentCount() != 0 {
		t.Fatal("taken back, moved or sent")
	}
	// a hand-over not known, its moment ahead: WhatsApp may hold it
	g.nat.set(errors.New("timed out"), nil)
	v := g.draft(bob, "Lunch?")
	out := g.handTo(v.ID, g.at(time.Hour))
	if out.State != "unknown" {
		t.Fatalf("hand-over: %+v", out)
	}
	if _, err := g.m.ScheduleRestore(ctx(), ScheduleActIn{ID: out.Action, Hash: g.row(out.Action).hash, Place: PlaceWindow}); !errors.Is(err, ErrSendNowHeld) {
		t.Fatalf("not known: %v", err)
	}
	// a new time for one WhatsApp holds: refused the same, nothing asked of
	// WhatsApp, nothing handed over again
	if _, err := g.m.SchedulePrepare(ctx(), ScheduleIn{Schedule: id, Hash: r.hash, Place: PlaceWindow, At: g.at(2 * time.Hour), Way: WayWhatsApp}); !errors.Is(err, ErrSendNowHeld) {
		t.Fatalf("new time, with WhatsApp: %v", err)
	}
	if g.row(id).state != SchedWithWhatsApp || len(g.nat.takeBacks()) != 0 || len(g.nat.handOvers()) != 1 {
		t.Fatal("taken back, moved or handed over again")
	}
	// one WhatsApp accepted to give back (its chat left the list): Send now
	// and a new time are refused; deleting it is not
	b := nativeRig(t)
	b.setOnList(alice, true)
	bid, _ := b.native("Tea?")
	b.setOnList(alice, false)
	b.m.ClockTick(ctx())
	br := b.row(bid)
	if br.state != SchedStopped || br.reason != SchedChatRemoved {
		t.Fatalf("given back: %s %s", br.state, br.reason)
	}
	b.setOnList(alice, true)
	if _, err := b.m.ScheduleRestore(ctx(), ScheduleActIn{ID: bid, Hash: br.hash, Place: PlaceWindow}); !errors.Is(err, ErrSendNowHeld) {
		t.Fatalf("Send now, given back: %v", err)
	}
	if _, err := b.m.SchedulePrepare(ctx(), ScheduleIn{Schedule: bid, Hash: br.hash, Place: PlaceWindow, At: b.at(2 * time.Hour)}); !errors.Is(err, ErrSendNowHeld) {
		t.Fatalf("new time, given back: %v", err)
	}
	if a, err := b.m.ScheduleCancel(ctx(), ScheduleActIn{ID: bid, Place: PlaceWindow}); err != nil || a.Outcome != SchedCancelled {
		t.Fatalf("delete, given back: %+v %v", a, err)
	}
	if b.sentCount() != 0 || len(b.nat.handOvers()) != 1 {
		t.Fatal("sent or handed over again")
	}
	// Halyard's clock: Send now as before
	cv := g.draft(alice, "x")
	cid := g.schedule(cv.ID, g.at(5*time.Minute))
	dv, err := g.m.ScheduleRestore(ctx(), ScheduleActIn{ID: cid, Hash: g.row(cid).hash, Place: PlaceWindow})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := g.m.Approve(ctx(), Press{ID: dv.ID, Hash: dv.Hash, Token: dv.Token, Place: PlaceWindow}); err != nil || out.State != "sent" {
		t.Fatalf("clock's Send now: %+v %v", out, err)
	}
}

// B1: after WhatsApp's confirmation the views are told only that WhatsApp
// was asked to take it back and accepted the request, while that is not
// proven; once proven, as built.
func TestNativeTakeBackWording(t *testing.T) {
	if !NativeScheduling {
		t.Skip("WhatsApp's own scheduling is switched off")
	}
	g := nativeRig(t)
	id, _ := g.native("See you at nine")
	a, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: id, Place: PlaceWindow})
	if err != nil || a.Outcome != SchedCancelled {
		t.Fatalf("cancel: %+v %v", a, err)
	}
	want, detail := SchedTakenBack, ""
	if !takeBackProven {
		want, detail = SchedTakeBackAccepted, SchedTakeBackAccepted
	}
	if a.Detail != detail {
		t.Fatalf("cancel's detail: %q", a.Detail)
	}
	if st := g.m.ScheduleStateOf(ctx(), id); st.State != SchedCancelled || st.Reason != want {
		t.Fatalf("state: %+v", st)
	}
	if row := g.row(id); row.reason != SchedTakenBack {
		t.Fatalf("stored reason: %s", row.reason)
	}
	// a clock message's cancel says nothing of WhatsApp
	cv := g.draft(alice, "x")
	cid := g.schedule(cv.ID, g.at(5*time.Minute))
	if a, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: cid, Place: PlaceWindow}); err != nil || a.Outcome != SchedCancelled || a.Detail != "" {
		t.Fatalf("clock cancel: %+v %v", a, err)
	}
}
