package approval

// WhatsApp's own scheduling (docs/DESIGN.md "Send later", "WhatsApp's own
// scheduling"). Since 25 Nov 2026 WhatsApp schedules messages itself: the
// message is handed over at once, encrypted with a reveal key the server
// keeps, and the server gives the key out at the chosen moment. The message
// then goes out also when this computer is off, asleep or offline, or
// Halyard is closed or removed.
//
// The way is chosen by Halyard, never asked (wayFor): WhatsApp's for a text
// message to a person or a group at a whole minute at least NativeMinAhead
// ahead, Halyard's clock for the rest (a file, another kind of chat, a time
// too close). The way is a hashed field of the send-later action (only
// WhatsApp's way has it), so what a view showed and what the press approves
// name the same way.
//
// Never twice: the press stores the row in state "handing" before the
// hand-over, in the transaction that ends the draft; the hand-over's answer
// moves it to "with_whatsapp" (WhatsApp holds it), "not_sent" (WhatsApp
// refused it, or nothing left this computer: offered again) or "unknown"
// (no clear answer: never handed over again and never moved to the clock).
// A restart that finds "handing" makes it "unknown" too. The clock only ever
// loads rows in state "scheduled", and refuses one of WhatsApp's way in any
// case (sendDue), so a message handed to WhatsApp is never sent by Halyard's
// clock as well.
//
// Taking it back (takeBack: Cancel, Change time, Send now, a chat taken off
// the list) is a MESSAGE_UNSCHEDULE that WhatsApp must confirm; only then
// does the row leave "with_whatsapp" (to "missed" with reason "taken_back",
// or "stopped" for a chat off the list), and only then do the person's acts
// go on. Offline, refused or without a clear answer nothing else changes, and
// the person is told that it still goes out, or that this is not known.
//
// At its moment WhatsApp's notice (NativePosted) makes the row "sent", with
// the archive copy written in the same transaction, or "missed" with the
// reason "wa_failed". Without a notice for nativeNoWord after the moment the
// row becomes "unknown" ("no_word"); a notice that comes later still counts.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"halyard/internal/archive"
	"halyard/internal/tools"
)

// NativeScheduling switches WhatsApp's own scheduling on (the one switch is
// tools.NativeScheduling, so the AI's texts follow it). Off, every message
// sent later takes Halyard's clock, exactly as before it existed.
const NativeScheduling = tools.NativeScheduling

// takeBackProven says that a test with a real account has shown that
// WhatsApp keeps a message back once it accepted the request to take it
// back. Until then (review of job 108, B1: the request goes without the
// edit attribute WhatsApp's own clients send, and the server's answer proves
// only that it arrived) the texts say only that WhatsApp was asked to take it
// back and accepted the request (shownReason, ScheduleCancel's detail), and
// Send now on a message WhatsApp holds is refused (ErrSendNowHeld), so it can
// never go out twice. True: everything as built.
const takeBackProven = false

// The ways a message sent later can take (the hashed field "way").
const (
	WayWhatsApp = "whatsapp" // WhatsApp's own scheduling: the computer can be off
	WayClock    = "clock"    // Halyard's clock: the computer must be on then
)

// Limits of WhatsApp's own scheduling. WhatsApp takes moments from 10
// minutes (to the minute) to 14 days ahead (Baileys, WazzapClients).
const (
	NativeMinAhead = 12 * time.Minute // the earliest moment at the prepare, so the press still finds nativeMinPress
	nativeMinPress = 11 * time.Minute // the earliest moment at the press: a minute more than WhatsApp's 10
	// nativeNoWord: this long after its moment without WhatsApp's notice,
	// the outcome counts as not known
	nativeNoWord = 30 * time.Minute
	// nativeRetake: how often the clock tries again to take back a message
	// whose chat left the list
	nativeRetake = time.Minute
	// nativeTakeBackTimeout bounds a taking back by the clock (it holds the
	// clock's tick)
	nativeTakeBackTimeout = 30 * time.Second
)

// More states of a stored schedule (the scheduled table).
const (
	SchedHanding      = "handing"       // being handed to WhatsApp; a restart makes it unknown
	SchedWithWhatsApp = "with_whatsapp" // WhatsApp holds it and sends it at its moment
)

