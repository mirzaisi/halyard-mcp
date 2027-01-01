package approval

// Send later (docs/DESIGN.md "Send later"). The person presses "Send later"
// on a waiting draft and picks a moment; Halyard sends exactly that message
// once at that moment, if the computer is on and awake (not asleep), signed in and online then, with
// Halyard running (the daemon starts at the person's sign-in and never wakes
// the computer).
//
// The press is the present press, with the moment inside the hash:
// SchedulePrepare makes a send-later action (the draft's exact fields and
// send_at, expiring ScheduleMaxLate after send_at) and opens it for the view
// that asked, with its own one-time value; Approve checks the press on it as
// a press on Send (hash, value, place, what a card showed, and the moment the
// view showed) and, instead of sending, stores it (executeSchedule): one
// transaction writes the row, its audit rows and the end of the draft. No AI
// tool reaches any of this: the chat's two send tools press only waiting
// drafts of kind KindSend that carry the in-chat lines, and a scheduled
// message is no waiting draft.
//
// The clock (ClockTick, every ScheduleTick) sends a stored message when its
// moment came: it checks the ground again (the same account linked, sending
// on, the chat still on the list if it was, tagged people still in the
// group, the stored fields and file still those whose hash the press
// recorded), then claims it on disk (state "sending" and approval.accepted in
// one transaction, only from state "scheduled") and only then sends. A crash
// after the claim leaves "sending", which RecoverSchedules turns into
// "unknown": never sent again by itself. Two daemons, a clock set back or a
// restart at the minute cannot claim it twice, since the claim is one
// conditional update in the store. More than ScheduleMaxLate after its moment
// (the computer was off, asleep, signed out or offline, or Halyard was not
// running or could not send) it is never sent by itself but "missed",
// offered again in the window.

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"halyard/internal/archive"
	"halyard/internal/draft"
)

// Limits of Send later (docs/DESIGN.md "Send later").
const (
	ScheduleMinAhead      = 2 * time.Minute     // the earliest moment a picker or the AI offers
	ScheduleMaxAhead      = 14 * 24 * time.Hour // the latest moment
	ScheduleMaxLate       = 5 * time.Minute     // later than this after its moment: missed, never sent by itself
	MaxScheduled          = 20                  // scheduled at once (missed ones do not count)
	ScheduleTick          = 5 * time.Second     // how often the clock looks
	maxPrepared           = 16                  // send-later actions waiting for their press at once
	SchedulePressLifetime = 10 * time.Minute    // from the prepare to the press
)

// PlaceClock is the place the audit table records for a send the clock made.
const PlaceClock = "schedule"

// States of a stored schedule (the scheduled table).
const (
	SchedScheduled = "scheduled" // waits for its moment
	SchedSending   = "sending"   // claimed by the clock; the send is under way or its outcome is not known
	SchedSent      = "sent"
	SchedNotSent   = "not_sent"  // WhatsApp refused it at the moment; offered again
	SchedUnknown   = "unknown"   // the send started and its outcome is not known; never sent again by itself
	SchedMissed    = "missed"    // late, unlinked or another account; offered again
	SchedStopped   = "stopped"   // its ground was gone at the moment; offered again
	SchedCancelled = "cancelled" // the person cancelled or deleted it
	SchedChanged   = "changed"   // the person gave it a new time: a new row replaces it
	// the person made it a draft again (Send now): while that draft waits or
	// is being sent the row keeps its message; once the draft went out its
	// content is cleared, and when it did not, the row goes back to the state
	// it had (settleRestored)
	SchedRestored = "restored"
)

// openStates are the states a view lists; needsStates those that wait for
// the person (the number in the window's bar).
var (
	openStates  = []string{SchedScheduled, SchedSending, SchedHanding, SchedWithWhatsApp, SchedMissed, SchedStopped, SchedNotSent, SchedUnknown}
	needsStates = []string{SchedMissed, SchedStopped, SchedNotSent, SchedUnknown}
	// a press can still end or move these
	// (one WhatsApp holds only after WhatsApp gave it back: native.go)
	movable = []string{SchedScheduled, SchedWithWhatsApp, SchedMissed, SchedStopped, SchedNotSent, SchedUnknown}
)

// Why a stored schedule was not sent by itself (scheduled.reason).
const (
	SchedLate        = "late"         // more than ScheduleMaxLate after its moment
	SchedUnlinked    = "unlinked"     // the device was unlinked
	SchedAccount     = "account"      // another account is linked
	SchedChatRemoved = "chat_removed" // the chat left the readable list
	SchedMemberLeft  = "member_left"  // a tagged person left the group
	SchedAltered     = "altered"      // the stored message is not the one approved
	SchedWhatsApp    = "whatsapp"     // WhatsApp did not take it (not_sent)
	SchedOffline     = "offline"      // the connection to WhatsApp was lost right before the send: WhatsApp never got it (not_sent)
	SchedCrash       = "crash"        // Halyard stopped during the send (unknown)
	SchedNoAnswer    = "no_answer"    // WhatsApp did not answer in time (unknown)
)

// Audit kinds of Send later. Never the text.
const (
	AuditScheduleSet       = "schedule.set"
	AuditScheduleChanged   = "schedule.changed"
	AuditScheduleCancelled = "schedule.cancelled"
	AuditScheduleMissed    = "schedule.missed"
	AuditScheduleStopped   = "schedule.stopped"
	AuditScheduleRestored  = "schedule.restored"
	// AuditScheduleSendNow: how a Send now ended for the stored schedule
	// (settleRestored): sent, back where it was, or not known
	AuditScheduleSendNow = "schedule.send_now"
)

var (
	ErrScheduleTime     = errors.New("not scheduled: pick a time from 2 minutes to 14 days from now")
	ErrScheduleTooClose = errors.New("not scheduled: the time picked has passed; pick a new time")
	ErrScheduleFull     = fmt.Errorf("not scheduled: %d messages are already scheduled; cancel one first", MaxScheduled)
	ErrScheduleShown    = errors.New("not scheduled: the time pressed is not the time shown; pick the time again")
	ErrScheduleGone     = errors.New("this scheduled message no longer waits: it was sent, cancelled or changed")
	ErrScheduleSending  = errors.New("it is being sent right now and can no longer be stopped; it may already have arrived")
	ErrScheduleSent     = errors.New("it was already sent")
	ErrScheduleProof    = errors.New("not done: this view did not schedule this message; do it in Halyard's window")
	ErrScheduleAccount  = errors.New("not done: this message was scheduled for another WhatsApp account")
	// ErrScheduled: a press on a draft the person scheduled meanwhile.
	ErrScheduled = errors.New("not sent now: this draft was scheduled with Send later; it is under Scheduled in Halyard's window")
	// ErrScheduleMadeAgain: Send later on a draft that Send now made again
	// from a stored schedule. Not now puts the message back under
	// Scheduled, where New time moves it.
	ErrScheduleMadeAgain = errors.New("not scheduled: this draft came back from Scheduled with Send now; to send it later, press Not now: the message goes back to Scheduled, where you give it a new time")
)

// LocalTime is a moment as the computer's time zone shows it now: what a view
// shows beside every scheduled time. The moment itself is absolute.
type LocalTime struct {
	Weekday int    `json:"weekday"` // 0 Sunday ... 6 Saturday
	Date    string `json:"date"`    // 2027-03-28
	Time    string `json:"time"`    // 03:30
	Offset  string `json:"offset"`  // +02:00
	Zone    string `json:"zone,omitempty"`
}

// Local shows t in loc.
func Local(t time.Time, loc *time.Location) LocalTime {
	l := t.In(loc)
	z, _ := l.Zone()
	return LocalTime{Weekday: int(l.Weekday()), Date: l.Format("2006-01-02"), Time: l.Format("15:04"), Offset: l.Format("-07:00"), Zone: z}
}

// Resolved is a day and time the person picked, as moments: one, or two
// when the time happens twice (the clock is set back for summer time's end),
// or one moved forward when it does not exist that day (the clock jumps
// ahead). A view shows which before the press.
type Resolved struct {
	Choices []ResolvedAt `json:"choices"`
	Gap     bool         `json:"gap,omitempty"`   // the time does not exist that day; Choices[0] is the moment it becomes
	Twice   bool         `json:"twice,omitempty"` // the time happens twice; the view picks one
}

// ResolvedAt is one moment of a Resolved.
type ResolvedAt struct {
	At    int64     `json:"at"`
	Local LocalTime `json:"local"`
	// Way: asked for a draft or a stored schedule, the way the message would
	// take at this moment (native.go): "whatsapp" or "clock"
	Way string `json:"way,omitempty"`
}

// ErrBadLocal: the day or time is not one.
var ErrBadLocal = errors.New("not a day and time: use YYYY-MM-DD and HH:MM")

