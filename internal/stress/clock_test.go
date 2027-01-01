package stress

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/tools"
)

type wallClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *wallClock) now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *wallClock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

func clockManager(s *store, clk *wallClock, snd approval.Sender) *approval.Manager {
	return clockManagerReal(s, clk, nil, snd)
}

// clockManagerReal also replaces the real clock that measures waiting time
// (nil: the real one).
func clockManagerReal(s *store, clk *wallClock, realNow func() time.Time, snd approval.Sender) *approval.Manager {
	r := s.reader()
	return approval.New(approval.Options{DB: s.db, Now: clk.now, Real: realNow, Policy: s.ps,
		Sender: func() approval.Sender { return snd }, Account: func() string { return ownPN.String() },
		Resolve: func(ctx context.Context, to string) (approval.Recipient, error) {
			rc, err := r.ResolveRecipient(ctx, to)
			return approval.Recipient{JID: rc.JID, ChatType: rc.ChatType}, err
		}})
}

// The computer's clock jumps forward past the expiry: the draft can no
// longer be approved.
func TestApprovalClockJumpsForward(t *testing.T) {
	par(t)
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{"+15550101"}, nil)
	clk := &wallClock{t: time.Now()}
	snd := &recSender{}
	m := clockManager(s, clk, snd)
	v, err := m.CreateDraft(context.Background(), approval.DraftIn{To: "+15550101", Text: "x"})
	if err != nil {
		t.Fatal(err)
	}
	clk.set(clk.now().Add(approval.DraftLifetime + time.Hour))
	if out, err := m.Approve(context.Background(), press(m, v.ID)); err == nil {
		t.Fatalf("approved after the clock jumped past the expiry: %+v", out)
	}
	if snd.count() != 0 {
		t.Fatal("sent")
	}
}

// Fixed bug 11: the expiry (3 minutes then, 24 hours now) was compared with the wall clock only
// (approval.NewAction truncates the time, which drops Go's monotonic
// reading). If the clock was set back, a pending draft stayed approvable for
// longer than 3 minutes of real time. The manager now also measures the
// wait on the real (monotonic) clock, which the test replaces.
func TestApprovalClockSetBack(t *testing.T) {
	par(t)
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{"+15550101"}, nil)
	start := time.Now()
	clk := &wallClock{t: start}
	rclk := &wallClock{t: start}
	snd := &recSender{}
	m := clockManagerReal(s, clk, rclk.now, snd)
	v, err := m.CreateDraft(context.Background(), approval.DraftIn{To: "+15550101", Text: "x"})
	if err != nil {
		t.Fatal(err)
	}
	// a day and an hour of real time pass, during which the clock was set back
	rclk.set(start.Add(approval.DraftLifetime + time.Hour))
	clk.set(start)
	if _, err := m.Approve(context.Background(), press(m, v.ID)); err == nil {
		t.Fatal("a draft created a day and an hour of real time ago was approved after the clock was set back")
	}
	if snd.count() != 0 {
		t.Fatal("sent")
	}
	// within 3 real minutes the same setting-back changes nothing
	start = time.Now()
	clk.set(start)
	rclk.set(start)
	v, err = m.CreateDraft(context.Background(), approval.DraftIn{To: "+15550101", Text: "y"})
	if err != nil {
		t.Fatal(err)
	}
	rclk.set(start.Add(2 * time.Minute))
	clk.set(start.Add(-time.Hour))
	if out, err := m.Approve(context.Background(), press(m, v.ID)); err != nil || out.State != "sent" {
		t.Fatalf("a draft 2 real minutes old was refused: %+v %v", out, err)
	}
}

