// Package config loads the user-editable settings file (config.json).
//
// The daemon re-reads this file when it changes, so edits take effect without
// a restart. No tool can write this file: only the owner edits it.
//
// config.json holds harmless settings only. The readable-chat list and the
// pause state live in the daemon's encrypted store and change only through
// the app (widening and resuming need the person's credential). A
// read_policy left in this file by an older version is parsed and checked
// but never applied: the app offers it as a proposal that needs a signature.
//
// Parsing is strict and fails closed: an unknown key, a bad mode,
// a read rule that is not a phone number or JID, or any JSON error makes the
// whole file invalid, and while it is invalid no chat can be read.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"halyard/internal/i18n"
	"halyard/internal/policy/rule"
)

// ReadPolicy is the read list as older versions kept it in config.json. It
// is never applied: see the package comment.
//
// Mode "allowlist" (default): only chats matching Allow are readable.
// Mode "all_except_deny": every chat is readable except those matching Deny.
// Deny always wins. Entries are phone numbers (digits, with or without +) or
// full JIDs ("15550100@s.whatsapp.net", "1203...@g.us", "...@lid",
// "status@broadcast"). Names are never accepted: anyone can choose a name.
type ReadPolicy struct {
	Mode  string   `json:"mode"`
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
}

// Flags mark messages as important so they show up in wa_overview even when a
// chat has many new messages. Flags never grant read access.
type Flags struct {
	Keywords []string `json:"keywords"` // case- and accent-insensitive substring match
	People   []string `json:"people"`   // phone number or JID of the sender
	Chats    []string `json:"chats"`    // phone number or JID: every new message there is flagged
}

type Media struct {
	AutoDownload []string `json:"auto_download"` // any of: image, audio, document, video, sticker
	MaxMB        int      `json:"max_mb"`
	// AutoDownloadDays: only media of messages newer than this many days is
	// fetched by itself (default 14), as WhatsApp Web and Desktop do; older
	// media is marked as not fetched. Most old history media has expired on
	// WhatsApp's servers, and fetching it all would be thousands of requests
	// an ordinary linked device never makes.
	AutoDownloadDays int `json:"auto_download_days"`
}

type Limits struct {
	MaxMessagesPerCall  int `json:"max_messages_per_call"` // normal reads and summaries
	MaxCharsPerMessage  int `json:"max_chars_per_message"` // normal reads (full=true shows everything)
	MaxChatsPerOverview int `json:"max_chats_per_overview"`
	FullReadPage        int `json:"full_read_page"`      // messages per page with full=true
	FullReadMaxChars    int `json:"full_read_max_chars"` // a full page stops early past this many characters
	SummaryMaxChars     int `json:"summary_max_chars"`   // longest saved chat summary
	MaxOutputChars      int `json:"max_output_chars"`    // hard cap on any tool output
}

// Transcribe controls the optional local voice-message transcription add-on.
// The interpreter is fixed (not configurable) and the model must already be
// on disk; nothing is downloaded at run time.
type Transcribe struct {
	Enabled bool   `json:"enabled"`
	Model   string `json:"model"` // tiny, base, small, medium, large-v3, large-v3-turbo
}

type Backup struct {
	KeepDaily int `json:"keep_daily"` // daily snapshots kept; the first snapshot of every month is kept forever
}

