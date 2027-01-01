package appshell

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"time"
)

// Send later in the window (docs/APP_UI.md "Send later"). The daemon checks
// every press (internal/approval/schedule.go); this side keeps the one-time
// values and never hands them to the page. Times reach the page in
// milliseconds, as every other time does.

const kindSendLater = "halyard.send-later.v1"

// The two ways a message sent later takes (internal/approval/native.go),
// chosen by the daemon and hashed in what is pressed: handed to WhatsApp,
// which sends it by itself (the computer can be off), or Halyard's clock (the
// computer must be on then). The page shows the way before the press and in
// the list, and a press names the way it showed.
const (
	wayWhatsApp = "whatsapp"
	wayClock    = "clock"
)

// wayOf is a way the daemon named, Halyard's clock when it named none.
func wayOf(w string) string {
	if w == wayWhatsApp {
		return wayWhatsApp
	}
	return wayClock
}

// localTime is approval.LocalTime: a moment as the computer's zone shows it.
type localTime struct {
	Weekday int    `json:"weekday"`
	Date    string `json:"date"`
	Time    string `json:"time"`
	Offset  string `json:"offset"`
	Zone    string `json:"zone,omitempty"`
}

// laterView is the part of approval.View a send-later action adds.
type laterView struct {
	view
	SendAt int64      `json:"send_at"`
	Local  *localTime `json:"local"`
	Way    string     `json:"way"`
}

// scheduledRow is approval.Scheduled.
type scheduledRow struct {
	laterView
	State   string `json:"state"`
	Reason  string `json:"reason"`
	Place   string `json:"place"`
	Draft   string `json:"draft"`
	Updated int64  `json:"updated"`
}

// Scheduled is the page's shape of one stored schedule: the message as a
// draft shows it, the moment (ms) and how the computer's zone shows it now,
// and its state: scheduled, sending, being handed to WhatsApp (handing),
// held by WhatsApp (with_whatsapp), or one that waits for the person
// (missed, stopped, not_sent, unknown) with the reason; and its way.
type Scheduled struct {
	ID      string    `json:"id"`
	Hash    string    `json:"hash"`
	At      int64     `json:"at"`
	Local   localTime `json:"local"`
	State   string    `json:"state"`
	Reason  string    `json:"reason"`
	Place   string    `json:"place"`
	Way     string    `json:"way"`
	Needs   bool      `json:"needs"`
	Message Draft     `json:"message"`
}

var schedNeeds = map[string]bool{"missed": true, "stopped": true, "not_sent": true, "unknown": true}

func toScheduled(r scheduledRow) Scheduled {
	d := toDraft(r.view)
	d.State = r.State
	out := Scheduled{ID: r.ID, Hash: r.Hash, At: r.SendAt * 1000, State: r.State, Reason: r.Reason, Place: r.Place,
		Way: wayOf(r.Way), Needs: schedNeeds[r.State], Message: d}
	if r.Local != nil {
		out.Local = *r.Local
	}
	return out
}

func (s *Shell) scheduledList(ctx context.Context) ([]Scheduled, *Error) {
	var rows []scheduledRow
	if e := s.callJSON(ctx, "schedule.list", nil, &rows); e != nil {
		return nil, e
	}
	out := make([]Scheduled, 0, len(rows))
	for _, r := range rows {
		out = append(out, toScheduled(r))
	}
	return out, nil
}

// opScheduled is the page's list of stored schedules: scheduled ones and
// those that wait for the person.
func (s *Shell) opScheduled(ctx context.Context, _ json.RawMessage) (any, *Error) {
	return s.scheduledList(ctx)
}

// scheduledState is the part of the state the watch loop compares, so a
// change in the list reaches the page: how many wait, how many need the
// person (the number in the bar), and a key of what is listed (with the
// reason: one WhatsApp holds changes it without a new state).
func (s *Shell) scheduledState(ctx context.Context) map[string]any {
	list, e := s.scheduledList(ctx)
	if e != nil {
		return map[string]any{"waiting": 0, "needs": 0, "key": ""}
	}
	waiting, needs := 0, 0
	h := sha256.New()
	for _, r := range list {
		if r.Needs {
			needs++
		} else {
			waiting++
		}
		h.Write([]byte(r.ID + "\x00" + r.State + "\x00" + r.Reason + "\x00" + strconv.FormatInt(r.At, 10) + "\x00" + r.Local.Offset + "\x00"))
	}
	return map[string]any{"waiting": waiting, "needs": needs, "key": hex.EncodeToString(h.Sum(nil)[:8])}
}

