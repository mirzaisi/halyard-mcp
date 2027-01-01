package daemon

// Regression tests for the real-link check. The fake client
// behaves like whatsmeow where it matters here: it keeps the context given
// to Connect for the whole connection and drops the connection when that
// context ends, and after a QR scan it dials again with that context before
// it reports events.Connected.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/ipc"
	"halyard/internal/tools"
	"halyard/internal/waclient"
)

// waitFor polls cond for up to 10 s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// startPairing opens a pairing session for a fresh, unpaired fake whose QR
// channel yields items, and runs one attempt. It returns a stop function
// that ends the run and returns its error.
func startPairing(t *testing.T, e *env, items []waclient.QRItem) func() error {
	t.Helper()
	e.cli.PN, e.cli.LoggedIn, e.cli.Connected = types.EmptyJID, false, false
	e.cli.QR = items
	e.cli.PairAs = ownPN
	ctx, cancel := context.WithCancel(context.Background())
	cctx, closeConn := ipc.WithConn(ctx)
	if _, err := e.d.PairBegin(cctx); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.d.runOnce(ctx) }()
	return func() error {
		cancel()
		closeConn()
		select {
		case err := <-done:
			return err
		case <-time.After(20 * time.Second):
			t.Fatal("runOnce did not return")
			return nil
		}
	}
}

// The connection made for pairing must survive the end of pairing.
func TestPairingConnectionSurvivesPairing(t *testing.T) {
	e := newEnv(t, "")
	stop := startPairing(t, e, []waclient.QRItem{{Event: "code", Code: "2@test-code", Timeout: time.Minute}, {Event: "success"}})
	defer stop()
	waitFor(t, "the pairing to be recorded", func() bool {
		var paired string
		return e.d.DB.QueryRow(`SELECT value FROM meta WHERE key='paired_as'`).Scan(&paired) == nil && paired != ""
	})
	time.Sleep(300 * time.Millisecond) // the reconnect after the scan, and a moment more
	if e.cli.ConnectCtxDone() {
		t.Fatal("the context given to Connect ended while the daemon still runs")
	}
	if e.cli.RedialFailedNow() {
		t.Fatal("the reconnect after the scan failed (whatsmeow: Failed to reconnect after 515 code)")
	}
	if !e.cli.IsConnected() || !e.cli.IsLoggedIn() {
		t.Fatal("not connected after pairing")
	}
	if st, _ := e.d.State(); st != "connected" {
		t.Fatalf("state %q after the library reported the connection", st)
	}
}

// The state says connected only after the library said so.
func TestPairingStateConnectedOnlyFromLibrary(t *testing.T) {
	e := newEnv(t, "")
	e.cli.RedialDelay = 1500 * time.Millisecond // the library reports Connected late
	stop := startPairing(t, e, []waclient.QRItem{{Event: "success"}})
	waitFor(t, "the session to end", func() bool {
		e.d.mu.Lock()
		defer e.d.mu.Unlock()
		return e.d.pairS != nil && !e.d.pairS.open()
	})
	time.Sleep(200 * time.Millisecond)
	if st, _ := e.d.State(); st == "connected" {
		t.Fatalf("state %q before the library reported the connection", st)
	}
	waitFor(t, "the library's Connected", func() bool { st, _ := e.d.State(); return st == "connected" })
	if err := stop(); err != nil {
		t.Fatalf("run: %v", err)
	}
}

// A passkey request during linking ends the session at once, with its
// own reason, instead of waiting until it looks like an expired code.
func TestPairingPasskeyRequestHasOwnReason(t *testing.T) {
	for _, ev := range []string{"passkey-request", "passkey-confirmation"} {
		e := newEnv(t, "")
		old := pairWindow
		pairWindow = 3 * time.Second
		e.cli.QRHold = true
		stop := startPairing(t, e, []waclient.QRItem{{Event: "code", Code: "2@test-code", Timeout: time.Minute}, {Event: ev}})
		started := time.Now()
		waitFor(t, "the session to end", func() bool {
			e.d.mu.Lock()
			defer e.d.mu.Unlock()
			return e.d.pairS != nil && !e.d.pairS.open()
		})
		e.d.mu.Lock()
		s := *e.d.pairS
		e.d.mu.Unlock()
		_ = stop()
		pairWindow = old
		if time.Since(started) > 2*time.Second {
			t.Fatalf("%s: the session waited for its window to end", ev)
		}
		if s.state != tools.PairFailed || s.reasonID != tools.PairEndPasskey {
			t.Fatalf("%s: session %q reason %q (%q)", ev, s.state, s.reasonID, s.reason)
		}
		if strings.Contains(s.reason, "pairing window") || strings.Contains(s.reason, "expired") {
			t.Fatalf("%s: reason reads as expired: %q", ev, s.reason)
		}
		if e.cli.IsConnected() {
			t.Fatalf("%s: still connected", ev)
		}
	}
}

