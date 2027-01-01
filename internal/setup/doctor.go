package setup

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"halyard/internal/config"
	"halyard/internal/paths"
	"halyard/internal/tools"
)

// Level is how a doctor check came out.
type Level string

const (
	LevelOK      Level = "ok"
	LevelWarn    Level = "warn"    // works, but something should be done
	LevelFail    Level = "fail"    // Halyard cannot work until this is fixed
	LevelUnknown Level = "unknown" // could not be checked here
)

// Check is one doctor finding. Summary and Advice are plain words for a
// person; ID, Level, Data and Fix are for a program (an AI running setup).
type Check struct {
	ID      string `json:"id"`
	Level   Level  `json:"level"`
	Summary string `json:"summary"`
	Advice  string `json:"advice,omitempty"`
	// Fix names the step that solves it, e.g. "register_client" or
	// "install_autostart". Steps that need the person (scan, choose chats)
	// say so in Advice and have no Fix.
	Fix  string `json:"fix,omitempty"`
	Data any    `json:"data,omitempty"`
}

// Report is the doctor's whole answer.
type Report struct {
	Schema int     `json:"schema"` // bumped when fields change meaning
	OS     string  `json:"os"`
	OK     bool    `json:"ok"` // no check failed
	Checks []Check `json:"checks"`
}

// Probes are the checks that touch the system. Each may be nil, which
// makes that check "unknown". Tests pass fakes; DefaultProbes gives the
// real ones for the running system.
type Probes struct {
	Keychain            func() error                       // write, read and delete a throwaway item
	Webview             func() (version string, err error) // "" when missing
	Daemon              func() (running bool, err error)
	AutostartRegistered func() (bool, error) // whether the OS has the task/job/unit active
	FreeBytes           func(path string) (uint64, error)
}

// Disk space thresholds for the data folder.
const (
	DiskFailBelow = 500 << 20
	DiskWarnBelow = 2 << 30
)

// DoctorInput is what the doctor looks at.
type DoctorInput struct {
	Env    Env
	Paths  paths.Paths
	Server Server   // the MCP entry clients should have
	Daemon string   // absolute path of halyard-daemon
	Args   []string // daemon arguments for autostart
}

// Doctor runs every check. It changes nothing.
func Doctor(in DoctorInput, pr Probes) Report {
	r := Report{Schema: 1, OS: in.Env.OS}
	r.Checks = []Check{
		checkKeychain(pr),
		checkWebview(in.Env, pr),
		checkDaemon(pr),
		checkConfig(in),
		checkAutostart(in, pr),
		checkClients(in),
		checkDisk(in, pr),
		checkLegacy(in),
	}
	r.OK = true
	for _, c := range r.Checks {
		if c.Level == LevelFail {
			r.OK = false
		}
	}
	return r
}

func checkKeychain(pr Probes) Check {
	c := Check{ID: "keychain"}
	if pr.Keychain == nil {
		return c.unknown()
	}
	if err := pr.Keychain(); err != nil {
		c.Level, c.Summary, c.Advice = LevelFail, T(DocKeychainFail), T(DocKeychainFailAdvice)
		return c
	}
	c.Level, c.Summary = LevelOK, T(DocKeychainOK)
	return c
}

func (c Check) unknown() Check {
	c.Level, c.Summary = LevelUnknown, T(DocUnknown)
	return c
}

func checkWebview(e Env, pr Probes) Check {
	c := Check{ID: "webview"}
	if pr.Webview == nil {
		return c.unknown()
	}
	v, err := pr.Webview()
	switch {
	case err != nil:
		return c.unknown()
	case v == "":
		c.Level, c.Summary = LevelFail, T(DocWebviewMissing)
		c.Advice = T(DocWebviewAdviceLinux)
		if e.OS == "windows" {
			c.Advice = T(DocWebviewAdviceWindows)
		}
		c.Fix = "install_webview"
	default:
		c.Level, c.Summary, c.Data = LevelOK, T(DocWebviewOK), map[string]string{"version": v}
	}
	return c
}

func checkDaemon(pr Probes) Check {
	c := Check{ID: "daemon"}
	if pr.Daemon == nil {
		return c.unknown()
	}
	up, err := pr.Daemon()
	switch {
	case err != nil:
		return c.unknown()
	case up:
		c.Level, c.Summary = LevelOK, T(DocDaemonUp)
	default:
		c.Level, c.Summary, c.Advice, c.Fix = LevelFail, T(DocDaemonDown), T(DocDaemonDownAdvice), "start_daemon"
	}
	return c
}

func checkAutostart(in DoctorInput, pr Probes) Check {
	c := Check{ID: "autostart"}
	a, err := AutostartFor(in.Env, in.Daemon, in.Args)
	if err != nil {
		c.Level, c.Summary = LevelUnknown, message(err)
		return c
	}
	st, err := CheckAutostart(a)
	if err != nil {
		c.Level, c.Summary = LevelUnknown, message(err)
		return c
	}
	c.Data = map[string]string{"file": a.Path, "file_state": string(st)}
	switch st {
	case AutostartAbsent:
		c.Level, c.Summary, c.Advice, c.Fix = LevelWarn, T(DocAutostartAbsent), T(DocAutostartAdvice), "install_autostart"
		return c
	case AutostartDiffers:
		c.Level, c.Summary, c.Advice, c.Fix = LevelWarn, T(DocAutostartDiffers), T(DocAutostartAdvice), "install_autostart"
		return c
	}
	if pr.AutostartRegistered == nil {
		c.Level, c.Summary = LevelUnknown, T(DocAutostartFileOnly)
		return c
	}
	on, err := pr.AutostartRegistered()
	switch {
	case err != nil:
		c.Level, c.Summary = LevelUnknown, T(DocAutostartFileOnly)
	case on:
		c.Level, c.Summary = LevelOK, T(DocAutostartOK)
	default:
		c.Level, c.Summary, c.Advice, c.Fix = LevelWarn, T(DocAutostartNotActive), T(DocAutostartAdvice), "install_autostart"
	}
	return c
}

