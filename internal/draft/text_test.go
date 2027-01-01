package draft

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"halyard/internal/i18n"
)

// In English every refusal reads as the error itself; every language has a
// text of its own for each, and errors.Is still sees the error.
func TestRefusalTexts(t *testing.T) {
	en := i18n.New("en")
	for _, e := range errKeys {
		if got, ok := Message(en, fmt.Errorf("wrapped: %w", e.err)); !ok || got != e.err.Error() {
			t.Errorf("%s: %q, error says %q", e.key, got, e.err.Error())
		}
	}
	for _, lang := range i18n.Languages() {
		l := i18n.New(lang)
		for _, e := range errKeys {
			got, ok := Message(l, e.err)
			if !ok || strings.TrimSpace(got) == "" || (lang != "en" && got == e.err.Error()) || strings.Contains(got, l.T(i18n.FallbackKey)) {
				t.Errorf("%s: %s reads %q", lang, e.key, got)
			}
		}
	}
	if _, ok := Message(en, errors.New("other")); ok {
		t.Fatal("an unknown error has no text")
	}
}
