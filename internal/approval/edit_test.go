package approval

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"halyard/internal/draft/drafttest"
	"halyard/internal/i18n"
)

// edit changes the draft behind press p to text, as the view at p.Place.
func (g *rig) edit(p Press, text string) (*EditAnswer, error) {
	g.t.Helper()
	return g.m.Edit(ctx(), EditIn{ID: p.ID, Hash: p.Hash, Token: p.Token, Place: p.Place, Text: &text})
}

// pressFor is the press a view makes for the view an edit answered with.
func pressFor(v *View, place string) Press {
	p := Press{ID: v.ID, Hash: v.Hash, Token: v.Token, Place: place}
	if place == PlaceCard {
		p.Shown = &Shown{Recipient: v.Recipient, Name: v.Name, Text: v.Text, FileSHA256: v.FileSHA256, MentionAll: v.MentionAll}
		for _, mv := range v.Mentions {
			p.Shown.Mentions = append(p.Shown.Mentions, mv.JID)
		}
	}
	return p
}

// Rule: a person's change on the card is a new revision of the same draft
// (new id, hash and value, same expiry); Send sends exactly the changed
// text; the old revision cannot be sent from any view; the audit says who
// changed it and never the text.
func TestEditThenSendOnCard(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "Dinner at 8?")
	win := g.press(v.ID)
	cp := g.openAt(v.ID, PlaceCard)
	g.clk.add(time.Hour) // editing later never adds time
	a, err := g.edit(cp, "Dinner at 9, at the usual place?")
	if err != nil || a.Outcome != "edited" {
		t.Fatalf("edit: %+v %v", a, err)
	}
	n := a.View
	if n.ID == v.ID || n.Hash == v.Hash || n.Token == "" || n.Revision != 2 || n.Replaces != v.ID || n.Expires != v.Expires ||
		n.CreatedAt != v.CreatedAt || n.EditedBy != PlaceCard || !n.Edited || n.AIRevision != 1 || n.Text != "Dinner at 9, at the usual place?" {
		t.Fatalf("new revision: %+v", n)
	}
	for _, p := range []Press{cp, win} {
		_, err := g.m.Approve(ctx(), p)
		expectNotSent(t, g, "press on the old text", err)
		if !errors.Is(err, ErrEdited) || ReasonCode(err) != "edited" {
			t.Fatalf("old revision: %v", err)
		}
	}
	out, err := g.m.Approve(ctx(), pressFor(n, PlaceCard))
	if err != nil || out.State != "sent" {
		t.Fatalf("send: %+v %v", out, err)
	}
	if g.sentCount() != 1 || g.send.sent[0].Text != "Dinner at 9, at the usual place?" || g.send.sent[0].Recipient != alice {
		t.Fatalf("sent: %+v", g.send.sent)
	}
	audit := g.auditText()
	if strings.Contains(audit, "Dinner") {
		t.Fatalf("the audit holds the text:\n%s", audit)
	}
	for _, want := range []string{`"by":"ai"`, `"by":"card"`, `"edited":true`, `"replaced_by":"` + n.ID} {
		if !strings.Contains(audit, want) {
			t.Fatalf("audit lacks %s:\n%s", want, audit)
		}
	}
	// the assistant hears that it was sent and changed by the person, without the text
	st := g.m.Status(ctx(), []string{v.ID})
	if len(st) != 1 || st[0].State != "sent" || !st[0].Changed || st[0].Current != n.ID {
		t.Fatalf("status: %+v", st)
	}
	txt := statusText(i18n.New("en"), st)
	if strings.Contains(txt, "Dinner") || !strings.Contains(txt, "changed") {
		t.Fatalf("status text: %q", txt)
	}
}

// Rule: in the window the same; an expired draft stays expired whatever was
// typed.
func TestEditInWindowKeepsExpiry(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "See you")
	a, err := g.edit(g.press(v.ID), "See you soon")
	if err != nil || a.View.EditedBy != PlaceWindow || a.View.Expires != v.Expires {
		t.Fatalf("%+v %v", a, err)
	}
	if out, err := g.m.Approve(ctx(), pressFor(a.View, PlaceWindow)); err != nil || out.State != "sent" || g.send.sent[0].Text != "See you soon" {
		t.Fatalf("%+v %v", out, err)
	}
	v = g.draft("Alice", "Late")
	p := g.press(v.ID)
	g.clk.add(DraftLifetime + time.Second)
	if _, err := g.edit(p, "Later"); !errors.Is(err, ErrExpired) {
		t.Fatalf("edit after expiry: %v", err)
	}
}

