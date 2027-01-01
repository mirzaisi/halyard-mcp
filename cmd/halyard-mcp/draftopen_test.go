package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"halyard/internal/appshell/front"
	"halyard/internal/card"
)

// openDraft with stand-ins: no window program is ever started.
func TestOpenDraft(t *testing.T) {
	id := strings.Repeat("3c", 16)
	clock := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	on := true
	var started []string
	var fail error
	d := &draftDoor{on: func() bool { return on }, now: func() time.Time { return clock },
		start: func(x string) error { started = append(started, x); return fail }}
	ctx := context.Background()

	if !d.open(ctx, id) || len(started) != 1 || started[0] != id {
		t.Fatalf("not opened: %v", started)
	}
	// the same draft again at once: the window is on its way, not started twice
	if !d.open(ctx, id) || len(started) != 1 {
		t.Fatalf("started twice: %v", started)
	}
	// at most one raise per raiseGap, across drafts: another draft (or the
	// same one later) waits in the window's list and is reported not opened
	clock = clock.Add(draftGap)
	if d.open(ctx, id) || len(started) != 1 {
		t.Fatalf("raised again within the gap: %v", started)
	}
	other := strings.Repeat("d4", 16)
	if d.open(ctx, other) || len(started) != 1 {
		t.Fatalf("another draft raised the window within the gap: %v", started)
	}
	clock = clock.Add(raiseGap)
	if !d.open(ctx, id) || len(started) != 2 {
		t.Fatalf("not started again after the gap: %v", started)
	}
	clock = clock.Add(raiseGap)
	if !d.open(ctx, other) || len(started) != 3 || started[2] != other {
		t.Fatalf("second draft: %v", started)
	}
	clock = clock.Add(raiseGap)
	// never anything but a draft id in its fixed form
	for _, bad := range []string{"", "start", "../x", strings.ToUpper(id), id + "&screen=settings", id[:31], "--page=settings"} {
		if d.open(ctx, bad) {
			t.Errorf("%q opened", bad)
		}
	}
	if len(started) != 3 {
		t.Fatalf("a refused id started the window: %v", started)
	}
	// the person switched it off
	on = false
	if d.open(ctx, strings.Repeat("11", 16)) || len(started) != 3 {
		t.Fatalf("opened while off: %v", started)
	}
	on = true
	// an ended call opens nothing
	done, cancel := context.WithCancel(ctx)
	cancel()
	if d.open(done, strings.Repeat("22", 16)) || len(started) != 3 {
		t.Fatalf("opened for an ended call: %v", started)
	}
	// the window program could not start: not opened, and the next call tries again
	fail = errors.New("no window program")
	x := strings.Repeat("33", 16)
	if d.open(ctx, x) {
		t.Fatal("reported opened although the start failed")
	}
	fail = nil
	if !d.open(ctx, x) || started[len(started)-1] != x {
		t.Fatalf("not tried again: %v", started)
	}
}

// The real start refuses anything that is not a draft id before it looks for
// the window program.
func TestStartDraftWindowRefuses(t *testing.T) {
	if err := startDraftWindow("--page=settings"); !errors.Is(err, errUnknownDraft) {
		t.Fatalf("err = %v", err)
	}
}

// A start at a draft is never handed the foreground; a page start is.
func TestDraftStartGetsNoForeground(t *testing.T) {
	id := strings.Repeat("3c", 16)
	if grantsForeground([]string{`C:\x\halyard.exe`, front.DraftArg + id}) {
		t.Fatal("a draft start gets the foreground")
	}
	if grantsForeground([]string{`C:\x\halyard.exe`, card.PageArg + "approvals"}) {
		t.Fatal("too many drafts get the foreground")
	}
	if !grantsForeground([]string{`C:\x\halyard.exe`, card.PageArg + "chats"}) {
		t.Fatal("a page start gets no foreground")
	}
}
