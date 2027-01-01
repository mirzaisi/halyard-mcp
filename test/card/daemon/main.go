// The card's browser test daemon: internal/trial's daemon (made-up chats,
// the fake WhatsApp client, a store key in a file of its temporary folder,
// wired by internal/wire exactly as halyard-daemon) plus two test-only pipe
// methods the browser test needs:
//
//	test.sent   the messages the fake client was asked to send (recipient,
//	            text, file name), as JSON
//	test.clock  {"add_seconds": n} moves the approval side's wall clock
//	            forward (a draft's 24 hours pass at once)
//	test.voice  {"path": p, "seconds": n} writes a made-up Ogg/Opus voice
//	            message of n seconds to p (internal/draft/drafttest), inside
//	            the test's own folder only
//	test.online whether the daemon can read a group's member list yet (its
//	            connection runs and the fake client is online); the browser
//	            test waits for it after each start
//	test.setup  {"state": word, "policy": {...}} makes owner.state answer
//	            word and policy.get answer policy, for the setup card's
//	            steps (never linked, unlinked, no chat chosen, paused);
//	            {} goes back to the daemon's own answers. In memory only:
//	            nothing is stored, a restart forgets it.
//	test.native {"schedule": word, "unschedule": word} sets what the fake
//	            answers to the next hand-overs to WhatsApp's own scheduling
//	            and takings back: "" takes it; refused, full (WhatsApp holds
//	            as many for the chat as it allows), offline, unknown (no
//	            clear answer). Answers how many of each it was asked so far
//	            and how many it took. A restart forgets it.
//
// It never connects to WhatsApp and is never part of a release. Run it with
// HALYARD_HOME set to a new temporary folder; it stops when the file "stop"
// appears in that folder.
//
// It repeats internal/trial.Run because that one takes no clock; keep the
// two alike.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/types"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/daemon"
	"halyard/internal/draft/drafttest"
	"halyard/internal/ipc"
	"halyard/internal/paths"
	"halyard/internal/seal"
	"halyard/internal/waclient"
	"halyard/internal/waclient/fake"
	"halyard/internal/wire"
	"halyard/test/seed"
)

type clock struct {
	mu  sync.Mutex
	add time.Duration
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return time.Now().Add(c.add) }

func main() { os.Exit(run()) }

