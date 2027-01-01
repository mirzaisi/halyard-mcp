package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	waLog "go.mau.fi/whatsmeow/util/log"
)

// Logger writes daily log files. It never logs message contents: our own
// code logs ids and counts only, the library is kept at INFO level, and every
// line is passed through Redact so phone numbers and LIDs do not end up in
// log files.
type Logger struct {
	dir    string
	module string
	mu     *sync.Mutex
	day    *string
	f      **os.File
	closed *bool
}

// NewLogger logs into dir (created 0700).
func NewLogger(dir string) (*Logger, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	var f *os.File
	day := ""
	closed := false
	return &Logger{dir: dir, mu: &sync.Mutex{}, day: &day, f: &f, closed: &closed}, nil
}

// numbers of 6+ digits: phone numbers, LIDs, group ids (with or without +)
var longDigits = regexp.MustCompile(`\+?\d{6,}`)

// Redact masks every run of 6 or more digits, keeping the last 2, so lines
// stay useful for matching ("…47") without holding a number.
func Redact(s string) string {
	return longDigits.ReplaceAllStringFunc(s, func(m string) string {
		return "…" + m[len(m)-2:]
	})
}

// The library writes the raw node of a slow message or receipt into its
// warning: contact names, user names and ids. Only the node's kind stays.
var rawNode = regexp.MustCompile(`(?s)<([a-z:_-]+)[ />].*$`)

func (l *Logger) write(level, msg string) {
	if l.module != "" {
		msg = rawNode.ReplaceAllString(msg, "<$1 …>")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if *l.closed {
		return
	}
	now := time.Now()
	d := now.Format("2006-01-02")
	if *l.f == nil || *l.day != d {
		if *l.f != nil {
			(*l.f).Close()
		}
		nf, err := os.OpenFile(filepath.Join(l.dir, "daemon-"+d+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		*l.f, *l.day = nf, d
	}
	mod := ""
	if l.module != "" {
		mod = "[" + l.module + "] "
	}
	fmt.Fprintf(*l.f, "%s %s %s%s\n", now.Format("15:04:05.000"), level, mod, Redact(msg))
}

// Close closes the current file.
func (l *Logger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	*l.closed = true
	if *l.f != nil {
		(*l.f).Close()
		*l.f = nil
	}
}

func (l *Logger) Errorf(msg string, args ...any) { l.write("ERROR", fmt.Sprintf(msg, args...)) }
func (l *Logger) Warnf(msg string, args ...any)  { l.write("WARN ", fmt.Sprintf(msg, args...)) }
func (l *Logger) Infof(msg string, args ...any)  { l.write("INFO ", fmt.Sprintf(msg, args...)) }
func (l *Logger) Debugf(msg string, args ...any) {}
func (l *Logger) Sub(module string) waLog.Logger {
	m := module
	if l.module != "" {
		m = l.module + "/" + module
	}
	return &Logger{dir: l.dir, module: m, mu: l.mu, day: l.day, f: l.f, closed: l.closed}
}

// maxCrashLog is the size above which crash.log is moved aside at start.
const maxCrashLog = 1 << 20

// RotateCrashLog moves a crash log larger than maxCrashLog to
// crash.old.log (replacing an older one), so the newest crashes are kept
// and the file never grows for ever.
func RotateCrashLog(path string) {
	if st, err := os.Stat(path); err == nil && st.Size() > maxCrashLog {
		_ = os.Rename(path, filepath.Join(filepath.Dir(path), "crash.old.log"))
	}
}
