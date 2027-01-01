package installtest

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/ipc"
	"halyard/internal/keystore"
	"halyard/internal/paths"
	"halyard/internal/policy"
	"halyard/internal/reader"
	"halyard/internal/seal"
	"halyard/internal/setup"
	"halyard/internal/tools"
	"halyard/test/seed"
)

// Versions stamped into the two builds of halyard-mcp (the upgrade case
// installs the old one first).
const (
	newVersion = "0.2.0-installtest"
	oldVersion = "0.1.0-installtest"
)

var (
	enabled    = os.Getenv("HALYARD_INSTALL_TEST") == "1"
	release    string // folder with the three programs, new version
	oldRelease string // the same, with the old halyard-mcp
	stubDir    string // the stand-in program (stubapp)
	toolsDir   string // stand-ins named schtasks, launchctl, systemctl; first on PATH for the app
	zipFile    string // Windows: the release zip that `release` was unpacked from
	sumsFile   string // its SHA256SUMS.txt
	buildErr   error
)

// stubbedTools are the system programs `halyard setup --autostart` and
// `halyard uninstall` run. The test puts stand-ins first on PATH, so no
// task, agent or unit of this computer is ever registered or removed.
var stubbedTools = []string{"schtasks", "launchctl", "systemctl"}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

var programs = []string{"halyard", "halyard-daemon", "halyard-mcp"}

func TestMain(m *testing.M) {
	if !enabled {
		os.Exit(m.Run()) // every test skips
	}
	dir, err := os.MkdirTemp("", "halyard-installtest-build-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	release, oldRelease, stubDir = filepath.Join(dir, "new"), filepath.Join(dir, "old"), filepath.Join(dir, "stub")
	toolsDir = filepath.Join(dir, "tools")
	start := time.Now()
	buildErr = buildAll()
	fmt.Fprintf(os.Stderr, "installtest: built the programs in %.0f s (err=%v)\n", time.Since(start).Seconds(), buildErr)
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// need skips unless the run is enabled and the build worked.
func need(t *testing.T) {
	t.Helper()
	if !enabled {
		t.Skip("opt-in: set HALYARD_INSTALL_TEST=1 (builds the three programs)")
	}
	if buildErr != nil {
		t.Fatalf("build: %v", buildErr)
	}
}

func goTool() string {
	p := filepath.Join(runtime.GOROOT(), "bin", exe("go"))
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return "go"
}

// cleanEnv is this process's environment without any HALYARD_ variable,
// so an installed program finds its folders the way it would for a person.
func cleanEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "HALYARD_") {
			out = append(out, kv)
		}
	}
	return out
}

// build compiles one program the way a release does (see
// packaging/goreleaser.yaml and docs/APP_SHELL.md).
func build(out, pkg, version, tags string, gui bool) error {
	args := []string{"build", "-p", "2", "-trimpath"}
	if tags != "" {
		args = append(args, "-tags", tags)
	}
	ld := "-s -w -X main.version=" + version
	if gui && runtime.GOOS == "windows" {
		ld += " -H windowsgui"
	}
	args = append(args, "-ldflags", ld, "-o", out, pkg)
	cmd := exec.Command(goTool(), args...)
	cmd.Env = append(cleanEnv(), "CGO_ENABLED=0", "GOTOOLCHAIN=local", "GOARCH="+runtime.GOARCH)
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %v\n%s", pkg, err, b)
	}
	return nil
}

type buildStep struct {
	out, pkg, version, tags string
	gui                     bool
}

