//go:build windows

package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Check runs the cases and keeps their results.
type Check struct {
	Old, New       string // build folders
	OldRev, NewRev string
	OldV, NewV     string
	Results        []*Result
	golden, seeded string // snapshots of the test home
	work           string
}

// Result is one case.
type Result struct {
	ID, Title, Compared, How string
	Pass                     bool
	Ran                      bool
	Notes                    []string
	Diffs                    map[string]*Diff
}

func (r *Result) note(f string, a ...any) {
	s := fmt.Sprintf(f, a...)
	r.Notes = append(r.Notes, s)
	logf("    %s", s)
}

func (r *Result) fail(f string, a ...any) {
	r.Pass = false
	r.note("FAIL: "+f, a...)
}

// diff compares and records; a problem fails the case.
func (r *Result) diff(name string, a, b *Inv, h *Home, al Allowances) *Diff {
	d := Compare(a, b, h.Dir, al)
	if r.Diffs == nil {
		r.Diffs = map[string]*Diff{}
	}
	r.Diffs[name] = d
	if !d.OK() {
		r.fail("%s: %d unexplained differences: %s", name, len(d.Problems), strings.Join(first(d.Problems, 8), "; "))
	} else {
		r.note("%s: no loss; %d rows/files removed, %d changed, all named (%d allowed differences)", name, len(d.Removed), len(d.Changed), len(d.Allowed))
	}
	return d
}

func first(s []string, n int) []string {
	if len(s) > n {
		return append(append([]string{}, s[:n]...), fmt.Sprintf("... %d more", len(s)-n))
	}
	return s
}

func (c *Check) bin(v string) string {
	if v == "old" {
		return c.Old
	}
	return c.New
}

// Run makes the test home with the older programs, then runs the cases.
func (c *Check) Run(only string) int {
	c.work = filepath.Join(scratch, "work")
	c.golden = filepath.Join(scratch, "golden")
	c.seeded = filepath.Join(scratch, "seeded")
	want := map[string]bool{}
	for _, id := range strings.Split(only, ",") {
		if id = strings.TrimSpace(id); id != "" {
			want[strings.ToUpper(id)] = true
		}
	}
	mk := &Result{ID: "M", Title: "Test home made with the older programs", How: "run", Pass: true, Ran: true,
		Compared: "made-up data: chats, messages, media files, settings, drafts, marks, summaries, backups, logs"}
	c.Results = append(c.Results, mk)
	if err := c.makeHome(mk); err != nil {
		mk.fail("%v", err)
		return 1
	}
	cases := []struct {
		id string
		f  func(*Result) error
	}{
		{"C1", c.caseUpdate}, {"C2", c.caseKillFirstStart}, {"C3", c.caseReadOnlyLocked}, {"C4", c.caseTwice},
		{"C5", c.caseDamaged}, {"C6", c.caseOldHelper}, {"C7", c.caseBackForward}, {"C8", c.caseCrashThenUpdate},
		{"C9", c.caseExplicitSettings},
	}
	code := 0
	for _, k := range cases {
		if len(want) > 0 && !want[k.id] {
			continue
		}
		r := &Result{ID: k.id, Pass: true, Ran: true, How: "run"}
		c.Results = append(c.Results, r)
		logf("== %s", k.id)
		if err := k.f(r); err != nil {
			r.fail("%v", err)
		}
		killAll()
		if !r.Pass {
			code = 1
		}
	}
	if !mk.Pass {
		code = 1
	}
	return code
}

// restore puts the golden home back at the work path (the media rows hold
// absolute paths, so every case runs at the same place) with a new pipe.
func (c *Check) restore(tag, from string) (*Home, error) {
	killAll()
	if err := removeTree(c.work); err != nil {
		return nil, err
	}
	if err := copyTree(from, c.work); err != nil {
		return nil, err
	}
	return NewHome(c.work, tag)
}

func (c *Check) installPrograms(h *Home, v string) error {
	for _, n := range Programs {
		if err := copyFile(filepath.Join(c.bin(v), n), filepath.Join(h.Dir, "bin", n)); err != nil {
			return err
		}
	}
	return nil
}

// --- the test home ---------------------------------------------------------

// testConfig is config.json with settings changed from their defaults.
const testConfig = `{
  "language": "tr",
  "store_policy": "all",
  "timezone": "Europe/Istanbul",
  "device_name": "Halyard update check",
  "flags": {"keywords": ["acil", "urgent", "عاجل"], "people": ["+1 555 0110"], "chats": []},
  "limits": {"max_messages_per_call": 60},
  "backup": {"keep_daily": 21}
}
`

// The made-up ids the data maker uses (test/update/maker, test/seed).
const (
	alice    = "15550101@s.whatsapp.net"
	groupA   = "120363000000000001@g.us"
	stranger = "15550199@s.whatsapp.net"
)

func person(n int) string    { return fmt.Sprintf("155501%02d@s.whatsapp.net", n) }
func bulkGroup(n int) string { return fmt.Sprintf("12036300000000010%d@g.us", n) }

