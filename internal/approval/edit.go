package approval

// A person changes a waiting draft's text by hand (docs/DESIGN.md
// "Approval"): on the Send card in the chat or in Halyard's window, never
// through a tool the model is offered. The daemon stays the one source of
// truth. A kept change is a new revision of the same draft, made with the
// revision mechanism of addPending: a new id, hash and one-time value for
// the view that changed it, the same expiry (editing never adds time), the
// frozen file moved over without reading anything from disk again. The old
// revision ends with ErrEdited, so a view that still shows it cannot send
// its text; that view is shown the new revision when it proves, with the old
// hash and its own one-time value, that it showed the old one (Follow).
//
// The text a view edits is the text as the reader sees it (ShownText: each
// tag as "@" and the member's name). A tag the person left exactly as it
// was keeps notifying the same member; a tag whose text was changed or
// removed is dropped from the notify list. "@someone" or "@all" typed by
// hand notifies nobody. Which tags are left as they were is found by
// comparing the old and the new text (keptSpans), never by looking for
// names, so a name typed again by hand stays plain text.

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"halyard/internal/draft"
)

// ByAI is who made a revision the assistant drafted (the audit's "by"; a
// person's change names the view's place).
const ByAI = "ai"

// RestoreAI asks Edit for the text the assistant gave (Undo).
const RestoreAI = "ai"

// maxEarlier is how many of the person's earlier revisions a draft keeps for
// going back (Escape goes back to the text before the current edit). Every
// pause in typing makes one, so a long edit makes many; maxEarlierBytes
// bounds their texts together, and the oldest go first.
const (
	maxEarlier      = 1000
	maxEarlierBytes = 4 << 20
)

// Limits of comparing the old and the new text (keptSpans): beyond them,
// tags inside the changed part are dropped, never guessed.
const (
	maxDiffRunes = 20000
	maxDiffEdits = 1000
)

var (
	// ErrNotEditable: voice messages and audio files carry no text.
	ErrNotEditable = errors.New("a voice message or audio file carries no text to change")
	// ErrNoEarlier: the earlier text a view asked to go back to is no
	// longer kept.
	ErrNoEarlier = errors.New("that earlier text is no longer kept")
)

// content is what a person's change can change: the text in WhatsApp's form
// (hashed), the tagged members and whether everyone is notified (hashed), and
// the "@words" that notify nobody.
type content struct {
	text     string
	mentions []MentionView
	all      bool
	plain    []string
}

func (p *pending) content() content {
	return content{text: p.act.Field("text"), mentions: slices.Clone(p.mentions), all: p.act.Field("mention_all") == "1", plain: slices.Clone(p.plainAt)}
}

func (c content) same(d content) bool {
	return c.text == d.text && c.all == d.all && slices.Equal(mentionIDs(c.mentions), mentionIDs(d.mentions))
}

func mentionIDs(ms []MentionView) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.JID
	}
	return out
}

// earlierRev is one earlier revision of a draft the person changed.
type earlierRev struct {
	id string
	c  content
}

// editLink is a revision that ended because a person changed it: the
// revision that followed, the view's place, and the old hash and one-time
// values, so a view that showed the old one can be shown the new one.
type editLink struct {
	next   string
	by     string
	hash   string
	tokens []viewToken
}

// linkLocked remembers that id was followed by l.next (at most maxEnded).
func (m *Manager) linkLocked(id string, l editLink) {
	if _, ok := m.edits[id]; !ok {
		m.editsOrder = append(m.editsOrder, id)
	}
	m.edits[id] = l
	for len(m.editsOrder) > maxEnded {
		delete(m.edits, m.editsOrder[0])
		m.editsOrder = m.editsOrder[1:]
	}
}

// followLocked is the pending revision that followed id through the person's
// changes, nil when there is none.
func (m *Manager) followLocked(id string) *pending {
	for range maxEnded {
		l, ok := m.edits[id]
		if !ok {
			return nil
		}
		if p := m.pending[l.next]; p != nil {
			return p
		}
		id = l.next
	}
	return nil
}

// sharesFile reports whether a and b are the same frozen bytes.
func sharesFile(a, b []byte) bool { return len(a) > 0 && len(b) > 0 && &a[0] == &b[0] }

