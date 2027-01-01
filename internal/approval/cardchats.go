package approval

// Choosing readable chats on a card (docs/DESIGN.md "Choosing chats on a
// card"). An AI client that shows Halyard's cards lets the person tick the
// chats the AI may read, without Halyard's window. The model never sees the
// list: halyard-mcp passes it only in result _meta to the card, and the
// card's tools are app-only.
//
//   - card.chats gives the card the chats (the recent ones first, or those
//     a search finds) and a one-time value bound to exactly that list: its
//     hash covers the account, the list in force and every row as the card
//     shows it. The value lives CardChatsTTL, is used once, and works only
//     for the AI client it was given to while the card is on for it.
//   - card.allow is the press: the value, the list's hash and the chosen
//     chats with the texts the card showed for them. The value is gone after
//     this call whatever its outcome. The daemon checks that the list in
//     force, the account and the chosen chats' rows are what they were, then
//     widens the list through the pending-action path: a KindWiden action,
//     pressed at place "card" with a value made for this press only and
//     never handed to a view, so the hash, once-only and before-list checks
//     of every widening hold, and the audit table records the press
//     (approval.accepted, place card), the widening and one card.chats row
//     that holds the count, never a name.
//   - Only chats that are not readable and that adding to the allow list
//     makes readable can be chosen. Taking a chat away, the mode, the deny
//     list and the pause stay in the window.

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"halyard/internal/policy"
)

// Limits of the chooser card.
const (
	CardChatsTTL     = 10 * time.Minute // a list's value lives this long
	MaxCardLists     = 8                // values kept at once (cards on screen); the oldest goes first
	MaxCardChatRows  = 100              // rows in one list; a search finds the rest
	MaxCardChatsPick = 20               // chats allowed with one press
	maxCardQuery     = 100              // characters of a search
	// AuditCardChats is the audit row of a press on the card: the number of
	// chats, the action, the place and the AI client, never a name.
	AuditCardChats = "card.chats_allowed"
	cardChatsLabel = "halyard.card-chats.v1"
)

// CardChat is one chat as the chooser card shows it. Names are chosen by
// others: the card shows them as text only.
type CardChat struct {
	JID        string `json:"jid"`
	Kind       string `json:"kind"`              // direct | group
	Name       string `json:"name"`              // "" when none is known
	NameSource string `json:"name_source"`       // contacts | self | group | none
	Number     string `json:"number"`            // a person's number, "" when not known
	Members    int    `json:"members,omitempty"` // a group's size, 0 when not known
	LastAt     int64  `json:"last_at"`           // Unix milliseconds of the newest message
	Readable   bool   `json:"readable"`          // on the list in force (the pause aside)
	// Window: not readable, and adding it to the allow list would not make it
	// readable (the person's own deny list, or all chats but the denied
	// ones): only the window changes that
	Window bool `json:"window,omitempty"`
	// Twin: another chat's name looks the same (case, accents and look-alike
	// letters folded); the card then shows the number
	Twin bool `json:"twin,omitempty"`
}

// CardChatsIn asks for a list: a search (empty: the recent chats) and the
// chats the card has ticked, which the new list keeps.
type CardChatsIn struct {
	Query string   `json:"query,omitempty"`
	Keep  []string `json:"keep,omitempty"`
}

// CardChatsOut is a list for the card, with its value. Outcome "list", or a
// code: card_off, list_broken, no_chats_store, updating.
type CardChatsOut struct {
	Outcome string     `json:"outcome"`
	Token   string     `json:"token,omitempty"`
	Hash    string     `json:"hash,omitempty"`
	Rows    []CardChat `json:"rows,omitempty"`
	More    bool       `json:"more,omitempty"`   // more chats match than the list holds
	Paused  bool       `json:"paused,omitempty"` // reading is paused (allowed chats are read once resumed)
	Max     int        `json:"max,omitempty"`    // chats one press may allow
	Expires int64      `json:"expires,omitempty"`
}

// CardShownChat is a chosen chat as the card's second step showed it.
type CardShownChat struct {
	JID    string `json:"jid"`
	Name   string `json:"name"`
	Number string `json:"number"`
}

// CardAllowIn is the press on Allow.
type CardAllowIn struct {
	Token  string          `json:"token"`
	Hash   string          `json:"hash"`
	Chosen []CardShownChat `json:"chosen"`
}

// CardAllowOut is the press's outcome: "allowed" with the number of chats,
// or a code: card_off, gone, stale, none, too_many, readable, window_only,
// policy_changed, account_changed, list_changed, list_broken, failed,
// updating.
type CardAllowOut struct {
	Outcome string `json:"outcome"`
	Count   int    `json:"count,omitempty"`
	Paused  bool   `json:"paused,omitempty"`
}

// cardList is one list handed to a card.
type cardList struct {
	token, hash string
	account     string
	policySHA   string
	client      string
	rows        map[string]CardChat
	born        time.Time // the real clock
}

