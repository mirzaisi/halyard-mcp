// Package cli is the window program's command line: `halyard doctor`,
// `halyard setup` and `halyard uninstall` work without the window, in plain
// words or as JSON (--json) so an AI client can run the setup steps.
//
// They only read this computer's state and change the AI clients' config
// files and start at login (internal/setup). They cannot widen what the AI
// may read, resume reading, approve or send: this package talks to the
// daemon only through the doctor's ping, and a test checks that it names no
// policy, reading, action or pairing method.
package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"halyard/internal/config"
	"halyard/internal/i18n"
	"halyard/internal/paths"
	"halyard/internal/setup"
)

// Env is what a run needs. Tests fill it with a temporary home and fakes.
type Env struct {
	Setup  setup.Env
	Paths  paths.Paths
	Probes setup.Probes
	Now    func() time.Time
	// Run runs an autostart command (schtasks, launchctl, systemctl --user).
	// Nil: os/exec.
	Run func(argv []string) error
	Out io.Writer
	Err io.Writer
	// Lang is the language of the texts. Empty: the language setting in
	// config.json (English when there is none).
	Lang string
	l    i18n.L
}

// language is the language setting in config.json, read on its own: a
// mistake elsewhere in the file must not hide the doctor's advice.
func (e Env) language() string {
	if e.Lang != "" {
		return e.Lang
	}
	return config.LanguageOf(e.Paths.Config)
}

// Commands are the names Main handles; anything else is the window.
var Commands = map[string]bool{"doctor": true, "setup": true, "uninstall": true, "help": true, "--help": true, "-h": true}

func (e Env) exe(name string) string {
	if runtime.GOOS == "windows" || e.Setup.OS == "windows" {
		name += ".exe"
	}
	return filepath.Join(e.Paths.Bin, name)
}

func (e Env) server() setup.Server {
	return setup.Server{Name: setup.DefaultServerName, Command: e.exe(setup.MCPBinary)}
}

func (e Env) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e Env) run(argv []string) error {
	if e.Run != nil {
		return e.Run(argv)
	}
	if len(argv) == 0 {
		return nil
	}
	return exec.Command(argv[0], argv[1:]...).Run()
}

const usage = `usage:
  halyard                      open the window
  halyard doctor [--json]      what works and what to do about the rest
  halyard setup [--json] [--register <client>|--register-detected] [--unregister <client>] [--autostart on|off]
                               register Halyard with AI clients, start at login, show the snippet
  halyard uninstall [--json] [--quiet] [--remove-backups]
                               remove Halyard from the AI clients and start at login; the archive stays
                               (--quiet: no output, as the uninstallers run it)
Linking the phone, choosing chats and pressing Send are done in the window by a person.`

// Main runs one command and returns the exit code: 0 done, 1 something
// failed (the report says what), 2 usage.
func Main(args []string, e Env) int {
	if len(args) == 0 {
		fmt.Fprintln(e.Err, usage)
		return 2
	}
	cmd, rest := args[0], args[1:]
	setup.UseLanguage(e.language())
	e.l = i18n.New(setup.Language())
	jsonOut := false
	var flags []string
	for _, a := range rest {
		if a == "--json" {
			jsonOut = true
			continue
		}
		flags = append(flags, a)
	}
	switch cmd {
	case "doctor":
		if len(flags) > 0 {
			fmt.Fprintln(e.Err, usage)
			return 2
		}
		return doctor(e, jsonOut)
	case "setup":
		return setupCmd(e, flags, jsonOut)
	case "uninstall":
		return uninstall(e, flags, jsonOut)
	default:
		fmt.Fprintln(e.Out, usage)
		if cmd == "help" || cmd == "--help" || cmd == "-h" {
			return 0
		}
		return 2
	}
}

func writeJSON(w io.Writer, v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Fprintln(w, string(b))
}

