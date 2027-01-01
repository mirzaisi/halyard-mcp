package approval

import (
	"testing"
	"time"
)

// While a long write holds the store (the first history, the backlog after a
// night), the settings the window asks for are answered at once: it must not
// look disconnected because it waits for them.
func TestSettingsAreReadDuringALongWrite(t *testing.T) {
	g := ownRig(t)
	g.m.CardGet(ctx()) // cached after the first read
	tx, err := g.db.BeginTx(ctx(), nil)
	if err != nil {
		t.Fatal(err)
	}
	done := time.AfterFunc(4*time.Second, func() { _ = tx.Rollback() })
	defer func() { done.Stop(); _ = tx.Rollback() }()
	start := time.Now()
	if !g.m.PrivacyGet(ctx()).Private || !g.m.HidingGet(ctx()).Hidden {
		t.Error("the defaults are not private and hidden")
	}
	g.m.CardGet(ctx())
	if d := time.Since(start); d > time.Second {
		t.Errorf("reading the settings waited %s for a writer", d)
	}
}
