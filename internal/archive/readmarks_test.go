package archive

import (
	"context"
	"fmt"
	"testing"
	"time"
)

const (
	rmAlice = "15550101@s.whatsapp.net"
	rmGroup = "120363000000000001@g.us"
)

func unreadIDs(t *testing.T, db *DB, chat string, limit int) ([]string, int) {
	t.Helper()
	refs, total, err := Unread(context.Background(), db, ChatForms(context.Background(), db, chat), limit)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range refs {
		ids = append(ids, r.MsgID)
	}
	return ids, total
}

func TestOldArchiveCountsAsRead(t *testing.T) {
	db, k, p := openTest(t)
	for i := range 3 {
		insert(t, db, &Message{ChatJID: rmAlice, MsgID: fmt.Sprintf("OLD%d", i), SenderJID: rmAlice, Kind: "text", TS: time.Unix(int64(100+i), 0), Source: "live"})
	}
	// a store from before this version: no start point for read state
	if _, err := db.Exec(`DELETE FROM meta WHERE key = ?`, ReadStateFrom); err != nil {
		t.Fatal(err)
	}
	if _, total := unreadIDs(t, db, rmAlice, 10); total != 0 {
		t.Fatalf("without a start point %d count as unread", total)
	}
	db.Close()
	db2, err := Open(p, k, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if ids, total := unreadIDs(t, db2, rmAlice, 10); total != 0 {
		t.Fatalf("old messages count as unread: %v", ids)
	}
	insert(t, db2, &Message{ChatJID: rmAlice, MsgID: "NEW1", SenderJID: rmAlice, Kind: "text", TS: time.Unix(200, 0), Source: "live"})
	if ids, total := unreadIDs(t, db2, rmAlice, 10); total != 1 || ids[0] != "NEW1" {
		t.Fatalf("new message: %v %d", ids, total)
	}
}

func TestNewestThousandOfFifteenHundred(t *testing.T) {
	db, _, _ := openTest(t)
	ctx := context.Background()
	tx, _ := db.Begin()
	for i := range 1500 {
		if _, _, err := InsertMessage(ctx, tx, &Message{ChatJID: rmAlice, MsgID: fmt.Sprintf("M%04d", i), SenderJID: rmAlice, Kind: "text",
			TS: time.Unix(int64(1000+i), 0), Source: "live"}); err != nil {
			t.Fatal(err)
		}
	}
	_ = tx.Commit()
	ids, total := unreadIDs(t, db, rmAlice, 1000)
	if total != 1500 || len(ids) != 1000 || ids[0] != "M0500" || ids[999] != "M1499" {
		t.Fatalf("total %d, %d ids, %s..%s", total, len(ids), ids[0], ids[len(ids)-1])
	}
}

func TestHistoryUnreadCountIsTheStart(t *testing.T) {
	db, _, _ := openTest(t)
	ctx := context.Background()
	for i := range 10 {
		insert(t, db, &Message{ChatJID: rmGroup, MsgID: fmt.Sprintf("H%d", i), SenderJID: rmAlice, Kind: "text", TS: time.Unix(int64(100+i), 0), Source: "history"})
	}
	if err := ApplyHistoryUnread(ctx, db, db, rmGroup, 3, 109, 1); err != nil {
		t.Fatal(err)
	}
	if ids, total := unreadIDs(t, db, rmGroup, 100); total != 3 || fmt.Sprint(ids) != "[H7 H8 H9]" {
		t.Fatalf("unread %v (%d), want the newest 3", ids, total)
	}
	// a later chunk with the same count does not move the start back
	if err := ApplyHistoryUnread(ctx, db, db, rmGroup, 5, 109, 1); err != nil {
		t.Fatal(err)
	}
	if _, total := unreadIDs(t, db, rmGroup, 100); total != 3 {
		t.Fatalf("watermark moved back: %d", total)
	}
	// unread 0: everything archived is read
	if err := ApplyHistoryUnread(ctx, db, db, rmGroup, 0, 109, 1); err != nil {
		t.Fatal(err)
	}
	if _, total := unreadIDs(t, db, rmGroup, 100); total != 0 {
		t.Fatalf("unread %d after unreadCount 0", total)
	}
}

func TestHistoryUnreadWhenTheNewestAreNotArchivedYet(t *testing.T) {
	db, _, _ := openTest(t)
	for i := range 4 {
		insert(t, db, &Message{ChatJID: rmAlice, MsgID: fmt.Sprintf("H%d", i), SenderJID: rmAlice, Kind: "text", TS: time.Unix(int64(100+i), 0), Source: "history"})
	}
	// the conversation's newest message (time 500) is in a chunk still to come
	if err := ApplyHistoryUnread(context.Background(), db, db, rmAlice, 2, 500, 1); err != nil {
		t.Fatal(err)
	}
	if ids, total := unreadIDs(t, db, rmAlice, 10); total != 0 {
		t.Fatalf("archived older messages counted as unread: %v", ids)
	}
}

func TestReadOnThePhoneBeforeArchived(t *testing.T) {
	db, _, _ := openTest(t)
	ctx := context.Background()
	if err := RecordReadByID(ctx, db, db, rmAlice, []string{"P1"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := RecordReadUpTo(ctx, db, db, rmGroup, 150, MarkPhone, 1); err != nil {
		t.Fatal(err)
	}
	insert(t, db, &Message{ChatJID: rmAlice, MsgID: "P1", SenderJID: rmAlice, Kind: "text", TS: time.Unix(100, 0), Source: "live"})
	insert(t, db, &Message{ChatJID: rmAlice, MsgID: "P2", SenderJID: rmAlice, Kind: "text", TS: time.Unix(101, 0), Source: "live"})
	insert(t, db, &Message{ChatJID: rmGroup, MsgID: "G1", SenderJID: rmAlice, Kind: "text", TS: time.Unix(140, 0), Source: "live"})
	insert(t, db, &Message{ChatJID: rmGroup, MsgID: "G2", SenderJID: rmAlice, Kind: "text", TS: time.Unix(160, 0), Source: "live"})
	if ids, _ := unreadIDs(t, db, rmAlice, 10); fmt.Sprint(ids) != "[P2]" {
		t.Fatalf("alice unread %v", ids)
	}
	if ids, _ := unreadIDs(t, db, rmGroup, 10); fmt.Sprint(ids) != "[G2]" {
		t.Fatalf("group unread %v", ids)
	}
}

// A message stored under both forms of a person's chat (phone number and
// LID, as during the LID migration) is one message: a read mark written for
// one form makes it read under both. Before, the mark was looked up on each
// row's own chat only, so the other row stayed unread, the next draft to
// that person counted it again and its receipt went out a second time
// (LID and phone merging).
func TestMarkOnOneFormReadsBothRows(t *testing.T) {
	db, _, _ := openTest(t)
	ctx := context.Background()
	const lid = "10000000000101@lid"
	if err := LinkJIDs(ctx, db, lid, rmAlice); err != nil {
		t.Fatal(err)
	}
	for _, chat := range []string{rmAlice, lid} {
		insert(t, db, &Message{ChatJID: chat, MsgID: "TWICE", SenderJID: chat, Kind: "text", TS: time.Unix(300, 0), Source: "live"})
	}
	insert(t, db, &Message{ChatJID: lid, MsgID: "ONCE", SenderJID: lid, Kind: "text", TS: time.Unix(301, 0), Source: "live"})
	refs, total, err := Unread(ctx, db, ChatForms(ctx, db, rmAlice), 10)
	if err != nil || total != 2 || len(refs) != 2 {
		t.Fatalf("before: %+v %d %v", refs, total, err)
	}
	// the receipt for the duplicated message names one of its rows
	var mark []ReadRef
	for _, r := range refs {
		if r.MsgID == "TWICE" {
			mark = append(mark, r)
		}
	}
	if err := RecordMarks(ctx, db, mark, MarkSent, 400); err != nil {
		t.Fatal(err)
	}
	for _, chat := range []string{rmAlice, lid} {
		if ids, total := unreadIDs(t, db, chat, 10); total != 1 || len(ids) != 1 || ids[0] != "ONCE" {
			t.Errorf("seen from %s after the mark: %v (%d unread), want only ONCE", chat, ids, total)
		}
	}
	other := ReadRef{Chat: rmAlice, MsgID: "TWICE"}
	if left := StillUnread(ctx, db, []ReadRef{other, {Chat: lid, MsgID: "TWICE"}}); len(left) != 0 {
		t.Errorf("still unread after the mark: %+v", left)
	}
}
