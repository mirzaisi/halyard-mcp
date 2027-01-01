package approval

// Hiding one-time codes and card numbers from the assistant (docs/DESIGN.md
// "Decided: hiding codes and card numbers"). It is on by default: the reader
// replaces them with a marked placeholder in every tool answer
// (internal/redact). Switching it off needs a press in the window on a
// KindCodesShown action, exactly like switching private reading off;
// switching it back on needs nothing. The setting lives in the append-only
// output_hiding table; no row, a damaged row or another linked account means
// hidden.

import (
	"context"
	"database/sql"
	"errors"
)

// Audit kinds of the hiding setting.
const (
	AuditHidingOff = "hiding.off"
	AuditHidingOn  = "hiding.on"
)

// ErrAlreadyShown means hiding is already off.
var ErrAlreadyShown = errors.New("codes and card numbers are already shown to the assistant")

// Hiding is the setting in force.
type Hiding struct {
	Hidden  bool   `json:"hidden"`            // true: codes and card numbers are hidden from the assistant
	Since   int64  `json:"since,omitempty"`   // Unix seconds of the change in force
	Damaged bool   `json:"damaged,omitempty"` // the stored setting did not check out (treated as hidden)
	Account string `json:"account,omitempty"` // when off: the account it was switched off for
}

// loadHiding reads the newest row. Hidden unless the row says shown, names
// the action that switched it off and the account now linked.
func loadHiding(ctx context.Context, q rowQuerier, account string) Hiding {
	var at, shown int64
	var acc string
	var action sql.NullString
	err := q.QueryRowContext(ctx, `SELECT at, shown, account, action FROM output_hiding ORDER BY id DESC LIMIT 1`).Scan(&at, &shown, &acc, &action)
	if errors.Is(err, sql.ErrNoRows) {
		return Hiding{Hidden: true}
	}
	if err != nil {
		return Hiding{Hidden: true, Damaged: true}
	}
	switch {
	case shown == 0:
		return Hiding{Hidden: true, Since: at}
	case shown != 1 || acc == "" || !action.Valid || action.String == "":
		return Hiding{Hidden: true, Since: at, Damaged: true}
	case acc != account:
		return Hiding{Hidden: true, Since: at} // switched off for another linked account
	}
	return Hiding{Hidden: false, Since: at, Account: acc}
}

// HidingGet returns the setting in force (for the app and the reader).
func (m *Manager) HidingGet(ctx context.Context) Hiding {
	return loadHiding(ctx, m.o.DB.Read, m.o.Account()) // Read: never waits for a long write
}

// HidingOn hides codes and card numbers again. It needs no press: it only
// shows the assistant less.
func (m *Manager) HidingOn(ctx context.Context) (*PolicyResult, error) {
	wctx := context.WithoutCancel(ctx)
	if loadHiding(wctx, m.o.DB, m.o.Account()).Hidden {
		return &PolicyResult{State: "unchanged"}, nil
	}
	tx, err := m.o.DB.BeginTx(wctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(wctx, `INSERT INTO output_hiding (at, shown, account, action) VALUES (?, 0, '', NULL)`, m.now().Unix()); err != nil {
		return nil, err
	}
	if err := m.auditTo(wctx, tx, AuditHidingOn, map[string]any{}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &PolicyResult{State: "applied", Change: "hiding_on"}, nil
}

// HidingOffRequest makes the action the person confirms with a press to show
// codes and card numbers to the assistant.
func (m *Manager) HidingOffRequest(ctx context.Context) (*PolicyResult, error) {
	account := m.o.Account()
	if account == "" {
		return nil, ErrNotPaired
	}
	if !loadHiding(ctx, m.o.DB, account).Hidden {
		return nil, ErrAlreadyShown
	}
	v, err := m.requestOwner(ctx, KindCodesShown,
		"show one-time codes and card numbers to the assistant: from now on, they appear in its answers as they were written", nil, account)
	if err != nil {
		return nil, err
	}
	return &PolicyResult{State: "needs_approval", Pending: v}, nil
}

// executeCodesShown carries out an approved KindCodesShown: the row, its
// audit entry and the action's "done" in one transaction.
func (m *Manager) executeCodesShown(ctx context.Context, p *pending, ok *Approved) *Outcome {
	out := &Outcome{Action: p.act.ID, Kind: p.act.Kind}
	f := actionFields(p.act)
	fail := func(err error) *Outcome {
		out.State, out.Detail = "failed", err.Error()
		f["reason"] = err.Error()
		_ = m.audit(ctx, AuditFailed, f)
		return out
	}
	a, err := ok.take(KindCodesShown)
	if err != nil {
		return fail(err)
	}
	if a.Field("account") == "" || a.Field("account") != m.o.Account() {
		return fail(ErrAccountChanged)
	}
	err = func() error {
		tx, err := m.o.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `INSERT INTO output_hiding (at, shown, account, action) VALUES (?, 1, ?, ?)`, m.now().Unix(), a.Field("account"), a.ID); err != nil {
			return err
		}
		if err := m.auditTo(ctx, tx, AuditHidingOff, map[string]any{"action": a.ID, "account": a.Field("account")}); err != nil {
			return err
		}
		if err := m.auditTo(ctx, tx, AuditDone, f); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if err != nil {
		return fail(err)
	}
	out.State = "done"
	return out
}