type Config struct {
	Comment     string `json:"_comment,omitempty"`
	Language    string `json:"language"`     // a file in locales/go: "en" (default), "tr", "es", "de", "pt-BR", "ar"
	StorePolicy string `json:"store_policy"` // "all" (default) or "allowed_only"
	// Legacy is a read_policy from an older version: never applied.
	Legacy      *ReadPolicy `json:"read_policy,omitempty"`
	Flags       Flags       `json:"flags"`
	Media       Media       `json:"media"`
	Limits      Limits      `json:"limits"`
	Backup      Backup      `json:"backup"`
	Transcribe  Transcribe  `json:"transcribe"`
	FullHistory bool        `json:"full_history_on_pairing"` // only used before the first pairing
	Timezone    string      `json:"timezone"`                // IANA name; empty = the computer's zone
	// DeviceName is how the phone lists this computer under Linked devices,
	// set when the phone is linked. A new config.json says "Halyard"; one
	// written before keeps the name it has ("Desktop"), and so does a phone
	// that is already linked.
	DeviceName string `json:"device_name"`
	// Disappearing decides what the AI sees of a disappearing message once
	// its timer has ended on the phones. The archive keeps it either way.
	// "keep_with_note" (default, decided 25 Dec 2026): it stays
	// readable with the note "disappearing message (gone from the phone)".
	// "hide_after_timer": it is no longer shown to the AI after its timer.
	Disappearing string `json:"disappearing_messages"`
}

// Values of Config.Disappearing.
const (
	DisappearingKeep = "keep_with_note"
	DisappearingHide = "hide_after_timer"
)

// Languages are the codes the language setting takes: the files in
// locales/go, English first. Adding a file adds a language.
var Languages = i18n.Languages()

var mediaKinds = map[string]bool{"image": true, "audio": true, "document": true, "video": true, "sticker": true}

var TranscribeModels = map[string]bool{"tiny": true, "base": true, "small": true, "medium": true, "large-v3": true, "large-v3-turbo": true}

func Default() *Config {
	return &Config{
		Comment:     "You edit this file. The assistant's WhatsApp tools cannot change it. Readable chats are chosen in the Halyard app, not here.",
		Language:    "en",
		StorePolicy: "all",
		Flags:       Flags{Keywords: []string{}, People: []string{}, Chats: []string{}},
		Media:       Media{AutoDownload: []string{"image", "audio", "document"}, MaxMB: 25, AutoDownloadDays: 14},
		Limits: Limits{MaxMessagesPerCall: 50, MaxCharsPerMessage: 600, MaxChatsPerOverview: 25, FullReadPage: 200,
			FullReadMaxChars: 60000, SummaryMaxChars: 8000, MaxOutputChars: 80000},
		Transcribe:   Transcribe{Enabled: false, Model: "large-v3-turbo"},
		Backup:       Backup{KeepDaily: 14},
		FullHistory:  true,
		Timezone:     "",
		DeviceName:   "Halyard",
		Disappearing: DisappearingKeep,
	}
}

// hard ceilings so a config value cannot defeat the output caps
const (
	maxMessagesCeiling = 500
	maxOutputCeiling   = 400000
)

// MinOutputChars is the smallest limits.max_output_chars the config takes:
// an answer's header, data block markers and paging line take a few hundred
// characters, and one message line must fit beside them.
const MinOutputChars = 1000