func doctor(e Env, jsonOut bool) int {
	r := setup.Doctor(setup.DoctorInput{Env: e.Setup, Paths: e.Paths, Server: e.server(), Daemon: e.exe("halyard-daemon")}, e.Probes)
	if jsonOut {
		writeJSON(e.Out, r)
	} else {
		for _, c := range r.Checks {
			fmt.Fprintf(e.Out, "[%s] %s\n", c.Level, c.Summary)
			if c.Advice != "" {
				fmt.Fprintf(e.Out, "      %s\n", c.Advice)
			}
		}
	}
	if !r.OK {
		return 1
	}
	return 0
}

// SetupReport is what `halyard setup` did and what is there now.
type SetupReport struct {
	Changes   []setup.Result `json:"changes"`
	Problems  []Problem      `json:"problems,omitempty"`
	Clients   []setup.Status `json:"clients"`
	Autostart string         `json:"autostart"`
	Snippet   string         `json:"snippet"`
	Next      string         `json:"next"`
}

// Problem is one step that did not work, in plain words.
type Problem struct {
	Step   string `json:"step"`
	Reason string `json:"reason"`
}

func (e Env) plain(err error) string {
	if se, ok := err.(*setup.Error); ok {
		return se.Error()
	}
	return e.l.T("cli.not_work")
}

func setupCmd(e Env, flags []string, jsonOut bool) int {
	s := e.server()
	rep := SetupReport{Changes: []setup.Result{}}
	fail := func(step string, err error) {
		rep.Problems = append(rep.Problems, Problem{Step: step, Reason: e.plain(err)})
	}
	for i := 0; i < len(flags); i++ {
		f := flags[i]
		val := func() (string, bool) {
			if i+1 >= len(flags) {
				return "", false
			}
			i++
			return flags[i], true
		}
		switch f {
		case "--register", "--unregister":
			id, ok := val()
			c, known := setup.ClientByID(id)
			if !ok || !known {
				fmt.Fprintln(e.Err, e.l.T("cli.unknown_client", id, strings.Join(clientIDs(), ", ")))
				return 2
			}
			var res setup.Result
			var err error
			if f == "--register" {
				res, err = setup.Register(e.Setup, c, s, e.now())
			} else {
				res, err = setup.Unregister(e.Setup, c, s, e.now())
			}
			if err != nil {
				fail(f+" "+id, err)
			} else if res.Changed {
				rep.Changes = append(rep.Changes, res)
			}
		case "--register-detected":
			for _, st := range setup.Scan(e.Setup, s) {
				if !st.Detected || st.State == setup.StateRegistered || st.State == setup.StateUnsupported || st.State == setup.StateForeign {
					continue
				}
				c, _ := setup.ClientByID(st.ID)
				res, err := setup.Register(e.Setup, c, s, e.now())
				if err != nil {
					fail("--register "+st.ID, err)
				} else if res.Changed {
					rep.Changes = append(rep.Changes, res)
				}
			}
		case "--autostart":
			v, ok := val()
			if !ok || (v != "on" && v != "off") {
				fmt.Fprintln(e.Err, usage)
				return 2
			}
			if err := autostart(e, v == "on"); err != nil {
				fail("--autostart "+v, err)
			}
		default:
			fmt.Fprintln(e.Err, usage)
			return 2
		}
	}
	// an older Halyard's entry under an old name (Claude Code: "halyard",
	// which the Claude app's own copy hides) becomes the current one; a
	// client without one gets nothing (also the update's hidden run)
	moved, errs := setup.MoveOldEntries(e.Setup, s, e.now())
	rep.Changes = append(rep.Changes, moved...)
	for _, id := range clientIDs() {
		if err := errs[id]; err != nil {
			fail("--register "+id, err)
		}
	}
	rep.Clients = setup.Scan(e.Setup, s)
	rep.Autostart = "unknown"
	if a, err := setup.AutostartFor(e.Setup, e.exe("halyard-daemon"), nil); err == nil {
		// on with an older Halyard's definition: brought up to date
		if _, err := setup.UpdateAutostart(a, e.run); err != nil {
			fail("--autostart on", err)
		}
		if st, err := setup.CheckAutostart(a); err == nil {
			rep.Autostart = string(st)
		}
	}
	rep.Snippet, _ = setup.GenericSnippet(s)
	rep.Next = e.l.T("cli.next")
	if jsonOut {
		writeJSON(e.Out, rep)
	} else {
		for _, c := range rep.Changes {
			fmt.Fprint(e.Out, e.l.T("cli.changed", c.Client, c.Path))
			if c.Backup != "" {
				fmt.Fprint(e.Out, e.l.T("cli.backup", c.Backup))
			}
			fmt.Fprintln(e.Out)
		}
		for _, p := range rep.Problems {
			fmt.Fprintln(e.Out, e.l.T("cli.not_done", p.Step, p.Reason))
		}
		for _, c := range rep.Clients {
			fmt.Fprintf(e.Out, "%-16s %-15s %s\n", c.ID, c.State, c.Path)
		}
		fmt.Fprintf(e.Out, "%s\n%s\n%s\n%s\n", e.l.T("cli.start_at_login", rep.Autostart), e.l.T("cli.snippet_head"), rep.Snippet, rep.Next)
	}
	if len(rep.Problems) > 0 {
		return 1
	}
	return 0
}