// Every way a session ends has a stable reason id the window can map.
func TestPairStatusCarriesReasonID(t *testing.T) {
	e := newEnv(t, "")
	stop := startPairing(t, e, []waclient.QRItem{{Event: "timeout"}})
	waitFor(t, "the session to end", func() bool {
		e.d.mu.Lock()
		defer e.d.mu.Unlock()
		return e.d.pairS != nil && !e.d.pairS.open()
	})
	e.d.mu.Lock()
	st := e.d.pairStatusLocked(e.d.pairS, e.d.pairS.conn)
	e.d.mu.Unlock()
	_ = stop()
	if st.State != tools.PairClosed || st.ReasonID != tools.PairEndExpired {
		t.Fatalf("status %+v", st)
	}
}

// A locked or banned account is not told to link again, and no new
// pairing session opens for it; a device removed on the phone may link.
func TestLoggedOutByReason(t *testing.T) {
	cases := []struct {
		reason   events.ConnectFailureReason
		state    string
		pairable bool
	}{
		{events.ConnectFailureLoggedOut, tools.StateLoggedOut, true},
		{events.ConnectFailureMainDeviceGone, tools.StateLocked, false},
		{events.ConnectFailureUnknownLogout, tools.StateBanned, false},
	}
	for _, c := range cases {
		e := newEnv(t, "")
		err := runUntilReturn(t, e, func() { e.cli.Emit(&events.LoggedOut{Reason: c.reason}) })
		var fw *fatalWait
		if !errors.As(err, &fw) || fw.pairable != c.pairable {
			t.Fatalf("%d: %v", c.reason, err)
		}
		st, detail := e.d.State()
		if st != c.state {
			t.Fatalf("%d: state %q", c.reason, st)
		}
		if !c.pairable && strings.Contains(strings.ToLower(detail), "to link again") {
			t.Fatalf("%d: told to link again: %q", c.reason, detail)
		}
		// the library deleted the session: the next start is unpaired
		e.cli.PN, e.cli.LoggedIn = types.EmptyJID, false
		cctx, closeConn := ipc.WithConn(context.Background())
		_, perr := e.d.PairBegin(cctx)
		closeConn()
		if c.pairable && perr != nil {
			t.Fatalf("%d: pairing refused: %v", c.reason, perr)
		}
		if !c.pairable && !errors.Is(perr, errBlocked) {
			t.Fatalf("%d: pairing not refused: %v", c.reason, perr)
		}
		if !c.pairable {
			// the next attempt keeps the reason instead of "pairing needed"
			_ = e.d.runOnce(context.Background())
			if st, _ := e.d.State(); st != c.state {
				t.Fatalf("%d: state after restart %q", c.reason, st)
			}
			// a day later the person may try once the account works again
			e.d.Now = func() time.Time { return time.Now().Add(BlockedPairWait + time.Minute) }
			cctx, closeConn := ipc.WithConn(context.Background())
			if _, err := e.d.PairBegin(cctx); err != nil {
				t.Fatalf("%d: still refused a day later: %v", c.reason, err)
			}
			closeConn()
		}
	}
}

