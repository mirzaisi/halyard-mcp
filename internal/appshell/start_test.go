package appshell

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"halyard/internal/ipc"
)

// fastStart lowers Start's waits for one test.
func fastStart(t *testing.T) {
	t.Helper()
	w, a := NotAnswerWait, NotAnswerAfter
	NotAnswerWait, NotAnswerAfter = time.Second, 0
	t.Cleanup(func() { NotAnswerWait, NotAnswerAfter = w, a })
}

// holder starts a child that only holds Halyard's place (envMode), from
// exe, and waits until its pipe is there. It is stopped when the test ends.
func holder(t *testing.T, e *testEnv, exe, mode string) chan struct{} {
	t.Helper()
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), envDaemon+"=1", envMode+"="+mode)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	t.Cleanup(func() {
		_ = os.WriteFile(filepath.Join(e.home, "stop"), nil, 0o600)
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
		}
		_ = os.Remove(filepath.Join(e.home, "stop"))
	})
	for i := 0; i < 100; i++ {
		if c, err := ipc.Dial(e.pipe); err == nil {
			c.Close()
			return ended
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the %s child's pipe did not appear", mode)
	return nil
}

func alive(ended chan struct{}) bool {
	select {
	case <-ended:
		return false
	default:
		return true
	}
}

// A daemon that is starting (it answers, still opening its store) is shown
// as starting, with what it does, and Start waits for it instead of
// starting a second copy.
func TestStartAgainstAStartingDaemon(t *testing.T) {
	old := StartWait
	StartWait = time.Second // this child never gets ready
	defer func() { StartWait = old }()
	e := newTestEnv(t)
	sh, _ := newShell(e)
	e.installDaemon()
	holder(t, e, DaemonPath(e.bin), "starting")
	st := okData(t, page(t, sh, "state", nil))
	if get(st, "daemon", "state") != "starting" || get(st, "daemon", "doing") != "opening_store" {
		t.Fatalf("state while starting: %v", st["daemon"])
	}
	if r := okData(t, page(t, sh, "startDaemon", nil)); r["ok"] != true {
		t.Fatalf("start while starting: %v", r)
	}
	if st := okData(t, page(t, sh, "state", nil)); get(st, "daemon", "state") != "starting" {
		t.Fatalf("after Start: %v", st["daemon"])
	}
}

// A daemon of this install that holds the lock and the pipe but does not
// answer is "not answering"; Start says it restarts it, ends exactly that
// process and starts it again, and the new one answers.
func TestStartRestartsAStuckDaemonOfThisInstall(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the window lists and ends processes on Windows only")
	}
	fastStart(t)
	e := newTestEnv(t)
	sh, ev := newShell(e)
	e.installDaemon()
	stuck := holder(t, e, DaemonPath(e.bin), "stuck")
	if st := okData(t, page(t, sh, "state", nil)); get(st, "daemon", "state") != "not_answering" {
		t.Fatalf("state of a stuck daemon: %v", st["daemon"])
	}
	t.Setenv(envDaemon, "1")
	t.Cleanup(e.stopDaemon)
	if r := okData(t, page(t, sh, "startDaemon", nil)); r["ok"] != true {
		t.Fatalf("restart: %v", r)
	}
	time.Sleep(100 * time.Millisecond)
	if alive(stuck) {
		t.Fatal("the stuck daemon was not ended")
	}
	if st := okData(t, page(t, sh, "state", nil)); get(st, "daemon", "state") != "running" {
		t.Fatalf("after the restart: %v", st["daemon"])
	}
	if !ev.has("state", "") {
		t.Fatal("the page was not told")
	}
}

// Another program (not this install's daemon) holds the pipe and does not
// answer: it is never ended; Start says something is in Halyard's way.
func TestStartNeverEndsAForeignProcess(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the window lists and ends processes on Windows only")
	}
	fastStart(t)
	e := newTestEnv(t)
	sh, _ := newShell(e)
	e.installDaemon()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	foreign := holder(t, e, self, "foreign") // the test binary, outside the install's bin folder
	if st := okData(t, page(t, sh, "state", nil)); get(st, "daemon", "state") != "pipe_taken" {
		t.Fatalf("state with a foreign pipe: %v", st["daemon"])
	}
	t.Setenv(envDaemon, "1")
	if r := okData(t, page(t, sh, "startDaemon", nil)); r["ok"] != false || r["reason"] != "pipe_taken" {
		t.Fatalf("start with a foreign pipe: %v", r)
	}
	if !alive(foreign) {
		t.Fatal("a foreign process was ended")
	}
	if st := okData(t, page(t, sh, "state", nil)); get(st, "daemon", "state") != "pipe_taken" {
		t.Fatalf("state after Start: %v", st["daemon"])
	}
}