// Validate checks every value. It returns all problems at once.
func (c *Config) Validate() error {
	var errs []string
	add := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }
	if c.Language != "" && !i18n.Supported(c.Language) {
		add(`language %q is not supported (use one of: %s)`, c.Language, strings.Join(Languages, ", "))
	}
	switch c.StorePolicy {
	case "", "all", "allowed_only":
	default:
		add(`store_policy %q is not valid (use "all" or "allowed_only")`, c.StorePolicy)
	}
	legacy := &ReadPolicy{}
	if c.Legacy != nil {
		legacy = c.Legacy
	}
	switch legacy.Mode {
	case "", "allowlist", "all_except_deny":
	default:
		add(`read_policy.mode %q is not valid (use "allowlist" or "all_except_deny")`, legacy.Mode)
	}
	for _, l := range []struct {
		name string
		list []string
	}{{"read_policy.allow", legacy.Allow}, {"read_policy.deny", legacy.Deny}, {"flags.people", c.Flags.People}, {"flags.chats", c.Flags.Chats}} {
		for _, e := range l.list {
			if err := rule.Valid(e); err != nil {
				add("%s: %v", l.name, err)
			}
		}
	}
	for _, k := range c.Media.AutoDownload {
		if !mediaKinds[strings.ToLower(strings.TrimSpace(k))] {
			add("media.auto_download: unknown kind %q", k)
		}
	}
	if c.Media.MaxMB < 0 || c.Media.MaxMB > 2048 {
		add("media.max_mb must be between 1 and 2048")
	}
	if c.Media.AutoDownloadDays < 0 || c.Media.AutoDownloadDays > 36500 {
		add("media.auto_download_days must be between 1 and 36500")
	}
	switch c.Disappearing {
	case "", DisappearingKeep, DisappearingHide:
	default:
		add(`disappearing_messages %q is not valid (use %q or %q)`, c.Disappearing, DisappearingKeep, DisappearingHide)
	}
	lim := c.Limits
	for _, v := range []struct {
		name string
		n    int
		max  int
	}{
		{"limits.max_messages_per_call", lim.MaxMessagesPerCall, maxMessagesCeiling},
		{"limits.max_chars_per_message", lim.MaxCharsPerMessage, 100000},
		{"limits.max_chats_per_overview", lim.MaxChatsPerOverview, 500},
		{"limits.full_read_page", lim.FullReadPage, 2000},
		{"limits.full_read_max_chars", lim.FullReadMaxChars, maxOutputCeiling},
		{"limits.summary_max_chars", lim.SummaryMaxChars, 100000},
		{"limits.max_output_chars", lim.MaxOutputChars, maxOutputCeiling},
	} {
		if v.n < 0 || v.n > v.max {
			add("%s must be between 1 and %d", v.name, v.max)
		}
	}
	// Below this not even one message line may fit in an answer, so a read
	// could show nothing (the reader then says so and moves nothing).
	if lim.MaxOutputChars != 0 && lim.MaxOutputChars < MinOutputChars {
		add("limits.max_output_chars must be at least %d", MinOutputChars)
	}
	if c.Transcribe.Model != "" && !TranscribeModels[c.Transcribe.Model] {
		add("transcribe.model %q is not one of tiny, base, small, medium, large-v3, large-v3-turbo", c.Transcribe.Model)
	}
	if c.Timezone != "" {
		if _, err := time.LoadLocation(c.Timezone); err != nil {
			add("timezone %q is not a known IANA zone", c.Timezone)
		}
	}
	if c.Backup.KeepDaily < 0 || c.Backup.KeepDaily > 3650 {
		add("backup.keep_daily must be between 1 and 3650")
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// normalize fills zero values with defaults (after Validate).
func (c *Config) normalize() {
	d := Default()
	if c.Language == "" {
		c.Language = d.Language
	}
	if c.StorePolicy == "" {
		c.StorePolicy = d.StorePolicy
	}
	l, dl := &c.Limits, d.Limits
	for _, p := range []struct {
		v   *int
		def int
	}{
		{&l.MaxMessagesPerCall, dl.MaxMessagesPerCall}, {&l.MaxCharsPerMessage, dl.MaxCharsPerMessage},
		{&l.MaxChatsPerOverview, dl.MaxChatsPerOverview}, {&l.FullReadPage, dl.FullReadPage},
		{&l.FullReadMaxChars, dl.FullReadMaxChars}, {&l.SummaryMaxChars, dl.SummaryMaxChars},
		{&l.MaxOutputChars, dl.MaxOutputChars},
	} {
		if *p.v <= 0 {
			*p.v = p.def
		}
	}
	if l.FullReadMaxChars > l.MaxOutputChars {
		l.FullReadMaxChars = l.MaxOutputChars * 3 / 4
	}
	if c.Transcribe.Model == "" {
		c.Transcribe.Model = d.Transcribe.Model
	}
	if c.Backup.KeepDaily <= 0 {
		c.Backup.KeepDaily = d.Backup.KeepDaily
	}
	if c.Media.MaxMB <= 0 {
		c.Media.MaxMB = d.Media.MaxMB
	}
	if c.Media.AutoDownloadDays <= 0 {
		c.Media.AutoDownloadDays = d.Media.AutoDownloadDays
	}
	if c.Disappearing == "" {
		c.Disappearing = d.Disappearing
	}
	if c.DeviceName == "" {
		c.DeviceName = d.DeviceName
	}
}

// Location returns the configured time zone (the computer's own when empty).
func (c *Config) Location() *time.Location {
	if c.Timezone == "" {
		return SystemZone()
	}
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return SystemZone()
	}
	return loc
}

