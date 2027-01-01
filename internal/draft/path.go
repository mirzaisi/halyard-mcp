package draft

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Path errors. Each names the rule that refused the file.
var (
	ErrNotAbsolute  = errors.New("give the file's full path, or only its name without a folder")
	ErrDevicePath   = errors.New("network (UNC), device and \\\\?\\ paths are refused")
	ErrStream       = errors.New("alternate data streams and ':' in paths are refused")
	ErrOutsideRoots = errors.New("only files inside Desktop, Documents, Downloads, Pictures, Videos or Music can be attached")
	ErrSensitive    = errors.New("files in sensitive places (key stores, browser profiles, .ssh, .gnupg, cloud credentials, assistant settings, this tool's data) are never sent")
	ErrLink         = errors.New("links, junctions and other reparse points are refused anywhere in the path")
	ErrHardLink     = errors.New("files with more than one hard link are refused (the same data is reachable from another, possibly sensitive, place)")
	ErrNotRegular   = errors.New("only regular files can be attached")
	ErrChanged      = errors.New("the file changed while it was being checked")
	ErrShortName    = errors.New("short (8.3) names and trailing dots or spaces in paths are refused; use the full file name")
)

// sensitiveDirs are path components that are refused anywhere in the path
// (compared case-insensitively).
var sensitiveDirs = map[string]bool{
	".ssh": true, ".gnupg": true, ".gpg": true, ".aws": true, ".azure": true, ".kube": true, ".docker": true,
	".gcloud": true, "gcloud": true, ".config": true, ".password-store": true, ".local": true,
	".claude": true, ".codex": true, ".cursor": true, ".gemini": true, ".continue": true, ".aider": true, ".vscode": true,
	"appdata": true, "application data": true, ".mozilla": true, "library": true,
	"keychains": true, "credentials": true, "protect": true, "vault": true,
}

// sensitiveExt are refused whatever the folder.
var sensitiveExt = map[string]bool{
	".pem": true, ".key": true, ".p12": true, ".pfx": true, ".kdbx": true, ".ppk": true, ".jks": true,
	".keystore": true, ".ovpn": true, ".gpg": true, ".age": true,
}