// EditIn is a person's change of a waiting draft from a view: the draft, the
// hash of what the view showed and the one-time value the view got (as for a
// press), and either the whole new text as the reader sees it (Text) or a
// text to go back to (Restore: RestoreAI for the assistant's, or the id of
// an earlier revision of this draft).
type EditIn struct {
	ID      string  `json:"id"`
	Hash    string  `json:"hash"`
	Token   string  `json:"token"`
	Place   string  `json:"place"`
	Text    *string `json:"text,omitempty"`
	Restore string  `json:"restore,omitempty"`
}

// EditAnswer is the answer to a change.
type EditAnswer struct {
	// Outcome: "edited" (a new revision, View), "unchanged" (nothing to
	// keep; View is the current revision without a value, the view keeps its
	// own), or "changed_elsewhere" (another change was kept first; View is
	// the newest revision with a value for this view, and nothing of this
	// change was kept).
	Outcome string `json:"outcome"`
	View    *View  `json:"view,omitempty"`
	// Notice: the change brings up something new to see before a press
	// (a tag dropped, a plain "@word", a hidden character, many joiners);
	// a view that kept it for a press on Send shows it and waits for another
	// press. Lost and LostAll are the tags this change dropped.
	Notice  bool          `json:"notice,omitempty"`
	Lost    []MentionView `json:"lost,omitempty"`
	LostAll bool          `json:"lost_all,omitempty"`
	// A refused change (nothing was kept): Outcome is a code (editCode),
	// Detail the plain English reason, Char the refused character
	// ("U+XXXX"), and for a draft that ended, its state and where it ended.
	Detail string `json:"detail,omitempty"`
	Char   string `json:"char,omitempty"`
	State  string `json:"state,omitempty"`
	Place  string `json:"place,omitempty"`
}

// editCodes are the codes of a refused change, beside the press codes
// (ReasonCode).
var editCodes = []struct {
	err  error
	code string
}{
	{ErrRefusedChar, "refused_char"}, {ErrTextInvalid, "too_long"}, {ErrEmptyDraft, "empty"}, {draft.ErrSecret, "secret"},
	{ErrNotEditable, "not_editable"}, {ErrNoEarlier, "no_earlier"},
}

// editCode is the stable code of a refused change.
func editCode(err error) string {
	for _, c := range editCodes {
		if errors.Is(err, c.err) {
			return c.code
		}
	}
	if c := ReasonCode(err); c != "" {
		return c
	}
	return "refused"
}

// editRefusal is the answer to a refused change.
func (m *Manager) editRefusal(ctx context.Context, id string, err error) EditAnswer {
	a := EditAnswer{Outcome: editCode(err), Detail: err.Error()}
	var rc refusedChar
	if errors.As(err, &rc) {
		a.Char = fmt.Sprintf("U+%04X", rune(rc))
	}
	if ReasonCode(err) != "" {
		if st := m.Status(ctx, []string{id}); len(st) == 1 {
			a.State, a.Place = st[0].State, st[0].Place
		}
	}
	return a
}

