package approval

// Sending without asking (docs/DESIGN.md "Sending without asking",
// docs/THREAT_MODEL.md T31). The owner's choice of 28 Dec 2026: once the
// person switched it on in Halyard's window, Claude Code (also in Claude
// projects) sends a waiting text draft with send_whatsapp_message_without_asking,
// with no question per message. send_whatsapp_message, which asks, stays as it
// is and stays the default.
//
// The daemon decides on every call:
//
//   - the switch: off by default. Only the newest audit row of "noask.on" /
//     "noask.off" counts, and "on" only when it names the action that was
//     pressed and the account linked now. No row, a store that cannot be read,
//     anything else: off. It is switched on only by a press in the window on a
//     KindNoAsk action (like showing codes), never by a tool, a card, the
//     command line, setup or an import; off acts at once;
//   - approval in the chat must be on, the readable list must be a list
//     (mode "allowlist", not "every chat except"), the device linked to the
//     account it was switched on for: otherwise it is switched off, durably;
//   - the client: tools.ClientMayApproveInChat, as for approval in the chat;
//   - the draft: a waiting text draft of this account (tags allowed, no file)
//     whose to line and text equal the input byte for byte, not changed by the
//     person, with the lines approval in the chat made for it (so its chat was
//     readable then and its text and name can be shown in one line);
//   - the chat readable now: on the list, reading not paused;
//   - at most tools.NoAskMaxPerHour sends in the last hour and
//     tools.NoAskMaxPerChat to one chat, counted from the audit table ("noask.send"
//     rows, written before the press, so a restart keeps the count); they
//     count towards approval in the chat's tools.InChatMaxPerHour too;
//   - the press is Approve's at place "noask" with a one-time value made for
//     that press only, under the in-chat lock, so a draft is sent once, also
//     when both tools or two calls name it at once.
//
// What this does not stop is said in THREAT_MODEL T31: whatever steers the
// AI (a message, a page, a file, a mail) can make it send a text in the
// person's name to a chat it may read, also what it read in another chat.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"halyard/internal/policy"
	"halyard/internal/tools"
)

// PlaceNoAsk is a send without asking. No view is ever handed a one-time
// value for it: NoAskSend makes one for its own press only.
const PlaceNoAsk = "noask"

// Audit kinds of sending without asking. No row holds a message's text.
const (
	AuditNoAskOn  = "noask.on"  // {action, account}: switched on by a press in the window
	AuditNoAskOff = "noask.off" // {reason}: switched off (one of the reasons below)
	// AuditNoAskSend: a send without asking got past every check and is
	// pressed next {action, recipient, chat_to, client}; the hourly limits
	// count these rows
	AuditNoAskSend = "noask.send"
)

// Why sending without asking cannot be switched on now, or was switched off
// by itself (NoAskSetting.Blocked, the reason of an "noask.off" row).
const (
	NoAskNotPaired = "not_paired" // no linked account, or the device was unlinked
	NoAskInChatOff = "inchat_off" // approval in the chat is off
	NoAskAllChats  = "all_chats"  // reading is open to every chat (except some): no list
	NoAskList      = "list"       // the readable list cannot be read
	NoAskAccount   = "account"    // another account is linked than the one it was switched on for
	NoAskWindow    = "window"     // the person switched it off
)

