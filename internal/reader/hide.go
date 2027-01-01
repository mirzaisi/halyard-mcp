package reader

// Hiding one-time codes and card numbers from the assistant (docs/DESIGN.md
// "Decided: hiding codes and card numbers"). While the daemon's signed
// setting says hidden (the default), every piece of message-derived text a
// tool answer shows goes through internal/redact first: message text, edited
// text, other people's edit attempts, voice transcripts, file names, event
// texts in wa_get_message and saved summaries. A code found in one part of
// a message is hidden in all its parts and versions (hideAcross). The archive keeps the
// original. Names (chat, contact and group names) are not changed: they
// address chats and are not where codes arrive.
//
// Search must not confirm a hidden code: a message the index found is shown
// only if every query word still matches its text with the codes hidden
// (searchVisible).

import (
	"context"
	"strings"
	"unicode"

	"halyard/internal/policy"
	"halyard/internal/redact"
)

// hiding reports whether codes and card numbers are hidden now. No setting
// at all (a reader without the daemon's manager) means hidden.
func (r *Reader) hiding(ctx context.Context) bool {
	return r.Hiding == nil || r.Hiding(ctx)
}

// setHiding prepares w for this answer.
func (r *Reader) setHiding(ctx context.Context, w *world) {
	w.hide = r.hiding(ctx)
	w.codeMark, w.cardMark = w.l.T("hide.code"), w.l.T("hide.card")
}

// hideText returns s with codes and card numbers replaced while hiding is on.
func (w *world) hideText(s string) string {
	if !w.hide || s == "" {
		return s
	}
	out, _ := redact.Replace(s, w.codeMark, w.cardMark)
	return out
}

// hideIn is hideText for a part of m, with the codes found in any part of
// m (m.secrets); it marks m when something was hidden.
func (w *world) hideIn(m *Msg, s string) string {
	if !w.hide || s == "" {
		return s
	}
	out, n := redact.ReplaceKnown(s, m.secrets, w.codeMark, w.cardMark)
	if n > 0 {
		m.Hidden = true
	}
	return out
}

// hideFor is hideIn without marking m (texts shown next to the message,
// such as its edit history in wa_get_message).
func (w *world) hideFor(m *Msg, s string) string {
	if !w.hide || s == "" {
		return s
	}
	out, _ := redact.ReplaceKnown(s, m.secrets, w.codeMark, w.cardMark)
	return out
}

// hideMsg keeps the stored text and file name of m and hides codes and
// card numbers in them. decorate adds the other parts and versions (edits,
// transcript, the quoted message) and hides again across all of them.
func (w *world) hideMsg(m *Msg) {
	m.orig.body, m.orig.media = m.Body, m.MediaName
	w.hideAcross(m)
}

// hideAcross hides, in every part of m, the codes and card numbers found in
// any part: a code hidden in the caption is hidden in the file name, an
// edit that repeats only the number hides it too, and so does a reply that
// repeats the code of the message it quotes. The parts shown are
// rebuilt from m.orig.
func (w *world) hideAcross(m *Msg) {
	o := &m.orig
	m.Hidden, m.secrets = false, nil
	if w.hide {
		texts := append([]string{o.body, o.media, o.transcript}, o.edits...)
		for _, f := range o.foreign {
			texts = append(texts, f.body)
		}
		m.secrets = redact.SecretsOf(append(texts, o.quoted...)...)
	}
	m.Body = w.hideIn(m, o.body)
	m.MediaName = w.hideIn(m, o.media)
	m.EditedText = w.hideIn(m, o.edited)
	m.ForeignEdits = nil
	for _, f := range o.foreign {
		m.ForeignEdits = append(m.ForeignEdits, f.who+": "+w.hideIn(m, f.body))
	}
	m.Transcript = ""
	if o.hasTranscript {
		if m.Transcript = strings.TrimSpace(w.hideIn(m, o.transcript)); m.Transcript == "" {
			m.Transcript = w.l.T("note.no_speech")
		}
	}
}

// indexTokens splits folded text as the search index's unicode61 tokenizer
// does: letters, digits and underscores make words, everything else
// separates them.
func indexTokens(s string) []string {
	return strings.FieldsFunc(policy.Fold(s), func(r rune) bool {
		return !(r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r))
	})
}

// prefixAll reports whether every query word is the start of a word of doc
// (the index's prefix match).
func prefixAll(doc []string, words []string) bool {
	for _, q := range words {
		ok := false
		for _, d := range doc {
			if strings.HasPrefix(d, q) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// searchVisible reports whether a message the search found still matches
// once codes and card numbers are hidden, the way the search query matched:
// all words in the text (with the file name and sender name, as indexed), or
// all in the edited text, or all inside the transcript; and every emoji or
// symbol part in the text. m comes from scanMsgs and decorate, so its texts
// are already hidden. While hiding is off everything the index found stays.
func (w *world) searchVisible(m *Msg, query string) bool {
	if !w.hide || !m.Hidden {
		return true
	}
	var words []string
	for _, tok := range queryTokens(query) {
		if wordToken(tok) {
			words = append(words, indexTokens(tok)...)
		}
		if len(words) >= 16 {
			break
		}
	}
	for _, sym := range symbolTokens(query) {
		s, _ := sym.(string)
		body := strings.NewReplacer("️", "", "︎", "").Replace(m.Body)
		if !strings.Contains(body, s) {
			return false
		}
	}
	if len(words) == 0 {
		return true
	}
	if prefixAll(indexTokens(m.Body+" "+m.MediaName+" "+m.PushName), words) {
		return true
	}
	if m.EditedText != "" && prefixAll(indexTokens(m.EditedText), words) {
		return true
	}
	if m.Transcript != "" {
		t := policy.Fold(m.Transcript)
		all := true
		for _, q := range transcriptArgs(query) {
			if !strings.Contains(t, q.(string)) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}
