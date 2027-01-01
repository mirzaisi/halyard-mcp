package main

import (
	"context"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/daemon"
	"halyard/internal/paths"
	"halyard/internal/wire"
)

var errPipeInUse = wire.ErrPipeInUse

// serveIPC starts the owner-only pipe with the one wiring the tests use too
// (internal/wire): read calls go to the reader, draft and approval calls to
// the approval manager, pairing to the daemon. u gets the approval manager,
// which holds presses while an update's setup starts.
func serveIPC(ctx context.Context, d *daemon.Daemon, ps *approval.PolicyStore, p paths.Paths, version string, u *updating, front *wire.Front) (func(), error) {
	// a phone was ever linked here (the mark stays after an unlink): before
	// that the update check does not run by itself
	linked := func() bool { return archive.GetMeta(context.Background(), d.DB, "ever_paired") == "yes" }
	stop, parts, err := wire.Serve(ctx, d, ps, p, withUpdates(ctx, p, d.Log.Infof, wire.Options{Version: version, Front: front}, u, linked))
	if err != nil {
		return nil, err
	}
	u.approvals.Store(parts.Approvals)
	return stop, nil
}