// Errors of sending without asking. None of them offers the setting or says
// more about it than "a setting in Halyard's window".
var (
	ErrNoAskOff    = errors.New("not sent: sending without asking is off (a setting in Halyard's window); use send_whatsapp_message, which asks the person")
	ErrNoAskClient = errors.New("not sent: sending without asking works only in Claude Code " + tools.InChatMinVersion + " or later")
	ErrNoAskLimit  = fmt.Errorf("not sent: the limit of %d messages an hour without asking is reached; use send_whatsapp_message, which asks the person", tools.NoAskMaxPerHour)
	ErrNoAskChat   = fmt.Errorf("not sent: the limit of %d messages an hour without asking to this chat is reached; use send_whatsapp_message, which asks the person", tools.NoAskMaxPerChat)
	// ErrNoAskNoDraft: no waiting draft fits. The same answer for a chat that
	// does not exist and one the AI may not read.
	ErrNoAskNoDraft = errors.New("not sent: no waiting text draft to a chat you may read has exactly this to line and message; make the draft with wa_draft_message and give both exactly as it gave them, or use send_whatsapp_message, which asks the person")
	ErrNoAskFile    = errors.New("not sent: a draft with a file, photo or voice message is sent only with send_whatsapp_message, which asks the person")
	ErrNoAskEdited  = errors.New("not sent: the person changed this draft in Halyard's window, so it waits there, where the person presses Send")
	// ErrNoAskLater: the person wants this message later (wa_draft_message
	// had suggested_time): only their press on Send later fixes a time
	ErrNoAskLater = errors.New("not sent: the person wants this message sent later; call schedule_whatsapp_message with the to, message and goes_out lines of the draft's answer (Claude's question asks the person); without a goes_out line the person presses Send later in Halyard's window; nothing is sent now")
	// switching on (the window only)
	ErrNoAskAlready  = errors.New("sending without asking is already on")
	ErrNoAskNoInChat = errors.New("not switched on: sending without asking needs approval in the chat to be on")
	ErrNoAskAllChats = errors.New("not switched on: Claude may read every chat; sending without asking needs a list of the chats Claude may read")
	ErrNoAskNoList   = errors.New("not switched on: the readable list cannot be read")
)

// noAskErrKeys are the refusals the AI gets and their texts (locales/go).
var noAskErrKeys = []struct {
	err  error
	key  string
	args []any
}{
	{ErrNoAskOff, "noask.err.off", nil},
	{ErrNoAskClient, "noask.err.client", []any{tools.InChatMinVersion}},
	{ErrNoAskLimit, "noask.err.limit", []any{tools.NoAskMaxPerHour}},
	{ErrNoAskChat, "noask.err.chat_limit", []any{tools.NoAskMaxPerChat}},
	{ErrNoAskNoDraft, "noask.err.no_draft", nil},
	{ErrNoAskFile, "noask.err.file", nil},
	{ErrNoAskEdited, "noask.err.edited", nil},
	{ErrNoAskLater, "noask.err.later", nil},
}

// noAskErr is err in the language set for Halyard (the AI may quote it).
func (m *Manager) noAskErr(err error) string {
	l := m.lang()
	for _, e := range noAskErrKeys {
		if errors.Is(err, e.err) {
			return l.T(e.key, e.args...)
		}
	}
	return m.inChatErr(err)
}

// NoAskSetting is the switch, whether the calling connection may use it, and
// why it cannot be switched on now.
type NoAskSetting struct {
	On      bool   `json:"on"`
	Since   int64  `json:"since,omitempty"` // Unix seconds of the newest switch row (0: never switched)
	Offered bool   `json:"offered"`         // on, and the calling connection's client may use it
	Blocked string `json:"blocked,omitempty"`
}

// noAskRow is the newest switch row.
type noAskRow struct {
	on      bool
	at      int64
	account string
}

// noAsk is the newest switch row, read once and kept (only this file
// writes those rows).
type noAsk struct {
	mu  sync.Mutex
	row *noAskRow
}

// loadNoAsk reads the newest switch row. A store that cannot be read is
// an error (the caller counts it as off and reads again next time).
func loadNoAsk(ctx context.Context, q rowQuerier) (noAskRow, error) {
	var kind, detail string
	var at int64
	err := q.QueryRowContext(ctx, `SELECT kind, at, COALESCE(detail, '') FROM audit WHERE kind IN (?, ?) ORDER BY id DESC LIMIT 1`, AuditNoAskOn, AuditNoAskOff).Scan(&kind, &at, &detail)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return noAskRow{}, nil // never switched: off
	case err != nil:
		return noAskRow{}, err
	}
	if kind != AuditNoAskOn {
		return noAskRow{at: at}, nil
	}
	var f struct {
		Action  string `json:"action"`
		Account string `json:"account"`
	}
	if json.Unmarshal([]byte(detail), &f) != nil || f.Action == "" || f.Account == "" {
		return noAskRow{at: at}, nil // a row that does not check out: off
	}
	return noAskRow{on: true, at: at, account: f.Account}, nil
}

// noAskRowNow is the newest switch row; ok false when it cannot be read.
func (m *Manager) noAskRowNow(ctx context.Context) (noAskRow, bool) {
	m.na.mu.Lock()
	defer m.na.mu.Unlock()
	if m.na.row == nil {
		r, err := loadNoAsk(ctx, m.o.DB)
		if err != nil {
			return noAskRow{}, false
		}
		m.na.row = &r
	}
	return *m.na.row, true
}

