package approval

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"halyard/internal/draft/drafttest"
	"halyard/internal/i18n"
)

// Made-up members. groupA uses private ids (LIDs) unless a test says
// otherwise.
const (
	adaLID = "100000000000001@lid"
	adaPN  = "15550102@s.whatsapp.net"
	bobLID = "100000000000002@lid"
	cemLID = "100000000000003@lid"
	samLID = "100000000000004@lid"
	sam2   = "100000000000005@lid"
)

func lidMembers() []Member {
	return []Member{
		{JID: adaLID, LID: adaLID, PN: adaPN, Name: "Ada Example", Number: "+15550102"},
		{JID: bobLID, LID: bobLID, Name: "~Bob"}, // a name the person chose, number not known
		{JID: cemLID, LID: cemLID, PN: "15550103@s.whatsapp.net", Name: "Cem Example", Number: "+15550103"},
	}
}

func (g *rig) setMembers(group string, ms []Member, err error) {
	g.listMu.Lock()
	defer g.listMu.Unlock()
	if g.members == nil {
		g.members = map[string][]Member{}
	}
	g.members[group], g.membersErr = ms, err
}

func (g *rig) tagDraft(in DraftIn) (*View, error) {
	g.t.Helper()
	return g.m.CreateDraft(ctx(), in)
}

func TestTagsInLIDGroup(t *testing.T) {
	g := newRig(t)
	g.setMembers(groupA, lidMembers(), nil)
	v, err := g.tagDraft(DraftIn{To: groupA, Text: "Hi @Ada Example and @Bob, @team is plain; mail a@b.example", Tags: []string{"Ada Example", "@Bob"}})
	if err != nil {
		t.Fatal(err)
	}
	if v.Text != "Hi @100000000000001 and @100000000000002, @team is plain; mail a@b.example" {
		t.Fatalf("text: %q", v.Text)
	}
	want := []MentionView{
		{JID: adaLID, At: "@100000000000001", Name: "Ada Example", NameVisible: "Ada Example", NameSource: "address book", Number: "+15550102"},
		{JID: bobLID, At: "@100000000000002", Name: "Bob", NameVisible: "Bob", NameSource: "chosen by the contact"},
	}
	if !slices.Equal(v.Mentions, want) || v.MentionAll || v.GroupMembers != 3 || !slices.Equal(v.PlainAt, []string{"@team"}) {
		t.Fatalf("view: %+v %v %d %v", v.Mentions, v.MentionAll, v.GroupMembers, v.PlainAt)
	}
	a := g.action(v.ID)
	if len(a.Fields) != 11 || a.Field("mentions") != adaLID+"\n"+bobLID || a.Field("mention_all") != "0" {
		t.Fatalf("hashed fields: %q", a.Fields)
	}
	// what the assistant reads: how many are notified and the plain @word, no member data
	for _, card := range []bool{false, true} {
		txt := draftText(i18n.New("en"), v, card)
		if !strings.Contains(txt, "Tagged members who get notified: 2.") || !strings.Contains(txt, "@team") {
			t.Fatalf("assistant text: %s", txt)
		}
		for _, secret := range []string{"Ada", "Bob", "5550102", "100000000000001"} {
			if strings.Contains(txt, secret) {
				t.Fatalf("assistant text names a member (%s): %s", secret, txt)
			}
		}
	}
	if _, err := g.approve(v.ID); err != nil {
		t.Fatal(err)
	}
	pl := g.send.sent[0]
	if pl.Text != v.Text || !slices.Equal(pl.Mentions, []string{adaLID, bobLID}) || pl.MentionAll {
		t.Fatalf("sent: %+v", pl)
	}
}

