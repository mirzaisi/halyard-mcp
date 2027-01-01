// Package archive is the local, append-only message archive, kept in one
// encrypted SQLite store (ncruces/go-sqlite3 with the "xts" VFS) together
// with the WhatsApp session tables and the reader's own state.
//
// Safety rules enforced by the database itself (triggers), not just by code:
//   - messages, message_events, media, chats, names, jid_links,
//     history_queue, transcripts, chat_summaries, audit and read_policy rows
//     can never be DELETEd;
//   - messages, message_events, media, transcripts, chat_summaries, audit
//     and read_policy rows can never be UPDATEd.
//
// Edits, "delete for everyone", "delete for me", chat clears and chat
// deletions done on the phone are stored as events; they never remove or
// change an archived message.
//
// XTS gives confidentiality only, not integrity: someone who can write the
// file can corrupt it, but cannot read it without the key.
package archive

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/ext/fts5"
	_ "github.com/ncruces/go-sqlite3/vfs/xts"

	"halyard/internal/policy"
	"halyard/internal/seal"
)

const SchemaVersion = "2"

var schema = []string{
	`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT)`,
	`CREATE TABLE IF NOT EXISTS chats (
		jid TEXT PRIMARY KEY,
		name TEXT,
		is_group INTEGER NOT NULL DEFAULT 0,
		name_source TEXT,
		updated_at INTEGER
	)`,
	`CREATE TABLE IF NOT EXISTS jid_links (lid TEXT PRIMARY KEY, pn TEXT NOT NULL)`,
	`CREATE INDEX IF NOT EXISTS jid_links_pn ON jid_links (pn)`,
	`CREATE TABLE IF NOT EXISTS names (
		jid TEXT PRIMARY KEY,
		full_name TEXT, first_name TEXT, push_name TEXT, business_name TEXT,
		updated_at INTEGER
	)`,
	`CREATE TABLE IF NOT EXISTS messages (
		rid INTEGER PRIMARY KEY AUTOINCREMENT,
		chat_jid TEXT NOT NULL,
		msg_id TEXT NOT NULL,
		sender_jid TEXT,
		sender_name TEXT,
		from_me INTEGER NOT NULL DEFAULT 0,
		ts INTEGER NOT NULL,
		kind TEXT NOT NULL,
		body TEXT,
		media_mime TEXT,
		media_name TEXT,
		media_size INTEGER,
		quoted_id TEXT,
		source TEXT NOT NULL,
		raw BLOB,
		inserted_at INTEGER NOT NULL,
		UNIQUE (chat_jid, msg_id)
	)`,
	`CREATE INDEX IF NOT EXISTS messages_chat_ts ON messages (chat_jid, ts)`,
	`CREATE INDEX IF NOT EXISTS messages_ts ON messages (ts)`,
	`CREATE VIRTUAL TABLE IF NOT EXISTS msg_fts USING fts5 (t, tokenize = 'unicode61 remove_diacritics 2')`,
	`CREATE TABLE IF NOT EXISTS message_events (
		eid INTEGER PRIMARY KEY AUTOINCREMENT,
		chat_jid TEXT,
		event_msg_id TEXT,
		target_id TEXT,
		kind TEXT NOT NULL,
		actor_jid TEXT,
		ts INTEGER,
		body TEXT,
		raw BLOB,
		source TEXT,
		inserted_at INTEGER NOT NULL,
		UNIQUE (chat_jid, event_msg_id, kind)
	)`,
	`CREATE INDEX IF NOT EXISTS events_target ON message_events (chat_jid, target_id)`,
	`CREATE TABLE IF NOT EXISTS media (
		chat_jid TEXT NOT NULL,
		msg_id TEXT NOT NULL,
		path TEXT NOT NULL,
		mime TEXT,
		size INTEGER,
		downloaded_at INTEGER NOT NULL,
		PRIMARY KEY (chat_jid, msg_id)
	)`,
	`CREATE TABLE IF NOT EXISTS media_failures (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		chat_jid TEXT, msg_id TEXT, error TEXT, at INTEGER
	)`,
	`CREATE INDEX IF NOT EXISTS media_failures_msg ON media_failures (chat_jid, msg_id)`,
	`CREATE TABLE IF NOT EXISTS history_queue (
		qid INTEGER PRIMARY KEY AUTOINCREMENT,
		notif_msg_id TEXT,
		notification BLOB NOT NULL,
		received_at INTEGER NOT NULL,
		status TEXT NOT NULL DEFAULT 'pending',
		attempts INTEGER NOT NULL DEFAULT 0,
		last_error TEXT,
		blob_file TEXT,
		messages_added INTEGER,
		done_at INTEGER,
		next_try_at INTEGER
	)`,
	`CREATE TABLE IF NOT EXISTS transcripts (
		chat_jid TEXT NOT NULL,
		msg_id TEXT NOT NULL,
		text TEXT NOT NULL,
		language TEXT,
		model TEXT,
		created_at INTEGER NOT NULL,
		PRIMARY KEY (chat_jid, msg_id)
	)`,
	`CREATE TABLE IF NOT EXISTS transcript_failures (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		chat_jid TEXT, msg_id TEXT, error TEXT, at INTEGER
	)`,
	`CREATE INDEX IF NOT EXISTS transcript_failures_msg ON transcript_failures (chat_jid, msg_id)`,
	// reader state (formerly a separate, unencrypted mcp-state.db)
	`CREATE TABLE IF NOT EXISTS kv (key TEXT PRIMARY KEY, value TEXT)`,
	`CREATE TABLE IF NOT EXISTS chat_cursor (chat_id TEXT PRIMARY KEY, rid INTEGER NOT NULL, at TEXT NOT NULL)`,
	// where each AI app left off in each chat; client is
	// the name the app gave at MCP start. chat_cursor holds the shared
	// position of callers without a name and of the time before this table.
	`CREATE TABLE IF NOT EXISTS client_cursor (client TEXT NOT NULL, chat_id TEXT NOT NULL, rid INTEGER NOT NULL, at TEXT NOT NULL, PRIMARY KEY (client, chat_id))`,
	`CREATE TABLE IF NOT EXISTS chat_fullread (chat_id TEXT PRIMARY KEY, start_rid INTEGER NOT NULL, at TEXT NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS chat_summaries (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		chat_id TEXT NOT NULL,
		upto_rid INTEGER NOT NULL,
		summary TEXT NOT NULL,
		created_at TEXT NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS chat_summaries_chat ON chat_summaries (chat_id, id)`,
	// Sent messages and every approval outcome are recorded here.
	`CREATE TABLE IF NOT EXISTS audit (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		at INTEGER NOT NULL,
		kind TEXT NOT NULL,
		detail TEXT
	)`,
	// WebAuthn credentials that may approve actions. A credential is retired,
	// never deleted; sign_count and retirement are the only updates.
	`CREATE TABLE IF NOT EXISTS credentials (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		cred_id BLOB NOT NULL UNIQUE,
		public_key BLOB NOT NULL,
		sign_count INTEGER NOT NULL,
		aaguid BLOB,
		format TEXT NOT NULL,
		att_type TEXT NOT NULL,
		attestation BLOB,
		enrolled_at INTEGER NOT NULL,
		usable_from INTEGER NOT NULL,
		retired_at INTEGER,
		retired_why TEXT
	)`,
	// The readable-chat list and the pause state, one row per change; the
	// newest row is in force. Rows are never changed or deleted. rules is
	// the canonical list text (policy.Encode) and rules_sha256 its hash; a
	// newest row that does not check out means nothing is readable.
	`CREATE TABLE IF NOT EXISTS read_policy (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		at INTEGER NOT NULL,
		rules TEXT NOT NULL,
		rules_sha256 TEXT NOT NULL,
		paused INTEGER NOT NULL,
		paused_at INTEGER NOT NULL DEFAULT 0,
		change TEXT NOT NULL,
		action TEXT
	)`,
	// Which received messages count as read (internal/archive/readmarks.go).
	// Rows are only added.
	`CREATE TABLE IF NOT EXISTS read_marks (
		chat_jid TEXT NOT NULL,
		msg_id TEXT NOT NULL,
		how TEXT NOT NULL,
		at INTEGER NOT NULL,
		PRIMARY KEY (chat_jid, msg_id)
	)`,
	// The read watermark of a chat: received messages up to upto_ts count as
	// read (history-sync unread counts, a chat marked read on another device).
	// It only moves forward.
	`CREATE TABLE IF NOT EXISTS chat_read (
		chat_jid TEXT PRIMARY KEY,
		upto_ts INTEGER NOT NULL,
		how TEXT NOT NULL,
		at INTEGER NOT NULL
	)`,
	// Private reading, one row per change; the newest row is in force. No row,
	// or a newest row that does not check out, means private (the default).
	// visible = 1 needs the signed action that switched it on and the account
	// it was signed for.
	`CREATE TABLE IF NOT EXISTS reading_privacy (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		at INTEGER NOT NULL,
		visible INTEGER NOT NULL,
		account TEXT NOT NULL DEFAULT '',
		action TEXT
	)`,
	// One-time codes and card numbers hidden from the assistant
	// (internal/approval/hiding.go), one row per change; the newest row is in
	// force. No row, or a newest row that does not check out, means hidden
	// (the default). shown = 1 needs the signed action that switched hiding
	// off and the account it was signed for.
	`CREATE TABLE IF NOT EXISTS output_hiding (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		at INTEGER NOT NULL,
		shown INTEGER NOT NULL,
		account TEXT NOT NULL DEFAULT '',
		action TEXT
	)`,
	// What the AI read (internal/reader/readlog.go): one row per chat for
	// each tool answer that went out, written by the daemon after the answer
	// was written to the pipe. Names and counts only, never message text.
	// Rows are only added; no AI tool reads this table, only the window.
	`CREATE TABLE IF NOT EXISTS ai_reads (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		at INTEGER NOT NULL,
		client TEXT NOT NULL DEFAULT '',
		chat TEXT NOT NULL,
		tool TEXT NOT NULL,
		messages INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS ai_reads_chat ON ai_reads (chat, id)`,
	`CREATE INDEX IF NOT EXISTS ai_reads_client ON ai_reads (client, id)`,
	// Messages the person scheduled with "Send later"
	// (internal/approval/schedule.go), one row per press. state moves only
	// forward: scheduled -> sending -> sent | not_sent | unknown, or
	// scheduled -> missed | stopped | cancelled | changed | restored. The
	// claim of a send (state "sending") is written before the send, so a
	// message never goes out twice; a row is never deleted. fields (the
	// hashed send fields), file (the frozen bytes) and saved (what views
	// show) are cleared once the message no longer waits for anyone. A store
	// of an older Halyard gets the table on its first open by this one; an
	// older Halyard never reads it.
	`CREATE TABLE IF NOT EXISTS scheduled (
		id TEXT PRIMARY KEY,
		draft TEXT NOT NULL DEFAULT '',
		replaces TEXT NOT NULL DEFAULT '',
		sender TEXT NOT NULL,
		recipient TEXT NOT NULL,
		send_at INTEGER NOT NULL,
		state TEXT NOT NULL,
		reason TEXT NOT NULL DEFAULT '',
		hash TEXT NOT NULL,
		nonce TEXT NOT NULL,
		expires INTEGER NOT NULL,
		fields TEXT,
		file BLOB,
		saved TEXT,
		place TEXT NOT NULL,
		proof TEXT NOT NULL DEFAULT '',
		created INTEGER NOT NULL,
		updated INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS scheduled_state ON scheduled (state, send_at)`,
	// The messages of "scheduled" handed to WhatsApp's own scheduling
	// (internal/approval/native.go): the message id WhatsApp knows each by and
	// the id of its reveal key (never the key: it is made for the hand-over
	// and kept nowhere). Written with the row, before the hand-over, in one
	// transaction; rows are never changed or deleted.
	`CREATE TABLE IF NOT EXISTS wa_scheduled (
		id TEXT PRIMARY KEY,
		wa_id TEXT NOT NULL,
		rkid TEXT NOT NULL UNIQUE,
		created INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS wa_scheduled_wa_id ON wa_scheduled (wa_id)`,
}

