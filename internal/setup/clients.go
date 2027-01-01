// Package setup holds the parts that make Halyard easy to install and
// connect: MCP client registration, per-user autostart files, the doctor
// checks and the uninstall steps. It runs nothing by itself: the halyard
// command line (internal/cli) and the window call it.
//
// Every path comes from an Env, so tests point it at a temporary folder and
// nothing here ever reads or writes a real client config on the build PC.
// Every visible text lives in text.go under a stable key.
package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Env is where a person's folders are. FromOS fills it for the running
// system; tests build one under a temporary folder.
type Env struct {
	OS            string // "windows", "darwin" or "linux"
	Home          string
	AppData       string // Windows %APPDATA% (Roaming)
	LocalAppData  string // Windows %LOCALAPPDATA%
	XDGConfigHome string // empty means Home/.config
	CodexHome     string // $CODEX_HOME, empty means Home/.codex
	CopilotHome   string // $COPILOT_HOME, empty means Home/.copilot
	User          string // account name for the Windows task (DOMAIN\name)
	UID           int    // numeric user id for launchctl
}

func (e Env) xdgConfig() string {
	if e.XDGConfigHome != "" {
		return e.XDGConfigHome
	}
	return filepath.Join(e.Home, ".config")
}

// Server is the MCP server entry Halyard registers.
type Server struct {
	Name    string            // entry name in the client, normally "halyard"
	Command string            // absolute path of halyard-mcp
	Args    []string          // usually none
	Env     map[string]string // usually none
}

// DefaultServerName is the entry name used in client configs.
const DefaultServerName = "halyard"

// ClaudeCodeServerName is Halyard's entry name in Claude Code's own file
// (~/.claude.json). The Claude desktop app gives its own copy of the "halyard"
// entry of claude_desktop_config.json to every Claude Code session and
// project thread it opens, and that copy wins over an entry of the same name
// in ~/.claude.json (seen 28 Dec 2026): with one name, Claude Code's own
// entry, the only one that offers approval in the chat, never ran there.
const ClaudeCodeServerName = "halyard-code"

// MCPBinary is the base name of the MCP process executable.
const MCPBinary = "halyard-mcp"

var nameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func isAbsFor(goos, p string) bool {
	if goos == "windows" {
		return len(p) >= 3 && (p[1] == ':' && (p[2] == '\\' || p[2] == '/')) || strings.HasPrefix(p, `\\`)
	}
	return strings.HasPrefix(p, "/")
}

// Validate refuses entries that could not be written safely.
func (s Server) Validate(goos string) error {
	if !nameRE.MatchString(s.Name) {
		return &Error{Key: ErrBadServerName}
	}
	if !isAbsFor(goos, s.Command) || hasControl(s.Command) {
		return &Error{Key: ErrBadCommand}
	}
	for _, a := range s.Args {
		if hasControl(a) {
			return &Error{Key: ErrBadCommand}
		}
	}
	for k, v := range s.Env {
		if k == "" || hasControl(k) || hasControl(v) || strings.ContainsAny(k, "=") {
			return &Error{Key: ErrBadCommand}
		}
	}
	return nil
}

