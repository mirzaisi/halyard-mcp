// Package reader runs the read tools inside the daemon. It is the only code
// that turns archived messages into text for the assistant, and it applies
// the read policy to every query. halyard-mcp only forwards calls to it.
package reader

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/i18n"
	"halyard/internal/ipc"
	"halyard/internal/policy"
	"halyard/internal/seal"
	"halyard/internal/tools"
)

// Reader answers tool calls.
type Reader struct {
	DB  *archive.DB
	Cfg func() (*config.Config, error)
	// Rules returns the readable-chat list from the daemon's store, with the
	// pause applied. nil or an error: nothing is readable.
	Rules   func(ctx context.Context) (*policy.Rules, error)
	Files   *seal.Vault
	OpenDir string // where wa_open_media puts decrypted copies
	Now     func() time.Time
	// State returns the daemon's connection state (state, detail).
	State func() (string, string)
	// Sending reports whether approved sending is possible, and why not.
	Sending func(ctx context.Context) (on bool, reason string)
	// InChat reports whether approval in the chat is switched on and offered
	// to the calling connection's client (wa_status then names Allow in
	// Claude's question too). nil: off.
	InChat func(ctx context.Context) bool
	// NoAsk reports whether sending without asking is switched on and offered
	// to the calling connection's client (wa_status then says so: nothing is
	// asked before such a send). nil: off.
	NoAsk func(ctx context.Context) bool
	// Shown gets the received messages an answer showed in full, after the
	// answer was written to the pipe (read receipts while private reading is
	// off; the daemon decides). nil: nothing is reported.
	Shown func(refs []archive.ReadRef)
	// Private reports whether private reading is on (wa_status).
	Private func(ctx context.Context) bool
	// Hiding reports whether one-time codes and card numbers are hidden from
	// the assistant (the daemon's signed setting, hide.go). nil: hidden.
	Hiding  func(ctx context.Context) bool
	Version string
	// Update is a newer Halyard version found by the daemon's update check
	// (internal/update), "" when none; nil: no check. Only the version
	// reaches wa_status, never the release's own text.
	Update func() string
	// Account is the linked account's phone-number JID, "" when not linked
	// (the window's app.link). Store is the store file (its size).
	Account func() string
	Store   string

	idMu  sync.Mutex
	idKey []byte // key of the assistant's message numbers (pubid.go)

	sessOnce sync.Once
	session  *session // app.go: client names per connection, last reads

	totOnce sync.Once
	tot     *totals // totals.go: running message totals per stored chat id
}

type handler func(ctx context.Context, r *Reader, raw json.RawMessage) ipc.Response

func bind[In any](f func(r *Reader, ctx context.Context, in In) ipc.Response) handler {
	return func(ctx context.Context, r *Reader, raw json.RawMessage) ipc.Response {
		var in In
		if len(raw) > 0 && string(raw) != "null" {
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&in); err != nil {
				return ipc.Response{IsError: true, Text: "invalid arguments: " + err.Error()}
			}
		}
		return f(r, ctx, in)
	}
}

// Methods is the complete pipe interface. There is no send, approve, delete
// or mark-read method; a test checks this list.
var Methods = map[string]handler{
	tools.Status:      bind((*Reader).status),
	tools.Overview:    bind((*Reader).overview),
	tools.ListChats:   bind((*Reader).listChats),
	tools.Read:        bind((*Reader).read),
	tools.Search:      bind((*Reader).search),
	tools.GetMessage:  bind((*Reader).getMessage),
	tools.ChatContext: bind((*Reader).chatContext),
	tools.SaveSummary: bind((*Reader).saveSummary),
	tools.MarkChecked: bind((*Reader).markChecked),
	tools.OpenMedia:   bind((*Reader).openMedia),
	tools.OwnerChats:  bind((*Reader).ownerChats),
	tools.OwnerState:  bind((*Reader).ownerState),
	tools.OwnerConfig: bind((*Reader).ownerConfig),
	tools.Ping:        bind((*Reader).ping),
}

// Call runs one method. It never panics into the caller.
func (r *Reader) Call(ctx context.Context, method string, params json.RawMessage) (resp ipc.Response) {
	defer func() {
		if p := recover(); p != nil {
			resp = ipc.Response{IsError: true, Text: "internal error"}
		}
	}()
	h := Methods[method]
	if h == nil {
		h = AppMethods[method]
	}
	if h == nil {
		return ipc.Response{IsError: true, Text: "unknown method"}
	}
	return h(withTool(ctx, method), r, params)
}

