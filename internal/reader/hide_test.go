package reader

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"halyard/internal/archive"
	"halyard/internal/i18n"
	"halyard/internal/ipc"
	"halyard/internal/tools"
	"halyard/test/seed"
)

// made-up secrets: a code and a published test card number
const (
	secretCode = "482193"
	secretCard = "4111 1111 1111 1111"
)

// hideRig adds messages with a code or a card number in every place a tool
// shows message-derived text: the text, an edit, another person's edit
// attempt, a voice transcript, a file name, and a saved summary.
func hideRig(t *testing.T, lang string) (*rig, map[string]int64) {
	t.Helper()
	g := newRig(t, inLanguage(`{"read_policy":{"mode":"allowlist","allow":["+1 555 0101","120363000000000001@g.us"],"deny":["15550102"]}}`, lang))
	at := seed.Base.Add(70 * time.Hour)
	ids := map[string]int64{}
	add := func(key string, m *archive.Message) {
		m.TS, m.Source = at, "live"
		at = at.Add(time.Minute)
		ids[key] = secInsertMsg(t, g, m)
	}
	add("text", &archive.Message{ChatJID: seed.Alice, MsgID: "H1", SenderJID: seed.Alice, Kind: "text", Body: "Your Example verification code is " + secretCode + ". Do not share it."})
	add("card", &archive.Message{ChatJID: seed.Alice, MsgID: "H2", SenderJID: seed.Alice, Kind: "text", Body: "my card is " + secretCard + " for the tickets"})
	add("edit", &archive.Message{ChatJID: seed.Alice, MsgID: "H3", SenderJID: seed.Alice, Kind: "text", Body: "wait, the code follows"})
	secEvent(t, g, &archive.Event{ChatJID: seed.Alice, EventMsgID: "E3", TargetID: "H3", Kind: "edit", ActorJID: seed.Alice, Body: "the code is " + secretCode, TS: at})
	add("file", &archive.Message{ChatJID: seed.Alice, MsgID: "H4", SenderJID: seed.Alice, Kind: "document", Body: "", MediaName: "card " + strings.ReplaceAll(secretCard, " ", "") + ".pdf", MediaMime: "application/pdf"})
	add("voice", &archive.Message{ChatJID: seed.Alice, MsgID: "H5", SenderJID: seed.Alice, Kind: "voice", Body: "", MediaMime: "audio/ogg"})
	tx, _ := g.db.BeginTx(context.Background(), nil)
	if err := archive.InsertTranscript(context.Background(), tx, seed.Alice, "H5", "the code is "+secretCode+" okay", "en", "tiny"); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit()
	add("group", &archive.Message{ChatJID: seed.GroupA, MsgID: "H6", SenderJID: seed.Alice, Kind: "text", Body: "foreign edit target"})
	secEvent(t, g, &archive.Event{ChatJID: seed.GroupA, EventMsgID: "E6", TargetID: "H6", Kind: "edit", ActorJID: seed.Stranger, Body: "code " + secretCode, TS: at})
	// the same code again: before its code word, inside a link between other
	// numbers, joined to another number
	add("repeat", &archive.Message{ChatJID: seed.Alice, MsgID: "H8", SenderJID: seed.Alice, Kind: "text", Body: secretCode + " is your code. Never give " + secretCode + " to anybody."})
	add("link", &archive.Message{ChatJID: seed.Alice, MsgID: "H9", SenderJID: seed.Alice, Kind: "text", Body: "Tu código es " + secretCode + " https://example.com/u/17/" + secretCode + "/01, ref 77-" + secretCode})
	add("plain", &archive.Message{ChatJID: seed.Alice, MsgID: "H7", SenderJID: seed.Alice, Kind: "text", Body: "meet at 14:30, room 4012, it costs $1500, call +1 555 0142"})
	return g, ids
}

var digitRun = regexp.MustCompile(`[0-9]+`)