type cardLists struct {
	mu    sync.Mutex
	lists []*cardList // oldest first
}

// cardRowsHash is the hash a list's value is bound to.
func cardRowsHash(account, policySHA string, rows []CardChat) string {
	b, _ := json.Marshal(struct {
		Label   string     `json:"label"`
		Account string     `json:"account"`
		Policy  string     `json:"policy"`
		Rows    []CardChat `json:"rows"`
	}{cardChatsLabel, account, policySHA, rows})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// fold is the search's comparison form of a text.
func fold(s string) string { return strings.ToLower(policy.Fold(strings.TrimSpace(s))) }

// matchesQuery reports whether a row is found by the folded query q.
func matchesQuery(c CardChat, q string) bool {
	if q == "" {
		return true
	}
	if strings.Contains(fold(c.Name), q) {
		return true
	}
	// a number, written with or without "+", spaces and dashes
	digits := strings.NewReplacer("+", "", " ", "", "-", "").Replace(q)
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return false
	}
	return strings.Contains(c.Number, digits)
}

// CardChats gives the card a list and its value.
func (m *Manager) CardChats(ctx context.Context, in CardChatsIn) CardChatsOut {
	switch {
	case !m.cardOn(ctx):
		return CardChatsOut{Outcome: "card_off"}
	case m.held():
		return CardChatsOut{Outcome: "updating"}
	case m.o.Policy == nil || m.o.Chats == nil:
		return CardChatsOut{Outcome: "no_chats_store"}
	}
	cur := m.o.Policy.State(ctx)
	if cur.Damaged {
		return CardChatsOut{Outcome: "list_broken"}
	}
	all, err := m.o.Chats(ctx)
	if err != nil {
		return CardChatsOut{Outcome: "list_broken"}
	}
	q := in.Query
	if utf8.RuneCountInString(q) > maxCardQuery {
		q = string([]rune(q)[:maxCardQuery])
	}
	q = fold(q)
	keep := map[string]bool{}
	for _, k := range in.Keep {
		if len(keep) < MaxCardChatsPick {
			keep[k] = true
		}
	}
	rows := []CardChat{}
	more := false
	for _, c := range all { // newest first
		switch {
		case keep[c.JID]:
		case !matchesQuery(c, q):
			continue
		case len(rows) >= MaxCardChatRows:
			more = true
			continue
		}
		rows = append(rows, c)
	}
	tok, err := newToken()
	if err != nil {
		return CardChatsOut{Outcome: "list_broken"}
	}
	account := m.o.Account()
	l := &cardList{token: tok, account: account, policySHA: cur.SHA256, client: m.clientOf(ctx), rows: map[string]CardChat{}, born: m.o.Real()}
	l.hash = cardRowsHash(account, cur.SHA256, rows)
	for _, r := range rows {
		l.rows[r.JID] = r
	}
	m.cc.mu.Lock()
	m.cc.lists = append(m.dropOldLocked(), l)
	if len(m.cc.lists) > MaxCardLists {
		m.cc.lists = slices.Delete(m.cc.lists, 0, len(m.cc.lists)-MaxCardLists)
	}
	m.cc.mu.Unlock()
	return CardChatsOut{Outcome: "list", Token: tok, Hash: l.hash, Rows: rows, More: more, Paused: cur.Paused, Max: MaxCardChatsPick,
		Expires: m.now().Add(CardChatsTTL).Unix()}
}

// dropOldLocked is the lists that have not expired (m.cc.mu held).
func (m *Manager) dropOldLocked() []*cardList {
	now := m.o.Real()
	return slices.DeleteFunc(m.cc.lists, func(l *cardList) bool { return now.Sub(l.born) >= CardChatsTTL })
}

// takeList finds the list tok belongs to, in constant time per value, and
// removes it: a value is used once, whatever the press's outcome.
func (m *Manager) takeList(tok string) *cardList {
	m.cc.mu.Lock()
	defer m.cc.mu.Unlock()
	m.cc.lists = m.dropOldLocked()
	at := -1
	for i, l := range m.cc.lists {
		if subtle.ConstantTimeCompare([]byte(tok), []byte(l.token)) == 1 {
			at = i
		}
	}
	if tok == "" || at < 0 {
		return nil
	}
	l := m.cc.lists[at]
	m.cc.lists = slices.Delete(m.cc.lists, at, at+1)
	return l
}

// dropCardLists forgets every list handed to a card (the card was switched
// off).
func (m *Manager) dropCardLists() {
	m.cc.mu.Lock()
	m.cc.lists = nil
	m.cc.mu.Unlock()
}

// Errors of a press on the chooser card, by code.
var (
	errCardListGone    = errors.New("gone")
	errCardListStale   = errors.New("stale")
	errCardListChanged = errors.New("list_changed")
)

