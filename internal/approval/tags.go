package approval

// Tags (mentions) in a group draft. The assistant names each member to tag
// explicitly, by phone number, member id or exact shown name, and writes
// "@" and that tag in the text; "@word" alone never tags anyone. The daemon
// matches each tag against the group's own member list and writes the text
// the way WhatsApp needs it: "@" and the user part of the member's id (the
// private id, LID, in groups that use them). Everyone is tagged with
// "@all" in the text and the explicit flag. The tagged ids are hashed with
// the draft, so a tag the person did not see cannot be sent.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"halyard/internal/draft"
	"halyard/internal/i18n"
	"halyard/internal/policy"
	"halyard/internal/policy/rule"
)

// Member is one member of a group as the group's own list gives it, with
// what the archive knows about the person.
type Member struct {
	// JID is the address a mention uses: the LID in groups that use LIDs,
	// the phone-number JID otherwise.
	JID string
	PN  string // phone-number JID, "" not known
	LID string // LID, "" not known
	// Name is the name shown for the person ("" not known); with a leading
	// "~" it was chosen by the person, not taken from the address book.
	Name   string
	Number string // "+15550101", "" not known
}

// Limits of tags. MaxTags is this project's own limit: a draft that would
// tag more people should notify everyone instead.
const (
	MaxTags     = 50
	maxTagBytes = 100
	maxPlainAts = 10
)

// MentionView is one tagged member as a view shows it.
type MentionView struct {
	JID string `json:"jid"`
	// At is the exact "@..." the text holds for this member; views show it
	// as "@" and the name, the way the receiver's WhatsApp does.
	At          string `json:"at"`
	Name        string `json:"name,omitempty"`
	NameVisible string `json:"name_visible,omitempty"`
	NameSource  string `json:"name_source,omitempty"` // "address book", "chosen by the contact", "none"
	Number      string `json:"number,omitempty"`
}

// Refusals of tags. Their texts give the assistant no member data: a tag
// that matches nobody, several people or someone outside the group gets the
// same answer.
var (
	ErrTagNotGroup       = errors.New("tags and tag_everyone work only in group chats")
	ErrTagNotInText      = errors.New("a tag is not in the text")
	ErrTagAllNotInText   = errors.New("with tag_everyone the text must contain @all")
	ErrTagNoMember       = errors.New("a tag does not name exactly one member of the group")
	ErrTagMembersUnknown = errors.New("the group's member list could not be read")
	ErrTagInvalid        = errors.New("a tag is not acceptable")
	ErrTooManyTags       = errors.New("too many tags")
	// At the press: a tagged person is no longer in the group.
	ErrMemberLeft = errors.New("not sent: a tagged person is no longer in this group; ask the AI for a new draft")
	// At the press: the member list could not be read; the draft waits on.
	ErrMembersUnknown = errors.New("not sent: Halyard could not check that the tagged people are still in the group; try again when WhatsApp is connected")
)

// tagErr is a tag refusal with the tag it is about, in the assistant's
// language through key.
type tagErr struct {
	err error
	key string
	arg []any
}

func (e tagErr) Error() string        { return i18n.New("en").T(e.key, e.arg...) }
func (e tagErr) Is(target error) bool { return target == e.err }

func tagError(err error, key string, arg ...any) error { return tagErr{err: err, key: key, arg: arg} }

// tagged is the outcome of resolving the tags of a draft.
type tagged struct {
	text     string // the text with every tag written as WhatsApp needs it
	mentions []MentionView
	all      bool
	members  int      // the group's size (0: not known)
	plain    []string // "@words" that stay plain text and notify nobody
}

// wordRune is a letter, digit or underscore: what continues a word after
// "@" or comes before an "@" inside a word (an e-mail address).
func wordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || unicode.Is(unicode.Mn, r)
}

// ShownText is text as the reader sees it: each tag ("@" and the member's
// id, MentionView.At) as "@" and the member's name, their number when no
// name is known (what the window and the card show). Character counts are
// taken from it, never from the id form WhatsApp needs.
func ShownText(text string, ms []MentionView) string {
	shown, _ := shownSpans(text, ms, false)
	return shown
}

