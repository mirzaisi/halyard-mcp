package appshell

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"halyard/internal/approval"
	"halyard/internal/ipc"
)

// Send later in the window, through the real daemon on its pipe: the page
// reads a day and time, schedules the draft it showed, sees it in the list
// and in the state, gives it a new time, sends it now (once) or cancels it;
// the page never gets a one-time value, and a page that names another hash
// does nothing.
func TestSendLaterInTheWindow(t *testing.T) {
	e := newTestEnv(t)
	sh, _ := newShell(e)
	startDaemon(t, e, sh)
	id := e.draft("Dinner at 8?")
	d := okData(t, page(t, sh, "draft", map[string]string{"id": id}))
	hash, _ := d["hash"].(string)

	// a day and a time in the computer's zone, as a moment
	day := time.Now().Add(26 * time.Hour)
	r := okData(t, page(t, sh, "scheduleResolve", map[string]string{"date": day.Format("2006-01-02"), "time": "09:30", "id": id}))
	ch, _ := r["choices"].([]any)
	if len(ch) == 0 {
		t.Fatalf("resolve: %v", r)
	}
	c0 := ch[0].(map[string]any)
	if lt := c0["local"].(map[string]any); lt["time"] != "09:30" && r["gap"] != true {
		t.Fatalf("resolve: %v", r)
	}

	// asked for this draft: a text to a person at a whole minute a day ahead
	// is handed to WhatsApp (Halyard's clock with the switch off)
	if (c0["way"] == "whatsapp") != approval.NativeScheduling || c0["way"] == nil {
		t.Fatalf("way of a text a day ahead: %v", r)
	}
	if r := okData(t, page(t, sh, "scheduleResolve", map[string]any{"date": day.Format("2006-01-02"), "time": "09:30", "id": id, "clock": true})); r["choices"].([]any)[0].(map[string]any)["way"] != "clock" {
		t.Fatalf("Halyard's clock asked for: %v", r)
	}
	if r := okData(t, page(t, sh, "scheduleResolve", map[string]string{"date": day.Format("2006-01-02"), "time": "09:30"})); r["choices"].([]any)[0].(map[string]any)["way"] != nil {
		t.Fatalf("a way without a message: %v", r)
	}

	// half past a minute: Halyard's clock (WhatsApp takes whole minutes only)
	at := (time.Now().Add(10*time.Minute).Unix()/60*60 + 90) * 1000
	if res := okData(t, page(t, sh, "scheduleSet", map[string]any{"id": id, "hash": strings.Repeat("0", 64), "at": at, "way": "clock"})); res["ok"] == true || res["reason"] != "changed" {
		t.Fatalf("another hash: %v", res)
	}
	if res := okData(t, page(t, sh, "scheduleSet", map[string]any{"id": id, "hash": hash, "at": time.Now().Add(-time.Minute).Unix() * 1000, "way": "clock"})); res["ok"] == true || res["reason"] != "sched_too_close" {
		t.Fatalf("passed: %v", res)
	}
	// a press names the way it showed: none, or another one, presses nothing
	if r := page(t, sh, "scheduleSet", map[string]any{"id": id, "hash": hash, "at": at}); r.OK || r.Error.Code != codeInvalid {
		t.Fatalf("no way: %+v", r)
	}
	if res := okData(t, page(t, sh, "scheduleSet", map[string]any{"id": id, "hash": hash, "at": at, "way": "whatsapp"})); res["ok"] == true || res["reason"] != "way_changed" || res["way"] != "clock" {
		t.Fatalf("another way: %v", res)
	}
	res := okData(t, page(t, sh, "scheduleSet", map[string]any{"id": id, "hash": hash, "at": at, "way": "clock"}))
	if res["ok"] != true || res["outcome"] != "scheduled" || res["at"] != float64(at) || res["way"] != "clock" {
		t.Fatalf("schedule: %v", res)
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), "token") {
		t.Fatalf("the page got a one-time value: %s", raw)
	}
	// the draft is no longer waiting; a press on it sends nothing
	if res := okData(t, page(t, sh, "send", map[string]string{"id": id, "hash": hash})); res["ok"] == true {
		t.Fatalf("send after scheduling: %v", res)
	}
	list := pageList(t, page(t, sh, "scheduled", nil))
	if len(list) != 1 || list[0]["state"] != "scheduled" || list[0]["at"] != float64(at) || list[0]["needs"] != false || list[0]["way"] != "clock" {
		t.Fatalf("list: %v", list)
	}
	msg := list[0]["message"].(map[string]any)
	if msg["text"] != "Dinner at 8?" || list[0]["local"].(map[string]any)["offset"] == "" {
		t.Fatalf("listed message: %v", list[0])
	}
	raw, _ = json.Marshal(list)
	if strings.Contains(string(raw), "token") {
		t.Fatalf("the list carries a one-time value: %s", raw)
	}
	st := okData(t, page(t, sh, "state", nil))
	if sc := st["scheduled"].(map[string]any); sc["waiting"] != float64(1) || sc["needs"] != float64(0) {
		t.Fatalf("state: %v", st["scheduled"])
	}

	// a new time: the old one ends, the new one is listed
	sid, shash := list[0]["id"].(string), list[0]["hash"].(string)
	at2 := at + 3600_000
	if res := okData(t, page(t, sh, "scheduleChange", map[string]any{"id": sid, "hash": strings.Repeat("0", 64), "at": at2, "way": "clock"})); res["ok"] == true {
		t.Fatalf("new time with another hash: %v", res)
	}
	res = okData(t, page(t, sh, "scheduleChange", map[string]any{"id": sid, "hash": shash, "at": at2, "way": "clock"}))
	if res["ok"] != true || res["id"] == sid {
		t.Fatalf("change: %v", res)
	}
	list = pageList(t, page(t, sh, "scheduled", nil))
	if len(list) != 1 || list[0]["id"] != res["id"] || list[0]["at"] != float64(at2) {
		t.Fatalf("list after the change: %v", list)
	}

	// Send now: once, with the checks of Send
	if res := okData(t, page(t, sh, "scheduleSendNow", map[string]any{"id": list[0]["id"], "hash": shash})); res["ok"] == true {
		t.Fatalf("send now with the old hash: %v", res)
	}
	res = okData(t, page(t, sh, "scheduleSendNow", map[string]any{"id": list[0]["id"], "hash": list[0]["hash"]}))
	if res["ok"] != true || res["outcome"] != "sent" {
		t.Fatalf("send now: %v", res)
	}
	if n := e.sent(); n != 1 {
		t.Fatalf("sent %d", n)
	}
	if list := pageList(t, page(t, sh, "scheduled", nil)); len(list) != 0 {
		t.Fatalf("still listed: %v", list)
	}

	// Cancel: at once, and a second says it is gone
	id2 := e.draft("Lunch on Friday?")
	d2 := okData(t, page(t, sh, "draft", map[string]string{"id": id2}))
	res = okData(t, page(t, sh, "scheduleSet", map[string]any{"id": id2, "hash": d2["hash"], "at": at, "way": "clock"}))
	if res["ok"] != true {
		t.Fatalf("schedule 2: %v", res)
	}
	if res := okData(t, page(t, sh, "scheduleCancel", map[string]any{"id": res["id"]})); res["ok"] != true || res["outcome"] != "cancelled" {
		t.Fatalf("cancel: %v", res)
	}
	if res := okData(t, page(t, sh, "scheduleCancel", map[string]any{"id": res["id"]})); res["ok"] == true || res["reason"] != "sched_gone" {
		t.Fatalf("second cancel: %v", res)
	}
	if n := e.sent(); n != 1 {
		t.Fatalf("sent %d", n)
	}
}

