package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/paths"
	"halyard/internal/waclient"
)

func storeWith(t *testing.T, path string, key []byte, n int) *archive.DB {
	t.Helper()
	db, err := archive.Open(path, key, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if _, _, err := archive.InsertMessage(context.Background(), tx, &archive.Message{ChatJID: alice.String(), MsgID: fmt.Sprintf("B%04d", i),
			SenderJID: alice.String(), TS: t0.Add(time.Duration(i) * time.Minute), Kind: "text", Body: "made up", Source: "live"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return db
}

// BUGS_FOUND 5: the daily clean-up never removes a backup copy that holds
// more messages than the store (the store was cut short or replaced, and
// the copy may be the only place those messages are left), nor one it
// cannot count. Other old copies go as before.
func TestPruneKeepsBackupsWithMoreMessages(t *testing.T) {
	p := paths.At(t.TempDir(), "")
	if err := p.MkdirAll(); err != nil {
		t.Fatal(err)
	}
	key := testKey()
	live := storeWith(t, p.Store, key, 2)
	big := storeWith(t, filepath.Join(t.TempDir(), "older.db"), key, 10)
	lg, err := NewLogger(p.Logs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lg.Close)
	d := New(p, &config.Cached{Path: p.Config}, live, lg, nil, func(context.Context, *config.Config) (waclient.Client, error) { return nil, nil })
	ctx := context.Background()
	name := func(day int) string { return fmt.Sprintf("archive-2026-11-%02d.db", day) }
	// 11-01 first of the month (kept anyway); 11-02 from the bigger store;
	// 11-03 from the live store; 11-04 damaged; 11-05 .. 11-18 the newest 14
	if err := archive.Backup(ctx, big, filepath.Join(p.Backups, name(2))); err != nil {
		t.Fatal(err)
	}
	if err := archive.Backup(ctx, live, filepath.Join(p.Backups, name(3))); err != nil {
		t.Fatal(err)
	}
	for _, day := range append([]int{1, 4}, func() []int {
		var s []int
		for i := 5; i <= 18; i++ {
			s = append(s, i)
		}
		return s
	}()...) {
		if err := os.WriteFile(filepath.Join(p.Backups, name(day)), []byte("not opened"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d.pruneBackups()
	exists := func(day int) bool { _, err := os.Stat(filepath.Join(p.Backups, name(day))); return err == nil }
	if !exists(2) {
		t.Fatal("a backup holding more messages than the store was removed")
	}
	if !exists(4) {
		t.Fatal("a backup that cannot be counted was removed")
	}
	if exists(3) {
		t.Fatal("an old backup with no more messages than the store was kept")
	}
	for _, day := range []int{1, 5, 18} {
		if !exists(day) {
			t.Fatalf("protected backup %s removed", name(day))
		}
	}
}

// Daily log files older than 30 days are removed; newer
// ones, the files of the last 30 days and other files stay. A crash log
// above 1 MiB is moved aside at start, so it never grows for ever.
func TestOldLogsPruned(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.Local)
	lg, err := NewLogger(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lg.Close) // before the folder is removed (Windows)
	d := &Daemon{P: paths.Paths{Logs: logs}, Log: lg, Now: func() time.Time { return now }}
	write := func(name string) {
		if err := os.WriteFile(filepath.Join(logs, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var kept, gone []string
	for age := 0; age <= 40; age++ {
		name := "daemon-" + now.AddDate(0, 0, -age).Format("2006-01-02") + ".log"
		write(name)
		if age <= keepLogDays {
			kept = append(kept, name)
		} else {
			gone = append(gone, name)
		}
	}
	others := []string{"crash.log", "daemon-notadate.log", "notes.txt"}
	for _, n := range others {
		write(n)
	}
	d.pruneLogs()
	for _, n := range append(kept, others...) {
		if _, err := os.Stat(filepath.Join(logs, n)); err != nil {
			t.Fatalf("%s was removed", n)
		}
	}
	for _, n := range gone {
		if _, err := os.Stat(filepath.Join(logs, n)); err == nil {
			t.Fatalf("%s is older than %d days and was kept", n, keepLogDays)
		}
	}

	crash := filepath.Join(logs, "crash.log")
	RotateCrashLog(crash)
	if _, err := os.Stat(crash); err != nil {
		t.Fatal("a small crash log was moved")
	}
	if err := os.WriteFile(crash, make([]byte, maxCrashLog+1), 0o600); err != nil {
		t.Fatal(err)
	}
	RotateCrashLog(crash)
	if _, err := os.Stat(crash); err == nil {
		t.Fatal("a large crash log was not moved aside")
	}
	if _, err := os.Stat(filepath.Join(logs, "crash.old.log")); err != nil {
		t.Fatal("the old crash log is gone")
	}
}
