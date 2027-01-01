//go:build !windows

package draft

import (
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// hiddenFile: on these systems a hidden folder is one whose name starts
// with ".", which the search by name skips by name.
func hiddenFile(fs.FileInfo) bool { return false }

func isLink(fi fs.FileInfo) bool {
	return fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular|fs.ModeDevice|fs.ModeNamedPipe|fs.ModeSocket|fs.ModeCharDevice) != 0
}

// openNoFollow opens path with O_NOFOLLOW (a symlink swapped in after the
// check fails) and O_NONBLOCK (a FIFO swapped in does not block), and returns
// the hard-link count of the opened file (from Gybra's permissions_unix.go).
func openNoFollow(path string) (*os.File, uint32, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		f.Close()
		return nil, 0, ErrNotRegular
	}
	return f, uint32(st.Nlink), nil
}

func defaultRoots() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	var out []string
	for _, n := range []string{"Desktop", "Documents", "Downloads", "Pictures", "Videos", "Music", "Movies"} {
		out = append(out, filepath.Join(home, n))
	}
	return out
}

// finalPath returns the path of the opened file where the system tells it
// (Linux /proc); elsewhere it is not known, and O_NOFOLLOW plus the
// component checks remain.
func finalPath(f *os.File) (string, bool, error) {
	p, err := os.Readlink(filepath.Join("/proc/self/fd", strconv.Itoa(int(f.Fd()))))
	if err != nil {
		return "", false, nil
	}
	return p, true, nil
}

func samePath(a, b string) bool { return a == b }
