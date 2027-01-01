package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"halyard/internal/approval"
	"halyard/internal/archive"
)

// The daemon hands out the client for sending only while it is connected,
// and the client refuses anything but a verifier-made approval.
func TestSenderOnlyWhileConnected(t *testing.T) {
	e := newEnv(t, "")
	if e.d.Sender() != nil {
		t.Fatal("a sender without a running client")
	}
	e.d.mu.Lock()
	e.d.run = e.r
	e.d.mu.Unlock()
	s := e.d.Sender()
	if s == nil {
		t.Fatal("no sender while connected")
	}
	if e.d.Account() != ownPN.String() {
		t.Fatalf("account %q", e.d.Account())
	}
	if _, err := s.SendApproved(context.Background(), &approval.Approved{}); !errors.Is(err, approval.ErrNotSent) {
		t.Fatalf("hand-made approval: %v", err)
	}
	if _, err := s.SendApproved(context.Background(), nil); !errors.Is(err, approval.ErrNotSent) {
		t.Fatalf("nil approval: %v", err)
	}
	if err := e.d.Disconnect(context.Background(), &approval.Approved{}); err == nil || e.cli.LoggedOut {
		t.Fatal("disconnect without an approval")
	}
	if len(e.cli.Sent) != 0 {
		t.Fatal("sent")
	}
	e.cli.Connected = false
	if e.d.Sender() != nil {
		t.Fatal("a sender while offline")
	}
}

// Review 094: AccountRead tells "no linked account" ("" and no error) from
// "the stored account could not be read" (an error), where Account says ""
// for both; Send later's clock, wired to it as internal/wire does, waits on
// a read error and marks scheduled messages missed only when no account is
// linked.
func TestAccountReadTellsNoneFromUnreadable(t *testing.T) {
	e := newEnv(t, "")
	ctx := context.Background()
	// not running, never paired
	if a, err := e.d.AccountRead(); a != "" || err != nil {
		t.Fatalf("never paired: %q %v", a, err)
	}
	// the account stored at pairing, read while no client runs
	if err := archive.SetMeta(ctx, e.d.DB, "paired_as", ownPN.String()); err != nil {
		t.Fatal(err)
	}
	if a, err := e.d.AccountRead(); a != ownPN.String() || err != nil {
		t.Fatalf("paired: %q %v", a, err)
	}
	// the stored account cannot be read
	unreadable := func(on bool) {
		t.Helper()
		q := `ALTER TABLE meta RENAME TO meta_gone`
		if !on {
			q = `ALTER TABLE meta_gone RENAME TO meta`
		}
		if _, err := e.d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	unreadable(true)
	if a, err := e.d.AccountRead(); a != "" || err == nil {
		t.Fatalf("unreadable: %q %v", a, err)
	}
	if a := e.d.Account(); a != "" {
		t.Fatalf("Account while unreadable: %q", a)
	}
	unreadable(false)

	// the clock on the daemon's account, as internal/wire wires it
	now := time.Unix(1_800_000_000, 0)
	m := approval.New(approval.Options{DB: e.d.DB, Now: func() time.Time { return now },
		Account: e.d.Account, AccountRead: e.d.AccountRead,
		Resolve: func(context.Context, string) (approval.Recipient, error) {
			return approval.Recipient{JID: alice.String(), Name: "Alice Example", NameSource: "address book", ChatType: "person", WrittenBefore: true}, nil
		},
		OnList: func(context.Context, string) (bool, error) { return false, nil },
	})
	dv, err := m.CreateDraft(ctx, approval.DraftIn{To: alice.String(), Text: "made-up later"})
	if err != nil {
		t.Fatal(err)
	}
	ov, err := m.Open(ctx, dv.ID, approval.PlaceWindow)
	if err != nil {
		t.Fatal(err)
	}
	at := now.Add(10 * time.Minute).Unix()
	lv, err := m.SchedulePrepare(ctx, approval.ScheduleIn{ID: dv.ID, Hash: ov.Hash, Token: ov.Token, Place: approval.PlaceWindow, At: at})
	if err != nil {
		t.Fatal(err)
	}
	out, err := m.Approve(ctx, approval.Press{ID: lv.ID, Hash: lv.Hash, Token: lv.Token, Place: approval.PlaceWindow, At: lv.SendAt})
	if err != nil || out.State != "scheduled" {
		t.Fatal(out, err)
	}
	state := func() string {
		t.Helper()
		ls, err := m.ScheduleList(ctx)
		if err != nil || len(ls) != 1 || ls[0].ID != out.Action {
			t.Fatalf("list: %+v %v", ls, err)
		}
		return ls[0].State + " " + ls[0].Reason
	}
	now = time.Unix(at, 0) // its moment
	unreadable(true)
	m.ClockTick(ctx)
	m.ClockTick(ctx)
	unreadable(false)
	if s := state(); s != approval.SchedScheduled+" " {
		t.Fatalf("after read errors: %q", s)
	}
	// no linked account: the clock marks it missed, unlinked
	if _, err := e.d.DB.Exec(`DELETE FROM meta WHERE key = 'paired_as'`); err != nil {
		t.Fatal(err)
	}
	if a, err := e.d.AccountRead(); a != "" || err != nil {
		t.Fatalf("unpaired: %q %v", a, err)
	}
	m.ClockTick(ctx)
	if s := state(); s != approval.SchedMissed+" "+approval.SchedUnlinked {
		t.Fatalf("unlinked: %q", s)
	}
}
