//go:build windows

package draft

import (
	"io/fs"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// isLink reports symlinks, junctions, mount points and any other reparse
// point. Go reports some as ModeSymlink and others as ModeIrregular; the
// attribute itself is checked too.
func isLink(fi fs.FileInfo) bool {
	if fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular|fs.ModeDevice|fs.ModeNamedPipe|fs.ModeSocket) != 0 {
		return true
	}
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && d.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return true
	}
	return false
}

// hiddenFile reports the hidden or system attribute (folders the search by
// name never enters; names that start with "." are skipped by name).
func hiddenFile(fi fs.FileInfo) bool {
	d, ok := fi.Sys().(*syscall.Win32FileAttributeData)
	return ok && d.FileAttributes&(windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_SYSTEM) != 0
}

// openNoFollow opens path without following a reparse point at the last
// component and returns its hard-link count from the open handle. This is
// the real Windows hard-link check that Gybra's version stubbed out
// (permissions_windows.go: linkCount always returned 1).
func openNoFollow(path string) (*os.File, uint32, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, 0, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, 0, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		windows.CloseHandle(h)
		return nil, 0, err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_DEVICE) != 0 {
		windows.CloseHandle(h)
		return nil, 0, ErrLink
	}
	if t, err := windows.GetFileType(h); err != nil || t != windows.FILE_TYPE_DISK {
		windows.CloseHandle(h)
		return nil, 0, ErrNotRegular
	}
	return os.NewFile(uintptr(h), path), info.NumberOfLinks, nil
}

func defaultRoots() []string {
	var out []string
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_Desktop, windows.FOLDERID_Documents, windows.FOLDERID_Downloads,
		windows.FOLDERID_Pictures, windows.FOLDERID_Videos, windows.FOLDERID_Music} {
		if p, err := windows.KnownFolderPath(id, 0); err == nil && p != "" {
			out = append(out, p)
		}
	}
	return out
}

// finalPath returns the path of the opened file as Windows resolves it
// (every junction, link and mount point followed).
func finalPath(f *os.File) (string, bool, error) {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), 0) // FILE_NAME_NORMALIZED | VOLUME_NAME_DOS (both 0)
	if err != nil {
		return "", false, err
	}
	if int(n) >= len(buf) {
		return "", false, ErrChanged
	}
	p := windows.UTF16ToString(buf[:n])
	if strings.HasPrefix(p, `\\?\UNC\`) {
		return p, true, nil // never equal to a checked path: UNC paths are refused
	}
	return strings.TrimPrefix(p, `\\?\`), true, nil
}

// samePath compares Windows paths (case-insensitive; short names are
// refused before, so a checked path is already in its long form).
func samePath(a, b string) bool { return strings.EqualFold(a, b) }
