package archive

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"halyard/internal/policy"
	"halyard/internal/policy/rule"
)

// Message is one archived message.
type Message struct {
	ChatJID    string
	MsgID      string
	SenderJID  string
	SenderName string
	FromMe     bool
	TS         time.Time
	Kind       string
	Body       string
	MediaMime  string
	MediaName  string
	MediaSize  int64
	QuotedID   string
	Source     string // live, history, ondemand
	Raw        []byte
}

// InsertMessage stores m if it is not already archived. It returns the row id
// and whether a new row was written.
func InsertMessage(ctx context.Context, tx *sql.Tx, m *Message) (int64, bool, error) {
	mm := *m // hosted JIDs are stored in their ordinary form
	mm.ChatJID, mm.SenderJID = rule.Normalize(m.ChatJID), rule.Normalize(m.SenderJID)
	m = &mm
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO messages
		(chat_jid, msg_id, sender_jid, sender_name, from_me, ts, kind, body, media_mime, media_name, media_size, quoted_id, source, raw, inserted_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.ChatJID, m.MsgID, nullStr(m.SenderJID), nullStr(m.SenderName), b2i(m.FromMe), m.TS.Unix(), m.Kind,
		nullStr(m.Body), nullStr(m.MediaMime), nullStr(m.MediaName), nullInt(m.MediaSize), nullStr(m.QuotedID),
		m.Source, m.Raw, time.Now().Unix())
	if err != nil {
		return 0, false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		var rid int64
		err := tx.QueryRowContext(ctx, `SELECT rid FROM messages WHERE chat_jid = ? AND msg_id = ?`, m.ChatJID, m.MsgID).Scan(&rid)
		return rid, false, err
	}
	rid, err := res.LastInsertId()
	if err != nil {
		return 0, true, err
	}
	ft := policy.Fold(strings.TrimSpace(m.Body + " " + m.MediaName + " " + m.SenderName))
	if ft != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO msg_fts (rowid, t) VALUES (?, ?)`, rid, ft); err != nil {
			return rid, true, fmt.Errorf("fts: %w", err)
		}
	}
	// an edit can arrive before its message (history, redelivery): index it
	// now that the message is here (BUGS_FOUND 8)
	if err := indexEdit(ctx, tx, rid, m.ChatJID, m.MsgID, m.SenderJID, m.FromMe); err != nil {
		return rid, true, fmt.Errorf("fts: %w", err)
	}
	return rid, true, nil
}

// indexEdit puts the current edited text of message rid into the search
// index (negative rowid = "edited text of message rid"). The current text is
// the newest edit by the original sender by the edit's own time, not by
// arrival (BUGS_FOUND 6 and 8). Edits stored under the linked phone or LID
// form of the chat count too.
func indexEdit(ctx context.Context, tx *sql.Tx, rid int64, chat, msgID, sender string, fromMe bool) error {
	rows, err := tx.QueryContext(ctx, `SELECT COALESCE(body,''), COALESCE(actor_jid,'') FROM message_events
		WHERE kind = 'edit' AND target_id = ? AND (chat_jid = ? OR chat_jid IN (SELECT pn FROM jid_links WHERE lid = ?) OR chat_jid IN (SELECT lid FROM jid_links WHERE pn = ?))
		ORDER BY COALESCE(ts, 0) DESC, eid DESC`, msgID, chat, chat, chat)
	if err != nil {
		return err
	}
	type edit struct{ body, actor string }
	var edits []edit
	for rows.Next() {
		var e edit
		if rows.Scan(&e.body, &e.actor) == nil {
			edits = append(edits, e)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, e := range edits {
		if e.body == "" || !SameActor(ctx, tx, sender, e.actor, fromMe) {
			continue
		}
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO msg_fts (rowid, t) VALUES (?, ?)`, -rid, policy.Fold(e.body))
		return err
	}
	return nil
}

// Event is an edit, revoke, reaction or a phone-side deletion request. Events
// are recorded, never applied.
type Event struct {
	ChatJID    string
	EventMsgID string
	TargetID   string
	Kind       string // edit, revoke, reaction, delete_for_me, clear_chat, delete_chat, undecryptable, ...
	ActorJID   string
	TS         time.Time
	Body       string
	Raw        []byte
	Source     string
}

