package archive

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func key() []byte { k := make([]byte, 32); _, _ = rand.Read(k); return k }

func openTest(t *testing.T) (*DB, []byte, string) {
	t.Helper()
	k := key()
	p := filepath.Join(t.TempDir(), "store.db")
	db, err := Open(p, k, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, k, p
}

func insert(t *testing.T, db *DB, m *Message) int64 {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	rid, _, err := InsertMessage(context.Background(), tx, m)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return rid
}

func TestTriggersBlockDeleteAndUpdate(t *testing.T) {
	db, _, _ := openTest(t)
	ctx := context.Background()
	insert(t, db, &Message{ChatJID: "15550101@s.whatsapp.net", MsgID: "A1", Kind: "text", Body: "original", TS: time.Unix(1, 0), Source: "test"})
	tx, _ := db.Begin()
	if err := InsertEvent(ctx, tx, &Event{ChatJID: "15550101@s.whatsapp.net", EventMsgID: "E1", TargetID: "A1", Kind: "revoke", TS: time.Unix(2, 0)}); err != nil {
		t.Fatal(err)
	}
	_ = InsertTranscript(ctx, tx, "15550101@s.whatsapp.net", "A1", "hello", "en", "tiny")
	_ = tx.Commit()
	_, _ = db.Exec(`INSERT INTO chat_summaries (chat_id, upto_rid, summary, created_at) VALUES ('c', 1, 's', 'now')`)
	_, _ = db.Exec(`INSERT INTO audit (at, kind) VALUES (1, 'test')`)
	_ = UpsertChat(ctx, db, "15550101@s.whatsapp.net", "", false, "")
	_ = UpsertName(ctx, db, "15550101@s.whatsapp.net", "Test Name", "", "", "")
	_ = LinkJIDs(ctx, db, "10000000000101@lid", "15550101@s.whatsapp.net")
	_ = InsertMedia(ctx, db, "15550101@s.whatsapp.net", "A1", "x.sealed", "image/jpeg", 1)
	_ = MediaFailure(ctx, db, "15550101@s.whatsapp.net", "A1", "test")
	_, _ = db.Exec(`INSERT INTO history_queue (notif_msg_id, notification, received_at) VALUES ('n', x'00', 1)`)
	_, _ = db.Exec(`INSERT INTO transcript_failures (chat_jid, msg_id, error, at) VALUES ('c', 'm', 'e', 1)`)
	_, _ = db.Exec(`INSERT INTO credentials (cred_id, public_key, sign_count, format, att_type, enrolled_at, usable_from) VALUES (x'01', x'02', 0, 'tpm', 'attca', 1, 1)`)
	_, _ = db.Exec(`INSERT INTO read_policy (at, rules, rules_sha256, paused, change) VALUES (1, '{}', 'x', 0, 'setup')`)
	_ = RecordMarks(ctx, db, []ReadRef{{Chat: "15550101@s.whatsapp.net", MsgID: "A1"}}, MarkShown, 1)
	_, _ = db.Exec(`INSERT INTO reading_privacy (at, visible, account, action) VALUES (1, 0, '', NULL)`)
	_, _ = db.Exec(`INSERT INTO output_hiding (at, shown, account, action) VALUES (1, 0, '', NULL)`)
	_ = RecordAIReads(ctx, db, 1, "Test client", "wa_read", map[string]int{"15550101@s.whatsapp.net": 2})
	_, _ = db.Exec(`INSERT INTO scheduled (id, sender, recipient, send_at, state, hash, nonce, expires, place, created, updated)
		VALUES ('s1', '15550100@s.whatsapp.net', '15550101@s.whatsapp.net', 1, 'scheduled', 'h', 'n', 1, 'window', 1, 1)`)
	_, _ = db.Exec(`INSERT INTO wa_scheduled (id, wa_id, rkid, created) VALUES ('s1', '3EB0000000000000000001', 'r1', 1)`)
	for _, tbl := range NoDeleteTables {
		var n int
		_ = db.QueryRow(`SELECT COUNT(*) FROM ` + tbl).Scan(&n)
		if n == 0 {
			t.Fatalf("test setup: %s is empty", tbl)
		}
		if _, err := db.Exec(`DELETE FROM ` + tbl); err == nil {
			t.Errorf("DELETE FROM %s allowed", tbl)
		}
	}
	for _, tbl := range NoUpdateTables {
		col := map[string]string{"messages": "body", "message_events": "body", "media": "path", "media_failures": "error",
			"transcripts": "text", "transcript_failures": "error", "chat_summaries": "summary", "audit": "detail", "read_policy": "rules",
			"read_marks": "how", "reading_privacy": "visible", "output_hiding": "shown", "ai_reads": "messages", "wa_scheduled": "rkid"}[tbl]
		if col == "" {
			t.Fatalf("test setup: no column to update for %s", tbl)
		}
		if _, err := db.Exec(`UPDATE ` + tbl + ` SET ` + col + ` = 'x'`); err != nil {
			continue
		}
		var n int
		_ = db.QueryRow(`SELECT COUNT(*) FROM ` + tbl).Scan(&n)
		if n > 0 {
			t.Errorf("UPDATE %s allowed", tbl)
		}
	}
	// a duplicate insert is ignored, never overwrites
	tx, _ = db.Begin()
	_, inserted, err := InsertMessage(ctx, tx, &Message{ChatJID: "15550101@s.whatsapp.net", MsgID: "A1", Kind: "text", Body: "OVERWRITE", TS: time.Unix(1, 0), Source: "test"})
	_ = tx.Commit()
	if err != nil || inserted {
		t.Fatalf("duplicate inserted=%v err=%v", inserted, err)
	}
	var body string
	_ = db.QueryRow(`SELECT body FROM messages WHERE msg_id='A1'`).Scan(&body)
	if body != "original" {
		t.Fatalf("body %q", body)
	}
}

func TestStoreIsEncryptedAndNeedsTheKey(t *testing.T) {
	db, k, p := openTest(t)
	insert(t, db, &Message{ChatJID: "15550101@s.whatsapp.net", MsgID: "S1", Kind: "text", Body: "uniquesecretplaintext", TS: time.Unix(1, 0), Source: "test"})
	ctx := context.Background()
	bk := filepath.Join(filepath.Dir(p), "backup.db")
	if err := Backup(ctx, db, bk); err != nil {
		t.Fatal(err)
	}
	if err := Backup(ctx, db, bk); err == nil {
		t.Fatal("backup overwrote an existing file")
	}
	db.Close()
	for _, f := range []string{p, p + "-wal", bk} {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if bytes.Contains(b, []byte("uniquesecretplaintext")) || bytes.Contains(b, []byte("SQLite format 3")) {
			t.Fatalf("%s holds plaintext", filepath.Base(f))
		}
	}
	if _, err := Open(p, key(), false); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("wrong key: %v", err)
	}
	if _, err := Open(filepath.Join(t.TempDir(), "none.db"), k, false); !errors.Is(err, ErrNoStore) {
		t.Fatalf("missing store: %v", err)
	}
	b, err := OpenBackup(bk, k)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var body string
	if err := b.QueryRow(`SELECT body FROM messages WHERE msg_id='S1'`).Scan(&body); err != nil || body != "uniquesecretplaintext" {
		t.Fatalf("backup unreadable: %v", err)
	}
	db2, err := Open(p, k, false)
	if err != nil {
		t.Fatal(err)
	}
	db2.Close()
}

func TestPlainSQLiteFileIsRefused(t *testing.T) {
	p := filepath.Join(t.TempDir(), "plain.db")
	// a file that is not encrypted with our key
	if err := os.WriteFile(p, append([]byte("SQLite format 3\x00"), make([]byte, 4096)...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(p, key(), false); err == nil {
		t.Fatal("opened a file that is not our encrypted store")
	}
}

func TestReadPoolIsReadOnly(t *testing.T) {
	db, _, _ := openTest(t)
	if _, err := db.Read.Exec(`INSERT INTO kv (key, value) VALUES ('a','b')`); err == nil {
		t.Fatal("read pool can write")
	}
}
