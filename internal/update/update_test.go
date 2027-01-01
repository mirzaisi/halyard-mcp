package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// A made-up release server: GitHub's API answer and the release files, on
// a local HTTPS server. No request ever leaves this computer.
type fakeGitHub struct {
	t    *testing.T
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []*http.Request
	// answer is the API's JSON for /releases/latest; files are the release
	// files by name.
	answer string
	status int
	files  map[string][]byte
	// redirect sends a file's request to another address
	redirect map[string]string
	// gate, when set, holds the API answer until it is closed; arrived
	// gets a value when a request for it came in
	gate    chan struct{}
	arrived chan struct{}
}

func newFake(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{t: t, files: map[string][]byte{}, redirect: map[string]string{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.reqs = append(f.reqs, r.Clone(context.Background()))
	answer, status, gate, arrived := f.answer, f.status, f.gate, f.arrived
	f.mu.Unlock()
	if r.URL.Path == "/repos/"+Repo+"/releases/latest" {
		if gate != nil {
			arrived <- struct{}{}
			<-gate
		}
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answer))
		return
	}
	pre := "/" + Repo + "/releases/download/"
	if rest, ok := strings.CutPrefix(r.URL.Path, pre); ok {
		name := rest[strings.IndexByte(rest, '/')+1:]
		if to, ok := f.redirect[name]; ok {
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		if b, ok := f.files[name]; ok {
			_, _ = w.Write(b)
			return
		}
	}
	http.NotFound(w, r)
}

func (f *fakeGitHub) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

func (f *fakeGitHub) source() Source {
	tr := f.srv.Client().Transport.(*http.Transport)
	return Source{API: f.srv.URL, Download: f.srv.URL, Hosts: []string{f.srv.Listener.Addr().String()}, TLS: tr.TLSClientConfig}
}

// release writes the API answer for one version with a setup and its
// signature as files.
func (f *fakeGitHub) release(tag string, pre bool, setup, sig []byte) {
	ver := strings.TrimPrefix(tag, "v")
	type asset struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	}
	var as []asset
	if setup != nil {
		as = append(as, asset{SetupName(ver), int64(len(setup))})
		f.files[SetupName(ver)] = setup
	}
	if sig != nil {
		as = append(as, asset{SetupName(ver) + SigSuffix, int64(len(sig))})
		f.files[SetupName(ver)+SigSuffix] = sig
	}
	b, _ := json.Marshal(map[string]any{"tag_name": tag, "prerelease": pre, "draft": false,
		"body":         "## What is new\r\n- Faster search\n\n- A clearer \x1b[31mSettings\x1b[0m page\n",
		"published_at": "2026-12-20T10:00:00Z", "assets": as, "html_url": "https://example.invalid/not-used"})
	f.answer = string(b)
}

type rig struct {
	fake    *fakeGitHub
	s       *Service
	priv    ed25519.PrivateKey
	dir     string
	mu      sync.Mutex
	started []string
}

func newRig(t *testing.T, current string) *rig {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{fake: newFake(t), priv: priv, dir: t.TempDir()}
	r.s = r.service(t, current, pub, nil)
	return r
}

