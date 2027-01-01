package approval

// Private reading and read marks (docs/DESIGN.md "Decided: private reading",
// docs/READ_RECEIPTS.md).
//
//   - Private reading is on by default: reading through Halyard sends no
//     read receipt. Switching it off needs a press in the window on a
//     KindReadingVisible action, because from then on the assistant's
//     reading has an effect other people see. Switching it back on needs
//     nothing. The setting lives in the append-only reading_privacy table;
//     no row, a damaged row or another linked account means private.
//   - The only value that lets internal/waclient send a read receipt is a
//     *ReadGrant, and only this package can make a valid one: from the
//     setting switched off by a press (ReadingGrants) or from a confirmed
//     send whose hashed fields name the unread messages it covers
//     (executeSend).

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strconv"
	"sync/atomic"

	"halyard/internal/archive"
)

// Audit kinds of private reading and read marks.
const (
	AuditPrivateOff    = "reading.private_off"
	AuditPrivateOn     = "reading.private_on"
	AuditMarked        = "read.marked"
	AuditMarkFailed    = "read.mark_failed"
	AuditMarkNotSent   = "read.mark_skipped"
	MaxMarkIDs         = 50   // message ids in one read receipt
	MaxUnreadForMarker = 1000 // unread messages one send marks at most (the newest ones)
)

// ErrAlreadyVisible means private reading is already off.
var ErrAlreadyVisible = errors.New("private reading is already off")

// ReadGrant allows one read receipt: these message ids of one chat (and, in
// a group, one sender), for one linked account. Only this package makes a
// valid one; it can be used once.
type ReadGrant struct {
	valid   bool
	account string
	chat    string
	sender  string
	refs    []archive.ReadRef
	why     string // archive.MarkShown or archive.MarkSent
	taken   atomic.Bool
}

// MarkPayload is what a read grant allows.
type MarkPayload struct {
	Account string   // the linked account the grant was made for
	Chat    string   // chat JID as stored
	Sender  string   // group: the sender of all IDs; direct chat: ""
	IDs     []string // at most MaxMarkIDs
}

// Take hands out the receipt once. A second call or an invalid grant returns
// ErrNotApproved.
func (g *ReadGrant) Take() (MarkPayload, error) {
	if g == nil || !g.valid || len(g.refs) == 0 || !g.taken.CompareAndSwap(false, true) {
		return MarkPayload{}, ErrNotApproved
	}
	p := MarkPayload{Account: g.account, Chat: g.chat, Sender: g.sender}
	for _, r := range g.refs {
		p.IDs = append(p.IDs, r.MsgID)
	}
	return p, nil
}

// Refs returns the messages the grant covers (to record them once marked).
func (g *ReadGrant) Refs() []archive.ReadRef {
	if g == nil || !g.valid {
		return nil
	}
	return append([]archive.ReadRef(nil), g.refs...)
}

// Why returns archive.MarkShown or archive.MarkSent ("" for an invalid grant).
func (g *ReadGrant) Why() string {
	if g == nil || !g.valid {
		return ""
	}
	return g.why
}

// Chat returns the chat the grant is for.
func (g *ReadGrant) Chat() string {
	if g == nil || !g.valid {
		return ""
	}
	return g.chat
}

func isGroup(jid string) bool { return len(jid) > 5 && jid[len(jid)-5:] == "@g.us" }

// markable reports whether a chat may get read receipts at all: direct chats
// (phone number or LID) and groups. Status posts, broadcast lists and
// channels never do (a "read" there is a visible "viewed").
func markable(jid string) bool {
	for _, s := range []string{"@s.whatsapp.net", "@lid", "@g.us"} {
		if len(jid) > len(s) && jid[len(jid)-len(s):] == s {
			return true
		}
	}
	return false
}

// makeGrants groups refs per chat and (in groups) per sender, in the order
// they come, at most MaxMarkIDs per grant.
func makeGrants(account, why string, refs []archive.ReadRef) []*ReadGrant {
	type key struct{ chat, sender string }
	var order []key
	byKey := map[key][]archive.ReadRef{}
	for _, r := range refs {
		if !markable(r.Chat) || r.MsgID == "" {
			continue
		}
		k := key{chat: r.Chat}
		if isGroup(r.Chat) {
			if r.Sender == "" {
				continue // a group receipt must name the sender
			}
			k.sender = r.Sender
		}
		if _, ok := byKey[k]; !ok {
			order = append(order, k)
		}
		byKey[k] = append(byKey[k], r)
	}
	var out []*ReadGrant
	for _, k := range order {
		rs := byKey[k]
		for len(rs) > 0 {
			n := min(len(rs), MaxMarkIDs)
			out = append(out, &ReadGrant{valid: true, account: account, chat: k.chat, sender: k.sender, refs: append([]archive.ReadRef(nil), rs[:n]...), why: why})
			rs = rs[n:]
		}
	}
	return out
}