// A text to a person at a whole minute well ahead is handed to WhatsApp: the
// press names that way, the list shows it as held by WhatsApp, a new time
// with "Use Halyard's clock" moves it to Halyard's clock (WhatsApp gives it
// back first), and Cancel of one WhatsApp holds is done once WhatsApp gave it
// back. Nothing is sent now.
func TestSendLaterHandedToWhatsApp(t *testing.T) {
	if !approval.NativeScheduling {
		t.Skip("WhatsApp's own scheduling is switched off")
	}
	e := newTestEnv(t)
	sh, _ := newShell(e)
	startDaemon(t, e, sh)
	id := e.draft("Tea on Sunday?")
	d := okData(t, page(t, sh, "draft", map[string]string{"id": id}))
	hash, _ := d["hash"].(string)
	at := (time.Now().Unix()/60*60 + 30*60) * 1000

	// the page showed Halyard's clock for that moment (offline when it
	// asked, say): the clock takes it, as shown; WhatsApp's way is taken only
	// when the page named it (review of job 108, M1)
	cid := e.draft("Coffee on Monday?")
	cd := okData(t, page(t, sh, "draft", map[string]string{"id": cid}))
	chash, _ := cd["hash"].(string)
	if res := okData(t, page(t, sh, "scheduleSet", map[string]any{"id": cid, "hash": chash, "at": at, "way": "clock"})); res["ok"] != true || res["way"] != "clock" {
		t.Fatalf("the clock shown: %v", res)
	}
	clockID := ""
	for _, x := range pageList(t, page(t, sh, "scheduled", nil)) {
		if x["way"] == "clock" {
			clockID, _ = x["id"].(string)
		}
	}
	if clockID == "" {
		t.Fatal("the clock's message is not listed")
	}
	if res := okData(t, page(t, sh, "scheduleCancel", map[string]any{"id": clockID})); res["ok"] != true {
		t.Fatalf("cancel of the clock's: %v", res)
	}
	res := okData(t, page(t, sh, "scheduleSet", map[string]any{"id": id, "hash": hash, "at": at, "way": "whatsapp"}))
	if res["ok"] != true || res["outcome"] != "scheduled" || res["way"] != "whatsapp" || res["at"] != float64(at) {
		t.Fatalf("handed to WhatsApp: %v", res)
	}
	list := pageList(t, page(t, sh, "scheduled", nil))
	if len(list) != 1 || list[0]["state"] != "with_whatsapp" || list[0]["way"] != "whatsapp" || list[0]["needs"] != false {
		t.Fatalf("list: %v", list)
	}
	if sc := okData(t, page(t, sh, "state", nil))["scheduled"].(map[string]any); sc["waiting"] != float64(1) || sc["needs"] != float64(0) {
		t.Fatalf("state: %v", sc)
	}
	sid, shash := list[0]["id"].(string), list[0]["hash"].(string)
	r := okData(t, page(t, sh, "scheduleResolve", map[string]any{"date": time.UnixMilli(at).Format("2006-01-02"), "time": time.UnixMilli(at).Format("15:04"), "schedule": sid}))
	if c := r["choices"].([]any); len(c) == 0 || c[0].(map[string]any)["way"] != "whatsapp" {
		t.Fatalf("resolve for the stored one: %v", r)
	}

	// "Use Halyard's clock": only with the clock shown
	at2 := at + 3600_000
	if r := page(t, sh, "scheduleChange", map[string]any{"id": sid, "hash": shash, "at": at2, "way": "whatsapp", "clock": true}); r.OK || r.Error.Code != codeInvalid {
		t.Fatalf("clock asked, WhatsApp's way shown: %+v", r)
	}
	// while taking back is not proven (the daemon's takeBackProven false), a
	// new time or Send now for one WhatsApp holds is refused in one sentence,
	// and it stays with WhatsApp
	for _, r := range []map[string]any{
		okData(t, page(t, sh, "scheduleChange", map[string]any{"id": sid, "hash": shash, "at": at2, "way": "clock", "clock": true})),
		okData(t, page(t, sh, "scheduleChange", map[string]any{"id": sid, "hash": shash, "at": at2, "way": "whatsapp"})),
		okData(t, page(t, sh, "scheduleSendNow", map[string]any{"id": sid, "hash": shash})),
	} {
		if r["ok"] == true || r["reason"] != "send_now_held" {
			t.Fatalf("held: %v", r)
		}
	}
	list = pageList(t, page(t, sh, "scheduled", nil))
	if len(list) != 1 || list[0]["state"] != "with_whatsapp" || list[0]["id"] != sid {
		t.Fatalf("list after the refusals: %v", list)
	}
	// WhatsApp held it: the page is told that WhatsApp accepted the request
	// to take it back
	if res := okData(t, page(t, sh, "scheduleCancel", map[string]any{"id": sid})); res["ok"] != true || res["outcome"] != "cancelled" || res["reason"] != "take_back_accepted" {
		t.Fatalf("cancel: %v", res)
	}
	if list := pageList(t, page(t, sh, "scheduled", nil)); len(list) != 0 {
		t.Fatalf("still listed: %v", list)
	}
	if n := e.sent(); n != 0 {
		t.Fatalf("sent %d", n)
	}
}

