// Package front is what halyard-mcp and the window share about bringing the
// window to a draft when the person's AI app cannot show Halyard's card
// (docs/APP_SHELL.md, "Coming to the front"): the setting "Open Halyard's
// window when my AI app cannot show the card" (on by default) and the
// command-line flag that names the draft.
//
// The flag carries only a draft id in its fixed form (32 lowercase hex
// characters, as internal/approval makes them); anything else opens nothing.
// The setting is the window's own: a small file in the data folder that the
// window writes and halyard-mcp only reads. It decides only whether the window
// opens; it grants nothing (the daemon still checks every press).
package front

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// DraftArg is the window's command-line flag for a draft: --draft=<id>.
const DraftArg = "--draft="

// FileName is the setting's file in the data folder.
const FileName = "window-front.json"

// ValidDraftID reports whether id has a draft id's fixed form: 32 lowercase
// hex characters.
func ValidDraftID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// DraftURL is the window's address for the draft id, and whether the id has
// the fixed form.
func DraftURL(id string) (string, bool) {
	if !ValidDraftID(id) {
		return "", false
	}
	return "/#screen=approval&id=" + id, true
}

// DraftFromArgs is the draft id of the first --draft=<id> in args, when it has
// the fixed form.
func DraftFromArgs(args []string) (string, bool) {
	for _, a := range args {
		if len(a) > len(DraftArg) && a[:len(DraftArg)] == DraftArg {
			id := a[len(DraftArg):]
			return id, ValidDraftID(id)
		}
	}
	return "", false
}

type setting struct {
	OpenWindow *bool `json:"open_window"`
}

// On reports whether the window opens at a draft that the AI app cannot show
// on a card. It is on by default: no file, an unreadable file or one that does
// not say "open_window" all count as on.
func On(dataDir string) bool {
	b, err := os.ReadFile(filepath.Join(dataDir, FileName))
	if err != nil || len(b) > 4096 {
		return true
	}
	var s setting
	if json.Unmarshal(b, &s) != nil || s.OpenWindow == nil {
		return true
	}
	return *s.OpenWindow
}

// Set stores the setting: written whole to a new file next to it and moved
// into place, readable only by this account.
func Set(dataDir string, on bool) error {
	if dataDir == "" {
		return errors.New("no data folder")
	}
	b, err := json.Marshal(setting{OpenWindow: &on})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dataDir, FileName+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(append(b, '\n'))
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(name, filepath.Join(dataDir, FileName))
	}
	if werr != nil {
		_ = os.Remove(name)
	}
	return werr
}
