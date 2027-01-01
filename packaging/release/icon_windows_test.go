package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// Each program holds the logo as its own icon, in every size, under the id
// the window toolkit loads: Windows shows that one in the taskbar, the Start
// menu and the search. The .syso written for the build is gone after it.
func TestProgramsHaveTheIcon(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range programs {
		out := filepath.Join(t.TempDir(), p.name+".exe")
		if err := goBuild(repo, out, p, "0.0.0-icontest"); err != nil {
			t.Fatal(err)
		}
		if left, _ := filepath.Glob(filepath.Join(repo, filepath.FromSlash(p.pkg), "*.syso")); len(left) != 0 {
			t.Fatalf("left in the source: %v", left)
		}
		mod, err := windows.LoadLibraryEx(out, 0, windows.LOAD_LIBRARY_AS_DATAFILE)
		if err != nil {
			t.Fatal(err)
		}
		res, err := windows.FindResource(mod, windows.ResourceID(iconID), windows.RT_GROUP_ICON)
		var group []byte
		if err == nil {
			group, err = windows.LoadResourceData(mod, res)
		}
		if err != nil || len(group) != 6+7*14 || group[4] != 7 {
			t.Fatalf("%s: icon group %d bytes, %v", p.name, len(group), err)
		}
		_ = windows.FreeLibrary(mod)
	}
	b, err := os.ReadFile(filepath.Join(repo, ".gitignore"))
	if err != nil || !strings.Contains(string(b), "*.syso") {
		t.Error("*.syso is not ignored")
	}
}
