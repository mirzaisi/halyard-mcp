package main

// "Send later" on the Send card (docs/DESIGN.md "Send later"; the daemon's
// side is internal/approval/schedule.go). The card's one app-only tool,
// card.ToolLater, forwards each act to the daemon at place "card", where it
// is checked like a press on Send:
//
//   - time: a day and a time read in the computer's time zone (nothing is
//     made); the card shows the moment before the press.
//   - set: the press. The daemon makes the send-later action for the draft
//     this card opened (its hash and one-time value) and opens it for this
//     card only; this program checks that it is that moment and presses it
//     at once with what the card showed. Nothing is sent now.
//   - move, cancel, now: Change time, Cancel and Send now on the message the
//     card stored, with its hash and the one-time value of the press that
//     stored it. Only the card holds that value (in its page, from this
//     tool's _meta): a card the chat app reloaded has lost it and sends the
//     person to Halyard's window, which lists every scheduled message.
//
// As everywhere on the card, the one-time values travel only in _meta,
// never in the text or structuredContent, and the model gets neither.
//
// The way (internal/approval/native.go): Halyard chooses whether WhatsApp
// sends the message by itself ("whatsapp": the computer can be off) or
// Halyard's clock does ("clock": the computer must be on). "time" names the
// way for each moment, the card shows it before the press, and "set" and
// "move" press only when the action the daemon prepared has the way the
// card showed (else "way_changed", with the new way, and nothing pressed).

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/card"
	"halyard/internal/ipc"
	"halyard/internal/tools"
)

// kindSendLater is approval.KindSendLater.
const kindSendLater = "halyard.send-later.v1"

// cardLaterIn is card.ToolLater's input (sent by the card page, never by
// the model).
type cardLaterIn struct {
	Act      string     `json:"act" jsonschema:"time, set, move, cancel or now"`
	DraftID  string     `json:"draft_id,omitempty" jsonschema:"set (and time for it): the draft the card showed"`
	Schedule string     `json:"schedule_id,omitempty" jsonschema:"move (and time for it), cancel, now: the scheduled message the card stored"`
	Hash     string     `json:"hash,omitempty" jsonschema:"hash of what the card showed"`
	Token    string     `json:"token,omitempty" jsonschema:"the card's one-time value"`
	Date     string     `json:"date,omitempty" jsonschema:"time: the day, YYYY-MM-DD"`
	Time     string     `json:"time,omitempty" jsonschema:"time: the time, HH:MM"`
	At       int64      `json:"at,omitempty" jsonschema:"set, move: the moment the card showed, Unix seconds"`
	Way      string     `json:"way,omitempty" jsonschema:"set, move: the way the card showed, whatsapp or clock"`
	Shown    *cardShown `json:"shown,omitempty" jsonschema:"set, move, now: what the card showed"`
}

// The ways a message sent later takes (approval.WayWhatsApp, WayClock).
const (
	wayWhatsApp = "whatsapp"
	wayClock    = "clock"
)

// wayOf is a way as the card names it: anything but WhatsApp's is the clock
// (a daemon or a card from before WhatsApp's own scheduling).
func wayOf(w string) string {
	if w == wayWhatsApp {
		return wayWhatsApp
	}
	return wayClock
}

// nativeCodes are the daemon's words for an act on a message WhatsApp
// holds that did not go through (internal/approval/native.go: ErrTakeBack*,
// ErrHandingOver, ErrNativeTooClose), by the code the card knows them by
// (approval.ReasonCode). action.approve says them only in words when a
// press failed (outcome "failed"), and schedule.cancel says "kept" with the
// words, so the code is found from the words; later_test.go checks that
// they are still the daemon's.
var nativeCodes = []struct{ code, words string }{
	{"native_too_close", "not scheduled: the time is now too close for WhatsApp to schedule it (at least 11 minutes ahead); pick the time again"},
	{"handing", "not done: it is being handed to WhatsApp right now; try again in a moment"},
	{"kept_offline", "not done: Halyard is not connected to WhatsApp now, so it could not take the message back. WhatsApp still sends it at the time set, also with this computer off"},
	{"kept_refused", "not done: WhatsApp did not give the message back. It still sends it at the time set"},
	{"not_known", "not done: WhatsApp did not answer in time, so it is not known whether it gave the message back. It may still go out at the time set; try again in a moment"},
	{"kept_account", "not done: this message was handed to WhatsApp by another linked account, so Halyard cannot take it back. WhatsApp still sends it at the time set"},
	// a new time not stored after WhatsApp accepted to give the old message
	// back (ErrChangeTakenBack): it waits under Missed
	{"change_taken_back", "not changed: WhatsApp accepted the request to give the message back, but the new time could not be stored, so the message now waits under Missed in Halyard's window and Halyard does not send it by itself"},
}