// More reasons (scheduled.reason).
const (
	SchedWARefused = "wa_refused" // WhatsApp refused the hand-over (not_sent)
	SchedWAFull    = "wa_full"    // WhatsApp holds as many scheduled messages for this chat as it allows (not_sent)
	SchedWAFailed  = "wa_failed"  // WhatsApp said at the moment that it could not send it (missed)
	SchedTakenBack = "taken_back" // taken back from WhatsApp, then not sent (missed)
	SchedNoWord    = "no_word"    // its moment passed and WhatsApp said nothing (unknown)
	SchedTakeBack  = "take_back"  // with_whatsapp: its chat left the list; Halyard tries to take it back
	// SchedTakeBackAccepted is how views are told "taken_back" while
	// takeBackProven is false: WhatsApp was asked to take it back and
	// accepted the request (never stored; shownReason)
	SchedTakeBackAccepted = "take_back_accepted"
)

// shownReason is a row's reason as views are told it: "taken_back" says
// only that WhatsApp accepted the request while that is not proven to keep
// the message back (takeBackProven).
func shownReason(reason string) string {
	if !takeBackProven && reason == SchedTakenBack {
		return SchedTakeBackAccepted
	}
	return reason
}

// Audit kinds of WhatsApp's own scheduling. Never the text, never a key.
const (
	AuditScheduleHanded          = "schedule.handed"           // WhatsApp took it
	AuditScheduleHandOverFailed  = "schedule.handover_failed"  // refused, offline or not known
	AuditScheduleTakenBack       = "schedule.taken_back"       // WhatsApp confirmed taking it back
	AuditScheduleTakeBackFailed  = "schedule.take_back_failed" // not taken back: offline, refused or not known
	AuditSchedulePosted          = "schedule.posted"           // WhatsApp's notice at the moment
	AuditScheduleNoWord          = "schedule.no_word"          // no notice nativeNoWord after the moment
	nativePlace                  = "whatsapp"                  // the place of a send WhatsApp made at its moment
	nativeServerFull             = 419                         // WhatsApp's answer: too many scheduled in this chat
	nativeStatusOK               = "SUCCESS"                   // WhatsApp's notice: it went out
	nativeOutcomeOffline         = "offline"
	nativeOutcomeRefused         = "refused"
	nativeOutcomeUnknown         = "unknown"
	nativeOutcomeAfterTakingBack = "after_taking_back"
	nativeOutcomeAfterNotSent    = "after_not_sent"
	// AuditScheduleTakeBackAsked is written just before a request to take a
	// message back leaves, so a later refusal knows that an earlier request
	// may have reached WhatsApp (takeBack, review of job 108, m3)
	AuditScheduleTakeBackAsked = "schedule.take_back_asked"
)

// Errors of taking a message back from WhatsApp. Each says what happens to
// the message, in plain words.
var (
	ErrNativeTooClose  = errors.New("not scheduled: the time is now too close for WhatsApp to schedule it (at least 11 minutes ahead); pick the time again")
	ErrHandingOver     = errors.New("not done: it is being handed to WhatsApp right now; try again in a moment")
	ErrTakeBackOffline = errors.New("not done: Halyard is not connected to WhatsApp now, so it could not take the message back. WhatsApp still sends it at the time set, also with this computer off")
	ErrTakeBackRefused = errors.New("not done: WhatsApp did not give the message back. It still sends it at the time set")
	ErrTakeBackUnknown = errors.New("not done: WhatsApp did not answer in time, so it is not known whether it gave the message back. It may still go out at the time set; try again in a moment")
	ErrTakeBackAccount = errors.New("not done: this message was handed to WhatsApp by another linked account, so Halyard cannot take it back. WhatsApp still sends it at the time set")
	// ErrSendNowHeld: Send now or a new time on a message WhatsApp holds, or
	// accepted to give back, while taking it back is not proven
	// (takeBackProven; Manager.unprovenTwice)
	ErrSendNowHeld = errors.New("not done, so that it cannot arrive twice: cancel it, or let WhatsApp send it at its time, and ask for a new message if you need another time")
	// ErrChangeTakenBack: a new time whose transaction failed after WhatsApp
	// accepted the request to give the old message back (review of job 108,
	// m5): the old message waits under Missed
	ErrChangeTakenBack = errors.New("not changed: WhatsApp accepted the request to give the message back, but the new time could not be stored, so the message now waits under Missed in Halyard's window and Halyard does not send it by itself")
)

