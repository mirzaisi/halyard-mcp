package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"halyard/internal/paths"
)

// Five registers and unregisters of a config that holds a
// made-up token leave at most KeepBackups copies, the newest ones; the
// uninstall lists them, and only listed backups can be removed.
func TestBackupsAreCappedAndListed(t *testing.T) {
	e := testEnv(t, "linux")
	s := testServer("linux")
	c := mustClient(t, "cursor")
	path := c.Path(e)
	writeFile(t, path, `{"mcpServers": {"other": {"command": "/usr/bin/other", "env": {"TOKEN": "made-up-token-0000"}}}}`)
	now := testNow
	var made []string
	for i := 0; i < 5; i++ {
		for _, remove := range []bool{false, true} {
			now = now.Add(time.Minute)
			var res Result
			var err error
			if remove {
				res, err = Unregister(e, c, s, now)
			} else {
				res, err = Register(e, c, s, now)
			}
			if err != nil || !res.Changed || res.Backup == "" {
				t.Fatalf("round %d remove=%v: %+v %v", i, remove, res, err)
			}
			made = append(made, res.Backup)
		}
	}
	got := Backups(path)
	if len(got) != KeepBackups {
		t.Fatalf("%d backups kept: %v", len(got), got)
	}
	for i, b := range got {
		if want := made[len(made)-KeepBackups+i]; filepath.Clean(b) != filepath.Clean(want) {
			t.Fatalf("kept %v, want the newest %v", got, made[len(made)-KeepBackups:])
		}
	}
	for _, old := range made[:len(made)-KeepBackups] {
		if _, err := os.Stat(old); !os.IsNotExist(err) {
			t.Fatalf("old backup %s still there", old)
		}
	}

	// Files that only look like backups are never listed or removed.
	lookalike := path + backupInfix + "notatime"
	writeFile(t, lookalike, "x")
	other := filepath.Join(filepath.Dir(path), "notes.txt")
	writeFile(t, other, "x")

	p := paths.At(filepath.Join(filepath.Dir(e.Home), "install"), "/tmp/halyard-test-backups.sock")
	r := UninstallClients(e, s, p, now.Add(time.Minute))
	if len(r.Backups) != KeepBackups || !strings.Contains(r.BackupNote, "token") {
		t.Fatalf("uninstall report: %+v", r)
	}
	for _, b := range r.Backups {
		if b == lookalike {
			t.Fatal("look-alike listed")
		}
	}
	if _, err := RemoveBackups(ConfigPaths(e), []string{other}); err == nil {
		t.Fatal("removed a file that is not a backup")
	}
	if _, err := RemoveBackups(ConfigPaths(e), []string{lookalike}); err == nil {
		t.Fatal("removed a look-alike")
	}
	removed, err := RemoveBackups(ConfigPaths(e), r.Backups)
	if err != nil || len(removed) != KeepBackups || len(Backups(path)) != 0 {
		t.Fatalf("remove: %v %v, left %v", removed, err, Backups(path))
	}
	if readFile(t, other) != "x" || readFile(t, lookalike) != "x" {
		t.Fatal("a file that is not a backup changed")
	}
}

// Copies made in the same second sort by their counter, also past 9.
func TestBackupsOrderByTimeAndCounter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.json")
	for _, suffix := range []string{"20261224T100000Z-10", "20261224T100000Z", "20261224T100000Z-2", "20261223T235959Z"} {
		writeFile(t, path+backupInfix+suffix, "x")
	}
	got := Backups(path)
	var tails []string
	for _, g := range got {
		tails = append(tails, strings.TrimPrefix(filepath.Base(g), "c.json"+backupInfix))
	}
	if strings.Join(tails, " ") != "20261223T235959Z 20261224T100000Z 20261224T100000Z-2 20261224T100000Z-10" {
		t.Fatalf("order %v", tails)
	}
}
