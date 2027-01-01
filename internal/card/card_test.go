package card

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"halyard/internal/i18n"
)

// Every card text exists in every language, in that language.
func TestTextsInEveryLanguage(t *testing.T) {
	en := Texts(i18n.New("en"))
	for _, lang := range i18n.Languages() {
		tx := Texts(i18n.New(lang))
		if tx["lang"] != lang {
			t.Fatalf("%s: lang %q", lang, tx["lang"])
		}
		for _, k := range textKeys {
			if tx[k] == "" || tx[k] == "card."+k {
				t.Errorf("%s: %s has no text", lang, k)
			}
			if strings.Contains(tx[k], i18n.New(lang).T(i18n.FallbackKey)) {
				t.Errorf("%s: %s falls back to English", lang, k)
			}
		}
		// the button names are in the language (the place-holder texts may match)
		if lang != "en" && (tx["send"] == en["send"] || tx["not_now"] == en["not_now"]) {
			t.Errorf("%s: buttons in English", lang)
		}
	}
	if Texts(i18n.New("ar"))["dir"] != "rtl" || Texts(i18n.New("de"))["dir"] != "ltr" {
		t.Fatal("dir")
	}
}

// The page fetches nothing, uses only texts Halyard gives it and calls only
// the card's own tools.
func TestPage(t *testing.T) {
	for _, want := range []string{"default-src 'none'", "connect-src 'none'", "form-action 'none'", ToolSend, ToolDismiss, ToolState, MetaKey} {
		if !strings.Contains(Page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if regexp.MustCompile(`https?://|fetch\(|XMLHttpRequest|WebSocket|innerHTML|insertAdjacentHTML|document\.write|eval\(`).MatchString(Page) {
		t.Fatal("the page can reach the network or write markup")
	}
	for _, m := range regexp.MustCompile(`"name":\s*"?([a-z_]+)"?|name: (?:send \? )?"([a-z_]+)"`).FindAllStringSubmatch(Page, -1) {
		for _, n := range m[1:] {
			if strings.HasPrefix(n, "halyard_") && !AppOnly(n) {
				t.Errorf("the page calls %s", n)
			}
		}
	}
	known := append(slices.Clone(textKeys), "lang", "dir")
	// the chooser's own texts are checked by TestChooser; CT.x in a page is the chooser's
	for _, m := range regexp.MustCompile(`\bT\["([a-z_.]+)"\]|\bT\.([a-z_]+)`).FindAllStringSubmatch(strings.Replace(Page, chatsJS, "", 1), -1) {
		k := m[1] + m[2]
		if !slices.Contains(known, k) {
			t.Errorf("the page uses the text %q, which Halyard does not give it", k)
		}
	}
	for _, k := range textKeys {
		// st.* texts are also chosen by the press's outcome code (T["st." + out])
		if !strings.Contains(Page, `T["`+k+`"]`) && !strings.Contains(Page, "T."+k) && !strings.HasPrefix(k, "st.") {
			t.Errorf("text %s is never used", k)
		}
	}
}

// The card shows hidden characters by the window's own rule: the lines between the markers are the same in app/ui/core.js, which
// app/ui/tools/check.js tests against draft.HiddenRune for every code point
// and against internal/draft/testdata/shown.json.
func TestHiddenRuleIsTheWindows(t *testing.T) {
	const begin, end = "// ---- hidden-character rule: begin", "// ---- hidden-character rule: end"
	block := func(name, s string) string {
		s = strings.ReplaceAll(s, "\r\n", "\n")
		i, j := strings.Index(s, begin), strings.Index(s, end)
		if i < 0 || j < i || strings.Count(s, begin) != 1 {
			t.Fatalf("%s has no single hidden-character block", name)
		}
		return s[i:j]
	}
	core, err := os.ReadFile(filepath.Join("..", "..", "app", "ui", "core.js"))
	if err != nil {
		t.Fatal(err)
	}
	if block("core.js", string(core)) != block("draft-card.html", Page) || block("core.js", string(core)) != block("setup-card.html", SetupPage) {
		t.Fatal("hidden.js's hidden-character rule is not app/ui/core.js's: copy the block between the markers")
	}
	for _, want := range []string{"function render(el, s)", "benign(s, m.index, m[0])", "windowOnly = hidden"} {
		if !strings.Contains(Page, want) {
			t.Errorf("the page does not draw with the rule: %q missing", want)
		}
	}
}

// Claude Desktop names itself "local-agent-mode-" and the person's server
// entry: the card is on for it whatever the entry is called, and it is shown
// as "Claude Desktop", never by the raw name. Nothing else matches.
func TestClaudeDesktopByPrefix(t *testing.T) {
	for _, c := range []struct {
		client string
		on     bool
		shown  string
	}{
		{"local-agent-mode-halyard", true, "Claude Desktop"},
		{"local-agent-mode-halyard-demo", true, "Claude Desktop"},
		{"local-agent-mode-x", true, "Claude Desktop"},
		{"local-agent-mode-", false, "local-agent-mode-"},
		{"Local-agent-mode-halyard", false, "Local-agent-mode-halyard"},
		{"xlocal-agent-mode-halyard", false, "xlocal-agent-mode-halyard"},
		{"claude-ai", false, "claude-ai"},
		{"Example AI", false, "Example AI"},
		{"", false, ""},
	} {
		if got := DefaultFor(c.client); got != c.on {
			t.Errorf("DefaultFor(%q) = %v, want %v", c.client, got, c.on)
		}
		if got := ShownName(c.client); got != c.shown {
			t.Errorf("ShownName(%q) = %q, want %q", c.client, got, c.shown)
		}
	}
	if got := ShownNames(); !slices.Equal(got, []string{"Claude Desktop"}) {
		t.Fatalf("ShownNames = %q", got)
	}
	if got, want := ShownNameSQL("client"), "(CASE WHEN length(client) > 17 AND substr(client, 1, 17) = 'local-agent-mode-' THEN 'Claude Desktop' ELSE client END)"; got != want {
		t.Fatalf("ShownNameSQL = %q, want %q", got, want)
	}
}

// The setup card's texts exist in every language, in that language, and use
// none of the words a person setting up Halyard does not need.
func TestSetupTextsInEveryLanguage(t *testing.T) {
	en := SetupTexts(i18n.New("en"))
	for _, lang := range i18n.Languages() {
		tx := SetupTexts(i18n.New(lang))
		for _, k := range setupKeys {
			if tx[k] == "" || tx[k] == "setupcard."+k {
				t.Errorf("%s: %s has no text", lang, k)
			}
			if lang != "en" && tx[k] == en[k] {
				t.Errorf("%s: %s is the English text", lang, k)
			}
			if regexp.MustCompile(`(?i)daemon|\bmcp\b|server|allowlist|allow-list`).MatchString(tx[k]) {
				t.Errorf("%s: %s uses a word for the parts: %q", lang, k, tx[k])
			}
		}
		if !strings.Contains(tx["progress"], "{n}") {
			t.Errorf("%s: progress has no {n}", lang)
		}
	}
	for _, w := range SetupWhy {
		if !slices.Contains(setupKeys, "why."+w) {
			t.Errorf("reason %s has no text", w)
		}
	}
	// the Send card's old clock word is gone
	if l := i18n.New("en"); l.T("card.sent_clock") != "card.sent_clock" {
		t.Error("card.sent_clock is still a text")
	}
}

// Both pages carry the shared look and messages once, in place, and no
// marker is left.
func TestSharedParts(t *testing.T) {
	for name, p := range map[string]string{"draft": Page, "setup": SetupPage} {
		if strings.Contains(p, "/*@card.css*/") || strings.Contains(p, "/*@card.js*/") {
			t.Errorf("%s: a marker is left", name)
		}
		if strings.Count(p, sharedCSS) != 1 || strings.Count(p, sharedJS) != 1 {
			t.Errorf("%s: the shared parts are not in it once", name)
		}
		if !strings.Contains(p, "HyCard.start(") {
			t.Errorf("%s: does not start the shared messages", name)
		}
	}
	// one source: the pages do not copy the tokens or the message code
	for _, own := range []string{draftPage, setupPage} {
		if strings.Contains(own, "--accent:") || strings.Contains(own, "ui/initialize") || strings.Contains(own, "postMessage") {
			t.Error("a page copies what card.css or card.js holds")
		}
	}
}

// The setup card fetches nothing, uses only texts Halyard gives it, calls
// only its own app-only tools, and shows no code to scan, chat or number.
func TestSetupPage(t *testing.T) {
	for _, want := range []string{"default-src 'none'", "connect-src 'none'", "form-action 'none'", ToolSetupState, ToolSetupOpen, SetupMetaKey} {
		if !strings.Contains(SetupPage, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if regexp.MustCompile(`https?://|fetch\(|XMLHttpRequest|WebSocket|innerHTML|insertAdjacentHTML|document\.write|eval\(|<img|<canvas`).MatchString(SetupPage) {
		t.Fatal("the page can reach the network, write markup or draw a picture")
	}
	for _, m := range regexp.MustCompile(`name: "([a-z_]+)"`).FindAllStringSubmatch(setupPage, -1) {
		if n := m[1]; n != ToolSetupState && n != ToolSetupOpen {
			t.Errorf("the page calls %s", n)
		}
	}
	known := append(slices.Clone(setupKeys), "lang", "dir")
	for _, m := range regexp.MustCompile(`\bT\["([a-z_.0-9]+)"\]|\bT\.([a-z_0-9]+)`).FindAllStringSubmatch(setupPage, -1) {
		if k := m[1] + m[2]; !slices.Contains(known, k) {
			t.Errorf("the page uses the text %q, which Halyard does not give it", k)
		}
	}
	for _, k := range setupKeys {
		// why.* texts are chosen by the reason code (T["why." + why])
		if !strings.Contains(setupPage, `T["`+k+`"]`) && !strings.Contains(setupPage, "T."+k) && !strings.HasPrefix(k, "why.") {
			t.Errorf("text %s is never used", k)
		}
	}
	// the page knows every reason Halyard gives, and no other
	m := regexp.MustCompile(`const WHY = \[([^\]]*)\]`).FindStringSubmatch(setupPage)
	if m == nil {
		t.Fatal("no WHY list")
	}
	var got []string
	for _, q := range regexp.MustCompile(`"([a-z_]+)"`).FindAllStringSubmatch(m[1], -1) {
		got = append(got, q[1])
	}
	if !slices.Equal(got, SetupWhy) {
		t.Fatalf("WHY = %v, want %v", got, SetupWhy)
	}
}

// The window opens only at the setup card's pages; any other name is not a
// page.
func TestWindowURL(t *testing.T) {
	for page, want := range map[string]string{"start": "/", "link": "/#screen=setup&step=link", "chats": "/#screen=chats", "settings": "/#screen=settings", "approvals": "/#screen=approvals"} {
		if u, ok := WindowURL(page); !ok || u != want {
			t.Errorf("%s: %q %v", page, u, ok)
		}
	}
	for _, bad := range []string{"", "home", "Link", "link ", "../x", "screen=chats", "javascript:alert(1)", "https://example.com"} {
		if u, ok := WindowURL(bad); ok || u != "" {
			t.Errorf("%q is a page: %q", bad, u)
		}
	}
	if !AppOnly(ToolSetupState) || !AppOnly(ToolSetupOpen) {
		t.Fatal("the setup card's tools are not app-only")
	}
}

// The chooser (chats.js) and the hidden-character rule (hidden.js) are in
// both pages once, inside the page's own script; the chooser fetches
// nothing, writes no markup, calls only its own app-only tools and uses only
// texts Halyard gives it.
func TestChooser(t *testing.T) {
	for name, p := range map[string]string{"draft": Page, "setup": SetupPage} {
		if strings.Contains(p, "/*@hidden.js*/") || strings.Contains(p, "/*@chats.js*/") {
			t.Errorf("%s: a marker is left", name)
		}
		if strings.Count(p, chatsJS) != 1 || strings.Count(p, hiddenJS) != 1 || strings.Count(p, "function hyChooser(") != 1 {
			t.Errorf("%s: the chooser or the hidden-character rule is not in it once", name)
		}
		if !strings.Contains(p, "hyChooser({") {
			t.Errorf("%s: never shows the chooser", name)
		}
	}
	if regexp.MustCompile(`https?://|fetch\(|XMLHttpRequest|WebSocket|innerHTML|outerHTML|insertAdjacentHTML|document\.write|eval\(|new Function`).MatchString(chatsJS) {
		t.Fatal("the chooser can reach the network or write markup")
	}
	for _, m := range regexp.MustCompile(`name: "([a-z_]+)"`).FindAllStringSubmatch(chatsJS, -1) {
		if n := m[1]; n != ToolChatsList && n != ToolChatsAllow {
			t.Errorf("the chooser calls %s", n)
		}
	}
	if !AppOnly(ToolChatsList) || !AppOnly(ToolChatsAllow) {
		t.Fatal("the chooser's tools are not app-only")
	}
	if !strings.Contains(chatsJS, ChatsMetaKey) {
		t.Errorf("the chooser does not read %s", ChatsMetaKey)
	}
	// names are drawn by the rule, as text: render() from hidden.js, never textContent of a name
	for _, want := range []string{"render(b, oneLine(s))", "const NAME_MAX = 60", `replace(/\s+/gu, " ")`} {
		if !strings.Contains(chatsJS, want) {
			t.Errorf("the chooser does not draw names by the rule: %q missing", want)
		}
	}
	known := append(slices.Clone(chatsKeys), "lang", "dir")
	for _, m := range regexp.MustCompile(`T\["([a-z_.0-9]+)"\]|T\.([a-z_0-9]+)`).FindAllStringSubmatch(chatsJS, -1) {
		if k := m[1] + m[2]; !slices.Contains(known, k) {
			t.Errorf("the chooser uses the text %q, which Halyard does not give it", k)
		}
	}
	pages := chatsJS + draftPage + setupPage
	for _, k := range chatsKeys {
		// e.* texts are chosen by the press's outcome code (T["e." + code])
		if !strings.Contains(pages, `T["`+k+`"]`) && !strings.Contains(pages, "T."+k) && !strings.HasPrefix(k, "e.") {
			t.Errorf("chooser text %s is never used", k)
		}
	}
	// the setup card's own part still shows no chat: only the chooser does
	if strings.Contains(setupPage, "halyard_chats_") {
		t.Error("the setup card's own script calls the chooser's tools")
	}
}

// The chooser's texts exist in every language, in that language, with their
// place-holders, and use no word for Halyard's parts.
func TestChooserTextsInEveryLanguage(t *testing.T) {
	en := ChatsTexts(i18n.New("en"))
	for _, lang := range i18n.Languages() {
		tx := ChatsTexts(i18n.New(lang))
		for _, k := range chatsKeys {
			if tx[k] == "" || tx[k] == "chatscard."+k {
				t.Errorf("%s: %s has no text", lang, k)
			}
			if lang != "en" && tx[k] == en[k] && k != "open" && !(lang == "de" && k == "person") {
				t.Errorf("%s: %s is the English text", lang, k)
			}
			if regexp.MustCompile(`(?i)daemon|\bmcp\b|server|allowlist|allow-list|policy`).MatchString(tx[k]) && k != "model.allowed" {
				t.Errorf("%s: %s uses a word for the parts: %q", lang, k, tx[k])
			}
			for _, ph := range []string{"{n}", "{date}", "{name}"} {
				if strings.Contains(en[k], ph) != strings.Contains(tx[k], ph) {
					t.Errorf("%s: %s and English differ in %s", lang, k, ph)
				}
			}
		}
		if !strings.Contains(tx["model.allowed"], "wa_list_chats") {
			t.Errorf("%s: model.allowed does not name wa_list_chats", lang)
		}
	}
	if ChatsTexts(i18n.New("ar"))["dir"] != "rtl" {
		t.Fatal("dir")
	}
}
