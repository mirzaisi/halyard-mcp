package archive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3/driver"
)

func addMessages(t *testing.T, db *DB, from, n int) {
	t.Helper()
	for i := from; i < from+n; i++ {
		insert(t, db, &Message{ChatJID: "15550101@s.whatsapp.net", MsgID: fmt.Sprintf("S%04d", i), SenderJID: "15550101@s.whatsapp.net",
			TS: time.Date(2026, 12, 1, 9, i, 0, 0, time.UTC), Kind: "text", Body: "made up", Source: "live"})
	}
}

// BUGS_FOUND 5: an existing store file that holds no archive is refused, it
// never becomes a new archive. Only a missing file is created.
func TestEmptyOrTablelessStoreIsRefused(t *testing.T) {
	k := key()
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.db")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if db, err := Open(empty, k, true); !errors.Is(err, ErrEmptyStore) {
		if err == nil {
			db.Close()
		}
		t.Fatalf("0-byte store with create=true: %v", err)
	}
	if fi, _ := os.Stat(empty); fi.Size() != 0 {
		t.Fatal("the refused file was written to")
	}
	// a valid encrypted file with the right key but without any table (one
	// header page only): a store whose tables were all lost
	blank := filepath.Join(dir, "blank.db")
	hexKey, err := DBKey(k)
	if err != nil {
		t.Fatal(err)
	}
	c, err := driver.Open(uri(blank, ""), opener(hexKey))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(`PRAGMA user_version = 7`); err != nil {
		t.Fatal(err)
	}
	c.Close()
	if fi, err := os.Stat(blank); err != nil || fi.Size() == 0 {
		t.Fatalf("blank store not written: %v", err)
	}
	if db, err := Open(blank, k, true); !errors.Is(err, ErrEmptyStore) {
		if err == nil {
			db.Close()
		}
		t.Fatalf("table-less store: %v", err)
	}
	// a missing file is still created
	if db, err := Open(filepath.Join(dir, "new.db"), k, true); err != nil {
		t.Fatal(err)
	} else {
		db.Close()
	}
}

// A store with fewer messages than the newest readable backup was cut short
// or replaced; one with as many or more is fine. Damaged copies are skipped.
// Backups are named by the wall clock's date. A copy written while the
// clock was wrong (set into the future for a while) sorts as the newest for
// good. The store is compared with the newest copy dated up to today and
// with every future-dated one: before, only the name that sorts last was
// read, so a stale future-dated copy hid a store that was cut short
// (clock jumps).
func TestShrunkWithAFutureDatedBackup(t *testing.T) {
	ctx := context.Background()
	db, k, _ := openTest(t)
	backups := t.TempDir()
	// the copy written on a day the clock was a year ahead, holding 2 messages
	future := "archive-" + time.Now().AddDate(1, 0, 0).Format("2006-01-02") + ".db"
	early, err := Open(filepath.Join(t.TempDir(), "store.db"), k, true)
	if err != nil {
		t.Fatal(err)
	}
	defer early.Close()
	addMessages(t, early, 0, 2)
	if err := Backup(ctx, early, filepath.Join(backups, future)); err != nil {
		t.Fatal(err)
	}
	// the clock is right again: daily copies with more messages
	addMessages(t, db, 0, 5)
	newest := "archive-" + time.Now().AddDate(0, 0, -1).Format("2006-01-02") + ".db"
	if err := Backup(ctx, db, filepath.Join(backups, newest)); err != nil {
		t.Fatal(err)
	}
	if name, live, bk, err := db.Shrunk(ctx, backups); err != nil || name != "" || live != 5 || bk != 5 {
		t.Fatalf("healthy store reported shrunk: %q %d %d %v", name, live, bk, err)
	}
	// the store is cut to 4 messages: more than the stale copy, fewer than
	// the real newest one
	small, err := Open(filepath.Join(t.TempDir(), "store.db"), k, true)
	if err != nil {
		t.Fatal(err)
	}
	defer small.Close()
	addMessages(t, small, 0, 4)
	name, live, bk, err := small.Shrunk(ctx, backups)
	if err != nil || name != newest || live != 4 || bk != 5 {
		t.Fatalf("a store cut short was hidden by a future-dated copy: %q %d %d %v", name, live, bk, err)
	}
}

