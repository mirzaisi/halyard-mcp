package appshell

// A real daemon process for the bridge tests: the test binary starts itself
// again with HALYARD_APPSHELL_TEST_DAEMON=1 and then runs internal/trial: the
// daemon wired exactly as cmd/halyard-daemon wires it (internal/wire), with
// the fake WhatsApp client, a random store key (no keychain) and made-up data,
// in a temporary folder. It never connects to WhatsApp. It stops when
// <home>/stop appears, or after 5 minutes.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"halyard/internal/daemon"
	"halyard/internal/ipc"
	"halyard/internal/paths"
	"halyard/internal/trial"
	"halyard/internal/wire"
)

const (
	envDaemon = "HALYARD_APPSHELL_TEST_DAEMON"
	envExit   = "HALYARD_APPSHELL_TEST_EXIT"
	// envUnpaired starts the child as a computer that is not linked yet.
	envUnpaired = "HALYARD_APPSHELL_TEST_UNPAIRED"
	// envLinkAfter (milliseconds): the unpaired child's fake links by itself
	// after that long, and the made-up chats arrive.
	envLinkAfter = "HALYARD_APPSHELL_TEST_LINK_AFTER"
	// testPairCode is the made-up code the unpaired child's fake offers.
	testPairCode = trial.PairCode
	// testVersion is the child's version (ping answers "pong <version>").
	testVersion = "0.0.0-test"
	// envMode: the child only holds Halyard's place, until <home>/stop
	// appears: "stuck" takes the lock and the pipe and never answers,
	// "starting" takes the lock and answers as a daemon that still opens its
	// store, "foreign" takes only the pipe and never answers (another
	// program in the way), "nopipe" takes the lock and has no pipe at all
	// (a daemon of this install that is alive but never opened its pipe).
	envMode = "HALYARD_APPSHELL_TEST_MODE"
)

func TestMain(m *testing.M) {
	if os.Getenv(envDaemon) == "1" {
		os.Exit(runTestDaemon())
	}
	os.Exit(m.Run())
}

func runTestDaemon() int {
	if m := os.Getenv(envMode); m != "" {
		return holdPlace(m)
	}
	if c := os.Getenv(envExit); c != "" {
		n, _ := strconv.Atoi(c)
		return n
	}
	p := paths.Resolve() // HALYARD_HOME and HALYARD_PIPE from the test
	ms, _ := strconv.Atoi(os.Getenv(envLinkAfter))
	return trial.Run(trial.Options{Paths: p, Version: testVersion, Unpaired: os.Getenv(envUnpaired) == "1", LinkAfter: time.Duration(ms) * time.Millisecond,
		StopFile: filepath.Join(p.Home, "stop"), MaxRun: 5 * time.Minute})
}

// testEnv is one temporary install with a pipe of its own.
type testEnv struct {
	home, bin, pipe string
	t               *testing.T
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	home := t.TempDir()
	e := &testEnv{home: home, bin: filepath.Join(home, "bin"), t: t}
	e.pipe = paths.At(home, "").Pipe
	if err := os.MkdirAll(e.bin, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HALYARD_HOME", home)
	t.Setenv("HALYARD_PIPE", "")
	return e
}

// installDaemon copies the test binary to bin/halyard-daemon(.exe), so
// "Start Halyard" starts a real process from the install folder.
func (e *testEnv) installDaemon() {
	e.t.Helper()
	self, err := os.Executable()
	if err != nil {
		e.t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(DaemonPath(e.bin), b, 0o700); err != nil {
		e.t.Fatal(err)
	}
}

// stopDaemon asks the child to stop and waits until its pipe is gone.
func (e *testEnv) stopDaemon() {
	_ = os.WriteFile(filepath.Join(e.home, "stop"), nil, 0o600)
	for i := 0; i < 100; i++ {
		c, err := ipc.Dial(e.pipe)
		if err != nil {
			break
		}
		c.Close()
		time.Sleep(100 * time.Millisecond)
	}
	// The pipe closes before the child lets go of its single-instance lock;
	// a daemon started in between would find it taken and exit quietly.
	p := paths.At(e.home, "")
	for i := 0; i < 100; i++ {
		if release, err := daemon.SingleInstance(p.InstanceID, p.LockFile); err == nil {
			release()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = os.Remove(filepath.Join(e.home, "stop"))
}

// pipeCall is a direct pipe call, as halyard-mcp or another program of the
// same user would make it.
func (e *testEnv) pipeCall(method string, params any) ipc.Response {
	e.t.Helper()
	c, err := ipc.Dial(e.pipe)
	if err != nil {
		e.t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	r, err := c.Call(context.Background(), method, params)
	if err != nil {
		e.t.Fatalf("%s: %v", method, err)
	}
	return r
}

func (e *testEnv) sent() int {
	e.t.Helper()
	n, err := strconv.Atoi(e.pipeCall(trial.MethodSent, nil).Text)
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *testEnv) draft(text string) string {
	e.t.Helper()
	r := e.pipeCall("draft.create", map[string]any{"to": "+15550101", "text": text})
	if r.IsError {
		e.t.Fatalf("draft: %s", r.Text)
	}
	var vs []view
	if err := json.Unmarshal([]byte(e.pipeCall("action.list", nil).Text), &vs); err != nil {
		e.t.Fatal(err)
	}
	for _, v := range vs {
		if v.Kind == kindSend && v.Text == text {
			return v.ID
		}
	}
	e.t.Fatalf("draft %q not listed", text)
	return ""
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if f() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// holdPlace is the child of envMode.
func holdPlace(mode string) int {
	p := paths.Resolve()
	if err := p.MkdirAll(); err != nil {
		return 2
	}
	if mode != "foreign" {
		release, err := daemon.SingleInstance(p.InstanceID, p.LockFile)
		if err != nil {
			return 0
		}
		defer release()
	}
	if mode == "starting" {
		f, err := wire.Open(p.Pipe, wire.FrontOptions{Version: testVersion})
		if err != nil {
			return 6
		}
		defer f.Close()
	} else if mode != "nopipe" {
		l, err := ipc.Listen(p.Pipe) // never accepted: a client connects and gets no answer
		if err != nil {
			return 6
		}
		defer l.Close()
	}
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(p.Home, "stop")); err == nil {
			break
		}
	}
	return 0
}