func TestTagsInPhoneGroupAndEveryone(t *testing.T) {
	g := newRig(t)
	g.setMembers(groupA, []Member{{JID: adaPN, PN: adaPN, Name: "Ada Example", Number: "+15550102"}}, nil)
	// by id and by number: one member, one mention
	v, err := g.tagDraft(DraftIn{To: groupA, Text: "@15550102@s.whatsapp.net and @+1 555 0102 hi", Tags: []string{adaPN, "+1 555 0102"}})
	if err != nil {
		t.Fatal(err)
	}
	if v.Text != "@15550102 and @15550102 hi" || len(v.Mentions) != 1 || v.Mentions[0].JID != adaPN {
		t.Fatalf("by id and number: %q %+v", v.Text, v.Mentions)
	}
	// everyone
	v, err = g.tagDraft(DraftIn{To: groupA, Text: "@all the meeting moved", TagEveryone: true})
	if err != nil {
		t.Fatal(err)
	}
	if !v.MentionAll || len(v.Mentions) != 0 || v.GroupMembers != 1 || len(v.PlainAt) != 0 || g.action(v.ID).Field("mention_all") != "1" {
		t.Fatalf("everyone: %+v", v)
	}
	if txt := draftText(i18n.New("en"), v, false); !strings.Contains(txt, "Notifies everyone in the group (@all).") {
		t.Fatal(txt)
	}
	if _, err := g.approve(v.ID); err != nil || !g.send.sent[0].MentionAll || len(g.send.sent[0].Mentions) != 0 {
		t.Fatalf("everyone sent: %v %+v", err, g.send.sent)
	}
	// everyone while the member list cannot be read: still allowed, without a count
	g.setMembers(groupA, nil, errors.New("offline"))
	v, err = g.tagDraft(DraftIn{To: groupA, Text: "@all hi", TagEveryone: true})
	if err != nil || v.GroupMembers != 0 || !v.MentionAll {
		t.Fatalf("everyone, members unknown: %+v %v", v, err)
	}
	// "@all" without the flag is plain text
	v, err = g.tagDraft(DraftIn{To: groupA, Text: "thanks @all"})
	if err != nil || v.MentionAll || !slices.Equal(v.PlainAt, []string{"@all"}) || len(g.action(v.ID).Fields) != 9 {
		t.Fatalf("plain @all: %+v %v", v, err)
	}
}

