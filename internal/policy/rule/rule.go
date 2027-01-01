// Package rule parses and matches one policy entry: a phone number or a JID.
// Names are refused, because anyone can choose their own name or rename a
// group they are in.
package rule

import (
	"fmt"
	"strings"
)

// Known JID servers.
var servers = map[string]bool{
	"s.whatsapp.net": true, // phone-number user
	"lid":            true, // hidden user id
	"g.us":           true, // group
	"broadcast":      true, // status@broadcast and broadcast lists
	"newsletter":     true, // channels
}

// Digits returns only the ASCII digits of s.
func Digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// IsPhone reports whether s is written like a phone number: digits with
// optional +, spaces, dashes and parentheses, at least 7 digits.
func IsPhone(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r == '+' || r == ' ' || r == '-' || r == '(' || r == ')') {
			return false
		}
	}
	n := len(Digits(s))
	return n >= 7 && n <= 15
}

// hosted maps WhatsApp's "hosted" servers to the server of the same person's
// ordinary JID. whatsmeow does this only for direct chats, not for a group
// participant, so a deny rule would otherwise miss such a sender.
var hosted = map[string]string{"hosted": "s.whatsapp.net", "hosted.lid": "lid"}

// SplitJID returns the user part (without a device suffix) and the server
// (lowercase; a hosted server is given as its ordinary server).
func SplitJID(j string) (user, server string, ok bool) {
	i := strings.LastIndexByte(j, '@')
	if i <= 0 || i == len(j)-1 {
		return "", "", false
	}
	user, server = j[:i], strings.ToLower(j[i+1:])
	if k := strings.IndexByte(user, ':'); k >= 0 { // device suffix
		user = user[:k]
	}
	if s, ok := hosted[server]; ok {
		server = s
	}
	return user, server, true
}

// Normalize returns j with a hosted server replaced by its ordinary server;
// anything else is returned unchanged. The archive stores JIDs in this form.
func Normalize(j string) string {
	i := strings.LastIndexByte(j, '@')
	if i <= 0 {
		return j
	}
	if s, ok := hosted[strings.ToLower(j[i+1:])]; ok {
		return j[:i+1] + s
	}
	return j
}

// HostedForms returns the hosted spellings of an ordinary person JID
// ("u@s.whatsapp.net" -> "u@hosted"), for exact comparisons against rows
// stored before intake normalised them.
func HostedForms(j string) []string {
	var out []string
	if i := strings.LastIndexByte(j, '@'); i > 0 {
		for h, s := range hosted {
			if strings.EqualFold(j[i+1:], s) {
				out = append(out, j[:i+1]+h)
			}
		}
	}
	return out
}

// Canonical returns the stored form of a valid entry: "user@server" with a
// lowercase server and no device suffix (a phone entry becomes its
// phone-number JID). It returns "" for an invalid entry. Every comparison
// against stored JIDs must use this form, never the entry as written.
func Canonical(e string) string {
	e = strings.TrimSpace(e)
	if Valid(e) != nil {
		return ""
	}
	if strings.Contains(e, "@") {
		user, server, _ := SplitJID(e)
		return strings.ToLower(user) + "@" + server
	}
	return Digits(e) + "@s.whatsapp.net"
}

// allDigits reports whether s is one or more ASCII digits.
func allDigits(s string) bool {
	return s != "" && Digits(s) == s
}

// userShape reports whether user (device suffix already removed) has the
// exact shape stored JIDs use on that server. A JID entry is compared to
// stored JIDs as written, so any other spelling ("+15550100", "1-555-0100")
// would match nothing and a deny rule would silently fail open. Such
// entries are refused at config time instead.
func userShape(user, server string) bool {
	switch server {
	case "s.whatsapp.net", "lid", "newsletter":
		return allDigits(user)
	case "g.us": // "120363...", or the older "<creator digits>-<timestamp>"
		a, b, two := strings.Cut(user, "-")
		return allDigits(a) && (!two || allDigits(b))
	case "broadcast": // "status" or a broadcast list id
		return strings.EqualFold(user, "status") || allDigits(user)
	}
	return false
}

// Valid checks one entry.
func Valid(e string) error {
	e = strings.TrimSpace(e)
	if e == "" {
		return fmt.Errorf("empty entry")
	}
	if strings.Contains(e, "@") {
		user, server, ok := SplitJID(e)
		if !ok || !servers[server] || !userShape(user, server) {
			return fmt.Errorf("%q is not a valid JID (the part before @ is the bare id, for example 15550100@s.whatsapp.net, not +15550100)", e)
		}
		if server != "broadcast" && strings.HasPrefix(user, "0") {
			return errLeadingZero(e)
		}
		return nil
	}
	if IsPhone(e) {
		if strings.HasPrefix(Digits(e), "0") {
			return errLeadingZero(e)
		}
		return nil
	}
	return fmt.Errorf("%q is not a phone number or JID (names are not accepted; `halyard-mcp chats` lists ids)", e)
}

// errLeadingZero refuses a national or trunk-prefixed number. Stored ids
// always start with the country code, so such an entry would match nothing
// and a deny rule would silently fail open.
func errLeadingZero(e string) error {
	return fmt.Errorf("%q starts with 0: write it in international form with the country code and without the leading 0, for example +1 555 0100 or 15550100@s.whatsapp.net", e)
}

// Match reports whether entry matches any of the JIDs. A phone entry matches
// the phone-number JID of the same digits (callers pass the linked phone JID
// of a LID chat too).
func Match(entry string, jids []string) bool {
	e := strings.TrimSpace(entry)
	if e == "" {
		return false
	}
	if strings.Contains(e, "@") {
		eu, es, ok := SplitJID(e)
		if !ok || eu == "" || !servers[es] || Valid(e) != nil {
			return false
		}
		for _, j := range jids {
			if u, s, ok := SplitJID(j); ok && s == es && strings.EqualFold(u, eu) {
				return true
			}
		}
		return false
	}
	if !IsPhone(e) {
		return false // names never match
	}
	d := Digits(e)
	for _, j := range jids {
		if u, s, ok := SplitJID(j); ok && s == "s.whatsapp.net" && u == d {
			return true
		}
	}
	return false
}