func (r *rig) service(t *testing.T, current string, pub ed25519.PublicKey, before func(string)) *Service {
	t.Helper()
	s, err := New(Options{Dir: r.dir, Current: current, Source: r.fake.source(), Key: pub, OS: "windows", Pause: time.Millisecond,
		beforeStart: before,
		Start: func(path string, args []string) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.started = append(r.started, path+" "+strings.Join(args, " "))
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (r *rig) signed(ver string, body []byte) []byte {
	sum := sha256.Sum256(body)
	return Sign(r.priv, ver, SetupName(ver), sum[:])
}

func (r *rig) starts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.started...)
}

// wait waits for an install to end.
func (r *rig) wait(t *testing.T) View {
	t.Helper()
	end := time.Now().Add(20 * time.Second)
	for time.Now().Before(end) {
		v := r.s.Get()
		if v.Phase == PhaseStarted || v.Phase == PhaseFailed {
			return v
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the install did not end")
	return View{}
}

func (r *rig) leftovers(t *testing.T) []string {
	t.Helper()
	var out []string
	ents, _ := os.ReadDir(r.dir)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "Halyard-Setup-") {
			out = append(out, e.Name())
		}
	}
	return out
}

var setupBytes = []byte("MZ a made-up setup program for the tests")

func TestOffersOnlyANewerRelease(t *testing.T) {
	for _, c := range []struct {
		name, tag string
		pre       bool
		want      string
	}{
		{"newer", "v0.2.0", false, "0.2.0"},
		{"newer without v", "0.10.0", false, "0.10.0"},
		{"same", "v0.1.0", false, ""},
		{"older", "v0.0.9", false, ""},
		{"pre-release flag", "v0.3.0", true, ""},
		{"pre-release tag", "v0.3.0-rc1", false, ""},
		{"not a version", "latest", false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, "0.1.0")
			r.fake.release(c.tag, c.pre, setupBytes, r.signed(strings.TrimPrefix(c.tag, "v"), setupBytes))
			if err := r.s.Check(context.Background()); err != nil {
				t.Fatal(err)
			}
			v := r.s.Get()
			if v.Version != c.want || r.s.Available() != c.want || r.s.Note() != c.want {
				t.Fatalf("offered %q, want %q", v.Version, c.want)
			}
			if v.LastOK == nil {
				t.Fatal("a check that worked is not shown")
			}
			if c.want != "" && (v.Way != "install" || v.Size != int64(len(setupBytes))) {
				t.Fatalf("way %q size %d", v.Way, v.Size)
			}
		})
	}
	// a dev build is never offered anything and never asks
	r := newRig(t, "dev")
	r.fake.release("v9.0.0", false, setupBytes, nil)
	_ = r.s.Check(context.Background())
	if r.fake.count() != 0 || r.s.Get().Version != "" || r.s.due() {
		t.Fatal("a dev build asked or was offered an update")
	}
}

