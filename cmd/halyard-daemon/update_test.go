package main

import (
	"strings"
	"sync"
	"testing"
	"time"
)

// After an update's setup started, the daemon closes its pipe and store
// first and then waits: the setup ends it and starts the new version. If
// the setup ends without having stopped it, the daemon starts itself again
// (after giving up its lock) instead of leaving Halyard stopped.
func TestAfterUpdateClosesFirstAndStartsAgainOnlyIfTheSetupLeftIt(t *testing.T) {
	var mu sync.Mutex
	var steps []string
	step := func(s string) { mu.Lock(); steps = append(steps, s); mu.Unlock() }
	got := func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(steps, " ") }
	logf := func(string, ...any) { step("log") }

	ended := make(chan struct{})
	done := make(chan struct{})
	go func() {
		afterUpdate(logf, func() { step("close") }, ended, func() { step("release") }, func() error { step("again"); return nil })
		close(done)
	}()
	for !strings.Contains(got(), "close") {
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-done:
		t.Fatal("it did not wait for the setup")
	case <-time.After(50 * time.Millisecond):
	}
	if g := got(); strings.Contains(g, "again") || strings.Contains(g, "release") {
		t.Fatalf("it started again while the setup runs: %s", g)
	}
	close(ended) // the setup ended and this program still runs
	<-done
	if g := got(); g != "close log log release again" {
		t.Fatalf("steps %q", g)
	}

	// when the setup's end is not known, it waits a limited time
	old := setupWaitUnknown
	setupWaitUnknown = 20 * time.Millisecond
	defer func() { setupWaitUnknown = old }()
	steps = nil
	afterUpdate(logf, func() { step("close") }, nil, func() { step("release") }, func() error { step("again"); return nil })
	if g := got(); !strings.HasPrefix(g, "close") || !strings.HasSuffix(g, "release again") {
		t.Fatalf("steps without a known end %q", g)
	}
}
