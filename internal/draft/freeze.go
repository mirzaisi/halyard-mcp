// Package draft prepares the file of a message draft. ReadForDraft runs in
// halyard-mcp with the user's own rights: it refuses links, reparse points,
// hard-linked files, UNC and device paths, alternate data streams, non-regular
// files, anything outside the allowed folders, and sensitive places or names
// even inside them. Freeze runs in the daemon on the bytes it received and
// fixes what will be hashed, shown and sent.
//
// Parts adapted from Gybra/whatsapp-mcp at commit
// 6589b457981f6358adc256332fa877915bd14a23 (whatsapp-bridge/media.go:
// sendableTypes, RejectObviousSecrets, the regular-file and same-file checks
// of readOutboxFile). Copyright (c) 2025 Luke Harries, Copyright (c) 2026
// Oreste Acacia. MIT License; full text in THIRD_PARTY_NOTICES.md.
package draft

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxFileBytes caps one attachment (the frozen copy is held in memory).
const MaxFileBytes = 16 << 20

// Errors shown to the assistant. They name the rule, never file contents.
var (
	ErrSecret      = errors.New("this file looks like a credential or private key and is never sent")
	ErrUnsupported = errors.New("only JPEG, PNG, GIF, WebP, MP4, PDF, UTF-8 text and CSV, Ogg/Opus voice, MP3 and M4A audio, Word, Excel and PowerPoint (.docx, .xlsx, .pptx) and ZIP files can be attached, and the extension must match the content")
	ErrTooLarge    = fmt.Errorf("attachments are limited to %d MiB", MaxFileBytes>>20)
	ErrBadName     = errors.New("the file name is not acceptable (empty, too long, hidden, or with control or path characters)")
)

type sendableType struct {
	extensions []string
	mime       string
	// matches reports whether the content is of this type; an error refuses
	// the file outright (a macro, a key inside an archive, damaged audio).
	matches func([]byte) (bool, error)
}

func is(f func([]byte) bool) func([]byte) (bool, error) {
	return func(b []byte) (bool, error) { return f(b), nil }
}

func plainText(b []byte) bool { return utf8.Valid(b) && !bytes.ContainsRune(b, 0) }

// audioOf accepts a file of an audio type whose length can be read.
func audioOf(mime string) func([]byte) (bool, error) {
	return func(b []byte) (bool, error) {
		if _, err := Audio(mime, b); err != nil {
			return false, err
		}
		return true, nil
	}
}

func officeOf(mime string) func([]byte) (bool, error) {
	return func(b []byte) (bool, error) { return checkOffice(mime, b) }
}

