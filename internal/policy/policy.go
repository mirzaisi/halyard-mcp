// Package policy decides whether a chat or a sender may be read, and matches
// flag rules. It is applied in the daemon, once, for every caller. The
// readable-chat list (Rules) comes from the daemon's encrypted store, never
// from config.json; flags still come from config.json and never grant access.
//
// Rules:
//   - default deny; deny always wins;
//   - entries are phone numbers or JIDs, never names;
//   - a chat is matched with every known JID of it (phone and LID forms), so
//     a phone rule covers the LID chat of the same person once the link is
//     known;
//   - in "all_except_deny" mode a direct chat known only by its LID is not
//     readable unless it is explicitly allowed: it could belong to a denied
//     person whose phone number we cannot see yet;
//   - status posts (status@broadcast) are denied unless that JID is allowed
//     explicitly;
//   - deny rules also hide a denied person's messages inside readable groups
//     and status (see DeniedSender).
package policy

import (
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"

	"halyard/internal/config"
	"halyard/internal/policy/rule"
)

// StatusJID is the chat that holds everyone's status posts.
const StatusJID = "status@broadcast"

// Chat is what policy matching needs to know about a chat.
type Chat struct {
	JIDs    []string // every known JID of this chat (phone-number form and LID form)
	IsGroup bool
}

// Fold lowercases and strips accents for search and keyword matching, so
// "Gün", "gun" and "GÜN" compare equal. Dotted and dotless i fold to "i".
func Fold(s string) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case 'İ', 'I', 'ı':
			return 'i'
		}
		return r
	}, s)
	t := transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	out, _, err := transform.String(t, s)
	if err != nil {
		out = s
	}
	return strings.ToLower(strings.TrimSpace(out))
}

func matchAny(list []string, jids []string) bool {
	for _, e := range list {
		if rule.Match(e, jids) {
			return true
		}
	}
	return false
}

func isStatus(jids []string) bool {
	for _, j := range jids {
		if strings.EqualFold(j, StatusJID) {
			return true
		}
	}
	return false
}

// onlyLID reports a direct chat whose phone number is not known.
func onlyLID(c Chat) bool {
	if c.IsGroup || len(c.JIDs) == 0 {
		return false
	}
	for _, j := range c.JIDs {
		if !strings.HasSuffix(strings.ToLower(j), "@lid") {
			return false
		}
	}
	return true
}

// CanRead applies the read list. A nil list, a paused list or a chat
// without a JID is never readable.
func CanRead(r *Rules, c Chat) bool {
	if r == nil || r.Paused || len(c.JIDs) == 0 {
		return false
	}
	if matchAny(r.Deny, c.JIDs) {
		return false
	}
	explicit := matchAny(r.Allow, c.JIDs)
	if isStatus(c.JIDs) {
		return explicit
	}
	if r.Mode == ModeAllExceptDeny {
		if onlyLID(c) {
			return explicit
		}
		return true
	}
	return explicit
}

// Denied reports an explicit deny-list match.
func Denied(r *Rules, c Chat) bool {
	return r != nil && matchAny(r.Deny, c.JIDs)
}

// DeniedSender reports whether a sender (all known JIDs of that person) is on
// the deny list. Their messages are hidden even inside readable groups.
func DeniedSender(r *Rules, senderJIDs []string) bool {
	return r != nil && len(senderJIDs) > 0 && matchAny(r.Deny, senderJIDs)
}

// Flag kinds returned by FlagReason.
const (
	FlagChat    = "chat"
	FlagPerson  = "person"
	FlagKeyword = "keyword"
)

// FlagReason returns why a message is flagged (kind and the matching rule),
// or "" when it is not.
func FlagReason(cfg *config.Config, c Chat, senderJIDs []string, text string) (kind, detail string) {
	if cfg == nil {
		return "", ""
	}
	if matchAny(cfg.Flags.Chats, c.JIDs) {
		return FlagChat, ""
	}
	for _, p := range cfg.Flags.People {
		if rule.Match(p, senderJIDs) {
			return FlagPerson, p
		}
	}
	if text != "" {
		ft := Fold(text)
		for _, k := range cfg.Flags.Keywords {
			fk := Fold(k)
			if fk != "" && strings.Contains(ft, fk) {
				return FlagKeyword, k
			}
		}
	}
	return "", ""
}

// NotShown is the refusal of a chat named that is not among the chats
// Halyard may show: one answer whether it does not exist or is not allowed.
// Name is the name as the AI gave it (cleaned and cut short), Msg the
// sentence for the AI. A draft to such a name tells the AI how the person
// allows it (halyard-mcp) and makes nothing.
type NotShown struct {
	Name, Msg string
}

func (e *NotShown) Error() string { return e.Msg }