func (r *Reader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// lang returns the localizer even when the config is broken.
func (r *Reader) lang() i18n.L {
	if c, err := r.Cfg(); err == nil && c != nil {
		return i18n.New(c.Language)
	}
	return i18n.New("en")
}

// errNoRules is returned when the reader has no list at all.
var errNoRules = errors.New("no readable-chat list")

// rules returns the store's list. Any problem means nothing is readable.
func (r *Reader) rules(ctx context.Context) (*policy.Rules, error) {
	if r.Rules == nil {
		return nil, errNoRules
	}
	rl, err := r.Rules(ctx)
	if err == nil && rl == nil {
		err = errNoRules
	}
	return rl, err
}

// world loads the policy snapshot. A broken config, a broken or missing list
// and a pause all fail closed.
func (r *Reader) world(ctx context.Context) (*world, error) {
	cfg, err := r.Cfg()
	if err != nil || cfg == nil {
		return nil, fmt.Errorf("%s", r.lang().T("draft.config_error", err))
	}
	rules, err := r.rules(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s", r.lang().T("policy.unreadable"))
	}
	if rules.Paused {
		return nil, fmt.Errorf("%s", r.lang().T("policy.paused"))
	}
	w, err := loadWorld(ctx, r.DB.Read, cfg, rules, r.now())
	if err != nil {
		return nil, err
	}
	w.shown = r.Shown
	if w.pid, err = r.ids(ctx); err != nil {
		return nil, err
	}
	r.setHiding(ctx, w)
	w.logRead = r.readLogger(ctx)
	return w, nil
}

// text renders the answer. Received messages it shows in full are handed to
// the Shown hook only after the answer went out (ipc.Response.After).
// cutNote is what an answer cut at max_output_chars says.
func (w *world) cutNote() string {
	return w.l.T("out.cut", w.cfg.Limits.MaxOutputChars)
}

// tooSmall is the answer when not even one shortened message line fits in
// limits.max_output_chars (fitPage's ok is false). It says so plainly and
// never "That is all": nothing was shown, and no cursor or paging hint
// moved. The config refuses such limits (config.MinOutputChars); this is
// the second guard.
func (w *world) tooSmall() ipc.Response {
	w.aboutChat = "" // nothing was shown: not a read
	o := newOut()
	o.Head(w.l.T("read.too_small",
		w.cfg.Limits.MaxOutputChars, config.MinOutputChars))
	resp := w.text(o)
	resp.IsError = true
	return resp
}

func (w *world) text(o *out) ipc.Response {
	resp := ipc.Response{Text: o.String(w.cfg.Limits.MaxOutputChars, w.cutNote())}
	if o.track {
		w.lastShown = len(o.shown)
	}
	if refs, hook := o.shown, w.shown; o.track && len(refs) > 0 && hook != nil {
		resp.After = func() { hook(refs) }
	}
	// the read log: what this answer showed, per chat (readlog.go)
	per := o.perChat
	if w.aboutChat != "" {
		if per == nil {
			per = map[string]int{}
		}
		per[w.aboutChat] += 0
	}
	if log := w.logRead; len(per) > 0 && log != nil {
		resp.Record = func() { log(per) }
	}
	return resp
}

func plain(s string) ipc.Response { return ipc.Response{Text: s} }

func fail(err error) ipc.Response { return ipc.Response{IsError: true, Text: err.Error()} }

func clamp(n, def, max int) int {
	if n <= 0 {
		n = def
	}
	if n > max {
		n = max
	}
	return n
}

func (r *Reader) kv(ctx context.Context, key string) string {
	var v string
	_ = r.DB.Read.QueryRowContext(ctx, `SELECT value FROM kv WHERE key = ?`, key).Scan(&v)
	return v
}

func (r *Reader) setKV(ctx context.Context, pairs ...string) error {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	for i := 0; i+1 < len(pairs); i += 2 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO kv (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, pairs[i], pairs[i+1]); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (r *Reader) cursor(ctx context.Context) int64 {
	n, _ := strconv.ParseInt(r.kv(ctx, "last_checked_rid"), 10, 64)
	return n
}

func (r *Reader) ping(ctx context.Context, _ struct{}) ipc.Response {
	return plain("pong " + r.Version)
}

// ---------- wa_status ----------

// stateText maps a connection state word to the key of its text.
var stateText = map[string]string{
	"connected": "state.connected", "connecting": "state.connecting", "reconnecting": "state.reconnecting", "syncing_history": "state.history",
	"needs_pairing": "state.pairing_needed", "pairing": "state.waiting_qr", "logged_out": "state.logged_out",
	"temp_banned": "state.restricted", "outdated": "state.outdated", "stream_replaced": "state.session_taken",
	"starting": "state.starting", "stopped": "state.stopped", "connect_failure": "state.conn_error", "store_error": "state.write_error",
	"locked": "state.locked", "banned": "state.banned", "connect_stopped": "state.conn_stopped",
}

func (r *Reader) status(ctx context.Context, _ tools.StatusIn) ipc.Response {
	l := r.lang()
	db := r.DB.Read
	g := func(k string) string { return archive.GetMeta(ctx, db, k) }
	cfg, cfgErr := r.Cfg()
	loc := config.SystemZone()
	if cfg != nil {
		loc = cfg.Location()
	}
	fmtT := func(s string) string {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return "-"
		}
		return l.DateTime(t.In(loc))
	}
	state, detail := r.State()
	st := state
	if key, ok := stateText[state]; ok {
		st = l.T(key)
	}
	o := newOut()
	o.Head(l.T("status.state", st))
	if detail != "" {
		o.Head(l.T("status.detail", clean(Redacted(detail), 200)))
	}
	if state == tools.StateNeedsPairing || state == tools.StatePairing {
		// never linked: only the person can link it, in Halyard's app
		o.Head(l.T("pair.hint"))
	}
	// Times and counts cover readable chats only: the time of the
	// newest live message comes from readable chats, and the history queue
	// is described without numbers (its chunks hold every chat).
	rules, rulesErr := r.rules(ctx)
	var w *world
	if cfg != nil && rulesErr == nil && !rules.Paused {
		w, _ = loadWorld(ctx, db, cfg, rules, r.now())
	}
	lastNew, total := "-", 0
	if w != nil {
		if jids := w.allowedJIDs(); len(jids) > 0 {
			// totals only over readable chats, in one pass (two took twice
			// as long: 1.4 s with 146,000 readable messages)
			cond, args := w.chatCond(jids)
			var at sql.NullInt64
			_ = db.QueryRowContext(ctx, `SELECT COUNT(*), MAX(CASE WHEN m.source = 'live' THEN m.inserted_at END) FROM messages m WHERE `+cond, args...).Scan(&total, &at)
			if at.Valid && at.Int64 > 0 {
				lastNew = l.DateTime(time.Unix(at.Int64, 0).In(loc))
			}
		}
	}
	o.Head(l.T("status.last", lastNew, fmtT(g("last_backup"))))
	var pending, stuck int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM history_queue WHERE status != 'done'`).Scan(&pending)
	if pending > 0 {
		o.Head(l.T("status.history_busy"))
	}
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM history_queue WHERE status = 'retry' AND attempts >= 6`).Scan(&stuck)
	if stuck > 0 {
		o.Head(l.T("status.history_failed"))
	}
	if cfgErr != nil {
		o.Head(l.T("status.config_error", cfgErr))
	}
	switch {
	case rulesErr != nil:
		o.Head(l.T("policy.unreadable_warn"))
	case rules.Paused:
		o.Head(l.T("policy.paused_status"))
	}
	if w != nil {
		o.Head(l.T("status.readable", len(w.allowedChats()), total, rules.Mode))
		if t, err := time.Parse(time.RFC3339, g("last_phone_activity")); err == nil && r.now().Sub(t) > 10*24*time.Hour {
			o.Head(l.T("status.phone_inactive", int(r.now().Sub(t).Hours()/24)))
		}
	}
	if r.Private == nil || r.Private(ctx) {
		o.Head(l.T("status.private_on"))
	} else {
		o.Head(l.T("status.private_off"))
	}
	if r.hiding(ctx) {
		o.Head(l.T("status.hiding_on"))
	} else {
		o.Head(l.T("status.hiding_off"))
	}
	on, why := false, l.T("status.no_approval")
	if r.Sending != nil {
		on, why = r.Sending(ctx)
	}
	if on && r.InChat != nil && r.InChat(ctx) {
		o.Head(l.T("status.sending_drafts_chat"))
		if r.NoAsk != nil && r.NoAsk(ctx) {
			o.Head(l.T("status.noask"))
		}
	} else if on {
		o.Head(l.T("status.sending_drafts"))
	} else {
		o.Head(l.T("status.sending_off", why))
	}
	if r.Update != nil {
		if v := r.Update(); v != "" {
			o.Head(l.T("status.update", v))
		}
	}
	return plain(o.String(0, ""))
}