// The same unknown connect failure stops the automatic tries after
// SameFailureLimit attempts; a successful login resets the count.
func TestSameConnectFailureStops(t *testing.T) {
	e := newEnv(t, "")
	for i := 1; i <= SameFailureLimit; i++ {
		err := runUntilReturn(t, e, func() {
			e.cli.Emit(&events.ConnectFailure{Reason: events.ConnectFailureBadUserAgent, Message: "bad ua"})
		})
		var fw *fatalWait
		stopped := errors.As(err, &fw) && fw.stop
		if stopped != (i == SameFailureLimit) {
			t.Fatalf("attempt %d: %v", i, err)
		}
		st, _ := e.d.State()
		if i < SameFailureLimit && st != tools.StateConnectFailure || i == SameFailureLimit && st != tools.StateConnectStopped {
			t.Fatalf("attempt %d: state %q", i, st)
		}
	}
	// another code, or a login in between, starts the count again
	e2 := newEnv(t, "")
	for i := 0; i < 2*SameFailureLimit; i++ {
		err := runUntilReturn(t, e2, func() {
			e2.cli.Emit(&events.Connected{})
			e2.cli.Emit(&events.ConnectFailure{Reason: events.ConnectFailureBadUserAgent})
		})
		var fw *fatalWait
		if errors.As(err, &fw) && fw.stop {
			t.Fatalf("attempt %d stopped although logins came in between", i)
		}
	}
}

// A stop answer ends the supervisor's tries until the daemon starts again.
func TestSupervisorHonoursStop(t *testing.T) {
	e := newEnv(t, "")
	var calls int
	e.d.NewClient = func(context.Context, *config.Config) (waclient.Client, error) {
		calls++
		return nil, &fatalWait{reason: "test", stop: true}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	e.d.supervise(ctx)
	if calls != 1 {
		t.Fatalf("%d attempts after a stop", calls)
	}
}

// Connection events set the state.
func TestConnectionEventsSetState(t *testing.T) {
	e := newEnv(t, "")
	r := testRunner(e)
	e.cli.SetEventHandler(r.handle)
	for _, c := range []struct {
		evt   any
		state string
	}{
		{&events.Disconnected{}, tools.StateReconnecting},
		{&events.KeepAliveTimeout{ErrorCount: 2}, tools.StateReconnecting},
		{&events.KeepAliveRestored{}, tools.StateConnected},
	} {
		e.cli.Emit(c.evt)
		if st, _ := e.d.State(); st != c.state {
			t.Fatalf("%T: state %q", c.evt, st)
		}
	}
	err := runUntilReturn(t, e, func() {
		e.cli.Emit(&events.TemporaryBan{Code: events.TempBanSentToTooManyPeople, Expire: 10 * time.Minute})
	})
	var fw *fatalWait
	if !errors.As(err, &fw) || fw.wait < time.Hour || fw.pairable {
		t.Fatalf("temporary ban: %v", err)
	}
	if st, _ := e.d.State(); st != tools.StateTempBanned {
		t.Fatalf("temporary ban: state %q", st)
	}
}

// testRunner is a runner for handler tests outside runOnce.
func testRunner(e *env) *runner {
	return &runner{d: e.d, cli: e.cli, fatal: make(chan error, 4), historyKick: make(chan struct{}, 1), syncNames: make(chan struct{}, 1)}
}

// The first full app-state sync brings the contacts without any
// events.Contact; the names are copied right after it.
func TestAppStateSyncCompleteCopiesNames(t *testing.T) {
	e := newEnv(t, "")
	select { // drain an earlier kick
	case <-e.r.syncNames:
	default:
	}
	e.cli.Emit(&events.AppStateSyncComplete{Name: "critical_unblock_low"})
	select {
	case <-e.r.syncNames:
	default:
		t.Fatal("no name sync after the app-state sync")
	}
}

// An unavailable view-once message and an undecryptable one become
// placeholder rows next to the event; one the sender asked to hide does not.
func TestUndecryptableBecomesPlaceholder(t *testing.T) {
	e := newEnv(t, "")
	info := func(id string) types.MessageInfo {
		return types.MessageInfo{MessageSource: types.MessageSource{Chat: alice, Sender: alice}, ID: id, Timestamp: t0}
	}
	e.cli.Emit(&events.UndecryptableMessage{Info: info("VO1"), IsUnavailable: true, UnavailableType: events.UnavailableTypeViewOnce})
	e.cli.Emit(&events.UndecryptableMessage{Info: info("UD1")})
	e.cli.Emit(&events.UndecryptableMessage{Info: info("HD1"), DecryptFailMode: events.DecryptFailHide})
	for id, kind := range map[string]string{"VO1": archive.KindViewOnceUnavailable, "UD1": archive.KindUndecryptable} {
		if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id=? AND kind=? AND sender_jid=?`, archive.PlaceholderID(id), kind, alice.String()); n != 1 {
			t.Fatalf("%s: no %s placeholder", id, kind)
		}
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id LIKE 'HD1%'`); n != 0 {
		t.Fatal("a message the sender asked to hide got a placeholder")
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM message_events WHERE kind='undecryptable'`); n != 3 {
		t.Fatalf("%d undecryptable events", n)
	}
	// the real copy arrives later and is stored as usual
	e.cli.Emit(textMsg(alice, alice, "UD1", t0, "the real text"))
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id='UD1' AND kind='text'`); n != 1 {
		t.Fatal("the real copy was not stored")
	}
}

// History goes through whatsmeow's own parser (in the fake too). The
// real shapes: the own LID is the sender of own messages in LID chats; in a
// group the entry's participant wins over the key's; a group entry without
// a sender cannot be parsed and is kept as an event (no placeholder, since
// its sender could be a denied person); a zero time is not stored as 1970.
func TestHistoryRealParserShapes(t *testing.T) {
	e := newEnv(t, "")
	own := webMsg(bobLID, "HL1", true, t0, "own message in a LID chat")
	grp := webMsg(groupA, "HG1", false, t0, "group message")
	grp.Message.Participant = proto.String(alice.String())
	grp.Message.Key.Participant = proto.String(bob.String())
	noSender := webMsg(groupA, "HG2", false, t0, "group message without a sender")
	zero := webMsg(alice, "HZ1", false, time.Unix(0, 0), "no time")
	zero.Message.MessageTimestamp = proto.Uint64(0)
	e.cli.History["/hr"] = chunk(map[types.JID][]*waHistorySync.HistorySyncMsg{bobLID: {own}, groupA: {grp, noSender}, alice: {zero}})
	e.cli.Emit(histNotif("/hr"))
	e.r.processHistoryQueue(context.Background())
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id='HL1' AND sender_jid=? AND from_me=1`, ownLID.String()); n != 1 {
		t.Fatal("own message in a LID chat: the sender is not the own LID")
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id='HG1' AND sender_jid=?`, alice.String()); n != 1 {
		t.Fatal("group entry: the participant did not win over the key's")
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id LIKE 'HG2%'`); n != 0 {
		t.Fatal("a group entry without a sender became a message line")
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM message_events WHERE event_msg_id='HG2' AND kind='unparsed_history'`); n != 1 {
		t.Fatal("the unparsable entry was not kept")
	}
	var ts int64
	_ = e.d.DB.QueryRow(`SELECT ts FROM messages WHERE msg_id='HZ1'`).Scan(&ts)
	if ts <= 0 {
		t.Fatalf("zero time stored as %d", ts)
	}
}