// unlinked are the link states in which this device is not linked.
var unlinked = []string{tools.StateNeedsPairing, tools.StatePairing, tools.StateLoggedOut, tools.StateLocked, tools.StateBanned}

// noAskBlocked is why sending without asking cannot be on now ("": it can).
// account is the account linked now.
func (m *Manager) noAskBlocked(ctx context.Context, account string) string {
	if account == "" || m.o.Link != nil && slices.Contains(unlinked, m.o.Link()) {
		return NoAskNotPaired
	}
	if !m.InChatGet(ctx).On {
		return NoAskInChatOff
	}
	if m.o.Policy == nil {
		return NoAskList
	}
	r, err := m.o.Policy.Rules(ctx)
	switch {
	case err != nil || r == nil:
		return NoAskList
	case r.Mode != policy.ModeAllowlist:
		return NoAskAllChats
	}
	return ""
}

// NoAskGet is the switch in force. When it is on but cannot be any more (the
// device was unlinked or another account linked, approval in the chat or the
// list changed), it is switched off here, durably: linking again does not
// switch it back on.
func (m *Manager) NoAskGet(ctx context.Context) NoAskSetting {
	row, ok := m.noAskRowNow(ctx)
	if !ok {
		return NoAskSetting{Blocked: NoAskList} // the store cannot be read: off
	}
	account := m.o.Account()
	s := NoAskSetting{Since: row.at, Blocked: m.noAskBlocked(ctx, account)}
	if row.on {
		why := s.Blocked
		if why == "" && row.account != account {
			why = NoAskAccount
		}
		if why == "" {
			s.On = true
		} else {
			_, _ = m.noAskOff(ctx, why)
			if r, ok := m.noAskRowNow(ctx); ok {
				s.Since = r.at
			}
		}
	}
	s.Offered = s.On && m.inChatClient(ctx)
	return s
}

// noAskGate is the switch, approval in the chat and the client, checked on
// every call and again at the press.
func (m *Manager) noAskGate(ctx context.Context) error {
	s := m.NoAskGet(ctx)
	switch {
	case !s.On:
		return ErrNoAskOff
	case !m.inChatClient(ctx):
		return ErrNoAskClient
	}
	return nil
}

// NoAskOnRequest makes the action the person confirms with a press in the
// window to switch sending without asking on.
func (m *Manager) NoAskOnRequest(ctx context.Context) (*PolicyResult, error) {
	account := m.o.Account()
	if s := m.NoAskGet(ctx); s.On {
		return nil, ErrNoAskAlready
	}
	if err := noAskBlockedErr(m.noAskBlocked(ctx, account)); err != nil {
		return nil, err
	}
	v, err := m.requestOwner(ctx, KindNoAsk,
		"send text messages without asking: Claude then sends messages in your name without asking you, in every chat it may read", nil, account)
	if err != nil {
		return nil, err
	}
	return &PolicyResult{State: "needs_approval", Pending: v}, nil
}

// noAskBlockedErr is the error of a reason it cannot be switched on.
func noAskBlockedErr(why string) error {
	switch why {
	case "":
		return nil
	case NoAskNotPaired:
		return ErrNotPaired
	case NoAskInChatOff:
		return ErrNoAskNoInChat
	case NoAskAllChats:
		return ErrNoAskAllChats
	}
	return ErrNoAskNoList
}

// executeNoAsk carries out an approved KindNoAsk: the "noask.on" row and the
// action's "done" in one transaction, after every condition was checked again.
func (m *Manager) executeNoAsk(ctx context.Context, p *pending, ok *Approved) *Outcome {
	out := &Outcome{Action: p.act.ID, Kind: p.act.Kind}
	f := actionFields(p.act)
	fail := func(err error) *Outcome {
		out.State, out.Detail = "failed", err.Error()
		f["reason"] = err.Error()
		_ = m.audit(ctx, AuditFailed, f)
		return out
	}
	a, err := ok.take(KindNoAsk)
	if err != nil {
		return fail(err)
	}
	account := m.o.Account()
	if a.Field("account") == "" || a.Field("account") != account {
		return fail(ErrAccountChanged)
	}
	if err := noAskBlockedErr(m.noAskBlocked(ctx, account)); err != nil {
		return fail(err)
	}
	m.na.mu.Lock()
	defer m.na.mu.Unlock()
	err = func() error {
		tx, err := m.o.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := m.auditTo(ctx, tx, AuditNoAskOn, map[string]any{"action": a.ID, "account": account}); err != nil {
			return err
		}
		if err := m.auditTo(ctx, tx, AuditDone, f); err != nil {
			return err
		}
		return tx.Commit()
	}()
	m.na.row = nil // read again
	if err != nil {
		return fail(err)
	}
	out.State = "done"
	return out
}

