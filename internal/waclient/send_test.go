package waclient

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"

	"halyard/internal/approval"
)

// Errors whatsmeow returns before the message goes on the wire
// mean "not sent"; only errors after that stay "unknown". Each error is
// built the way the pinned whatsmeow's send.go builds it.
func TestClassifySendError(t *testing.T) {
	pn := types.NewJID("15550101", types.DefaultUserServer)
	cases := []struct {
		name    string
		err     error
		notSent bool
	}{
		{"not connected", whatsmeow.ErrNotConnected, true},
		{"not logged in", whatsmeow.ErrNotLoggedIn, true},
		{"number not on WhatsApp", fmt.Errorf("%w: no LID found for %s from server", whatsmeow.ErrRecipientNotOnWhatsApp, pn), true},
		{"device JID", whatsmeow.ErrRecipientADJID, true},
		{"unknown server", fmt.Errorf("%w %s", whatsmeow.ErrUnknownServer, "example"), true},
		{"broadcast list", whatsmeow.ErrBroadcastListUnsupported, true},
		{"no permission in group", whatsmeow.ErrNoPermissionInGroup, true},
		{"group left (403)", fmt.Errorf("failed to get group members: %w", whatsmeow.ErrNotInGroup), true},
		{"group gone (404)", fmt.Errorf("failed to get group members: %w", whatsmeow.ErrGroupNotFound), true},
		{"group info timed out", fmt.Errorf("failed to get group members: %w", whatsmeow.ErrIQTimedOut), true},
		{"LID lookup", fmt.Errorf("failed to get LID for PN %s: %w", pn, errors.New("database is locked")), true},
		{"user info", fmt.Errorf("failed to get user info for %s to fill LID cache: %w", pn, whatsmeow.ErrIQTimedOut), true},
		{"retry store", fmt.Errorf("failed to add message to retry store: %w", errors.New("disk I/O error")), true},
		{"already not sent", fmt.Errorf("%w: upload failed", approval.ErrNotSent), true},
		// after the node was sent: unknown
		{"answer timed out", whatsmeow.ErrMessageTimedOut, false},
		{"server error code", fmt.Errorf("%w %d", whatsmeow.ErrServerReturnedError, 463), false},
		{"context ended", context.DeadlineExceeded, false},
		{"anything else", fmt.Errorf("failed to send message node: %w", errors.New("broken pipe")), false},
		{"group text inside another error", fmt.Errorf("retry: %w", fmt.Errorf("failed to get group members: %w", whatsmeow.ErrNotInGroup)), true},
	}
	for _, c := range cases {
		got := ClassifySendError(c.err)
		if got == nil {
			t.Fatalf("%s: nil", c.name)
		}
		if errors.Is(got, approval.ErrNotSent) != c.notSent {
			t.Fatalf("%s: %v (not sent: %v, want %v)", c.name, got, !c.notSent, c.notSent)
		}
	}
	if ClassifySendError(nil) != nil {
		t.Fatal("nil error classified")
	}
}
