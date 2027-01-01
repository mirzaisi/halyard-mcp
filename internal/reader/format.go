package reader

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"halyard/internal/archive"
	"halyard/internal/draft"
)

// ---------- output framing ----------

// out builds one tool answer. Trusted text (instructions, ids, counts,
// navigation) goes outside; everything derived from messages goes into one
// data block whose markers carry a random id that changes on every answer,
// so content cannot close the block or open a fake one.
type out struct {
	id   string
	head strings.Builder
	data strings.Builder
	tail strings.Builder
	// track: received messages shown in full are recorded (wa_read and
	// wa_get_message only). shown is what survived the cut in String.
	track bool
	lines []shownLine
	shown []archive.ReadRef
	// the read log (readlog.go): every message line with its chat;
	// perChat is what survived the cut in String
	msgLines []msgLine
	perChat  map[string]int
}

// msgLine is a message (of a chat) whose line ends at byte end of data.
type msgLine struct {
	end  int
	chat string
	rid  int64
}

// noteMsg records that m's line, in chat, is in the data written so far.
func (o *out) noteMsg(chat string, m *Msg) {
	o.msgLines = append(o.msgLines, msgLine{end: o.data.Len(), chat: chat, rid: m.RID})
}

// shownLine is a received message whose whole content ends at byte end of data.
type shownLine struct {
	end int
	ref archive.ReadRef
}

// markShown records that m's content, complete, is in the data written so
// far. Own messages, view-once messages, voice or audio messages without a
// transcript and messages with a hidden code or card number are never
// recorded: the assistant did not see them in full.
func (o *out) markShown(m *Msg) {
	if !o.track || m.FromMe || m.Cut || m.Hidden || strings.HasSuffix(m.Kind, "_viewonce") || archive.IsPlaceholderKind(m.Kind) || (isAudio(m.Kind) && m.Transcript == "") {
		return
	}
	o.lines = append(o.lines, shownLine{end: o.data.Len(), ref: archive.ReadRef{Chat: m.ChatJID, MsgID: m.MsgID, Sender: m.SenderJID, RID: m.RID, TS: m.TS.Unix()}})
}

// keep sets shown to the recorded messages that end within the first n
// bytes of data.
func (o *out) keep(n int) {
	o.shown = nil
	for _, l := range o.lines {
		if l.end <= n {
			o.shown = append(o.shown, l.ref)
		}
	}
	o.perChat = nil
	if len(o.msgLines) == 0 {
		return
	}
	o.perChat = map[string]int{}
	seen := map[int64]bool{}
	for _, l := range o.msgLines {
		if l.end <= n && !seen[l.rid] {
			seen[l.rid] = true
			o.perChat[l.chat]++
		}
	}
}

func newOut() *out {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return &out{id: hex.EncodeToString(b)}
}

func (o *out) Head(s string) { o.head.WriteString(s + "\n") }
func (o *out) Tail(s string) { o.tail.WriteString(s + "\n") }

// Data adds one line of message-derived text. Line breaks inside it are
// shown as ⏎, so no content can start a line of its own, and marker
// look-alikes are neutralised.
func (o *out) Data(s string) { o.data.WriteString(neutralise(oneLine(s)) + "\n") }

var markerWord = regexp.MustCompile(`(?i)wa[-_‐‑–—]?data`)

// neutralise breaks any text that looks like our markers.
func neutralise(s string) string {
	return markerWord.ReplaceAllString(s, "wa·data")
}

// room is how many characters (runes) of data String keeps within max.
func (o *out) room(max int, cutNote string) int {
	open := `<wa-data id="` + o.id + `">` + "\n"
	closing := `</wa-data id="` + o.id + `">` + "\n"
	return max - utf8.RuneCountInString(o.head.String()+o.tail.String()+open+closing) - utf8.RuneCountInString(cutNote) - 2
}

// fits reports whether String keeps all of the data within max.
func (o *out) fits(max int, cutNote string) bool {
	if max <= 0 || o.data.Len() == 0 {
		return true
	}
	return utf8.RuneCountInString(o.data.String()) <= o.room(max, cutNote)
}