func buildAll() error {
	appTags := "production"
	if runtime.GOOS != "windows" {
		appTags = "production,purego" // docs/APP_SHELL.md: no cgo on macOS and Linux
	}
	var steps []buildStep
	if runtime.GOOS == "windows" {
		// The new programs are the ones a person downloads: the zip from
		// packaging/release, unpacked.
		if err := buildZip(filepath.Dir(release)); err != nil {
			return err
		}
	} else {
		steps = append(steps,
			buildStep{filepath.Join(release, exe("halyard-daemon")), "halyard/cmd/halyard-daemon", newVersion, "", true},
			buildStep{filepath.Join(release, exe("halyard-mcp")), "halyard/cmd/halyard-mcp", newVersion, "", false},
			buildStep{filepath.Join(release, exe("halyard")), "halyard/app/window", newVersion, appTags, true})
	}
	steps = append(steps,
		buildStep{filepath.Join(oldRelease, exe("halyard-mcp")), "halyard/cmd/halyard-mcp", oldVersion, "", false},
		buildStep{filepath.Join(stubDir, exe("halyard")), "halyard/packaging/installtest/stubapp", "stub", "", false})
	for _, s := range steps {
		if err := build(s.out, s.pkg, s.version, s.tags, s.gui); err != nil {
			return err
		}
	}
	for _, name := range []string{"halyard", "halyard-daemon"} {
		if err := copyFile(filepath.Join(release, exe(name)), filepath.Join(oldRelease, exe(name))); err != nil {
			return err
		}
	}
	for _, name := range stubbedTools {
		if err := copyFile(filepath.Join(stubDir, exe("halyard")), filepath.Join(toolsDir, exe(name))); err != nil {
			return err
		}
	}
	return nil
}

// buildZip runs the release builder (packaging/release) into dir and
// unpacks the zip into dir/unzipped; release is its bin folder.
func buildZip(dir string) error {
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		return err
	}
	out := filepath.Join(dir, "zip")
	cmd := exec.Command(goTool(), "run", "./packaging/release", "-version", newVersion, "-out", out)
	cmd.Dir = repo
	cmd.Env = append(cleanEnv(), "GOTOOLCHAIN=local", "CGO_ENABLED=0", "GOARCH="+runtime.GOARCH)
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("packaging/release: %v\n%s", err, b)
	}
	zipFile = filepath.Join(out, "halyard-"+newVersion+"-windows-x64.zip")
	sumsFile = filepath.Join(out, "SHA256SUMS.txt")
	unz := filepath.Join(dir, "unzipped")
	if err := unzip(zipFile, unz); err != nil {
		return err
	}
	release = filepath.Join(unz, "Halyard", "bin")
	return nil
}

