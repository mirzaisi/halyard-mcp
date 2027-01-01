package stress

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/daemon"
	"halyard/internal/ipc"
	"halyard/internal/paths"
	"halyard/internal/policy"
	"halyard/internal/reader"
	"halyard/internal/seal"
	"halyard/internal/waclient"
	"halyard/internal/waclient/fake"
)

// testPipeSeq makes test pipe names unique (see the pipe helper).
var testPipeSeq atomic.Int64

// Made-up identities (+1 555 01xx; LIDs are invented too).
var (
	ownPN    = types.NewJID("15550100", types.DefaultUserServer)
	ownLID   = types.NewJID("10000000000100", types.HiddenUserServer)
	alice    = types.NewJID("15550101", types.DefaultUserServer)
	bob      = types.NewJID("15550102", types.DefaultUserServer)
	bobLID   = types.NewJID("10000000000102", types.HiddenUserServer)
	carol    = types.NewJID("15550103", types.DefaultUserServer)
	carolLID = types.NewJID("10000000000103", types.HiddenUserServer)
	dave     = types.NewJID("15550104", types.DefaultUserServer)
	daveLID  = types.NewJID("10000000000104", types.HiddenUserServer)
	groupA   = types.NewJID("120363000000000001", types.GroupServer)
	groupB   = types.NewJID("120363000000000002", types.GroupServer)
	t0       = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
)

// long reports whether the full-size runs are wanted (HALYARD_STRESS_LONG=1).
func long() bool { return os.Getenv("HALYARD_STRESS_LONG") == "1" }

// bug skips a test that proves a known bug, unless HALYARD_STRESS_BUGS=1.
// The reason is one line and starts with BUG.
func bug(t *testing.T, reason string) {
	t.Helper()
	if os.Getenv("HALYARD_STRESS_BUGS") != "1" {
		t.Skip("BUG: " + reason)
	}
}

// envInt reads a positive count from the environment (proof runs with many
// repetitions), else def.
func envInt(name string, def int) int {
	var n int
	if _, err := fmt.Sscanf(os.Getenv(name), "%d", &n); err == nil && n > 0 {
		return n
	}
	return def
}

// needLong skips a test unless the long run is on.
func needLong(t *testing.T) {
	t.Helper()
	if !long() {
		t.Skip("long run only (HALYARD_STRESS_LONG=1)")
	}
}

func newKey() []byte {
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	return k
}

// store is one test install: a temporary data folder with its own store.
type store struct {
	t     *testing.T
	p     paths.Paths
	key   []byte
	db    *archive.DB
	vault *seal.Vault
	ps    *approval.PolicyStore
	cfg   *config.Cached
	pipe  string
	// outCap, when set, replaces limits.max_output_chars for the reader,
	// below what the config accepts (config.MinOutputChars), to test the
	// reader's own guard.
	outCap int
}

func newStore(t *testing.T, cfgJSON string) *store {
	t.Helper()
	return openStore(t, t.TempDir(), newKey(), cfgJSON)
}