func noDelete(table string) string {
	return fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS %[1]s_no_delete BEFORE DELETE ON %[1]s
		BEGIN SELECT RAISE(ABORT, 'append-only archive: delete is not allowed'); END`, table)
}

func noUpdate(table string) string {
	return fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS %[1]s_no_update BEFORE UPDATE ON %[1]s
		BEGIN SELECT RAISE(ABORT, 'append-only archive: update is not allowed'); END`, table)
}

// AppendOnly lists the tables that refuse DELETE, and those that also refuse UPDATE.
var (
	NoDeleteTables = []string{"messages", "message_events", "media", "media_failures", "chats", "names", "jid_links",
		"history_queue", "transcripts", "transcript_failures", "chat_summaries", "audit", "credentials", "read_policy", "read_marks", "reading_privacy", "output_hiding", "ai_reads", "scheduled", "wa_scheduled"}
	NoUpdateTables = []string{"messages", "message_events", "media", "media_failures", "transcripts", "transcript_failures",
		"chat_summaries", "audit", "read_policy", "read_marks", "reading_privacy", "output_hiding", "ai_reads", "wa_scheduled"}
)

func allSchema() []string {
	s := append([]string{}, schema...)
	for _, t := range NoDeleteTables {
		s = append(s, noDelete(t))
	}
	for _, t := range NoUpdateTables {
		s = append(s, noUpdate(t))
	}
	return s
}

