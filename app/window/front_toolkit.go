package main

import "github.com/wailsapp/wails/v3/pkg/application"

// toolkitWindow is the native interface over the toolkit's window. The calls
// that would activate the window on Windows (the toolkit's restore,
// always-on-top and focus) are replaced there by quietRestore and quietTop
// (front_windows.go). Each method runs on its own; none may be called from
// inside another's main-thread call.
type toolkitWindow struct{ w *application.WebviewWindow }

func (t toolkitWindow) minimised() bool { return t.w.IsMinimised() }
func (t toolkitWindow) restoreQuiet()   { quietRestore(t.w) }
func (t toolkitWindow) onTop(on bool)   { quietTop(t.w, on) }
func (t toolkitWindow) markShown()      { t.w.Show() }
func (t toolkitWindow) active() bool    { return isForeground(t.w) }
func (t toolkitWindow) flash()          { t.w.Flash(true) }
func (t toolkitWindow) js(s string)     { t.w.ExecJS(s) }
func (t toolkitWindow) showFocus() {
	if t.w.IsMinimised() {
		t.w.UnMinimise()
	}
	t.w.Show()
	t.w.Focus()
}
