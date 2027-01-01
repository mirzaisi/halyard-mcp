package approval

// Send later after Claude's question (docs/DESIGN.md "Approval in the chat",
// "Send later"; docs/THREAT_MODEL.md T33). In Claude Code and Claude projects
// the person schedules a message with the same one press that sends one:
// Claude Code's question for schedule_whatsapp_message, which shows to,
// message and goes_out. It joins the two parts without changing either:
//
//   - the draft: made by wa_draft_message with suggested_time. The daemon
//     resolves the moment when the draft is made and writes it in words
//     (goes_out: weekday, date, time, zone and offset of the computer), in
//     the draft's lines for Claude's question. A day and time that a clock
//     change jumps over or repeats, a draft with a file, or no usable time
//     gets no goes_out line: it waits in Halyard's window, whose Send later
//     picker the suggestion fills;
//   - every check of approval in the chat, on every call: the switch, the
//     client's name and version, the 20 an hour (this press counts), and the
//     three lines byte for byte against a waiting draft of this account that
//     the person did not change;
//   - the moment: 2 minutes to 14 days ahead at the call, inside the hash of
//     the send-later action, and checked again by Approve;
//   - the press: the present Send later press (SchedulePrepare's action,
//     Approve, executeSchedule) at place "chat_later", with a one-time value
//     made for it and never handed to a view, under the in-chat lock. From
//     then on the stored message is like any other: the window's list,
//     Missed, the limit of 20 scheduled, the clock's checks at its moment.
//
// Sending without asking never schedules: its tool refuses such drafts
// (noask.go), and no tool changes or cancels a stored message.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"halyard/internal/i18n"
	"halyard/internal/tools"
)

// PlaceChatLater is a message scheduled after Claude's question ("scheduled
// after Claude's question"). As for place "chat", Halyard cannot see who
// answered that question (T27). No view is ever handed a one-time value
// for it: InChatSchedule makes one for its own press only.
const PlaceChatLater = "chat_later"

// Why a draft the person wants later has no goes_out line (ChatLines.Later):
// it waits in Halyard's window.
const (
	LaterNoTime      = "no_time"      // no suggested time, or one that cannot be used
	LaterClockChange = "clock_change" // the day and time are skipped or happen twice that day
	LaterFile        = "file"         // a file goes with it: the question has no row for it
)

// Errors of schedule_whatsapp_message.
var (
	// ErrChatLaterNone: no waiting draft at all. The same answer for a chat
	// that does not exist and one the AI may not read.
	ErrChatLaterNone = errors.New("not scheduled: no draft waits; make it with wa_draft_message and suggested_time, then call schedule_whatsapp_message with the to, message and goes_out lines it gives; if you called it already, the message may be scheduled: wa_draft_status says")
	// ErrChatLaterNotLater: the newest waiting draft was made without a time.
	ErrChatLaterNotLater = errors.New("not scheduled: the waiting draft was made without suggested_time; to send it now use send_whatsapp_message, to send it later make it again with suggested_time (replaces: its id)")
	// ErrChatLaterDiffers: what the question showed is not the stored draft.
	ErrChatLaterDiffers = errors.New("not scheduled: what the question showed is not this draft exactly")
	// ErrChatLaterWindow: the draft cannot be scheduled in the chat (Why says
	// why, as a code); it waits in Halyard's window.
	ErrChatLaterWindow = errors.New("not scheduled: this draft cannot be scheduled in the chat; it waits in Halyard's window, where the person presses Send later")
	// ErrChatLaterTime: the moment the question showed has passed (or is more
	// than 14 days ahead).
	ErrChatLaterTime = errors.New("not scheduled and not sent: the time the question showed has passed (or is more than 14 days ahead); tell the person and ask for a new time, then make the draft again with a new suggested_time (replaces: its id)")
	// ErrChatLaterWay: the question showed WhatsApp's way, and at the Allow
	// the moment is too close for WhatsApp (native.go): never moved to
	// Halyard's clock unasked; the right line, which names the clock, comes
	// with it, so the person is asked again.
	ErrChatLaterWay = errors.New("not scheduled and not sent: the time is now too close for WhatsApp to send it by itself (it needs at least 11 minutes), so it could only go by Halyard's clock, and then this computer must be on and awake at that time, with Halyard running; tell the person, and if they still want it, call schedule_whatsapp_message again with the new goes_out line so they are asked again")
	// ErrChatLaterAlready: the same message to the same chat is already
	// stored for the same moment (a call repeated after a lost answer).
	ErrChatLaterAlready = errors.New("not scheduled: the same message to the same chat is already scheduled for that moment, so it was not added again; it is listed in Halyard's window (Approvals, Scheduled)")
)