// Edit keeps a person's change of a waiting draft as a new revision. It is
// checked like a press: the draft must be pending and the hash and one-time
// value the view's, and five wrong ones drop the draft. Text that breaks a
// rule for drafts is refused and nothing changes.
func (m *Manager) Edit(ctx context.Context, in EditIn) (*EditAnswer, error) {
	if !validPlace(in.Place) {
		return nil, fmt.Errorf("invalid place %q", in.Place)
	}
	if (in.Text == nil) == (in.Restore == "") {
		return nil, errors.New("invalid arguments: give either text or restore")
	}
	client := m.clientOf(ctx)
	refuse := func(err error, f map[string]any) (*EditAnswer, error) {
		if f == nil {
			f = map[string]any{"action": in.ID}
		}
		f["reason"], f["place"], f["op"] = err.Error(), in.Place, "edit"
		if client != "" {
			f["client"] = client
		}
		_ = m.audit(ctx, AuditRefused, f)
		return nil, err
	}
	tok, err := newToken()
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	ex := m.sweepLocked()
	p := m.pending[in.ID]
	if p == nil {
		// another change was kept first: a view that showed the old revision
		// is shown the newest one, and nothing of this change is kept
		if a := m.followForLocked(ctx, in.ID, in.Hash, in.Token, in.Place, tok); a != nil {
			m.mu.Unlock()
			m.auditExpired(ctx, ex)
			m.addReadable(ctx, a.View)
			return a, nil
		}
		why := m.ended[in.ID]
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		if why == nil {
			why = ErrNoAction
		}
		return refuse(why, nil)
	}
	if err := m.checkViewLocked(ctx, p, in.Hash, in.Token, in.Place); err != nil {
		dropped := m.badLocked(p, err)
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		_, rerr := refuse(err, actionFields(p.act))
		m.auditDropped(ctx, p, dropped)
		return nil, rerr
	}
	if draft.IsAudio(p.act.Field("file_mime")) {
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return nil, ErrNotEditable
	}
	prev := p.content()
	var next content
	if in.Text != nil {
		next, err = m.typed(p, *in.Text)
	} else {
		next, err = restored(p, in.Restore)
	}
	if err == nil {
		err = m.checkContent(p, next)
	}
	if err != nil {
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return nil, err
	}
	if next.same(prev) {
		v := m.view(p)
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		m.addReadable(ctx, &v)
		return &EditAnswer{Outcome: "unchanged", View: &v}, nil
	}
	np, err := m.revised(p, next, in.Place)
	m.mu.Unlock()
	m.auditExpired(ctx, ex)
	if err != nil {
		return nil, err
	}
	np.tokens = []viewToken{{value: tok, place: in.Place}}
	if err := m.addPending(ctx, np, p.act.ID, in.Place, p); err != nil {
		if errors.Is(err, ErrNoReplaced) {
			// a change from another view was kept in between
			m.mu.Lock()
			a := m.followForLocked(ctx, in.ID, in.Hash, in.Token, in.Place, tok)
			m.mu.Unlock()
			if a != nil {
				m.addReadable(ctx, a.View)
				return a, nil
			}
			m.mu.Lock()
			why := m.ended[in.ID]
			m.mu.Unlock()
			if why != nil {
				return nil, why
			}
		}
		return nil, err
	}
	m.mu.Lock()
	v := m.view(np)
	m.mu.Unlock()
	m.addReadable(ctx, &v)
	v.Token = tok
	a := &EditAnswer{Outcome: "edited", View: &v}
	for _, mv := range prev.mentions {
		if !slices.ContainsFunc(next.mentions, func(x MentionView) bool { return x.JID == mv.JID }) {
			a.Lost = append(a.Lost, mv)
		}
	}
	a.LostAll = prev.all && !next.all
	newPlain := slices.ContainsFunc(next.plain, func(w string) bool { return !slices.Contains(prev.plain, w) })
	_, hadHidden := Visible(prev.text)
	_, hasHidden := Visible(next.text)
	a.Notice = len(a.Lost) > 0 || a.LostAll || newPlain || (hasHidden && !hadHidden) ||
		(draft.ManyJoiners(next.text) && !draft.ManyJoiners(prev.text))
	return a, nil
}

// checkViewLocked checks a view's hash and one-time value for p, as a press
// (m.mu held).
func (m *Manager) checkViewLocked(ctx context.Context, p *pending, hash, token, place string) error {
	switch {
	case p.act.Kind != KindSend:
		return ErrWrongPlace
	case place == PlaceCard && !m.cardOn(ctx):
		return ErrCardOff
	case subtle.ConstantTimeCompare([]byte(hash), []byte(p.hash)) != 1:
		return ErrStale
	case !p.hasToken(token, place):
		return ErrNotOpened
	}
	return nil
}

// badLocked counts a wrong hash or value against p and drops p at the
// fifth; it reports whether p was dropped (m.mu held).
func (m *Manager) badLocked(p *pending, err error) bool {
	if !errors.Is(err, ErrStale) && !errors.Is(err, ErrNotOpened) {
		return false
	}
	p.bad++
	if p.bad < MaxBadPresses {
		return false
	}
	delete(m.pending, p.act.ID)
	m.endLocked(p.act.ID, ErrDropped)
	return true
}

func (m *Manager) auditDropped(ctx context.Context, p *pending, dropped bool) {
	if !dropped {
		return
	}
	clear(p.file)
	f := actionFields(p.act)
	f["reason"] = "too many presses with a wrong value"
	_ = m.audit(ctx, AuditDropped, f)
}

// followForLocked opens, for a view at place that showed the ended revision
// id (its hash and its one-time value prove it), the newest revision that
// followed it through the person's changes. nil when there is none or the
// proof does not hold (m.mu held).
func (m *Manager) followForLocked(ctx context.Context, id, hash, token, place, tok string) *EditAnswer {
	l, ok := m.edits[id]
	if !ok || subtle.ConstantTimeCompare([]byte(hash), []byte(l.hash)) != 1 {
		return nil
	}
	old := pending{tokens: l.tokens}
	if !old.hasToken(token, place) || (place == PlaceCard && !m.cardOn(ctx)) {
		return nil
	}
	cur := m.followLocked(id)
	if cur == nil {
		return nil
	}
	cur.tokens = addToken(cur.tokens, viewToken{value: tok, place: place})
	v := m.view(cur)
	v.Token = tok
	return &EditAnswer{Outcome: "changed_elsewhere", View: &v}
}