// pubIDs is the set of public ids of every message in the archive, as the
// answers write them.
func (g *rig) pubIDs(t *testing.T) map[string]bool {
	t.Helper()
	ids, err := g.r.ids(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rows, err := g.db.Query(`SELECT rid FROM messages`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var rid int64
		if err := rows.Scan(&rid); err != nil {
			t.Fatal(err)
		}
		out[strconv.FormatInt(ids.Pub(rid), 10)] = true
	}
	return out
}

// noSecret fails when the answer shows the code or card number, or a part of
// them. The two random parts of an answer are masked exactly first, so that
// chance can never fail the test (it did once: a marker 4f48215b98c7 holds
// the code's digits 4821): the data block's marker (wa-data id="<12 hex
// digits>", new for every answer) and the public message ids (random 40-bit
// numbers, "#854054821968", "id=854054821968"), each only where it is a whole
// run of digits equal to the id of a message in the archive.
func noSecret(t *testing.T, g *rig, what string, resp ipc.Response) {
	t.Helper()
	if s := secretShown(resp.Text, g.pubIDs(t)); s != "" {
		t.Errorf("%s shows %q:\n%s", what, s, resp.Text)
	}
}

// secretShown is the part of the code or card number the answer shows
// outside its random parts, "" for none.
func secretShown(answer string, pub map[string]bool) string {
	text := dataID.ReplaceAllString(answer, `wa-data id="ID"`)
	text = digitRun.ReplaceAllStringFunc(text, func(d string) string {
		if pub[d] {
			return "ID"
		}
		return d
	})
	for _, s := range []string{secretCode, secretCard, strings.ReplaceAll(secretCard, " ", ""), "4821", "1111 1111"} {
		if strings.Contains(text, s) {
			return s
		}
	}
	return ""
}

// The random parts that once failed the test by chance no longer can, and
// the code is still found everywhere else, also next to them.
func TestSecretShownIgnoresOnlyTheRandomParts(t *testing.T) {
	pub := map[string]bool{"854054821968": true, "48219": true}
	for _, quiet := range []string{
		"<wa-data id=\"4f48215b98c7\">\n#854054821968 10:00 Alice: hi\n</wa-data id=\"4f48215b98c7\">\n",
		"#48219 is a short public id; id=854054821968",
		"room 4012, $1500, +1 555 0142",
	} {
		if s := secretShown(quiet, pub); s != "" {
			t.Errorf("%q: %q", quiet, s)
		}
	}
	for _, loud := range []string{
		"<wa-data id=\"4f48215b98c7\">\n#854054821968 the code is " + secretCode + "\n",
		"#8540548219680",
		"wa-data id=\"4f4821\"",
		"ref 77-4821",
		"card " + secretCard,
	} {
		if secretShown(loud, pub) == "" {
			t.Errorf("%q: not found", loud)
		}
	}
}

// Every tool that shows message-derived text hides codes and card numbers,
// in every language, and says so with the marked placeholder.
func TestCodesAndCardsHiddenInEveryTool(t *testing.T) {
	everyLanguage(t, codesAndCardsHiddenInEveryTool)
}

func codesAndCardsHiddenInEveryTool(t *testing.T, lang string) {
	g, ids := hideRig(t, lang)
	l := i18n.New(lang)
	codeMark, cardMark := l.T("hide.code"), l.T("hide.card")
	// a summary with a code in it (the assistant wrote it; it is shown back hidden)
	_ = g.call(t, tools.Read, tools.ReadIn{Chat: seed.Alice, NewOnly: true})
	if r := g.call(t, tools.SaveSummary, tools.SummaryIn{Chat: seed.Alice, Summary: "Alice sent the code " + secretCode + " and a card " + secretCard}); r.IsError {
		t.Fatal(r.Text)
	}
	calls := []struct {
		name string
		in   any
	}{
		{tools.Read, tools.ReadIn{Chat: seed.Alice}},
		{tools.Read, tools.ReadIn{Chat: seed.Alice, Full: true, FromStart: true, Limit: 500}},
		{tools.Read, tools.ReadIn{Chat: seed.Alice, Since: "2026-12-11"}},
		{tools.Read, tools.ReadIn{Chat: seed.GroupA}},
		{tools.Search, tools.SearchIn{Query: "code"}},
		{tools.Search, tools.SearchIn{Query: "card"}},
		{tools.Overview, tools.OverviewIn{Since: "30d"}},
		{tools.ChatContext, tools.ContextIn{Chat: seed.Alice}},
		{tools.ListChats, tools.ListIn{}},
		{tools.Status, tools.StatusIn{}},
	}
	for key, rid := range ids {
		calls = append(calls, struct {
			name string
			in   any
		}{tools.GetMessage, tools.GetIn{ID: g.pub(t, rid)}})
		calls = append(calls, struct {
			name string
			in   any
		}{tools.Read, tools.ReadIn{Chat: seed.Alice, Around: g.pub(t, rid)}})
		_ = key
	}
	sawCode, sawCard := false, false
	for _, c := range calls {
		resp := g.call(t, c.name, c.in)
		noSecret(t, g, c.name, resp)
		sawCode = sawCode || strings.Contains(resp.Text, codeMark)
		sawCard = sawCard || strings.Contains(resp.Text, cardMark)
	}
	if !sawCode || !sawCard {
		t.Fatalf("placeholders not seen: code %v card %v", sawCode, sawCard)
	}
	// one message, all its parts: text, edit, transcript, file name
	for _, key := range []string{"text", "card", "edit", "file", "voice", "repeat", "link"} {
		resp := g.call(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, ids[key])})
		if !strings.Contains(resp.Text, codeMark) && !strings.Contains(resp.Text, cardMark) {
			t.Errorf("%s: no placeholder:\n%s", key, resp.Text)
		}
	}
	// ordinary numbers stay
	if resp := g.call(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, ids["plain"])}); !strings.Contains(resp.Text, "4012") || !strings.Contains(resp.Text, "1500") || strings.Contains(resp.Text, codeMark) {
		t.Errorf("an ordinary message changed:\n%s", resp.Text)
	}
	// the archive keeps the original
	var body string
	_ = g.db.QueryRow(`SELECT body FROM messages WHERE msg_id = 'H1'`).Scan(&body)
	if !strings.Contains(body, secretCode) {
		t.Fatal("the archive lost the original")
	}
}

