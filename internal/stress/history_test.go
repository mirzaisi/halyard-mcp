package stress

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"google.golang.org/protobuf/proto"

	"halyard/internal/archive"
	"halyard/internal/tools"
)

// History arriving after live messages, the same chunk twice, and chunks in
// the wrong order: every message is stored once, and a reader that already
// read the chat still gets the late ones (nothing skipped, marked late).
func TestHistoryLateTwiceAndOutOfOrder(t *testing.T) {
	par(t)
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{"+15550101"}, nil)
	d := s.startDaemon()
	r := s.reader()

	for i := 0; i < 3; i++ {
		if !d.cli.Emit(textMsg(alice, alice, fmt.Sprintf("LIVE%d", i), t0.Add(time.Duration(48+i)*time.Hour), fmt.Sprintf("live %d", i))) {
			t.Fatal("live message not acked")
		}
	}
	// the assistant reads the chat: cursor at the newest live message
	if resp := call(t, r, tools.Read, tools.ReadIn{Chat: alice.String(), NewOnly: true}); resp.IsError || !strings.Contains(resp.Text, "live 2") {
		t.Fatalf("first read: %v %s", resp.IsError, resp.Text)
	}
	older := conv(alice)
	newer := conv(alice)
	for i := 0; i < 20; i++ {
		older.Messages = append(older.Messages, webMsg(alice, "", fmt.Sprintf("OLD%02d", i), false, t0.Add(time.Duration(i)*time.Minute), fmt.Sprintf("older history %d", i)))
		newer.Messages = append(newer.Messages, webMsg(alice, "", fmt.Sprintf("NEW%02d", i), i%2 == 0, t0.Add(24*time.Hour+time.Duration(i)*time.Minute), fmt.Sprintf("newer history %d", i)))
	}
	// one live message is also in the newer chunk (sent twice by the phone)
	newer.Messages = append(newer.Messages, webMsg(alice, "", "LIVE1", false, t0.Add(49*time.Hour), "live 1"))
	d.cli.History["/newer"] = chunk(newer)
	if !d.cli.Emit(histNotif("/newer")) {
		t.Fatal("notification not queued")
	}
	s.waitHistory(20 * time.Second)
	d.cli.History["/older"] = chunk(older)
	d.cli.Emit(histNotif("/older"))
	s.waitHistory(20 * time.Second)
	d.cli.Emit(histNotif("/newer")) // the same chunk again
	s.waitHistory(20 * time.Second)

	if n := s.count(`SELECT COUNT(*) FROM messages WHERE chat_jid = ?`, alice.String()); n != 43 {
		t.Fatalf("stored %d messages, want 43 (3 live + 40 history, duplicates once)", n)
	}
	if n := s.count(`SELECT COUNT(*) FROM history_queue WHERE status = 'done'`); n != 3 {
		t.Fatalf("history chunks done: %d", n)
	}
	if d.cli.AckCount() != 3 {
		t.Fatalf("history acks: %d", d.cli.AckCount())
	}
	// nothing skipped: new_only returns the 40 late messages, marked late
	seen := map[string]bool{}
	for page := 0; page < 10; page++ {
		resp := call(t, r, tools.Read, tools.ReadIn{Chat: alice.String(), NewOnly: true, Limit: 15})
		if resp.IsError {
			t.Fatal(resp.Text)
		}
		for i := 0; i < 20; i++ {
			for _, k := range []string{"older history %d", "newer history %d"} {
				if strings.Contains(resp.Text, fmt.Sprintf(k, i)+" ") || strings.Contains(resp.Text, fmt.Sprintf(k, i)+"\n") || strings.Contains(resp.Text, fmt.Sprintf(k, i)+" (") {
					seen[fmt.Sprintf(k, i)] = true
				}
			}
		}
		if strings.Contains(resp.Text, "No new messages") {
			break
		}
		if page == 0 && !strings.Contains(resp.Text, "arrived late") {
			t.Fatalf("late messages not marked: %s", resp.Text)
		}
	}
	if len(seen) != 40 {
		t.Fatalf("new_only showed %d of the 40 late messages", len(seen))
	}
}