// A daemon this install started that runs but never answers ends Start with
// "not answering" (Restart is the next step), never with silence.
func TestStartSaysWhenTheNewDaemonDoesNotAnswer(t *testing.T) {
	old := StartWait
	StartWait = time.Second
	defer func() { StartWait = old }()
	e := newTestEnv(t)
	sh, _ := newShell(e)
	e.installDaemon()
	t.Setenv(envDaemon, "1")
	t.Setenv(envMode, "stuck")
	t.Cleanup(func() {
		_ = os.WriteFile(filepath.Join(e.home, "stop"), nil, 0o600)
		time.Sleep(300 * time.Millisecond)
	})
	r := okData(t, page(t, sh, "startDaemon", nil))
	if r["ok"] != false || r["reason"] != "not_answering" {
		t.Fatalf("start of a daemon that does not answer: %v", r)
	}
	if st := okData(t, page(t, sh, "state", nil)); get(st, "daemon", "state") != "not_answering" {
		t.Fatalf("state: %v", st["daemon"])
	}
}

// A daemon of this install that is alive but has no pipe at all (the probe
// finds nothing: probeAbsent) is shown as not answering, never as stopped;
// Restart ends exactly that process and starts a new one, which answers.
func TestRestartEndsALiveDaemonWithoutAPipe(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the window lists and ends processes on Windows only")
	}
	fastStart(t)
	e := newTestEnv(t)
	sh, _ := newShell(e)
	e.installDaemon()
	exe := DaemonPath(e.bin)
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), envDaemon+"=1", envMode+"=nopipe")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	t.Cleanup(func() {
		_ = os.WriteFile(filepath.Join(e.home, "stop"), nil, 0o600)
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
		}
	})
	var mine Proc
	for i := 0; i < 100 && mine.PID == 0; i++ {
		own, _ := sh.procs().Find(exe)
		for _, p := range own {
			if p.PID == cmd.Process.Pid {
				mine = p
			}
		}
		if mine.PID == 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if mine.PID == 0 {
		t.Fatal("the child without a pipe was not found")
	}
	if p := sh.probe(t.Context()); p.kind != probeAbsent {
		t.Fatalf("probe with no pipe: %v", p.kind)
	}
	if st := okData(t, page(t, sh, "state", nil)); get(st, "daemon", "state") != "not_answering" {
		t.Fatalf("state of a live daemon without a pipe: %v", st["daemon"])
	}
	t.Setenv(envDaemon, "1")
	t.Cleanup(e.stopDaemon)
	if r := okData(t, page(t, sh, "startDaemon", nil)); r["ok"] != true {
		t.Fatalf("restart: %v", r)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the daemon without a pipe was not ended")
	}
	own, _ := sh.procs().Find(exe)
	if len(own) != 1 || own[0].PID == mine.PID {
		t.Fatalf("after the restart, this install's daemons: %v (old %d)", own, mine.PID)
	}
	if st := okData(t, page(t, sh, "state", nil)); get(st, "daemon", "state") != "running" {
		t.Fatalf("after the restart: %v", st["daemon"])
	}
}

// The process finder sees this test's own process by its exact program file
// and nothing for another file.
func TestFindProcsByExactPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows only")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ps, known := findProcs(self)
	found := false
	for _, p := range ps {
		found = found || p.PID == os.Getpid()
	}
	if !known || !found {
		t.Fatalf("own process not found: %v %v", ps, known)
	}
	if ps, _ := findProcs(self + ".other.exe"); len(ps) != 0 {
		t.Fatalf("found for another file: %v", ps)
	}
	if err := killProc(self, Proc{PID: os.Getpid(), Started: time.Unix(1, 0)}); err == nil {
		t.Fatal("killProc ended a process whose start time differs")
	}
}