func TestTagRefusals(t *testing.T) {
	g := newRig(t)
	ms := append(lidMembers(), Member{JID: samLID, LID: samLID, Name: "Sam"}, Member{JID: sam2, LID: sam2, Name: "sam"},
		Member{JID: "100000000000006@lid", LID: "100000000000006@lid", Name: "Bob@Work"},
		Member{JID: "100000000000007@lid", LID: "100000000000007@lid", Name: "Eve\u200b", Number: "+15550107"})
	g.setMembers(groupA, ms, nil)
	many := make([]string, MaxTags+1)
	for i := range many {
		many[i] = "+1 555 01" + strconv.Itoa(10+i)
	}
	cases := []struct {
		what string
		in   DraftIn
		err  error
	}{
		{"tag in a one-to-one chat", DraftIn{To: alice, Text: "@Ada hi", Tags: []string{"Ada"}}, ErrTagNotGroup},
		{"everyone in a one-to-one chat", DraftIn{To: alice, Text: "@all hi", TagEveryone: true}, ErrTagNotGroup},
		{"tag not in the text", DraftIn{To: groupA, Text: "hi all", Tags: []string{"Ada Example"}}, ErrTagNotInText},
		{"tag only inside a longer word", DraftIn{To: groupA, Text: "hi @Ada Examples", Tags: []string{"Ada Example"}}, ErrTagNotInText},
		{"tag inside an e-mail address", DraftIn{To: groupA, Text: "mail x@Bob", Tags: []string{"Bob"}}, ErrTagNotInText},
		{"everyone without @all", DraftIn{To: groupA, Text: "hi everyone", TagEveryone: true}, ErrTagAllNotInText},
		{"two members with the same name", DraftIn{To: groupA, Text: "@Sam hi", Tags: []string{"Sam"}}, ErrTagNoMember},
		{"unknown name", DraftIn{To: groupA, Text: "@Zoe hi", Tags: []string{"Zoe"}}, ErrTagNoMember},
		{"number of no member", DraftIn{To: groupA, Text: "@+1 555 0199 hi", Tags: []string{"+1 555 0199"}}, ErrTagNoMember},
		{"id of no member", DraftIn{To: groupA, Text: "@100000000000099@lid hi", Tags: []string{"100000000000099@lid"}}, ErrTagNoMember},
		{"name hiding a character", DraftIn{To: groupA, Text: "@Eve hi", Tags: []string{"Eve"}}, ErrTagNoMember},
		{"line break in a tag", DraftIn{To: groupA, Text: "@Ada hi", Tags: []string{"Ada\nExample"}}, ErrTagInvalid},
		{"hidden character in a tag", DraftIn{To: groupA, Text: "@Ada hi", Tags: []string{"Ad\u2060a"}}, ErrTagInvalid},
		{"empty tag", DraftIn{To: groupA, Text: "@ hi", Tags: []string{"@"}}, ErrTagInvalid},
		{"too many tags", DraftIn{To: groupA, Text: "hi", Tags: many}, ErrTooManyTags},
		{"voice with text", DraftIn{To: groupA, Text: "listen", FileName: "memo.ogg", File: drafttest.Opus(2)}, ErrAudioText},
	}
	en := i18n.New("en")
	for _, c := range cases {
		_, err := g.tagDraft(c.in)
		if !errors.Is(err, c.err) {
			t.Errorf("%s: got %v, want %v", c.what, err, c.err)
			continue
		}
		// the assistant's text names the rule, never a member it could not read
		txt := draftErrText(en, err)
		for _, secret := range []string{"Ada Example", "Cem", "5550102", "5550107", "100000000000004", "100000000000005"} {
			if strings.Contains(txt, secret) && !strings.Contains(strings.Join(append(c.in.Tags, c.in.Text), " "), secret) {
				t.Errorf("%s: the refusal names member data: %s", c.what, txt)
			}
		}
	}
	// the same refusal for a name of nobody and a name of two people
	_, e1 := g.tagDraft(DraftIn{To: groupA, Text: "@Sam hi", Tags: []string{"Sam"}})
	_, e2 := g.tagDraft(DraftIn{To: groupA, Text: "@Zed hi", Tags: []string{"Zed"}})
	if strings.Replace(draftErrText(en, e1), "Sam", "X", 1) != strings.Replace(draftErrText(en, e2), "Zed", "X", 1) {
		t.Fatalf("refusals differ: %q / %q", draftErrText(en, e1), draftErrText(en, e2))
	}
	// the member list cannot be read: tags are refused, plainly
	g.setMembers(groupA, nil, errors.New("offline"))
	if _, err := g.tagDraft(DraftIn{To: groupA, Text: "@Ada Example hi", Tags: []string{"Ada Example"}}); !errors.Is(err, ErrTagMembersUnknown) {
		t.Fatalf("members unknown: %v", err)
	}
	if len(g.send.sent) != 0 {
		t.Fatal("a refused draft was sent")
	}
}

func TestTagNamesWithAtAndHiddenCharacters(t *testing.T) {
	g := newRig(t)
	eve := Member{JID: "100000000000007@lid", LID: "100000000000007@lid", PN: "15550107@s.whatsapp.net", Name: "Eve\u200bAdmin", Number: "+15550107"}
	g.setMembers(groupA, []Member{{JID: "100000000000006@lid", LID: "100000000000006@lid", Name: "Bob@Work"}, eve}, nil)
	v, err := g.tagDraft(DraftIn{To: groupA, Text: "@Bob@Work and @+1 555 0107", Tags: []string{"Bob@Work", "+1 555 0107"}})
	if err != nil {
		t.Fatal(err)
	}
	if v.Text != "@100000000000006 and @100000000000007" || len(v.Mentions) != 2 {
		t.Fatalf("%q %+v", v.Text, v.Mentions)
	}
	if v.Mentions[1].NameVisible != "Eve<U+200B>Admin" || !v.HasHidden {
		t.Fatalf("a hidden character in a tagged name is not shown: %+v %v", v.Mentions[1], v.HasHidden)
	}
}