// Fixed bug 9: late history was marked "arrived late" only on the first
// new_only page: the mark compared with the time of the message at the
// cursor, and after the first page the cursor itself is a late (old)
// message. It now compares with the newest time already passed.
func TestLateMarkSurvivesPaging(t *testing.T) {
	par(t)
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{"+15550101"}, nil)
	ins := []*archive.Message{{ChatJID: alice.String(), MsgID: "LIVE", SenderJID: alice.String(), TS: t0.Add(48 * time.Hour), Kind: "text", Body: "live", Source: "live"}}
	s.bulk(ins)
	r := s.reader()
	call(t, r, tools.Read, tools.ReadIn{Chat: alice.String(), NewOnly: true})
	var late []*archive.Message
	for i := 0; i < 20; i++ {
		late = append(late, &archive.Message{ChatJID: alice.String(), MsgID: fmt.Sprintf("H%02d", i), SenderJID: alice.String(),
			TS: t0.Add(time.Duration(i) * time.Minute), Kind: "text", Body: fmt.Sprintf("late %d", i), Source: "history"})
	}
	s.bulk(late)
	for page := 0; page < 2; page++ {
		resp := call(t, r, tools.Read, tools.ReadIn{Chat: alice.String(), NewOnly: true, Limit: 10})
		if !strings.Contains(resp.Text, "arrived late") {
			t.Fatalf("page %d of late history not marked late: %s", page+1, resp.Text)
		}
	}
}

// An edit and a revoke that arrive before the message they change: the read
// shows the edited text and the deletion note once the message arrives.
func TestEditAndRevokeBeforeTheirMessage(t *testing.T) {
	par(t)
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{"+15550101"}, nil)
	d := s.startDaemon()
	r := s.reader()
	if !d.cli.Emit(editMsg(alice, alice, "E1", "M1", t0.Add(2*time.Minute), "edited pineapple text")) {
		t.Fatal("edit not acked")
	}
	if !d.cli.Emit(revokeMsg(alice, alice, "R2", "M2", t0.Add(3*time.Minute))) {
		t.Fatal("revoke not acked")
	}
	d.cli.Emit(textMsg(alice, alice, "M1", t0, "original text"))
	d.cli.Emit(textMsg(alice, alice, "M2", t0.Add(time.Minute), "deleted text"))
	resp := call(t, r, tools.Read, tools.ReadIn{Chat: alice.String()})
	if resp.IsError || !strings.Contains(resp.Text, "edited pineapple text") || !strings.Contains(resp.Text, "deleted for everyone by the sender") {
		t.Fatalf("read: %s", resp.Text)
	}
}

// Fixed bug 8: the edited text of a message whose edit arrived first was
// never put in the search index (archive.InsertEvent indexed only when the
// target existed). InsertMessage now indexes an edit stored before it.
func TestEditBeforeMessageIsSearchable(t *testing.T) {
	par(t)
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{"+15550101"}, nil)
	d := s.startDaemon()
	r := s.reader()
	d.cli.Emit(editMsg(alice, alice, "E1", "M1", t0.Add(2*time.Minute), "edited pineapple text"))
	d.cli.Emit(textMsg(alice, alice, "M1", t0, "original text"))
	resp := call(t, r, tools.Search, tools.SearchIn{Query: "pineapple"})
	if resp.IsError || !strings.Contains(resp.Text, "1 results") {
		t.Fatalf("search for the edited word: %s", resp.Text)
	}
}

