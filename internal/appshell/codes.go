package appshell

import "strings"

// Error is what the page gets: a code from docs/APP_UI.md ("Errors") and a
// finer reason the page has a text for. It never carries message text,
// names, paths or the daemon's own wording.
type Error struct {
	Code   string `json:"code"`
	Reason string `json:"reason,omitempty"`
	// unknownMethod: the daemon answered "unknown method", so it has no
	// such method (an older version). Not sent to the page.
	unknownMethod bool
}

func (e *Error) Error() string {
	if e.Reason != "" {
		return e.Code + " (" + e.Reason + ")"
	}
	return e.Code
}

func fail(code, reason string) *Error { return &Error{Code: code, Reason: reason} }

// Codes a press can fail with (app/ui text keys "press.err.*"); Reason
// says why in plain words ("why.*").
const (
	codeCancelled  = "cancelled" // the person closed the page's dialog (page only)
	codeExpired    = "expired"
	codeNotPending = "not_pending"
)

// Other codes from docs/APP_UI.md.
const (
	codeNotFound     = "not_found"
	codeInvalid      = "invalid_params"
	codeTooMany      = "too_many_pending"
	codeDraftsPaused = "drafts_paused"
	codeInternal     = "internal"
	codeNotAvailable = "not_available"
	// The daemon does not answer (not running, or the pipe broke).
	codeStopped = "stopped"
	// The call ran out of time while the daemon is there: busy; whether it
	// did what was asked is not known (the page says to look again).
	codeSlow = "slow"
)

// daemonErrors maps the start of the daemon's error texts
// (internal/approval) to codes. The daemon answers errors as text; a test
// checks every entry against the approval package's own errors.
var daemonErrors = []struct{ prefix, code, reason string }{
	{"not sent: this draft no longer exists", codeNotPending, "gone"},
	{"not sent: this draft expired", codeExpired, ""},
	{"not sent: this draft was declined", codeNotPending, "declined"},
	{"not sent: the AI replaced this draft", codeNotPending, "replaced"},
	{"not sent again: Send was already pressed", codeNotPending, "used"},
	{"not sent: this chat was taken off the readable list", codeNotPending, "chat_removed"},
	{"not sent: a tagged person is no longer in this group", codeNotPending, "member_left"},
	// the draft waits on: the page keeps it on screen and says why
	{"not sent: Halyard could not check that the tagged people", codeNotPending, "members_unknown"},
	{"not sent: this draft was dropped", codeNotPending, "gone"},
	{"not sent: what was pressed is not the current content", codeNotPending, "changed"},
	{"not sent: this view did not open the draft", codeNotPending, "changed"},
	// changed by the person in another view (or this one) since it was shown:
	// the draft waits on as its newer revision
	{"not sent: this draft was changed meanwhile", codeNotPending, "edited"},
	// an update's setup is about to close Halyard: nothing was done, the
	// screen stays and says why
	{"not done: Halyard is updating", codeNotPending, "updating"},
	{"this can only be confirmed in Halyard's window", codeNotAvailable, ""},
	{"sending is off: this device is not linked", codeNotPending, "not_linked"},
	{"there are already", codeTooMany, ""},
	{"not scheduled: 20 messages are already scheduled", codeTooMany, "sched_full"}, // approval.MaxScheduled
	{"new drafts are paused", codeDraftsPaused, ""},
	{"not changed: the readable-chat list or the pause changed", codeNotPending, "changed"},
	{"not changed: the linked WhatsApp account changed", codeNotPending, "account_changed"},
	{"reading is not paused", codeNotPending, "not_paused"},
	{"private reading is already off", codeNotPending, "already"},
	{"codes and card numbers are already shown", codeNotPending, "already"},
	{"sending without asking is already on", codeNotPending, "changed"}, // the page showed it off: it changed meanwhile
	// sending without asking cannot be switched on now: Settings says why
	{"not switched on: ", codeNotPending, "noask_blocked"},
	{"the readable-chat list in the store is damaged", codeNotPending, "policy_damaged"},
	// Send later (internal/approval/schedule.go)
	{"not sent now: this draft was scheduled with Send later", codeNotPending, "scheduled"},
	{"not scheduled: pick a time from 2 minutes to 14 days", codeNotPending, "sched_time"},
	{"not scheduled: the time picked has passed", codeNotPending, "sched_too_close"},
	{"not scheduled: the time pressed is not the time shown", codeNotPending, "changed"},
	{"not scheduled: this draft came back from Scheduled with Send now", codeNotPending, "sched_made_again"},
	{"this scheduled message no longer waits", codeNotPending, "sched_gone"},
	{"it is being sent right now", codeNotPending, "sched_sending"},
	{"it was already sent", codeNotPending, "sched_sent"},
	{"not done: this message was scheduled for another WhatsApp account", codeNotPending, "account_changed"},
	// WhatsApp's own scheduling (internal/approval/native.go): kept_* and
	// not_known say that the message still goes out, or may
	{"not scheduled: the time is now too close for WhatsApp", codeNotPending, "native_too_close"},
	{"not done: it is being handed to WhatsApp right now", codeNotPending, "handing"},
	{"not done: Halyard is not connected to WhatsApp now", codeNotPending, "kept_offline"},
	{"not done: WhatsApp did not give the message back", codeNotPending, "kept_refused"},
	{"not done: WhatsApp did not answer in time", codeNotPending, "not_known"},
	{"not done: this message was handed to WhatsApp by another linked account", codeNotPending, "kept_account"},
	// Send now on a message WhatsApp holds, while taking it back is not
	// proven; a new time not stored after WhatsApp accepted to give it back
	{"not done, so that it cannot arrive twice", codeNotPending, "send_now_held"},
	{"not changed: WhatsApp accepted the request to give the message back", codeNotPending, "change_taken_back"},
	{"not sent: WhatsApp sent this message at its time after all", codeNotPending, "sched_sent"},
	{"not a day and time", codeInvalid, ""},
	{"invalid arguments", codeInvalid, ""},
	{"unknown method", codeNotAvailable, ""},
}

func daemonError(text string) *Error {
	for _, e := range daemonErrors {
		if strings.HasPrefix(text, e.prefix) {
			f := fail(e.code, e.reason)
			f.unknownMethod = text == "unknown method"
			return f
		}
	}
	return fail(codeInternal, "")
}

// endedState is the page's draft state for a press or an open the daemon
// refused because the draft ended; "" when the error says nothing about
// that.
func endedState(e *Error) string {
	switch {
	case e == nil:
		return ""
	case e.Code == codeExpired:
		return "expired"
	case e.Code != codeNotPending:
		return ""
	}
	switch e.Reason {
	case "declined", "replaced", "chat_removed", "member_left", "scheduled":
		return e.Reason
	case "used":
		return "elsewhere"
	case "gone":
		return "gone"
	}
	return ""
}