func checkClients(in DoctorInput) Check {
	c := Check{ID: "clients"}
	list := Scan(in.Env, in.Server)
	c.Data = list
	registered, outdated, broken, foreign, detected := 0, 0, 0, 0, 0
	for _, s := range list {
		if s.Detected {
			detected++
		}
		switch s.State {
		case StateRegistered:
			registered++
		case StateOutdated:
			outdated++
		case StateForeign:
			foreign++
		case StateBroken:
			if s.Detected {
				broken++
			}
		}
	}
	switch {
	case outdated > 0:
		c.Level, c.Summary, c.Advice, c.Fix = LevelWarn, T(DocClientsOutdated, outdated), T(DocClientsRegisterAdvice), "register_client"
	case foreign > 0:
		c.Level, c.Summary, c.Advice = LevelWarn, T(DocClientsForeign, foreign), T(DocClientsForeignAdvice)
	case registered > 0 && broken == 0:
		c.Level, c.Summary = LevelOK, T(DocClientsOK, registered)
	case registered > 0:
		c.Level, c.Summary, c.Advice = LevelWarn, T(DocClientsOK, registered), T(DocClientsBrokenAdvice)
	case broken > 0:
		c.Level, c.Summary, c.Advice = LevelWarn, T(DocClientsNone), T(DocClientsBrokenAdvice)
	case detected > 0:
		c.Level, c.Summary, c.Advice, c.Fix = LevelWarn, T(DocClientsNone), T(DocClientsRegisterAdvice), "register_client"
	default:
		c.Level, c.Summary, c.Advice = LevelWarn, T(DocClientsNoneFound), T(DocClientsSnippetAdvice)
	}
	return c
}

// existingDir walks up from p to the nearest folder that exists, so free
// space can be measured before the data folder is created.
func existingDir(p string) string {
	for {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p
		}
		parent := filepath.Dir(p)
		if parent == p {
			return p
		}
		p = parent
	}
}

func checkDisk(in DoctorInput, pr Probes) Check {
	c := Check{ID: "disk"}
	if pr.FreeBytes == nil || in.Paths.Data == "" {
		return c.unknown()
	}
	free, err := pr.FreeBytes(existingDir(in.Paths.Data))
	if err != nil {
		return c.unknown()
	}
	gb := float64(free) / (1 << 30)
	c.Data = map[string]uint64{"free_bytes": free}
	switch {
	case free < DiskFailBelow:
		c.Level, c.Summary, c.Advice = LevelFail, T(DocDiskLow, gb), T(DocDiskAdvice)
	case free < DiskWarnBelow:
		c.Level, c.Summary, c.Advice = LevelWarn, T(DocDiskLow, gb), T(DocDiskAdvice)
	default:
		c.Level, c.Summary = LevelOK, T(DocDiskOK, gb)
	}
	return c
}

// checkConfig reads config.json as the daemon would (config.Check), without
// creating it. A mistake there blocks all reading, and before this check only
// the AI was told: the doctor names the file, the line, the
// column and the mistake. The person fixes it; there is no Fix step.
func checkConfig(in DoctorInput) Check {
	c := Check{ID: "config"}
	if in.Paths.Config == "" {
		return c.unknown()
	}
	st := config.Check(in.Paths.Config)
	switch st.State {
	case tools.ConfigOK:
		c.Level, c.Summary = LevelOK, T(DocConfigOK)
	case tools.ConfigMissing:
		c.Level, c.Summary = LevelOK, T(DocConfigMissing)
	default:
		c.Level, c.Summary = LevelFail, T(DocConfigBrokenNoPlace, st.Error)
		if st.Line > 0 {
			c.Summary = T(DocConfigBroken, st.Line, st.Column, st.Error)
		}
		c.Advice = T(DocConfigAdvice, st.Path)
		c.Data = map[string]any{"path": st.Path, "line": st.Line, "column": st.Column, "error": st.Error}
	}
	return c
}

func checkLegacy(in DoctorInput) Check {
	c := Check{ID: "plain_archive"}
	if in.Paths.LegacyArchive == "" {
		return c.unknown()
	}
	_, err := os.Lstat(in.Paths.LegacyArchive)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		c.Level, c.Summary = LevelOK, T(DocLegacyNone)
	case err != nil:
		return c.unknown()
	default:
		c.Level, c.Summary, c.Advice = LevelFail, T(DocLegacyFound, in.Paths.LegacyArchive), T(DocLegacyAdvice)
		c.Fix = "migrate_archive"
	}
	return c
}

// JSON is the machine-readable report.
func (r Report) JSON() ([]byte, error) {
	return json.MarshalIndent(r, "", "  ")
}

// Text is the report for a person: one line per check, advice under it.
func (r Report) Text() string {
	var b strings.Builder
	marks := map[Level]Text{LevelOK: DocMarkOK, LevelWarn: DocMarkWarn, LevelFail: DocMarkFail, LevelUnknown: DocMarkUnknown}
	for _, c := range r.Checks {
		b.WriteString(T(marks[c.Level]) + " " + T(Text("check."+c.ID)) + ": " + c.Summary + "\n")
		if c.Advice != "" {
			b.WriteString("    " + c.Advice + "\n")
		}
	}
	if r.OK {
		b.WriteString(T(DocAllGood) + "\n")
	} else {
		b.WriteString(T(DocSomeFailed) + "\n")
	}
	return b.String()
}