// unzip unpacks a zip the way Explorer's "Extract all" does, refusing any
// entry that would land outside dst.
func unzip(file, dst string) error {
	zr, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		p := filepath.Join(dst, filepath.FromSlash(f.Name))
		if rel, err := filepath.Rel(dst, p); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("zip entry %q leaves the folder", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
		if err != nil {
			in.Close()
			return err
		}
		_, err = io.Copy(out, in)
		in.Close()
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// world is one person's machine inside a temporary folder.
type world struct {
	t    *testing.T
	base string
	env  setup.Env
	root string      // install folder (<root>/bin holds the programs)
	p    paths.Paths // what the installed programs resolve
	keys *keystore.Memory
}

// newWorld makes empty home and system folders under a fresh temporary
// folder. sub is an extra path element, used for odd characters.
func newWorld(t *testing.T, sub string) *world {
	t.Helper()
	base := t.TempDir()
	if r, err := filepath.EvalSymlinks(base); err == nil {
		base = r // the program resolves its own path the same way
	}
	if sub != "" {
		base = filepath.Join(base, sub)
	}
	home := filepath.Join(base, "home", "tester")
	e := setup.Env{OS: runtime.GOOS, Home: home, User: `INSTALLTEST\tester`, UID: 501}
	root := filepath.Join(home, "Halyard") // archive install (zip, tar)
	if runtime.GOOS == "windows" {
		e.AppData = filepath.Join(home, "AppData", "Roaming")
		e.LocalAppData = filepath.Join(home, "AppData", "Local")
		root = filepath.Join(e.LocalAppData, "Programs", "Halyard") // the setup and install.ps1
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	return &world{t: t, base: base, env: e, root: root, p: paths.At(root, ""), keys: &keystore.Memory{}}
}

// install lays the programs out as docs/PACKAGING.md says.
func (w *world) install(from string) {
	w.t.Helper()
	for _, name := range programs {
		if err := copyFile(filepath.Join(from, exe(name)), filepath.Join(w.p.Bin, exe(name))); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *world) mcpPath() string    { return filepath.Join(w.p.Bin, exe("halyard-mcp")) }
func (w *world) daemonPath() string { return filepath.Join(w.p.Bin, exe("halyard-daemon")) }

func (w *world) server() setup.Server {
	return setup.Server{Name: setup.DefaultServerName, Command: w.mcpPath()}
}

// detectAll creates every known client's config folder, as if the person
// had all of them installed, without any config file.
func (w *world) detectAll() {
	w.t.Helper()
	for _, c := range setup.Clients() {
		if p := c.Path(w.env); p != "" {
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				w.t.Fatal(err)
			}
		}
	}
}

// clients are the clients with a config path on this system.
func (w *world) clients() []setup.Client {
	var out []setup.Client
	for _, c := range setup.Clients() {
		if c.Path(w.env) != "" {
			out = append(out, c)
		}
	}
	return out
}

// registerAll is `halyard register --all`.
func (w *world) registerAll(s setup.Server) map[string]setup.Result {
	w.t.Helper()
	out := map[string]setup.Result{}
	for _, c := range w.clients() {
		r, err := setup.Register(w.env, c, s, time.Now())
		if err != nil {
			w.t.Fatalf("register %s: %v", c.ID, err)
		}
		out[c.ID] = r
	}
	return out
}

func (w *world) scan(s setup.Server) map[string]setup.Status {
	out := map[string]setup.Status{}
	for _, st := range setup.Scan(w.env, s) {
		out[st.ID] = st
	}
	return out
}

func (w *world) autostart() setup.Autostart {
	w.t.Helper()
	a, err := setup.AutostartFor(w.env, w.daemonPath(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	return a
}

// doctor runs the real checks with fake system probes; the daemon probe
// really dials the pipe of this install.
func (w *world) doctor() setup.Report {
	pr := setup.Probes{
		Keychain:  func() error { return nil },
		Webview:   func() (string, error) { return "fake-webview-1.0", nil },
		Daemon:    w.daemonUp,
		FreeBytes: func(string) (uint64, error) { return 100 << 30, nil },
	}
	return setup.Doctor(setup.DoctorInput{Env: w.env, Paths: w.p, Server: w.server(), Daemon: w.daemonPath()}, pr)
}

func (w *world) daemonUp() (bool, error) {
	c, err := ipc.Dial(w.p.Pipe)
	if err != nil {
		return false, nil
	}
	c.Close()
	return true, nil
}

func check(r setup.Report, id string) setup.Check {
	for _, c := range r.Checks {
		if c.ID == id {
			return c
		}
	}
	return setup.Check{}
}

// run starts an installed program with a clean environment and waits.
func run(t *testing.T, bin string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = cleanEnv()
	cmd.Dir = filepath.Dir(bin)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	var xe *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &xe):
		code = xe.ExitCode()
	default:
		t.Fatalf("run %s: %v", bin, err)
	}
	return o.String(), e.String(), code
}

// personEnv is the environment of a person whose home is w's temporary
// home: no HALYARD_ variable, the home and config folders of w, and the
// stand-in system tools first on PATH. Every stand-in call is appended to
// the file log.
func (w *world) personEnv(log string) []string {
	drop := map[string]bool{"HOME": true, "USERPROFILE": true, "APPDATA": true, "LOCALAPPDATA": true,
		"XDG_CONFIG_HOME": true, "XDG_DATA_HOME": true, "CODEX_HOME": true, "COPILOT_HOME": true, "PATH": true,
		"INSTALLTEST_STUB_LOG": true}
	var env []string
	for _, kv := range cleanEnv() {
		k, _, _ := strings.Cut(kv, "=")
		if !drop[strings.ToUpper(k)] {
			env = append(env, kv)
		}
	}
	env = append(env, "HOME="+w.env.Home, "USERPROFILE="+w.env.Home,
		"PATH="+toolsDir+string(os.PathListSeparator)+os.Getenv("PATH"), "INSTALLTEST_STUB_LOG="+log)
	if w.env.AppData != "" {
		env = append(env, "APPDATA="+w.env.AppData, "LOCALAPPDATA="+w.env.LocalAppData)
	}
	return env
}

// app runs the installed halyard command line (never without arguments:
// that would open the window) as the person of w.
func (w *world) app(log string, args ...string) (stdout, stderr string, code int) {
	w.t.Helper()
	if len(args) == 0 {
		w.t.Fatal("halyard without arguments opens the window")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(w.p.Bin, exe("halyard")), args...)
	cmd.Env = w.personEnv(log)
	cmd.Dir = w.env.Home
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	var xe *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &xe):
		code = xe.ExitCode()
	default:
		w.t.Fatalf("halyard %v: %v", args, err)
	}
	return o.String(), e.String(), code
}

// stubCalls are the stand-in calls written to log, one per line.
func stubCalls(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

// fakeDaemon is the daemon's pipe routing (cmd/halyard-daemon) over a store
// in the install's data folder, with made-up data and no WhatsApp client.
type fakeDaemon struct {
	db   *archive.DB
	stop func()
}

// startDaemon opens or creates the store of w (key from w's in-memory
// keychain, through the real keystore code) and serves the derived pipe.
// A new store gets the seed data and an allowlist with one chat.
func (w *world) startDaemon() *fakeDaemon {
	t := w.t
	t.Helper()
	if err := w.p.MkdirAll(); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(w.p.Store)
	exists := err == nil
	key, err := keystore.MasterKey(w.keys, w.p.InstanceID, exists)
	if err != nil {
		t.Fatal(err)
	}
	db, err := archive.Open(w.p.Store, key, true)
	if err != nil {
		t.Fatal(err)
	}
	vault, err := seal.New(key)
	if err != nil {
		t.Fatal(err)
	}
	ps := approval.NewPolicyStore(db)
	ctx := context.Background()
	if !exists {
		if err := seed.Fill(ctx, db, vault, w.p.Media); err != nil {
			t.Fatal(err)
		}
		// the first list is a widening: asked for and pressed, as the window does
		m := approval.New(approval.Options{DB: db, Policy: ps, Account: func() string { return seed.Own }})
		res, err := m.PolicySet(ctx, policy.Rules{Mode: "allowlist", Allow: []string{"+15550101"}, Deny: []string{}})
		if err != nil || res.State != "needs_approval" || res.Pending == nil {
			t.Fatalf("set the list: %+v %v", res, err)
		}
		v := res.Pending
		if out, err := m.Approve(ctx, approval.Press{ID: v.ID, Hash: v.Hash, Token: v.Token, Place: approval.PlaceWindow}); err != nil || out.State != "done" {
			t.Fatalf("press the list: %+v %v", out, err)
		}
	}
	cfg := &config.Cached{Path: w.p.Config}
	r := &reader.Reader{DB: db, Cfg: cfg.Get, Rules: ps.Rules, Files: vault, OpenDir: w.p.Open,
		State: func() (string, string) { return "connected", "" }, Version: "installtest-daemon"}
	m := approval.New(approval.Options{DB: db, Policy: ps, Account: func() string { return seed.Own }})
	l, err := ipc.Listen(w.p.Pipe)
	if err != nil {
		t.Fatal(err)
	}
	sctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		_ = ipc.Serve(sctx, l, func(ctx context.Context, method string, params json.RawMessage) ipc.Response {
			if approval.Handles(method) {
				return m.Call(ctx, method, params)
			}
			return r.Call(ctx, method, params)
		})
		close(done)
	}()
	d := &fakeDaemon{db: db}
	stopped := false
	d.stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		_ = l.Close()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
		}
		db.Close()
	}
	t.Cleanup(d.stop)
	return d
}

