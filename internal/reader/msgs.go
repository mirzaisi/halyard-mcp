package reader

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"time"

	"halyard/internal/archive"
	"halyard/internal/redact"
)

// Msg is a message row prepared for display.
type Msg struct {
	RID       int64
	ChatJID   string
	MsgID     string
	SenderJID string
	PushName  string
	FromMe    bool
	TS        time.Time
	Kind      string
	Body      string
	MediaMime string
	MediaName string
	MediaSize int64
	QuotedID  string
	// derived
	EditedText     string
	Edits          int
	Revoked        bool
	RevokedByOther string // a group revoke by someone other than the sender
	DeletedForMe   bool
	ForeignEdits   []string // edit attempts by someone other than the sender
	Reactions      map[string]int
	reactBy        map[string]string
	HasMedia       bool
	MediaPath      string
	Transcript     string
	TranscribeErr  bool
	Late           bool // arrived after the reader's cursor although it is older
	Cut            bool // the last formatMsg did not show the whole text
	Flag           string
	// Disappears is when a disappearing message's timer ends on the phones;
	// zero for an ordinary message
	Disappears time.Time
	// Hidden: a one-time code or card number in the text, transcript or file
	// name was replaced for the assistant (hide.go). Such a message never
	// counts as shown in full (no read receipt).
	Hidden bool
	// orig holds the parts as stored, before hiding, and secrets the codes
	// and card numbers found in any of them (hide.go, hideAcross)
	orig    msgParts
	secrets redact.Secrets
}

// msgParts are the parts and versions of one message as stored.
type msgParts struct {
	body, media   string
	edited        string   // the author's newest edit
	edits         []string // every edit text, also other people's attempts
	foreign       []foreignEdit
	transcript    string
	hasTranscript bool
	quoted        []string // text, file name and edits of the message it replies to
}

type foreignEdit struct{ who, body string }

const msgCols = `m.rid, m.chat_jid, m.msg_id, COALESCE(m.sender_jid,''), COALESCE(m.sender_name,''), m.from_me, m.ts, m.kind,
	COALESCE(m.body,''), COALESCE(m.media_mime,''), COALESCE(m.media_name,''), COALESCE(m.media_size,0), COALESCE(m.quoted_id,'')`

func scanRows(rows *sql.Rows) ([]*Msg, error) {
	defer rows.Close()
	var out []*Msg
	for rows.Next() {
		m := &Msg{}
		var fromMe int
		var ts int64
		if err := rows.Scan(&m.RID, &m.ChatJID, &m.MsgID, &m.SenderJID, &m.PushName, &fromMe, &ts, &m.Kind,
			&m.Body, &m.MediaMime, &m.MediaName, &m.MediaSize, &m.QuotedID); err != nil {
			return nil, err
		}
		m.FromMe = fromMe == 1
		m.TS = time.Unix(ts, 0)
		out = append(out, m)
	}
	return out, rows.Err()
}

// scanMsgs reads rows and drops the second copy of a message stored under
// both the LID and the phone chat (audit §3: shown once).
func (w *world) scanMsgs(rows *sql.Rows) ([]*Msg, error) {
	msgs, err := scanRows(rows)
	if err != nil {
		return nil, err
	}
	type key struct{ chat, id string }
	seen := map[key]bool{}
	outm := msgs[:0]
	for _, m := range msgs {
		k := key{w.canon(m.ChatJID), m.MsgID}
		if seen[k] {
			continue
		}
		seen[k] = true
		w.hideMsg(m)
		outm = append(outm, m)
	}
	return outm, nil
}

