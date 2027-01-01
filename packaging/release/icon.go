package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/akavel/rsrc/coff"
	"github.com/akavel/rsrc/ico"

	"halyard/assets"
)

// The icon inside the programs. Windows shows a program's own icon in the
// taskbar, the Start menu, the search and the Task Manager; without one it
// shows a blank page there, whatever icon the window sets for itself. The Go
// linker takes it from a .syso file in the program's folder, which is
// written for the build and removed after it (built files never go into the
// repository).

// iconID is the icon's resource id: the one the window toolkit loads for
// the window itself (Wails, pkg/application/webview_window_windows.go).
const iconID = 3

// sysoName ends in _windows_amd64, so only that build takes it.
const sysoName = "zz_icon_windows_amd64.syso"

type iconEntry struct {
	ico.IconDirEntryCommon
	ID uint16
}

// iconSyso is the logo (assets/halyard.ico, every size) as a COFF object.
func iconSyso() ([]byte, error) {
	icons, err := ico.DecodeHeaders(bytes.NewReader(assets.Icon))
	if err != nil {
		return nil, err
	}
	if len(icons) == 0 {
		return nil, errors.New("assets/halyard.ico holds no icon")
	}
	out := coff.NewRSRC()
	if err := out.Arch("amd64"); err != nil {
		return nil, err
	}
	var group bytes.Buffer
	_ = binary.Write(&group, binary.LittleEndian, ico.ICONDIR{Type: 1, Count: uint16(len(icons))})
	for i, icon := range icons {
		id := uint16(iconID + 1 + i)
		out.AddResource(coff.RT_ICON, id, io.NewSectionReader(bytes.NewReader(assets.Icon), int64(icon.ImageOffset), int64(icon.BytesInRes)))
		_ = binary.Write(&group, binary.LittleEndian, iconEntry{icon.IconDirEntryCommon, id})
	}
	out.AddResource(coff.RT_GROUP_ICON, iconID, bytes.NewReader(group.Bytes()))
	out.Freeze()
	return coffBytes(out)
}

// coffBytes writes the object's parts in the file's order. rsrc's own
// writer walks the struct with reflect, which our code may not use
// (internal/guard).
func coffBytes(c *coff.Coff) ([]byte, error) {
	var buf bytes.Buffer
	var err error
	put := func(v any) {
		if err == nil {
			err = binary.Write(&buf, binary.LittleEndian, v)
		}
	}
	sized := func(s coff.Sizer) {
		r, ok := s.(io.Reader)
		if err != nil {
			return
		}
		if !ok {
			err = errors.New("icon: a part that cannot be read")
			return
		}
		_, err = io.CopyN(&buf, r, s.Size())
	}
	put(c.FileHeader)
	put(c.SectionHeader32)
	var dir func(d *coff.Dir)
	dir = func(d *coff.Dir) {
		put([]uint32{d.Characteristics, d.TimeDateStamp})
		put([]uint16{d.MajorVersion, d.MinorVersion, d.NumberOfNamedEntries, d.NumberOfIdEntries})
		put([]coff.DirEntry(d.DirEntries))
		for i := range d.Dirs {
			dir(&d.Dirs[i])
		}
	}
	dir(c.Dir)
	put(c.DataEntries)
	for _, d := range c.Data {
		sized(d.Data)
		put(d.Padding)
	}
	put(c.Relocations)
	for _, s := range c.Symbols {
		put(s.Name)
		put(s.Value)
		put([]uint16{s.SectionNumber, s.Type})
		put([]uint8{s.StorageClass, s.AuxiliaryCount})
		put(s.Auxiliaries)
	}
	put(c.StringsHeader)
	for _, s := range c.Strings {
		sized(s)
	}
	return buf.Bytes(), err
}

// withIcon writes the icon next to the program's source for one build;
// done removes it.
func withIcon(repo, pkg string) (done func(), err error) {
	b, err := iconSyso()
	if err != nil {
		return nil, fmt.Errorf("icon: %w", err)
	}
	p := filepath.Join(repo, filepath.FromSlash(pkg), sysoName)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return nil, err
	}
	return func() { _ = os.Remove(p) }, nil
}
