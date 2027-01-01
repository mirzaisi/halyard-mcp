package main

// A draft without a card (docs/APP_SHELL.md, "Coming to the front"): when
// the AI app that called wa_draft_message cannot show Halyard's card, this
// program starts Halyard's window at exactly that draft. The window comes up
// above the other windows without taking the keyboard; the person reads the
// draft there and presses Send or Not now. Only the draft id goes to the
// window, in its fixed form (internal/appshell/front), never text from the
// AI or the draft.

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"halyard/internal/appshell/front"
	"halyard/internal/card"
	"halyard/internal/paths"
)

// draftGap is how long a second call for the same draft does not start the
// window again: the window is already on its way there.
const draftGap = 5 * time.Second

// raiseGap is how long after one raise no other draft brings the window up
// again: an AI that makes or replaces drafts quickly cannot keep it popping
// over other windows. Such a draft waits in the window's list meanwhile,
// and the answer says so (openDraft reports false).
const raiseGap = 30 * time.Second

// draftDoor opens the window at drafts. on reads the person's setting "Open
// Halyard's window when my AI app cannot show the card"; start starts the
// window with --draft=<id>. Tests replace both.
type draftDoor struct {
	on    func() bool
	start func(id string) error
	now   func() time.Time

	mu   sync.Mutex
	last string
	at   time.Time
}

var drafts = &draftDoor{
	on:    func() bool { return front.On(paths.Resolve().Data) },
	start: startDraftWindow,
	now:   time.Now,
}

// openDraft opens Halyard's window at the draft draftID, and reports whether
// it did: false when the id is not a draft id, the person switched the
// setting off, another draft raised the window less than raiseGap ago, ctx
// ended, or the window program could not be started.
func openDraft(ctx context.Context, draftID string) (opened bool) {
	return drafts.open(ctx, draftID)
}

func (d *draftDoor) open(ctx context.Context, id string) bool {
	if ctx.Err() != nil || !front.ValidDraftID(id) || !d.on() {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	since := now.Sub(d.at)
	if !d.at.IsZero() && since >= 0 && id == d.last && since < draftGap {
		return true
	}
	if !d.at.IsZero() && since >= 0 && since < raiseGap {
		return false
	}
	if ctx.Err() != nil || d.start(id) != nil {
		return false
	}
	d.last, d.at = id, now
	return true
}

// raise brings the window up another way than at a draft, for something the
// AI caused: under the same setting and the same raiseGap as drafts.
func (d *draftDoor) raise(start func() bool) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if since := now.Sub(d.at); !d.on() || !d.at.IsZero() && since >= 0 && since < raiseGap || !start() {
		return false
	}
	d.last, d.at = "", now
	return true
}

// startDraftWindow starts the window program next to this one (setupopen.go,
// windowPath) with the one flag --draft=<id>: no shell, the window's folder as
// its working folder, nothing of the MCP connection passed on. A window that
// is already open gets the flag and goes to the draft there.
func startDraftWindow(id string) error {
	if !front.ValidDraftID(id) {
		return errUnknownDraft
	}
	p, err := windowPath()
	if err != nil {
		return err
	}
	cmd := exec.Command(p, front.DraftArg+id)
	cmd.Dir = filepath.Dir(p)
	return startWindow(cmd)
}

// grantsForeground reports whether a window start with these arguments may
// be handed the foreground (Windows): a page the person asked for, yes; a
// draft the AI made, or the Approvals page when it made too many, no.
func grantsForeground(args []string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, front.DraftArg) || a == card.PageArg+"approvals" {
			return false
		}
	}
	return true
}

type draftErr string

func (e draftErr) Error() string { return string(e) }

const errUnknownDraft = draftErr("not a draft id")