var (
	shortName   = regexp.MustCompile(`~[0-9]`)
	deviceNames = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9¹²³]|lpt[0-9¹²³]|conin\$|conout\$)(\..*)?$`)
)

// Options are the folders a draft may take files from, and the folders it
// never may (this tool's own install and data).
type Options struct {
	Roots     []string
	Forbidden []string
	// Unchecked lists folders whose own path is not checked for sensitive
	// folder names when the person picks a file inside them in the
	// system's dialog (ReadPicked). Halyard leaves it empty; tests name
	// their temporary folder, which lies in AppData on Windows.
	Unchecked []string
}

// DefaultRoots returns the user's Desktop, Documents, Downloads, Pictures,
// Videos and Music folders (the real locations on Windows, which may be
// redirected, e.g. to OneDrive).
func DefaultRoots() []string { return defaultRoots() }

// ReadForDraft checks path and returns its plain name and bytes.
func ReadForDraft(path string, o Options) (string, []byte, error) {
	return read(path, o, false)
}

// ReadPicked is ReadForDraft for a file the person chose in the system's
// own file dialog. The allowed-folders rule does not apply (the person chose
// the folder); every other rule does: sensitive folder names anywhere in the
// path, sensitive extensions, this tool's own folders, links and reparse
// points, hard links, UNC and device paths, streams, short names, non-regular
// files, the size limit and obvious secrets. Types are checked by Freeze, as
// for every draft.
func ReadPicked(path string, o Options) (string, []byte, error) {
	return read(path, o, true)
}

func read(path string, o Options, picked bool) (string, []byte, error) {
	clean, err := checkPath(path, o, picked)
	if err != nil {
		return "", nil, err
	}
	name := filepath.Base(clean)
	if !ValidName(name) {
		return "", nil, ErrBadName
	}
	if err := RejectObviousSecrets(name, nil); err != nil {
		return "", nil, err
	}
	data, err := readChecked(clean)
	if err != nil {
		return "", nil, err
	}
	if err := RejectObviousSecrets(name, data); err != nil {
		return "", nil, err
	}
	return name, data, nil
}

func lower(s string) string {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(s)
	}
	return s
}

// within reports whether p is root or inside it (same case rules as the OS).
func within(p, root string) bool {
	root = filepath.Clean(root)
	lp, lr := lower(p), lower(root)
	if lp == lr {
		return true
	}
	if !strings.HasSuffix(lr, string(filepath.Separator)) {
		lr += string(filepath.Separator)
	}
	return strings.HasPrefix(lp, lr)
}

// checkPath applies every rule that needs only the path and the metadata of
// its components. It returns the cleaned path. picked: the person chose the
// file in the system's dialog, so it need not be inside an allowed folder,
// and sensitive folder names count anywhere in the path.
func checkPath(path string, o Options, picked bool) (string, error) {
	if path == "" || strings.ContainsRune(path, 0) {
		return "", ErrNotAbsolute
	}
	if strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, `//`) || strings.HasPrefix(path, `\??\`) || strings.HasPrefix(path, `/??/`) {
		return "", ErrDevicePath
	}
	if !filepath.IsAbs(path) {
		return "", ErrNotAbsolute
	}
	clean := filepath.Clean(path)
	if runtime.GOOS == "windows" {
		if len(clean) < 3 || clean[1] != ':' || strings.Contains(clean[2:], ":") {
			return "", ErrStream
		}
	}
	vol := filepath.VolumeName(clean)
	parts := strings.Split(strings.TrimPrefix(clean[len(vol):], string(filepath.Separator)), string(filepath.Separator))
	for _, c := range parts {
		if runtime.GOOS == "windows" {
			if deviceNames.MatchString(c) {
				return "", ErrDevicePath
			}
			if shortName.MatchString(c) || strings.HasSuffix(c, ".") || strings.HasSuffix(c, " ") {
				return "", ErrShortName
			}
		}
	}
	if sensitiveExt[strings.ToLower(filepath.Ext(clean))] {
		return "", ErrSensitive
	}
	for _, f := range o.Forbidden {
		if f != "" && within(clean, f) {
			return "", ErrSensitive
		}
	}
	relParts := parts
	if picked {
		for _, u := range o.Unchecked {
			if u != "" && within(clean, u) && lower(filepath.Clean(u)) != lower(clean) {
				if rel, err := filepath.Rel(filepath.Clean(u), clean); err == nil {
					relParts = strings.Split(rel, string(filepath.Separator))
				}
				break
			}
		}
	} else {
		var root string
		for _, r := range o.Roots {
			if r != "" && within(clean, r) && lower(filepath.Clean(r)) != lower(clean) {
				root = filepath.Clean(r)
				break
			}
		}
		if root == "" {
			return "", ErrOutsideRoots
		}
		// sensitive folder names count below the allowed folder (the folder's
		// own location is the user's choice, e.g. a redirected Documents)
		rel, err := filepath.Rel(root, clean)
		if err != nil {
			return "", ErrOutsideRoots
		}
		relParts = strings.Split(rel, string(filepath.Separator))
	}
	for _, c := range relParts[:len(relParts)-1] {
		if c == ".." {
			return "", ErrOutsideRoots
		}
		if sensitiveDirs[strings.ToLower(c)] {
			return "", ErrSensitive
		}
	}
	// every component from the volume down to the file itself, including
	// the allowed folder's own path, must be a plain directory or file
	cur := vol + string(filepath.Separator)
	for _, c := range parts {
		cur = filepath.Join(cur, c)
		fi, err := os.Lstat(cur)
		if err != nil {
			return "", fmt.Errorf("cannot read %s: %w", filepath.Base(cur), errors.Unwrap(err))
		}
		if isLink(fi) {
			return "", ErrLink
		}
	}
	return clean, nil
}

// testHookBeforeOpen runs between the checks and the open (tests only).
var testHookBeforeOpen func(path string)

// readChecked opens the file without following a final reparse point,
// checks it is the same regular, singly linked file that was inspected, and
// reads at most MaxFileBytes.
func readChecked(path string) ([]byte, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	if before.Size() > MaxFileBytes {
		return nil, ErrTooLarge
	}
	if testHookBeforeOpen != nil {
		testHookBeforeOpen(path)
	}
	f, links, err := openNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if links != 1 {
		return nil, ErrHardLink
	}
	// A directory on the way may have been swapped for a junction or link
	// between the checks above and the open: the path of the
	// file actually opened must be the path that was checked.
	if fp, known, err := finalPath(f); err != nil {
		return nil, ErrChanged
	} else if known && !samePath(fp, path) {
		return nil, ErrChanged
	}
	after, err := f.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		return nil, ErrChanged
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxFileBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}