// nativeCode is the code of the daemon's words w ("" when they are none of
// nativeCodes).
func nativeCode(w string) string {
	for _, n := range nativeCodes {
		if n.words == w {
			return n.code
		}
	}
	return ""
}

// localTime is approval.LocalTime: a moment as the computer's zone shows it.
type localTime struct {
	Weekday int    `json:"weekday"`
	Date    string `json:"date"`
	Time    string `json:"time"`
	Offset  string `json:"offset"`
	Zone    string `json:"zone,omitempty"`
}

type resolvedAt struct {
	At    int64     `json:"at"`
	Local localTime `json:"local"`
	// Way: asked for a draft or a stored message, the way it would take at
	// this moment, "whatsapp" or "clock" ("" when the daemon does not say)
	Way string `json:"way,omitempty"`
}

// laterOut is what the tool's structuredContent says: codes, moments and
// ids, never a one-time value or a text.
type laterOut struct {
	// resolved, scheduled, cancelled, sent, not_sent, unknown, sending,
	// sent_already, gone, no_answer, way_changed (nothing pressed: the way
	// is now Way), a message WhatsApp holds: kept (Detail kept_offline,
	// kept_refused or kept_account: it still goes out), not_known, handing,
	// or a refusal code of the daemon
	Outcome  string       `json:"outcome"`
	Detail   string       `json:"detail,omitempty"`
	State    string       `json:"state,omitempty"`
	Place    string       `json:"place,omitempty"`
	Schedule string       `json:"schedule,omitempty"`
	Draft    string       `json:"draft,omitempty"` // now: the draft that was sent
	At       int64        `json:"at,omitempty"`
	Local    *localTime   `json:"local,omitempty"`
	Choices  []resolvedAt `json:"choices,omitempty"`
	Gap      bool         `json:"gap,omitempty"`
	Twice    bool         `json:"twice,omitempty"`
	// Way: set, move: how the message goes out (or would have, for
	// not_sent and unknown), "whatsapp" or "clock"
	Way string `json:"way,omitempty"`
}

// laterView is the part of the daemon's answer to schedule.prepare the card
// needs, or its refusal (approval.CardAnswer) at place "card".
type laterView struct {
	ID      string     `json:"id"`
	Kind    string     `json:"kind"`
	Hash    string     `json:"hash"`
	Token   string     `json:"token"`
	SendAt  int64      `json:"send_at"`
	Local   *localTime `json:"local"`
	Way     string     `json:"way"`
	Outcome string     `json:"outcome"`
	Detail  string     `json:"detail"`
	State   string     `json:"state"`
	Place   string     `json:"place"`
}

func laterResult(o laterOut, meta map[string]any) *mcp.CallToolResult {
	ok := o.Outcome == "resolved" || o.Outcome == "scheduled" || o.Outcome == "cancelled" || o.Outcome == "sent"
	r := &mcp.CallToolResult{IsError: !ok, Content: []mcp.Content{&mcp.TextContent{Text: o.Outcome}}, StructuredContent: o}
	if meta != nil {
		r.Meta = mcp.Meta{card.MetaKey: meta}
	}
	return r
}

// shownMap is what the card showed, as action.approve reads it.
func shownMap(s *cardShown) map[string]any {
	if s == nil {
		return nil
	}
	return map[string]any{"recipient": s.Recipient, "name": s.Name, "text": s.Text, "file_sha256": s.FileSHA256,
		"mentions": s.Mentions, "mention_all": s.MentionAll}
}

