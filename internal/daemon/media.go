package daemon

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"

	"halyard/internal/archive"
	"halyard/internal/waclient"
	"halyard/internal/wamsg"
)

// mediaWorker downloads media for archived messages, newest first, slowly.
// It works from the archive (not from memory), so nothing is lost on restart.
// File names never come from the sender: they are <rid>.sealed.
func (r *runner) mediaWorker(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(20 * time.Second):
	}
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		r.downloadBatch(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// maxTransientInARow ends a download batch after this many transient errors
// in a row (most likely offline).
const maxTransientInARow = 3

func baseKind(k string) string { return strings.TrimSuffix(k, "_viewonce") }

// downloadBatch downloads up to 40 pending media files. It returns how many
// were saved (for tests).
func (r *runner) downloadBatch(ctx context.Context) int {
	cfg, _ := r.d.Cfg.Get()
	if cfg == nil || len(cfg.Media.AutoDownload) == 0 {
		return 0
	}
	var kinds []string
	for _, k := range cfg.Media.AutoDownload {
		k = strings.ToLower(strings.TrimSpace(k))
		kinds = append(kinds, k, k+"_viewonce")
		if k == "audio" {
			kinds = append(kinds, "voice", "voice_viewonce")
		}
	}
	args := []any{}
	for _, k := range kinds {
		args = append(args, k)
	}
	// readable (allowed) chats first, then everything else
	prio, prioArgs := "", []any{}
	if allowed := r.d.readableChats(ctx, cfg); len(allowed) > 0 {
		for j := range allowed {
			prioArgs = append(prioArgs, j)
		}
		prio = "(m.chat_jid IN (" + archive.Placeholders(len(prioArgs)) + ")) DESC,"
	}
	// Only media of recent messages is fetched by itself, as WhatsApp Web and
	// Desktop do (media.auto_download_days): most old history media
	// has expired on WhatsApp's servers, and fetching it all would be
	// thousands of requests an ordinary linked device never makes. The
	// reader says of older items that they were not fetched.
	args = append(args, cfg.MediaCutoff(r.d.Now()).Unix())
	q := `SELECT m.rid, m.chat_jid, m.msg_id, m.kind, m.raw FROM messages m
		WHERE m.kind IN (` + archive.Placeholders(len(kinds)) + `) AND m.raw IS NOT NULL AND m.ts >= ?
		AND NOT EXISTS (SELECT 1 FROM media x WHERE x.chat_jid = m.chat_jid AND x.msg_id = m.msg_id)
		AND (SELECT COUNT(*) FROM media_failures f WHERE f.chat_jid = m.chat_jid AND f.msg_id = m.msg_id) < 3
		ORDER BY ` + prio + ` m.ts DESC LIMIT 40`
	rows, err := r.d.DB.QueryContext(ctx, q, append(args, prioArgs...)...)
	if err != nil {
		r.d.Log.Warnf("media query: %v", err)
		return 0
	}
	type job struct {
		rid            int64
		chat, id, kind string
		raw            []byte
	}
	var jobs []job
	for rows.Next() {
		var j job
		if rows.Scan(&j.rid, &j.chat, &j.id, &j.kind, &j.raw) == nil {
			jobs = append(jobs, j)
		}
	}
	rows.Close()

	saved, transient := 0, 0
	maxBytes := int64(cfg.Media.MaxMB) << 20
	for _, j := range jobs {
		if ctx.Err() != nil || !r.online() {
			return saved
		}
		var m waE2E.Message
		if err := proto.Unmarshal(j.raw, &m); err != nil {
			_ = archive.MediaFailure(ctx, r.d.DB, j.chat, j.id, "parse: "+err.Error())
			continue
		}
		c := wamsg.Extract(wamsg.Unwrap(&m))
		if c.Download == nil {
			r.permanentFailure(ctx, j.chat, j.id, "no downloadable media")
			continue
		}
		if c.MediaSize > maxBytes {
			r.permanentFailure(ctx, j.chat, j.id, fmt.Sprintf("too large (%d MB > %d MB)", c.MediaSize>>20, cfg.Media.MaxMB))
			continue
		}
		timeout := 2*time.Minute + time.Duration(maxBytes/(5<<20))*time.Minute
		dctx, cancel := context.WithTimeout(ctx, timeout)
		data, err := r.cli.Download(dctx, c.Download, maxBytes)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return saved
			}
			if waclient.DefinitiveMediaError(err) {
				r.permanentFailure(ctx, j.chat, j.id, err.Error())
				continue
			}
			// transient (network, timeout, offline): record nothing, retry
			// later. Go on with the next file: one file that keeps failing
			// like this would otherwise come first in every batch and block
			// all others. Several in a row most likely mean offline.
			r.d.Log.Warnf("media #%d transient error: %v", j.rid, err)
			if transient++; transient >= maxTransientInARow {
				return saved
			}
			continue
		}
		transient = 0
		path := filepath.Join(r.d.P.Media, fmt.Sprintf("%d.sealed", j.rid))
		if err := r.d.Files.WriteNew(path, data); err != nil {
			r.d.Log.Errorf("save media #%d: %v", j.rid, err)
			return saved
		}
		if err := archive.InsertMedia(ctx, r.d.DB, j.chat, j.id, path, c.MediaMime, int64(len(data))); err != nil {
			r.d.Log.Errorf("record media: %v", err)
		}
		saved++
		if r.d.MediaPause > 0 {
			time.Sleep(r.d.MediaPause) // be gentle
		}
	}
	return saved
}

// namesWorker copies contact names and group names into the archive so the
// reader never has to touch the session tables or the network.
func (r *runner) namesWorker(ctx context.Context) {
	t := time.NewTicker(6 * time.Hour)
	defer t.Stop()
	lastGroups := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.syncNames:
		case <-t.C:
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
		lastGroups = r.syncNamesOnce(ctx, lastGroups)
	}
}

func (r *runner) syncNamesOnce(ctx context.Context, lastGroups time.Time) time.Time {
	if contacts, err := r.cli.Contacts(ctx); err == nil {
		_ = r.d.withTx(ctx, func(tx *sql.Tx) error {
			for jid, c := range contacts {
				if err := archive.UpsertName(ctx, tx, jid.ToNonAD().String(), c.FullName, c.FirstName, c.PushName, c.BusinessName); err != nil {
					return err
				}
			}
			return nil
		})
	}
	// One network query at most every 12 hours.
	if r.cli.IsConnected() && time.Since(lastGroups) > 12*time.Hour {
		if groups, err := r.cli.JoinedGroups(ctx); err == nil {
			lastGroups = time.Now()
			for _, g := range groups {
				_ = archive.UpsertChat(ctx, r.d.DB, g.JID.String(), g.Name, true, "joined_groups")
			}
		} else {
			r.d.Log.Warnf("joined groups: %v", err)
		}
	}
	return lastGroups
}

func (r *runner) permanentFailure(ctx context.Context, chat, id, why string) {
	for i := 0; i < 3; i++ { // three rows = never retried (see the query's < 3)
		_ = archive.MediaFailure(ctx, r.d.DB, chat, id, why)
	}
}
