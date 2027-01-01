package draft

// Finding a file by its bare name. An AI client sees the name of a file
// the person attached in the chat, but a local server never gets the file
// itself (an AI app hands attachments only to remote connectors). So a name
// alone is looked up in the allowed folders, within small bounds, and every
// match still goes through ReadForDraft.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Bounds of a search: how many folders below an allowed folder, how long,
// how many folder entries in all, and how many matches are returned.
const (
	FindDepth   = 4
	FindTime    = 3 * time.Second
	FindEntries = 200_000
	FindMax     = 10
)

// BareName reports whether file names a file without any folder: no path
// separator, no drive or stream colon, not "." or "..".
func BareName(file string) bool {
	return file != "" && file != "." && file != ".." && !strings.ContainsAny(file, `/\:`) && !filepath.IsAbs(file)
}

// Found is one file that has the name looked for.
type Found struct {
	Path     string
	Modified time.Time
	Size     int64
}

// Find looks for files called exactly name (case-insensitive where the
// system's names are: Windows and macOS) in o.Roots, breadth first, at most
// FindDepth folders below each, for at most FindTime and FindEntries
// entries, and returns at most FindMax matches. It never enters a link,
// junction or other reparse point, a hidden folder (a name that starts with
// "."; on Windows also the hidden or system attribute), a sensitive folder
// (the same names ReadForDraft refuses) or a forbidden folder. complete is
// false when a bound stopped it before it had looked everywhere.
func Find(ctx context.Context, name string, o Options) (found []Found, complete bool) {
	if !BareName(name) || !ValidName(name) {
		return nil, true
	}
	ctx, cancel := context.WithTimeout(ctx, FindTime)
	defer cancel()
	want := lower(name)
	type dir struct {
		path  string
		depth int
	}
	var queue []dir
	seen := map[string]bool{}
	for _, r := range o.Roots {
		if r == "" {
			continue
		}
		r = filepath.Clean(r)
		if !seen[lower(r)] {
			seen[lower(r)] = true
			queue = append(queue, dir{r, 0})
		}
	}
	entries := 0
	for len(queue) > 0 {
		if ctx.Err() != nil || entries >= FindEntries {
			return found, false
		}
		d := queue[0]
		queue = queue[1:]
		list, err := os.ReadDir(d.path)
		if err != nil {
			continue
		}
		for _, e := range list {
			entries++
			if entries > FindEntries {
				return found, false
			}
			n := e.Name()
			p := filepath.Join(d.path, n)
			fi, err := e.Info()
			if err != nil || isLink(fi) {
				continue
			}
			if fi.IsDir() {
				if d.depth < FindDepth && !strings.HasPrefix(n, ".") && !hiddenFile(fi) && !sensitiveDirs[strings.ToLower(n)] && !forbidden(p, o) && !seen[lower(p)] {
					seen[lower(p)] = true
					queue = append(queue, dir{p, d.depth + 1})
				}
				continue
			}
			if fi.Mode().IsRegular() && lower(n) == want {
				found = append(found, Found{Path: p, Modified: fi.ModTime(), Size: fi.Size()})
				if len(found) >= FindMax {
					return found, false
				}
			}
		}
	}
	return found, true
}

func forbidden(p string, o Options) bool {
	for _, f := range o.Forbidden {
		if f != "" && within(p, f) {
			return true
		}
	}
	return false
}