func openStore(t *testing.T, home string, key []byte, cfgJSON string) *store {
	t.Helper()
	// a counter too: Windows' clock moves in steps of up to about 15 ms, and
	// the stress tests run in parallel
	pipe := fmt.Sprintf(`\\.\pipe\halyard-stress-%d-%d-%d`, os.Getpid(), time.Now().UnixNano(), testPipeSeq.Add(1))
	if runtime.GOOS != "windows" {
		pipe = ""
	}
	p := paths.At(home, pipe)
	if err := p.MkdirAll(); err != nil {
		t.Fatal(err)
	}
	if cfgJSON != "" {
		if err := os.WriteFile(p.Config, []byte(cfgJSON), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	db, err := archive.Open(p.Store, key, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	v, err := seal.New(key)
	if err != nil {
		t.Fatal(err)
	}
	return &store{t: t, p: p, key: key, db: db, vault: v, ps: approval.NewPolicyStore(db), cfg: &config.Cached{Path: p.Config}, pipe: p.Pipe}
}

// setPolicy writes the readable-chat list as the window does: a change that
// shows more is asked for and then pressed.
func (s *store) setPolicy(mode string, allow, deny []string) {
	s.t.Helper()
	if allow == nil {
		allow = []string{}
	}
	if deny == nil {
		deny = []string{}
	}
	m := approval.New(approval.Options{DB: s.db, Policy: s.ps})
	res, err := m.PolicySet(context.Background(), policy.Rules{Mode: mode, Allow: allow, Deny: deny})
	if err == nil && res.State == "needs_approval" {
		var out *approval.Outcome
		if out, err = m.Approve(context.Background(), press(m, res.Pending.ID)); err == nil && out.State != "done" {
			err = fmt.Errorf("%s: %s", out.State, out.Detail)
		}
	} else if err == nil && res.State != "applied" && res.State != "unchanged" {
		err = fmt.Errorf("state %s", res.State)
	}
	if err != nil {
		s.t.Fatalf("set the list: %+v %v", res, err)
	}
}

func (s *store) reader() *reader.Reader {
	return &reader.Reader{DB: s.db, Cfg: s.readerCfg, Rules: s.ps.Rules, Files: s.vault, OpenDir: s.p.Open,
		State: func() (string, string) { return "connected", "" }, Version: "stress"}
}

func (s *store) readerCfg() (*config.Config, error) {
	c, err := s.cfg.Get()
	if err != nil || s.outCap == 0 {
		return c, err
	}
	cc := *c
	cc.Limits.MaxOutputChars = s.outCap
	if cc.Limits.FullReadMaxChars > s.outCap {
		cc.Limits.FullReadMaxChars = s.outCap * 3 / 4
	}
	return &cc, nil
}

// call runs one pipe method on a reader without the pipe.
func call(t *testing.T, r *reader.Reader, method string, in any) ipc.Response {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	return r.Call(context.Background(), method, raw)
}

// pub returns the number the assistant sees for an archive row id (tools
// never take or show row ids).
func pub(t *testing.T, r *reader.Reader, rid int64) int64 {
	t.Helper()
	p, err := r.PublicID(context.Background(), rid)
	if err != nil || p == 0 {
		t.Fatalf("no number for row %d: %v", rid, err)
	}
	return p
}

// pubOf returns the assistant's number of the message with this WhatsApp id.
func (s *store) pubOf(r *reader.Reader, msgID string) int64 {
	s.t.Helper()
	var rid int64
	if err := s.db.QueryRow(`SELECT rid FROM messages WHERE msg_id = ?`, msgID).Scan(&rid); err != nil {
		s.t.Fatalf("message %s: %v", msgID, err)
	}
	return pub(s.t, r, rid)
}

func (s *store) count(q string, args ...any) int {
	s.t.Helper()
	var n int
	if err := s.db.QueryRow(q, args...).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

// bulk inserts messages in one transaction, the fast way (no daemon).
func (s *store) bulk(msgs []*archive.Message) {
	s.t.Helper()
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, m := range msgs {
		if !seen[m.ChatJID] {
			seen[m.ChatJID] = true
			if err := archive.UpsertChat(ctx, tx, m.ChatJID, "", strings.HasSuffix(m.ChatJID, "@g.us"), ""); err != nil {
				s.t.Fatal(err)
			}
		}
		if _, _, err := archive.InsertMessage(ctx, tx, m); err != nil {
			s.t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		s.t.Fatal(err)
	}
}

func (s *store) event(e *archive.Event) {
	s.t.Helper()
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := archive.InsertEvent(ctx, tx, e); err != nil {
		s.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		s.t.Fatal(err)
	}
}

// ---------- the daemon on the fake client ----------

type live struct {
	d    *daemon.Daemon
	cli  *fake.Client
	stop func()
}

// startDaemon runs the real daemon loop against the fake client and waits
// until its event handler is installed.
func (s *store) startDaemon() *live { return s.startDaemonWith(nil) }

// startDaemonWith lets prep fill the fake client before the daemon runs
// (its maps must not be written while the daemon's workers read them).
func (s *store) startDaemonWith(prep func(*fake.Client)) *live {
	s.t.Helper()
	lg, err := daemon.NewLogger(s.p.Logs)
	if err != nil {
		s.t.Fatal(err)
	}
	cli := fake.New(ownPN, ownLID)
	if prep != nil {
		prep(cli)
	}
	d := daemon.New(s.p, s.cfg, s.db, lg, s.vault, func(context.Context, *config.Config) (waclient.Client, error) { return cli, nil })
	d.MediaPause = 0
	d.Rules, d.ListSet = s.ps.Rules, s.ps.ListSet
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.Run(ctx); close(done) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				s.t.Errorf("daemon did not stop")
			}
			lg.Close()
		})
	}
	s.t.Cleanup(stop)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if st, _ := d.State(); st == "connecting" || st == "connected" {
			break
		}
		if time.Now().After(deadline) {
			s.t.Fatal("daemon did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cli.Emit(&events.Connected{})
	return &live{d: d, cli: cli, stop: stop}
}

// waitHistory waits until no history chunk is waiting.
func (s *store) waitHistory(max time.Duration) {
	s.t.Helper()
	deadline := time.Now().Add(max)
	for s.count(`SELECT COUNT(*) FROM history_queue WHERE status != 'done'`) > 0 {
		if time.Now().After(deadline) {
			var st, e string
			_ = s.db.QueryRow(`SELECT status, COALESCE(last_error,'') FROM history_queue WHERE status != 'done' LIMIT 1`).Scan(&st, &e)
			s.t.Fatalf("history not processed in %s (%s %s)", max, st, e)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func textMsg(chat, sender types.JID, id string, ts time.Time, text string) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsFromMe: sender == ownPN, IsGroup: chat.Server == types.GroupServer},
			ID: types.MessageID(id), Timestamp: ts, PushName: "Test Sender"},
		Message: &waE2E.Message{Conversation: proto.String(text)},
	}
}

func protoMsg(chat, sender types.JID, id string, ts time.Time, pm *waE2E.ProtocolMessage) *events.Message {
	m := textMsg(chat, sender, id, ts, "")
	m.Message = &waE2E.Message{ProtocolMessage: pm}
	return m
}

func editMsg(chat, sender types.JID, id, target string, ts time.Time, text string) *events.Message {
	return protoMsg(chat, sender, id, ts, &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
		Key:           &waCommon.MessageKey{RemoteJID: proto.String(chat.String()), ID: proto.String(target)},
		EditedMessage: &waE2E.Message{Conversation: proto.String(text)}})
}

func revokeMsg(chat, sender types.JID, id, target string, ts time.Time) *events.Message {
	return protoMsg(chat, sender, id, ts, &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_REVOKE.Enum(),
		Key: &waCommon.MessageKey{RemoteJID: proto.String(chat.String()), ID: proto.String(target)}})
}