// Rule: Undo goes back to the AI's text; Escape goes back to the text from
// before the current edit (an earlier revision). Unchanged text makes no
// revision.
func TestEditUndoAndEscape(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "one")
	a1, err := g.edit(g.press(v.ID), "one two")
	if err != nil {
		t.Fatal(err)
	}
	a2, err := g.edit(pressFor(a1.View, PlaceWindow), "one two three")
	if err != nil {
		t.Fatal(err)
	}
	same, err := g.edit(pressFor(a2.View, PlaceWindow), "one two three")
	if err != nil || same.Outcome != "unchanged" || same.View.ID != a2.View.ID || same.View.Token != "" {
		t.Fatalf("unchanged: %+v %v", same, err)
	}
	p2 := pressFor(a2.View, PlaceWindow)
	esc, err := g.m.Edit(ctx(), EditIn{ID: p2.ID, Hash: p2.Hash, Token: p2.Token, Place: PlaceWindow, Restore: a1.View.ID})
	if err != nil || esc.View.Text != "one two" || !esc.View.Edited {
		t.Fatalf("escape: %+v %v", esc, err)
	}
	p3 := pressFor(esc.View, PlaceWindow)
	undo, err := g.m.Edit(ctx(), EditIn{ID: p3.ID, Hash: p3.Hash, Token: p3.Token, Place: PlaceWindow, Restore: RestoreAI})
	if err != nil || undo.View.Text != "one" || undo.View.Edited || undo.View.EditedBy != PlaceWindow {
		t.Fatalf("undo: %+v %v", undo, err)
	}
	p4 := pressFor(undo.View, PlaceWindow)
	if _, err := g.m.Edit(ctx(), EditIn{ID: p4.ID, Hash: p4.Hash, Token: p4.Token, Place: PlaceWindow, Restore: "no-such-revision"}); !errors.Is(err, ErrNoEarlier) {
		t.Fatalf("restore of an unknown revision: %v", err)
	}
	// after Undo the draft is the AI's again: the AI may replace it
	if st := g.m.Status(ctx(), []string{v.ID}); st[0].Changed || st[0].Current != undo.View.ID {
		t.Fatalf("status after undo: %+v", st)
	}
	n, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "one, rewritten", Replaces: v.ID})
	if err != nil || n.Replaces != undo.View.ID {
		t.Fatalf("AI replace after undo: %+v %v", n, err)
	}
}

// Rule: a caption changes; the file stays the frozen file, moved without
// reading anything again, and goes out unchanged.
func TestEditCaptionKeepsFile(t *testing.T) {
	g := newRig(t)
	pdf := []byte("%PDF-1.7 test report")
	v, err := g.m.CreateDraft(ctx(), DraftIn{To: groupA, Text: "the report", FileName: "report.pdf", File: pdf})
	if err != nil {
		t.Fatal(err)
	}
	a, err := g.edit(g.openAt(v.ID, PlaceCard), "the final report")
	if err != nil || a.View.FileSHA256 != v.FileSHA256 || a.View.FileSize != v.FileSize || a.View.FileName != "report.pdf" {
		t.Fatalf("%+v %v", a, err)
	}
	if b, err := g.m.File(a.View.ID); err != nil || !bytes.Equal(b, []byte("%PDF-1.7 test report")) {
		t.Fatalf("file of the new revision: %q %v", b, err)
	}
	// a caption may be emptied while a file is there
	a, err = g.edit(pressFor(a.View, PlaceCard), "")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := g.m.Approve(ctx(), pressFor(a.View, PlaceCard)); err != nil || out.State != "sent" {
		t.Fatalf("%+v %v", out, err)
	}
	if s := g.send.sent[0]; s.Text != "" || !bytes.Equal(s.File, []byte("%PDF-1.7 test report")) {
		t.Fatalf("sent: %q %q", s.Text, s.File)
	}
}

