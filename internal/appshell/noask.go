package appshell

// Sending without asking (internal/approval/noask.go): the Settings switch
// and the list of what was sent that way. The page reads both in State
// ("noask"). Switching on goes through confirm "noask.on" after the page
// showed the risk once: the daemon makes an owner action, and this window
// presses exactly that action with its hash and one-time value, like showing
// codes. "noask.off" acts at once. The daemon checks the switch at every call
// of the tool; this file only shows and sets it.

import (
	"context"
	"encoding/json"

	"halyard/internal/tools"
)

// kindNoAsk is approval.KindNoAsk.
const kindNoAsk = "halyard.send-without-asking.v1"

// noAskShown is how many records State carries (the newest).
const noAskShown = 20

type noAskSetting struct {
	On      bool   `json:"on"`
	Since   int64  `json:"since"`
	Blocked string `json:"blocked"`
}

type noAskRecord struct {
	At     int64  `json:"at"`
	Kind   string `json:"kind"`
	Action string `json:"action,omitempty"`
	To     string `json:"to,omitempty"`
	State  string `json:"state,omitempty"`
	Reason string `json:"reason,omitempty"`
	Client string `json:"client,omitempty"`
}

// noAskState is State's "noask": {available, unreadable, on, since (ms or
// null), blocked, list: [{at (ms), kind, to, state, reason, client, draft}]}.
// A daemon without it is not available; one whose answer cannot be read says
// unreadable, and on is not claimed.
func (s *Shell) noAskState(ctx context.Context) map[string]any {
	var set noAskSetting
	if e := s.callJSON(ctx, tools.NoAskGet, nil, &set); e != nil {
		if e.unknownMethod {
			return map[string]any{"available": false}
		}
		return map[string]any{"available": true, "unreadable": true}
	}
	var since any
	if set.Since > 0 {
		since = set.Since * 1000
	}
	var recs []noAskRecord
	_ = s.callJSON(ctx, tools.NoAskList, nil, &recs)
	if len(recs) > noAskShown {
		recs = recs[:noAskShown]
	}
	list := make([]map[string]any, 0, len(recs))
	for _, r := range recs {
		e := map[string]any{"at": r.At * 1000, "kind": r.Kind, "client": r.Client}
		switch r.Kind {
		case "sent":
			e["to"], e["state"], e["draft"] = r.To, r.State, r.Action
		case "off":
			e["reason"] = r.Reason
		}
		list = append(list, e)
	}
	return map[string]any{"available": true, "unreadable": false, "on": set.On, "since": since, "blocked": set.Blocked, "list": list}
}

// confirmNoAsk switches sending without asking. On: the page showed the risk
// and the person pressed "Send without asking"; the daemon's action must be
// a KindNoAsk for the account linked now, and this window presses it. Off:
// at once.
func (s *Shell) confirmNoAsk(ctx context.Context, params json.RawMessage, on bool) (any, *Error) {
	if e := decode(params, &struct{}{}); e != nil {
		return nil, e
	}
	if !on {
		var res policyResult
		if e := s.callJSON(ctx, tools.NoAskOff, nil, &res); e != nil {
			return result(e), nil
		}
		var set noAskSetting
		if e := s.callJSON(ctx, tools.NoAskGet, nil, &set); e != nil {
			return result(e), nil
		}
		if set.On {
			return result(fail(codeNotPending, "changed")), nil
		}
		s.emit(Event{"type": "state"})
		return result(nil), nil
	}
	var res policyResult
	if e := s.callJSON(ctx, tools.NoAskOnRequest, nil, &res); e != nil {
		return result(e), nil
	}
	if res.State != "needs_approval" {
		s.emit(Event{"type": "state"})
		return result(nil), nil
	}
	return s.pressOwner(ctx, res.Pending, kindNoAsk, nil)
}