// A disappearing message is stored like any other, with an event that
// carries its timer: from the context info, 24 hours when it came wrapped
// as disappearing without a timer, and from the history entry's timer.
// An ordinary message gets no such event.
func TestDisappearingMessageKeepsItsTimer(t *testing.T) {
	e := newEnv(t, "")
	wrapped := func(id string, inner *waE2E.Message) *events.Message {
		v := textMsg(alice, alice, id, t0, "")
		v.RawMessage = &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: inner}}
		return v.UnwrapRaw()
	}
	withTimer := wrapped("DT1", &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("seven days"),
		ContextInfo: &waE2E.ContextInfo{Expiration: proto.Uint32(604800)}}})
	noTimer := wrapped("DT2", &waE2E.Message{Conversation: proto.String("no timer given")})
	img := textMsg(alice, alice, "DT3", t0, "")
	img.Message = &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("a photo"), ContextInfo: &waE2E.ContextInfo{Expiration: proto.Uint32(86400)}}}
	for _, v := range []*events.Message{withTimer, noTimer, img, textMsg(alice, alice, "DT4", t0, "ordinary")} {
		if !e.cli.Emit(v) {
			t.Fatalf("%s not stored", v.Info.ID)
		}
	}
	hist := webMsg(alice, "DT5", false, t0, "from history")
	hist.Message.EphemeralDuration = proto.Uint32(7776000)
	e.cli.History["/hd"] = chunk(map[types.JID][]*waHistorySync.HistorySyncMsg{alice: {hist}})
	e.cli.Emit(histNotif("/hd"))
	e.r.processHistoryQueue(context.Background())
	for id, want := range map[string]string{"DT1": "604800", "DT2": "86400", "DT3": "86400", "DT5": "7776000"} {
		if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id=?`, id); n != 1 {
			t.Fatalf("%s: the message itself is not stored", id)
		}
		if n := count(t, e.d.DB, `SELECT COUNT(*) FROM message_events WHERE target_id=? AND kind=? AND body=?`, id, archive.EventDisappearing, want); n != 1 {
			t.Fatalf("%s: no disappearing event with timer %s", id, want)
		}
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM message_events WHERE target_id='DT4'`); n != 0 {
		t.Fatal("an ordinary message is marked as disappearing")
	}
}