// Rule: tags are edited as the reader sees them. A tag left as it was keeps
// notifying; a changed or removed one is dropped and the view says so; a
// name typed by hand, and "@all" typed by hand, notify nobody.
func TestEditTags(t *testing.T) {
	g := newRig(t)
	g.setMembers(groupA, lidMembers(), nil)
	v, err := g.tagDraft(DraftIn{To: groupA, Text: "Hi @Ada Example and @Bob, @all see you", Tags: []string{"Ada Example", "Bob"}, TagEveryone: true})
	if err != nil {
		t.Fatal(err)
	}
	if v.ShownText != "Hi @Ada Example and @Bob, @all see you" || !v.Editable {
		t.Fatalf("shown text: %q", v.ShownText)
	}
	// Bob's tag changed, Cem typed by hand: Ada and everyone stay
	a, err := g.edit(g.openAt(v.ID, PlaceCard), "Hi @Ada Example and @Bobby, @all see you, @Cem Example too")
	if err != nil {
		t.Fatal(err)
	}
	n := a.View
	if got := mentionIDs(n.Mentions); !slices.Equal(got, []string{adaLID}) || !n.MentionAll {
		t.Fatalf("mentions after edit: %v all %v", got, n.MentionAll)
	}
	if n.Text != "Hi @100000000000001 and @Bobby, @all see you, @Cem Example too" {
		t.Fatalf("text: %q", n.Text)
	}
	if !a.Notice || len(a.Lost) != 1 || a.Lost[0].JID != bobLID || a.LostAll {
		t.Fatalf("notice: %+v", a)
	}
	if len(n.DroppedMentions) != 1 || n.DroppedMentions[0].Name != "Bob" || !slices.Contains(n.PlainAt, "@Cem") || !slices.Contains(n.PlainAt, "@Bobby") {
		t.Fatalf("view: dropped %+v plain %v", n.DroppedMentions, n.PlainAt)
	}
	// "@all" removed, then typed again by hand: nobody is notified by it
	a, err = g.edit(pressFor(n, PlaceCard), "Hi @Ada Example, see you")
	if err != nil || a.View.MentionAll || !a.LostAll || !a.View.DroppedAll {
		t.Fatalf("all removed: %+v %v", a, err)
	}
	a, err = g.edit(pressFor(a.View, PlaceCard), "Hi @Ada Example, see you @all")
	if err != nil || a.View.MentionAll || !slices.Contains(a.View.PlainAt, "@all") {
		t.Fatalf("@all typed by hand: %+v %v", a.View, err)
	}
	// Ada's name typed again beside the kept tag: only the kept one notifies
	a, err = g.edit(pressFor(a.View, PlaceCard), "Hi @Ada Example, see you @all and @Ada Example")
	if err != nil || a.View.Text != "Hi @100000000000001, see you @all and @Ada Example" || !slices.Equal(mentionIDs(a.View.Mentions), []string{adaLID}) {
		t.Fatalf("name typed again: %+v %v", a.View, err)
	}
	// the tag's name changed by one letter: dropped
	a, err = g.edit(pressFor(a.View, PlaceCard), "Hi @Ada Exampl, see you")
	if err != nil || len(a.View.Mentions) != 0 || len(a.View.DroppedMentions) != 2 {
		t.Fatalf("tag changed: %+v %v", a.View, err)
	}
	out, err := g.m.Approve(ctx(), pressFor(a.View, PlaceCard))
	if err != nil || out.State != "sent" {
		t.Fatalf("%+v %v", out, err)
	}
	if s := g.send.sent[0]; s.Text != "Hi @Ada Exampl, see you" || len(s.Mentions) != 0 || s.MentionAll {
		t.Fatalf("sent: %+v", s)
	}
}

// Rule: a tag moved within the text, or text typed around it, keeps it.
func TestEditAroundTags(t *testing.T) {
	g := newRig(t)
	g.setMembers(groupA, lidMembers(), nil)
	v, err := g.tagDraft(DraftIn{To: groupA, Text: "@Ada Example please check @Cem Example", Tags: []string{"Ada Example", "Cem Example"}})
	if err != nil {
		t.Fatal(err)
	}
	a, err := g.edit(g.press(v.ID), "Morning @Ada Example, could you please check with @Cem Example today?")
	if err != nil || !slices.Equal(mentionIDs(a.View.Mentions), []string{adaLID, cemLID}) || a.Notice {
		t.Fatalf("typed around: %+v %v", a, err)
	}
	if a.View.Text != "Morning @100000000000001, could you please check with @100000000000003 today?" {
		t.Fatalf("text: %q", a.View.Text)
	}
	// a word typed right after a tag's name joins it: no longer a tag
	a, err = g.edit(pressFor(a.View, PlaceWindow), "Morning @Ada Examples, could you please check with @Cem Example today?")
	if err != nil || !slices.Equal(mentionIDs(a.View.Mentions), []string{cemLID}) {
		t.Fatalf("joined word: %+v %v", a.View.Mentions, err)
	}
}