// Redacted masks long digit runs in daemon state details.
func Redacted(s string) string {
	var b strings.Builder
	run := 0
	for i, r := range s {
		if r >= '0' && r <= '9' {
			run++
			continue
		}
		if run > 0 {
			b.WriteString(maskRun(s[i-run : i]))
			run = 0
		}
		b.WriteRune(r)
	}
	if run > 0 {
		b.WriteString(maskRun(s[len(s)-run:]))
	}
	return b.String()
}

func maskRun(d string) string {
	if len(d) < 6 {
		return d
	}
	return "…" + d[len(d)-2:]
}

// ---------- wa_list_chats ----------

func (r *Reader) listChats(ctx context.Context, in tools.ListIn) ipc.Response {
	w, err := r.world(ctx)
	if err != nil {
		return fail(err)
	}
	l := w.l
	limit := clamp(in.Limit, 30, 100)
	cur := r.cursor(ctx)
	type row struct {
		c          *Chat
		last       int64
		total, new int
	}
	var rows []row
	fq := policy.Fold(in.Query)
	matched := 0
	for _, c := range w.allowedChats() {
		if fq != "" && !strings.Contains(policy.Fold(c.Name), fq) {
			continue
		}
		matched++
		var last sql.NullInt64
		var total int
		var nw sql.NullInt64
		cond, args := w.chatCond(c.JIDs)
		_ = r.DB.Read.QueryRowContext(ctx, `SELECT MAX(m.ts), COUNT(*), SUM(CASE WHEN m.rid > ? THEN 1 ELSE 0 END) FROM messages m WHERE `+cond,
			append([]any{cur}, args...)...).Scan(&last, &total, &nw)
		if in.OnlyNew && nw.Int64 == 0 {
			continue
		}
		rows = append(rows, row{c, last.Int64, total, int(nw.Int64)})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].last > rows[j].last })
	o := newOut()
	if len(rows) == 0 {
		if len(w.allowedChats()) == 0 {
			o.Head(l.T("policy.none_allowed"))
		} else if fq != "" && matched == 0 {
			// the same next step as a chat asked for by name
			o.Head(l.T("chats.no_match_q", clean(in.Query, 80)))
		} else {
			o.Head(l.T("chats.no_match"))
		}
		return w.text(o)
	}
	o.Head(l.T("chats.list_head", len(rows)))
	for i, rw := range rows {
		if i == limit {
			o.Tail(l.T("chats.list_more", len(rows)-limit))
			break
		}
		lt := "-"
		if rw.last > 0 {
			lt = l.ShortDate(time.Unix(rw.last, 0).In(w.loc)) + " " + time.Unix(rw.last, 0).In(w.loc).Format("15:04")
		}
		kind := ""
		if rw.c.IsGroup {
			kind = l.T("chats.group_suffix")
		}
		o.Data(l.T("chats.list_row", w.chatName(rw.c, 80), kind, rw.c.ID, lt, rw.new, rw.total))
	}
	return w.text(o)
}

// ---------- wa_overview ----------

// Since the last check the overview reads the rows after the mark, and it
// always finds the newest readable row. Each has two ways, chosen by size
// (TestOverviewReadsByRowID, TestOverviewQuietAmongBusy):
//
//   - by row id: costs the rows after the mark, readable or not. Right when
//     they are few: left to choose, SQLite walked every message of every
//     readable chat through the (chat_jid, ts) index and sorted them, 0.8 s
//     on every answer with 146,000 readable messages.
//   - through the (chat_jid, ts) index, whose entries hold the row id:
//     costs the index entries of the readable chats, whatever the hidden
//     chats hold. Right when many rows follow the mark: 6 quiet readable
//     chats among 340,000 newer hidden messages took 2 to 5 s by row id
//     (review-4 M1), and the time grew with the hidden chats' activity.
//
// ridScanMax is the most rows after the mark read by row id. Tests change it.
var ridScanMax int64 = 2000

// afterMarkFrom is the FROM of a query over the rows in (cur, maxRID].
func afterMarkFrom(cur, maxRID int64) string {
	if maxRID-cur <= ridScanMax {
		return "messages m NOT INDEXED"
	}
	return "messages m INDEXED BY messages_chat_ts"
}