func (c *Check) makeHome(r *Result) error {
	killAll()
	ledgerIDs(scratchInstallIDs()) // homes of an earlier run go now: keep their key names
	for _, d := range []string{c.work, c.golden, c.seeded} {
		if err := removeTree(d); err != nil {
			return err
		}
	}
	h, err := NewHome(c.work, "seed")
	if err != nil {
		return err
	}
	r.note("home %s, pipe %s (HALYARD_HOME and HALYARD_PIPE set for every program; proxies to 127.0.0.1:9)", h.Dir, h.Pipe)
	if err := c.installPrograms(h, "old"); err != nil {
		return err
	}
	if err := os.WriteFile(h.P.Config, []byte(testConfig), 0o600); err != nil {
		return err
	}
	// the update check switched off, as the switch in Settings writes it;
	// the daemon would not ask before 2 minutes anyway, and the proxies
	// point nowhere
	if err := os.MkdirAll(filepath.Join(h.P.Data, "update"), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(h.P.Data, "update", "update.json"), []byte(`{"off":true}`), 0o600); err != nil {
		return err
	}
	_, err = h.StartMaker("old")
	recordKey(h) // the maker made the key: remember its name before anything else can fail
	if err != nil {
		return err
	}
	if err := c.drive(h, r); err != nil {
		return err
	}
	// a send cut short: the fake never answers and the program is killed
	if err := h.CallJSON("test.send", map[string]string{"mode": "hang"}, nil); err != nil {
		return err
	}
	ai, err := h.StartMCP(filepath.Join(c.Old, "halyard-mcp.exe"), "update-check-ai", "1.0")
	if err != nil {
		return err
	}
	if _, err := ai.Tool("wa_draft_message", map[string]any{"to": "+1 555 0112", "text": "Bu mesaj gönderilirken program kapanacak 📴"}); err != nil {
		return err
	}
	v, err := findDraft(h, "gönderilirken")
	if err != nil {
		return err
	}
	go func() { _ = press(h, v.ID) }() // never answers
	time.Sleep(1500 * time.Millisecond)
	ai.Close()
	h.Stop() // TerminateProcess during the send
	r.note("a send was cut short: the maker was killed after the press, before WhatsApp's answer")
	if err := copyTree(c.work, c.seeded); err != nil {
		return err
	}
	// the real older daemon on the home: its own start (recovery of the
	// cut send and of the waiting drafts), its log, its pipe
	if _, err := h.StartDaemon(true); err != nil {
		return err
	}
	var up map[string]any
	if err := h.CallJSON("update.get", nil, &up); err != nil {
		return err
	}
	if up["on"] != false {
		return fmt.Errorf("the update check is not off: %v", up)
	}
	r.note("real %s daemon started on the home; update check off (%v)", c.OldV, up["on"])
	ai, err = h.StartMCP("", "update-check-ai", "1.0")
	if err != nil {
		return err
	}
	for _, q := range []map[string]any{{"chat": "+1 555 0110", "new_only": true}, {"chat": bulkGroup(3), "limit": 40}} {
		if res, err := ai.Tool("wa_read", q); err != nil || res.IsError {
			return fmt.Errorf("old helper read %v: %v %s", q, err, res.Text)
		}
	}
	ai.Close()
	h.Stop()
	inv, err := Inventory(h)
	if err != nil {
		return err
	}
	_ = writeJSON(filepath.Join(scratch, "inventory-golden.json"), inv)
	r.note("inventory: %d messages, %d events, %d chats, %d media rows, %d audit rows %s, %d files, integrity %s",
		count(inv, "messages"), count(inv, "message_events"), count(inv, "chats"), count(inv, "media"), count(inv, "audit"),
		kindList(inv.AuditKinds), len(inv.Files), inv.Integrity)
	return copyTree(c.work, c.golden)
}

func count(inv *Inv, t string) int {
	if x := inv.Tables[t]; x != nil {
		return x.Count
	}
	return 0
}

type view struct {
	ID    string `json:"id"`
	Hash  string `json:"hash"`
	Token string `json:"token"`
	Text  string `json:"text"`
}

func findDraft(h *Home, part string) (*view, error) {
	var list []view
	if err := h.CallJSON("action.list", nil, &list); err != nil {
		return nil, err
	}
	for i := len(list) - 1; i >= 0; i-- {
		if strings.Contains(list[i].Text, part) {
			return &list[i], nil
		}
	}
	return nil, fmt.Errorf("no waiting draft with %q among %d", part, len(list))
}

// press opens a draft in the window and presses Send, as the window does.
func press(h *Home, id string) error {
	var v view
	if err := h.CallJSON("action.open", map[string]string{"id": id, "place": "window"}, &v); err != nil {
		return err
	}
	var out map[string]any
	return h.CallJSON("action.approve", map[string]string{"id": v.ID, "hash": v.Hash, "token": v.Token, "place": "window"}, &out)
}

// owner presses an owner action a window request returned.
func owner(h *Home, method string, params any) error {
	var res struct {
		State   string `json:"state"`
		Pending *view  `json:"pending"`
	}
	if err := h.CallJSON(method, params, &res); err != nil {
		return err
	}
	if res.Pending == nil {
		return nil
	}
	var out struct {
		State string `json:"state"`
	}
	if err := h.CallJSON("action.approve", map[string]string{"id": res.Pending.ID, "hash": res.Pending.Hash, "token": res.Pending.Token, "place": "window"}, &out); err != nil {
		return err
	}
	if out.State != "done" {
		return fmt.Errorf("%s: press gave %q", method, out.State)
	}
	return nil
}