// Rule: after the person changed a draft, the AI cannot replace it, by the
// old id or the new one; it is told to ask or make a separate draft, and its
// status says "changed by the person" without the text.
func TestAIReplaceOfEditedDraftRefused(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "AI words")
	a, err := g.edit(g.press(v.ID), "my words")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{v.ID, a.View.ID} {
		_, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "AI words again", Replaces: id})
		if !errors.Is(err, ErrChangedByPerson) {
			t.Fatalf("AI replace of %s: %v", id, err)
		}
		if txt := draftErrText(i18n.New("en"), err); !strings.Contains(txt, "person changed") {
			t.Fatalf("text: %q", txt)
		}
	}
	if l := g.m.List(ctx()); len(l) != 1 || l[0].ID != a.View.ID || l[0].Text != "my words" {
		t.Fatalf("the person's text did not stay: %+v", l)
	}
	st := g.m.Status(ctx(), []string{v.ID})
	if st[0].State != "waiting" || !st[0].Changed || st[0].Current != a.View.ID {
		t.Fatalf("status: %+v", st)
	}
	if txt := statusText(i18n.New("en"), st); strings.Contains(txt, "my words") || !strings.Contains(txt, a.View.ID) {
		t.Fatalf("status text: %q", txt)
	}
	// a separate new draft is fine
	if _, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "another message"}); err != nil {
		t.Fatal(err)
	}
	// after a restart the audit still tells
	g.restart()
	if st := g.m.Status(ctx(), []string{v.ID}); st[0].State != "dropped" || !st[0].Changed || st[0].Current != a.View.ID {
		t.Fatalf("status after restart: %+v", st)
	}
}

// Rule: the window and a card at once. A change in one is shown in the
// other, which cannot send the old text; of two changes at once the first
// wins, and the other is told and keeps nothing of its own.
func TestEditInOneViewSendInTheOther(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "draft one")
	win := g.press(v.ID)
	cp := g.openAt(v.ID, PlaceCard)
	a, err := g.edit(win, "draft one, changed in the window")
	if err != nil {
		t.Fatal(err)
	}
	// the card's Send on the old text is refused
	if _, err := g.m.Approve(ctx(), cp); !errors.Is(err, ErrEdited) {
		t.Fatalf("card press: %v", err)
	}
	// its state call with its old hash and value shows it the new revision
	st := g.m.CardStateFor(ctx(), CardStateIn{ID: cp.ID, Hash: cp.Hash, Token: cp.Token})
	if st.View == nil || st.View.ID != a.View.ID || st.View.Token == "" || st.View.EditedBy != PlaceWindow || st.Current != a.View.ID {
		t.Fatalf("card state: %+v", st)
	}
	// a wrong value gets the state, never a view
	if st := g.m.CardStateFor(ctx(), CardStateIn{ID: cp.ID, Hash: cp.Hash, Token: win.Token}); st.View != nil {
		t.Fatal("the window's value opened the new revision for a card")
	}
	if g.m.Follow(ctx(), cp.ID, cp.Hash, "guess", PlaceCard) != nil {
		t.Fatal("a guessed value followed")
	}
	// both edit at once: the card's change on the old revision comes second
	late, err := g.edit(cp, "draft one, changed on the card")
	if err != nil || late.Outcome != "changed_elsewhere" || late.View.ID != a.View.ID || late.View.Text != "draft one, changed in the window" || late.View.Token == "" {
		t.Fatalf("second change: %+v %v", late, err)
	}
	// the card sends the window's text with its new value
	if out, err := g.m.Approve(ctx(), pressFor(late.View, PlaceCard)); err != nil || out.State != "sent" || g.send.sent[0].Text != "draft one, changed in the window" {
		t.Fatalf("%+v %v", out, err)
	}
	if g.sentCount() != 1 {
		t.Fatal("sent twice")
	}
	// drawn again with its first revision, the card gets what went out; a
	// wrong value, a wrong hash or the window's value gets nothing
	st = g.m.CardStateFor(ctx(), CardStateIn{ID: cp.ID, Hash: cp.Hash, Token: cp.Token})
	if st.State != "sent" || st.View != nil || st.Went == nil || st.Went.Text != "draft one, changed in the window" || st.Went.Token != "" {
		t.Fatalf("after the send: %+v", st)
	}
	for _, in := range []CardStateIn{{ID: cp.ID, Hash: cp.Hash, Token: win.Token}, {ID: cp.ID, Hash: cp.Hash, Token: "guess"}, {ID: cp.ID, Hash: cp.Hash},
		{ID: cp.ID, Hash: strings.Repeat("0", 64), Token: cp.Token}} {
		if st := g.m.CardStateFor(ctx(), in); st.Went != nil {
			t.Fatalf("the text for %+v", in)
		}
	}
	// after a restart nothing is kept: the state still says it changed
	g.restart()
	if st := g.m.CardStateFor(ctx(), CardStateIn{ID: cp.ID, Hash: cp.Hash, Token: cp.Token}); st.Went != nil || st.Current == "" || st.State != "sent" {
		t.Fatalf("after a restart: %+v", st)
	}
}