// ---------- the setting ----------

// Privacy is the private-reading setting in force.
type Privacy struct {
	Private bool   `json:"private"`           // true: reading sends no read receipt
	Since   int64  `json:"since,omitempty"`   // Unix seconds of the change in force
	Damaged bool   `json:"damaged,omitempty"` // the stored setting did not check out (treated as private)
	Account string `json:"account,omitempty"` // when off: the account it was switched off for
}

// loadPrivacy reads the newest row. Private unless the row says visible,
// names the action that switched it off and the account now linked.
func loadPrivacy(ctx context.Context, q rowQuerier, account string) Privacy {
	var at, visible int64
	var acc string
	var action sql.NullString
	err := q.QueryRowContext(ctx, `SELECT at, visible, account, action FROM reading_privacy ORDER BY id DESC LIMIT 1`).Scan(&at, &visible, &acc, &action)
	if errors.Is(err, sql.ErrNoRows) {
		return Privacy{Private: true}
	}
	if err != nil {
		return Privacy{Private: true, Damaged: true}
	}
	switch {
	case visible == 0:
		return Privacy{Private: true, Since: at}
	case visible != 1 || acc == "" || !action.Valid || action.String == "":
		return Privacy{Private: true, Since: at, Damaged: true}
	case acc != account:
		return Privacy{Private: true, Since: at} // switched off for another linked account
	}
	return Privacy{Private: false, Since: at, Account: acc}
}

// PrivacyGet returns the setting in force (for the app).
func (m *Manager) PrivacyGet(ctx context.Context) Privacy {
	return loadPrivacy(ctx, m.o.DB.Read, m.o.Account()) // Read: never waits for a long write
}

