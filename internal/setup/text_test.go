package setup

import (
	"strings"
	"testing"

	"halyard/internal/i18n"
)

// Every text of this package exists in every language, and the language
// changes only the wording: the doctor's checks, levels and fixes stay.
func TestTextsInEveryLanguage(t *testing.T) {
	t.Cleanup(func() { UseLanguage("en") })
	en := Texts()
	if len(en) < 70 {
		t.Fatalf("only %d texts", len(en))
	}
	f := newDoctorFixture(t)
	UseLanguage("en")
	base := Doctor(f.in, f.pr)
	for _, lang := range i18n.Languages() {
		UseLanguage(lang)
		if Language() != lang {
			t.Fatalf("%s: in use %s", lang, Language())
		}
		note := i18n.New(lang).T(i18n.FallbackKey)
		for k := range en {
			tab := i18n.Keys(lang)
			if _, ok := tab[prefix+string(k)]; !ok {
				t.Errorf("%s: %s is missing, empty or has other verbs", lang, k)
			}
			if s := (&Error{Key: k, Args: []any{"x", 1, 2}}).Error(); strings.TrimSpace(s) == "" || s == string(k) || strings.Contains(s, note) {
				t.Errorf("%s: %s reads %q", lang, k, s)
			}
		}
		r := Doctor(f.in, f.pr)
		if len(r.Checks) != len(base.Checks) || r.OK != base.OK {
			t.Fatalf("%s: doctor differs", lang)
		}
		for i, c := range r.Checks {
			b := base.Checks[i]
			if c.ID != b.ID || c.Level != b.Level || c.Fix != b.Fix {
				t.Errorf("%s: %+v differs from English %+v beyond the wording", lang, c, b)
			}
		}
		if !strings.HasSuffix(r.Text(), T(DocAllGood)+"\n") && !strings.HasSuffix(r.Text(), T(DocSomeFailed)+"\n") {
			t.Errorf("%s: report text %q", lang, r.Text())
		}
	}
	UseLanguage("xx")
	if Language() != "en" || T(DocAllGood) != "Nothing blocks Halyard." {
		t.Fatal("an unknown language must give English")
	}
}