// Rule: every rule for the AI's text holds for typed text; a refused change
// keeps nothing and the draft waits as it was.
func TestEditRefusals(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "fine")
	p := g.openAt(v.ID, PlaceCard)
	long := strings.Repeat("a", MaxTextBytes+1)
	for what, c := range map[string]struct {
		text string
		want error
		code string
	}{
		"line separator": {"a\u2028b", ErrRefusedChar, "refused_char"},
		"control":        {"a\x07b", ErrRefusedChar, "refused_char"},
		"empty":          {"  \n ", ErrEmptyDraft, "empty"},
		"too long":       {long, ErrTextInvalid, "too_long"},
		"not UTF-8":      {"a\xffb", ErrTextInvalid, "too_long"},
		"private key":    {"-----BEGIN OPENSSH PRIVATE KEY-----\nabc", nil, "secret"},
	} {
		_, err := g.edit(p, c.text)
		if err == nil || (c.want != nil && !errors.Is(err, c.want)) || editCode(err) != c.code {
			t.Fatalf("%s: %v (%s)", what, err, editCode(err))
		}
	}
	ans := g.m.editRefusal(ctx(), v.ID, refusedChar(0x2028))
	if ans.Outcome != "refused_char" || ans.Char != "U+2028" {
		t.Fatalf("refusal answer: %+v", ans)
	}
	if l := g.m.List(ctx()); len(l) != 1 || l[0].ID != v.ID || l[0].Text != "fine" {
		t.Fatalf("a refused change changed the draft: %+v", l)
	}
	if out, err := g.m.Approve(ctx(), p); err != nil || out.State != "sent" || g.send.sent[0].Text != "fine" {
		t.Fatalf("%+v %v", out, err)
	}
	// voice and audio carry no text
	vv, err := g.m.CreateDraft(ctx(), DraftIn{To: alice, FileName: "memo.opus", File: drafttest.Opus(4)})
	if err != nil || vv.Editable {
		t.Fatalf("voice editable: %+v %v", vv, err)
	}
	if _, err := g.edit(g.press(vv.ID), "words"); !errors.Is(err, ErrNotEditable) {
		t.Fatalf("voice edit: %v", err)
	}
	// a hidden character that is shown as a box is kept, and is something new to see
	w := g.draft("Alice", "plain")
	a, err := g.edit(g.press(w.ID), "plain\u200e text")
	if err != nil || !a.Notice || !a.View.HasHidden {
		t.Fatalf("box: %+v %v", a, err)
	}
}

// Rule: a change is checked like a press: the hash and the view's own value
// at its place; five wrong ones drop the draft; a card change needs the card
// switched on.
func TestEditNeedsTheViewsValue(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "hello")
	win := g.press(v.ID)
	cp := g.openAt(v.ID, PlaceCard)
	for what, p := range map[string]Press{
		"window value on the card": {ID: v.ID, Hash: v.Hash, Token: win.Token, Place: PlaceCard},
		"no value":                 {ID: v.ID, Hash: v.Hash, Place: PlaceCard},
		"wrong hash":               {ID: v.ID, Hash: strings.Repeat("0", 64), Token: cp.Token, Place: PlaceCard},
	} {
		if _, err := g.edit(p, "changed by a program"); !errors.Is(err, ErrNotOpened) && !errors.Is(err, ErrStale) {
			t.Fatalf("%s: %v", what, err)
		}
	}
	if l := g.m.List(ctx()); len(l) != 1 || l[0].Text != "hello" {
		t.Fatalf("changed: %+v", l)
	}
	mustCard(g, false)
	if _, err := g.edit(cp, "x"); !errors.Is(err, ErrCardOff) {
		t.Fatalf("card off: %v", err)
	}
	mustCard(g, true)
	for range 2 {
		_, _ = g.edit(Press{ID: v.ID, Hash: v.Hash, Token: "guess", Place: PlaceWindow}, "x")
	}
	if l := g.m.List(ctx()); len(l) != 0 {
		t.Fatal("five wrong values did not drop the draft")
	}
	if !strings.Contains(g.auditText(), `"op":"edit"`) {
		t.Fatalf("refused changes are not audited:\n%s", g.auditText())
	}
}