// Fixed bug 6: two edits that arrive in the wrong order: the reader showed
// the edit that arrived last, not the newest one (decorate ordered events
// by arrival). Events are now ordered by their own time; the search index
// holds the newest edit too.
func TestEditsOutOfOrderShowNewest(t *testing.T) {
	par(t)
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{"+15550101"}, nil)
	d := s.startDaemon()
	r := s.reader()
	d.cli.Emit(textMsg(alice, alice, "M1", t0, "version zero"))
	d.cli.Emit(editMsg(alice, alice, "E2", "M1", t0.Add(2*time.Minute), "version two"))
	d.cli.Emit(editMsg(alice, alice, "E1", "M1", t0.Add(1*time.Minute), "version one"))
	resp := call(t, r, tools.Read, tools.ReadIn{Chat: alice.String()})
	if !strings.Contains(resp.Text, "version two") {
		t.Fatalf("current text is not the newest edit: %s", resp.Text)
	}
	if resp := call(t, r, tools.Search, tools.SearchIn{Query: "two"}); !strings.Contains(resp.Text, "1 results") {
		t.Fatalf("the newest edit is not searchable: %s", resp.Text)
	}
	if resp := call(t, r, tools.Search, tools.SearchIn{Query: "one"}); strings.Contains(resp.Text, "1 results") {
		t.Fatalf("the search index holds the older edit as the current text: %s", resp.Text)
	}
}

// A person first seen only by LID, whose phone number becomes known later:
// unreadable while unknown (fail closed), readable as one chat afterwards,
// with nothing lost and no message shown twice.
func TestLIDJoinsLate(t *testing.T) {
	par(t)
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{"+15550102"}, nil)
	d := s.startDaemon()
	r := s.reader()
	d.cli.Emit(textMsg(bobLID, bobLID, "L1", t0, "lid first"))
	if resp := call(t, r, tools.Read, tools.ReadIn{Chat: bobLID.String()}); !resp.IsError {
		t.Fatalf("a LID chat with no known phone was readable under a phone rule: %s", resp.Text)
	}
	if resp := call(t, r, tools.Search, tools.SearchIn{Query: "lid first"}); strings.Contains(resp.Text, "lid first") {
		t.Fatalf("search leaked the unlinked LID chat: %s", resp.Text)
	}
	d.cli.Emit(textMsg(bob, bob, "P1", t0.Add(time.Minute), "phone second"))
	// the phone learns the link; the next LID message records it
	d.cli.LIDs[bobLID] = bob
	d.cli.Emit(textMsg(bobLID, bobLID, "L2", t0.Add(2*time.Minute), "lid third"))
	d.cli.Emit(textMsg(bobLID, bobLID, "P1", t0.Add(time.Minute), "phone second")) // same id under both forms
	resp := call(t, r, tools.Read, tools.ReadIn{Chat: "+15550102"})
	if resp.IsError {
		t.Fatal(resp.Text)
	}
	for _, w := range []string{"lid first", "phone second", "lid third", "Chat " + bob.String()} {
		if !strings.Contains(resp.Text, w) {
			t.Fatalf("missing %q after the link: %s", w, resp.Text)
		}
	}
	if strings.Count(resp.Text, "phone second") != 1 {
		t.Fatalf("message stored under both forms shown twice: %s", resp.Text)
	}
	// a cursor set under the LID id still counts after the merge
	if resp := call(t, r, tools.Read, tools.ReadIn{Chat: bob.String(), NewOnly: true}); resp.IsError {
		t.Fatal(resp.Text)
	}
	d.cli.Emit(textMsg(bobLID, bobLID, "L3", t0.Add(3*time.Minute), "after cursor"))
	resp = call(t, r, tools.Read, tools.ReadIn{Chat: bob.String(), NewOnly: true})
	if !strings.Contains(resp.Text, "after cursor") || strings.Contains(resp.Text, "lid first") {
		t.Fatalf("new_only after the merge: %s", resp.Text)
	}
}

