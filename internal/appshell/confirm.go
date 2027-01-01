package appshell

import (
	"context"
	"encoding/json"
	"time"

	"halyard/internal/policy"
)

// The presses the page can make (docs/APP_UI.md "Presses"). The daemon
// checks each one: a press names the exact action (id, hash) and carries
// the one-time value the daemon gave this window when it opened it. The
// one-time value never reaches the page.

// outcome is approval.Outcome.
type outcome struct {
	State  string `json:"state"` // sent, not_sent, unknown, done, failed
	Detail string `json:"detail"`
}

// draftStates maps a send outcome to the page's draft state.
var draftStates = map[string]string{"sent": "sent", "not_sent": "failed", "unknown": "unknown", "failed": "failed"}

type sendIn struct {
	ID   string `json:"id"`
	Hash string `json:"hash"` // the hash of the draft the page showed
}

// pressTimeout bounds one press, the send included.
const pressTimeout = 2*time.Minute + 30*time.Second

// opSend is the press on Send. It goes through only for the draft this
// window opened and the page showed: same id, same hash.
func (s *Shell) opSend(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var in sendIn
	if e := decode(raw, &in); e != nil {
		return nil, e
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
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pressTimeout)
	defer cancel()
	var out outcome
	e := s.callJSON(pctx, "action.approve", press(o.view, o.token), &out)
	s.mu.Lock()
	delete(s.opened, in.ID)
	s.mu.Unlock()
	d := toDraft(o.view)
	if e != nil {
		if st := endedState(e); st != "" {
			final := true
			if st == "elsewhere" || st == "gone" {
				// pressed in another view at the same time, or gone: the
				// daemon's record says what came of it
				st, final = s.whyEnded(pctx, in.ID, e)
			}
			if st != "" {
				s.remember(d, st, !final)
				s.emit(Event{"type": "draft.outcome", "id": in.ID, "state": st})
			}
		}
		return result(e), nil
	}
	state := draftStates[out.State]
	if state == "" {
		state = "unknown"
	}
	s.remember(d, state, false)
	s.emit(Event{"type": "draft.outcome", "id": in.ID, "state": state})
	return map[string]any{"ok": true, "outcome": state}, nil
}

// whyNotOpened answers a press on a draft this window holds no opening
// for. The watch loop forgets an opening as soon as the draft leaves the
// daemon's list, so a draft declined, replaced or sent elsewhere lands here:
// the daemon then says why (the page shows that outcome), and nothing is
// pressed. A draft still pending, or one this window never showed, must be
// opened first.
func (s *Shell) whyNotOpened(ctx context.Context, id string) map[string]any {
	s.mu.Lock()
	_, seen := s.pending[id]
	if _, out := s.outcomes[id]; out {
		seen = true
	}
	s.mu.Unlock()
	if !seen { // a draft this window never showed: nothing to explain
		return result(fail(codeNotPending, "not_opened"))
	}
	var v view
	e := s.callJSON(ctx, "action.open", map[string]string{"id": id, "place": "window"}, &v)
	if e == nil && v.ID != id {
		// the person changed it (here or on a card): the page opens the newer revision
		return result(fail(codeNotPending, "edited"))
	}
	if e == nil {
		return result(fail(codeNotPending, "not_opened"))
	}
	if endedState(e) != "" {
		if st, final := s.whyEnded(ctx, id, e); st != "" {
			s.ended(id, st, final)
			s.emit(Event{"type": "draft.outcome", "id": id, "state": st})
		}
	}
	return result(e)
}

// press is the pipe input of action.approve.
func press(v view, token string) map[string]string {
	return map[string]string{"id": v.ID, "hash": v.Hash, "token": token, "place": "window"}
}

type confirmIn struct {
	Action string          `json:"action"`
	Params json.RawMessage `json:"params"`
}

