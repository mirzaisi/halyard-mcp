//go:build windows

// The update check's data maker: a daemon wired exactly like halyard-daemon
// (internal/wire) but with the fake WhatsApp client, so a test home gets a
// linked-looking account, drafts that were sent, declined, changed and cut
// short, without any connection. It is built from the source of the version
// under test (test/update copies this folder into that tree), and keeps the
// store key in the OS keychain under the install id of the test home, exactly
// as the real daemon does, so the real programs open the home afterwards.
//
// It never connects to WhatsApp and is never part of a release. It refuses
// to run unless HALYARD_HOME and HALYARD_PIPE are set and the home lies in a
// folder marked as the update check's scratch folder.
//
// Test-only pipe methods besides the daemon's own:
//
//	test.clock {"add_seconds": n}  moves the approval clock forward
//	test.send  {"mode": m}         how the fake answers a send: "ok",
//	                               "refuse" (WhatsApp refused), "hang" (never
//	                               answers: a crash during a send)
//	test.sent                      how many messages the fake sent
//	test.backup {"name": n}        writes a backup copy backups/<n>
//
// It stops when the file "stop" appears in the home.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
	_ "time/tzdata" // as halyard-daemon: config.json names a zone

	"go.mau.fi/whatsmeow/types"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/daemon"
	"halyard/internal/ipc"
	"halyard/internal/keystore"
	"halyard/internal/paths"
	"halyard/internal/seal"
	"halyard/internal/waclient"
	"halyard/internal/waclient/fake"
	"halyard/internal/wire"
	"halyard/test/seed"
)

// ScratchMark is the file that marks the update check's scratch folder
// (the same name as scratchMark in test/update).
const ScratchMark = ".halyard-update-scratch"

type clock struct {
	mu  sync.Mutex
	add time.Duration
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return time.Now().Add(c.add) }

// client is the fake with a switch for how a send ends.
type client struct {
	*fake.Client
	mu   sync.Mutex
	mode string
}

func (c *client) SendApproved(ctx context.Context, p *approval.Approved) (approval.Receipt, error) {
	c.mu.Lock()
	mode := c.mode
	c.mu.Unlock()
	switch mode {
	case "hang":
		<-ctx.Done() // the process is killed meanwhile: accepted, no outcome
		return approval.Receipt{}, ctx.Err()
	case "refuse":
		return approval.Receipt{}, fmt.Errorf("%w: refused by the test", approval.ErrNotSent)
	}
	return c.Client.SendApproved(ctx, p)
}

func main() { os.Exit(run()) }

func inScratch(home string) bool {
	for d := filepath.Clean(home); ; {
		if _, err := os.Stat(filepath.Join(d, ScratchMark)); err == nil {
			return true
		}
		up := filepath.Dir(d)
		if up == d {
			return false
		}
		d = up
	}
}