// overviewFrom: since the last check (where is "m.rid > ?") as
// afterMarkFrom; a time window (since, or the first 24 hours) keeps the
// planner's choice.
func overviewFrom(where string, cur, maxRID int64) string {
	if where == "m.rid > ?" {
		return afterMarkFrom(cur, maxRID)
	}
	return "messages m"
}

// uptoQuery looks for the newest readable row among the last ridScanMax rows
// of the snapshot, newest first by row id. The caller adds the chat
// condition.
const uptoQuery = `SELECT m.rid FROM messages m NOT INDEXED WHERE m.rid > ? AND m.rid <= ? AND `

// chatTopQuery is a chat's newest row at or below a row id, read from the
// (chat_jid, ts) index alone.
const chatTopQuery = `SELECT MAX(rid) FROM messages INDEXED BY messages_chat_ts WHERE chat_jid = ? AND rid <= ?`

// newestReadable is the newest row at or below maxRID that the chat
// condition lets through, 0 when there is none: first among the last
// ridScanMax rows by row id (busy readable chats find it there), else per
// readable chat its newest row from the index, the largest of them checked
// against the whole condition; one it hides (a denied sender, a superseded
// placeholder) gives way to its chat's next newest.
func (r *Reader) newestReadable(ctx context.Context, w *world, jids []string, maxRID int64) (int64, error) {
	db := r.DB.Read
	cond, cargs := w.chatCond(jids)
	low := max(maxRID-ridScanMax, 0)
	var upto int64
	err := db.QueryRowContext(ctx, uptoQuery+cond+` ORDER BY m.rid DESC LIMIT 1`, append([]any{low, maxRID}, cargs...)...).Scan(&upto)
	if err == nil || !errors.Is(err, sql.ErrNoRows) || low == 0 {
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return upto, err
	}
	top, err := db.PrepareContext(ctx, chatTopQuery)
	if err != nil {
		return 0, err
	}
	defer top.Close()
	next := func(jid string, at int64) (int64, error) {
		var n sql.NullInt64
		err := top.QueryRowContext(ctx, jid, at).Scan(&n)
		return n.Int64, err
	}
	tops := map[string]int64{}
	for _, j := range jids {
		if _, ok := tops[j]; ok {
			continue
		}
		n, err := next(j, low)
		if err != nil {
			return 0, err
		}
		tops[j] = n
	}
	shows := `SELECT COUNT(*) FROM messages m WHERE m.rid = ? AND ` + cond
	for tries := 0; ; tries++ {
		best, at := "", int64(0)
		for j, n := range tops {
			if n > at {
				best, at = j, n
			}
		}
		if at == 0 {
			return 0, nil
		}
		if tries == 32 {
			// many hidden in a row: the whole condition over the readable
			// chats' rows up to there
			var n sql.NullInt64
			err := db.QueryRowContext(ctx, `SELECT MAX(m.rid) FROM messages m INDEXED BY messages_chat_ts WHERE m.rid <= ? AND `+cond,
				append([]any{at}, cargs...)...).Scan(&n)
			return n.Int64, err
		}
		var ok int
		if err := db.QueryRowContext(ctx, shows, append([]any{at}, cargs...)...).Scan(&ok); err != nil {
			return 0, err
		}
		if ok > 0 {
			return at, nil
		}
		n, err := next(best, at-1)
		if err != nil {
			return 0, err
		}
		tops[best] = n
	}
}