// chatLaterErrKeys are the refusals of schedule_whatsapp_message and their
// texts (locales/go); the English text is the error's own.
var chatLaterErrKeys = []struct {
	err  error
	key  string
	args []any
}{
	{ErrChatLaterNone, "chatlater.err.none", nil},
	{ErrChatLaterNotLater, "chatlater.err.not_later", nil},
	{ErrChatLaterDiffers, "chatlater.err.differs", nil},
	{ErrChatLaterWindow, "chatlater.err.window", nil},
	{ErrChatLaterTime, "chatlater.err.time", nil},
	{ErrScheduleFull, "chatlater.err.full", []any{MaxScheduled}},
	{ErrChatLaterAlready, "chatlater.err.already", nil},
	{ErrScheduleTooClose, "chatlater.err.time", nil},
	{ErrChatLaterWay, "chatlater.err.way", nil},
	{ErrNativeTooClose, "chatlater.err.way", nil},
}

// chatLaterErr is err in the language set for Halyard.
func (m *Manager) chatLaterErr(err error) string {
	l := m.lang()
	for _, e := range chatLaterErrKeys {
		if errors.Is(err, e.err) {
			return l.T(e.key, e.args...)
		}
	}
	return m.inChatErr(err)
}

// handOverErr is, in the language set for Halyard, what the AI tells the
// person when WhatsApp did not clearly take a message scheduled after
// Claude's question (native.go): it waits in Halyard's window, or its
// outcome is not known.
func (m *Manager) handOverErr(out *Outcome) string {
	l := m.lang()
	switch {
	case out.State == "unknown":
		return l.T("chatlater.err.handover_unknown")
	case out.State == "not_sent" && out.Detail == SchedWAFull:
		return l.T("chatlater.err.handover_full")
	case out.State == "not_sent" && out.Detail == SchedOffline:
		return l.T("chatlater.err.handover_offline")
	case out.State == "not_sent":
		return l.T("chatlater.err.handover_refused")
	}
	return out.Detail
}

// zoneWord is a time zone's short name as views show it (letters only).
var zoneWord = regexp.MustCompile(`^[A-Za-z]{2,5}$`)

// laterLine is a moment in words as the card shows it, for Claude's
// question: weekday, date, time, and zone and offset of the computer
// ("Saturday, 2027-01-16, 08:00 (CET, UTC+01:00)"). The weekday is in
// Halyard's language. In a right-to-left language the weekday goes after the
// zone: digits that follow a right-to-left word join its run, and a host
// that applies the bidi rules could then show the date and time reordered.
func laterLine(l i18n.L, t time.Time, loc *time.Location) string {
	lt := Local(t, loc)
	zone := ""
	if zoneWord.MatchString(lt.Zone) {
		zone = lt.Zone + ", "
	}
	day := l.T(fmt.Sprintf("day.%d", lt.Weekday))
	if rightToLeft[strings.ToLower(strings.SplitN(l.Lang(), "-", 2)[0])] {
		return fmt.Sprintf("%s, %s (%sUTC%s), %s", lt.Date, lt.Time, zone, lt.Offset, day)
	}
	return fmt.Sprintf("%s, %s, %s (%sUTC%s)", day, lt.Date, lt.Time, zone, lt.Offset)
}

// rightToLeft are the languages written right to left (by base code).
var rightToLeft = map[string]bool{"ar": true, "fa": true, "he": true, "ur": true}

// goesOut is a draft's goes_out line, or why it has none (ChatLines.Later).
func (m *Manager) goesOut(p *pending) (line, why string) {
	switch {
	case p.act.Field("file_sha256") != "":
		return "", LaterFile
	case p.suggestAt == 0:
		return "", LaterNoTime
	case !p.suggestClear:
		return "", LaterClockChange
	}
	return m.goesOutLine(p.suggestAt, m.wayAt(sendFields(p.act), p.suggestAt, "")), ""
}

