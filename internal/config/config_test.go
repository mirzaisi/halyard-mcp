package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Every broken file fails closed.
func TestParseFailsClosed(t *testing.T) {
	bad := map[string]string{
		"typo key":           `{"read_policy":{"mode":"all_except_deny","denied":["15550101"]}}`,
		"unknown top key":    `{"read_polcy":{"mode":"allowlist"}}`,
		"bad mode":           `{"read_policy":{"mode":"everything"}}`,
		"name rule":          `{"read_policy":{"allow":["Family*"]}}`,
		"plain name":         `{"read_policy":{"deny":["Alice Example"]}}`,
		"bad JSON":           `{"read_policy":{"allow":["15550101"]}`,
		"trailing data":      `{"language":"en"} {"language":"tr"}`,
		"bad store policy":   `{"store_policy":"some"}`,
		"bad language":       `{"language":"xx"}`,
		"bad media kind":     `{"media":{"auto_download":["exe"]}}`,
		"bad JID server":     `{"read_policy":{"allow":["15550101@example.com"]}}`,
		"plus in JID":        `{"read_policy":{"deny":["+15550102@s.whatsapp.net"]}}`,
		"dashes in JID":      `{"read_policy":{"deny":["1-555-0102@s.whatsapp.net"]}}`,
		"brackets in JID":    `{"read_policy":{"deny":["(1)5550102@s.whatsapp.net"]}}`,
		"letters in LID":     `{"read_policy":{"deny":["x10000000000102@lid"]}}`,
		"plus in group":      `{"read_policy":{"deny":["+120363000000000002@g.us"]}}`,
		"python key removed": `{"transcribe":{"python":"C:/evil.exe"}}`,
		"bad model":          `{"transcribe":{"enabled":true,"model":"../../x"}}`,
		"huge limit":         `{"limits":{"max_output_chars":99999999}}`,
		"tiny output limit":  `{"limits":{"max_output_chars":999}}`,
		"negative limit":     `{"limits":{"max_messages_per_call":-1}}`,
		"bad timezone":       `{"timezone":"Mars/Base"}`,
		"wrong type":         `{"read_policy":{"allow":"15550101"}}`,
	}
	for name, js := range bad {
		if c, err := Parse([]byte(js)); err == nil {
			t.Errorf("%s: accepted (%+v)", name, c.Legacy)
		}
	}
}