// Message times far in the future, at the epoch, missing and before 1970:
// stored, shown, and none of them breaks paging, overview or the phone
// warning.
func TestOddMessageTimes(t *testing.T) {
	par(t)
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{"+15550101"}, nil)
	d := s.startDaemon()
	r := s.reader()
	times := map[string]time.Time{
		"FUTURE": time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC),
		"EPOCH":  time.Unix(1, 0),
		"ZERO":   {},
		"OLD":    time.Date(1965, 3, 1, 0, 0, 0, 0, time.UTC),
		"NOW":    time.Now(),
	}
	for id, ts := range times {
		if !d.cli.Emit(textMsg(alice, alice, id, ts, "time "+strings.ToLower(id))) {
			t.Fatalf("%s not acked", id)
		}
	}
	var zero int64
	_ = s.db.QueryRow(`SELECT ts FROM messages WHERE msg_id = 'ZERO'`).Scan(&zero)
	if time.Since(time.Unix(zero, 0)) > time.Minute {
		t.Fatalf("a message without a time was stored at %v, not now", time.Unix(zero, 0))
	}
	resp := call(t, r, tools.Read, tools.ReadIn{Chat: alice.String(), FromStart: true, Full: true})
	for id := range times {
		if !strings.Contains(resp.Text, "time "+strings.ToLower(id)) {
			t.Fatalf("%s missing from a full read: %s", id, resp.Text)
		}
	}
	if i := strings.Index(resp.Text, "time old"); i < 0 || i > strings.Index(resp.Text, "time epoch") {
		t.Fatalf("1965 not before 1970: %s", resp.Text)
	}
	for _, c := range []struct {
		m  string
		in any
	}{
		{tools.Overview, tools.OverviewIn{}}, {tools.Overview, tools.OverviewIn{Since: "1960-01-01"}},
		{tools.Read, tools.ReadIn{Chat: alice.String(), Since: "2099-01-01"}}, {tools.Read, tools.ReadIn{Chat: alice.String(), Until: "1966-01-01"}},
		{tools.Read, tools.ReadIn{Chat: alice.String(), NewOnly: true}}, {tools.Search, tools.SearchIn{Query: "time", Since: "1900-01-01", Until: "2200-01-01"}},
		{tools.Status, tools.StatusIn{}}, {tools.ListChats, tools.ListIn{}},
	} {
		resp := call(t, r, c.m, c.in)
		if resp.IsError {
			t.Fatalf("%s %+v: %s", c.m, c.in, resp.Text)
		}
	}
	if resp := call(t, r, tools.Read, tools.ReadIn{Chat: alice.String(), Since: "2099-01-01"}); !strings.Contains(resp.Text, "time future") || strings.Contains(resp.Text, "time now") {
		t.Fatalf("since 2099: %s", resp.Text)
	}
	if resp := call(t, r, tools.Read, tools.ReadIn{Chat: alice.String(), Until: "1966-01-01"}); !strings.Contains(resp.Text, "time old") || strings.Contains(resp.Text, "time epoch") {
		t.Fatalf("until 1966: %s", resp.Text)
	}
	if v := archive.GetMeta(context.Background(), s.db, "last_phone_activity"); strings.HasPrefix(v, "2100") {
		t.Fatalf("a future message time counted as phone activity: %s", v)
	}
}

// The same instant falls on different days in different zones: "until" a
// date and the day headers follow the configured zone, also on a day that
// starts with a daylight-saving gap.
func TestTimeZones(t *testing.T) {
	par(t)
	at := time.Date(2026, 12, 1, 23, 30, 0, 0, time.UTC)
	for _, c := range []struct {
		zone, until string
		included    bool
		day         string
	}{
		{"Asia/Tokyo", "2026-12-01", false, "2026-12-02"},
		{"Pacific/Kiritimati", "2026-12-01", false, "2026-12-02"},
		{"Pacific/Pago_Pago", "2026-12-01", true, "2026-12-01"},
		{"UTC", "2026-12-01", true, "2026-12-01"},
		{"America/Santiago", "2026-12-01", true, "2026-12-01"},
	} {
		s := newStore(t, `{"timezone": "`+c.zone+`"}`)
		s.setPolicy("allowlist", []string{"+15550101"}, nil)
		s.bulk([]*archive.Message{{ChatJID: alice.String(), MsgID: "Z1", SenderJID: alice.String(), TS: at, Kind: "text", Body: "zone message", Source: "live"}})
		r := s.reader()
		resp := call(t, r, tools.Read, tools.ReadIn{Chat: alice.String(), Until: c.until})
		if got := strings.Contains(resp.Text, "zone message"); got != c.included {
			t.Errorf("%s until %s: included=%v, want %v: %s", c.zone, c.until, got, c.included, resp.Text)
		}
		resp = call(t, r, tools.Read, tools.ReadIn{Chat: alice.String()})
		if !strings.Contains(resp.Text, "\u2014 "+c.day) {
			t.Errorf("%s: day header is not %s: %s", c.zone, c.day, resp.Text)
		}
	}
}

