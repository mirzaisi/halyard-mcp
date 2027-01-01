package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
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
	"halyard/internal/ipc"
	"halyard/internal/paths"
	"halyard/internal/policy"
	"halyard/internal/seal"
	"halyard/internal/waclient"
	"halyard/internal/waclient/fake"
)

// Synthetic test identities (+1 555 01xx).
var (
	ownPN   = types.NewJID("15550100", types.DefaultUserServer)
	ownLID  = types.NewJID("10000000000100", types.HiddenUserServer)
	alice   = types.NewJID("15550101", types.DefaultUserServer)
	bob     = types.NewJID("15550102", types.DefaultUserServer)
	bobLID  = types.NewJID("10000000000102", types.HiddenUserServer)
	groupA  = types.NewJID("120363000000000001", types.GroupServer)
	t0      = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	testKey = func() []byte { k := make([]byte, 32); _, _ = rand.Read(k); return k }
)

type env struct {
	d   *Daemon
	cli *fake.Client
	r   *runner
	p   paths.Paths
}

func writeConfig(t *testing.T, p paths.Paths, js string) {
	t.Helper()
	if err := os.WriteFile(p.Config, []byte(js), 0o600); err != nil {
		t.Fatal(err)
	}
	// make sure the cached config sees a new mtime
	future := time.Now().Add(time.Duration(len(js)) * time.Millisecond)
	_ = os.Chtimes(p.Config, future, future)
}

func newEnv(t *testing.T, cfgJSON string) *env {
	t.Helper()
	p := paths.At(t.TempDir(), "")
	if err := p.MkdirAll(); err != nil {
		t.Fatal(err)
	}
	if cfgJSON != "" {
		writeConfig(t, p, cfgJSON)
	}
	key := testKey()
	db, err := archive.Open(p.Store, key, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	v, err := seal.New(key)
	if err != nil {
		t.Fatal(err)
	}
	lg, err := NewLogger(p.Logs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lg.Close)
	cli := fake.New(ownPN, ownLID)
	d := New(p, &config.Cached{Path: p.Config}, db, lg, v, func(context.Context, *config.Config) (waclient.Client, error) { return cli, nil })
	d.MediaPause = 0
	// The list lives in the store. These tests write it in the old
	// config.json form for readability; it is put into the store as the
	// window does: asked for, then pressed.
	ps := approval.NewPolicyStore(db)
	d.Rules, d.ListSet = ps.Rules, ps.ListSet
	if cfgJSON != "" {
		c, err := config.Parse([]byte(cfgJSON))
		if err != nil {
			t.Fatal(err)
		}
		if lr, err := policy.FromLegacy(c.Legacy); err != nil {
			t.Fatal(err)
		} else if lr != nil {
			setList(t, approval.New(approval.Options{DB: db, Policy: ps}), *lr)
		}
	}
	r := &runner{d: d, cli: cli, fatal: make(chan error, 4), historyKick: make(chan struct{}, 1), syncNames: make(chan struct{}, 1)}
	cli.SetEventHandler(r.handle)
	return &env{d: d, cli: cli, r: r, p: p}
}

func textMsg(chat, sender types.JID, id string, ts time.Time, text string) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsFromMe: sender == ownPN, IsGroup: chat.Server == types.GroupServer},
			ID: id, Timestamp: ts, PushName: "Test Sender"},
		Message: &waE2E.Message{Conversation: proto.String(text)},
	}
}

