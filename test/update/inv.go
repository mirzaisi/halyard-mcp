//go:build windows

package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/vfs/xts"

	"halyard/internal/archive"
	"halyard/internal/keystore"
)

// Inv is a full inventory of a home taken while no program of it runs:
// every table's rows (a digest of each), every file with its hash, the
// store's integrity check.
type Inv struct {
	Tables    map[string]*Table `json:"tables"`
	Files     map[string]File   `json:"files"`
	Integrity string            `json:"integrity"`
	// Meta and AuditKinds are kept readable for the report.
	Meta       map[string]string `json:"meta"`
	AuditKinds map[string]int    `json:"audit_kinds"`
}

type Table struct {
	Count int               `json:"count"`
	Rows  map[string]string `json:"rows"`           // row key -> digest of every column
	Info  map[string]string `json:"info,omitempty"` // row key -> audit kind, meta key, a place, a scheduled state
}

type File struct {
	Size int64  `json:"size"`
	Sum  string `json:"sha256"`
}

// masterKey reads the home's key from the keychain the way the daemon does,
// never creating one (the store exists).
func masterKey(h *Home) ([]byte, error) {
	return keystore.MasterKeyFor(keystore.OS{}, keystore.Install{IDFile: h.P.InstallIDFile, LegacyID: h.P.InstanceID}, true)
}

// Inventory copies the store (with its WAL) into a temporary folder and
// reads the copy, so the home's own files are never opened for writing.
func Inventory(h *Home) (*Inv, error) {
	if h.run != nil && h.run.Running() {
		return nil, fmt.Errorf("inventory while %s runs", h.run.Name)
	}
	inv := &Inv{Tables: map[string]*Table{}, Files: map[string]File{}, Meta: map[string]string{}, AuditKinds: map[string]int{}}
	if err := filepath.WalkDir(h.Dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(h.Dir, p)
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "bin/") || rel == "stop" {
			return nil
		}
		f, err := hashFile(p)
		if err != nil {
			return err
		}
		inv.Files[rel] = f
		return nil
	}); err != nil {
		return nil, err
	}
	if _, err := os.Stat(h.P.Store); err != nil {
		inv.Integrity = "no store"
		return inv, nil
	}
	tmp, err := os.MkdirTemp(filepath.Join(scratch, "tmp"), "inv-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	for _, s := range []string{"", "-wal"} {
		if _, err := os.Stat(h.P.Store + s); err == nil {
			if err := copyFile(h.P.Store+s, filepath.Join(tmp, "store.db"+s)); err != nil {
				return nil, err
			}
		}
	}
	key, err := masterKey(h)
	if err != nil {
		return nil, err
	}
	hexKey, err := archive.DBKey(key)
	if err != nil {
		return nil, err
	}
	db, err := driver.Open("file:"+filepath.ToSlash(filepath.Join(tmp, "store.db"))+"?vfs=xts", func(c *sqlite3.Conn) error {
		return c.Exec("PRAGMA hexkey='" + hexKey + "'")
	})
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&inv.Integrity); err != nil {
		inv.Integrity = "cannot check: " + err.Error()
		return inv, nil
	}
	rows, err := db.Query(`SELECT type, name, COALESCE(sql,'') FROM sqlite_master ORDER BY name`)
	if err != nil {
		return nil, err
	}
	type obj struct{ typ, name, sql string }
	var objs []obj
	for rows.Next() {
		var o obj
		if err := rows.Scan(&o.typ, &o.name, &o.sql); err != nil {
			rows.Close()
			return nil, err
		}
		objs = append(objs, o)
	}
	rows.Close()
	schema := &Table{Rows: map[string]string{}, Info: map[string]string{}}
	for _, o := range objs {
		schema.Rows[o.typ+" "+o.name] = digest([]any{o.sql})
	}
	schema.Count = len(schema.Rows)
	inv.Tables["(schema)"] = schema
	for _, o := range objs {
		if o.typ != "table" || strings.Contains(strings.ToUpper(o.sql), "CREATE VIRTUAL TABLE") {
			continue
		}
		t, err := readTable(db, o.name, strings.Contains(strings.ToUpper(o.sql), "WITHOUT ROWID"))
		if err != nil {
			return nil, fmt.Errorf("table %s: %w", o.name, err)
		}
		inv.Tables[o.name] = t
	}
	if t := inv.Tables["meta"]; t != nil {
		for k, v := range t.Info {
			inv.Meta[k] = v
		}
	}
	if t := inv.Tables["audit"]; t != nil {
		for _, kind := range t.Info {
			inv.AuditKinds[kind]++
		}
	}
	return inv, nil
}

