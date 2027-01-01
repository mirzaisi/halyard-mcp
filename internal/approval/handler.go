package approval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"halyard/internal/ipc"
	"halyard/internal/policy"
	"halyard/internal/tools"
)

// The pipe interface of the approval side. It cannot tell Halyard's window
// from another program of the same user. Every method that acts needs a
// press that names the exact action: its id, its hash and the one-time
// value a view got from action.open; the exception is noask.send while the
// person switched sending without asking on (noask.go), where the daemon
// makes that press itself. None of these methods is an MCP tool,
// and no answer halyard-mcp passes to the AI (draft.create, draft.status)
// contains a one-time value.

// Pipe methods for views (Halyard's window, later the Send card). They are
// not MCP tools.
const (
	MethodOpen = tools.ActionOpen // {id, place} -> View with hash and token
)

type idIn struct {
	ID string `json:"id"`
}

type openIn struct {
	ID    string `json:"id"`
	Place string `json:"place"`
}

// policyIn is a whole new list. Every key is required, so a missing one is
// never read as "empty".
type policyIn struct {
	Mode  *string   `json:"mode"`
	Allow *[]string `json:"allow"`
	Deny  *[]string `json:"deny"`
}

// draftCreateIn is draft.create's input; Reply "json" asks for a draftReply.
type draftCreateIn struct {
	DraftIn
	Reply string `json:"reply,omitempty"`
}

type draftReply struct {
	ID       string `json:"id"`
	Text     string `json:"text"`      // for a chat without a card: the draft waits in the window
	CardText string `json:"card_text"` // for a chat that shows the card
	// Chat: for a connection that may approve in the chat, the lines
	// Claude's question must show, or why the draft waits in the window
	Chat *ChatLines `json:"chat,omitempty"`
	// Later: the person wants it sent later, so a draft that waits in the
	// window waits there for Send later
	Later bool `json:"later,omitempty"`
}

// statusIn is draft.status's input; Reply "json" asks for the []DraftState
// itself (Halyard's window: how a draft that left the list ended, as the
// daemon recorded it). The assistant's tool sends no reply and gets text.
type statusIn struct {
	IDs   []string `json:"ids,omitempty"`
	Reply string   `json:"reply,omitempty"`
}