func count(t *testing.T, db *archive.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestLiveMessageStoredThenAcked(t *testing.T) {
	e := newEnv(t, "")
	if !e.cli.Emit(textMsg(alice, alice, "M1", t0, "hello")) {
		t.Fatal("handler refused the ack for a stored message")
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id='M1'`); n != 1 {
		t.Fatalf("stored %d", n)
	}
	// redelivery is idempotent
	if !e.cli.Emit(textMsg(alice, alice, "M1", t0, "changed")) {
		t.Fatal("redelivery refused")
	}
	var body string
	_ = e.d.DB.QueryRow(`SELECT body FROM messages WHERE msg_id='M1'`).Scan(&body)
	if body != "hello" {
		t.Fatalf("redelivery overwrote the message: %q", body)
	}
}

func TestStoreFailureIsNotAcked(t *testing.T) {
	e := newEnv(t, "")
	if _, err := e.d.DB.Exec(`CREATE TRIGGER test_fail BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, 'disk full (test)'); END`); err != nil {
		t.Fatal(err)
	}
	if e.cli.Emit(textMsg(alice, alice, "M2", t0, "hello")) {
		t.Fatal("a message that was not stored was acknowledged")
	}
	select {
	case err := <-e.r.fatal:
		if !strings.Contains(err.Error(), "archive write failed") {
			t.Fatalf("unexpected fatal: %v", err)
		}
	default:
		t.Fatal("store failure did not ask for a reconnect")
	}
}

func histNotif(path string) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: ownPN, Sender: ownPN, IsFromMe: true}, ID: types.MessageID("N-" + path), Timestamp: t0},
		Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_HISTORY_SYNC_NOTIFICATION.Enum(),
			HistorySyncNotification: &waE2E.HistorySyncNotification{DirectPath: proto.String(path), MediaKey: []byte("k")}}},
	}
}

func webMsg(chat types.JID, id string, fromMe bool, ts time.Time, text string) *waHistorySync.HistorySyncMsg {
	return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
		Key:              &waCommon.MessageKey{RemoteJID: proto.String(chat.String()), FromMe: proto.Bool(fromMe), ID: proto.String(id)},
		Message:          &waE2E.Message{Conversation: proto.String(text)},
		MessageTimestamp: proto.Uint64(uint64(ts.Unix())),
	}}
}

func chunk(convs map[types.JID][]*waHistorySync.HistorySyncMsg) *waHistorySync.HistorySync {
	hs := &waHistorySync.HistorySync{SyncType: waHistorySync.HistorySync_RECENT.Enum()}
	for j, ms := range convs {
		hs.Conversations = append(hs.Conversations, &waHistorySync.Conversation{ID: proto.String(j.String()), Messages: ms})
	}
	return hs
}

func status(t *testing.T, db *archive.DB) (st string, attempts int) {
	t.Helper()
	if err := db.QueryRow(`SELECT status, attempts FROM history_queue ORDER BY qid DESC LIMIT 1`).Scan(&st, &attempts); err != nil {
		t.Fatal(err)
	}
	return
}

// The first chunk of a new link brings thousands of number links and names.
// They are written in a few transactions, not one each (a real link waited
// over a minute for its first chat).
func TestHistoryLinksAndNamesInBatches(t *testing.T) {
	e := newEnv(t, "")
	const n = 2*historyBatch + 7
	hs := chunk(map[types.JID][]*waHistorySync.HistorySyncMsg{alice: {webMsg(alice, "H1", false, t0, "x")}})
	for i := range n {
		hs.PhoneNumberToLidMappings = append(hs.PhoneNumberToLidMappings, &waHistorySync.PhoneNumberToLIDMapping{
			LidJID: proto.String(fmt.Sprintf("2000000%06d@lid", i)), PnJID: proto.String(fmt.Sprintf("1555%07d@s.whatsapp.net", i))})
		hs.Pushnames = append(hs.Pushnames, &waHistorySync.Pushname{ID: proto.String(fmt.Sprintf("1555%07d@s.whatsapp.net", i)), Pushname: proto.String("Made-up name")})
	}
	links, names := count(t, e.d.DB, `SELECT COUNT(*) FROM jid_links`), count(t, e.d.DB, `SELECT COUNT(*) FROM names`)
	start := time.Now()
	e.r.storeLinks(context.Background(), hs)
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("storing %d links and names took %s", 2*n, d)
	}
	if got := count(t, e.d.DB, `SELECT COUNT(*) FROM jid_links`) - links; got != n {
		t.Errorf("%d links stored, want %d", got, n)
	}
	if got := count(t, e.d.DB, `SELECT COUNT(*) FROM names`) - names; got != n {
		t.Errorf("%d names stored, want %d", got, n)
	}
}

func TestHistoryAckedOnlyAfterStore(t *testing.T) {
	e := newEnv(t, "")
	e.cli.History["/h1"] = chunk(map[types.JID][]*waHistorySync.HistorySyncMsg{alice: {webMsg(alice, "H1", false, t0, "old secret text")}})
	if !e.cli.Emit(histNotif("/h1")) {
		t.Fatal("notification not queued")
	}
	if e.cli.AckCount() != 0 {
		t.Fatal("acked before processing")
	}
	e.r.processHistoryQueue(context.Background())
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id='H1'`); n != 1 {
		t.Fatalf("history message stored %d times", n)
	}
	if e.cli.AckCount() != 1 {
		t.Fatalf("acks: %d", e.cli.AckCount())
	}
	if st, _ := status(t, e.d.DB); st != "done" {
		t.Fatalf("status %s", st)
	}
	// the blob on disk is sealed: no plaintext
	var file string
	_ = e.d.DB.QueryRow(`SELECT blob_file FROM history_queue`).Scan(&file)
	raw, err := os.ReadFile(file)
	if err != nil || bytes.Contains(raw, []byte("old secret text")) {
		t.Fatalf("blob not sealed (%v)", err)
	}
	hs := &waHistorySync.HistorySync{}
	b, err := e.d.Files.Read(file)
	if err != nil || proto.Unmarshal(b, hs) != nil || len(hs.Conversations) != 1 {
		t.Fatalf("sealed blob does not open: %v", err)
	}
}

