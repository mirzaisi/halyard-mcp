package approval

// The Send card (docs/DESIGN.md "Approval"): an AI client that supports MCP
// Apps shows a draft as a card in the chat, and the card's Send and Not now
// reach this package through halyard-mcp as presses with place "card". A
// card press is checked exactly like a press in the window (pending, hash,
// one-time value, expiry, chat list) and, on top, against what the card
// showed. The card is on or off per AI client: while the person has not
// switched it in the window, it is on only for the clients in card.Checked
// (tried in the real app); switched on, for every client
// that announces MCP Apps; switched off, for none. Where it is off, every
// open and press with place "card" is refused.
//
// The switch is kept as "card.on" and "card.off" rows of the append-only
// audit table; the newest one is in force. Switching it either way needs no press: the
// card adds no way to send that a program on the owner-only pipe does not
// already have (it can press in the window's place), and switching it off
// only removes one.

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"slices"

	"halyard/internal/card"
)

// Audit kinds of the card setting.
const (
	AuditCardOn  = "card.on"
	AuditCardOff = "card.off"
)

var (
	ErrCardOff = errors.New("not sent: the Send card is switched off in Halyard's window; the draft waits there")
	// ErrShownChanged: the card pressed Send on content that is not the
	// draft's (a host that showed other words, or an old card).
	ErrShownChanged = errors.New("not sent: what the card showed is not the stored draft")
)

// Shown is what a card showed when Send was pressed: the recipient id and
// name, the exact text, the file's SHA-256 ("" without a file), the ids of
// the tagged members in the draft's order and whether it notifies everyone.
// The daemon compares it byte for byte with the draft, so a card that did
// not show a tag cannot send it (a card made before tags existed sends
// neither, which matches only a draft without tags).
type Shown struct {
	Recipient  string   `json:"recipient"`
	Name       string   `json:"name"`
	Text       string   `json:"text"`
	FileSHA256 string   `json:"file_sha256"`
	Mentions   []string `json:"mentions,omitempty"`
	MentionAll bool     `json:"mention_all,omitempty"`
}

// Values of CardSetting.Switch.
const (
	CardSwitchNone = ""    // never switched: the card is on only for card.Checked clients
	CardSwitchOn   = "on"  // on for every client that announces MCP Apps
	CardSwitchOff  = "off" // off for every client
)

// CardSetting is the card switch in force.
type CardSetting struct {
	// On is whether the card is on for the AI client of the asking pipe
	// connection (halyard-mcp names its client; the window has none).
	On bool `json:"on"`
	// Switch is the person's choice in the window: CardSwitchOn,
	// CardSwitchOff, or CardSwitchNone while never switched.
	Switch string `json:"switch"`
	// Checked are the clients the card is on for while never switched, as
	// the window names them (card.ShownNames).
	Checked []string `json:"checked"`
	Since   int64    `json:"since,omitempty"` // Unix seconds of the switch in force (0: never switched)
}

// loadCard reads the newest switch row.
func loadCard(ctx context.Context, q rowQuerier) CardSetting {
	var kind string
	var at int64
	err := q.QueryRowContext(ctx, `SELECT kind, at FROM audit WHERE kind IN (?, ?) ORDER BY id DESC LIMIT 1`, AuditCardOn, AuditCardOff).Scan(&kind, &at)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return CardSetting{Switch: CardSwitchNone}
	case err != nil:
		// the store cannot be read: no card (the window still works)
		return CardSetting{Switch: CardSwitchOff}
	}
	if kind == AuditCardOn {
		return CardSetting{Switch: CardSwitchOn, Since: at}
	}
	return CardSetting{Switch: CardSwitchOff, Since: at}
}

// CardGet returns the card switch in force, with On for the AI client of
// the asking connection (for the window and halyard-mcp).
func (m *Manager) CardGet(ctx context.Context) CardSetting {
	m.cardMu.Lock()
	if m.card == nil {
		s := loadCard(ctx, m.o.DB)
		m.card = &s
	}
	s := *m.card
	m.cardMu.Unlock()
	s.Checked = card.ShownNames() // as the window names them
	switch s.Switch {
	case CardSwitchOn:
		s.On = true
	case CardSwitchNone:
		s.On = card.DefaultFor(m.clientOf(ctx))
	}
	return s
}

