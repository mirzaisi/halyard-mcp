// Package approval is the only code that can turn a person's press on Send
// (or on a confirmation in the window) into permission to act. It holds the
// canonical encoding of every action, the pending actions (drafts), the
// one-time values views use to press, and the audit trail.
//
// The rule it enforces (docs/DESIGN.md, "Approval"): nothing that sends a
// message, widens the chat list, resumes reading, switches private reading
// or code hiding off, switches sending without asking on, or disconnects the
// device happens without a press that names the exact action: its id, the
// SHA-256 of its canonical encoding and a one-time value the daemon gave the
// view that showed it. A press works once. The one exception the person can
// choose: with sending without asking switched on (noask.go), the daemon
// itself makes the press on a waiting text draft for
// send_whatsapp_message_without_asking, with nobody asked.
// Each action kind has its own label inside the hashed bytes, so a hash of
// one kind never matches another.
//
// The only value that lets internal/waclient send or log out is *Approved,
// and only this package can make a valid one.
package approval

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// Kind is the domain-separation label of an action type. It is part of the
// hashed encoding.
type Kind string

const (
	KindSend       Kind = "halyard.send.v1"
	KindWiden      Kind = "halyard.policy-widen.v1"
	KindResume     Kind = "halyard.reading-resume.v1"
	KindDisconnect Kind = "halyard.disconnect.v1"
	// KindReadingVisible switches private reading off: from then on, messages
	// shown to the assistant in full are marked read, which other people see.
	KindReadingVisible Kind = "halyard.reading-visible.v1"
	// KindCodesShown switches hiding off: from then on, one-time codes and
	// card numbers appear in the assistant's answers as they were written.
	KindCodesShown Kind = "halyard.codes-shown.v1"
	// KindNoAsk switches sending without asking on (noask.go): from then on,
	// Claude Code sends waiting text drafts to readable chats with no question.
	KindNoAsk Kind = "halyard.send-without-asking.v1"
	// KindSendLater is a message the person scheduled with "Send later"
	// (schedule.go): the exact fields of a send and the moment it goes out.
	// Its press stores it; nothing is sent at the press. The daemon's clock
	// sends it once at send_at, and its hashed expiry is send_at plus
	// ScheduleMaxLate, after which it is never sent by itself.
	KindSendLater Kind = "halyard.send-later.v1"
)

// fieldNames fixes, per kind, which fields exist and in which order they are
// encoded. An action with other fields cannot be built.
var fieldNames = map[Kind][]string{
	// mark_read_upto and mark_read_count: after a confirmed send, the chat's
	// unread messages up to this message id (the newest one when the draft
	// was made) are marked read; the count is what the window shows. Both
	// are empty / "0" when nothing was unread.
	//
	// mentions and mention_all: the group members the message notifies (their
	// ids, one per line, in the form the text names them with "@") and
	// whether it notifies everyone ("1"). A draft without either is encoded
	// with the first nine fields only (sendLegacyFields), exactly as before
	// tags existed, so it keeps its hash and its meaning.
	KindSend: {"sender", "recipient", "text", "file_name", "file_mime", "file_size", "file_sha256", "mark_read_upto", "mark_read_count", "mentions", "mention_all"},
	// send_at: the moment in Unix seconds (UTC); the computer's time zone
	// only changes how a view shows it. A send-later action always has all
	// eleven send fields (empty mentions and mention_all "0" without tags).
	//
	// way: how it goes out (native.go). Only WhatsApp's own scheduling has
	// the field ("whatsapp"); an action of Halyard's clock is encoded with
	// the first twelve fields (sendLaterClockFields), exactly as before the
	// field existed, so it keeps its hash and its meaning, and an older
	// Halyard cannot encode one of WhatsApp's way, so its clock never sends it.
	KindSendLater:      {"sender", "recipient", "text", "file_name", "file_mime", "file_size", "file_sha256", "mark_read_upto", "mark_read_count", "mentions", "mention_all", "send_at", "way"},
	KindReadingVisible: {"account"},
	KindCodesShown:     {"account"},
	KindNoAsk:          {"account"},
	KindWiden:          {"account", "policy_before_sha256", "policy_after"},
	KindResume:         {"account", "paused_at"},
	KindDisconnect:     {"account"},
}

// sendLegacyFields is the number of send fields a draft without tags has.
const sendLegacyFields = 9

// sendLaterClockFields is the number of fields a send-later action of
// Halyard's clock has (no way field).
const sendLaterClockFields = 12