// CardAllow carries out a press on the chooser card's Allow.
func (m *Manager) CardAllow(ctx context.Context, in CardAllowIn) CardAllowOut {
	client := m.clientOf(ctx)
	l := m.takeList(in.Token)
	refuse := func(code string) CardAllowOut {
		f := map[string]any{"reason": code, "place": PlaceCard, "count": len(in.Chosen)}
		if client != "" {
			f["client"] = client
		}
		_ = m.audit(ctx, AuditRefused, f)
		return CardAllowOut{Outcome: code}
	}
	switch {
	case !m.cardOn(ctx):
		return refuse("card_off")
	case l == nil || l.client != client:
		// replayed, expired, never given, or given to another AI client
		return refuse(errCardListGone.Error())
	case subtle.ConstantTimeCompare([]byte(in.Hash), []byte(l.hash)) != 1:
		return refuse(errCardListStale.Error())
	case len(in.Chosen) == 0:
		return refuse("none")
	case len(in.Chosen) > MaxCardChatsPick:
		return refuse("too_many")
	}
	jids := make([]string, 0, len(in.Chosen))
	for _, c := range in.Chosen {
		r, ok := l.rows[c.JID]
		switch {
		case !ok || slices.Contains(jids, c.JID) || r.Name != c.Name || r.Number != c.Number:
			// not on the list shown, twice, or not as it was shown
			return refuse(errCardListStale.Error())
		case r.Readable:
			return refuse("readable")
		case r.Window:
			return refuse("window_only")
		}
		jids = append(jids, c.JID)
	}
	if m.o.Policy == nil || m.o.Chats == nil {
		return refuse("list_broken")
	}
	cur := m.o.Policy.State(ctx)
	switch {
	case cur.Damaged:
		return refuse("list_broken")
	case cur.SHA256 != l.policySHA:
		return refuse("policy_changed")
	case m.o.Account() != l.account:
		return refuse("account_changed")
	}
	// the chosen chats must still be what the card showed
	now, err := m.o.Chats(ctx)
	if err != nil {
		return refuse("list_broken")
	}
	for _, j := range jids {
		i := slices.IndexFunc(now, func(c CardChat) bool { return c.JID == j })
		if i < 0 || !sameRow(now[i], l.rows[j]) {
			return refuse(errCardListChanged.Error())
		}
	}
	next := cur.Rules
	next.Allow = append(slices.Clone(cur.Rules.Allow), jids...)
	next.Deny = slices.Clone(cur.Rules.Deny)
	next, err = policy.Normalize(next)
	if err != nil {
		return refuse("failed")
	}
	out, err := m.widenFromCard(ctx, cur, next)
	switch {
	case errors.Is(err, ErrUpdating):
		return refuse("updating")
	case errors.Is(err, ErrPolicyChanged):
		return refuse("policy_changed")
	case errors.Is(err, ErrAccountChanged):
		return refuse("account_changed")
	case err != nil || out == nil || out.State != "done":
		return CardAllowOut{Outcome: "failed"} // the press and the failure are audited
	}
	f := map[string]any{"count": len(jids), "action": out.Action, "place": PlaceCard}
	if client != "" {
		f["client"] = client
	}
	_ = m.audit(ctx, AuditCardChats, f)
	return CardAllowOut{Outcome: "allowed", Count: len(jids), Paused: cur.Paused}
}

// sameRow reports whether a chat still shows as it did on the card.
func sameRow(a, b CardChat) bool {
	return a.JID == b.JID && a.Kind == b.Kind && a.Name == b.Name && a.NameSource == b.NameSource && a.Number == b.Number &&
		a.Readable == b.Readable && a.Window == b.Window && a.Twin == b.Twin
}

// widenFromCard makes the widening a press on the card asked for and
// presses it at place "card" with a value made for this press only: no view
// is ever handed it (Open refuses an owner action for a card), so only this
// call can press it.
func (m *Manager) widenFromCard(ctx context.Context, cur ReadState, next policy.Rules) (*Outcome, error) {
	d := policy.Compare(cur.Rules, next)
	act, err := m.newAction(KindWiden, m.o.Account(), cur.SHA256, policy.Encode(next))
	if err != nil {
		return nil, err
	}
	p := &pending{act: act, summary: "allow chats chosen on a card in the chat (shows more to the assistant)", diff: &d, fromCard: true}
	if err := m.addPending(ctx, p, "", "", nil); err != nil {
		return nil, err
	}
	tok, err := newToken()
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	if m.pending[act.ID] == p {
		p.tokens = addToken(p.tokens, viewToken{value: tok, place: PlaceCard})
	}
	m.mu.Unlock()
	out, err := m.Approve(ctx, Press{ID: act.ID, Hash: p.hash, Token: tok, Place: PlaceCard})
	if err != nil {
		// refused before it was taken (the card switched off, an update):
		// it never waits in the window
		m.mu.Lock()
		if m.pending[act.ID] == p {
			delete(m.pending, act.ID)
			m.endLocked(act.ID, ErrDropped)
		}
		m.mu.Unlock()
	}
	return out, err
}
