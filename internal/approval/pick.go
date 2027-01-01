package approval

// Choosing a file on the Send card (docs/DESIGN.md "Files"; halyard-mcp's
// pick.go). wa_draft_message with choose_file makes no draft yet: the card
// shows the recipient and text with "Choose file", and its press opens the
// system's file dialog in halyard-mcp, which then makes the draft.
//
// An AI app may start halyard-mcp more than once and send the card's calls
// to another process than the one that answered the model (Claude Desktop
// does). So the daemon, not a halyard-mcp process, holds each choice: what
// the draft will hold besides the file, its client, its age and its state.
// Any process can start the dialog (pick.start), which then opens in that
// process, and any can answer the card's questions (pick.state). The
// process that showed the dialog says how it ended (pick.end); a draft made
// from the chosen file is kept as that process's card result, so every
// process answers with the same one.
//
// Rules:
//   - one dialog at a time, across every process and AI client;
//   - a choice belongs to the AI client named on the connection that made
//     it; another client's connection is told it is gone;
//   - a choice is made only when a draft could be: not while new drafts are
//     paused, nor while MaxPending drafts wait;
//   - the card switch is respected: while it is off for the asking client,
//     a choice cannot start and its questions are answered card_off;
//   - the dialog's process holds a lease: when its pipe connection closes
//     (the process ended) or the lease runs out, the choice is idle again
//     and its card can choose again;
//   - the choice's id goes to halyard-mcp, which puts it only into a
//     result's _meta (never into what the model reads).
//
// Choices live in memory only, like drafts: a restart of the daemon ends
// them (the card then says it can no longer choose a file).

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"
	"unicode/utf8"

	"halyard/internal/ipc"
)

// Limits of choosing a file on a card; this program's own: a card older than
// PickLife asks the AI to start again.
const (
	PickMax  = 8                // choices kept at once per AI client (its oldest that is not open goes)
	PickLife = 30 * time.Minute // a card can choose for this long
	// pickResultMax bounds the card data a process keeps for a done choice
	// (a picture preview is at most a few hundred KB)
	pickResultMax = 2 << 20
)

// pickLease is how long a dialog may stay open without its process saying
// how it ended. halyard-mcp closes its dialog after 10 minutes; a choice
// still open after this is idle again. Tests lower it.
var pickLease = 12 * time.Minute

