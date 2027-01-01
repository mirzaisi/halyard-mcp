// Package paths resolves the install layout:
//
//	<home>/bin/halyard-daemon(.exe), <home>/bin/halyard-mcp(.exe), <home>/bin/transcribe.py
//	<home>/config.json
//	<home>/data/store.db (encrypted: archive, session, reader state)
//	<home>/data/media/, history/, backups/ (encrypted files), logs/, pair/, tmp/, open/
//
// <home> is the parent of the folder holding the executable, or HALYARD_HOME.
// The IPC endpoint is derived from the data folder, so a test install can
// never reach a real one; HALYARD_PIPE overrides it.
package paths

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// TrialEnv marks a window that cmd/halyard-trial started: made-up data in a
// temporary folder. Such a window never registers start at sign-in.
const TrialEnv = "HALYARD_TRIAL"

type Paths struct {
	Home, Bin, Config, Data string
	Store                   string // encrypted store
	LegacyArchive           string // plain archive.db of the read-only predecessor (never opened)
	Media, History, Backups string
	Logs, Pair, Tmp, Open   string
	LockFile                string
	InstanceID              string // short hash of the data folder: the lock and pipe names, and the old keychain entry name
	InstallIDFile           string // random install id that names the keychain entry (keystore.Install)
	Pipe                    string // named pipe (Windows) or unix socket path
}

// Resolve uses HALYARD_HOME, else the executable's location.
func Resolve() Paths {
	home := os.Getenv("HALYARD_HOME")
	if home == "" {
		exe, err := os.Executable()
		if err == nil {
			if r, err := filepath.EvalSymlinks(exe); err == nil {
				exe = r
			}
			home = filepath.Dir(filepath.Dir(exe))
		} else {
			home = "."
		}
	}
	return At(home, os.Getenv("HALYARD_PIPE"))
}

// At builds the layout for home. pipe overrides the IPC endpoint when set.
func At(home, pipe string) Paths {
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	data := filepath.Join(home, "data")
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(data))))
	id := hex.EncodeToString(sum[:])[:16]
	p := Paths{
		Home:          home,
		Bin:           filepath.Join(home, "bin"),
		Config:        filepath.Join(home, "config.json"),
		Data:          data,
		Store:         filepath.Join(data, "store.db"),
		LegacyArchive: filepath.Join(data, "archive.db"),
		Media:         filepath.Join(data, "media"),
		History:       filepath.Join(data, "history"),
		Backups:       filepath.Join(data, "backups"),
		Logs:          filepath.Join(data, "logs"),
		Pair:          filepath.Join(data, "pair"),
		Tmp:           filepath.Join(data, "tmp"),
		Open:          filepath.Join(data, "open"),
		LockFile:      filepath.Join(data, "daemon.lock"),
		InstanceID:    id,
		InstallIDFile: filepath.Join(data, "install-id"),
	}
	switch {
	case pipe != "":
		p.Pipe = pipe
	case runtime.GOOS == "windows":
		p.Pipe = `\\.\pipe\halyard-` + id
	default:
		p.Pipe = filepath.Join(data, "daemon.sock")
	}
	return p
}

// MkdirAll creates the data folders (0700).
func (p Paths) MkdirAll() error {
	for _, d := range []string{p.Data, p.Media, p.History, p.Backups, p.Logs, p.Pair, p.Tmp, p.Open} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}