// drive uses the maker's daemon as the person (window, over the pipe) and
// as an AI app (the older halyard-mcp): settings, drafts in every state,
// marks, summaries, reads, backups.
func (c *Check) drive(h *Home, r *Result) error {
	allow := []string{alice, groupA}
	for i := 0; i < 10; i++ {
		allow = append(allow, person(10+i))
	}
	for i := 1; i <= 4; i++ {
		allow = append(allow, bulkGroup(i))
	}
	steps := []struct {
		what   string
		method string
		params any
	}{
		{"readable chats chosen (a widening, pressed)", "policy.set", map[string]any{"mode": "allowlist", "allow": allow, "deny": []string{stranger, person(39)}}},
		{"reading paused", "reading.pause", map[string]any{}},
		{"reading resumed (pressed)", "reading.resume_request", map[string]any{}},
		{"private reading switched off (pressed)", "reading.private_off_request", map[string]any{}},
		{"code hiding switched off (pressed)", "hiding.off_request", map[string]any{}},
		{"Send card switched on for every client", "card.set", map[string]any{"on": true}},
	}
	for _, s := range steps {
		if err := owner(h, s.method, s.params); err != nil {
			return fmt.Errorf("%s: %w", s.what, err)
		}
		r.note("setting: %s", s.what)
	}
	ai, err := h.StartMCP(filepath.Join(c.Old, "halyard-mcp.exe"), "update-check-ai", "1.0")
	if err != nil {
		return err
	}
	defer ai.Close()
	tool := func(name string, args map[string]any) (string, error) {
		res, err := ai.Tool(name, args)
		if err != nil {
			return "", err
		}
		if logFile != nil {
			fmt.Fprintf(logFile, "AI %s %v -> error=%v\n%s\n", name, args, res.IsError, res.Text)
		}
		if res.IsError {
			return res.Text, fmt.Errorf("%s: %s", name, res.Text)
		}
		return res.Text, nil
	}
	for _, q := range []struct {
		n string
		a map[string]any
	}{
		{"wa_overview", map[string]any{}},
		{"wa_read", map[string]any{"chat": "+1 555 0110", "new_only": true}},
		{"wa_read", map[string]any{"chat": "+1 555 0111", "from_start": true, "full": true}},
		{"wa_read", map[string]any{"chat": bulkGroup(1), "new_only": true}},
		{"wa_search", map[string]any{"query": "İstanbul"}},
		{"wa_search", map[string]any{"query": "مرحبا"}},
		{"wa_save_summary", map[string]any{"chat": bulkGroup(1), "summary": "Family dinner on Sunday at 8; who brings what is still open."}},
		{"wa_read", map[string]any{"chat": "+1 555 0112", "new_only": true}},
		{"wa_save_summary", map[string]any{"chat": "+1 555 0112", "summary": "Ayşe ile yarınki toplantı konuşuldu; belgeler akşam gelecek. 📄 الاجتماع غدًا"}},
		{"wa_save_summary", map[string]any{"chat": "+1 555 0110", "summary": "Ayşe: çay ve belgeler."}},
		{"wa_mark_checked", map[string]any{}},
	} {
		if _, err := tool(q.n, q.a); err != nil {
			if q.n == "wa_save_summary" {
				r.note("summary for %v refused: %v", q.a["chat"], err)
				continue
			}
			return err
		}
	}
	r.note("AI (older halyard-mcp): overview, reads, searches, 2 summaries, a check mark")
	draft := func(to, text string, extra map[string]any) (*view, error) {
		args := map[string]any{"to": to, "text": text}
		for k, v := range extra {
			args[k] = v
		}
		if _, err := tool("wa_draft_message", args); err != nil {
			return nil, err
		}
		return findDraft(h, text)
	}
	// sent from the window
	v, err := draft("+1 555 0110", "Merhaba Ayşe, yarın 10:00'da görüşelim mi? 🙂", nil)
	if err != nil {
		return err
	}
	if err := press(h, v.ID); err != nil {
		return err
	}
	// Not now
	if v, err = draft("+1 555 0111", "Bu taslak reddedilecek", nil); err != nil {
		return err
	}
	if err := h.CallJSON("action.decline", map[string]string{"id": v.ID, "place": "window"}, nil); err != nil {
		return err
	}
	// replaced by the AI, the new revision sent
	if v, err = draft("+1 555 0113", "First version", nil); err != nil {
		return err
	}
	if v, err = draft("+1 555 0113", "Second version, sent ✅", map[string]any{"replaces": v.ID}); err != nil {
		return err
	}
	if err := press(h, v.ID); err != nil {
		return err
	}
	// changed by the person in the window, then sent
	if v, err = draft("+1 555 0114", "AI text before the edit", nil); err != nil {
		return err
	}
	var ov view
	if err := h.CallJSON("action.open", map[string]string{"id": v.ID, "place": "window"}, &ov); err != nil {
		return err
	}
	text := "Kişinin düzelttiği metin ✍️ النص المعدل"
	var ev view
	if err := h.CallJSON("draft.edit", map[string]any{"id": ov.ID, "hash": ov.Hash, "token": ov.Token, "place": "window", "text": text}, &ev); err != nil {
		return err
	}
	if ev.ID != "" && ev.Hash != "" && ev.Token != "" {
		var out map[string]any
		if err := h.CallJSON("action.approve", map[string]string{"id": ev.ID, "hash": ev.Hash, "token": ev.Token, "place": "window"}, &out); err != nil {
			return err
		}
	} else if ev2, err := findDraft(h, "düzelttiği"); err == nil {
		if err := press(h, ev2.ID); err != nil {
			return err
		}
	}
	// refused by WhatsApp
	if err := h.CallJSON("test.send", map[string]string{"mode": "refuse"}, nil); err != nil {
		return err
	}
	if v, err = draft("+1 555 0115", "WhatsApp bunu reddedecek", nil); err != nil {
		return err
	}
	_ = press(h, v.ID) // the refusal is the outcome
	_ = h.CallJSON("test.send", map[string]string{"mode": "ok"}, nil)
	// a group message with a tagged member (group ...104 has +1 555 0113)
	// (the view shows a tag as "@" and the member's name, so it is found by the rest)
	if _, err := tool("wa_draft_message", map[string]any{"to": bulkGroup(4), "text": "@+15550113 maç pazar 8'de ⚽", "tags": []string{"+15550113"}}); err != nil {
		return fmt.Errorf("tagged group draft: %w", err)
	}
	if v, err = findDraft(h, "maç pazar 8'de"); err != nil {
		return fmt.Errorf("tagged group draft: %w", err)
	}
	if err := press(h, v.ID); err != nil {
		return fmt.Errorf("tagged group draft: %w", err)
	}
	// expired: the approval clock moves 25 hours on
	if v, err = draft("+1 555 0116", "Bu taslağın süresi dolacak ⌛", nil); err != nil {
		return err
	}
	_ = h.CallJSON("test.clock", map[string]int64{"add_seconds": 25 * 3600}, nil)
	_ = h.CallJSON("action.list", nil, nil)
	// waiting when the program stops: a note to self and a message
	if _, err = draft("me", "Kendime not: faturayı öde 💡", nil); err != nil {
		r.note("own-chat draft not made: %v", err)
	}
	if _, err = draft("+1 555 0117", "Bu taslak beklerken güncelleme gelecek", nil); err != nil {
		return err
	}
	var sent string
	if res, err := h.Call("test.sent", nil); err == nil {
		sent = res.Text
	}
	r.note("drafts: sent from the window, declined, replaced, changed by the person, refused by WhatsApp, a tagged group message, expired, 2 left waiting; the fake sent %s", sent)
	// backups of earlier days, as the daily loop leaves them
	for _, back := range []int{-3, -1} {
		name := "archive-" + time.Now().AddDate(0, 0, back).Format("2006-01-02") + ".db"
		if err := h.CallJSON("test.backup", map[string]string{"name": name}, nil); err != nil {
			return err
		}
	}
	r.note("backups: 2 copies of earlier days")
	return nil
}

// --- what the daemon and an AI see -----------------------------------------

var settingMethods = []string{"owner.state", "policy.get", "card.get", "inchat.get", "hiding.get", "reading.privacy_get", "update.get", "owner.config", "app.chats", "app.stats", "action.list"}