func run() int {
	home, pipe := os.Getenv("HALYARD_HOME"), os.Getenv("HALYARD_PIPE")
	if home == "" || pipe == "" || !inScratch(home) {
		fmt.Fprintln(os.Stderr, "maker: set HALYARD_HOME (inside the update check's scratch folder) and HALYARD_PIPE")
		return 7
	}
	p := paths.Resolve()
	if err := p.MkdirAll(); err != nil {
		return 2
	}
	lg, err := daemon.NewLogger(p.Logs)
	if err != nil {
		return 2
	}
	release, err := daemon.SingleInstance(p.InstanceID, p.LockFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "maker: another daemon serves this home")
		return 4
	}
	defer release()
	_, serr := os.Stat(p.Store)
	key, err := keystore.MasterKeyFor(keystore.OS{}, keystore.Install{IDFile: p.InstallIDFile, LegacyID: p.InstanceID}, serr == nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "maker: key:", err)
		return 5
	}
	db, err := archive.Open(p.Store, key, true)
	if err != nil {
		fmt.Fprintln(os.Stderr, "maker: store:", err)
		return 3
	}
	defer db.Close()
	vault, err := seal.New(key)
	if err != nil {
		return 3
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if archive.GetMeta(ctx, db.Read, "paired_as") == "" {
		if err := seed.Fill(ctx, db, vault, p.Media); err != nil {
			fmt.Fprintln(os.Stderr, "maker: seed:", err)
			return 3
		}
		if err := fillBulk(ctx, db, vault, p.Media); err != nil {
			fmt.Fprintln(os.Stderr, "maker: bulk:", err)
			return 3
		}
	}
	own, _ := types.ParseJID(seed.Own)
	cli := &client{Client: fake.New(own, types.NewJID("10000000000100", types.HiddenUserServer))}
	cli.Members = members()
	cc := &config.Cached{Path: p.Config}
	d := daemon.New(p, cc, db, lg, vault, func(context.Context, *config.Config) (waclient.Client, error) { return cli, nil })
	ps := approval.NewPolicyStore(db)
	d.Rules, d.ListSet = ps.Rules, ps.ListSet
	clk := &clock{}
	wo := wire.Options{Version: "update-maker", Now: clk.now,
		Extra: func(ctx context.Context, method string, params json.RawMessage) (ipc.Response, bool) {
			switch method {
			case "test.clock":
				var in struct {
					AddSeconds int64 `json:"add_seconds"`
				}
				if json.Unmarshal(params, &in) != nil || in.AddSeconds <= 0 {
					return ipc.Response{IsError: true, Text: "add_seconds > 0 needed"}, true
				}
				clk.mu.Lock()
				clk.add += time.Duration(in.AddSeconds) * time.Second
				clk.mu.Unlock()
				return ipc.Response{Text: "{}"}, true
			case "test.send":
				var in struct {
					Mode string `json:"mode"`
				}
				if json.Unmarshal(params, &in) != nil {
					return ipc.Response{IsError: true, Text: "mode needed"}, true
				}
				cli.mu.Lock()
				cli.mode = in.Mode
				cli.mu.Unlock()
				return ipc.Response{Text: "{}"}, true
			case "test.sent":
				return ipc.Response{Text: strconv.Itoa(cli.SentCount())}, true
			case "test.backup":
				var in struct {
					Name string `json:"name"`
				}
				if json.Unmarshal(params, &in) != nil || !archive.BackupName(in.Name) {
					return ipc.Response{IsError: true, Text: "a backup name archive-YYYY-MM-DD.db needed"}, true
				}
				dest := filepath.Join(p.Backups, in.Name)
				if err := archive.Backup(ctx, db, dest+".partial"); err != nil {
					return ipc.Response{IsError: true, Text: err.Error()}, true
				}
				if err := os.Rename(dest+".partial", dest); err != nil {
					return ipc.Response{IsError: true, Text: err.Error()}, true
				}
				return ipc.Response{Text: "{}"}, true
			case "test.online":
				if _, err := d.GroupMembers(ctx, seed.GroupA); err == nil {
					return ipc.Response{Text: "true"}, true
				}
				return ipc.Response{Text: "false"}, true
			}
			return ipc.Response{}, false
		}}
	stop, _, err := wire.Serve(ctx, d, ps, p, wo)
	if err != nil {
		if errors.Is(err, wire.ErrPipeInUse) {
			return 6
		}
		return 6
	}
	defer stop()
	go func() {
		stopFile := filepath.Join(p.Home, "stop")
		for {
			if _, err := os.Stat(stopFile); err == nil {
				_ = os.Remove(stopFile)
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		cancel()
	}()
	fmt.Println("ready " + p.Pipe)
	d.Run(ctx)
	return 0
}

// members are the fake's group members: the repo's own set plus every made-up
// group of fillBulk with its people.
func members() map[string][]waclient.Participant {
	m := seed.GroupMembers()
	for gi, g := range bulkGroups {
		var ps []waclient.Participant
		for _, i := range groupPeople(gi) {
			j, _ := types.ParseJID(people[i].jid())
			ps = append(ps, waclient.Participant{JID: j, PN: j})
		}
		m[g.jid] = ps
	}
	return m
}