// Hosted JIDs (whatsmeow maps them only for direct chats)
// are stored in the ordinary form at intake: the message's sender, the
// sender's name, the events a hosted person makes and a read mark from a
// hosted chat, live and from history.
func TestHostedJIDsStoredAsOrdinary(t *testing.T) {
	e := newEnv(t, "")
	bobHosted := types.NewJID("15550102", types.HostedServer)
	bobHostedLID := types.NewJID("10000000000102", types.HostedLIDServer)
	aliceHosted := types.NewJID("15550101", types.HostedServer)
	for _, v := range []*events.Message{
		textMsg(groupA, bobHosted, "HO1", t0, "from a hosted participant"),
		textMsg(groupA, bobHostedLID, "HO2", t0, "from a hosted LID participant"),
		textMsg(aliceHosted, aliceHosted, "HO3", t0, "a hosted direct chat"),
	} {
		if !e.cli.Emit(v) {
			t.Fatalf("%s not stored", v.Info.ID)
		}
	}
	react := textMsg(groupA, bobHosted, "HR1", t0, "")
	react.Message = &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: proto.String("+1"), Key: &waCommon.MessageKey{ID: proto.String("HO1")}}}
	e.cli.Emit(react)
	hist := webMsg(groupA, "HH1", false, t0, "hosted participant in history")
	hist.Message.Participant = proto.String(bobHosted.String())
	e.cli.History["/ho"] = chunk(map[types.JID][]*waHistorySync.HistorySyncMsg{groupA: {hist}})
	e.cli.Emit(histNotif("/ho"))
	e.r.processHistoryQueue(context.Background())

	for id, want := range map[string]string{"HO1": bob.String(), "HO2": bobLID.String(), "HO3": alice.String(), "HH1": bob.String()} {
		if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id=? AND sender_jid=?`, id, want); n != 1 {
			t.Fatalf("%s: the sender is not stored as %s", id, want)
		}
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM messages WHERE msg_id='HO3' AND chat_jid=?`, alice.String()); n != 1 {
		t.Fatal("a hosted direct chat is not stored in the ordinary form")
	}
	if n := count(t, e.d.DB, `SELECT COUNT(*) FROM message_events WHERE event_msg_id='HR1' AND actor_jid=?`, bob.String()); n != 1 {
		t.Fatal("a hosted person's reaction is not stored with the ordinary actor")
	}
	for _, j := range []string{bob.String(), bobLID.String(), alice.String()} {
		if n := count(t, e.d.DB, `SELECT COUNT(*) FROM names WHERE jid=?`, j); n != 1 {
			t.Fatalf("no name under %s", j)
		}
	}
	for _, tbl := range []string{"messages", "names", "chats", "message_events"} {
		col := map[string]string{"messages": "sender_jid", "names": "jid", "chats": "jid", "message_events": "actor_jid"}[tbl]
		if n := count(t, e.d.DB, `SELECT COUNT(*) FROM `+tbl+` WHERE `+col+` LIKE '%@hosted%'`); n != 0 {
			t.Fatalf("%d hosted JIDs left in %s", n, tbl)
		}
	}
}