// Fixed bug 1 (see docs/BUGS_FOUND.md and DESIGN.md): a
// person denied by phone number who wrote in a readable group under a LID
// whose phone is not known yet was shown to the assistant. While a phone
// deny entry exists, such senders are hidden.
func TestDeniedPersonUnderUnlinkedLIDInGroup(t *testing.T) {
	par(t)
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{groupA.String()}, []string{"+15550104"})
	d := s.startDaemon()
	r := s.reader()
	d.cli.Emit(textMsg(groupA, dave, "G1", t0, "dave by phone"))
	d.cli.Emit(textMsg(groupA, daveLID, "G2", t0.Add(time.Minute), "dave by lid"))
	resp := call(t, r, tools.Read, tools.ReadIn{Chat: groupA.String()})
	if strings.Contains(resp.Text, "dave by phone") {
		t.Fatalf("denied phone sender shown: %s", resp.Text)
	}
	if strings.Contains(resp.Text, "dave by lid") {
		t.Fatalf("denied person shown under an unlinked LID: %s", resp.Text)
	}
}

// Once the LID of a denied person is linked, everything of theirs is hidden
// in every tool, also what was stored before the link.
func TestDeniedPersonHiddenAfterLinkEverywhere(t *testing.T) {
	par(t)
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{groupA.String()}, []string{"+15550104"})
	d := s.startDaemon()
	r := s.reader()
	d.cli.Emit(textMsg(groupA, daveLID, "G2", t0, "zebracrossing by lid"))
	d.cli.LIDs[daveLID] = dave
	d.cli.Emit(textMsg(groupA, daveLID, "G3", t0.Add(time.Minute), "zebracrossing again"))
	d.cli.Emit(textMsg(groupA, alice, "G4", t0.Add(2*time.Minute), "alice is fine"))
	var rid int
	_ = s.db.QueryRow(`SELECT rid FROM messages WHERE msg_id = 'G2'`).Scan(&rid)
	for _, c := range []struct {
		m  string
		in any
	}{
		{tools.Read, tools.ReadIn{Chat: groupA.String()}},
		{tools.Search, tools.SearchIn{Query: "zebracrossing"}},
		{tools.Overview, tools.OverviewIn{Since: "2026-11-30"}},
		{tools.GetMessage, tools.GetIn{ID: pub(t, r, int64(rid))}},
	} {
		resp := call(t, r, c.m, c.in)
		if strings.Contains(resp.Text, "zebracrossing") {
			t.Fatalf("%s showed a denied person's message: %s", c.m, resp.Text)
		}
	}
}