func quote(n string) string { return `"` + strings.ReplaceAll(n, `"`, `""`) + `"` }

func readTable(db *sql.DB, name string, noRowid bool) (*Table, error) {
	cols, err := columns(db, name)
	if err != nil {
		return nil, err
	}
	q := "SELECT rowid, * FROM " + quote(name)
	if noRowid {
		q = "SELECT * FROM " + quote(name)
	}
	rows, err := db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	t := &Table{Rows: map[string]string{}, Info: map[string]string{}}
	n := len(cols)
	if !noRowid {
		n++
	}
	for rows.Next() {
		vals := make([]any, n)
		ptrs := make([]any, n)
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		var key string
		data := vals
		if noRowid {
			key = digest(vals)[:24]
		} else {
			key = fmt.Sprint(vals[0])
			data = vals[1:]
		}
		t.Rows[key] = digest(data)
		switch name {
		case "audit":
			for i, c := range cols {
				if c == "kind" {
					t.Info[key] = fmt.Sprint(asText(data[i]))
				}
			}
		case "meta":
			for i, c := range cols {
				if c == "key" {
					t.Info[key] = fmt.Sprint(asText(data[i]))
				}
			}
		case "kv":
			for i, c := range cols {
				if c == "key" {
					t.Info[key] = fmt.Sprint(asText(data[i]))
				}
			}
		case "client_cursor", "chat_cursor", "scheduled":
			// a place in a chat (its message row id), a scheduled state
			want := map[string]string{"client_cursor": "rid", "chat_cursor": "rid", "scheduled": "state"}[name]
			for i, c := range cols {
				if c == want {
					t.Info[key] = fmt.Sprint(asText(data[i]))
				}
			}
		}
	}
	t.Count = len(t.Rows)
	return t, rows.Err()
}

