package appshell

import (
	"errors"
	"testing"

	"halyard/internal/approval"
)

// The daemon's error texts the table relies on still exist, and map to the
// codes and reasons the page has texts for.
func TestDaemonErrorTextsMap(t *testing.T) {
	for _, c := range []struct {
		err          error
		code, reason string
	}{
		{approval.ErrNoAction, codeNotPending, "gone"},
		{approval.ErrExpired, codeExpired, ""},
		{approval.ErrDeclined, codeNotPending, "declined"},
		{approval.ErrReplaced, codeNotPending, "replaced"},
		{approval.ErrUsed, codeNotPending, "used"},
		{approval.ErrChatRemoved, codeNotPending, "chat_removed"},
		{approval.ErrMemberLeft, codeNotPending, "member_left"},
		{approval.ErrMembersUnknown, codeNotPending, "members_unknown"},
		{approval.ErrDropped, codeNotPending, "gone"},
		{approval.ErrStale, codeNotPending, "changed"},
		{approval.ErrEdited, codeNotPending, "edited"},
		{approval.ErrNotOpened, codeNotPending, "changed"},
		{approval.ErrWrongPlace, codeNotAvailable, ""},
		{approval.ErrNotPaired, codeNotPending, "not_linked"},
		{approval.ErrTooManyActions, codeTooMany, ""},
		{approval.ErrTooManyPending, codeTooMany, ""},
		{approval.ErrPaused, codeDraftsPaused, ""},
		{approval.ErrPolicyChanged, codeNotPending, "changed"},
		{approval.ErrAccountChanged, codeNotPending, "account_changed"},
		{approval.ErrNotPaused, codeNotPending, "not_paused"},
		{approval.ErrAlreadyVisible, codeNotPending, "already"},
		{approval.ErrAlreadyShown, codeNotPending, "already"},
		{approval.ErrNoAskAlready, codeNotPending, "changed"},
		{approval.ErrNoAskNoInChat, codeNotPending, "noask_blocked"},
		{approval.ErrNoAskAllChats, codeNotPending, "noask_blocked"},
		{approval.ErrNoAskNoList, codeNotPending, "noask_blocked"},
		{approval.ErrPolicyDamaged, codeNotPending, "policy_damaged"},
		{approval.ErrUpdating, codeNotPending, "updating"},
		{approval.ErrScheduled, codeNotPending, "scheduled"},
		{approval.ErrScheduleTime, codeNotPending, "sched_time"},
		{approval.ErrScheduleTooClose, codeNotPending, "sched_too_close"},
		{approval.ErrScheduleShown, codeNotPending, "changed"},
		{approval.ErrScheduleFull, codeTooMany, "sched_full"},
		{approval.ErrScheduleGone, codeNotPending, "sched_gone"},
		{approval.ErrScheduleSending, codeNotPending, "sched_sending"},
		{approval.ErrScheduleSent, codeNotPending, "sched_sent"},
		{approval.ErrScheduleAccount, codeNotPending, "account_changed"},
		{approval.ErrScheduleMadeAgain, codeNotPending, "sched_made_again"},
		{approval.ErrNativeTooClose, codeNotPending, "native_too_close"},
		{approval.ErrHandingOver, codeNotPending, "handing"},
		{approval.ErrTakeBackOffline, codeNotPending, "kept_offline"},
		{approval.ErrTakeBackRefused, codeNotPending, "kept_refused"},
		{approval.ErrTakeBackUnknown, codeNotPending, "not_known"},
		{approval.ErrTakeBackAccount, codeNotPending, "kept_account"},
		{approval.ErrSendNowHeld, codeNotPending, "send_now_held"},
		{approval.ErrChangeTakenBack, codeNotPending, "change_taken_back"},
		{approval.ErrSentByWhatsApp, codeNotPending, "sched_sent"},
		{approval.ErrBadLocal, codeInvalid, ""},
		{errors.New("invalid arguments: x"), codeInvalid, ""},
		{errors.New("unknown method"), codeNotAvailable, ""},
		{errors.New("something new"), codeInternal, ""},
	} {
		got := daemonError(c.err.Error())
		if got.Code != c.code || got.Reason != c.reason {
			t.Errorf("%q: got %v, want %s/%s", c.err, got, c.code, c.reason)
		}
	}
}

// A refusal that says a draft ended gives the page the state to show.
func TestEndedStates(t *testing.T) {
	for err, want := range map[error]string{approval.ErrDeclined: "declined", approval.ErrReplaced: "replaced", approval.ErrExpired: "expired",
		approval.ErrChatRemoved: "chat_removed", approval.ErrUsed: "elsewhere", approval.ErrNoAction: "gone", approval.ErrStale: "",
		approval.ErrPaused: "", approval.ErrMemberLeft: "member_left", approval.ErrMembersUnknown: "", approval.ErrUpdating: "",
		approval.ErrScheduled: "scheduled"} {
		if got := endedState(daemonError(err.Error())); got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
}
