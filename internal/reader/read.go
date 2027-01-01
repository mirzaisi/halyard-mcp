package reader

// Per-chat memory, kept in the encrypted store:
//   - client_cursor and chat_cursor: the highest archive row id each AI app
//     has been shown in each chat (chatCursor). Row ids grow in the order messages reach this computer,
//     so "everything after the cursor" also contains old messages that
//     arrived late (history sync); nothing is skipped. The assistant never
//     sees row ids, only their keyed permutation (pubid.go).
//   - chat_fullread: where a from-start full read began, so the cursor can be
//     moved safely once that read reaches the end.
//   - chat_summaries: the assistant's own summary of a chat, covering
//     everything up to the cursor at the time it was saved. Rows are only added.

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"halyard/internal/archive"
	"halyard/internal/ipc"
	"halyard/internal/policy"
	"halyard/internal/policy/rule"
	"halyard/internal/tools"
)

// chatCursor is where the calling AI app left off in chat c (two apps
// used at once must not hide new messages from each other).
// An app is known by the name it gave at MCP start (mcp.client); an app
// that has no position of its own yet starts from the shared one, which is
// also the position of callers without a name.
func (r *Reader) chatCursor(ctx context.Context, c *Chat) int64 {
	in := archive.Placeholders(len(c.JIDs))
	var rid int64
	if client := r.ClientOf(ctx); client != "" {
		var n int
		_ = r.DB.Read.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(rid),0) FROM client_cursor WHERE client = ? AND chat_id IN (`+in+`)`,
			append([]any{client}, archive.StrArgs(c.JIDs)...)...).Scan(&n, &rid)
		if n > 0 {
			return rid
		}
	}
	_ = r.DB.Read.QueryRowContext(ctx, `SELECT COALESCE(MAX(rid),0) FROM chat_cursor WHERE chat_id IN (`+in+`)`, archive.StrArgs(c.JIDs)...).Scan(&rid)
	return rid
}

// advanceChatCursor only ever moves forward, and only the calling app's
// position.
func (r *Reader) advanceChatCursor(ctx context.Context, c *Chat, rid int64) {
	if prev := r.chatCursor(ctx, c); prev > rid {
		rid = prev
	}
	at := r.now().UTC().Format(time.RFC3339)
	if client := r.ClientOf(ctx); client != "" {
		_, _ = r.DB.ExecContext(ctx, `INSERT INTO client_cursor (client, chat_id, rid, at) VALUES (?, ?, ?, ?)
			ON CONFLICT(client, chat_id) DO UPDATE SET rid = MAX(rid, excluded.rid), at = excluded.at`, client, c.ID, rid, at)
		return
	}
	_, _ = r.DB.ExecContext(ctx, `INSERT INTO chat_cursor (chat_id, rid, at) VALUES (?, ?, ?)
		ON CONFLICT(chat_id) DO UPDATE SET rid = MAX(rid, excluded.rid), at = excluded.at`, c.ID, rid, at)
}

type chatSummary struct {
	upto    int64
	text    string
	created string
}

func (r *Reader) latestSummary(ctx context.Context, c *Chat) *chatSummary {
	var s chatSummary
	err := r.DB.Read.QueryRowContext(ctx, `SELECT upto_rid, summary, created_at FROM chat_summaries WHERE chat_id IN (`+archive.Placeholders(len(c.JIDs))+`) ORDER BY id DESC LIMIT 1`, archive.StrArgs(c.JIDs)...).
		Scan(&s.upto, &s.text, &s.created)
	if err != nil {
		return nil
	}
	return &s
}

// countAfter counts visible messages with a higher number (the rule new_only uses).
func (r *Reader) countAfter(ctx context.Context, w *world, c *Chat, rid int64) (n int, last int64) {
	cond, args := w.chatCond(c.JIDs)
	_ = r.DB.Read.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(m.rid),0) FROM messages m WHERE `+cond+` AND m.rid > ?`, append(args, rid)...).Scan(&n, &last)
	return
}

