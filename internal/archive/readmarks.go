package archive

import (
	"context"
	"database/sql"
	"sort"
	"strings"
)

// Read state (docs/READ_RECEIPTS.md). A received message counts as READ
// unless Halyard knows it is unread, so a count can be too low but is never
// invented. It is unread only when all of these hold:
//
//   - it was archived after this version first opened the store (meta
//     ReadStateFrom): older messages have no known read state and count as
//     read;
//   - it is newer than the chat's read watermark (chat_read). The watermark
//     comes from the history sync, whose conversations say how many of their
//     newest received messages are unread (unreadCount), and from a whole
//     chat marked read on another device;
//   - it has no read mark (read_marks): read on another device by message
//     id ("phone"), or a read receipt this daemon sent after the assistant
//     was shown it ("shown") or after an approved send ("sent");
//   - the owner did not write in that chat after it from the phone (a
//     message sent through Halyard reads nothing and does not count).
//
// read_marks only gets rows added; a watermark only moves forward.

// Read mark sources.
const (
	MarkPhone   = "phone"
	MarkShown   = "shown"
	MarkSent    = "sent"
	MarkHistory = "history"
)

// ReadStateFrom is the meta key holding the highest message row id archived
// before read state was kept. Rows up to it count as read.
const ReadStateFrom = "read_state_from_rid"

// ReadRef is one received message that may be marked read.
type ReadRef struct {
	Chat   string `json:"chat"`   // chat JID as stored
	MsgID  string `json:"msg_id"` // WhatsApp message id
	Sender string `json:"sender"` // sender JID as stored
	RID    int64  `json:"rid"`
	TS     int64  `json:"ts"` // Unix seconds
}

type queryRows interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// initReadState records, once per store, where known read state starts:
// every message already archived counts as read.
func initReadState(ctx context.Context, ex execer) error {
	_, err := ex.ExecContext(ctx, `INSERT OR IGNORE INTO meta (key, value) VALUES (?, (SELECT CAST(COALESCE(MAX(rid), 0) AS TEXT) FROM messages))`, ReadStateFrom)
	return err
}