// atIndexes returns where "@"+word stands in text as a whole word: not
// after a word character and not followed by one.
func atIndexes(text, word string) []int {
	var out []int
	needle := "@" + word
	for from := 0; ; {
		i := strings.Index(text[from:], needle)
		if i < 0 {
			return out
		}
		i += from
		from = i + 1
		if i > 0 {
			if r, _ := utf8.DecodeLastRuneInString(text[:i]); wordRune(r) {
				continue
			}
		}
		if r, _ := utf8.DecodeRuneInString(text[i+len(needle):]); i+len(needle) < len(text) && wordRune(r) {
			continue
		}
		out = append(out, i)
	}
}

// plainAts lists the "@words" of text that notify nobody (at most
// maxPlainAts, each once): every one except the tagged forms in skip.
func plainAts(text string, skip []string) []string {
	var out []string
	rs := []rune(text)
	for i := 0; i < len(rs); i++ {
		if rs[i] != '@' || (i > 0 && wordRune(rs[i-1])) {
			continue
		}
		j := i + 1
		for j < len(rs) && wordRune(rs[j]) {
			j++
		}
		if j == i+1 {
			continue
		}
		w := string(rs[i:j])
		if !slices.Contains(skip, w) && !slices.Contains(out, w) {
			out = append(out, w)
			if len(out) == maxPlainAts {
				break
			}
		}
		i = j - 1
	}
	return out
}

// cleanTag checks one tag as the assistant wrote it and returns it without
// a leading "@".
func cleanTag(t string) (string, error) {
	t = strings.TrimSpace(t)
	t = strings.TrimSpace(strings.TrimPrefix(t, "@"))
	if t == "" || len(t) > maxTagBytes || !utf8.ValidString(t) || strings.ContainsFunc(t, draft.HiddenRune) || strings.ContainsAny(t, "\n\r") {
		return "", tagError(ErrTagInvalid, "draft.err.tag_invalid")
	}
	return t, nil
}

// userOf is the part of a JID before "@" (without a device suffix).
func userOf(jid string) string {
	u, _, _ := rule.SplitJID(jid)
	return u
}

// matchTag finds the one member a tag names: an id (any of the member's
// ids), a phone number, or the exact shown name (case and accents ignored,
// like chat names). ok is false for none or several.
func matchTag(tag string, ms []Member) (Member, bool) {
	var found []Member
	add := func(m Member) {
		if !slices.ContainsFunc(found, func(f Member) bool { return f.JID == m.JID }) {
			found = append(found, m)
		}
	}
	_, server, isJID := rule.SplitJID(tag)
	isJID = isJID && (server == "s.whatsapp.net" || server == "lid") && rule.Valid(tag) == nil
	switch {
	case isJID:
		c := rule.Canonical(tag)
		for _, m := range ms {
			if m.JID == c || m.PN == c || m.LID == c {
				add(m)
			}
		}
	case rule.IsPhone(tag):
		c := rule.Canonical(tag)
		for _, m := range ms {
			if c != "" && (m.PN == c || m.JID == c) {
				add(m)
			}
		}
	default:
		f := policy.Fold(strings.TrimPrefix(tag, "~"))
		for _, m := range ms {
			if n := strings.TrimPrefix(m.Name, "~"); n != "" && policy.Fold(n) == f {
				add(m)
			}
		}
	}
	if len(found) != 1 {
		return Member{}, false
	}
	return found[0], true
}