func TestVersionCompare(t *testing.T) {
	for _, c := range []struct {
		a, b  string
		newer bool
	}{
		{"0.2.0", "0.1.9", true}, {"0.10.0", "0.9.9", true}, {"1.0.0", "0.99.99", true},
		{"0.2.0", "0.2.0", false}, {"0.1.9", "0.2.0", false},
		{"0.2.0-rc1", "0.1.0", false}, {"0.2.0+1", "0.1.0", false}, {"0.2", "0.1.0", false},
		{"00.2.0", "0.1.0", false}, {"0.2.0", "dev", false}, {"v0.2.0", "v0.1.0", true},
	} {
		if got := Newer(c.a, c.b); got != c.newer {
			t.Errorf("Newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// The one request: GET of the latest release, a fixed User-Agent, nothing
// about the person (no id, no version, no cookie, no query).
func TestTheRequestCarriesNothingAboutThePerson(t *testing.T) {
	r := newRig(t, "0.1.0")
	r.fake.release("v0.2.0", false, setupBytes, r.signed("0.2.0", setupBytes))
	if err := r.s.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.fake.count() != 1 {
		t.Fatalf("%d requests, want 1", r.fake.count())
	}
	q := r.fake.reqs[0]
	if q.Method != http.MethodGet || q.URL.Path != "/repos/mirzaisi/halyard-mcp/releases/latest" || q.URL.RawQuery != "" {
		t.Fatalf("request %s %s?%s", q.Method, q.URL.Path, q.URL.RawQuery)
	}
	var names []string
	for k := range q.Header {
		names = append(names, k)
	}
	for _, k := range names {
		switch k {
		case "User-Agent", "Accept", "Accept-Encoding":
		default:
			t.Errorf("unexpected header %s: %v", k, q.Header[k])
		}
	}
	if q.Header.Get("User-Agent") != "Halyard" || q.Header.Get("Accept") != "application/vnd.github+json" {
		t.Errorf("headers %v", q.Header)
	}
	if strings.Contains(q.Header.Get("User-Agent"), "0.1.0") {
		t.Error("the version is sent")
	}
}

func TestABrokenAnswerIsSilent(t *testing.T) {
	r := newRig(t, "0.1.0")
	r.fake.release("v0.2.0", false, setupBytes, r.signed("0.2.0", setupBytes))
	if err := r.s.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	ok := *r.s.Get().LastOK
	for _, c := range []struct {
		name   string
		answer string
		status int
	}{
		{"not json", "<html>rate limited</html>", 0},
		{"no tag", `{"assets":[]}`, 0},
		{"server error", "", http.StatusInternalServerError},
		{"too large", `{"tag_name":"v0.3.0","body":"` + strings.Repeat("x", maxAnswer) + `"}`, 0},
	} {
		r.fake.mu.Lock()
		r.fake.answer, r.fake.status = c.answer, c.status
		r.fake.mu.Unlock()
		if err := r.s.Check(context.Background()); err == nil {
			t.Errorf("%s: no error", c.name)
		}
		v := r.s.Get()
		if v.LastOK == nil || *v.LastOK != ok {
			t.Errorf("%s: the last check that worked changed", c.name)
		}
		if v.Version != "0.2.0" || v.Phase != "" || v.Fail != "" {
			t.Errorf("%s: what was found changed: %+v", c.name, v)
		}
	}
}

func TestNoNetwork(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close() // nothing answers there
	s, err := New(Options{Dir: t.TempDir(), Current: "0.1.0", OS: "windows",
		Source: Source{API: "https://" + addr, Download: "https://" + addr, Hosts: []string{addr}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Check(context.Background()); err == nil {
		t.Fatal("no error without a network")
	}
	v := s.Get()
	if v.LastOK != nil || v.Version != "" || v.Phase != "" || !v.On {
		t.Fatalf("view after a failed check: %+v", v)
	}
	if s.due() {
		t.Fatal("a failed check is tried again before a day passed")
	}
}

// Before a phone was ever linked here (a new install: the person has not
// agreed yet) the daily check does not run by itself; once one was, it does,
// also after an unlink (the mark stays). Check now, the person's own press,
// always asks.
func TestNoCheckByItselfBeforeAPhoneWasLinked(t *testing.T) {
	r := newRig(t, "0.1.0")
	r.fake.release("v0.2.0", false, setupBytes, r.signed("0.2.0", setupBytes))
	linked := false
	r.s.o.Linked = func() bool { return linked }
	if r.s.due() {
		t.Fatal("the daily check is due on a computer that was never linked")
	}
	if resp := r.s.Call(context.Background(), MethodCheck, nil); resp.IsError || r.fake.count() != 1 || r.s.Get().Version != "0.2.0" {
		t.Fatalf("Check now did not ask while no phone is linked: %+v, %d requests", resp, r.fake.count())
	}
	r.s.o.Now = func() time.Time { return time.Now().Add(Every) }
	if r.s.due() {
		t.Fatal("a day later, still never linked, the daily check is due")
	}
	linked = true
	if !r.s.due() || r.s.Check(context.Background()) != nil || r.fake.count() != 2 {
		t.Fatal("once a phone was linked, the daily check does not run")
	}
}

func TestSwitchedOffMakesNoRequestAtAll(t *testing.T) {
	r := newRig(t, "0.1.0")
	r.fake.release("v0.2.0", false, setupBytes, r.signed("0.2.0", setupBytes))
	if err := r.s.Check(context.Background()); err != nil || r.s.Get().Version != "0.2.0" {
		t.Fatal("first check")
	}
	n := r.fake.count()
	r.s.SetOn(false)
	if r.s.Check(context.Background()) != errOff || r.s.due() {
		t.Fatal("a check runs while switched off")
	}
	if v := r.s.Get(); v.On || v.Version != "" || r.s.Note() != "" {
		t.Fatalf("switched off, still shown: %+v", v)
	}
	if r.s.Install() != ErrNothing {
		t.Fatal("an install starts while switched off")
	}
	// it stays off after a restart, and a new daemon asks nothing
	s2 := r.service(t, "0.1.0", nil, nil)
	if s2.On() || s2.due() || s2.Check(context.Background()) != errOff {
		t.Fatal("off was not kept")
	}
	if resp := s2.Call(context.Background(), MethodCheck, nil); !resp.IsError {
		t.Fatal("Check now answered while off")
	}
	if r.fake.count() != n {
		t.Fatalf("%d requests while switched off", r.fake.count()-n)
	}
	s2.SetOn(true)
	s2.o.Now = func() time.Time { return time.Now().Add(Every) }
	if !s2.due() || s2.Check(context.Background()) != nil || r.fake.count() != n+1 {
		t.Fatal("switched on again, the daily check does not run")
	}
}

func TestHTTPSAndGitHubHostsOnly(t *testing.T) {
	var s Source
	for _, u := range []string{"http://api.github.com/x", "https://evil.example/x", "https://api.github.com.evil.example/x", "https://user@github.com/x", "ftp://github.com/x"} {
		pu, _ := url.Parse(u)
		if s.allowed(pu) {
			t.Errorf("%s is allowed", u)
		}
	}
	for _, u := range []string{"https://api.github.com/repos", "https://github.com/a/b/releases/download/v1.0.0/x", "https://objects.githubusercontent.com/y", "https://release-assets.githubusercontent.com/z"} {
		pu, _ := url.Parse(u)
		if !s.allowed(pu) {
			t.Errorf("%s is refused", u)
		}
	}
	// a plain-HTTP API address is refused before any request
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	n := 0
	plain.Config.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { n++ })
	sv, _ := New(Options{Dir: t.TempDir(), Current: "0.1.0", Source: Source{API: plain.URL, Hosts: []string{plain.Listener.Addr().String()}}})
	if err := sv.Check(context.Background()); err == nil || n != 0 {
		t.Fatalf("plain HTTP: err %v, %d requests", err, n)
	}
}

func TestInstallStartsTheCheckedSetup(t *testing.T) {
	r := newRig(t, "0.1.0")
	r.fake.release("v0.2.0", false, setupBytes, r.signed("0.2.0", setupBytes))
	if err := r.s.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := r.s.Install(); err != nil {
		t.Fatal(err)
	}
	v := r.wait(t)
	if v.Phase != PhaseStarted || v.Got != int64(len(setupBytes)) || v.Total != int64(len(setupBytes)) {
		t.Fatalf("view %+v", v)
	}
	path := filepath.Join(r.dir, "Halyard-Setup-0.2.0.exe")
	want := []string{path + " /VERYSILENT /SUPPRESSMSGBOXES /NORESTART /UPDATE=1"}
	if got := r.starts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("started %q, want %q", got, want)
	}
	if b, _ := os.ReadFile(path); string(b) != string(setupBytes) {
		t.Fatal("the started file is not the release's")
	}
	// the new version starts: the window says it is up to date, once
	s2 := r.service(t, "0.2.0", nil, nil)
	if v := s2.Get(); v.Updated != "0.2.0" || v.From != "0.1.0" || v.Version != "" {
		t.Fatalf("after the update: %+v", v)
	}
	if len(r.leftovers(t)) != 0 {
		t.Fatalf("the setup is left in the folder: %v", r.leftovers(t))
	}
	s2.Seen()
	if s2.Get().Updated != "" {
		t.Fatal("up to date is said again")
	}
}

func TestAnUpdateThatDidNotFinish(t *testing.T) {
	now := time.Now()
	r := newRig(t, "0.1.0")
	r.fake.release("v0.2.0", false, setupBytes, r.signed("0.2.0", setupBytes))
	_ = r.s.Check(context.Background())
	_ = r.s.Install()
	r.wait(t)
	// the old version runs again: while the setup may still run it waits,
	// later it says the update did not finish and the old version works
	s2 := r.service(t, "0.1.0", nil, nil)
	if v := s2.Get(); v.Phase != PhaseStarted {
		t.Fatalf("right after: %+v", v)
	}
	s2.o.Now = func() time.Time { return now.Add(11 * time.Minute) }
	if v := s2.Get(); v.Phase != PhaseFailed || v.Fail != FailUnfinished || v.Version != "0.2.0" {
		t.Fatalf("later: %+v", v)
	}
	s2.Seen()
	if v := s2.Get(); v.Phase != "" || v.Version != "0.2.0" {
		t.Fatalf("after it was said: %+v", v)
	}
}

func TestNothingStartsWithoutAValidSignature(t *testing.T) {
	_, other, _ := ed25519.GenerateKey(nil)
	sum := sha256.Sum256(setupBytes)
	cases := map[string]func(r *rig) []byte{
		"wrong key":       func(r *rig) []byte { return Sign(other, "0.2.0", SetupName("0.2.0"), sum[:]) },
		"another version": func(r *rig) []byte { return Sign(r.priv, "0.1.9", SetupName("0.2.0"), sum[:]) },
		"another name":    func(r *rig) []byte { return Sign(r.priv, "0.2.0", "Halyard-Setup-0.1.9.exe", sum[:]) },
		"another file": func(r *rig) []byte {
			s := sha256.Sum256([]byte("another program"))
			return Sign(r.priv, "0.2.0", SetupName("0.2.0"), s[:])
		},
		"garbage": func(*rig) []byte { return []byte("not a signature\n") },
	}
	for name, sig := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, "0.1.0")
			r.fake.release("v0.2.0", false, setupBytes, sig(r))
			_ = r.s.Check(context.Background())
			if err := r.s.Install(); err != nil {
				t.Fatal(err)
			}
			v := r.wait(t)
			if v.Phase != PhaseFailed || v.Fail != FailSignature {
				t.Fatalf("view %+v", v)
			}
			if len(r.starts()) != 0 || len(r.leftovers(t)) != 0 {
				t.Fatalf("started %v, left %v", r.starts(), r.leftovers(t))
			}
		})
	}
}

func TestAFileChangedAfterTheCheckIsNotStarted(t *testing.T) {
	r := newRig(t, "0.1.0")
	r.fake.release("v0.2.0", false, setupBytes, r.signed("0.2.0", setupBytes))
	pub := r.priv.Public().(ed25519.PublicKey)
	r.s = r.service(t, "0.1.0", pub, func(path string) {
		if err := os.WriteFile(path, []byte("MZ another program put in its place"), 0o600); err != nil {
			t.Error(err)
		}
	})
	_ = r.s.Check(context.Background())
	_ = r.s.Install()
	if v := r.wait(t); v.Phase != PhaseFailed || v.Fail != FailChanged {
		t.Fatalf("view %+v", v)
	}
	if len(r.starts()) != 0 || len(r.leftovers(t)) != 0 {
		t.Fatalf("started %v, left %v", r.starts(), r.leftovers(t))
	}
}

func TestARedirectToAnotherHostIsRefused(t *testing.T) {
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(setupBytes) }))
	defer other.Close()
	r := newRig(t, "0.1.0")
	r.fake.release("v0.2.0", false, setupBytes, r.signed("0.2.0", setupBytes))
	r.fake.redirect[SetupName("0.2.0")] = other.URL + "/Halyard-Setup-0.2.0.exe"
	_ = r.s.Check(context.Background())
	_ = r.s.Install()
	if v := r.wait(t); v.Phase != PhaseFailed || v.Fail != FailNetwork {
		t.Fatalf("view %+v", v)
	}
	if len(r.starts()) != 0 || len(r.leftovers(t)) != 0 {
		t.Fatal("something was started or kept")
	}
	// a redirect to the same host is followed
	r2 := newRig(t, "0.1.0")
	r2.fake.release("v0.2.0", false, setupBytes, r2.signed("0.2.0", setupBytes))
	r2.fake.files["moved.exe"] = setupBytes
	r2.fake.redirect[SetupName("0.2.0")] = r2.fake.srv.URL + "/" + Repo + "/releases/download/v0.2.0/moved.exe"
	_ = r2.s.Check(context.Background())
	_ = r2.s.Install()
	if v := r2.wait(t); v.Phase != PhaseStarted {
		t.Fatalf("same host: %+v", v)
	}
}

