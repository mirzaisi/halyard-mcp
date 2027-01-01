// Package i18n gives the texts of the daemon, the MCP tools, setup and doctor
// in the language set for Halyard. The texts live in locales/go/<code>.json,
// embedded in the programs, one file per language and found by listing the
// folder: adding a language needs no code change. Keys are short and stable
// ("chats.no_match_q"); each text is a Go format string, and a translation
// has the same verbs in the same order as the English one.
//
// English is the source and the fallback. A translation that is missing,
// empty or has other verbs than the English text is never used: the English
// text is. For a critical text (locales/critical.json, part "go") the English
// text is followed by a visible note in the chosen language, so a missing
// warning is never shown as an empty string, a key, or silently.
package i18n

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"halyard/locales"
)

// FallbackKey is the note shown after a critical text that is shown in
// English because its translation is missing.
const FallbackKey = "lang.fallback"

// file names in locales/go that are languages (keys.json is not)
var langFile = regexp.MustCompile(`^([a-z]{2,3}(?:-[A-Za-z0-9]{2,8})*)\.json$`)

// verbRE finds the fmt verbs of a text, as locales/check.js does.
var verbRE = regexp.MustCompile(`%(?:\[\d+\])?[-+# 0]*\d*(?:\.\d+)?[a-zA-Z%]`)

type set struct {
	codes    []string                     // English first, then the others sorted
	texts    map[string]map[string]string // code -> key -> usable text
	status   map[string]string            // code -> _status
	critical map[string]bool
}

var all = mustLoad(locales.Go)

func mustLoad(fsys fs.FS) *set {
	s, err := load(fsys)
	if err != nil {
		// The files are inside the program and checked by the tests; a
		// broken English file is a build mistake, not a user error.
		panic("i18n: " + err.Error())
	}
	return s
}

// load reads go/<code>.json and critical.json from fsys.
func load(fsys fs.FS) (*set, error) {
	names, err := fs.Glob(fsys, "go/*.json")
	if err != nil {
		return nil, err
	}
	raw := map[string]map[string]string{}
	for _, n := range names {
		m := langFile.FindStringSubmatch(path.Base(n))
		if m == nil {
			continue
		}
		b, err := fs.ReadFile(fsys, n)
		if err != nil {
			return nil, err
		}
		var t map[string]string
		if err := json.Unmarshal(b, &t); err != nil {
			return nil, fmt.Errorf("%s: %w", n, err)
		}
		raw[m[1]] = t
	}
	en, ok := raw["en"]
	if !ok {
		return nil, fmt.Errorf("go/en.json is missing")
	}
	s := &set{texts: map[string]map[string]string{}, status: map[string]string{}, critical: map[string]bool{}}
	for code, t := range raw {
		use := map[string]string{}
		for k, v := range t {
			if strings.HasPrefix(k, "_") {
				continue
			}
			e, known := en[k]
			if !known || strings.TrimSpace(v) == "" || !sameVerbs(v, e) {
				continue
			}
			use[k] = v
		}
		s.texts[code] = use
		s.status[code] = t["_status"]
		if code != "en" {
			s.codes = append(s.codes, code)
		}
	}
	sort.Strings(s.codes)
	s.codes = append([]string{"en"}, s.codes...)
	if b, err := fs.ReadFile(fsys, "critical.json"); err == nil {
		var c struct {
			Go []string `json:"go"`
		}
		if err := json.Unmarshal(b, &c); err != nil {
			return nil, fmt.Errorf("critical.json: %w", err)
		}
		for _, k := range c.Go {
			s.critical[k] = true
		}
	}
	return s, nil
}

func sameVerbs(a, b string) bool {
	x, y := verbRE.FindAllString(a, -1), verbRE.FindAllString(b, -1)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// L formats texts in one language.
type L struct {
	s    *set
	lang string
	tab  map[string]string
}

// New returns the texts for lang: the language with exactly this code, or
// else the first one with the same language part ("pt" and "pt-PT" get
// "pt-BR", "de-AT" gets "de"), or else English.
func New(lang string) L {
	return all.lang(lang)
}

func (s *set) lang(lang string) L {
	code := s.match(lang)
	return L{s: s, lang: code, tab: s.texts[code]}
}

func (s *set) match(lang string) string {
	lang = strings.ReplaceAll(strings.TrimSpace(lang), "_", "-")
	for _, c := range s.codes {
		if strings.EqualFold(c, lang) {
			return c
		}
	}
	base := strings.ToLower(strings.SplitN(lang, "-", 2)[0])
	for _, c := range s.codes {
		if strings.ToLower(strings.SplitN(c, "-", 2)[0]) == base {
			return c
		}
	}
	return "en"
}

// Lang returns the language code in use.
func (l L) Lang() string {
	if l.s == nil {
		return "en"
	}
	return l.lang
}

// T formats the text for key in l's language. A key without any text comes
// back as itself; the tests make sure every key the code uses has an
// English text.
func (l L) T(key string, args ...any) string {
	s := l.s
	if s == nil {
		s = all
	}
	tab := l.tab
	if tab == nil {
		tab = s.texts["en"]
	}
	f, ok := tab[key]
	note := ""
	if !ok {
		if f, ok = s.texts["en"][key]; !ok {
			return key
		}
		if l.Lang() != "en" && s.critical[key] {
			note = l.fallbackNote()
		}
	}
	if len(args) > 0 {
		f = fmt.Sprintf(f, args...)
	}
	if note == "" {
		return f
	}
	// the note goes before trailing spaces and line breaks, so the layout
	// around the text stays the same
	body := strings.TrimRightFunc(f, unicode.IsSpace)
	return body + " " + note + f[len(body):]
}

func (l L) fallbackNote() string {
	if v, ok := l.tab[FallbackKey]; ok {
		return v
	}
	return l.s.texts["en"][FallbackKey]
}

// Day returns the weekday name.
func (l L) Day(d time.Weekday) string { return l.T(fmt.Sprintf("day.%d", int(d))) }

// Date formats a date.
func (l L) Date(t time.Time) string { return t.Format(l.T("layout.date")) }

// DateTime formats a date and time.
func (l L) DateTime(t time.Time) string { return l.Date(t) + " " + t.Format("15:04") }

// ShortDate formats day and month.
func (l L) ShortDate(t time.Time) string { return t.Format(l.T("layout.short_date")) }

// Languages returns the language codes, English first.
func Languages() []string { return append([]string(nil), all.codes...) }

// Supported reports whether code names one of the languages exactly.
func Supported(code string) bool {
	_, ok := all.texts[code]
	return ok
}

// Status returns a language's review status: "source" (English),
// "project" (written by the project) or "machine" (machine-written, not
// reviewed by a native speaker).
func Status(code string) string { return all.status[code] }

// Critical reports whether key is a critical text.
func Critical(key string) bool { return all.critical[key] }

// Keys returns the usable texts of a language (for tests).
func Keys(lang string) map[string]string {
	out := map[string]string{}
	for k, v := range all.texts[lang] {
		out[k] = v
	}
	return out
}