// String renders the answer within max characters (runes). When the data
// would not fit, it is cut at a line boundary and the cut is reported.
func (o *out) String(max int, cutNote string) string {
	head, tail := o.head.String(), o.tail.String()
	open := `<wa-data id="` + o.id + `">` + "\n"
	closing := `</wa-data id="` + o.id + `">` + "\n"
	data := o.data.String()
	if data == "" {
		o.keep(0)
		return strings.TrimRight(head+tail, "\n")
	}
	if max > 0 {
		room := o.room(max, cutNote)
		if utf8.RuneCountInString(data) > room {
			if room < 0 {
				room = 0
			}
			r := []rune(data)[:room]
			cut := string(r)
			if i := strings.LastIndexByte(cut, '\n'); i >= 0 {
				cut = cut[:i+1]
			}
			data = cut
			tail = cutNote + "\n" + tail
		}
	}
	o.keep(len(data)) // data is a prefix of o.data: only lines that survived count
	return strings.TrimRight(head+open+data+closing+tail, "\n")
}

// clean turns a single-line field taken from WhatsApp (a name, subject, file
// name) into one visible line: control characters and line breaks become
// spaces, invisible and direction-changing characters become visible
// <U+XXXX> marks, and the result is cut at max runes.
func clean(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if max > 0 && n >= max {
			b.WriteString("…")
			break
		}
		switch {
		case r == '\n' || r == '\r' || r == '\t' || r == ' ' || r == ' ' || r == '\u0085':
			b.WriteByte(' ')
		case unicode.Is(unicode.Cc, r):
			continue
		case shownAsCode(r):
			fmt.Fprintf(&b, "<U+%04X>", r)
		default:
			b.WriteRune(r)
		}
		n++
	}
	return strings.TrimSpace(b.String())
}

// shownAsCode is the shared hidden-character rule (draft.HiddenRune)
// for what the assistant sees. The emoji presentation selectors stay,
// as they did; line breaks and controls are handled before it.
func shownAsCode(r rune) bool {
	return r != 0xfe0e && r != 0xfe0f && draft.HiddenRune(r)
}

// oneLine renders a message body on one line; line breaks are shown as ⏎ so
// a body can never start a line that looks like another message.
func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == ' ' || r == ' ' || r == '\u0085':
			b.WriteString(" ⏎ ")
		case r == '\t':
			b.WriteByte(' ')
		case unicode.Is(unicode.Cc, r):
		case shownAsCode(r) && r != 0x200d: // keep emoji joiners
			fmt.Fprintf(&b, "<U+%04X>", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func truncate(s string, max int) (string, int) {
	s = strings.TrimSpace(s)
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s, 0
	}
	r := []rune(s)
	return string(r[:max]), len(r) - max
}

// ---------- messages ----------

func (w *world) dayHeader(t time.Time) string {
	return fmt.Sprintf("— %s %s —", w.l.Date(t), w.l.Day(t.Weekday()))
}

// kindLabels maps a message kind to the key of its label.
var kindLabels = map[string]string{
	"image": "kind.photo", "video": "kind.video", "audio": "kind.audio", "voice": "kind.voice", "document": "kind.document",
	"sticker": "kind.sticker", "location": "kind.location", "contact": "kind.contact", "poll": "kind.poll", "other": "kind.other",
	archive.KindViewOnceUnavailable: "kind.viewonce_unavailable", archive.KindUndecryptable: "kind.undecryptable",
}

func (w *world) label(kind string) string {
	vo := strings.HasSuffix(kind, "_viewonce")
	k := strings.TrimSuffix(kind, "_viewonce")
	l := k
	if key, ok := kindLabels[k]; ok {
		l = w.l.T(key)
	}
	if vo {
		l += w.l.T("note.view_once")
	}
	return l
}

func baseKind(k string) string { return strings.TrimSuffix(k, "_viewonce") }

// notFetched reports whether m's file was left on WhatsApp's servers
// because the message is older than media.auto_download_days:
// the daemon fetches only recent media by itself.
func (w *world) notFetched(m *Msg) bool {
	return !m.HasMedia && w.cfg != nil && w.cfg.WantsMedia(m.Kind) && m.TS.Before(w.cfg.MediaCutoff(w.now))
}