// Search never confirms a hidden code: a query that only a hidden code (or
// card number) matches finds nothing, also by prefix, while the same query
// finds it once the person switched hiding off.
func TestSearchDoesNotConfirmAHiddenCode(t *testing.T) {
	everyLanguage(t, func(t *testing.T, lang string) {
		g, _ := hideRig(t, lang)
		none := i18n.New(lang).T("search.none")
		for _, q := range []string{secretCode, "4821", "48219", "4111", "1111", "4111111111111111", "code " + secretCode} {
			resp := g.call(t, tools.Search, tools.SearchIn{Query: q})
			noSecret(t, g, "search "+q, resp)
			if strings.Contains(q, " ") {
				continue // "code" alone matches visible text
			}
			if !strings.Contains(resp.Text, none) {
				t.Errorf("search %q found something:\n%s", q, resp.Text)
			}
		}
		// visible words of the same messages are still found
		if resp := g.call(t, tools.Search, tools.SearchIn{Query: "verification"}); strings.Contains(resp.Text, none) {
			t.Errorf("visible word not found:\n%s", resp.Text)
		}
		// with hiding off the code is found (and shown)
		g.r.Hiding = func(context.Context) bool { return false }
		if resp := g.call(t, tools.Search, tools.SearchIn{Query: secretCode}); !strings.Contains(resp.Text, secretCode) {
			t.Errorf("hiding off: not found:\n%s", resp.Text)
		}
	})
}