// NoAskUnlinked switches sending without asking off at once when the daemon
// notices an unlink, a logout or a new link (internal/daemon connstate.go).
// NoAskGet's own check stays as the second net.
func (m *Manager) NoAskUnlinked(ctx context.Context) {
	_, _ = m.noAskOff(ctx, NoAskNotPaired)
}

// NoAskOff switches sending without asking off at once (the window's press).
func (m *Manager) NoAskOff(ctx context.Context) (*PolicyResult, error) {
	return m.noAskOff(ctx, NoAskWindow)
}

// noAskOff writes an "noask.off" row with why, unless it is off already.
func (m *Manager) noAskOff(ctx context.Context, why string) (*PolicyResult, error) {
	m.na.mu.Lock()
	defer m.na.mu.Unlock()
	wctx := context.WithoutCancel(ctx)
	cur, err := loadNoAsk(wctx, m.o.DB)
	if err == nil && !cur.on {
		// off already (or never switched on): no row is needed
		m.na.row = &cur
		return &PolicyResult{State: "unchanged"}, nil
	}
	// on, or a store that cannot be read: the row is written in any case
	m.na.row = nil
	if err := m.audit(wctx, AuditNoAskOff, map[string]any{"reason": why}); err != nil {
		return nil, err
	}
	r, err := loadNoAsk(wctx, m.o.DB)
	if err != nil || r.on {
		return nil, errors.New("the setting could not be stored")
	}
	m.na.row = &r
	return &PolicyResult{State: "off"}, nil
}

// noAskCount is how many sends without asking got past every check in the
// last hour: all of them (jid ""), or those to jid's chat, under any of its
// addresses (a phone number and a LID are one chat).
func (m *Manager) noAskCount(ctx context.Context, jid string) (int, error) {
	same := []string{jid}
	if jid != "" && m.o.ChatJIDs != nil {
		js, err := m.o.ChatJIDs(ctx, jid)
		if err != nil {
			return 0, err
		}
		same = append(same, js...)
	}
	rows, err := m.o.DB.QueryContext(ctx, `SELECT COALESCE(detail, '') FROM audit WHERE kind = ? AND at > ?`, AuditNoAskSend, m.now().Add(-3600e9).Unix())
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var detail string
		if err := rows.Scan(&detail); err != nil {
			return 0, err
		}
		if jid == "" {
			n++
			continue
		}
		var f struct {
			Recipient string `json:"recipient"`
		}
		// a row that cannot be read counts for every chat
		if json.Unmarshal([]byte(detail), &f) != nil || f.Recipient == "" || slices.Contains(same, f.Recipient) {
			n++
		}
	}
	return n, rows.Err()
}

// noAskReadable reports whether the AI may read jid now: on the list in force
// (a list, not every chat), reading not paused.
func (m *Manager) noAskReadable(ctx context.Context, jid string) bool {
	if m.o.Policy == nil || m.o.OnList == nil {
		return false
	}
	r, err := m.o.Policy.Rules(ctx)
	if err != nil || r == nil || r.Mode != policy.ModeAllowlist || r.Paused {
		return false
	}
	on, err := m.o.OnList(ctx, jid)
	return err == nil && on
}

// noAskPressOK is what Approve checks again for a press at place "noask":
// the switch, the client, a list and reading not paused.
func (m *Manager) noAskPressOK(ctx context.Context) error {
	if err := m.noAskGate(ctx); err != nil {
		return err
	}
	if m.o.Policy == nil {
		return ErrNoAskOff
	}
	if r, err := m.o.Policy.Rules(ctx); err != nil || r == nil || r.Mode != policy.ModeAllowlist || r.Paused {
		return ErrNoAskNoDraft
	}
	return nil
}

