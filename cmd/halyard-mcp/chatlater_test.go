package main

// schedule_whatsapp_message (inchat.go, internal/approval/chatlater.go): in
// Claude Code a draft the person wants later is scheduled with one press in
// Claude's question, as a send is; the texts Claude gets say so.

import (
	"context"
	"strings"
	"testing"
	"time"

	"halyard/internal/approval"
	"halyard/internal/tools"
)

// inUTC puts the rig's computer in UTC, so the moments are known.
func inUTC(o *approval.Options) { o.Zone = func() *time.Location { return time.UTC } }

// dataLines are the "name: value" lines between an answer's data markers.
func dataLines(s string) map[string]string {
	out := map[string]string{}
	in := false
	for _, l := range strings.Split(s, "\n") {
		switch {
		case strings.HasPrefix(l, "<wa-data "):
			in = true
		case strings.HasPrefix(l, "</wa-data "):
			in = false
		case in:
			if k, v, ok := strings.Cut(l, ": "); ok {
				out[k] = v
			}
		}
	}
	return out
}

// In Claude Code a draft with a time gets the three lines of
// schedule_whatsapp_message and no window; send_whatsapp_message refuses it
// and names that tool with its lines; sending without asking refuses it; the
// call with the three lines schedules it once, and its answer says for when,
// what the computer needs then, and that the window changes or cancels it.
func TestClaudeCodeSchedulesALaterDraft(t *testing.T) {
	fakeDoor(t)
	g := startChat(t, "claude-code", "2.1.358", true, withList, inUTC)
	g.noAskOn(t)
	l := g.c.lang()
	ts := g.list(t)
	for _, n := range []string{tools.SendDraft, tools.SendNoAsk} {
		if !strings.Contains(ts[n].Description, "later time") || !strings.Contains(ts[n].Description, tools.ScheduleDraft) {
			t.Fatalf("%s does not name the schedule tool for a later message: %s", n, ts[n].Description)
		}
	}
	if !strings.Contains(ts[tools.DraftMessage].Description, tools.ScheduleDraft) {
		t.Fatalf("wa_draft_message does not name the schedule tool: %s", ts[tools.DraftMessage].Description)
	}
	at := time.Now().Add(5 * time.Hour).UTC()
	res, err := g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "Dinner at 8?", "suggested_time": at.Format("2006-01-02 15:04")})
	if err != nil || res.IsError {
		t.Fatalf("draft: %v %s", err, text(res))
	}
	d := text(res)
	lines := dataLines(d)
	// the line names the way: this sender cannot hand messages to WhatsApp,
	// so Halyard's clock sends it (internal/approval/native.go)
	// (switched off, the line names no way, as before WhatsApp's own scheduling)
	want := l.T("day."+string(rune('0'+at.Weekday()))) + ", " + at.Format("2006-01-02, 15:04") + " (UTC, UTC+00:00)"
	if tools.NativeScheduling {
		want += " - " + l.T("chatlater.way.clock")
	}
	if lines["to"] != "Alice Example, +15550101" || lines["goes_out"] != want || !strings.Contains(d, tools.ScheduleDraft) ||
		strings.Contains(d, "does not fill in") || strings.Contains(d, tools.SendNoAsk) {
		t.Fatalf("draft answer (want goes_out %q): %s", want, d)
	}
	if len(g.open.opened()) != 0 {
		t.Fatalf("the window was opened: %v", g.open.opened())
	}
	res, _ = g.call(t, tools.SendDraft, map[string]any{"to": lines["to"], "message": "Dinner at 8?"})
	if s := text(res); !res.IsError || !strings.Contains(s, l.T("inchat.later.use_tool")) || dataLines(s)["goes_out"] != want {
		t.Fatalf("send_whatsapp_message: %s", s)
	}
	res, _ = g.call(t, tools.SendNoAsk, map[string]any{"to": lines["to"], "message": "Dinner at 8?"})
	if !res.IsError || !strings.Contains(text(res), "Send later") {
		t.Fatalf("without asking: %s", text(res))
	}
	// another time than the draft's: nothing is scheduled, the right values come back
	res, _ = g.call(t, tools.ScheduleDraft, map[string]any{"to": lines["to"], "message": "Dinner at 8?", "goes_out": "tomorrow"})
	if s := text(res); !res.IsError || dataLines(s)["goes_out"] != want || !strings.Contains(s, "Not scheduled") {
		t.Fatalf("another time: %s", s)
	}
	res, err = g.call(t, tools.ScheduleDraft, map[string]any{"to": lines["to"], "message": "Dinner at 8?", "goes_out": lines["goes_out"]})
	s := text(res)
	if err != nil || res.IsError || !strings.Contains(s, l.T("chatlater.scheduled", want)) || !strings.Contains(s, l.T("chatlater.scheduled_tail")) ||
		dataLines(s)["to"] != lines["to"] {
		t.Fatalf("schedule: %v %s", err, s)
	}
	if !strings.Contains(s, "on and awake (not asleep), signed in and online") || !strings.Contains(s, "Halyard's window") {
		t.Fatalf("the answer does not say what the computer needs or where it is changed: %s", s)
	}
	if g.send.count() != 0 {
		t.Fatal("sent at the press")
	}
	ls, err := g.m.ScheduleList(context.Background())
	if err != nil || len(ls) != 1 || ls[0].SendAt != at.Truncate(time.Minute).Unix() || ls[0].Place != approval.PlaceChatLater {
		t.Fatalf("scheduled: %+v %v", ls, err)
	}
	// the same call again: nothing more
	res, _ = g.call(t, tools.ScheduleDraft, map[string]any{"to": lines["to"], "message": "Dinner at 8?", "goes_out": lines["goes_out"]})
	if !res.IsError || !strings.Contains(text(res), l.T("chatlater.err.none")) {
		t.Fatalf("again: %s", text(res))
	}
	if ls, _ := g.m.ScheduleList(context.Background()); len(ls) != 1 {
		t.Fatalf("scheduled twice: %+v", ls)
	}
}

