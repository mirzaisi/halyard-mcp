package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

var (
	// ErrNothing: there is no newer version to install.
	ErrNothing = errors.New("update: no newer version")
	// ErrNotHere: this computer updates another way (no release key yet,
	// not Windows, no signed setup in the release).
	ErrNotHere = errors.New("update: not updated from the window here")
)

// Install downloads, checks and starts the setup of the version found. It
// returns at once; the window follows the phase with Get.
func (s *Service) Install() error {
	s.mu.Lock()
	f := s.st.Found
	switch {
	case s.st.Off || f == nil || !Newer(f.Version, s.o.Current):
		s.mu.Unlock()
		return ErrNothing
	case s.way(f) != "install":
		s.mu.Unlock()
		return ErrNotHere
	case s.phase == PhaseDownloading || s.phase == PhaseChecking || s.phase == PhaseStarting || s.phase == PhaseStarted:
		s.mu.Unlock()
		return nil // already under way
	}
	s.phase, s.fail, s.got, s.total = PhaseDownloading, "", 0, f.Setup
	s.st.Started = nil
	fc := *f
	s.mu.Unlock()
	go s.install(fc)
	return nil
}

func (s *Service) set(phase, fail string) {
	s.mu.Lock()
	s.phase, s.fail = phase, fail
	s.mu.Unlock()
}

func (s *Service) failed(code string, remove ...string) {
	for _, p := range remove {
		_ = os.Remove(p)
	}
	s.o.Logf("update: not installed (%s); the running version is kept", code)
	s.set(PhaseFailed, code)
}

// fetchFail names a download failure for the window.
func fetchFail(err error) string {
	switch {
	case errors.Is(err, errTooLarge), errors.Is(err, errSize):
		return FailTooLarge
	case errors.Is(err, errDisk):
		return FailDisk
	}
	return FailNetwork
}

var errDisk = errors.New("update: could not save")

// diskWriter marks write errors as errDisk.
type diskWriter struct{ w io.Writer }

func (d diskWriter) Write(p []byte) (int, error) {
	n, err := d.w.Write(p)
	if err != nil {
		return n, errDisk
	}
	return n, nil
}

func (s *Service) install(f Found) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	name := SetupName(f.Version)
	path := filepath.Join(s.o.Dir, name)
	part := path + ".part"
	_ = os.Remove(part)
	_ = os.Remove(path)

	// the signature first: it is small, and without it nothing is downloaded
	var sig bytes.Buffer
	if err := s.o.Source.fetch(ctx, f.Tag, name+SigSuffix, maxSig, 0, &sig, nil); err != nil {
		s.failed(fetchFail(err))
		return
	}
	out, err := os.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		s.failed(FailDisk)
		return
	}
	h := sha256.New()
	err = s.o.Source.fetch(ctx, f.Tag, name, MaxInstaller, f.Setup, io.MultiWriter(diskWriter{out}, h), func(n int64) {
		s.mu.Lock()
		s.got = n
		s.mu.Unlock()
	})
	if cerr := out.Close(); err == nil && cerr != nil {
		err = errDisk
	}
	if err != nil {
		s.failed(fetchFail(err), part)
		return
	}
	s.set(PhaseChecking, "")
	if !Verify(s.key, f.Version, name, h.Sum(nil), sig.Bytes()) {
		s.failed(FailSignature, part)
		return
	}
	if err := os.Rename(part, path); err != nil {
		s.failed(FailDisk, part)
		return
	}

	s.set(PhaseStarting, "")
	// The setup closes the daemon: first no new press, and the one under
	// way ends, so the setup never ends the daemon in the middle of a send.
	held := false
	if s.o.Hold != nil {
		hctx, hcancel := context.WithTimeout(ctx, HoldWait)
		if !s.o.Hold(hctx) {
			s.o.Logf("update: a press was still under way after %v; the setup starts anyway", HoldWait)
		}
		hcancel()
		held = true
	}
	release := func() {
		if held && s.o.Release != nil {
			s.o.Release()
		}
	}
	time.Sleep(s.o.Pause)
	if s.o.beforeStart != nil {
		s.o.beforeStart(path)
	}
	// opened so that nothing can write, rename or delete it until the setup
	// has started, and checked again through that same handle
	lf, err := openLocked(path)
	if err != nil {
		release()
		s.failed(FailChanged, path)
		return
	}
	h2 := sha256.New()
	if _, err := io.Copy(h2, lf); err != nil || !Verify(s.key, f.Version, name, h2.Sum(nil), sig.Bytes()) {
		lf.Close()
		release()
		s.failed(FailChanged, path)
		return
	}
	s.mu.Lock()
	s.st.Started = &started{Version: f.Version, From: s.o.Current, At: s.now().Unix()}
	s.save()
	s.mu.Unlock()
	var ended <-chan struct{}
	if s.o.Start != nil {
		err = s.o.Start(path, UpdateArgs)
	} else {
		ended, err = startSetup(path, UpdateArgs)
	}
	lf.Close()
	if err != nil {
		s.mu.Lock()
		s.st.Started = nil
		s.save()
		s.mu.Unlock()
		release()
		s.failed(FailStart, path)
		return
	}
	s.o.Logf("update: the setup of %s started", f.Version)
	s.set(PhaseStarted, "")
	if s.o.Started != nil {
		s.o.Started(ended)
	}
}