// resolveTags checks the tags of a draft to rc and rewrites text for
// WhatsApp. Without tags it only lists the plain "@words".
func (m *Manager) resolveTags(ctx context.Context, rc Recipient, text string, tags []string, all bool) (tagged, error) {
	if len(tags) == 0 && !all {
		return tagged{text: text, plain: plainAts(text, nil)}, nil
	}
	if rc.ChatType != "group" {
		return tagged{}, tagError(ErrTagNotGroup, "draft.err.tag_not_group")
	}
	if len(tags) > MaxTags {
		return tagged{}, tagError(ErrTooManyTags, "draft.err.too_many_tags", MaxTags)
	}
	clean := make([]string, 0, len(tags))
	for _, t := range tags {
		c, err := cleanTag(t)
		if err != nil {
			return tagged{}, err
		}
		if !slices.Contains(clean, c) {
			clean = append(clean, c)
		}
	}
	given := slices.Clone(clean) // the order views list the tagged members in
	// longest first, so "@Ann Lee" is taken before "@Ann" could match its start
	slices.SortStableFunc(clean, func(a, b string) int { return len(b) - len(a) })
	// mark every tag's place before asking for the members: a tag missing
	// from the text is refused without a lookup
	type spot struct {
		tag  string
		at   []int
		sent string
	}
	work := text
	marks := make([]spot, len(clean))
	for i, t := range clean {
		idx := atIndexes(work, t)
		if len(idx) == 0 {
			return tagged{}, tagError(ErrTagNotInText, "draft.err.tag_not_in_text", t)
		}
		marks[i] = spot{tag: t, at: idx}
		// blank the found places so a shorter tag cannot match inside them
		b := []byte(work)
		for _, k := range idx {
			for j := k; j < k+1+len(t); j++ {
				b[j] = 0
			}
		}
		work = string(b)
	}
	if all && len(atIndexes(work, "all")) == 0 {
		return tagged{}, tagError(ErrTagAllNotInText, "draft.err.tag_all_not_in_text")
	}
	var ms []Member
	var merr error
	if m.o.Members == nil {
		merr = ErrKindNotAvailable
	} else {
		ms, merr = m.o.Members(ctx, rc.JID)
	}
	if merr != nil && len(clean) > 0 {
		return tagged{}, tagError(ErrTagMembersUnknown, "draft.err.tag_members_unknown")
	}
	out := tagged{all: all, members: len(ms)}
	found := map[string]Member{}
	for i, s := range marks {
		mb, ok := matchTag(s.tag, ms)
		if !ok {
			return tagged{}, tagError(ErrTagNoMember, "draft.err.tag_no_member", s.tag)
		}
		marks[i].sent = "@" + userOf(mb.JID)
		found[s.tag] = mb
	}
	for _, t := range given {
		mb := found[t]
		if slices.ContainsFunc(out.mentions, func(v MentionView) bool { return v.JID == mb.JID }) {
			continue
		}
		v := MentionView{JID: mb.JID, At: "@" + userOf(mb.JID), Number: mb.Number, NameSource: "none"}
		if mb.Name != "" {
			v.Name, v.NameSource = strings.TrimPrefix(mb.Name, "~"), "address book"
			if strings.HasPrefix(mb.Name, "~") {
				v.NameSource = "chosen by the contact"
			}
			v.NameVisible, _ = Visible(v.Name)
		}
		out.mentions = append(out.mentions, v)
	}
	// write the text: every marked place gets the member's form, from the
	// end so earlier positions stay valid
	type rep struct {
		at, n int
		with  string
	}
	var reps []rep
	for _, s := range marks {
		for _, k := range s.at {
			reps = append(reps, rep{k, 1 + len(s.tag), s.sent})
		}
	}
	slices.SortFunc(reps, func(a, b rep) int { return b.at - a.at })
	for _, r := range reps {
		text = text[:r.at] + r.with + text[r.at+r.n:]
	}
	out.text = text
	skip := []string{}
	for _, v := range out.mentions {
		skip = append(skip, v.At)
	}
	if all {
		skip = append(skip, "@all")
	}
	out.plain = plainAts(text, skip)
	return out, nil
}

// mentionJIDs is the hashed "mentions" field: the tagged ids, one per line.
func mentionJIDs(vs []MentionView) string {
	ids := make([]string, len(vs))
	for i, v := range vs {
		ids[i] = v.JID
	}
	return strings.Join(ids, "\n")
}

// splitMentions reads the hashed "mentions" field.
func splitMentions(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// stillMembers checks at the press that every tagged id is still in the
// group: ErrMemberLeft when one is not, ErrMembersUnknown when the list
// cannot be read.
func (m *Manager) stillMembers(ctx context.Context, group string, ids []string) error {
	if len(ids) == 0 || m.o.Members == nil {
		return nil
	}
	ms, err := m.o.Members(ctx, group)
	if err != nil {
		return ErrMembersUnknown
	}
	for _, id := range ids {
		if !slices.ContainsFunc(ms, func(mb Member) bool { return mb.JID == id || mb.PN == id || mb.LID == id }) {
			return ErrMemberLeft
		}
	}
	return nil
}