// ResolveLocal turns a day and a time on the computer's clock in loc into
// moments, saying when that time does not exist or exists twice that day.
func ResolveLocal(date, clock string, loc *time.Location) (Resolved, error) {
	d, err := time.Parse("2006-01-02 15:04", date+" "+clock)
	if err != nil || loc == nil {
		return Resolved{}, ErrBadLocal
	}
	wall := d // as if UTC: its clock reading is the one picked
	offsets := map[int]bool{}
	for _, probe := range []time.Duration{-24 * time.Hour, 0, 24 * time.Hour} {
		_, off := wall.Add(probe).In(loc).Zone()
		offsets[off] = true
	}
	var out Resolved
	for off := range offsets {
		u := wall.Add(-time.Duration(off) * time.Second)
		l := u.In(loc)
		if l.Year() == d.Year() && l.Month() == d.Month() && l.Day() == d.Day() && l.Hour() == d.Hour() && l.Minute() == d.Minute() {
			out.Choices = append(out.Choices, ResolvedAt{At: u.Unix(), Local: Local(u, loc)})
		}
	}
	slices.SortFunc(out.Choices, func(a, b ResolvedAt) int { return int(a.At - b.At) })
	switch {
	case len(out.Choices) > 1:
		out.Twice = true
	case len(out.Choices) == 0:
		// the clock jumps over this time: the offset before the jump moves
		// it forward by the jump
		_, before := wall.Add(-24 * time.Hour).In(loc).Zone()
		u := wall.Add(-time.Duration(before) * time.Second)
		out.Gap = true
		out.Choices = []ResolvedAt{{At: u.Unix(), Local: Local(u, loc)}}
	}
	return out, nil
}

// SuggestedAt reads the AI's suggested moment for a draft the person wants
// later (DraftIn.SuggestedTime): "YYYY-MM-DD HH:MM" (or with "T") on the
// computer's clock in loc, the first moment of a time that happens twice and
// the moved one of a time the clock jumps over (the picker shows which, as
// for a time the person picks), or RFC 3339 with its offset. 0 when it is not
// one, or not from ScheduleMinAhead to ScheduleMaxAhead after now: a bad or
// past suggestion fills nothing and is never an error for the draft.
func SuggestedAt(s string, now time.Time, loc *time.Location) int64 {
	at, _ := suggestedAt(s, now, loc)
	return at
}

// suggestedAt is SuggestedAt, and whether the moment is the one the day and
// time name without doubt: false for a time the clock jumps over that day or
// one that happens twice (a clock change), which a view shows before the
// person's press but Claude's question cannot (chatlater.go). RFC 3339 runs
// through the same rule on its day and time, and an offset that is not the
// computer's at that moment (a "Z" meant as local time) is not usable.
func suggestedAt(s string, now time.Time, loc *time.Location) (int64, bool) {
	s = strings.TrimSpace(s)
	if len(s) > 40 || loc == nil {
		return 0, false
	}
	var at int64
	clear := true
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		_, given := t.Zone()
		if _, here := t.In(loc).Zone(); given != here {
			return 0, false
		}
		r, err := ResolveLocal(t.Format("2006-01-02"), t.Format("15:04"), loc)
		if err != nil {
			return 0, false
		}
		at, clear = t.Unix(), !r.Gap && !r.Twice
	} else {
		date, clock, ok := strings.Cut(strings.Replace(s, "T", " ", 1), " ")
		if !ok {
			return 0, false
		}
		r, err := ResolveLocal(date, strings.TrimSpace(clock), loc)
		if err != nil || len(r.Choices) == 0 {
			return 0, false
		}
		at, clear = r.Choices[0].At, !r.Gap && !r.Twice
	}
	if at < now.Add(ScheduleMinAhead).Unix() || at > now.Add(ScheduleMaxAhead).Unix() {
		return 0, false
	}
	return at, clear
}

// savedView is what a stored schedule keeps besides the hashed fields: what
// views show and what the send needs after it (read marks). Not hashed.
type savedView struct {
	Rcpt        Recipient         `json:"rcpt"`
	FilePath    string            `json:"file_path,omitempty"`
	Client      string            `json:"client,omitempty"`
	OnList      bool              `json:"on_list,omitempty"`
	Own         bool              `json:"own,omitempty"`
	ToMe        bool              `json:"to_me,omitempty"`
	Unread      []archive.ReadRef `json:"unread,omitempty"`
	UnreadTotal int               `json:"unread_total,omitempty"`
	Mentions    []MentionView     `json:"mentions,omitempty"`
	Members     int               `json:"members,omitempty"`
	PlainAt     []string          `json:"plain_at,omitempty"`
	Audio       draft.AudioInfo   `json:"audio,omitempty"`
	Edited      bool              `json:"edited,omitempty"`
	EditedBy    string            `json:"edited_by,omitempty"`
	// while Send now is under way (state restored): the draft made again
	// and the state the row goes back to when that draft is not sent
	Restored string `json:"restored,omitempty"`
	Was      string `json:"was,omitempty"`
}

// savedOf reads what a row keeps besides the hashed fields.
func savedOf(r *schedRow) (savedView, error) {
	var sv savedView
	if r.saved.Valid && r.saved.String != "" {
		if err := json.Unmarshal([]byte(r.saved.String), &sv); err != nil {
			return sv, err
		}
	}
	return sv, nil
}

func saveOf(p *pending) savedView {
	return savedView{Rcpt: p.rcpt, FilePath: p.filePath, Client: p.client, OnList: p.onList, Own: p.own, ToMe: p.toMe,
		Unread: p.unread, UnreadTotal: p.unreadTotal, Mentions: p.mentions, Members: p.members, PlainAt: p.plainAt,
		Audio: p.audio, Edited: p.edited, EditedBy: p.editedBy}
}

// schedRow is one row of the scheduled table.
type schedRow struct {
	id, draft, replaces, sender, recipient string
	sendAt                                 int64
	state, reason, hash, nonce             string
	expires                                int64
	fields, saved                          sql.NullString
	file                                   []byte
	place, proof                           string
	created, updated                       int64
}

const schedCols = `id, draft, replaces, sender, recipient, send_at, state, reason, hash, nonce, expires, fields, file, saved, place, proof, created, updated`

// schedLightCols are schedCols without the file (NULL in its place): what
// the clock, the lists and the state read every few seconds, so a stored file
// (up to 16 MiB) is read out of the store only when it is sent or restored.
const schedLightCols = `id, draft, replaces, sender, recipient, send_at, state, reason, hash, nonce, expires, fields, NULL, saved, place, proof, created, updated`

type rowScanner interface{ Scan(dest ...any) error }

func scanRow(s rowScanner) (*schedRow, error) {
	r := &schedRow{}
	err := s.Scan(&r.id, &r.draft, &r.replaces, &r.sender, &r.recipient, &r.sendAt, &r.state, &r.reason, &r.hash, &r.nonce, &r.expires,
		&r.fields, &r.file, &r.saved, &r.place, &r.proof, &r.created, &r.updated)
	if err != nil {
		return nil, err
	}
	return r, nil
}