func TestParseGood(t *testing.T) {
	js := "\xEF\xBB\xBF" + `{"read_policy":{"mode":"all_except_deny","allow":[],"deny":["+1 555 0102","120363000000000002@g.us","10000000000102@lid"]},
	 "flags":{"keywords":["urgent"],"people":["15550101"],"chats":[]},"language":"tr","timezone":"UTC"}`
	c, err := Parse([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	if c.Legacy == nil || c.Legacy.Mode != "all_except_deny" || len(c.Legacy.Deny) != 3 || c.Language != "tr" {
		t.Fatalf("%+v", c)
	}
	if c.Limits.MaxOutputChars == 0 || c.Limits.MaxMessagesPerCall == 0 {
		t.Fatal("defaults not filled")
	}
	if c.Location().String() != "UTC" {
		t.Fatal(c.Location())
	}
}

func TestDefaultHasNoReadListAndIsEnglish(t *testing.T) {
	d := Default()
	if d.Legacy != nil || d.Language != "en" || d.Transcribe.Enabled {
		t.Fatalf("%+v", d)
	}
	b, _ := json.Marshal(d)
	if strings.Contains(string(b), "read_policy") {
		t.Fatalf("a new config.json would contain a read list: %s", b)
	}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(d.Comment, "Claude") {
		t.Fatal("default text names a product")
	}
}

// A new install links as "Halyard"; a config.json written before keeps
// its name, so the window says what the phone already shows.
func TestDeviceName(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	c, err := Load(p)
	if err != nil || c.DeviceName != "Halyard" {
		t.Fatalf("new install: %v %q", err, c.DeviceName)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), `"device_name": "Halyard"`) {
		t.Fatalf("the new file does not say the name: %s", b)
	}
	old, err := Parse([]byte(`{"device_name": "Desktop"}`))
	if err != nil || old.DeviceName != "Desktop" {
		t.Fatalf("an existing config: %v %q", err, old.DeviceName)
	}
}

func TestCachedMissingFileCreatesDefaultAndBrokenFileFailsClosed(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	cc := &Cached{Path: p}
	c, err := cc.Get()
	if err != nil || c == nil || c.Legacy != nil {
		t.Fatalf("missing file: %v %+v", err, c)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("default file not written")
	}
	if err := os.WriteFile(p, []byte(`{"read_policy":{"mode":"all_except_deny","denied":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err = cc.Get()
	if err == nil || c != nil {
		t.Fatal("broken file did not fail closed (an old config must not keep working)")
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(`{"read_policy":{"mode":"allowlist","allow":["15550101"]}}`))
	f.Add([]byte(`{"limits":{"max_output_chars":10}}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		c, err := Parse(b)
		if err == nil && c.Legacy != nil && c.Legacy.Mode != "" && c.Legacy.Mode != "allowlist" && c.Legacy.Mode != "all_except_deny" {
			t.Fatalf("accepted mode %q", c.Legacy.Mode)
		}
	})
}

// A national number (leading 0) would match nothing,
// so a deny rule written that way would silently fail open.
func TestLeadingZeroEntriesRefused(t *testing.T) {
	for _, e := range []string{"05550102", "0 555 0102", "+0 555 0102", "(0)5550102", "05550102@s.whatsapp.net", "010000000000102@lid", "0120363000000000002@g.us"} {
		for _, list := range []string{"read_policy\":{\"deny", "read_policy\":{\"allow", "flags\":{\"people", "flags\":{\"chats"} {
			js := `{"` + list + `":["` + e + `"]}}`
			_, err := Parse([]byte(js))
			if err == nil {
				t.Errorf("%s accepted %q", list, e)
			} else if !strings.Contains(err.Error(), "international form") {
				t.Errorf("%q: error does not ask for the international form: %v", e, err)
			}
		}
	}
	if _, err := Parse([]byte(`{"read_policy":{"deny":["+1 555 0102","15550102@s.whatsapp.net","status@broadcast"]}}`)); err != nil {
		t.Fatalf("international forms refused: %v", err)
	}
}

// The smallest accepted limits.max_output_chars is MinOutputChars.
func TestSmallestOutputLimit(t *testing.T) {
	c, err := Parse([]byte(`{"limits":{"max_output_chars":1000}}`))
	if err != nil || c.Limits.MaxOutputChars != MinOutputChars {
		t.Fatalf("%v %+v", err, c)
	}
	if _, err := Parse([]byte(`{"limits":{"max_output_chars":300}}`)); err == nil || !strings.Contains(err.Error(), "at least 1000") {
		t.Fatalf("300: %v", err)
	}
}

// A hand-editing mistake names the file, the line and the
// column, and Check reports it as a state the window and the doctor read.
func TestMistakeNamesItsPlace(t *testing.T) {
	cases := []struct {
		name, js  string
		line, col int
		msg       string
	}{
		{"trailing comma", "{\n  \"language\": \"en\",\n  \"flags\": {\"keywords\": [\"a\",]}\n}", 3, 30, "invalid character ']'"},
		{"smart quotes", "{\n  \u201clanguage\u201d: \"en\"\n}", 2, 3, "invalid character '\u201c'"},
		{"unknown key", "{\n  \"language\": \"en\",\n  \"time_zone\": \"Europe/Istanbul\"\n}", 3, 3, `unknown field "time_zone"`},
	}
	dir := t.TempDir()
	for _, c := range cases {
		p := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "_")+".json")
		if err := os.WriteFile(p, []byte(c.js), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(p)
		var pe *ParseError
		if !errors.As(err, &pe) {
			t.Fatalf("%s: not a ParseError: %v", c.name, err)
		}
		if pe.Path != p || pe.Line != c.line || pe.Column != c.col || !strings.Contains(pe.Msg, c.msg) {
			t.Fatalf("%s: got %+v, want line %d column %d %q", c.name, pe, c.line, c.col, c.msg)
		}
		if s := err.Error(); !strings.Contains(s, p) || !strings.Contains(s, "line "+strconv.Itoa(c.line)) {
			t.Fatalf("%s: the text does not name the place: %s", c.name, s)
		}
		st := Check(p)
		if st.State != "broken" || st.Line != c.line || st.Column != c.col || st.Path != p {
			t.Fatalf("%s: state %+v", c.name, st)
		}
	}
	if st := Check(filepath.Join(dir, "none.json")); st.State != "missing" {
		t.Fatalf("missing file: %+v", st)
	}
	good := filepath.Join(dir, "good.json")
	_ = os.WriteFile(good, []byte(`{"language":"tr"}`), 0o600)
	if st := Check(good); st.State != "ok" {
		t.Fatalf("good file: %+v", st)
	}
	// a value out of range has no single place
	if _, err := Parse([]byte(`{"media":{"auto_download_days":-1}}`)); err == nil {
		t.Fatal("negative auto_download_days accepted")
	}
}

// The two new settings, their defaults and refusals.
func TestMediaDaysAndDisappearingSetting(t *testing.T) {
	c, err := Parse([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Media.AutoDownloadDays != 14 || c.Disappearing != DisappearingKeep {
		t.Fatalf("defaults: %d %q", c.Media.AutoDownloadDays, c.Disappearing)
	}
	c, err = Parse([]byte(`{"media":{"auto_download_days":3},"disappearing_messages":"hide_after_timer"}`))
	if err != nil || c.Media.AutoDownloadDays != 3 || c.Disappearing != DisappearingHide {
		t.Fatalf("set values: %+v %v", c, err)
	}
	if _, err := Parse([]byte(`{"disappearing_messages":"forget"}`)); err == nil {
		t.Fatal("unknown disappearing_messages value accepted")
	}
}