// ---------- send_whatsapp_message_without_asking ----------

// NoAskSendIn is the tool's input as halyard-mcp forwards it.
type NoAskSendIn struct {
	To      string `json:"to"`
	Message string `json:"message"`
}

// NoAskSendOut is the answer: the outcome and what was sent (the to line and
// the text, for the AI's one line afterwards), or why nothing was sent.
type NoAskSendOut struct {
	Outcome *Outcome `json:"outcome,omitempty"`
	Error   string   `json:"error,omitempty"`
	To      string   `json:"to,omitempty"`
	Message string   `json:"message,omitempty"`
}

// NoAskSend sends the waiting text draft whose to line and text equal the
// input byte for byte, without asking anyone. See the top of this file for
// every check. Two or more waiting drafts equal in everything: the newest is
// sent and the others end as replaced by it, so the message goes out once.
// Equal lines for two different chats send nothing (sameChat).
func (m *Manager) NoAskSend(ctx context.Context, in NoAskSendIn) NoAskSendOut {
	fail := func(err error) NoAskSendOut { return NoAskSendOut{Error: m.noAskErr(err)} }
	if err := m.noAskGate(ctx); err != nil {
		return fail(err)
	}
	m.ic.op.Lock()
	defer m.ic.op.Unlock()
	if n, err := m.noAskCount(ctx, ""); err != nil || n >= tools.NoAskMaxPerHour {
		return fail(ErrNoAskLimit)
	}
	if n, err := m.inChatCount(ctx); err != nil || n >= tools.InChatMaxPerHour {
		return fail(ErrInChatLimit) // the common limit: send_whatsapp_message is refused too
	}
	tok, err := newToken()
	if err != nil {
		return fail(err)
	}
	account := m.o.Account()
	m.mu.Lock()
	ex := m.sweepLocked()
	var same []*pending
	refusal, later := ErrNoAskNoDraft, false
	for _, p := range m.waitingLocked(account) {
		// only drafts with the lines approval in the chat made: a chat readable
		// when it was made, a text and a name that read in one line
		if p.chat == nil || p.chat.Why != "" && p.chat.Why != WhyLater || p.chat.To == "" || p.chat.To != in.To || p.act.Field("text") != in.Message {
			continue
		}
		switch {
		case p.chat.Why == WhyLater:
			// the person wants it later: never at once, also when an
			// identical draft without that wish waits (as InChatSend)
			later = true
		case p.edited || p.editedBy != "":
			refusal = ErrNoAskEdited
		case p.act.Field("file_sha256") != "" || p.chat.File != "":
			if refusal != ErrNoAskEdited {
				refusal = ErrNoAskFile
			}
		default:
			same = append(same, p)
		}
	}
	if later {
		refusal = ErrNoAskLater
	}
	if len(same) == 0 || later {
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return fail(refusal)
	}
	p := same[0]
	if !sameChat(same) {
		// equal lines for two chats: which chat was meant is not clear, so
		// nothing is sent and none ends as replaced; they wait in the window,
		// as send_whatsapp_message and schedule_whatsapp_message answer
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return fail(ErrInChatWindow)
	}
	jid := p.act.Field("recipient")
	m.mu.Unlock()
	m.auditExpired(ctx, ex)
	// readable now; a chat that is not is answered like one that does not exist
	if !m.noAskReadable(ctx, jid) {
		return fail(ErrNoAskNoDraft)
	}
	if n, err := m.noAskCount(ctx, jid); err != nil || n >= tools.NoAskMaxPerChat {
		return fail(ErrNoAskChat)
	}
	m.mu.Lock()
	if m.pending[p.act.ID] != p {
		m.mu.Unlock()
		return fail(ErrNoAskNoDraft) // pressed or ended meanwhile
	}
	p.tokens = addToken(p.tokens, viewToken{value: tok, place: PlaceNoAsk})
	id, hash, to := p.act.ID, p.hash, p.chat.To
	var twins []*pending
	for _, o := range same[1:] {
		if m.pending[o.act.ID] != o {
			continue
		}
		delete(m.pending, o.act.ID)
		m.endLocked(o.act.ID, ErrReplaced)
		twins = append(twins, o)
	}
	m.mu.Unlock()
	for _, o := range twins {
		clear(o.file)
		of := actionFields(o.act)
		of["replaced_by"], of["by"], of["same_as"] = id, PlaceNoAsk, true
		_ = m.audit(ctx, AuditReplaced, of)
	}
	// recorded before the press: it counts towards the limits whatever comes of it
	f := map[string]any{"action": id, "recipient": jid, "chat_to": to, "place": PlaceNoAsk}
	if c := m.clientOf(ctx); c != "" {
		f["client"] = c
	}
	if err := m.audit(ctx, AuditNoAskSend, f); err != nil {
		return fail(fmt.Errorf("not sent: the send could not be recorded: %w", err))
	}
	// Approve looks the draft up again under the lock (same id, hash and
	// value, once only, not expired, chat still on the list) and checks the
	// switch again
	out, err := m.Approve(ctx, Press{ID: id, Hash: hash, Token: tok, Place: PlaceNoAsk})
	if err != nil {
		return fail(err)
	}
	return NoAskSendOut{Outcome: out, To: to, Message: in.Message}
}

