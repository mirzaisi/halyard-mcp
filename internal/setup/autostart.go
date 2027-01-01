package setup

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// Per-user autostart for the daemon. This file only builds and checks the
// files; it never runs the register command. The caller shows or runs
// Register after the person agrees.

const (
	// TaskName is the Windows Task Scheduler task (in a Halyard folder).
	TaskName = `\Halyard\Daemon`
	// LaunchdLabel is the launchd job label.
	LaunchdLabel = "halyard.daemon"
	// SystemdUnit is the systemd user unit name.
	SystemdUnit = "halyard-daemon.service"
)

// Autostart is one generated autostart definition.
type Autostart struct {
	OS         string     `json:"os"`
	Path       string     `json:"path"`       // where the file goes
	Content    []byte     `json:"-"`          // exact file bytes
	Register   [][]string `json:"register"`   // commands that activate it (not run here)
	Unregister [][]string `json:"unregister"` // commands that deactivate it (not run here)
	// older are the exact files older Halyard versions wrote for the same
	// program (UpdateAutostart)
	older [][]byte
}

// AutostartFor builds the definition that starts daemon (an absolute path)
// with args when the person logs in. No administrator rights are needed
// for any of the three.
func AutostartFor(e Env, daemon string, args []string) (Autostart, error) {
	a, err := autostartFor(e, daemon, args)
	if err != nil {
		return a, err
	}
	// A system folder that is set but relative (LOCALAPPDATA, HOME or
	// XDG_CONFIG_HOME) would point into the current directory; refuse it,
	// as client paths do.
	if !filepath.IsAbs(a.Path) {
		return Autostart{}, &Error{Key: ErrUnsupported, Args: []any{e.OS}}
	}
	return a, nil
}

func autostartFor(e Env, daemon string, args []string) (Autostart, error) {
	if !isAbsFor(e.OS, daemon) || hasControl(daemon) {
		return Autostart{}, &Error{Key: ErrBadCommand}
	}
	for _, a := range args {
		if hasControl(a) {
			return Autostart{}, &Error{Key: ErrBadCommand}
		}
	}
	switch e.OS {
	case "windows":
		if e.LocalAppData == "" || e.User == "" {
			return Autostart{}, &Error{Key: ErrUnsupported, Args: []any{"Task Scheduler"}}
		}
		p := filepath.Join(e.LocalAppData, "Halyard", "autostart", "halyard-daemon-task.xml")
		return Autostart{
			OS: e.OS, Path: p, Content: taskXML(e.User, daemon, args, taskPriority, taskAgain),
			older:      [][]byte{taskXML(e.User, daemon, args, 7, "")},
			Register:   [][]string{{"schtasks", "/Create", "/TN", TaskName, "/XML", p, "/F"}},
			Unregister: [][]string{{"schtasks", "/Delete", "/TN", TaskName, "/F"}},
		}, nil
	case "darwin":
		if e.Home == "" {
			return Autostart{}, &Error{Key: ErrUnsupported, Args: []any{"launchd"}}
		}
		p := filepath.Join(e.Home, "Library", "LaunchAgents", LaunchdLabel+".plist")
		domain := fmt.Sprintf("gui/%d", e.UID)
		return Autostart{
			OS: e.OS, Path: p, Content: launchdPlist(e.Home, daemon, args),
			Register:   [][]string{{"launchctl", "bootstrap", domain, p}},
			Unregister: [][]string{{"launchctl", "bootout", domain + "/" + LaunchdLabel}},
		}, nil
	case "linux":
		if e.Home == "" {
			return Autostart{}, &Error{Key: ErrUnsupported, Args: []any{"systemd"}}
		}
		p := filepath.Join(e.xdgConfig(), "systemd", "user", SystemdUnit)
		return Autostart{
			OS: e.OS, Path: p, Content: systemdUnit(daemon, args),
			Register: [][]string{
				{"systemctl", "--user", "daemon-reload"},
				{"systemctl", "--user", "enable", "--now", SystemdUnit},
			},
			Unregister: [][]string{
				{"systemctl", "--user", "disable", "--now", SystemdUnit},
				{"systemctl", "--user", "daemon-reload"},
			},
		}, nil
	}
	return Autostart{}, &Error{Key: ErrUnsupported, Args: []any{e.OS}}
}

