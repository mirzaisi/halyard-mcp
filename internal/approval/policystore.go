package approval

// The readable-chat list and the pause state (docs/DESIGN.md, "Reading
// policy" and "Decided: policy store"). They live in the encrypted store, in
// the append-only read_policy table; the newest row is in force.
//
//   - Narrowing the list and pausing act at once.
//   - Widening the list and resuming need a press in Halyard's window on the
//     exact change (KindWiden: account, hash of the list in force, new list;
//     KindResume: account, the pause being ended); a widening of the chats a
//     person chose on a card is pressed at place "card" (cardchats.go). They
//     are carried out here, from an *Approved, and nowhere else. First setup
//     is no exception. (Grants from Claude Code's question: inchat.go.)
//   - Anything unknown or damaged means nothing is readable.
//   - config.json's old read_policy is never applied; it is only offered as
//     a proposal that needs a press.
//
// Every change is written to the audit table in the same transaction.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"sync"

	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/policy"
)

// Audit kinds of the read policy.
const (
	AuditPolicyNarrowed = "policy.narrowed"
	AuditPolicyWidened  = "policy.widened"
	AuditReadingPaused  = "reading.paused"
	AuditReadingResumed = "reading.resumed"
)

// Change names stored in read_policy.change. "setup" is no longer written
// (first setup has no phase of its own now) but rows of older versions
// carry it and stay valid.
const (
	changeSetup  = "setup"
	changeNarrow = "narrow"
	changeWiden  = "widen"
	changePause  = "pause"
	changeResume = "resume"
)

var knownChange = map[string]bool{changeSetup: true, changeNarrow: true, changeWiden: true, changePause: true, changeResume: true, changeInChat: true}

// Errors of the read policy.
var (
	ErrPolicyDamaged  = errors.New("the readable-chat list in the store is damaged or cannot be read; no chat is readable until it is set again in the Halyard app")
	ErrPolicyChanged  = errors.New("not changed: the readable-chat list or the pause changed after this was requested; request it again")
	ErrAccountChanged = errors.New("not changed: the linked WhatsApp account changed after this was requested")
	ErrNotPaused      = errors.New("reading is not paused")
	ErrNoLegacy       = errors.New("config.json holds no old read list")
	ErrNoPolicyStore  = errors.New("the read policy store is not available")
)

// ReadState is the read policy in force.
type ReadState struct {
	Rules    policy.Rules `json:"rules"`
	SHA256   string       `json:"sha256"` // hash of the stored list text: what a widening names as "before"
	Paused   bool         `json:"paused"`
	PausedAt int64        `json:"paused_at,omitempty"` // Unix milliseconds, unique per pause
	Damaged  bool         `json:"damaged,omitempty"`
	Version  int64        `json:"version"` // read_policy row id; 0: never set
	At       int64        `json:"changed_at,omitempty"`
}

// PolicyStore reads the policy in force for the reader and the archiver.
// Its only writers are the Manager methods below.
type PolicyStore struct {
	db  *archive.DB
	mu  sync.Mutex
	cur *ReadState // newest row, nil: load again
}

// NewPolicyStore opens the read policy of a store.
func NewPolicyStore(db *archive.DB) *PolicyStore { return &PolicyStore{db: db} }

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func emptyState() ReadState {
	e := policy.Empty()
	return ReadState{Rules: e, SHA256: policy.Hash(e)}
}

// loadState reads the newest row. A row that does not check out gives a
// damaged state; a query error is returned (callers treat it as damaged).
func loadState(ctx context.Context, q rowQuerier) (ReadState, error) {
	var id, at, paused, pausedAt int64
	var text, sum, change string
	err := q.QueryRowContext(ctx, `SELECT id, at, rules, rules_sha256, paused, paused_at, change FROM read_policy ORDER BY id DESC LIMIT 1`).
		Scan(&id, &at, &text, &sum, &paused, &pausedAt, &change)
	if errors.Is(err, sql.ErrNoRows) {
		return emptyState(), nil
	}
	if err != nil {
		return ReadState{}, err
	}
	damaged := ReadState{Rules: policy.Empty(), SHA256: policy.HashText(text), Paused: true, Damaged: true, Version: id, At: at}
	r, derr := policy.Decode(text)
	switch {
	case derr != nil, policy.HashText(text) != sum, !knownChange[change],
		paused != 0 && paused != 1, paused == 1 && pausedAt <= 0, paused == 0 && pausedAt != 0:
		return damaged, nil
	}
	return ReadState{Rules: r, SHA256: sum, Paused: paused == 1, PausedAt: pausedAt, Version: id, At: at}, nil
}