// resolveIn is the page's question: a day and a time, and for which message
// (the draft this window opened, id, or a stored schedule), so each moment
// also says the way it would take; clock asks what Halyard's clock would do
// ("Use Halyard's clock" after WhatsApp refused a message).
type resolveIn struct {
	Date     string `json:"date"`
	Time     string `json:"time"`
	ID       string `json:"id"`
	Schedule string `json:"schedule"`
	Clock    bool   `json:"clock"`
}

// resolveAsk is the daemon's schedule.resolve.
type resolveAsk struct {
	Date     string `json:"date"`
	Time     string `json:"time"`
	ID       string `json:"id,omitempty"`
	Schedule string `json:"schedule,omitempty"`
	Way      string `json:"way,omitempty"`
}

type resolvedAt struct {
	At    int64     `json:"at"`
	Local localTime `json:"local"`
	// Way: asked for a message, the way it would take at this moment
	Way string `json:"way,omitempty"`
}

type resolved struct {
	Choices []resolvedAt `json:"choices"`
	Gap     bool         `json:"gap"`
	Twice   bool         `json:"twice"`
}

// opScheduleResolve reads a day and a time the person picked in the
// computer's zone: one moment, a moment moved forward for a time that does
// not exist that day, or two for a time that happens twice. The page shows
// which before the press, and for a message the way each moment takes.
func (s *Shell) opScheduleResolve(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var in resolveIn
	if e := decode(raw, &in); e != nil {
		return nil, e
	}
	ask := resolveAsk{Date: in.Date, Time: in.Time, ID: in.ID, Schedule: in.Schedule}
	if ask.Schedule != "" {
		ask.ID = ""
	}
	if in.Clock {
		ask.Way = wayClock
	}
	var r resolved
	if e := s.callJSON(ctx, "schedule.resolve", ask, &r); e != nil {
		return nil, e
	}
	asked := ask.ID != "" || ask.Schedule != ""
	for i := range r.Choices {
		r.Choices[i].At *= 1000
		if asked {
			r.Choices[i].Way = wayOf(r.Choices[i].Way)
		} else {
			r.Choices[i].Way = ""
		}
	}
	if r.Choices == nil {
		r.Choices = []resolvedAt{}
	}
	return r, nil
}

type scheduleSetIn struct {
	ID   string `json:"id"`   // the draft this window opened
	Hash string `json:"hash"` // the hash of the draft the page showed
	At   int64  `json:"at"`   // the moment the page showed, ms
	Way  string `json:"way"`  // the way the page showed: "whatsapp" or "clock"
}

// shownWay is the way a page names in a press; "" when it is not one.
func shownWay(w string) string {
	if w == wayWhatsApp || w == wayClock {
		return w
	}
	return ""
}

// wayChanged answers a press whose prepared action takes another way than
// the page showed: nothing is pressed, and the page shows the new way (the
// action the daemon made waits unpressed until it lapses).
func wayChanged(way string) map[string]any {
	m := result(fail(codeNotPending, "way_changed"))
	m["way"] = way
	return m
}

// sameMessage reports whether a send-later action carries exactly the
// message the window showed.
func sameMessage(a view, b view) bool {
	return a.Sender == b.Sender && a.Recipient == b.Recipient && a.Text == b.Text && a.FileSHA256 == b.FileSHA256 &&
		a.FileName == b.FileName && a.FileMIME == b.FileMIME && a.FileSize == b.FileSize && a.MentionAll == b.MentionAll &&
		mentionsEqual(a.Mentions, b.Mentions)
}

func mentionsEqual(a, b []draftMention) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].JID != b[i].JID {
			return false
		}
	}
	return true
}

// atSeconds is a page moment (ms) in whole seconds; 0 when it is not one.
func atSeconds(ms int64) int64 {
	if ms <= 0 || ms%1000 != 0 {
		return 0
	}
	return ms / 1000
}

// opScheduleSet is the press on "Send later" in the page's dialog, after it
// showed the moment and the way it takes: the daemon makes the send-later
// action for the draft this window opened (its hash and one-time value),
// this side checks that it is that message at that moment and that way, and
// presses it at once. Nothing is sent now.
func (s *Shell) opScheduleSet(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var in scheduleSetIn
	if e := decode(raw, &in); e != nil {
		return nil, e
	}
	at, way := atSeconds(in.At), shownWay(in.Way)
	if at == 0 || way == "" {
		return nil, fail(codeInvalid, "")
	}
	s.mu.Lock()
	o, ok := s.opened[in.ID]
	s.mu.Unlock()
	if !ok {
		return s.whyNotOpened(ctx, in.ID), nil
	}
	if in.Hash == "" || in.Hash != o.view.Hash {
		return result(fail(codeNotPending, "changed")), nil
	}
	var lv laterView
	// the way shown goes along: a moment shown as WhatsApp's counts while
	// WhatsApp can still take it (approval.Manager.pressWay)
	pp := map[string]any{"id": in.ID, "hash": o.view.Hash, "token": o.token, "place": "window", "at": at}
	if way == wayWhatsApp {
		pp["way"] = wayWhatsApp
	}
	if e := s.callJSON(ctx, "schedule.prepare", pp, &lv); e != nil {
		return s.scheduleRefused(ctx, in.ID, o, e), nil
	}
	if lv.Kind != kindSendLater || lv.SendAt != at || lv.Token == "" || !sameMessage(lv.view, o.view) {
		return result(fail(codeInternal, "")), nil
	}
	if wayOf(lv.Way) != way {
		return wayChanged(wayOf(lv.Way)), nil
	}
	return s.pressLater(ctx, lv, in.ID, o)
}

