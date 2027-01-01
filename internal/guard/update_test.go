package guard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The update check (internal/update) is the one part of Halyard's own code
// besides the WhatsApp client that reaches the network. Only the
// background program may link it: the AI's program (halyard-mcp) and the
// window (halyard) stay without it, so neither can ask GitHub or start a
// setup. internal/waclient's TestOnlyTheWhatsAppClientReachesTheNetwork
// names the packages that may use the network at all.
const updatePkg = "halyard/internal/update"

func TestOnlyTheDaemonLinksTheUpdater(t *testing.T) {
	root := moduleRoot(t)
	for _, c := range []struct {
		pkg  string
		want bool
	}{
		{"./cmd/halyard-daemon", true},
		{"./cmd/halyard-mcp", false},
		{"./app/window", false},
	} {
		cmd := exec.Command("go", "list", "-deps", c.pkg)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list %s: %v", c.pkg, err)
		}
		has := false
		for _, l := range strings.Split(string(out), "\n") {
			if strings.TrimSpace(l) == updatePkg {
				has = true
			}
		}
		if has != c.want {
			t.Errorf("%s links %s: %v, want %v", c.pkg, updatePkg, has, c.want)
		}
	}
}

// No MCP tool can start or approve an update: the code of halyard-mcp and
// of the tool definitions never names an update pipe method.
func TestTheAIHasNoUpdateMethod(t *testing.T) {
	root := moduleRoot(t)
	seen := 0
	for _, dir := range []string{"cmd/halyard-mcp", "internal/tools", "internal/card"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), p, nil, 0)
			if err != nil {
				return err
			}
			seen++
			for _, im := range f.Imports {
				if v, _ := strconv.Unquote(im.Path.Value); v == updatePkg {
					t.Errorf("%s imports %s", p, updatePkg)
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if v, err := strconv.Unquote(lit.Value); err == nil && strings.HasPrefix(v, "update.") {
						t.Errorf("%s names the pipe method %q", p, v)
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen == 0 {
		t.Fatal("no source was looked at")
	}
}
