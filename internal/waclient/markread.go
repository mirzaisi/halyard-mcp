package waclient

import (
	"context"
	"fmt"
	"time"

	"go.mau.fi/whatsmeow/types"

	"halyard/internal/approval"
)

// readReceiptsSetting returns the account's own "read receipts" privacy
// setting ("all" or "none"). It fails when the setting cannot be read.
func readReceiptsSetting(ctx context.Context, r *real) (types.PrivacySetting, error) {
	ps, err := r.cli.TryFetchPrivacySettings(ctx, false)
	if err != nil {
		return "", err
	}
	switch ps.ReadReceipts {
	case types.PrivacySettingAll, types.PrivacySettingNone:
		return ps.ReadReceipts, nil
	}
	return "", fmt.Errorf("unknown read receipts setting %q", ps.ReadReceipts)
}

func markNotSent(f string, a ...any) error {
	return fmt.Errorf("%w: %s", approval.ErrMarkNotSent, fmt.Sprintf(f, a...))
}

// MarkReadGranted sends the one read receipt g allows. It is the only code
// that reaches the library's MarkRead (internal/guard checks that this call
// appears once, inside a function taking *approval.ReadGrant, with no
// receipt type, so never "played").
//
// The account's privacy setting is fetched first: the library's MarkRead
// reads it from the same cache and, if fetching had failed, would send a
// visible "read" (whatsmeow receipt.go:221, privacysettings.go:47). So when
// it cannot be read, nothing is sent. With read receipts "none" the library
// sends "read-self" instead of "read".
func (r *real) MarkReadGranted(ctx context.Context, g *approval.ReadGrant) error {
	p, err := g.Take()
	if err != nil {
		return markNotSent("%v", err)
	}
	if !r.cli.IsConnected() || !r.cli.IsLoggedIn() {
		return markNotSent("not connected")
	}
	if r.cli.Store.ID == nil || r.cli.Store.ID.ToNonAD().String() != p.Account {
		return markNotSent("the grant is for another WhatsApp account")
	}
	chat, err := types.ParseJID(p.Chat)
	if err != nil {
		return markNotSent("invalid chat")
	}
	var sender types.JID
	switch chat.Server {
	case types.DefaultUserServer, types.HiddenUserServer:
	case types.GroupServer:
		if sender, err = types.ParseJID(p.Sender); err != nil || sender.IsEmpty() {
			return markNotSent("a group receipt needs the sender")
		}
	default:
		return markNotSent("this chat never gets read receipts")
	}
	if _, err := readReceiptsSetting(ctx, r); err != nil {
		return markNotSent("the account's read receipts setting could not be read: %v", err)
	}
	ids := make([]types.MessageID, 0, len(p.IDs))
	for _, id := range p.IDs {
		ids = append(ids, types.MessageID(id))
	}
	return r.cli.MarkRead(ctx, ids, time.Now(), chat, sender)
}