func TestHistoryOfflineIsPostponedNotCounted(t *testing.T) {
	e := newEnv(t, "")
	e.cli.History["/h2"] = chunk(nil)
	e.cli.Emit(histNotif("/h2"))
	e.cli.SetOnline(false)
	e.r.processHistoryQueue(context.Background())
	if st, n := status(t, e.d.DB); st != "pending" || n != 0 {
		t.Fatalf("offline changed the queue: %s %d", st, n)
	}
	// a transient error while online is not counted either
	e.cli.SetOnline(true)
	e.cli.HistoryErrs["/h2"] = []error{context.DeadlineExceeded}
	e.r.processHistoryQueue(context.Background())
	if st, n := status(t, e.d.DB); st != "pending" || n != 0 {
		t.Fatalf("transient error counted: %s %d", st, n)
	}
	e.r.processHistoryQueue(context.Background())
	if st, _ := status(t, e.d.DB); st != "done" {
		t.Fatalf("not done after recovery: %s", st)
	}
}

func TestHistory404RetriedAndReuploadRequested(t *testing.T) {
	e := newEnv(t, "")
	e.cli.History["/h3"] = chunk(map[types.JID][]*waHistorySync.HistorySyncMsg{bob: {webMsg(bob, "H3", false, t0, "x")}})
	e.cli.HistoryErrs["/h3"] = []error{whatsmeow.ErrMediaDownloadFailedWith404, whatsmeow.ErrMediaDownloadFailedWith404, whatsmeow.ErrMediaDownloadFailedWith403}
	e.cli.Emit(histNotif("/h3"))
	for i := 1; i <= 3; i++ {
		e.r.processHistoryQueue(context.Background())
		st, n := status(t, e.d.DB)
		if st != "retry" || n != i {
			t.Fatalf("after failure %d: %s %d", i, st, n)
		}
		if e.cli.AckCount() != 0 {
			t.Fatal("acked a chunk that was never stored")
		}
		_, _ = e.d.DB.Exec(`UPDATE history_queue SET next_try_at = 0`) // skip the back-off
	}
	if len(e.cli.Reuploads) != 1 {
		t.Fatalf("re-upload requests: %d", len(e.cli.Reuploads))
	}
	e.r.processHistoryQueue(context.Background())
	if st, _ := status(t, e.d.DB); st != "done" || e.cli.AckCount() != 1 {
		t.Fatalf("not recovered: %s acks=%d", st, e.cli.AckCount())
	}
}