func TestTooLarge(t *testing.T) {
	// the server sends more than the release said
	r := newRig(t, "0.1.0")
	r.fake.release("v0.2.0", false, setupBytes, r.signed("0.2.0", setupBytes))
	r.fake.files[SetupName("0.2.0")] = append(append([]byte(nil), setupBytes...), make([]byte, 1<<20)...)
	_ = r.s.Check(context.Background())
	_ = r.s.Install()
	if v := r.wait(t); v.Phase != PhaseFailed || v.Fail != FailTooLarge {
		t.Fatalf("view %+v", v)
	}
	if len(r.starts()) != 0 || len(r.leftovers(t)) != 0 {
		t.Fatal("something was started or kept")
	}
	// a release whose setup is over the limit is not offered for one press
	r2 := newRig(t, "0.1.0")
	r2.fake.answer = `{"tag_name":"v0.2.0","assets":[{"name":"Halyard-Setup-0.2.0.exe","size":` + "999999999999" + `},{"name":"Halyard-Setup-0.2.0.exe.sig","size":89}]}`
	_ = r2.s.Check(context.Background())
	if v := r2.s.Get(); v.Version != "0.2.0" || v.Way != "page" || r2.s.Install() != ErrNotHere {
		t.Fatalf("view %+v", v)
	}
}