func InsertEvent(ctx context.Context, tx *sql.Tx, e *Event) error {
	ee := *e
	ee.ChatJID, ee.ActorJID = rule.Normalize(e.ChatJID), rule.Normalize(e.ActorJID)
	e = &ee
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO message_events
		(chat_jid, event_msg_id, target_id, kind, actor_jid, ts, body, raw, source, inserted_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`,
		nullStr(e.ChatJID), nullStr(e.EventMsgID), nullStr(e.TargetID), e.Kind, nullStr(e.ActorJID),
		e.TS.Unix(), nullStr(e.Body), e.Raw, nullStr(e.Source), time.Now().Unix())
	if err == nil && e.Kind == "edit" && e.Body != "" {
		// Make the edited text searchable too, pointing at the original
		// message. The target may be stored under the linked LID/phone JID.
		// Only edits made by the original sender are indexed; if the message
		// is not stored yet, InsertMessage indexes the edit when it comes.
		var rid int64
		var chat string
		var sender sql.NullString
		var fromMe int
		q := `SELECT rid, chat_jid, sender_jid, from_me FROM messages WHERE msg_id = ? AND (chat_jid = ? OR chat_jid IN (SELECT pn FROM jid_links WHERE lid = ?) OR chat_jid IN (SELECT lid FROM jid_links WHERE pn = ?)) ORDER BY rid LIMIT 1`
		if tx.QueryRowContext(ctx, q, e.TargetID, e.ChatJID, e.ChatJID, e.ChatJID).Scan(&rid, &chat, &sender, &fromMe) == nil {
			_ = indexEdit(ctx, tx, rid, chat, e.TargetID, sender.String, fromMe == 1)
		}
	}
	return err
}

// SameActor reports whether actor is the message sender (LID and phone forms
// are treated as equal). An empty actor is accepted.
func SameActor(ctx context.Context, q queryer, sender, actor string, fromMe bool) bool {
	if actor == "" || actor == sender {
		return true
	}
	var a, b string
	_ = q.QueryRowContext(ctx, `SELECT COALESCE((SELECT pn FROM jid_links WHERE lid = ?), ?), COALESCE((SELECT pn FROM jid_links WHERE lid = ?), ?)`, sender, sender, actor, actor).Scan(&a, &b)
	return a != "" && a == b
}

// UpsertChat records or renames a chat. Chats are never deleted.
func UpsertChat(ctx context.Context, ex execer, jid, name string, isGroup bool, source string) error {
	jid = rule.Normalize(jid)
	if name == "" {
		_, err := ex.ExecContext(ctx, `INSERT OR IGNORE INTO chats (jid, is_group, updated_at) VALUES (?,?,?)`, jid, b2i(isGroup), time.Now().Unix())
		return err
	}
	_, err := ex.ExecContext(ctx, `INSERT INTO chats (jid, name, is_group, name_source, updated_at) VALUES (?,?,?,?,?)
		ON CONFLICT(jid) DO UPDATE SET name = excluded.name, name_source = excluded.name_source, updated_at = excluded.updated_at,
		is_group = MAX(chats.is_group, excluded.is_group)`,
		jid, name, b2i(isGroup), source, time.Now().Unix())
	return err
}

func UpsertName(ctx context.Context, ex execer, jid, full, first, push, business string) error {
	jid = rule.Normalize(jid)
	_, err := ex.ExecContext(ctx, `INSERT INTO names (jid, full_name, first_name, push_name, business_name, updated_at) VALUES (?,?,?,?,?,?)
		ON CONFLICT(jid) DO UPDATE SET
			full_name = COALESCE(NULLIF(excluded.full_name, ''), names.full_name),
			first_name = COALESCE(NULLIF(excluded.first_name, ''), names.first_name),
			push_name = COALESCE(NULLIF(excluded.push_name, ''), names.push_name),
			business_name = COALESCE(NULLIF(excluded.business_name, ''), names.business_name),
			updated_at = excluded.updated_at`,
		jid, full, first, push, business, time.Now().Unix())
	return err
}

func LinkJIDs(ctx context.Context, ex execer, lid, pn string) error {
	if lid == "" || pn == "" {
		return nil
	}
	lid, pn = rule.Normalize(lid), rule.Normalize(pn)
	_, err := ex.ExecContext(ctx, `INSERT INTO jid_links (lid, pn) VALUES (?, ?) ON CONFLICT(lid) DO UPDATE SET pn = excluded.pn`, lid, pn)
	return err
}

func InsertMedia(ctx context.Context, ex execer, chat, msgID, path, mime string, size int64) error {
	_, err := ex.ExecContext(ctx, `INSERT OR IGNORE INTO media (chat_jid, msg_id, path, mime, size, downloaded_at) VALUES (?,?,?,?,?,?)`,
		chat, msgID, path, nullStr(mime), size, time.Now().Unix())
	return err
}

func MediaFailure(ctx context.Context, ex execer, chat, msgID, errText string) error {
	_, err := ex.ExecContext(ctx, `INSERT INTO media_failures (chat_jid, msg_id, error, at) VALUES (?,?,?,?)`, chat, msgID, errText, time.Now().Unix())
	return err
}

func SetMeta(ctx context.Context, ex execer, key, value string) error {
	_, err := ex.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func GetMeta(ctx context.Context, q queryer, key string) string {
	var v sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v); err != nil {
		return ""
	}
	return v.String
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullInt(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// InsertTranscript stores the local transcription of a voice message once.
func InsertTranscript(ctx context.Context, ex execer, chat, msgID, text, language, model string) error {
	_, err := ex.ExecContext(ctx, `INSERT OR IGNORE INTO transcripts (chat_jid, msg_id, text, language, model, created_at) VALUES (?,?,?,?,?,?)`,
		chat, msgID, text, nullStr(language), nullStr(model), time.Now().Unix())
	return err
}