type rowQuery interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func loadRow(ctx context.Context, q rowQuery, id string) (*schedRow, error) {
	r, err := scanRow(q.QueryRowContext(ctx, `SELECT `+schedCols+` FROM scheduled WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrScheduleGone
	}
	return r, err
}

// loadRows loads the rows in states without their files (schedLightCols).
func loadRows(ctx context.Context, q rowQuery, states []string) ([]*schedRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+schedLightCols+` FROM scheduled WHERE state IN (`+archive.Placeholders(len(states))+`) ORDER BY send_at, id`,
		archive.StrArgs(states)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*schedRow
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// rowPending rebuilds the send-later action and what views show from a row.
func rowPending(r *schedRow) (*pending, error) {
	if !r.fields.Valid {
		return nil, ErrScheduleGone
	}
	a := &Action{Kind: KindSendLater, ID: r.id, Expires: time.Unix(r.expires, 0)}
	if err := json.Unmarshal([]byte(r.fields.String), &a.Fields); err != nil {
		return nil, err
	}
	n, err := hex.DecodeString(r.nonce)
	if err != nil || len(n) != len(a.Nonce) {
		return nil, ErrBadAction
	}
	copy(a.Nonce[:], n)
	sv, err := savedOf(r)
	if err != nil {
		return nil, err
	}
	p := &pending{act: a, hash: r.hash, file: r.file, filePath: sv.FilePath, rcpt: sv.Rcpt, client: sv.Client, onList: sv.OnList,
		own: sv.Own, toMe: sv.ToMe, unread: sv.Unread, unreadTotal: sv.UnreadTotal, mentions: sv.Mentions, members: sv.Members,
		plainAt: sv.PlainAt, audio: sv.Audio, edited: sv.Edited, editedBy: sv.EditedBy, revision: 1, summary: "send a message later",
		sendAt: r.sendAt, made: time.Unix(r.created, 0)}
	return p, nil
}

// sendFields are the eleven send fields of a draft, the tag fields filled in
// for a draft without tags.
func sendFields(a *Action) []string {
	out := slices.Clone(a.Fields[:sendLegacyFields])
	if len(a.Fields) > sendLegacyFields {
		return append(out, a.Fields[sendLegacyFields:sendLegacyFields+2]...)
	}
	return append(out, "", "0")
}

// draftFields are the send fields of a draft made again from a send-later
// action: without tags, the nine fields drafts without tags have.
func draftFields(a *Action) []string {
	f := slices.Clone(a.Fields[:sendLegacyFields+2])
	if f[sendLegacyFields] == "" && f[sendLegacyFields+1] == "0" {
		return f[:sendLegacyFields]
	}
	return f
}

// newLater makes a send-later action with fields (the eleven send fields)
// for the moment at: it can be pressed for SchedulePressLifetime, and once
// stored it is valid until ScheduleMaxLate after at.
func (m *Manager) newLater(fields []string, at int64, way string) (*Action, error) {
	values := append(slices.Clone(fields), strconv.FormatInt(at, 10))
	if way == WayWhatsApp {
		values = append(values, WayWhatsApp)
	}
	a, err := m.newAction(KindSendLater, values...)
	if err != nil {
		return nil, err
	}
	a.Expires = time.Unix(at, 0).Add(ScheduleMaxLate)
	if _, err := a.Encode(); err != nil {
		return nil, err
	}
	return a, nil
}

func laterAt(a *Action) int64 {
	n, _ := strconv.ParseInt(a.Field("send_at"), 10, 64)
	return n
}

// expiredLater is the expiry of a send-later action waiting for its press:
// SchedulePressLifetime on the real clock. The press itself checks the moment:
// one that was shown and is still to come is honoured however close it is now
// (owner's trial, 31 Dec 2026), and a passed one is answered as that.
func (m *Manager) expiredLater(a *Action) bool {
	return !a.born.IsZero() && m.o.Real().Sub(a.born) > SchedulePressLifetime
}

// ---------- the prepare ----------

// ScheduleIn asks for a send-later action to press: for a waiting draft
// (ID, with the hash the view showed and the value it got from action.open),
// or for a stored schedule the person gives a new time (Schedule, with its
// hash; on a card also the value of the press that stored it).
type ScheduleIn struct {
	ID       string `json:"id,omitempty"`
	Schedule string `json:"schedule,omitempty"`
	Hash     string `json:"hash"`
	Token    string `json:"token,omitempty"`
	Place    string `json:"place"`
	At       int64  `json:"at"`
	// Way "clock" asks for Halyard's clock (offered after WhatsApp refused
	// the message); "whatsapp" is the way the view showed, which counts
	// while WhatsApp can still take it (pressWay); otherwise Halyard chooses
	// the way (native.go)
	Way string `json:"way,omitempty"`
}

// SchedulePrepare makes the send-later action a view presses with
// action.approve (Press.At the moment it showed), opened for that view: its
// answer carries the hash, the view's own one-time value and the moment as
// the computer's time zone shows it. Nothing is stored or sent here.
func (m *Manager) SchedulePrepare(ctx context.Context, in ScheduleIn) (*View, error) {
	if !validPlace(in.Place) {
		return nil, fmt.Errorf("invalid place %q", in.Place)
	}
	if m.held() {
		return nil, ErrUpdating
	}
	if err := m.sendingOff(); err != nil {
		return nil, err
	}
	now := m.now()
	if in.At <= now.Unix() {
		return nil, ErrScheduleTooClose
	}
	if in.At > now.Add(ScheduleMaxAhead).Unix() {
		return nil, ErrScheduleTime
	}
	if in.Schedule == "" {
		if n, err := m.countScheduled(ctx, m.o.DB); err != nil || n >= MaxScheduled {
			if err != nil {
				return nil, err
			}
			return nil, ErrScheduleFull
		}
	}
	tok, err := newToken()
	if err != nil {
		return nil, err
	}
	var lp *pending
	if in.Schedule != "" {
		if lp, err = m.prepareFromRow(ctx, in); err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	ex := m.sweepLocked()
	if lp == nil {
		p := m.pending[in.ID]
		if p == nil {
			why := m.ended[in.ID]
			m.mu.Unlock()
			m.auditExpired(ctx, ex)
			if why == nil {
				why = ErrNoAction
			}
			return nil, why
		}
		if p.fromCard || p.act.Kind != KindSend {
			m.mu.Unlock()
			m.auditExpired(ctx, ex)
			return nil, ErrWrongPlace
		}
		if p.restored {
			// Send now made it again from a stored schedule, which keeps its
			// row until this draft ends (settleRestored): a second schedule
			// would hold that row for ever (review 099, N1)
			m.mu.Unlock()
			m.auditExpired(ctx, ex)
			return nil, ErrScheduleMadeAgain
		}
		if err := m.checkViewLocked(ctx, p, in.Hash, in.Token, in.Place); err != nil {
			dropped := m.badLocked(p, err)
			m.mu.Unlock()
			m.auditExpired(ctx, ex)
			f := actionFields(p.act)
			f["reason"], f["place"] = err.Error(), in.Place
			if c := m.clientOf(ctx); c != "" {
				f["client"] = c
			}
			_ = m.audit(ctx, AuditRefused, f)
			m.auditDropped(ctx, p, dropped)
			return nil, err
		}
		fields := sendFields(p.act)
		a, err := m.newLater(fields, in.At, m.pressWay(fields, in.At, in.Way))
		if err != nil {
			m.mu.Unlock()
			m.auditExpired(ctx, ex)
			return nil, err
		}
		lp = laterOf(p, a)
	}
	lp.sendAt, lp.made = in.At, now
	lp.tokens = []viewToken{{value: tok, place: in.Place}}
	gone := m.addPreparedLocked(lp)
	v := m.view(lp)
	m.mu.Unlock()
	m.auditExpired(ctx, ex)
	if err := m.auditPrepared(ctx, lp, gone, in.Place, in.Schedule); err != nil {
		return nil, err
	}
	m.addReadable(ctx, &v)
	v.Token = tok
	return &v, nil
}

// laterOf is the send-later action a for waiting draft p, with what views
// show of p; its press takes p (takeDraftLocked).
func laterOf(p *pending, a *Action) *pending {
	return &pending{act: a, file: slices.Clone(p.file), filePath: p.filePath, rcpt: p.rcpt, client: p.client, onList: p.onList,
		own: p.own, toMe: p.toMe, unread: p.unread, unreadTotal: p.unreadTotal, mentions: p.mentions, members: p.members,
		plainAt: p.plainAt, audio: p.audio, edited: p.edited, editedBy: p.editedBy, revision: p.revision,
		summary: "send a message later", from: p}
}

// addPreparedLocked keeps lp as a send-later action waiting for its press
// (m.mu held), with its hash. At most maxPrepared wait; the oldest go first
// and are returned, for auditPrepared.
func (m *Manager) addPreparedLocked(lp *pending) []*pending {
	lp.hash, _ = lp.act.HashHex()
	var gone, prepared []*pending
	for _, q := range m.pending {
		if q.act.Kind == KindSendLater {
			prepared = append(prepared, q)
		}
	}
	if len(prepared) >= maxPrepared {
		slices.SortFunc(prepared, func(a, b *pending) int { return a.act.born.Compare(b.act.born) })
		for _, q := range prepared[:len(prepared)-maxPrepared+1] {
			delete(m.pending, q.act.ID)
			m.endLocked(q.act.ID, ErrDropped)
			gone = append(gone, q)
		}
	}
	m.pending[lp.act.ID] = lp
	return gone
}

// auditPrepared records the send-later actions addPreparedLocked let go and
// lp itself (by: where it was asked for; replaces: the stored schedule it
// gives a new time). When lp cannot be recorded it is taken away again.
func (m *Manager) auditPrepared(ctx context.Context, lp *pending, gone []*pending, by, replaces string) error {
	for _, q := range gone {
		clear(q.file)
		f := actionFields(q.act)
		f["reason"] = "too many send-later actions waiting for a press"
		_ = m.audit(ctx, AuditDropped, f)
	}
	f := actionFields(lp.act)
	f["by"] = by
	if lp.from != nil {
		f["draft"] = lp.from.act.ID
	}
	if replaces != "" {
		f["replaces"] = replaces
	}
	if err := m.audit(ctx, AuditCreated, f); err != nil {
		m.mu.Lock()
		delete(m.pending, lp.act.ID)
		m.mu.Unlock()
		return fmt.Errorf("not scheduled: it could not be recorded: %w", err)
	}
	return nil
}

// prepareFromRow is the send-later action for a stored schedule moved to a
// new time ("Change time", or "new time" for a missed one).
func (m *Manager) prepareFromRow(ctx context.Context, in ScheduleIn) (*pending, error) {
	r, err := loadRow(ctx, m.o.DB, in.Schedule)
	if err != nil {
		return nil, err
	}
	if err := m.rowProof(ctx, r, in.Hash, in.Token, in.Place); err != nil {
		return nil, err
	}
	if err := rowMovable(r); err != nil {
		return nil, err
	}
	if r.sender != m.o.Account() {
		return nil, ErrScheduleAccount
	}
	if m.unprovenTwice(ctx, r) {
		// a new time could make a second copy while taking it back is not
		// proven (native.go, takeBackProven)
		return nil, ErrSendNowHeld
	}
	if err := m.roomFor(ctx, m.o.DB, r); err != nil {
		return nil, err
	}
	old, err := rowPending(r)
	if err != nil {
		return nil, err
	}
	fields := old.act.Fields[:sendLegacyFields+2]
	a, err := m.newLater(fields, in.At, m.pressWay(fields, in.At, in.Way))
	if err != nil {
		return nil, err
	}
	p := *old
	p.act, p.hash, p.file, p.sched, p.tokens = a, "", slices.Clone(old.file), r.id, nil
	return &p, nil
}

// rowProof checks that a view may act on a stored schedule: the window
// names its hash (it showed it); a card also proves with the one-time value
// of the press that stored it, and only while the card is on.
func (m *Manager) rowProof(ctx context.Context, r *schedRow, hash, token, place string) error {
	return rowProofOn(r, hash, token, place, place != PlaceCard || m.cardOn(ctx))
}

// rowProofOn is rowProof with the card switch already read (cardOn). It
// reads nothing from the store, so it may run inside a transaction: the
// store has one writer connection, and a read through it while a
// transaction holds it waits for ever.
func rowProofOn(r *schedRow, hash, token, place string, cardOn bool) error {
	switch {
	case !validPlace(place):
		return fmt.Errorf("invalid place %q", place)
	case subtle.ConstantTimeCompare([]byte(hash), []byte(r.hash)) != 1:
		return ErrStale
	case place == PlaceCard && !cardOn:
		return ErrCardOff
	case place == PlaceCard && (token == "" || r.proof == "" || subtle.ConstantTimeCompare([]byte(proofOf(token)), []byte(r.proof)) != 1):
		return ErrScheduleProof
	}
	return nil
}

// proofOf is what the store keeps of a card's one-time value: its SHA-256,
// never the value.
func proofOf(token string) string {
	s := sha256.Sum256([]byte("halyard schedule proof\x00" + token))
	return hex.EncodeToString(s[:])
}

func rowMovable(r *schedRow) error {
	switch {
	case slices.Contains(movable, r.state):
		return nil
	case r.state == SchedSending:
		return ErrScheduleSending
	case r.state == SchedHanding:
		return ErrHandingOver
	case r.state == SchedSent:
		return ErrScheduleSent
	}
	return ErrScheduleGone
}

// countScheduled is the number of stored schedules that hold one of the
// MaxScheduled places: those scheduled or being sent, and those under Send
// now (state restored, message still kept) that were scheduled before it, as
// a draft that is not sent puts them back to scheduled without a check
// (settleRow). A message that comes back so is never refused and never lost.
func (m *Manager) countScheduled(ctx context.Context, q rowQuery) (int, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduled WHERE state IN (?, ?, ?, ?)`, SchedScheduled, SchedSending, SchedHanding,
		SchedWithWhatsApp).Scan(&n); err != nil {
		return 0, err
	}
	rows, err := q.QueryContext(ctx, `SELECT saved FROM scheduled WHERE state = ? AND fields IS NOT NULL`, SchedRestored)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var s sql.NullString
		if err := rows.Scan(&s); err != nil {
			return 0, err
		}
		var sv savedView
		// a row whose saved view cannot be read never settles (settleRow), so
		// it can never come back as scheduled
		if s.Valid && json.Unmarshal([]byte(s.String), &sv) == nil && sv.Restored != "" && sv.Was == SchedScheduled {
			n++
		}
	}
	return n, rows.Err()
}