// later does one act of card.ToolLater.
func (c *conn) later(ctx context.Context, in cardLaterIn) *mcp.CallToolResult {
	refused := func(resp ipc.Response, err error) *mcp.CallToolResult {
		if err != nil {
			return laterResult(laterOut{Outcome: "no_answer"}, nil)
		}
		var a laterOut
		if json.Unmarshal([]byte(resp.Text), &a) != nil || a.Outcome == "" {
			a = laterOut{Outcome: "refused", Detail: resp.Text}
		}
		return laterResult(laterOut{Outcome: a.Outcome, Detail: a.Detail, State: a.State, Place: a.Place}, nil)
	}
	switch in.Act {
	case "time":
		// with the draft (set) or the stored message (move), each moment
		// also says the way the message would take then
		q := map[string]string{"date": in.Date, "time": in.Time}
		if in.DraftID != "" {
			q["id"] = in.DraftID
		} else if in.Schedule != "" {
			q["schedule"] = in.Schedule
		}
		resp, err := c.call(ctx, tools.ScheduleResolve, q)
		var r struct {
			Choices []resolvedAt `json:"choices"`
			Gap     bool         `json:"gap"`
			Twice   bool         `json:"twice"`
		}
		if err != nil || resp.IsError || json.Unmarshal([]byte(resp.Text), &r) != nil {
			if err == nil {
				return laterResult(laterOut{Outcome: "bad_time"}, nil)
			}
			return refused(resp, err)
		}
		return laterResult(laterOut{Outcome: "resolved", Choices: r.Choices, Gap: r.Gap, Twice: r.Twice}, nil)
	case "set", "move":
		p := map[string]any{"hash": in.Hash, "token": in.Token, "place": "card", "at": in.At}
		if wayOf(in.Way) == wayWhatsApp {
			// shown as WhatsApp's: counts while WhatsApp can still take it
			// (approval.Manager.pressWay); below that the answer is way_changed
			p["way"] = wayWhatsApp
		}
		if in.Act == "set" {
			p["id"] = in.DraftID
		} else {
			p["schedule"] = in.Schedule
		}
		resp, err := c.call(ctx, tools.SchedulePrepare, p)
		var lv laterView
		if err != nil || json.Unmarshal([]byte(resp.Text), &lv) != nil || lv.Kind != kindSendLater {
			return refused(resp, err)
		}
		if lv.SendAt != in.At || lv.Token == "" || lv.Hash == "" {
			return laterResult(laterOut{Outcome: "time_changed"}, nil)
		}
		way := wayOf(lv.Way)
		if way != wayOf(in.Way) {
			// Halyard now chooses another way than the card showed: nothing
			// is pressed; the card shows the new way and the person presses
			// again (a card that named no way showed Halyard's clock)
			return laterResult(laterOut{Outcome: "way_changed", Way: way, At: lv.SendAt, Local: lv.Local}, nil)
		}
		// the press: the daemon checks it as a press on Send, with what the
		// card showed and the moment it showed
		ar, err := c.call(ctx, tools.ActionApprove, map[string]any{"id": lv.ID, "hash": lv.Hash, "token": lv.Token, "place": "card",
			"at": lv.SendAt, "shown": shownMap(in.Shown)})
		var a laterOut
		if err != nil || json.Unmarshal([]byte(ar.Text), &a) != nil {
			return refused(ar, err)
		}
		switch {
		case a.Outcome == "not_sent" && way == wayWhatsApp, a.Outcome == "unknown" && way == wayWhatsApp:
			// stored, but WhatsApp did not take it (not_sent: wa_refused,
			// wa_full, offline) or it is not known whether it did (unknown):
			// it waits in Halyard's window under Scheduled
			return laterResult(laterOut{Outcome: a.Outcome, Detail: a.Detail, Schedule: lv.ID, At: lv.SendAt, Local: lv.Local, Way: way}, nil)
		case a.Outcome == "failed" && nativeCode(a.Detail) != "":
			// not pressed: too close for WhatsApp now, or WhatsApp still
			// holds the message this was to give a new time
			return laterResult(laterOut{Outcome: nativeCode(a.Detail), Detail: a.Detail, Way: way}, nil)
		case a.Outcome != "scheduled":
			return refused(ar, err)
		}
		out := laterOut{Outcome: "scheduled", Schedule: lv.ID, At: lv.SendAt, Local: lv.Local, Way: way}
		// only here, in _meta: the value that proves this card's later acts
		return laterResult(out, map[string]any{"schedule": map[string]any{"id": lv.ID, "hash": lv.Hash, "token": lv.Token, "at": lv.SendAt, "local": lv.Local, "way": way}})
	case "cancel":
		resp, err := c.call(ctx, tools.ScheduleCancel, map[string]string{"id": in.Schedule, "hash": in.Hash, "token": in.Token, "place": "card"})
		var a laterOut
		if err != nil || resp.IsError || json.Unmarshal([]byte(resp.Text), &a) != nil || a.Outcome == "" {
			return refused(resp, err)
		}
		if a.Outcome == "kept" {
			// WhatsApp still holds it and sends it: the detail says why it
			// was not taken back, as a code (kept_offline, kept_refused,
			// kept_account; "" when the words are not known)
			a.Detail = nativeCode(a.Detail)
		}
		return laterResult(laterOut{Outcome: a.Outcome, Detail: a.Detail}, nil)
	case "now":
		// first: the stored message is the one the card showed (as the
		// window checks its list), so a card that showed something else
		// leaves the schedule as it is
		if o := c.laterShown(ctx, in); o != "" {
			return laterResult(laterOut{Outcome: o}, nil)
		}
		// the stored message becomes a waiting draft again, opened for this
		// card, and this card's press on Send goes on it with every check
		resp, err := c.call(ctx, tools.ScheduleRestore, map[string]string{"id": in.Schedule, "hash": in.Hash, "token": in.Token, "place": "card"})
		var v view
		if err != nil || json.Unmarshal([]byte(resp.Text), &v) != nil || v.Token == "" || v.Hash == "" {
			return refused(resp, err)
		}
		ar, err := c.call(ctx, tools.ActionApprove, map[string]any{"id": v.ID, "hash": v.Hash, "token": v.Token, "place": "card", "shown": shownMap(in.Shown)})
		var a laterOut
		if err != nil || json.Unmarshal([]byte(ar.Text), &a) != nil || a.Outcome == "" {
			a = laterOut{Outcome: "no_answer"}
			if err == nil {
				a = laterOut{Outcome: "refused", Detail: ar.Text}
			}
		}
		a.Draft = v.ID
		if a.Outcome != "sent" && a.State == "" {
			// the schedule ended: the message waits as this draft in the window
			a.State = "waiting"
		}
		return laterResult(a, nil)
	}
	return laterResult(laterOut{Outcome: "refused"}, nil)
}