// systemZone is the computer's time zone as the daemon last saw it; nil
// until it changes while the daemon runs.
var systemZone atomic.Pointer[time.Location]

// SystemZone is the computer's current time zone: time.Local, or the zone
// the daemon found after Windows changed it (Go reads time.Local only once
// per process).
func SystemZone() *time.Location {
	if l := systemZone.Load(); l != nil {
		return l
	}
	return time.Local
}

// SetSystemZone records the computer's new time zone (daemon zoneWatcher).
func SetSystemZone(l *time.Location) { systemZone.Store(l) }

func (c *Config) WantsMedia(kind string) bool {
	kind = strings.TrimSuffix(kind, "_viewonce")
	if kind == "voice" {
		kind = "audio" // a voice message is audio for this setting
	}
	for _, k := range c.Media.AutoDownload {
		if strings.EqualFold(strings.TrimSpace(k), kind) {
			return true
		}
	}
	return false
}

// MediaCutoff is the time before which media is not fetched by itself
// (media.auto_download_days): such a message keeps its line and
// says the file was not fetched.
func (c *Config) MediaCutoff(now time.Time) time.Time {
	days := c.Media.AutoDownloadDays
	if days <= 0 {
		days = Default().Media.AutoDownloadDays
	}
	return now.AddDate(0, 0, -days)
}

// ParseError is a mistake in config.json: where it is and what it is, so
// the window, `halyard doctor` and the AI can name the line.
// Line and Column are 1-based and 0 when the mistake has no single place
// (a value that is out of range).
type ParseError struct {
	Path   string // empty when the bytes did not come from a file
	Line   int
	Column int    // in characters, not bytes
	Msg    string // the mistake, without the place
}

func (e *ParseError) Error() string {
	where := "config.json"
	if e.Path != "" {
		where += " (" + e.Path + ")"
	}
	if e.Line > 0 {
		where += fmt.Sprintf(", line %d, column %d", e.Line, e.Column)
	}
	return where + ": " + e.Msg
}

// lineCol turns a byte offset into a 1-based line and character column.
func lineCol(data []byte, off int64) (int, int) {
	if off < 0 {
		off = 0
	}
	if off > int64(len(data)) {
		off = int64(len(data))
	}
	before := data[:off]
	line := bytes.Count(before, []byte{'\n'}) + 1
	if i := bytes.LastIndexByte(before, '\n'); i >= 0 {
		before = before[i+1:]
	}
	return line, len([]rune(string(before))) + 1
}

// Parse reads a config strictly: unknown keys, trailing data and invalid
// values are errors. Errors are *ParseError.
func Parse(data []byte) (*Config, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}) // UTF-8 BOM (Notepad)
	c := Default()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(c); err != nil {
		off := dec.InputOffset()
		var se *json.SyntaxError
		var te *json.UnmarshalTypeError
		switch {
		case errors.As(err, &se):
			// the offset is just after the bad character; back to its start
			for off = se.Offset - 1; off > 0 && off < int64(len(data)) && !utf8.RuneStart(data[off]); off-- {
			}
		case errors.As(err, &te):
			off = te.Offset
		default:
			// unknown field "x": point at the key, if it is written once
			if _, name, ok := strings.Cut(err.Error(), "unknown field "); ok {
				if k := []byte(strings.Trim(name, `"`)); len(k) > 0 {
					key := append(append([]byte{'"'}, k...), '"')
					if bytes.Count(data, key) == 1 {
						off = int64(bytes.Index(data, key))
					}
				}
			}
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			off = int64(len(data))
		}
		l, col := lineCol(data, off)
		msg := strings.TrimPrefix(err.Error(), "json: ")
		if errors.Is(err, io.EOF) {
			msg = "the file is empty"
		}
		return nil, &ParseError{Line: l, Column: col, Msg: msg}
	}
	if _, err := dec.Token(); err != io.EOF {
		l, col := lineCol(data, dec.InputOffset())
		return nil, &ParseError{Line: l, Column: col, Msg: "unexpected data after the closing brace"}
	}
	if err := c.Validate(); err != nil {
		return nil, &ParseError{Msg: err.Error()}
	}
	c.normalize()
	return c, nil
}

