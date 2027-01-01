package daemon

// An unlink is acted on where the daemon notices it (THREAT_MODEL T31):
// sending without asking ends at that moment, not only when the window or a
// Claude Code session next asks for the setting.

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"halyard/internal/approval"
	"halyard/internal/ipc"
	"halyard/internal/waclient"
)

// noAskOnRow switches sending without asking on as its audit row does, and
// wires the daemon's unlink to the approval side as internal/wire does.
func noAskOnRow(t *testing.T, e *env) {
	t.Helper()
	m := approval.New(approval.Options{DB: e.d.DB})
	e.d.Unlinked = m.NoAskUnlinked
	if _, err := e.d.DB.Exec(`INSERT INTO audit (at, kind, detail) VALUES (?, ?, ?)`, t0.Unix(), approval.AuditNoAskOn,
		`{"action":"a1","account":"`+ownPN.String()+`"}`); err != nil {
		t.Fatal(err)
	}
}

// newestNoAsk is the newest switch row, read straight from the audit table
// (nothing that asks for the setting runs in between).
func newestNoAsk(t *testing.T, e *env) string {
	t.Helper()
	var kind, detail string
	if err := e.d.DB.QueryRow(`SELECT kind, COALESCE(detail, '') FROM audit WHERE kind IN (?, ?) ORDER BY id DESC LIMIT 1`,
		approval.AuditNoAskOn, approval.AuditNoAskOff).Scan(&kind, &detail); err != nil {
		t.Fatal(err)
	}
	return kind + " " + detail
}

func TestUnlinkSwitchesNoAskOffAtOnce(t *testing.T) {
	off := approval.AuditNoAskOff + ` {"reason":"` + approval.NoAskNotPaired + `"}`
	// logged out by the phone (401), locked (403), banned (406)
	for _, reason := range []events.ConnectFailureReason{401, events.ConnectFailureMainDeviceGone, events.ConnectFailureUnknownLogout} {
		e := newEnv(t, "")
		noAskOnRow(t, e)
		_ = runUntilReturn(t, e, func() { e.cli.Emit(&events.LoggedOut{Reason: reason}) })
		if got := newestNoAsk(t, e); got != off {
			t.Fatalf("logged out (%d): %s", reason, got)
		}
	}
	// linked anew (another account, or the same one after an unlink the
	// daemon did not see)
	e := newEnv(t, "")
	noAskOnRow(t, e)
	e.cli.PN, e.cli.LoggedIn = types.EmptyJID, false
	_ = e.d.runOnce(context.Background()) // not linked: waits for a pairing session
	e.cli.QR = []waclient.QRItem{{Event: "code", Code: "2@test-code", Timeout: time.Minute}, {Event: "success"}}
	e.cli.PairAs = ownPN
	ctx, cancel := context.WithCancel(context.Background())
	cctx, closeConn := ipc.WithConn(ctx)
	defer closeConn()
	if _, err := e.d.PairBegin(cctx); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.d.runOnce(ctx) }()
	got := ""
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if got = newestNoAsk(t, e); strings.HasPrefix(got, approval.AuditNoAskOff) {
			break
		}
	}
	cancel()
	<-done
	if got != off {
		t.Fatalf("linked anew: %s", got)
	}
}