// ErrOffline marks a hand-over or a taking back that never left this
// computer because WhatsApp was not connected. It wraps ErrNotSent.
var ErrOffline = fmt.Errorf("%w: WhatsApp is not connected", ErrNotSent)

// WARefused is WhatsApp's server answering a hand-over or a taking back with
// an error code: it did not take it.
type WARefused struct{ Code int }

func (e *WARefused) Error() string { return fmt.Sprintf("WhatsApp refused it (error %d)", e.Code) }

// NativeSender is the client's part of WhatsApp's own scheduling. An error
// that wraps ErrNotSent means nothing left this computer (ErrOffline: not
// connected); a *WARefused means WhatsApp's server refused it; any other
// error means the outcome is not known.
type NativeSender interface {
	// ScheduleApproved hands the one message p allows (TakeSchedule) to
	// WhatsApp, to be sent at its moment.
	ScheduleApproved(ctx context.Context, p *Approved) error
	// UnscheduleApproved asks WhatsApp to take back the message p names
	// (TakeUnschedule) and waits for its answer.
	UnscheduleApproved(ctx context.Context, p *Approved) error
}

// laterWay is the way of a send-later action: WayWhatsApp only when its
// hashed field says so.
func laterWay(a *Action) string {
	if a != nil && a.Kind == KindSendLater && a.Field("way") == WayWhatsApp {
		return WayWhatsApp
	}
	return WayClock
}

// nativeSender is the connected client when it can schedule with WhatsApp.
func (m *Manager) nativeSender() NativeSender {
	if m.o.Sender == nil {
		return nil
	}
	s := m.o.Sender()
	if s == nil {
		return nil
	}
	ns, _ := s.(NativeSender)
	return ns
}

// nativeChat: WhatsApp schedules in chats with a person and in groups only
// (WAWebIsScheduledMessagesAvailableForChat, as Baileys reads it): not
// channels, broadcasts, status or bots. The own chat is a person's chat.
func nativeChat(jid string) bool {
	user, server, ok := strings.Cut(jid, "@")
	if !ok || user == "" || strings.Contains(user, ":") {
		return false
	}
	switch server {
	case "s.whatsapp.net", "lid", "g.us":
		return true
	}
	return false
}

// wayFor is the way a message with the eleven send fields takes at the
// moment at, asked now: WhatsApp's own scheduling for a text to a person or
// a group, at a whole minute from NativeMinAhead to ScheduleMaxAhead ahead;
// Halyard's clock for everything else, and whenever want is WayClock (the
// person chose it after WhatsApp refused).
func wayFor(fields []string, at int64, want string, now time.Time) string {
	return wayForMin(fields, at, want, now, NativeMinAhead)
}

// wayForMin is wayFor with min instead of NativeMinAhead as the earliest
// moment: nativeMinPress for a moment a view or Claude's question already
// showed as WhatsApp's, which counts at the press while WhatsApp can still
// take it.
func wayForMin(fields []string, at int64, want string, now time.Time, min time.Duration) string {
	if !NativeScheduling || want == WayClock || len(fields) < sendLegacyFields {
		return WayClock
	}
	switch {
	case fields[6] != "": // file_sha256: WhatsApp's way carries text only
		return WayClock
	case !nativeChat(fields[1]):
		return WayClock
	case at%60 != 0 || at < now.Add(min).Unix() || at > now.Add(ScheduleMaxAhead).Unix():
		return WayClock
	}
	return WayWhatsApp
}

// wayAt is wayFor now, and Halyard's clock while no connected client can
// hand a message to WhatsApp (offline, or a sender without WhatsApp's own
// scheduling): a way that cannot be taken is never shown.
func (m *Manager) wayAt(fields []string, at int64, want string) string {
	if m.nativeSender() == nil {
		return WayClock
	}
	return wayFor(fields, at, want, m.now())
}

