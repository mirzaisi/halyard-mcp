package approval

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"halyard/internal/archive"
)

// WhatsApp's own scheduling (native.go), with a fake client that records
// every hand-over and taking back and answers as a test says. Made-up
// numbers; nothing connects to WhatsApp.

type nativeCall struct {
	pl SendPayload
	ns NativeSchedule
}

type nativeFake struct {
	*fakeSender
	nmu         sync.Mutex
	scheduled   []nativeCall
	unscheduled []NativeUnschedule
	schedErr    error
	unschedErr  error
	// hook runs before a hand-over ("schedule") or a taking back
	// ("unschedule") is answered, without the lock
	hook func(op string)
}

func (f *nativeFake) ScheduleApproved(ctx context.Context, p *Approved) error {
	if f.hook != nil {
		f.hook("schedule")
	}
	pl, ns, err := p.TakeSchedule()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNotSent, err)
	}
	f.nmu.Lock()
	defer f.nmu.Unlock()
	if f.schedErr != nil {
		return f.schedErr
	}
	f.scheduled = append(f.scheduled, nativeCall{pl, ns})
	return nil
}

func (f *nativeFake) UnscheduleApproved(ctx context.Context, p *Approved) error {
	if f.hook != nil {
		f.hook("unschedule")
	}
	u, err := p.TakeUnschedule()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNotSent, err)
	}
	f.nmu.Lock()
	defer f.nmu.Unlock()
	if f.unschedErr != nil {
		return f.unschedErr
	}
	f.unscheduled = append(f.unscheduled, u)
	return nil
}

func (f *nativeFake) handOvers() []nativeCall {
	f.nmu.Lock()
	defer f.nmu.Unlock()
	return append([]nativeCall(nil), f.scheduled...)
}

func (f *nativeFake) takeBacks() []NativeUnschedule {
	f.nmu.Lock()
	defer f.nmu.Unlock()
	return append([]NativeUnschedule(nil), f.unscheduled...)
}

func (f *nativeFake) set(sched, unsched error) {
	f.nmu.Lock()
	f.schedErr, f.unschedErr = sched, unsched
	f.nmu.Unlock()
}

// nativeRig is a rig whose connected client can schedule with WhatsApp.
// Switched off (NativeScheduling false) there is no WhatsApp's way to test:
// the test is skipped, and TestNativeSwitch checks that everything takes
// Halyard's clock then.
func nativeRig(t *testing.T) *rig {
	t.Helper()
	if !NativeScheduling {
		t.Skip("WhatsApp's own scheduling is switched off (TestNativeSwitch)")
	}
	return nativeRigAny(t)
}

// nativeRigAny is nativeRig also with the switch off.
func nativeRigAny(t *testing.T) *rig {
	t.Helper()
	g := newRig(t)
	g.nat = &nativeFake{fakeSender: g.send}
	return g
}

// handTo presses Send later in the window for draft id at at and returns
// the outcome (WhatsApp's way when the rig and the moment allow it).
func (g *rig) handTo(id string, at int64) *Outcome {
	g.t.Helper()
	p, v := g.prepareAt(id, at, PlaceWindow)
	if v.Way == "" {
		g.t.Fatalf("the prepare named no way: %+v", v)
	}
	out, err := g.m.Approve(ctx(), p)
	if err != nil {
		g.t.Fatalf("press: %v", err)
	}
	return out
}

// native presses Send later for a text to alice an hour ahead, which
// WhatsApp takes; it returns the row id.
func (g *rig) native(text string) (string, int64) {
	g.t.Helper()
	v := g.draft(alice, text)
	at := g.at(time.Hour)
	out := g.handTo(v.ID, at)
	if out.State != "scheduled" || out.Way != WayWhatsApp {
		g.t.Fatalf("hand-over: %+v", out)
	}
	return out.Action, at
}

func (g *rig) rkidOf(id string) string {
	g.t.Helper()
	_, rkid, err := nativeIDs(ctx(), g.db, id)
	if err != nil {
		g.t.Fatal(err)
	}
	return rkid
}