// Follow shows a view at place that showed the ended revision id the newest
// revision that followed it through the person's changes, opened for that
// view (a card shown again, or one whose press was refused with ErrEdited).
// nil when there is none or the hash and one-time value are not the old
// revision's.
func (m *Manager) Follow(ctx context.Context, id, hash, token, place string) *View {
	if !validPlace(place) || token == "" {
		return nil
	}
	tok, err := newToken()
	if err != nil {
		return nil
	}
	m.mu.Lock()
	ex := m.sweepLocked()
	a := m.followForLocked(ctx, id, hash, token, place, tok)
	m.mu.Unlock()
	m.auditExpired(ctx, ex)
	if a == nil {
		return nil
	}
	m.addReadable(ctx, a.View)
	return a.View
}

// maxWent is how many changed messages that went out (or were scheduled)
// keep their last text for the card that showed an earlier revision.
const maxWent = 64

// remember keeps what a draft the person changed looked like when it was
// sent or scheduled, so that a card drawn again from the assistant's first
// text shows what really went out. In memory only, until a restart.
func (m *Manager) remember(p *pending) {
	if p == nil || p.act.Kind != KindSend {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	for _, l := range m.edits {
		changed = changed || l.next == p.act.ID
	}
	if !changed {
		return
	}
	v := m.view(p)
	v.Token = ""
	if m.went == nil {
		m.went = map[string]*View{}
	}
	if _, ok := m.went[v.ID]; !ok {
		m.wentOrder = append(m.wentOrder, v.ID)
	}
	m.went[v.ID] = &v
	for len(m.wentOrder) > maxWent {
		delete(m.went, m.wentOrder[0])
		m.wentOrder = m.wentOrder[1:]
	}
}

// Went is the last revision, as it went out, of the draft a card showed
// before the person changed it: only for the hash and the one-time value of
// that earlier revision, as Follow. nil: not known, or not this card's.
func (m *Manager) Went(ctx context.Context, id, hash, token string) *View {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.edits[id]
	if !ok || token == "" || subtle.ConstantTimeCompare([]byte(hash), []byte(l.hash)) != 1 {
		return nil
	}
	old := pending{tokens: l.tokens}
	if !old.hasToken(token, PlaceCard) || !m.cardOn(ctx) {
		return nil
	}
	for range maxEnded {
		if v := m.went[l.next]; v != nil {
			w := *v
			return &w
		}
		if l, ok = m.edits[l.next]; !ok {
			return nil
		}
	}
	return nil
}

// restored is the content a view asked to go back to.
func restored(p *pending, to string) (content, error) {
	if to == RestoreAI {
		return p.ai, nil
	}
	for _, e := range p.earlier {
		if e.id == to {
			return e.c, nil
		}
	}
	return content{}, ErrNoEarlier
}

// typed turns the text a person typed (as the reader sees it) into the
// draft's content: tags left as they were keep their member, everything else
// is plain text.
func (m *Manager) typed(p *pending, text string) (content, error) {
	if !utf8.ValidString(text) || len(text) > MaxTextBytes {
		return content{}, ErrTextInvalid
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	cur := p.content()
	shown, spans := shownSpans(cur.text, cur.mentions, cur.all)
	kept := keptSpans(shown, text, spans)
	// write the text: each kept tag gets the member's form, from the end so
	// earlier positions stay valid
	var mentions []MentionView
	all := false
	out := text
	for i := len(kept) - 1; i >= 0; i-- {
		k := kept[i]
		sp := spans[k.span]
		if sp.all {
			all = true
			continue
		}
		out = out[:k.at] + sp.form + out[k.at+sp.end-sp.start:]
	}
	for _, mv := range cur.mentions {
		if slices.ContainsFunc(kept, func(k keptSpan) bool { return spans[k.span].jid == mv.JID }) {
			mentions = append(mentions, mv)
		}
	}
	skip := []string{}
	for _, mv := range mentions {
		skip = append(skip, mv.At)
	}
	if all {
		skip = append(skip, "@all")
	}
	return content{text: out, mentions: mentions, all: all, plain: plainAts(out, skip)}, nil
}

// checkContent applies every rule for a draft's text to c.
func (m *Manager) checkContent(p *pending, c content) error {
	if !utf8.ValidString(c.text) || len(c.text) > MaxTextBytes {
		return ErrTextInvalid
	}
	if r, bad := draft.Refused(c.text); bad {
		return refusedChar(r)
	}
	if strings.TrimSpace(c.text) == "" && p.act.Field("file_sha256") == "" {
		return ErrEmptyDraft
	}
	return draft.RejectObviousSecrets("", []byte(c.text))
}

// revised makes the revision of p with content c, changed by the person at
// place: the same recipient, file, read marks and expiry, a new id, nonce
// and hash (m.mu held).
func (m *Manager) revised(p *pending, c content, place string) (*pending, error) {
	values := []string{p.act.Field("sender"), p.act.Field("recipient"), c.text, p.act.Field("file_name"), p.act.Field("file_mime"),
		p.act.Field("file_size"), p.act.Field("file_sha256"), p.act.Field("mark_read_upto"), p.act.Field("mark_read_count")}
	if len(c.mentions) > 0 || c.all {
		all := "0"
		if c.all {
			all = "1"
		}
		values = append(values, mentionJIDs(c.mentions), all)
	}
	act, err := NewAction(KindSend, m.now(), values...)
	if err != nil {
		return nil, err
	}
	// editing never adds time: the same expiry on both clocks
	act.Expires, act.born = p.act.Expires, p.act.born
	if _, err := act.Encode(); err != nil {
		return nil, err
	}
	np := *p
	np.act, np.hash, np.tokens, np.bad = act, "", nil, 0
	np.mentions, np.plainAt = c.mentions, c.plain
	np.editedBy = place
	np.edited = !c.same(p.ai)
	np.earlier = append(slices.Clone(p.earlier), earlierRev{id: p.act.ID, c: p.content()})
	size := 0
	for i := len(np.earlier) - 1; i >= 0; i-- {
		size += len(np.earlier[i].c.text)
		if size > maxEarlierBytes || len(np.earlier)-i > maxEarlier {
			np.earlier = slices.Clone(np.earlier[i+1:])
			break
		}
	}
	return &np, nil
}

// ---------- which tags a change left as they were ----------

// tagSpan is one tag in the text as the reader sees it: its byte range, the
// member's id and form in the text ("@" and the id), or "@all".
type tagSpan struct {
	start, end int
	jid, form  string
	all        bool
}

// shownSpans is ShownText with the place of every tag in it, and of every
// "@all" when everyone is notified.
func shownSpans(text string, ms []MentionView, all bool) (string, []tagSpan) {
	type hit struct {
		at, end int
		label   string
		m       MentionView
	}
	var hits []hit
	for _, m := range ms {
		word, ok := strings.CutPrefix(m.At, "@")
		if !ok || word == "" {
			continue
		}
		label := m.Name
		if label == "" {
			label = m.Number
		}
		if label == "" {
			label = word
		}
		for _, i := range atIndexes(text, word) {
			hits = append(hits, hit{i, i + len(m.At), "@" + label, m})
		}
	}
	slices.SortFunc(hits, func(a, b hit) int {
		if a.at != b.at {
			return a.at - b.at
		}
		return b.end - a.end
	})
	var b strings.Builder
	var spans []tagSpan
	last := 0
	for _, h := range hits {
		if h.at < last {
			continue
		}
		b.WriteString(text[last:h.at])
		spans = append(spans, tagSpan{start: b.Len(), end: b.Len() + len(h.label), jid: h.m.JID, form: h.m.At})
		b.WriteString(h.label)
		last = h.end
	}
	b.WriteString(text[last:])
	shown := b.String()
	if all {
		for _, i := range atIndexes(shown, "all") {
			if !slices.ContainsFunc(spans, func(s tagSpan) bool { return i < s.end && s.start < i+4 }) {
				spans = append(spans, tagSpan{start: i, end: i + 4, form: "@all", all: true})
			}
		}
		slices.SortFunc(spans, func(a, b tagSpan) int { return a.start - b.start })
	}
	return shown, spans
}

// keptSpan is a tag left as it was: its index in the spans and its byte
// offset in the new text.
type keptSpan struct {
	span int
	at   int
}

// keptSpans finds the tags of old (spans) that new holds exactly as they
// were, character for character in one piece, still standing alone as a
// tag ("@" not after a letter, nothing that continues a word after it).
// The comparison is by characters, the common start and end first, then a
// shortest edit script (Myers) on the part between; a change too large to
// compare drops the tags inside it. Kept spans are in text order.
func keptSpans(old, new string, spans []tagSpan) []keptSpan {
	if len(spans) == 0 {
		return nil
	}
	a, b := []rune(old), []rune(new)
	// byte offsets of runes
	aOff, bOff := runeOffsets(old), runeOffsets(new)
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	// match[i] is the rune of new that old's rune i stayed as, -1 for none
	match := make([]int, len(a))
	for i := range match {
		match[i] = -1
	}
	for i := 0; i < pre; i++ {
		match[i] = i
	}
	for i := 0; i < suf; i++ {
		match[len(a)-1-i] = len(b) - 1 - i
	}
	midA, midB := a[pre:len(a)-suf], b[pre:len(b)-suf]
	needMid := slices.ContainsFunc(spans, func(s tagSpan) bool {
		si, ei := runeIndex(aOff, s.start), runeIndex(aOff, s.end)
		return si < len(a)-suf && ei > pre
	})
	if needMid && len(midA) > 0 && len(midB) > 0 && len(midA)+len(midB) <= maxDiffRunes {
		for _, pr := range myers(midA, midB, maxDiffEdits) {
			match[pre+pr[0]] = pre + pr[1]
		}
	}
	var out []keptSpan
	for k, s := range spans {
		si, ei := runeIndex(aOff, s.start), runeIndex(aOff, s.end)
		if si >= ei || match[si] < 0 {
			continue
		}
		ok := true
		for i := si + 1; i < ei; i++ {
			if match[i] != match[si]+(i-si) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		at, end := bOff[match[si]], bOff[match[si]]+(s.end-s.start)
		if at > 0 {
			if r, _ := utf8.DecodeLastRuneInString(new[:at]); wordRune(r) {
				continue
			}
		}
		if end < len(new) {
			if r, _ := utf8.DecodeRuneInString(new[end:]); wordRune(r) {
				continue
			}
		}
		out = append(out, keptSpan{span: k, at: at})
	}
	slices.SortFunc(out, func(x, y keptSpan) int { return x.at - y.at })
	return out
}

// runeOffsets is the byte offset of every rune of s, and len(s) at the end.
func runeOffsets(s string) []int {
	out := make([]int, 0, len(s)+1)
	for i := range s {
		out = append(out, i)
	}
	return append(out, len(s))
}

// runeIndex is the rune index of byte offset off (an offset in offs).
func runeIndex(offs []int, off int) int {
	i, _ := slices.BinarySearch(offs, off)
	return i
}

// myers returns the pairs (index in a, index in b) of the runes a shortest
// edit script from a to b keeps, or nil when it needs more than limit
// insertions and deletions (E. W. Myers, "An O(ND) difference algorithm and
// its variations", 1986).
func myers(a, b []rune, limit int) [][2]int {
	n, mm := len(a), len(b)
	total := n + mm
	off := total + 1
	v := make([]int32, 2*total+3)
	var trace [][]int32
	end := -1
	for d := 0; d <= total && d <= limit; d++ {
		trace = append(trace, slices.Clone(v[off-d-1:off+d+2]))
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = int(v[off+k+1])
			} else {
				x = int(v[off+k-1]) + 1
			}
			y := x - k
			for x < n && y < mm && a[x] == b[y] {
				x++
				y++
			}
			v[off+k] = int32(x)
			if x >= n && y >= mm {
				end = d
				break
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 {
		return nil
	}
	var pairs [][2]int
	x, y := n, mm
	for d := end; d > 0; d-- {
		t := trace[d] // v before step d, from index -d-1
		at := func(k int) int { return int(t[k+d+1]) }
		k := x - y
		var pk int
		if k == -d || (k != d && at(k-1) < at(k+1)) {
			pk = k + 1
		} else {
			pk = k - 1
		}
		px := at(pk)
		py := px - pk
		for x > px && y > py {
			x--
			y--
			pairs = append(pairs, [2]int{x, y})
		}
		x, y = px, py
	}
	for x > 0 && y > 0 {
		x--
		y--
		pairs = append(pairs, [2]int{x, y})
	}
	return pairs
}

// ---------- what views and the assistant see ----------

// dropped is what the assistant's tags no longer notify after the person's
// changes: members, and everyone.
func (p *pending) dropped() ([]MentionView, bool) {
	var out []MentionView
	for _, mv := range p.ai.mentions {
		if !slices.ContainsFunc(p.mentions, func(x MentionView) bool { return x.JID == mv.JID }) {
			out = append(out, mv)
		}
	}
	return out, p.ai.all && p.act.Field("mention_all") != "1"
}