// pressWay is the way at the press for a moment a view or Claude's question
// showed with the way shown: WhatsApp's while WhatsApp can still take it
// (at least nativeMinPress ahead), so a person who read the dialog for a
// while is not moved to the clock; below that, wayAt's answer, which the
// view shows before a new press (never moved to the clock unasked).
//
// WhatsApp's way only when the view named it: a view that names no way
// (a halyard-mcp from before WhatsApp's own scheduling, still running in
// Claude Desktop through an update) showed Halyard's clock, so it gets the
// clock (review of job 108, M1).
func (m *Manager) pressWay(fields []string, at int64, shown string) string {
	if shown != WayWhatsApp {
		return WayClock
	}
	way := m.wayAt(fields, at, shown)
	if way == WayClock && shown == WayWhatsApp && m.nativeSender() != nil && wayForMin(fields, at, "", m.now(), nativeMinPress) == WayWhatsApp {
		return WayWhatsApp
	}
	return way
}

// ScheduleWay answers which way a message would take at the moment at, for a
// waiting draft (id) or a stored schedule (schedule), so a view shows it
// before the press; want "clock" asks for Halyard's clock. It reveals no
// text and needs no one-time value. "" when neither is found.
func (m *Manager) ScheduleWay(ctx context.Context, id, schedule string, at int64, want string) string {
	var fields []string
	if schedule != "" {
		r, err := loadRow(ctx, m.o.DB, schedule)
		if err != nil {
			return ""
		}
		p, err := rowPending(r)
		if err != nil {
			return ""
		}
		fields = sendFields(p.act)
	} else {
		m.mu.Lock()
		p := m.pending[id]
		if p != nil && p.act.Kind == KindSend {
			fields = sendFields(p.act)
		}
		m.mu.Unlock()
		if fields == nil {
			return ""
		}
	}
	return m.wayAt(fields, at, want)
}

// newWAID is a message id in the form WhatsApp's own clients make ("3EB0"
// and 18 hex digits), made before the hand-over so the row knows it.
func newWAID() (string, error) {
	var b [9]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "3EB0" + strings.ToUpper(hex.EncodeToString(b[:])), nil
}

// newRKID is a reveal key's id: a random UUID, as WhatsApp Web makes it.
func newRKID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:], nil
}

// handOverApproved is the approval of one hand-over, made by executeSchedule
// only, after the person's press on this send-later action was accepted and
// the row stored in state "handing".
func handOverApproved(a *Action, waID, rkid string) (*Approved, error) {
	return nativeApproved(a, &nativeOp{waID: waID, rkid: rkid})
}

// unscheduleApproved is the approval of taking one stored message back from
// WhatsApp, made by takeBack only, for a row WhatsApp holds.
func unscheduleApproved(a *Action, waID, rkid string) (*Approved, error) {
	return nativeApproved(a, &nativeOp{unschedule: true, waID: waID, rkid: rkid})
}

func nativeApproved(a *Action, op *nativeOp) (*Approved, error) {
	if laterWay(a) != WayWhatsApp || op.waID == "" || op.rkid == "" {
		return nil, ErrNotApproved
	}
	h, err := a.Hash()
	if err != nil {
		return nil, err
	}
	return &Approved{valid: true, kind: KindSendLater, hash: h, action: *a, native: op}, nil
}

// nativeIDs are the message id and the reveal key's id of a row of
// WhatsApp's way (table wa_scheduled, written with the row and never changed).
func nativeIDs(ctx context.Context, q rowQuery, id string) (waID, rkid string, err error) {
	err = q.QueryRowContext(ctx, `SELECT wa_id, rkid FROM wa_scheduled WHERE id = ?`, id).Scan(&waID, &rkid)
	return waID, rkid, err
}