func settings(h *Home) map[string]string {
	out := map[string]string{}
	// the connection state says "starting" for a moment after ready
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if res, err := h.Call("owner.state", nil); err == nil && !res.IsError && res.Text != "starting" {
			break
		}
	}
	for _, m := range settingMethods {
		res, err := h.Call(m, nil)
		switch {
		case err != nil:
			out[m] = "ERROR " + err.Error()
		case res.IsError:
			out[m] = "ERROR " + res.Text
		default:
			out[m] = res.Text
		}
	}
	return out
}

func flatten(prefix string, v any, out map[string]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, w := range x {
			flatten(prefix+"."+k, w, out)
		}
	case []any:
		for i, w := range x {
			flatten(fmt.Sprintf("%s[%d]", prefix, i), w, out)
		}
	default:
		b, _ := json.Marshal(x)
		out[prefix] = string(b)
	}
}

// compareSettings lists every value of the old answers that is gone or
// changed, and the fields only the new answers have.
func compareSettings(a, b map[string]string) (changed, added []string) {
	for _, m := range settingMethods {
		fa, fb := map[string]string{}, map[string]string{}
		var va, vb any
		if json.Unmarshal([]byte(a[m]), &va) != nil {
			va = a[m]
		}
		if json.Unmarshal([]byte(b[m]), &vb) != nil {
			vb = b[m]
		}
		flatten(m, va, fa)
		flatten(m, vb, fb)
		var ks []string
		for k := range fa {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		for _, k := range ks {
			w, ok := fb[k]
			switch {
			case !ok:
				changed = append(changed, fmt.Sprintf("%s: %s -> (gone)", k, fa[k]))
			case w != fa[k]:
				changed = append(changed, fmt.Sprintf("%s: %s -> %s", k, fa[k], w))
			}
		}
		var nk []string
		for k := range fb {
			if _, ok := fa[k]; !ok {
				nk = append(nk, k)
			}
		}
		sort.Strings(nk)
		for _, k := range nk {
			added = append(added, fmt.Sprintf("%s = %s", k, fb[k]))
		}
	}
	return changed, added
}

// aiQueries are what an AI app asks after the update, the same before.
var aiQueries = []struct {
	name string
	args map[string]any
}{
	{"wa_list_chats", map[string]any{"limit": 100}},
	{"wa_read", map[string]any{"chat": "+1 555 0110", "limit": 60}},
	{"wa_read", map[string]any{"chat": "+1 555 0112", "from_start": true, "full": true}},
	{"wa_read", map[string]any{"chat": bulkGroup(1), "limit": 60}},
	{"wa_read", map[string]any{"chat": bulkGroup(3), "limit": 60}},
	{"wa_read", map[string]any{"chat": alice, "limit": 100}},
	{"wa_search", map[string]any{"query": "İstanbul"}},
	{"wa_search", map[string]any{"query": "مرحبا"}},
	{"wa_search", map[string]any{"query": "Örnek"}},
	{"wa_search", map[string]any{"query": "482193"}},
}

func aiSession(h *Home, exe string) ([]Answer, error) {
	m, err := h.StartMCP(exe, "update-check-ai", "1.0")
	if err != nil {
		return nil, err
	}
	defer m.Close()
	var out []Answer
	for _, q := range aiQueries {
		res, err := m.Tool(q.name, q.args)
		if err != nil {
			return nil, err
		}
		out = append(out, res)
	}
	return out, nil
}

var (
	numRe    = regexp.MustCompile(`#\d+`)
	markerRe = regexp.MustCompile(`[0-9a-f]{8,}`)
)

// compareAI checks that every answer shows the same messages (the same
// message numbers) and the same message text lines, apart from the random
// data-marker ids of each answer.
func compareAI(r *Result, a, b []Answer) {
	for i, q := range aiQueries {
		if i >= len(a) || i >= len(b) {
			r.fail("AI answer %d missing", i)
			return
		}
		label := fmt.Sprintf("%s %v", q.name, q.args)
		if b[i].IsError && !a[i].IsError {
			r.fail("%s: an error after the update: %s", label, short(b[i].Text))
			continue
		}
		na, nb := numSet(a[i].Text), numSet(b[i].Text)
		if na != nb {
			r.fail("%s: other messages after the update (%d numbers before, %d after)", label, len(strings.Fields(na)), len(strings.Fields(nb)))
			continue
		}
		la, lb := lines(a[i].Text), lines(b[i].Text)
		missing := 0
		for l := range la {
			if !lb[l] {
				missing++
			}
		}
		if missing > 0 {
			r.note("%s: same %d message numbers; %d of %d lines worded differently (texts of the program, see the saved answers)", label, len(strings.Fields(na)), missing, len(la))
		} else {
			r.note("%s: same %d message numbers and the same lines", label, len(strings.Fields(na)))
		}
	}
}

func numSet(s string) string {
	ns := numRe.FindAllString(s, -1)
	sort.Strings(ns)
	return strings.Join(ns, " ")
}

func lines(s string) map[string]bool {
	out := map[string]bool{}
	for _, l := range strings.Split(markerRe.ReplaceAllString(s, "X"), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out[l] = true
		}
	}
	return out
}

func short(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 220 {
		return s[:220] + "..."
	}
	return s
}

func saveAI(name string, rs []Answer) {
	var b strings.Builder
	for i, q := range aiQueries {
		if i < len(rs) {
			fmt.Fprintf(&b, "=== %s %v (error=%v)\n%s\n\n", q.name, q.args, rs[i].IsError, rs[i].Text)
		}
	}
	_ = os.WriteFile(filepath.Join(scratch, name), []byte(b.String()), 0o600)
}

// --- the cases ------------------------------------------------------------

// startOld puts the golden home back and runs the older daemon on it, as on
// the person's computer before the update.
func (c *Check) startOld(tag string) (*Home, error) {
	h, err := c.restore(tag, c.golden)
	if err != nil {
		return nil, err
	}
	if _, err := h.StartDaemon(true); err != nil {
		return nil, err
	}
	return h, nil
}

// updateTo is the setup's update: Terminate, inventory (for the check),
// Replace; the start is the caller's.
func (c *Check) updateTo(h *Home, v string) (*Inv, error) {
	h.Stop()
	inv, err := Inventory(h)
	if err != nil {
		return nil, err
	}
	return inv, h.Replace(c.bin(v))
}