func (r *Reader) startFullRead(ctx context.Context, w *world, c *Chat) {
	_, max := r.countAfter(ctx, w, c, 0)
	_, _ = r.DB.ExecContext(ctx, `INSERT INTO chat_fullread (chat_id, start_rid, at) VALUES (?, ?, ?)
		ON CONFLICT(chat_id) DO UPDATE SET start_rid = excluded.start_rid, at = excluded.at`, c.ID, max, r.now().UTC().Format(time.RFC3339))
}

// fullReadOpen reports whether a forward full read of the chat is under way
// (finishFullRead would move the cursor), without changing anything.
func (r *Reader) fullReadOpen(ctx context.Context, c *Chat) bool {
	var start int64
	return r.DB.Read.QueryRowContext(ctx, `SELECT start_rid FROM chat_fullread WHERE chat_id = ? AND start_rid > 0`, c.ID).Scan(&start) == nil
}

// finishFullRead is called when a forward full read reaches the end of the
// chat: everything that existed when it started has been shown.
func (r *Reader) finishFullRead(ctx context.Context, c *Chat) bool {
	var start int64
	if r.DB.Read.QueryRowContext(ctx, `SELECT start_rid FROM chat_fullread WHERE chat_id = ? AND start_rid > 0`, c.ID).Scan(&start) != nil {
		return false
	}
	r.advanceChatCursor(ctx, c, start)
	_, _ = r.DB.ExecContext(ctx, `UPDATE chat_fullread SET start_rid = 0 WHERE chat_id = ?`, c.ID)
	return true
}

// budget keeps messages (in the given order) while their rendered size fits.
// It always keeps at least one message.
func (w *world) budget(msgs []*Msg, maxChars, limit int) int {
	used, keep := 0, 0
	for _, m := range msgs {
		used += utf8.RuneCountInString(w.formatMsg(m, maxChars, false)) + 1
		if keep > 0 && used > limit {
			break
		}
		keep++
	}
	return keep
}

// pageBudget is what one page of messages may use.
func (w *world) pageBudget() int {
	b := w.cfg.Limits.FullReadMaxChars
	if !w.full {
		b = w.cfg.Limits.MaxOutputChars * 3 / 4
	}
	if max := w.cfg.Limits.MaxOutputChars * 9 / 10; b > max {
		b = max
	}
	return b
}

// lineExtra is the room one message line may take beyond its text (number,
// time, sender, media label, notes); formatMsg cuts a line that needs more.
const lineExtra = 500

// msgCap returns the most characters of one message's text that a page
// shows (maxChars 0: no limit asked, as with full=true), so that with the
// usual limits one message line fits in the page budget. A longer text is
// shown cut, with the number of characters left and the wa_get_message call
// that shows the rest (BUGS_FOUND 2 and 3). fitPage makes sure of it for
// any limit.
func (w *world) msgCap(maxChars int) int {
	b := w.pageBudget()
	c := b - 2*lineExtra
	if c < b/2 {
		c = b / 2
	}
	if c < 1 {
		c = 1
	}
	if maxChars <= 0 || maxChars > c {
		return c
	}
	return maxChars
}

