package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/approval"
	"halyard/internal/card"
	"halyard/internal/tools"
)

// laterCall calls the card's Send later tool and returns its
// structuredContent and the schedule proof in its _meta (nil: none).
func (g *cardRig) laterCall(t *testing.T, cs *mcp.ClientSession, args map[string]any) (map[string]any, map[string]any, *mcp.CallToolResult) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: card.ToolLater, Arguments: args})
	if err != nil {
		t.Fatalf("%v: %v", args["act"], err)
	}
	sc, _ := res.StructuredContent.(map[string]any)
	if sc == nil {
		t.Fatalf("%v without an outcome: %s", args["act"], text(res))
	}
	var proof map[string]any
	if m, ok := res.Meta[card.MetaKey].(map[string]any); ok {
		proof, _ = m["schedule"].(map[string]any)
	}
	return sc, proof, res
}

func cardShownOf(d cardData) map[string]any {
	return map[string]any{"recipient": d.To, "name": d.ToName, "text": d.Text, "file_sha256": ""}
}

// Send later on the card: the AI's suggestion only fills the picker; the
// press stores the message for that moment and sends nothing; the proof
// for Cancel, Change time and Send now is only in _meta, works from a second
// server process of the same app, and is lost with a reloaded card; nothing
// a model sees carries a one-time value or the text.
func TestCardSendLater(t *testing.T) {
	g := startCard(t, true, "")
	tl := g.tools(t)
	if b, _ := json.Marshal(tl[card.ToolLater].Meta); tl[card.ToolLater] == nil || !strings.Contains(string(b), `"visibility":["app"]`) {
		t.Fatalf("%s: %s", card.ToolLater, b)
	}
	if !strings.Contains(tl[tools.DraftMessage].Description, "Send later") || !strings.Contains(tl[tools.DraftMessage].Description, "suggested_time") {
		t.Fatalf("wa_draft_message does not say how a later message goes: %s", tl[tools.DraftMessage].Description)
	}
	soon := time.Now().Add(3 * time.Hour).Truncate(time.Minute)
	res, d := g.draft(t, map[string]any{"to": "Alice", "text": "Happy birthday!", "suggested_time": soon.Format("2006-01-02 15:04")})
	raw, _ := json.Marshal(res.Meta[card.MetaKey])
	var meta struct {
		Later   bool `json:"later"`
		Suggest *struct {
			At    int64 `json:"at"`
			Local struct {
				Date, Time string
			} `json:"local"`
		} `json:"suggest"`
	}
	_ = json.Unmarshal(raw, &meta)
	if !meta.Later || meta.Suggest == nil || meta.Suggest.At != soon.Unix() || meta.Suggest.Local.Time != soon.Format("15:04") {
		t.Fatalf("suggestion on the card: %s", raw)
	}
	if !strings.Contains(text(res), "Send later on the card") || strings.Contains(text(res), d.Token) || strings.Contains(text(res), "Happy birthday") {
		t.Fatalf("model text: %s", text(res))
	}
	// time: a day and time read in the computer's zone, nothing made
	sc, proof, _ := g.laterCall(t, g.cs, map[string]any{"act": "time", "date": soon.Format("2006-01-02"), "time": soon.Format("15:04")})
	ch, _ := sc["choices"].([]any)
	if sc["outcome"] != "resolved" || len(ch) == 0 || proof != nil {
		t.Fatalf("time: %v", sc)
	}
	if sc, _, _ := g.laterCall(t, g.cs, map[string]any{"act": "time", "date": "tomorrow", "time": "9"}); sc["outcome"] != "bad_time" {
		t.Fatalf("bad time: %v", sc)
	}
	at := soon.Unix()
	// a guessed value, a moment not the one shown, what the card did not show
	for _, bad := range []map[string]any{
		{"act": "set", "draft_id": d.DraftID, "hash": d.Hash, "token": "guessed", "at": at, "shown": cardShownOf(d)},
		{"act": "set", "draft_id": d.DraftID, "hash": d.Hash, "token": d.Token, "at": time.Now().Add(30 * 24 * time.Hour).Unix(), "shown": cardShownOf(d)},
		{"act": "set", "draft_id": d.DraftID, "hash": d.Hash, "token": d.Token, "at": at, "shown": map[string]any{"recipient": d.To, "name": d.ToName, "text": "else", "file_sha256": ""}},
	} {
		if sc, proof, _ := g.laterCall(t, g.cs, bad); sc["outcome"] == "scheduled" || proof != nil {
			t.Fatalf("%v: %v", bad, sc)
		}
	}
	sc, proof, res = g.laterCall(t, g.cs, map[string]any{"act": "set", "draft_id": d.DraftID, "hash": d.Hash, "token": d.Token, "at": at, "shown": cardShownOf(d)})
	if sc["outcome"] != "scheduled" || proof == nil || proof["token"] == "" || proof["id"] != sc["schedule"] || res.IsError {
		t.Fatalf("set: %v %v", sc, proof)
	}
	if b, _ := json.Marshal(sc); strings.Contains(string(b), proof["token"].(string)) || strings.Contains(text(res), proof["token"].(string)) {
		t.Fatalf("the value outside _meta: %s", b)
	}
	if g.send.count() != 0 {
		t.Fatal("sent at the press")
	}
	// the draft can no longer be sent now as well
	if sc := g.press(t, card.ToolSend, d); sc["outcome"] == "sent" || g.send.count() != 0 {
		t.Fatalf("Send after Send later: %v", sc)
	}
	// a card shown again learns the state and the moment, never the value
	st, err := g.call(t, card.ToolState, map[string]any{"draft_id": d.DraftID})
	stc, _ := st.StructuredContent.(map[string]any)
	if err != nil || stc["state"] != "scheduled" || stc["schedule"] != sc["schedule"] || stc["local"] == nil || st.Meta[card.MetaKey] != nil {
		t.Fatalf("state: %v %v", err, st.StructuredContent)
	}
	// wa_draft_status names it by draft and time, without the text
	ds, err := g.call(t, tools.DraftStatus, map[string]any{})
	if err != nil || !strings.Contains(text(ds), d.DraftID) || !strings.Contains(text(ds), sc["schedule"].(string)) || strings.Contains(text(ds), "Happy birthday") {
		t.Fatalf("status: %v %s", err, text(ds))
	}
	// Change time from a second server process of the same app
	cs2 := g.connect(t, true, "", "Example AI")
	id, hash, tok := proof["id"].(string), proof["hash"].(string), proof["token"].(string)
	later := soon.Add(time.Hour).Unix()
	sc2, proof2, _ := g.laterCall(t, cs2, map[string]any{"act": "move", "schedule_id": id, "hash": hash, "token": tok, "at": later, "shown": cardShownOf(d)})
	if sc2["outcome"] != "scheduled" || proof2 == nil || proof2["id"] == id || fmt.Sprint(sc2["at"]) != fmt.Sprint(later) {
		t.Fatalf("move: %v %v", sc2, proof2)
	}
	// the old proof no longer acts; a reloaded card (no value) cannot either
	if sc, _, _ := g.laterCall(t, g.cs, map[string]any{"act": "cancel", "schedule_id": id, "hash": hash, "token": tok}); sc["outcome"] == "cancelled" {
		t.Fatalf("old proof: %v", sc)
	}
	id2, hash2, tok2 := proof2["id"].(string), proof2["hash"].(string), proof2["token"].(string)
	if sc, _, _ := g.laterCall(t, g.cs, map[string]any{"act": "cancel", "schedule_id": id2, "hash": hash2}); sc["outcome"] != "not_this_view" {
		t.Fatalf("no value: %v", sc)
	}
	if sc, _, _ := g.laterCall(t, g.cs, map[string]any{"act": "cancel", "schedule_id": id2, "hash": hash2, "token": tok2}); sc["outcome"] != "cancelled" {
		t.Fatalf("cancel: %v", sc)
	}
	if g.send.count() != 0 {
		t.Fatal("sent")
	}
	// Send now: made a draft again and pressed with every check of Send, once
	_, e := g.draft(t, map[string]any{"to": "Alice", "text": "See you at 6."})
	sc, proof, _ = g.laterCall(t, g.cs, map[string]any{"act": "set", "draft_id": e.DraftID, "hash": e.Hash, "token": e.Token, "at": at, "shown": cardShownOf(e)})
	if sc["outcome"] != "scheduled" {
		t.Fatalf("set: %v", sc)
	}
	nowArgs := map[string]any{"act": "now", "schedule_id": proof["id"], "hash": proof["hash"], "token": proof["token"], "shown": map[string]any{"recipient": e.To, "name": e.ToName, "text": "something else", "file_sha256": ""}}
	if sc, _, _ := g.laterCall(t, cs2, nowArgs); sc["outcome"] != "shown_changed" || g.send.count() != 0 {
		t.Fatalf("Send now with what the card did not show: %v", sc)
	}
	nowArgs["shown"] = cardShownOf(e)
	sc, _, _ = g.laterCall(t, cs2, nowArgs)
	if sc["outcome"] != "sent" || g.send.count() != 1 || g.send.sent[0].Text != "See you at 6." {
		t.Fatalf("Send now: %v, sent %d", sc, g.send.count())
	}
	if sc, _, _ := g.laterCall(t, g.cs, nowArgs); sc["outcome"] == "sent" || g.send.count() != 1 {
		t.Fatalf("Send now twice: %v", sc)
	}
	// a bad suggestion is ignored, never an error for the draft
	res, f := g.draft(t, map[string]any{"to": "Alice", "text": "later", "suggested_time": "next week sometime"})
	raw, _ = json.Marshal(res.Meta[card.MetaKey])
	if f.Token == "" || strings.Contains(string(raw), `"suggest"`) || !strings.Contains(string(raw), `"later":true`) || !strings.Contains(text(res), "not used") {
		t.Fatalf("bad suggestion: %s %s", raw, text(res))
	}
}