func TestHistoryAckFailureIsRetried(t *testing.T) {
	e := newEnv(t, "")
	e.cli.History["/h4"] = chunk(map[types.JID][]*waHistorySync.HistorySyncMsg{alice: {webMsg(alice, "H4", false, t0, "x")}})
	e.cli.Emit(histNotif("/h4"))
	e.cli.AckErr = errors.New("socket closed")
	e.r.processHistoryQueue(context.Background())
	if st, _ := status(t, e.d.DB); st != "stored" {
		t.Fatalf("status %s", st)
	}
	e.cli.AckErr = nil
	e.r.processHistoryQueue(context.Background())
	if st, _ := status(t, e.d.DB); st != "done" || e.cli.AckCount() != 1 {
		t.Fatalf("ack not retried: %s %d", st, e.cli.AckCount())
	}
}

func TestHistoryCrashMidChunkNotAckedThenNoDuplicates(t *testing.T) {
	e := newEnv(t, "")
	e.cli.History["/h5"] = chunk(map[types.JID][]*waHistorySync.HistorySyncMsg{alice: {
		webMsg(alice, "C1", false, t0, "one"), webMsg(alice, "C2", false, t0.Add(time.Minute), "two"), webMsg(alice, "C3", false, t0.Add(2*time.Minute), "three")}})
	e.cli.Emit(histNotif("/h5"))
	if _, err := e.d.DB.Exec(`CREATE TRIGGER test_fail BEFORE INSERT ON messages WHEN NEW.msg_id = 'C2' BEGIN SELECT RAISE(ABORT, 'crash (test)'); END`); err != nil {
		t.Fatal(err)
	}
	e.r.processHistoryQueue(context.Background())
	if e.cli.AckCount() != 0 {
		t.Fatal("a partly stored chunk was acknowledged")
	}
	if st, _ := status(t, e.d.DB); st != "retry" {
		t.Fatalf("status %s", st)
	}
	_, _ = e.d.DB.Exec(`DROP TRIGGER test_fail`)
	_, _ = e.d.DB.Exec(`UPDATE history_queue SET next_try_at = 0`)
	e.r.processHistoryQueue(context.Background())
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id IN ('C1','C2','C3')`); n != 3 {
		t.Fatalf("messages after retry: %d", n)
	}
	if e.cli.AckCount() != 1 {
		t.Fatalf("acks %d", e.cli.AckCount())
	}
}

// allowed_only must also cover the history blob kept on disk.
func TestAllowedOnlyFiltersHistoryBlob(t *testing.T) {
	e := newEnv(t, `{"store_policy":"allowed_only","read_policy":{"mode":"allowlist","allow":["+1 555 0101"]}}`)
	e.cli.History["/h6"] = chunk(map[types.JID][]*waHistorySync.HistorySyncMsg{
		alice: {webMsg(alice, "OK1", false, t0, "allowed chat")},
		bob:   {webMsg(bob, "NO1", false, t0, "not allowed chat")},
	})
	e.cli.Emit(histNotif("/h6"))
	e.r.processHistoryQueue(context.Background())
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id='NO1'`); n != 0 {
		t.Fatal("a chat outside allowed_only was stored")
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id='OK1'`); n != 1 {
		t.Fatal("allowed chat missing")
	}
	var file string
	_ = e.d.DB.QueryRow(`SELECT blob_file FROM history_queue`).Scan(&file)
	b, err := e.d.Files.Read(file)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("not allowed chat")) || !bytes.Contains(b, []byte("allowed chat")) {
		t.Fatal("blob kept a chat outside allowed_only")
	}
}

func TestAllowedOnlyDropsDeniedSenderInGroup(t *testing.T) {
	e := newEnv(t, `{"store_policy":"allowed_only","read_policy":{"mode":"allowlist","allow":["120363000000000001@g.us"],"deny":["15550102"]}}`)
	e.cli.Emit(textMsg(groupA, alice, "G1", t0, "from alice"))
	e.cli.Emit(textMsg(groupA, bob, "G2", t0, "from denied bob"))
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id='G2'`); n != 0 {
		t.Fatal("denied sender stored under allowed_only")
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id='G1'`); n != 1 {
		t.Fatal("allowed sender missing")
	}
}

func mediaMsg(chat types.JID, id, path string, declared uint64) *events.Message {
	m := textMsg(chat, chat, id, t0, "")
	m.Message = &waE2E.Message{ImageMessage: &waE2E.ImageMessage{DirectPath: proto.String(path), Mimetype: proto.String("image/jpeg"),
		FileLength: proto.Uint64(declared), MediaKey: []byte("k"), FileSHA256: []byte("s"), FileEncSHA256: []byte("e")}}
	return m
}

// A sender who lies about the size cannot make us hold more than
// the limit; downloaded media is sealed on disk.
func TestMediaBoundedAndSealed(t *testing.T) {
	e := newEnv(t, `{"media":{"auto_download":["image"],"max_mb":1}}`)
	e.d.Now = func() time.Time { return t0.Add(time.Hour) } // the made-up messages are recent
	e.cli.Media["/ok"] = []byte("JPEGDATA-small-picture")
	e.cli.Media["/big"] = make([]byte, 2<<20) // 2 MB body, declared as 10 bytes
	e.cli.Emit(mediaMsg(alice, "IMG1", "/ok", 22))
	e.cli.Emit(mediaMsg(alice, "IMG2", "/big", 10))
	if n := e.r.downloadBatch(context.Background()); n != 1 {
		t.Fatalf("saved %d", n)
	}
	var path string
	if err := e.d.DB.QueryRow(`SELECT path FROM media WHERE msg_id='IMG1'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if bytes.Contains(raw, []byte("JPEGDATA")) {
		t.Fatal("media stored in plain text")
	}
	if b, err := e.d.Files.Read(path); err != nil || string(b) != "JPEGDATA-small-picture" {
		t.Fatalf("sealed media does not open: %v", err)
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM media_failures WHERE msg_id='IMG2'`); n < 3 {
		t.Fatalf("oversized body not marked permanent: %d", n)
	}
	if filepath.Base(path) == "" || strings.Contains(path, "IMG1") {
		t.Fatal("file name taken from the message")
	}
	// nothing left to download
	if n := e.r.downloadBatch(context.Background()); n != 0 {
		t.Fatalf("re-downloaded %d", n)
	}
}

// One media file that keeps failing with an error that is not final (a
// server error, or a download that always passes its time limit on a slow
// line) does not block every other download. Before, the batch stopped at
// the first such error, and the same newest file came first in every batch,
// so nothing else was ever downloaded. A batch still stops
// when several downloads in a row fail like that (probably offline), and
// nothing is recorded as a failure for them.
func TestTransientMediaErrorDoesNotBlockOthers(t *testing.T) {
	e := newEnv(t, `{"media":{"auto_download":["image"],"max_mb":1}}`)
	e.d.Now = func() time.Time { return t0.Add(time.Hour) } // the made-up messages are recent
	e.d.MediaPause = 0
	e.cli.Media["/ok1"] = []byte("JPEGDATA-one")
	e.cli.Media["/ok2"] = []byte("JPEGDATA-two")
	failing := mediaMsg(alice, "IMGF", "/flaky", 22) // not in Media: the fake answers with a plain error
	failing.Info.Timestamp = t0.Add(time.Hour)       // the newest, so it comes first
	e.cli.Emit(failing)
	ok1 := mediaMsg(alice, "IMG1", "/ok1", 12)
	ok1.Info.Timestamp = t0.Add(time.Minute)
	e.cli.Emit(ok1)
	e.cli.Emit(mediaMsg(alice, "IMG2", "/ok2", 12))
	for i := 0; i < 2; i++ {
		e.r.downloadBatch(context.Background())
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM media WHERE msg_id IN ('IMG1','IMG2')`); n != 2 {
		t.Fatalf("one failing file blocked the others: %d of 2 stored", n)
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM media_failures WHERE msg_id='IMGF'`); n != 0 {
		t.Fatalf("a transient error was recorded as a failure (%d rows): it would count toward giving up", n)
	}
	// offline: every download fails the same way; a batch gives up after a
	// few in a row instead of trying every file
	for i := 0; i < 10; i++ {
		m := mediaMsg(alice, fmt.Sprintf("OFF%d", i), fmt.Sprintf("/off%d", i), 12)
		m.Info.Timestamp = t0.Add(time.Duration(2+i) * time.Hour)
		e.cli.Emit(m)
	}
	before := len(e.cli.Downloads)
	e.r.downloadBatch(context.Background())
	if tried := len(e.cli.Downloads) - before; tried > 3 {
		t.Fatalf("an offline batch tried %d downloads", tried)
	}
}

func runUntilReturn(t *testing.T, e *env, emit func()) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.d.runOnce(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		e.d.mu.Lock()
		running := e.d.run != nil
		e.d.mu.Unlock()
		if running && e.cli.ConnectN > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	emit()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		t.Fatal("runOnce did not return")
		return nil
	}
}

func TestFatalEventsEndTheAttempt(t *testing.T) {
	cases := []struct {
		evt      any
		state    string
		pairable bool
		wait     time.Duration
	}{
		{&events.LoggedOut{}, "logged_out", true, 24 * time.Hour},
		{&events.StreamReplaced{}, "stream_replaced", false, 30 * time.Minute},
		{&events.ClientOutdated{}, "outdated", false, 15 * time.Minute},
		{&events.ConnectFailure{Reason: 500, Message: "test"}, "connect_failure", false, 0},
	}
	for _, c := range cases {
		e := newEnv(t, "")
		err := runUntilReturn(t, e, func() { e.cli.Emit(c.evt) })
		if err == nil {
			t.Fatalf("%T: no error", c.evt)
		}
		var fw *fatalWait
		if c.wait > 0 && (!errors.As(err, &fw) || fw.wait != c.wait || fw.pairable != c.pairable) {
			t.Fatalf("%T: %v", c.evt, err)
		}
		if st, _ := e.d.State(); st != c.state {
			t.Fatalf("%T: state %s", c.evt, st)
		}
		// the detail reaches the AI through wa_status: it names no CLI pairing
		if _, d := e.d.State(); strings.Contains(d, "halyard-mcp") {
			t.Fatalf("%T: detail %q", c.evt, d)
		}
		if e.cli.IsConnected() {
			t.Fatalf("%T: still connected after the attempt ended", c.evt)
		}
	}
}

func TestPairingOnlyOnOwnerRequest(t *testing.T) {
	e := newEnv(t, "")
	e.cli.PN, e.cli.LoggedIn = types.EmptyJID, false
	err := e.d.runOnce(context.Background())
	var fw *fatalWait
	if !errors.As(err, &fw) || !fw.pairable {
		t.Fatalf("unpaired start: %v", err)
	}
	if st, d := e.d.State(); st != "needs_pairing" || strings.Contains(d, "halyard-mcp") || !strings.Contains(d, "Halyard app") {
		t.Fatalf("state %s %q", st, d)
	}
	if e.cli.ConnectN != 0 {
		t.Fatal("connected without a pair request")
	}
	e.cli.QR = []waclient.QRItem{{Event: "code", Code: "2@test-code", Timeout: time.Minute}, {Event: "success"}}
	e.cli.PairAs = ownPN
	ctx, cancel := context.WithCancel(context.Background())
	cctx, closeConn := ipc.WithConn(ctx)
	defer closeConn()
	if _, err := e.d.PairBegin(cctx); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.d.runOnce(ctx) }()
	// wait for the pairing to be recorded instead of a fixed sleep: under
	// load (the guard test runs in parallel) 300 ms was not always enough
	var paired string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if e.d.DB.QueryRow(`SELECT value FROM meta WHERE key='paired_as'`).Scan(&paired) == nil && paired != "" {
			break
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("paired run: %v", err)
	}
	_ = e.d.DB.QueryRow(`SELECT value FROM meta WHERE key='paired_as'`).Scan(&paired)
	if paired != ownPN.String() {
		t.Fatalf("paired_as %q", paired)
	}
	if _, err := os.Stat(filepath.Join(e.p.Pair, "qr.html")); err == nil {
		t.Fatal("QR page left behind after pairing")
	}
}

func TestLogRedactsNumbers(t *testing.T) {
	for in, bad := range map[string]string{
		"WARN failed to decrypt from 15550101@s.whatsapp.net":  "15550101",
		"group 120363000000000001@g.us lid 10000000000102@lid": "10000000000102",
		"phone +15550199 called":                               "15550199",
	} {
		if out := Redact(in); strings.Contains(out, bad) {
			t.Fatalf("not redacted: %q", out)
		}
	}
	if Redact("history #12 stored: 345 new") != "history #12 stored: 345 new" {
		t.Fatal("redacted small counters")
	}
}

func TestNamesWorkerCopiesContactsAndGroups(t *testing.T) {
	e := newEnv(t, "")
	e.cli.ContactList = map[types.JID]types.ContactInfo{alice: {FullName: "Alice Example", PushName: "al"}}
	e.cli.Groups = []waclient.Group{{JID: groupA, Name: "Test Group"}}
	e.r.syncNamesOnce(context.Background(), time.Time{})
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM names WHERE full_name='Alice Example'`); n != 1 {
		t.Fatal("contact not copied")
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM chats WHERE name='Test Group'`); n != 1 {
		t.Fatal("group not copied")
	}
}

func TestLIDLinkRecorded(t *testing.T) {
	e := newEnv(t, "")
	e.cli.LIDs[bobLID] = bob
	e.cli.Emit(textMsg(bobLID, bobLID, "L1", t0, "via lid"))
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM jid_links WHERE lid=? AND pn=?`, bobLID.String(), bob.String()); n != 1 {
		t.Fatal("LID link not recorded")
	}
}

