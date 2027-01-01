package reader

// Finding one chat for read_these_whatsapp_chats (approval in the chat; docs/DESIGN.md,
// docs/THREAT_MODEL.md "Approval in the chat"). Unlike ResolveRecipient this
// looks at every chat, readable or not, and is strict on purpose:
//
//   - a person is found only by the person's own address book name, or by the
//     full phone number; never by a name the contact chose for itself;
//   - a group only by its subject;
//   - names are compared byte for byte after NFC, nothing else is folded;
//   - a name with hidden characters, letters of more than one script, or a
//     look-alike twin among the other chats (equal once case, accents and
//     look-alike letters are folded) is never taken;
//   - what is granted is the line the daemon makes ("Ahmet, person,
//     +15550101" or "Family, group, 12 members"), so the person's question
//     shows the kind of chat and its number or size. A plain name is only
//     answered with that line.
//
// Anything else is "unclear", one answer for every reason (not found,
// several, chosen by the contact, denied, look-alike), so the answer tells
// nothing about chats the AI cannot read.

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"halyard/internal/draft"
	"halyard/internal/policy"
	"halyard/internal/policy/rule"
	"halyard/internal/tools"
)

// States of an AllowMatch.
const (
	AllowLine     = "line"     // the entry is the chat's line: it can be granted
	AllowName     = "name"     // a plain name of exactly one chat: Line is what to allow
	AllowReadable = "readable" // already readable
	AllowUnclear  = "unclear"  // anything else
)

// AllowMatch is what one read_these_whatsapp_chats entry names.
type AllowMatch struct {
	State string
	JID   string // the chat's id (phone-number form when known); "" when unclear
	Line  string // the chat's line; "" when unclear
}

// AllowLookup finds the one chat entry names. members gives a group's
// member count (0: not known; nil: never known).
func (r *Reader) AllowLookup(ctx context.Context, entry string, members func(ctx context.Context, jid string) int) (AllowMatch, error) {
	cfg, err := r.Cfg()
	if err != nil || cfg == nil {
		return AllowMatch{}, fmt.Errorf("%s", r.lang().T("draft.config_error", err))
	}
	rules, _ := r.rules(ctx)
	w, err := loadWorld(ctx, r.DB.Read, cfg, rules, r.now())
	if err != nil {
		return AllowMatch{}, err
	}
	unclear := AllowMatch{State: AllowUnclear}
	e := norm.NFC.String(entry)
	if e == "" || e != strings.TrimSpace(e) || badName(e) {
		return unclear, nil
	}
	count := func(c *Chat) int {
		if members == nil {
			return 0
		}
		return members(ctx, c.ID)
	}
	found := func(c *Chat, state string) (AllowMatch, error) {
		// the person's own "never" stays: a denied chat is picked in the window
		if w.isDenied(c.ID) || policy.Denied(w.rules, policy.Chat{JIDs: c.JIDs, IsGroup: c.IsGroup}) {
			return unclear, nil
		}
		line := w.allowLine(c, count(c))
		if line == "" {
			return unclear, nil
		}
		if c.Allowed {
			return AllowMatch{State: AllowReadable, JID: c.ID, Line: line}, nil
		}
		return AllowMatch{State: state, JID: c.ID, Line: line}, nil
	}
	// a full phone number alone: that person's chat, also one with no
	// messages yet (the number is what the person reads in the question)
	if strings.HasPrefix(e, "+") && rule.IsPhone(e) {
		jid := rule.Canonical(e)
		if jid == "" {
			return unclear, nil
		}
		c := w.byJID[jid]
		if c == nil {
			c = &Chat{ID: jid, JIDs: append([]string{jid}, w.pnToLID[jid]...)}
			c.Allowed = policy.CanRead(w.rules, policy.Chat{JIDs: c.JIDs})
		}
		if c.IsGroup {
			return unclear, nil
		}
		return found(c, AllowLine)
	}
	// a line as allowLine makes it: the name, then the kind and its detail
	if c := w.chatByLine(e, count); c != nil {
		return found(c, AllowLine)
	}
	// a plain name: exactly one chat by its own name, with no twin
	var hits []*Chat
	for _, c := range w.chats {
		if n := w.ownName(c); n != "" && norm.NFC.String(n) == e {
			hits = append(hits, c)
		}
	}
	if len(hits) != 1 || w.hasTwin(e, hits[0]) {
		return unclear, nil
	}
	return found(hits[0], AllowName)
}

// ownName is the name a chat may be found by: a group's subject, or a
// person's address book name. "" when it has none (a name the contact
// chose does not count).
func (w *world) ownName(c *Chat) string {
	if c.IsGroup {
		if c.Name == "" || c.Name == c.ID || strings.HasPrefix(c.Name, "~") {
			return ""
		}
		return c.Name
	}
	for _, j := range c.JIDs {
		if n := w.names[j]; n != "" && !strings.HasPrefix(n, "~") {
			return n
		}
	}
	return ""
}

// allowLine is the line a chat is allowed by: "Name, person, +15550101" (a
// person with an address book name and a known number), "+15550101" (a
// person known by number only), "Family, group, 12 members" or "Family,
// group" (members not known). "" when the chat cannot be named this way.
func (w *world) allowLine(c *Chat, members int) string {
	name := w.ownName(c)
	if name != "" && badName(name) {
		return ""
	}
	if c.IsGroup {
		if name == "" {
			return ""
		}
		if members > 0 {
			return name + ", group, " + strconv.Itoa(members) + " members"
		}
		return name + ", group"
	}
	num := numberOf(w, c.ID)
	if num == "" {
		return ""
	}
	if name == "" {
		return num
	}
	return name + ", person, " + num
}

