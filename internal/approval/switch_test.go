package approval

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"halyard/internal/config"
)

// No environment variable, flag or config key can change what the verifier
// accepts: the approval and draft packages read none of them, and the config
// file refuses any key about sending or approval.
func TestNoSwitchesAroundApproval(t *testing.T) {
	for _, dir := range []string{".", filepath.Join("..", "draft"), filepath.Join("..", "policy"), filepath.Join("..", "policy", "rule")} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			fset := token.NewFileSet()
			af, err := parser.ParseFile(fset, f, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range af.Imports {
				if imp.Path.Value == `"flag"` {
					t.Errorf("%s imports flag", f)
				}
			}
			ast.Inspect(af, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "os" {
						switch sel.Sel.Name {
						case "Getenv", "LookupEnv", "Environ", "ExpandEnv", "Args":
							t.Errorf("%s: os.%s", fset.Position(sel.Pos()), sel.Sel.Name)
						}
					}
				}
				return true
			})
		}
	}
	for _, js := range []string{`{"send":{"enabled":true}}`, `{"approval":{"skip":true}}`, `{"sending":true}`, `{"approve_all":true}`,
		`{"read_policy":{"mode":"allowlist","auto_approve":true}}`, `{"trusted_recipients":["15550101"]}`,
		`{"read_policy":{"mode":"allowlist","apply":true}}`, `{"read_policy":{"paused":false}}`, `{"reading":{"paused":false}}`,
		`{"resume_reading":true}`, `{"policy":{"allow":["15550101"]}}`, `{"read_policy_signed":true}`} {
		if _, err := config.Parse([]byte(js)); err == nil {
			t.Errorf("config accepted %s", js)
		}
	}
}