// PickDraft is what the draft will hold besides the file, as the AI gave it
// (draft.create checks it when the draft is made).
type PickDraft struct {
	To          string   `json:"to"`
	Text        string   `json:"text,omitempty"`
	Replaces    string   `json:"replaces,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	TagEveryone bool     `json:"tag_everyone,omitempty"`
}

// PickResult is the card result a process made from the chosen file: the
// assistant's text and the card's data (_meta), kept as given.
type PickResult struct {
	Text string          `json:"text"`
	Meta json.RawMessage `json:"meta"`
}

// PickAnswer is the answer to pick.start and pick.state. Outcome is one of
// start (this caller opens the dialog: Lease and Draft are set), open (a
// dialog is shown), done (Result is set), idle, cancelled or refused (the
// card can choose again; Detail says why), busy (another dialog is open),
// gone (no such choice for this client, or too old) and card_off.
type PickAnswer struct {
	Outcome string      `json:"outcome"`
	Detail  string      `json:"detail,omitempty"`
	Lease   string      `json:"lease,omitempty"`
	Draft   *PickDraft  `json:"draft,omitempty"`
	Result  *PickResult `json:"result,omitempty"`
}

// PickEndIn is how a dialog ended: Outcome done (with Result), cancelled or
// refused (with Detail, in the person's language).
type PickEndIn struct {
	ID      string      `json:"id"`
	Lease   string      `json:"lease"`
	Outcome string      `json:"outcome"`
	Detail  string      `json:"detail,omitempty"`
	Result  *PickResult `json:"result,omitempty"`
}

type pickIDIn struct {
	ID string `json:"id"`
}

type pickChoice struct {
	draft  PickDraft
	client string // the AI client of the connection that made it
	made   time.Time
	seq    uint64 // the order made in (the oldest goes first)
	state  string // "idle", "open" or "done"
	lease  string // the open dialog's value (kept after it was lost, so a late end still counts)
	opened time.Time
	last   PickAnswer // idle after a dialog: how it ended
	result *PickResult
}

// picks are the choices; open is the id of the one whose dialog is shown.
type picks struct {
	mu   sync.Mutex
	m    map[string]*pickChoice
	open string
	seq  uint64
}

var (
	errPickBad = errors.New("invalid choice")
)

// PickNew keeps a new choice for the asking client and returns its id.
func (m *Manager) PickNew(ctx context.Context, d PickDraft) (string, error) {
	if !m.cardOn(ctx) {
		return "", ErrCardOff
	}
	// a draft could not be made now (the phone was never linked, or it was
	// logged out): the AI hears why before the card asks for a file
	if err := m.sendingOff(); err != nil {
		return "", err
	}
	if d.To == "" || !utf8.ValidString(d.Text) || len(d.Text) > MaxTextBytes || len(d.Tags) > MaxTags || len(d.To) > 1024 || len(d.Replaces) > 256 {
		return "", errPickBad
	}
	// the draft limits hold before the card asks for a file, with
	// draft.create's errors: while new drafts are paused (T5) or 3 wait, the
	// person is not asked to choose one (a replacement takes its old
	// draft's slot, and one that names no waiting draft is refused, as in
	// addPending)
	if err := m.pickRoom(ctx, d.Replaces); err != nil {
		return "", err
	}
	id, err := newToken()
	if err != nil {
		return "", err
	}
	now := m.now()
	client := m.clientOf(ctx)
	k := &m.pk
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		k.m = map[string]*pickChoice{}
	}
	m.pickSweepLocked(now)
	// PickMax per AI client: a new choice evicts only the asking client's
	// oldest one that is not open, never another client's
	n, oldest := 0, ""
	for id, p := range k.m {
		if p.client != client {
			continue
		}
		n++
		if p.state != "open" && (oldest == "" || p.seq < k.m[oldest].seq) {
			oldest = id
		}
	}
	if n >= PickMax && oldest != "" {
		delete(k.m, oldest)
	}
	k.seq++
	k.m[id] = &pickChoice{draft: d, client: client, made: now, seq: k.seq, state: "idle"}
	return id, nil
}

// pickRoom is nil when the assistant could make a new draft now, with
// addPending's checks in its order: a draft named by replaces must wait (or
// be followed by the revision the person made) and not be changed by the
// person; new drafts are not paused; and fewer than MaxPending wait unless
// this one replaces one.
func (m *Manager) pickRoom(ctx context.Context, replaces string) error {
	m.mu.Lock()
	ex := m.sweepLocked()
	var old *pending
	var err error
	if replaces != "" {
		old = m.pending[replaces]
		if old == nil {
			old = m.followLocked(replaces)
		}
		switch {
		case old == nil || old.act.Kind != KindSend:
			err = ErrNoReplaced
		case old.edited:
			err = ErrChangedByPerson
		}
	}
	switch {
	case err != nil:
	case m.now().Before(m.pausedUntil):
		err = ErrPaused
	case old == nil && m.countPendingLocked(KindSend, 0) >= MaxPending:
		err = ErrTooManyPending
	}
	m.mu.Unlock()
	m.auditExpired(ctx, ex)
	return err
}

// pickSweepLocked forgets old choices and frees a dialog whose lease ran out
// (k.mu held).
func (m *Manager) pickSweepLocked(now time.Time) {
	k := &m.pk
	for id, p := range k.m {
		if p.state == "open" && now.Sub(p.opened) > pickLease {
			m.pickLostLocked(id, p)
		}
		if p.state != "open" && now.Sub(p.made) > PickLife {
			delete(k.m, id)
		}
	}
}

// pickLostLocked makes an open choice idle again: its dialog's process
// ended, or never said how the dialog ended. The card can choose again.
func (m *Manager) pickLostLocked(id string, p *pickChoice) {
	p.state, p.last = "idle", PickAnswer{Outcome: "cancelled"}
	if m.pk.open == id {
		m.pk.open = ""
	}
}

// pickFor is the asking client's choice id, nil when there is none (or it is
// too old). k.mu held.
func (m *Manager) pickFor(ctx context.Context, id string) *pickChoice {
	p := m.pk.m[id]
	if p == nil || p.client != m.clientOf(ctx) {
		return nil
	}
	return p
}

// PickStart opens the dialog for a choice, once: the caller gets start with
// a lease and the draft, and shows the dialog. A choice already open or done
// answers as PickState does.
func (m *Manager) PickStart(ctx context.Context, id string) PickAnswer {
	return m.pick(ctx, id, true)
}

// PickState says how a choice stands.
func (m *Manager) PickState(ctx context.Context, id string) PickAnswer {
	return m.pick(ctx, id, false)
}

func (m *Manager) pick(ctx context.Context, id string, start bool) PickAnswer {
	on := m.cardOn(ctx)
	lease := ""
	if start {
		var err error
		if lease, err = newToken(); err != nil {
			return PickAnswer{Outcome: "refused", Detail: err.Error()}
		}
	}
	k := &m.pk
	k.mu.Lock()
	defer k.mu.Unlock()
	m.pickSweepLocked(m.now())
	p := m.pickFor(ctx, id)
	switch {
	case p == nil:
		return PickAnswer{Outcome: "gone"}
	case !on:
		return PickAnswer{Outcome: "card_off"}
	case p.state == "done":
		return PickAnswer{Outcome: "done", Result: p.result}
	case p.state == "open":
		return PickAnswer{Outcome: "open"}
	case !start:
		a := p.last
		if a.Outcome == "" {
			a.Outcome = "idle"
		}
		return a
	case k.open != "":
		return PickAnswer{Outcome: "busy"}
	}
	conn := ipc.ConnID(ctx)
	p.state, p.lease, p.opened, p.last = "open", lease, m.now(), PickAnswer{}
	k.open = id
	// the dialog's process ended: the card can choose again at once
	if conn != 0 && !ipc.OnClose(ctx, func() { m.pickClosed(id, lease) }) {
		m.pickLostLocked(id, p)
		return PickAnswer{Outcome: "cancelled"}
	}
	d := p.draft
	return PickAnswer{Outcome: "start", Lease: lease, Draft: &d}
}

// pickClosed runs when the connection that started a dialog closed.
func (m *Manager) pickClosed(id, lease string) {
	k := &m.pk
	k.mu.Lock()
	defer k.mu.Unlock()
	if p := k.m[id]; p != nil && p.state == "open" && p.lease == lease {
		m.pickLostLocked(id, p)
	}
}

// PickEnd records how a dialog ended. Only the lease of the latest start
// counts; an end for a choice another dialog took over since is ignored
// (its draft, if any, waits in Halyard's window).
func (m *Manager) PickEnd(ctx context.Context, in PickEndIn) (PickAnswer, error) {
	switch in.Outcome {
	case "done":
		if in.Result == nil || len(in.Result.Meta) == 0 || len(in.Result.Meta)+len(in.Result.Text) > pickResultMax || !json.Valid(in.Result.Meta) {
			return PickAnswer{}, errPickBad
		}
	case "cancelled", "refused":
		if len(in.Detail) > 4096 {
			return PickAnswer{}, errPickBad
		}
	default:
		return PickAnswer{}, errPickBad
	}
	k := &m.pk
	k.mu.Lock()
	defer k.mu.Unlock()
	p := m.pickFor(ctx, in.ID)
	if p == nil || in.Lease == "" || p.lease != in.Lease || p.state == "done" {
		return PickAnswer{Outcome: "gone"}, nil
	}
	if k.open == in.ID {
		k.open = ""
	}
	if in.Outcome == "done" {
		p.state, p.result = "done", in.Result
		return PickAnswer{Outcome: "done"}, nil
	}
	p.state, p.last = "idle", PickAnswer{Outcome: in.Outcome, Detail: in.Detail}
	return p.last, nil
}
