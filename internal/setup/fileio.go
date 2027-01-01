package setup

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// maxConfigSize caps how much of a client config is read. Claude Code's
// ~/.claude.json grows with history; 16 MB is far above anything seen.
const maxConfigSize = 16 << 20

// errChanged means the file changed between reading and replacing it; the
// caller reads it again.
var errChanged = errors.New("file changed while it was being edited")

// resolveTarget follows a symbolic link to the file it points at, so a
// config kept in a dotfiles folder is edited in place instead of being
// replaced by a plain file. A missing file resolves to itself.
func resolveTarget(path string) (string, error) {
	real, err := filepath.EvalSymlinks(path)
	if err == nil {
		return real, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		if _, lerr := os.Lstat(path); lerr == nil {
			// A link whose target is missing: refuse rather than guess.
			return "", &Error{Key: ErrDanglingLink, Args: []any{path}}
		}
		return path, nil
	}
	return "", err
}

// readConfig reads a config file. A missing file is not an error.
func readConfig(path string) (data []byte, mode fs.FileMode, exists bool, err error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0o600, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, 0, false, err
	}
	if !st.Mode().IsRegular() {
		return nil, 0, false, &Error{Key: ErrNotRegular, Args: []any{path}}
	}
	data, err = io.ReadAll(io.LimitReader(f, maxConfigSize+1))
	if err != nil {
		return nil, 0, false, err
	}
	if len(data) > maxConfigSize {
		return nil, 0, false, &Error{Key: ErrTooBig, Args: []any{path}}
	}
	return data, st.Mode().Perm(), true, nil
}

// KeepBackups is how many Halyard backups of one client config are kept;
// older ones are removed after each change, because they may hold the
// client's own tokens.
const KeepBackups = 3

const backupInfix = ".halyard-backup-"

// backupSuffix is the part after the infix: a UTC time and an optional
// counter for copies made in the same second.
var backupSuffix = regexp.MustCompile(`^(\d{8}T\d{6}Z)(?:-(\d{1,3}))?$`)

// writeBackup stores the old content next to the file before it changes.
// The copy holds whatever the original held (possibly tokens), so it is
// never printed. It is created 0600; on Windows that mode means little and
// the copy gets the folder's access rules, the same as the original.
func writeBackup(path string, old []byte, now time.Time) (string, error) {
	base := path + backupInfix + now.UTC().Format("20060102T150405Z")
	for i := 0; i < 100; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := f.Write(old); err != nil {
			f.Close()
			os.Remove(name)
			return "", err
		}
		if err := f.Sync(); err != nil {
			f.Close()
			os.Remove(name)
			return "", err
		}
		return name, f.Close()
	}
	return "", &Error{Key: ErrBackupFailed, Args: []any{path}}
}

// Backups lists Halyard's backups of the config at path, oldest first. Only
// regular files whose name is exactly path + ".halyard-backup-<time>[-n]"
// count; links and anything else are left out.
func Backups(path string) []string {
	dir, base := filepath.Split(path)
	if dir == "" {
		dir = "."
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type found struct {
		name string
		at   string
		n    int
	}
	var out []found
	for _, en := range entries {
		rest, ok := strings.CutPrefix(en.Name(), base+backupInfix)
		if !ok || !en.Type().IsRegular() {
			continue
		}
		m := backupSuffix.FindStringSubmatch(rest)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		out = append(out, found{filepath.Join(dir, en.Name()), m[1], n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].at != out[j].at {
			return out[i].at < out[j].at
		}
		return out[i].n < out[j].n
	})
	names := make([]string, len(out))
	for i, f := range out {
		names[i] = f.name
	}
	return names
}

// pruneBackups removes all but the newest keep backups of path. A copy that
// cannot be removed stays; the change itself already succeeded.
func pruneBackups(path string, keep int) {
	b := Backups(path)
	for len(b) > keep {
		_ = os.Remove(b[0])
		b = b[1:]
	}
}

// RemoveBackups deletes the given backups, for the uninstall step the person
// chose. Each name must still be a Halyard backup of a config Halyard knows
// (a name Backups lists for one of paths), so nothing else can be removed
// through it. It returns the ones it removed.
func RemoveBackups(paths, names []string) ([]string, error) {
	known := map[string]bool{}
	for _, p := range paths {
		for _, b := range Backups(p) {
			known[filepath.Clean(b)] = true
		}
	}
	var removed []string
	for _, n := range names {
		n = filepath.Clean(n)
		if !known[n] {
			return removed, &Error{Key: ErrNotBackup, Args: []any{n}}
		}
		if err := os.Remove(n); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return removed, err
		}
		removed = append(removed, n)
	}
	return removed, nil
}

// writeAtomic replaces path with data through a temporary file in the same
// folder and a rename, so a reader sees either the old or the new file.
// When expect is not nil the current content must still equal it (or the
// file must still be missing when expectMissing), else errChanged.
func writeAtomic(path string, data []byte, perm fs.FileMode, expect []byte, expectMissing bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".halyard-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	cur, _, exists, err := readConfig(path)
	if err != nil {
		return err
	}
	if expectMissing && exists || !expectMissing && (!exists || !bytes.Equal(cur, expect)) {
		return errChanged
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	ok = true
	return nil
}
