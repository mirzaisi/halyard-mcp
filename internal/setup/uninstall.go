package setup

import (
	"errors"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"halyard/internal/paths"
)

// FromOS fills an Env for the running system and person. Only the
// programs call it; tests build an Env under a temporary folder instead.
func FromOS() (Env, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Env{}, err
	}
	e := Env{
		OS:            runtime.GOOS,
		Home:          home,
		AppData:       os.Getenv("APPDATA"),
		LocalAppData:  os.Getenv("LOCALAPPDATA"),
		XDGConfigHome: os.Getenv("XDG_CONFIG_HOME"),
		CodexHome:     os.Getenv("CODEX_HOME"),
		CopilotHome:   os.Getenv("COPILOT_HOME"),
		UID:           os.Getuid(),
	}
	if u, err := user.Current(); err == nil {
		e.User = u.Username
	}
	return e, nil
}

// Skipped is a client the uninstall left alone, with the reason in plain
// words.
type Skipped struct {
	Client string `json:"client"`
	Reason string `json:"reason"`
}

// UninstallReport says what the uninstall changed and what it kept.
type UninstallReport struct {
	Removed     []Result  `json:"removed"`
	Skipped     []Skipped `json:"skipped,omitempty"`
	ArchiveKept string    `json:"archive_kept"`
	Note        string    `json:"note"`
	// Backups are Halyard's copies of the clients' config files, which may
	// hold those clients' own tokens. They are listed, not
	// deleted: RemoveBackups deletes them when the person chooses to.
	Backups    []string `json:"backups,omitempty"`
	BackupNote string   `json:"backup_note,omitempty"`
}

// UninstallClients removes Halyard's entry from every client that has it
// and leaves the archive alone. Autostart is removed by the caller with
// a.Unregister and RemoveAutostart, and program files by the installer.
func UninstallClients(e Env, s Server, p paths.Paths, now time.Time) UninstallReport {
	r := UninstallReport{ArchiveKept: p.Data, Note: T(UninstallKeptArchive, p.Data)}
	for _, c := range Clients() {
		if c.Path(e) == "" {
			continue
		}
		res, err := Unregister(e, c, s, now)
		switch {
		case err != nil:
			r.Skipped = append(r.Skipped, Skipped{Client: c.ID, Reason: message(err)})
		case res.Changed:
			r.Removed = append(r.Removed, res)
		}
	}
	r.Backups = AllBackups(e)
	if len(r.Backups) > 0 {
		r.BackupNote = T(UninstallBackups, len(r.Backups))
	}
	return r
}

// ConfigPaths are the config files of every client Halyard knows here (the
// files symbolic links point at, where they resolve).
func ConfigPaths(e Env) []string {
	var out []string
	for _, c := range Clients() {
		p := c.Path(e)
		if p == "" {
			continue
		}
		if real, err := resolveTarget(p); err == nil {
			p = real
		}
		out = append(out, p)
	}
	return out
}

// AllBackups lists Halyard's backups of every known client config.
func AllBackups(e Env) []string {
	var out []string
	for _, p := range ConfigPaths(e) {
		out = append(out, Backups(p)...)
	}
	return out
}

// DeleteArchivePhrase must be typed by the person to delete the archive.
// It is a separate step from uninstalling and is never implied by it.
const DeleteArchivePhrase = "delete my archive"

// DeleteArchive removes the data folder (encrypted archive, session,
// media, backups). It refuses unless confirm is exactly the phrase, the
// daemon is known to be stopped, and the folder is the "data" folder of
// this install and not a link.
func DeleteArchive(p paths.Paths, confirm string, daemonRunning func() (bool, error)) error {
	if strings.TrimSpace(confirm) != DeleteArchivePhrase {
		return &Error{Key: ErrConfirmPhrase, Args: []any{DeleteArchivePhrase}}
	}
	if daemonRunning == nil {
		return &Error{Key: ErrDaemonRunning}
	}
	if up, err := daemonRunning(); err != nil || up {
		return &Error{Key: ErrDaemonRunning}
	}
	if filepath.Base(p.Data) != "data" || filepath.Dir(p.Data) != filepath.Clean(p.Home) {
		return &Error{Key: ErrNotArchive, Args: []any{p.Data}}
	}
	st, err := os.Lstat(p.Data)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode()&fs.ModeSymlink != 0 || !st.IsDir() {
		return &Error{Key: ErrNotArchive, Args: []any{p.Data}}
	}
	return os.RemoveAll(p.Data)
}