// The answers of WhatsApp's way reach the page as what they are: a message
// WhatsApp did not clearly take is under Scheduled (not an error), a press
// that failed says why with a code, and Cancel of one WhatsApp still holds
// says that it still goes out. The daemon's own wording never reaches it.
func TestSendLaterAnswersOfWhatsAppsWay(t *testing.T) {
	const at = int64(1_900_000_020)
	var mu sync.Mutex
	var prepWay, approve, cancel string
	var prepares []map[string]any
	approves := 0
	addr := rawPipe(t, func(r ipc.Request) string {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "schedule.prepare":
			var in map[string]any
			_ = json.Unmarshal(r.Params, &in)
			prepares = append(prepares, in)
			b, _ := json.Marshal(laterView{view: view{ID: "l1", Kind: kindSendLater, Hash: strings.Repeat("cd", 32), Token: "made-up-one-time-value"}, SendAt: at, Way: prepWay})
			return answerText(r.ID, string(b), false)
		case "action.approve":
			approves++
			return answerText(r.ID, approve, false)
		case "schedule.cancel":
			return answerText(r.ID, cancel, false)
		}
		return answerText(r.ID, "[]", false)
	})
	sh := &Shell{Pipe: addr}
	t.Cleanup(sh.Close)
	change := func(way string, clock bool) map[string]any {
		return okData(t, page(t, sh, "scheduleChange", map[string]any{"id": "s1", "hash": strings.Repeat("ab", 32), "at": at * 1000, "way": way, "clock": clock}))
	}
	set := func(pw, ap string) {
		mu.Lock()
		prepWay, approve = pw, ap
		mu.Unlock()
	}
	detail := func(err error) string { b, _ := json.Marshal(err.Error()); return string(b) }

	for _, c := range []struct {
		name, prep, approve, way string
		ok                       bool
		outcome, detail, reason  string
	}{
		{"taken", "whatsapp", `{"action":"l2","state":"scheduled","at":1900000020,"way":"whatsapp"}`, "whatsapp", true, "scheduled", "", ""},
		{"refused", "whatsapp", `{"action":"l2","state":"not_sent","detail":"wa_refused","at":1900000020,"way":"whatsapp"}`, "whatsapp", true, "not_sent", "wa_refused", ""},
		{"full", "whatsapp", `{"action":"l2","state":"not_sent","detail":"wa_full","at":1900000020,"way":"whatsapp"}`, "whatsapp", true, "not_sent", "wa_full", ""},
		{"not known", "whatsapp", `{"action":"l2","state":"unknown","detail":"no_answer","at":1900000020,"way":"whatsapp"}`, "whatsapp", true, "unknown", "no_answer", ""},
		{"odd detail", "whatsapp", `{"action":"l2","state":"not_sent","detail":"C:\\secret","at":1900000020,"way":"whatsapp"}`, "whatsapp", true, "not_sent", "", ""},
		{"clock not sent", "", `{"action":"l2","state":"not_sent","at":1900000020}`, "clock", false, "", "", ""},
		{"too close", "whatsapp", `{"action":"l2","state":"failed","detail":` + detail(approval.ErrNativeTooClose) + `,"way":"whatsapp"}`, "whatsapp", false, "", "", "native_too_close"},
		{"kept offline", "whatsapp", `{"action":"l2","state":"failed","detail":` + detail(approval.ErrTakeBackOffline) + `,"way":"whatsapp"}`, "whatsapp", false, "", "", "kept_offline"},
		{"not known back", "clock", `{"action":"l2","state":"failed","detail":` + detail(approval.ErrTakeBackUnknown) + `,"way":"clock"}`, "clock", false, "", "", "not_known"},
	} {
		set(c.prep, c.approve)
		res := change(c.way, false)
		raw, _ := json.Marshal(res)
		if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "not done") {
			t.Fatalf("%s: the daemon's text reached the page: %s", c.name, raw)
		}
		if c.ok {
			if res["ok"] != true || res["outcome"] != c.outcome || res["way"] != c.way || res["at"] != float64(at*1000) {
				t.Fatalf("%s: %v", c.name, res)
			}
			if d, _ := res["detail"].(string); d != c.detail {
				t.Fatalf("%s: detail %q", c.name, d)
			}
			continue
		}
		want := c.reason
		if want == "" && res["error"] != codeInternal {
			t.Fatalf("%s: %v", c.name, res)
		}
		if res["ok"] == true || res["reason"] != nil && res["reason"] != want {
			t.Fatalf("%s: %v", c.name, res)
		}
	}

	// another way than the page showed: nothing pressed, the new way said
	mu.Lock()
	before := approves
	mu.Unlock()
	set("whatsapp", `{"state":"scheduled"}`)
	if res := change("clock", false); res["ok"] == true || res["reason"] != "way_changed" || res["way"] != "whatsapp" {
		t.Fatalf("way changed: %v", res)
	}
	set("", `{"state":"scheduled"}`)
	if res := change("whatsapp", false); res["ok"] == true || res["reason"] != "way_changed" || res["way"] != "clock" {
		t.Fatalf("way changed: %v", res)
	}
	mu.Lock()
	if approves != before {
		t.Fatalf("pressed a way the page did not show")
	}
	mu.Unlock()
	// "Use Halyard's clock" asks the daemon for it; a plain new time does not
	// (it names the way the page showed, which counts while WhatsApp can take it)
	set("clock", `{"action":"l2","state":"scheduled","at":1900000020,"way":"clock"}`)
	if res := change("clock", true); res["ok"] != true {
		t.Fatalf("clock: %v", res)
	}
	mu.Lock()
	last, prev := prepares[len(prepares)-1], prepares[len(prepares)-2]
	mu.Unlock()
	if last["way"] != "clock" || prev["way"] == "clock" { // a plain new time names the way shown, never the clock
		t.Fatalf("prepare asked: %v, then %v", prev, last)
	}

	// Cancel of one WhatsApp holds: it still goes out, or may
	for ans, want := range map[string]string{
		`{"outcome":"kept","detail":` + detail(approval.ErrTakeBackOffline) + `}`: "kept_offline",
		`{"outcome":"kept","detail":` + detail(approval.ErrTakeBackRefused) + `}`: "kept_refused",
		`{"outcome":"kept","detail":` + detail(approval.ErrTakeBackAccount) + `}`: "kept_account",
		`{"outcome":"kept","detail":"something new"}`:                             "kept",
		`{"outcome":"not_known","detail":"x"}`:                                    "not_known",
		`{"outcome":"handing","detail":"x"}`:                                      "handing",
		`{"outcome":"cancelled"}`:                                                 "",
	} {
		mu.Lock()
		cancel = ans
		mu.Unlock()
		res := okData(t, page(t, sh, "scheduleCancel", map[string]any{"id": "s1"}))
		if want == "" {
			if res["ok"] != true || res["reason"] != nil {
				t.Fatalf("%s: %v", ans, res)
			}
			continue
		}
		if res["ok"] == true || res["error"] != codeNotPending || res["reason"] != want {
			t.Fatalf("%s: %v", ans, res)
		}
	}
	// cancelled after WhatsApp accepted the request to take it back (the
	// daemon's takeBackProven false): the page is told, and says only that
	mu.Lock()
	cancel = `{"outcome":"cancelled","detail":"take_back_accepted"}`
	mu.Unlock()
	if res := okData(t, page(t, sh, "scheduleCancel", map[string]any{"id": "s1"})); res["ok"] != true || res["reason"] != "take_back_accepted" {
		t.Fatalf("accepted: %v", res)
	}
}

