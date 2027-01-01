//go:build windows

package main

import (
	"os"
	"regexp"
	"testing"
)

// Every SetWindowPos the door makes keeps the window from being activated,
// and only going on top shows it.
func TestTopFlagsNeverActivate(t *testing.T) {
	for _, on := range []bool{true, false} {
		f := topFlags(on)
		if f&swpNoActivate == 0 || f&swpNoMove == 0 || f&swpNoSize == 0 {
			t.Errorf("onTop(%v) flags %#x", on, f)
		}
		if (f&swpShowWindow != 0) != on {
			t.Errorf("onTop(%v) shows: %v", on, f&swpShowWindow != 0)
		}
	}
	if hwndTopmost != ^uintptr(0) || hwndNoTopmost != ^uintptr(1) || swShowNoActivate != 4 {
		t.Error("Win32 constants")
	}
}

// The front door's files call nothing that activates the window: no
// SetForegroundWindow, no toolkit Focus, restore or always-on-top outside
// the person's own start (showFocus) and the other platforms' file.
func TestFrontCallsNoActivation(t *testing.T) {
	bad := regexp.MustCompile(`SetForegroundWindow|SetActiveWindow|BringWindowToTop|SetFocus|\.Focus\(\)|\.UnMinimise\(\)|\.Restore\(\)|SetAlwaysOnTop|SW_SHOW\b|SW_RESTORE`)
	comments := regexp.MustCompile(`(?m)//.*$`)
	for _, name := range []string{"front.go", "front_windows.go"} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		b = comments.ReplaceAll(b, nil)
		if m := bad.Find(b); m != nil {
			t.Errorf("%s calls %s", name, m)
		}
	}
	b, err := os.ReadFile("front_toolkit.go")
	if err != nil {
		t.Fatal(err)
	}
	// the toolkit file may focus only inside showFocus
	b = comments.ReplaceAll(b, nil)
	body := regexp.MustCompile(`(?s)func \(t toolkitWindow\) showFocus\(\) \{.*?\n\}`).ReplaceAll(b, nil)
	if m := bad.Find(body); m != nil {
		t.Errorf("front_toolkit.go calls %s outside showFocus", m)
	}
}
