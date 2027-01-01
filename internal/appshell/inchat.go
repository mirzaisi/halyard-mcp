package appshell

// Approval in the chat (internal/approval/inchat.go): the Settings switch
// and the list of what was sent, scheduled and allowed that way. The page reads both in
// State ("inchat"), and switches through confirm: "inchat.on" after the page
// asked for one confirmation, "inchat.off" at once. The daemon checks the
// switch at every call of the two tools; this file only shows and sets it.

import (
	"context"
	"encoding/json"

	"halyard/internal/tools"
)

// inChatShown is how many records State carries (the newest).
const inChatShown = 20

type inChatSetting struct {
	On    bool  `json:"on"`
	Since int64 `json:"since"`
}

type inChatRecord struct {
	At     int64    `json:"at"`
	Kind   string   `json:"kind"`
	Action string   `json:"action,omitempty"`
	To     string   `json:"to,omitempty"`
	State  string   `json:"state,omitempty"`
	Chats  []string `json:"chats,omitempty"`
	Client string   `json:"client,omitempty"`
	// scheduled: when it goes out, and as the computer's zone shows it
	SendAt int64      `json:"send_at,omitempty"`
	Local  *localTime `json:"local,omitempty"`
}

// inChatState is State's "inchat": {available, on, since (ms or null),
// list: [{at (ms), kind, to, state, chats, client}]}; a message scheduled
// after Claude's question (kind "scheduled") also has send_at (ms) and local. A daemon without it
// ("unknown method") is not available; one whose answer cannot be read
// says unreadable, and neither on nor off is claimed.
func (s *Shell) inChatState(ctx context.Context) map[string]any {
	var set inChatSetting
	if e := s.callJSON(ctx, tools.InChatGet, nil, &set); e != nil {
		if e.unknownMethod {
			return map[string]any{"available": false}
		}
		return map[string]any{"available": true, "unreadable": true}
	}
	var since any
	if set.Since > 0 {
		since = set.Since * 1000
	}
	var recs []inChatRecord
	_ = s.callJSON(ctx, tools.InChatList, nil, &recs)
	if len(recs) > inChatShown {
		recs = recs[:inChatShown]
	}
	list := make([]map[string]any, 0, len(recs))
	for _, r := range recs {
		e := map[string]any{"at": r.At * 1000, "kind": r.Kind, "client": r.Client}
		if r.Kind == "sent" {
			e["to"], e["state"], e["draft"] = r.To, r.State, r.Action
		}
		if r.Kind == "scheduled" {
			e["to"], e["state"], e["send_at"] = r.To, r.State, r.SendAt*1000
			if r.Local != nil {
				e["local"] = *r.Local
			}
		}
		if r.Kind == "allowed" {
			e["chats"] = r.Chats
		}
		list = append(list, e)
	}
	return map[string]any{"available": true, "unreadable": false, "on": set.On, "since": since, "list": list}
}

// confirmInChat switches approval in the chat; the page asked before "on".
func (s *Shell) confirmInChat(ctx context.Context, params json.RawMessage, on bool) (any, *Error) {
	if e := decode(params, &struct{}{}); e != nil {
		return nil, e
	}
	var res policyResult
	if e := s.callJSON(ctx, tools.InChatSet, map[string]bool{"on": on}, &res); e != nil {
		return result(e), nil
	}
	var set inChatSetting
	if e := s.callJSON(ctx, tools.InChatGet, nil, &set); e != nil {
		return result(e), nil
	}
	if set.On != on {
		return result(fail(codeNotPending, "changed")), nil
	}
	s.emit(Event{"type": "state"})
	return result(nil), nil
}