// WhatsApp's own scheduling on the card (internal/approval/native.go): each
// moment says its way before the press; the press goes on only for the way
// the card showed; WhatsApp's answer at the press, and its answers to taking
// the message back (Cancel, Change time), come back as codes the card says
// in plain words. Nothing is sent now.
func TestCardSendLaterWhatsApp(t *testing.T) {
	if !tools.NativeScheduling {
		t.Skip("WhatsApp's own scheduling is switched off")
	}
	g := startCard(t, true, "")
	n := &nativeRec{recSender: g.send}
	g.native.Store(n)
	soon := time.Now().Add(3 * time.Hour).Truncate(time.Minute)
	at := soon.Unix()
	_, d := g.draft(t, map[string]any{"to": "Alice", "text": "Happy birthday!"})
	wayAt := func(args map[string]any, when time.Time) any {
		t.Helper()
		args["act"], args["date"], args["time"] = "time", when.Format("2006-01-02"), when.Format("15:04")
		sc, _, _ := g.laterCall(t, g.cs, args)
		ch, _ := sc["choices"].([]any)
		if sc["outcome"] != "resolved" || len(ch) == 0 {
			t.Fatalf("time: %v", sc)
		}
		return ch[0].(map[string]any)["way"]
	}
	// before the press: the way for this draft at each moment; none without one
	if w := wayAt(map[string]any{"draft_id": d.DraftID}, soon); w != "whatsapp" {
		t.Fatalf("way in 3 hours: %v", w)
	}
	if w := wayAt(map[string]any{"draft_id": d.DraftID}, time.Now().Add(5*time.Minute)); w != "clock" {
		t.Fatalf("way in 5 minutes (too close for WhatsApp): %v", w)
	}
	if w := wayAt(map[string]any{}, soon); w != nil {
		t.Fatalf("way without a draft: %v", w)
	}
	// the card showed Halyard's clock, or named no way (a halyard-mcp from
	// before WhatsApp's own scheduling, whose card said the computer must be
	// on): Halyard's clock takes it, as shown; WhatsApp's way is taken only
	// when the card named it (review of job 108, M1)
	for _, shown := range []any{"clock", nil} {
		_, c := g.draft(t, map[string]any{"to": "Alice", "text": fmt.Sprintf("Shown %v", shown)})
		args := map[string]any{"act": "set", "draft_id": c.DraftID, "hash": c.Hash, "token": c.Token, "at": at, "shown": cardShownOf(c)}
		if shown != nil {
			args["way"] = shown
		}
		sc, proof, _ := g.laterCall(t, g.cs, args)
		if sc["outcome"] != "scheduled" || sc["way"] != "clock" || fmt.Sprint(sc["at"]) != fmt.Sprint(at) || proof == nil || proof["way"] != "clock" {
			t.Fatalf("set showing %v: %v %v", shown, sc, proof)
		}
		if sc, _, _ := g.laterCall(t, g.cs, map[string]any{"act": "cancel", "schedule_id": proof["id"], "hash": proof["hash"], "token": proof["token"]}); sc["outcome"] != "cancelled" || sc["detail"] != nil {
			t.Fatalf("cancel of the clock's: %v", sc)
		}
	}
	if s, _ := n.counts(); s != 0 {
		t.Fatal("handed over without the way the card showed")
	}
	sc, proof, _ := g.laterCall(t, g.cs, map[string]any{"act": "set", "draft_id": d.DraftID, "hash": d.Hash, "token": d.Token, "at": at, "way": "whatsapp", "shown": cardShownOf(d)})
	if sc["outcome"] != "scheduled" || sc["way"] != "whatsapp" || proof == nil || proof["way"] != "whatsapp" {
		t.Fatalf("set: %v %v", sc, proof)
	}
	if s, _ := n.counts(); s != 1 || g.send.count() != 0 {
		t.Fatalf("handed over %d, sent %d", s, g.send.count())
	}
	// a card shown again: WhatsApp holds it, and the card knows the way
	st, err := g.call(t, card.ToolState, map[string]any{"draft_id": d.DraftID})
	stc, _ := st.StructuredContent.(map[string]any)
	if err != nil || stc["state"] != "with_whatsapp" || stc["way"] != "whatsapp" || stc["local"] == nil {
		t.Fatalf("state: %v %v", err, st.StructuredContent)
	}
	id, hash, tok := proof["id"].(string), proof["hash"].(string), proof["token"].(string)
	// WhatsApp does not give it back: it still goes out, and the card says why
	for _, c := range []struct {
		err             error
		outcome, detail string
	}{
		{&approval.WARefused{Code: 500}, "kept", "kept_refused"},
		{fmt.Errorf("%w (test)", approval.ErrOffline), "kept", "kept_offline"},
		{errors.New("no answer (test)"), "not_known", ""},
	} {
		n.answer(nil, c.err)
		sc, _, _ := g.laterCall(t, g.cs, map[string]any{"act": "cancel", "schedule_id": id, "hash": hash, "token": tok})
		if sc["outcome"] != c.outcome || (c.detail != "" && sc["detail"] != c.detail) {
			t.Fatalf("cancel with %v: %v", c.err, sc)
		}
	}
	// Change time while taking back is not proven (approval's
	// takeBackProven): refused as a code before anything is asked of
	// WhatsApp, so the message cannot arrive twice; it stays with WhatsApp
	n.answer(nil, nil)
	later := soon.Add(time.Hour).Unix()
	moveArgs := map[string]any{"act": "move", "schedule_id": id, "hash": hash, "token": tok, "at": later, "way": "whatsapp", "shown": cardShownOf(d)}
	_, u0 := n.counts()
	if sc, proof, _ := g.laterCall(t, g.cs, moveArgs); sc["outcome"] != "send_now_held" || proof != nil {
		t.Fatalf("move while not proven: %v", sc)
	}
	if st, _ := g.call(t, card.ToolState, map[string]any{"draft_id": d.DraftID}); st.StructuredContent.(map[string]any)["state"] != "with_whatsapp" {
		t.Fatalf("after a refused change: %v", st.StructuredContent)
	}
	if s, u := n.counts(); s != 1 || u != u0 {
		t.Fatalf("handed over %d, taken back %d (was %d)", s, u, u0)
	}
	// WhatsApp held it: the card is told that WhatsApp accepted the request
	if sc, _, _ := g.laterCall(t, g.cs, map[string]any{"act": "cancel", "schedule_id": id, "hash": hash, "token": tok}); sc["outcome"] != "cancelled" || sc["detail"] != "take_back_accepted" {
		t.Fatalf("cancel: %v", sc)
	}
	// WhatsApp does not take it at the press, or its answer is not known:
	// stored all the same (Halyard's window has it), never an error code
	for _, c := range []struct {
		err             error
		outcome, detail string
	}{
		{&approval.WARefused{Code: 419}, "not_sent", "wa_full"},
		{&approval.WARefused{Code: 500}, "not_sent", "wa_refused"},
		{fmt.Errorf("%w (test)", approval.ErrOffline), "not_sent", "offline"},
		{errors.New("no answer (test)"), "unknown", "no_answer"},
	} {
		n.answer(c.err, nil)
		_, e := g.draft(t, map[string]any{"to": "Alice", "text": "See you at 6, " + c.detail + "."})
		sc, proof, _ := g.laterCall(t, g.cs, map[string]any{"act": "set", "draft_id": e.DraftID, "hash": e.Hash, "token": e.Token, "at": at, "way": "whatsapp", "shown": cardShownOf(e)})
		if sc["outcome"] != c.outcome || sc["detail"] != c.detail || sc["way"] != "whatsapp" || sc["schedule"] == nil || sc["local"] == nil || proof != nil {
			t.Fatalf("set with %v: %v %v", c.err, sc, proof)
		}
		st, _ := g.call(t, card.ToolState, map[string]any{"draft_id": e.DraftID})
		if stc, _ := st.StructuredContent.(map[string]any); stc["state"] != c.outcome || stc["reason"] != c.detail || stc["way"] != "whatsapp" {
			t.Fatalf("state with %v: %v", c.err, stc)
		}
	}
	if g.send.count() != 0 {
		t.Fatal("sent")
	}
}