// Upgrade from a version that kept the list in config.json, with
// store_policy "allowed_only": until a list is set in the store nothing is
// dropped, and afterwards the chats the old config.json list allowed are
// still kept while that list is there (it may be adopted later). Reading is
// not affected by any of this.
func TestAllowedOnlyUpgradeKeepsMessages(t *testing.T) {
	e := newEnv(t, "")
	writeConfig(t, e.p, `{"store_policy":"allowed_only","read_policy":{"mode":"allowlist","allow":["+1 555 0101","120363000000000001@g.us"],"deny":["15550102"]}}`)
	carol := types.NewJID("15550103", types.DefaultUserServer)
	if r, err := e.d.Rules(context.Background()); err != nil || policy.Encode(*r) != policy.Encode(policy.Empty()) {
		t.Fatalf("the old list reached the store: %+v %v", r, err)
	}
	e.cli.Emit(textMsg(alice, alice, "U1", t0, "old allowed"))
	e.cli.Emit(textMsg(bob, bob, "U2", t0, "old denied"))
	e.cli.Emit(textMsg(groupA, bob, "U3", t0, "old denied sender in group"))
	for _, id := range []string{"U1", "U2", "U3"} {
		if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id=?`, id); n != 1 {
			t.Fatalf("%s dropped while no list was set in the store", id)
		}
	}
	// the person sets a list in the window: carol only
	ps := approval.NewPolicyStore(e.d.DB)
	e.d.Rules, e.d.ListSet = ps.Rules, ps.ListSet
	setList(t, approval.New(approval.Options{DB: e.d.DB, Policy: ps}), policy.Rules{Mode: policy.ModeAllowlist, Allow: []string{"15550103"}, Deny: []string{}})
	e.cli.Emit(textMsg(alice, alice, "S1", t0, "allowed by the old list"))
	e.cli.Emit(textMsg(carol, carol, "S2", t0, "allowed by the store"))
	e.cli.Emit(textMsg(bob, bob, "S3", t0, "allowed by neither"))
	e.cli.Emit(textMsg(groupA, bob, "S4", t0, "bob in the old group: denied by the old list, not by the store"))
	for id, want := range map[string]int{"S1": 1, "S2": 1, "S3": 0, "S4": 0} {
		if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id=?`, id); n != want {
			t.Errorf("%s: stored %d, want %d", id, n, want)
		}
	}
	// the old list removed from config.json: only the store list counts
	writeConfig(t, e.p, `{"store_policy":"allowed_only"}`)
	e.cli.Emit(textMsg(alice, alice, "R1", t0, "no longer allowed"))
	e.cli.Emit(textMsg(carol, carol, "R2", t0, "still allowed"))
	if count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id='R1'`) != 0 || count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id='R2'`) != 1 {
		t.Fatal("after the old list was removed")
	}
	// a damaged newest row: store everything again
	if _, err := e.d.DB.Exec(`INSERT INTO read_policy (at, rules, rules_sha256, paused, paused_at, change) VALUES (1, '{', 'x', 0, 0, 'setup')`); err != nil {
		t.Fatal(err)
	}
	ps2 := approval.NewPolicyStore(e.d.DB)
	e.d.Rules, e.d.ListSet = ps2.Rules, ps2.ListSet
	e.cli.Emit(textMsg(bob, bob, "D1", t0, "damaged list"))
	if count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id='D1'`) != 1 {
		t.Fatal("dropped while the list is damaged")
	}
}

// Only media of messages newer than media.auto_download_days is
// fetched by itself (default 14 days); older items are left for the reader
// to call not fetched, and nothing is asked of WhatsApp's servers for them.
func TestOnlyRecentMediaFetchedByItself(t *testing.T) {
	for _, c := range []struct {
		cfg  string
		days int
	}{{`{"media":{"auto_download":["image"]}}`, 14}, {`{"media":{"auto_download":["image"],"auto_download_days":3}}`, 3}} {
		e := newEnv(t, c.cfg)
		now := t0.AddDate(0, 0, 30)
		e.d.Now = func() time.Time { return now }
		e.cli.Media["/new"] = []byte("new picture")
		e.cli.Media["/old"] = []byte("old picture")
		recent := mediaMsg(alice, "NEW1", "/new", 11)
		recent.Info.Timestamp = now.AddDate(0, 0, -c.days).Add(time.Hour)
		old := mediaMsg(alice, "OLD1", "/old", 11)
		old.Info.Timestamp = now.AddDate(0, 0, -c.days).Add(-time.Hour)
		e.cli.Emit(recent)
		e.cli.Emit(old)
		if n := e.r.downloadBatch(context.Background()); n != 1 {
			t.Fatalf("%d days: saved %d, want only the recent one", c.days, n)
		}
		if count(t, e.d.DB, `SELECT COUNT(*) FROM media WHERE msg_id='NEW1'`) != 1 || count(t, e.d.DB, `SELECT COUNT(*) FROM media WHERE msg_id='OLD1'`) != 0 {
			t.Fatalf("%d days: the wrong item was fetched", c.days)
		}
		if n := count(t, e.d.DB, `SELECT COUNT(*) FROM media_failures WHERE msg_id='OLD1'`); n != 0 {
			t.Fatalf("%d days: an old item was tried (%d failures)", c.days, n)
		}
	}
}

// setList sets the readable-chat list as the window does: a change that
// shows more is asked for and then pressed.
func setList(t *testing.T, m *approval.Manager, r policy.Rules) {
	t.Helper()
	res, err := m.PolicySet(context.Background(), r)
	if err == nil && res.State == "needs_approval" {
		v := res.Pending
		var out *approval.Outcome
		if out, err = m.Approve(context.Background(), approval.Press{ID: v.ID, Hash: v.Hash, Token: v.Token, Place: approval.PlaceWindow}); err == nil && out.State != "done" {
			t.Fatalf("press the list: %+v", out)
		}
	} else if err == nil && res.State != "applied" && res.State != "unchanged" {
		t.Fatalf("set the list: %+v", res)
	}
	if err != nil {
		t.Fatalf("set the list: %v", err)
	}
}