func (r *Reader) overview(ctx context.Context, in tools.OverviewIn) ipc.Response {
	w, err := r.world(ctx)
	if err != nil {
		return fail(err)
	}
	l := w.l
	jids := w.allowedJIDs()
	o := newOut()
	if len(jids) == 0 {
		o.Head(l.T("policy.none_allowed"))
		return w.text(o)
	}
	cur := r.cursor(ctx)
	where := "m.rid > ?"
	var arg any = cur
	window := l.T("ov.since_check")
	if ct := r.kv(ctx, "last_checked_at"); ct != "" && in.Since == "" {
		if t, err := time.Parse(time.RFC3339, ct); err == nil {
			window = l.T("ov.since_check_at", l.DateTime(t.In(w.loc)))
		}
	}
	if in.Since == "" && cur == 0 {
		where, arg, window = "m.ts >= ?", r.now().Add(-24*time.Hour).Unix(), l.T("ov.last_24h")
	}
	if in.Since != "" {
		t, err := w.parseTime(in.Since)
		if err != nil {
			return fail(err)
		}
		where, arg, window = "m.ts >= ?", t.Unix(), l.T("ov.after", l.DateTime(t.In(w.loc)))
	}
	// snapshot first, so messages arriving meanwhile are never marked unseen
	var maxRID int64
	_ = r.DB.Read.QueryRowContext(ctx, `SELECT COALESCE(MAX(rid),0) FROM messages`).Scan(&maxRID)
	cond, cargs := w.chatCond(jids)
	rows, err := r.DB.Read.QueryContext(ctx, `SELECT `+msgCols+` FROM `+overviewFrom(where, cur, maxRID)+` WHERE `+where+` AND m.rid <= ? AND `+cond+` ORDER BY m.rid`,
		append([]any{arg, maxRID}, cargs...)...)
	if err != nil {
		return fail(err)
	}
	msgs, err := w.scanMsgs(rows)
	if err != nil {
		return fail(err)
	}
	// the mark moves to the newest readable message of the snapshot, never
	// to the global newest, so it does not move when only a denied chat got
	// messages
	upto, err := r.newestReadable(ctx, w, jids, maxRID)
	if err != nil {
		upto = 0
	}
	_ = r.setKV(ctx, r.overviewKey(ctx), strconv.FormatInt(upto, 10))
	markHint := ""
	if upto > 0 {
		markHint = l.T("ov.mark_hint", w.pub(upto))
	}
	if in.Since != "" && cur > 0 {
		var skipped int
		_ = r.DB.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+afterMarkFrom(cur, maxRID)+` WHERE m.rid > ? AND m.rid <= ? AND m.ts < ? AND `+cond,
			append([]any{cur, maxRID, arg}, cargs...)...).Scan(&skipped)
		if skipped > 0 {
			markHint = l.T("ov.older_note", skipped)
		}
	}
	if len(msgs) == 0 {
		o.Head(l.T("ov.none", window))
		if markHint != "" {
			o.Tail(markHint)
		}
		return w.text(o)
	}
	type agg struct {
		c       *Chat
		n       int
		last    *Msg
		flagged []*Msg
	}
	var voice []*Msg
	for _, m := range msgs {
		if !m.FromMe && isAudio(m.Kind) {
			voice = append(voice, m)
		}
	}
	_ = w.decorate(ctx, r.DB.Read, voice) // transcripts, so keyword flags see them
	by := map[*Chat]*agg{}
	var flagged []*Msg
	for _, m := range msgs {
		c := w.byJID[m.ChatJID]
		if c == nil {
			continue
		}
		g := by[c]
		if g == nil {
			g = &agg{c: c}
			by[c] = g
		}
		g.n++
		g.last = m
		if !m.FromMe {
			kind, detail := policy.FlagReason(w.cfg, policy.Chat{JIDs: c.JIDs, IsGroup: c.IsGroup}, []string{m.SenderJID, w.lidToPN[m.SenderJID]}, strings.TrimSpace(m.Body+" "+m.Transcript))
			switch kind {
			case policy.FlagChat:
				m.Flag = l.T("ov.chat")
			case policy.FlagPerson:
				m.Flag = l.T("ov.person", detail)
			case policy.FlagKeyword:
				m.Flag = l.T("ov.keyword", detail)
			}
			if m.Flag != "" {
				flagged = append(flagged, m)
			}
		}
	}
	var groups []*agg
	for _, g := range by {
		groups = append(groups, g)
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].last.RID > groups[j].last.RID })
	var lastShown []*Msg
	for _, g := range groups {
		lastShown = append(lastShown, g.last)
	}
	_ = w.decorate(ctx, r.DB.Read, append(append([]*Msg{}, flagged...), lastShown...))

	maxChars := w.cfg.Limits.MaxCharsPerMessage
	o.Head(l.T("ov.window", window, len(msgs), len(groups)))
	if len(flagged) > 0 {
		capN := w.cfg.Limits.MaxMessagesPerCall
		o.Data(l.T("ov.flagged", len(flagged)))
		show := flagged
		if len(show) > capN {
			show = show[len(show)-capN:]
			o.Data(l.T("ov.flagged_cut", capN))
		}
		w.formatList(o, show, maxChars, true)
	}
	o.Data(l.T("ov.chats_head"))
	for i, g := range groups {
		if i == w.cfg.Limits.MaxChatsPerOverview {
			o.Data(l.T("ov.chats_more", len(groups)-i))
			break
		}
		o.Data(l.T("ov.chat_row", w.chatName(g.c, 80), g.c.ID, g.n, l.ShortDate(g.last.TS.In(w.loc)), w.formatMsg(g.last, 140, false)))
		o.noteMsg(g.c.ID, g.last)
	}
	if markHint != "" {
		o.Tail(markHint)
	}
	return w.text(o)
}

// ---------- wa_search ----------

func queryTokens(q string) []string {
	return strings.FieldsFunc(policy.Fold(q), func(r rune) bool {
		return !(r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r > 127)
	})
}

