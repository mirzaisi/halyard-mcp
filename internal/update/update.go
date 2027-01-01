// Package update tells the person when a new Halyard is out and, on
// Windows, updates it with one press in the window.
//
// Only halyard-daemon uses it, and it is the one part of Halyard's own code
// besides the WhatsApp client that reaches the network: at most once a day,
// and when the person presses "Check now", one HTTPS request to GitHub for
// the latest release of Repo, with a fixed User-Agent and nothing about the
// person. A switch in the window turns it off; then no request is made at
// all. A check that fails is silent: the window shows when one last worked.
//
// The update itself: the setup program of the new version and its signature
// file are downloaded into a private folder, the signature (ed25519 over the
// version, the file name and the file's SHA-256, sign.go) is checked against
// ReleaseKey, and right before the setup starts the file is opened so that
// nobody can change it, and checked again. No valid signature: nothing is
// started and the file is deleted. Right before the start the daemon takes
// no new press and lets the one under way end (Options.Hold); once the setup
// runs, the daemon closes its store (Options.Started). The setup closes
// Halyard and starts it again; the phone link, the chats and the settings
// are in the data folder, which it does not touch.
//
// What the release says about itself (its description) goes only to the
// window, never to the AI: wa_status gets one fixed line (Note).
package update

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// How often the background check runs.
const (
	// HoldWait bounds Hold: a send gives up after 2 minutes
	// (internal/approval) and writes its outcome right after.
	HoldWait   = 150 * time.Second
	Every      = 24 * time.Hour
	firstAfter = 2 * time.Minute // after the daemon started, not during its busy start
	laterFor   = 7 * 24 * time.Hour
)

// UpdateArgs are the setup program's switches for an update without
// questions (the setup's own contract, packaging/windows).
var UpdateArgs = []string{"/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/UPDATE=1"}

// Options configure a Service. Dir and Current are required.
type Options struct {
	Dir     string // private folder for the state file and downloads
	Current string // the running version
	Source  Source // zero: GitHub
	// Key checks release signatures. Nil: the built-in ReleaseKey.
	Key ed25519.PublicKey
	// OS is runtime.GOOS unless a test sets it.
	OS string
	// Start runs the checked setup program (tests: a stand-in). Nil: the
	// real start (start_windows.go).
	Start func(path string, args []string) error
	// Now is for tests.
	Now func() time.Time
	// Pause is how long "Halyard closes for a moment" shows before the
	// setup starts. Zero: 3 s.
	Pause time.Duration
	// Hold runs right before the setup starts (the setup closes the
	// daemon): the daemon takes no new press and lets the one under way end,
	// within the time ctx gives (HoldWait). Release undoes it when the setup
	// does not start after all. Nil: nothing to wait for.
	Hold    func(ctx context.Context) bool
	Release func()
	// Started runs once the setup has started; the daemon then closes its
	// store. ended is closed when the setup has ended, nil when that is not
	// known (Start set by a test).
	Started func(ended <-chan struct{})
	// beforeStart runs between the download's check and the second check
	// (tests: a file swapped in between).
	beforeStart func(path string)
	Logf        func(format string, a ...any)
	// Linked reports whether a phone was ever linked to this computer. The
	// daily check runs by itself only once it says yes, so a new install
	// asks nothing before the person agreed and linked; Check now, the
	// person's own press, always asks. Nil: as if linked.
	Linked func() bool
}

// saved is the state file, update.json in Dir.
type saved struct {
	Off     bool   `json:"off,omitempty"`
	LastTry int64  `json:"last_try,omitempty"` // unix seconds
	LastOK  int64  `json:"last_ok,omitempty"`
	Found   *Found `json:"found,omitempty"`
	// Later hides the notice on Home for one version until a time.
	LaterVersion string `json:"later_version,omitempty"`
	LaterUntil   int64  `json:"later_until,omitempty"`
	// Started: a setup was started for Version while From ran.
	Started *started `json:"started,omitempty"`
}

type started struct {
	Version string `json:"version"`
	From    string `json:"from"`
	At      int64  `json:"at"`
}

// Phases of an update in progress.
const (
	PhaseNone        = ""
	PhaseDownloading = "downloading"
	PhaseChecking    = "checking"
	PhaseStarting    = "starting" // "Halyard closes for a moment and comes back"
	PhaseStarted     = "started"
	PhaseFailed      = "failed"
)