func (c *Check) caseUpdate(r *Result) error {
	r.Title = "Update over a running older Halyard, then use it"
	r.Compared = "every row of every table, every file, settings and chat list as the daemon reports them, what an AI reads and searches"
	h, err := c.startOld("c1")
	if err != nil {
		return err
	}
	before := settings(h)
	aiBefore, err := aiSession(h, "")
	if err != nil {
		return err
	}
	saveAI("ai-before.txt", aiBefore)
	invA, err := c.updateTo(h, "new")
	if err != nil {
		return err
	}
	start := time.Now()
	if _, err := h.StartDaemon(true); err != nil {
		return err
	}
	r.note("new daemon ready %.1f s after its start", time.Since(start).Seconds())
	after := settings(h)
	_ = writeJSON(filepath.Join(scratch, "settings-before.json"), before)
	_ = writeJSON(filepath.Join(scratch, "settings-after.json"), after)
	changed, added := compareSettings(before, after)
	for _, s := range changed {
		if why := expectedSetting(s); why != "" {
			r.note("setting changed (%s): %s", why, s)
			continue
		}
		r.fail("setting changed: %s", s)
	}
	r.note("settings: %d values compared, %d changed; fields only the new version reports: %s", len(flatKeys(before)), len(changed), strings.Join(first(added, 12), "; "))
	// the AI's view right after the update, then the AI works
	aiAfter, err := aiSession(h, "")
	if err != nil {
		return err
	}
	saveAI("ai-after.txt", aiAfter)
	compareAI(r, aiBefore, aiAfter)
	m, err := h.StartMCP("", "update-check-ai", "1.0")
	if err != nil {
		return err
	}
	for _, q := range []struct {
		n string
		a map[string]any
	}{
		{"wa_status", nil},
		{"wa_overview", map[string]any{}},
		{"wa_read", map[string]any{"chat": "+1 555 0110", "new_only": true}},
		{"wa_save_summary", map[string]any{"chat": "+1 555 0112", "summary": "Güncellemeden sonra yazılan özet."}},
		{"wa_draft_message", map[string]any{"to": "+1 555 0110", "text": "Güncellemeden sonra bir taslak"}},
		{"wa_draft_status", map[string]any{}},
	} {
		res, err := m.Tool(q.n, q.a)
		if err != nil {
			m.Close()
			return err
		}
		r.note("after the update %s: error=%v %s", q.n, res.IsError, short(res.Text))
	}
	m.Close()
	h.Stop()
	invB, err := Inventory(h)
	if err != nil {
		return err
	}
	_ = writeJSON(filepath.Join(scratch, "inventory-c1-before.json"), invA)
	_ = writeJSON(filepath.Join(scratch, "inventory-c1-after.json"), invB)
	r.diff("before -> after the update and its use", invA, invB, h, baseAllowances())
	return nil
}

func flatKeys(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		var x any
		if json.Unmarshal([]byte(v), &x) != nil {
			x = v
		}
		flatten(k, x, out)
	}
	return out
}

// quickUse checks the daemon answers its basic questions.
func quickUse(h *Home) error {
	for _, m := range []string{"policy.get", "app.stats", "owner.state"} {
		if err := h.CallJSON(m, nil, nil); err != nil {
			return err
		}
	}
	return nil
}

func (c *Check) caseKillFirstStart(r *Result) error {
	r.Title = "The new daemon is killed during its very first start"
	r.Compared = "full inventory before the update and after a normal start that follows the killed one"
	for _, d := range []time.Duration{0, 40 * time.Millisecond, 120 * time.Millisecond, 300 * time.Millisecond, 700 * time.Millisecond, 1500 * time.Millisecond, 3 * time.Second} {
		h, err := c.startOld(fmt.Sprintf("c2-%d", d.Milliseconds()))
		if err != nil {
			return err
		}
		invA, err := c.updateTo(h, "new")
		if err != nil {
			return err
		}
		run, err := h.StartDaemon(false)
		if err != nil {
			return err
		}
		time.Sleep(d)
		ready := h.WaitReady(run, 10*time.Millisecond) == nil
		run.Kill()
		if _, err := h.StartDaemon(true); err != nil {
			r.fail("after a kill at %v the next start failed: %v", d, err)
			continue
		}
		if err := quickUse(h); err != nil {
			r.fail("after a kill at %v: %v", d, err)
		}
		h.Stop()
		invB, err := Inventory(h)
		if err != nil {
			return err
		}
		r.diff(fmt.Sprintf("killed %v after its start (ready then: %v)", d, ready), invA, invB, h, baseAllowances())
	}
	return nil
}

// lockFile opens a file with no sharing, as another program holding it.
func lockFile(p string) (syscall.Handle, error) {
	name, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return 0, err
	}
	return syscall.CreateFile(name, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
}

func (c *Check) caseReadOnlyLocked(r *Result) error {
	r.Title = "First start with the store read-only, or locked by another program"
	r.Compared = "the store file byte for byte while it cannot be written, then the full inventory after a normal start"
	for _, mode := range []string{"read-only", "locked"} {
		h, err := c.startOld("c3-" + mode)
		if err != nil {
			return err
		}
		invA, err := c.updateTo(h, "new")
		if err != nil {
			return err
		}
		sum0, _ := hashFile(h.P.Store)
		var lk syscall.Handle
		switch mode {
		case "read-only":
			for _, s := range []string{"", "-wal", "-shm"} {
				_ = os.Chmod(h.P.Store+s, 0o400)
			}
		case "locked":
			if lk, err = lockFile(h.P.Store); err != nil {
				return err
			}
		}
		run, err := h.StartDaemon(false)
		if err != nil {
			return err
		}
		code := run.Wait(60 * time.Second)
		if code < 0 {
			ready := h.WaitReady(run, time.Second) == nil
			r.note("%s: the daemon kept running (ready: %v)", mode, ready)
			run.Kill()
		} else {
			r.note("%s: the daemon stopped with exit code %d (3 = the store cannot be opened)", mode, code)
		}
		if lk != 0 {
			_ = syscall.CloseHandle(lk)
		}
		for _, s := range []string{"", "-wal", "-shm"} {
			_ = os.Chmod(h.P.Store+s, 0o600)
		}
		if sum1, _ := hashFile(h.P.Store); sum1 != sum0 {
			r.fail("%s: the store file changed while it could not be written", mode)
		} else {
			r.note("%s: the store file is unchanged, byte for byte", mode)
		}
		if _, err := h.StartDaemon(true); err != nil {
			r.fail("%s: the start after the lock ended failed: %v", mode, err)
			continue
		}
		h.Stop()
		invB, err := Inventory(h)
		if err != nil {
			return err
		}
		r.diff(mode+", then a normal start", invA, invB, h, baseAllowances())
	}
	r.note("disk full: NOT RUN (it needs a small volume, which needs a system change); see the report")
	return nil
}

