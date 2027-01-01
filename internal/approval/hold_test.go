package approval

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Right before an update's setup starts, the daemon takes no new press and
// no new draft, and lets the send under way end first (review finding m10:
// the setup used to end the daemon in the middle of a send, which then
// showed as "unknown").
func TestHoldLetsTheSendUnderWayEndAndRefusesNewPresses(t *testing.T) {
	g := newRig(t)
	first := g.draft("Alice", "under way")
	second := g.draft("Alice", "pressed during the update")
	g.send.block = make(chan struct{})
	pFirst, pSecond := g.press(first.ID), g.openAt(second.ID, PlaceCard)
	sent := make(chan *Outcome, 1)
	go func() {
		out, _ := g.m.Approve(ctx(), pFirst)
		sent <- out
	}()
	for g.send.calls.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	held := make(chan bool, 1)
	go func() { held <- g.m.Hold(ctx()) }()
	for !g.m.held() {
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-held:
		t.Fatal("Hold returned while a send was under way")
	case <-time.After(50 * time.Millisecond):
	}

	// a press now: refused in plain words, nothing sent, the draft untouched
	out, err := g.m.Approve(ctx(), pSecond)
	if !errors.Is(err, ErrUpdating) || out != nil {
		t.Fatalf("a press during the update: %v, %+v", err, out)
	}
	if a := g.m.cardAnswer(ctx(), second.ID, out, err); a.Outcome != "updating" {
		t.Fatalf("the card's answer: %+v", a)
	}
	if st := g.m.Status(ctx(), []string{second.ID}); st[0].State != "waiting" {
		t.Fatalf("the refused draft: %+v", st)
	}
	if _, err := g.m.CreateDraft(ctx(), DraftIn{To: "Alice", Text: "new"}); !errors.Is(err, ErrUpdatingDraft) {
		t.Fatalf("a new draft during the update: %v", err)
	}

	close(g.send.block)
	if o := <-sent; o == nil || o.State != "sent" {
		t.Fatalf("the send under way: %+v", o)
	}
	if !<-held {
		t.Fatal("Hold did not report that no press is left")
	}
	if g.sentCount() != 1 {
		t.Fatalf("sent %d messages, want the one under way", g.sentCount())
	}
	if st := g.m.Status(ctx(), []string{first.ID}); st[0].State != "sent" {
		t.Fatalf("the send under way ended as %+v, never unknown", st)
	}

	// the setup did not start: everything works again
	g.m.Release()
	if o, err := g.m.Approve(ctx(), pSecond); err != nil || o.State != "sent" {
		t.Fatalf("a press after Release: %v, %+v", err, o)
	}
	g.draft("Alice", "after Release")
}

// Hold gives up when its time is over, so a send that hangs cannot keep an
// update from starting (the setup's own stop stays the fallback).
func TestHoldGivesUp(t *testing.T) {
	g := newRig(t)
	v := g.draft("Alice", "hangs")
	g.send.block = make(chan struct{})
	done := make(chan struct{})
	defer func() { close(g.send.block); <-done }()
	p := g.press(v.ID)
	go func() { _, _ = g.m.Approve(ctx(), p); close(done) }()
	for g.send.calls.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	c, cancel := context.WithTimeout(ctx(), 50*time.Millisecond)
	defer cancel()
	if g.m.Hold(c) {
		t.Fatal("Hold reported no press left while one hangs")
	}
}
