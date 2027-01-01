package appshell

// The update notice (internal/update, in the daemon): the window shows that
// a new version is out, its first lines as plain text, and on Windows one
// press that downloads, checks and starts the setup. Asking GitHub and the
// download are the daemon's: this process never reaches the network and
// does not link the updater (internal/guard checks that).

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
)

// The daemon's update pipe methods (internal/update/pipe.go; a test
// compares them).
const (
	updateGet     = "update.get"
	updateCheck   = "update.check"
	updateSet     = "update.set"
	updateLater   = "update.later"
	updateInstall = "update.install"
	updateSeen    = "update.seen"
)

// releasePage is internal/update.ReleasePage (a test compares them): the
// one address the "release page" button opens.
const releasePage = "https://github.com/mirzaisi/halyard-mcp/releases/latest"

// updateView is internal/update.View, decoded field by field so nothing
// else passes through, and what this window adds: whether an AI app still
// runs the halyard-mcp the update replaced.
type updateView struct {
	On      bool   `json:"on"`
	Current string `json:"current"`
	LastOK  *int64 `json:"last_ok"`
	Version string `json:"version"`
	Notes   string `json:"notes"`
	Size    int64  `json:"size"`
	Way     string `json:"way"`
	Later   bool   `json:"later"`
	Phase   string `json:"phase"`
	Fail    string `json:"fail"`
	Got     int64  `json:"got"`
	Total   int64  `json:"total"`
	Updated string `json:"updated"`
	From    string `json:"from"`
	OldApps bool   `json:"old_apps"`
}

func (s *Shell) updateCall(ctx context.Context, method string, params any) (any, *Error) {
	var v updateView
	if e := s.callJSON(ctx, method, params, &v); e != nil {
		return nil, e
	}
	if v.Updated != "" {
		v.OldApps = oldMCPRunning(s.Bin)
	}
	return v, nil
}

func (s *Shell) opUpdate(ctx context.Context, _ json.RawMessage) (any, *Error) {
	return s.updateCall(ctx, updateGet, nil)
}

func (s *Shell) opUpdateCheck(ctx context.Context, _ json.RawMessage) (any, *Error) {
	return s.updateCall(ctx, updateCheck, nil)
}

// opUpdateSet switches the daily check on or off. It needs no confirmation:
// it changes only whether Halyard asks GitHub, nothing the AI may do.
func (s *Shell) opUpdateSet(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var in struct {
		On *bool `json:"on"`
	}
	if e := decode(raw, &in); e != nil || in.On == nil {
		return nil, fail(codeInvalid, "")
	}
	return s.updateCall(ctx, updateSet, map[string]bool{"on": *in.On})
}

func (s *Shell) opUpdateLater(ctx context.Context, _ json.RawMessage) (any, *Error) {
	return s.updateCall(ctx, updateLater, nil)
}

// opUpdateInstall is the press on Update: the daemon downloads, checks and
// starts the setup; the page follows with "update".
func (s *Shell) opUpdateInstall(ctx context.Context, _ json.RawMessage) (any, *Error) {
	return s.updateCall(ctx, updateInstall, nil)
}

func (s *Shell) opUpdateSeen(ctx context.Context, _ json.RawMessage) (any, *Error) {
	return s.updateCall(ctx, updateSeen, nil)
}

// oldMCPRunning reports whether an AI app still runs the halyard-mcp that
// an update replaced: the setup renames a running halyard-mcp.exe to
// halyard-mcp.exe.old-<n> (it cannot be overwritten while it runs, as
// install.ps1 does it), and such a copy that cannot be opened for writing
// is still running.
func oldMCPRunning(bin string) bool {
	if bin == "" || runtime.GOOS != "windows" {
		return false
	}
	old, _ := filepath.Glob(filepath.Join(bin, "halyard-mcp.exe.old-*"))
	for _, p := range old {
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if err != nil {
			return true
		}
		f.Close()
	}
	return false
}
