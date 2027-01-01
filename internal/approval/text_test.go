package approval

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"halyard/internal/draft"
	"halyard/internal/i18n"
)

// In English the assistant gets exactly the texts it got before they moved
// to locales/go: the wording is the only thing a language may change.
func TestEnglishDraftTextsUnchanged(t *testing.T) {
	en := i18n.New("en")
	exp := time.Date(2026, 12, 10, 14, 30, 5, 0, time.UTC)
	v := &View{ID: "d1", Recipient: "+1 555 0101", ChatType: "person", Text: "hi there", FileName: "a.pdf", FileSize: 3, FileMIME: "application/pdf", Expires: exp.Unix()}
	// the third line's wording lives in locales/go; its values are checked here
	want := "Draft d1 is waiting for the person. It has NOT been sent.\n" +
		"Recipient: +1 555 0101 (person). Text: 8 characters. File: 3 bytes, application/pdf.\n"
	// without a card the draft waits in Halyard's window; with one, the
	// person presses on the card in the chat (or in the window)
	for _, card := range []bool{false, true} {
		got := draftText(en, v, card)
		if !strings.HasPrefix(got, want) || !strings.Contains(got, "2026-12-10 14:30:05 UTC") || !strings.Contains(got, "wa_draft_status") ||
			!strings.Contains(got, "You cannot send it.") || strings.Contains(got, "card shown in this chat") != card || !strings.Contains(got, "Halyard's window") {
			t.Fatalf("draft text (card %v):\n%s\nwant it to start with:\n%s", card, got, want)
		}
	}
	st := []DraftState{{ID: "d1", State: "waiting", Recipient: "+1 555 0101", Expires: exp.Unix()}, {ID: "d2", State: "unknown", Detail: "the message may or may not have arrived; it is not retried"}}
	if got := statusText(en, st); got != "Draft d1: waiting (to +1 555 0101), expires 2026-12-10 14:30:05 UTC\nDraft d2: unknown; the message may or may not have arrived; it is not retried" {
		t.Fatalf("status text: %q", got)
	}
	if statusText(en, nil) != "No draft is waiting for approval." {
		t.Fatal("empty status")
	}
	// every refusal reads as the error itself
	for _, e := range draftErrKeys {
		if got := draftErrText(en, e.err); got != e.err.Error() {
			t.Errorf("%s: %q, error says %q", e.key, got, e.err.Error())
		}
	}
	for _, e := range []error{draft.ErrSecret, draft.ErrTooLarge, draft.ErrDevicePath, draft.ErrSensitive, draft.ErrShortName} {
		if got := draftErrText(en, fmt.Errorf("x: %w", e)); got != e.Error() {
			t.Errorf("%q, error says %q", got, e.Error())
		}
	}
	other := errors.New("the draft could not be recorded: disk full")
	if draftErrText(en, other) != other.Error() {
		t.Fatal("an error without a text must pass unchanged")
	}
}

// Every language has every text the assistant can get from this package,
// with the id, times and tool name kept as they are.
func TestDraftTextsInEveryLanguage(t *testing.T) {
	exp := time.Date(2026, 12, 10, 14, 30, 5, 0, time.UTC)
	v := &View{ID: "d7", Recipient: "+1 555 0101", ChatType: "group", Text: "x", FileName: "a.pdf", FileSize: 3, FileMIME: "application/pdf", Expires: exp.Unix()}
	en := i18n.New("en")
	for _, lang := range i18n.Languages() {
		l := i18n.New(lang)
		if l.Lang() != lang {
			t.Fatalf("%s resolves to %s", lang, l.Lang())
		}
		for _, card := range []bool{false, true} {
			txt := draftText(l, v, card)
			for _, want := range []string{"d7", "+1 555 0101", "group", "application/pdf", "14:30:05", "wa_draft_status", "Halyard"} {
				if !strings.Contains(txt, want) {
					t.Errorf("%s: draft text lacks %q:\n%s", lang, want, txt)
				}
			}
			if strings.Count(txt, "\n") != 2 {
				t.Errorf("%s: draft text has other lines:\n%s", lang, txt)
			}
			if lang != "en" && txt == draftText(en, v, card) {
				t.Errorf("%s: draft text is English", lang)
			}
		}
		if draftText(l, v, false) == draftText(l, v, true) {
			t.Errorf("%s: the card and window texts are the same", lang)
		}
		if s := statusText(l, []DraftState{{ID: "d7", State: "waiting", Expires: exp.Unix()}}); !strings.Contains(s, "d7") || !strings.Contains(s, "waiting") || !strings.Contains(s, "14:30:05") {
			t.Errorf("%s: status %q", lang, s)
		}
		for _, e := range draftErrKeys {
			got := draftErrText(l, e.err)
			if strings.TrimSpace(got) == "" || got == e.key || (lang != "en" && got == draftErrText(en, e.err)) {
				t.Errorf("%s: %s is %q", lang, e.key, got)
			}
			if strings.Contains(got, i18n.New(lang).T(i18n.FallbackKey)) {
				t.Errorf("%s: %s falls back to English", lang, e.key)
			}
		}
	}
}

// wa_status words the reason sending is off; the decision stays State's.
// Sending needs only a linked account, on every operating system.
func TestSendingText(t *testing.T) {
	for _, lang := range i18n.Languages() {
		m := New(Options{Lang: func() string { return lang }})
		on, why := m.SendingText(context.Background())
		if on || why != i18n.New(lang).T("draft.err.not_paired") || why == "" {
			t.Errorf("%s: %v %q", lang, on, why)
		}
	}
	m := New(Options{})
	if _, why := m.SendingText(context.Background()); why != ErrNotPaired.Error() {
		t.Fatalf("no language: %q", why)
	}
	m = New(Options{Account: func() string { return own }})
	if on, why := m.SendingText(context.Background()); !on || why != "" {
		t.Fatalf("linked: %v %q", on, why)
	}
}