// The words later.go knows a refusal by are still the daemon's, with the
// daemon's own codes.
func TestNativeCodesAreTheDaemons(t *testing.T) {
	errs := []error{approval.ErrNativeTooClose, approval.ErrHandingOver, approval.ErrTakeBackOffline, approval.ErrTakeBackRefused,
		approval.ErrTakeBackUnknown, approval.ErrTakeBackAccount, approval.ErrChangeTakenBack}
	if len(errs) != len(nativeCodes) {
		t.Fatalf("%d codes for %d errors", len(nativeCodes), len(errs))
	}
	for _, err := range errs {
		if c := nativeCode(err.Error()); c == "" || c != approval.ReasonCode(err) {
			t.Errorf("%q: %q, the daemon says %q", err, c, approval.ReasonCode(err))
		}
	}
}

// A client that shows no card never gets the Send later tool.
func TestCardSendLaterNotForOtherClients(t *testing.T) {
	g := startCard(t, false, "")
	if g.tools(t)[card.ToolLater] != nil {
		t.Fatal("listed without a card")
	}
	if _, err := g.call(t, card.ToolLater, map[string]any{"act": "time", "date": "2027-01-01", "time": "09:00"}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Fatalf("called without a card: %v", err)
	}
}

// In Claude Code there is no card: a draft the person wants later gets no
// lines for a send tool (only schedule_whatsapp_message's, chatlater_test.go),
// and both send tools refuse it; send_whatsapp_message names the schedule
// tool, the tool that sends without asking names Send later; nothing is sent.
func TestClaudeCodeNeverSendsALaterDraft(t *testing.T) {
	fakeDoor(t)
	g := startChat(t, "claude-code", "2.1.358", true, withList)
	g.noAskOn(t)
	l := g.c.lang()
	ts := g.list(t)
	for _, n := range []string{tools.SendDraft, tools.SendNoAsk} {
		if !strings.Contains(ts[n].Description, "later time") {
			t.Fatalf("%s does not say it never sends a later message: %s", n, ts[n].Description)
		}
	}
	when := time.Now().Add(5 * time.Hour).Format("2006-01-02 15:04")
	res, err := g.call(t, tools.DraftMessage, map[string]any{"to": "Alice", "text": "Dinner at 8?", "suggested_time": when})
	if err != nil || res.IsError {
		t.Fatalf("draft: %v %s", err, text(res))
	}
	d := text(res)
	if strings.Contains(d, "call send_whatsapp_message now") || strings.Contains(d, tools.SendNoAsk) || !strings.Contains(d, tools.ScheduleDraft) {
		t.Fatalf("draft answer: %s", d)
	}
	res, _ = g.call(t, tools.SendDraft, map[string]any{"to": "Alice Example, +15550101", "message": "Dinner at 8?"})
	if !res.IsError || !strings.Contains(text(res), l.T("inchat.later.use_tool")) {
		t.Fatalf("send_whatsapp_message: %s", text(res))
	}
	res, _ = g.call(t, tools.SendNoAsk, map[string]any{"to": "Alice Example, +15550101", "message": "Dinner at 8?"})
	if !res.IsError || !strings.Contains(text(res), "Send later in Halyard's window") {
		t.Fatalf("without asking: %s", text(res))
	}
	if g.send.count() != 0 {
		t.Fatal("sent")
	}
}