// fitPage builds a page of messages with build and makes sure out.String
// will not have to cut its data block, for any limits.max_output_chars
// (BUGS_FOUND 2 and 3: a line cut away there was never seen, while the
// cursor or the paging hint had already moved past it). While the page
// would be cut, one message at the dropped end goes (dropFront: the first
// of msgs, else the last) and build is called again with trimmed = true;
// a single message left is shown with an ever shorter line. Only kept may
// count as shown: callers move cursors and paging hints over kept alone,
// after fitPage. ok is false when not even one shortened line fits (a
// max_output_chars of a few hundred characters): the answer is then cut as
// before, and the caller must move nothing.
func (w *world) fitPage(msgs []*Msg, dropFront bool, build func(msgs []*Msg, trimmed bool) *out) (o *out, kept []*Msg, ok bool) {
	defer func() { w.lineLimit = 0 }()
	trimmed := false
	for {
		o = build(msgs, trimmed)
		if o.fits(w.cfg.Limits.MaxOutputChars, w.cutNote()) {
			return o, msgs, true
		}
		if len(msgs) > 1 {
			if dropFront {
				msgs = msgs[1:]
			} else {
				msgs = msgs[:len(msgs)-1]
			}
			trimmed = true
			continue
		}
		if w.lineLimit == 0 {
			w.lineLimit = w.cfg.Limits.MaxOutputChars
		}
		if w.lineLimit /= 2; w.lineLimit < 16 {
			return o, nil, false
		}
	}
}

// hiddenNote says how many messages of the chat the unverified-sender rule
// hides, without naming anyone; "" for none.
func (r *Reader) hiddenNote(ctx context.Context, w *world, c *Chat) string {
	if n := r.hiddenUnverified(ctx, w, c.JIDs); n > 0 {
		return w.l.T("read.hidden_no_number", n)
	}
	return ""
}

// readNew returns the messages that reached this computer after the cursor,
// in numbering order (so no late message is skipped), shown by time. The
// cursor moves only over what this answer shows (docs/BUGS_FOUND.md, bug 2):
// the page is fitted first (fitPage), and the cursor is set after.
func (r *Reader) readNew(ctx context.Context, w *world, c *Chat, limit, maxChars int) ipc.Response {
	l := w.l
	note := r.hiddenNote(ctx, w, c)
	pageOut := func() *out {
		o := newOut()
		o.track = true
		if note != "" {
			o.Head(note)
		}
		return o
	}
	cur := r.chatCursor(ctx, c)
	header := ""
	if cur > 0 {
		header = l.T("read.new_since_cursor", w.pub(cur))
	} else if s := r.latestSummary(ctx, c); s != nil {
		cur = s.upto
		header = l.T("read.new_since_summary", w.pub(cur))
	}
	cond, cargs := w.chatCond(c.JIDs)
	if cur == 0 {
		// never read: show the latest messages and start the cursor at the end
		_, max := r.countAfter(ctx, w, c, 0)
		rows, err := r.DB.Read.QueryContext(ctx, `SELECT `+msgCols+` FROM messages m WHERE `+cond+` ORDER BY m.ts DESC, m.rid DESC LIMIT ?`, append(cargs, limit)...)
		if err != nil {
			return fail(err)
		}
		msgs, err := w.scanMsgs(rows)
		if err != nil {
			return fail(err)
		}
		if len(msgs) == 0 {
			o := pageOut()
			o.Head(l.T("read.empty_chat", c.ID))
			return w.text(o)
		}
		_ = w.decorate(ctx, r.DB.Read, msgs)
		msgs = msgs[:w.budget(msgs, maxChars, w.pageBudget())] // newest first
		for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
			msgs[i], msgs[j] = msgs[j], msgs[i]
		}
		// the cursor goes to the newest message, so the oldest are left out
		// first; "Older:" points below the oldest one shown
		o, _, ok := w.fitPage(msgs, true, func(msgs []*Msg, _ bool) *out {
			o := pageOut()
			o.Head(l.T("read.first_time", len(msgs), w.pub(max)))
			o.Data(l.T("chats.chat", w.chatName(c, 80)))
			w.formatList(o, msgs, maxChars, false)
			o.Tail(l.T("read.older_hint", c.ID, w.pub(msgs[0].RID)))
			return o
		})
		if !ok {
			return w.tooSmall()
		}
		r.advanceChatCursor(ctx, c, max)
		return w.text(o)
	}

	// A new message is "late" when it is older than something already passed
	// in this chat: the newest time up to the cursor, not the time of the
	// message at the cursor, which after a page of late history is itself
	// old (BUGS_FOUND 9).
	var curTS int64
	_ = r.DB.Read.QueryRowContext(ctx, `SELECT COALESCE(MAX(m.ts), 0) FROM messages m WHERE `+cond+` AND m.rid <= ?`, append(append([]any{}, cargs...), cur)...).Scan(&curTS)
	rows, err := r.DB.Read.QueryContext(ctx, `SELECT `+msgCols+` FROM messages m WHERE `+cond+` AND m.rid > ? ORDER BY m.rid LIMIT ?`,
		append(cargs, cur, limit+1)...)
	if err != nil {
		return fail(err)
	}
	msgs, err := w.scanMsgs(rows)
	if err != nil {
		return fail(err)
	}
	more := len(msgs) > limit
	if more {
		msgs = msgs[:limit]
	}
	if len(msgs) == 0 {
		o := pageOut()
		o.Head(header + l.T("read.no_new", c.ID))
		return w.text(o)
	}
	_ = w.decorate(ctx, r.DB.Read, msgs)
	if keep := w.budget(msgs, maxChars, w.pageBudget()); keep < len(msgs) { // numbering order
		msgs, more = msgs[:keep], true
	}
	for _, m := range msgs {
		m.Late = m.TS.Unix() < curTS
	}
	// msgs stay in numbering order: the highest numbers are left out first,
	// so the cursor never passes a message that is not on the page
	o, kept, ok := w.fitPage(msgs, false, func(msgs []*Msg, trimmed bool) *out {
		o := pageOut()
		shown := append([]*Msg{}, msgs...)
		sort.SliceStable(shown, func(i, j int) bool {
			if !shown[i].TS.Equal(shown[j].TS) {
				return shown[i].TS.Before(shown[j].TS)
			}
			return shown[i].RID < shown[j].RID
		})
		late := 0
		for _, m := range shown {
			if m.Late {
				late++
			}
		}
		h := header + l.T("read.chat_count", c.ID, len(shown))
		if late > 0 {
			h += l.T("read.late_count", late)
		}
		o.Head(h + ":")
		o.Data(l.T("chats.chat", w.chatName(c, 80)))
		w.formatList(o, shown, maxChars, false)
		if more || trimmed {
			full := ""
			if w.full {
				full = " full=true"
			}
			o.Tail(l.T("read.more_new", c.ID, full))
		} else {
			o.Tail(l.T("read.all_done", w.pub(msgs[len(msgs)-1].RID)))
		}
		return o
	})
	if !ok {
		return w.tooSmall()
	}
	r.advanceChatCursor(ctx, c, kept[len(kept)-1].RID) // highest number on the page
	return w.text(o)
}