// ChatForms returns jid and the other forms (phone number or LID) the same
// person's chat may be stored under. A group has only itself.
func ChatForms(ctx context.Context, q queryRows, jid string) []string {
	if jid == "" {
		return nil
	}
	forms := map[string]bool{jid: true}
	if !strings.HasSuffix(jid, "@g.us") {
		rows, err := q.QueryContext(ctx, `SELECT lid FROM jid_links WHERE pn = ? UNION SELECT pn FROM jid_links WHERE lid = ?`, jid, jid)
		if err == nil {
			for rows.Next() {
				var s string
				if rows.Scan(&s) == nil && s != "" {
					forms[s] = true
				}
			}
			rows.Close()
		}
	}
	out := make([]string, 0, len(forms))
	for f := range forms {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// unreadCond selects unread received messages m; %s is the placeholder list
// of the chat's forms (it appears three times). A read mark counts under any
// form: a message stored under both the phone-number and the LID chat is one
// message, and its mark may name either row.
const unreadCond = `m.from_me = 0
	AND m.kind NOT IN (` + PlaceholderKinds + `)
	AND m.rid > COALESCE((SELECT CAST(value AS INTEGER) FROM meta WHERE key = '` + ReadStateFrom + `'), 9223372036854775807)
	AND (m.chat_jid NOT LIKE '%@g.us' OR COALESCE(m.sender_jid, '') != '')
	AND NOT EXISTS (SELECT 1 FROM read_marks rm WHERE rm.chat_jid IN (%s) AND rm.msg_id = m.msg_id)
	AND m.ts > COALESCE((SELECT MAX(c.upto_ts) FROM chat_read c WHERE c.chat_jid IN (%s)), 0)
	AND m.ts > COALESCE((SELECT MAX(o.ts) FROM messages o WHERE o.from_me = 1 AND o.source != 'sent' AND o.chat_jid IN (%s)), 0)`

func condFor(forms []string) (string, []any) {
	ph := Placeholders(len(forms))
	args := append(append(StrArgs(forms), StrArgs(forms)...), StrArgs(forms)...)
	return strings.ReplaceAll(unreadCond, "%s", ph), args
}

func scanRefs(rows *sql.Rows) ([]ReadRef, error) {
	defer rows.Close()
	var out []ReadRef
	for rows.Next() {
		var r ReadRef
		if err := rows.Scan(&r.Chat, &r.MsgID, &r.Sender, &r.RID, &r.TS); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Unread returns the newest limit unread received messages of one chat (all
// its forms), oldest first, and how many are unread in total. A message
// stored under both forms is counted and given once.
func Unread(ctx context.Context, q queryRows, forms []string, limit int) ([]ReadRef, int, error) {
	if len(forms) == 0 || limit <= 0 {
		return nil, 0, nil
	}
	cond, cargs := condFor(forms)
	in := `m.chat_jid IN (` + Placeholders(len(forms)) + `) AND ` + cond
	args := append(StrArgs(forms), cargs...)
	var total int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(DISTINCT m.msg_id) FROM messages m WHERE `+in, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := q.QueryContext(ctx, `SELECT m.chat_jid, m.msg_id, COALESCE(m.sender_jid,''), MIN(m.rid), m.ts FROM messages m
		WHERE `+in+` GROUP BY m.msg_id ORDER BY m.ts DESC, MIN(m.rid) DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, 0, err
	}
	refs, err := scanRefs(rows)
	if err != nil {
		return nil, 0, err
	}
	for i, j := 0, len(refs)-1; i < j; i, j = i+1, j-1 {
		refs[i], refs[j] = refs[j], refs[i]
	}
	return refs, total, nil
}

// StillUnread returns those of refs that are still unread received messages
// of their chat, in the given order.
func StillUnread(ctx context.Context, q queryRows, refs []ReadRef) []ReadRef {
	var out []ReadRef
	for _, r := range refs {
		cond, cargs := condFor(ChatForms(ctx, q, r.Chat))
		args := append([]any{r.Chat, r.MsgID}, cargs...)
		var one int
		if q.QueryRowContext(ctx, `SELECT 1 FROM messages m WHERE m.chat_jid = ? AND m.msg_id = ? AND `+cond, args...).Scan(&one) == nil {
			out = append(out, r)
		}
	}
	return out
}

// RecordMarks writes a read mark for each ref (existing marks are kept).
func RecordMarks(ctx context.Context, ex execer, refs []ReadRef, how string, at int64) error {
	for _, r := range refs {
		if _, err := ex.ExecContext(ctx, `INSERT OR IGNORE INTO read_marks (chat_jid, msg_id, how, at) VALUES (?, ?, ?, ?)`, r.Chat, r.MsgID, how, at); err != nil {
			return err
		}
	}
	return nil
}

// RecordReadByID marks the given message ids of chat (any of its forms) as
// read on another device. The marks are written even for messages not
// archived yet, so a receipt that arrives first is not lost.
func RecordReadByID(ctx context.Context, ex execer, q queryRows, chat string, ids []string, at int64) error {
	for _, f := range ChatForms(ctx, q, chat) {
		for _, id := range ids {
			if id == "" {
				continue
			}
			if _, err := ex.ExecContext(ctx, `INSERT OR IGNORE INTO read_marks (chat_jid, msg_id, how, at) VALUES (?, ?, ?, ?)`, f, id, MarkPhone, at); err != nil {
				return err
			}
		}
	}
	return nil
}

// RecordReadUpTo moves the read watermark of chat (all its forms) up to ts:
// every received message up to ts counts as read, also those archived later.
func RecordReadUpTo(ctx context.Context, ex execer, q queryRows, chat string, ts int64, how string, at int64) error {
	if ts <= 0 {
		return nil
	}
	for _, f := range ChatForms(ctx, q, chat) {
		if _, err := ex.ExecContext(ctx, `INSERT INTO chat_read (chat_jid, upto_ts, how, at) VALUES (?, ?, ?, ?)
			ON CONFLICT (chat_jid) DO UPDATE SET upto_ts = excluded.upto_ts, how = excluded.how, at = excluded.at WHERE excluded.upto_ts > chat_read.upto_ts`, f, ts, how, at); err != nil {
			return err
		}
	}
	return nil
}

// ApplyHistoryUnread takes a history-sync conversation's read state: of its
// received messages, only the newest unread ones are unread. lastMsgTS is the
// conversation's newest message time (0: unknown). When the newest messages
// of the conversation are not archived yet, every archived one counts as read
// (the unread ones are among those still to come). Fewer archived than
// unread: all of them stay unread.
func ApplyHistoryUnread(ctx context.Context, ex execer, q queryRows, chat string, unread uint32, lastMsgTS, at int64) error {
	forms := ChatForms(ctx, q, chat)
	if len(forms) == 0 {
		return nil
	}
	ph := Placeholders(len(forms))
	var newest sql.NullInt64
	if err := q.QueryRowContext(ctx, `SELECT MAX(ts) FROM messages WHERE from_me = 0 AND source = 'history' AND chat_jid IN (`+ph+`)`, StrArgs(forms)...).Scan(&newest); err != nil || !newest.Valid {
		return err
	}
	upto := newest.Int64
	if lastMsgTS <= 0 || newest.Int64 >= lastMsgTS {
		var ts int64
		err := q.QueryRowContext(ctx, `SELECT ts FROM (SELECT msg_id, MAX(ts) AS ts, MAX(rid) AS rid FROM messages
			WHERE from_me = 0 AND source = 'history' AND chat_jid IN (`+ph+`) GROUP BY msg_id) ORDER BY ts DESC, rid DESC LIMIT 1 OFFSET ?`,
			append(StrArgs(forms), int64(unread))...).Scan(&ts)
		if err == sql.ErrNoRows {
			return nil // all archived history messages are among the unread ones
		}
		if err != nil {
			return err
		}
		upto = ts
	}
	return RecordReadUpTo(ctx, ex, q, chat, upto, MarkHistory, at)
}
