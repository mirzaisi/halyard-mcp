// halyard-daemon owns the WhatsApp session, the encrypted store and the read
// policy. The MCP server (halyard-mcp) reaches it only through the local pipe; it
// never opens the store and never sees the key. See docs/DESIGN.md.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"syscall"
	_ "time/tzdata"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/daemon"
	"halyard/internal/i18n"
	"halyard/internal/keystore"
	"halyard/internal/paths"
	"halyard/internal/seal"
	"halyard/internal/tools"
	"halyard/internal/waclient"
	"halyard/internal/wire"
)

var version = "dev"

// Exit codes: the one list is internal/tools/states.go, which the window
// reads too.
const (
	exitSetup      = tools.ExitSetup
	exitStore      = tools.ExitStore
	exitLegacy     = tools.ExitLegacy
	exitKeychain   = tools.ExitKeychain
	exitKeyMissing = tools.ExitKeyMissing
	exitPipe       = tools.ExitPipe
	exitPipeLost   = tools.ExitPipeLost
	exitUsage      = tools.ExitUsage
)

func main() {
	daemon.LowerCPUPriority()
	p := paths.Resolve()
	if err := p.MkdirAll(); err != nil {
		fmt.Fprintln(os.Stderr, "halyard-daemon:", err)
		os.Exit(exitSetup)
	}
	lg, err := daemon.NewLogger(p.Logs)
	if err != nil {
		fmt.Fprintln(os.Stderr, "halyard-daemon:", err)
		os.Exit(exitSetup)
	}
	crash := filepath.Join(p.Logs, "crash.log")
	daemon.RotateCrashLog(crash) // it never grows for ever
	if f, err := os.OpenFile(crash, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_ = debug.SetCrashOutput(f, debug.CrashOptions{})
	}
	fatal := func(code int, f string, a ...any) {
		msg := fmt.Sprintf(f, a...)
		lg.Errorf("%s", msg)
		fmt.Fprintln(os.Stderr, "halyard-daemon:", msg)
		os.Exit(code)
	}

	if len(os.Args) > 1 {
		fmt.Fprintln(os.Stderr, "usage: halyard-daemon")
		os.Exit(exitUsage)
	}
	release, err := daemon.SingleInstance(p.InstanceID, p.LockFile)
	if err != nil {
		// Another daemon is already running: exit quietly with success so a
		// scheduler's watchdog trigger is a harmless no-op.
		lg.Infof("another instance is running (%v); exiting", err)
		return
	}
	release = sync.OnceFunc(release)
	defer release()
	// the program file, read before an update's setup may rename it
	exe, _ := os.Executable()

	ctx, cancel := context.WithCancel(context.Background())
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() { <-sig; cancel() }()

	// The pipe opens before the store, which can take minutes on a busy
	// disk: meanwhile the window and the AI apps learn that Halyard is
	// starting, not that it is not running. A pipe that broke and could not
	// be opened again ends this program (pipeLost below).
	var pipeLost atomic.Bool
	front, err := wire.Open(p.Pipe, wire.FrontOptions{Version: version, Logf: lg.Warnf,
		Starting: func() string { return i18n.New(config.LanguageOf(p.Config)).T("daemon.starting") },
		Lost: func(err error) {
			lg.Errorf("pipe: %v; Halyard ends and starts again", err)
			pipeLost.Store(true)
			cancel()
		}})
	if err != nil {
		if errors.Is(err, errPipeInUse) {
			// We hold the single-instance lock, so this is not another copy of
			// us: some other process took the pipe name. Stop loudly.
			fatal(exitPipe, "the pipe %s is already taken by another process (not this daemon); refusing to run. Check for a program squatting the name, or set HALYARD_PIPE", p.Pipe)
		}
		fatal(exitSetup, "pipe: %v", err)
	}
	closeFront := sync.OnceFunc(front.Close)
	defer closeFront()

	_, storeErr := os.Stat(p.Store)
	storeExists := storeErr == nil
	if _, err := os.Stat(p.LegacyArchive); err == nil && !storeExists {
		fatal(exitLegacy, "found a plain archive.db from the read-only version in %s. Migration to the encrypted store is not part of this build; nothing was changed. Use a new data folder (HALYARD_HOME) or wait for the migration release.", p.Data)
	}
	key, err := keystore.MasterKeyFor(keystore.OS{}, keystore.Install{IDFile: p.InstallIDFile, LegacyID: p.InstanceID}, storeExists)
	if err != nil {
		code := exitKeychain // the keychain cannot be used at all
		if errors.Is(err, keystore.ErrKeyMissing) {
			code = exitKeyMissing // it works, but this store's key is not in it
		}
		fatal(code, "%v", err)
	}
	db, err := archive.Open(p.Store, key, true)
	if err != nil {
		fatal(exitStore, "open store: %v", err)
	}
	closeDB := sync.OnceFunc(func() { _ = db.Close() })
	defer closeDB()
	// A store with fewer messages than the newest backup was cut short or
	// replaced (archive rows are never deleted): stop before any message is
	// archived into it, so it never goes on as a smaller archive and the
	// backup clean-up never runs (BUGS_FOUND 5).
	if name, live, bk, err := db.Shrunk(context.Background(), p.Backups); err != nil {
		fatal(exitStore, "open store: %v", err)
	} else if name != "" {
		fatal(exitStore, "the store holds %d messages, but the backup %s holds %d: the store file was cut short or replaced. Nothing was changed and the backups are kept. Restore that backup as the store, or, if an older copy was restored on purpose, move the newer backups out of %s first.", live, name, bk, p.Backups)
	}
	vault, err := seal.New(key)
	if err != nil {
		fatal(exitStore, "file key: %v", err)
	}
	clear(key)
	_ = os.RemoveAll(p.Tmp) // decrypted leftovers of an interrupted run
	_ = os.RemoveAll(p.Open)
	_ = p.MkdirAll()

	cc := &config.Cached{Path: p.Config}
	if c, err := cc.Get(); err != nil {
		lg.Errorf("config: %v", err)
	} else if c.Legacy != nil {
		lg.Warnf("config.json holds a read_policy from an older version. It is not applied: the readable chats are kept in the encrypted store. Review it in the Halyard window, where adopting it needs a press.")
	}
	d := daemon.New(p, cc, db, lg, vault, func(ctx context.Context, cfg *config.Config) (waclient.Client, error) {
		return waclient.Open(ctx, waclient.Options{DB: db.Session, Log: lg, DeviceName: cfg.DeviceName, FullHistory: cfg.FullHistory})
	})
	// The readable-chat list and the pause state live in the store; config.json
	// cannot set them (docs/DESIGN.md, "Decided: policy store").
	ps := approval.NewPolicyStore(db)
	if st := ps.State(context.Background()); st.Damaged {
		lg.Errorf("%v", approval.ErrPolicyDamaged)
	}
	d.Rules, d.ListSet = ps.Rules, ps.ListSet

	up := &updating{stop: cancel}
	stopIPC, err := serveIPC(ctx, d, ps, p, version, up, front)
	if err != nil {
		fatal(exitSetup, "pipe: %v", err)
	}
	stopIPC = sync.OnceFunc(stopIPC)
	defer stopIPC()
	d.Run(ctx)
	if pipeLost.Load() {
		// Nothing can reach this program any more. It closes the store and
		// ends with an error code; a new copy is started too, in case the
		// start at sign-in does not restart a program that failed.
		stopIPC()
		closeDB()
		release()
		if exe != "" {
			if err := startAgain(exe); err != nil {
				lg.Errorf("could not start again: %v", err)
			}
		}
		os.Exit(exitPipeLost)
	}
	// an update's setup runs and closes this program: close the store first
	if on, ended := up.setup(); on && exe != "" {
		afterUpdate(lg.Infof, func() { stopIPC(); closeDB() }, ended, release, func() error { return startAgain(exe) })
	}
}