func TestShrunkAgainstNewestBackup(t *testing.T) {
	ctx := context.Background()
	db, k, _ := openTest(t)
	backups := t.TempDir()
	if name, _, _, err := db.Shrunk(ctx, filepath.Join(backups, "missing")); err != nil || name != "" {
		t.Fatalf("no backup folder: %q %v", name, err)
	}
	addMessages(t, db, 0, 3)
	if err := Backup(ctx, db, filepath.Join(backups, "archive-2026-12-01.db")); err != nil {
		t.Fatal(err)
	}
	addMessages(t, db, 3, 2)
	if err := Backup(ctx, db, filepath.Join(backups, "archive-2026-12-02.db")); err != nil {
		t.Fatal(err)
	}
	if name, live, bk, err := db.Shrunk(ctx, backups); err != nil || name != "" || live != 5 || bk != 5 {
		t.Fatalf("healthy store reported shrunk: %q %d %d %v", name, live, bk, err)
	}
	// a smaller store with the same key, as after a sync tool put an older
	// or new file in place
	small, err := Open(filepath.Join(t.TempDir(), "store.db"), k, true)
	if err != nil {
		t.Fatal(err)
	}
	defer small.Close()
	addMessages(t, small, 0, 1)
	name, live, bk, err := small.Shrunk(ctx, backups)
	if err != nil || name != "archive-2026-12-02.db" || live != 1 || bk != 5 {
		t.Fatalf("shrunk store not found: %q %d %d %v", name, live, bk, err)
	}
	// a damaged newest copy is skipped, the next one still counts
	if err := os.WriteFile(filepath.Join(backups, "archive-2026-12-03.db"), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if name, _, _, err := small.Shrunk(ctx, backups); err != nil || name != "archive-2026-12-02.db" {
		t.Fatalf("with a damaged newest copy: %q %v", name, err)
	}
	for _, n := range []string{"archive-2026-12-01.db", "archive-2026-1-01.db", "archive-2026-13-01.db", "store.db", "archive-2026-12-01.db.partial"} {
		want := n == "archive-2026-12-01.db"
		if BackupName(n) != want {
			t.Errorf("BackupName(%q) = %v", n, !want)
		}
	}
}

// Shrunk remembers a backup's count by its name, size and time, so a start
// does not read every copy again; a copy that changed is counted again.
func TestShrunkRemembersBackupCounts(t *testing.T) {
	ctx := context.Background()
	db, k, _ := openTest(t)
	backups := t.TempDir()
	addMessages(t, db, 0, 5)
	bk := filepath.Join(backups, "archive-"+time.Now().AddDate(0, 0, -1).Format("2006-01-02")+".db")
	if err := Backup(ctx, db, bk); err != nil {
		t.Fatal(err)
	}
	if name, live, n, err := db.Shrunk(ctx, backups); err != nil || name != "" || live != 5 || n != 5 {
		t.Fatalf("first start: %q %d %d %v", name, live, n, err)
	}
	if GetMeta(ctx, db.Read, backupCountsKey) == "" {
		t.Fatal("the count was not remembered")
	}
	// the same name, size and time: not opened again. Its bytes are made
	// unreadable to prove it; the remembered count still answers.
	st, err := os.Stat(bk)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bk, make([]byte, st.Size()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(bk, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if name, _, n, err := db.Shrunk(ctx, backups); err != nil || name != "" || n != 5 {
		t.Fatalf("remembered copy: %q %d %v", name, n, err)
	}
	// a swapped copy with more messages under the same name is counted
	// again, and the store is found smaller than it
	big, err := Open(filepath.Join(t.TempDir(), "store.db"), k, true)
	if err != nil {
		t.Fatal(err)
	}
	defer big.Close()
	addMessages(t, big, 0, 8)
	if err := os.Remove(bk); err != nil {
		t.Fatal(err)
	}
	if err := Backup(ctx, big, bk); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(bk, st.ModTime().Add(time.Second), st.ModTime().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	name, live, n, err := db.Shrunk(ctx, backups)
	if err != nil || name != filepath.Base(bk) || live != 5 || n != 8 {
		t.Fatalf("a swapped copy was not counted again: %q %d %d %v", name, live, n, err)
	}
	// a shrunk verdict leaves the remembered counts as they were
	var m map[string]backupCount
	if err := json.Unmarshal([]byte(GetMeta(ctx, db.Read, backupCountsKey)), &m); err != nil || m[filepath.Base(bk)].N != 5 {
		t.Fatalf("remembered counts after a shrunk verdict: %v %v", m, err)
	}
}
