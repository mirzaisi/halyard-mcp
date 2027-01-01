package appshell

// The "Get it" buttons of the setup step and Settings: a person who uses an
// AI only on its website gets the maker's desktop app, because a website
// cannot reach a program on the computer. The page names one of a few fixed
// ids; the address is chosen here, so the page can never pass one. The
// person's own browser opens it: nothing loads inside the window, whose
// content policy stays as it is.

import (
	"context"
	"encoding/json"
)

// downloadPages are the makers' own download pages, by the id the page
// sends (read 26 Dec 2026). Each serves the person's system itself.
var downloadPages = map[string]string{
	// Anthropic: "Claude apps are available to all plan types: Free, Pro, ..."
	"claude-desktop": "https://claude.com/download",
	// OpenAI: the ChatGPT desktop app; its local chats read ~/.codex/config.toml
	"chatgpt": "https://chatgpt.com/download/",
	// Google: the Antigravity app, for Gemini users; personal plans include it
	"antigravity": "https://antigravity.google/download/",
	// Halyard's own newest release, when the window cannot update by itself
	// (update.go): on macOS and Linux, which update from source
	"release": releasePage,
	// the newest Windows setup at its fixed address (packaging/release
	// LatestSetupName), when Update itself is not possible on Windows: the
	// browser downloads it, and the person opens it
	"setup": setupDownload,
}

// setupDownload is the fixed address of the newest Halyard-Setup.exe.
const setupDownload = releasePage + "/download/Halyard-Setup.exe"

// opOpenPage opens one of downloadPages in the person's browser. An unknown
// id opens nothing.
func (s *Shell) opOpenPage(_ context.Context, raw json.RawMessage) (any, *Error) {
	var in struct {
		ID string `json:"id"`
	}
	if e := decode(raw, &in); e != nil {
		return nil, e
	}
	url, ok := downloadPages[in.ID]
	if !ok {
		return nil, fail(codeInvalid, "unknown_page")
	}
	if s.Open == nil {
		return nil, fail(codeNotAvailable, "")
	}
	if err := s.Open(url); err != nil {
		return nil, fail(codeInternal, "browser")
	}
	return map[string]any{"ok": true}, nil
}
