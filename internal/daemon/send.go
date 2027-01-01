package daemon

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"go.mau.fi/whatsmeow/types"

	"halyard/internal/waclient"

	"halyard/internal/approval"
)

// Sender returns the connected client for an approved send, or nil.
func (d *Daemon) Sender() approval.Sender {
	d.mu.Lock()
	r := d.run
	d.mu.Unlock()
	if r == nil || !r.cli.IsConnected() || !r.cli.IsLoggedIn() {
		return nil
	}
	return r.cli
}

// GroupMembers asks WhatsApp for one group's current members, for the tags
// of a draft. It needs the connection; it sends nothing to the group.
func (d *Daemon) GroupMembers(ctx context.Context, group string) ([]waclient.Participant, error) {
	d.mu.Lock()
	r := d.run
	d.mu.Unlock()
	if r == nil || !r.online() {
		return nil, errors.New("WhatsApp is not connected")
	}
	j, err := types.ParseJID(group)
	if err != nil || j.Server != types.GroupServer {
		return nil, errors.New("not a group")
	}
	return r.cli.GroupMembers(ctx, j)
}

// Account returns the linked phone-number JID ("" when never paired, or
// when the stored one cannot be read).
func (d *Daemon) Account() string {
	a, _ := d.AccountRead()
	return a
}

// AccountRead is Account with the error of a stored account that could not
// be read ("" and nil when never paired): Send later's clock must not take
// a read error for an unlinked device.
func (d *Daemon) AccountRead() (string, error) {
	d.mu.Lock()
	r := d.run
	d.mu.Unlock()
	if r != nil {
		if pn, _ := r.cli.OwnID(); !pn.IsEmpty() {
			return pn.String(), nil
		}
	}
	var v sql.NullString
	err := d.DB.Read.QueryRowContext(context.Background(), `SELECT value FROM meta WHERE key = 'paired_as'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v.String, err
}

// Disconnect unlinks this device after an approved disconnect. The archive
// is kept; the phone shows the device as removed.
func (d *Daemon) Disconnect(ctx context.Context, p *approval.Approved) error {
	d.mu.Lock()
	r := d.run
	d.mu.Unlock()
	if r == nil || !r.cli.IsConnected() {
		return errors.New("WhatsApp is not connected; nothing was changed")
	}
	if err := r.cli.LogoutApproved(ctx, p); err != nil {
		return err
	}
	d.noteUnlinked(ctx)
	d.SetState("logged_out", "Unlinked from the app. The archive is kept.")
	// The library reports its own logout in no event. Without this the run
	// would hold on to the old client for 15 minutes, and a new link asked
	// for in the window would get no code until then.
	r.fail(&fatalWait{reason: "unlinked from the app; waiting for a pairing session", wait: 24 * time.Hour, pairable: true})
	return nil
}