// The dialog showed WhatsApp's way and the press comes when under 11 minutes
// are left: nothing is stored or handed over, the answer names Halyard's
// clock (the dialog then shows its sentence: the computer must be on), and
// only a new press on that way stores it. Never moved to the clock unasked.
func TestSendLaterWhatsAppWayAtALatePress(t *testing.T) {
	e := newTestEnv(t)
	sh, _ := newShell(e)
	startDaemon(t, e, sh)
	id := e.draft("Five minutes late")
	d := okData(t, page(t, sh, "draft", map[string]string{"id": id}))
	hash, _ := d["hash"].(string)
	now := time.Now().Unix()
	at := (now/60 + 11) * 60 // a whole minute 10 to 11 minutes ahead
	if at-now >= 11*60 {
		at -= 60
	}
	res := okData(t, page(t, sh, "scheduleSet", map[string]any{"id": id, "hash": hash, "at": at * 1000, "way": "whatsapp"}))
	if res["ok"] == true || res["reason"] != "way_changed" || res["way"] != "clock" {
		t.Fatalf("under 11 minutes left: %v", res)
	}
	if list := pageList(t, page(t, sh, "scheduled", nil)); len(list) != 0 {
		t.Fatalf("stored: %v", list)
	}
	res = okData(t, page(t, sh, "scheduleSet", map[string]any{"id": id, "hash": hash, "at": at * 1000, "way": "clock"}))
	if res["ok"] != true || res["outcome"] != "scheduled" || res["way"] != "clock" {
		t.Fatalf("the clock, pressed again: %v", res)
	}
	if list := pageList(t, page(t, sh, "scheduled", nil)); len(list) != 1 || list[0]["way"] != "clock" {
		t.Fatalf("list: %v", list)
	}
}