func decode(raw json.RawMessage, v any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func jsonResp(v any) ipc.Response {
	b, err := json.Marshal(v)
	if err != nil {
		return ipc.Response{IsError: true, Text: "internal error"}
	}
	return ipc.Response{Text: string(b)}
}

func errResp(err error) ipc.Response { return ipc.Response{IsError: true, Text: err.Error()} }

func result[T any](v T, err error) ipc.Response {
	if err != nil {
		return errResp(err)
	}
	return jsonResp(v)
}

// Handles reports whether method belongs to the approval side.
func Handles(method string) bool {
	switch method {
	case tools.DraftCreate, tools.DraftStatusMethod, tools.ActionList, MethodOpen, tools.ActionFile, tools.ActionApprove, tools.ActionDecline,
		tools.DisconnectRequest,
		tools.PolicyGet, tools.PolicySet, tools.PolicyAdopt, tools.ReadingPause, tools.ReadingResume,
		tools.PrivacyGet, tools.PrivateOn, tools.PrivateOffRequest,
		tools.HidingGet, tools.HidingOn, tools.HidingOffRequest,
		tools.CardGet, tools.CardSet, tools.CardState, tools.DraftEdit, tools.CardChats, tools.CardAllow,
		tools.PickNew, tools.PickStart, tools.PickEnd, tools.PickState,
		tools.InChatGet, tools.InChatSet, tools.InChatSend, tools.InChatSchedule, tools.InChatAllow, tools.InChatList,
		tools.NoAskGet, tools.NoAskOnRequest, tools.NoAskOff, tools.NoAskSend, tools.NoAskList,
		tools.ScheduleResolve, tools.SchedulePrepare, tools.ScheduleList, tools.ScheduleState, tools.ScheduleCancel, tools.ScheduleRestore:
		return true
	}
	return false
}

// Call answers one approval-side pipe method.
func (m *Manager) Call(ctx context.Context, method string, raw json.RawMessage) (resp ipc.Response) {
	defer func() {
		if p := recover(); p != nil {
			m.o.Logf("approval: panic in %s: %v", method, p)
			resp = ipc.Response{IsError: true, Text: "internal error"}
		}
	}()
	bad := func(err error) ipc.Response { return errResp(fmt.Errorf("invalid arguments: %v", err)) }
	switch method {
	case tools.DraftCreate:
		var in draftCreateIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		v, err := m.CreateDraft(ctx, in.DraftIn)
		var ns *policy.NotShown
		if err != nil && in.Reply == "json" && errors.As(err, &ns) {
			// a name that is not among the chats Halyard may show: no draft,
			// and halyard-mcp says how the person allows it (the same
			// answer whether the chat exists or not)
			return jsonResp(map[string]any{"not_shown": true, "name": ns.Name})
		}
		if err != nil {
			return ipc.Response{IsError: true, Text: draftRefusal(m.lang(), err)}
		}
		if in.Reply == "json" {
			// for halyard-mcp: the draft id to open it for a card, and the
			// assistant's text for a chat with a card and for one without.
			// Still no name, no text of the draft and no one-time value.
			return jsonResp(draftReply{ID: v.ID, Text: draftText(m.lang(), v, false), CardText: draftText(m.lang(), v, true), Chat: m.ChatLinesOf(v.ID), Later: v.Later})
		}
		return ipc.Response{Text: draftText(m.lang(), v, false)}
	case tools.DraftStatusMethod:
		var in statusIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		st := m.Status(ctx, in.IDs)
		if in.Reply == "json" {
			if st == nil {
				st = []DraftState{}
			}
			return jsonResp(st)
		}
		return ipc.Response{Text: statusText(m.lang(), st)}
	case tools.ActionList:
		return jsonResp(m.List(ctx))
	case MethodOpen:
		var in openIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		return result(m.Open(ctx, in.ID, in.Place))
	case tools.ActionFile:
		var in idIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		b, err := m.File(in.ID)
		if err != nil {
			return errResp(err)
		}
		return jsonResp(map[string][]byte{"file": b})
	case tools.ActionApprove:
		var in Press
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		out, err := m.Approve(ctx, in)
		if in.Place == PlaceCard {
			// a card says why in the person's language: a code, not a text
			return jsonResp(m.cardAnswer(ctx, in.ID, out, err))
		}
		if err != nil {
			return errResp(err)
		}
		return jsonResp(out)
	case tools.ActionDecline:
		var in DeclineIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		err := m.DeclineFrom(ctx, in)
		if in.Place == PlaceCard {
			return jsonResp(m.cardAnswer(ctx, in.ID, nil, err))
		}
		if err != nil {
			return errResp(err)
		}
		return jsonResp(map[string]string{"state": "declined"})
	case tools.CardGet:
		return jsonResp(m.CardGet(ctx))
	case tools.CardSet:
		var in struct {
			On *bool `json:"on"`
		}
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		if in.On == nil {
			return bad(fmt.Errorf("on is required"))
		}
		return result(m.CardSet(ctx, *in.On))
	case tools.CardChats:
		// the chooser card's list: only in result _meta to the card
		var in CardChatsIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		return jsonResp(m.CardChats(ctx, in))
	case tools.CardAllow:
		var in CardAllowIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		return jsonResp(m.CardAllow(ctx, in))
	case tools.ScheduleResolve:
		// Send later (schedule.go): a day and time picked in the computer's
		// time zone, as moments; nothing is made
		// With a waiting draft (id) or a stored schedule (schedule), each
		// moment also says the way the message would take then (native.go),
		// so the view shows it before the press.
		var in struct {
			Date     string `json:"date"`
			Time     string `json:"time"`
			ID       string `json:"id,omitempty"`
			Schedule string `json:"schedule,omitempty"`
			Way      string `json:"way,omitempty"`
		}
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		res, err := m.ScheduleResolve(in.Date, in.Time)
		if err == nil && (in.ID != "" || in.Schedule != "") {
			for i := range res.Choices {
				res.Choices[i].Way = m.ScheduleWay(ctx, in.ID, in.Schedule, res.Choices[i].At, in.Way)
			}
		}
		return result(res, err)
	case tools.SchedulePrepare:
		// the send-later action a view presses with action.approve, opened
		// for that view; nothing is stored or sent
		var in ScheduleIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		v, err := m.SchedulePrepare(ctx, in)
		if err != nil && in.Place == PlaceCard {
			return jsonResp(m.cardAnswer(ctx, in.ID, nil, err))
		}
		return result(v, err)
	case tools.ScheduleList:
		return result(m.ScheduleList(ctx))
	case tools.ScheduleState:
		var in idIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		return jsonResp(m.ScheduleStateOf(ctx, in.ID))
	case tools.ScheduleCancel:
		var in ScheduleActIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		a, err := m.ScheduleCancel(ctx, in)
		if err != nil {
			return jsonResp(ScheduleAnswer{Outcome: ReasonCode(err), Detail: err.Error()})
		}
		return jsonResp(a)
	case tools.ScheduleRestore:
		// Send now: the stored schedule ends and comes back as a waiting
		// draft, opened for the view that asked, which presses it as any draft
		var in ScheduleActIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		v, err := m.ScheduleRestore(ctx, in)
		if err != nil && in.Place == PlaceCard {
			// a card says why in the person's language: a code, not a text
			code := ReasonCode(err)
			if code == "" {
				code = "refused"
			}
			return jsonResp(ScheduleAnswer{Outcome: code, Detail: err.Error()})
		}
		return result(v, err)
	case tools.CardState:
		var in CardStateIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		return jsonResp(m.CardStateFor(ctx, in))
	case tools.DraftEdit:
		// a person's change from a view (the window, or a card through
		// halyard-mcp's app-only tool): checked like a press; the answer is
		// a code a view says in the person's language
		var in EditIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		a, err := m.Edit(ctx, in)
		if err != nil {
			return jsonResp(m.editRefusal(ctx, in.ID, err))
		}
		return jsonResp(a)
	case tools.PickNew:
		// the card's "Choose file" (pick.go): the daemon holds the choice,
		// so any halyard-mcp process of the AI app can serve the card
		var in PickDraft
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		id, err := m.PickNew(ctx, in)
		if err != nil {
			return ipc.Response{IsError: true, Text: draftRefusal(m.lang(), err)}
		}
		return jsonResp(map[string]string{"id": id})
	case tools.PickStart, tools.PickState:
		var in pickIDIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		if method == tools.PickStart {
			return jsonResp(m.PickStart(ctx, in.ID))
		}
		return jsonResp(m.PickState(ctx, in.ID))
	case tools.PickEnd:
		var in PickEndIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		return result(m.PickEnd(ctx, in))
	case tools.InChatGet:
		return jsonResp(m.InChatGet(ctx))
	case tools.InChatSet:
		var in struct {
			On *bool `json:"on"`
		}
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		if in.On == nil {
			return bad(fmt.Errorf("on is required"))
		}
		return result(m.InChatSet(ctx, *in.On))
	case tools.InChatSend:
		var in InChatSendIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		return jsonResp(m.InChatSend(ctx, in))
	case tools.InChatSchedule:
		var in InChatScheduleIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		return jsonResp(m.InChatSchedule(ctx, in))
	case tools.InChatAllow:
		var in InChatAllowIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		return jsonResp(m.InChatAllow(ctx, in))
	case tools.InChatList:
		return result(m.InChatList(ctx))
	case tools.NoAskGet:
		return jsonResp(m.NoAskGet(ctx))
	case tools.NoAskOnRequest:
		// only an action to press in the window: nothing is switched on here
		if err := decode(raw, &struct{}{}); err != nil {
			return bad(err)
		}
		return result(m.NoAskOnRequest(ctx))
	case tools.NoAskOff:
		if err := decode(raw, &struct{}{}); err != nil {
			return bad(err)
		}
		return result(m.NoAskOff(ctx))
	case tools.NoAskSend:
		var in NoAskSendIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		return jsonResp(m.NoAskSend(ctx, in))
	case tools.NoAskList:
		return result(m.NoAskList(ctx))
	case tools.DisconnectRequest:
		account := m.o.Account()
		if account == "" {
			return errResp(ErrNotPaired)
		}
		v, err := m.Request(ctx, KindDisconnect, "unlink this computer from the WhatsApp account (the archive stays)", account)
		if err != nil {
			return errResp(err)
		}
		return jsonResp(v)
	case tools.PolicyGet:
		return result(m.PolicyGet(ctx))
	case tools.PolicySet:
		var in policyIn
		if err := decode(raw, &in); err != nil {
			return bad(err)
		}
		if in.Mode == nil || in.Allow == nil || in.Deny == nil {
			return bad(fmt.Errorf("mode, allow and deny are all required"))
		}
		return result(m.PolicySet(ctx, policy.Rules{Mode: *in.Mode, Allow: *in.Allow, Deny: *in.Deny}))
	case tools.PolicyAdopt:
		return result(m.PolicyAdoptLegacy(ctx))
	case tools.ReadingPause:
		return result(m.PauseReading(ctx))
	case tools.ReadingResume:
		return result(m.ResumeRequest(ctx))
	case tools.PrivacyGet:
		return jsonResp(m.PrivacyGet(ctx))
	case tools.PrivateOn:
		return result(m.PrivateOn(ctx))
	case tools.PrivateOffRequest:
		return result(m.PrivateOffRequest(ctx))
	case tools.HidingGet:
		return jsonResp(m.HidingGet(ctx))
	case tools.HidingOn:
		return result(m.HidingOn(ctx))
	case tools.HidingOffRequest:
		return result(m.HidingOffRequest(ctx))
	}
	return ipc.Response{IsError: true, Text: "unknown method"}
}
