package i18n

import (
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func fake(t *testing.T) *set {
	t.Helper()
	s, err := load(fstest.MapFS{
		"go/en.json":    {Data: []byte(`{"_status":"source","warn":"WARNING: %d days","plain":"hello %s","empty":"x","lang.fallback":"(shown in English)","trail":"line\n","day.0":"Sunday","layout.date":"2006-01-02"}`)},
		"go/de.json":    {Data: []byte(`{"_status":"machine","warn":"WARNUNG: %s Tage","plain":"","empty":"  ","lang.fallback":"(auf Englisch)","day.0":"Sonntag","layout.date":"02.01.2006"}`)},
		"go/tr.json":    {Data: []byte(`{"_status":"project","plain":"merhaba %s","trail":"satır\n"}`)},
		"go/keys.json":  {Data: []byte(`{"hello %s":"plain"}`)},
		"critical.json": {Data: []byte(`{"app":["x"],"go":["warn","trail"]}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFallback(t *testing.T) {
	s := fake(t)
	de := s.lang("de")
	// other verbs than English: never used; critical, so English with the note
	if got := de.T("warn", 3); got != "WARNING: 3 days (auf Englisch)" {
		t.Fatalf("critical with wrong verbs: %q", got)
	}
	// empty: English, no note (not critical)
	if got := de.T("plain", "x"); got != "hello x" {
		t.Fatalf("empty text: %q", got)
	}
	if got := de.T("empty"); got != "x" {
		t.Fatalf("blank text: %q", got)
	}
	// missing critical: the note goes before the trailing line break
	if got := de.T("trail"); got != "line (auf Englisch)\n" {
		t.Fatalf("missing critical: %q", got)
	}
	// the note itself missing: the English note
	tr := s.lang("tr")
	if got := tr.T("warn", 2); got != "WARNING: 2 days (shown in English)" {
		t.Fatalf("no note in the language: %q", got)
	}
	if got := tr.T("plain", "a"); got != "merhaba a" {
		t.Fatalf("translated: %q", got)
	}
	// English never gets a note; an unknown key comes back as itself
	if got := s.lang("en").T("warn", 1); got != "WARNING: 1 days" {
		t.Fatalf("english: %q", got)
	}
	if got := de.T("no.such.key"); got != "no.such.key" {
		t.Fatalf("unknown key: %q", got)
	}
}

func TestFilesAndMatching(t *testing.T) {
	s := fake(t)
	if strings.Join(s.codes, ",") != "en,de,tr" {
		t.Fatalf("languages: %v (keys.json must not be one)", s.codes)
	}
	for in, want := range map[string]string{"de": "de", "de-AT": "de", "DE": "de", "tr_TR": "tr", "fr": "en", "": "en"} {
		if got := s.lang(in).Lang(); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	d := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC) // a Sunday
	de := s.lang("de")
	if de.Day(d.Weekday()) != "Sonntag" || de.Date(d) != "06.12.2026" {
		t.Fatalf("german date: %s %s", de.Day(d.Weekday()), de.Date(d))
	}
	if _, err := load(fstest.MapFS{"go/de.json": {Data: []byte(`{}`)}}); err == nil {
		t.Fatal("no English file must fail")
	}
}

// The embedded files: six languages, English first, pt matches pt-BR, every
// language has every English key usable, and every critical key exists.
func TestEmbedded(t *testing.T) {
	langs := Languages()
	if len(langs) < 6 || langs[0] != "en" {
		t.Fatalf("languages: %v", langs)
	}
	if New("pt-PT").Lang() != "pt-BR" || New("ar-EG").Lang() != "ar" {
		t.Fatal("language part matching")
	}
	en := Keys("en")
	if _, ok := en[FallbackKey]; !ok {
		t.Fatal("no fallback note")
	}
	for k := range all.critical {
		if _, ok := en[k]; !ok {
			t.Errorf("critical key %s has no English text", k)
		}
	}
	for _, l := range langs {
		got := Keys(l)
		for k := range en {
			if _, ok := got[k]; !ok {
				t.Errorf("%s: %s is missing, empty or has other verbs", l, k)
			}
		}
		if Status(l) == "" {
			t.Errorf("%s: no _status", l)
		}
		d := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
		x := New(l)
		if x.Day(d.Weekday()) == "day.0" || !strings.Contains(x.Date(d), "2026") || !strings.Contains(x.ShortDate(d), "12") {
			t.Errorf("%s: dates %q %q %q", l, x.Day(d.Weekday()), x.Date(d), x.ShortDate(d))
		}
	}
	if Status("en") != "source" {
		t.Fatal("English is the source")
	}
}