// goesOutLine is the goes_out line for the moment at and the way the message
// takes then (native.go): the moment in words, then who sends it and what
// that means for this computer, so Claude's question names the way too.
func (m *Manager) goesOutLine(at int64, way string) string {
	l := m.lang()
	key := "chatlater.way.clock"
	if way == WayWhatsApp {
		key = "chatlater.way.whatsapp"
	}
	if !NativeScheduling { // switched off: the line as before the switch existed
		return laterLine(l, time.Unix(at, 0), m.zone())
	}
	return laterLine(l, time.Unix(at, 0), m.zone()) + " - " + l.T(key)
}

// laterLines is a waiting draft's lines when schedule_whatsapp_message may
// schedule it (nil: it cannot).
func laterLines(p *pending) *ChatLines {
	if !p.later || p.suggestAt == 0 || p.chat == nil || p.chat.Why != WhyLater || p.chat.GoesOut == "" || p.chat.File != "" ||
		p.edited || p.editedBy != "" || p.act.Field("file_sha256") != "" {
		return nil
	}
	return p.chat
}

// InChatScheduleIn is schedule_whatsapp_message's input as halyard-mcp
// forwards it: what the person read in Claude's question, nothing else.
type InChatScheduleIn struct {
	To      string `json:"to"`
	Message string `json:"message"`
	GoesOut string `json:"goes_out"`
}

// InChatScheduleOut is the answer: what was scheduled for when, or why
// nothing was, and for a difference the draft's right values.
type InChatScheduleOut struct {
	Outcome *Outcome   `json:"outcome,omitempty"`
	Error   string     `json:"error,omitempty"`
	Why     string     `json:"why,omitempty"`
	Right   *ChatLines `json:"right,omitempty"`
	Message *string    `json:"message,omitempty"` // with Right: the draft's text
	Draft   string     `json:"draft,omitempty"`
	// scheduled: the lines the question showed and the moment (Unix seconds)
	To      string `json:"to,omitempty"`
	GoesOut string `json:"goes_out,omitempty"`
	At      int64  `json:"at,omitempty"`
}