// wordToken reports whether the search index can match tok: it holds a
// letter, digit or underscore. The unicode61 tokenizer drops everything
// else (emoji, symbols), so such a token would match nothing.
func wordToken(tok string) bool {
	for _, r := range tok {
		if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func ftsQuery(q string) string {
	var parts []string
	for _, tok := range queryTokens(q) {
		if !wordToken(tok) {
			continue
		}
		parts = append(parts, `"`+strings.ReplaceAll(tok, `"`, `""`)+`"*`)
		if len(parts) == 16 {
			break
		}
	}
	return strings.Join(parts, " ")
}

// symbolTokens are the query parts made only of emoji or other symbols
// (BUGS_FOUND 10). The index cannot see them, so search matches them in the
// message text itself, without the variation selectors that Fold removes
// from the query. At most 8, each at most 32 characters.
func symbolTokens(q string) []any {
	var out []any
	for _, tok := range queryTokens(q) {
		if wordToken(tok) {
			continue
		}
		if r := []rune(tok); len(r) > 32 {
			tok = string(r[:32])
		}
		out = append(out, tok)
		if len(out) == 8 {
			break
		}
	}
	return out
}

// searchRounds caps the batches one search reads while hits are left out
// because only a hidden code matched them.
const searchRounds = 5

const symbolMatch = `instr(replace(replace(COALESCE(m.body, ''), char(65039), ''), char(65038), ''), ?) > 0`

func (r *Reader) search(ctx context.Context, in tools.SearchIn) ipc.Response {
	w, err := r.world(ctx)
	if err != nil {
		return fail(err)
	}
	l := w.l
	fq, syms := ftsQuery(in.Query), symbolTokens(in.Query)
	if fq == "" && len(syms) == 0 {
		return fail(errors.New(l.T("search.empty")))
	}
	jids := w.allowedJIDs()
	if in.Chat != "" {
		c, err := w.findChat(in.Chat)
		if err != nil {
			return fail(err)
		}
		jids = c.JIDs
	}
	o := newOut()
	if len(jids) == 0 {
		o.Head(l.T("chats.allowlist_empty"))
		return w.text(o)
	}
	limit := clamp(in.Limit, 20, w.cfg.Limits.MaxMessagesPerCall)
	cond, cargs := w.chatCond(jids)
	conds := []string{cond}
	args := cargs
	if in.Since != "" {
		t, err := w.parseTime(in.Since)
		if err != nil {
			return fail(err)
		}
		conds, args = append(conds, "m.ts >= ?"), append(args, t.Unix())
	}
	if in.Until != "" {
		c, v, err := w.untilCond(in.Until)
		if err != nil {
			return fail(err)
		}
		conds, args = append(conds, c), append(args, v)
	}
	if in.Before > 0 {
		before := w.rid(in.Before)
		var ts int64
		if err := r.DB.Read.QueryRowContext(ctx, `SELECT m.ts FROM messages m WHERE m.rid = ? AND `+cond, append([]any{before}, cargs...)...).Scan(&ts); err != nil {
			return fail(errors.New(l.T("msg.not_found", in.Before)))
		}
		conds, args = append(conds, "(m.ts < ? OR (m.ts = ? AND m.rid < ?))"), append(args, ts, ts, before)
	}
	// text, edited text (negative rowid) and voice transcripts
	var match string
	var margs []any
	if fq != "" {
		match = `(m.rid IN (SELECT ABS(rowid) FROM msg_fts WHERE msg_fts MATCH ?)
		OR EXISTS (SELECT 1 FROM transcripts t WHERE t.chat_jid = m.chat_jid AND t.msg_id = m.msg_id AND ` + transcriptMatch(in.Query) + `))`
		margs = append([]any{fq}, transcriptArgs(in.Query)...)
	}
	// emoji and symbols: matched in the message text (see symbolTokens)
	for range syms {
		if match != "" {
			match += " AND "
		}
		match += symbolMatch
	}
	margs = append(margs, syms...)
	q := `SELECT ` + msgCols + ` FROM messages m WHERE ` + match + ` AND ` + strings.Join(conds, " AND ") + ` ORDER BY m.ts DESC, m.rid DESC LIMIT ? OFFSET ?`
	// While codes are hidden, a hit only a hidden code explains is left out
	// (searchVisible), so the search never confirms one; the next rows are
	// read until the page is full (at most searchRounds batches).
	var msgs []*Msg
	batch, more := limit+1, false
	type key struct{ chat, id string }
	seen := map[key]bool{}
	for round, off := 0, 0; ; round, off = round+1, off+batch {
		rows, err := r.DB.Read.QueryContext(ctx, q, append(append(append([]any{}, margs...), args...), batch, off)...)
		if err != nil {
			return fail(errors.New(l.T("search.error", err)))
		}
		got, err := w.scanMsgs(rows)
		if err != nil {
			return fail(err)
		}
		_ = w.decorate(ctx, r.DB.Read, got)
		for _, m := range got {
			k := key{w.canon(m.ChatJID), m.MsgID}
			if !seen[k] && w.searchVisible(m, in.Query) {
				msgs = append(msgs, m)
			}
			seen[k] = true
		}
		full := len(got) == batch
		if len(msgs) > limit || !full || !w.hide {
			break
		}
		if round+1 == searchRounds {
			more = true // stopped early: there may be older hits
			break
		}
	}
	if len(msgs) > limit {
		msgs, more = msgs[:limit], true
	}
	if len(msgs) == 0 {
		o.Head(l.T("search.none"))
		return w.text(o)
	}
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	o.Head(l.T("search.head", len(msgs)))
	w.formatList(o, msgs, w.cfg.Limits.MaxCharsPerMessage, true)
	if more {
		o.Tail(l.T("search.older", w.pub(msgs[0].RID)))
	}
	return w.text(o)
}

// transcriptMatch matches every query word inside the transcript text. Both
// sides are folded like the search index (policy.Fold, in SQL hy_fold):
// case, accents and the Turkish İ/I/ı. SQLite's lower() and LIKE fold only
// ASCII letters, so "istanbul" did not find "İstanbul" in a transcript.
func transcriptMatch(q string) string {
	n := len(transcriptArgs(q))
	if n == 0 {
		return "0"
	}
	return strings.TrimSuffix(strings.Repeat("instr(hy_fold(t.text), ?) > 0 AND ", n), " AND ")
}

// transcriptArgs are the query's words as the index sees them (queryTokens,
// already folded), at most 16 like ftsQuery.
func transcriptArgs(q string) []any {
	var out []any
	for _, tok := range queryTokens(q) {
		if !wordToken(tok) {
			continue
		}
		out = append(out, tok)
		if len(out) == 16 {
			break
		}
	}
	return out
}

// ---------- wa_get_message ----------

// msgByID returns a message only if its chat is readable and its sender is
// not hidden; otherwise "not found", the same answer as for a missing id.
// id is the assistant's number (pubid.go).
func (r *Reader) msgByID(ctx context.Context, w *world, id int64) (*Msg, *Chat, error) {
	notFound := errors.New(w.l.T("msg.not_found", id))
	rid := w.rid(id)
	if rid == 0 {
		return nil, nil, notFound
	}
	gone, ga := w.goneFilter()
	rows, err := r.DB.Read.QueryContext(ctx, `SELECT `+msgCols+` FROM messages m WHERE m.rid = ?`+gone, append([]any{rid}, ga...)...)
	if err != nil {
		return nil, nil, err
	}
	msgs, _ := scanRows(rows)
	if len(msgs) == 0 {
		return nil, nil, notFound
	}
	m := msgs[0]
	w.hideMsg(m)
	c := w.byJID[m.ChatJID]
	if c == nil || !c.Allowed || (!m.FromMe && w.hidesSender(m.SenderJID)) {
		return nil, nil, notFound
	}
	return m, c, nil
}

func (r *Reader) getMessage(ctx context.Context, in tools.GetIn) ipc.Response {
	w, err := r.world(ctx)
	if err != nil {
		return fail(err)
	}
	l := w.l
	m, c, err := r.msgByID(ctx, w, in.ID)
	if err != nil {
		return fail(err)
	}
	_ = w.decorate(ctx, r.DB.Read, []*Msg{m})
	w.aboutChat = c.ID
	o := newOut()
	o.track = true
	o.Head(l.T("msg.head", w.pub(m.RID), c.ID))
	o.Data(fmt.Sprintf("#%d | %s | %s | %s", w.pub(m.RID), clean(c.Name, 80), m.TS.In(w.loc).Format("2006-01-02 15:04:05"), clean(w.senderName(m.SenderJID, m.PushName, m.FromMe), 80)))
	line := l.T("msg.type", w.label(m.Kind))
	if m.MediaName != "" {
		line += l.T("msg.file_name", clean(m.MediaName, 120))
	}
	if m.MediaSize > 0 {
		line += fmt.Sprintf(" | %d KB", m.MediaSize/1024)
	}
	if m.HasMedia {
		line += l.T("msg.stored_file", w.pub(m.RID))
	} else if w.notFetched(m) {
		line += l.T("note.not_fetched", w.cfg.Media.AutoDownloadDays)
	}
	o.Data(line)
	// a single message is capped too
	bodyMax := w.cfg.Limits.MaxOutputChars / 2
	body, rest := truncate(oneLine(m.Body), bodyMax)
	o.Data(l.T("msg.text"))
	o.Data(body)
	if rest > 0 {
		o.Data(l.T("msg.more_chars", rest))
	}
	m.Cut = rest > 0
	if m.EditedText != "" {
		t, erest := truncate(oneLine(m.EditedText), bodyMax/2)
		o.Data(l.T("msg.edited_text"))
		o.Data(t)
		m.Cut = m.Cut || erest > 0
	}
	if !m.Disappears.IsZero() && !w.now.Before(m.Disappears) {
		o.Data(l.T("note.disappeared"))
	}
	if m.Transcript != "" {
		o.Data(l.T("msg.voice_text"))
		o.Data(oneLine(m.Transcript))
	} else if isAudio(m.Kind) && m.HasMedia {
		if m.TranscribeErr {
			o.Data(l.T("msg.voice_failed"))
		} else {
			o.Data(l.T("msg.voice_pending"))
		}
	}
	o.markShown(m) // the whole content is above this point
	o.noteMsg(c.ID, m)
	if m.QuotedID != "" {
		// the quoted message under the same rules as any other:
		// a hidden or missing one gets the same line, without a number
		var qrid int64
		qc, qa := w.chatCond(c.JIDs)
		if r.DB.Read.QueryRowContext(ctx, `SELECT m.rid FROM messages m WHERE `+qc+` AND m.msg_id = ? ORDER BY m.rid LIMIT 1`, append(qa, m.QuotedID)...).Scan(&qrid) == nil {
			o.Data(l.T("msg.replies_to", w.pub(qrid)))
		} else {
			o.Data(l.T("msg.reply_hidden"))
		}
	}
	erows, err := r.DB.Read.QueryContext(ctx, `SELECT kind, COALESCE(body,''), ts, COALESCE(actor_jid,'') FROM message_events WHERE chat_jid IN (`+archive.Placeholders(len(c.JIDs))+`) AND target_id = ? ORDER BY eid LIMIT 200`,
		append(archive.StrArgs(c.JIDs), m.MsgID)...)
	if err == nil {
		var lines []string
		for erows.Next() {
			var kind, body, actor string
			var ts int64
			if erows.Scan(&kind, &body, &ts, &actor) != nil {
				continue
			}
			if kind == archive.EventDisappearing {
				continue // shown as a note above, not as history
			}
			if w.hidesActor(actor) {
				continue // any event by a hidden person, of any kind
			}
			t := l.ShortDate(time.Unix(ts, 0).In(w.loc)) + " " + time.Unix(ts, 0).In(w.loc).Format("15:04")
			b, _ := truncate(oneLine(w.hideFor(m, body)), 400)
			switch kind {
			case "edit":
				if w.byAuthor(m, actor) {
					lines = append(lines, l.T("msg.hist_edit", t, b))
				} else {
					lines = append(lines, l.T("msg.hist_foreign_edit", t, clean(w.senderName(actor, "", false), 60), b))
				}
			case "revoke":
				lines = append(lines, l.T("msg.hist_revoked", t))
			case "delete_for_me":
				lines = append(lines, l.T("msg.hist_deleted_me", t))
			case "reaction":
				if b == "" {
					b = l.T("note.reaction_removed")
				}
				lines = append(lines, l.T("msg.hist_reaction", t, clean(w.senderName(actor, "", false), 60), clean(b, 8)))
			default:
				lines = append(lines, t+" "+clean(kind, 40)+" "+b)
			}
		}
		erows.Close()
		if len(lines) > 0 {
			o.Data(l.T("msg.history"))
			for _, x := range lines {
				o.Data("- " + x)
			}
		}
	}
	return w.text(o)
}

// ---------- wa_mark_checked ----------

// overviewKey is the kv key of what the calling AI app's last wa_overview
// showed; callers without a name share the old key.
func (r *Reader) overviewKey(ctx context.Context) string {
	if client := r.ClientOf(ctx); client != "" {
		return "last_overview_rid/" + client
	}
	return "last_overview_rid"
}

func (r *Reader) markChecked(ctx context.Context, in tools.MarkIn) ipc.Response {
	l := r.lang()
	ids, err := r.ids(ctx)
	if err != nil {
		return fail(err)
	}
	// an empty upto means what this app's last overview showed, never
	// another app's; the mark itself is shared
	last, _ := strconv.ParseInt(r.kv(ctx, r.overviewKey(ctx)), 10, 64)
	if last <= 0 {
		return fail(errors.New(l.T("mark.need_overview")))
	}
	upto := ids.RID(in.Upto)
	// never past what an overview has shown (audit: upto=99999999 marked everything)
	if upto <= 0 || upto > last {
		upto = last
	}
	if cur := r.cursor(ctx); upto < cur {
		return plain(l.T("mark.not_back", ids.Pub(cur)))
	}
	if err := r.setKV(ctx, "last_checked_rid", strconv.FormatInt(upto, 10), "last_checked_at", r.now().UTC().Format(time.RFC3339)); err != nil {
		return fail(err)
	}
	return plain(l.T("mark.done", ids.Pub(upto)))
}

// ---------- wa_open_media ----------

// safe extensions for decrypted copies; anything else becomes .bin, so a
// sender cannot make us write an executable.
var safeExt = map[string]string{
	"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "image/gif": ".gif", "image/heic": ".heic",
	"audio/ogg": ".ogg", "audio/mpeg": ".mp3", "audio/mp4": ".m4a", "audio/aac": ".aac", "audio/wav": ".wav",
	"video/mp4": ".mp4", "video/3gpp": ".3gp", "video/quicktime": ".mov",
	"application/pdf": ".pdf", "text/plain": ".txt", "text/csv": ".csv",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   ".docx",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         ".xlsx",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": ".pptx",
}

func extFor(mimeType string) string {
	mt, _, _ := mime.ParseMediaType(mimeType)
	if e, ok := safeExt[strings.ToLower(mt)]; ok {
		return e
	}
	return ".bin"
}

func (r *Reader) openMedia(ctx context.Context, in tools.OpenMediaIn) ipc.Response {
	w, err := r.world(ctx)
	if err != nil {
		return fail(err)
	}
	l := w.l
	m, mc, err := r.msgByID(ctx, w, in.ID)
	if err != nil {
		return fail(err)
	}
	_ = w.decorate(ctx, r.DB.Read, []*Msg{m})
	if !m.HasMedia {
		return fail(errors.New(l.T("media.none", in.ID)))
	}
	data, err := r.Files.Read(m.MediaPath)
	if err != nil {
		return fail(errors.New(l.T("media.cannot_open", in.ID)))
	}
	if err := os.MkdirAll(r.OpenDir, 0o700); err != nil {
		return fail(err)
	}
	r.cleanOpen()
	dest := filepath.Join(r.OpenDir, fmt.Sprintf("%d%s", w.pub(m.RID), extFor(m.MediaMime)))
	if err := os.WriteFile(dest, data, 0o600); err != nil {
		return fail(err)
	}
	resp := plain(l.T("media.copy", w.pub(m.RID), w.label(m.Kind), len(data)/1024, dest))
	if log := w.logRead; log != nil {
		resp.Record = func() { log(map[string]int{mc.ID: 1}) }
	}
	return resp
}

// cleanOpen removes decrypted copies older than an hour.
func (r *Reader) cleanOpen() {
	entries, err := os.ReadDir(r.OpenDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && r.now().Sub(fi.ModTime()) > time.Hour {
			_ = os.Remove(filepath.Join(r.OpenDir, e.Name()))
		}
	}
}

// CleanOpen is run periodically by the daemon.
func (r *Reader) CleanOpen() { r.cleanOpen() }

// ---------- owner commands (halyard-mcp chats / pair) ----------

// ownerChats lists ALL chats with their read permission, so the owner can
// write the allowlist. Names and ids only, never message contents.
func (r *Reader) ownerChats(ctx context.Context, in tools.OwnerChatsIn) ipc.Response {
	cfg, cfgErr := r.Cfg()
	if cfgErr != nil || cfg == nil {
		cfg = config.Default() // show everything as not readable
	}
	rules, rulesErr := r.rules(ctx)
	w, err := loadWorld(ctx, r.DB.Read, cfg, rules, r.now())
	if err != nil {
		return fail(err)
	}
	l := w.l
	type row struct {
		c    *Chat
		last int64
		n    int
	}
	tot, err := r.totals(ctx)
	if err != nil {
		return fail(err)
	}
	var rows []row
	for _, c := range w.chats {
		n, last := tot.chat(c.JIDs)
		if n == 0 && !in.All {
			continue
		}
		rows = append(rows, row{c, last, n})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].last > rows[j].last })
	var b strings.Builder
	b.WriteString(l.T("chats.owner_list_head", len(rows)) + "\n")
	for _, rw := range rows {
		mark := "[ ]"
		if rw.c.Allowed {
			mark = "[x]"
		}
		kind := l.T("chats.person")
		if rw.c.IsGroup {
			kind = l.T("chats.group")
		}
		lt := "-"
		if rw.last > 0 {
			lt = l.Date(time.Unix(rw.last, 0).In(w.loc))
		}
		fmt.Fprintf(&b, "%s %-40s %-6s %s %-10s %s %-6d id: %s\n", mark, clean(rw.c.Name, 40), kind, l.T("chats.last"), lt, l.T("chats.messages"), rw.n, rw.c.ID)
	}
	if cfgErr != nil {
		b.WriteString(l.T("chats.owner_config_error") + "\n")
	}
	switch {
	case rulesErr != nil:
		b.WriteString(l.T("policy.owner_unreadable") + "\n")
	case rules.Paused:
		b.WriteString(l.T("policy.owner_paused") + "\n")
	}
	if cfg != nil && cfg.Legacy != nil {
		b.WriteString(l.T("policy.legacy") + "\n")
	}
	var senders map[string]bool
	if len(w.rules.Deny) > 0 {
		senders, _ = r.senders(ctx)
	}
	for _, e := range w.unmatchedDeny(senders) {
		b.WriteString(l.T("chats.owner_deny_warn", clean(e, 60)) + "\n")
	}
	return plain(b.String())
}

func (r *Reader) ownerState(ctx context.Context, _ struct{}) ipc.Response {
	st, _ := r.State()
	return plain(st)
}

// ownerConfig tells the window whether config.json can be read, and where
// its mistake is. A broken file blocks reading for the AI,
// never archiving.
func (r *Reader) ownerConfig(ctx context.Context, _ struct{}) ipc.Response {
	_, err := r.Cfg()
	return jsonResp(config.StateOf("", err))
}