// names returns the field names of a, by its kind and, for a send, by how
// many fields it has.
func (a *Action) names() ([]string, bool) {
	names, ok := fieldNames[a.Kind]
	if ok && a.Kind == KindSend && len(a.Fields) == sendLegacyFields {
		names = names[:sendLegacyFields]
	}
	if ok && a.Kind == KindSendLater && len(a.Fields) == sendLaterClockFields {
		names = names[:sendLaterClockFields]
	}
	return names, ok
}

// magic starts every encoding, so the hash of an action can never equal the
// hash of any other structure this program hashes. v2: approval by a press,
// no credential (v1 was signed with Windows Hello or a security key).
const magic = "HALYARD-ACTION\x00v2\x00"

// How long an action can be approved, not extendable. A draft waits a day for
// the person; an owner action is pressed in the window right after it is
// asked for.
const (
	DraftLifetime = 24 * time.Hour
	OwnerLifetime = 3 * time.Minute
)

// lifetime returns how long an action of kind k can be approved.
func lifetime(k Kind) time.Duration {
	switch k {
	case KindSend:
		return DraftLifetime
	case KindSendLater:
		// between "Send later" and the press on its confirmation; the stored
		// schedule is bound by its hashed expiry instead (schedule.go)
		return SchedulePressLifetime
	}
	return OwnerLifetime
}

// Action is one exact thing a person may approve.
type Action struct {
	Kind    Kind
	ID      string // random action id (the draft id for a send)
	Nonce   [32]byte
	Expires time.Time
	Fields  []string // values in the order of fieldNames[Kind]
	// born is when the manager made the action, read from the real clock
	// with Go's monotonic reading (not hashed, never shown). The action also
	// expires its lifetime after it, so setting the computer's clock back cannot
	// keep it approvable longer (BUGS_FOUND 11). Zero: wall clock only.
	born time.Time
}

// ErrBadAction means the action cannot be encoded (unknown kind, wrong field
// count, invalid text).
var ErrBadAction = errors.New("invalid action")

// NewAction makes an action with a fresh id and nonce that expires its
// lifetime after now. values must follow fieldNames[kind].
func NewAction(kind Kind, now time.Time, values ...string) (*Action, error) {
	a := &Action{Kind: kind, Expires: now.Add(lifetime(kind)).Truncate(time.Second), Fields: values}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	if _, err := rand.Read(a.Nonce[:]); err != nil {
		return nil, err
	}
	a.ID = hex.EncodeToString(id[:])
	if _, err := a.Encode(); err != nil {
		return nil, err
	}
	return a, nil
}

// Field returns the value of a named field ("" when the kind has no such field).
func (a *Action) Field(name string) string {
	names, _ := a.names()
	for i, n := range names {
		if n == name && i < len(a.Fields) {
			return a.Fields[i]
		}
	}
	return ""
}

func appendLP(b []byte, s string) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
	return append(b, s...)
}

// Encode returns the canonical bytes: magic, then length-prefixed kind, id,
// the 32-byte nonce, the expiry in Unix seconds, the field count, and each
// field as length-prefixed name and value. Every variable part carries its
// length, so two different actions never share an encoding.
func (a *Action) Encode() ([]byte, error) {
	names, ok := a.names()
	if !ok {
		return nil, fmt.Errorf("%w: unknown kind %q", ErrBadAction, a.Kind)
	}
	if len(a.Fields) != len(names) {
		return nil, fmt.Errorf("%w: %s needs %d fields, got %d", ErrBadAction, a.Kind, len(names), len(a.Fields))
	}
	if a.ID == "" || a.Expires.IsZero() {
		return nil, fmt.Errorf("%w: missing id or expiry", ErrBadAction)
	}
	b := append([]byte{}, magic...)
	b = appendLP(b, string(a.Kind))
	b = appendLP(b, a.ID)
	b = append(b, a.Nonce[:]...)
	b = binary.BigEndian.AppendUint64(b, uint64(a.Expires.Unix()))
	b = binary.BigEndian.AppendUint32(b, uint32(len(names)))
	for i, n := range names {
		b = appendLP(b, n)
		b = appendLP(b, a.Fields[i])
	}
	return b, nil
}

// Hash returns H = SHA-256(Encode()).
func (a *Action) Hash() ([32]byte, error) {
	b, err := a.Encode()
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(b), nil
}

// HashHex returns H in hex, the form views send back with a press.
func (a *Action) HashHex() (string, error) {
	h, err := a.Hash()
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h[:]), nil
}