// opConfirm carries out an owner action the person confirmed in the page's
// dialog: it asks the daemon for the action, checks that the action is
// exactly what the page asked for, and presses it at once.
func (s *Shell) opConfirm(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var in confirmIn
	if e := decode(raw, &in); e != nil {
		return nil, e
	}
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pressTimeout)
	defer cancel()
	switch in.Action {
	case "policy.widen":
		var p jidsIn
		if e := decode(in.Params, &p); e != nil || p.Remove != nil {
			return nil, fail(codeInvalid, "")
		}
		add, e := cleanJIDs(p.Add)
		if e != nil {
			return nil, e
		}
		var pv policyView
		if e := s.callJSON(pctx, "policy.get", nil, &pv); e != nil {
			return result(e), nil
		}
		want := nonNil(widened(pv.Rules, add))
		res, e := s.setList(pctx, want)
		if e != nil {
			return result(e), nil
		}
		if res.State != "needs_approval" { // nothing new to show: applied or unchanged
			s.emit(Event{"type": "state"})
			return result(nil), nil
		}
		// The list it changes to must be exactly the one asked for, on top of
		// the list this window read.
		after := policy.Encode(policy.Rules{Mode: want.Mode, Allow: want.Allow, Deny: want.Deny})
		return s.pressOwner(pctx, res.Pending, kindWiden, func(v *view) bool {
			return after != "" && v.Fields["policy_after"] == after && v.Fields["policy_before_sha256"] == pv.SHA256
		})
	case "reading.resume":
		return s.confirmSimple(pctx, in.Params, "reading.resume_request", kindResume)
	case "reading.private_off":
		// from then on, others see what the AI was shown
		return s.confirmSimple(pctx, in.Params, "reading.private_off_request", kindReadingVisible)
	case "hiding.off":
		return s.confirmSimple(pctx, in.Params, "hiding.off_request", kindCodesShown)
	case "inchat.on", "inchat.off":
		// approval in the chat (inchat.go): the page asked once before "on"
		return s.confirmInChat(pctx, in.Params, in.Action == "inchat.on")
	case "noask.on", "noask.off":
		// sending without asking (noask.go): the page showed the risk once before "on"
		return s.confirmNoAsk(pctx, in.Params, in.Action == "noask.on")
	case "device.disconnect":
		if e := decode(in.Params, &struct{}{}); e != nil {
			return nil, e
		}
		var v view
		if e := s.callJSON(pctx, "device.disconnect_request", nil, &v); e != nil {
			return result(e), nil
		}
		return s.pressOwner(pctx, &v, kindDisconnect, nil)
	}
	return nil, fail(codeInvalid, "unknown_action")
}

// confirmSimple asks for an owner action without parameters and presses it.
func (s *Shell) confirmSimple(ctx context.Context, params json.RawMessage, method, kind string) (any, *Error) {
	if e := decode(params, &struct{}{}); e != nil {
		return nil, e
	}
	var res policyResult
	if e := s.callJSON(ctx, method, nil, &res); e != nil {
		return result(e), nil
	}
	if res.State != "needs_approval" {
		s.emit(Event{"type": "state"})
		return result(nil), nil
	}
	return s.pressOwner(ctx, res.Pending, kind, nil)
}

// pressOwner presses an owner action the window asked for, after checking
// that it is of the one kind the page's action may change and, if check is
// set, that its fields are what the page asked for. Otherwise the action is
// declined, so it does not hold an owner slot.
func (s *Shell) pressOwner(ctx context.Context, v *view, want string, check func(*view) bool) (any, *Error) {
	if v == nil || v.ID == "" || v.Token == "" || v.Kind == kindSend {
		s.declineOwn(ctx, v)
		return result(fail(codeInternal, "bad_answer")), nil
	}
	if v.Kind != want || (check != nil && !check(v)) {
		s.declineOwn(ctx, v)
		return result(fail(codeNotPending, "changed")), nil
	}
	var out outcome
	if e := s.callJSON(ctx, "action.approve", press(*v, v.Token), &out); e != nil {
		s.declineOwn(ctx, v)
		return result(e), nil
	}
	s.emit(Event{"type": "state"})
	if out.State != "done" {
		return result(fail(codeNotPending, reasonOf(out.Detail))), nil
	}
	return result(nil), nil
}

// reasonOf maps the detail of a failed owner action to a page reason.
func reasonOf(detail string) string {
	if e := daemonError(detail); e.Reason != "" {
		return e.Reason
	}
	return "failed"
}
