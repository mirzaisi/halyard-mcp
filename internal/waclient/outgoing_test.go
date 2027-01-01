package waclient

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The README says Halyard's own code connects only to WhatsApp, and to
// GitHub for the update check that can be switched off. Only these
// packages may import a networking package at all, each for the reason
// given; a new one must be looked at, and the README with it.
func TestOnlyTheWhatsAppClientReachesTheNetwork(t *testing.T) {
	allowed := map[string]string{
		"internal/waclient": "the connection to WhatsApp",
		"internal/ipc":      "the local pipe or unix socket between Halyard's programs",
		"internal/daemon":   "net.Error only, to tell a failed download from a bad chunk",
		"app/window":        "serves the page's files from memory to the window",
		"internal/update":   "halyard-daemon only: the once-a-day release check and the update download, HTTPS to GitHub's hosts only (internal/guard checks the other programs do not link it)",
	}
	root := filepath.Join("..", "..")
	used := map[string]bool{}
	for _, top := range []string{"cmd", "app", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, filepath.Dir(p))
			dir := filepath.ToSlash(rel)
			for _, im := range f.Imports {
				path, _ := strconv.Unquote(im.Path.Value)
				if path != "net" && !strings.HasPrefix(path, "net/http") && path != "net/rpc" && path != "net/smtp" && path != "crypto/tls" &&
					!strings.HasPrefix(path, "golang.org/x/net") && !strings.Contains(path, "websocket") {
					continue
				}
				used[dir] = true
				if allowed[dir] == "" {
					t.Errorf("%s imports %s: which address does it reach?", p, path)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if !used["internal/waclient"] {
		t.Error("the scan found nothing: it no longer looks at the sources")
	}
}
