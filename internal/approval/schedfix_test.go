package approval

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"
)

// Findings of the separate security review of Send later (job 092), each
// with the probe that showed it.

// m1: someone with the store key rewrites a stored message and appends an
// audit row with its new hash. The press recorded one row for the id; a
// second one stops the message.
func TestScheduleForgedHashIsStopped(t *testing.T) {
	g := newRig(t)
	v := g.draft(alice, "original text")
	at := g.at(10 * time.Minute)
	id := g.schedule(v.ID, at)
	p, err := rowPending(g.row(id))
	if err != nil {
		t.Fatal(err)
	}
	p.act.Fields[2] = "forged text"
	h, _ := p.act.HashHex()
	fields, _ := json.Marshal(p.act.Fields)
	if _, err := g.db.ExecContext(ctx(), `UPDATE scheduled SET fields = ?, hash = ? WHERE id = ?`, string(fields), h, id); err != nil {
		t.Fatal(err)
	}
	d, _ := json.Marshal(map[string]any{"action": id, "hash": h})
	if _, err := g.db.ExecContext(ctx(), `INSERT INTO audit (at, kind, detail) VALUES (?, ?, ?)`, at, AuditScheduleChanged, string(d)); err != nil {
		t.Fatal(err)
	}
	g.setClock(at)
	g.m.ClockTick(ctx())
	if sent := g.sentTexts(); slices.Contains(sent, "forged text") || len(sent) != 0 {
		t.Fatalf("sent: %q", sent)
	}
	if r := g.row(id); r.state != SchedStopped || r.reason != SchedAltered {
		t.Fatalf("row: %s %s", r.state, r.reason)
	}
}

// m2: the audit table cannot be read at the moment (the readers fail): the
// message is tried again at the next tick, never stopped as "altered", and
// goes out once the table can be read again.
func TestScheduleAuditReadErrorIsRetried(t *testing.T) {
	g := newRig(t)
	at := g.at(10 * time.Minute)
	id := g.schedule(g.draft(alice, "read error").ID, at)
	g.setClock(at)
	readers := g.db.Read
	broken, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	broken.Close()
	g.db.Read = broken // every read through the readers fails now
	g.m.ClockTick(ctx())
	g.db.Read = readers
	if r := g.row(id); r.state != SchedScheduled || r.reason != "" {
		t.Fatalf("after a read error: %s %s", r.state, r.reason)
	}
	g.m.ClockTick(ctx())
	if r := g.row(id); r.state != SchedSent || g.sentCount() != 1 {
		t.Fatalf("next tick: %s, sent %d", r.state, g.sentCount())
	}
}

// m3: a scheduled send WhatsApp did not answer in time is not known, with
// its own reason; only a restart during the send is "crash".
func TestScheduleNoAnswerHasItsOwnReason(t *testing.T) {
	g := newRig(t)
	at := g.at(10 * time.Minute)
	id := g.schedule(g.draft(alice, "no answer").ID, at)
	g.send.err = errors.New("context deadline exceeded")
	g.setClock(at)
	g.m.ClockTick(ctx())
	if r := g.row(id); r.state != SchedUnknown || r.reason != SchedNoAnswer {
		t.Fatalf("row: %s %q", r.state, r.reason)
	}
	g.send.err = nil
	g.m.ClockTick(ctx())
	if n := g.send.calls.Load(); n != 1 {
		t.Fatalf("sent again by itself: %d calls", n)
	}
}

// m4: the stored account cannot be read for one tick (Account then says ""):
// no scheduled message is taken for unlinked; the next tick sends it.
func TestScheduleAccountReadErrorWaits(t *testing.T) {
	g := newRig(t)
	at := g.at(10 * time.Minute)
	id := g.schedule(g.draft(alice, "account read").ID, at)
	g.setClock(at)
	account, accountRead := g.m.o.Account, g.m.o.AccountRead
	g.m.o.Account = func() string { return "" }
	g.m.o.AccountRead = func() (string, error) { return "", errors.New("database is locked") }
	g.m.ClockTick(ctx())
	g.m.o.Account, g.m.o.AccountRead = account, accountRead
	if r := g.row(id); r.state != SchedScheduled {
		t.Fatalf("after a read error: %s %s", r.state, r.reason)
	}
	g.m.ClockTick(ctx())
	if r := g.row(id); r.state != SchedSent || g.sentCount() != 1 {
		t.Fatalf("next tick: %s, sent %d", r.state, g.sentCount())
	}
	// no account at all is still an unlink
	id2 := g.schedule(g.draft(alice, "unlinked").ID, g.at(10*time.Minute))
	g.m.o.AccountRead = func() (string, error) { return "", nil }
	g.m.ClockTick(ctx())
	if r := g.row(id2); r.state != SchedMissed || r.reason != SchedUnlinked {
		t.Fatalf("unlinked: %s %s", r.state, r.reason)
	}
}

// m9: the draft Send now made again is the person's: the AI cannot replace
// it (its id is listed by wa_draft_status), and it waits on unchanged.
func TestSendNowDraftIsNotReplacedByTheAI(t *testing.T) {
	g := newRig(t)
	id := g.schedule(g.draft(alice, "the person's message").ID, g.at(time.Hour))
	g.conn = false
	dv := g.restore(id)
	if _, err := g.m.Approve(ctx(), windowPress(dv)); err != nil {
		t.Fatal(err)
	}
	dv = g.restore(id) // its press failed before; made again, it waits
	if _, err := g.m.CreateDraft(ctx(), DraftIn{To: alice, Text: "the AI's text", Replaces: dv.ID}); !errors.Is(err, ErrChangedByPerson) {
		t.Fatalf("the AI replaced it: %v", err)
	}
	g.conn = true
	if out, err := g.m.Approve(ctx(), windowPress(dv)); err != nil || out.State != "sent" {
		t.Fatal(out, err)
	}
	if s := g.sentTexts(); len(s) != 1 || s[0] != "the person's message" {
		t.Fatalf("sent: %q", s)
	}
}