// handOver gives a stored message to WhatsApp (row in state "handing") and
// writes the answer: "with_whatsapp", "not_sent" (refused, or nothing left
// this computer; the message stays under Scheduled, offered again) or
// "unknown" (never handed over again by itself, never moved to the clock).
func (m *Manager) handOver(ctx context.Context, p *pending, out *Outcome, waID, rkid string) *Outcome {
	m.sendMu.Lock()
	defer m.sendMu.Unlock()
	out.Way = WayWhatsApp
	ok, err := handOverApproved(p.act, waID, rkid)
	if err == nil {
		if ns := m.nativeSender(); ns == nil {
			err = ErrOffline
		} else {
			sctx, cancel := context.WithTimeout(ctx, sendTimeout)
			err = ns.ScheduleApproved(sctx, ok)
			cancel()
		}
	}
	f := map[string]any{"action": p.act.ID, "kind": string(KindSendLater), "hash": p.hash,
		"send_at": p.sendAt, "msg_id": waID}
	state, reason, kind := SchedWithWhatsApp, "", AuditScheduleHanded
	var refused *WARefused
	switch {
	case err == nil:
		out.State = "scheduled"
	case errors.As(err, &refused):
		state, reason, kind = SchedNotSent, SchedWARefused, AuditScheduleHandOverFailed
		if refused.Code == nativeServerFull {
			reason = SchedWAFull
		}
		f["outcome"], f["code"] = nativeOutcomeRefused, refused.Code
		out.State, out.Detail = "not_sent", reason
	case errors.Is(err, ErrNotSent):
		state, reason, kind = SchedNotSent, SchedWARefused, AuditScheduleHandOverFailed
		f["outcome"] = nativeOutcomeRefused
		if errors.Is(err, ErrOffline) {
			reason, f["outcome"] = SchedOffline, nativeOutcomeOffline
		}
		out.State, out.Detail = "not_sent", reason
	default:
		state, reason, kind = SchedUnknown, SchedNoAnswer, AuditScheduleHandOverFailed
		f["outcome"] = nativeOutcomeUnknown
		out.State, out.Detail = "unknown", reason
	}
	if err != nil {
		f["reason"] = err.Error()
	}
	m.moveNative(ctx, p.act.ID, SchedHanding, state, reason, kind, f)
	return out
}

// moveNative moves row id from state from to state with reason and writes
// the audit row, in one transaction, only while the row is still in from.
func (m *Manager) moveNative(ctx context.Context, id, from, state, reason, kind string, f map[string]any) bool {
	ctx = context.WithoutCancel(ctx)
	moved := false
	err := func() error {
		tx, err := m.o.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		res, err := tx.ExecContext(ctx, `UPDATE scheduled SET state = ?, reason = ?, updated = ? WHERE id = ? AND state = ?`,
			state, reason, m.now().Unix(), id, from)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return nil
		}
		if err := m.auditTo(ctx, tx, kind, f); err != nil {
			return err
		}
		moved = true
		return tx.Commit()
	}()
	if err != nil {
		moved = false
		m.o.Logf("scheduled message %s: %v", id, err)
	}
	return moved
}

