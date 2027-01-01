package approval

// Uncertain-send handling (an error after sending started is "unknown" and
// never retried) and spend-once approvals follow the design of
// Gybra/whatsapp-mcp at commit 6589b457981f6358adc256332fa877915bd14a23
// (whatsapp-bridge/api.go send, approval.go Consume). Copyright (c) 2025 Luke
// Harries, Copyright (c) 2026 Oreste Acacia. MIT License; see
// THIRD_PARTY_NOTICES.md. Unlike that code, every approval and outcome is
// written to the persistent audit table, and the sender account is hashed
// with the message.

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"halyard/internal/archive"
	"halyard/internal/card"
	"halyard/internal/config"
	"halyard/internal/draft"
	"halyard/internal/ipc"
	"halyard/internal/policy"
	"halyard/internal/tools"
)

// Limits (docs/DESIGN.md "Approval").
const (
	MaxPending          = tools.MaxPendingDrafts // pending actions at once
	DeclinesBeforePause = 3                      // declines within DeclineWindow ...
	DeclineWindow       = 30 * time.Minute       // ... pause new drafts for DeclinePause
	DeclinePause        = 30 * time.Minute
	MaxBadPresses       = 5 // presses with a wrong value before an action is dropped
	MaxViews            = 8 // one-time values kept per action (views open at once); the oldest goes first
	MaxTextBytes        = 64 << 10
	maxEnded            = 512 // ended actions remembered for a plain answer to a late press
	sendTimeout         = 2 * time.Minute
)

// Places a press can come from. They are written to the audit table. The
// pipe cannot tell one caller from another, so a place is what the caller
// says; an owner action is accepted only with PlaceWindow.
const (
	PlaceWindow = "window" // Halyard's window
	PlaceCard   = "card"   // the Send card an AI client shows in the chat
)

func validPlace(p string) bool { return p == PlaceWindow || p == PlaceCard }

// Receipt is WhatsApp's answer to a send.
type Receipt struct {
	MsgID string
	TS    time.Time
}

// Sender sends one approved message. An error that proves nothing left this
// computer must wrap ErrNotSent; any other error means the outcome is unknown.
type Sender interface {
	SendApproved(ctx context.Context, p *Approved) (Receipt, error)
}

// ErrNotSent marks a send error after which the message certainly did not leave.
var ErrNotSent = errors.New("not sent")

// Recipient is the one chat a draft goes to, with what a view must show.
type Recipient struct {
	JID           string
	Name          string
	NameSource    string // "address book", "chosen by the contact", "group subject", "none"
	ChatType      string // "person" or "group"
	WrittenBefore bool   // the owner has sent to this chat before
	Number        string // a person's phone number (also for a LID recipient when known), "": not known
	// Twin: another chat's name looks like Name (case, accents and
	// look-alike letters folded); Claude's question could not tell them apart
	Twin bool
}

// Options wires the manager into the daemon.
type Options struct {
	DB  *archive.DB
	Now func() time.Time
	// Real is the clock that measures how long an action has waited; its
	// values carry Go's monotonic reading, so a changed computer clock does
	// not change the measure. nil: time.Now. Tests replace it to model real
	// time passing while Now is set back.
	Real   func() time.Time
	Sender func() Sender // the connected client, or nil
	// CaughtUp reports whether WhatsApp's notices from while this computer
	// was off or offline have arrived since the last connection (the
	// library's OfflineSyncCompleted): until then no message handed to
	// WhatsApp is made "not known" for want of its notice (native.go). nil:
	// always.
	CaughtUp func() bool
	Account  func() string // own phone-number JID, "" when not paired
	// AccountRead is Account with the error of a stored account that could
	// not be read now: the clock then waits for its next tick instead of
	// taking a read error for an unlinked device. nil: Account, never an
	// error.
	AccountRead func() (string, error)
	// Link is the link state (tools.State*); new drafts are refused while
	// it is logged_out, locked, banned, needs_pairing or pairing. nil: only
	// Account counts.
	Link    func() string
	Resolve func(ctx context.Context, to string) (Recipient, error)
	// Members returns a group's members from the group's own list (asked of
	// WhatsApp, not the archive), for tags: when a draft is made and again
	// at the press. nil: drafts with tags are refused.
	Members func(ctx context.Context, group string) ([]Member, error)
	// Readable says whether a chat is readable for the AI now (plain
	// context for views). nil: not known.
	Readable func(ctx context.Context, jid string) (bool, error)
	// OnList says whether a chat is on the readable-chat list in force,
	// ignoring the pause. A draft to a chat that was on the list when it was
	// made is refused at the press once the chat is off the list. nil: not
	// checked (tests).
	OnList func(ctx context.Context, jid string) (bool, error)
	// ChatJIDs is every address of jid's chat (phone number form and LIDs,
	// jid itself among them), so sending without asking counts its limit per
	// chat whichever form was given. nil: jid only.
	ChatJIDs func(ctx context.Context, jid string) ([]string, error)
	// Client names the AI client of the calling pipe connection (plain,
	// untrusted context for views). nil: not known.
	Client func(ctx context.Context) string
	// Zone is the computer's time zone now, in which views show a scheduled
	// moment and a picked day and time is read (schedule.go). nil:
	// time.Local.
	Zone func() *time.Location
	// ClientInfo is the AI client's name and version on the calling pipe
	// connection, for approval in the chat (inchat.go). nil: never offered.
	ClientInfo func(ctx context.Context) (name, version string)
	// AllowLookup finds the one chat a read_these_whatsapp_chats entry names
	// (internal/reader/allow.go). nil: no grants from the chat.
	AllowLookup func(ctx context.Context, entry string) (AllowMatch, error)
	// Chats lists every chat with a message, newest first, as the chooser
	// card shows it (cardchats.go). nil: no chats are chosen on a card.
	Chats func(ctx context.Context) ([]CardChat, error)
	// Roots are the folders files may come from (draft.DefaultRoots), for
	// the file line of a question. nil: no file is approved in the chat.
	Roots func() []string
	// Exec runs approved actions of the other kinds (disconnect; resume and
	// widen only when Policy is nil, in tests). A kind without an entry
	// cannot be requested through Request.
	Exec map[Kind]func(ctx context.Context, p *Approved) error
	// Policy is the read policy store. With it, widening and resuming are
	// requested through PolicySet, PolicyAdoptLegacy and ResumeRequest and
	// carried out by this package only.
	Policy *PolicyStore
	// Legacy returns an old read_policy from config.json (nil: none). It is
	// only ever offered as a proposal that needs a press.
	Legacy func() *config.ReadPolicy
	// Marks takes the read receipts a confirmed send allows (the daemon
	// sends them calmly, after the outcome). nil: none are sent.
	Marks func(gs []*ReadGrant)
	Logf  func(format string, a ...any)
	// Lang returns the language set for Halyard (config.json). It changes
	// only the wording of the texts the assistant gets (text.go). nil:
	// English.
	Lang func() string
}

// viewToken is one one-time value handed to a view that opened an action.
type viewToken struct {
	value string
	place string
}

type pending struct {
	act      *Action
	hash     string // hex H of act
	file     []byte
	filePath string
	rcpt     Recipient
	client   string // KindSend: the AI client that drafted it, "" not known
	bad      int
	conn     uint64 // owner actions: the pipe connection that asked (ipc.ConnID); drafts: 0
	summary  string
	diff     *policy.Diff // KindWiden: what the change adds and removes
	tokens   []viewToken  // the views that opened it, oldest first
	// KindSend: revision 1 for a new draft, one more for each replacement;
	// replaces is the draft id it replaced.
	revision int
	replaces string
	// onList: the chat was on the readable list when the draft was made.
	onList bool
	// KindSend: own is whether the recipient is the account's own chat
	// (messages to yourself), from the account's id, never from a name;
	// toMe whether the assistant asked for it with to "me".
	own, toMe bool
	// KindSend: the chat's unread messages when the draft was made, oldest
	// first; the newest id and the count are hashed.
	unread      []archive.ReadRef
	unreadTotal int // all unread in the chat then (more than len(unread) when capped)
	// KindSend: the tagged members as views show them (their ids are
	// hashed), the group's size then (0: not known), the "@words" that
	// notify nobody, and an audio file's length.
	mentions []MentionView
	members  int
	plainAt  []string
	audio    draft.AudioInfo
	// KindSend, a person's changes (edit.go): ai is the content the AI gave
	// (what Undo brings back), aiRevision its revision, editedBy the place of
	// the person's change that made this revision ("" the AI made it), edited
	// whether the content differs from the AI's, and earlier the person's
	// earlier revisions of this draft (oldest first, at most maxEarlier),
	// which a view can go back to.
	ai         content
	aiRevision int
	editedBy   string
	edited     bool
	earlier    []earlierRev
	// chat: the lines Claude's question shows (inchat.go), made when the
	// draft was made for a connection that may approve in the chat; nil
	// otherwise (such a draft is never sent from the chat)
	chat *ChatLines
	// fromCard: a widening a press on the chooser card asked for
	// (cardchats.go). It is pressed at place "card" by that call only, with
	// a value no view is given; no view opens or lists it.
	fromCard bool
	// KindSendLater (schedule.go): from is the waiting draft it was
	// prepared from (its press takes that draft), sched the stored schedule
	// it gives a new time; sendAt is the moment, made when it was prepared.
	// No view opens or lists it; its prepare opens it for the view that
	// asked.
	from   *pending
	sched  string
	sendAt int64
	made   time.Time
	// restored: a draft made again from a stored schedule by the person
	// (Send now); it does not count toward MaxPending
	restored bool
	// KindSend, Send later wished for (DraftIn.SuggestedTime): later is the
	// wish (also when the suggestion was not usable), suggestAt the AI's
	// suggested moment (Unix seconds, 0 none), which only fills a picker
	later     bool
	suggestAt int64
	// suggestClear: the suggested day and time name one moment without doubt
	// (no clock change jumps over it or repeats it): only then may Claude's
	// question show it (chatlater.go)
	suggestClear bool
}

