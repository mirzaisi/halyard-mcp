package main

// Coming to the front (docs/APP_SHELL.md). Windows does not let a background
// program take the keyboard, and Halyard must not try: a window that the AI
// app's halyard-mcp starts (--draft=<id>, or --page=<name> from the setup
// card) is created hidden and is never activated, not by being created,
// shown, restored or raised, also when a second start hands over to the
// window that is open. It comes up above the other windows for a moment
// without the focus (always on top, shown, on top taken back), is restored
// when minimised, and its taskbar button flashes. Only the person's click
// activates it. A start without those flags (the Start menu, a second click
// on the program) is the person's own: the window opens maximised and takes
// the focus as usual.
//
// It is never shown empty: it comes up once the page has reported that the
// asked screen is drawn (bridge.js posts drawnMessage), or after openWait
// with the page's background and the line "Opening Halyard…" that the asset
// handler puts into the first HTML (page.go). Nothing hides or closes it by
// itself afterwards.

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"halyard/internal/appshell/front"
	"halyard/internal/card"
)

// drawnMessage is what bridge.js posts once the page has drawn its first
// screen.
const drawnMessage = "halyard:drawn"

// openWait is how long a hidden window waits for the page's report before it
// comes up anyway.
const openWait = 2 * time.Second

// fromAIApp reports whether the command line is one halyard-mcp starts the
// window with: any --draft (also one whose id is refused) or a known --page.
// Such a start never takes the focus.
func fromAIApp(args []string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, front.DraftArg) {
			return true
		}
		if name, ok := strings.CutPrefix(a, card.PageArg); ok {
			if _, ok := card.WindowURL(name); ok {
				return true
			}
		}
	}
	return false
}

// native is the window as the front door moves it. None of these activates
// the window (front_windows.go).
type native interface {
	// minimised reports whether the window is minimised.
	minimised() bool
	// restoreQuiet restores a minimised window without activating it.
	restoreQuiet()
	// onTop puts the window above all others (shown, when it was hidden) or
	// takes that back, keeping its place in the order.
	onTop(on bool)
	// markShown is the toolkit's own show: the window is visible already, so
	// it changes nothing there, but the toolkit knows it is shown and makes
	// the web content visible.
	markShown()
	// active reports whether the window is the one the person works in.
	active() bool
	// flash flashes the taskbar button.
	flash()
	// showFocus is the person's own start: restored, shown and focused.
	showFocus()
	// js runs a script in the page.
	js(script string)
}

// raiseQuiet brings the window up above the others without activating it.
func raiseQuiet(n native) {
	if n.minimised() {
		n.restoreQuiet()
	}
	n.onTop(true)
	n.markShown()
	n.onTop(false)
	if !n.active() {
		n.flash()
	}
}

// door is the window's one way to the front.
type door struct {
	mu    sync.Mutex
	n     native
	quiet bool // started by the AI app: hidden until the page is drawn, never activated
	up    bool // shown
}

// newDoor is the door for a window started with args.
func newDoor(n native, args []string) *door {
	q := fromAIApp(args)
	return &door{n: n, quiet: q, up: !q}
}

// drawn is the page's report that its first screen is drawn, or openWait
// passing without one: a hidden window comes up once.
func (d *door) drawn() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.up {
		return
	}
	d.up = true
	raiseQuiet(d.n)
}

// handover is a second start's command line, which the open window gets:
// it goes to the draft or page named there, and comes to the front. A start
// from the AI app never takes the focus; the person's own does.
func (d *door) handover(args []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if id, ok := front.DraftFromArgs(args); ok {
		b, _ := json.Marshal(id)
		// the page decides whether it may go there (bridge.js): never while
		// the person types or presses, and the draft that is open stays
		d.n.js("window.__hyOpen&&window.__hyOpen(" + string(b) + ")")
	} else if u := startPage(args); u != "/" {
		h, _ := json.Marshal(strings.TrimPrefix(u, "/#"))
		d.n.js("location.hash=" + string(h))
	}
	if !fromAIApp(args) {
		d.up = true
		d.n.showFocus()
		return
	}
	if d.up {
		raiseQuiet(d.n)
	}
	// still hidden: it comes up when the page is drawn
}