// takeBack takes a message WhatsApp holds back from it, for why (cancel,
// change, send_now, chat_removed), and on WhatsApp's confirmation moves the
// row to state with reason. A row WhatsApp does not hold is left as it is
// (nil). Offline, refused or without a clear answer nothing changes and the
// error says that it still goes out, or that this is not known.
func (m *Manager) takeBack(ctx context.Context, id, why, state, reason string, timeout time.Duration) error {
	ctx = context.WithoutCancel(ctx)
	m.sendMu.Lock()
	defer m.sendMu.Unlock()
	r, err := loadRow(ctx, m.o.DB, id)
	if err != nil {
		return err
	}
	// a hand-over whose answer is not known may be held by WhatsApp: while
	// its moment is ahead it is asked back as well, and a refusal then
	// leaves it not known (review of job 107: never twice)
	unknown := r.state == SchedUnknown
	switch {
	case r.state == SchedHanding:
		return ErrHandingOver
	case r.state == SchedWithWhatsApp:
	case unknown && r.sendAt > m.now().Unix():
		if _, _, err := nativeIDs(ctx, m.o.DB, r.id); err != nil {
			return nil // one of Halyard's clock: nothing at WhatsApp
		}
	default:
		return nil
	}
	p, err := rowPending(r)
	if err != nil {
		return err
	}
	waID, rkid, err := nativeIDs(ctx, m.o.DB, r.id)
	if err != nil {
		return err
	}
	f := map[string]any{"action": r.id, "kind": string(KindSendLater), "hash": r.hash, "send_at": r.sendAt,
		"why": why}
	if account, aerr := m.accountRead(); aerr != nil || account != r.sender {
		f["outcome"] = nativeOutcomeOffline
		f["reason"] = "another account"
		_ = m.audit(ctx, AuditScheduleTakeBackFailed, f)
		if aerr == nil && account != "" {
			return ErrTakeBackAccount
		}
		return ErrTakeBackOffline
	}
	// an earlier request may have reached WhatsApp (its answer not known, or
	// a crash before its answer was written): a refusal now may mean that
	// WhatsApp no longer holds it, so nothing says it still goes out
	earlier := m.mayBeTakenBack(ctx, r.id)
	ok, err := unscheduleApproved(p.act, waID, rkid)
	if err == nil {
		if ns := m.nativeSender(); ns == nil {
			err = ErrOffline
		} else {
			_ = m.audit(ctx, AuditScheduleTakeBackAsked, map[string]any{"action": r.id, "kind": string(KindSendLater), "why": why})
			sctx, cancel := context.WithTimeout(ctx, timeout)
			err = ns.UnscheduleApproved(sctx, ok)
			cancel()
		}
	}
	var refused *WARefused
	switch {
	case err == nil:
		if !m.moveNative(ctx, r.id, r.state, state, reason, AuditScheduleTakenBack, f) {
			// moved meanwhile (WhatsApp's notice): the row says what happened
			return ErrScheduleGone
		}
		return nil
	case errors.As(err, &refused):
		f["outcome"], f["code"], f["reason"] = nativeOutcomeRefused, refused.Code, err.Error()
		_ = m.audit(ctx, AuditScheduleTakeBackFailed, f)
		if unknown || earlier {
			return ErrTakeBackUnknown // it may never have reached WhatsApp, or may still go out
		}
		return ErrTakeBackRefused
	case errors.Is(err, ErrNotSent):
		f["outcome"], f["reason"] = nativeOutcomeOffline, err.Error()
		_ = m.audit(ctx, AuditScheduleTakeBackFailed, f)
		if earlier {
			return ErrTakeBackUnknown
		}
		return ErrTakeBackOffline
	default:
		f["outcome"], f["reason"] = nativeOutcomeUnknown, err.Error()
		_ = m.audit(ctx, AuditScheduleTakeBackFailed, f)
		return ErrTakeBackUnknown
	}
}

// mayBeTakenBack reports whether an earlier request to take row id back may
// have reached WhatsApp without a clear answer: its outcome was not known,
// or none was written (a crash between WhatsApp's answer and the row's move).
// A refusal, or no connection, then says "not known", never that it still
// goes out (review of job 108, m3). Unreadable: it may.
func (m *Manager) mayBeTakenBack(ctx context.Context, id string) bool {
	rows, err := m.o.DB.QueryContext(ctx, `SELECT kind, COALESCE(detail, '') FROM audit WHERE kind IN (?, ?) ORDER BY id`,
		AuditScheduleTakeBackAsked, AuditScheduleTakeBackFailed)
	if err != nil {
		return true
	}
	defer rows.Close()
	may, open := false, false
	for rows.Next() {
		var k, d string
		var f map[string]any
		if rows.Scan(&k, &d) != nil || json.Unmarshal([]byte(d), &f) != nil || f["action"] != id {
			continue
		}
		if k == AuditScheduleTakeBackAsked {
			may = may || open // the one before it has no answer written
			open = true
			continue
		}
		if !open {
			continue // nothing left this computer (another account, not connected)
		}
		open = false
		if f["outcome"] == nativeOutcomeUnknown {
			may = true
		}
	}
	return may || open || rows.Err() != nil
}