// roomFor checks MaxScheduled for a stored schedule given a new time: one
// still scheduled only moves (it is counted already); a missed, stopped, not
// sent or unknown one becomes scheduled again and so counts as a new one.
func (m *Manager) roomFor(ctx context.Context, q rowQuery, r *schedRow) error {
	if r.state == SchedScheduled || r.state == SchedWithWhatsApp {
		return nil
	}
	n, err := m.countScheduled(ctx, q)
	if err != nil {
		return err
	}
	if n >= MaxScheduled {
		return ErrScheduleFull
	}
	return nil
}

// ---------- the press (from Approve) ----------

// takeDraftLocked takes the draft a send-later action was prepared from out
// of the pending set, so it can no longer be sent now as well (m.mu held).
func (m *Manager) takeDraftLocked(p *pending) error {
	if p.from == nil {
		return nil
	}
	id := p.from.act.ID
	if m.pending[id] != p.from {
		if why := m.ended[id]; why != nil {
			return why
		}
		return ErrNoAction
	}
	delete(m.pending, id)
	m.endLocked(id, ErrScheduled)
	return nil
}

// giveBack puts the draft back when the press could not be stored.
func (m *Manager) giveBack(p *pending) {
	if p.from == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	id := p.from.act.ID
	if m.pending[id] == nil && !m.expired(p.from.act) {
		m.pending[id] = p.from
		delete(m.ended, id)
	}
}

