package appshell

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"halyard/internal/card"
	"halyard/internal/ipc"
	"halyard/internal/setup"
	"halyard/internal/tools"
)

// withSetup gives the shell a made-up person's folders and a stand-in for
// schtasks: no real task is ever registered.
func withSetup(t *testing.T, sh *Shell, run func([]string) error) {
	t.Helper()
	home := t.TempDir()
	sh.Setup = &Setup{Env: setup.Env{OS: runtime.GOOS, Home: home, AppData: filepath.Join(home, "Roaming"),
		LocalAppData: filepath.Join(home, "Local"), User: `TESTPC\tester`, UID: 501}}
	sh.Run = run
}

// Start at sign-in is a switch in the window. The
// state says on, off or unknown truthfully, also while the daemon is down.
func TestAutostartFromTheWindow(t *testing.T) {
	e := newTestEnv(t)
	sh, _ := newShell(e)
	if a := get(okData(t, page(t, sh, "state", nil)), "autostart"); a.(map[string]any)["available"] != false || a.(map[string]any)["on"] != nil {
		t.Fatalf("without setup: %v", a)
	}
	var ran [][]string
	withSetup(t, sh, func(argv []string) error { ran = append(ran, argv); return nil })
	if on := get(okData(t, page(t, sh, "state", nil)), "autostart", "on"); on != false {
		t.Fatalf("fresh install: on = %v", on)
	}
	if r := okData(t, page(t, sh, "setAutostart", map[string]bool{"on": true})); r["ok"] != true || r["on"] != true {
		t.Fatalf("switch on: %v", r)
	}
	a, _ := sh.autostartFor()
	if !slices.EqualFunc(ran, a.Register, slices.Equal) {
		t.Fatalf("ran %v, want %v", ran, a.Register)
	}
	if on := get(okData(t, page(t, sh, "state", nil)), "autostart", "on"); on != true {
		t.Fatalf("after on: %v", on)
	}
	// the same definition as `halyard setup --autostart on`: the daemon next to the window
	if !strings.Contains(string(a.Content), "halyard-daemon") && !strings.Contains(decodeLE(a.Content), "halyard-daemon") {
		t.Fatal("the definition does not start halyard-daemon")
	}
	ran = nil
	if r := okData(t, page(t, sh, "setAutostart", map[string]bool{"on": false})); r["ok"] != true || r["on"] != false {
		t.Fatalf("switch off: %v", r)
	}
	if !slices.EqualFunc(ran, a.Unregister, slices.Equal) {
		t.Fatalf("ran %v, want %v", ran, a.Unregister)
	}
	// a refused registration is said, and nothing claims it is on
	sh.Run = func([]string) error { return errors.New("access denied") }
	if r := okData(t, page(t, sh, "setAutostart", map[string]bool{"on": true})); r["ok"] != false || r["on"] != false || r["error"] != codeInternal {
		t.Fatalf("refused: %v", r)
	}
	// a file for another install folder: neither on nor off is claimed
	if err := os.WriteFile(a.Path, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if on := get(okData(t, page(t, sh, "state", nil)), "autostart", "on"); on != nil {
		t.Fatalf("other definition: %v", on)
	}
	if r := page(t, sh, "setAutostart", map[string]any{}); r.OK || r.Error.Code != codeInvalid {
		t.Fatalf("no value: %+v", r)
	}
}

// The trial's window leaves start at sign-in alone: no command runs, no
// file is written, and the page is told that it is not available.
func TestTrialNeverTouchesAutostart(t *testing.T) {
	e := newTestEnv(t)
	sh, _ := newShell(e)
	withSetup(t, sh, func(argv []string) error { t.Errorf("ran %v", argv); return nil })
	real, ok := sh.autostartFor()
	if !ok {
		t.Fatal("the test install has no start at sign-in")
	}
	sh.NoAutostart = true
	if a := get(okData(t, page(t, sh, "state", nil)), "autostart"); a.(map[string]any)["available"] != false || a.(map[string]any)["on"] != nil {
		t.Fatalf("state in the trial: %v", a)
	}
	for _, on := range []bool{true, false} {
		if r := okData(t, page(t, sh, "setAutostart", map[string]bool{"on": on})); r["ok"] != false || r["error"] != codeNotAvailable {
			t.Fatalf("setAutostart %v in the trial: %v", on, r)
		}
	}
	if _, err := os.Stat(real.Path); !os.IsNotExist(err) {
		t.Fatalf("the trial wrote %s: %v", real.Path, err)
	}
}

func decodeLE(b []byte) string {
	var sb strings.Builder
	for i := 2; i+1 < len(b); i += 2 {
		sb.WriteRune(rune(b[i]) | rune(b[i+1])<<8)
	}
	return sb.String()
}

// stubDaemon answers the window's state calls with a chosen connection
// word, config state and card switch; every other method is unknown. The
// card methods answer as the daemon does (internal/approval/card.go): card.get gives the setting, card.set takes exactly
// {"on": bool} and answers a policy result.
func stubDaemon(t *testing.T, word, cfg string, card *cardSetting) string {
	t.Helper()
	return rawPipe(t, func(r ipc.Request) string {
		switch r.Method {
		case "ping":
			return answerText(r.ID, "pong "+testVersion, false)
		case tools.OwnerState:
			return answerText(r.ID, word, false)
		case tools.OwnerConfig:
			if cfg == "" {
				break
			}
			return answerText(r.ID, cfg, false)
		case tools.CardGet:
			if card == nil {
				break
			}
			b, _ := json.Marshal(card)
			return answerText(r.ID, string(b), false)
		case tools.CardSet:
			if card == nil {
				break
			}
			var in struct {
				On *bool `json:"on"`
			}
			dec := json.NewDecoder(strings.NewReader(string(r.Params)))
			dec.DisallowUnknownFields()
			if dec.Decode(&in) != nil || in.On == nil {
				return answerText(r.ID, "invalid arguments: on is required", true)
			}
			state := "off"
			if *in.On {
				state = "on"
			}
			card.Switch, card.Since = state, 1798200000
			return answerText(r.ID, `{"state":"`+state+`","pending":null}`, false)
		}
		return answerText(r.ID, "unknown method", true)
	})
}

// Locked and banned accounts have their own states and sending is off for
// them; the page never offers to link again there.
func TestAccountStatesAndSending(t *testing.T) {
	for word, want := range map[string][2]any{
		tools.StateConnected:      {"connected", true},
		tools.StateLocked:         {"locked", false},
		tools.StateBanned:         {"banned", false},
		tools.StateTempBanned:     {"restricted", true},
		tools.StateStreamReplaced: {"replaced", true},
		tools.StateConnectStopped: {"stopped_trying", true},
		tools.StateLoggedOut:      {"logged_out", false},
		tools.StateNeedsPairing:   {"not_linked", false},
	} {
		sh := &Shell{Pipe: stubDaemon(t, word, "", nil), Version: testVersion}
		t.Cleanup(sh.Close)
		st := okData(t, page(t, sh, "state", nil))
		if get(st, "link", "state") != want[0] || get(st, "sending", "on") != want[1] {
			t.Errorf("%s: link %v sending %v", word, get(st, "link", "state"), st["sending"])
		}
		if word == tools.StateLocked || word == tools.StateBanned {
			if get(st, "sending", "why") != want[0] {
				t.Errorf("%s: sending why %v", word, get(st, "sending", "why"))
			}
		}
	}
}

// A mistake in config.json reaches the window with the file,
// line and column, from the daemon or, while it is down, from the file.
func TestConfigMistakeReachesTheWindow(t *testing.T) {
	broken := `{"state":"broken","path":"C:\\Users\\demo\\Halyard\\config.json","line":3,"column":3,"error":"unknown field \"time_zone\""}`
	sh := &Shell{Pipe: stubDaemon(t, "connected", broken, nil), Version: testVersion}
	t.Cleanup(sh.Close)
	st := okData(t, page(t, sh, "state", nil))
	if get(st, "config", "state") != "broken" || get(st, "config", "line") != float64(3) || get(st, "config", "column") != float64(3) ||
		!strings.HasSuffix(get(st, "config", "path").(string), "config.json") || !strings.Contains(get(st, "config", "detail").(string), "time_zone") {
		t.Fatalf("broken config: %v", st["config"])
	}
	ok := &Shell{Pipe: stubDaemon(t, "connected", `{"state":"ok"}`, nil), Version: testVersion}
	t.Cleanup(ok.Close)
	if c := okData(t, page(t, ok, "state", nil))["config"].(map[string]any); c["state"] != "ok" || c["path"] != nil {
		t.Fatalf("good config: %v", c)
	}

	// the daemon is down: the window reads the file itself
	e := newTestEnv(t)
	down, _ := newShell(e)
	if get(okData(t, page(t, down, "state", nil)), "config", "state") != "unknown" {
		t.Fatal("no config path: the state is not unknown")
	}
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte("{\n  \"language\": \"en\",\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	down.ConfigPath = p
	c := okData(t, page(t, down, "state", nil))["config"].(map[string]any)
	if c["state"] != "broken" || c["path"] != p || c["line"] != float64(3) {
		t.Fatalf("down, broken file: %v", c)
	}
	_ = os.WriteFile(p, []byte(`{"language":"en"}`), 0o600)
	if c := okData(t, page(t, down, "state", nil))["config"].(map[string]any); c["state"] != "ok" {
		t.Fatalf("down, good file: %v", c)
	}
}

// A daemon that cannot start because the store's key is missing (a moved
// or copied data folder, exit 8) gets its own screen, not the keychain one.
func TestKeyMissingHasItsOwnScreen(t *testing.T) {
	e := newTestEnv(t)
	sh, _ := newShell(e)
	e.installDaemon()
	t.Setenv(envDaemon, "1")
	t.Setenv(envExit, "8")
	if r := okData(t, page(t, sh, "startDaemon", nil)); r["ok"] != false || r["reason"] != "key_missing" {
		t.Fatalf("exit 8: %v", r)
	}
	if st := okData(t, page(t, sh, "state", nil)); get(st, "daemon", "state") != "key_missing" {
		t.Fatalf("state after exit 8: %v", st["daemon"])
	}
	if tools.ExitKeyMissing != exitKeyMissing || tools.ExitKeychain != exitKeychain || tools.ExitPipe != exitPipe {
		t.Fatal("the window's exit codes differ from internal/tools")
	}
}

// Linking: a passkey request and a locked or banned account have their own
// failure texts.
func TestPairReasons(t *testing.T) {
	for st, want := range map[pairStatus]string{
		{ReasonID: tools.PairEndPasskey, Reason: "WhatsApp asked for a passkey"}: "passkey",
		{ReasonID: tools.PairEndExpired}:                                         "expired",
		{ReasonID: tools.PairEndNoInternet}:                                      "no_internet",
		{ReasonID: tools.PairEndOutdated}:                                        "outdated",
		{ReasonID: tools.PairEndRefused, Reason: "anything"}:                     "refused",
		{Reason: "the QR codes expired"}:                                         "expired",
	} {
		if got := pairCodeOf(st); got != want {
			t.Errorf("%+v: %s, want %s", st, got, want)
		}
	}
	if got := pairError("WhatsApp has locked or banned this account, so linking again is not offered now; open WhatsApp on the phone first"); got != "blocked" {
		t.Errorf("blocked: %s", got)
	}
}

// The Send card switch, against a stand-in for the daemon's card.get and
// card.set: never switched (on only in the checked AI clients), switched off and on again from the window; an older daemon ("unknown method") says it is not there; any other
// error says the state could not be read.
func TestCardSwitch(t *testing.T) {
	card := &cardSetting{Checked: []string{"Checked AI"}}
	sh := &Shell{Pipe: stubDaemon(t, "connected", "", card), Version: testVersion}
	t.Cleanup(sh.Close)
	if c := okData(t, page(t, sh, "card", nil)); c["available"] != true || c["unreadable"] != false || c["on"] != false || c["chosen"] != false || c["since"] != nil ||
		fmt.Sprint(c["checked"]) != "[Checked AI]" {
		t.Fatalf("card never switched: %v", c)
	}
	if r := okData(t, page(t, sh, "setCard", map[string]bool{"on": false})); r["ok"] != true || card.Switch != "off" {
		t.Fatalf("switch off: %v, daemon %+v", r, card)
	}
	if c := okData(t, page(t, sh, "card", nil)); c["on"] != false || c["chosen"] != true || c["since"] != float64(1798200000000) {
		t.Fatalf("after off: %v", c)
	}
	if r := okData(t, page(t, sh, "setCard", map[string]bool{"on": true})); r["ok"] != true || card.Switch != "on" {
		t.Fatalf("switch on: %v, daemon %+v", r, card)
	}
	if r := page(t, sh, "setCard", map[string]any{"on": "yes"}); r.OK {
		t.Fatal("a string was accepted")
	}
	if r := page(t, sh, "setCard", map[string]any{"enabled": false}); r.OK {
		t.Fatal("the old field name was accepted")
	}
	old := &Shell{Pipe: stubDaemon(t, "connected", "", nil), Version: testVersion}
	t.Cleanup(old.Close)
	if c := okData(t, page(t, old, "card", nil)); c["available"] != false || c["unreadable"] != false {
		t.Fatalf("older daemon: %v", c)
	}
	if r := okData(t, page(t, old, "setCard", map[string]bool{"on": true})); r["ok"] != false || r["error"] != codeNotAvailable {
		t.Fatalf("older daemon, set: %v", r)
	}
	// Other errors, also ones with the same page code as "unknown method",
	// and an answer that is not the setting: neither on nor off is claimed.
	for _, text := range []string{"the card setting cannot be read", "this can only be confirmed in Halyard's window", "invalid arguments", "unknown method, or not"} {
		broken := &Shell{Pipe: rawPipe(t, func(r ipc.Request) string {
			if r.Method == "ping" {
				return answerText(r.ID, "pong "+testVersion, false)
			}
			return answerText(r.ID, text, true)
		}), Version: testVersion}
		t.Cleanup(broken.Close)
		if c := okData(t, page(t, broken, "card", nil)); c["available"] != true || c["unreadable"] != true || c["on"] != nil || c["chosen"] != nil {
			t.Fatalf("%q: %v", text, c)
		}
	}
	notSetting := &Shell{Pipe: rawPipe(t, func(r ipc.Request) string { return answerText(r.ID, "on", false) }), Version: testVersion}
	t.Cleanup(notSetting.Close)
	if c := okData(t, page(t, notSetting, "card", nil)); c["available"] != true || c["unreadable"] != true {
		t.Fatalf("an answer that is not the setting: %v", c)
	}
	down := &Shell{Pipe: `\\.\pipe\halyard-appshell-test-none-status`}
	if runtime.GOOS != "windows" {
		down.Pipe = filepath.Join(t.TempDir(), "none.sock")
	}
	t.Cleanup(down.Close)
	if r := page(t, down, "card", nil); r.OK || r.Error.Code != codeStopped {
		t.Fatalf("down: %+v", r)
	}
}

// The Send card switch against a real daemon process (not a stand-in): the
// window's names and fields are the daemon's, the card is never switched
// (on only in the checked AI clients, named as the window shows them:
// "Claude Desktop"), and switching it off and on again is what the daemon then has in
// force. test/card/run.mjs case "settings-switch" shows the card in the chat
// following it.
func TestCardSwitchAgainstRealDaemon(t *testing.T) {
	e := newTestEnv(t)
	sh, _ := newShell(e)
	startDaemon(t, e, sh)
	if c := okData(t, page(t, sh, "card", nil)); c["available"] != true || c["unreadable"] != false || c["on"] != false || c["chosen"] != false || c["since"] != nil ||
		fmt.Sprint(c["checked"]) != fmt.Sprint(card.ShownNames()) || fmt.Sprint(c["checked"]) != "[Claude Desktop]" {
		t.Fatalf("card never switched: %v", c)
	}
	for _, on := range []bool{false, true, true} {
		if r := okData(t, page(t, sh, "setCard", map[string]bool{"on": on})); r["ok"] != true {
			t.Fatalf("switch %v: %v", on, r)
		}
		c := okData(t, page(t, sh, "card", nil))
		if c["on"] != on || c["since"] == nil || c["unreadable"] != false {
			t.Fatalf("after switching %v: %v", on, c)
		}
		var got struct{ On bool }
		if r := e.pipeCall(tools.CardGet, struct{}{}); r.IsError || json.Unmarshal([]byte(r.Text), &got) != nil || got.On != on {
			t.Fatalf("the daemon has %q after switching %v", r.Text, on)
		}
	}
}

// A draft declined elsewhere while the window's list refresh (the watch
// loop) already dropped this window's opening: Send still says "declined",
// not "open it again", and the page shows the declined outcome. Found by the
// full suite as a timing failure of TestBridgeAgainstRealDaemon;
// this makes the order fixed.
func TestDeclinedElsewhereAfterTheListRefreshed(t *testing.T) {
	e := newTestEnv(t)
	sh, _ := newShell(e)
	startDaemon(t, e, sh)
	if r := confirmRes(t, sh, "policy.widen", map[string]any{"add": []string{"15550101@s.whatsapp.net"}}); r["ok"] != true {
		t.Fatalf("widen: %v", r)
	}
	id := e.draft("Declined in the chat")
	d := openDraft(t, sh, id)
	if r := e.pipeCall("action.decline", map[string]string{"id": id}); r.IsError {
		t.Fatal(r.Text)
	}
	page(t, sh, "drafts", nil) // what the watch loop does every Poll: the opening is dropped
	if r := sendRes(t, sh, id, d.Hash); r["ok"] != false || r["reason"] != "declined" {
		t.Fatalf("send: %v", r)
	}
	if got := openDraft(t, sh, id); got.State != "declined" {
		t.Fatalf("the page shows %q", got.State)
	}
	if e.sent() != 0 {
		t.Fatal("something was sent")
	}
}

// Start at sign-in that is on with an older Halyard's task (priority 7) is
// brought up to date by the window, once, without a question.
func TestWindowBringsAnOlderTaskUpToDate(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the task's older definition is the Windows one")
	}
	e := newTestEnv(t)
	sh, _ := newShell(e)
	var ran [][]string
	withSetup(t, sh, func(argv []string) error { ran = append(ran, argv); return nil })
	a, ok := sh.autostartFor()
	if !ok {
		t.Fatal("no start at sign-in in the test install")
	}
	// what Halyard wrote before 28 Dec 2026: priority 7, started at sign-in only
	now := decodeLE(a.Content)
	from, to := strings.Index(now, "    <TimeTrigger>"), strings.Index(now, "  </Triggers>")
	if from < 0 || to < from {
		t.Fatal("no time trigger in the task")
	}
	old := []byte(strings.Replace(now[:from]+now[to:], "<Priority>4</Priority>", "<Priority>7</Priority>", 1))
	if err := os.MkdirAll(filepath.Dir(a.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.Path, encodeLE(string(old)), 0o600); err != nil {
		t.Fatal(err)
	}
	if !setup.Outdated(a) {
		t.Fatal("the test's older task is not seen as older")
	}
	if on := get(okData(t, page(t, sh, "state", nil)), "autostart", "on"); on != true {
		t.Fatalf("after the update: on = %v", on)
	}
	if !slices.EqualFunc(ran, a.Register, slices.Equal) {
		t.Fatalf("ran %v, want %v", ran, a.Register)
	}
	if st, err := setup.CheckAutostart(a); st != setup.AutostartInstalled || err != nil {
		t.Fatalf("file after the update: %v %v", st, err)
	}
	page(t, sh, "state", nil)
	if len(ran) != len(a.Register) {
		t.Fatalf("updated again: %v", ran)
	}
}

func encodeLE(s string) []byte {
	out := []byte{0xFF, 0xFE}
	for _, c := range utf16.Encode([]rune(s)) {
		out = append(out, byte(c), byte(c>>8))
	}
	return out
}