// watchNative is the clock's look at the messages WhatsApp holds: it never
// sends them. It notes when Halyard can no longer take one back (unlinked,
// another account), takes back one whose chat left the list before its
// moment, and makes one "unknown" that WhatsApp said nothing about
// nativeNoWord after its moment.
//
// A hand-over whose answer is not known ("unknown") may be held by WhatsApp:
// its chat leaving the list before its moment takes it back as well (review
// of job 108, m4). After this computer was off or offline, WhatsApp's notices
// of that time come once it is connected again: no message is made "unknown"
// before they have arrived (Options.CaughtUp; review of job 108, m6).
func (m *Manager) watchNative(ctx context.Context, account string, unl bool) {
	rows, err := loadRows(ctx, m.o.DB, []string{SchedWithWhatsApp, SchedUnknown})
	if err != nil {
		m.o.Logf("scheduled messages: %v", err)
		return
	}
	caught := unl || m.o.CaughtUp == nil || m.o.CaughtUp()
	for _, r := range rows {
		now := m.now()
		if r.state == SchedUnknown {
			if now.Unix() < r.sendAt && !unl && r.sender == account {
				if _, _, err := nativeIDs(ctx, m.o.DB, r.id); err == nil {
					m.takeBackOffList(ctx, r)
				}
			}
			continue
		}
		switch {
		case caught && now.Sub(time.Unix(r.sendAt, 0)) > nativeNoWord:
			m.moveNative(ctx, r.id, SchedWithWhatsApp, SchedUnknown, SchedNoWord, AuditScheduleNoWord,
				map[string]any{"action": r.id, "kind": string(KindSendLater), "hash": r.hash, "send_at": r.sendAt})
		case unl || r.sender != account:
			why := SchedUnlinked
			if !unl {
				why = SchedAccount
			}
			m.noteReason(ctx, r, why)
		case now.Unix() < r.sendAt:
			m.takeBackOffList(ctx, r)
		}
	}
}

// noteReason writes why on a row WhatsApp holds, so views say why Halyard can
// no longer take it back (it still goes out).
func (m *Manager) noteReason(ctx context.Context, r *schedRow, why string) {
	if r.reason == why {
		return
	}
	if _, err := m.o.DB.ExecContext(context.WithoutCancel(ctx), `UPDATE scheduled SET reason = ?, updated = ? WHERE id = ? AND state = ?`,
		why, m.now().Unix(), r.id, SchedWithWhatsApp); err != nil {
		m.o.Logf("scheduled message %s: %v", r.id, err)
	}
}

// takeBackOffList takes back, before its moment, a message WhatsApp holds
// whose chat was on the readable list when it was drafted and is off it now
// (as a press would refuse it). Until WhatsApp confirms, the row stays and
// says so (reason take_back); the clock tries again every nativeRetake.
func (m *Manager) takeBackOffList(ctx context.Context, r *schedRow) {
	sv, err := savedOf(r)
	if err != nil || !sv.OnList || m.o.OnList == nil {
		return
	}
	on, err := m.o.OnList(ctx, r.recipient)
	if err != nil || on {
		return
	}
	m.retakeMu.Lock()
	if m.retake == nil {
		m.retake = map[string]time.Time{}
	}
	last, tried := m.retake[r.id]
	if tried && m.o.Real().Sub(last) < nativeRetake {
		m.retakeMu.Unlock()
		return
	}
	m.retake[r.id] = m.o.Real()
	m.retakeMu.Unlock()
	m.noteReason(ctx, r, SchedTakeBack)
	if err := m.takeBack(ctx, r.id, "chat_removed", SchedStopped, SchedChatRemoved, nativeTakeBackTimeout); err != nil {
		m.o.Logf("scheduled message %s: its chat left the list: %v", r.id, err)
	}
}

// NativePosted takes WhatsApp's notice about a message Halyard handed to it
// (rkid names the reveal key; ok: it went out). A notice for a message
// scheduled elsewhere (on the phone) is not Halyard's and is ignored.
// It went out: the row becomes "sent" and the archive keeps the message,
// in one transaction; it did not: "missed" with reason "wa_failed", offered
// again. A notice for a row Halyard took back is recorded and, when it went
// out, ends the row and the draft Send now made again, so the message is not
// offered or sent a second time.
func (m *Manager) NativePosted(ctx context.Context, rkid string, ok bool) {
	ctx = context.WithoutCancel(ctx)
	if rkid == "" {
		return
	}
	var id, waID string
	if err := m.o.DB.QueryRowContext(ctx, `SELECT id, wa_id FROM wa_scheduled WHERE rkid = ?`, rkid).Scan(&id, &waID); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			m.o.Logf("scheduled message notice: %v", err)
		}
		return
	}
	m.sendMu.Lock()
	defer m.sendMu.Unlock()
	r, err := loadRow(ctx, m.o.DB, id)
	if err != nil {
		m.o.Logf("scheduled message %s: %v", id, err)
		return
	}
	f := map[string]any{"action": r.id, "kind": string(KindSendLater), "hash": r.hash, "send_at": r.sendAt,
		"msg_id": waID, "ok": ok, "state": r.state}
	waiting := r.state == SchedHanding || r.state == SchedWithWhatsApp || r.state == SchedUnknown
	switch {
	case r.state == SchedSent:
		return // a notice again
	case !waiting:
		// taken back, or "not_sent": a hand-over thought not to have left
		// may have reached WhatsApp after all (review of job 108, m2); it
		// went out, so it is not offered again
		f["outcome"] = nativeOutcomeAfterTakingBack
		if r.state == SchedNotSent {
			f["outcome"] = nativeOutcomeAfterNotSent
		}
		_ = m.audit(ctx, AuditSchedulePosted, f)
		m.o.Logf("scheduled message %s: WhatsApp's notice came for a message it was not thought to hold (%s, went out: %v)", r.id, r.state, ok)
		if !ok {
			return
		}
		if sv, err := savedOf(r); err == nil && r.state == SchedRestored && sv.Restored != "" {
			m.endRestoredDraft(ctx, sv.Restored)
		}
		if r.fields.Valid && (r.state == SchedMissed || r.state == SchedStopped || r.state == SchedRestored || r.state == SchedNotSent) {
			m.nativeSent(ctx, r, waID, f)
		}
	case ok:
		m.nativeSent(ctx, r, waID, f)
	default:
		f["reason"] = SchedWAFailed
		m.moveNative(ctx, r.id, r.state, SchedMissed, SchedWAFailed, AuditScheduleMissed, f)
	}
}