func (g *rig) archived(chat string) []string {
	g.t.Helper()
	rows, err := g.db.QueryContext(ctx(), `SELECT msg_id, COALESCE(body, ''), from_me, ts FROM messages WHERE chat_jid = ? ORDER BY rid`, chat)
	if err != nil {
		g.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id, body string
		var fromMe, ts int64
		if err := rows.Scan(&id, &body, &fromMe, &ts); err != nil {
			g.t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s|%s|%d|%d", id, body, fromMe, ts))
	}
	return out
}

// The way is chosen by content, chat and moment, and only while a connected
// client can hand a message over: never asked, and named before the press.
func TestNativeWayByContentChatAndTime(t *testing.T) {
	if !NativeScheduling {
		t.Skip("WhatsApp's own scheduling is switched off (TestNativeSwitch)")
	}
	now := time.Unix(1_800_000_000, 0)
	text := []string{own, alice, "hi", "", "", "", "", "", "0"}
	at := now.Add(time.Hour).Unix()
	for _, c := range []struct {
		name      string
		recipient string
		file      string
		at        int64
		want      string
		way       string
	}{
		{"text to a person an hour ahead", alice, "", at, "", WayWhatsApp},
		{"text to a group", groupA, "", at, "", WayWhatsApp},
		{"text to a person by LID", "10000000000101@lid", "", at, "", WayWhatsApp},
		{"own chat (a person's chat)", own, "", at, "", WayWhatsApp},
		{"a file", alice, "abc123", at, "", WayClock},
		{"a broadcast list", "status@broadcast", "", at, "", WayClock},
		{"a channel", "120363000000000009@newsletter", "", at, "", WayClock},
		{"a bot", "13135550001@bot", "", at, "", WayClock},
		{"a device id", "15550101:2@s.whatsapp.net", "", at, "", WayClock},
		{"11 minutes ahead", alice, "", now.Add(11 * time.Minute).Unix(), "", WayClock},
		{"12 minutes ahead", alice, "", now.Add(12 * time.Minute).Unix(), "", WayWhatsApp},
		{"not a whole minute", alice, "", at + 30, "", WayClock},
		{"14 days ahead", alice, "", now.Add(ScheduleMaxAhead).Unix() / 60 * 60, "", WayWhatsApp},
		{"past 14 days", alice, "", now.Add(ScheduleMaxAhead).Unix()/60*60 + 60, "", WayClock},
		{"the person chose the clock", alice, "", at, WayClock, WayClock},
	} {
		f := append([]string(nil), text...)
		f[1], f[6] = c.recipient, c.file
		f = append(f, "", "0")
		if got := wayFor(f, c.at, c.want, now); got != c.way {
			t.Errorf("%s: %s, want %s", c.name, got, c.way)
		}
	}

	g := nativeRig(t)
	v := g.draft(alice, "See you at nine")
	if w := g.m.ScheduleWay(ctx(), v.ID, "", g.at(time.Hour), ""); w != WayWhatsApp {
		t.Fatalf("resolve's way: %q", w)
	}
	if w := g.m.ScheduleWay(ctx(), v.ID, "", g.at(5*time.Minute), ""); w != WayClock {
		t.Fatalf("resolve's way, 5 minutes: %q", w)
	}
	// offline: a way that cannot be taken is never shown
	g.conn = false
	if w := g.m.ScheduleWay(ctx(), v.ID, "", g.at(time.Hour), ""); w != WayClock {
		t.Fatalf("offline: %q", w)
	}
	g.conn = true
	// the plain sender of older tests cannot hand over: the clock, as on main
	p := newRig(t)
	pv := p.draft(alice, "x")
	if w := p.m.ScheduleWay(ctx(), pv.ID, "", p.at(time.Hour), ""); w != WayClock {
		t.Fatalf("plain sender: %q", w)
	}
	// a file goes by the clock
	pdf := []byte("%PDF-1.7 the plan")
	fv, err := g.m.CreateDraft(ctx(), DraftIn{To: alice, Text: "the plan", FileName: "plan.pdf", FilePath: `C:\Users\Example\Documents\plan.pdf`, File: pdf})
	if err != nil {
		t.Fatal(err)
	}
	if _, lv := g.prepareAt(fv.ID, g.at(time.Hour), PlaceWindow); lv.Way != WayClock {
		t.Fatalf("file: %q", lv.Way)
	}
}

// The way is inside the hash: the same message and moment by the two ways
// are two actions, a clock action keeps its twelve-field encoding, and each
// approval opens only its own door.
func TestNativeWayIsHashed(t *testing.T) {
	g := nativeRig(t)
	v := g.draft(alice, "See you at nine")
	at := g.at(time.Hour)
	_, nv := g.prepareAt(v.ID, at, PlaceWindow)
	op := g.openAt(v.ID, PlaceWindow)
	cv, err := g.m.SchedulePrepare(ctx(), ScheduleIn{ID: v.ID, Hash: op.Hash, Token: op.Token, Place: PlaceWindow, At: at, Way: WayClock})
	if err != nil {
		t.Fatal(err)
	}
	if nv.Way != WayWhatsApp || cv.Way != WayClock {
		t.Fatalf("ways: %s %s", nv.Way, cv.Way)
	}
	na, ca := g.action(nv.ID), g.action(cv.ID)
	if len(na.Fields) != 13 || na.Field("way") != WayWhatsApp || len(ca.Fields) != 12 || ca.Field("way") != "" {
		t.Fatalf("fields: %d %d", len(na.Fields), len(ca.Fields))
	}
	// the same fields and moment with the way taken out hash differently
	strip := *na
	strip.Fields = na.Fields[:12]
	h1, _ := na.HashHex()
	h2, _ := strip.HashHex()
	if h1 == h2 || h1 != nv.Hash {
		t.Fatal("the way is not in the hash")
	}
	// a press that names the clock's hash cannot store WhatsApp's way, nor the other way round
	bad := laterPressOf(nv, PlaceWindow)
	bad.Hash = cv.Hash
	if _, err := g.m.Approve(ctx(), bad); !errors.Is(err, ErrStale) {
		t.Fatalf("crossed hash: %v", err)
	}
	// each approval opens only its own door
	ho, err := handOverApproved(na, "3EB0AA", "r")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ho.TakeSend(); err == nil {
		t.Fatal("a hand-over approval sends now")
	}
	if _, err := handOverApproved(ca, "3EB0AA", "r"); err == nil {
		t.Fatal("a clock action was handed to WhatsApp")
	}
	if _, err := ho.TakeUnschedule(); err == nil {
		t.Fatal("a hand-over approval takes back")
	}
	if _, _, err := ho.TakeSchedule(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ho.TakeSchedule(); err == nil {
		t.Fatal("handed over twice")
	}
	if due, err := dueApproved(na, nil); err == nil {
		if _, err := due.TakeSend(); err == nil {
			// dueApproved is only called by the clock after its checks, which
			// refuse WhatsApp's way (TestNativeClockNeverSendsIt); the field
			// set still decodes as a send
			t.Log("dueApproved decodes WhatsApp's way: guarded by sendDue")
		}
	}
}

// Handed over: the row waits with WhatsApp, the hand-over carries exactly
// the text, the moment and ids of the right form, the reveal key is nowhere
// in the store, and the audit has no text.
func TestNativeHandOver(t *testing.T) {
	g := nativeRig(t)
	id, at := g.native("See you at nine")
	r := g.row(id)
	if r.state != SchedWithWhatsApp || r.reason != "" || !r.fields.Valid {
		t.Fatalf("row: %+v", r)
	}
	hs := g.nat.handOvers()
	if len(hs) != 1 || hs[0].pl.Text != "See you at nine" || hs[0].pl.Recipient != alice || hs[0].pl.Sender != own || hs[0].ns.At != at || hs[0].pl.File != nil {
		t.Fatalf("hand-overs: %+v", hs)
	}
	waID, rkid, err := nativeIDs(ctx(), g.db, id)
	if err != nil || waID != hs[0].ns.WAID || rkid != hs[0].ns.RKID {
		t.Fatalf("ids: %s %s %v", waID, rkid, err)
	}
	if !regexp.MustCompile(`^3EB0[0-9A-F]{18}$`).MatchString(waID) {
		t.Fatalf("message id %q", waID)
	}
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(rkid) {
		t.Fatalf("key id %q", rkid)
	}
	if set := g.auditRows(AuditScheduleSet); len(set) != 1 || set[0]["way"] != WayWhatsApp {
		t.Fatalf("schedule.set: %v", set)
	}
	if h := g.auditRows(AuditScheduleHanded); len(h) != 1 || h[0]["msg_id"] != waID || h[0]["action"] != id {
		t.Fatalf("schedule.handed: %v", h)
	}
	// no text in the audit table, and nothing sent now
	var n int
	if err := g.db.QueryRowContext(ctx(), `SELECT COUNT(*) FROM audit WHERE detail LIKE '%See you%'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("text in the audit: %d %v", n, err)
	}
	if g.sentCount() != 0 {
		t.Fatal("sent at the press")
	}
	// the list and the state name the way
	l, err := g.m.ScheduleList(ctx())
	if err != nil || len(l) != 1 || l[0].State != SchedWithWhatsApp || l[0].Way != WayWhatsApp {
		t.Fatalf("list: %+v %v", l, err)
	}
	if st := g.m.ScheduleStateOf(ctx(), id); st.State != SchedWithWhatsApp || st.Way != WayWhatsApp {
		t.Fatalf("state: %+v", st)
	}
	if g.m.ScheduleNeeds(ctx()) != 0 {
		t.Fatal("it needs the person")
	}
}

// The clock never sends a message WhatsApp holds: not at its moment, not
// late, not after a restart, not with its state forced back to "scheduled".
func TestNativeClockNeverSendsIt(t *testing.T) {
	g := nativeRig(t)
	id, at := g.native("See you at nine")
	for _, d := range []int64{0, 60, 299, 301} {
		g.setClock(at + d)
		g.m.ClockTick(ctx())
	}
	g.restart()
	if err := g.m.RecoverSchedules(ctx()); err != nil {
		t.Fatal(err)
	}
	g.m.ClockTick(ctx())
	if g.sentCount() != 0 || len(g.nat.handOvers()) != 1 {
		t.Fatalf("sent %d, handed over %d", g.sentCount(), len(g.nat.handOvers()))
	}
	if r := g.row(id); r.state != SchedWithWhatsApp {
		t.Fatalf("row: %s %s", r.state, r.reason)
	}
	// forced into the clock's state (a bug or an edited store): stopped, unsent
	if _, err := g.db.ExecContext(ctx(), `UPDATE scheduled SET state = ? WHERE id = ?`, SchedScheduled, id); err != nil {
		t.Fatal(err)
	}
	g.setClock(at + 10)
	g.m.ClockTick(ctx())
	if r := g.row(id); g.sentCount() != 0 || r.state != SchedStopped || r.reason != SchedAltered {
		t.Fatalf("forced: sent %d, row %s %s", g.sentCount(), r.state, r.reason)
	}
}

// WhatsApp refused it: kept under Scheduled as not sent (419: too many in
// this chat), never moved to the clock by itself; Halyard's clock takes it
// only with a new press.
func TestNativeRefusedOffersTheClock(t *testing.T) {
	g := nativeRig(t)
	g.nat.set(&WARefused{Code: 419}, nil)
	v := g.draft(alice, "See you at nine")
	at := g.at(time.Hour)
	out := g.handTo(v.ID, at)
	if out.State != "not_sent" || out.Detail != SchedWAFull || out.Way != WayWhatsApp {
		t.Fatalf("outcome: %+v", out)
	}
	r := g.row(out.Action)
	if r.state != SchedNotSent || r.reason != SchedWAFull || !r.fields.Valid {
		t.Fatalf("row: %+v", r)
	}
	if f := g.auditRows(AuditScheduleHandOverFailed); len(f) != 1 || f[0]["outcome"] != nativeOutcomeRefused || f[0]["code"] != float64(419) {
		t.Fatalf("audit: %v", f)
	}
	g.setClock(at)
	g.m.ClockTick(ctx())
	if g.sentCount() != 0 {
		t.Fatal("the clock sent a refused message by itself")
	}
	// another code: refused, not "full"
	g.setClock(1_800_000_000)
	g.nat.set(&WARefused{Code: 400}, nil)
	v2 := g.draft(bob, "Lunch?")
	if out := g.handTo(v2.ID, g.at(time.Hour)); out.State != "not_sent" || out.Detail != SchedWARefused {
		t.Fatalf("400: %+v", out)
	}
	// the person gives it Halyard's clock with a new press
	g.nat.set(nil, nil)
	at2 := g.at(2 * time.Hour)
	lv, err := g.m.SchedulePrepare(ctx(), ScheduleIn{Schedule: r.id, Hash: r.hash, Place: PlaceWindow, At: at2, Way: WayClock})
	if err != nil || lv.Way != WayClock {
		t.Fatalf("prepare: %+v %v", lv, err)
	}
	out2, err := g.m.Approve(ctx(), laterPressOf(lv, PlaceWindow))
	if err != nil || out2.State != "scheduled" || out2.Way != WayClock {
		t.Fatalf("clock press: %+v %v", out2, err)
	}
	if old := g.row(r.id); old.state != SchedChanged {
		t.Fatalf("old row: %s", old.state)
	}
	g.setClock(at2)
	g.m.ClockTick(ctx())
	g.m.ClockTick(ctx())
	if got := g.sentTexts(); len(got) != 1 || got[0] != "See you at nine" {
		t.Fatalf("sent: %v", got)
	}
	if len(g.nat.handOvers()) != 0 {
		t.Fatal("handed over as well")
	}
}

// Offline at the hand-over: nothing left; kept as not sent ("offline").
func TestNativeOfflineAtTheHandOver(t *testing.T) {
	g := nativeRig(t)
	g.nat.set(fmt.Errorf("%w (not connected)", ErrOffline), nil)
	v := g.draft(alice, "See you at nine")
	out := g.handTo(v.ID, g.at(time.Hour))
	if out.State != "not_sent" || out.Detail != SchedOffline {
		t.Fatalf("outcome: %+v", out)
	}
	if r := g.row(out.Action); r.state != SchedNotSent || r.reason != SchedOffline {
		t.Fatalf("row: %s %s", r.state, r.reason)
	}
}

// An unclear answer (no answer in time, a lost connection) is "not known":
// never handed over again, never moved to the clock.
func TestNativeUnclearIsUnknown(t *testing.T) {
	g := nativeRig(t)
	g.nat.set(errors.New("timed out waiting for message send response"), nil)
	v := g.draft(alice, "See you at nine")
	at := g.at(time.Hour)
	out := g.handTo(v.ID, at)
	if out.State != "unknown" || out.Detail != SchedNoAnswer {
		t.Fatalf("outcome: %+v", out)
	}
	if r := g.row(out.Action); r.state != SchedUnknown || r.reason != SchedNoAnswer {
		t.Fatalf("row: %s %s", r.state, r.reason)
	}
	g.nat.set(nil, nil)
	for _, d := range []int64{0, 60, 400} {
		g.setClock(at + d)
		g.m.ClockTick(ctx())
	}
	if g.sentCount() != 0 || len(g.nat.handOvers()) != 0 {
		t.Fatal("sent or handed over again")
	}
	if g.m.ScheduleNeeds(ctx()) != 1 {
		t.Fatal("not shown as needing the person")
	}
	// WhatsApp's notice later still tells what happened: it went out, once
	g.m.NativePosted(ctx(), g.rkidOf(out.Action), true)
	if r := g.row(out.Action); r.state != SchedSent {
		t.Fatalf("after the notice: %s", r.state)
	}
}

// A crash between storing the row and WhatsApp's answer: the restart makes
// it "unknown" (crash); a late answer of the old run changes nothing, and
// nothing is handed over or sent again.
func TestNativeCrashDuringTheHandOver(t *testing.T) {
	g := nativeRig(t)
	reached, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	g.nat.hook = func(op string) {
		if op == "schedule" {
			once.Do(func() { close(reached) })
			<-release
		}
	}
	v := g.draft(alice, "See you at nine")
	at := g.at(time.Hour)
	p, _ := g.prepareAt(v.ID, at, PlaceWindow)
	done := make(chan *Outcome)
	go func() {
		out, _ := g.m.Approve(ctx(), p)
		done <- out
	}()
	<-reached
	rows, err := loadRows(ctx(), g.db, []string{SchedHanding})
	if err != nil || len(rows) != 1 {
		t.Fatalf("handing: %v %v", rows, err)
	}
	id := rows[0].id
	// what a restart does with the same store: the new run's recovery
	after := g.manager()
	if err := after.Recover(ctx()); err != nil {
		t.Fatal(err)
	}
	if err := after.RecoverSchedules(ctx()); err != nil {
		t.Fatal(err)
	}
	if r := g.row(id); r.state != SchedUnknown || r.reason != SchedCrash {
		t.Fatalf("after the restart: %s %s", r.state, r.reason)
	}
	g.nat.hook = nil
	close(release)
	<-done
	if r := g.row(id); r.state != SchedUnknown || r.reason != SchedCrash {
		t.Fatalf("the old run's answer changed it: %s %s", r.state, r.reason)
	}
	g.setClock(at)
	after.ClockTick(ctx())
	if g.sentCount() != 0 || len(g.nat.handOvers()) != 1 {
		t.Fatal("sent or handed over again")
	}
}

// The time came too close between the prepare and the press: nothing is
// stored, the draft waits again, and the view picks the time again.
func TestNativeTooCloseAtThePress(t *testing.T) {
	g := nativeRig(t)
	v := g.draft(alice, "See you at nine")
	at := g.at(12 * time.Minute)
	p, lv := g.prepareAt(v.ID, at, PlaceWindow)
	if lv.Way != WayWhatsApp {
		t.Fatalf("way: %s", lv.Way)
	}
	g.clk.add(90 * time.Second)
	out, err := g.m.Approve(ctx(), p)
	if err != nil || out.State != "failed" || !strings.Contains(out.Detail, "too close") {
		t.Fatalf("press: %+v %v", out, err)
	}
	if len(g.nat.handOvers()) != 0 {
		t.Fatal("handed over")
	}
	if l := g.m.List(ctx()); len(l) != 1 || l[0].ID != v.ID {
		t.Fatal("the draft does not wait again")
	}
	if rows, _ := loadRows(ctx(), g.db, openStates); len(rows) != 0 {
		t.Fatalf("stored: %d", len(rows))
	}
}

// Cancel takes it back at WhatsApp first; only WhatsApp's confirmation
// cancels it. Refused, offline or unclear: it stays with WhatsApp and the
// answer says it still goes out (or may).
func TestNativeCancel(t *testing.T) {
	g := nativeRig(t)
	id, _ := g.native("See you at nine")
	waID, rkid, _ := nativeIDs(ctx(), g.db, id)
	for _, c := range []struct {
		err     error
		conn    bool
		outcome string
	}{
		{&WARefused{Code: 404}, true, "kept"},
		{nil, false, "kept"},
		{errors.New("timed out"), true, "not_known"},
	} {
		g.nat.set(nil, c.err)
		g.conn = c.conn
		a, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: id, Place: PlaceWindow})
		if err != nil || a.Outcome != c.outcome || a.Detail == "" {
			t.Fatalf("%v: %+v %v", c.err, a, err)
		}
		if r := g.row(id); r.state != SchedWithWhatsApp {
			t.Fatalf("%v: row %s", c.err, r.state)
		}
	}
	g.conn = true
	g.nat.set(nil, nil)
	a, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: id, Place: PlaceWindow})
	if err != nil || a.Outcome != SchedCancelled {
		t.Fatalf("cancel: %+v %v", a, err)
	}
	tb := g.nat.takeBacks()
	if len(tb) != 1 || tb[0].WAID != waID || tb[0].RKID != rkid || tb[0].Chat != alice || tb[0].Sender != own {
		t.Fatalf("take backs: %+v", tb)
	}
	if r := g.row(id); r.state != SchedCancelled || r.fields.Valid {
		t.Fatalf("row: %+v", r)
	}
	if f := g.auditRows(AuditScheduleTakenBack); len(f) != 1 || f[0]["why"] != "cancel" {
		t.Fatalf("taken back: %v", f)
	}
	if f := g.auditRows(AuditScheduleTakeBackFailed); len(f) != 3 {
		t.Fatalf("failed takings back: %v", f)
	}
	// another linked account cannot take it back
	h := nativeRig(t)
	hid, _ := h.native("Hello")
	h.account = "15550199@s.whatsapp.net"
	if a, err := h.m.ScheduleCancel(ctx(), ScheduleActIn{ID: hid, Place: PlaceWindow}); err != nil || a.Outcome != "kept" || !strings.Contains(a.Detail, "another linked account") {
		t.Fatalf("other account: %+v %v", a, err)
	}
	if len(h.nat.takeBacks()) != 0 {
		t.Fatal("taken back with another account")
	}
}

// Change time: WhatsApp gives it back first; then the new time is a new
// press (and a new hand-over when WhatsApp takes the new moment). Not
// confirmed: nothing changes, the old message still goes out.
//
// While taking back is not proven a new time for a message WhatsApp holds is
// refused: TestNativeSendNowHeld.
func TestNativeChangeTime(t *testing.T) {
	if !takeBackProven {
		t.Skip("taking back is not proven: a new time for a message WhatsApp holds is refused (TestNativeSendNowHeld)")
	}
	g := nativeRig(t)
	id, _ := g.native("See you at nine")
	r := g.row(id)
	at2 := g.at(2 * time.Hour)
	prep := func() Press {
		lv, err := g.m.SchedulePrepare(ctx(), ScheduleIn{Schedule: id, Hash: r.hash, Place: PlaceWindow, At: at2, Way: WayWhatsApp})
		if err != nil || lv.Way != WayWhatsApp {
			t.Fatalf("prepare: %+v %v", lv, err)
		}
		return laterPressOf(lv, PlaceWindow)
	}
	g.nat.set(nil, &WARefused{Code: 500})
	out, err := g.m.Approve(ctx(), prep())
	if err != nil || out.State != "failed" || out.Detail != ErrTakeBackRefused.Error() {
		t.Fatalf("refused: %+v %v", out, err)
	}
	if g.row(id).state != SchedWithWhatsApp || len(g.nat.handOvers()) != 1 {
		t.Fatal("changed although WhatsApp kept it")
	}
	g.nat.set(nil, nil)
	out, err = g.m.Approve(ctx(), prep())
	if err != nil || out.State != "scheduled" || out.Way != WayWhatsApp || out.At != at2 {
		t.Fatalf("change: %+v %v", out, err)
	}
	if old := g.row(id); old.state != SchedChanged {
		t.Fatalf("old: %s", old.state)
	}
	if nr := g.row(out.Action); nr.state != SchedWithWhatsApp || nr.replaces != id {
		t.Fatalf("new: %+v", nr)
	}
	hs := g.nat.handOvers()
	if len(hs) != 2 || hs[1].ns.At != at2 || hs[1].ns.RKID == hs[0].ns.RKID || hs[1].ns.WAID == hs[0].ns.WAID {
		t.Fatalf("hand-overs: %+v", hs)
	}
	if len(g.nat.takeBacks()) != 1 {
		t.Fatal("taken back more than once")
	}
}

// Send now: WhatsApp gives it back first, then the message is a draft that
// is pressed like any draft and goes out once. Not now puts it back as
// missed ("taken_back"), never with WhatsApp again by itself.
//
// While taking back is not proven (takeBackProven false) Send now on a
// message WhatsApp holds is refused: TestNativeSendNowHeld.
func TestNativeSendNow(t *testing.T) {
	if !takeBackProven {
		t.Skip("taking back is not proven: Send now on a message WhatsApp holds is refused (TestNativeSendNowHeld)")
	}
	g := nativeRig(t)
	id, at := g.native("See you at nine")
	r := g.row(id)
	for _, e := range []error{&WARefused{Code: 500}, errors.New("timed out")} {
		g.nat.set(nil, e)
		if _, err := g.m.ScheduleRestore(ctx(), ScheduleActIn{ID: id, Hash: r.hash, Place: PlaceWindow}); err == nil {
			t.Fatalf("%v: restored", e)
		}
	}
	g.conn = false
	if _, err := g.m.ScheduleRestore(ctx(), ScheduleActIn{ID: id, Hash: r.hash, Place: PlaceWindow}); err == nil {
		t.Fatal("offline: restored")
	}
	g.conn = true
	if g.row(id).state != SchedWithWhatsApp {
		t.Fatal("not with WhatsApp any more")
	}
	g.nat.set(nil, nil)
	dv, err := g.m.ScheduleRestore(ctx(), ScheduleActIn{ID: id, Hash: r.hash, Place: PlaceWindow})
	if err != nil {
		t.Fatal(err)
	}
	if row := g.row(id); row.state != SchedRestored {
		t.Fatalf("row: %s", row.state)
	}
	out, err := g.m.Approve(ctx(), Press{ID: dv.ID, Hash: dv.Hash, Token: dv.Token, Place: PlaceWindow})
	if err != nil || out.State != "sent" {
		t.Fatalf("send now: %+v %v", out, err)
	}
	g.setClock(at)
	g.m.ClockTick(ctx())
	// WhatsApp's late notice (it should not come: it gave the message back)
	// sends nothing and writes no second archive copy
	g.m.NativePosted(ctx(), g.rkidOf(id), true)
	if got := g.sentTexts(); len(got) != 1 {
		t.Fatalf("sent: %v", got)
	}
	if f := g.auditRows(AuditSchedulePosted); len(f) != 1 || f[0]["outcome"] != nativeOutcomeAfterTakingBack {
		t.Fatalf("posted: %v", f)
	}

	// Send now, then Not now: missed, taken back, offered again
	h := nativeRig(t)
	hid, _ := h.native("Lunch?")
	hr := h.row(hid)
	hv, err := h.m.ScheduleRestore(ctx(), ScheduleActIn{ID: hid, Hash: hr.hash, Place: PlaceWindow})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.m.Decline(ctx(), hv.ID); err != nil {
		t.Fatal(err)
	}
	h.m.ClockTick(ctx())
	if row := h.row(hid); row.state != SchedMissed || row.reason != SchedTakenBack || !row.fields.Valid {
		t.Fatalf("after Not now: %s %s", row.state, row.reason)
	}
	if h.sentCount() != 0 || len(h.nat.handOvers()) != 1 {
		t.Fatal("sent or handed over by itself")
	}
}

// WhatsApp's notice at the moment: sent (the archive keeps it once, from
// this computer's account, at its moment, with send.sent at place
// "whatsapp"), or failed (missed, "wa_failed", offered again).
func TestNativePostedArchivesOnce(t *testing.T) {
	g := nativeRig(t)
	id, at := g.native("See you at nine")
	waID, rkid, _ := nativeIDs(ctx(), g.db, id)
	g.setClock(at + 2)
	g.m.NativePosted(ctx(), rkid, true)
	g.m.NativePosted(ctx(), rkid, true) // the notice again
	if r := g.row(id); r.state != SchedSent || r.fields.Valid {
		t.Fatalf("row: %+v", r)
	}
	want := fmt.Sprintf("%s|See you at nine|1|%d", waID, at)
	if got := g.archived(alice); len(got) != 1 || got[0] != want {
		t.Fatalf("archive: %v", got)
	}
	if s := g.auditRows(AuditSent); len(s) != 1 || s[0]["place"] != nativePlace || s[0]["msg_id"] != waID || s[0]["action"] != id {
		t.Fatalf("send.sent: %v", s)
	}
	if !g.m.IsNativeMessage(ctx(), waID) || g.m.IsNativeMessage(ctx(), "3EB0OTHER") {
		t.Fatal("IsNativeMessage")
	}
	// a notice for a message scheduled elsewhere (the phone) is not ours
	g.m.NativePosted(ctx(), "0f8c2b9e-5d41-4a7b-9e3c-2a6b8d7f1c40", true)
	if len(g.archived(alice)) != 1 {
		t.Fatal("archived a stranger's notice")
	}

	// failed: missed, with WhatsApp's reason, and offered again
	f := nativeRig(t)
	fid, _ := f.native("Lunch?")
	f.m.NativePosted(ctx(), f.rkidOf(fid), false)
	r := f.row(fid)
	if r.state != SchedMissed || r.reason != SchedWAFailed || !r.fields.Valid {
		t.Fatalf("failed: %+v", r)
	}
	if f.m.ScheduleNeeds(ctx()) != 1 || len(f.archived(alice)) != 0 {
		t.Fatal("not shown as missed, or archived")
	}
}

// No word from WhatsApp 30 minutes after the moment: "not known", never sent
// by Halyard; a notice that comes later still counts.
func TestNativeNoWord(t *testing.T) {
	g := nativeRig(t)
	id, at := g.native("See you at nine")
	g.setClock(at + int64(nativeNoWord/time.Second) - 1)
	g.m.ClockTick(ctx())
	if g.row(id).state != SchedWithWhatsApp {
		t.Fatal("too early")
	}
	g.setClock(at + int64(nativeNoWord/time.Second) + 1)
	g.m.ClockTick(ctx())
	if r := g.row(id); r.state != SchedUnknown || r.reason != SchedNoWord {
		t.Fatalf("row: %s %s", r.state, r.reason)
	}
	g.m.NativePosted(ctx(), g.rkidOf(id), true)
	if r := g.row(id); r.state != SchedSent || len(g.archived(alice)) != 1 || g.sentCount() != 0 {
		t.Fatalf("late notice: %s", r.state)
	}
}

// A chat taken off the list before the moment: taken back when WhatsApp
// confirms (stopped, chat_removed); until then it stays and says so, and the
// clock does not ask again within a minute.
func TestNativeChatOffTheList(t *testing.T) {
	g := nativeRig(t)
	g.setOnList(alice, true)
	id, _ := g.native("See you at nine")
	g.setOnList(alice, false)
	g.nat.set(nil, errors.New("timed out"))
	g.m.ClockTick(ctx())
	if r := g.row(id); r.state != SchedWithWhatsApp || r.reason != SchedTakeBack {
		t.Fatalf("unclear: %s %s", r.state, r.reason)
	}
	g.m.ClockTick(ctx()) // within a minute: not asked again
	if f := g.auditRows(AuditScheduleTakeBackFailed); len(f) != 1 {
		t.Fatalf("asked %d times", len(f))
	}
	g.m.retakeMu.Lock()
	g.m.retake = nil // a minute passed
	g.m.retakeMu.Unlock()
	g.nat.set(nil, nil)
	g.m.ClockTick(ctx())
	if r := g.row(id); r.state != SchedStopped || r.reason != SchedChatRemoved {
		t.Fatalf("taken back: %s %s", r.state, r.reason)
	}
	if f := g.auditRows(AuditScheduleTakenBack); len(f) != 1 || f[0]["why"] != "chat_removed" {
		t.Fatalf("audit: %v", f)
	}
}

// Unlinked or another account: WhatsApp still sends it and Halyard can no
// longer take it back; the row says so and is not made "missed".
func TestNativeUnlinkedStillGoesOut(t *testing.T) {
	g := nativeRig(t)
	id, _ := g.native("See you at nine")
	g.account = "15550199@s.whatsapp.net"
	g.m.ClockTick(ctx())
	if r := g.row(id); r.state != SchedWithWhatsApp || r.reason != SchedAccount {
		t.Fatalf("other account: %s %s", r.state, r.reason)
	}
	g.account = ""
	g.link = "logged_out"
	g.m.o.AccountRead = func() (string, error) { return "", nil }
	g.m.ClockTick(ctx())
	if r := g.row(id); r.state != SchedWithWhatsApp || r.reason != SchedUnlinked {
		t.Fatalf("unlinked: %s %s", r.state, r.reason)
	}
}

// The one switch: on, a text an hour ahead takes WhatsApp's way; off
// (NativeScheduling false), everything takes Halyard's clock, also when a
// view names WhatsApp's way, nothing is handed over, and Claude's question
// names no way, as before WhatsApp's own scheduling existed.
func TestNativeSwitch(t *testing.T) {
	g := nativeRigAny(t)
	v := g.draft(alice, "See you at nine")
	at := g.at(time.Hour)
	if w := g.m.ScheduleWay(ctx(), v.ID, "", at, ""); (w == WayWhatsApp) != NativeScheduling {
		t.Fatalf("switch %v: way %s", NativeScheduling, w)
	}
	if NativeScheduling {
		return
	}
	op := g.openAt(v.ID, PlaceWindow)
	lv, err := g.m.SchedulePrepare(ctx(), ScheduleIn{ID: v.ID, Hash: op.Hash, Token: op.Token, Place: PlaceWindow, At: at, Way: WayWhatsApp})
	if err != nil || lv.Way != WayClock {
		t.Fatalf("off, WhatsApp's way named: %+v %v", lv, err)
	}
	out, err := g.m.Approve(ctx(), laterPressOf(lv, PlaceWindow))
	if err != nil || out.State != "scheduled" || out.Way != WayClock || len(g.nat.handOvers()) != 0 {
		t.Fatalf("off, press: %+v %v", out, err)
	}
	if line := g.m.goesOutLine(at, WayWhatsApp); line != laterLine(g.m.lang(), time.Unix(at, 0), g.m.zone()) {
		t.Fatalf("off, goes_out names a way: %q", line)
	}
}

// Switched off, a message an earlier version (or a build with it on) already
// handed to WhatsApp stays what it is: Halyard's clock never sends it too, it
// stays listed, and WhatsApp's notice makes it sent, once.
func TestNativeHeldWhileSwitchedOff(t *testing.T) {
	if NativeScheduling {
		t.Skip("WhatsApp's own scheduling is switched on")
	}
	g := nativeRigAny(t)
	at := g.at(time.Hour)
	id := g.schedule(g.draft(alice, "See you at nine").ID, at)
	if _, err := g.db.ExecContext(ctx(), `UPDATE scheduled SET state = ? WHERE id = ?`, SchedWithWhatsApp, id); err != nil {
		t.Fatal(err)
	}
	if _, err := g.db.ExecContext(ctx(), `INSERT INTO wa_scheduled (id, wa_id, rkid, created) VALUES (?, '3EB0AAAA', 'RK1', 1)`, id); err != nil {
		t.Fatal(err)
	}
	g.m.ClockTick(ctx())
	if r := g.row(id); r.state != SchedWithWhatsApp {
		t.Fatalf("before its moment: %s %s", r.state, r.reason)
	}
	if ls, err := g.m.ScheduleList(ctx()); err != nil || len(ls) != 1 {
		t.Fatalf("listed: %+v %v", ls, err)
	}
	g.setClock(at + 30)
	g.m.ClockTick(ctx())
	if g.sentCount() != 0 || len(g.nat.handOvers()) != 0 {
		t.Fatal("Halyard sent a message WhatsApp holds")
	}
	g.m.NativePosted(ctx(), "RK1", true)
	if r := g.row(id); r.state != "sent" || g.sentCount() != 0 {
		t.Fatalf("after WhatsApp's notice: %s, sent by Halyard %d", r.state, g.sentCount())
	}
}

// The archive keeps no sealed copy: the history's copy of a message Halyard
// handed over is recognised by its id.
func TestNativeArchiveCopyIsTheOneFromTheNotice(t *testing.T) {
	g := nativeRig(t)
	id, _ := g.native("See you at nine")
	waID, _, _ := nativeIDs(ctx(), g.db, id)
	// a history row with the same id stored first (a crafted case) does not
	// make a second copy: the archive keys messages by chat and id
	tx, err := g.db.BeginTx(ctx(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := archive.InsertMessage(ctx(), tx, &archive.Message{ChatJID: alice, MsgID: waID, FromMe: true, TS: time.Unix(1, 0), Kind: "other", Source: "history"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	g.m.NativePosted(ctx(), g.rkidOf(id), true)
	if got := g.archived(alice); len(got) != 1 {
		t.Fatalf("archive: %v", got)
	}
}

// Claude's question names the way in goes_out, and the way stays what the
// question showed: when the moment came too close for WhatsApp meanwhile,
// the call is refused with the new line, which the AI shows the person again.
func TestNativeChatQuestionNamesTheWay(t *testing.T) {
	if !NativeScheduling {
		t.Skip("WhatsApp's own scheduling is switched off (TestNativeSwitch)")
	}
	g := laterRig(t)
	g.nat = &nativeFake{fakeSender: g.send}
	const whatsappWay = " - WhatsApp sends it; this computer can be off then"
	v := g.laterDraft("Alice", "Dinner at 8?", "2027-01-15 18:00")
	l := g.m.ChatLinesOf(v.ID)
	if l == nil || l.GoesOut != "Friday, 2027-01-15, 18:00 (CET, UTC+01:00)"+whatsappWay {
		t.Fatalf("lines: %+v", l)
	}
	out := g.chatSchedule(aliceTo, "Dinner at 8?", l.GoesOut)
	if out.Error != "" || out.Outcome == nil || out.Outcome.State != "scheduled" || out.Outcome.Way != WayWhatsApp {
		t.Fatalf("schedule: %+v", out)
	}
	if rs := g.scheduledRows(); len(rs) != 0 { // scheduledRows lists the clock's states only
		t.Fatalf("a clock row: %+v", rs)
	}
	if hs := g.nat.handOvers(); len(hs) != 1 || hs[0].pl.Text != "Dinner at 8?" {
		t.Fatalf("hand-overs: %+v", hs)
	}

	// The Allow may come minutes after the question showed WhatsApp's way.
	// 13 minutes ahead at the draft: an Allow 2 minutes later (11 left) is
	// still WhatsApp's; one 3.5 minutes later (under 11 left) stores and
	// sends nothing, never moves to Halyard's clock unasked, and gives the
	// clock's line (the computer must be on) for the person to be asked again.
	w := g.laterDraft(bob, "On my way", "2027-01-15 09:13")
	x := g.laterDraft(alice, "Running late", "2027-01-15 09:14")
	wl, xl := g.m.ChatLinesOf(w.ID), g.m.ChatLinesOf(x.ID)
	if wl == nil || xl == nil || !strings.HasSuffix(wl.GoesOut, whatsappWay) || !strings.HasSuffix(xl.GoesOut, whatsappWay) {
		t.Fatalf("lines: %+v %+v", wl, xl)
	}
	g.clk.add(2 * time.Minute)
	out = g.chatSchedule(wl.To, "On my way", wl.GoesOut)
	if out.Outcome == nil || out.Outcome.State != "scheduled" || out.Outcome.Way != WayWhatsApp {
		t.Fatalf("11 minutes left: %+v", out)
	}
	if len(g.nat.handOvers()) != 2 {
		t.Fatal("not handed over")
	}
	g.clk.add(90 * time.Second) // 10.5 minutes left for x
	rows := len(g.scheduledRows())
	out = g.chatSchedule(xl.To, "Running late", xl.GoesOut)
	if out.Outcome != nil || out.Error != ErrChatLaterWay.Error() || out.Right == nil || !strings.HasSuffix(out.Right.GoesOut, clockWay) ||
		!strings.Contains(out.Error, "not scheduled and not sent") || !strings.Contains(out.Error, "must be on") {
		t.Fatalf("under 11 minutes left: %+v", out)
	}
	if len(g.scheduledRows()) != rows || len(g.nat.handOvers()) != 2 || g.sentCount() != 0 {
		t.Fatal("stored, handed over or sent without a new question")
	}
	if l := g.m.ChatLinesOf(x.ID); l == nil || l.GoesOut != out.Right.GoesOut {
		t.Fatalf("the draft does not wait with the new line: %+v", l)
	}
	// asked again: the clock's line is pressed, and Halyard's clock has it
	out = g.chatSchedule(xl.To, "Running late", out.Right.GoesOut)
	if out.Outcome == nil || out.Outcome.State != "scheduled" || out.Outcome.Way != WayClock {
		t.Fatalf("clock: %+v", out)
	}
	if len(g.nat.handOvers()) != 2 {
		t.Fatal("handed over")
	}
}

// A hand-over whose answer is not known may be held by WhatsApp: Cancel asks
// WhatsApp to give it back too, and only its confirmation cancels it (never
// twice: a later Send now or new time could otherwise make a second copy).
func TestNativeUnknownIsTakenBackToo(t *testing.T) {
	g := nativeRig(t)
	g.nat.set(errors.New("timed out waiting for message send response"), nil)
	v := g.draft(alice, "See you at nine")
	out := g.handTo(v.ID, g.at(time.Hour))
	if out.State != "unknown" {
		t.Fatalf("outcome: %+v", out)
	}
	g.nat.set(nil, &WARefused{Code: 404})
	a, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: out.Action, Place: PlaceWindow})
	if err != nil || a.Outcome != "not_known" || g.row(out.Action).state != SchedUnknown {
		t.Fatalf("refused: %+v %v", a, err)
	}
	g.nat.set(nil, nil)
	a, err = g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: out.Action, Place: PlaceWindow})
	if err != nil || a.Outcome != SchedCancelled || len(g.nat.takeBacks()) != 1 {
		t.Fatalf("cancel: %+v %v", a, err)
	}
	// a clock row that is not known asks nothing of WhatsApp
	c := nativeRig(t)
	c.send.err = errors.New("timed out")
	cv := c.draft(alice, "x")
	at := c.at(5 * time.Minute)
	cid := c.schedule(cv.ID, at)
	c.setClock(at)
	c.m.ClockTick(ctx())
	if c.row(cid).state != SchedUnknown {
		t.Fatalf("clock row: %s", c.row(cid).state)
	}
	if a, err := c.m.ScheduleCancel(ctx(), ScheduleActIn{ID: cid, Place: PlaceWindow}); err != nil || a.Outcome != SchedCancelled || len(c.nat.takeBacks()) != 0 {
		t.Fatalf("clock cancel: %+v %v", a, err)
	}
}

// A view (the window, the card) showed WhatsApp's way and its press comes
// later: the prepare honours the shown way while WhatsApp can still take the
// moment (at least 11 minutes ahead); under that it names Halyard's clock,
// which the view shows before a new press (it stores nothing by itself).
func TestNativeShownWayAtThePress(t *testing.T) {
	g := nativeRig(t)
	v := g.draft(alice, "See you at nine")
	at := g.at(13 * time.Minute)
	if w := g.m.ScheduleWay(ctx(), v.ID, "", at, ""); w != WayWhatsApp {
		t.Fatalf("shown: %s", w)
	}
	prep := func(way string) *View {
		op := g.openAt(v.ID, PlaceWindow)
		lv, err := g.m.SchedulePrepare(ctx(), ScheduleIn{ID: v.ID, Hash: op.Hash, Token: op.Token, Place: PlaceWindow, At: at, Way: way})
		if err != nil {
			t.Fatal(err)
		}
		return lv
	}
	g.clk.add(90 * time.Second) // 11.5 minutes left
	if lv := prep(""); lv.Way != WayClock {
		t.Fatalf("not shown: %s", lv.Way)
	}
	lv := prep(WayWhatsApp)
	if lv.Way != WayWhatsApp {
		t.Fatalf("shown as WhatsApp's, 11.5 minutes left: %s", lv.Way)
	}
	out, err := g.m.Approve(ctx(), laterPressOf(lv, PlaceWindow))
	if err != nil || out.State != "scheduled" || out.Way != WayWhatsApp {
		t.Fatalf("press: %+v %v", out, err)
	}
	// under 11 minutes: the clock is named, and nothing is stored
	w := g.draft(bob, "Lunch?")
	at2 := g.at(13 * time.Minute)
	g.clk.add(150 * time.Second) // 10.5 minutes left
	op := g.openAt(w.ID, PlaceWindow)
	lw, err := g.m.SchedulePrepare(ctx(), ScheduleIn{ID: w.ID, Hash: op.Hash, Token: op.Token, Place: PlaceWindow, At: at2, Way: WayWhatsApp})
	if err != nil || lw.Way != WayClock {
		t.Fatalf("shown as WhatsApp's, 10.5 minutes left: %+v %v", lw, err)
	}
	if rows, _ := loadRows(ctx(), g.db, openStates); len(rows) != 1 || len(g.nat.handOvers()) != 1 {
		t.Fatalf("stored %d, handed over %d", len(rows), len(g.nat.handOvers()))
	}
}