// ownedBy reports whether an existing entry's command is ours: the same
// path, or an executable called halyard-mcp anywhere.
func (s Server) ownedBy(cmd string) bool {
	if cmd == "" {
		return false
	}
	if strings.EqualFold(cmd, s.Command) {
		return true
	}
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(cmd, `\`, "/")))
	return base == MCPBinary || base == MCPBinary+".exe"
}

// Format is a config file format.
type Format int

const (
	FormatJSON  Format = iota + 1 // strict JSON: comments make the file broken
	FormatJSONC                   // JSON with comments and trailing commas
	FormatTOML
)

// Client describes one MCP client and how its user-level config holds
// stdio servers. Source links to the vendor document the format was taken
// from (checked 25 Dec 2026).
type Client struct {
	ID, Name  string
	Format    Format
	Container []string // path to the servers table, e.g. ["mcpServers"]
	Source    string
	NoteKey   Text // extra advice shown with this client, or ""

	path    func(Env) string // "" when the client has no config on that OS
	detect  func(Env) bool
	entry   func(Server) ordered
	managed []string // fields Halyard owns inside its entry
	// own is Halyard's entry name in this client instead of
	// DefaultServerName ("" for the same); an entry of ours under
	// DefaultServerName there is an older Halyard's, which Register replaces
	// and Unregister takes out too
	own string
}

// named is s under this client's own entry name.
func (c Client) named(s Server) Server {
	if c.own != "" && s.Name == DefaultServerName {
		s.Name = c.own
	}
	return s
}

// EntryName is the name of Halyard's entry in this client.
func (c Client) EntryName(s Server) string { return c.named(s).Name }

// oldNames are the names an older Halyard used for its entry in this client.
func (c Client) oldNames(s Server) []string {
	if c.own != "" && s.Name == c.own {
		return []string{DefaultServerName}
	}
	return nil
}

// Path returns the config file for e, or "" when unsupported there.
func (c Client) Path(e Env) string { return c.path(e) }

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func stdioEntry(withType bool, extra ...field) func(Server) ordered {
	return func(s Server) ordered {
		var o ordered
		if withType {
			o = append(o, field{"type", "stdio"})
		}
		o = append(o, field{"command", s.Command})
		if len(s.Args) > 0 {
			o = append(o, field{"args", s.Args})
		}
		if len(s.Env) > 0 {
			env := ordered{}
			for _, k := range sortedKeys(s.Env) {
				env = append(env, field{k, s.Env[k]})
			}
			o = append(o, field{"env", env})
		}
		return append(o, extra...)
	}
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func byOS(win, mac, linux func(Env) string) func(Env) string {
	return func(e Env) string {
		var f func(Env) string
		switch e.OS {
		case "windows":
			f = win
		case "darwin":
			f = mac
		case "linux":
			f = linux
		}
		if f == nil || e.Home == "" {
			return ""
		}
		// A folder the system did not give (an empty APPDATA, say) would
		// leave a relative path that points into the current directory.
		if p := f(e); filepath.IsAbs(p) {
			return p
		}
		return ""
	}
}

func dirOf(path func(Env) string) func(Env) bool {
	return func(e Env) bool {
		p := path(e)
		return p != "" && exists(filepath.Dir(p))
	}
}

// Clients lists the clients Halyard can register with automatically.
// Others (Windsurf, LM Studio, Cline, Continue, ...) get a snippet: their
// current documents did not give a user-level path and format that could
// be verified.
func Clients() []Client {
	claudeDesktop := byOS(
		claudeDesktopWindows,
		func(e Env) string {
			return filepath.Join(e.Home, "Library", "Application Support", "Claude", "claude_desktop_config.json")
		},
		nil)
	claudeCode := byOS(
		func(e Env) string { return filepath.Join(e.Home, ".claude.json") },
		func(e Env) string { return filepath.Join(e.Home, ".claude.json") },
		func(e Env) string { return filepath.Join(e.Home, ".claude.json") })
	home := func(parts ...string) func(Env) string {
		return func(e Env) string { return filepath.Join(append([]string{e.Home}, parts...)...) }
	}
	cursor := byOS(home(".cursor", "mcp.json"), home(".cursor", "mcp.json"), home(".cursor", "mcp.json"))
	codexPath := func(e Env) string {
		if e.CodexHome != "" {
			return filepath.Join(e.CodexHome, "config.toml")
		}
		return filepath.Join(e.Home, ".codex", "config.toml")
	}
	codex := byOS(codexPath, codexPath, codexPath)
	copilotPath := func(e Env) string {
		if e.CopilotHome != "" {
			return filepath.Join(e.CopilotHome, "mcp-config.json")
		}
		return filepath.Join(e.Home, ".copilot", "mcp-config.json")
	}
	copilot := byOS(copilotPath, copilotPath, copilotPath)
	vscodeUser := byOS(
		func(e Env) string { return filepath.Join(e.AppData, "Code", "User") },
		func(e Env) string { return filepath.Join(e.Home, "Library", "Application Support", "Code", "User") },
		func(e Env) string { return filepath.Join(e.xdgConfig(), "Code", "User") })
	gemini := byOS(home(".gemini", "settings.json"), home(".gemini", "settings.json"), home(".gemini", "settings.json"))
	// Antigravity (App, IDE and CLI) share one user file next to Gemini CLI's.
	antigravity := byOS(home(".gemini", "config", "mcp_config.json"), home(".gemini", "config", "mcp_config.json"), home(".gemini", "config", "mcp_config.json"))
	zedPath := func(e Env) string { return filepath.Join(e.xdgConfig(), "zed", "settings.json") }
	zed := byOS(func(e Env) string { return filepath.Join(e.AppData, "Zed", "settings.json") }, zedPath, zedPath)

	plain := []string{"command", "args", "env"}
	typed := []string{"type", "command", "args", "env"}
	return []Client{
		{ID: "claude-desktop", Name: "Claude Desktop", Format: FormatJSON, Container: []string{"mcpServers"},
			Source:  "https://modelcontextprotocol.io/docs/develop/connect-local-servers",
			NoteKey: NoteClaudeDesktop,
			path:    claudeDesktop, detect: dirOf(claudeDesktop), entry: stdioEntry(false), managed: plain},
		{ID: "claude-code", Name: "Claude Code", Format: FormatJSON, Container: []string{"mcpServers"},
			Source:  "https://code.claude.com/docs/en/mcp",
			NoteKey: NoteClaudeCode,
			path:    claudeCode,
			detect: func(e Env) bool {
				p := claudeCode(e)
				return p != "" && (exists(p) || exists(filepath.Join(e.Home, ".claude")))
			},
			entry: stdioEntry(true), managed: typed, own: ClaudeCodeServerName},
		{ID: "cursor", Name: "Cursor", Format: FormatJSON, Container: []string{"mcpServers"},
			// The field table marks type "stdio" as required (its examples leave
			// it out); writing it is accepted either way.
			Source: "https://cursor.com/docs/mcp",
			path:   cursor, detect: dirOf(cursor), entry: stdioEntry(true), managed: typed},
		{ID: "copilot", Name: "GitHub Copilot (VS Code and Copilot CLI)", Format: FormatJSON, Container: []string{"mcpServers"},
			Source:  "https://code.visualstudio.com/docs/agents/reference/mcp-configuration",
			NoteKey: NoteCopilot,
			path:    copilot,
			detect: func(e Env) bool {
				p := copilot(e)
				return p != "" && (exists(filepath.Dir(p)) || exists(vscodeUser(e)))
			},
			entry: stdioEntry(true, field{"tools", []string{"*"}}), managed: typed},
		// One file for two programs: OpenAI's documents say "The ChatGPT desktop
		// app, Codex CLI, and IDE extension share this configuration" (read 26
		// Dec 2026). The desktop app counts as found once it is installed, before
		// it has made its Codex folder.
		{ID: "codex", Name: ChatGPTAndCodex, Format: FormatTOML, Container: []string{"mcp_servers"},
			Source:  "https://learn.chatgpt.com/docs/extend/mcp",
			path:    codex,
			detect:  func(e Env) bool { return dirOf(codex)(e) || chatGPTApp(e) },
			managed: plain},
		// Google moved free and Google AI plan access from Gemini CLI to
		// Antigravity on 18 June 2026; Gemini CLI stays for other plans.
		{ID: "antigravity", Name: "Antigravity", Format: FormatJSON, Container: []string{"mcpServers"},
			Source: "https://antigravity.google/docs/cli/mcp",
			path:   antigravity, detect: dirOf(antigravity), entry: stdioEntry(false), managed: plain},
		{ID: "gemini-cli", Name: "Gemini CLI", Format: FormatJSON, Container: []string{"mcpServers"},
			Source: "https://geminicli.com/docs/tools/mcp-server",
			path:   gemini, detect: dirOf(gemini), entry: stdioEntry(false), managed: plain},
		{ID: "zed", Name: "Zed", Format: FormatJSONC, Container: []string{"context_servers"},
			Source: "https://zed.dev/docs/ai/mcp",
			path:   zed, detect: dirOf(zed), entry: stdioEntry(false), managed: plain},
	}
}

// ChatGPTAndCodex is the name of the "codex" client: the ChatGPT desktop app
// and the Codex CLI read the same ~/.codex/config.toml.
const ChatGPTAndCodex = "ChatGPT desktop app and Codex"

// chatGPTPackage is the start of the per-user folder Windows makes for the
// new ChatGPT desktop app (Microsoft Store package OpenAI.Codex, shown as
// "ChatGPT"; seen on an installed copy, version 26.1218, 26 Dec 2026). The
// underscore keeps out OpenAI.CodexPrimaryRuntime..., a helper package.
const chatGPTPackage = "openai.codex_"

// chatGPTApp reports whether the ChatGPT desktop app is installed for this
// person. Only Windows has a sign before the app first starts; elsewhere the
// Codex folder it makes is the sign (dirOf).
func chatGPTApp(e Env) bool {
	if e.OS != "windows" || !filepath.IsAbs(e.LocalAppData) {
		return false
	}
	entries, err := os.ReadDir(filepath.Join(e.LocalAppData, "Packages"))
	if err != nil {
		return false
	}
	for _, d := range entries {
		if d.IsDir() && strings.HasPrefix(strings.ToLower(d.Name()), chatGPTPackage) {
			return true
		}
	}
	return false
}

// ClientByID finds a client.
func ClientByID(id string) (Client, bool) {
	for _, c := range Clients() {
		if c.ID == id {
			return c, true
		}
	}
	return Client{}, false
}

// State is the registration state of one client.
type State string

const (
	StateRegistered  State = "registered"     // entry present and current
	StateOutdated    State = "outdated"       // entry present, differs from what Halyard would write
	StateMissing     State = "not_registered" // config readable, no entry
	StateBroken      State = "broken"         // config could not be read or parsed
	StateForeign     State = "other_program"  // an entry with Halyard's name runs another program
	StateUnsupported State = "unsupported"    // no automatic registration on this system
)

// Status describes one client for the doctor and the app.
type Status struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Path     string `json:"path,omitempty"`
	Detected bool   `json:"detected"`
	State    State  `json:"state"`
	Entry    string `json:"entry,omitempty"`   // Halyard's entry name in this client
	Problem  string `json:"problem,omitempty"` // plain words, never file content
	Source   string `json:"source"`
}

// Result is the outcome of a change.
type Result struct {
	Client  string `json:"client"`
	Path    string `json:"path"`
	Changed bool   `json:"changed"`
	Backup  string `json:"backup,omitempty"`
	// Reopen tells the person what to do so the app loads a change, in
	// plain words; set only when the file changed.
	Reopen string `json:"reopen,omitempty"`
}

// reopen is what makes c load a changed config: an app reads its MCP
// settings only when it starts (Claude Code: when a session starts).
func (c Client) reopen() string {
	if c.ID == "claude-code" {
		return T(ReopenClaudeCode)
	}
	return T(ReopenApp, c.Name)
}

// edit computes the new file content. remove takes the entry out. Either
// way an older Halyard's entry of ours under an old name goes (dropOld).
func (c Client) edit(old []byte, exists bool, s Server, remove bool) ([]byte, bool, error) {
	doc, dropped, err := c.dropOld(old, exists, s)
	if err != nil {
		return nil, false, err
	}
	out, changed, err := c.editEntry(doc, exists, s, remove)
	if err != nil {
		return nil, false, err
	}
	return out, changed || dropped, nil
}

// dropOld takes out entries under c.oldNames that run halyard-mcp. One under
// such a name that runs another program is someone else's and stays.
func (c Client) dropOld(old []byte, exists bool, s Server) ([]byte, bool, error) {
	names := c.oldNames(s)
	if len(names) == 0 || c.Format == FormatTOML || !exists || len(bytes.TrimSpace(bytes.TrimPrefix(old, utf8BOM))) == 0 {
		return old, false, nil
	}
	jsonc := c.Format == FormatJSONC
	doc, dropped := old, false
	for _, n := range names {
		raw, found, err := jsonGet(doc, jsonc, c.Container, n)
		if err != nil {
			return nil, false, err
		}
		var cur struct {
			Command string `json:"command"`
		}
		if !found || jsonUnmarshal(raw, &cur) != nil || !s.ownedBy(cur.Command) {
			continue
		}
		if doc, _, err = jsonDelete(doc, jsonc, c.Container, n); err != nil {
			return nil, false, err
		}
		dropped = true
	}
	return doc, dropped, nil
}

// hasOld reports whether doc holds an older Halyard's entry of ours.
func (c Client) hasOld(doc []byte, s Server) bool {
	_, dropped, err := c.dropOld(doc, true, s)
	return err == nil && dropped
}

// editEntry edits the entry under s.Name alone.
func (c Client) editEntry(old []byte, exists bool, s Server, remove bool) ([]byte, bool, error) {
	if c.Format == FormatTOML {
		want := tomlServer{command: s.Command, args: s.Args, env: s.Env}
		return tomlServerEdit(old, c.Container[0], s.Name, want, remove, s.ownedBy)
	}
	jsonc := c.Format == FormatJSONC
	if !exists || len(bytes.TrimSpace(bytes.TrimPrefix(old, utf8BOM))) == 0 {
		if remove {
			return old, false, nil
		}
		nl := newlineOf(old)
		v := any(ordered{{s.Name, c.entry(s)}})
		for i := len(c.Container) - 1; i >= 0; i-- {
			v = ordered{{c.Container[i], v}}
		}
		text, err := renderJSON(v, "", "  ", nl)
		if err != nil {
			return nil, false, err
		}
		prefix := []byte(nil)
		if bytes.HasPrefix(old, utf8BOM) {
			prefix = utf8BOM
		}
		return append(prefix, []byte(text+nl)...), true, nil
	}
	raw, found, err := jsonGet(old, jsonc, c.Container, s.Name)
	if err != nil {
		return nil, false, err
	}
	if remove {
		if !found {
			return old, false, nil
		}
		var cur struct {
			Command string `json:"command"`
		}
		_ = jsonUnmarshal(raw, &cur)
		if !s.ownedBy(cur.Command) {
			return nil, false, &Error{Key: ErrNotOurs}
		}
		return jsonDelete(old, jsonc, c.Container, s.Name)
	}
	want := c.entry(s)
	if !found {
		out, err := jsonSet(old, jsonc, c.Container, s.Name, want)
		return out, err == nil, err
	}
	var curObj map[string]jsonRaw
	if err := jsonUnmarshal(raw, &curObj); err != nil || curObj == nil {
		return nil, false, &Error{Key: ErrNotObject, Args: []any{strings.Join(append(append([]string{}, c.Container...), s.Name), ".")}}
	}
	// An entry with our name that runs another program (or none, such as a
	// remote URL) belongs to someone else: never overwrite it.
	var curCmd string
	if json.Unmarshal(curObj["command"], &curCmd) != nil || !s.ownedBy(curCmd) {
		return nil, false, &Error{Key: ErrNotOurs}
	}
	doc, changed := old, false
	entryPath := append(append([]string{}, c.Container...), s.Name)
	for _, f := range c.managed {
		v, wanted := want.get(f)
		cur, has := curObj[f]
		switch {
		case wanted && (!has || !jsonEqual(cur, v)):
			doc, err = jsonSet(doc, jsonc, entryPath, f, v)
		case !wanted && has:
			doc, _, err = jsonDelete(doc, jsonc, entryPath, f)
		default:
			continue
		}
		if err != nil {
			return nil, false, err
		}
		changed = true
	}
	return doc, changed, nil
}

// apply reads, edits, backs up and atomically replaces the config file,
// retrying when the client rewrote the file in between.
func (c Client) apply(e Env, s Server, remove bool, now time.Time) (Result, error) {
	res := Result{Client: c.ID}
	s = c.named(s)
	if err := s.Validate(e.OS); err != nil {
		return res, err
	}
	path := c.Path(e)
	if path == "" {
		return res, &Error{Key: ErrUnsupported, Args: []any{c.Name}}
	}
	real, err := resolveTarget(path)
	if err != nil {
		return res, noRights(err, path)
	}
	res.Path = real
	for attempt := 0; attempt < 3; attempt++ {
		old, mode, exists, err := readConfig(real)
		if err != nil {
			return res, noRights(err, real)
		}
		doc, changed, err := c.edit(old, exists, s, remove)
		if err != nil {
			return res, c.wrap(err, real, old)
		}
		if !changed {
			return res, nil
		}
		// The result must parse and read back as done, or nothing is written.
		if !c.verify(doc, s, remove) {
			return res, &Error{Key: ErrInternal, Args: []any{real}}
		}
		// A read-only file is the person's or the app's choice: refuse it
		// before a backup is made, instead of failing at the rename.
		if exists && mode&0o200 == 0 {
			return res, &Error{Key: ErrReadOnly, Args: []any{real}}
		}
		if exists && res.Backup == "" {
			if res.Backup, err = writeBackup(real, old, now); err != nil {
				return res, noRights(err, real)
			}
		}
		err = writeAtomic(real, doc, mode, old, !exists)
		if errors.Is(err, errChanged) {
			continue
		}
		if err != nil {
			return res, noRights(err, real)
		}
		res.Changed = true
		res.Reopen = c.reopen()
		// Old copies may hold the client's own tokens: keep only the newest
		// few. The one just made is always among them.
		pruneBackups(real, KeepBackups)
		return res, nil
	}
	return res, &Error{Key: ErrBusy, Args: []any{real}}
}

// verify checks an edited document before it is written: strict JSON must
// stay valid JSON, and editing it again must change nothing (after a
// register the entry is current, after a removal it is gone).
func (c Client) verify(doc []byte, s Server, remove bool) bool {
	if c.Format == FormatJSON && !json.Valid(bytes.TrimPrefix(doc, utf8BOM)) {
		return false
	}
	if remove {
		if c.Format == FormatTOML {
			d, err := parseTOMLDoc(string(doc))
			return err == nil && !d.hasTable(c.Container[0], s.Name)
		}
		_, found, err := jsonGet(doc, c.Format == FormatJSONC, c.Container, s.Name)
		return err == nil && !found && !c.hasOld(doc, s)
	}
	_, again, err := c.edit(doc, true, s, false)
	return err == nil && !again
}

// wrap turns a parse error into a plain message with a line and column.
func (c Client) wrap(err error, path string, doc []byte) error {
	var se *syntaxError
	if errors.As(err, &se) {
		line, col := lineCol(doc, se.off)
		return &Error{Key: ErrBrokenFile, Args: []any{path, line, col}}
	}
	var te *tomlError
	if errors.As(err, &te) {
		return &Error{Key: ErrBrokenFile, Args: []any{path, te.line, 1}}
	}
	return err
}

// Register adds or updates Halyard's entry. Unknown keys, comments and
// formatting stay; a broken file is refused, never overwritten. The old
// file is copied next to it first.
func Register(e Env, c Client, s Server, now time.Time) (Result, error) {
	return c.apply(e, s, false, now)
}

// Unregister removes Halyard's entry and nothing else. An entry with the
// same name whose command is not halyard-mcp is left alone (ErrNotOurs).
func Unregister(e Env, c Client, s Server, now time.Time) (Result, error) {
	return c.apply(e, s, true, now)
}

// Scan reports every client's state without changing anything.
func Scan(e Env, s Server) []Status {
	var out []Status
	for _, c := range Clients() {
		st := Status{ID: c.ID, Name: c.Name, Source: c.Source, Path: c.Path(e), Entry: c.EntryName(s)}
		if st.Path == "" {
			st.State = StateUnsupported
			out = append(out, st)
			continue
		}
		st.Detected = c.detect(e)
		st.State = c.state(e, s, &st)
		out = append(out, st)
	}
	return out
}

func (c Client) state(e Env, s Server, st *Status) State {
	s = c.named(s)
	real, err := resolveTarget(st.Path)
	if err != nil {
		st.Problem = message(err)
		return StateBroken
	}
	old, _, exists, err := readConfig(real)
	if err != nil {
		st.Problem = message(err)
		return StateBroken
	}
	if !exists || len(bytes.TrimSpace(bytes.TrimPrefix(old, utf8BOM))) == 0 {
		return StateMissing
	}
	found := false
	if c.Format != FormatTOML {
		_, found, err = jsonGet(old, c.Format == FormatJSONC, c.Container, s.Name)
	} else {
		var d *tdoc
		if d, err = parseTOMLDoc(string(old)); err == nil {
			found = d.hasTable(c.Container[0], s.Name)
		}
	}
	if err != nil {
		st.Problem = message(c.wrap(err, real, old))
		return StateBroken
	}
	if s.Validate(e.OS) != nil {
		if found {
			return StateOutdated
		}
		return StateMissing
	}
	// Ask the editor itself, so the state matches what Register would do
	// (for example a TOML form it refuses to edit is "broken", not missing).
	_, changed, err := c.edit(old, true, s, false)
	var he *Error
	if errors.As(err, &he) && he.Key == ErrNotOurs {
		st.Problem = message(err)
		return StateForeign
	}
	if err != nil {
		st.Problem = message(c.wrap(err, real, old))
		return StateBroken
	}
	switch {
	case !found && !c.hasOld(old, s):
		return StateMissing
	case changed:
		// also an older Halyard's entry under the old name: Register
		// replaces it
		return StateOutdated
	}
	return StateRegistered
}

// MoveOldEntries replaces an older Halyard's entry under an old name (in
// Claude Code: "halyard") with the current one, in every client that has
// such an entry of ours; a client without one is not touched, so Halyard is
// never added to a client that did not have it. `halyard setup` runs it on
// every call, also the update's hidden one, so an update moves the entry
// once. A backup is made as for Register.
func MoveOldEntries(e Env, s Server, now time.Time) ([]Result, map[string]error) {
	var done []Result
	errs := map[string]error{}
	for _, c := range Clients() {
		cs := c.named(s)
		if len(c.oldNames(cs)) == 0 || c.Path(e) == "" {
			continue
		}
		real, err := resolveTarget(c.Path(e))
		if err != nil {
			continue
		}
		old, _, exists, err := readConfig(real)
		if err != nil || !exists || !c.hasOld(old, cs) {
			continue
		}
		res, err := Register(e, c, s, now)
		if err != nil {
			errs[c.ID] = err
			continue
		}
		if res.Changed {
			done = append(done, res)
		}
	}
	return done, errs
}

// noRights turns a permission error from the file system into a plain
// message naming the config file (not a temporary or backup name).
func noRights(err error, path string) error {
	if errors.Is(err, fs.ErrPermission) {
		return &Error{Key: ErrNoWriteRights, Args: []any{path}}
	}
	return err
}

func message(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Error()
	}
	if errors.Is(err, fs.ErrPermission) {
		return T(ErrNoPermission)
	}
	return T(ErrUnreadable)
}

// Snippet is the text a person pastes into a client's config by hand: the
// servers table with Halyard's entry, in the client's own format.
func Snippet(c Client, s Server) (string, error) {
	s = c.named(s)
	if c.Format == FormatTOML {
		out, _, err := tomlServerEdit(nil, c.Container[0], s.Name, tomlServer{command: s.Command, args: s.Args, env: s.Env}, false, nil)
		return string(out), err
	}
	v := any(ordered{{s.Name, c.entry(s)}})
	for i := len(c.Container) - 1; i >= 0; i-- {
		v = ordered{{c.Container[i], v}}
	}
	return renderJSON(v, "", "  ", "\n")
}

// GenericSnippet is the common "mcpServers" form most other clients accept
// (Windsurf, LM Studio, Cline and others document this shape).
func GenericSnippet(s Server) (string, error) {
	return renderJSON(ordered{{"mcpServers", ordered{{s.Name, stdioEntry(false)(s)}}}}, "", "  ", "\n")
}