func histNotif(path string) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: ownPN, Sender: ownPN, IsFromMe: true}, ID: types.MessageID("N-" + path), Timestamp: t0},
		Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_HISTORY_SYNC_NOTIFICATION.Enum(),
			HistorySyncNotification: &waE2E.HistorySyncNotification{DirectPath: proto.String(path), MediaKey: []byte("k")}}},
	}
}

func webMsg(chat types.JID, participant string, id string, fromMe bool, ts time.Time, text string) *waHistorySync.HistorySyncMsg {
	k := &waCommon.MessageKey{RemoteJID: proto.String(chat.String()), FromMe: proto.Bool(fromMe), ID: proto.String(id)}
	if participant != "" {
		k.Participant = proto.String(participant)
	}
	return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
		Key: k, Message: &waE2E.Message{Conversation: proto.String(text)}, MessageTimestamp: proto.Uint64(uint64(ts.Unix())),
	}}
}

func chunk(conv ...*waHistorySync.Conversation) *waHistorySync.HistorySync {
	return &waHistorySync.HistorySync{SyncType: waHistorySync.HistorySync_RECENT.Enum(), Conversations: conv}
}

func conv(chat types.JID, msgs ...*waHistorySync.HistorySyncMsg) *waHistorySync.Conversation {
	return &waHistorySync.Conversation{ID: proto.String(chat.String()), Messages: msgs}
}