// Rule: editing works while new drafts are paused, and needs no free slot.
func TestEditWhilePausedAndFull(t *testing.T) {
	g := newRig(t)
	var vs []*View
	for range MaxPending {
		vs = append(vs, g.draft("Alice", "x"))
	}
	g.m.mu.Lock()
	g.m.pausedUntil = g.clk.now().Add(time.Hour)
	g.m.mu.Unlock()
	if _, err := g.edit(g.press(vs[0].ID), "y"); err != nil {
		t.Fatalf("edit while paused and full: %v", err)
	}
}

// Rule: a failed save keeps nothing: the old revision waits on.
func TestEditFailedSave(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "kept")
	p := g.press(v.ID)
	g.db.Close() // the audit cannot be written
	if _, err := g.edit(p, "lost"); err == nil {
		t.Fatal("a change was kept without its audit row")
	}
	g.m.mu.Lock()
	old := g.m.pending[v.ID]
	n := len(g.m.pending)
	_, linked := g.m.edits[v.ID]
	g.m.mu.Unlock()
	if old == nil || n != 1 || linked || old.act.Field("text") != "kept" {
		t.Fatalf("the old revision does not wait on: %v %d %v", old, n, linked)
	}
	g.open() // for the cleanup
}

// keptSpans finds tags by comparing texts, never by their names.
func TestKeptSpans(t *testing.T) {
	ms := []MentionView{{JID: adaLID, At: "@100000000000001", Name: "Ada"}}
	text := "@100000000000001 hi @100000000000001"
	shown, spans := shownSpans(text, ms, false)
	if shown != "@Ada hi @Ada" || len(spans) != 2 {
		t.Fatalf("%q %+v", shown, spans)
	}
	for _, c := range []struct {
		new  string
		kept int
	}{
		{"@Ada hi @Ada", 2}, {"@Ada hi", 1}, {"hi @Ada", 1}, {"@Ad hi @Ada", 1}, {"@Ada, hi there @Ada!", 2}, {"", 0},
		{"@Adam hi @Ada", 1}, {"x@Ada hi @Ada", 1}, {strings.Repeat("long text ", 3000), 0},
	} {
		if got := keptSpans(shown, c.new, spans); len(got) != c.kept {
			t.Errorf("%q: kept %d, want %d", c.new, len(got), c.kept)
		}
	}
	if p := myers([]rune("abc"), []rune("xyz"), 2); p != nil {
		t.Fatal("myers went over its limit")
	}
	if p := myers([]rune("abcd"), []rune("acd"), 10); len(p) != 3 {
		t.Fatalf("myers: %v", p)
	}
}

// A long edit makes one revision per pause in typing; Escape still goes back
// to the text from before it, and a few very long texts do not pile up.
func TestEscapeAfterManyChanges(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "start")
	cur := v
	p := g.press(v.ID)
	for i := range 120 {
		r, err := g.edit(p, "start"+strings.Repeat("x", i+1))
		if err != nil {
			t.Fatal(err)
		}
		cur = r.View
		p = pressFor(cur, PlaceWindow)
	}
	r, err := g.m.Edit(ctx(), EditIn{ID: p.ID, Hash: p.Hash, Token: p.Token, Place: PlaceWindow, Restore: v.ID})
	if err != nil || r.View.Text != "start" {
		t.Fatalf("escape after 120 changes: %+v %v", r, err)
	}
	p = pressFor(r.View, PlaceWindow)
	for i := range 100 {
		r, err := g.edit(p, strings.Repeat("y", MaxTextBytes-1-i))
		if err != nil {
			t.Fatal(err)
		}
		p = pressFor(r.View, PlaceWindow)
	}
	g.m.mu.Lock()
	defer g.m.mu.Unlock()
	size := 0
	for _, e := range g.m.pending[p.ID].earlier {
		size += len(e.c.text)
	}
	if size > maxEarlierBytes {
		t.Fatalf("earlier texts hold %d bytes", size)
	}
}
