//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"halyard/internal/ipc"
	"halyard/internal/paths"
	"halyard/internal/tools"
)

// Programs are the three programs an install holds in bin\.
var Programs = []string{"halyard.exe", "halyard-daemon.exe", "halyard-mcp.exe"}

// Home is one test install: <dir>\bin with the programs, <dir>\data, its own
// pipe. Every program started for it gets HALYARD_HOME and HALYARD_PIPE.
type Home struct {
	Dir  string
	Pipe string
	P    paths.Paths
	run  *Run
}

// guardHome refuses a home that is not inside the scratch folder, or that
// lies in or contains the person's own Halyard.
func guardHome(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	low := strings.ToLower(filepath.Clean(abs)) + `\`
	if !strings.HasPrefix(low, strings.ToLower(filepath.Clean(scratch))+`\`) {
		return fmt.Errorf("home %s is not inside the scratch folder %s", abs, scratch)
	}
	for _, real := range realInstalls() {
		r := strings.ToLower(filepath.Clean(real)) + `\`
		if strings.HasPrefix(low, r) || strings.HasPrefix(r, low) {
			return fmt.Errorf("home %s touches the real install %s", abs, real)
		}
	}
	return nil
}

// realInstalls are the places a real Halyard lives on Windows; nothing here
// ever reads, starts or stops anything in them.
func realInstalls() []string {
	var out []string
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		out = append(out, filepath.Join(la, "Programs", "Halyard"))
	}
	if up := os.Getenv("USERPROFILE"); up != "" {
		out = append(out, filepath.Join(up, "tools", "whatsapp-mcp"))
	}
	return out
}

func newPipe(tag string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return `\\.\pipe\halyard-update-check-` + tag + "-" + hex.EncodeToString(b)
}

// NewHome makes an empty home with a new pipe name.
func NewHome(dir, tag string) (*Home, error) {
	if err := guardHome(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o700); err != nil {
		return nil, err
	}
	h := &Home{Dir: dir, Pipe: newPipe(tag)}
	h.P = paths.At(dir, h.Pipe)
	return h, h.check()
}

// check proves the isolation before anything starts: the layout the
// programs will resolve from their own location is this home, the pipe is
// ours and nobody answers on it yet.
func (h *Home) check() error {
	if err := guardHome(h.Dir); err != nil {
		return err
	}
	if err := checkStub(filepath.Join(h.Dir, "bin")); err != nil {
		return err
	}
	exe := filepath.Join(h.Dir, "bin", "halyard-daemon.exe")
	fromExe := filepath.Dir(filepath.Dir(exe))
	if !strings.EqualFold(filepath.Clean(fromExe), filepath.Clean(h.P.Home)) {
		return fmt.Errorf("the programs would resolve %s, not %s", fromExe, h.P.Home)
	}
	if !strings.HasPrefix(h.Pipe, `\\.\pipe\halyard-update-check-`) || h.P.Pipe != h.Pipe {
		return fmt.Errorf("pipe %q is not a test pipe", h.Pipe)
	}
	return nil
}

func (h *Home) pipeFree() error {
	if c, err := ipc.Dial(h.Pipe); err == nil {
		c.Close()
		return fmt.Errorf("something already answers on %s; refusing to start", h.Pipe)
	}
	return nil
}

// Env is the environment of every program started for the home: no
// HALYARD_ variable of the caller, this home and pipe, and every proxy
// pointed at a closed local port, so no program reaches the network even if
// a check were due.
func (h *Home) Env() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		u := strings.ToUpper(k)
		if strings.HasPrefix(u, "HALYARD_") || strings.HasSuffix(u, "_PROXY") {
			continue
		}
		env = append(env, kv)
	}
	dead := "http://127.0.0.1:9"
	return append(env, "HALYARD_HOME="+h.Dir, "HALYARD_PIPE="+h.Pipe,
		"INSTALLTEST_STUB_LOG="+filepath.Join(scratch, "logs", "window-starts.txt"),
		"HTTPS_PROXY="+dead, "HTTP_PROXY="+dead, "ALL_PROXY="+dead, "NO_PROXY=")
}

// Run is a process the check started. Only these are ever stopped.
type Run struct {
	Name string
	Cmd  *exec.Cmd
	done chan struct{}
	code int
	log  *os.File
}

var (
	runsMu sync.Mutex
	runs   = map[int]*Run{}
)

// start runs a program of the home's bin folder with the home's
// environment, hidden, its output into the scratch log folder.
func (h *Home) start(name string, args ...string) (*Run, error) {
	if err := h.check(); err != nil {
		return nil, err
	}
	exe := filepath.Join(h.Dir, "bin", name)
	if name == "maker.exe" {
		exe = filepath.Join(scratch, "build", makerFor(h), "maker.exe")
	}
	lf, err := os.OpenFile(filepath.Join(scratch, "logs", fmt.Sprintf("%s-%s.log", strings.TrimSuffix(name, ".exe"), time.Now().Format("150405.000"))), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Join(h.Dir, "bin")
	cmd.Env = h.Env()
	cmd.Stdout, cmd.Stderr = lf, lf
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	if err := cmd.Start(); err != nil {
		lf.Close()
		return nil, err
	}
	r := &Run{Name: name, Cmd: cmd, done: make(chan struct{}), log: lf}
	runsMu.Lock()
	runs[cmd.Process.Pid] = r
	runsMu.Unlock()
	go func() {
		_ = cmd.Wait()
		r.code = cmd.ProcessState.ExitCode()
		lf.Close()
		runsMu.Lock()
		delete(runs, cmd.Process.Pid)
		runsMu.Unlock()
		close(r.done)
	}()
	return r, nil
}

// maker is set per home by the case: which tree's maker runs.
var makerTree = map[string]string{}

func makerFor(h *Home) string {
	if t := makerTree[h.Dir]; t != "" {
		return t
	}
	return "old"
}

// Kill ends the process at once (TerminateProcess), as the setup's WMI
// Terminate does, and waits for it.
func (r *Run) Kill() {
	if r == nil {
		return
	}
	select {
	case <-r.done:
		return
	default:
	}
	_ = r.Cmd.Process.Kill()
	select {
	case <-r.done:
	case <-time.After(20 * time.Second):
	}
}

// Wait waits for the process to end by itself, at most d; -1 if it did not.
func (r *Run) Wait(d time.Duration) int {
	select {
	case <-r.done:
		return r.code
	case <-time.After(d):
		return -1
	}
}

func (r *Run) Running() bool {
	select {
	case <-r.done:
		return false
	default:
		return true
	}
}

// killAll stops every process the check started (on the way out).
func killAll() {
	runsMu.Lock()
	var all []*Run
	for _, r := range runs {
		all = append(all, r)
	}
	runsMu.Unlock()
	for _, r := range all {
		r.Kill()
	}
}

// StartDaemon starts the home's halyard-daemon.exe (as the setup does: from
// bin, no arguments) and waits until it answers ready.
func (h *Home) StartDaemon(wait bool) (*Run, error) {
	if err := h.pipeFree(); err != nil {
		return nil, err
	}
	r, err := h.start("halyard-daemon.exe")
	if err != nil {
		return nil, err
	}
	h.run = r
	if !wait {
		return r, nil
	}
	return r, h.WaitReady(r, 90*time.Second)
}

// StartMaker starts the data maker of the given tree on the home.
func (h *Home) StartMaker(tree string) (*Run, error) {
	if err := h.pipeFree(); err != nil {
		return nil, err
	}
	makerTree[h.Dir] = tree
	r, err := h.start("maker.exe")
	if err != nil {
		return nil, err
	}
	h.run = r
	return r, h.WaitReady(r, 300*time.Second)
}

// WaitReady waits until the daemon on the home's pipe says it is ready.
func (h *Home) WaitReady(r *Run, d time.Duration) error {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if !r.Running() {
			return fmt.Errorf("%s ended with exit code %d before it was ready", r.Name, r.code)
		}
		if c, err := ipc.Dial(h.Pipe); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			resp, err := c.Call(ctx, tools.DaemonPhase, nil)
			cancel()
			c.Close()
			if err == nil && !resp.IsError {
				var ph tools.Phase
				if json.Unmarshal([]byte(resp.Text), &ph) == nil && ph.Phase == tools.PhaseReady {
					return nil
				}
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("%s was not ready within %v", r.Name, d)
}

// Call is one pipe call to the home's daemon.
func (h *Home) Call(method string, params any) (ipc.Response, error) {
	c, err := ipc.Dial(h.Pipe)
	if err != nil {
		return ipc.Response{}, err
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	return c.Call(ctx, method, params)
}

// CallJSON calls and decodes a JSON answer; an error answer is an error.
func (h *Home) CallJSON(method string, params any, out any) error {
	r, err := h.Call(method, params)
	if err != nil {
		return err
	}
	if r.IsError {
		return fmt.Errorf("%s: %s", method, r.Text)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal([]byte(r.Text), out)
}

// An update is done as packaging/windows/halyard.iss does it over a running
// Halyard: Stop (its WMI Terminate of the background program started from
// bin), Replace (rename the three programs to *.old-<time>, write the new
// ones, delete the *.old-* copies not in use), then StartDaemon. Not done
// here: "halyard.exe setup --json" (it would touch the sign-in task, which
// belongs to the person's real install; the setup itself was tested on a
// clean Windows).

// Replace puts the programs of newBin into the home's bin folder.
func (h *Home) Replace(newBin string) error {
	if h.run != nil && h.run.Running() {
		return fmt.Errorf("replace while %s runs", h.run.Name)
	}
	stamp := time.Now().Format("20060102150405") + fmt.Sprintf("%03d", time.Now().Nanosecond()/1e6)
	bin := filepath.Join(h.Dir, "bin")
	var renamed [][2]string
	for _, n := range Programs {
		from := filepath.Join(bin, n)
		if _, err := os.Stat(from); err != nil {
			continue
		}
		to := from + ".old-" + stamp
		if err := os.Rename(from, to); err != nil {
			for i := len(renamed) - 1; i >= 0; i-- {
				_ = os.Rename(renamed[i][1], renamed[i][0])
			}
			return fmt.Errorf("could not replace %s: %v", from, err)
		}
		renamed = append(renamed, [2]string{from, to})
	}
	for _, n := range Programs {
		if err := copyFile(filepath.Join(newBin, n), filepath.Join(bin, n)); err != nil {
			return err
		}
	}
	ents, _ := os.ReadDir(bin)
	for _, e := range ents {
		if strings.Contains(e.Name(), ".old-") {
			_ = os.Remove(filepath.Join(bin, e.Name())) // one an AI app still runs stays
		}
	}
	return nil
}

// Stop ends the home's daemon (TerminateProcess).
func (h *Home) Stop() {
	if h.run != nil {
		h.run.Kill()
	}
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// copyTree copies a folder (a home snapshot), refusing links.
func copyTree(from, to string) error {
	if err := guardHome(to); err != nil {
		return err
	}
	return filepath.WalkDir(from, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		dst := filepath.Join(to, rel)
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("link in a test home: " + p)
		}
		if d.IsDir() {
			return os.MkdirAll(dst, 0o700)
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".lock") {
			return nil
		}
		return copyFile(p, dst)
	})
}

// removeTree deletes a folder of the scratch folder only.
func removeTree(dir string) error {
	if err := guardHome(dir); err != nil {
		return err
	}
	var err error
	for i := 0; i < 40; i++ { // a process that just ended may hold a file a moment longer
		if err = os.RemoveAll(dir); err == nil {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return err
}

// stubSum is the hash of the stand-in window (set after the builds).
var stubSum string

// checkStub refuses a program folder whose halyard.exe is not the stand-in
// window: halyard-mcp starts that file, and no real window may open.
func checkStub(dir string) error {
	f, err := hashFile(filepath.Join(dir, "halyard.exe"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if stubSum == "" || f.Sum != stubSum {
		return fmt.Errorf("%s holds a halyard.exe that is not the stand-in window; refusing to start anything there", dir)
	}
	return nil
}