// cardOn reports whether presses and opens with place "card" are allowed
// for the AI client of the calling connection.
func (m *Manager) cardOn(ctx context.Context) bool { return m.CardGet(ctx).On }

// CardSet switches the card on or off. It acts at once and is recorded.
// Switching it off also drops every one-time value handed to a card, so
// switching it on again does not bring back cards shown before: an old card then says to use Halyard's window.
func (m *Manager) CardSet(ctx context.Context, on bool) (*PolicyResult, error) {
	res, err := m.cardSet(ctx, on)
	if err == nil && !on {
		m.dropCardValues()
		m.dropCardLists()
	}
	return res, err
}

// dropCardValues forgets the card values of every pending draft. It takes
// m.mu after cardMu is released (the lock order is m.mu, then cardMu).
func (m *Manager) dropCardValues() {
	m.mu.Lock()
	defer m.mu.Unlock()
	card := func(t viewToken) bool { return t.place == PlaceCard }
	for _, p := range m.pending {
		p.tokens = slices.DeleteFunc(p.tokens, card)
	}
	for id, l := range m.edits { // an old card is not shown a newer revision either
		l.tokens = slices.DeleteFunc(l.tokens, card)
		m.edits[id] = l
	}
}

func (m *Manager) cardSet(ctx context.Context, on bool) (*PolicyResult, error) {
	m.cardMu.Lock()
	defer m.cardMu.Unlock()
	cur := loadCard(ctx, m.o.DB)
	if (cur.Switch == CardSwitchOn) == on && cur.Switch != CardSwitchNone {
		m.card = &cur
		return &PolicyResult{State: "unchanged"}, nil
	}
	kind := AuditCardOff
	if on {
		kind = AuditCardOn
	}
	if err := m.audit(ctx, kind, map[string]any{}); err != nil {
		return nil, err
	}
	s := loadCard(context.WithoutCancel(ctx), m.o.DB)
	m.card = &s
	if (s.Switch == CardSwitchOn) != on || s.Switch == CardSwitchNone {
		return nil, errors.New("the card setting could not be stored")
	}
	if on {
		return &PolicyResult{State: "on"}, nil
	}
	return &PolicyResult{State: "off"}, nil
}

// checkShown compares what a card showed with the draft.
func checkShown(p *pending, s *Shown) bool {
	if s == nil || p.act.Kind != KindSend && p.act.Kind != KindSendLater {
		return false
	}
	return s.Recipient == p.act.Field("recipient") && s.Name == p.rcpt.Name && s.Text == p.act.Field("text") &&
		s.FileSHA256 == p.act.Field("file_sha256") && slices.Equal(s.Mentions, splitMentions(p.act.Field("mentions"))) &&
		s.MentionAll == (p.act.Field("mention_all") == "1")
}

// cardDeclineLocked checks a press on a card's Not now (m.mu held).
func (m *Manager) cardDeclineLocked(ctx context.Context, p *pending, in DeclineIn) error {
	switch {
	case p.act.Kind != KindSend:
		return ErrWrongPlace
	case !m.cardOn(ctx):
		return ErrCardOff
	case subtle.ConstantTimeCompare([]byte(in.Hash), []byte(p.hash)) != 1:
		return ErrStale
	case !p.hasToken(in.Token, PlaceCard):
		return ErrNotOpened
	}
	return nil
}