func (d *fakeDaemon) messages(t *testing.T) int {
	t.Helper()
	var n int
	if err := d.db.QueryRow("SELECT count(*) FROM messages").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// entry is a client's stdio entry as the client itself would read it.
type entry struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
}

// readEntry reads Halyard's entry back from a client's config file: JSON
// with encoding/json, TOML by its table lines (the editor writes basic
// strings, which strconv.Unquote reads).
func readEntry(t *testing.T, c setup.Client, file string) entry {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	if c.Format == setup.FormatTOML {
		var e entry
		in := false
		for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "[") {
				in = line == "["+c.Container[0]+"."+c.EntryName(setup.Server{Name: setup.DefaultServerName})+"]"
				continue
			}
			if in && strings.HasPrefix(line, "command") {
				v := strings.TrimSpace(line[strings.Index(line, "=")+1:])
				if e.Command, err = strconv.Unquote(v); err != nil {
					t.Fatalf("%s: command %q: %v", c.ID, v, err)
				}
			}
		}
		return e
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("%s: %v", c.ID, err)
	}
	for _, k := range append(append([]string{}, c.Container...), c.EntryName(setup.Server{Name: setup.DefaultServerName})) {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	raw, _ := json.Marshal(v)
	var e entry
	_ = json.Unmarshal(raw, &e)
	return e
}