func isAudio(kind string) bool { k := baseKind(kind); return k == "voice" || k == "audio" }

// formatMsg renders one message on a single line (without the date).
func (w *world) formatMsg(m *Msg, maxChars int, withChat bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "#%d %s ", w.pub(m.RID), m.TS.In(w.loc).Format("15:04"))
	if withChat {
		name := m.ChatJID
		if c := w.byJID[m.ChatJID]; c != nil {
			name = c.Name
		}
		fmt.Fprintf(&b, "[%s] ", clean(name, 60))
	}
	b.WriteString(clean(w.senderName(m.SenderJID, m.PushName, m.FromMe), 60))
	b.WriteString(": ")
	if m.Flag != "" {
		b.WriteString("⚑(" + clean(m.Flag, 60) + ") ")
	}
	if m.Kind != "text" {
		l := "[" + w.label(m.Kind)
		if m.MediaName != "" {
			l += ": " + clean(m.MediaName, 80)
		}
		if m.HasMedia {
			l += w.l.T("note.stored", w.pub(m.RID))
		} else if w.notFetched(m) {
			l += w.l.T("note.not_fetched", w.cfg.Media.AutoDownloadDays)
		}
		if m.Transcript != "" {
			l += w.l.T("note.transcribed")
		} else if isAudio(m.Kind) && m.HasMedia {
			if m.TranscribeErr {
				l += w.l.T("note.not_transcribed")
			}
		}
		b.WriteString(l + "] ")
	}
	body := m.Body
	if m.EditedText != "" {
		body = m.EditedText
	}
	if m.Transcript != "" {
		body = strings.TrimSpace(body + " «" + m.Transcript + "»")
	}
	t, rest := truncate(oneLine(body), maxChars)
	m.Cut = rest > 0
	b.WriteString(t)
	if rest > 0 {
		b.WriteString(w.l.T("note.cut", rest, w.pub(m.RID)))
	}
	var notes []string
	if m.Edits > 0 {
		notes = append(notes, w.l.T("note.edited"))
	}
	for _, fe := range m.ForeignEdits {
		t, _ := truncate(oneLine(fe), 120)
		notes = append(notes, w.l.T("note.foreign_edit", t))
	}
	if m.Revoked {
		notes = append(notes, w.l.T("note.revoked"))
	}
	if m.RevokedByOther != "" {
		notes = append(notes, w.l.T("note.admin_removed", clean(m.RevokedByOther, 60)))
	}
	if m.DeletedForMe {
		notes = append(notes, w.l.T("note.deleted_phone"))
	}
	if !m.Disappears.IsZero() && !w.now.Before(m.Disappears) {
		notes = append(notes, w.l.T("note.disappeared"))
	}
	if m.Late {
		notes = append(notes, w.l.T("note.late"))
	}
	if m.QuotedID != "" {
		notes = append(notes, w.l.T("note.reply"))
	}
	if len(m.Reactions) > 0 {
		var rs []string
		for e, n := range m.Reactions {
			e = clean(e, 8)
			if n > 1 {
				rs = append(rs, fmt.Sprintf("%s%d", e, n))
			} else {
				rs = append(rs, e)
			}
		}
		sort.Strings(rs)
		notes = append(notes, strings.Join(rs, " "))
	}
	if len(notes) > 0 {
		b.WriteString(" (" + strings.Join(notes, "; ") + ")")
	}
	s := b.String()
	// a line never takes much more than its text: many notes or reactions
	// cannot make one message line larger than a page (see msgCap)
	lim := 0
	if maxChars > 0 {
		lim = maxChars + lineExtra
	}
	if w.lineLimit > 0 && (lim == 0 || w.lineLimit < lim) {
		lim = w.lineLimit // fitPage shortens a line that does not fit
	}
	if lim > 0 && utf8.RuneCountInString(s) > lim {
		r := []rune(s)
		s = string(r[:lim]) + w.l.T("note.cut", len(r)-lim, w.pub(m.RID))
		m.Cut = true
	}
	return s
}