func clientIDs() []string {
	var ids []string
	for _, c := range setup.Clients() {
		ids = append(ids, c.ID)
	}
	return ids
}

func autostart(e Env, on bool) error {
	a, err := setup.AutostartFor(e.Setup, e.exe("halyard-daemon"), nil)
	if err != nil {
		return err
	}
	return setup.SetAutostart(a, on, e.run)
}

// uninstall removes Halyard from the AI clients and start at login. With
// --quiet (the MSI and the uninstall scripts) it prints nothing
// and exits 0 also when a part failed: an uninstaller cannot ask anyone.
func uninstall(e Env, flags []string, jsonOut bool) int {
	remove, quiet := false, false
	for _, f := range flags {
		switch f {
		case "--remove-backups":
			remove = true
		case "--quiet":
			quiet = true
		default:
			fmt.Fprintln(e.Err, usage)
			return 2
		}
	}
	r := setup.UninstallClients(e.Setup, e.server(), e.Paths, e.now())
	out := struct {
		setup.UninstallReport
		Autostart      string   `json:"autostart"`
		BackupsRemoved []string `json:"backups_removed,omitempty"`
	}{UninstallReport: r, Autostart: "removed"}
	if err := autostart(e, false); err != nil {
		out.Autostart = e.plain(err)
	}
	if remove && len(r.Backups) > 0 {
		out.BackupsRemoved, _ = setup.RemoveBackups(setup.ConfigPaths(e.Setup), r.Backups)
	}
	if quiet {
		return 0
	}
	if jsonOut {
		writeJSON(e.Out, out)
	} else {
		for _, x := range r.Removed {
			fmt.Fprintln(e.Out, e.l.T("cli.removed_from", x.Client, x.Path))
		}
		for _, x := range r.Skipped {
			fmt.Fprintln(e.Out, e.l.T("cli.left", x.Client, x.Reason))
		}
		fmt.Fprintf(e.Out, "%s\n%s\n", e.l.T("cli.start_at_login", out.Autostart), r.Note)
		if r.BackupNote != "" && !remove {
			fmt.Fprintln(e.Out, r.BackupNote)
			for _, b := range r.Backups {
				fmt.Fprintln(e.Out, "  "+b)
			}
			fmt.Fprintln(e.Out, e.l.T("cli.delete_backups"))
		}
		for _, b := range out.BackupsRemoved {
			fmt.Fprintln(e.Out, e.l.T("cli.deleted_backup", b))
		}
	}
	return 0
}