// DB is the open store.
type DB struct {
	*sql.DB         // writer: one connection, so writes are serialized
	Read    *sql.DB // readers (query_only); used by the read tools
	Session *sql.DB // whatsmeow's session tables (foreign keys on)
	path    string
	hexKey  string
}

// ErrNoStore means the store file does not exist yet.
var ErrNoStore = errors.New("store does not exist")

// ErrWrongKey means the file exists but cannot be opened with this key (wrong
// key, not encrypted, or corrupt).
var ErrWrongKey = errors.New("store cannot be decrypted with the key from the keychain (wrong key, not an encrypted store, or corrupt)")

// DBKey derives the 64-byte AES-256-XTS key from the master key.
func DBKey(master []byte) (string, error) {
	k, err := seal.Derive(master, "db v1", 64)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(k), nil
}

func uri(path string, extra string) string {
	return "file:" + filepath.ToSlash(path) + "?vfs=xts" + extra
}

func opener(hexKey string, pragmas ...string) func(*sqlite3.Conn) error {
	return func(c *sqlite3.Conn) error {
		// The key is set by PRAGMA, never put in a file name.
		if err := c.Exec("PRAGMA hexkey='" + hexKey + "'"); err != nil {
			return err
		}
		for _, p := range pragmas {
			if err := c.Exec(p); err != nil {
				return err
			}
		}
		if err := c.CreateFunction("hy_fold", 1, sqlite3.DETERMINISTIC|sqlite3.INNOCUOUS, foldSQL); err != nil {
			return err
		}
		return fts5.Register(c)
	}
}