func TestWayToUpdate(t *testing.T) {
	r := newRig(t, "0.1.0")
	r.fake.release("v0.2.0", false, setupBytes, r.signed("0.2.0", setupBytes))
	for _, c := range []struct {
		os   string
		key  bool
		want string
	}{{"windows", true, "install"}, {"darwin", true, "source"}, {"linux", true, "source"}} {
		var pub ed25519.PublicKey
		if c.key {
			pub = r.priv.Public().(ed25519.PublicKey)
		}
		s, _ := New(Options{Dir: t.TempDir(), Current: "0.1.0", Source: r.fake.source(), Key: pub, OS: c.os})
		_ = s.Check(context.Background())
		v := s.Get()
		if v.Way != c.want || v.Version != "0.2.0" {
			t.Errorf("%s key %v: way %q", c.os, c.key, v.Way)
		}
		if c.want != "install" && (v.Size != 0 || s.Install() != ErrNotHere) {
			t.Errorf("%s key %v: an install is possible", c.os, c.key)
		}
	}
	// without a key of the test's own, the built-in release key counts: a setup signed by anyone else is never started
	if _, err := ParseKey(ReleaseKey); err != nil {
		t.Fatal("the built-in release key is not a key:", err)
	}
	started := false
	s, err := New(Options{Dir: t.TempDir(), Current: "0.1.0", Source: r.fake.source(), OS: "windows",
		Start: func(string, []string) error { started = true; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Check(context.Background())
	if v := s.Get(); v.Way != "install" {
		t.Fatalf("with the release key: %+v", v)
	}
	if err := s.Install(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200 && s.Get().Phase != PhaseFailed; i++ {
		time.Sleep(25 * time.Millisecond)
	}
	if v := s.Get(); v.Phase != PhaseFailed || started {
		t.Fatalf("a setup signed by another key: %+v, started %v", v, started)
	}
}

func TestReleaseNotesArePlainTextAndShort(t *testing.T) {
	got := firstLines("## What is new\r\n- Faster search\n\n* A \x1b[31mclearer\x1b[0m page\n> quoted\n" + strings.Repeat("long line\n", 20))
	want := "What is new\nFaster search\nA [31mclearer[0m page\nquoted\nlong line\nlong line"
	if got != want {
		t.Fatalf("got %q", got)
	}
	if n := len([]rune(firstLines(strings.Repeat("y", 5000)))); n != 601 {
		t.Fatalf("%d characters", n)
	}
}

func TestLaterHidesHomeForAWeek(t *testing.T) {
	now := time.Now()
	r := newRig(t, "0.1.0")
	r.s.o.Now = func() time.Time { return now }
	r.fake.release("v0.2.0", false, setupBytes, r.signed("0.2.0", setupBytes))
	_ = r.s.Check(context.Background())
	r.s.Later()
	if !r.s.Get().Later {
		t.Fatal("Later did not hide it")
	}
	r.s.o.Now = func() time.Time { return now.Add(8 * 24 * time.Hour) }
	if r.s.Get().Later {
		t.Fatal("hidden after a week")
	}
}

func TestPipe(t *testing.T) {
	r := newRig(t, "0.1.0")
	r.fake.release("v0.2.0", false, setupBytes, r.signed("0.2.0", setupBytes))
	var v View
	resp := r.s.Call(context.Background(), MethodCheck, nil)
	if resp.IsError || json.Unmarshal([]byte(resp.Text), &v) != nil || v.Version != "0.2.0" {
		t.Fatalf("check: %+v", resp)
	}
	for _, bad := range []string{`{}`, `{"on":true,"x":1}`, `{"on":"yes"}`, ``} {
		if resp := r.s.Call(context.Background(), MethodSet, json.RawMessage(bad)); !resp.IsError {
			t.Errorf("set %q accepted", bad)
		}
	}
	if resp := r.s.Call(context.Background(), MethodSet, json.RawMessage(`{"on":false}`)); resp.IsError || r.s.On() {
		t.Fatal("set off")
	}
	if !Handles(MethodInstall) || Handles("wa_status") {
		t.Fatal("Handles")
	}
}

// A failed update says so once and can be closed; switching the check off
// takes the notice away too, also one that did not finish.
func TestAFailedUpdateCanBeClosedAndFollowsTheSwitch(t *testing.T) {
	_, other, _ := ed25519.GenerateKey(nil)
	r := newRig(t, "0.1.0")
	sum := sha256.Sum256(setupBytes)
	r.fake.release("v0.2.0", false, setupBytes, Sign(other, "0.2.0", SetupName("0.2.0"), sum[:]))
	_ = r.s.Check(context.Background())
	if err := r.s.Install(); err != nil {
		t.Fatal(err)
	}
	if v := r.wait(t); v.Phase != PhaseFailed || v.Fail != FailSignature {
		t.Fatalf("not failed: %+v", v)
	}
	// closed by the window (update.seen)
	if resp := r.s.Call(context.Background(), MethodSeen, nil); resp.IsError || strings.Contains(resp.Text, `"phase":"failed"`) {
		t.Fatalf("closing did not take it away: %s", resp.Text)
	}
	// failed again, then switched off: gone, and it stays gone when switched on again
	if err := r.s.Install(); err != nil {
		t.Fatal(err)
	}
	r.wait(t)
	r.s.SetOn(false)
	if v := r.s.Get(); v.Phase != "" || v.Fail != "" || v.Version != "" {
		t.Fatalf("switched off, the failure still shows: %+v", v)
	}
	r.s.SetOn(true)
	if v := r.s.Get(); v.Phase != "" || v.Fail != "" {
		t.Fatalf("switched on again, the old failure came back: %+v", v)
	}

	// an update that did not finish: not shown while off, and switching off forgets it
	now := time.Now()
	r2 := newRig(t, "0.1.0")
	r2.fake.release("v0.2.0", false, setupBytes, r2.signed("0.2.0", setupBytes))
	_ = r2.s.Check(context.Background())
	_ = r2.s.Install()
	r2.wait(t)
	s2 := r2.service(t, "0.1.0", nil, nil)
	s2.o.Now = func() time.Time { return now.Add(11 * time.Minute) }
	if v := s2.Get(); v.Phase != PhaseFailed || v.Fail != FailUnfinished {
		t.Fatalf("not unfinished: %+v", v)
	}
	s2.SetOn(false)
	if v := s2.Get(); v.Phase != "" || v.Fail != "" {
		t.Fatalf("switched off, 'did not finish' still shows: %+v", v)
	}
	s2.SetOn(true)
	if v := s2.Get(); v.Phase != "" || v.Fail != "" {
		t.Fatalf("switched on again, 'did not finish' came back: %+v", v)
	}
}

// "Check now" while a check is already under way waits for it and answers
// with its result, not with "could not reach GitHub".
func TestCheckNowWhileACheckRuns(t *testing.T) {
	r := newRig(t, "0.1.0")
	r.fake.release("v0.2.0", false, setupBytes, r.signed("0.2.0", setupBytes))
	r.fake.gate, r.fake.arrived = make(chan struct{}), make(chan struct{}, 1)
	first := make(chan error, 1)
	go func() { first <- r.s.Check(context.Background()) }()
	select {
	case <-r.fake.arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the first check did not ask")
	}
	second := make(chan View, 1)
	go func() {
		resp := r.s.Call(context.Background(), MethodCheck, nil)
		var v View
		if resp.IsError || json.Unmarshal([]byte(resp.Text), &v) != nil {
			t.Errorf("second check: %+v", resp)
		}
		second <- v
	}()
	select {
	case v := <-second:
		t.Fatalf("the second press answered before the check ended: %+v", v)
	case <-time.After(200 * time.Millisecond):
	}
	close(r.fake.gate)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	select {
	case v := <-second:
		if v.LastOK == nil || v.Version != "0.2.0" {
			t.Fatalf("the second press did not get the result: %+v", v)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the second press never answered")
	}
	if n := r.fake.count(); n != 1 {
		t.Fatalf("%d requests for two presses during one check", n)
	}
	// a second press whose own wait ends first gives up without a result
	r.fake.gate = make(chan struct{})
	r.s.o.Now = func() time.Time { return time.Now().Add(Every) }
	go func() { first <- r.s.Check(context.Background()) }()
	<-r.fake.arrived
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := r.s.Check(ctx); err == nil {
		t.Fatal("a wait that ran out reported success")
	}
	close(r.fake.gate)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
}

// The setup closes the daemon. Right before it starts, the daemon takes no
// new press and lets the one under way end (Hold); once it runs, the daemon
// closes its store (Started). When the setup does not start, presses are
// taken again (Release). Review finding m10.
func TestPressesEndBeforeTheSetupStarts(t *testing.T) {
	for _, c := range []struct {
		name    string
		before  func(path string)
		startOK bool
		want    string
	}{
		{"started", nil, true, "hold start started"},
		{"start failed", nil, false, "hold start release"},
		{"file changed", func(path string) { _ = os.WriteFile(path, []byte("MZ another program"), 0o600) }, true, "hold release"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, "0.1.0")
			r.fake.release("v0.2.0", false, setupBytes, r.signed("0.2.0", setupBytes))
			var mu sync.Mutex
			var steps []string
			step := func(s string) { mu.Lock(); steps = append(steps, s); mu.Unlock() }
			var holdCtx context.Context
			s, err := New(Options{Dir: r.dir, Current: "0.1.0", Source: r.fake.source(), Key: r.priv.Public().(ed25519.PublicKey), OS: "windows",
				Pause: time.Millisecond, beforeStart: c.before,
				Hold:    func(ctx context.Context) bool { mu.Lock(); holdCtx = ctx; mu.Unlock(); step("hold"); return true },
				Release: func() { step("release") },
				Start: func(string, []string) error {
					step("start")
					if !c.startOK {
						return errors.New("made-up start failure")
					}
					return nil
				},
				Started: func(ended <-chan struct{}) {
					if ended != nil {
						t.Error("a test start cannot know when the setup ends")
					}
					step("started")
				}})
			if err != nil {
				t.Fatal(err)
			}
			r.s = s
			_ = s.Check(context.Background())
			if err := s.Install(); err != nil {
				t.Fatal(err)
			}
			v := r.wait(t)
			if (v.Phase == PhaseStarted) != (c.want == "hold start started") {
				t.Fatalf("view %+v", v)
			}
			// Started runs right after the phase is set
			var got string
			for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				mu.Lock()
				got = strings.Join(steps, " ")
				mu.Unlock()
				if got == c.want || time.Now().After(end) {
					break
				}
			}
			if got != c.want {
				t.Fatalf("steps %q, want %q", got, c.want)
			}
			mu.Lock()
			hc := holdCtx
			mu.Unlock()
			if d, ok := hc.Deadline(); !ok || time.Until(d) > HoldWait {
				t.Fatalf("Hold got no time limit of at most %v", HoldWait)
			}
		})
	}
}