// Reason codes of a refused card press, so the card can say why in the
// person's language. The window gets the error texts as before.
var reasonCodes = []struct {
	err  error
	code string
}{
	{ErrNoAction, "gone"}, {ErrExpired, "expired"}, {ErrDeclined, "declined_before"}, {ErrReplaced, "replaced"},
	{ErrUsed, "used"}, {ErrChatRemoved, "chat_removed"}, {ErrDropped, "dropped"}, {ErrStale, "stale"},
	{ErrNotOpened, "not_opened"}, {ErrCardOff, "card_off"}, {ErrShownChanged, "shown_changed"}, {ErrWrongPlace, "wrong_place"},
	{ErrMemberLeft, "member_left"}, {ErrMembersUnknown, "members_unknown"}, {ErrEdited, "edited"},
	{ErrUpdating, "updating"},
	// Send later (schedule.go)
	{ErrScheduleShown, "time_changed"}, {ErrScheduleTooClose, "too_close"}, {ErrScheduleFull, "schedule_full"},
	{ErrScheduleTime, "bad_time"}, {ErrScheduled, "scheduled"}, {ErrScheduleGone, "schedule_gone"},
	{ErrScheduleSending, "sending"}, {ErrScheduleSent, "sent_already"}, {ErrScheduleProof, "not_this_view"},
	{ErrScheduleAccount, "account"}, {ErrScheduleMadeAgain, "made_again"},
	// WhatsApp's own scheduling (native.go)
	{ErrNativeTooClose, "native_too_close"}, {ErrHandingOver, "handing"}, {ErrTakeBackOffline, "kept_offline"},
	{ErrTakeBackRefused, "kept_refused"}, {ErrTakeBackUnknown, "not_known"}, {ErrTakeBackAccount, "kept_account"},
	{ErrSendNowHeld, "send_now_held"}, {ErrChangeTakenBack, "change_taken_back"},
}

// ReasonCode is the stable code of a refusal ("" when it has none).
func ReasonCode(err error) string {
	for _, r := range reasonCodes {
		if errors.Is(err, r.err) {
			return r.code
		}
	}
	return ""
}

// CardAnswer is the answer to a card press (Send or Not now): the outcome
// ("sent", "not_sent", "unknown", "declined", or a refusal code) and, after
// a refusal, the draft's current state and where it was pressed, so an old
// card can say that the draft was sent or set aside elsewhere.
type CardAnswer struct {
	Outcome string `json:"outcome"`
	Detail  string `json:"detail,omitempty"`
	State   string `json:"state,omitempty"`
	Place   string `json:"place,omitempty"`
}

// cardAnswer turns a press result into a CardAnswer.
func (m *Manager) cardAnswer(ctx context.Context, id string, out *Outcome, err error) CardAnswer {
	if err == nil {
		if out == nil {
			return CardAnswer{Outcome: "declined"}
		}
		return CardAnswer{Outcome: out.State, Detail: out.Detail}
	}
	a := CardAnswer{Outcome: ReasonCode(err), Detail: err.Error()}
	if a.Outcome == "" {
		a.Outcome = "refused"
	}
	if st := m.Status(ctx, []string{id}); len(st) == 1 {
		a.State, a.Place = st[0].State, st[0].Place
	}
	return a
}

// CardState is a draft's current state for a card shown again.
func (m *Manager) CardState(ctx context.Context, id string) DraftState {
	if st := m.Status(ctx, []string{id}); len(st) == 1 {
		return st[0]
	}
	return DraftState{ID: id, State: "unknown id"}
}

// CardStateIn asks for a draft's state; with the hash and the card's
// one-time value of a revision the person changed since, the answer also
// carries the newest revision, opened for that card (Follow).
type CardStateIn struct {
	ID    string `json:"id"`
	Hash  string `json:"hash,omitempty"`
	Token string `json:"token,omitempty"`
}

// CardStateOut is a draft's state and, for a card that showed a revision
// the person changed since, the newest revision with a value for it.
type CardStateOut struct {
	DraftState
	View *View `json:"view,omitempty"`
	// Went is what went out (or was scheduled) after the person changed the
	// revision this card showed.
	Went *View `json:"went,omitempty"`
}

// CardStateFor answers card.state.
func (m *Manager) CardStateFor(ctx context.Context, in CardStateIn) CardStateOut {
	out := CardStateOut{DraftState: m.CardState(ctx, in.ID)}
	if in.Token != "" && out.Current != "" && out.State == "waiting" {
		out.View = m.Follow(ctx, in.ID, in.Hash, in.Token, PlaceCard)
	} else if in.Token != "" && out.Current != "" {
		out.Went = m.Went(ctx, in.ID, in.Hash, in.Token)
	}
	return out
}
