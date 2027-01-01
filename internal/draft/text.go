package draft

import (
	"errors"

	"halyard/internal/i18n"
)

// errKeys are the texts (locales/go, "file.err.*") of the refusals the
// assistant can get for a file. The errors themselves stay as they are:
// callers compare them with errors.Is.
var errKeys = []struct {
	err  error
	key  string
	args []any
}{
	{ErrSecret, "file.err.secret", nil},
	{ErrUnsupported, "file.err.unsupported", nil},
	{ErrTooLarge, "file.err.too_large", []any{MaxFileBytes >> 20}},
	{ErrBadName, "file.err.bad_name", nil},
	{ErrMacro, "file.err.macro", nil},
	{ErrBadAudio, "file.err.bad_audio", nil},
	{ErrNotAbsolute, "file.err.not_absolute", nil},
	{ErrDevicePath, "file.err.device_path", nil},
	{ErrStream, "file.err.stream", nil},
	{ErrOutsideRoots, "file.err.outside_roots", nil},
	{ErrSensitive, "file.err.sensitive", nil},
	{ErrLink, "file.err.link", nil},
	{ErrHardLink, "file.err.hard_link", nil},
	{ErrNotRegular, "file.err.not_regular", nil},
	{ErrChanged, "file.err.changed", nil},
	{ErrShortName, "file.err.short_name", nil},
}

// Message returns err in l's language when it is one of this package's
// refusals, and false otherwise.
func Message(l i18n.L, err error) (string, bool) {
	for _, e := range errKeys {
		if errors.Is(err, e.err) {
			return l.T(e.key, e.args...), true
		}
	}
	return "", false
}