// laterShown checks, for Send now, that the stored message in.Schedule (with
// the hash the card holds) is what the card showed: "" when it is, else the
// refusal code.
func (c *conn) laterShown(ctx context.Context, in cardLaterIn) string {
	resp, err := c.call(ctx, tools.ScheduleList, struct{}{})
	if err != nil {
		return "no_answer"
	}
	var rows []struct {
		view
		State string `json:"state"`
	}
	if resp.IsError || json.Unmarshal([]byte(resp.Text), &rows) != nil {
		return "refused"
	}
	for _, r := range rows {
		if r.ID != in.Schedule || r.Hash != in.Hash {
			continue
		}
		s := in.Shown
		if s == nil || s.Recipient != r.Recipient || s.Name != r.Name || s.Text != r.Text || s.FileSHA256 != r.FileSHA256 || s.MentionAll != r.MentionAll ||
			len(s.Mentions) != len(r.Mentions) {
			return "shown_changed"
		}
		for i, m := range r.Mentions {
			if s.Mentions[i] != m.JID {
				return "shown_changed"
			}
		}
		return ""
	}
	return "schedule_gone"
}

// scheduleOf is what a card shows of a stored schedule (schedule.state): its
// moment as the computer's zone shows it now (nil when the daemon does not
// say), why it is in its state (a reason code, "" for none) and its way
// ("whatsapp" or "clock").
func (c *conn) scheduleOf(ctx context.Context, id string) (local *localTime, reason, way string) {
	resp, err := c.call(ctx, tools.ScheduleState, map[string]string{"id": id})
	var st struct {
		Local  localTime `json:"local"`
		Reason string    `json:"reason"`
		Way    string    `json:"way"`
	}
	if err != nil || resp.IsError || json.Unmarshal([]byte(resp.Text), &st) != nil {
		return nil, "", ""
	}
	if st.Local.Date != "" {
		local = &st.Local
	}
	return local, st.Reason, wayOf(st.Way)
}

// addLater registers card.ToolLater (from addCard; the gate keeps it from
// every request that may not get a card).
func addLater(s *mcp.Server, c *conn, appMeta mcp.Meta, ann *mcp.ToolAnnotations) {
	mcp.AddTool(s, &mcp.Tool{Name: card.ToolLater, Title: "Send later (card button)", Meta: appMeta, Annotations: ann,
		Description: "Called only by Halyard's card when the person picks a time and presses Send later, or Cancel, Change time or Send now on the message they scheduled. Not for the assistant."},
		func(ctx context.Context, req *mcp.CallToolRequest, in cardLaterIn) (*mcp.CallToolResult, any, error) {
			c.setClient(req)
			return c.later(ctx, in), nil, nil
		})
}