func (c *Check) caseTwice(r *Result) error {
	r.Title = "The update runs twice"
	r.Compared = "full inventory before the first update and after the second; the program folder"
	h, err := c.startOld("c4")
	if err != nil {
		return err
	}
	invA, err := c.updateTo(h, "new")
	if err != nil {
		return err
	}
	if _, err := h.StartDaemon(true); err != nil {
		return err
	}
	if _, err := c.updateTo(h, "new"); err != nil {
		return err
	}
	if _, err := h.StartDaemon(true); err != nil {
		return err
	}
	if err := quickUse(h); err != nil {
		return err
	}
	h.Stop()
	ents, _ := os.ReadDir(filepath.Join(h.Dir, "bin"))
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	r.note("program folder after two updates: %s", strings.Join(names, ", "))
	invB, err := Inventory(h)
	if err != nil {
		return err
	}
	r.diff("before -> after two updates", invA, invB, h, baseAllowances())
	return nil
}

func (c *Check) caseDamaged(r *Result) error {
	r.Title = "The archive is damaged at the update"
	r.Compared = "the store file byte for byte, the backups and media files, the daemon's exit"
	damage := []struct {
		name string
		f    func(p string) error
	}{
		{"cut to 0 bytes", func(p string) error { return os.Truncate(p, 0) }},
		{"cut to half", func(p string) error {
			fi, err := os.Stat(p)
			if err != nil {
				return err
			}
			return os.Truncate(p, fi.Size()/2)
		}},
		{"first 4 KiB overwritten", func(p string) error { return scribble(p, 0, 4096) }},
		{"64 KiB in the middle overwritten", func(p string) error {
			fi, err := os.Stat(p)
			if err != nil {
				return err
			}
			return scribble(p, fi.Size()/2, 65536)
		}},
		{"store file missing (backups present)", func(p string) error { return os.Rename(p, p+".moved-by-check") }},
	}
	for _, dm := range damage {
		h, err := c.startOld("c5")
		if err != nil {
			return err
		}
		invA, err := c.updateTo(h, "new")
		if err != nil {
			return err
		}
		_ = os.Remove(h.P.Store + "-wal") // the damage is the store file's alone
		_ = os.Remove(h.P.Store + "-shm")
		if err := dm.f(h.P.Store); err != nil {
			return err
		}
		sum0, _ := hashFile(h.P.Store)
		run, err := h.StartDaemon(false)
		if err != nil {
			return err
		}
		code := run.Wait(90 * time.Second)
		ready := false
		if code < 0 {
			ready = h.WaitReady(run, time.Second) == nil
			run.Kill()
		}
		sum1, serr := hashFile(h.P.Store)
		invB, err := Inventory(h)
		if err != nil {
			invB = &Inv{Files: map[string]File{}}
			_ = filepath.WalkDir(h.Dir, func(p string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					rel, _ := filepath.Rel(h.Dir, p)
					if !strings.HasPrefix(filepath.ToSlash(rel), "bin/") {
						f, _ := hashFile(p)
						invB.Files[filepath.ToSlash(rel)] = f
					}
				}
				return nil
			})
		}
		kept := 0
		lost := []string{}
		for f, fa := range invA.Files {
			if !(strings.HasPrefix(f, "data/backups/") || strings.HasPrefix(f, "data/media/") || f == "data/install-id" || f == "config.json") {
				continue
			}
			if fb, ok := invB.Files[f]; ok && fb.Sum == fa.Sum {
				kept++
			} else {
				lost = append(lost, f)
			}
		}
		switch {
		case dm.name == "store file missing (backups present)":
			if _, err := os.Stat(h.P.Store + ".moved-by-check"); err != nil {
				r.fail("%s: the moved store is gone", dm.name)
			}
			r.note("%s: exit %d, ready %v; a store file exists now: %v", dm.name, code, ready, serr == nil)
		case serr != nil:
			r.fail("%s: the store file is gone after the start", dm.name)
		case sum1 != sum0:
			r.fail("%s: the damaged store file was changed (exit %d, ready %v)", dm.name, code, ready)
		default:
			r.note("%s: the store file was left byte for byte as it was; exit %d, ready %v", dm.name, code, ready)
		}
		if len(lost) > 0 {
			r.fail("%s: backups, media or settings files changed or gone: %s", dm.name, strings.Join(first(lost, 5), ", "))
		} else {
			r.note("%s: all %d backup, media and settings files kept", dm.name, kept)
		}
		if ready {
			r.note("%s: NOTE the daemon ran on a damaged store; integrity check after: %s", dm.name, invB.Integrity)
		}
	}
	return nil
}

func scribble(p string, off, n int64) error {
	f, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	b := make([]byte, n)
	_, _ = rand.Read(b)
	_, err = f.WriteAt(b, off)
	return err
}

