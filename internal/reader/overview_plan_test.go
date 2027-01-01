package reader

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"halyard/internal/archive"
	"halyard/internal/tools"
	"halyard/test/seed"
)

// plan is SQLite's query plan of q, one step per entry.
func plan(t *testing.T, g *rig, q string, args ...any) []string {
	t.Helper()
	rows, err := g.db.Read.Query(`EXPLAIN QUERY PLAN `+q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		out = append(out, detail)
	}
	return out
}

// The overview's queries, in both of their ways (reader.go, ridScanMax). The
// deny list is on, so the chat condition has every part it can have.
//
//   - Few rows after the mark (busy readable chats): by row id. Left to
//     choose, SQLite walked every message of every readable chat through the
//     (chat_jid, ts) index and sorted them: 0.8 s on every answer with
//     146,000 readable messages (internal/stress TestChatSpeed).
//   - Many rows after the mark (quiet readable chats among busy hidden
//     ones): through the (chat_jid, ts) index, never a walk over the rows
//     by row id, which read every hidden message newer than the mark: 2 to
//     5 s with 340,000 (review-4 M1, internal/stress TestOverviewSpeed).
func TestOverviewReadsByRowID(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	w, err := g.r.world(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cond, args := w.chatCond(w.allowedJIDs())
	few, many := int64(10), ridScanMax+10 // rows after the mark (cur 0)
	for name, c := range map[string]struct {
		q    string
		a    []any
		byID bool
	}{
		"new, few":        {`SELECT ` + msgCols + ` FROM ` + overviewFrom("m.rid > ?", 0, few) + ` WHERE m.rid > ? AND m.rid <= ? AND ` + cond + ` ORDER BY m.rid`, append([]any{0, few}, args...), true},
		"skipped, few":    {`SELECT COUNT(*) FROM ` + afterMarkFrom(0, few) + ` WHERE m.rid > ? AND m.rid <= ? AND m.ts < ? AND ` + cond, append([]any{0, few, 1}, args...), true},
		"upto, last rows": {uptoQuery + cond + ` ORDER BY m.rid DESC LIMIT 1`, append([]any{0, few}, args...), true},
		"new, many":       {`SELECT ` + msgCols + ` FROM ` + overviewFrom("m.rid > ?", 0, many) + ` WHERE m.rid > ? AND m.rid <= ? AND ` + cond + ` ORDER BY m.rid`, append([]any{0, many}, args...), false},
		"skipped, many":   {`SELECT COUNT(*) FROM ` + afterMarkFrom(0, many) + ` WHERE m.rid > ? AND m.rid <= ? AND m.ts < ? AND ` + cond, append([]any{0, many, 1}, args...), false},
	} {
		p := plan(t, g, c.q, c.a...)
		got := fmt.Sprint(p)
		if c.byID {
			if !strings.Contains(p[0], "SEARCH m USING INTEGER PRIMARY KEY") || strings.Contains(got, "messages_chat_ts") || strings.Contains(got, "TEMP B-TREE") {
				t.Fatalf("%s: the overview does not read by row id: %s", name, got)
			}
			continue
		}
		if !strings.HasPrefix(p[0], "SEARCH m USING INDEX messages_chat_ts (chat_jid=?") || strings.Contains(got, "INTEGER PRIMARY KEY") {
			t.Fatalf("%s: the overview does not read through the readable chats' index: %s", name, got)
		}
	}
	// a chat's newest row: from the index alone
	if p := fmt.Sprint(plan(t, g, chatTopQuery, seed.Alice, 1)); !strings.Contains(p, "SEARCH messages USING COVERING INDEX messages_chat_ts (chat_jid=?)") {
		t.Fatalf("a chat's newest row: %s", p)
	}
	// a time window keeps the indexes
	if overviewFrom("m.ts >= ?", 0, many) != "messages m" {
		t.Fatal("a time window must not lose the indexes")
	}
}

// The answer is the same whichever way the overview reads (review-4 M1): in
// every state below, wa_overview answers word for word as it does with
// every row read by row id (the way before), and its rows, its mark and its
// count of older rows equal a plain full computation over the archive.
//
// States: quiet readable chats with many newer hidden messages; new readable
// messages; the newest readable chat rows all from a denied sender (more
// than the 32 the per-chat walk checks); a placeholder whose real message
// arrived; old messages loaded after the mark (since, older-note); nothing
// readable at all.
func TestOverviewQuietAmongBusy(t *testing.T) {
	g := newRig(t, allowAliceGroupA)
	ctx := context.Background()
	n := 0
	add := func(chat, sender string, fromMe bool, ts time.Time, kind, id string) {
		t.Helper()
		tx, err := g.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		n++
		if id == "" {
			id = fmt.Sprintf("Q%05d", n)
		}
		if _, _, err := archive.InsertMessage(ctx, tx, &archive.Message{ChatJID: chat, MsgID: id, SenderJID: sender, FromMe: fromMe,
			TS: ts, Kind: kind, Body: fmt.Sprintf("line %d", n), Source: "seed"}); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	now := seed.Base.Add(72 * time.Hour)
	hidden := func(k int) {
		for i := 0; i < k; i++ {
			chat := []string{seed.GroupB, seed.Stranger, seed.Unlinked}[i%3]
			add(chat, chat, false, now.Add(-time.Duration(k-i)*time.Minute), "text", "")
		}
	}
	maxRID := func() int64 {
		var m int64
		_ = g.db.Read.QueryRow(`SELECT MAX(rid) FROM messages`).Scan(&m)
		return m
	}
	setMark := func(rid int64) {
		t.Helper()
		if err := g.r.setKV(ctx, "last_checked_rid", strconv.FormatInt(rid, 10)); err != nil {
			t.Fatal(err)
		}
	}
	// the plain computation: every row, the whole condition, no choice
	plain := func(since string, cur int64) (rids []int64, upto int64, skipped int) {
		t.Helper()
		w, err := g.r.world(ctx)
		if err != nil {
			t.Fatal(err)
		}
		cond, cargs := w.chatCond(w.allowedJIDs())
		top := maxRID()
		where, arg := "m.rid > ?", any(cur)
		if since == "" && cur == 0 {
			where, arg = "m.ts >= ?", now.Add(-24*time.Hour).Unix()
		}
		if since != "" {
			ts, err := w.parseTime(since)
			if err != nil {
				t.Fatal(err)
			}
			where, arg = "m.ts >= ?", ts.Unix()
		}
		rows, err := g.db.Read.Query(`SELECT `+msgCols+` FROM messages m WHERE `+where+` AND m.rid <= ? AND `+cond+` ORDER BY m.rid`, append([]any{arg, top}, cargs...)...)
		if err != nil {
			t.Fatal(err)
		}
		msgs, err := w.scanMsgs(rows)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range msgs {
			rids = append(rids, m.RID)
		}
		_ = g.db.Read.QueryRow(`SELECT COALESCE(MAX(m.rid),0) FROM messages m WHERE m.rid <= ? AND `+cond, append([]any{top}, cargs...)...).Scan(&upto)
		if since != "" && cur > 0 {
			_ = g.db.Read.QueryRow(`SELECT COUNT(*) FROM messages m WHERE m.rid > ? AND m.rid <= ? AND m.ts < ? AND `+cond, append([]any{cur, top, arg}, cargs...)...).Scan(&skipped)
		}
		return rids, upto, skipped
	}
	defer func(v int64) { ridScanMax = v }(ridScanMax)
	check := func(state string, cur int64) {
		t.Helper()
		setMark(cur)
		w0, err := g.r.world(ctx)
		if err != nil {
			t.Fatal(err)
		}
		readable := len(w0.allowedJIDs()) > 0
		for _, since := range []string{"", "24h", "2026-12-09"} {
			wantRIDs, wantUpto, wantSkipped := plain(since, cur)
			var before string
			for _, limit := range []int64{1 << 40, 0, 3, 50} { // 1<<40: every row by row id, the way before
				ridScanMax = limit
				resp := g.call(t, tools.Overview, tools.OverviewIn{Since: since})
				if resp.IsError {
					t.Fatalf("%s, since %q, limit %d: %s", state, since, limit, resp.Text)
				}
				// the data block's marker is new in every answer
				text := dataID.ReplaceAllString(resp.Text, `wa-data id="ID"`)
				if limit == 1<<40 {
					before = text
				} else if text != before {
					t.Fatalf("%s, since %q: limit %d answers otherwise\n--- by row id:\n%s\n--- now:\n%s", state, since, limit, before, text)
				}
				w, _ := g.r.world(ctx)
				upto, err := g.r.newestReadable(ctx, w, w.allowedJIDs(), maxRID())
				if err != nil || upto != wantUpto {
					t.Fatalf("%s, limit %d: newest readable %d %v, plain %d", state, limit, upto, err, wantUpto)
				}
				// with nothing readable the overview answers before it reads
				// and leaves its mark as it was
				if got, _ := strconv.ParseInt(g.r.kv(ctx, g.r.overviewKey(ctx)), 10, 64); readable && got != wantUpto {
					t.Fatalf("%s, since %q, limit %d: the overview's mark %d, plain %d", state, since, limit, got, wantUpto)
				}
			}
			if !readable {
				continue
			}
			// the rows and the older-note count of the plain computation are
			// what the answer says
			if len(wantRIDs) == 0 && !strings.Contains(before, "No new messages") {
				t.Fatalf("%s, since %q: plain finds nothing, the answer: %s", state, since, before)
			}
			if len(wantRIDs) > 0 && !strings.Contains(before, fmt.Sprintf(" %d new messages", len(wantRIDs))) {
				t.Fatalf("%s, since %q: plain finds %d rows, the answer: %s", state, since, len(wantRIDs), before)
			}
			if wantSkipped > 0 && !strings.Contains(before, strconv.Itoa(wantSkipped)) {
				t.Fatalf("%s, since %q: plain skips %d, the answer: %s", state, since, wantSkipped, before)
			}
		}
	}

	check("the seed, never checked", 0)
	check("the seed, checked", maxRID())

	// quiet readable chats, many newer hidden messages
	cur := maxRID()
	hidden(300)
	check("quiet among busy", cur)

	// new readable messages among them, then more hidden
	add(seed.Alice, seed.Alice, false, now.Add(-30*time.Minute), "text", "")
	add(seed.GroupA, seed.Alice, false, now.Add(-20*time.Minute), "text", "")
	hidden(120)
	check("new readable among busy", cur)

	// the newest group rows from the denied sender: the walk gives way
	for i := 0; i < 40; i++ {
		add(seed.GroupA, seed.Bob, false, now.Add(-time.Duration(40-i)*time.Second), "text", "")
	}
	hidden(60)
	check("denied sender newest", cur)
	check("denied sender newest, checked at the top", maxRID())

	// a placeholder line whose real message arrived: hidden, as before
	add(seed.Alice, seed.Alice, false, now.Add(-10*time.Minute), "text", "REAL1")
	add(seed.Alice, seed.Alice, false, now.Add(-10*time.Minute), archive.KindUndecryptable, archive.PlaceholderID("REAL1"))
	hidden(30)
	check("superseded placeholder newest", cur)

	// an old history load into a readable chat after the mark
	mark := maxRID()
	for i := 0; i < 25; i++ {
		add(seed.Alice, seed.Alice, i%2 == 0, seed.Base.Add(time.Duration(i)*time.Hour), "text", "")
	}
	hidden(40)
	check("old messages after the mark", mark)

	// nothing readable: an empty list
	g.setConfig(t, `{"read_policy":{"mode":"allowlist","allow":["+1 555 0188"]}}`)
	check("nothing readable", cur)
}