// foldSQL is hy_fold(text): the folding the search index uses
// (policy.Fold: case, accents and the Turkish İ/I/ı), for text that is not
// in the index, such as voice transcripts. SQLite's own lower() and LIKE
// fold ASCII letters only. NULL stays NULL.
func foldSQL(ctx sqlite3.Context, arg ...sqlite3.Value) {
	if arg[0].Type() == sqlite3.NULL {
		ctx.ResultNull()
		return
	}
	ctx.ResultText(policy.Fold(arg[0].Text()))
}

// journal_size_limit: a history load writes large transactions and the WAL
// file grew to tens of megabytes and stayed that size; SQLite cuts it back to
// 16 MB when it starts the WAL over after a checkpoint (DB.Checkpoint).
var basePragmas = []string{"PRAGMA busy_timeout=15000", "PRAGMA temp_store=memory", "PRAGMA journal_mode=WAL", "PRAGMA synchronous=FULL", "PRAGMA journal_size_limit=16777216"}

// readCache is each read connection's page cache: 8 MB instead of SQLite's
// 2 MB, so the window's and the assistant's repeated reads find their pages
// decrypted already. Four read connections: at most 32 MB.
const readCache = "PRAGMA cache_size=-8192"

// ErrEmptyStore means the store file exists but holds no archive: it is
// empty (0 bytes) or has no tables, for example after a disk or sync tool
// cut it short. Such a file never becomes a new archive (BUGS_FOUND 5).
var ErrEmptyStore = errors.New("the store file exists but holds no archive (it is empty or was cut short, for example by a disk or sync tool); nothing was changed and the backups are kept. Restore the newest copy from the backups folder, or move the file away to start a new archive")