// formatList renders messages with a date line when the day changes.
func (w *world) formatList(o *out, msgs []*Msg, maxChars int, withChat bool) {
	lastDay := ""
	for _, m := range msgs {
		t := m.TS.In(w.loc)
		if d := t.Format("2006-01-02"); d != lastDay {
			o.Data(w.dayHeader(t))
			lastDay = d
		}
		o.Data(w.formatMsg(m, maxChars, withChat))
		o.markShown(m)
		o.noteMsg(w.chatOf(m), m)
	}
}

// ---------- time arguments ----------

var todayWords = map[string]bool{"today": true, "bugün": true, "bugun": true}
var yesterdayWords = map[string]bool{"yesterday": true, "dün": true, "dun": true}

// parseTime accepts 2026-12-10, 2026-12-10 14:30, 10.12.2026, 24h, 7d,
// today/yesterday (and the Turkish words).
func (w *world) parseTime(s string) (time.Time, error) {
	orig := strings.TrimSpace(s)
	s = strings.ToLower(orig)
	if s == "" {
		return time.Time{}, nil
	}
	now := w.now
	switch {
	case todayWords[s]:
		y, m, d := now.In(w.loc).Date()
		return dayStart(y, m, d, w.loc), nil
	case yesterdayWords[s]:
		y, m, d := now.In(w.loc).AddDate(0, 0, -1).Date()
		return dayStart(y, m, d, w.loc), nil
	}
	// a date alone means the start of that day in the configured zone
	for _, layout := range []string{"2006-01-02", "02.01.2006"} {
		if t, err := time.Parse(layout, orig); err == nil {
			return dayStart(t.Year(), t.Month(), t.Day(), w.loc), nil
		}
	}
	if len(s) > 1 {
		unit := s[len(s)-1]
		var n int
		if _, err := fmt.Sscanf(s[:len(s)-1], "%d", &n); err == nil && n > 0 && n < 100000 {
			switch unit {
			case 'h', 's': // hours (s = saat)
				return now.Add(-time.Duration(n) * time.Hour), nil
			case 'd', 'g': // days (g = gün)
				return now.AddDate(0, 0, -n), nil
			}
		}
	}
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02", "02.01.2006 15:04", "02.01.2006", time.RFC3339} {
		if t, err := time.ParseInLocation(layout, orig, w.loc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%s", w.l.T("err.time", clean(orig, 40)))
}

// untilCond turns an "until" value into a condition. A date without a time
// includes the whole day.
func (w *world) untilCond(s string) (string, int64, error) {
	t, err := w.parseTime(s)
	if err != nil {
		return "", 0, err
	}
	l := strings.ToLower(strings.TrimSpace(s))
	dateOnly := todayWords[l] || yesterdayWords[l]
	for _, layout := range []string{"2006-01-02", "02.01.2006"} {
		if _, e := time.ParseInLocation(layout, strings.TrimSpace(s), w.loc); e == nil {
			dateOnly = true
		}
	}
	if dateOnly {
		y, m, d := t.In(w.loc).Date()
		return "m.ts < ?", dayStart(y, m, d+1, w.loc).Unix(), nil
	}
	return "m.ts <= ?", t.Unix(), nil
}

// dayStart is the first instant of a calendar day in loc. On a day whose
// midnight is skipped by a daylight-saving change (America/Santiago on
// 2026-09-06 goes from 00:00 to 01:00), time.Date resolves the missing
// 00:00 to an instant of the day before; the day then starts at the
// change itself (BUGS_FOUND 12). d may be out of range (d+1), as with
// time.Date.
func dayStart(y int, m time.Month, d int, loc *time.Location) time.Time {
	t := time.Date(y, m, d, 0, 0, 0, 0, loc)
	want := time.Date(y, m, d, 12, 0, 0, 0, time.UTC) // the normalized calendar day
	if ty, tm, td := t.Date(); ty != want.Year() || tm != want.Month() || td != want.Day() {
		if _, end := t.ZoneBounds(); !end.IsZero() && end.After(t) {
			return end
		}
	}
	return t
}