func TestTaggedMemberLeftAtPress(t *testing.T) {
	g := newRig(t)
	g.setMembers(groupA, lidMembers(), nil)
	v, err := g.tagDraft(DraftIn{To: groupA, Text: "@Ada Example hi", Tags: []string{"Ada Example"}})
	if err != nil {
		t.Fatal(err)
	}
	p := g.press(v.ID)
	// the list cannot be read at the press: nothing is sent, the draft waits
	g.setMembers(groupA, lidMembers(), errors.New("offline"))
	if _, err := g.m.Approve(ctx(), p); !errors.Is(err, ErrMembersUnknown) || ReasonCode(err) != "members_unknown" {
		t.Fatalf("members unknown at the press: %v", err)
	}
	if st := g.m.Status(ctx(), []string{v.ID}); st[0].State != "waiting" {
		t.Fatalf("draft did not wait on: %+v", st)
	}
	// Ada left: nothing is sent, the draft ends and says why
	g.setMembers(groupA, lidMembers()[1:], nil)
	if _, err := g.m.Approve(ctx(), p); !errors.Is(err, ErrMemberLeft) || ReasonCode(err) != "member_left" {
		t.Fatalf("member left: %v", err)
	}
	if _, err := g.m.Approve(ctx(), p); !errors.Is(err, ErrMemberLeft) {
		t.Fatalf("second press: %v", err)
	}
	if len(g.send.sent) != 0 || g.send.calls.Load() != 0 {
		t.Fatal("sent although a tagged person left")
	}
	if st := g.m.Status(ctx(), []string{v.ID}); st[0].State != "dropped" {
		t.Fatalf("state: %+v", st)
	}
	// still a member: sent
	g.setMembers(groupA, lidMembers(), nil)
	v, _ = g.tagDraft(DraftIn{To: groupA, Text: "@Ada Example hi", Tags: []string{"Ada Example"}})
	if out, err := g.approve(v.ID); err != nil || out.State != "sent" {
		t.Fatalf("%+v %v", out, err)
	}
}

// The AI changes the tags after the person opened the draft: the old press
// cannot send the new tags, and a card that shows other tags than the
// stored draft cannot send either.
func TestTagsChangedAfterOpen(t *testing.T) {
	g := newRig(t)
	g.setMembers(groupA, lidMembers(), nil)
	v1, err := g.tagDraft(DraftIn{To: groupA, Text: "@Ada Example see this", Tags: []string{"Ada Example"}})
	if err != nil {
		t.Fatal(err)
	}
	win, card := g.press(v1.ID), g.openAt(v1.ID, PlaceCard)
	v2, err := g.tagDraft(DraftIn{To: groupA, Text: "@Ada Example see this, @all", Tags: []string{"Ada Example"}, TagEveryone: true, Replaces: v1.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []Press{win, card} {
		if _, err := g.m.Approve(ctx(), p); !errors.Is(err, ErrReplaced) {
			t.Fatalf("old press: %v", err)
		}
	}
	// the old hash on the new draft
	if _, err := g.m.Approve(ctx(), Press{ID: v2.ID, Hash: v1.Hash, Token: g.press(v2.ID).Token, Place: PlaceWindow}); !errors.Is(err, ErrStale) {
		t.Fatalf("old hash: %v", err)
	}
	// a card that showed no tags, other tags, or no "everyone"
	for _, change := range []func(s *Shown){
		func(s *Shown) { s.Mentions = nil },
		func(s *Shown) { s.Mentions = []string{bobLID} },
		func(s *Shown) { s.MentionAll = false },
	} {
		p := g.openAt(v2.ID, PlaceCard)
		change(p.Shown)
		if _, err := g.m.Approve(ctx(), p); !errors.Is(err, ErrShownChanged) {
			t.Fatalf("changed tags on the card: %v", err)
		}
	}
	if len(g.send.sent) != 0 {
		t.Fatal("sent")
	}
	if out, err := g.m.Approve(ctx(), g.openAt(v2.ID, PlaceCard)); err != nil || out.State != "sent" {
		t.Fatalf("card with the right tags: %+v %v", out, err)
	}
}

// While the press waits for the member list, the card is switched off, or
// the draft's time runs out: the press does not send.
func TestPressCheckedAgainAfterMemberLookup(t *testing.T) {
	for name, c := range map[string]struct {
		meanwhile func(g *rig)
		want      error
	}{
		"card off":               {func(g *rig) { mustCard(g, false) }, ErrCardOff},
		"card off and on again":  {func(g *rig) { mustCard(g, false); mustCard(g, true) }, ErrNotOpened},
		"the draft's time is up": {func(g *rig) { g.clk.add(25 * time.Hour) }, ErrExpired},
	} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t)
			mustCard(g, true)
			g.setMembers(groupA, lidMembers(), nil)
			v, err := g.tagDraft(DraftIn{To: groupA, Text: "@Ada Example hi", Tags: []string{"Ada Example"}})
			if err != nil {
				t.Fatal(err)
			}
			p := g.openAt(v.ID, PlaceCard)
			list := g.m.o.Members
			g.m.o.Members = func(ctx context.Context, group string) ([]Member, error) {
				c.meanwhile(g)
				return list(ctx, group)
			}
			if _, err := g.m.Approve(ctx(), p); !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
			if len(g.send.sent) != 0 || g.send.calls.Load() != 0 {
				t.Fatal("sent")
			}
		})
	}
}

