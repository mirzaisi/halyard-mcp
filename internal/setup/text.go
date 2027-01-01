package setup

import (
	"strings"
	"sync/atomic"

	"halyard/internal/i18n"
)

// Text is a stable key into the text table. Keys never change meaning.
// The texts are in locales/go/<lang>.json under "setup." + key, one file per
// language (internal/i18n). Placeholders are fmt verbs; a translation keeps
// the same verbs in the same order. No text ever includes content read from
// a client's config file.
type Text string

// prefix is the part of locales/go keys that belongs to this package.
const prefix = "setup."

var lang atomic.Pointer[i18n.L]

// UseLanguage sets the language of every text of this package for the rest
// of the process (a code from locales/go; English when unknown). The
// command line sets it once from config.json before it runs a command.
func UseLanguage(code string) {
	l := i18n.New(code)
	lang.Store(&l)
}

// Language returns the language code in use.
func Language() string { return current().Lang() }

func current() i18n.L {
	if l := lang.Load(); l != nil {
		return *l
	}
	return i18n.New("en")
}

// Text keys.
const (
	ErrBrokenFile    Text = "err.broken_file"
	ErrDuplicateKey  Text = "err.duplicate_key"
	ErrNotObject     Text = "err.not_object"
	ErrUnsafeForm    Text = "err.unsafe_form"
	ErrNotOurs       Text = "err.not_ours"
	ErrBadServerName Text = "err.bad_server_name"
	ErrBadCommand    Text = "err.bad_command"
	ErrUnsupported   Text = "err.unsupported"
	ErrInternal      Text = "err.internal"
	ErrBusy          Text = "err.busy"
	ErrDanglingLink  Text = "err.dangling_link"
	ErrNotRegular    Text = "err.not_regular"
	ErrTooBig        Text = "err.too_big"
	ErrBackupFailed  Text = "err.backup_failed"
	ErrNoPermission  Text = "err.no_permission"
	ErrReadOnly      Text = "err.read_only"
	ErrNoWriteRights Text = "err.no_write_rights"
	ErrUnreadable    Text = "err.unreadable"
	ErrConfirmPhrase Text = "err.confirm_phrase"
	ErrDaemonRunning Text = "err.daemon_running"
	ErrNotArchive    Text = "err.not_archive"
	ErrNotBackup     Text = "err.not_backup"

	NoteClaudeDesktop Text = "note.claude_desktop"
	NoteClaudeCode    Text = "note.claude_code"
	NoteCopilot       Text = "note.copilot"

	ReopenApp        Text = "reopen.app" // the app's name
	ReopenClaudeCode Text = "reopen.claude_code"

	DocUnknown               Text = "doctor.unknown"
	DocKeychainOK            Text = "doctor.keychain.ok"
	DocKeychainFail          Text = "doctor.keychain.fail"
	DocKeychainFailAdvice    Text = "doctor.keychain.fail_advice"
	DocWebviewOK             Text = "doctor.webview.ok"
	DocWebviewMissing        Text = "doctor.webview.missing"
	DocWebviewAdviceWindows  Text = "doctor.webview.advice_windows"
	DocWebviewAdviceLinux    Text = "doctor.webview.advice_linux"
	DocConfigOK              Text = "doctor.config.ok"
	DocConfigMissing         Text = "doctor.config.missing"
	DocConfigBroken          Text = "doctor.config.broken" // line, column, the mistake
	DocConfigBrokenNoPlace   Text = "doctor.config.broken_noplace"
	DocConfigAdvice          Text = "doctor.config.advice" // the file
	DocDaemonUp              Text = "doctor.daemon.up"
	DocDaemonDown            Text = "doctor.daemon.down"
	DocDaemonDownAdvice      Text = "doctor.daemon.down_advice"
	DocAutostartOK           Text = "doctor.autostart.ok"
	DocAutostartAbsent       Text = "doctor.autostart.absent"
	DocAutostartDiffers      Text = "doctor.autostart.differs"
	DocAutostartNotActive    Text = "doctor.autostart.not_active"
	DocAutostartFileOnly     Text = "doctor.autostart.file_only"
	DocAutostartAdvice       Text = "doctor.autostart.advice"
	DocClientsOK             Text = "doctor.clients.ok"
	DocClientsOutdated       Text = "doctor.clients.outdated"
	DocClientsNone           Text = "doctor.clients.none"
	DocClientsNoneFound      Text = "doctor.clients.none_found"
	DocClientsRegisterAdvice Text = "doctor.clients.register_advice"
	DocClientsBrokenAdvice   Text = "doctor.clients.broken_advice"
	DocClientsSnippetAdvice  Text = "doctor.clients.snippet_advice"
	DocClientsForeign        Text = "doctor.clients.foreign"
	DocClientsForeignAdvice  Text = "doctor.clients.foreign_advice"
	DocDiskOK                Text = "doctor.disk.ok"
	DocDiskLow               Text = "doctor.disk.low"
	DocDiskAdvice            Text = "doctor.disk.advice"
	DocLegacyNone            Text = "doctor.legacy.none"
	DocLegacyFound           Text = "doctor.legacy.found"
	DocLegacyAdvice          Text = "doctor.legacy.advice"
	DocMarkOK                Text = "doctor.mark.ok"
	DocMarkWarn              Text = "doctor.mark.warn"
	DocMarkFail              Text = "doctor.mark.fail"
	DocMarkUnknown           Text = "doctor.mark.unknown"
	DocAllGood               Text = "doctor.all_good"
	DocSomeFailed            Text = "doctor.some_failed"

	UninstallKeptArchive Text = "uninstall.kept_archive"
	UninstallBackups     Text = "uninstall.backups"
)

// T formats the text for key. An unknown key comes back as itself, which
// the table test catches.
func T(key Text, args ...any) string {
	k := prefix + string(key)
	if s := current().T(k, args...); s != k {
		return s
	}
	return string(key)
}

// Texts returns the English texts of this package by key (for tests).
func Texts() map[Text]string {
	out := map[Text]string{}
	for k, v := range i18n.Keys("en") {
		if strings.HasPrefix(k, prefix) {
			out[Text(strings.TrimPrefix(k, prefix))] = v
		}
	}
	return out
}

// Error is an error whose message comes from the text table.
type Error struct {
	Key  Text
	Args []any
}

func (e *Error) Error() string { return T(e.Key, e.Args...) }