// State returns the policy in force. A store error gives a damaged state.
func (s *PolicyStore) State(ctx context.Context) ReadState {
	if s == nil {
		st := emptyState()
		st.Damaged, st.Paused = true, true
		return st
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur != nil {
		return *s.cur
	}
	st, err := loadState(ctx, s.db.Read)
	if err != nil {
		st = emptyState()
		st.Damaged, st.Paused = true, true
		return st // not cached: try again next time
	}
	s.cur = &st
	return st
}

func (s *PolicyStore) invalidate() {
	s.mu.Lock()
	s.cur = nil
	s.mu.Unlock()
}

// Rules returns the list for reading, with the pause applied. A damaged or
// unreadable list is an error: the caller shows nothing. The result is
// shared: callers must not change it.
func (s *PolicyStore) Rules(ctx context.Context) (*policy.Rules, error) {
	st := s.State(ctx)
	if st.Damaged {
		return nil, ErrPolicyDamaged
	}
	r := st.Rules
	r.Paused = st.Paused
	return &r, nil
}

// ListSet reports whether a readable list was ever written and the newest
// row checks out. The archiver keeps everything until then.
func (s *PolicyStore) ListSet(ctx context.Context) bool {
	st := s.State(ctx)
	return !st.Damaged && st.Version > 0
}

func diffFields(cur ReadState, next policy.Rules) map[string]any {
	d := policy.Compare(cur.Rules, next)
	return map[string]any{"before_sha256": cur.SHA256, "after_sha256": policy.Hash(next), "before_damaged": cur.Damaged,
		"mode_before": d.ModeBefore, "mode_after": d.ModeAfter, "allow_added": d.AllowAdded, "allow_removed": d.AllowRemoved,
		"deny_added": d.DenyAdded, "deny_removed": d.DenyRemoved}
}

func (m *Manager) writePolicy(ctx context.Context, tx *sql.Tx, r policy.Rules, paused bool, pausedAt int64, change, action string) error {
	text := policy.Encode(r)
	if text == "" {
		return policy.ErrBadRules
	}
	if !paused {
		pausedAt = 0
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO read_policy (at, rules, rules_sha256, paused, paused_at, change, action) VALUES (?,?,?,?,?,?,?)`,
		m.now().Unix(), text, policy.HashText(text), b2i(paused), pausedAt, change, nullIfEmpty(action))
	return err
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// newPauseTime returns a pause time in Unix milliseconds that is later than
// every earlier one, so a resume names exactly one pause.
func (m *Manager) newPauseTime(ctx context.Context, tx *sql.Tx) int64 {
	var last int64
	_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(paused_at), 0) FROM read_policy`).Scan(&last)
	t := m.now().UnixMilli()
	if t <= last {
		t = last + 1
	}
	return t
}

// carriedPause is the pause state a list change keeps: the current one, or
// paused when the current row is damaged (fail closed).
func (m *Manager) carriedPause(ctx context.Context, tx *sql.Tx, cur ReadState) (bool, int64) {
	if cur.Damaged {
		return true, m.newPauseTime(ctx, tx)
	}
	return cur.Paused, cur.PausedAt
}

// PolicyView is what the window shows about the read policy.
type PolicyView struct {
	ReadState
	// Legacy is an old read_policy found in config.json. It is not applied;
	// adopting it needs a press in the window.
	Legacy      *policy.Rules `json:"legacy,omitempty"`
	LegacyError string        `json:"legacy_error,omitempty"`
}

func (m *Manager) legacy() (*policy.Rules, error) {
	if m.o.Legacy == nil {
		return nil, nil
	}
	return policy.FromLegacy(m.o.Legacy())
}

// PolicyGet reports the policy in force and an old list from config.json
// waiting for a decision.
func (m *Manager) PolicyGet(ctx context.Context) (*PolicyView, error) {
	if m.o.Policy == nil {
		return nil, ErrNoPolicyStore
	}
	st := m.o.Policy.State(ctx)
	v := &PolicyView{ReadState: st}
	lr, err := m.legacy()
	switch {
	case err != nil:
		v.LegacyError = err.Error()
	case lr != nil && (st.Damaged || policy.Encode(*lr) != policy.Encode(st.Rules)):
		v.Legacy = lr
	}
	return v, nil
}

// PolicyResult is the outcome of a change request.
type PolicyResult struct {
	State   string `json:"state"`            // applied, unchanged, needs_approval
	Change  string `json:"change,omitempty"` // narrow, pause, private_on, hiding_on
	Pending *View  `json:"pending,omitempty"`
}

// PolicySet asks for a new list. A change that provably shows nothing new is
// applied at once; anything else becomes a widening action, opened for the
// window that asked, which the person confirms with a press.
func (m *Manager) PolicySet(ctx context.Context, in policy.Rules) (*PolicyResult, error) {
	if m.o.Policy == nil {
		return nil, ErrNoPolicyStore
	}
	next, err := policy.Normalize(in)
	if err != nil {
		return nil, err
	}
	wctx := context.WithoutCancel(ctx)
	tx, err := m.o.DB.BeginTx(wctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	cur, err := loadState(wctx, tx)
	if err != nil {
		return nil, ErrPolicyDamaged
	}
	change, kind := "", ""
	switch {
	case !cur.Damaged && policy.Encode(cur.Rules) == policy.Encode(next):
		return &PolicyResult{State: "unchanged"}, nil
	case !cur.Damaged && policy.Narrows(cur.Rules, next):
		change, kind = changeNarrow, AuditPolicyNarrowed
	default:
		tx.Rollback()
		return m.requestWiden(ctx, cur, next)
	}
	paused, pausedAt := m.carriedPause(wctx, tx, cur)
	if err := m.writePolicy(wctx, tx, next, paused, pausedAt, change, ""); err != nil {
		return nil, err
	}
	if err := m.auditTo(wctx, tx, kind, diffFields(cur, next)); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	m.o.Policy.invalidate()
	return &PolicyResult{State: "applied", Change: change}, nil
}

// PolicyAdoptLegacy turns the old list in config.json into a widening action.
// It is never applied without the person's press.
func (m *Manager) PolicyAdoptLegacy(ctx context.Context) (*PolicyResult, error) {
	if m.o.Policy == nil {
		return nil, ErrNoPolicyStore
	}
	lr, err := m.legacy()
	if err != nil {
		return nil, fmt.Errorf("config.json's old read list cannot be used: %w", err)
	}
	if lr == nil {
		return nil, ErrNoLegacy
	}
	cur := m.o.Policy.State(ctx)
	if !cur.Damaged && policy.Encode(cur.Rules) == policy.Encode(*lr) {
		return &PolicyResult{State: "unchanged"}, nil
	}
	return m.requestWiden(ctx, cur, *lr)
}

func (m *Manager) requestWiden(ctx context.Context, cur ReadState, next policy.Rules) (*PolicyResult, error) {
	d := policy.Compare(cur.Rules, next)
	v, err := m.requestOwner(ctx, KindWiden, "change the readable chats (shows more to the assistant)", &d,
		m.o.Account(), cur.SHA256, policy.Encode(next))
	if err != nil {
		return nil, err
	}
	return &PolicyResult{State: "needs_approval", Pending: v}, nil
}

// PauseReading stops all reading at once. It needs no press.
func (m *Manager) PauseReading(ctx context.Context) (*PolicyResult, error) {
	if m.o.Policy == nil {
		return nil, ErrNoPolicyStore
	}
	wctx := context.WithoutCancel(ctx)
	tx, err := m.o.DB.BeginTx(wctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	cur, err := loadState(wctx, tx)
	if err != nil || cur.Damaged || cur.Paused {
		return &PolicyResult{State: "unchanged"}, nil // nothing is readable already
	}
	at := m.newPauseTime(wctx, tx)
	if err := m.writePolicy(wctx, tx, cur.Rules, true, at, changePause, ""); err != nil {
		return nil, err
	}
	if err := m.auditTo(wctx, tx, AuditReadingPaused, map[string]any{"paused_at": at, "list_sha256": cur.SHA256}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	m.o.Policy.invalidate()
	return &PolicyResult{State: "applied", Change: changePause}, nil
}

// ResumeRequest makes the resume action the person confirms with a press.
func (m *Manager) ResumeRequest(ctx context.Context) (*PolicyResult, error) {
	if m.o.Policy == nil {
		return nil, ErrNoPolicyStore
	}
	cur := m.o.Policy.State(ctx)
	if cur.Damaged {
		return nil, ErrPolicyDamaged
	}
	if !cur.Paused {
		return nil, ErrNotPaused
	}
	v, err := m.requestOwner(ctx, KindResume, "resume reading (the assistant can read the allowed chats again)", nil,
		m.o.Account(), strconv.FormatInt(cur.PausedAt, 10))
	if err != nil {
		return nil, err
	}
	return &PolicyResult{State: "needs_approval", Pending: v}, nil
}

// executePolicy carries out an approved widening or resume: the change, its
// audit entry and the action's "done" are one transaction, so a crash leaves
// either nothing or all of it. A failure is audited only after that
// transaction is closed (the store has one writer connection).
func (m *Manager) executePolicy(ctx context.Context, p *pending, ok *Approved) *Outcome {
	out := &Outcome{Action: p.act.ID, Kind: p.act.Kind}
	f := actionFields(p.act)
	if err := m.applyPolicy(ctx, ok, p.act.Kind, f); err != nil {
		out.State, out.Detail = "failed", err.Error()
		f["reason"] = err.Error()
		_ = m.audit(ctx, AuditFailed, f)
		return out
	}
	m.o.Policy.invalidate()
	out.State = "done"
	return out
}

func (m *Manager) applyPolicy(ctx context.Context, ok *Approved, kind Kind, done map[string]any) error {
	a, err := ok.take(kind)
	if err != nil {
		return err
	}
	if a.Field("account") != m.o.Account() {
		return ErrAccountChanged
	}
	tx, err := m.o.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cur, err := loadState(ctx, tx)
	if err != nil {
		return ErrPolicyDamaged
	}
	switch a.Kind {
	case KindWiden:
		next, err := policy.Decode(a.Field("policy_after"))
		if err != nil {
			return err
		}
		if cur.SHA256 != a.Field("policy_before_sha256") {
			return ErrPolicyChanged
		}
		paused, pausedAt := m.carriedPause(ctx, tx, cur)
		if err := m.writePolicy(ctx, tx, next, paused, pausedAt, changeWiden, a.ID); err != nil {
			return err
		}
		df := diffFields(cur, next)
		df["action"] = a.ID
		if err := m.auditTo(ctx, tx, AuditPolicyWidened, df); err != nil {
			return err
		}
	case KindResume:
		if cur.Damaged || !cur.Paused || strconv.FormatInt(cur.PausedAt, 10) != a.Field("paused_at") {
			return ErrPolicyChanged
		}
		if err := m.writePolicy(ctx, tx, cur.Rules, false, 0, changeResume, a.ID); err != nil {
			return err
		}
		if err := m.auditTo(ctx, tx, AuditReadingResumed, map[string]any{"action": a.ID, "paused_at": cur.PausedAt, "list_sha256": cur.SHA256}); err != nil {
			return err
		}
	default:
		return ErrKindNotAvailable
	}
	if err := m.auditTo(ctx, tx, AuditDone, done); err != nil {
		return err
	}
	return tx.Commit()
}

// LegacyFromConfig adapts a config loader to Options.Legacy.
func LegacyFromConfig(get func() (*config.Config, error)) func() *config.ReadPolicy {
	return func() *config.ReadPolicy {
		c, err := get()
		if err != nil || c == nil {
			return nil
		}
		return c.Legacy
	}
}