// ---------- pressing Send (tests only) ----------

// press opens a pending action in the window, as a view does, and returns
// the press on Send it would make: id, hash and the one-time value. An
// action that is no longer pending gives a press without a value, which the
// manager refuses with the reason the action ended.
func press(m *approval.Manager, id string) approval.Press {
	v, err := m.Open(context.Background(), id, approval.PlaceWindow)
	if err != nil {
		return approval.Press{ID: id, Place: approval.PlaceWindow}
	}
	return approval.Press{ID: id, Hash: v.Hash, Token: v.Token, Place: approval.PlaceWindow}
}

// recSender is a fake WhatsApp sender for approved sends.
type recSender struct {
	mu    sync.Mutex
	sent  []approval.SendPayload
	block chan struct{}
	onTry func()
}

func (f *recSender) SendApproved(ctx context.Context, p *approval.Approved) (approval.Receipt, error) {
	if f.onTry != nil {
		f.onTry()
	}
	if f.block != nil {
		<-f.block
	}
	pl, err := p.TakeSend()
	if err != nil {
		return approval.Receipt{}, fmt.Errorf("%w: %v", approval.ErrNotSent, err)
	}
	f.mu.Lock()
	f.sent = append(f.sent, pl)
	n := len(f.sent)
	f.mu.Unlock()
	return approval.Receipt{MsgID: fmt.Sprintf("3EB0STRESS%04d", n), TS: time.Now()}, nil
}

func (f *recSender) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.sent) }

// manager wires an approval manager like the daemon does (cmd/halyard-daemon).
func (s *store) manager(r *reader.Reader, snd approval.Sender) *approval.Manager {
	return approval.New(approval.Options{
		DB:      s.db,
		Sender:  func() approval.Sender { return snd },
		Account: func() string { return ownPN.String() },
		Resolve: func(ctx context.Context, to string) (approval.Recipient, error) {
			rc, err := r.ResolveRecipient(ctx, to)
			return approval.Recipient{JID: rc.JID, Name: rc.Name, NameSource: rc.NameSource, ChatType: rc.ChatType, WrittenBefore: rc.WrittenBefore}, err
		},
		Policy: s.ps,
	})
}

// serve starts the pipe with the daemon's routing (read calls to the reader,
// draft and approval calls to the manager) and returns its address.
func (s *store) serve(r *reader.Reader, m *approval.Manager) string {
	s.t.Helper()
	l, err := ipc.Listen(s.pipe)
	if err != nil {
		s.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = ipc.Serve(ctx, l, func(ctx context.Context, method string, params json.RawMessage) ipc.Response {
			if approval.Handles(method) && m != nil {
				return m.Call(ctx, method, params)
			}
			return r.Call(ctx, method, params)
		})
		close(done)
	}()
	s.t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
		}
	})
	return s.pipe
}

// heapMB is the live heap after a GC, in MiB.
func heapMB() float64 {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return float64(ms.HeapAlloc) / (1 << 20)
}

// peak samples the heap while fn runs and returns the highest value in MiB.
func peak(fn func()) float64 {
	var max atomic.Uint64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		var ms runtime.MemStats
		for {
			runtime.ReadMemStats(&ms)
			if ms.HeapAlloc > max.Load() {
				max.Store(ms.HeapAlloc)
			}
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	fn()
	close(stop)
	<-done
	return float64(max.Load()) / (1 << 20)
}

// measure logs a number for docs/BUGS_FOUND.md.
func measure(t *testing.T, name string, v any, unit string) {
	t.Helper()
	t.Logf("MEASURE %s = %v %s", name, v, unit)
}

// par runs a test in parallel with the others in the normal run (most time
// is spent waiting for the disk); the long run stays sequential so its
// measured numbers are not disturbed.
func par(t *testing.T) {
	t.Helper()
	if !long() {
		t.Parallel()
	}
}