// decorate adds edits, revokes, reactions, media and transcripts. Events are
// matched across the LID and phone forms of a chat.
func (w *world) decorate(ctx context.Context, db *sql.DB, msgs []*Msg) error {
	if len(msgs) == 0 {
		return nil
	}
	type key struct{ chat, id string }
	idx := map[key]*Msg{}
	chatSet := map[string]bool{}
	var ids []string
	for _, m := range msgs {
		k := key{w.canon(m.ChatJID), m.MsgID}
		if idx[k] != nil {
			continue
		}
		idx[k] = m
		chatSet[m.ChatJID] = true
		if c := w.byJID[m.ChatJID]; c != nil {
			for _, j := range c.JIDs {
				chatSet[j] = true
			}
		}
		ids = append(ids, m.MsgID)
	}
	for _, m := range idx {
		m.Edits, m.EditedText, m.ForeignEdits, m.reactBy, m.Revoked, m.RevokedByOther, m.DeletedForMe = 0, "", nil, nil, false, "", false
		m.Disappears = time.Time{}
		m.orig.edited, m.orig.edits, m.orig.foreign, m.orig.transcript, m.orig.hasTranscript, m.orig.quoted = "", nil, nil, "", false, nil
	}
	var chats []string
	for c := range chatSet {
		chats = append(chats, c)
	}
	args := append(archive.StrArgs(chats), archive.StrArgs(ids)...)
	// Events by their own time, then by arrival: edits and reactions can
	// arrive out of order (history, redelivery), and the newest edit is the
	// current text, not the last one to arrive (BUGS_FOUND 6).
	rows, err := db.QueryContext(ctx, `SELECT chat_jid, target_id, kind, COALESCE(body,''), COALESCE(actor_jid,'') FROM message_events
		WHERE chat_jid IN (`+archive.Placeholders(len(chats))+`) AND target_id IN (`+archive.Placeholders(len(ids))+`) ORDER BY COALESCE(ts, 0), eid`, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var chat, target, kind, body, actor string
		if rows.Scan(&chat, &target, &kind, &body, &actor) != nil {
			continue
		}
		m := idx[key{w.canon(chat), target}]
		if m == nil {
			continue
		}
		if kind == archive.EventDisappearing {
			if secs, err := strconv.ParseInt(body, 10, 64); err == nil && secs > 0 {
				m.Disappears = m.TS.Add(time.Duration(secs) * time.Second)
			}
			continue
		}
		if w.hidesActor(actor) {
			continue // nothing a hidden person did is shown: edits, deletions, reactions, votes
		}
		switch kind {
		case "edit":
			// hidden later with the codes of every part (hideAcross)
			m.orig.edits = append(m.orig.edits, body)
			if !w.byAuthor(m, actor) {
				m.orig.foreign = append(m.orig.foreign, foreignEdit{w.senderName(actor, "", false), body})
				continue
			}
			m.Edits++
			if body != "" {
				m.orig.edited = body
			}
		case "revoke":
			if w.byAuthor(m, actor) {
				m.Revoked = true
			} else if strings.HasSuffix(m.ChatJID, "@g.us") {
				m.RevokedByOther = w.senderName(actor, "", false)
			}
		case "delete_for_me":
			m.DeletedForMe = true
		case "reaction":
			if m.reactBy == nil {
				m.reactBy = map[string]string{}
			}
			m.reactBy[w.canon(actor)] = body // latest reaction per person; empty = removed
		}
	}
	rows.Close()
	for _, m := range idx {
		m.Reactions = nil
		for _, e := range m.reactBy {
			if e != "" {
				if m.Reactions == nil {
					m.Reactions = map[string]int{}
				}
				m.Reactions[e]++
			}
		}
	}
	rows, err = db.QueryContext(ctx, `SELECT chat_jid, msg_id, path, COALESCE(mime,'') FROM media WHERE chat_jid IN (`+archive.Placeholders(len(chats))+`) AND msg_id IN (`+archive.Placeholders(len(ids))+`)`, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var chat, id, path, mt string
		if rows.Scan(&chat, &id, &path, &mt) == nil {
			if m := idx[key{w.canon(chat), id}]; m != nil && !m.HasMedia {
				m.HasMedia, m.MediaPath = true, path
				if mt != "" {
					m.MediaMime = mt
				}
			}
		}
	}
	rows.Close()
	rows, err = db.QueryContext(ctx, `SELECT chat_jid, msg_id, text FROM transcripts WHERE chat_jid IN (`+archive.Placeholders(len(chats))+`) AND msg_id IN (`+archive.Placeholders(len(ids))+`)`, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var chat, id, text string
		if rows.Scan(&chat, &id, &text) == nil {
			if m := idx[key{w.canon(chat), id}]; m != nil {
				m.orig.transcript, m.orig.hasTranscript = text, true
			}
		}
	}
	rows.Close()
	rows, err = db.QueryContext(ctx, `SELECT DISTINCT chat_jid, msg_id FROM transcript_failures WHERE chat_jid IN (`+archive.Placeholders(len(chats))+`) AND msg_id IN (`+archive.Placeholders(len(ids))+`)`, args...)
	if err == nil {
		for rows.Next() {
			var chat, id string
			if rows.Scan(&chat, &id) == nil {
				if m := idx[key{w.canon(chat), id}]; m != nil && !m.orig.hasTranscript {
					m.TranscribeErr = true
				}
			}
		}
		rows.Close()
	}
	if w.hide {
		w.quotedParts(ctx, db, idx2list(idx), chats)
	}
	for _, m := range idx {
		w.hideAcross(m)
	}
	return nil
}