// The card showed WhatsApp's way and the press came later, when under 11
// minutes are left (approval TestNativeShownWayAtThePress has the minutes
// before, when it is still WhatsApp's): nothing is stored or handed over, the answer names Halyard's
// clock (whose line says the computer must be on), and only a new press on
// that way stores it. Never moved to the clock unasked.
func TestCardWhatsAppWayAtALatePress(t *testing.T) {
	g := startCard(t, true, "")
	n := &nativeRec{recSender: g.send}
	g.native.Store(n)
	now := time.Now().Unix()
	press := func(d cardData, at int64, way string) (map[string]any, map[string]any) {
		sc, proof, _ := g.laterCall(t, g.cs, map[string]any{"act": "set", "draft_id": d.DraftID, "hash": d.Hash, "token": d.Token, "at": at,
			"way": way, "shown": cardShownOf(d)})
		return sc, proof
	}
	// under 11 minutes ahead: nothing stored, the clock's way named
	_, d2 := g.draft(t, map[string]any{"to": "Alice", "text": "Five minutes late"})
	at2 := (now/60 + 11) * 60 // a whole minute 10 to 11 minutes ahead
	if at2-now >= 11*60 {
		at2 -= 60
	}
	sc, proof := press(d2, at2, "whatsapp")
	if sc["outcome"] != "way_changed" || sc["way"] != "clock" || proof != nil {
		t.Fatalf("under 11 minutes left: %v", sc)
	}
	if l, err := g.m.ScheduleList(context.Background()); err != nil || len(l) != 0 {
		t.Fatalf("stored: %v %v", l, err)
	}
	if s, _ := n.counts(); s != 0 || g.send.count() != 0 {
		t.Fatalf("handed over %d, sent %d", s, g.send.count())
	}
	// the new press on Halyard's clock, as the card then shows it
	if sc, proof := press(d2, at2, "clock"); sc["outcome"] != "scheduled" || sc["way"] != "clock" || proof == nil {
		t.Fatalf("clock: %v", sc)
	}
}