func (c *Check) caseOldHelper(r *Result) error {
	r.Title = "An older halyard-mcp still open in an AI app talks to the new daemon"
	r.Compared = "answers of the older helper before and after the update (same process, kept running through it)"
	h, err := c.startOld("c6")
	if err != nil {
		return err
	}
	for _, client := range []struct{ name, version string }{{"update-check-ai", "1.0"}, {"claude-code", "2.1.360"}} {
		m, err := h.StartMCP("", client.name, client.version)
		if err != nil {
			return err
		}
		res, err := m.Tool("wa_read", map[string]any{"chat": "+1 555 0110", "limit": 30})
		if err != nil || res.IsError {
			m.Close()
			return fmt.Errorf("older helper before the update: %v %s", err, res.Text)
		}
		beforeNums := numSet(res.Text)
		if _, err := c.updateTo(h, "new"); err != nil {
			m.Close()
			return err
		}
		if _, err := h.StartDaemon(true); err != nil {
			m.Close()
			return err
		}
		res, err = m.Tool("wa_read", map[string]any{"chat": "+1 555 0110", "limit": 30})
		switch {
		case err != nil:
			r.fail("%s: older helper's read after the update: %v", client.name, err)
		case res.IsError:
			r.fail("%s: older helper's read after the update is an error: %s", client.name, short(res.Text))
		case numSet(res.Text) != beforeNums:
			r.fail("%s: older helper reads other messages after the update", client.name)
		default:
			r.note("%s: older helper reads the same messages through the new daemon", client.name)
		}
		for _, q := range []struct {
			n string
			a map[string]any
		}{
			{"wa_status", nil},
			{"wa_search", map[string]any{"query": "İstanbul"}},
			{"wa_list_chats", map[string]any{"limit": 10}},
			{"wa_draft_message", map[string]any{"to": "+1 555 0110", "text": "Eski yardımcıdan taslak"}},
			{"wa_draft_status", map[string]any{}},
		} {
			res, err := m.Tool(q.n, q.a)
			if err != nil {
				r.fail("%s: older helper %s: %v", client.name, q.n, err)
				continue
			}
			r.note("%s: older helper %s: error=%v %s", client.name, q.n, res.IsError, short(res.Text))
		}
		m.Close()
		// back to the older programs for the next client
		h.Stop()
		if err := h.Replace(c.Old); err != nil {
			return err
		}
		if _, err := h.StartDaemon(true); err != nil {
			return err
		}
	}
	h.Stop()
	// the in-chat send of an older helper needs a linked phone: the new
	// daemon's code with the fake client (the maker of the new tree)
	if err := h.Replace(c.New); err != nil {
		return err
	}
	if _, err := h.StartMaker("new"); err != nil {
		return err
	}
	m, err := h.StartMCP(filepath.Join(c.Old, "halyard-mcp.exe"), "claude-code", "2.1.360")
	if err != nil {
		return err
	}
	defer m.Close()
	r.note("older helper as Claude Code against the new daemon code (fake link) lists wa_send_draft: %v", m.Has("wa_send_draft"))
	res, err := m.Tool("wa_draft_message", map[string]any{"to": "+1 555 0110", "text": "Approve in the chat after the update"})
	if err != nil {
		return err
	}
	r.note("older helper draft: error=%v %s", res.IsError, short(res.Text))
	if m.Has("wa_send_draft") {
		toLine, fileLine := chatLine(res.Text, "to"), chatLine(res.Text, "file")
		v, err := findDraft(h, "Approve in the chat")
		if err != nil {
			return err
		}
		res, err = m.Tool("wa_send_draft", map[string]any{"to": toLine, "message": "Approve in the chat after the update", "file": fileLine, "draft": v.ID})
		if err != nil {
			return err
		}
		sent, _ := h.Call("test.sent", nil)
		r.note("older helper's in-chat send through the new daemon: error=%v sent=%s %s", res.IsError, sent.Text, short(res.Text))
		if res.IsError {
			r.fail("an older helper's Allow in Claude Code's question does not send after the update (F2 of review 103)")
		}
	}
	return nil
}

// chatLine finds "name: value" among the data lines of a draft answer.
func chatLine(text, name string) string {
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, name+": ") {
			return strings.TrimPrefix(l, name+": ")
		}
	}
	return ""
}

func (c *Check) caseBackForward(r *Result) error {
	r.Title = "Back to the older programs and forward again"
	r.Compared = "full inventory at each step; what the older and the new helper read; a message scheduled with the new version"
	h, err := c.startOld("c7")
	if err != nil {
		return err
	}
	invA, err := c.updateTo(h, "new")
	if err != nil {
		return err
	}
	// the new version's own data: a message scheduled with Send later (it
	// needs a linked phone: the new daemon's code with the fake client)
	if _, err := h.StartMaker("new"); err != nil {
		return err
	}
	var d struct {
		ID string `json:"id"`
	}
	if err := h.CallJSON("draft.create", map[string]any{"to": "+1 555 0118", "text": "Planlanmış mesaj ⏰", "reply": "json"}, &d); err != nil {
		return err
	}
	var v view
	if err := h.CallJSON("action.open", map[string]string{"id": d.ID, "place": "window"}, &v); err != nil {
		return err
	}
	at := time.Now().Add(2 * time.Hour).Unix()
	var sv view
	if err := h.CallJSON("schedule.prepare", map[string]any{"id": v.ID, "hash": v.Hash, "token": v.Token, "place": "window", "at": at}, &sv); err != nil {
		return err
	}
	var out map[string]any
	if err := h.CallJSON("action.approve", map[string]any{"id": sv.ID, "hash": sv.Hash, "token": sv.Token, "place": "window", "at": at}, &out); err != nil {
		return err
	}
	r.note("a message was scheduled with the new version for %s: %v", time.Unix(at, 0).Format("15:04"), out["state"])
	if err := os.WriteFile(filepath.Join(h.Dir, "stop"), nil, 0o600); err != nil {
		return err
	}
	h.run.Wait(30 * time.Second)
	h.Stop()
	if _, err := h.StartDaemon(true); err != nil {
		return err
	}
	aiNew, err := aiSession(h, "")
	if err != nil {
		return err
	}
	h.Stop()
	invMid, err := Inventory(h)
	if err != nil {
		return err
	}
	r.diff("before -> after the update (with a scheduled message)", invA, invMid, h, baseAllowances())
	// back: the setup refuses an older version, so this is the programs put
	// back by hand (or an uninstall that keeps the data, then the older setup)
	if err := h.Replace(c.Old); err != nil {
		return err
	}
	if _, err := h.StartDaemon(true); err != nil {
		return fmt.Errorf("the older daemon does not start on the updated home: %w", err)
	}
	aiOld, err := aiSession(h, "")
	if err != nil {
		return err
	}
	compareAI(r, aiNew, aiOld)
	h.Stop()
	invBack, err := Inventory(h)
	if err != nil {
		return err
	}
	r.diff("after the update -> back on the older programs", invMid, invBack, h, baseAllowances())
	if err := h.Replace(c.New); err != nil {
		return err
	}
	if _, err := h.StartDaemon(true); err != nil {
		return err
	}
	aiFwd, err := aiSession(h, "")
	if err != nil {
		return err
	}
	compareAI(r, aiOld, aiFwd)
	var sched any
	if err := h.CallJSON("schedule.list", nil, &sched); err == nil {
		b, _ := json.Marshal(sched)
		r.note("scheduled messages after going back and forward: %s", short(string(b)))
	}
	h.Stop()
	invFwd, err := Inventory(h)
	if err != nil {
		return err
	}
	r.diff("back -> forward again", invBack, invFwd, h, baseAllowances())
	r.diff("before the first update -> forward again", invA, invFwd, h, baseAllowances())
	return nil
}