// session starts an MCP client (Go SDK, not a Claude client) that runs the
// command the way an AI app runs a config entry: clean environment plus
// the entry's own env.
func session(t *testing.T, e entry) (*mcp.ClientSession, *exec.Cmd) {
	t.Helper()
	if e.Command == "" {
		t.Fatal("entry has no command")
	}
	cmd := exec.Command(e.Command, e.Args...)
	cmd.Env = cleanEnv()
	for k, v := range e.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cl := mcp.NewClient(&mcp.Implementation{Name: "installtest-client", Version: "1.0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := cl.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("connect %s: %v", e.Command, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, cmd
}

func callTool(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

// The seed's hidden group says this; it must never reach the client.
const hiddenText = "must not be read"

// checkReads proves promise 1 through one client: the allowed chat reads,
// the hidden group is refused like a missing chat and never listed.
func checkReads(t *testing.T, s *mcp.ClientSession) {
	t.Helper()
	out, isErr := callTool(t, s, tools.Read, map[string]any{"chat": seed.Alice})
	if isErr || !strings.Contains(out, "alice message") {
		t.Fatalf("allowed chat: error=%v %.300s", isErr, out)
	}
	out, isErr = callTool(t, s, tools.Read, map[string]any{"chat": seed.GroupB})
	if !isErr || strings.Contains(out, hiddenText) || strings.Contains(out, "Secret Group") {
		t.Fatalf("hidden chat was not refused: error=%v %.300s", isErr, out)
	}
	for _, c := range []struct {
		name string
		args map[string]any
	}{{tools.ListChats, map[string]any{}}, {tools.Search, map[string]any{"query": "SECRET"}}} {
		out, _ = callTool(t, s, c.name, c.args)
		if strings.Contains(out, hiddenText) || strings.Contains(out, "Secret Group") {
			t.Fatalf("%s shows the hidden chat: %.300s", c.name, out)
		}
	}
}

func backups(t *testing.T, file string) []string {
	t.Helper()
	m, err := filepath.Glob(file + ".halyard-backup-*")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func leftovers(t *testing.T, file string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(filepath.Dir(file), "."+filepath.Base(file)+".halyard-tmp-*"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func readFile(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeFile(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
}