// endRestoredDraft ends the draft Send now made again from a row whose
// message WhatsApp sent after all, if it still waits: it must not go out a
// second time.
func (m *Manager) endRestoredDraft(ctx context.Context, id string) {
	m.mu.Lock()
	p := m.pending[id]
	if p != nil {
		delete(m.pending, id)
		m.endLocked(id, ErrSentByWhatsApp)
	}
	m.mu.Unlock()
	if p == nil {
		return
	}
	clear(p.file)
	f := actionFields(p.act)
	f["reason"] = ErrSentByWhatsApp.Error()
	_ = m.audit(ctx, AuditDropped, f)
}

// ErrSentByWhatsApp: a draft Send now made again from a message WhatsApp
// then sent at its moment after all.
var ErrSentByWhatsApp = errors.New("not sent: WhatsApp sent this message at its time after all, so it is not sent again")

// nativeSent writes that WhatsApp sent row r's message at its moment: the
// row becomes "sent" (its content cleared), with send.sent (place
// "whatsapp") and the archive copy in the same transaction, once.
func (m *Manager) nativeSent(ctx context.Context, r *schedRow, waID string, f map[string]any) {
	p, err := rowPending(r)
	if err != nil {
		m.o.Logf("scheduled message %s: %v", r.id, err)
		return
	}
	a := p.act
	msg := &archive.Message{ChatJID: a.Field("recipient"), MsgID: waID, SenderJID: a.Field("sender"), FromMe: true,
		TS: time.Unix(r.sendAt, 0), Kind: "text", Body: a.Field("text"), Source: "sent"}
	sf := actionFields(a)
	sf["place"], sf["msg_id"] = nativePlace, waID
	err = func() error {
		tx, err := m.o.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		res, err := tx.ExecContext(ctx, `UPDATE scheduled SET state = ?, reason = '', updated = ?, fields = NULL, file = NULL, saved = NULL WHERE id = ? AND state = ?`,
			SchedSent, m.now().Unix(), r.id, r.state)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return nil
		}
		if err := m.auditTo(ctx, tx, AuditSchedulePosted, f); err != nil {
			return err
		}
		if err := m.auditTo(ctx, tx, AuditSent, sf); err != nil {
			return err
		}
		if _, _, err := archive.InsertMessage(ctx, tx, msg); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if err != nil {
		m.o.Logf("scheduled message %s: %v", r.id, err)
	}
}

// IsNativeMessage reports whether WhatsApp message id in chat is one Halyard
// handed to WhatsApp's own scheduling: its archive copy is written from
// WhatsApp's notice (NativePosted), so the daemon does not store the sealed
// copy a history sync may bring.
func (m *Manager) IsNativeMessage(ctx context.Context, waID string) bool {
	var n int
	if err := m.o.DB.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM wa_scheduled WHERE wa_id = ?`, waID).Scan(&n); err != nil {
		return false
	}
	return n > 0
}
