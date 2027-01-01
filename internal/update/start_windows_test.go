package update

import (
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// While the checked file is held open nobody can write, rename or delete
// it, so what was checked is what starts.
func TestTheCheckedFileCannotBeSwapped(t *testing.T) {
	p := filepath.Join(t.TempDir(), "Halyard-Setup-0.2.0.exe")
	if err := os.WriteFile(p, setupBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := openLocked(p)
	if err != nil {
		t.Fatal(err)
	}
	if w, err := os.OpenFile(p, os.O_WRONLY, 0); err == nil {
		w.Close()
		t.Error("the file could be opened for writing")
	}
	if err := os.Rename(p, p+".x"); err == nil {
		t.Error("the file could be renamed")
	}
	if err := os.Remove(p); err == nil {
		t.Error("the file could be deleted")
	}
	if r, err := os.Open(p); err != nil {
		t.Errorf("the file cannot be read (a start reads it): %v", err)
	} else {
		r.Close()
	}
	f.Close()
	if err := os.Remove(p); err != nil {
		t.Errorf("after the start the file is free again: %v", err)
	}
}

// The whole update with the real start, on a stand-in setup (this test
// program, which only writes down its arguments): downloaded from the local
// server, checked, started with the update switches.
func TestTheRealStartRunsAStandIn(t *testing.T) {
	if testing.Short() {
		t.Skip("copies the test program")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "args.txt")
	t.Setenv(stubEnv, out)
	r := newRig(t, "0.1.0")
	r.fake.release("v0.2.0", false, body, r.signed("0.2.0", body))
	got := make(chan (<-chan struct{}), 1)
	s, err := New(Options{Dir: r.dir, Current: "0.1.0", Source: r.fake.source(), Key: r.priv.Public().(ed25519.PublicKey), OS: "windows", Pause: time.Millisecond,
		Started: func(ended <-chan struct{}) { got <- ended }})
	if err != nil {
		t.Fatal(err)
	}
	r.s = s
	if err := s.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.Install(); err != nil {
		t.Fatal(err)
	}
	if v := r.wait(t); v.Phase != PhaseStarted {
		t.Fatalf("view %+v", v)
	}
	end := time.Now().Add(30 * time.Second)
	for {
		b, err := os.ReadFile(out)
		if err == nil && len(b) > 0 {
			if string(b) != "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /UPDATE=1" {
				t.Fatalf("the stand-in got %q", b)
			}
			break
		}
		if time.Now().After(end) {
			t.Fatal("the stand-in did not run")
		}
		time.Sleep(50 * time.Millisecond)
	}
	// the daemon learns when the setup has ended (it waits for that, closed)
	select {
	case ended := <-got:
		if ended == nil {
			t.Fatal("the real start gave no way to know when the setup ends")
		}
		select {
		case <-ended:
		case <-time.After(30 * time.Second):
			t.Fatal("the end of the stand-in was not noticed")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Started was not called")
	}
	// let the stand-in end before the folder is removed
	p := filepath.Join(r.dir, SetupName("0.2.0"))
	for i := 0; i < 100; i++ {
		if os.Remove(p) == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
}
