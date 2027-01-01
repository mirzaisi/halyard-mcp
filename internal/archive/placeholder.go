package archive

import "strings"

// Placeholder lines. A linked device gets no content for a
// view-once message, and some messages cannot be decrypted. Each such
// message is kept as one message row of its own kind under the message id
// plus PlaceholderSuffix, so the person and the AI see that a message
// exists (and open it on the phone). The suffix leaves the real id free: a
// real copy that arrives later (the phone sends it again) is stored as
// usual, and the reader then shows it instead of the placeholder.
const (
	KindViewOnceUnavailable = "viewonce_unavailable"
	KindUndecryptable       = "undecryptable"
	PlaceholderSuffix       = "~unavailable"
)

// PlaceholderKinds is the SQL list of the placeholder kinds.
const PlaceholderKinds = `'` + KindViewOnceUnavailable + `','` + KindUndecryptable + `'`

// PlaceholderID is the message id of the placeholder for id.
func PlaceholderID(id string) string { return id + PlaceholderSuffix }

// IsPlaceholderKind reports whether a message kind is a placeholder.
func IsPlaceholderKind(k string) bool { return k == KindViewOnceUnavailable || k == KindUndecryptable }

// RealID returns the id of the message a placeholder id stands for.
func RealID(id string) string { return strings.TrimSuffix(id, PlaceholderSuffix) }

// SupersededPlaceholder is an SQL condition, true for a placeholder row m
// whose real message is archived too (under the same chat or its other
// phone-number or LID form).
const SupersededPlaceholder = `(m.kind IN (` + PlaceholderKinds + `) AND EXISTS (SELECT 1 FROM messages s
	WHERE s.msg_id = SUBSTR(m.msg_id, 1, LENGTH(m.msg_id) - ` + placeholderSuffixLen + `) AND s.kind NOT IN (` + PlaceholderKinds + `)
	AND (s.chat_jid = m.chat_jid OR s.chat_jid IN (SELECT pn FROM jid_links WHERE lid = m.chat_jid) OR s.chat_jid IN (SELECT lid FROM jid_links WHERE pn = m.chat_jid))))`

const placeholderSuffixLen = "12" // len(PlaceholderSuffix)