// Failure codes the window turns into a sentence with one next step.
const (
	FailNetwork    = "network"   // check the internet connection, press Update again
	FailSignature  = "signature" // not made by Halyard: nothing started, file deleted
	FailChanged    = "changed"   // the file changed after the check: nothing started
	FailTooLarge   = "too_large"
	FailDisk       = "disk"       // could not be saved
	FailStart      = "start"      // the setup did not start
	FailUnfinished = "unfinished" // started, but this version still runs
)

// Service is the update side of the daemon.
type Service struct {
	o   Options
	key ed25519.PublicKey

	mu       sync.Mutex
	st       saved
	checking bool
	// checked is closed when the check under way ends; checkErr is how it
	// ended. A second "Check now" waits for it instead of answering at once.
	checked  chan struct{}
	checkErr error
	phase    string
	fail     string
	got      int64
	total    int64
}

// New reads the state file. Leftover downloads of an interrupted update are
// removed.
func New(o Options) (*Service, error) {
	if o.Dir == "" {
		return nil, errors.New("update: no folder")
	}
	if o.OS == "" {
		o.OS = runtime.GOOS
	}
	if o.Pause == 0 {
		o.Pause = 3 * time.Second
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, err
	}
	s := &Service{o: o, key: o.Key}
	if s.key == nil && ReleaseKey != "" {
		k, err := ParseKey(ReleaseKey)
		if err != nil {
			return nil, err
		}
		s.key = k
	}
	if b, err := os.ReadFile(s.stateFile()); err == nil {
		if json.Unmarshal(b, &s.st) != nil {
			s.st = saved{} // a damaged file starts over: on, never checked
		}
	}
	s.clean()
	return s, nil
}

func (s *Service) now() time.Time {
	if s.o.Now != nil {
		return s.o.Now()
	}
	return time.Now()
}

func (s *Service) stateFile() string { return filepath.Join(s.o.Dir, "update.json") }

// save writes the state file (under s.mu).
func (s *Service) save() {
	b, err := json.Marshal(s.st)
	if err != nil {
		return
	}
	tmp := s.stateFile() + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		s.o.Logf("update: state: %v", err)
		return
	}
	if err := os.Rename(tmp, s.stateFile()); err != nil {
		s.o.Logf("update: state: %v", err)
	}
}

// clean removes downloads left by an earlier run.
func (s *Service) clean() {
	ents, _ := os.ReadDir(s.o.Dir)
	for _, e := range ents {
		n := e.Name()
		if strings.HasPrefix(n, "Halyard-Setup-") {
			_ = os.Remove(filepath.Join(s.o.Dir, n))
		}
	}
}

// On reports whether the check is switched on.
func (s *Service) On() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.st.Off
}

// SetOn switches the check on or off. Off: no request is made at all, and
// what was found is forgotten, with the result of an update that failed or
// did not finish. An update under way goes on: the person started it.
func (s *Service) SetOn(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.st.Off = !on
	if !on {
		s.st.Found = nil
		if s.phase == PhaseFailed {
			s.phase, s.fail = PhaseNone, ""
		}
		if sd := s.st.Started; sd != nil && sd.Version != s.o.Current && s.now().Unix()-sd.At >= 600 {
			s.st.Started = nil
		}
	}
	s.save()
}

// Later hides the notice on Home for the version found, for a week. The
// window's Settings still show it.
func (s *Service) Later() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.Found == nil {
		return
	}
	s.st.LaterVersion, s.st.LaterUntil = s.st.Found.Version, s.now().Add(laterFor).Unix()
	s.save()
}

var errOff = errors.New("update: the check is switched off")

// Check asks GitHub now. It does nothing when the check is off or this is
// not a release build. A failure is kept quiet: only the time of the last
// check that worked is shown. When a check is already under way (the daily
// one, or an earlier press), it waits for that one and returns how it ended,
// so the window does not take "still asking" for "could not reach GitHub".
func (s *Service) Check(ctx context.Context) error {
	s.mu.Lock()
	if s.st.Off {
		s.mu.Unlock()
		return errOff
	}
	if !IsRelease(s.o.Current) {
		s.mu.Unlock()
		return nil
	}
	if s.checking {
		done := s.checked
		s.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.st.Off {
			return errOff
		}
		return s.checkErr
	}
	s.checking, s.checked = true, make(chan struct{})
	s.st.LastTry = s.now().Unix()
	s.save()
	s.mu.Unlock()

	f, err := s.o.Source.latest(ctx)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.checking = false
	defer close(s.checked)
	if s.st.Off { // switched off while asking: keep nothing
		s.checkErr = errOff
		return errOff
	}
	s.checkErr = err
	if err != nil {
		s.o.Logf("update: check did not work (%v)", errKind(err))
		return err
	}
	s.st.LastOK = s.now().Unix()
	if f != nil && Newer(f.Version, s.o.Current) {
		s.st.Found = f
	} else {
		s.st.Found = nil
	}
	s.save()
	return nil
}