// Fixed bug 12: on a day whose midnight does not exist (Chile moves the
// clock from 00:00 to 01:00 on 2026-09-06) "since"/"until" that date started
// one hour early: Go resolves the missing 00:00 to an instant of the day
// before, so 23:30 of the day before fell on the gap day. The day now
// starts at the change itself.
func TestDSTGapDayFilter(t *testing.T) {
	par(t)
	s := newStore(t, `{"timezone": "America/Santiago"}`)
	s.setPolicy("allowlist", []string{"+15550101"}, nil)
	s.bulk([]*archive.Message{
		{ChatJID: alice.String(), MsgID: "D1", SenderJID: alice.String(), TS: time.Date(2026, 9, 6, 4, 30, 0, 0, time.UTC), Kind: "text", Body: "early on the gap day", Source: "live"},
		{ChatJID: alice.String(), MsgID: "D2", SenderJID: alice.String(), TS: time.Date(2026, 9, 6, 3, 30, 0, 0, time.UTC), Kind: "text", Body: "late the day before", Source: "live"},
	})
	r := s.reader()
	resp := call(t, r, tools.Read, tools.ReadIn{Chat: alice.String(), Since: "2026-09-06", Until: "2026-09-06"})
	if resp.IsError || !strings.Contains(resp.Text, "early on the gap day") || strings.Contains(resp.Text, "late the day before") {
		t.Fatalf("DST gap day: %s", resp.Text)
	}
	// the day before ends where the gap day starts; the same in DD.MM.YYYY
	for _, until := range []string{"2026-09-05", "05.09.2026"} {
		resp = call(t, r, tools.Read, tools.ReadIn{Chat: alice.String(), Until: until})
		if resp.IsError || strings.Contains(resp.Text, "early on the gap day") || !strings.Contains(resp.Text, "late the day before") {
			t.Fatalf("until %s, the day before the gap: %s", until, resp.Text)
		}
	}
	resp = call(t, r, tools.Search, tools.SearchIn{Query: "day", Since: "06.09.2026"})
	if resp.IsError || !strings.Contains(resp.Text, "1 results") || !strings.Contains(resp.Text, "early on the gap day") {
		t.Fatalf("search since the gap day: %s", resp.Text)
	}
}

// An unknown time zone in config.json fails closed: nothing is readable,
// and the archiver keeps storing.
func TestBadTimeZoneFailsClosed(t *testing.T) {
	par(t)
	s := newStore(t, `{"timezone": "Mars/Olympus_Mons"}`)
	s.setPolicy("allowlist", []string{"+15550101"}, nil)
	d := s.startDaemon()
	if !d.cli.Emit(textMsg(alice, alice, "M1", t0, "stored anyway")) {
		t.Fatal("a broken config stopped archiving")
	}
	if resp := call(t, s.reader(), tools.Read, tools.ReadIn{Chat: alice.String()}); !resp.IsError || strings.Contains(resp.Text, "stored anyway") {
		t.Fatalf("read with a broken config: %s", resp.Text)
	}
}
