package approval

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"halyard/internal/draft"
	"halyard/internal/i18n"
)

// The texts the assistant gets from the approval side (draft.create and
// draft.status), in the language set for Halyard. Only the wording changes
// with the language: the draft id, state words, field values, times and
// tool names stay as they are. The window gets JSON and codes, never these.

func (m *Manager) lang() i18n.L {
	if m.o.Lang == nil {
		return i18n.New("en")
	}
	return i18n.New(m.o.Lang())
}

// draftErrKeys are the refusals of CreateDraft and their texts. The errors
// themselves stay as they are: callers and tests compare them with
// errors.Is.
var draftErrKeys = []struct {
	err  error
	key  string
	args []any
}{
	{ErrNotPaired, "draft.err.not_paired", nil},
	{ErrTextInvalid, "draft.err.text_invalid", []any{MaxTextBytes >> 10}},
	{ErrEmptyDraft, "draft.err.empty", nil},
	{ErrKindNotAvailable, "draft.err.not_available", nil},
	{ErrBadPath, "draft.err.bad_path", nil},
	{ErrTooManyPending, "draft.err.too_many", []any{MaxPending}},
	{ErrPaused, "draft.err.paused", nil},
	{ErrLoggedOut, "draft.err.logged_out", nil},
	{ErrLocked, "draft.err.locked", nil},
	{ErrBanned, "draft.err.banned", nil},
	{ErrListUnknown, "draft.err.list_unknown", nil},
	{ErrAudioText, "draft.err.audio_text", nil},
	{ErrChangedByPerson, "draft.err.changed_by_person", nil},
}

// draftErrText is err as the assistant sees it. An error without a text
// (a store error, a recipient the reader refused in its own words) is
// passed on unchanged.
func draftErrText(l i18n.L, err error) string {
	var rc refusedChar
	if errors.As(err, &rc) {
		return l.T("draft.err.refused_char", fmt.Sprintf("U+%04X", rune(rc)))
	}
	var te tagErr
	if errors.As(err, &te) {
		return l.T(te.key, te.arg...)
	}
	for _, e := range draftErrKeys {
		if errors.Is(err, e.err) {
			return l.T(e.key, e.args...)
		}
	}
	if s, ok := draft.Message(l, err); ok {
		return s
	}
	return err.Error()
}

// draftRefusal is a refused draft as the assistant reads it: draftErrText
// and, while the phone was never linked, what the person does to link it
// (the AI cannot).
func draftRefusal(l i18n.L, err error) string {
	s := draftErrText(l, err)
	if errors.Is(err, ErrNotPaired) {
		s += "\n" + l.T("pair.hint")
	}
	return s
}

// SendingText is State as wa_status shows it to the assistant: whether
// drafts can be made and, if not, why, in the language set for Halyard.
// It decides nothing: State does.
func (m *Manager) SendingText(ctx context.Context) (bool, string) {
	if err := m.sendingOff(); err != nil {
		return false, draftErrText(m.lang(), err)
	}
	return true, ""
}

// name is how an answer for the assistant names the recipient id.
func (n ownNaming) name(l i18n.L, id string) string {
	switch {
	case n.noID:
		return l.T("draft.own")
	case n.mark:
		return l.T("draft.own_id", id)
	}
	return id
}

// draftText is what the assistant sees: no names, no echo of the text, no
// one-time value. card: the chat shows the Send card (halyard-mcp opened the
// draft for one); otherwise the draft waits in Halyard's window.
func draftText(l i18n.L, v *View, card bool) string {
	var b strings.Builder
	b.WriteString(l.T("draft.pending", v.ID))
	b.WriteString(l.T("draft.recipient", v.ai.name(l, v.Recipient), v.ChatType, utf8.RuneCountInString(ShownText(v.Text, v.Mentions))))
	if v.FileName != "" {
		b.WriteString(l.T("draft.file", v.FileSize, v.FileMIME))
		switch {
		case v.Voice:
			b.WriteString(l.T("draft.voice", v.AudioSeconds))
		case v.AudioSeconds > 0:
			b.WriteString(l.T("draft.audio", v.AudioSeconds))
		}
	}
	// who is notified, without names: the assistant knows whom it tagged
	if len(v.Mentions) > 0 {
		b.WriteString(l.T("draft.tags", len(v.Mentions)))
	}
	if v.MentionAll {
		b.WriteString(l.T("draft.tag_all"))
	}
	if len(v.PlainAt) > 0 {
		b.WriteString(l.T("draft.plain_at", strings.Join(v.PlainAt, ", ")))
	}
	// the person wants it later: only their press on Send later fixes a time
	if v.Later {
		key := "draft.later_window"
		if card {
			key = "draft.later_card"
		}
		b.WriteString(l.T(key))
		switch {
		case v.Suggest != nil && card:
			// the card's picker starts at the suggestion, named as the AI's
			b.WriteString(l.T("draft.suggest_used", aiWhen(v.Suggest.Local)))
		case v.Suggest != nil:
			// Halyard's window fills its Send later picker with the
			// suggestion, named as the AI's: the person checks it there
			b.WriteString(l.T("draft.suggest_window", aiWhen(v.Suggest.Local)))
		default:
			b.WriteString(l.T("draft.suggest_ignored"))
		}
	}
	// a draft waits a day: the deadline names the date too
	key := "draft.deadline_window"
	if card {
		key = "draft.deadline_card"
	}
	b.WriteString(l.T(key, time.Unix(v.Expires, 0).UTC().Format("2006-01-02 15:04:05")))
	return b.String()
}

// aiWhen is a moment for the assistant: the computer's day and time and its
// offset now ("2027-01-04 09:00 UTC+01:00").
func aiWhen(t LocalTime) string { return t.Date + " " + t.Time + " UTC" + t.Offset }

func statusText(l i18n.L, st []DraftState) string {
	if len(st) == 0 {
		return l.T("draft.none_waiting")
	}
	var b strings.Builder
	sched, native := false, false
	for _, s := range st {
		b.WriteString(l.T("draft.state", s.ID, s.State))
		if s.Recipient != "" {
			b.WriteString(l.T("draft.to", s.ai.name(l, s.Recipient)))
		}
		if s.State == "waiting" && s.Expires > 0 {
			b.WriteString(l.T("draft.expires", time.Unix(s.Expires, 0).UTC().Format("2006-01-02 15:04:05")))
		}
		if s.Detail != "" {
			fmt.Fprintf(&b, "; %s", s.Detail)
		}
		// the person changed it: said without the new text
		if s.Changed {
			b.WriteString(l.T("draft.changed_by_person"))
		}
		if s.Current != "" {
			b.WriteString(l.T("draft.current", s.Current))
		}
		// scheduled with Send later: the stored message and its moment, no text
		if s.Schedule != "" && s.SendAt > 0 {
			if s.Way == WayWhatsApp {
				// handed to WhatsApp's own scheduling (native.go)
				b.WriteString(l.T("draft.scheduled_whatsapp", s.Schedule, aiWhen(s.local)))
				native = true
			} else {
				b.WriteString(l.T("draft.scheduled", s.Schedule, aiWhen(s.local)))
				sched = true
			}
		}
		b.WriteString("\n")
	}
	if sched {
		b.WriteString(l.T("draft.scheduled_note"))
	}
	if native {
		if sched {
			b.WriteString(" ")
		}
		b.WriteString(l.T("draft.scheduled_note_whatsapp"))
	}
	return strings.TrimRight(b.String(), "\n")
}