// sendableTypes: the extension and the content must agree (from Gybra,
// without the voice conversion, which needs ffmpeg: voice messages must
// already be Ogg/Opus).
var sendableTypes = []sendableType{
	{[]string{".jpg", ".jpeg"}, "image/jpeg", is(func(b []byte) bool { return bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}) })},
	{[]string{".png"}, "image/png", is(func(b []byte) bool { return bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) })},
	{[]string{".gif"}, "image/gif", is(func(b []byte) bool {
		return bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a"))
	})},
	{[]string{".webp"}, "image/webp", is(func(b []byte) bool { return len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP" })},
	{[]string{".mp4"}, "video/mp4", is(func(b []byte) bool { return len(b) >= 12 && string(b[4:8]) == "ftyp" })},
	{[]string{".pdf"}, "application/pdf", is(func(b []byte) bool { return bytes.HasPrefix(b, []byte("%PDF-")) })},
	{[]string{".txt"}, "text/plain", is(plainText)},
	{[]string{".csv"}, MIMECSV, is(plainText)},
	{[]string{".ogg", ".opus"}, MIMEVoice, func(b []byte) (bool, error) {
		if !bytes.HasPrefix(b, []byte("OggS")) {
			return false, nil
		}
		return audioOf(MIMEVoice)(b)
	}},
	{[]string{".mp3"}, MIMEMP3, func(b []byte) (bool, error) {
		if !bytes.HasPrefix(b, []byte("ID3")) && (len(b) < 2 || b[0] != 0xff || b[1]&0xe0 != 0xe0) {
			return false, nil
		}
		return audioOf(MIMEMP3)(b)
	}},
	{[]string{".m4a"}, MIMEM4A, func(b []byte) (bool, error) {
		if len(b) < 12 || string(b[4:8]) != "ftyp" {
			return false, nil
		}
		return audioOf(MIMEM4A)(b)
	}},
	{[]string{".docx"}, MIMEDocx, officeOf(MIMEDocx)},
	{[]string{".xlsx"}, MIMEXlsx, officeOf(MIMEXlsx)},
	{[]string{".pptx"}, MIMEPptx, officeOf(MIMEPptx)},
	{[]string{".zip"}, MIMEZip, checkZip},
}

var (
	secretNames      = []string{".env", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "auth.json", "credentials.json", ".npmrc", ".pypirc", ".netrc", "_netrc", ".git-credentials"}
	privateKeyHeader = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
)

// RejectObviousSecrets refuses well-known credential files and PEM private
// keys. It is a guard against obvious mistakes, not a secret scanner: the
// person's review of the draft is what matters.
func RejectObviousSecrets(filename string, data []byte) error {
	if secretName(filepath.Base(filename)) || privateKeyHeader.Match(data) {
		return ErrSecret
	}
	return nil
}

// secretName reports a well-known credential file name.
func secretName(base string) bool {
	base = strings.ToLower(base)
	return slices.Contains(secretNames, base) || strings.HasPrefix(base, ".env.")
}

// ValidName accepts a plain file name (no path, no control characters, not
// hidden, at most 128 bytes).
func ValidName(name string) bool {
	if name == "" || len(name) > 128 || !utf8.ValidString(name) || strings.HasPrefix(name, ".") || strings.TrimSpace(name) != name {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return HiddenRune(r) || r == '/' || r == '\\' || r == ':'
	})
}

// HiddenRune reports control, format (invisible and direction-changing),
// line and paragraph separator, filler, variation selector and tag
// characters that would let a name or text look like something else, for
// example "report<U+202E>gpj.pdf" shown as a .jpg. It is the one rule for
// Go (approval.Visible, file names, paths); the app's core.js uses the same
// table, checked by TestHiddenTableMatchesApp and app/ui/tools/check.js.
func HiddenRune(r rune) bool {
	switch {
	case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
		return true
	case unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp):
		return true
	case hiddenFillers[r]:
		return true
	case r >= 0x180b && r <= 0x180f, r >= 0xfe00 && r <= 0xfe0f, r >= 0xe0000 && r <= 0xe0fff, r >= 0xfff0 && r <= 0xfffb:
		return true
	}
	return false
}

// hiddenFillers look like nothing or like a space without being one.
var hiddenFillers = map[rune]bool{
	0x034f: true, // combining grapheme joiner
	0x115f: true, 0x1160: true, 0x3164: true, 0xffa0: true, // Hangul fillers
	0x17b4: true, 0x17b5: true, // Khmer inherent vowels
	0x2800: true, // Braille pattern blank
}

// ValidPath accepts the path a draft's file was read from, for display: valid
// UTF-8, at most 1024 bytes, no hidden characters, and ending in name.
func ValidPath(path, name string) bool {
	if path == "" || len(path) > 1024 || !utf8.ValidString(path) || strings.ContainsFunc(path, HiddenRune) {
		return false
	}
	base := path[strings.LastIndexAny(path, `/\`)+1:]
	return base == name
}

// Frozen is the exact attachment of a draft.
type Frozen struct {
	Name, MIME string
	Data       []byte
	SHA256     string // hex
}

// Freeze validates name and bytes and returns what will be signed and sent.
func Freeze(name string, data []byte) (*Frozen, error) {
	if !ValidName(name) {
		return nil, ErrBadName
	}
	if len(data) > MaxFileBytes {
		return nil, ErrTooLarge
	}
	if len(data) == 0 {
		return nil, ErrUnsupported
	}
	if err := RejectObviousSecrets(name, data); err != nil {
		return nil, err
	}
	ext := strings.ToLower(filepath.Ext(name))
	for _, t := range sendableTypes {
		if !slices.Contains(t.extensions, ext) {
			continue
		}
		ok, err := t.matches(data)
		if err != nil {
			return nil, err
		}
		if ok {
			sum := sha256.Sum256(data)
			return &Frozen{Name: name, MIME: t.mime, Data: bytes.Clone(data), SHA256: hex.EncodeToString(sum[:])}, nil
		}
	}
	return nil, ErrUnsupported
}