func run() int {
	if os.Getenv("HALYARD_HOME") == "" {
		fmt.Fprintln(os.Stderr, "set HALYARD_HOME to a new temporary folder")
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
		return 0
	}
	defer release()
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
	if archive.GetMeta(ctx, db.Read, "paired_as") == "" {
		if err := seed.Fill(ctx, db, vault, p.Media); err != nil {
			return 3
		}
	}
	own, _ := types.ParseJID(seed.Own)
	cli := fake.New(own, types.NewJID("10000000000100", types.HiddenUserServer))
	cli.Members = seed.GroupMembers()
	// WhatsApp's own scheduling (test.native): the fake's hook runs before
	// each hand-over or taking back reads its answer, in the same goroutine,
	// so the answer set here is the one that call gives
	var nmu sync.Mutex
	nativeAns := map[string]error{}
	nativeAsked, nativeTook := map[string]int{}, map[string]int{}
	cli.ScheduleHook = func(op string) {
		nmu.Lock()
		err := nativeAns[op]
		nativeAsked[op]++
		if err == nil {
			nativeTook[op]++
		}
		nmu.Unlock()
		if op == "schedule" {
			cli.ScheduleErr = err
		} else {
			cli.UnscheduleErr = err
		}
	}
	cc := &config.Cached{Path: p.Config}
	d := daemon.New(p, cc, db, lg, vault, func(context.Context, *config.Config) (waclient.Client, error) { return cli, nil })
	ps := approval.NewPolicyStore(db)
	d.Rules, d.ListSet = ps.Rules, ps.ListSet
	clk := &clock{}
	var smu sync.Mutex
	var setupState string
	var setupPolicy json.RawMessage
	wo := wire.Options{Version: "card-test", Now: clk.now,
		Extra: func(ctx context.Context, method string, params json.RawMessage) (ipc.Response, bool) {
			smu.Lock()
			st, pol := setupState, setupPolicy
			smu.Unlock()
			switch method {
			case "owner.state":
				if st != "" {
					return ipc.Response{Text: st}, true
				}
			case "policy.get":
				if len(pol) > 0 {
					return ipc.Response{Text: string(pol)}, true
				}
			case "test.online":
				// whether the daemon can read a group's member list yet: its
				// connection runs and the fake WhatsApp client is online
				if _, err := d.GroupMembers(ctx, seed.GroupA); err == nil {
					return ipc.Response{Text: "true"}, true
				}
				return ipc.Response{Text: "false"}, true
			case "test.setup":
				var in struct {
					State  string          `json:"state"`
					Policy json.RawMessage `json:"policy"`
				}
				if json.Unmarshal(params, &in) != nil {
					return ipc.Response{IsError: true, Text: "state and policy expected"}, true
				}
				smu.Lock()
				setupState, setupPolicy = in.State, in.Policy
				if string(in.Policy) == "null" {
					setupPolicy = nil
				}
				smu.Unlock()
				return ipc.Response{Text: "{}"}, true
			case "test.sent":
				type sent struct {
					Recipient  string   `json:"recipient"`
					Text       string   `json:"text"`
					FileName   string   `json:"file_name,omitempty"`
					FileSHA256 string   `json:"file_sha256,omitempty"`
					Mentions   []string `json:"mentions,omitempty"`
					MentionAll bool     `json:"mention_all,omitempty"`
				}
				out := []sent{}
				for _, s := range sentOf(cli) {
					sum := ""
					if s.File != nil {
						h := sha256.Sum256(s.File)
						sum = hex.EncodeToString(h[:])
					}
					out = append(out, sent{s.Recipient, s.Text, s.FileName, sum, s.Mentions, s.MentionAll})
				}
				b, _ := json.Marshal(out)
				return ipc.Response{Text: string(b)}, true
			case "test.voice":
				var in struct {
					Path    string  `json:"path"`
					Seconds float64 `json:"seconds"`
				}
				if json.Unmarshal(params, &in) != nil || in.Seconds <= 0 || !strings.HasPrefix(filepath.Clean(in.Path), filepath.Dir(p.Home)+string(filepath.Separator)) {
					return ipc.Response{IsError: true, Text: "a path in the test's folder and seconds > 0 needed"}, true
				}
				if err := os.WriteFile(in.Path, drafttest.Opus(in.Seconds), 0o600); err != nil {
					return ipc.Response{IsError: true, Text: err.Error()}, true
				}
				return ipc.Response{Text: "{}"}, true
			case "test.chat":
				// one more made-up chat with one message, for the chooser's
				// cases (hostile names); the name is the address book's for a
				// person, the subject for a group, or a push name with push
				var in struct {
					JID   string `json:"jid"`
					Name  string `json:"name"`
					Push  string `json:"push"`
					Group bool   `json:"group"`
				}
				if json.Unmarshal(params, &in) != nil || in.JID == "" {
					return ipc.Response{IsError: true, Text: "jid expected"}, true
				}
				subject := ""
				if in.Group {
					subject = in.Name
				}
				if err := archive.UpsertChat(ctx, db, in.JID, subject, in.Group, "test"); err != nil {
					return ipc.Response{IsError: true, Text: err.Error()}, true
				}
				if !in.Group {
					if err := archive.UpsertName(ctx, db, in.JID, in.Name, "", in.Push, ""); err != nil {
						return ipc.Response{IsError: true, Text: err.Error()}, true
					}
				}
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					return ipc.Response{IsError: true, Text: err.Error()}, true
				}
				_, _, err = archive.InsertMessage(ctx, tx, &archive.Message{ChatJID: in.JID, MsgID: "T" + strings.NewReplacer("@", "", ".", "").Replace(in.JID), SenderJID: seed.Own, FromMe: true,
					TS: time.Now(), Kind: "text", Body: "made-up message", Source: "test"})
				if err == nil {
					err = tx.Commit()
				} else {
					_ = tx.Rollback()
				}
				if err != nil {
					return ipc.Response{IsError: true, Text: err.Error()}, true
				}
				return ipc.Response{Text: "{}"}, true
			case "test.native":
				var in struct {
					Schedule   string `json:"schedule"`
					Unschedule string `json:"unschedule"`
				}
				if len(params) > 0 && string(params) != "null" && json.Unmarshal(params, &in) != nil {
					return ipc.Response{IsError: true, Text: "schedule and unschedule words expected"}, true
				}
				se, ok1 := nativeErrs[in.Schedule]
				ue, ok2 := nativeErrs[in.Unschedule]
				if !ok1 || !ok2 {
					return ipc.Response{IsError: true, Text: "unknown answer: one of \"\", refused, full, offline, unknown"}, true
				}
				nmu.Lock()
				nativeAns["schedule"], nativeAns["unschedule"] = se, ue
				b, _ := json.Marshal(map[string]int{"scheduled": nativeAsked["schedule"], "schedule_took": nativeTook["schedule"],
					"unscheduled": nativeAsked["unschedule"], "unschedule_took": nativeTook["unschedule"]})
				nmu.Unlock()
				return ipc.Response{Text: string(b)}, true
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
			}
			return ipc.Response{}, false
		}}
	stop, _, err := wire.Serve(ctx, d, ps, p, wo)
	if err != nil {
		return 6
	}
	defer stop()
	go func() {
		stopFile := filepath.Join(p.Home, "stop")
		for {
			if _, err := os.Stat(stopFile); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		cancel()
	}()
	fmt.Println("pipe " + p.Pipe)
	d.Run(ctx)
	return 0
}

// sentOf copies what the fake was asked to send. The fake's lock is its
// own; the browser test asks only after the card showed its outcome, when
// no send is running.
// nativeErrs are the fake's answers test.native names.
var nativeErrs = map[string]error{
	"":        nil,
	"refused": &approval.WARefused{Code: 500},
	"full":    &approval.WARefused{Code: 419},
	"offline": fmt.Errorf("%w (card test)", approval.ErrOffline),
	"unknown": errors.New("no answer (card test)"),
}

func sentOf(c *fake.Client) []approval.SendPayload {
	n := c.SentCount()
	return append([]approval.SendPayload(nil), c.Sent[:n]...)
}