// Open opens (create=true: creates) the encrypted store with the master key.
// Only a missing file is created; an existing file that holds no archive is
// refused with ErrEmptyStore.
func Open(path string, master []byte, create bool) (*DB, error) {
	existed := false
	if fi, err := os.Stat(path); err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		if !create {
			return nil, ErrNoStore
		}
	} else {
		existed = true
		if fi.Size() == 0 {
			return nil, ErrEmptyStore
		}
	}
	hexKey, err := DBKey(master)
	if err != nil {
		return nil, err
	}
	w, err := driver.Open(uri(path, "&_txlock=immediate"), opener(hexKey, basePragmas...))
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	var n int
	if err := w.QueryRow(`SELECT COUNT(*) FROM sqlite_master`).Scan(&n); err != nil {
		w.Close()
		if strings.Contains(err.Error(), "not a database") {
			return nil, ErrWrongKey
		}
		return nil, err
	}
	if existed && n == 0 {
		w.Close()
		return nil, ErrEmptyStore
	}
	// all or nothing: a store found damaged halfway is left as it was
	if err := func() error {
		tx, err := w.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, stmt := range allSchema() {
			if _, err := tx.Exec(stmt); err != nil {
				return fmt.Errorf("schema: %w (%s)", err, firstLine(stmt))
			}
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO meta (key, value) VALUES ('schema_version', ?)`, SchemaVersion); err != nil {
			return err
		}
		// The key of the assistant's message numbers (internal/reader
		// pubid.go) exists from the first open on, so reading never has to
		// write it: a first read while another connection holds the write
		// lock would fail.
		if err := initMessageIDKey(tx); err != nil {
			return err
		}
		// messages archived before read state was kept count as read
		if err := initReadState(context.Background(), tx); err != nil {
			return err
		}
		if err := oneActiveCredential(context.Background(), tx); err != nil {
			return fmt.Errorf("credentials: %w", err)
		}
		return tx.Commit()
	}(); err != nil {
		w.Close()
		return nil, err
	}
	r, err := driver.Open(uri(path, ""), opener(hexKey, "PRAGMA busy_timeout=10000", "PRAGMA temp_store=memory", "PRAGMA query_only=1", readCache))
	if err != nil {
		w.Close()
		return nil, err
	}
	// All four stay open between calls (database/sql keeps 2 by default): a
	// connection opened again starts with an empty page cache.
	r.SetMaxOpenConns(4)
	r.SetMaxIdleConns(4)
	s, err := driver.Open(uri(path, "&_txlock=immediate"), opener(hexKey, append(append([]string{}, basePragmas...), "PRAGMA foreign_keys=1")...))
	if err != nil {
		w.Close()
		r.Close()
		return nil, err
	}
	s.SetMaxOpenConns(2)
	return &DB{DB: w, Read: r, Session: s, path: path, hexKey: hexKey}, nil
}

// Checkpoint copies what the WAL holds into the store file without waiting
// for anyone (PASSIVE): readers and the writer go on. Called when the daemon
// is idle after a history load; the next write then starts the WAL over and
// journal_size_limit cuts the file back.
func (db *DB) Checkpoint(ctx context.Context) error {
	_, err := db.ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`)
	return err
}

// KVMessageIDKey is the kv row holding the hex key of the assistant's
// message numbers (internal/reader pubid.go).
const KVMessageIDKey = "message_id_key"

func initMessageIDKey(w *sql.Tx) error {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return err
	}
	_, err := w.Exec(`INSERT OR IGNORE INTO kv (key, value) VALUES (?, ?)`, KVMessageIDKey, hex.EncodeToString(k))
	return err
}