// handOverDetails are the reasons a hand-over to WhatsApp was not clearly
// taken (the stored row's reason); the page has a text for each. Only these
// reach it, never the daemon's own wording.
var handOverDetails = map[string]bool{"wa_refused": true, "wa_full": true, "offline": true, "no_answer": true}

// pressLater presses a send-later action the daemon just made for this
// window. o is the draft it came from (nil for a new time of a stored one).
//
// The answer's outcome: "scheduled" (Halyard's clock holds it, or WhatsApp
// took it); for WhatsApp's way also "not_sent" (WhatsApp did not take it;
// detail wa_refused, wa_full or offline) and "unknown" (not known whether it
// did; detail no_answer): the message is under Scheduled then, waiting for
// the person, and the draft has ended as scheduled. A press that failed
// (the draft is given back, the stored one unchanged) says why.
func (s *Shell) pressLater(ctx context.Context, lv laterView, draftID string, o opened) (any, *Error) {
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var out struct {
		Action string `json:"action"`
		State  string `json:"state"`
		Detail string `json:"detail"`
		At     int64  `json:"at"`
		Way    string `json:"way"`
	}
	p := map[string]any{"id": lv.ID, "hash": lv.Hash, "token": lv.Token, "place": "window", "at": lv.SendAt}
	if e := s.callJSON(pctx, "action.approve", p, &out); e != nil {
		if draftID != "" {
			return s.scheduleRefused(pctx, draftID, o, e), nil
		}
		return result(e), nil
	}
	way := wayOf(out.Way)
	switch {
	case out.State == "scheduled":
	case way == wayWhatsApp && (out.State == "not_sent" || out.State == "unknown"):
		// under Scheduled, waiting for the person: not an error
	case out.State == "failed":
		e := daemonError(out.Detail)
		if draftID != "" {
			return s.scheduleRefused(pctx, draftID, o, e), nil
		}
		return result(e), nil
	default:
		return result(fail(codeInternal, "")), nil
	}
	if draftID != "" {
		s.mu.Lock()
		delete(s.opened, draftID)
		s.mu.Unlock()
		s.remember(toDraft(o.view), "scheduled", false)
		s.emit(Event{"type": "draft.outcome", "id": draftID, "state": "scheduled"})
	}
	s.emit(Event{"type": "state"})
	res := map[string]any{"ok": true, "outcome": out.State, "id": out.Action, "at": out.At * 1000, "way": way}
	if out.State != "scheduled" && handOverDetails[out.Detail] {
		res["detail"] = out.Detail
	}
	return res, nil
}

// scheduleRefused answers a refused Send later on a draft; a draft that
// ended meanwhile shows how, as for Send.
func (s *Shell) scheduleRefused(ctx context.Context, id string, o opened, e *Error) map[string]any {
	if st := endedState(e); st != "" {
		final := true
		if st == "elsewhere" || st == "gone" {
			st, final = s.whyEnded(ctx, id, e)
		}
		if st != "" {
			s.mu.Lock()
			delete(s.opened, id)
			s.mu.Unlock()
			s.remember(toDraft(o.view), st, !final)
			s.emit(Event{"type": "draft.outcome", "id": id, "state": st})
		}
	}
	return result(e)
}

type scheduleChangeIn struct {
	ID   string `json:"id"`   // the stored schedule
	Hash string `json:"hash"` // its hash as the page showed it in the list
	At   int64  `json:"at"`   // the new moment, ms
	Way  string `json:"way"`  // the way the page showed
	// Clock: "Use Halyard's clock", offered after WhatsApp refused the
	// message (reasons wa_refused, wa_full): the daemon takes Halyard's clock
	Clock bool `json:"clock"`
}

