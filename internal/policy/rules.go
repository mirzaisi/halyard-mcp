package policy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"halyard/internal/config"
	"halyard/internal/policy/rule"
)

// Read modes.
const (
	ModeAllowlist     = "allowlist"
	ModeAllExceptDeny = "all_except_deny"
)

// Limits on one list, so a signed change stays small enough to show and to
// pass over the pipe.
const (
	MaxEntries = 5000
)

// Rules is the readable-chat list. It lives in the daemon's encrypted store
// (see internal/approval, PolicyStore); config.json no longer holds it.
//
// Mode "allowlist": only chats matching Allow are readable. Mode
// "all_except_deny": every chat is readable except those matching Deny.
// Deny always wins. Entries are kept in canonical form (rule.Canonical),
// sorted and without duplicates, so two equal lists have equal encodings.
type Rules struct {
	Mode  string   `json:"mode"`
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
	// Paused is not part of the list: it is the separate pause state. While
	// it is set no chat is readable. It is never encoded or hashed.
	Paused bool `json:"-"`
}

// Empty is the list of a new store: allowlist with nothing allowed.
func Empty() Rules { return Rules{Mode: ModeAllowlist, Allow: []string{}, Deny: []string{}} }

// ErrBadRules means a list cannot be accepted.
var ErrBadRules = errors.New("invalid read list")

func canonList(name string, in []string) ([]string, error) {
	set := map[string]bool{}
	var errs []string
	for _, e := range in {
		if err := rule.Valid(e); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		set[rule.Canonical(e)] = true
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("%w: %s", ErrBadRules, strings.Join(errs, "; "))
	}
	out := make([]string, 0, len(set))
	for e := range set {
		out = append(out, e)
	}
	sort.Strings(out)
	return out, nil
}

// Normalize checks a list and returns it in canonical form. The mode must
// be given exactly; entries must be phone numbers or JIDs (names are
// refused). Anything else is an error, never a guess.
func Normalize(r Rules) (Rules, error) {
	switch r.Mode {
	case ModeAllowlist, ModeAllExceptDeny:
	default:
		return Rules{}, fmt.Errorf(`%w: mode %q is not valid (use "allowlist" or "all_except_deny")`, ErrBadRules, r.Mode)
	}
	if len(r.Allow)+len(r.Deny) > MaxEntries {
		return Rules{}, fmt.Errorf("%w: at most %d entries", ErrBadRules, MaxEntries)
	}
	allow, err := canonList("allow", r.Allow)
	if err != nil {
		return Rules{}, err
	}
	deny, err := canonList("deny", r.Deny)
	if err != nil {
		return Rules{}, err
	}
	return Rules{Mode: r.Mode, Allow: allow, Deny: deny}, nil
}

// Encode returns the canonical JSON of a normalized list (mode, allow,
// deny). This exact text is what a widening signature covers.
func Encode(r Rules) string {
	n, err := Normalize(r)
	if err != nil {
		return ""
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(struct {
		Mode  string   `json:"mode"`
		Allow []string `json:"allow"`
		Deny  []string `json:"deny"`
	}{n.Mode, n.Allow, n.Deny})
	return strings.TrimSuffix(b.String(), "\n")
}

// HashText returns the hex SHA-256 of a stored list text, as stored.
func HashText(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Hash returns the hex SHA-256 of the canonical encoding.
func Hash(r Rules) string { return HashText(Encode(r)) }

// Decode parses a stored or signed list strictly: unknown keys, trailing
// data, invalid entries and any text that is not the canonical encoding of
// its own content are errors.
func Decode(s string) (Rules, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.DisallowUnknownFields()
	var raw struct {
		Mode  *string   `json:"mode"`
		Allow *[]string `json:"allow"`
		Deny  *[]string `json:"deny"`
	}
	if err := dec.Decode(&raw); err != nil {
		return Rules{}, fmt.Errorf("%w: %v", ErrBadRules, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return Rules{}, fmt.Errorf("%w: unexpected data after the list", ErrBadRules)
	}
	if raw.Mode == nil || raw.Allow == nil || raw.Deny == nil {
		return Rules{}, fmt.Errorf("%w: mode, allow and deny are all required", ErrBadRules)
	}
	r, err := Normalize(Rules{Mode: *raw.Mode, Allow: *raw.Allow, Deny: *raw.Deny})
	if err != nil {
		return Rules{}, err
	}
	if Encode(r) != s {
		return Rules{}, fmt.Errorf("%w: not in canonical form", ErrBadRules)
	}
	return r, nil
}

// FromLegacy turns the read_policy of an older config.json into a list.
// It is only ever offered as a proposal; it is never applied by itself.
// nil means there is no old list.
func FromLegacy(lp *config.ReadPolicy) (*Rules, error) {
	if lp == nil {
		return nil, nil
	}
	mode := lp.Mode
	if mode == "" {
		mode = ModeAllowlist
	}
	r, err := Normalize(Rules{Mode: mode, Allow: lp.Allow, Deny: lp.Deny})
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func setOf(l []string) map[string]bool {
	m := make(map[string]bool, len(l))
	for _, e := range l {
		m[e] = true
	}
	return m
}

// minus returns the entries of a that are not in b.
func minus(a, b []string) []string {
	bs := setOf(b)
	out := []string{}
	for _, e := range a {
		if !bs[e] {
			out = append(out, e)
		}
	}
	return out
}

// harmlessInAllExceptDeny reports an allow entry that can only match chats
// "all_except_deny" already shows: a phone-number person or a group. A LID,
// status, broadcast list or channel entry could open a chat that mode hides.
func harmlessInAllExceptDeny(e string) bool {
	_, server, ok := rule.SplitJID(e)
	return ok && (server == "s.whatsapp.net" || server == "g.us")
}

// Narrows reports whether next can show only chats and messages that cur
// already shows, for every possible chat. Only such a change may be made
// without the person's credential. The test is deliberately conservative:
// anything it cannot prove is treated as widening. Both lists must be
// normalized.
func Narrows(cur, next Rules) bool {
	if len(minus(cur.Deny, next.Deny)) > 0 { // a deny entry was removed
		return false
	}
	added := minus(next.Allow, cur.Allow)
	harmless := func() bool {
		for _, e := range added {
			if !harmlessInAllExceptDeny(e) {
				return false
			}
		}
		return true
	}
	switch {
	case cur.Mode == ModeAllowlist && next.Mode == ModeAllowlist:
		return len(added) == 0
	case cur.Mode == ModeAllExceptDeny && (next.Mode == ModeAllExceptDeny || next.Mode == ModeAllowlist):
		return harmless()
	}
	return false // allowlist -> all_except_deny, or an unknown mode
}

// Diff describes a change for the person: what is added and removed.
type Diff struct {
	ModeBefore   string   `json:"mode_before"`
	ModeAfter    string   `json:"mode_after"`
	AllowAdded   []string `json:"allow_added"`
	AllowRemoved []string `json:"allow_removed"`
	DenyAdded    []string `json:"deny_added"`
	DenyRemoved  []string `json:"deny_removed"`
}

// Compare returns the difference between two normalized lists.
func Compare(cur, next Rules) Diff {
	return Diff{ModeBefore: cur.Mode, ModeAfter: next.Mode,
		AllowAdded: minus(next.Allow, cur.Allow), AllowRemoved: minus(cur.Allow, next.Allow),
		DenyAdded: minus(next.Deny, cur.Deny), DenyRemoved: minus(cur.Deny, next.Deny)}
}
