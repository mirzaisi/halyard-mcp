package daemon

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"time"

	"halyard/internal/archive"
)

// backupLoop writes one consistent archive snapshot per day.
// Retention (my own default, configurable via backup.keep_daily): the newest
// N daily snapshots plus the first snapshot of every month, forever. Only old
// backup COPIES are ever removed; the live archive is never touched.
func (d *Daemon) backupLoop(ctx context.Context) {
	time.Sleep(2 * time.Minute)
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		d.maybeBackup(ctx)
		d.pruneLogs()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (d *Daemon) maybeBackup(ctx context.Context) {
	name := "archive-" + time.Now().Format("2006-01-02") + ".db"
	dest := filepath.Join(d.P.Backups, name)
	if _, err := os.Stat(dest); err == nil {
		return
	}
	tmp := dest + ".partial"
	_ = os.Remove(tmp) // leftover from an interrupted run of our own
	if err := archive.Backup(ctx, d.DB, tmp); err != nil {
		d.Log.Errorf("backup: %v", err)
		_ = os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, dest); err != nil {
		d.Log.Errorf("backup rename: %v", err)
		return
	}
	_ = archive.SetMeta(ctx, d.DB, "last_backup", time.Now().UTC().Format(time.RFC3339))
	d.Log.Infof("backup written: %s", dest)
	d.pruneBackups()
}

func (d *Daemon) pruneBackups() {
	cfg, _ := d.Cfg.Get()
	keep := 14
	if cfg != nil {
		keep = cfg.Backup.KeepDaily
	}
	entries, err := os.ReadDir(d.P.Backups)
	if err != nil {
		return
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && archive.BackupName(e.Name()) {
			files = append(files, e.Name())
		}
	}
	sort.Strings(files) // date order
	if len(files) <= keep {
		return
	}
	firstOfMonth := map[string]string{}
	for _, f := range files {
		month := f[len("archive-") : len("archive-")+7]
		if _, ok := firstOfMonth[month]; !ok {
			firstOfMonth[month] = f
		}
	}
	protected := map[string]bool{}
	for _, f := range firstOfMonth {
		protected[f] = true
	}
	for _, f := range files[len(files)-keep:] {
		protected[f] = true
	}
	// A copy that holds more messages than the store is never removed: the
	// store lost messages (cut short or replaced), and that copy may be the
	// only place they are left (BUGS_FOUND 5). A copy that cannot be counted
	// is kept too.
	live, lerr := d.DB.Messages(context.Background())
	for _, f := range files {
		if protected[f] {
			continue
		}
		if n, err := d.DB.BackupMessages(context.Background(), filepath.Join(d.P.Backups, f)); lerr != nil || err != nil || n > live {
			d.Log.Warnf("old backup copy kept: %s holds messages the store may not have (backup %d, store %d)", f, n, live)
			continue
		}
		if err := os.Remove(filepath.Join(d.P.Backups, f)); err == nil {
			d.Log.Infof("old backup copy removed: %s", f)
		}
	}
}

// keepLogDays is how many days of daily log files are kept: enough to look back at a problem, without growing for ever.
const keepLogDays = 30

// pruneLogs removes daily log files (daemon-YYYY-MM-DD.log) whose day is
// more than keepLogDays before today. It goes by the date in the name, so
// a copied or touched file is judged by its day; other files in the folder
// (crash.log, which main keeps small) are never touched.
func (d *Daemon) pruneLogs() {
	entries, err := os.ReadDir(d.P.Logs)
	if err != nil {
		return
	}
	now := d.Now()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local).AddDate(0, 0, -keepLogDays)
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || len(name) != len("daemon-2006-01-02.log") || name[:7] != "daemon-" || filepath.Ext(name) != ".log" {
			continue
		}
		day, err := time.ParseInLocation("2006-01-02", name[7:17], time.Local)
		if err != nil || !day.Before(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(d.P.Logs, name)); err == nil {
			d.Log.Infof("old log file removed: %s", name)
		}
	}
}