// A group with 1000 members, 300 of them denied by phone (half of those
// writing under linked LIDs): no denied message shows anywhere, and the
// reader stays fast.
func TestGroupWithThousandMembers(t *testing.T) {
	par(t)
	s := newStore(t, "")
	var deny []string
	var msgs []*archive.Message
	ctx := t.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Only +1 555 0100-0199 may be used as phone numbers, so the first 100
	// members have a phone (odd ones write under a linked LID) and the other
	// 900 are known by an invented LID only.
	for i := 0; i < 1000; i++ {
		var sender, entry string
		if i < 100 {
			pn := fmt.Sprintf("155501%02d@s.whatsapp.net", i)
			sender, entry = pn, fmt.Sprintf("+155501%02d", i)
			if i%2 == 1 {
				lid := fmt.Sprintf("2%013d@lid", i)
				if err := archive.LinkJIDs(ctx, tx, lid, pn); err != nil {
					t.Fatal(err)
				}
				sender = lid
			}
		} else {
			sender = fmt.Sprintf("3%013d@lid", i)
			entry = sender
		}
		if i%10 < 3 {
			deny = append(deny, entry)
		}
		if err := archive.UpsertName(ctx, tx, sender, "", "", fmt.Sprintf("Member %d", i), ""); err != nil {
			t.Fatal(err)
		}
		word := "allowedword"
		if i%10 < 3 {
			word = "deniedword"
		}
		for j := 0; j < 5; j++ {
			msgs = append(msgs, &archive.Message{ChatJID: groupA.String(), MsgID: fmt.Sprintf("G%04d-%d", i, j), SenderJID: sender,
				TS: t0.Add(time.Duration(i*5+j) * time.Second), Kind: "text", Body: fmt.Sprintf("%s from member %d", word, i), Source: "live"})
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	s.bulk(msgs)
	if err := archive.UpsertChat(ctx, s.db, groupA.String(), "Big Group", true, "test"); err != nil {
		t.Fatal(err)
	}
	s.setPolicy("allowlist", []string{groupA.String()}, deny)
	r := s.reader()
	start := time.Now()
	resp := call(t, r, tools.Read, tools.ReadIn{Chat: groupA.String(), Limit: 500})
	readMS := time.Since(start).Milliseconds()
	if resp.IsError || strings.Contains(resp.Text, "deniedword") || !strings.Contains(resp.Text, "allowedword") {
		t.Fatalf("read: %v %.300s", resp.IsError, resp.Text)
	}
	start = time.Now()
	resp = call(t, r, tools.Search, tools.SearchIn{Query: "deniedword"})
	searchMS := time.Since(start).Milliseconds()
	if strings.Contains(resp.Text, "deniedword") {
		t.Fatalf("search showed denied members: %.300s", resp.Text)
	}
	start = time.Now()
	resp = call(t, r, tools.Overview, tools.OverviewIn{Since: "2026-11-30"})
	overMS := time.Since(start).Milliseconds()
	if resp.IsError || strings.Contains(resp.Text, "deniedword") {
		t.Fatalf("overview: %.300s", resp.Text)
	}
	// DESIGN.md: while a phone-number deny entry exists,
	// a sender known only by a LID whose phone is unknown could be a denied
	// person and is hidden unless that LID is allowed. So only the 70 allowed
	// members with a known phone (5 messages each) are visible here.
	if !strings.Contains(resp.Text, "350 new messages") {
		t.Fatalf("overview count (want 350 visible of 5000): %.300s", resp.Text)
	}
	measure(t, "group1000.read500_ms", readMS, "ms")
	measure(t, "group1000.search_ms", searchMS, "ms")
	measure(t, "group1000.overview_ms", overMS, "ms")
}

// The history chunk for one chat may hold many messages; process one with
// 300 (15,000 in the long run) through the daemon and time it. Messages are
// written in batches of up to 500, one transaction each (it was one
// transaction per message, 16 ms each).
func TestHistoryChunkOneBigChat(t *testing.T) {
	par(t)
	n := 300
	if long() {
		n = 15000
	}
	s := newStore(t, "")
	s.setPolicy("allowlist", []string{"+15550101"}, nil)
	d := s.startDaemon()
	c := conv(alice)
	for i := 0; i < n; i++ {
		c.Messages = append(c.Messages, webMsg(alice, "", fmt.Sprintf("H%06d", i), i%3 == 0, t0.Add(time.Duration(i)*time.Second), fmt.Sprintf("history message %d with some words", i)))
	}
	hs := chunk(c)
	d.cli.History["/big"] = hs
	size := proto.Size(hs)
	start := time.Now()
	var mb float64
	mb = peak(func() {
		d.cli.Emit(histNotif("/big"))
		s.waitHistory(30 * time.Minute)
	})
	el := time.Since(start)
	if got := s.count(`SELECT COUNT(*) FROM messages`); got != n {
		t.Fatalf("stored %d of %d", got, n)
	}
	measure(t, fmt.Sprintf("history.chunk_%d.seconds", n), fmt.Sprintf("%.1f", el.Seconds()), "s")
	measure(t, fmt.Sprintf("history.chunk_%d.per_message_ms", n), fmt.Sprintf("%.1f", float64(el.Microseconds())/float64(n)/1000), "ms")
	measure(t, fmt.Sprintf("history.chunk_%d.proto_bytes", n), size, "bytes")
	measure(t, fmt.Sprintf("history.chunk_%d.peak_heap_mb", n), int(mb), "MiB")
	_ = waHistorySync.HistorySync_RECENT
}
