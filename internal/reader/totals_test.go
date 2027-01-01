package reader

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"halyard/internal/archive"
	"halyard/internal/tools"
	"halyard/test/seed"
)

// recount is what the window's methods counted before the running totals:
// the whole messages table, every time.
func recount(t *testing.T, db *archive.DB) (n, chats int, oldest int64, per map[string][2]int64) {
	t.Helper()
	if err := db.Read.QueryRow(`SELECT COUNT(*), COUNT(DISTINCT chat_jid), COALESCE(MIN(ts), 0) FROM messages`).Scan(&n, &chats, &oldest); err != nil {
		t.Fatal(err)
	}
	per = map[string][2]int64{}
	rows, err := db.Read.Query(`SELECT chat_jid, COUNT(*), MAX(ts) FROM messages GROUP BY chat_jid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var j string
		var c, last int64
		if err := rows.Scan(&j, &c, &last); err != nil {
			t.Fatal(err)
		}
		per[j] = [2]int64{c, last}
	}
	return n, chats, oldest, per
}

// The running totals equal a full recount after every kind of write: new
// chats, more messages in a chat known under two ids (phone number and
// LID), a message older than all others, and a duplicate that is not stored.
func TestRunningTotalsEqualARecount(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	ctx := context.Background()
	check := func(step string) {
		t.Helper()
		n, chats, oldest, per := recount(t, g.db)
		var st AppStats
		if r := g.call(t, tools.AppStats, tools.AppIn{}); r.IsError || json.Unmarshal([]byte(r.Text), &st) != nil {
			t.Fatalf("%s: app.stats %s", step, r.Text)
		}
		if st.Messages != n || st.Chats != chats || st.Since == nil || *st.Since != oldest*1000 {
			t.Fatalf("%s: app.stats %d messages in %d chats since %v; recount %d in %d since %d", step, st.Messages, st.Chats, st.Since, n, chats, oldest*1000)
		}
		var h AppHistory
		if r := g.call(t, tools.AppHistory, tools.AppIn{}); r.IsError || json.Unmarshal([]byte(r.Text), &h) != nil {
			t.Fatalf("%s: app.history %s", step, r.Text)
		}
		if h.Messages != n || h.Chats != chats || h.OldestAt == nil || *h.OldestAt != oldest*1000 {
			t.Fatalf("%s: app.history %+v; recount %d in %d", step, h, n, chats)
		}
		tot, err := g.r.totals(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(tot.byChat) != len(per) {
			t.Fatalf("%s: %d chat ids counted, %d stored", step, len(tot.byChat), len(per))
		}
		for j, want := range per {
			if c := tot.byChat[j]; int64(c.n) != want[0] || c.newest != want[1] {
				t.Fatalf("%s: %s counted %d, newest %d; stored %d, newest %d", step, j, c.n, c.newest, want[0], want[1])
			}
		}
		// app.chats sums a chat's ids as a recount over all of them would
		var list []AppChat
		if r := g.call(t, tools.AppChats, tools.AppIn{}); r.IsError || json.Unmarshal([]byte(r.Text), &list) != nil {
			t.Fatalf("%s: app.chats %s", step, r.Text)
		}
		w, err := loadWorld(ctx, g.db.Read, g.cfg, g.rules, g.r.now())
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range list {
			c := w.byJID[a.JID]
			var n int
			var last sql.NullInt64
			_ = g.db.Read.QueryRow(`SELECT COUNT(*), MAX(ts) FROM messages WHERE chat_jid IN (`+archive.Placeholders(len(c.JIDs))+`)`, archive.StrArgs(c.JIDs)...).Scan(&n, &last)
			if a.Messages != n || a.LastAt == nil || *a.LastAt != last.Int64*1000 {
				t.Fatalf("%s: app.chats %s: %d messages, last %v; recount %d, last %d", step, a.JID, a.Messages, a.LastAt, n, last.Int64*1000)
			}
		}
	}
	check("first count")

	write := func(msgs ...*archive.Message) {
		t.Helper()
		tx, err := g.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range msgs {
			if _, _, err := archive.InsertMessage(ctx, tx, m); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	msg := func(chat, id string, ts time.Time) *archive.Message {
		return &archive.Message{ChatJID: chat, MsgID: id, SenderJID: chat, TS: ts, Kind: "text", Body: "made up " + id, Source: "live"}
	}
	write(msg(seed.Alice, "T1", seed.Base.Add(100*time.Hour)), msg("15550177@s.whatsapp.net", "T2", seed.Base.Add(101*time.Hour)))
	check("a new message and a new chat")

	// a person also stored under a private id (LID): a message there adds to the same chat
	if _, err := g.db.Exec(`INSERT OR IGNORE INTO jid_links (lid, pn) VALUES ('10000000000178@lid', '15550178@s.whatsapp.net')`); err != nil {
		t.Fatal(err)
	}
	write(msg("15550178@s.whatsapp.net", "T3", seed.Base.Add(102*time.Hour)), msg("10000000000178@lid", "T4", seed.Base.Add(103*time.Hour)))
	check("a chat under two ids")

	write(msg(seed.Alice, "T5", seed.Base.Add(-1000*time.Hour)))
	check("a message older than all others")

	write(msg(seed.Alice, "T1", seed.Base.Add(100*time.Hour)))
	check("a duplicate that is not stored")

	for i := 0; i < 50; i++ {
		write(msg(fmt.Sprintf("1555016%d@s.whatsapp.net", i%10), fmt.Sprintf("U%d", i), seed.Base.Add(time.Duration(200+i)*time.Hour)))
	}
	check("many small writes")
}

// Totals counted on one store start over when the reader meets a store with
// fewer rows (it was replaced): never a total from the old store.
func TestRunningTotalsStartOverOnAnotherStore(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	h := newRig(t, allowAliceGroupA)
	ctx := context.Background()
	for i := 0; i < 30; i++ {
		tx, _ := g.db.BeginTx(ctx, nil)
		_, _, _ = archive.InsertMessage(ctx, tx, &archive.Message{ChatJID: seed.Alice, MsgID: fmt.Sprintf("X%d", i), SenderJID: seed.Alice,
			TS: seed.Base, Kind: "text", Body: "x", Source: "live"})
		_ = tx.Commit()
	}
	if _, err := g.r.totals(ctx); err != nil {
		t.Fatal(err)
	}
	g.r.DB = h.db // the same reader on the other (smaller) store
	tot, err := g.r.totals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n, chats, _, _ := recount(t, h.db)
	if tot.n != n || len(tot.byChat) != chats {
		t.Fatalf("after the store changed: %d messages in %d chats; that store holds %d in %d", tot.n, len(tot.byChat), n, chats)
	}
}

// The catch-up queries read only the new rows, by row id, never a whole
// index: on a large archive a full index walk on every answer was what kept
// the window's answers at 150 ms while a history load wrote.
func TestTotalsSinceUsesRowID(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	for name, q := range map[string]string{"totals": sinceQuery, "senders": sendersQuery} {
		rows, err := g.db.Read.Query(`EXPLAIN QUERY PLAN `+q, 1)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		got := fmt.Sprint(plan)
		if !strings.Contains(got, "INTEGER PRIMARY KEY (rowid>?)") || strings.Contains(got, "INDEX messages_") {
			t.Fatalf("%s: the catch-up query does not read by row id: %s", name, got)
		}
	}
}
