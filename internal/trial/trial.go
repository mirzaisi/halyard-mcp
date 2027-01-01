// Package trial runs a daemon with the fake WhatsApp client, made-up data
// and a random store key in a file of its temporary folder (no keychain). It
// is wired exactly like the real daemon (internal/wire). The window's bridge
// tests, the end-to-end test and the owner's trial (cmd/halyard-trial) use
// it. It never connects to WhatsApp: linking is the fake's made-up code and
// sending is recorded by the fake. It is never part of a release build.
package trial

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"go.mau.fi/whatsmeow/types"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/daemon"
	"halyard/internal/ipc"
	"halyard/internal/paths"
	"halyard/internal/seal"
	"halyard/internal/waclient"
	"halyard/internal/waclient/fake"
	"halyard/internal/wire"
	"halyard/test/seed"
)

// PairCode is the made-up code the fake offers while not linked.
const PairCode = "2@made-up-pairing-code-for-tests,AAAA,BBBB,CCCC"

// MethodSent answers how many messages the fake client was asked to send
// (tests and the trial only; the real daemon has no such method).
const MethodSent = "test.sent"

// Options for one run.
type Options struct {
	Paths   paths.Paths
	Version string
	// Unpaired starts as a computer that is not linked: the fake hands out
	// PairCode. With LinkAfter, it then links by itself after that long
	// (as a phone scanning it) and the made-up chats arrive; without it the
	// session stays open until it ends.
	Unpaired  bool
	LinkAfter time.Duration
	// StopFile ends the run when it appears; MaxRun ends it in any case.
	StopFile string
	MaxRun   time.Duration
}

// Run returns the process exit code the real daemon would use: 2 setup, 3
// store, 6 pipe taken, 0 done.
func Run(o Options) int {
	p := o.Paths
	if err := p.MkdirAll(); err != nil {
		return 2
	}
	lg, err := daemon.NewLogger(p.Logs)
	if err != nil {
		return 2
	}
	release, err := daemon.SingleInstance(p.InstanceID, p.LockFile)
	if err != nil {
		return 0 // another run serves this folder
	}
	defer release()
	// The store key lives in a file of the temporary folder, so a restarted
	// run opens the same store. The real daemon keeps it in the keychain.
	keyFile := filepath.Join(p.Home, "test-key")
	key, err := os.ReadFile(keyFile)
	if err != nil || len(key) != 32 {
		key = make([]byte, 32)
		_, _ = rand.Read(key)
		if err := os.WriteFile(keyFile, key, 0o600); err != nil {
			return 2
		}
	}
	db, err := archive.Open(p.Store, key, true)
	if err != nil {
		return 3
	}
	defer db.Close()
	vault, err := seal.New(key)
	if err != nil {
		return 3
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	paired := archive.GetMeta(ctx, db.Read, "paired_as") != ""
	if !o.Unpaired && !paired {
		if err := seed.Fill(ctx, db, vault, p.Media); err != nil {
			return 3
		}
		paired = true
	}
	own, _ := types.ParseJID(seed.Own)
	cli := fake.New(own, types.NewJID("10000000000100", types.HiddenUserServer))
	cli.Members = seed.GroupMembers()
	// after a Disconnect in the window the fake hands out a code as well
	cli.QR, cli.QRHold, cli.PairAs = []waclient.QRItem{{Event: "code", Code: PairCode, Timeout: time.Minute}}, true, own
	if !paired {
		cli.QRHold = false
		cli.PN, cli.LID, cli.LoggedIn, cli.Connected = types.EmptyJID, types.EmptyJID, false, false
		cli.QR = []waclient.QRItem{{Event: "code", Code: PairCode, Timeout: time.Minute}}
		cli.PairAs = own
		if o.LinkAfter > 0 {
			cli.QR = append(cli.QR, waclient.QRItem{Event: "success"})
			cli.QRStep = o.LinkAfter
			go seedAfterLink(ctx, cli, db, vault, p.Media)
		} else {
			cli.QRHold = true
		}
	}
	cc := &config.Cached{Path: p.Config}
	d := daemon.New(p, cc, db, lg, vault, func(context.Context, *config.Config) (waclient.Client, error) { return cli, nil })
	ps := approval.NewPolicyStore(db)
	d.Rules, d.ListSet = ps.Rules, ps.ListSet

	wo := wire.Options{Version: o.Version,
		Extra: func(ctx context.Context, method string, _ json.RawMessage) (ipc.Response, bool) {
			if method == MethodSent {
				return ipc.Response{Text: strconv.Itoa(cli.SentCount())}, true
			}
			return ipc.Response{}, false
		}}
	stop, _, err := wire.Serve(ctx, d, ps, p, wo)
	if err != nil {
		return 6
	}
	defer stop()
	go func() {
		end := time.Now().Add(o.MaxRun)
		for o.MaxRun == 0 || time.Now().Before(end) {
			if o.StopFile != "" {
				if _, err := os.Stat(o.StopFile); err == nil {
					break
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		cancel()
	}()
	d.Run(ctx)
	return 0
}

// seedAfterLink fills the made-up chats once the fake has linked, as the
// phone's history would arrive.
func seedAfterLink(ctx context.Context, cli *fake.Client, db *archive.DB, v *seal.Vault, media string) {
	for ctx.Err() == nil {
		if cli.IsLoggedIn() {
			_ = seed.Fill(ctx, db, v, media)
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}