func (r *Reader) read(ctx context.Context, in tools.ReadIn) (resp ipc.Response) {
	w, err := r.world(ctx)
	if err != nil {
		return fail(err)
	}
	l := w.l
	c, err := w.findChat(in.Chat)
	if err != nil {
		return fail(err)
	}
	w.aboutChat = c.ID
	defer func() { // the window's test read: a read that answered
		if !resp.IsError {
			r.noteRead(ctx, c.ID, w.lastShown)
		}
	}()
	w.full = in.Full
	maxChars := w.cfg.Limits.MaxCharsPerMessage
	limit := clamp(in.Limit, 30, w.cfg.Limits.MaxMessagesPerCall)
	if in.Full {
		maxChars = 0
		limit = clamp(in.Limit, w.cfg.Limits.FullReadPage, w.cfg.Limits.FullReadPage)
	}
	maxChars = w.msgCap(maxChars) // after w.full: the cap follows the page budget
	cond, cargs := w.chatCond(c.JIDs)
	conds := []string{cond}
	args := cargs
	order := "DESC"
	header := ""
	if in.NewOnly || in.FromStart {
		if in.Before > 0 || in.After > 0 || in.Around > 0 || in.Since != "" || in.Until != "" || in.Sender != "" || (in.NewOnly && in.FromStart) {
			return fail(errors.New(l.T("read.bad_combo")))
		}
		if in.NewOnly {
			return r.readNew(ctx, w, c, limit, maxChars)
		}
		order = "ASC"
		header = l.T("read.from_start")
		r.startFullRead(ctx, w, c)
	}
	// a forward full read (from_start, then after=...) that reaches the end moves the cursor
	fullForward := in.Full && (in.FromStart || (in.After > 0 && in.Before == 0)) && in.Since == "" && in.Until == "" && in.Sender == ""
	if in.Since != "" {
		t, err := w.parseTime(in.Since)
		if err != nil {
			return fail(err)
		}
		conds, args = append(conds, "m.ts >= ?"), append(args, t.Unix())
		if in.Before == 0 && in.Until == "" {
			order = "ASC"
		}
	}
	if in.Until != "" {
		cnd, v, err := w.untilCond(in.Until)
		if err != nil {
			return fail(err)
		}
		conds, args = append(conds, cnd), append(args, v)
	}
	if in.Sender != "" {
		if s := policy.Fold(in.Sender); s == "me" || s == "ben" {
			conds = append(conds, "m.from_me = 1")
		} else {
			// match by number or name among senders of this chat
			var ids []string
			rows, err := r.DB.Read.QueryContext(ctx, `SELECT DISTINCT COALESCE(m.sender_jid,''), COALESCE(m.sender_name,'') FROM messages m WHERE `+cond, cargs...)
			if err == nil {
				for rows.Next() {
					var sj, sn string
					if rows.Scan(&sj, &sn) == nil {
						name := w.senderName(sj, sn, false)
						if (rule.IsPhone(in.Sender) && rule.Match(in.Sender, []string{sj, w.lidToPN[sj]})) || strings.Contains(policy.Fold(name), s) {
							ids = append(ids, sj)
						}
					}
				}
				rows.Close()
			}
			if len(ids) == 0 {
				o := newOut()
				o.Head(l.T("read.no_sender", c.ID))
				return w.text(o)
			}
			conds, args = append(conds, "m.sender_jid IN ("+archive.Placeholders(len(ids))+")"), append(args, archive.StrArgs(ids)...)
		}
	}
	// paging numbers are the assistant's numbers; map them to row ids
	before, after, around := w.rid(in.Before), w.rid(in.After), w.rid(in.Around)
	where := strings.Join(conds, " AND ")
	note := r.hiddenNote(ctx, w, c)
	o := newOut()
	o.track = true
	if note != "" {
		o.Head(note)
	}
	if in.Around > 0 {
		var anchorTS int64
		if err := r.DB.Read.QueryRowContext(ctx, `SELECT m.ts FROM messages m WHERE m.rid = ? AND `+cond, append([]any{around}, cargs...)...).Scan(&anchorTS); err != nil {
			return fail(errors.New(l.T("read.not_in_chat", in.Around)))
		}
		half := limit / 2
		r1, err := r.DB.Read.QueryContext(ctx, `SELECT `+msgCols+` FROM messages m WHERE `+where+` AND (m.ts < ? OR (m.ts = ? AND m.rid <= ?)) ORDER BY m.ts DESC, m.rid DESC LIMIT ?`,
			append(append([]any{}, args...), anchorTS, anchorTS, around, half+1)...)
		if err != nil {
			return fail(err)
		}
		older, _ := w.scanMsgs(r1)
		r2, err := r.DB.Read.QueryContext(ctx, `SELECT `+msgCols+` FROM messages m WHERE `+where+` AND (m.ts > ? OR (m.ts = ? AND m.rid > ?)) ORDER BY m.ts ASC, m.rid ASC LIMIT ?`,
			append(append([]any{}, args...), anchorTS, anchorTS, around, half)...)
		if err != nil {
			return fail(err)
		}
		newer, _ := w.scanMsgs(r2)
		var msgs []*Msg
		for i := len(older) - 1; i >= 0; i-- {
			msgs = append(msgs, older[i])
		}
		msgs = append(msgs, newer...)
		if err := w.decorate(ctx, r.DB.Read, msgs); err != nil {
			return fail(err)
		}
		o.Head(l.T("read.around", c.ID, in.Around))
		o.Data(l.T("chats.chat", w.chatName(c, 80)))
		w.formatList(o, msgs, maxChars, false)
		return w.text(o)
	}
	// paging anchors must belong to this chat (no hints about other chats)
	anchorTS := func(rid, pub int64) (int64, error) {
		var ts int64
		err := r.DB.Read.QueryRowContext(ctx, `SELECT m.ts FROM messages m WHERE m.rid = ? AND `+cond, append([]any{rid}, cargs...)...).Scan(&ts)
		if err != nil {
			return 0, errors.New(l.T("read.not_in_chat", pub))
		}
		return ts, nil
	}
	if in.Before > 0 {
		ts, err := anchorTS(before, in.Before)
		if err != nil {
			return fail(err)
		}
		conds, args = append(conds, "(m.ts < ? OR (m.ts = ? AND m.rid < ?))"), append(args, ts, ts, before)
		order = "DESC"
	}
	if in.After > 0 {
		ts, err := anchorTS(after, in.After)
		if err != nil {
			return fail(err)
		}
		conds, args = append(conds, "(m.ts > ? OR (m.ts = ? AND m.rid > ?))"), append(args, ts, ts, after)
		if in.Before == 0 {
			order = "ASC"
		}
	}
	where = strings.Join(conds, " AND ")
	rows, err := r.DB.Read.QueryContext(ctx, `SELECT `+msgCols+` FROM messages m WHERE `+where+` ORDER BY m.ts `+order+`, m.rid `+order+` LIMIT ?`, append(args, limit+1)...)
	if err != nil {
		return fail(err)
	}
	msgs, err := w.scanMsgs(rows)
	if err != nil {
		return fail(err)
	}
	more := len(msgs) > limit
	if more {
		msgs = msgs[:limit]
	}
	if err := w.decorate(ctx, r.DB.Read, msgs); err != nil {
		return fail(err)
	}
	if len(msgs) == 0 {
		if fullForward && r.finishFullRead(ctx, c) {
			o.Head(l.T("read.reached_end", c.ID))
			return w.text(o)
		}
		o.Head(l.T("read.no_range", c.ID))
		return w.text(o)
	}
	// a page stops early once it gets long (context budget); msgs are in
	// query order here (newest first for DESC), so the kept part is contiguous
	if keep := w.budget(msgs, maxChars, w.pageBudget()); keep < len(msgs) {
		msgs, more = msgs[:keep], true
	}
	if order == "DESC" {
		for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
			msgs[i], msgs[j] = msgs[j], msgs[i]
		}
	}
	// The page is fitted before anything moves (fitPage): a newest-first page
	// leaves out its oldest messages first, an oldest-first page its newest,
	// so the paging hint never points past a message that is not shown.
	open := fullForward && order == "ASC" && r.fullReadOpen(ctx, c)
	o, kept, ok := w.fitPage(msgs, order == "DESC", func(msgs []*Msg, trimmed bool) *out {
		more := more || trimmed
		o := newOut()
		o.track = true
		if note != "" {
			o.Head(note)
		}
		o.Head(header + l.T("read.chat_count_colon", c.ID, len(msgs)))
		o.Data(l.T("chats.chat", w.chatName(c, 80)))
		w.formatList(o, msgs, maxChars, false)
		var nav []string
		if order == "DESC" && more {
			nav = append(nav, l.T("read.page_older", w.pub(msgs[0].RID)))
		} else if order == "DESC" && in.Before == 0 {
			nav = append(nav, l.T("read.page_start"))
		}
		if order == "ASC" && more {
			nav = append(nav, l.T("read.page_newer", w.pub(msgs[len(msgs)-1].RID)))
		}
		if in.Before > 0 || order == "ASC" && !more {
			nav = append(nav, l.T("read.page_newer", w.pub(msgs[len(msgs)-1].RID)))
		}
		if fullForward {
			nav = nil
			if more {
				nav = append(nav, l.T("read.page_more", c.ID, w.pub(msgs[len(msgs)-1].RID)))
			} else if open {
				nav = append(nav, l.T("read.end_updated"))
			} else {
				nav = append(nav, l.T("read.end"))
			}
		}
		if len(nav) > 0 {
			o.Tail(l.T("read.paging", strings.Join(dedupe(nav), " | ")))
		}
		return o
	})
	if !ok {
		return w.tooSmall()
	}
	// a forward full read that showed the rest of the chat moves the cursor
	if open && !more && len(kept) == len(msgs) {
		r.finishFullRead(ctx, c)
	}
	return w.text(o)
}