// PrivateOn switches private reading on. It needs no press: it only stops
// read receipts.
func (m *Manager) PrivateOn(ctx context.Context) (*PolicyResult, error) {
	wctx := context.WithoutCancel(ctx)
	if loadPrivacy(wctx, m.o.DB, m.o.Account()).Private {
		return &PolicyResult{State: "unchanged"}, nil
	}
	tx, err := m.o.DB.BeginTx(wctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(wctx, `INSERT INTO reading_privacy (at, visible, account, action) VALUES (?, 0, '', NULL)`, m.now().Unix()); err != nil {
		return nil, err
	}
	if err := m.auditTo(wctx, tx, AuditPrivateOn, map[string]any{}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &PolicyResult{State: "applied", Change: "private_on"}, nil
}

// PrivateOffRequest makes the action the person confirms with a press to
// switch private reading off.
func (m *Manager) PrivateOffRequest(ctx context.Context) (*PolicyResult, error) {
	account := m.o.Account()
	if account == "" {
		return nil, ErrNotPaired
	}
	if !loadPrivacy(ctx, m.o.DB, account).Private {
		return nil, ErrAlreadyVisible
	}
	v, err := m.requestOwner(ctx, KindReadingVisible,
		"switch private reading off: from now on, messages shown to the assistant in full are marked read, and their senders can see that", nil, account)
	if err != nil {
		return nil, err
	}
	return &PolicyResult{State: "needs_approval", Pending: v}, nil
}

// executeVisible carries out an approved KindReadingVisible: the row, its
// audit entry and the action's "done" in one transaction.
func (m *Manager) executeVisible(ctx context.Context, p *pending, ok *Approved) *Outcome {
	out := &Outcome{Action: p.act.ID, Kind: p.act.Kind}
	f := actionFields(p.act)
	fail := func(err error) *Outcome {
		out.State, out.Detail = "failed", err.Error()
		f["reason"] = err.Error()
		_ = m.audit(ctx, AuditFailed, f)
		return out
	}
	a, err := ok.take(KindReadingVisible)
	if err != nil {
		return fail(err)
	}
	if a.Field("account") == "" || a.Field("account") != m.o.Account() {
		return fail(ErrAccountChanged)
	}
	err = func() error {
		tx, err := m.o.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `INSERT INTO reading_privacy (at, visible, account, action) VALUES (?, 1, ?, ?)`, m.now().Unix(), a.Field("account"), a.ID); err != nil {
			return err
		}
		if err := m.auditTo(ctx, tx, AuditPrivateOff, map[string]any{"action": a.ID, "account": a.Field("account")}); err != nil {
			return err
		}
		if err := m.auditTo(ctx, tx, AuditDone, f); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if err != nil {
		return fail(err)
	}
	out.State = "done"
	return out
}

// ---------- grants ----------

// ReadingGrants turns messages that were shown to the assistant in full into
// read grants, grouped per chat and sender. It returns nothing while private
// reading is on (the default), when the setting cannot be read, or when no
// account is linked. Messages already counted as read are left out.
func (m *Manager) ReadingGrants(ctx context.Context, refs []archive.ReadRef) []*ReadGrant {
	account := m.o.Account()
	if account == "" || len(refs) == 0 || loadPrivacy(ctx, m.o.DB, account).Private {
		return nil
	}
	return makeGrants(account, archive.MarkShown, archive.StillUnread(ctx, m.o.DB, refs))
}

// sendMarks returns the grants a confirmed send allows: the unread messages
// frozen when the draft was made, up to the hashed newest id, as far as they
// are still unread. Later arrivals are never in the frozen list.
func (m *Manager) sendMarks(ctx context.Context, p *pending) []*ReadGrant {
	a := p.act
	upto, n := a.Field("mark_read_upto"), a.Field("mark_read_count")
	if upto == "" || n == "0" || len(p.unread) == 0 || strconv.Itoa(len(p.unread)) != n || p.unread[len(p.unread)-1].MsgID != upto {
		return nil
	}
	return makeGrants(a.Field("sender"), archive.MarkSent, archive.StillUnread(ctx, m.o.DB, p.unread))
}

// unreadFor freezes the unread messages of the draft's chat, at most the
// newest MaxUnreadForMarker, oldest first (the newest last), and returns how
// many are unread in total. Nothing is counted for chats that never get
// receipts, or when the count cannot be read.
func (m *Manager) unreadFor(ctx context.Context, jid string) ([]archive.ReadRef, int) {
	if !markable(jid) || m.o.DB == nil {
		return nil, 0
	}
	refs, total, err := archive.Unread(ctx, m.o.DB, archive.ChatForms(ctx, m.o.DB, jid), MaxUnreadForMarker)
	if err != nil {
		return nil, 0
	}
	sort.SliceStable(refs, func(i, j int) bool {
		if refs[i].TS != refs[j].TS {
			return refs[i].TS < refs[j].TS
		}
		return refs[i].RID < refs[j].RID
	})
	return refs, total
}

// MarkDone records the outcome of one read receipt: the messages now count
// as read, or the failure is written down. It never changes a send outcome.
func (m *Manager) MarkDone(ctx context.Context, g *ReadGrant, err error) {
	if g == nil || !g.valid {
		return
	}
	wctx := context.WithoutCancel(ctx)
	f := map[string]any{"chat": g.chat, "messages": len(g.refs), "why": g.why}
	if g.sender != "" {
		f["sender"] = g.sender
	}
	if err != nil {
		f["reason"] = err.Error()
		kind := AuditMarkFailed
		if errors.Is(err, ErrMarkNotSent) {
			kind = AuditMarkNotSent
		}
		_ = m.audit(wctx, kind, f)
		return
	}
	tx, terr := m.o.DB.BeginTx(wctx, nil)
	if terr != nil {
		m.o.Logf("record read marks: %v", terr)
		return
	}
	defer tx.Rollback()
	if terr := archive.RecordMarks(wctx, tx, g.refs, g.why, m.now().Unix()); terr != nil {
		m.o.Logf("record read marks: %v", terr)
		return
	}
	if terr := m.auditTo(wctx, tx, AuditMarked, f); terr != nil {
		return
	}
	if terr := tx.Commit(); terr != nil {
		m.o.Logf("record read marks: %v", terr)
	}
}

// ErrMarkNotSent marks a read-receipt error after which certainly nothing
// left (not connected, the account's privacy setting could not be read).
var ErrMarkNotSent = errors.New("read receipt not sent")