// State is what the window and `halyard doctor` show about config.json.
type State struct {
	State  string `json:"state"` // ok, missing, broken (tools.ConfigOK, tools.ConfigMissing, tools.ConfigBroken)
	Path   string `json:"path,omitempty"`
	Line   int    `json:"line,omitempty"`
	Column int    `json:"column,omitempty"`
	Error  string `json:"error,omitempty"` // the mistake, without the place
}

// StateOf describes the outcome of reading path (err from Load or Get).
func StateOf(path string, err error) State {
	if err == nil {
		return State{State: "ok", Path: path}
	}
	st := State{State: "broken", Path: path, Error: err.Error()}
	var pe *ParseError
	if errors.As(err, &pe) {
		st.Line, st.Column, st.Error = pe.Line, pe.Column, pe.Msg
		if st.Path == "" {
			st.Path = pe.Path
		}
	}
	return st
}

// Check reads path as the daemon would, without creating it, for
// `halyard doctor`: a missing file is fine (the daemon writes defaults).
func Check(path string) State {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return State{State: "missing", Path: path}
	}
	if err == nil {
		_, err = Parse(data)
		var pe *ParseError
		if errors.As(err, &pe) {
			pe.Path = path
		}
	}
	return StateOf(path, err)
}

// LanguageOf returns the language setting of the config file at path, read
// on its own and without creating the file: a mistake elsewhere in the file
// must not hide texts in the person's language. "en" when the file or the
// setting is missing or the file is not JSON; an unknown code is returned
// as it is (internal/i18n falls back to English).
func LanguageOf(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "en"
	}
	var c struct {
		Language string `json:"language"`
	}
	if json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), &c) != nil || c.Language == "" {
		return "en"
	}
	return c.Language
}

// Load reads path. If the file does not exist it is created with defaults.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		c := Default()
		if werr := writeNew(path, c); werr != nil {
			return nil, werr
		}
		return c, nil
	} else if err != nil {
		return nil, err
	}
	c, err := Parse(data)
	var pe *ParseError
	if errors.As(err, &pe) {
		pe.Path = path
	}
	return c, err
}

// writeNew creates the config only if it does not exist yet (never overwrites).
func writeNew(path string, c *Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(c)
}

// Cached re-reads the file only when its modification time or size changes.
//
// Get returns (nil, err) while the file is invalid. Callers that must keep
// working (the archiver) fall back to Default(); readers fail closed.
type Cached struct {
	Path  string
	mu    sync.Mutex
	mtime time.Time
	size  int64
	cfg   *Config
	err   error
	seen  bool
}

func (cc *Cached) Get() (*Config, error) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	st, err := os.Stat(cc.Path)
	if err == nil && cc.seen && st.ModTime().Equal(cc.mtime) && st.Size() == cc.size {
		return cc.cfg, cc.err
	}
	cfg, err := Load(cc.Path)
	if st2, err2 := os.Stat(cc.Path); err2 == nil {
		cc.mtime, cc.size, cc.seen = st2.ModTime(), st2.Size(), true
	}
	cc.cfg, cc.err = cfg, err
	return cfg, err
}