// MetaResetWait marks that the next enrolled credential approves nothing for
// the waiting period after an offline reset. MetaResetAfter holds the highest
// credential row id at the newest reset: the first credential enrolled with
// a higher id waits.
const (
	MetaResetWait  = "credential_reset_wait"
	MetaResetAfter = "credential_reset_after_id"
)

// oneActiveCredential makes the store refuse a second active credential.
// A store in which two are already active (possible before this
// rule existed, through two enrolments at once) fails closed: all of them
// are retired, the audit says why, and the next credential waits as after an
// offline reset.
func oneActiveCredential(ctx context.Context, tx *sql.Tx) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM credentials WHERE retired_at IS NULL`).Scan(&n); err != nil {
		return err
	}
	if n > 1 {
		now := time.Now().Unix()
		if _, err := tx.ExecContext(ctx, `UPDATE credentials SET retired_at = ?, retired_why = 'more than one credential was active' WHERE retired_at IS NULL`, now); err != nil {
			return err
		}
		if err := SetMeta(ctx, tx, MetaResetWait, "1"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, (SELECT CAST(COALESCE(MAX(id), 0) AS TEXT) FROM credentials))
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, MetaResetAfter); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO audit (at, kind, detail) VALUES (?, 'credential.reset', ?)`, now,
			fmt.Sprintf(`{"retired":%d,"reason":"more than one credential was active; all were retired"}`, n)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS credentials_one_active ON credentials ((retired_at IS NULL)) WHERE retired_at IS NULL`); err != nil {
		return err
	}
	return nil
}

// Close closes all pools.
func (db *DB) Close() error {
	e1 := db.Session.Close()
	e2 := db.Read.Close()
	e3 := db.DB.Close()
	return errors.Join(e1, e2, e3)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// Backup writes a consistent, encrypted snapshot with VACUUM INTO on its own
// connection, so live writes are not blocked (WAL). It never overwrites an
// existing file.
func Backup(ctx context.Context, db *DB, dest string) error {
	if _, err := os.Stat(dest); err == nil {
		return fmt.Errorf("backup %s already exists", filepath.Base(dest))
	}
	b, err := driver.Open(uri(db.path, ""), opener(db.hexKey, "PRAGMA busy_timeout=15000", "PRAGMA temp_store=memory"))
	if err != nil {
		return err
	}
	defer b.Close()
	b.SetMaxOpenConns(1)
	_, err = b.ExecContext(ctx, `VACUUM INTO ?`, uri(dest, "&hexkey="+db.hexKey))
	return err
}

// BackupName reports whether name is a daily backup copy
// (archive-YYYY-MM-DD.db, written by the daemon's backup loop).
func BackupName(name string) bool {
	if len(name) != len("archive-2006-01-02.db") || !strings.HasPrefix(name, "archive-") || !strings.HasSuffix(name, ".db") {
		return false
	}
	_, err := time.Parse("2006-01-02", name[len("archive-"):len("archive-")+10])
	return err == nil
}

// Messages counts the archived messages in the store.
func (db *DB) Messages(ctx context.Context) (int64, error) {
	var n int64
	err := db.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages`).Scan(&n)
	return n, err
}