func columns(db *sql.DB, name string) ([]string, error) {
	rows, err := db.Query("SELECT name FROM pragma_table_info(?)", name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func asText(v any) any {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return v
}

// digest is a SHA-256 over a typed, length-prefixed encoding of the values.
func digest(vals []any) string {
	h := sha256.New()
	put := func(tag byte, b []byte) {
		var l [9]byte
		l[0] = tag
		binary.BigEndian.PutUint64(l[1:], uint64(len(b)))
		h.Write(l[:])
		h.Write(b)
	}
	for _, v := range vals {
		switch x := v.(type) {
		case nil:
			put('n', nil)
		case int64:
			var b [8]byte
			binary.BigEndian.PutUint64(b[:], uint64(x))
			put('i', b[:])
		case float64:
			var b [8]byte
			binary.BigEndian.PutUint64(b[:], math.Float64bits(x))
			put('f', b[:])
		case string:
			put('s', []byte(x))
		case []byte:
			put('b', x)
		case bool:
			if x {
				put('t', nil)
			} else {
				put('F', nil)
			}
		default:
			put('?', []byte(fmt.Sprint(x)))
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func hashFile(p string) (File, error) {
	f, err := os.Open(p)
	if err != nil {
		return File{}, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return File{}, err
	}
	return File{Size: n, Sum: hex.EncodeToString(h.Sum(nil))}, nil
}

// prefixSum is the hash of a file's first n bytes (an appended log keeps
// its old content as a prefix).
func prefixSum(p string, n int64) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.CopyN(h, f, n); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Diff is what changed between two inventories of the same home.
type Diff struct {
	Removed  []string       `json:"removed"`  // rows or files that are gone: never allowed
	Changed  []string       `json:"changed"`  // rows or files that differ
	Added    map[string]int `json:"added"`    // new rows per table, new files per folder
	Allowed  []string       `json:"allowed"`  // differences named and justified
	Problems []string       `json:"problems"` // differences nobody named
}

func (d *Diff) OK() bool { return len(d.Problems) == 0 }

// Allowances name the differences an update may make, each with its
// reason. Anything else is a problem.
type Allowances struct {
	// tables whose rows may be added (with the reason)
	AddRows map[string]string
	// meta keys that may change or appear
	MetaKeys map[string]string
	// schema objects that may appear
	NewSchema map[string]string
	// files (slash paths, prefix match) that may appear, change or go
	FileAdd, FileChange, FileGone map[string]string
	// tables that may change in any way (a search index)
	Index map[string]string
	// Session, when set, allows the WhatsApp library's own tables to appear
	// (with this reason): a store only the data maker had opened.
	Session string
}

func baseAllowances() Allowances {
	return Allowances{
		AddRows: map[string]string{
			"audit":                         "append-only audit table: the new rows (kinds listed) record what the programs did after the update",
			"ai_reads":                      "one row per chat an AI read (the reads made after the update)",
			"read_marks":                    "a read moved an AI's place in a chat (wa_read new_only, wa_mark_checked)",
			"scheduled":                     "the new Send later table",
			"client_cursor":                 "an AI app's first place in a chat (a read after the update)",
			"chat_cursor":                   "a first place in a chat (a read after the update)",
			"chat_summaries":                "a summary saved by the AI after the update",
			"chat_fullread":                 "a full read from the start that the AI began after the update",
			"sqlite_sequence":               "row counters of tables that got rows",
			"messages":                      "only the archive copy of a message sent after the update",
			"whatsmeow_device":              "",
			"read_policy":                   "a list change made after the update",
			"reading_privacy":               "a switch made after the update",
			"output_hiding":                 "a switch made after the update",
			"history_queue":                 "",
			"names":                         "",
			"chats":                         "",
			"messages_fts_data":             "search index",
			"messages_fts_idx":              "search index",
			"messages_fts_docsize":          "search index",
			"messages_fts_content":          "search index",
			"messages_fts_config":           "search index",
			"message_events":                "",
			"media":                         "",
			"jid_links":                     "",
			"transcripts":                   "",
			"media_failures":                "",
			"transcript_failures":           "",
			"credentials":                   "",
			"whatsmeow_identity_keys":       "",
			"whatsmeow_pre_keys":            "",
			"whatsmeow_sessions":            "",
			"whatsmeow_sender_keys":         "",
			"whatsmeow_app_state_sync_keys": "",
		},
		MetaKeys: map[string]string{
			"backup_counts":  "the start's backup check remembers each copy's message count by name, size and time (archive.Shrunk); a new copy or another time changes it",
			"last_backup":    "the daily backup loop wrote a copy",
			"state_at":       "when the connection state last changed (runtime state)",
			"daemon_started": "when the daemon last started (runtime state)",
			"heartbeat":      "the daemon's once-a-minute sign of life (runtime state)",
			"state":          "the connection state word the daemon keeps of itself (starting, needs pairing), written at each start",
			"state_detail":   "the sentence that goes with that state, written at each start",
		},
		NewSchema: map[string]string{
			"table scheduled":                    "Send later table of the new version (CREATE TABLE IF NOT EXISTS at the first open)",
			"index scheduled_state":              "its index",
			"index sqlite_autoindex_scheduled_1": "the index SQLite makes for its primary key",
			"trigger scheduled_no_delete":        "append-only: rows of scheduled are never deleted",
			// WhatsApp's own scheduling: which message WhatsApp holds for a scheduled one
			"table wa_scheduled":                    "WhatsApp's id of a message handed to its own scheduling (CREATE TABLE IF NOT EXISTS at the first open)",
			"index wa_scheduled_wa_id":              "its index",
			"index sqlite_autoindex_wa_scheduled_1": "the index SQLite makes for its primary key",
			"index sqlite_autoindex_wa_scheduled_2": "the index SQLite makes for its unique column",
			"trigger wa_scheduled_no_delete":        "append-only: rows of wa_scheduled are never deleted",
			"trigger wa_scheduled_no_update":        "append-only: rows of wa_scheduled are never changed",
		},
		FileAdd: map[string]string{
			"data/logs/":    "a new daily log file",
			"data/backups/": "the daily backup copy of the day",
			"data/update/":  "the update check's state file",
		},
		FileChange: map[string]string{
			"data/logs/":              "logs only grow (checked: the old content is the start of the new file)",
			"data/update/update.json": "the update check's state, written by the daemon",
		},
		FileGone: map[string]string{
			"data/tmp/":                   "decrypted leftovers of an interrupted run, removed at every start (by design)",
			"data/open/":                  "decrypted files opened for the person, removed at every start (by design)",
			"data/update/update.json.new": "a half-written state file",
		},
		Index: map[string]string{},
	}
}

func hasPrefixIn(m map[string]string, s string) (string, bool) {
	for k, v := range m {
		if s == k || (strings.HasSuffix(k, "/") && strings.HasPrefix(s, k)) {
			return v, true
		}
	}
	return "", false
}

// Compare lists every difference from a to b, with the home of b on disk
// for the log check, and sorts them into allowed and problems.
func Compare(a, b *Inv, homeB string, al Allowances) *Diff {
	d := &Diff{Added: map[string]int{}}
	if b.Integrity != "ok" {
		d.Problems = append(d.Problems, "integrity check after: "+b.Integrity)
	}
	names := map[string]bool{}
	for n := range a.Tables {
		names[n] = true
	}
	for n := range b.Tables {
		names[n] = true
	}
	var sorted []string
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	for _, n := range sorted {
		ta, tb := a.Tables[n], b.Tables[n]
		if ta == nil {
			ta = &Table{Rows: map[string]string{}}
		}
		if tb == nil {
			if len(ta.Rows) > 0 {
				d.Removed = append(d.Removed, "table "+n)
				d.Problems = append(d.Problems, fmt.Sprintf("table %s is gone (%d rows)", n, len(ta.Rows)))
			}
			continue
		}
		var gone, changed []string
		for k, v := range ta.Rows {
			w, ok := tb.Rows[k]
			switch {
			case !ok:
				gone = append(gone, k)
			case v != w:
				changed = append(changed, k)
			}
		}
		added := 0
		var addedInfo []string
		for k := range tb.Rows {
			if _, ok := ta.Rows[k]; !ok {
				added++
				if tb.Info != nil && tb.Info[k] != "" {
					addedInfo = append(addedInfo, tb.Info[k])
				}
			}
		}
		sort.Strings(gone)
		sort.Strings(changed)
		isIndex := strings.Contains(n, "_fts_")
		for _, k := range gone {
			what := fmt.Sprintf("%s row %s", n, k)
			d.Removed = append(d.Removed, what)
			switch {
			case n == "(schema)":
				d.Problems = append(d.Problems, "schema object gone: "+k)
			case isIndex:
				d.Allowed = append(d.Allowed, what+" (search index, rebuilt from messages)")
			default:
				d.Problems = append(d.Problems, what+" is gone")
			}
		}
		for _, k := range changed {
			what := fmt.Sprintf("%s row %s", n, k)
			d.Changed = append(d.Changed, what)
			switch {
			case n == "meta":
				key := ta.Info[k]
				if why, ok := al.MetaKeys[key]; ok {
					d.Allowed = append(d.Allowed, fmt.Sprintf("meta %q changed: %s", key, why))
				} else {
					d.Problems = append(d.Problems, fmt.Sprintf("meta %q changed", key))
				}
			case n == "sqlite_sequence":
				d.Allowed = append(d.Allowed, "sqlite_sequence counter moved on (rows were appended)")
			case n == "kv" && ta.Info[k] != "message_id_key":
				d.Allowed = append(d.Allowed, fmt.Sprintf("kv %q changed: what the AI last checked (wa_overview, wa_mark_checked), not message data", ta.Info[k]))
			case n == "chat_fullread":
				d.Allowed = append(d.Allowed, "chat_fullread row "+k+": where a full read from the start stands (the AI read again after the update)")
			case n == "client_cursor" || n == "chat_cursor":
				var ra, rb int64
				_, ea := fmt.Sscan(ta.Info[k], &ra)
				_, eb := fmt.Sscan(tb.Info[k], &rb)
				if ea == nil && eb == nil && rb >= ra {
					d.Allowed = append(d.Allowed, n+" row "+k+": an AI's place in a chat moved forward (a read after the update; it only ever moves forward)")
				} else {
					d.Problems = append(d.Problems, fmt.Sprintf("%s row %s: a place in a chat moved back (%s -> %s)", n, k, ta.Info[k], tb.Info[k]))
				}
			case n == "scheduled" && ta.Info[k] == "scheduled" && tb.Info[k] == "missed":
				// the test home has no linked phone, so the clock's first tick
				// (5 seconds) stops the message; whether it comes before the
				// stop is a matter of speed
				d.Allowed = append(d.Allowed, what+": scheduled -> missed (no phone is linked here, so the clock stops it and keeps it under Missed)")
			case n == "scheduled":
				d.Problems = append(d.Problems, fmt.Sprintf("%s changed: %s -> %s", what, ta.Info[k], tb.Info[k]))
			case isIndex:
				d.Allowed = append(d.Allowed, what+" (search index)")
			default:
				d.Problems = append(d.Problems, what+" changed")
			}
		}
		if added > 0 {
			d.Added[n] = added
			switch {
			case n == "(schema)":
				var newObj []string
				for k := range tb.Rows {
					if _, ok := ta.Rows[k]; !ok {
						newObj = append(newObj, k)
					}
				}
				sort.Strings(newObj)
				for _, o := range newObj {
					if why, ok := al.NewSchema[o]; ok {
						d.Allowed = append(d.Allowed, "new schema object "+o+": "+why)
					} else if al.Session != "" && strings.Contains(o, "whatsmeow_") {
						d.Allowed = append(d.Allowed, "new schema object "+o+": "+al.Session)
					} else {
						d.Problems = append(d.Problems, "new schema object "+o)
					}
				}
			case n == "meta":
				for k := range tb.Rows {
					if _, ok := ta.Rows[k]; ok {
						continue
					}
					key := tb.Info[k]
					if why, ok := al.MetaKeys[key]; ok {
						d.Allowed = append(d.Allowed, fmt.Sprintf("meta %q added: %s", key, why))
					} else {
						d.Problems = append(d.Problems, fmt.Sprintf("meta %q added", key))
					}
				}
			case n == "audit":
				kinds := map[string]int{}
				for _, k := range addedInfo {
					kinds[k]++
				}
				d.Allowed = append(d.Allowed, fmt.Sprintf("audit: %d rows appended %s: %s", added, kindList(kinds), al.AddRows["audit"]))
			default:
				if why, ok := al.AddRows[n]; ok && why != "" {
					d.Allowed = append(d.Allowed, fmt.Sprintf("%s: %d rows added: %s", n, added, why))
				} else {
					d.Problems = append(d.Problems, fmt.Sprintf("%s: %d rows added", n, added))
				}
			}
		}
	}
	var files []string
	for f := range a.Files {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		fa := a.Files[f]
		if isStoreFile(f) {
			continue
		}
		fb, ok := b.Files[f]
		switch {
		case !ok:
			d.Removed = append(d.Removed, "file "+f)
			if why, ok := hasPrefixIn(al.FileGone, f); ok {
				d.Allowed = append(d.Allowed, "file "+f+" removed: "+why)
			} else {
				d.Problems = append(d.Problems, "file "+f+" is gone")
			}
		case fa.Sum != fb.Sum:
			d.Changed = append(d.Changed, "file "+f)
			why, ok := hasPrefixIn(al.FileChange, f)
			if ok && strings.HasPrefix(f, "data/logs/") {
				if fb.Size < fa.Size || prefixSum(filepath.Join(homeB, filepath.FromSlash(f)), fa.Size) != fa.Sum {
					if f == "data/logs/crash.log" {
						d.Allowed = append(d.Allowed, "file "+f+" rotated (kept small at each start by design)")
						continue
					}
					d.Problems = append(d.Problems, "log "+f+" was rewritten, not appended")
					continue
				}
			}
			if ok {
				d.Allowed = append(d.Allowed, "file "+f+" changed: "+why)
			} else {
				d.Problems = append(d.Problems, "file "+f+" changed")
			}
		}
	}
	var newFiles []string
	for f := range b.Files {
		if _, ok := a.Files[f]; !ok && !isStoreFile(f) {
			newFiles = append(newFiles, f)
		}
	}
	sort.Strings(newFiles)
	for _, f := range newFiles {
		dir := f
		if i := strings.LastIndex(f, "/"); i >= 0 {
			dir = f[:i+1]
		}
		d.Added["files "+dir]++
		if why, ok := hasPrefixIn(al.FileAdd, f); ok {
			d.Allowed = append(d.Allowed, "new file "+f+": "+why)
		} else {
			d.Problems = append(d.Problems, "new file "+f)
		}
	}
	return d
}

func isStoreFile(f string) bool {
	return f == "data/store.db" || f == "data/store.db-wal" || f == "data/store.db-shm" || f == "data/daemon.lock"
}

func kindList(m map[string]int) string {
	var ks []string
	for k, v := range m {
		ks = append(ks, fmt.Sprintf("%s x%d", k, v))
	}
	sort.Strings(ks)
	return "(" + strings.Join(ks, ", ") + ")"
}

func writeJSON(path string, v any) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	return os.WriteFile(path, b.Bytes(), 0o600)
}