func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// windowsArgs joins arguments with the quoting rules of CommandLineToArgvW,
// producing the same text as golang.org/x/sys/windows.EscapeArg (that
// package only builds on Windows; this generator runs everywhere).
func windowsArgs(args []string) string {
	var out []string
	for _, a := range args {
		if a != "" && !strings.ContainsAny(a, " \t\"") {
			out = append(out, a)
			continue
		}
		wrap := a == "" || strings.ContainsAny(a, " \t")
		var b strings.Builder
		if wrap {
			b.WriteByte('"')
		}
		slashes := 0
		for _, r := range a {
			switch r {
			case '\\':
				slashes++
			case '"':
				b.WriteString(strings.Repeat(`\`, slashes*2+1))
				b.WriteRune(r)
				slashes = 0
				continue
			default:
				b.WriteString(strings.Repeat(`\`, slashes))
				slashes = 0
				b.WriteRune(r)
				continue
			}
		}
		if wrap {
			b.WriteString(strings.Repeat(`\`, slashes*2))
			b.WriteByte('"')
		} else {
			b.WriteString(strings.Repeat(`\`, slashes))
		}
		out = append(out, b.String())
	}
	return strings.Join(out, " ")
}

// taskPriority is the task's priority. Windows' default, 7, also means a
// very low disk priority: on a computer with a saturated disk the daemon
// then read 0.4 MB in 5 minutes and a message took up to 40 minutes to
// arrive; with 4 (normal) it was up in 20 seconds under the same load. Its
// CPU class is still lowered by the daemon itself (LowerCPUPriority).
const taskPriority = 4

// taskAgain is how often Task Scheduler starts the daemon again when it
// is gone. RestartOnFailure below did not bring back a daemon that was ended
// from outside (its console window closed: 0xC000013A). While the daemon runs
// this does nothing: IgnoreNew, and a second copy ends at once
// (daemon.SingleInstance).
const taskAgain = "PT5M"

// taskXML is a Task Scheduler 1.2 definition: start at this person's logon
// and again every `again` (empty: never) when it does not run, run only while they are logged on, with least privileges, restart on
// failure, no time limit, also on battery. Task Scheduler expects UTF-16.
func taskXML(user, daemon string, args []string, priority int, again string) []byte {
	var b strings.Builder
	w := func(s string) { b.WriteString(s + "\r\n") }
	w(`<?xml version="1.0" encoding="UTF-16"?>`)
	w(`<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">`)
	w(`  <RegistrationInfo>`)
	w(`    <Description>Halyard background program (receives and archives WhatsApp messages).</Description>`)
	w(`    <URI>` + xmlText(TaskName) + `</URI>`)
	w(`  </RegistrationInfo>`)
	w(`  <Triggers>`)
	w(`    <LogonTrigger>`)
	w(`      <Enabled>true</Enabled>`)
	w(`      <UserId>` + xmlText(user) + `</UserId>`)
	w(`      <Delay>PT15S</Delay>`)
	w(`    </LogonTrigger>`)
	if again != "" { // a trigger of its own: a repetition of the logon trigger would begin only at the next sign-in
		w(`    <TimeTrigger>`)
		w(`      <Repetition>`)
		w(`        <Interval>` + again + `</Interval>`)
		w(`        <StopAtDurationEnd>false</StopAtDurationEnd>`)
		w(`      </Repetition>`)
		w(`      <StartBoundary>2026-01-01T00:00:00</StartBoundary>`)
		w(`      <Enabled>true</Enabled>`)
		w(`    </TimeTrigger>`)
	}
	w(`  </Triggers>`)
	w(`  <Principals>`)
	w(`    <Principal id="Author">`)
	w(`      <UserId>` + xmlText(user) + `</UserId>`)
	w(`      <LogonType>InteractiveToken</LogonType>`)
	w(`      <RunLevel>LeastPrivilege</RunLevel>`)
	w(`    </Principal>`)
	w(`  </Principals>`)
	w(`  <Settings>`)
	w(`    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>`)
	w(`    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>`)
	w(`    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>`)
	w(`    <AllowHardTerminate>true</AllowHardTerminate>`)
	w(`    <StartWhenAvailable>true</StartWhenAvailable>`)
	w(`    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>`)
	w(`    <IdleSettings>`)
	w(`      <StopOnIdleEnd>false</StopOnIdleEnd>`)
	w(`      <RestartOnIdle>false</RestartOnIdle>`)
	w(`    </IdleSettings>`)
	w(`    <AllowStartOnDemand>true</AllowStartOnDemand>`)
	w(`    <Enabled>true</Enabled>`)
	w(`    <Hidden>false</Hidden>`)
	w(`    <RunOnlyIfIdle>false</RunOnlyIfIdle>`)
	w(`    <WakeToRun>false</WakeToRun>`)
	w(`    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>`)
	w(fmt.Sprintf(`    <Priority>%d</Priority>`, priority))
	w(`    <RestartOnFailure>`)
	w(`      <Interval>PT1M</Interval>`)
	w(`      <Count>999</Count>`)
	w(`    </RestartOnFailure>`)
	w(`  </Settings>`)
	w(`  <Actions Context="Author">`)
	w(`    <Exec>`)
	w(`      <Command>` + xmlText(windowsArgs([]string{daemon})) + `</Command>`)
	if len(args) > 0 {
		w(`      <Arguments>` + xmlText(windowsArgs(args)) + `</Arguments>`)
	}
	w(`    </Exec>`)
	w(`  </Actions>`)
	w(`</Task>`)
	u := utf16.Encode([]rune(b.String()))
	out := make([]byte, 2, 2+2*len(u))
	out[0], out[1] = 0xFF, 0xFE // UTF-16LE byte order mark
	for _, c := range u {
		out = append(out, byte(c), byte(c>>8))
	}
	return out
}

func launchdPlist(home, daemon string, args []string) []byte {
	var b strings.Builder
	w := func(s string) { b.WriteString(s + "\n") }
	w(`<?xml version="1.0" encoding="UTF-8"?>`)
	w(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">`)
	w(`<plist version="1.0">`)
	w(`<dict>`)
	w(`	<key>Label</key>`)
	w(`	<string>` + LaunchdLabel + `</string>`)
	w(`	<key>ProgramArguments</key>`)
	w(`	<array>`)
	for _, a := range append([]string{daemon}, args...) {
		w(`		<string>` + xmlText(a) + `</string>`)
	}
	w(`	</array>`)
	w(`	<key>RunAtLoad</key>`)
	w(`	<true/>`)
	w(`	<key>KeepAlive</key>`)
	w(`	<dict>`)
	w(`		<key>SuccessfulExit</key>`)
	w(`		<false/>`)
	w(`	</dict>`)
	w(`	<key>ThrottleInterval</key>`)
	w(`	<integer>30</integer>`)
	w(`	<key>ProcessType</key>`)
	w(`	<string>Background</string>`)
	w(`	<key>WorkingDirectory</key>`)
	w(`	<string>` + xmlText(home) + `</string>`)
	w(`</dict>`)
	w(`</plist>`)
	return []byte(b.String())
}

// systemdQuote quotes one word for ExecStart: double quotes, backslash
// escapes, and "%" and "$" doubled so systemd does not expand them.
func systemdQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '%':
			b.WriteString("%%")
		case '$':
			b.WriteString("$$")
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func systemdUnit(daemon string, args []string) []byte {
	words := []string{systemdQuote(daemon)}
	for _, a := range args {
		words = append(words, systemdQuote(a))
	}
	return []byte(strings.Join([]string{
		"[Unit]",
		"Description=Halyard background program (receives and archives WhatsApp messages)",
		"After=graphical-session.target",
		"",
		"[Service]",
		"Type=simple",
		"ExecStart=" + strings.Join(words, " "),
		"Restart=on-failure",
		"RestartSec=30",
		"",
		"[Install]",
		"WantedBy=default.target",
		"",
	}, "\n"))
}

// AutostartState is what is on disk compared with what AutostartFor builds.
type AutostartState string

const (
	AutostartInstalled AutostartState = "installed" // file present and identical
	AutostartDiffers   AutostartState = "differs"   // file present, other content
	AutostartAbsent    AutostartState = "absent"
)

// CheckAutostart compares the file on disk with a.
func CheckAutostart(a Autostart) (AutostartState, error) {
	cur, err := os.ReadFile(a.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return AutostartAbsent, nil
	}
	if err != nil {
		return "", err
	}
	if bytes.Equal(cur, a.Content) {
		return AutostartInstalled, nil
	}
	return AutostartDiffers, nil
}

// Outdated reports a definition on disk that an older Halyard wrote for the
// same program: start at sign-in is on, but with older settings.
func Outdated(a Autostart) bool {
	cur, err := os.ReadFile(a.Path)
	if err != nil {
		return false
	}
	for _, o := range a.older {
		if bytes.Equal(cur, o) {
			return true
		}
	}
	return false
}

// UpdateAutostart brings start at sign-in up to date when it is on with
// the definition of an older Halyard (Outdated): it writes the new one and
// registers it again (the task is replaced). It asks nobody: the person
// switched it on, and only the way it starts changes. Anything else on
// disk (no file, the current one, another program's) is left alone.
func UpdateAutostart(a Autostart, run func(argv []string) error) (bool, error) {
	if !Outdated(a) {
		return false, nil
	}
	return true, SetAutostart(a, true, run)
}

// WriteAutostart writes the file (0600, atomically). It does not register
// it: the caller runs a.Register only after the person agrees.
func WriteAutostart(a Autostart) (bool, error) {
	st, err := CheckAutostart(a)
	if err != nil {
		return false, err
	}
	if st == AutostartInstalled {
		return false, nil
	}
	old, _ := os.ReadFile(a.Path)
	if err := writeAtomic(a.Path, a.Content, 0o600, old, st == AutostartAbsent); err != nil {
		return false, err
	}
	return true, nil
}

// RemoveAutostart deletes the file if it is ours. The caller runs
// a.Unregister first.
func RemoveAutostart(a Autostart) (bool, error) {
	st, err := CheckAutostart(a)
	if err != nil || st == AutostartAbsent {
		return false, err
	}
	if err := os.Remove(a.Path); err != nil {
		return false, err
	}
	return true, nil
}

// SetAutostart switches start at login on or off, for `halyard setup
// --autostart` and the window alike. On writes the file and runs
// a.Register; a failing command is an error. Off runs a.Unregister (a task
// that is not there is no error) and removes the file. run runs one
// command; tests pass a stand-in so no real task is ever registered.
//
// When registering fails, the file that was there before is put back (or
// the new one removed), so the state on disk says what is registered and
// the next start tries the update again (UpdateAutostart, Outdated).
func SetAutostart(a Autostart, on bool, run func(argv []string) error) error {
	cmds := a.Unregister
	var old []byte
	var hadOld, wrote bool
	if on {
		b, err := os.ReadFile(a.Path)
		old, hadOld = b, err == nil
		if wrote, err = WriteAutostart(a); err != nil {
			return err
		}
		cmds = a.Register
	}
	for _, c := range cmds {
		if err := run(c); err != nil && on {
			if wrote {
				if hadOld {
					_ = writeAtomic(a.Path, old, 0o600, a.Content, false)
				} else {
					_ = os.Remove(a.Path)
				}
			}
			return err
		}
	}
	if !on {
		if _, err := RemoveAutostart(a); err != nil {
			return err
		}
	}
	return nil
}
