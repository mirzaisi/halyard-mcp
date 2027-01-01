package daemon

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types/events"

	"halyard/internal/archive"
	"halyard/internal/tools"
)

// How the daemon reacts to WhatsApp refusing the account or the connection.

// SameFailureLimit is how many identical unknown connect failures in a row
// end the automatic tries. The person starts the daemon again to try once
// more (the window's Start button, or a new sign-in with start at login).
const SameFailureLimit = 3

// BlockedPairWait is how long after a lock or ban a new pairing session is
// refused. Linking a banned or locked account again adds login attempts and
// fails anyway; after this the person may try once the account is restored.
const BlockedPairWait = 24 * time.Hour

const metaBlock = "account_block" // "<state> <RFC 3339 time>", empty when none

var errBlocked = errors.New("WhatsApp has locked or banned this account, so linking again is not offered now; open WhatsApp on the phone first")

// loggedOut handles events.LoggedOut by its reason.
func (r *runner) loggedOut(ctx context.Context, reason events.ConnectFailureReason) {
	d := r.d
	d.noteUnlinked(ctx)
	switch reason {
	case events.ConnectFailureMainDeviceGone: // 403, LOCKED in WhatsApp Web
		d.block(ctx, tools.StateLocked)
		d.SetState(tools.StateLocked, "WhatsApp has locked this account (403) and removed this linked device. Open WhatsApp on the phone and follow what it says. Do not link again until the phone works normally.")
		r.fail(&fatalWait{reason: "account locked (403)", wait: BlockedPairWait})
	case events.ConnectFailureUnknownLogout: // 406, BANNED in WhatsApp Web
		d.block(ctx, tools.StateBanned)
		d.SetState(tools.StateBanned, "WhatsApp has banned this account (406) and removed this linked device. Open WhatsApp on the phone: it says what can be done. Linking again would fail.")
		r.fail(&fatalWait{reason: "account banned (406)", wait: BlockedPairWait})
	default: // 401 (device removed) and anything else
		d.SetState(tools.StateLoggedOut, "The phone removed this linked device. To link again, open the Halyard app on this computer.")
		r.fail(&fatalWait{reason: "logged out", wait: 24 * time.Hour, pairable: true})
	}
}

// noteUnlinked tells d.Unlinked at once that this device is not linked (or
// was linked anew), so what depends on the link (sending without asking)
// ends then, not only when someone next asks.
func (d *Daemon) noteUnlinked(ctx context.Context) {
	if d.Unlinked != nil {
		d.Unlinked(context.WithoutCancel(ctx))
	}
}

func (d *Daemon) block(ctx context.Context, state string) {
	_ = archive.SetMeta(ctx, d.DB, metaBlock, state+" "+d.Now().UTC().Format(time.RFC3339))
}

// blocked returns the lock or ban state in force, and whether a new
// pairing session is still refused.
func (d *Daemon) blocked(ctx context.Context) (state string, refusePair bool) {
	v := archive.GetMeta(ctx, d.DB, metaBlock)
	if v == "" {
		return "", false
	}
	st, at, _ := strings.Cut(v, " ")
	t, err := time.Parse(time.RFC3339, at)
	return st, err != nil || d.Now().Before(t.Add(BlockedPairWait))
}

// unblock clears a lock or ban after a successful new pairing.
func (d *Daemon) unblock(ctx context.Context) {
	if archive.GetMeta(ctx, d.DB, metaBlock) != "" {
		_ = archive.SetMeta(ctx, d.DB, metaBlock, "")
	}
}

// connectFailure counts an unknown connect failure and returns what the
// supervisor should do with it.
func (d *Daemon) connectFailure(code int, msg string) error {
	d.mu.Lock()
	if d.failCode == code {
		d.failCount++
	} else {
		d.failCode, d.failCount = code, 1
	}
	n := d.failCount
	d.mu.Unlock()
	if n >= SameFailureLimit {
		d.SetState(tools.StateConnectStopped, fmt.Sprintf("WhatsApp refused the connection %d times in a row with code %d %s. Halyard stopped trying; start it again from the Halyard app to try once more.", n, code, msg))
		return &fatalWait{reason: "connect failure " + strconv.Itoa(code) + " " + strconv.Itoa(n) + " times in a row; not trying again", stop: true}
	}
	d.SetState(tools.StateConnectFailure, fmt.Sprintf("%d %s", code, msg))
	return fmt.Errorf("connect failure %d: %s", code, msg)
}

// connectedOK resets the failure count after the library reported a login.
func (d *Daemon) connectedOK(ctx context.Context) {
	d.mu.Lock()
	d.failCode, d.failCount = 0, 0
	d.mu.Unlock()
}