// Manager holds the pending actions. Pending actions live in memory only, so
// they all die when the daemon stops.
type Manager struct {
	o           Options
	mu          sync.Mutex
	pending     map[string]*pending
	ended       map[string]error // why an action is no longer pending, for a late press
	endedOrder  []string
	watched     map[uint64]bool // connections whose close drops what they asked for
	declines    []time.Time
	pausedUntil time.Time
	// drafts that ended because a person changed them in a view: the
	// revision that followed, and what a view of the old one needs to be
	// shown the new one (edit.go); at most maxEnded
	edits      map[string]editLink
	editsOrder []string
	went       map[string]*View // by last revision: what a changed draft looked like when it went out (edit.go)
	wentOrder  []string
	sendMu     sync.Mutex // one send at a time
	clockMu    sync.Mutex // one clock tick at a time (schedule.go)
	// when the clock last tried to take back a message WhatsApp holds whose
	// chat left the list (native.go), by row id
	retakeMu sync.Mutex
	retake   map[string]time.Time
	// an update's setup is about to start (Hold): no new press and no new
	// draft; presses counts the presses under way (both under mu)
	holding bool
	presses int
	// the card switch in force (card.go), read once and kept
	cardMu sync.Mutex
	card   *CardSetting
	// the cards' file choices (pick.go)
	pk picks
	// approval in the chat (inchat.go)
	ic inChat
	// sending without asking (noask.go)
	na noAsk
	// the lists handed to chooser cards (cardchats.go)
	cc cardLists
}

// Errors shown to callers. The texts of a refused press say in plain words
// why nothing was sent.
var (
	ErrNoAction         = errors.New("not sent: this draft no longer exists (it ended, or Halyard restarted)")
	ErrExpired          = errors.New("not sent: this draft expired; drafts wait 24 hours")
	ErrDeclined         = errors.New("not sent: this draft was declined")
	ErrReplaced         = errors.New("not sent: the AI replaced this draft with a newer version; check the new one")
	ErrUsed             = errors.New("not sent again: Send was already pressed for this draft; it is sent once")
	ErrChatRemoved      = errors.New("not sent: this chat was taken off the readable list after the draft was made")
	ErrDropped          = errors.New("not sent: this draft was dropped")
	ErrStale            = errors.New("not sent: what was pressed is not the current content of this draft; open it again")
	ErrNotOpened        = errors.New("not sent: this view did not open the draft; open it again")
	ErrWrongPlace       = errors.New("this can only be confirmed in Halyard's window")
	ErrTooManyActions   = fmt.Errorf("there are already %d other actions waiting; finish them first", MaxPending)
	ErrTooManyPending   = fmt.Errorf("there are already %d drafts waiting for approval, also the ones the person declined in the chat: Halyard never hears of a Deny there. The person presses Not now on the ones they do not want in Halyard's window (Approvals page); otherwise they expire after 24 hours, or sooner when the computer or Halyard restarts", MaxPending)
	ErrPaused           = errors.New("new drafts are paused for a while because several drafts were declined in a row")
	ErrNotPaired        = errors.New("sending is off: this device is not linked to a WhatsApp account")
	ErrEmptyDraft       = errors.New("a draft needs text or a file")
	ErrTextInvalid      = fmt.Errorf("the text must be valid UTF-8 and at most %d KB", MaxTextBytes>>10)
	ErrKindNotAvailable = errors.New("this action is not available")
	ErrBadPath          = errors.New("the file path must end in the file's name and contain no hidden characters")
	ErrNoReplaced       = errors.New("the draft to be replaced is not waiting (it was sent, declined, replaced or expired)")
	// ErrEdited: a view pressed on a revision the person changed in another
	// view (or the same one) after it was shown.
	ErrEdited = errors.New("not sent: this draft was changed meanwhile; read the new text and press again")
	// ErrChangedByPerson: the AI tried to replace a draft the person changed.
	ErrChangedByPerson = errors.New("the person changed this draft in Halyard, so it was not replaced; ask the person before changing it, or make a separate new draft without replaces")
	// ErrAudioText: WhatsApp's voice messages and audio files carry no text.
	ErrAudioText = errors.New("a voice message or audio file carries no text; draft the text as its own message")
	// ErrRefusedChar: the text holds a character no chat message needs
	// (draft.Refused). The error the caller gets names the character.
	ErrRefusedChar = errors.New("the text contains a character no chat message needs")
	// ErrUpdating: a press while the setup of an update is about to start
	// (Hold). Nothing was done; what waits ends when Halyard closes for the
	// update, since pending actions live in memory only.
	ErrUpdating = errors.New("not done: Halyard is updating and is back in a moment; nothing was sent or changed, and what was waiting ends with the update")
	// ErrUpdatingDraft: a new draft while the setup of an update is about to
	// start.
	ErrUpdatingDraft = errors.New("the draft was not made: Halyard is updating and is back in a moment; make the draft again then")
)

// ---------- an update closes Halyard ----------

// Hold is called right before the setup of an update starts (the setup
// closes the daemon). From now on a press is refused with ErrUpdating and a
// new draft with ErrUpdatingDraft; a press already under way goes on, and
// Hold returns when none is left (true) or ctx ends first (false). Release
// undoes it when the setup did not start.
func (m *Manager) Hold(ctx context.Context) bool {
	m.mu.Lock()
	m.holding = true
	m.mu.Unlock()
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		m.mu.Lock()
		n := m.presses
		m.mu.Unlock()
		if n == 0 {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
		}
	}
}

// Release takes presses and new drafts again after Hold.
func (m *Manager) Release() {
	m.mu.Lock()
	m.holding = false
	m.mu.Unlock()
}

// enter counts a press under way; false while Hold is in force.
func (m *Manager) enter() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.holding {
		return false
	}
	m.presses++
	return true
}

func (m *Manager) leave() {
	m.mu.Lock()
	m.presses--
	m.mu.Unlock()
}

func (m *Manager) held() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.holding
}

// refusedChar is ErrRefusedChar for one character.
type refusedChar rune

func (r refusedChar) Error() string {
	return fmt.Sprintf("the text contains U+%04X, a character no chat message needs; write the message without it", rune(r))
}

func (r refusedChar) Is(target error) bool { return target == ErrRefusedChar }

