package setup

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// claudeDesktopWindows finds Claude Desktop's config on Windows. Its place
// depends on the version: newer ones keep it in
// %LOCALAPPDATA%\Claude-Data\claude_<package id>, the Microsoft Store build in
// its package folder, the older installer in %APPDATA%\Claude. The first file
// that exists, in this order, is the one in use: a file left behind in an old
// place must not win. Without any file, the first folder that exists counts.
func claudeDesktopWindows(e Env) string {
	const file = "claude_desktop_config.json"
	var places []string
	if filepath.IsAbs(e.LocalAppData) {
		data := filepath.Join(e.LocalAppData, "Claude-Data")
		for _, d := range claudeFolders(data, file) {
			places = append(places, filepath.Join(data, d, file))
		}
		packages := filepath.Join(e.LocalAppData, "Packages")
		inPackage := filepath.Join("LocalCache", "Roaming", "Claude", file)
		for _, d := range claudeFolders(packages, inPackage) {
			places = append(places, filepath.Join(packages, d, inPackage))
		}
	}
	places = append(places, filepath.Join(e.AppData, "Claude", file))
	for _, p := range places {
		if filepath.IsAbs(p) && exists(p) {
			return p
		}
	}
	for _, p := range places {
		if filepath.IsAbs(p) && exists(filepath.Dir(p)) {
			return p
		}
	}
	return places[len(places)-1]
}

// claudeFolders lists the claude_* folders in dir, the one whose file (a path
// inside the folder) was changed last first.
func claudeFolders(dir, file string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	changed := map[string]time.Time{}
	var names []string
	for _, d := range entries {
		if !d.IsDir() || !strings.HasPrefix(strings.ToLower(d.Name()), "claude_") {
			continue
		}
		names = append(names, d.Name())
		if st, err := os.Stat(filepath.Join(dir, d.Name(), file)); err == nil {
			changed[d.Name()] = st.ModTime()
		}
	}
	sort.SliceStable(names, func(i, j int) bool { return changed[names[i]].After(changed[names[j]]) })
	return names
}