// BackupMessages counts the archived messages in a backup copy, opened
// read-only with the store's key.
func (db *DB) BackupMessages(ctx context.Context, path string) (int64, error) {
	b, err := driver.Open(uri(path, "&mode=ro"), opener(db.hexKey, "PRAGMA query_only=1"))
	if err != nil {
		return 0, err
	}
	defer b.Close()
	var n int64
	err = b.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages`).Scan(&n)
	return n, err
}

// Shrunk compares the store with the readable backup copies in dir.
// Archive rows are never deleted, so a backup holding more messages than
// the store means the store file was cut short or replaced (BUGS_FOUND 5).
// It returns the name of the copy with the most messages and both counts,
// or an empty name when the store holds at least as many as every readable
// copy (or there is none); backup is then the largest count found.
func (db *DB) Shrunk(ctx context.Context, dir string) (name string, live, backup int64, err error) {
	live, err = db.Messages(ctx)
	if err != nil {
		return "", 0, 0, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", live, 0, nil
		}
		return "", live, 0, err
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && BackupName(e.Name()) {
			files = append(files, e.Name())
		}
	}
	// Names come from the wall clock, so a copy written while the clock was
	// set into the future sorts as the newest for good. Compared are the
	// newest readable copy dated today or earlier (a damaged one is skipped,
	// at most three are tried, as before) and every copy dated after today:
	// only a wrong clock makes those, and they are few. The copy with the
	// most messages decides. Usually one copy is opened, so the start stays
	// quick on a large archive.
	today := time.Now().Format("2006-01-02")
	best, most := "", int64(-1)
	// Counting a copy opens and reads it whole; on a busy disk that took
	// minutes at every start. A count is remembered by the copy's name, size
	// and time: a copy that changed in any of them, or is not remembered, is
	// counted again, so the check stays as strong as before.
	known := db.backupCounts(ctx)
	seen := map[string]backupCount{}
	count := func(f string) bool {
		n, ok := int64(0), false
		var mark backupCount
		if st, err := os.Stat(filepath.Join(dir, f)); err == nil && st.Mode().IsRegular() {
			mark = backupCount{Size: st.Size(), Mod: st.ModTime().UnixNano()}
			if k, hit := known[f]; hit && k.Size == mark.Size && k.Mod == mark.Mod {
				n, ok = k.N, true
			}
		}
		if !ok {
			var err error
			if n, err = db.BackupMessages(ctx, filepath.Join(dir, f)); err != nil {
				return false
			}
		}
		if mark.Mod != 0 {
			mark.N = n
			seen[f] = mark
		}
		if n > most {
			best, most = f, n
		}
		return true
	}
	defer func() {
		// remembered only for a store that passed: a smaller store is left
		// exactly as it was found
		if err == nil && name == "" {
			db.keepBackupCounts(ctx, known, seen)
		}
	}()
	past, future := 0, 0
	for i := len(files) - 1; i >= 0; i-- {
		if files[i][len("archive-"):len("archive-")+10] > today {
			if future < maxFutureCopies {
				future++
				count(files[i])
			}
			continue
		}
		if past >= 3 {
			break
		}
		past++
		if count(files[i]) {
			past = 3 // the newest readable one is enough
		}
	}
	if most < 0 {
		return "", live, 0, nil
	}
	if most > live {
		return best, live, most, nil
	}
	return "", live, most, nil
}

// maxFutureCopies caps the future-dated copies Shrunk opens.
const maxFutureCopies = 16

// backupCountsKey is the meta row that remembers backup counts (Shrunk).
const backupCountsKey = "backup_counts"

// backupCount is one remembered count: the copy's size and time when it was
// counted, and its number of messages.
type backupCount struct {
	Size int64 `json:"size"`
	Mod  int64 `json:"mod"`
	N    int64 `json:"n"`
}

func (db *DB) backupCounts(ctx context.Context) map[string]backupCount {
	m := map[string]backupCount{}
	if v := GetMeta(ctx, db.Read, backupCountsKey); v != "" {
		if json.Unmarshal([]byte(v), &m) != nil {
			return map[string]backupCount{}
		}
	}
	return m
}

// keepBackupCounts writes the counts Shrunk used, if they changed. Only
// copies looked at this time are kept, so the row does not grow for ever.
func (db *DB) keepBackupCounts(ctx context.Context, known, seen map[string]backupCount) {
	if maps.Equal(known, seen) {
		return
	}
	b, err := json.Marshal(seen)
	if err != nil {
		return
	}
	_ = SetMeta(ctx, db.DB, backupCountsKey, string(b))
}

// OpenBackup opens a backup copy read-only (for restore checks and tests).
func OpenBackup(path string, master []byte) (*sql.DB, error) {
	hexKey, err := DBKey(master)
	if err != nil {
		return nil, err
	}
	return driver.Open(uri(path, "&mode=ro"), opener(hexKey, "PRAGMA query_only=1"))
}

// Placeholders returns "?,?,?" for n values ("NULL" for none, which matches nothing).
func Placeholders(n int) string {
	if n <= 0 {
		return "NULL"
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// StrArgs converts strings to query arguments.
func StrArgs(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}