func dedupe(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range s {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// ---------- wa_chat_context ----------

func (r *Reader) chatContext(ctx context.Context, in tools.ContextIn) ipc.Response {
	w, err := r.world(ctx)
	if err != nil {
		return fail(err)
	}
	l := w.l
	c, err := w.findChat(in.Chat)
	if err != nil {
		return fail(err)
	}
	w.aboutChat = c.ID
	total, last := r.countAfter(ctx, w, c, 0)
	cur := r.chatCursor(ctx, c)
	sum := r.latestSummary(ctx, c)
	o := newOut()
	o.Head(l.T("read.info_head", c.ID, total, w.pub(last)))
	if cur > 0 {
		n, _ := r.countAfter(ctx, w, c, cur)
		h := l.T("read.info_cursor", w.pub(cur), n)
		if n > 0 {
			h += l.T("read.info_more", c.ID)
		}
		o.Head(h + ".")
	} else {
		o.Head(l.T("read.info_unread"))
	}
	o.Data(l.T("chats.chat_name", w.chatName(c, 80)))
	if sum == nil {
		o.Head(l.T("summary.none"))
		return w.text(o)
	}
	created := sum.created
	if t, err := time.Parse(time.RFC3339, sum.created); err == nil {
		created = l.DateTime(t.In(w.loc))
	}
	n, _ := r.countAfter(ctx, w, c, sum.upto)
	o.Head(l.T("summary.covers", w.pub(sum.upto), created, n))
	o.Data(l.T("summary.head"))
	o.Data(w.hideText(sum.text))
	return w.text(o)
}

// ---------- wa_save_summary ----------

func (r *Reader) saveSummary(ctx context.Context, in tools.SummaryIn) ipc.Response {
	w, err := r.world(ctx)
	if err != nil {
		return fail(err)
	}
	l := w.l
	c, err := w.findChat(in.Chat)
	if err != nil {
		return fail(err)
	}
	s := strings.TrimSpace(in.Summary)
	if s == "" {
		return fail(errors.New(l.T("summary.empty")))
	}
	if n := utf8.RuneCountInString(s); n > w.cfg.Limits.SummaryMaxChars {
		return fail(errors.New(l.T("summary.too_long", n, w.cfg.Limits.SummaryMaxChars)))
	}
	upto := r.chatCursor(ctx, c)
	if upto == 0 {
		return fail(errors.New(l.T("summary.no_cursor")))
	}
	if _, err := r.DB.ExecContext(ctx, `INSERT INTO chat_summaries (chat_id, upto_rid, summary, created_at) VALUES (?, ?, ?, ?)`,
		c.ID, upto, s, r.now().UTC().Format(time.RFC3339)); err != nil {
		return fail(err)
	}
	note := ""
	var fr int
	_ = r.DB.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_fullread WHERE chat_id = ? AND start_rid > 0`, c.ID).Scan(&fr)
	if fr > 0 {
		note = l.T("summary.partial_note")
	}
	return plain(l.T("summary.saved", w.pub(upto), utf8.RuneCountInString(s), note))
}