func mustCard(g *rig, on bool) {
	g.t.Helper()
	if _, err := g.m.CardSet(ctx(), on); err != nil {
		g.t.Fatal(err)
	}
}

// oldEncode is the send encoding of the version before tags existed, written
// out here so a change to Encode cannot also change what it is compared with.
func oldEncode(a *Action) []byte {
	names := []string{"sender", "recipient", "text", "file_name", "file_mime", "file_size", "file_sha256", "mark_read_upto", "mark_read_count"}
	lp := func(b []byte, s string) []byte { return append(binary.BigEndian.AppendUint32(b, uint32(len(s))), s...) }
	b := lp(lp([]byte("HALYARD-ACTION\x00v2\x00"), string(a.Kind)), a.ID)
	b = append(b, a.Nonce[:]...)
	b = binary.BigEndian.AppendUint64(b, uint64(a.Expires.Unix()))
	b = binary.BigEndian.AppendUint32(b, uint32(len(names)))
	for i, n := range names {
		b = lp(lp(b, n), a.Fields[i])
	}
	return b
}

// Drafts without tags keep the old encoding, the old card's answer and the
// old view shape, so a draft stored by the version before keeps its meaning.
func TestDraftsWithoutTagsKeepTheirMeaning(t *testing.T) {
	g := newRig(t)
	v := g.draft(groupA, "no tags here")
	a := g.action(v.ID)
	enc, err := a.Encode()
	if err != nil || len(a.Fields) != 9 || !bytes.Equal(enc, oldEncode(a)) {
		t.Fatalf("a draft without tags is not encoded as before: %v", err)
	}
	if a.Field("mentions") != "" || a.Field("mention_all") != "" {
		t.Fatal("an old draft reads as tagged")
	}
	// the same values with empty tag fields are another encoding, never the same hash
	b := *a
	b.Fields = append(slices.Clone(a.Fields), "", "0")
	h1, _ := a.Hash()
	h2, _ := b.Hash()
	if h1 == h2 {
		t.Fatal("tagged and untagged encodings collide")
	}
	// an old card's press (no tag keys in "shown") sends an untagged draft
	p := g.openAt(v.ID, PlaceCard)
	raw, _ := json.Marshal(map[string]any{"recipient": p.Shown.Recipient, "name": p.Shown.Name, "text": p.Shown.Text, "file_sha256": p.Shown.FileSHA256})
	var old Shown
	if err := json.Unmarshal(raw, &old); err != nil {
		t.Fatal(err)
	}
	p.Shown = &old
	if out, err := g.m.Approve(ctx(), p); err != nil || out.State != "sent" || len(g.send.sent[0].Mentions) != 0 || g.send.sent[0].MentionAll {
		t.Fatalf("old card press: %+v %v", out, err)
	}
	// the view of an untagged draft has no tag keys at all
	vb, _ := json.Marshal(g.draft(alice, "hello"))
	for _, k := range []string{"mentions", "mention_all", "group_members", "plain_at"} {
		if bytes.Contains(vb, []byte(`"`+k+`"`)) {
			t.Fatalf("untagged view has %s: %s", k, vb)
		}
	}
	// an old card on a tagged draft cannot send the tags it never showed
	g.setMembers(groupA, lidMembers(), nil)
	tv, err := g.tagDraft(DraftIn{To: groupA, Text: "@Ada Example hi", Tags: []string{"Ada Example"}})
	if err != nil {
		t.Fatal(err)
	}
	tp := g.openAt(tv.ID, PlaceCard)
	tp.Shown = &Shown{Recipient: tp.Shown.Recipient, Name: tp.Shown.Name, Text: tp.Shown.Text}
	if _, err := g.m.Approve(ctx(), tp); !errors.Is(err, ErrShownChanged) {
		t.Fatalf("old card on a tagged draft: %v", err)
	}
}

