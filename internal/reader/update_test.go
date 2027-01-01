package reader

import (
	"strings"
	"testing"

	"halyard/internal/i18n"
	"halyard/internal/tools"
)

// wa_status says in one line, in the person's language, that a newer
// Halyard is out and that the person updates it in the window. Nothing
// else about the release reaches the AI, and no other tool mentions it.
func TestStatusSaysANewVersionIsOut(t *testing.T) {
	everyLanguage(t, func(t *testing.T, lang string) {
		g := newRig(t, inLanguage(allowAliceGroupA, lang))
		l := i18n.New(lang)
		line := l.T("status.update", "0.2.0")
		if strings.Contains(line, "%!") || !strings.Contains(line, "0.2.0") {
			t.Fatalf("line %q", line)
		}
		if s := g.call(t, tools.Status, tools.StatusIn{}).Text; strings.Contains(s, "0.2.0") {
			t.Fatalf("a line without an update check:\n%s", s)
		}
		found := ""
		g.r.Update = func() string { return found }
		if s := g.call(t, tools.Status, tools.StatusIn{}).Text; strings.Contains(s, line) {
			t.Fatalf("a line with nothing found:\n%s", s)
		}
		found = "0.2.0"
		if s := g.call(t, tools.Status, tools.StatusIn{}).Text; strings.Count(s, line) != 1 {
			t.Fatalf("status without the update line:\n%s", s)
		}
		if s := g.call(t, tools.ListChats, tools.ListIn{}).Text; strings.Contains(s, "0.2.0") {
			t.Fatalf("another tool mentions the update:\n%s", s)
		}
	})
}