// chatByLine finds the chat whose line is exactly e.
func (w *world) chatByLine(e string, count func(*Chat) int) *Chat {
	if !strings.Contains(e, ", person, ") && !strings.Contains(e, ", group") {
		return nil
	}
	var hit *Chat
	for _, c := range w.chats {
		if w.ownName(c) == "" {
			continue
		}
		n := 0
		if c.IsGroup && strings.HasSuffix(e, " members") {
			n = count(c)
		}
		if l := w.allowLine(c, n); l != "" && norm.NFC.String(l) == e {
			if hit != nil {
				return nil // two chats with one line: not clear
			}
			hit = c
		}
	}
	if hit != nil && w.hasTwin(norm.NFC.String(w.ownName(hit)), hit) {
		return nil
	}
	return hit
}

// hasTwin reports whether another chat has a name that looks like name:
// equal once case, accents and look-alike letters are folded (also names
// the contact chose, and every chat, readable or not).
func (w *world) hasTwin(name string, self *Chat) bool {
	k := skeleton(name)
	for _, c := range w.chats {
		if c == self {
			continue
		}
		names := []string{c.Name}
		for _, j := range c.JIDs {
			names = append(names, w.names[j])
		}
		for _, n := range names {
			if n = strings.TrimPrefix(n, "~"); n != "" && skeleton(n) == k {
				return true
			}
		}
	}
	return false
}

// badName reports a name that is not taken: hidden or direction-changing
// characters, many joiners, or letters of more than one script.
func badName(s string) bool {
	rs := []rune(s)
	for i := range rs {
		if draft.Boxed(rs, i) {
			return true
		}
	}
	return draft.ManyJoiners(s) || mixedScripts(s) || tools.MarkerLike(s)
}

// scripts whose letters are told apart here; Han, Hiragana, Katakana and
// Hangul count as one (they are written together).
var scripts = []struct {
	name string
	t    *unicode.RangeTable
}{
	{"latin", unicode.Latin}, {"cyrillic", unicode.Cyrillic}, {"greek", unicode.Greek}, {"armenian", unicode.Armenian},
	{"arabic", unicode.Arabic}, {"hebrew", unicode.Hebrew}, {"cherokee", unicode.Cherokee}, {"georgian", unicode.Georgian},
	{"cjk", unicode.Han}, {"cjk", unicode.Hiragana}, {"cjk", unicode.Katakana}, {"cjk", unicode.Hangul},
	{"thai", unicode.Thai}, {"devanagari", unicode.Devanagari},
}

// mixedScripts reports letters of more than one script in s (letters of a
// script not listed count as their own).
func mixedScripts(s string) bool {
	seen := ""
	for _, r := range s {
		if !unicode.IsLetter(r) {
			continue
		}
		sc := "other"
		for _, x := range scripts {
			if unicode.Is(x.t, r) {
				sc = x.name
				break
			}
		}
		if seen == "" {
			seen = sc
		} else if seen != sc {
			return true
		}
	}
	return false
}

// confusable maps letters that look like Latin ones to those (a short list
// of the common Cyrillic, Greek and Armenian look-alikes, after Unicode's
// confusables.txt).
var confusable = map[rune]rune{
	'а': 'a', 'в': 'b', 'е': 'e', 'ё': 'e', 'к': 'k', 'м': 'm', 'н': 'h', 'о': 'o', 'р': 'p', 'с': 'c', 'т': 't', 'у': 'y', 'х': 'x',
	'і': 'i', 'ї': 'i', 'ј': 'j', 'ѕ': 's', 'ԁ': 'd', 'һ': 'h', 'ԛ': 'q', 'ԝ': 'w', 'ү': 'y', 'ɡ': 'g',
	'А': 'a', 'В': 'b', 'Е': 'e', 'К': 'k', 'М': 'm', 'Н': 'h', 'О': 'o', 'Р': 'p', 'С': 'c', 'Т': 't', 'У': 'y', 'Х': 'x', 'І': 'i', 'Ј': 'j', 'Ѕ': 's',
	'α': 'a', 'β': 'b', 'ε': 'e', 'ι': 'i', 'κ': 'k', 'ν': 'v', 'ο': 'o', 'ρ': 'p', 'τ': 't', 'υ': 'u', 'χ': 'x', 'γ': 'y',
	'Α': 'a', 'Β': 'b', 'Ε': 'e', 'Ζ': 'z', 'Η': 'h', 'Ι': 'i', 'Κ': 'k', 'Μ': 'm', 'Ν': 'n', 'Ο': 'o', 'Ρ': 'p', 'Τ': 't', 'Υ': 'y', 'Χ': 'x',
	'օ': 'o', 'ս': 'u', 'ց': 'g', 'հ': 'h', 'ո': 'n',
	'0': 'o', '1': 'l', 'ı': 'i', 'l': 'l', '|': 'l',
}

// skeleton folds case, accents and look-alike letters, and drops spaces,
// so two names that a person could take for each other compare equal.
func skeleton(s string) string {
	s = strings.Map(func(r rune) rune {
		if c, ok := confusable[r]; ok {
			return c
		}
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, norm.NFKC.String(s))
	s = policy.Fold(s)
	return strings.Map(func(r rune) rune {
		if r == 'i' || r == 'l' {
			return 'l' // I, l and 1 look alike
		}
		return r
	}, s)
}