// A voice message shows its length and goes as a voice message; the audit
// keeps the tags.
func TestVoiceDraftAndAudit(t *testing.T) {
	g := newRig(t)
	v, err := g.m.CreateDraft(ctx(), DraftIn{To: alice, FileName: "memo.opus", File: drafttest.Opus(4)})
	if err != nil {
		t.Fatal(err)
	}
	if !v.Voice || v.AudioSeconds != 4 || !strings.Contains(draftText(i18n.New("en"), v, false), "voice message of 4 seconds") {
		t.Fatalf("voice view: %+v", v)
	}
	v, err = g.m.CreateDraft(ctx(), DraftIn{To: alice, FileName: "song.mp3", File: drafttest.MP3(100, false)})
	if err != nil || v.Voice || v.AudioSeconds != 3 {
		t.Fatalf("mp3 view: %+v %v", v, err)
	}
	g.setMembers(groupA, lidMembers(), nil)
	tv, _ := g.tagDraft(DraftIn{To: groupA, Text: "@Ada Example @all", Tags: []string{"Ada Example"}, TagEveryone: true})
	f := actionFields(g.action(tv.ID))
	if ids, _ := f["mentions"].([]string); !slices.Equal(ids, []string{adaLID}) || f["mention_all"] != true {
		t.Fatalf("audit fields: %v", f)
	}
}

// Character counts follow what the reader sees: a tag counts as "@" and the
// member's name (their number when no name is known), never as its id form.
func TestCountsWhatTheReaderSees(t *testing.T) {
	for _, c := range []struct {
		text string
		tags []string
		want int
	}{
		{"@Lena sample", []string{"Lena"}, 12},
		{"@Lena @Lena", []string{"Lena"}, 11},
		{"Hi @+1 555 0103!", []string{"+1 555 0103"}, 14},
		{"no tags here", nil, 12},
	} {
		g := newRig(t) // a new one each time: at most 3 drafts wait
		g.setMembers(groupA, []Member{
			{JID: adaLID, LID: adaLID, Name: "Lena", Number: "+15550102"},
			{JID: cemLID, LID: cemLID, PN: "15550103@s.whatsapp.net", Number: "+15550103"},
		}, nil)
		v, err := g.tagDraft(DraftIn{To: groupA, Text: c.text, Tags: c.tags})
		if err != nil {
			t.Fatal(err)
		}
		if n := len([]rune(ShownText(v.Text, v.Mentions))); n != c.want {
			t.Fatalf("%q: shown %q, %d characters, want %d", c.text, ShownText(v.Text, v.Mentions), n, c.want)
		}
		if txt := draftText(i18n.New("en"), v, true); !strings.Contains(txt, "Text: "+strconv.Itoa(c.want)+" characters.") {
			t.Fatalf("%q: assistant text: %s", c.text, txt)
		}
	}
}