// InChatSchedule stores the waiting draft that Claude's question showed as
// a message sent later, at the moment the question showed. See the top of
// this file for every check. Two or more waiting drafts equal in everything:
// the newest is scheduled and the others end as replaced by it, so the
// message goes out once.
func (m *Manager) InChatSchedule(ctx context.Context, in InChatScheduleIn) InChatScheduleOut {
	fail := func(err error) InChatScheduleOut { return InChatScheduleOut{Error: m.chatLaterErr(err)} }
	if err := m.inChatGate(ctx); err != nil {
		return fail(err)
	}
	if m.held() {
		return fail(ErrUpdating)
	}
	if err := m.sendingOff(); err != nil {
		return fail(err)
	}
	m.ic.op.Lock()
	defer m.ic.op.Unlock()
	if n, err := m.inChatCount(ctx); err != nil || n >= tools.InChatMaxPerHour {
		return fail(ErrInChatLimit)
	}
	if n, err := m.countScheduled(ctx, m.o.DB); err != nil || n >= MaxScheduled {
		if err != nil {
			return fail(err)
		}
		return fail(ErrScheduleFull)
	}
	stored, err := m.storedLater(ctx)
	if err != nil {
		return fail(err)
	}
	tok, err := newToken()
	if err != nil {
		return fail(err)
	}
	account := ""
	if m.o.Account != nil {
		account = m.o.Account()
	}
	m.mu.Lock()
	ex := m.sweepLocked()
	waiting := m.waitingLocked(account)
	var same []*pending
	for _, p := range waiting {
		if l := laterLines(p); l != nil && l.To == in.To && p.act.Field("text") == in.Message && l.GoesOut == in.GoesOut {
			same = append(same, p)
		}
	}
	if len(same) == 0 {
		out := m.chatLaterMiss(waiting)
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return out
	}
	p := same[0]
	if !sameChat(same) {
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return InChatScheduleOut{Error: m.chatLaterErr(ErrChatLaterWindow), Why: WhyName, Draft: p.act.ID}
	}
	at, now := p.suggestAt, m.now()
	if at <= now.Unix() || at > now.Add(ScheduleMaxAhead).Unix() { // the question may have waited: a moment it showed counts while it is to come
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return InChatScheduleOut{Error: m.chatLaterErr(ErrChatLaterTime), Draft: p.act.ID}
	}
	// the way is part of the line the question showed: a moment that came
	// too close for WhatsApp's own scheduling meanwhile gives a new line,
	// which the AI asks the person again with (native.go)
	// the question showed WhatsApp's way and the Allow may come minutes
	// later: it counts while WhatsApp can still take it at the press (at
	// least nativeMinPress ahead); after that nothing is stored and the
	// person is asked again with the clock's line, never moved unasked
	shown := WayClock
	if p.chat.GoesOut == m.goesOutLine(at, WayWhatsApp) {
		shown = WayWhatsApp
	}
	way := m.pressWay(sendFields(p.act), at, shown)
	if shown == WayClock {
		way = m.wayAt(sendFields(p.act), at, "")
	}
	if want := m.goesOutLine(at, way); want != p.chat.GoesOut {
		p.chat.GoesOut = want
		right, text := *p.chat, p.act.Field("text")
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return InChatScheduleOut{Error: m.chatLaterErr(ErrChatLaterWay), Right: &right, Message: &text, Draft: p.act.ID}
	}
	if stored[laterKey(p.act.Field("recipient"), p.act.Field("text"), at)] {
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return InChatScheduleOut{Error: m.chatLaterErr(ErrChatLaterAlready), Draft: p.act.ID}
	}
	a, err := m.newLater(sendFields(p.act), at, way)
	if err != nil {
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return fail(err)
	}
	lp := laterOf(p, a)
	lines := *p.chat
	lp.chat, lp.sendAt, lp.made = &lines, at, now
	lp.tokens = []viewToken{{value: tok, place: PlaceChatLater}}
	gone := m.addPreparedLocked(lp)
	// the same message waiting more than once: only the newest is scheduled
	var twins []*pending
	for _, o := range same[1:] {
		delete(m.pending, o.act.ID)
		m.endLocked(o.act.ID, ErrReplaced)
		twins = append(twins, o)
	}
	m.mu.Unlock()
	m.auditExpired(ctx, ex)
	for _, o := range twins {
		if !sharesFile(o.file, p.file) {
			clear(o.file)
		}
		of := actionFields(o.act)
		of["replaced_by"], of["by"], of["same_as"] = p.act.ID, PlaceChatLater, true
		_ = m.audit(ctx, AuditReplaced, of)
	}
	if err := m.auditPrepared(ctx, lp, gone, PlaceChatLater, ""); err != nil {
		return fail(err)
	}
	// Approve checks the press as any press on Send later (hash, this value
	// at this place, the moment, the draft still waiting, the chat still on
	// the list), the switch and the client again, and stores it
	out, err := m.Approve(ctx, Press{ID: lp.act.ID, Hash: lp.hash, Token: tok, Place: PlaceChatLater, At: at})
	if err != nil {
		m.dropPrepared(lp)
		r := fail(err)
		r.Draft = p.act.ID
		return r
	}
	if out.State != "scheduled" {
		return InChatScheduleOut{Outcome: out, Error: m.handOverErr(out), Draft: p.act.ID}
	}
	return InChatScheduleOut{Outcome: out, Draft: p.act.ID, To: lines.To, GoesOut: lines.GoesOut, At: at}
}

// chatLaterMiss is the answer when no waiting draft has the three lines
// (m.mu held): the right values of the newest draft the person wants later,
// or why it waits in the window, or that the newest draft has no time.
func (m *Manager) chatLaterMiss(waiting []*pending) InChatScheduleOut {
	for _, p := range waiting {
		if !p.later {
			continue
		}
		if l := laterLines(p); l != nil {
			right, text := *l, p.act.Field("text")
			return InChatScheduleOut{Error: m.chatLaterErr(ErrChatLaterDiffers), Right: &right, Message: &text, Draft: p.act.ID}
		}
		// edited, made before the switch, or no goes_out line (p.chat is set
		// whenever whyWindow says "later")
		why := whyWindow(p)
		if why == WhyLater {
			why = p.chat.Later
		}
		return InChatScheduleOut{Error: m.chatLaterErr(ErrChatLaterWindow), Why: why, Draft: p.act.ID}
	}
	if len(waiting) > 0 {
		p := waiting[0]
		if p.edited || p.editedBy != "" {
			return InChatScheduleOut{Error: m.chatLaterErr(ErrChatLaterWindow), Why: WhyEdited, Draft: p.act.ID}
		}
		return InChatScheduleOut{Error: m.chatLaterErr(ErrChatLaterNotLater), Draft: p.act.ID}
	}
	return InChatScheduleOut{Error: m.chatLaterErr(ErrChatLaterNone)}
}

