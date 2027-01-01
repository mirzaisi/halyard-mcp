//go:build !windows

package main

import "github.com/wailsapp/wails/v3/pkg/application"

// On macOS and Linux the toolkit's own calls are used; that they never
// activate the window there was not checked (the window was not run on
// either, docs/APP_SHELL.md).

func quietRestore(w *application.WebviewWindow)      { w.UnMinimise() }
func quietTop(w *application.WebviewWindow, on bool) { w.SetAlwaysOnTop(on) }
func isForeground(w *application.WebviewWindow) bool { return w.IsFocused() }