// schedule_whatsapp_message is offered exactly where send_whatsapp_message
// is, with the mark and the inputs to, message, goes_out.
func TestScheduleToolWhereSendIs(t *testing.T) {
	for _, on := range []bool{true, false} {
		g := startChat(t, "claude-code", "2.1.358", true)
		if !on {
			g.off(t)
		}
		ts := g.list(t)
		if (ts[tools.ScheduleDraft] != nil) != on || (ts[tools.SendDraft] != nil) != on {
			t.Fatalf("on %v: listed %v / %v", on, ts[tools.ScheduleDraft] != nil, ts[tools.SendDraft] != nil)
		}
		if on && ts[tools.ScheduleDraft].Meta[tools.ApprovalMark] != true {
			t.Fatalf("no mark: %v", ts[tools.ScheduleDraft].Meta)
		}
		if !on {
			if _, err := g.call(t, tools.ScheduleDraft, map[string]any{}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
				t.Fatalf("called while off: %v", err)
			}
		}
	}
	for _, c := range []struct{ name, version string }{{"claude-code", "2.1.357"}, {"Example AI", "2.1.358"}} {
		g := startChat(t, c.name, c.version, true)
		if g.list(t)[tools.ScheduleDraft] != nil {
			t.Fatalf("%+v: listed", c)
		}
		if _, err := g.call(t, tools.ScheduleDraft, map[string]any{}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Fatalf("%+v: called: %v", c, err)
		}
	}
}