// executeSchedule stores a pressed send-later action: the row, its audit
// rows and the end of the draft (or of the schedule it moves) in one
// transaction. Nothing is sent.
func (m *Manager) executeSchedule(ctx context.Context, p *pending, ok *Approved, place, token, client string) *Outcome {
	out := &Outcome{Action: p.act.ID, Kind: KindSendLater, At: p.sendAt}
	// takenBack: WhatsApp accepted the request to give back the message this
	// press gives a new time; a failure after that says where it is now
	// (review of job 108, m5)
	takenBack := false
	fail := func(err error) *Outcome {
		if takenBack {
			m.o.Logf("scheduled message %s: the new time was not stored after WhatsApp accepted to give it back: %v", p.sched, err)
			err = ErrChangeTakenBack
		}
		m.giveBack(p)
		f := actionFields(p.act)
		f["reason"] = err.Error()
		_ = m.audit(ctx, AuditFailed, f)
		out.State, out.Detail = "failed", err.Error()
		return out
	}
	if _, err := ok.take(KindSendLater); err != nil {
		return fail(err)
	}
	// WhatsApp's own scheduling (native.go): the moment must still be far
	// enough ahead for WhatsApp, and the row is stored as "handing" before
	// the hand-over, with the ids WhatsApp will know it by
	native := laterWay(p.act) == WayWhatsApp
	out.Way = laterWay(p.act)
	var waID, rkid string
	state := SchedScheduled
	if native {
		if p.sendAt < m.now().Add(nativeMinPress).Unix() {
			return fail(ErrNativeTooClose)
		}
		var err error
		if waID, err = newWAID(); err != nil {
			return fail(err)
		}
		if rkid, err = newRKID(); err != nil {
			return fail(err)
		}
		state = SchedHanding
	}
	if p.sched != "" {
		// the row may have moved since the prepare (prepareFromRow checks it
		// too): never a second copy while taking back is not proven
		if r, err := loadRow(ctx, m.o.DB, p.sched); err == nil && m.unprovenTwice(ctx, r) {
			return fail(ErrSendNowHeld)
		}
		// a new time for a message WhatsApp holds: WhatsApp gives it back
		// first (the row then waits as missed, "taken_back", until the
		// transaction below ends it as changed)
		if err := m.takeBack(ctx, p.sched, "change", SchedMissed, SchedTakenBack, sendTimeout); err != nil {
			return fail(err)
		}
		if r, err := loadRow(ctx, m.o.DB, p.sched); err == nil && r.state == SchedMissed && r.reason == SchedTakenBack {
			takenBack = true
		}
	}
	fields, err := json.Marshal(p.act.Fields)
	if err != nil {
		return fail(err)
	}
	saved, err := json.Marshal(saveOf(p))
	if err != nil {
		return fail(err)
	}
	proof := ""
	if place == PlaceCard {
		proof = proofOf(token)
	}
	draftID := ""
	if p.from != nil {
		draftID = p.from.act.ID
	}
	now := m.now().Unix()
	err = func() error {
		tx, err := m.o.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if p.sched == "" {
			n, err := m.countScheduled(ctx, tx)
			if err != nil {
				return err
			}
			if n >= MaxScheduled {
				return ErrScheduleFull
			}
		} else {
			r, err := loadRow(ctx, tx, p.sched)
			if err != nil {
				return err
			}
			if err := rowMovable(r); err != nil {
				return err
			}
			if err := m.roomFor(ctx, tx, r); err != nil {
				return err
			}
			draftID = r.draft
			if _, err := tx.ExecContext(ctx, `UPDATE scheduled SET state = ?, fields = NULL, file = NULL, saved = NULL, updated = ? WHERE id = ?`,
				SchedChanged, now, r.id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO scheduled (`+schedCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			p.act.ID, draftID, p.sched, p.act.Field("sender"), p.act.Field("recipient"), p.sendAt, state, "", p.hash,
			hex.EncodeToString(p.act.Nonce[:]), p.act.Expires.Unix(), string(fields), p.file, string(saved), place, proof, now, now); err != nil {
			return err
		}
		if native {
			if _, err := tx.ExecContext(ctx, `INSERT INTO wa_scheduled (id, wa_id, rkid, created) VALUES (?, ?, ?, ?)`, p.act.ID, waID, rkid, now); err != nil {
				return err
			}
		}
		f := actionFields(p.act)
		f["place"], f["draft"] = place, draftID
		if client != "" {
			f["client"] = client
		}
		kind := AuditScheduleSet
		if p.sched != "" {
			kind, f["replaces"] = AuditScheduleChanged, p.sched
		}
		if native {
			f["way"] = WayWhatsApp
		}
		if err := m.auditTo(ctx, tx, kind, f); err != nil {
			return err
		}
		// the press is carried out: every Recover, also an older Halyard's,
		// reads it as ended
		if err := m.auditTo(ctx, tx, AuditDone, actionFields(p.act)); err != nil {
			return err
		}
		if p.from != nil {
			df := actionFields(p.from.act)
			df["replaced_by"], df["by"], df["scheduled"], df["send_at"] = p.act.ID, place, p.act.ID, p.sendAt
			if err := m.auditTo(ctx, tx, AuditReplaced, df); err != nil {
				return err
			}
		}
		return tx.Commit()
	}()
	if err != nil {
		return fail(err)
	}
	m.remember(p.from)
	if p.from != nil {
		clear(p.from.file)
	}
	if native {
		return m.handOver(ctx, p, out, waID, rkid)
	}
	out.State = "scheduled"
	return out
}

// ---------- the clock ----------

// RunClock looks for scheduled messages whose moment came, at once and then
// every ScheduleTick, until ctx ends.
func (m *Manager) RunClock(ctx context.Context) {
	t := time.NewTicker(ScheduleTick)
	defer t.Stop()
	for {
		m.ClockTick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ClockTick does what the clock does once: every scheduled message stops
// when the device was unlinked or another account is linked; one whose
// moment came is sent (sendDue), one more than ScheduleMaxLate late goes to
// missed.
func (m *Manager) ClockTick(ctx context.Context) {
	m.clockMu.Lock()
	defer m.clockMu.Unlock()
	m.settleRestored(ctx)
	rows, err := loadRows(ctx, m.o.DB, []string{SchedScheduled})
	if err != nil {
		m.o.Logf("scheduled messages: %v", err)
		return
	}
	account, err := m.accountRead()
	if err != nil {
		m.o.Logf("scheduled messages: the linked account could not be read: %v", err)
		return // the next tick looks again; a read error is no unlink
	}
	unl := account == "" || m.o.Link != nil && slices.Contains(unlinked, m.o.Link())
	for _, r := range rows {
		now := m.now()
		switch {
		case unl:
			m.endRow(ctx, r, SchedMissed, SchedUnlinked)
		case r.sender != account:
			m.endRow(ctx, r, SchedMissed, SchedAccount)
		case now.Unix() < r.sendAt:
		case now.Sub(time.Unix(r.sendAt, 0)) > ScheduleMaxLate:
			m.endRow(ctx, r, SchedMissed, SchedLate)
		default:
			m.sendDue(ctx, r)
		}
	}
	// the messages WhatsApp holds: never sent here (native.go)
	m.watchNative(ctx, account, unl)
}

// accountRead is the linked account, telling a stored account that could
// not be read from none.
func (m *Manager) accountRead() (string, error) {
	if m.o.AccountRead != nil {
		return m.o.AccountRead()
	}
	return m.o.Account(), nil
}

// endRow moves a scheduled row to missed or stopped, with its audit row,
// only while it is still scheduled.
func (m *Manager) endRow(ctx context.Context, r *schedRow, state, reason string) {
	ctx = context.WithoutCancel(ctx)
	kind := AuditScheduleMissed
	if state == SchedStopped {
		kind = AuditScheduleStopped
	}
	err := func() error {
		tx, err := m.o.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		res, err := tx.ExecContext(ctx, `UPDATE scheduled SET state = ?, reason = ?, updated = ? WHERE id = ? AND state = ?`,
			state, reason, m.now().Unix(), r.id, SchedScheduled)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return nil
		}
		if err := m.auditTo(ctx, tx, kind, map[string]any{"action": r.id, "kind": string(KindSendLater), "hash": r.hash,
			"recipient": r.recipient, "send_at": r.sendAt, "reason": reason}); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if err != nil {
		m.o.Logf("scheduled message %s: %v", r.id, err)
	}
}

// approvedHash is the hash the press on this schedule recorded in the audit
// table (append-only): its one schedule.set or schedule.changed row. Every
// press makes a new id, so there is exactly one; "" when there is none or
// more than one, so a row appended later (by someone with the store key)
// cannot stand in for the press. err: the audit table could not be read
// now (the clock looks again at its next tick). It reads through the
// readers, so the scan never holds the writer.
func (m *Manager) approvedHash(ctx context.Context, id string) (string, error) {
	rows, err := m.o.DB.Read.QueryContext(ctx, `SELECT COALESCE(detail, '') FROM audit WHERE kind IN (?, ?) ORDER BY id`, AuditScheduleSet, AuditScheduleChanged)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	h, n := "", 0
	for rows.Next() {
		var d string
		var f map[string]any
		if rows.Scan(&d) != nil || json.Unmarshal([]byte(d), &f) != nil {
			continue
		}
		if f["action"] == id {
			if n++; n == 1 {
				h, _ = f["hash"].(string)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if n != 1 {
		return "", nil
	}
	return h, nil
}

// sendDue sends one scheduled message whose moment came, after checking its
// ground again. What can come back (not connected yet, a list that cannot be
// read) is tried again at the next tick until the message is late; what
// cannot (the chat off the list, a tagged person gone, a changed message)
// stops it.
func (m *Manager) sendDue(ctx context.Context, r *schedRow) {
	ctx = context.WithoutCancel(ctx)
	// the clock's list has no files: read this row again, with its file
	r, err := loadRow(ctx, m.o.DB, r.id)
	if err != nil {
		if !errors.Is(err, ErrScheduleGone) {
			m.o.Logf("scheduled message: %v", err)
		}
		return
	}
	if r.state != SchedScheduled {
		return // cancelled, moved or claimed meanwhile
	}
	p, err := rowPending(r)
	if err != nil {
		m.endRow(ctx, r, SchedStopped, SchedAltered)
		return
	}
	approved, err := m.approvedHash(ctx, r.id)
	if err != nil {
		m.o.Logf("scheduled message %s: %v", r.id, err)
		return // not read now: the next tick looks again, as for a list that cannot be read
	}
	// one of WhatsApp's way is never sent by the clock, whatever its state
	// says (native.go): only WhatsApp sends it
	if h, err := p.act.HashHex(); err != nil || h != r.hash || h != approved || checkFile(p.act, p.file) != nil || laterWay(p.act) != WayClock ||
		p.act.Field("sender") != r.sender || p.act.Field("recipient") != r.recipient || laterAt(p.act) != r.sendAt {
		m.endRow(ctx, r, SchedStopped, SchedAltered)
		return
	}
	if m.sendingOff() != nil || m.o.Sender() == nil {
		return // not connected (yet): the next tick looks again
	}
	if p.onList && m.o.OnList != nil {
		on, err := m.o.OnList(ctx, r.recipient)
		if err != nil {
			return
		}
		if !on {
			m.endRow(ctx, r, SchedStopped, SchedChatRemoved)
			return
		}
	}
	if ids := splitMentions(p.act.Field("mentions")); len(ids) > 0 {
		switch err := m.stillMembers(ctx, r.recipient, ids); {
		case errors.Is(err, ErrMemberLeft):
			m.endRow(ctx, r, SchedStopped, SchedMemberLeft)
			return
		case err != nil:
			return
		}
	}
	// an update is about to close Halyard: not now (the next start sends it
	// if it is not late by then)
	if !m.enter() {
		return
	}
	defer m.leave()
	if !m.claim(ctx, r, p) {
		return
	}
	ok, err := dueApproved(p.act, p.file)
	var out *Outcome
	if err != nil {
		f := actionFields(p.act)
		f["reason"] = err.Error()
		_ = m.audit(ctx, AuditNotSent, f)
		out = &Outcome{State: "not_sent", Detail: err.Error()}
	} else {
		out = m.executeSend(ctx, p, ok)
	}
	clear(p.file)
	m.finishRow(ctx, r.id, out)
}

// claim writes, before the send, that this message is being sent: the row
// moves from scheduled to sending and approval.accepted is recorded, in one
// transaction. Only one caller ever claims a row, and only while it is at
// most ScheduleMaxLate after its moment: the checks before it (a group's
// members from WhatsApp among them) take time, so the limit is checked
// again in the update itself (review 099, N4); a row past it stays
// scheduled, and the next tick makes it missed (late).
func (m *Manager) claim(ctx context.Context, r *schedRow, p *pending) bool {
	err := func() error {
		tx, err := m.o.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		now := m.now().Unix()
		res, err := tx.ExecContext(ctx, `UPDATE scheduled SET state = ?, updated = ? WHERE id = ? AND state = ? AND send_at <= ? AND ? - send_at <= ?`,
			SchedSending, now, r.id, SchedScheduled, now, now, int64(ScheduleMaxLate/time.Second))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errNotClaimed
		}
		f := actionFields(p.act)
		f["place"] = PlaceClock
		if r.place != "" {
			f["by"] = r.place // where the person pressed Send later
		}
		if err := m.auditTo(ctx, tx, AuditAccepted, f); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if err != nil && !errors.Is(err, errNotClaimed) {
		m.o.Logf("scheduled message %s: %v", r.id, err)
	}
	return err == nil
}

var errNotClaimed = errors.New("claimed elsewhere")

// finishRow writes the outcome of a send into its row; a sent message's
// content is cleared. A connection lost between the clock's check and the
// send says so (SchedOffline), not that WhatsApp refused it; it is not tried
// again by itself (review 099, N3).
func (m *Manager) finishRow(ctx context.Context, id string, out *Outcome) {
	state, reason := out.State, ""
	switch state {
	case "sent":
		state = SchedSent
	case "not_sent":
		state, reason = SchedNotSent, SchedWhatsApp
		if out.Detail == notConnected {
			reason = SchedOffline
		}
	default:
		state, reason = SchedUnknown, SchedNoAnswer // RecoverSchedules makes it crash
	}
	q := `UPDATE scheduled SET state = ?, reason = ?, updated = ? WHERE id = ? AND state = ?`
	if state == SchedSent {
		q = `UPDATE scheduled SET state = ?, reason = ?, updated = ?, fields = NULL, file = NULL, saved = NULL WHERE id = ? AND state = ?`
	}
	if _, err := m.o.DB.ExecContext(context.WithoutCancel(ctx), q, state, reason, m.now().Unix(), id, SchedSending); err != nil {
		m.o.Logf("scheduled message %s: %v", id, err)
	}
}

// RecoverSchedules closes, after a restart, the rows a send was under way
// for: the audit table's outcome counts (Recover wrote "unknown" where none
// was written), so a message that may have left is never sent again.
func (m *Manager) RecoverSchedules(ctx context.Context) error {
	rows, err := loadRows(ctx, m.o.DB, []string{SchedSending})
	if err != nil {
		return err
	}
	for _, r := range rows {
		st, detail := "unknown", ""
		switch kind, why := m.lastOutcome(ctx, r.id); kind {
		case AuditSent:
			st = "sent"
		case AuditNotSent:
			// its reason too: a connection lost before the send stays offline
			st, detail = "not_sent", why
		}
		m.finishRow(ctx, r.id, &Outcome{State: st, Detail: detail})
		if st == "unknown" {
			_, _ = m.o.DB.ExecContext(ctx, `UPDATE scheduled SET reason = ? WHERE id = ?`, SchedCrash, r.id)
		}
	}
	// a hand-over to WhatsApp the restart cut short: WhatsApp may hold it or
	// not; it is never handed over again and never moved to the clock
	handing, err := loadRows(ctx, m.o.DB, []string{SchedHanding})
	if err != nil {
		return err
	}
	for _, r := range handing {
		m.moveNative(ctx, r.id, SchedHanding, SchedUnknown, SchedCrash, AuditScheduleHandOverFailed, map[string]any{"action": r.id,
			"kind": string(KindSendLater), "hash": r.hash, "send_at": r.sendAt, "outcome": nativeOutcomeUnknown,
			"reason": recoverUnknown})
	}
	// a Send now the restart cut short: Recover has closed its draft (dropped,
	// or unknown when the press was under way), so the row is settled now
	m.settleRestored(ctx)
	return nil
}

// lastOutcome is the last send outcome the audit table has for id, with
// its reason.
func (m *Manager) lastOutcome(ctx context.Context, id string) (kind, why string) {
	rows, err := m.o.DB.QueryContext(ctx, `SELECT kind, COALESCE(detail, '') FROM audit WHERE kind IN (?, ?, ?) ORDER BY id`, AuditSent, AuditNotSent, AuditUnknown)
	if err != nil {
		return "", ""
	}
	defer rows.Close()
	for rows.Next() {
		var k, d string
		var f map[string]any
		if rows.Scan(&k, &d) != nil || json.Unmarshal([]byte(d), &f) != nil {
			continue
		}
		if f["action"] == id {
			kind = k
			why, _ = f["reason"].(string)
		}
	}
	return kind, why
}

// ---------- the person's acts on a stored schedule ----------

// ScheduleActIn names a stored schedule for a cancel, a send now or its
// state: in the window the id is enough to cancel; Send now also names the
// hash the window showed; a card proves both with the hash and the value of
// the press that stored it.
type ScheduleActIn struct {
	ID    string `json:"id"`
	Hash  string `json:"hash,omitempty"`
	Token string `json:"token,omitempty"`
	Place string `json:"place"`
}

// ScheduleAnswer is the answer to a cancel: "cancelled", or why not
// ("sending": it is being sent now and may have arrived; "sent"; "gone").
type ScheduleAnswer struct {
	Outcome string `json:"outcome"`
	Detail  string `json:"detail,omitempty"`
}

// ScheduleCancel ends a stored schedule at once (Cancel, or Delete for a
// missed one). One that is being sent says so, honestly: it may have
// arrived.
func (m *Manager) ScheduleCancel(ctx context.Context, in ScheduleActIn) (*ScheduleAnswer, error) {
	if !validPlace(in.Place) {
		return nil, fmt.Errorf("invalid place %q", in.Place)
	}
	ctx = context.WithoutCancel(ctx)
	client := m.clientOf(ctx)
	// the card switch is read before the transaction: inside it, the store's
	// one writer connection is taken, and a first read of the switch would
	// wait for it for ever (and with it every write of the daemon)
	cardOn := in.Place != PlaceCard || m.cardOn(ctx)
	// a message WhatsApp holds: WhatsApp gives it back first, and only its
	// confirmation lets the cancel go on (native.go)
	if r, err := loadRow(ctx, m.o.DB, in.ID); err == nil && (r.state == SchedWithWhatsApp || r.state == SchedHanding || r.state == SchedUnknown) {
		if in.Place == PlaceCard {
			if err := rowProofOn(r, in.Hash, in.Token, in.Place, cardOn); err != nil {
				return nil, err
			}
		}
		switch err := m.takeBack(ctx, r.id, "cancel", SchedMissed, SchedTakenBack, sendTimeout); {
		case err == nil, errors.Is(err, ErrScheduleGone):
		case errors.Is(err, ErrHandingOver):
			return &ScheduleAnswer{Outcome: SchedHanding, Detail: err.Error()}, nil
		case errors.Is(err, ErrTakeBackUnknown):
			return &ScheduleAnswer{Outcome: "not_known", Detail: err.Error()}, nil
		case errors.Is(err, ErrTakeBackOffline), errors.Is(err, ErrTakeBackRefused), errors.Is(err, ErrTakeBackAccount):
			return &ScheduleAnswer{Outcome: "kept", Detail: err.Error()}, nil
		default:
			return nil, err
		}
	}
	var ans *ScheduleAnswer
	err := func() error {
		tx, err := m.o.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		r, err := loadRow(ctx, tx, in.ID)
		if err != nil {
			return err
		}
		if in.Place == PlaceCard {
			if err := rowProofOn(r, in.Hash, in.Token, in.Place, cardOn); err != nil {
				return err
			}
		}
		if err := rowMovable(r); err != nil {
			switch {
			case errors.Is(err, ErrScheduleSending):
				ans = &ScheduleAnswer{Outcome: SchedSending, Detail: err.Error()}
			case errors.Is(err, ErrScheduleSent):
				ans = &ScheduleAnswer{Outcome: SchedSent, Detail: err.Error()}
			default:
				ans = &ScheduleAnswer{Outcome: "gone", Detail: err.Error()}
			}
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE scheduled SET state = ?, fields = NULL, file = NULL, saved = NULL, updated = ? WHERE id = ?`,
			SchedCancelled, m.now().Unix(), r.id); err != nil {
			return err
		}
		f := map[string]any{"action": r.id, "kind": string(KindSendLater), "hash": r.hash, "send_at": r.sendAt,
			"place": in.Place, "was": r.state}
		if client != "" {
			f["client"] = client
		}
		if err := m.auditTo(ctx, tx, AuditScheduleCancelled, f); err != nil {
			return err
		}
		ans = &ScheduleAnswer{Outcome: SchedCancelled}
		if shownReason(r.reason) == SchedTakeBackAccepted {
			// WhatsApp accepted the request to give it back: the view says
			// only that (native.go, takeBackProven)
			ans.Detail = SchedTakeBackAccepted
		}
		return tx.Commit()
	}()
	if err != nil {
		return nil, err
	}
	return ans, nil
}

// ScheduleRestore makes a stored schedule a waiting draft again, opened for
// the view that asked (Send now: the view then presses it as any draft,
// with the present checks). In the same step the row leaves the clock's
// reach (state restored), so the message can never go out by the clock as
// well; it keeps the message until the draft went out, and goes back to the
// state it had when the draft was not sent (settleRestored). The draft has no
// lines for a chat question, so neither chat send tool can press it.
func (m *Manager) ScheduleRestore(ctx context.Context, in ScheduleActIn) (*View, error) {
	if !validPlace(in.Place) {
		return nil, fmt.Errorf("invalid place %q", in.Place)
	}
	if m.held() {
		return nil, ErrUpdatingDraft
	}
	if err := m.sendingOff(); err != nil {
		return nil, err
	}
	ctx = context.WithoutCancel(ctx)
	r, err := loadRow(ctx, m.o.DB, in.ID)
	if err != nil {
		return nil, err
	}
	if err := m.rowProof(ctx, r, in.Hash, in.Token, in.Place); err != nil {
		return nil, err
	}
	if err := rowMovable(r); err != nil {
		return nil, err
	}
	if r.sender != m.o.Account() {
		return nil, ErrScheduleAccount
	}
	if m.unprovenTwice(ctx, r) {
		// while taking it back is not proven to keep it back, Send now could
		// make a second copy: refused (native.go, takeBackProven)
		return nil, ErrSendNowHeld
	}
	if r.state == SchedWithWhatsApp || r.state == SchedUnknown {
		// WhatsApp gives it back first; only its confirmation lets Send now go
		// on, and the row then waits as missed ("taken_back") (native.go)
		if err := m.takeBack(ctx, r.id, "send_now", SchedMissed, SchedTakenBack, sendTimeout); err != nil {
			return nil, err
		}
		if r, err = loadRow(ctx, m.o.DB, in.ID); err != nil {
			return nil, err
		}
		if err := rowMovable(r); err != nil {
			return nil, err
		}
	}
	old, err := rowPending(r)
	if err != nil {
		return nil, err
	}
	act, err := m.newAction(KindSend, draftFields(old.act)...)
	if err != nil {
		return nil, err
	}
	tok, err := newToken()
	if err != nil {
		return nil, err
	}
	p := &pending{act: act, file: slices.Clone(old.file), filePath: old.filePath, rcpt: old.rcpt, client: old.client, onList: old.onList,
		own: old.own, toMe: old.toMe, unread: old.unread, unreadTotal: old.unreadTotal, mentions: old.mentions, members: old.members,
		plainAt: old.plainAt, audio: old.audio, edited: old.edited, editedBy: old.editedBy, revision: 1, summary: "send a message",
		restored: true}
	p.ai = p.content()
	if err := m.addPending(ctx, p, "", in.Place, nil); err != nil {
		clear(p.file)
		return nil, err
	}
	err = func() error {
		tx, err := m.o.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		cur, err := loadRow(ctx, tx, r.id)
		if err != nil {
			return err
		}
		if err := rowMovable(cur); err != nil {
			return err
		}
		sv, err := savedOf(cur)
		if err != nil {
			return err
		}
		sv.Restored, sv.Was = act.ID, cur.state
		saved, err := json.Marshal(sv)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE scheduled SET state = ?, saved = ?, updated = ? WHERE id = ?`,
			SchedRestored, string(saved), m.now().Unix(), r.id); err != nil {
			return err
		}
		f := map[string]any{"action": r.id, "kind": string(KindSendLater), "hash": r.hash, "send_at": r.sendAt,
			"place": in.Place, "was": cur.state, "draft": act.ID}
		if c := m.clientOf(ctx); c != "" {
			f["client"] = c
		}
		if err := m.auditTo(ctx, tx, AuditScheduleRestored, f); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if err != nil {
		// the schedule stays as it was: the draft made for it ends unsent
		m.mu.Lock()
		if m.pending[act.ID] == p {
			delete(m.pending, act.ID)
			m.endLocked(act.ID, ErrDropped)
		}
		m.mu.Unlock()
		clear(p.file)
		f := actionFields(act)
		f["reason"] = "the scheduled message could not be made a draft again: " + err.Error()
		_ = m.audit(ctx, AuditDropped, f)
		return nil, err
	}
	return m.openFor(ctx, p, tok, in.Place)
}

// unprovenTwice reports whether sending row r's message again (Send now, a
// new time) could make it arrive twice while taking back is not proven
// (takeBackProven): WhatsApp holds it or may, or WhatsApp accepted to give it
// back (taken back for an act, or because its chat left the list).
func (m *Manager) unprovenTwice(ctx context.Context, r *schedRow) bool {
	if takeBackProven {
		return false
	}
	if m.heldByWhatsApp(ctx, r) {
		return true
	}
	if (r.state == SchedMissed && r.reason == SchedTakenBack) || (r.state == SchedStopped && r.reason == SchedChatRemoved) {
		_, _, err := nativeIDs(ctx, m.o.DB, r.id)
		return err == nil
	}
	return false
}

// heldByWhatsApp reports whether WhatsApp holds row r's message, or may:
// handed over, or handed over without a clear answer and its moment ahead.
func (m *Manager) heldByWhatsApp(ctx context.Context, r *schedRow) bool {
	switch {
	case r.state == SchedWithWhatsApp, r.state == SchedHanding:
		return true
	case r.state == SchedUnknown && r.sendAt > m.now().Unix():
		_, _, err := nativeIDs(ctx, m.o.DB, r.id)
		return err == nil
	}
	return false
}

// openFor hands the view at place that asked the new draft p with its own
// one-time value tok.
func (m *Manager) openFor(ctx context.Context, p *pending, tok, place string) (*View, error) {
	m.mu.Lock()
	if m.pending[p.act.ID] != p {
		why := m.ended[p.act.ID]
		m.mu.Unlock()
		if why == nil {
			why = ErrNoAction
		}
		return nil, why
	}
	p.tokens = addToken(p.tokens, viewToken{value: tok, place: place})
	v := m.view(p)
	m.mu.Unlock()
	m.addReadable(ctx, &v)
	v.Token = tok
	return &v, nil
}

// settleRestored ends Send now for the stored schedules whose draft made
// again (ScheduleRestore) no longer waits: the draft went out (the row's
// content is cleared), its outcome is not known (the row becomes unknown,
// never offered as simply not sent), or it was not sent, declined, expired
// or dropped (the row goes back to the state it had, with its message). A
// draft whose press is still under way, or whose outcome is not written yet,
// leaves its row as it is: after a restart Recover has closed every such
// draft, so RecoverSchedules settles it then. Nothing here sends.
func (m *Manager) settleRestored(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)
	rows, err := loadRows(ctx, m.o.DB, []string{SchedRestored})
	if err != nil {
		m.o.Logf("scheduled messages: %v", err)
		return
	}
	for _, r := range rows {
		sv, err := savedOf(r)
		if !r.fields.Valid || err != nil || sv.Restored == "" || m.draftWaits(sv.Restored) {
			continue
		}
		kind, why, err := m.draftOutcome(ctx, sv.Restored)
		if err != nil {
			m.o.Logf("scheduled message %s: %v", r.id, err)
			continue
		}
		m.settleRow(ctx, r.id, sv.Restored, kind, why)
	}
}

// draftWaits reports whether draft id, or the revision the person changed
// it into, is still pending.
func (m *Manager) draftWaits(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for range maxEnded {
		if m.pending[id] != nil {
			return true
		}
		l, ok := m.edits[id]
		if !ok {
			return false
		}
		id = l.next
	}
	return false
}

// draftKinds are the audit kinds that tell how a draft ended.
var draftKinds = []string{AuditCreated, AuditAccepted, AuditSent, AuditNotSent, AuditUnknown, AuditDeclined, AuditExpired,
	AuditDropped, AuditFailed, AuditReplaced}

// draftOutcome is the last audit kind of draft id (following the revisions
// the person changed it into) and its reason. It reads through the readers,
// never holding the writer.
func (m *Manager) draftOutcome(ctx context.Context, id string) (kind, why string, err error) {
	for range maxEnded {
		rows, err := m.o.DB.Read.QueryContext(ctx, `SELECT kind, COALESCE(detail, '') FROM audit WHERE kind IN (`+
			archive.Placeholders(len(draftKinds))+`) AND instr(detail, ?) > 0 ORDER BY id`,
			append(archive.StrArgs(draftKinds), `"action":"`+id+`"`)...)
		if err != nil {
			return "", "", err
		}
		next := ""
		kind, why = "", ""
		for rows.Next() {
			var k, d string
			var f map[string]any
			if rows.Scan(&k, &d) != nil || json.Unmarshal([]byte(d), &f) != nil || f["action"] != id {
				continue
			}
			kind, next = k, ""
			why, _ = f["reason"].(string)
			if k == AuditReplaced {
				next, _ = f["replaced_by"].(string)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return "", "", err
		}
		if kind != AuditReplaced || next == "" {
			return kind, why, nil
		}
		id = next
	}
	return "", "", nil
}

// settleRow writes how Send now ended into row id, only while the row is
// still restored for draft: what the audit kind of the draft says.
func (m *Manager) settleRow(ctx context.Context, id, draft, kind, why string) {
	err := func() error {
		tx, err := m.o.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		r, err := loadRow(ctx, tx, id)
		if err != nil {
			return err
		}
		sv, err := savedOf(r)
		if err != nil || r.state != SchedRestored || !r.fields.Valid || sv.Restored != draft {
			return err // settled meanwhile
		}
		state, reason := sv.Was, r.reason
		switch kind {
		case AuditSent:
			state, reason = SchedRestored, ""
		case AuditUnknown:
			state, reason = SchedUnknown, SchedNoAnswer
			if why == recoverUnknown {
				reason = SchedCrash
			}
		case AuditNotSent, AuditDeclined, AuditExpired, AuditDropped, AuditFailed:
			// WhatsApp gave back what it held before Send now (native.go)
			if !slices.Contains(movable, state) || state == SchedWithWhatsApp {
				state = SchedMissed
			}
			if state == SchedScheduled && m.now().Unix() >= r.sendAt {
				// its moment passed while the draft waited: the person decides
				// again, never a send seconds after their Not now (review 099, N2)
				state, reason = SchedMissed, SchedLate
			}
			switch {
			case state == SchedScheduled:
				reason = "" // its moment decides again
			case why == ErrChatRemoved.Error():
				reason = SchedChatRemoved
			case why == ErrMemberLeft.Error():
				reason = SchedMemberLeft
			case kind == AuditNotSent && why != notConnected:
				reason = SchedWhatsApp
			}
		default:
			return nil // under way, or not written yet
		}
		now := m.now().Unix()
		if kind == AuditSent {
			_, err = tx.ExecContext(ctx, `UPDATE scheduled SET reason = '', fields = NULL, file = NULL, saved = NULL, updated = ? WHERE id = ?`, now, id)
		} else {
			sv.Restored, sv.Was = "", ""
			var saved []byte
			if saved, err = json.Marshal(sv); err == nil {
				_, err = tx.ExecContext(ctx, `UPDATE scheduled SET state = ?, reason = ?, saved = ?, updated = ? WHERE id = ?`, state, reason, string(saved), now, id)
			}
		}
		if err != nil {
			return err
		}
		if err := m.auditTo(ctx, tx, AuditScheduleSendNow, map[string]any{"action": id, "kind": string(KindSendLater), "hash": r.hash,
			"recipient": r.recipient, "send_at": r.sendAt, "draft": draft, "outcome": kind, "state": state, "reason": reason}); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if err != nil {
		m.o.Logf("scheduled message %s: %v", id, err)
	}
}

// Scheduled is one stored schedule as a view lists it: the message as a
// draft shows it, its moment and its state. No one-time value.
type Scheduled struct {
	View
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	Place   string `json:"place,omitempty"` // where Send later was pressed
	Draft   string `json:"draft,omitempty"`
	Updated int64  `json:"updated"`
}

// ScheduleList is every stored schedule that is still open, soonest first:
// scheduled, being sent, and those that wait for the person (missed,
// stopped, not sent, outcome unknown).
func (m *Manager) ScheduleList(ctx context.Context) ([]Scheduled, error) {
	rows, err := loadRows(ctx, m.o.DB, openStates)
	if err != nil {
		return nil, err
	}
	out := []Scheduled{}
	for _, r := range rows {
		p, err := rowPending(r)
		if err != nil {
			continue
		}
		v := m.view(p)
		m.addReadable(ctx, &v)
		out = append(out, Scheduled{View: v, State: r.state, Reason: shownReason(r.reason), Place: r.place, Draft: r.draft, Updated: r.updated})
	}
	return out, nil
}

// scheduledDrafts is the draft each still-open stored schedule came from
// (wa_draft_status without ids names them with their moment, never with a
// text), oldest first, leaving out those in have.
func (m *Manager) scheduledDrafts(ctx context.Context, have []string) []string {
	rows, err := m.o.DB.Read.QueryContext(ctx, `SELECT draft FROM scheduled WHERE draft != '' AND state IN (`+
		archive.Placeholders(len(openStates))+`) ORDER BY send_at, id`, archive.StrArgs(openStates)...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if rows.Scan(&d) == nil && !slices.Contains(have, d) && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// ScheduleNeeds counts the stored schedules that wait for the person.
func (m *Manager) ScheduleNeeds(ctx context.Context) int {
	var n int
	_ = m.o.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduled WHERE state IN (`+archive.Placeholders(len(needsStates))+`)`,
		archive.StrArgs(needsStates)...).Scan(&n)
	return n
}

// ScheduleState is a stored schedule's state for a view shown again (a
// card): by its id or by the draft it came from, following new times to the
// row that stands for it now. No text.
type ScheduleState struct {
	ID        string    `json:"id"`
	Current   string    `json:"current,omitempty"` // the row that stands for ID now
	State     string    `json:"state"`
	Reason    string    `json:"reason,omitempty"`
	Recipient string    `json:"recipient,omitempty"`
	SendAt    int64     `json:"send_at,omitempty"`
	Local     LocalTime `json:"local"`
	Place     string    `json:"place,omitempty"`
	// Way: "whatsapp" when it was handed to WhatsApp's own scheduling
	// (native.go), otherwise "clock"
	Way string `json:"way,omitempty"`
}

// ScheduleStateOf answers schedule.state.
func (m *Manager) ScheduleStateOf(ctx context.Context, id string) ScheduleState {
	out := ScheduleState{ID: id, State: "unknown id"}
	r, err := scanRow(m.o.DB.Read.QueryRowContext(ctx, `SELECT `+schedLightCols+` FROM scheduled WHERE id = ?`, id))
	if err != nil {
		r, err = scanRow(m.o.DB.Read.QueryRowContext(ctx, `SELECT `+schedLightCols+` FROM scheduled WHERE draft = ? AND replaces = '' ORDER BY created DESC LIMIT 1`, id))
		if err != nil {
			return out
		}
	}
	for range maxEnded {
		if r.state != SchedChanged {
			break
		}
		n, err := scanRow(m.o.DB.Read.QueryRowContext(ctx, `SELECT `+schedLightCols+` FROM scheduled WHERE replaces = ? LIMIT 1`, r.id))
		if err != nil {
			break
		}
		r = n
	}
	if r.id != id {
		out.Current = r.id
	}
	out.State, out.Reason, out.Recipient, out.SendAt, out.Place = r.state, shownReason(r.reason), r.recipient, r.sendAt, r.place
	out.Way = WayClock
	if _, _, err := nativeIDs(ctx, m.o.DB.Read, r.id); err == nil {
		out.Way = WayWhatsApp
	}
	out.Local = Local(time.Unix(r.sendAt, 0), m.zone())
	return out
}

// zone is the computer's time zone now (the daemon follows its changes).
func (m *Manager) zone() *time.Location {
	if m.o.Zone != nil {
		if l := m.o.Zone(); l != nil {
			return l
		}
	}
	return time.Local
}

// ScheduleResolve answers schedule.resolve: a day and a time picked in the
// computer's time zone, as moments.
func (m *Manager) ScheduleResolve(date, clock string) (Resolved, error) {
	return ResolveLocal(date, clock, m.zone())
}
