package reader

// Running message totals for the window's screens (app.stats, app.history,
// app.chats) and owner.chats: how many messages each stored chat id holds and
// its newest and oldest timestamp. Counting the whole messages table on every
// answer took seconds on a large archive while a history load wrote; the
// totals are counted once and then only the rows added since.
//
// They are exact, not an estimate: messages rows are never deleted or
// changed (the store's triggers refuse it, archive.NoDeleteTables and
// NoUpdateTables), and row ids only grow (AUTOINCREMENT), committed in
// order because the store has one writer at a time. So the rows above the
// highest id already counted are exactly the new ones. Should the highest id
// ever go down (the store was replaced), the totals start over.
//
// Nothing here decides what anyone may read: whether a chat is readable is
// worked out from the list in force on every answer (loadWorld).

import (
	"context"
	"database/sql"
	"sync"
)

// chatTotal is one stored chat id (a chat can have two: phone number and LID).
type chatTotal struct {
	n              int
	newest, oldest int64 // Unix seconds
}

// sinceQuery counts the rows above a row id. NOT INDEXED keeps SQLite on the
// row id range: left to choose, it walks the whole (chat_jid, ts) index to
// save sorting the groups, which took 150 ms on every answer while a history
// load wrote (TestTotalsSinceUsesRowID).
const sinceQuery = `SELECT chat_jid, COUNT(*), MAX(ts), MIN(ts) FROM messages NOT INDEXED WHERE rid > ? GROUP BY chat_jid`

// sendersQuery lists the sender ids above a row id (from 0: all of them).
const sendersQuery = `SELECT DISTINCT sender_jid FROM messages NOT INDEXED WHERE rid > ? AND sender_jid IS NOT NULL`

type totals struct {
	mu     sync.Mutex
	upto   int64 // the highest message row id counted
	n      int
	byChat map[string]chatTotal
	// every stored sender id (owner.chats: deny entries that match nobody),
	// kept apart under its own lock: only owner.chats needs it, and its first
	// count reads every row, which must not hold up the window's totals
	smu         sync.Mutex
	sendersUpto int64
	senders     map[string]bool
}

// msgTotals is a copy of the totals, consistent with one moment of the store.
type msgTotals struct {
	n      int
	byChat map[string]chatTotal
}

// oldest is the oldest archived message (Unix seconds); false when none.
func (t msgTotals) oldest() (int64, bool) {
	var o int64
	ok := false
	for _, c := range t.byChat {
		if c.n > 0 && (!ok || c.oldest < o) {
			o, ok = c.oldest, true
		}
	}
	return o, ok
}

// chat sums the totals of a chat's stored ids: messages and newest (0: none).
func (t msgTotals) chat(jids []string) (n int, newest int64) {
	for _, j := range jids {
		c := t.byChat[j]
		n += c.n
		if c.n > 0 && c.newest > newest {
			newest = c.newest
		}
	}
	return n, newest
}

// totals brings the running totals up to date and returns a copy.
func (r *Reader) totals(ctx context.Context) (msgTotals, error) {
	r.totOnce.Do(func() { r.tot = &totals{byChat: map[string]chatTotal{}} })
	t := r.tot
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.update(ctx, r.DB.Read); err != nil {
		return msgTotals{}, err
	}
	out := msgTotals{n: t.n, byChat: make(map[string]chatTotal, len(t.byChat))}
	for k, v := range t.byChat {
		out.byChat[k] = v
	}
	return out, nil
}

// senders brings the set of stored sender ids up to date and returns a copy.
func (r *Reader) senders(ctx context.Context) (map[string]bool, error) {
	r.totOnce.Do(func() { r.tot = &totals{byChat: map[string]chatTotal{}} })
	t := r.tot
	t.smu.Lock()
	defer t.smu.Unlock()
	tx, err := r.DB.Read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var top int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(rid), 0) FROM messages`).Scan(&top); err != nil {
		return nil, err
	}
	if top != t.sendersUpto || t.senders == nil {
		from := t.sendersUpto
		if top < from || t.senders == nil {
			from = 0
		}
		rows, err := tx.QueryContext(ctx, sendersQuery, from)
		if err != nil {
			return nil, err
		}
		add := map[string]bool{}
		for rows.Next() {
			var j string
			if err := rows.Scan(&j); err != nil {
				rows.Close()
				return nil, err
			}
			add[j] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		if from == 0 {
			t.senders = map[string]bool{}
		}
		for j := range add {
			t.senders[j] = true
		}
		t.sendersUpto = top
	}
	out := make(map[string]bool, len(t.senders))
	for j := range t.senders {
		out[j] = true
	}
	return out, nil
}

// update counts the rows added since the last update, in one read
// transaction so the highest id and the rows below it are the same moment.
func (t *totals) update(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var top int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(rid), 0) FROM messages`).Scan(&top); err != nil {
		return err
	}
	if top == t.upto {
		return nil
	}
	from := t.upto
	if top < t.upto { // not the store these totals were counted on
		from = 0
	}
	// The read transaction is one snapshot, so no row id bound is needed. The
	// first count reads the (chat_jid, ts) index, not the rows; later ones
	// read only the new rows, by id.
	q := `SELECT chat_jid, COUNT(*), MAX(ts), MIN(ts) FROM messages GROUP BY chat_jid`
	var args []any
	if from > 0 {
		q, args = sinceQuery, []any{from}
	}
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	add := map[string]chatTotal{}
	for rows.Next() {
		var jid string
		var c chatTotal
		if err := rows.Scan(&jid, &c.n, &c.newest, &c.oldest); err != nil {
			return err
		}
		add[jid] = c
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if from == 0 {
		t.n, t.byChat = 0, map[string]chatTotal{}
	}
	for jid, c := range add {
		old, ok := t.byChat[jid]
		if ok {
			c.n += old.n
			c.newest, c.oldest = max(c.newest, old.newest), min(c.oldest, old.oldest)
		}
		t.byChat[jid] = c
	}
	for _, c := range add {
		t.n += c.n
	}
	t.upto = top
	return nil
}