// A page of hits that only hidden codes explain is skipped, and the search
// still fills its page from older visible hits.
func TestSearchSkipsHiddenHitsAndFillsThePage(t *testing.T) {
	g := newRig(t, `{"read_policy":{"allow":["15550101"]}}`)
	at := seed.Base.Add(60 * time.Hour)
	secInsertMsg(t, g, &archive.Message{ChatJID: seed.Alice, MsgID: "V1", SenderJID: seed.Alice, Kind: "text", Body: "token visible one", TS: at, Source: "live"})
	for i := 0; i < 60; i++ {
		at = at.Add(time.Minute)
		secInsertMsg(t, g, &archive.Message{ChatJID: seed.Alice, MsgID: "C" + itoa(int64(i)), SenderJID: seed.Alice, Kind: "text", Body: "token " + itoa(int64(700000+i)), TS: at, Source: "live"})
	}
	resp := g.call(t, tools.Search, tools.SearchIn{Query: "70000", Limit: 5})
	if !strings.Contains(resp.Text, i18n.New("en").T("search.none")) {
		t.Fatalf("hidden codes found by prefix:\n%s", resp.Text)
	}
	resp = g.call(t, tools.Search, tools.SearchIn{Query: "token", Limit: 5})
	if strings.Contains(noRandom(resp.Text), "70000") {
		t.Fatalf("code shown:\n%s", resp.Text)
	}
	if !strings.Contains(resp.Text, i18n.New("en").T("hide.code")) {
		t.Fatalf("visible hits with hidden codes left out:\n%s", resp.Text)
	}
}

// A message with a hidden part never counts as shown in full: no read
// receipt for it while private reading is off.
func TestHiddenMessageNeverReportedAsShown(t *testing.T) {
	g, ids := hideRig(t, "en")
	for _, key := range []string{"text", "card", "edit", "voice"} {
		_, refs := g.callShown(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, ids[key])})
		if len(refs) != 0 {
			t.Errorf("%s reported as shown in full", key)
		}
	}
	_, refs := g.callShown(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, ids["plain"])})
	if len(refs) != 1 {
		t.Fatal("an ordinary message was not reported")
	}
}

// With hiding off (the person's signed choice), the tools show what was
// written; wa_status says which way it is.
func TestHidingOffShowsCodesAndStatusSaysSo(t *testing.T) {
	everyLanguage(t, func(t *testing.T, lang string) {
		g, ids := hideRig(t, lang)
		l := i18n.New(lang)
		if s := g.call(t, tools.Status, tools.StatusIn{}).Text; !strings.Contains(s, l.T("status.hiding_on")) {
			t.Fatalf("status without the hiding line:\n%s", s)
		}
		g.r.Hiding = func(context.Context) bool { return false }
		if s := g.call(t, tools.Status, tools.StatusIn{}).Text; !strings.Contains(s, l.T("status.hiding_off")) {
			t.Fatalf("status after switching off:\n%s", s)
		}
		if resp := g.call(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, ids["text"])}); !strings.Contains(resp.Text, secretCode) {
			t.Fatalf("hiding off: code not shown:\n%s", resp.Text)
		}
		// nil means hidden (a reader without the setting)
		g.r.Hiding = nil
		noSecret(t, g, "nil setting", g.call(t, tools.GetMessage, tools.GetIn{ID: g.pub(t, ids["text"])}))
	})
}

// The placeholders themselves never look like a code or card number.
func TestPlaceholdersHoldNoDigits(t *testing.T) {
	for _, lang := range i18n.Languages() {
		l := i18n.New(lang)
		for _, k := range []string{"hide.code", "hide.card"} {
			if s := l.T(k); s == "" || strings.ContainsAny(s, "0123456789") {
				t.Errorf("%s %s: %q", lang, k, s)
			}
		}
	}
}