// errKind is a failure without addresses or answers, for the log.
func errKind(err error) string {
	switch {
	case errors.Is(err, errNotAllowed):
		return "address not allowed"
	case errors.Is(err, errTooLarge):
		return "answer too large"
	case errors.Is(err, errAnswer):
		return "answer not readable"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "timed out"
	}
	return "no connection"
}

// due reports whether the daily check should run now.
func (s *Service) due() bool {
	if s.o.Linked != nil && !s.o.Linked() {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.st.Off && IsRelease(s.o.Current) && s.now().Sub(time.Unix(s.st.LastTry, 0)) >= Every
}

// Run checks once a day until ctx ends.
func (s *Service) Run(ctx context.Context) {
	wait := firstAfter
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = time.Hour
		if s.due() {
			_ = s.Check(ctx)
		}
	}
}

// Available is the newer version found, "" when none (or the check is off).
func (s *Service) Available() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.Off || s.st.Found == nil || !Newer(s.st.Found.Version, s.o.Current) {
		return ""
	}
	return s.st.Found.Version
}

// View is what the window shows (the pipe's update.get).
type View struct {
	On      bool   `json:"on"`
	Current string `json:"current"`
	LastOK  *int64 `json:"last_ok"` // unix ms of the last check that worked
	// Version is the newer release, "" when none. Notes are its first lines
	// as plain text, Size its setup's size.
	Version string `json:"version"`
	Notes   string `json:"notes"`
	Size    int64  `json:"size"`
	// How the person updates: "install" (one press, Windows with a release
	// key), "page" (the release page in the browser), "source" (macOS and
	// Linux: from source).
	Way     string `json:"way"`
	Later   bool   `json:"later"` // hidden on Home for now
	Phase   string `json:"phase"`
	Fail    string `json:"fail"`
	Got     int64  `json:"got"`
	Total   int64  `json:"total"`
	Updated string `json:"updated"` // the version an update in the window just brought, "" when none
	From    string `json:"from"`
}

// Get is the window's view.
func (s *Service) Get() View {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := View{On: !s.st.Off, Current: s.o.Current, Phase: s.phase, Fail: s.fail, Got: s.got, Total: s.total}
	if s.st.Off && v.Phase == PhaseFailed { // switched off: no failure notice either
		v.Phase, v.Fail = PhaseNone, ""
	}
	if s.st.LastOK > 0 {
		ms := s.st.LastOK * 1000
		v.LastOK = &ms
	}
	if f := s.st.Found; f != nil && !s.st.Off && Newer(f.Version, s.o.Current) {
		v.Version, v.Notes = f.Version, f.Notes
		v.Way = s.way(f)
		if v.Way == "install" {
			v.Size = f.Setup
		}
		v.Later = s.st.LaterVersion == f.Version && s.now().Unix() < s.st.LaterUntil
	}
	// a setup started earlier: this run is its result, it is still running,
	// or it did not finish (the old version kept working)
	if sd := s.st.Started; sd != nil && v.Phase == PhaseNone {
		age := s.now().Unix() - sd.At
		switch {
		case sd.Version == s.o.Current && age < 24*3600:
			v.Updated, v.From = sd.Version, sd.From
		case sd.Version != s.o.Current && age < 600:
			v.Phase = PhaseStarted
		case sd.Version != s.o.Current && !s.st.Off:
			v.Phase, v.Fail = PhaseFailed, FailUnfinished
		}
	}
	return v
}

// way is how a found release can be installed (under s.mu).
func (s *Service) way(f *Found) string {
	switch {
	case s.o.OS != "windows":
		return "source"
	case s.key == nil || f.Setup == 0:
		return "page"
	}
	return "install"
}

// Seen forgets "just updated" once the window has said it.
func (s *Service) Seen() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sd := s.st.Started; sd != nil && (sd.Version == s.o.Current || s.now().Unix()-sd.At >= 600) {
		s.st.Started = nil
		s.save()
	}
	if s.phase == PhaseFailed {
		s.phase, s.fail = PhaseNone, ""
	}
}