// laterKey names a stored message by recipient, text and moment.
func laterKey(recipient, text string, at int64) string {
	return fmt.Sprintf("%s\x00%d\x00%s", recipient, at, text)
}

// storedLater is every message stored as scheduled (or being sent at its
// moment), by laterKey: schedule_whatsapp_message does not store the same
// one twice.
func (m *Manager) storedLater(ctx context.Context) (map[string]bool, error) {
	rows, err := loadRows(ctx, m.o.DB, []string{SchedScheduled, SchedSending, SchedHanding, SchedWithWhatsApp})
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range rows {
		p, err := rowPending(r)
		if err != nil {
			continue
		}
		out[laterKey(r.recipient, p.act.Field("text"), r.sendAt)] = true
	}
	return out, nil
}

// dropPrepared takes a send-later action whose press was refused out of the
// pending set: nobody else holds a value for it.
func (m *Manager) dropPrepared(lp *pending) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending[lp.act.ID] == lp {
		delete(m.pending, lp.act.ID)
		m.endLocked(lp.act.ID, ErrDropped)
		clear(lp.file)
	}
}

// localTimes adds to each scheduled record its moment as the computer's
// time zone shows it now (the window writes it out as every other moment).
func (m *Manager) localTimes(recs []InChatRecord) {
	loc := m.zone()
	for i := range recs {
		if recs[i].SendAt > 0 {
			lt := Local(time.Unix(recs[i].SendAt, 0), loc)
			recs[i].Local = &lt
		}
	}
}

// chatLaterKinds are the audit kinds that say what became of a message
// scheduled after Claude's question, besides the send outcomes.
var chatLaterKinds = []string{AuditScheduleSet, AuditScheduleChanged, AuditScheduleCancelled, AuditScheduleMissed,
	AuditScheduleStopped, AuditScheduleRestored, AuditScheduleSendNow, AuditFailed, AuditScheduleHanded, AuditScheduleHandOverFailed,
	AuditScheduleTakenBack, AuditScheduleNoWord}

// chatLaterState is a scheduled record's state after an audit row of kind
// with fields f (cur: the state so far): scheduling, scheduled, failed,
// cancelled, changed, missed, stopped, restored (Send now pressed, not
// settled yet), sent, not_sent, unknown. How Send now ended
// (schedule.send_now) says "sent" only when the draft made for it was sent;
// otherwise it is the state the stored schedule went back to.
func chatLaterState(kind, cur string, f map[string]any) string {
	switch kind {
	case AuditScheduleSet:
		if f["way"] == WayWhatsApp {
			return SchedHanding
		}
		return SchedScheduled
	case AuditScheduleHanded:
		return SchedWithWhatsApp
	case AuditScheduleHandOverFailed:
		if f["outcome"] == nativeOutcomeUnknown {
			return SchedUnknown
		}
		return SchedNotSent
	case AuditScheduleTakenBack:
		if f["why"] == "chat_removed" {
			return SchedStopped
		}
		return SchedMissed
	case AuditScheduleNoWord:
		return SchedUnknown
	case AuditFailed:
		if cur == "scheduling" {
			return "failed"
		}
	case AuditScheduleCancelled:
		return SchedCancelled
	case AuditScheduleMissed:
		return SchedMissed
	case AuditScheduleStopped:
		return SchedStopped
	case AuditScheduleRestored:
		return SchedRestored
	case AuditScheduleSendNow:
		if f["outcome"] == AuditSent {
			return auditState[AuditSent]
		}
		if st, _ := f["state"].(string); st != "" {
			return st
		}
	case AuditSent, AuditNotSent, AuditUnknown:
		return auditState[kind]
	}
	return cur
}