func idx2list[K comparable](idx map[K]*Msg) []*Msg {
	out := make([]*Msg, 0, len(idx))
	for _, m := range idx {
		out = append(out, m)
	}
	return out
}

// quotedParts adds the stored text, file name and edits of the message
// each one replies to, so a code hidden there is hidden in the reply too
// (hideAcross).
func (w *world) quotedParts(ctx context.Context, db *sql.DB, msgs []*Msg, chats []string) {
	type key struct{ chat, id string }
	want := map[key][]*Msg{}
	var ids []string
	for _, m := range msgs {
		if m.QuotedID == "" {
			continue
		}
		k := key{w.canon(m.ChatJID), m.QuotedID}
		if want[k] == nil {
			ids = append(ids, m.QuotedID)
		}
		want[k] = append(want[k], m)
	}
	if len(ids) == 0 {
		return
	}
	args := append(archive.StrArgs(chats), archive.StrArgs(ids)...)
	add := func(chat, id string, texts ...string) {
		for _, m := range want[key{w.canon(chat), id}] {
			m.orig.quoted = append(m.orig.quoted, texts...)
		}
	}
	if rows, err := db.QueryContext(ctx, `SELECT chat_jid, msg_id, COALESCE(body,''), COALESCE(media_name,'') FROM messages
		WHERE chat_jid IN (`+archive.Placeholders(len(chats))+`) AND msg_id IN (`+archive.Placeholders(len(ids))+`)`, args...); err == nil {
		for rows.Next() {
			var chat, id, body, media string
			if rows.Scan(&chat, &id, &body, &media) == nil {
				add(chat, id, body, media)
			}
		}
		rows.Close()
	}
	if rows, err := db.QueryContext(ctx, `SELECT chat_jid, target_id, COALESCE(body,'') FROM message_events
		WHERE kind = 'edit' AND chat_jid IN (`+archive.Placeholders(len(chats))+`) AND target_id IN (`+archive.Placeholders(len(ids))+`)`, args...); err == nil {
		for rows.Next() {
			var chat, id, body string
			if rows.Scan(&chat, &id, &body) == nil {
				add(chat, id, body)
			}
		}
		rows.Close()
	}
}

// byAuthor: only the sender may edit or delete a message for everyone. For
// the owner's own messages the owner's JIDs must be known; an empty
// paired_as never accepts a foreign edit (audit §3).
func (w *world) byAuthor(m *Msg, actor string) bool {
	if actor == "" {
		return true
	}
	if m.FromMe {
		return w.isSelf(actor)
	}
	return w.sameUser(actor, m.SenderJID)
}