// New makes a manager.
func New(o Options) *Manager {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Real == nil {
		o.Real = time.Now
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if o.Sender == nil {
		o.Sender = func() Sender { return nil }
	}
	if o.Account == nil {
		o.Account = func() string { return "" }
	}
	m := &Manager{o: o, pending: map[string]*pending{}, ended: map[string]error{}, watched: map[uint64]bool{}, edits: map[string]editLink{}}
	if o.DB != nil {
		// the card switch is read once, at the start: read later for the
		// first time, it could wait for the store's one writer connection
		// while a long write or a transaction holds it (card.go)
		s := loadCard(context.Background(), o.DB)
		m.card = &s
	}
	return m
}

func (m *Manager) now() time.Time { return m.o.Now() }

// newAction makes an action that expires its lifetime after now, by the wall
// clock (the hashed expiry) and by the real clock (see Action.born).
func (m *Manager) newAction(kind Kind, values ...string) (*Action, error) {
	a, err := NewAction(kind, m.now(), values...)
	if err != nil {
		return nil, err
	}
	a.born = m.o.Real()
	return a, nil
}

// expired reports whether a can no longer be approved: its expiry has passed
// on the wall clock, or its lifetime has passed on the real clock.
func (m *Manager) expired(a *Action) bool {
	if a.Kind == KindSendLater {
		return m.expiredLater(a)
	}
	if m.now().After(a.Expires) {
		return true
	}
	return !a.born.IsZero() && m.o.Real().Sub(a.born) > lifetime(a.Kind)
}

// endLocked remembers why id is no longer pending (at most maxEnded ids).
func (m *Manager) endLocked(id string, why error) {
	if _, ok := m.ended[id]; !ok {
		m.endedOrder = append(m.endedOrder, id)
	}
	m.ended[id] = why
	for len(m.endedOrder) > maxEnded {
		delete(m.ended, m.endedOrder[0])
		m.endedOrder = m.endedOrder[1:]
	}
}

// ---------- audit ----------

// Audit kinds. Every action ends in exactly one terminal kind.
const (
	AuditCreated  = "action.created"
	AuditDeclined = "action.declined"
	AuditExpired  = "action.expired"
	AuditDropped  = "action.dropped"
	AuditReplaced = "action.replaced"
	AuditRefused  = "approval.refused"
	AuditAccepted = "approval.accepted"
	AuditSent     = "send.sent"
	AuditNotSent  = "send.not_sent"
	AuditUnknown  = "send.unknown"
	// AuditActionUnknown: an approved action with an effect outside the
	// store (disconnect) whose outcome was never written.
	AuditActionUnknown = "action.unknown"
	AuditDone          = "action.done"
	AuditFailed        = "action.failed"
	AuditPaused        = "drafts.paused"
)

var terminal = map[string]bool{AuditDeclined: true, AuditExpired: true, AuditDropped: true, AuditReplaced: true, AuditSent: true,
	AuditNotSent: true, AuditUnknown: true, AuditDone: true, AuditFailed: true, AuditActionUnknown: true}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (m *Manager) auditTo(ctx context.Context, ex execer, kind string, f map[string]any) error {
	b, _ := json.Marshal(f)
	_, err := ex.ExecContext(ctx, `INSERT INTO audit (at, kind, detail) VALUES (?, ?, ?)`, m.now().Unix(), kind, string(b))
	if err != nil {
		m.o.Logf("audit %s: %v", kind, err)
	}
	return err
}

func (m *Manager) audit(ctx context.Context, kind string, f map[string]any) error {
	return m.auditTo(context.WithoutCancel(ctx), m.o.DB, kind, f)
}

func actionFields(a *Action) map[string]any {
	h, _ := a.HashHex()
	f := map[string]any{"action": a.ID, "kind": string(a.Kind), "hash": h, "expires": a.Expires.Unix()}
	if a.Kind == KindSendLater {
		f["send_at"] = laterAt(a)
	}
	if a.Kind == KindSend || a.Kind == KindSendLater {
		f["sender"], f["recipient"] = a.Field("sender"), a.Field("recipient")
		f["text_chars"] = utf8.RuneCountInString(a.Field("text"))
		if a.Field("file_sha256") != "" {
			f["file_name"], f["file_mime"], f["file_size"], f["file_sha256"] = a.Field("file_name"), a.Field("file_mime"), a.Field("file_size"), a.Field("file_sha256")
		}
		if a.Field("mark_read_upto") != "" {
			f["mark_read_upto"], f["mark_read_count"] = a.Field("mark_read_upto"), a.Field("mark_read_count")
		}
		if ids := splitMentions(a.Field("mentions")); len(ids) > 0 {
			f["mentions"] = ids
		}
		if a.Field("mention_all") == "1" {
			f["mention_all"] = true
		}
	}
	return f
}

// recoverUnknown is the reason Recover writes for a send a restart cut short.
const recoverUnknown = "the daemon stopped after the press and before WhatsApp answered; the message may or may not have arrived and is not retried"

// notConnected is the reason of a press that found WhatsApp not connected.
const notConnected = "WhatsApp is not connected; the press is used up and nothing was sent"

// Recover closes the audit trail of actions an earlier run left open: a
// pending action was dropped by the restart, and an approved one whose
// outcome was never written is "unknown" (the daemon stopped while sending).
// Nothing is retried.
func (m *Manager) Recover(ctx context.Context) error {
	rows, err := m.o.DB.QueryContext(ctx, `SELECT kind, COALESCE(detail, '') FROM audit WHERE kind IN (?,?,?,?,?,?,?,?,?,?,?,?) ORDER BY id`,
		AuditCreated, AuditAccepted, AuditDeclined, AuditExpired, AuditDropped, AuditReplaced, AuditSent, AuditNotSent, AuditUnknown, AuditDone, AuditFailed, AuditActionUnknown)
	if err != nil {
		return err
	}
	type st struct {
		last  string
		f     map[string]any
		place string // the place of the last row
	}
	open := map[string]*st{}
	var order []string
	for rows.Next() {
		var kind, detail string
		if rows.Scan(&kind, &detail) != nil {
			continue
		}
		var f map[string]any
		if json.Unmarshal([]byte(detail), &f) != nil {
			continue
		}
		id, _ := f["action"].(string)
		if id == "" {
			continue
		}
		if open[id] == nil {
			open[id] = &st{f: f}
			order = append(order, id)
		}
		open[id].last = kind
		open[id].place, _ = f["place"].(string)
	}
	rows.Close()
	for _, id := range order {
		s := open[id]
		if terminal[s.last] {
			continue
		}
		f := map[string]any{"action": id, "kind": s.f["kind"], "hash": s.f["hash"]}
		switch {
		case s.last == AuditAccepted && (s.f["kind"] == string(KindSend) || s.f["kind"] == string(KindSendLater) && s.place == PlaceClock):
			// a scheduled message the clock had claimed counts the same
			// (RecoverSchedules then closes its row as unknown)
			f["reason"] = recoverUnknown
			_ = m.audit(ctx, AuditUnknown, f)
		case s.last == AuditAccepted && s.f["kind"] == string(KindDisconnect):
			// the logout may already have happened: the device may or may not
			// be unlinked
			f["reason"] = "the daemon stopped while unlinking the device; it may or may not be unlinked and is not retried"
			_ = m.audit(ctx, AuditActionUnknown, f)
		case s.last == AuditAccepted:
			// every other kind is carried out in one store transaction with its
			// outcome, so without "done" nothing changed
			f["reason"] = "the daemon stopped while carrying out the approved action"
			_ = m.audit(ctx, AuditFailed, f)
		default:
			f["reason"] = "the daemon restarted; pending actions do not survive a restart"
			_ = m.audit(ctx, AuditDropped, f)
		}
	}
	return nil
}

// ---------- whether sending works ----------

// SendingState says whether drafts can be made and sent now, and why not.
type SendingState struct {
	Enabled bool   `json:"enabled"`
	Reason  string `json:"reason,omitempty"`
}

// State reports whether sending works: it needs a linked account that
// WhatsApp has not logged out, locked or banned.
func (m *Manager) State(context.Context) SendingState {
	if err := m.sendingOff(); err != nil {
		return SendingState{Reason: err.Error()}
	}
	return SendingState{Enabled: true}
}

// Why new drafts are refused while the link is in a state that cannot send.
// A press on a draft made before still reaches the
// sender, which then says that nothing was sent.
var (
	ErrLoggedOut = errors.New("sending is off: WhatsApp logged this device out; link it again in Halyard's window")
	ErrLocked    = errors.New("sending is off: WhatsApp has locked this account; open WhatsApp on the phone")
	ErrBanned    = errors.New("sending is off: WhatsApp has banned this account; open WhatsApp on the phone")
	// ErrListUnknown: whether the chat is on the readable list could not be
	// read, so no draft is made.
	ErrListUnknown = errors.New("the draft was not made: Halyard could not read the list of readable chats; try again")
)

// sendingOff is why new drafts are refused now, nil when they are not. The
// stored account (paired_as) outlives a logout, so the link state counts too.
func (m *Manager) sendingOff() error {
	if m.o.Account() == "" {
		return ErrNotPaired
	}
	if m.o.Link == nil {
		return nil
	}
	switch m.o.Link() {
	case tools.StateNeedsPairing, tools.StatePairing:
		return ErrNotPaired
	case tools.StateLoggedOut:
		return ErrLoggedOut
	case tools.StateLocked:
		return ErrLocked
	case tools.StateBanned:
		return ErrBanned
	}
	return nil
}

// ---------- connections ----------

// errConnClosed: the pipe connection that asked closed before its request
// was kept, so nothing is kept for it.
var errConnClosed = errors.New("the connection that asked for this closed")

// orphanConn marks owner actions whose pipe connection closed (ipc never
// hands out this id). MaxOrphans caps how many are kept; the oldest go first.
const (
	orphanConn = ^uint64(0)
	MaxOrphans = 16
)

// watchLocked makes sure that the owner actions connection conn asks for stop
// counting toward its slots when it closes. The pipe cannot tell the window
// from another program of the same user, so each connection gets its own
// slots. It reports false when the connection is already closed. Connection
// 0 (a call from inside the daemon or a test) is never closed.
func (m *Manager) watchLocked(ctx context.Context, conn uint64) bool {
	if conn == 0 || m.watched[conn] {
		return true
	}
	if !ipc.OnClose(ctx, func() { m.connClosed(conn) }) {
		return false
	}
	m.watched[conn] = true
	return true
}

// connClosed runs when connection conn closes. What conn asked for is kept
// until it expires, so a window whose connection broke and was redialled can
// still confirm it, but it no longer counts toward any connection's slots. At
// most MaxOrphans owner actions are kept this way: a program that opens and
// closes connections in a loop cannot grow memory, only push out the oldest
// orphans. Drafts are never tied to a connection: halyard-mcp makes them and
// a view presses Send on its own connection.
func (m *Manager) connClosed(conn uint64) {
	m.mu.Lock()
	delete(m.watched, conn)
	var orphans []*pending
	for _, p := range m.pending {
		if p.act.Kind != KindSend && p.conn == conn {
			p.conn = orphanConn
		}
		if p.act.Kind != KindSend && p.conn == orphanConn {
			orphans = append(orphans, p)
		}
	}
	var gone []*pending
	if len(orphans) > MaxOrphans {
		slices.SortFunc(orphans, func(a, b *pending) int { return a.act.born.Compare(b.act.born) })
		for _, p := range orphans[:len(orphans)-MaxOrphans] {
			delete(m.pending, p.act.ID)
			m.endLocked(p.act.ID, ErrDropped)
			gone = append(gone, p)
		}
	}
	m.mu.Unlock()
	for _, p := range gone {
		f := actionFields(p.act)
		f["reason"] = "too many waiting actions whose pipe connection closed"
		_ = m.audit(context.Background(), AuditDropped, f)
	}
}

// ---------- pending actions ----------

// countPendingLocked counts pending actions in the same class as kind:
// message drafts and the owner's own actions (disconnect, widen, ...) have
// separate slots, so drafts can never block the owner's actions. Owner
// actions are counted per pipe connection (conn), so another program of the
// same user cannot use up the window's slots.
func (m *Manager) countPendingLocked(kind Kind, conn uint64) int {
	n := 0
	for _, p := range m.pending {
		if p.act.Kind == KindSendLater { // waits for its own press only (schedule.go)
			continue
		}
		if kind == KindSend {
			if p.act.Kind == KindSend && !p.restored {
				n++
			}
		} else if p.act.Kind != KindSend && p.conn == conn {
			n++
		}
	}
	return n
}

// sweepLocked removes expired actions and returns them for auditing.
func (m *Manager) sweepLocked() []*pending {
	var out []*pending
	for id, p := range m.pending {
		if m.expired(p.act) {
			delete(m.pending, id)
			m.endLocked(id, ErrExpired)
			out = append(out, p)
		}
	}
	return out
}

func (m *Manager) auditExpired(ctx context.Context, ps []*pending) {
	for _, p := range ps {
		clear(p.file)
		_ = m.audit(ctx, AuditExpired, actionFields(p.act))
	}
}

// Sweep expires old actions (called by a timer and before every call).
func (m *Manager) Sweep(ctx context.Context) {
	m.mu.Lock()
	ex := m.sweepLocked()
	m.mu.Unlock()
	m.auditExpired(ctx, ex)
}

// addPending keeps p. With replaces set, p is a new revision of that draft:
// the old one ends as replaced in the same step, so both are never pending
// at once and the replacement takes the old one's slot. by says who made the
// revision: "ai" (a draft from the assistant), or the place of a view in
// which the person changed the text (PlaceCard, PlaceWindow; edit.go). A
// person's change must replace exactly expect, the revision the view
// showed; it is never paused, and the old revision's views can be shown the
// new one (editLink). The assistant cannot replace a draft the person
// changed, or one the person made again with Send now: it gets
// ErrChangedByPerson.
func (m *Manager) addPending(ctx context.Context, p *pending, replaces, by string, expect *pending) error {
	if p.act.Kind != KindSend {
		p.conn = ipc.ConnID(ctx)
	}
	h, err := p.act.HashHex()
	if err != nil {
		return err
	}
	p.hash = h
	person := by == PlaceCard || by == PlaceWindow
	m.mu.Lock()
	ex := m.sweepLocked()
	var old *pending
	if replaces != "" {
		old = m.pending[replaces]
		if old == nil && !person {
			// a draft the person changed since the assistant made it: the
			// revision that followed answers for it
			old = m.followLocked(replaces)
		}
		var why error
		switch {
		case old == nil || old.act.Kind != KindSend || (person && old != expect):
			why = ErrNoReplaced
		case !person && (old.edited || old.restored):
			// the person's own text, or a message the person made a draft
			// again with Send now (schedule.go)
			why = ErrChangedByPerson
		}
		if why != nil {
			m.mu.Unlock()
			m.auditExpired(ctx, ex)
			return why
		}
		replaces = old.act.ID
		p.revision, p.replaces = old.revision+1, replaces
	}
	if p.act.Kind == KindSend && !person {
		p.aiRevision = p.revision
	}
	switch {
	case p.act.Kind == KindSend && !person && m.now().Before(m.pausedUntil):
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return ErrPaused
	case old == nil && !p.restored && m.countPendingLocked(p.act.Kind, p.conn) >= MaxPending:
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		if p.act.Kind != KindSend {
			return ErrTooManyActions
		}
		return ErrTooManyPending
	case p.act.Kind != KindSend && !m.watchLocked(ctx, p.conn):
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return errConnClosed
	}
	if old != nil {
		delete(m.pending, replaces)
		if person {
			m.endLocked(replaces, ErrEdited)
			m.linkLocked(replaces, editLink{next: p.act.ID, by: by, hash: old.hash, tokens: slices.Clone(old.tokens)})
		} else {
			m.endLocked(replaces, ErrReplaced)
		}
	}
	m.pending[p.act.ID] = p
	m.mu.Unlock()
	m.auditExpired(ctx, ex)
	f := actionFields(p.act)
	if p.replaces != "" {
		f["replaces"], f["revision"] = p.replaces, p.revision
	}
	if p.act.Kind == KindSend {
		// who made this revision; never the text
		f["by"] = by
		if person {
			f["edited"] = p.edited
		}
	}
	if p.toMe {
		f["to_me"] = true // wa_draft_status names it as the draft answer did
	}
	if err := m.audit(ctx, AuditCreated, f); err != nil {
		m.mu.Lock()
		delete(m.pending, p.act.ID)
		if old != nil { // nothing was recorded: the old draft waits on
			m.pending[replaces] = old
			delete(m.ended, replaces)
			delete(m.edits, replaces)
		}
		m.mu.Unlock()
		return fmt.Errorf("the draft could not be recorded: %w", err)
	}
	if old != nil {
		if !sharesFile(old.file, p.file) { // a person's change keeps the frozen file
			clear(old.file)
		}
		of := actionFields(old.act)
		of["replaced_by"], of["by"] = p.act.ID, by
		_ = m.audit(ctx, AuditReplaced, of)
	}
	return nil
}

// DraftIn is a message draft from the assistant side.
type DraftIn struct {
	To       string `json:"to"`
	Text     string `json:"text,omitempty"`
	FileName string `json:"file_name,omitempty"`
	FilePath string `json:"file_path,omitempty"` // shown to the person; the bytes are what counts
	File     []byte `json:"file,omitempty"`
	// Replaces is the id of a waiting draft this one replaces (a changed
	// draft). The old one ends; the new one needs its own press.
	Replaces string `json:"replaces,omitempty"`
	// Tags name the group members the message notifies (phone number,
	// member id or exact shown name); each must stand in the text as "@" and
	// the tag. TagEveryone notifies every member; the text must hold "@all".
	// "@word" in the text without a tag notifies nobody.
	Tags        []string `json:"tags,omitempty"`
	TagEveryone bool     `json:"tag_everyone,omitempty"`
	// SuggestedTime: the person wants the message later, and the AI's
	// suggestion of the moment (schedule.go, SuggestedAt). It schedules
	// nothing and is not hashed: it only fills a view's picker for the
	// person's own press on Send later, and keeps the chat's send tools from
	// sending the draft at once. One that cannot be read, or that is not from
	// 2 minutes to 14 days ahead, fills nothing, and the draft is made anyway.
	SuggestedTime string `json:"suggested_time,omitempty"`
}

// CreateDraft resolves the recipient, freezes the text and file, and adds a
// send action that waits for the person's press. Nothing is sent here.
func (m *Manager) CreateDraft(ctx context.Context, in DraftIn) (*View, error) {
	if m.held() {
		return nil, ErrUpdatingDraft
	}
	if err := m.sendingOff(); err != nil {
		return nil, err
	}
	account := m.o.Account()
	if !utf8.ValidString(in.Text) || len(in.Text) > MaxTextBytes {
		return nil, ErrTextInvalid
	}
	// No control, tag, separator or filler character
	// that could carry text the person never sees. A Windows line break is
	// an ordinary one.
	in.Text = strings.ReplaceAll(in.Text, "\r\n", "\n")
	if r, bad := draft.Refused(in.Text); bad {
		return nil, refusedChar(r)
	}
	if strings.TrimSpace(in.Text) == "" && len(in.File) == 0 && in.FileName == "" {
		return nil, ErrEmptyDraft
	}
	if err := draft.RejectObviousSecrets("", []byte(in.Text)); err != nil {
		return nil, err
	}
	if m.o.Resolve == nil {
		return nil, ErrKindNotAvailable
	}
	rc, err := m.o.Resolve(ctx, in.To)
	if err != nil {
		return nil, err
	}
	tg, err := m.resolveTags(ctx, rc, in.Text, in.Tags, in.TagEveryone)
	if err != nil {
		return nil, err
	}
	if len(tg.text) > MaxTextBytes {
		return nil, ErrTextInvalid
	}
	var name, mime, size, sum string
	var file []byte
	var audio draft.AudioInfo
	if len(in.File) > 0 || in.FileName != "" {
		f, err := draft.Freeze(in.FileName, in.File)
		if err != nil {
			return nil, err
		}
		name, mime, size, sum, file = f.Name, f.MIME, strconv.Itoa(len(f.Data)), f.SHA256, f.Data
		if draft.IsAudio(mime) {
			if strings.TrimSpace(tg.text) != "" {
				clear(file)
				return nil, ErrAudioText
			}
			audio, _ = draft.Audio(mime, file) // Freeze has read it already
		}
		// the path is shown, not trusted: a caller on the pipe chooses it,
		// so it must at least name this file and hide nothing
		if in.FilePath != "" && !draft.ValidPath(in.FilePath, f.Name) {
			clear(file)
			return nil, ErrBadPath
		}
	} else if in.FilePath != "" {
		return nil, ErrBadPath
	}
	// the unread messages this send will mark read once WhatsApp confirms it;
	// messages that arrive later are not in this list
	unread, unreadTotal := m.unreadFor(ctx, rc.JID)
	upto := ""
	if len(unread) > 0 {
		upto = unread[len(unread)-1].MsgID
	}
	values := []string{account, rc.JID, tg.text, name, mime, size, sum, upto, strconv.Itoa(len(unread))}
	if len(tg.mentions) > 0 || tg.all {
		all := "0"
		if tg.all {
			all = "1"
		}
		values = append(values, mentionJIDs(tg.mentions), all)
	}
	act, err := m.newAction(KindSend, values...)
	if err != nil {
		return nil, err
	}
	p := &pending{act: act, file: file, filePath: in.FilePath, rcpt: rc, summary: "send a message", unread: unread, unreadTotal: unreadTotal, revision: 1,
		mentions: tg.mentions, members: tg.members, plainAt: tg.plain, audio: audio}
	p.own = ownChat(account, rc)
	p.toMe = p.own && isMe(in.To)
	p.ai = p.content() // what Undo brings back after the person changed it
	if strings.TrimSpace(in.SuggestedTime) != "" {
		p.later = true
		p.suggestAt, p.suggestClear = suggestedAt(in.SuggestedTime, m.now(), m.zone())
	}
	if m.InChatGet(ctx).Offered {
		p.chat = m.chatLines(ctx, p)
		if p.chat.Why == "" && tg.text != in.Text {
			p.chat.Message = tg.text
		}
	}
	if m.o.Client != nil {
		// as the window shows it: an app's name, never the raw name a
		// card.Names entry matches
		p.client = card.ShownName(m.o.Client(ctx))
	}
	if m.o.OnList != nil {
		// fail closed: without knowing whether the chat
		// is on the list, the press could not check it later
		on, err := m.o.OnList(ctx, rc.JID)
		if err != nil {
			clear(file)
			return nil, fmt.Errorf("%w: %v", ErrListUnknown, err)
		}
		p.onList = on
	}
	if err := m.addPending(ctx, p, in.Replaces, ByAI, nil); err != nil {
		clear(file)
		return nil, err
	}
	v := m.view(p)
	return &v, nil
}

// Request adds an owner action of another kind (disconnect). With a policy
// store, widening and resuming are refused here: their fields are computed by
// PolicySet and ResumeRequest from the state in force, never taken from a
// caller.
func (m *Manager) Request(ctx context.Context, kind Kind, summary string, values ...string) (*View, error) {
	if kind == KindSend || kind == KindReadingVisible || kind == KindCodesShown || kind == KindNoAsk || m.o.Exec[kind] == nil ||
		(m.o.Policy != nil && (kind == KindWiden || kind == KindResume)) {
		return nil, ErrKindNotAvailable
	}
	return m.requestOwner(ctx, kind, summary, nil, values...)
}

// requestOwner adds an owner action and opens it for the window that asked:
// the answer carries the one-time value its confirmation needs.
func (m *Manager) requestOwner(ctx context.Context, kind Kind, summary string, diff *policy.Diff, values ...string) (*View, error) {
	act, err := m.newAction(kind, values...)
	if err != nil {
		return nil, err
	}
	p := &pending{act: act, summary: summary, diff: diff}
	if err := m.addPending(ctx, p, "", "", nil); err != nil {
		return nil, err
	}
	return m.Open(ctx, act.ID, PlaceWindow)
}

// countDeclineLocked records a declined draft and reports whether new drafts
// are now paused.
func (m *Manager) countDeclineLocked(now time.Time) bool {
	recent := m.declines[:0]
	for _, t := range m.declines {
		if now.Sub(t) < DeclineWindow {
			recent = append(recent, t)
		}
	}
	m.declines = append(recent, now)
	if len(m.declines) >= DeclinesBeforePause {
		m.pausedUntil, m.declines = now.Add(DeclinePause), nil
		return true
	}
	return false
}

// Decline drops a pending action ("Not now") in the window. Declines in a
// row pause new drafts.
func (m *Manager) Decline(ctx context.Context, id string) error {
	return m.DeclineFrom(ctx, DeclineIn{ID: id})
}

// DeclineIn is a press on Not now. In the window (place "" or "window") the
// id is enough. On a card it also needs the draft's hash and the card's
// one-time value, so an AI that knows a draft id cannot set it aside.
type DeclineIn struct {
	ID    string `json:"id"`
	Place string `json:"place,omitempty"`
	Hash  string `json:"hash,omitempty"`
	Token string `json:"token,omitempty"`
}

// DeclineFrom drops a pending action for a press on Not now at in.Place.
func (m *Manager) DeclineFrom(ctx context.Context, in DeclineIn) error {
	id, place := in.ID, in.Place
	if place == "" {
		place = PlaceWindow
	}
	if !validPlace(place) {
		return fmt.Errorf("invalid place %q", place)
	}
	client := m.clientOf(ctx)
	m.mu.Lock()
	ex := m.sweepLocked()
	p := m.pending[id]
	if p == nil {
		why := m.ended[id]
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		if why != nil {
			return why
		}
		return ErrNoAction
	}
	if place == PlaceCard {
		if err := m.cardDeclineLocked(ctx, p, in); err != nil {
			dropped := false
			if errors.Is(err, ErrStale) || errors.Is(err, ErrNotOpened) {
				p.bad++
				if dropped = p.bad >= MaxBadPresses; dropped {
					delete(m.pending, id)
					m.endLocked(id, ErrDropped)
				}
			}
			m.mu.Unlock()
			m.auditExpired(ctx, ex)
			f := actionFields(p.act)
			f["reason"], f["place"] = err.Error(), place
			if client != "" {
				f["client"] = client
			}
			_ = m.audit(ctx, AuditRefused, f)
			if dropped {
				clear(p.file)
				df := actionFields(p.act)
				df["reason"] = "too many presses with a wrong value"
				_ = m.audit(ctx, AuditDropped, df)
			}
			return err
		}
	}
	delete(m.pending, id)
	m.endLocked(id, ErrDeclined)
	now := m.now()
	paused := false
	if p.act.Kind == KindSend { // only declined drafts pause new drafts
		paused = m.countDeclineLocked(now)
	}
	m.mu.Unlock()
	m.auditExpired(ctx, ex)

	clear(p.file)
	df := actionFields(p.act)
	df["place"] = place
	if client != "" {
		df["client"] = client
	}
	_ = m.audit(ctx, AuditDeclined, df)
	if paused {
		_ = m.audit(ctx, AuditPaused, map[string]any{"until": now.Add(DeclinePause).Unix()})
	}
	if p.act.Kind == KindSend {
		m.settleRestored(ctx) // a draft Send now made again goes back to its schedule
	}
	return nil
}

// newToken makes a one-time value: 32 random bytes, base64url.
func newToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// Open hands a view the exact content of a pending action, its hash and a
// new one-time value. Each view that opens it gets its own value; at most
// MaxViews are kept, the oldest dropped first. An owner action opens only
// for the window. The value is never written to the audit table or a log.
func (m *Manager) Open(ctx context.Context, id, place string) (*View, error) {
	if !validPlace(place) {
		return nil, fmt.Errorf("invalid place %q", place)
	}
	tok, err := newToken()
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	ex := m.sweepLocked()
	p := m.pending[id]
	if p == nil && place == PlaceWindow {
		// a draft the person changed since: the window, which can open every
		// pending draft, gets the newest revision (its id differs)
		p = m.followLocked(id)
	}
	if p == nil {
		why := m.ended[id]
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		if why != nil {
			return nil, why
		}
		return nil, ErrNoAction
	}
	// a send-later action is opened by its prepare only, for the view that asked
	if p.act.Kind != KindSend && place != PlaceWindow || p.fromCard || p.act.Kind == KindSendLater {
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return nil, ErrWrongPlace
	}
	if place == PlaceCard && !m.cardOn(ctx) {
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return nil, ErrCardOff
	}
	p.tokens = addToken(p.tokens, viewToken{value: tok, place: place})
	v := m.view(p)
	m.mu.Unlock()
	m.auditExpired(ctx, ex)
	m.addReadable(ctx, &v)
	v.Token = tok
	return &v, nil
}

// addToken keeps tok and at most MaxViews values per place, dropping the
// oldest of tok's place first: a window that opens a draft again and again
// over its 24 hours never pushes out the value a card in the chat holds.
func addToken(ts []viewToken, tok viewToken) []viewToken {
	ts = append(ts, tok)
	n := 0
	for _, t := range ts {
		if t.place == tok.place {
			n++
		}
	}
	for i := 0; n > MaxViews && i < len(ts); {
		if ts[i].place == tok.place {
			ts = slices.Delete(ts, i, i+1)
			n--
			continue
		}
		i++
	}
	return ts
}

// Press is one press on Send (or on a confirmation in the window): the
// action, the hash of what the view showed, the one-time value the view got
// when it opened it, and where it was pressed. A press on a card also names
// what the card showed (Shown), which must be the draft's exact content.
type Press struct {
	ID    string `json:"id"`
	Hash  string `json:"hash"`
	Token string `json:"token"`
	Place string `json:"place"`
	Shown *Shown `json:"shown,omitempty"`
	// At is, for a press on a send-later action, the moment the view showed
	// (Unix seconds); it must be the hashed send_at.
	At int64 `json:"at,omitempty"`
}

// Outcome is the result of a press.
type Outcome struct {
	Action string `json:"action"`
	Kind   Kind   `json:"kind"`
	State  string `json:"state"` // sent, not_sent, unknown, done, failed, scheduled
	Detail string `json:"detail,omitempty"`
	MsgID  string `json:"msg_id,omitempty"`
	At     int64  `json:"at,omitempty"` // scheduled: the moment it goes out
	// Way: a message sent later, how it goes out (native.go): "whatsapp"
	// (WhatsApp's own scheduling; the computer can be off) or "clock"
	Way string `json:"way,omitempty"`
}

// Approve carries out a pending action once, for a press that names it
// exactly. The checks and taking the action out of the pending set happen
// under one lock, so of two presses at once (two views) only one acts. For a
// draft with tags the lock is given up while the member list is read, so what
// can change meanwhile is checked again after it.
func (m *Manager) Approve(ctx context.Context, in Press) (*Outcome, error) {
	client := m.clientOf(ctx)
	refuse := func(err error, f map[string]any) (*Outcome, error) {
		if f == nil {
			f = map[string]any{"action": in.ID}
		}
		f["reason"], f["place"] = err.Error(), in.Place
		if client != "" {
			f["client"] = client
		}
		_ = m.audit(ctx, AuditRefused, f)
		return nil, err
	}
	// "chat" only with a value InChatSend made for its own press, "noask"
	// only with one NoAskSend made, "chat_later" only with one InChatSchedule
	// made
	if !validPlace(in.Place) && in.Place != PlaceChat && in.Place != PlaceNoAsk && in.Place != PlaceChatLater {
		return refuse(fmt.Errorf("invalid place"), nil)
	}
	// scheduled after Claude's question: the switch and the client checked
	// again at the press (switched off meanwhile: nothing is stored)
	if in.Place == PlaceChatLater {
		if err := m.inChatGate(ctx); err != nil {
			return refuse(err, nil)
		}
	}
	// without asking: the switch, the client, a list and reading not paused,
	// checked again at the press (switched off meanwhile: nothing is sent)
	if in.Place == PlaceNoAsk {
		if err := m.noAskPressOK(ctx); err != nil {
			return refuse(err, nil)
		}
	}
	// an update is about to close Halyard: no new press, so the setup never
	// ends the daemon in the middle of one
	if !m.enter() {
		return refuse(ErrUpdating, nil)
	}
	defer m.leave()
	m.mu.Lock()
	ex := m.sweepLocked()
	p := m.pending[in.ID]
	if p == nil {
		why := m.ended[in.ID]
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		if why == nil {
			why = ErrNoAction
		}
		return refuse(why, nil)
	}
	if p.act.Kind == KindSend {
		// a draft Send now made again: its stored schedule learns the outcome
		// (schedule.go), after every lock here is let go
		defer m.settleRestored(ctx)
	}
	// an owner action only in the window; the chooser card's own widening
	// only at place "card" (cardchats.go)
	// a send-later action like a draft, in the window or on a card, or after
	// Claude's question (place "chat_later", schedule_whatsapp_message), never
	// from the chat's send tools; place "chat_later" for nothing else
	later := p.act.Kind == KindSendLater
	if p.fromCard != (in.Place == PlaceCard && p.act.Kind == KindWiden) || p.act.Kind != KindSend && !later && !p.fromCard && in.Place != PlaceWindow ||
		later && !validPlace(in.Place) && in.Place != PlaceChatLater || in.Place == PlaceChatLater && !later {
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return refuse(ErrWrongPlace, actionFields(p.act))
	}
	if in.Place == PlaceCard && !m.cardOn(ctx) {
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		return refuse(ErrCardOff, actionFields(p.act))
	}
	hashOK := subtle.ConstantTimeCompare([]byte(in.Hash), []byte(p.hash)) == 1
	tokOK := p.hasToken(in.Token, in.Place)
	// the chooser card's list was checked against what it showed (cardchats.go)
	shownOK := in.Place != PlaceCard || p.fromCard || checkShown(p, in.Shown)
	if !hashOK || !tokOK || !shownOK {
		err := ErrStale
		switch {
		case !hashOK:
		case !tokOK:
			err = ErrNotOpened
		default:
			err = ErrShownChanged
		}
		p.bad++
		dropped := p.bad >= MaxBadPresses
		if dropped {
			delete(m.pending, in.ID)
			m.endLocked(in.ID, ErrDropped)
		}
		m.mu.Unlock()
		m.auditExpired(ctx, ex)
		out, rerr := refuse(err, actionFields(p.act))
		if dropped {
			clear(p.file)
			f := actionFields(p.act)
			f["reason"] = "too many presses with a wrong value"
			_ = m.audit(ctx, AuditDropped, f)
		}
		return out, rerr
	}
	if later {
		// the moment is part of what the view showed and of the hash; it must
		// still be to come, and the draft must still wait
		var err error
		switch {
		case in.At != p.sendAt || in.At != laterAt(p.act):
			err = ErrScheduleShown
		case m.now().Unix() >= p.sendAt:
			err = ErrScheduleTooClose
		default:
			err = m.takeDraftLocked(p)
		}
		if err != nil {
			m.mu.Unlock()
			m.auditExpired(ctx, ex)
			return refuse(err, actionFields(p.act))
		}
	}
	if ids := splitMentions(p.act.Field("mentions")); p.act.Kind == KindSend && len(ids) > 0 {
		// Tagged people must still be in the group. The list is asked of
		// WhatsApp without the lock; the draft is then looked up again, so of
		// two presses at once only one goes on.
		m.mu.Unlock()
		merr := m.stillMembers(context.WithoutCancel(ctx), p.act.Field("recipient"), ids)
		m.mu.Lock()
		ex = append(ex, m.sweepLocked()...)
		if m.pending[in.ID] != p {
			why := m.ended[in.ID]
			m.mu.Unlock()
			m.auditExpired(ctx, ex)
			if why == nil {
				why = ErrNoAction
			}
			return refuse(why, nil)
		}
		switch {
		case in.Place == PlaceCard && !m.cardOn(ctx):
			m.mu.Unlock()
			m.auditExpired(ctx, ex)
			return refuse(ErrCardOff, actionFields(p.act))
		case !p.hasToken(in.Token, in.Place):
			m.mu.Unlock()
			m.auditExpired(ctx, ex)
			return refuse(ErrNotOpened, actionFields(p.act))
		case errors.Is(merr, ErrMemberLeft):
			delete(m.pending, in.ID) // it can never be sent as approved
			m.endLocked(in.ID, ErrMemberLeft)
			m.mu.Unlock()
			m.auditExpired(ctx, ex)
			clear(p.file)
			f := actionFields(p.act)
			f["reason"], f["place"] = ErrMemberLeft.Error(), in.Place
			_ = m.audit(ctx, AuditDropped, f)
			return nil, ErrMemberLeft
		case merr != nil:
			m.mu.Unlock() // the draft waits on; a later press checks again
			m.auditExpired(ctx, ex)
			return refuse(merr, actionFields(p.act))
		}
	}
	delete(m.pending, in.ID) // used: no second press can find it
	m.endLocked(in.ID, ErrUsed)
	m.mu.Unlock()
	m.auditExpired(ctx, ex)
	defer clear(p.file)

	wctx := context.WithoutCancel(ctx)
	// A draft waits long: the chat may have been taken off the list since.
	if (p.act.Kind == KindSend || later) && p.onList && m.o.OnList != nil {
		if on, err := m.o.OnList(wctx, p.act.Field("recipient")); err != nil || !on {
			m.mu.Lock()
			m.endLocked(in.ID, ErrChatRemoved)
			if p.from != nil { // its draft could not be sent either
				m.endLocked(p.from.act.ID, ErrChatRemoved)
			}
			m.mu.Unlock()
			if p.from != nil {
				clear(p.from.file)
				df := actionFields(p.from.act)
				df["reason"], df["place"] = ErrChatRemoved.Error(), in.Place
				_ = m.audit(wctx, AuditDropped, df)
			}
			f := actionFields(p.act)
			f["reason"], f["place"] = ErrChatRemoved.Error(), in.Place
			_ = m.audit(wctx, AuditDropped, f)
			return nil, ErrChatRemoved
		}
	}
	// Record the press durably before acting, with where it came from and
	// the AI client of the calling connection (for a card: the client that
	// showed it). If that fails, nothing is done.
	f := actionFields(p.act)
	f["place"] = in.Place
	if client != "" {
		f["client"] = client
	}
	if (in.Place == PlaceChat || in.Place == PlaceNoAsk || in.Place == PlaceChatLater) && p.chat != nil {
		f["chat_to"] = p.chat.To // what the question showed, for the window's list
	}
	if err := m.audit(wctx, AuditAccepted, f); err != nil {
		m.giveBack(p)
		return nil, fmt.Errorf("not done: the press could not be recorded: %w", err)
	}
	ok, err := newApproved(p.act, p.file)
	if err != nil {
		m.giveBack(p)
		f := actionFields(p.act)
		f["reason"] = err.Error()
		_ = m.audit(wctx, AuditFailed, f)
		return nil, err
	}
	switch p.act.Kind {
	case KindSend:
		if in.Place == PlaceNoAsk {
			// without asking: the switch once more, as the last thing before
			// the send (the lock was let go above, and waiting for another
			// send lets time pass too)
			return m.executeSendGated(wctx, p, ok, m.noAskPressOK), nil
		}
		if in.Place == PlaceChat {
			// after Claude's question: the switch and the client once more,
			// as for sending without asking (a tagged group's member lookup
			// above lets time pass)
			return m.executeSendGated(wctx, p, ok, m.inChatGate), nil
		}
		return m.executeSend(wctx, p, ok), nil
	case KindSendLater:
		return m.executeSchedule(wctx, p, ok, in.Place, in.Token, client), nil
	case KindReadingVisible:
		return m.executeVisible(wctx, p, ok), nil
	case KindCodesShown:
		return m.executeCodesShown(wctx, p, ok), nil
	case KindNoAsk:
		return m.executeNoAsk(wctx, p, ok), nil
	case KindWiden, KindResume:
		if m.o.Policy != nil {
			return m.executePolicy(wctx, p, ok), nil
		}
		return m.executeOther(wctx, p, ok), nil
	default:
		return m.executeOther(wctx, p, ok), nil
	}
}

// hasToken reports, in constant time per value, whether a view at place got
// tok: a value handed to the window does not press on a card, nor the other
// way round.
func (p *pending) hasToken(tok, place string) bool {
	found := 0
	for _, t := range p.tokens {
		if t.place == place {
			found |= subtle.ConstantTimeCompare([]byte(tok), []byte(t.value))
		}
	}
	return tok != "" && found == 1
}

// clientOf is the AI client of the calling pipe connection ("" not known).
func (m *Manager) clientOf(ctx context.Context) string {
	if m.o.Client == nil {
		return ""
	}
	return m.o.Client(ctx)
}

func (m *Manager) executeSend(ctx context.Context, p *pending, ok *Approved) *Outcome {
	return m.executeSendGated(ctx, p, ok, nil)
}

// executeSendGated is executeSend; gate, when not nil, is checked with the
// send lock held, right before the message is handed to WhatsApp. If it
// refuses, nothing is sent and the press ends as not sent.
func (m *Manager) executeSendGated(ctx context.Context, p *pending, ok *Approved, gate func(context.Context) error) *Outcome {
	m.sendMu.Lock()
	defer m.sendMu.Unlock()
	out := &Outcome{Action: p.act.ID, Kind: KindSend}
	f := actionFields(p.act)
	if gate != nil {
		if err := gate(ctx); err != nil {
			out.State, out.Detail = "not_sent", m.noAskErr(err)
			f["reason"] = err.Error()
			_ = m.audit(ctx, AuditNotSent, f)
			return out
		}
	}
	s := m.o.Sender()
	if s == nil {
		out.State, out.Detail = "not_sent", notConnected
		f["reason"] = out.Detail
		_ = m.audit(ctx, AuditNotSent, f)
		return out
	}
	sctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	rc, err := s.SendApproved(sctx, ok)
	if err != nil {
		if errors.Is(err, ErrNotSent) {
			out.State, out.Detail = "not_sent", "not sent: "+err.Error()
			f["reason"] = err.Error()
			_ = m.audit(ctx, AuditNotSent, f)
			return out
		}
		out.State = "unknown"
		out.Detail = "the outcome is unknown: the message may or may not have arrived; it is not retried automatically"
		f["reason"] = err.Error()
		_ = m.audit(ctx, AuditUnknown, f)
		return out
	}
	out.State, out.MsgID = "sent", rc.MsgID
	f["msg_id"] = rc.MsgID
	m.recordSent(ctx, p, rc, f)
	m.remember(p)
	// Only now, after WhatsApp confirmed the send: the chat's unread messages
	// up to the hashed newest one. Marking happens later and can never turn
	// this outcome into a failure or a resend.
	if m.o.Marks != nil {
		if gs := m.sendMarks(ctx, p); len(gs) > 0 {
			m.o.Marks(gs)
		}
	}
	return out
}

// recordSent writes the "send.sent" outcome and keeps the sent message in the
// archive, in one transaction (BUGS_FOUND 4): WhatsApp does not echo a
// device's own messages back to it, so a crash between two separate writes
// lost the archive copy for good. A crash before the commit leaves the
// action accepted without an outcome, which Recover closes as "unknown". If
// the archive copy cannot be written (a full disk, for example), the outcome
// is still recorded on its own: the message did leave.
func (m *Manager) recordSent(ctx context.Context, p *pending, rc Receipt, f map[string]any) {
	ctx = context.WithoutCancel(ctx)
	a := p.act
	ts := rc.TS
	if ts.IsZero() {
		ts = m.now()
	}
	msg := &archive.Message{ChatJID: a.Field("recipient"), MsgID: rc.MsgID, SenderJID: a.Field("sender"), FromMe: true, TS: ts,
		Kind: "text", Body: a.Field("text"), Source: "sent"}
	if a.Field("file_sha256") != "" {
		mime := a.Field("file_mime")
		switch {
		case strings.HasPrefix(mime, "image/"):
			msg.Kind = "image"
		case strings.HasPrefix(mime, "video/"):
			msg.Kind = "video"
		case mime == draft.MIMEVoice:
			msg.Kind = "voice"
		case draft.IsAudio(mime):
			msg.Kind = "audio"
		default:
			msg.Kind = "document"
		}
		msg.MediaMime, msg.MediaName = mime, a.Field("file_name")
		msg.MediaSize, _ = strconv.ParseInt(a.Field("file_size"), 10, 64)
	}
	err := func() error {
		tx, err := m.o.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := m.auditTo(ctx, tx, AuditSent, f); err != nil {
			return err
		}
		if _, _, err := archive.InsertMessage(ctx, tx, msg); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if err != nil {
		m.o.Logf("record sent message: %v", err)
		_ = m.audit(ctx, AuditSent, f)
	}
}

func (m *Manager) executeOther(ctx context.Context, p *pending, ok *Approved) *Outcome {
	out := &Outcome{Action: p.act.ID, Kind: p.act.Kind}
	f := actionFields(p.act)
	fn := m.o.Exec[p.act.Kind]
	var err error
	if fn == nil {
		err = ErrKindNotAvailable
	} else {
		err = fn(ctx, ok)
	}
	if err != nil {
		out.State, out.Detail = "failed", err.Error()
		f["reason"] = err.Error()
		_ = m.audit(ctx, AuditFailed, f)
		return out
	}
	out.State = "done"
	_ = m.audit(ctx, AuditDone, f)
	return out
}

// ---------- views ----------

// View is one pending action as a view shows it. Text fields are exact; the
// *_visible fields show invisible and direction-changing characters as
// <U+XXXX> and are what a view displays. FilePath is what halyard-mcp
// reported and is not hashed; the hashed file is name, MIME, size and
// SHA-256. Hash is H of the action; a press sends it back. Token, the
// one-time value, is only in the answer of Open (and of an owner request,
// which opens the action for the window that asked).
type View struct {
	ID         string `json:"id"`
	Kind       Kind   `json:"kind"`
	Summary    string `json:"summary"`
	CreatedAt  int64  `json:"created_at"`
	Expires    int64  `json:"expires"`
	Hash       string `json:"hash"`
	Token      string `json:"token,omitempty"`
	Revision   int    `json:"revision,omitempty"` // drafts: 1, 2, ... (2 and later replaced an earlier one)
	Replaces   string `json:"replaces,omitempty"` // drafts: the id of the draft this revision replaced
	Sender     string `json:"sender,omitempty"`
	Recipient  string `json:"recipient,omitempty"`
	Name       string `json:"name,omitempty"`
	NameSource string `json:"name_source,omitempty"`
	ChatType   string `json:"chat_type,omitempty"`
	FirstSend  bool   `json:"first_send,omitempty"` // never written to this chat before: warn
	// MarkReadCount is how many unread messages of this chat are marked read
	// once WhatsApp confirms the send (hashed; later arrivals stay unread).
	// 0: nothing is marked and a view shows no line.
	MarkReadCount int `json:"mark_read_count,omitempty"`
	// MarkReadTotal is how many were unread in total when the draft was made.
	// When it is larger than MarkReadCount, only the newest MarkReadCount are
	// marked and a view says that the older ones stay unread.
	MarkReadTotal int               `json:"mark_read_total,omitempty"`
	Text          string            `json:"text,omitempty"`
	TextVisible   string            `json:"text_visible,omitempty"`
	HasHidden     bool              `json:"has_hidden_characters,omitempty"` // in text, name, file name or path
	ManyJoiners   bool              `json:"many_joiners,omitempty"`          // in text or file name (draft.ManyJoiners)
	NameVisible   string            `json:"name_visible,omitempty"`
	FileNameVis   string            `json:"file_name_visible,omitempty"`
	FilePathVis   string            `json:"file_path_visible,omitempty"`
	FileName      string            `json:"file_name,omitempty"`
	FilePath      string            `json:"file_path,omitempty"`
	FileMIME      string            `json:"file_mime,omitempty"`
	FileSize      int64             `json:"file_size,omitempty"`
	FileSHA256    string            `json:"file_sha256,omitempty"`
	Fields        map[string]string `json:"fields,omitempty"` // other kinds: the hashed fields
	// PolicyDiff is, for a widening, what it adds and removes (derived from
	// the hashed fields; the window shows it).
	PolicyDiff *policy.Diff `json:"policy_diff,omitempty"`
	// Plain context for a send, never hashed (docs/APP_SHELL.md): whether
	// the AI can read the chat now (absent: not known), the AI client that
	// drafted it (untrusted text), and a person recipient's phone number.
	Readable        *bool  `json:"readable,omitempty"`
	Client          string `json:"client,omitempty"`
	RecipientNumber string `json:"recipient_number,omitempty"`
	// Tags: the members the message notifies (their ids are hashed; names
	// and numbers are plain context), whether it notifies everyone
	// (hashed), the group's size when the draft was made (0: not known),
	// and the "@words" of the text that stay plain text and notify nobody.
	Mentions     []MentionView `json:"mentions,omitempty"`
	MentionAll   bool          `json:"mention_all,omitempty"`
	GroupMembers int           `json:"group_members,omitempty"`
	PlainAt      []string      `json:"plain_at,omitempty"`
	// An audio file: its length, and whether it goes as a voice message.
	AudioSeconds int  `json:"audio_seconds,omitempty"`
	Voice        bool `json:"voice,omitempty"`
	// Own: the recipient is the account's own chat (messages to yourself),
	// from the account's id; the window and the card say "You (your own
	// chat)" beside the number. Plain context, never hashed.
	Own bool `json:"own,omitempty"`
	// A person's changes (edit.go). ShownText is the text as the reader
	// sees it (each tag as "@" and the name): what a view edits. Editable:
	// the text can be changed (not for voice and audio). EditedBy is the
	// place of the person's change that made this revision ("" the AI made
	// it); Edited, whether the text differs from the AI's (a view offers
	// Undo); AIRevision, the revision the AI made last. DroppedMentions and
	// DroppedAll are the AI's tags the person's changes no longer notify.
	ShownText       string        `json:"shown_text,omitempty"`
	Editable        bool          `json:"editable,omitempty"`
	EditedBy        string        `json:"edited_by,omitempty"`
	Edited          bool          `json:"edited,omitempty"`
	AIRevision      int           `json:"ai_revision,omitempty"`
	DroppedMentions []MentionView `json:"dropped_mentions,omitempty"`
	DroppedAll      bool          `json:"dropped_all,omitempty"`
	// A send-later action (schedule.go): the moment it goes out (Unix
	// seconds, hashed) and that moment in the computer's time zone now.
	SendAt int64      `json:"send_at,omitempty"`
	Local  *LocalTime `json:"local,omitempty"`
	// Way: how a send-later action goes out (hashed; native.go):
	// "whatsapp" (WhatsApp's own scheduling: the computer can be off) or
	// "clock" (Halyard's clock: the computer must be on then)
	Way string `json:"way,omitempty"`
	// A draft the person wants later (DraftIn.SuggestedTime): Later, and the
	// AI's suggested moment while it is still far enough ahead; it only fills
	// a view's picker and is named as the AI's suggestion
	Later   bool        `json:"later,omitempty"`
	Suggest *ResolvedAt `json:"suggest,omitempty"`
	// how the assistant's answer names the recipient (ownNaming)
	ai ownNaming
}

// ownNaming is how an answer for the assistant names a draft's recipient
// when it is the account's own chat. The marking says "your own chat
// (messages to yourself)"; the id is left out only for a draft the
// assistant asked for with to "me" while the own chat is not readable, so
// such an answer tells the assistant no number it did not have. A draft to
// the own number written out, to a chat the assistant cannot read, is
// answered as before, unmarked: the marking would tell it whose number that
// is.
type ownNaming struct {
	mark, noID bool
}

func namingFor(own, toMe, readable bool) ownNaming {
	return ownNaming{mark: own && (readable || toMe), noID: own && toMe && !readable}
}

// isMe reports whether the assistant's to is "me": the account's own chat,
// whatever a contact is called.
func isMe(to string) bool { return policy.Fold(strings.TrimSpace(to)) == "me" }

// ownChat reports whether rc is the account's own chat: its id is the
// account's phone-number id, or its phone number is the account's (a chat
// known by the account's private id).
func ownChat(account string, rc Recipient) bool {
	if account == "" || rc.ChatType != "person" {
		return false
	}
	if rc.JID == account {
		return true
	}
	user, server, ok := strings.Cut(account, "@")
	if !ok || server != "s.whatsapp.net" || rc.Number == "" {
		return false
	}
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, rc.Number)
	return digits == user
}

func (m *Manager) view(p *pending) View {
	a := p.act
	v := View{ID: a.ID, Kind: a.Kind, Summary: p.summary, Expires: a.Expires.Unix(), Hash: p.hash,
		CreatedAt: a.Expires.Add(-lifetime(a.Kind)).Unix()}
	if v.Hash == "" {
		v.Hash, _ = a.HashHex()
	}
	if a.Kind == KindSendLater {
		// what it sends, as a draft shows it, and the moment
		v.SendAt, v.CreatedAt = p.sendAt, p.made.Unix()
		l := Local(time.Unix(p.sendAt, 0), m.zone())
		v.Local = &l
		v.Way = laterWay(a)
	}
	if a.Kind == KindSend || a.Kind == KindSendLater {
		v.Revision, v.Replaces = p.revision, p.replaces
		v.Sender, v.Recipient, v.Text = a.Field("sender"), a.Field("recipient"), a.Field("text")
		v.Name, v.NameSource, v.ChatType, v.FirstSend = p.rcpt.Name, p.rcpt.NameSource, p.rcpt.ChatType, !p.rcpt.WrittenBefore
		v.Client, v.RecipientNumber = p.client, p.rcpt.Number
		v.Own, v.ai = p.own, namingFor(p.own, p.toMe, p.onList)
		v.MarkReadCount, _ = strconv.Atoi(a.Field("mark_read_count"))
		if v.MarkReadCount > 0 {
			v.MarkReadTotal = max(p.unreadTotal, v.MarkReadCount)
		}
		var h1, h2, h3, h4 bool
		v.TextVisible, h1 = Visible(v.Text)
		v.NameVisible, h2 = Visible(v.Name)
		if a.Field("file_sha256") != "" {
			v.FileName, v.FilePath, v.FileMIME, v.FileSHA256 = a.Field("file_name"), p.filePath, a.Field("file_mime"), a.Field("file_sha256")
			v.FileNameVis, h3 = Visible(v.FileName)
			v.FilePathVis, h4 = Visible(v.FilePath)
			v.FileSize, _ = strconv.ParseInt(a.Field("file_size"), 10, 64)
		}
		v.Mentions, v.MentionAll, v.PlainAt = slices.Clone(p.mentions), a.Field("mention_all") == "1", slices.Clone(p.plainAt)
		if len(v.Mentions) > 0 || v.MentionAll {
			v.GroupMembers = p.members
		}
		for _, mv := range v.Mentions {
			if _, h := Visible(mv.Name); h {
				h2 = true
			}
		}
		v.AudioSeconds, v.Voice = p.audio.Seconds, p.audio.Voice
		v.HasHidden = h1 || h2 || h3 || h4
		v.ShownText = ShownText(v.Text, v.Mentions)
		v.Editable = !draft.IsAudio(v.FileMIME) && a.Kind == KindSend // a new text ends a schedule: Send now, then edit
		v.EditedBy, v.Edited, v.AIRevision = p.editedBy, p.edited, p.aiRevision
		v.DroppedMentions, v.DroppedAll = p.dropped()
		if a.Kind == KindSend && p.later {
			v.Later = true
			if p.suggestAt > 0 && p.suggestAt >= m.now().Add(ScheduleMinAhead).Unix() {
				v.Suggest = &ResolvedAt{At: p.suggestAt, Local: Local(time.Unix(p.suggestAt, 0), m.zone())}
			}
		}
		v.ManyJoiners = draft.ManyJoiners(v.Text) || (v.FileName != "" && draft.ManyJoiners(v.FileName))
		return v
	}
	v.Fields = map[string]string{}
	for i, n := range fieldNames[a.Kind] {
		v.Fields[n] = a.Fields[i]
	}
	v.PolicyDiff = p.diff
	return v
}

func (m *Manager) addReadable(ctx context.Context, v *View) {
	if m.o.Readable != nil && v.Kind == KindSend {
		if ok, err := m.o.Readable(ctx, v.Recipient); err == nil {
			v.Readable = &ok
		}
	}
}

// List returns the pending actions, oldest first, without one-time values:
// a view that will show one opens it with Open.
func (m *Manager) List(ctx context.Context) []View {
	m.Sweep(ctx)
	m.mu.Lock()
	var out []View
	for _, p := range m.pending {
		if p.fromCard || p.act.Kind == KindSendLater { // pressed by the call that made it, at once; or waits for its prepare's view
			continue
		}
		out = append(out, m.view(p))
	}
	m.mu.Unlock()
	for i := range out {
		m.addReadable(ctx, &out[i])
	}
	slices.SortStableFunc(out, func(a, b View) int {
		if a.CreatedAt != b.CreatedAt {
			return int(a.CreatedAt - b.CreatedAt)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// File returns a copy of a pending draft's frozen file (for the preview).
func (m *Manager) File(id string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.pending[id]
	if p == nil || p.act.Kind != KindSend || len(p.file) == 0 {
		return nil, ErrNoAction
	}
	return append([]byte{}, p.file...), nil
}

// DraftState describes one draft for the assistant: no names, no text, no
// one-time value.
type DraftState struct {
	ID        string `json:"id"`
	State     string `json:"state"` // waiting, sent, not_sent, unknown, declined, expired, dropped, replaced
	Recipient string `json:"recipient,omitempty"`
	Expires   int64  `json:"expires,omitempty"`
	Detail    string `json:"detail,omitempty"`
	// Place is where Send or Not now was pressed ("window" or "card"; ""
	// not known), so an old card can say that the draft ended elsewhere.
	Place string `json:"place,omitempty"`
	// Changed: the person changed the draft's text in Halyard (the
	// assistant is told so, never the new text). Current is the revision
	// that stands for ID now when the person's changes made a new one; the
	// state is that revision's.
	Changed bool   `json:"changed_by_person,omitempty"`
	Current string `json:"current,omitempty"`
	// Schedule: the person scheduled this draft with Send later; the id of
	// the stored schedule that stands for it now, its moment, and the state
	// is that schedule's (scheduled, sending, sent, missed, ...).
	Schedule string `json:"schedule,omitempty"`
	SendAt   int64  `json:"send_at,omitempty"`
	// Way: how the stored schedule goes out (native.go), "whatsapp" or
	// "clock"
	Way string `json:"way,omitempty"`
	// how wa_draft_status names the recipient (ownNaming), and a
	// schedule's moment in the computer's time zone now
	ai    ownNaming
	local LocalTime
}

var auditState = map[string]string{AuditDeclined: "declined", AuditExpired: "expired", AuditDropped: "dropped", AuditReplaced: "replaced",
	AuditSent: "sent", AuditNotSent: "not_sent", AuditUnknown: "unknown", AuditAccepted: "approved, sending", AuditCreated: "dropped",
	AuditDone: "done", AuditFailed: "failed", AuditActionUnknown: "unknown"}

// Status reports the state of drafts by id (the assistant's view). An id
// whose draft the person changed answers with the revision that stands for
// it now (DraftState.Current).
func (m *Manager) Status(ctx context.Context, ids []string) []DraftState {
	m.Sweep(ctx)
	var out []DraftState
	m.mu.Lock()
	waiting := map[string]*pending{}
	for id, p := range m.pending {
		waiting[id] = p
	}
	next := map[string]string{}
	for id, l := range m.edits {
		next[id] = l.next
	}
	m.mu.Unlock()
	if len(ids) == 0 {
		for id, p := range waiting {
			if p.act.Kind == KindSend {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		// and the drafts scheduled with Send later that still wait, for their
		// moment or for the person (missed, stopped, ...)
		ids = append(ids, m.scheduledDrafts(ctx, ids)...)
	}
	var rows map[string]*auditDraft
	for _, id := range ids {
		cur := id
		for range maxEnded {
			if waiting[cur] != nil {
				break
			}
			if n, ok := next[cur]; ok {
				cur = n
				continue
			}
			if rows == nil {
				rows = m.auditDrafts(ctx)
			}
			if r := rows[cur]; r != nil && r.editedTo != "" {
				cur = r.editedTo
				continue
			}
			break
		}
		if p := waiting[cur]; p != nil && p.act.Kind == KindSend {
			st := DraftState{ID: id, State: "waiting", Recipient: p.act.Field("recipient"), Expires: p.act.Expires.Unix(),
				ai: namingFor(p.own, p.toMe, p.onList), Changed: p.edited}
			if cur != id {
				st.Current = cur
			}
			out = append(out, st)
			continue
		}
		if rows == nil {
			rows = m.auditDrafts(ctx)
		}
		st := DraftState{ID: id, State: "unknown id"}
		toMe := false
		if r := rows[cur]; r != nil {
			st.State, st.Recipient, st.Detail, st.Place, st.Changed = r.state, r.recipient, r.detail, r.place, r.edited
			toMe = r.toMe
			if r.schedule != "" { // scheduled with Send later: the schedule's state now
				ss := m.ScheduleStateOf(ctx, r.schedule)
				st.Schedule, st.SendAt, st.Detail, st.local, st.Way = r.schedule, ss.SendAt, "", ss.Local, ss.Way
				if ss.Current != "" {
					st.Schedule = ss.Current
				}
				if ss.State != "unknown id" {
					st.State, st.Place = ss.State, ss.Place
				}
			}
			if cur != id {
				st.Current = cur
			}
		}
		// the own chat by its number, by its private id, or because the draft was made to "me"
		if st.Recipient != "" && (toMe || st.Recipient == m.o.Account() || st.Recipient == m.ownLID(ctx)) {
			// an ended draft to the own chat: readable is as of now
			readable := false
			if m.o.OnList != nil {
				readable, _ = m.o.OnList(ctx, st.Recipient)
			}
			st.ai = namingFor(true, toMe, readable)
		}
		out = append(out, st)
	}
	return out
}

// auditDraft is what the audit table says about one draft.
type auditDraft struct {
	state, recipient, detail, place string
	toMe, edited                    bool
	// editedTo: the draft ended because the person changed it, and this
	// revision followed
	editedTo string
	// schedule: the person scheduled it with Send later (schedule.go)
	schedule string
}

// auditDrafts reads the audit rows of every draft once.
func (m *Manager) auditDrafts(ctx context.Context) map[string]*auditDraft {
	out := map[string]*auditDraft{}
	rows, err := m.o.DB.QueryContext(ctx, `SELECT kind, COALESCE(detail,'') FROM audit WHERE kind LIKE 'action.%' OR kind LIKE 'send.%' OR kind = ? ORDER BY id`, AuditAccepted)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var kind, detail string
		if rows.Scan(&kind, &detail) != nil {
			continue
		}
		var f map[string]any
		if json.Unmarshal([]byte(detail), &f) != nil || f["kind"] != string(KindSend) {
			continue
		}
		id, _ := f["action"].(string)
		if id == "" {
			continue
		}
		r := out[id]
		if r == nil {
			r = &auditDraft{}
			out[id] = r
		}
		r.state = auditState[kind]
		r.recipient, _ = f["recipient"].(string)
		if b, _ := f["to_me"].(bool); b {
			r.toMe = true
		}
		r.detail, r.editedTo, r.schedule = "", "", ""
		if pl, _ := f["place"].(string); pl != "" && (kind == AuditAccepted || kind == AuditDeclined) {
			r.place = pl
		}
		by, _ := f["by"].(string)
		switch kind {
		case AuditCreated:
			r.edited, _ = f["edited"].(bool)
		case AuditUnknown:
			r.detail = "the message may or may not have arrived; it is not retried"
		case AuditReplaced:
			if sc, _ := f["scheduled"].(string); sc != "" {
				r.state, r.schedule = "scheduled", sc
				if pl, _ := f["by"].(string); pl != "" {
					r.place = pl
				}
				break
			}
			if rb, _ := f["replaced_by"].(string); rb != "" {
				if by == PlaceCard || by == PlaceWindow {
					r.editedTo = rb
				} else {
					r.detail = "replaced by " + rb
				}
			}
		}
	}
	return out
}

// ownLID is the linked account's private id, "" when none is known.
func (m *Manager) ownLID(ctx context.Context) string {
	var v string
	_ = m.o.DB.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'paired_lid'`).Scan(&v)
	return v
}

// Visible shows invisible, format and direction-changing characters as
// <U+XXXX> and reports whether there were any. It is the rule every view
// uses (draft.Boxed: the window and the Send card draw a box exactly where
// this writes <U+XXXX>); line breaks, tabs and the characters that only
// shape emoji, flags and joined scripts stay as they are.
func Visible(s string) (string, bool) {
	var b strings.Builder
	hidden := false
	rs := []rune(s)
	for i, r := range rs {
		if draft.Boxed(rs, i) {
			hidden = true
			fmt.Fprintf(&b, "<U+%04X>", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String(), hidden
}