func (c *Check) caseCrashThenUpdate(r *Result) error {
	r.Title = "The older program crashed during a send, with drafts waiting, and the update comes next"
	r.Compared = "the audit rows the new daemon's recovery writes for the older program's open actions, against what the older daemon wrote"
	// the older daemon's own recovery, from the golden home
	hOld, err := c.restore("c8-old", c.seeded)
	if err != nil {
		return err
	}
	invS, err := Inventory(hOld)
	if err != nil {
		return err
	}
	gInv, err := readInventory(filepath.Join(scratch, "inventory-golden.json"))
	if err != nil {
		return err
	}
	// the new daemon straight on the crashed home
	if err := hOld.Replace(c.New); err != nil {
		return err
	}
	if _, err := hOld.StartDaemon(true); err != nil {
		return err
	}
	var st any
	_ = hOld.CallJSON("draft.status", map[string]any{"reply": "json"}, &st)
	b, _ := json.Marshal(st)
	r.note("draft states after the new daemon's start: %s", short(string(b)))
	hOld.Stop()
	invN, err := Inventory(hOld)
	if err != nil {
		return err
	}
	al := baseAllowances()
	al.Session = "the WhatsApp library makes its session tables at the first start of a real daemon; this store had been opened only by the data maker (fake client). On a real install the older daemon made them long ago"
	al.AddRows["whatsmeow_version"] = "the WhatsApp library's schema version, written with those tables"
	d := r.diff("crashed home -> new daemon's first start", invS, invN, hOld, al)
	_ = d
	oldKinds, newKinds := addedKinds(invS, gInv), addedKinds(invS, invN)
	r.note("older daemon's recovery wrote %s; the new daemon's wrote %s", kindList(oldKinds), kindList(newKinds))
	for _, k := range []string{"send.unknown"} {
		if newKinds[k] == 0 {
			r.fail("the new daemon did not record the cut send as %s", k)
		}
	}
	return nil
}

func addedKinds(a, b *Inv) map[string]int {
	out := map[string]int{}
	ta, tb := a.Tables["audit"], b.Tables["audit"]
	if ta == nil || tb == nil {
		return out
	}
	for k := range tb.Rows {
		if _, ok := ta.Rows[k]; !ok {
			out[tb.Info[k]]++
		}
	}
	return out
}

func readInventory(p string) (*Inv, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var inv Inv
	if err := json.Unmarshal(b, &inv); err != nil {
		return nil, err
	}
	return &inv, nil
}

func (c *Check) caseExplicitSettings(r *Result) error {
	r.Title = "Settings switched by the person in the older version stay"
	r.Compared = "approval in the chat switched on and then off in the older version, as the daemon reports it after the update"
	h, err := c.startOld("c9")
	if err != nil {
		return err
	}
	for _, on := range []bool{true, false} {
		if err := owner(h, "inchat.set", map[string]any{"on": on}); err != nil {
			return err
		}
	}
	before := settings(h)
	if _, err := c.updateTo(h, "new"); err != nil {
		return err
	}
	if _, err := h.StartDaemon(true); err != nil {
		return err
	}
	after := settings(h)
	changed, _ := compareSettings(before, after)
	for _, s := range changed {
		if strings.HasPrefix(s, "inchat.get.on:") {
			r.fail("approval in the chat, switched off in the older version, changed: %s", s)
			continue
		}
		if why := expectedSetting(s); why != "" {
			r.note("setting changed (%s): %s", why, s)
			continue
		}
		r.fail("setting changed: %s", s)
	}
	var ic struct {
		On bool `json:"on"`
	}
	if json.Unmarshal([]byte(after["inchat.get"]), &ic) != nil || ic.On {
		r.fail("approval in the chat is not off after the update: %s", after["inchat.get"])
	} else {
		r.note("approval in the chat stays off after the update (switched on, then off in the older version); %d settings compared", len(flatKeys(before)))
	}
	h.Stop()
	return nil
}

// --- the report -------------------------------------------------------------

func (c *Check) Report(path string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# Update check: %s (%s) -> %s (%s)\n\n", c.OldRev[:9], c.OldV, c.NewRev[:9], c.NewV)
	fmt.Fprintf(&b, "Run %s. Real built programs of both commits; made-up data; no network (proxies to a closed port, update check off); every program with its own HALYARD_HOME and pipe in the scratch folder.\n\n", time.Now().Format("2006-01-02 15:04"))
	b.WriteString("| Case | What was compared | Result | How proven |\n|---|---|---|---|\n")
	for _, r := range c.Results {
		res := "pass"
		if !r.Pass {
			res = "**FAIL**"
		}
		fmt.Fprintf(&b, "| %s %s | %s | %s | %s |\n", r.ID, r.Title, r.Compared, res, r.How)
	}
	for _, r := range c.Results {
		fmt.Fprintf(&b, "\n## %s %s\n\n", r.ID, r.Title)
		for _, n := range r.Notes {
			fmt.Fprintf(&b, "- %s\n", n)
		}
		var names []string
		for n := range r.Diffs {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			d := r.Diffs[n]
			fmt.Fprintf(&b, "\n%s, named differences:\n", n)
			seen := map[string]int{}
			var order []string
			for _, a := range d.Allowed {
				key := a
				if i := strings.Index(a, " row "); i > 0 && strings.Contains(a, "search index") {
					key = a[:i] + " rows (search index)"
				}
				if seen[key] == 0 {
					order = append(order, key)
				}
				seen[key]++
			}
			for _, k := range order {
				if seen[k] > 1 {
					fmt.Fprintf(&b, "- %s (x%d)\n", k, seen[k])
				} else {
					fmt.Fprintf(&b, "- %s\n", k)
				}
			}
			for _, p := range d.Problems {
				fmt.Fprintf(&b, "- PROBLEM: %s\n", p)
			}
		}
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}

// expectedSetting names a setting difference an update is meant to make,
// or "" for one nobody named.
func expectedSetting(s string) string {
	switch {
	case strings.HasPrefix(s, "update.get.current: "):
		return "expected: the installed version"
	case strings.HasPrefix(s, "inchat.get.on: false -> true"):
		return "known, F1 of review 103: approval in the chat is on by default since 28 Dec (owner); it was never switched in the older version, where no row meant off"
	}
	return ""
}