// A draft the person wants later that waits in Halyard's window (here for
// its chat's name): the draft's answer and schedule_whatsapp_message's
// answer say the person presses Send later there, never only Send. Every
// such sentence names Send later.
func TestLaterDraftInTheWindowNamesSendLater(t *testing.T) {
	fakeDoor(t)
	oddName := func(o *approval.Options) {
		base := o.Resolve
		o.Resolve = func(ctx context.Context, to string) (approval.Recipient, error) {
			r, err := base(ctx, to)
			if err == nil {
				r.Name = "Alice (work)" // reads like one of Halyard's own lines: the window
			}
			return r, err
		}
	}
	g := startChat(t, "claude-code", "2.1.358", true, withList, inUTC, oddName)
	l := g.c.lang()
	at := time.Now().Add(5 * time.Hour).UTC()
	res, err := g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "Dinner at 8?", "suggested_time": at.Format("2006-01-02 15:04")})
	if err != nil || res.IsError {
		t.Fatalf("draft: %v %s", err, text(res))
	}
	if d := text(res); !strings.Contains(d, l.T("chatlater.window.name")) || strings.Contains(d, l.T("inchat.window.name")) {
		t.Fatalf("draft answer: %s", d)
	}
	res, _ = g.call(t, tools.ScheduleDraft, map[string]any{"to": "Alice (work), +15550101", "message": "Dinner at 8?", "goes_out": "tomorrow"})
	if s := text(res); !res.IsError || !strings.HasPrefix(s, l.T("chatlater.window.name")) {
		t.Fatalf("schedule_whatsapp_message: %s", s)
	}
	if g.send.count() != 0 {
		t.Fatal("sent")
	}
	if ls, _ := g.m.ScheduleList(context.Background()); len(ls) != 0 {
		t.Fatalf("scheduled: %+v", ls)
	}
	for _, why := range []string{"clock_change", "file", "edited", "text", "tag_everyone", "name", "not_readable", "no_number"} {
		if s := l.T(laterWindowKey(why)); !strings.Contains(s, "presses Send later") || strings.Contains(s, "presses Send.") {
			t.Fatalf("%s: %s", why, s)
		}
	}
	if s := l.T("chatlater.before_switch", "x", "x"); !strings.Contains(s, tools.ScheduleDraft) || strings.Contains(s, tools.SendDraft) {
		t.Fatalf("before_switch: %s", s)
	}
}

// With a client that can hand messages to WhatsApp, the goes_out line and
// the answer say that WhatsApp sends it by itself and the computer can be
// off then; when WhatsApp does not take it, the answer says so in a whole
// sentence and that it waits in Halyard's window.
func TestClaudeCodeSchedulesWithWhatsApp(t *testing.T) {
	if !tools.NativeScheduling {
		t.Skip("WhatsApp's own scheduling is switched off")
	}
	fakeDoor(t)
	n := &nativeRec{recSender: &recSender{}}
	g := startChat(t, "claude-code", "2.1.358", true, withList, inUTC, func(o *approval.Options) {
		o.Sender = func() approval.Sender { return n }
	})
	l := g.c.lang()
	schedule := func(msg string) (map[string]string, string, bool) {
		at := time.Now().Add(5 * time.Hour).UTC()
		res, err := g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": msg, "suggested_time": at.Format("2006-01-02 15:04")})
		if err != nil || res.IsError {
			t.Fatalf("draft: %v %s", err, msg)
		}
		lines := dataLines(text(res))
		res, _ = g.call(t, tools.ScheduleDraft, map[string]any{"to": lines["to"], "message": msg, "goes_out": lines["goes_out"]})
		return lines, text(res), res.IsError
	}
	lines, s, isErr := schedule("Dinner at 8?")
	if !strings.HasSuffix(lines["goes_out"], " - "+l.T("chatlater.way.whatsapp")) {
		t.Fatalf("goes_out: %q", lines["goes_out"])
	}
	if isErr || !strings.Contains(s, l.T("chatlater.scheduled_whatsapp", lines["goes_out"])) || !strings.Contains(s, l.T("chatlater.scheduled_tail_whatsapp")) ||
		strings.Contains(s, "must be on") {
		t.Fatalf("answer: %s", s)
	}
	if sc, _ := n.counts(); sc != 1 || n.count() != 0 {
		t.Fatalf("handed over %d, sent %d", sc, n.count())
	}
	n.answer(&approval.WARefused{Code: 419}, nil)
	if _, s, isErr := schedule("Lunch on Friday?"); !isErr || s != l.T("chatlater.err.handover_full") {
		t.Fatalf("refused: %s", s)
	}
}