// opScheduleChange gives a stored schedule a new time: the daemon makes a
// new send-later action from it (checked against the hash the page showed),
// pressed at once only when it takes the way the page showed; the old one
// ends in the same step as the new one is stored (one WhatsApp holds is
// given back by WhatsApp first: the daemon says when that failed and that it
// still goes out).
func (s *Shell) opScheduleChange(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var in scheduleChangeIn
	if e := decode(raw, &in); e != nil {
		return nil, e
	}
	at, way := atSeconds(in.At), shownWay(in.Way)
	if at == 0 || in.ID == "" || in.Hash == "" || way == "" || in.Clock && way != wayClock {
		return nil, fail(codeInvalid, "")
	}
	p := map[string]any{"schedule": in.ID, "hash": in.Hash, "place": "window", "at": at}
	if in.Clock {
		p["way"] = wayClock
	} else if way == wayWhatsApp {
		p["way"] = wayWhatsApp // shown: counts while WhatsApp can still take it
	}
	var lv laterView
	if e := s.callJSON(ctx, "schedule.prepare", p, &lv); e != nil {
		return result(e), nil
	}
	if lv.Kind != kindSendLater || lv.SendAt != at || lv.Token == "" {
		return result(fail(codeInternal, "")), nil
	}
	if wayOf(lv.Way) != way {
		return wayChanged(wayOf(lv.Way)), nil
	}
	return s.pressLater(ctx, lv, "", opened{})
}

type scheduleIDIn struct {
	ID   string `json:"id"`
	Hash string `json:"hash,omitempty"`
}

// opScheduleCancel is Cancel (or Delete for one that waits for the person):
// at once. One being sent says so: it may already have arrived. One WhatsApp
// holds is cancelled only once WhatsApp gave it back; otherwise the answer
// says that it still goes out (kept_*), that this is not known (not_known),
// or that it is being handed over right now (handing).
func (s *Shell) opScheduleCancel(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var in scheduleIDIn
	if e := decode(raw, &in); e != nil {
		return nil, e
	}
	var a struct {
		Outcome string `json:"outcome"`
		Detail  string `json:"detail"`
	}
	if e := s.callJSON(ctx, "schedule.cancel", map[string]string{"id": in.ID, "place": "window"}, &a); e != nil {
		return result(e), nil
	}
	s.emit(Event{"type": "state"})
	switch a.Outcome {
	case "cancelled":
		if a.Detail == "take_back_accepted" {
			// WhatsApp held it: it was asked to take it back and accepted the
			// request (approval's takeBackProven); the page says only that
			return map[string]any{"ok": true, "outcome": "cancelled", "reason": a.Detail}, nil
		}
		return map[string]any{"ok": true, "outcome": "cancelled"}, nil
	case "sending":
		return result(fail(codeNotPending, "sched_sending")), nil
	case "sent":
		return result(fail(codeNotPending, "sched_sent")), nil
	case "handing":
		return result(fail(codeNotPending, "handing")), nil
	case "not_known":
		return result(fail(codeNotPending, "not_known")), nil
	case "kept":
		// the detail says why: not connected, refused, or another account
		why := daemonError(a.Detail).Reason
		if why != "kept_offline" && why != "kept_refused" && why != "kept_account" {
			why = "kept"
		}
		return result(fail(codeNotPending, why)), nil
	}
	return result(fail(codeNotPending, "sched_gone")), nil
}

// opScheduleSendNow is Send now on a stored schedule the page showed (its
// hash): the daemon ends the schedule and makes the message a waiting draft
// again, opened for this window; this side checks that it is the message
// the page showed and presses Send on it at once, with every check of a
// press on Send.
func (s *Shell) opScheduleSendNow(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var in scheduleIDIn
	if e := decode(raw, &in); e != nil {
		return nil, e
	}
	if in.ID == "" || in.Hash == "" {
		return nil, fail(codeInvalid, "")
	}
	var rows []scheduledRow
	if e := s.callJSON(ctx, "schedule.list", nil, &rows); e != nil {
		return nil, e
	}
	var shown *scheduledRow
	for i := range rows {
		if rows[i].ID == in.ID && rows[i].Hash == in.Hash {
			shown = &rows[i]
		}
	}
	if shown == nil {
		return result(fail(codeNotPending, "sched_gone")), nil
	}
	var v view
	if e := s.callJSON(ctx, "schedule.restore", map[string]string{"id": in.ID, "hash": in.Hash, "place": "window"}, &v); e != nil {
		return result(e), nil
	}
	if v.Kind != kindSend || v.Token == "" || !sameMessage(v, shown.view) {
		return result(fail(codeInternal, "")), nil
	}
	s.mu.Lock()
	if s.opened == nil {
		s.opened = map[string]opened{}
	}
	s.opened[v.ID] = opened{view: v, token: v.Token}
	if s.pending == nil {
		s.pending = map[string]Draft{}
	}
	s.pending[v.ID] = toDraft(v)
	s.mu.Unlock()
	res, e := s.opSend(ctx, mustJSON(sendIn{ID: v.ID, Hash: v.Hash}))
	s.emit(Event{"type": "state"})
	return res, e
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