// waitingLocked is account's waiting drafts, newest first (m.mu held).
func (m *Manager) waitingLocked(account string) []*pending {
	var out []*pending
	for _, p := range m.pending {
		if p.act.Kind == KindSend && p.act.Field("sender") == account {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, newestFirst)
	return out
}

// ---------- the window's list ----------

// NoAskRecord is one send without asking, or one switch.
type NoAskRecord struct {
	At     int64  `json:"at"`               // Unix seconds
	Kind   string `json:"kind"`             // sent, on, off
	Action string `json:"action,omitempty"` // sent: the draft id
	To     string `json:"to,omitempty"`     // sent: the draft's to line
	State  string `json:"state,omitempty"`  // sent: sent, not_sent, unknown, sending
	Reason string `json:"reason,omitempty"` // off: why (NoAskWindow, NoAskInChatOff, ...)
	Client string `json:"client,omitempty"`
}

// NoAskList is the newest records first, at most 100. A send's outcome
// counts only after its press was accepted at place "noask": a press in the
// window or on a card that sent the draft first makes it "not_sent" here.
func (m *Manager) NoAskList(ctx context.Context) ([]NoAskRecord, error) {
	rows, err := m.o.DB.QueryContext(ctx, `SELECT at, kind, COALESCE(detail, '') FROM audit WHERE kind IN (?, ?, ?, ?, ?, ?, ?, ?, ?) ORDER BY id`,
		AuditNoAskOn, AuditNoAskOff, AuditNoAskSend, AuditAccepted, AuditSent, AuditNotSent, AuditUnknown, AuditRefused, AuditDropped)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NoAskRecord
	sends := map[string]int{}     // draft id -> index in out
	accepted := map[string]bool{} // draft id -> its press was accepted at place "noask"
	for rows.Next() {
		var at int64
		var kind, detail string
		if rows.Scan(&at, &kind, &detail) != nil {
			continue
		}
		var f map[string]any
		_ = json.Unmarshal([]byte(detail), &f)
		str := func(k string) string { s, _ := f[k].(string); return s }
		switch kind {
		case AuditNoAskOn:
			out = append(out, NoAskRecord{At: at, Kind: "on"})
		case AuditNoAskOff:
			out = append(out, NoAskRecord{At: at, Kind: "off", Reason: str("reason")})
		case AuditNoAskSend:
			sends[str("action")] = len(out)
			out = append(out, NoAskRecord{At: at, Kind: "sent", Action: str("action"), To: str("chat_to"), State: "sending", Client: str("client")})
		default:
			i, ok := sends[str("action")]
			if !ok || out[i].State != "sending" {
				continue
			}
			switch {
			case kind == AuditAccepted && str("place") == PlaceNoAsk:
				accepted[str("action")] = true
			case kind == AuditAccepted:
				out[i].State = "not_sent" // pressed elsewhere first: not sent without asking
			case kind == AuditRefused && str("place") != PlaceNoAsk:
				// another view's refused press: the send without asking goes on
			case kind == AuditRefused, kind == AuditDropped:
				out[i].State = "not_sent" // refused at the press: nothing left
			case accepted[str("action")]:
				out[i].State = auditState[kind]
			}
		}
	}
	slices.Reverse(out)
	if len(out) > 100 {
		out = out[:100]
	}
	return out, rows.Err()
}
