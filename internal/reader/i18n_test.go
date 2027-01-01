package reader

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"halyard/internal/i18n"
)

// keys returns every literal key passed to a T(...) call in this package,
// plus the label tables that are passed through T indirectly.
func keys(t *testing.T) []string {
	t.Helper()
	files, _ := filepath.Glob("*.go")
	set := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(af, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "T" {
				return true
			}
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				s, _ := strconv.Unquote(lit.Value)
				set[s] = true
			}
			return true
		})
	}
	for _, v := range kindLabels {
		set[v] = true
	}
	for _, v := range stateText {
		set[v] = true
	}
	var out []string
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Every key the reader uses has an English text and a usable text (not
// empty, same verbs) in every language file.
func TestEveryLanguageHasEveryKey(t *testing.T) {
	en := i18n.Keys("en")
	used := keys(t)
	if len(used) < 150 {
		t.Fatalf("only %d keys found; the scan of T(...) calls is broken", len(used))
	}
	for _, k := range used {
		if _, ok := en[k]; !ok {
			t.Errorf("key %q has no English text", k)
		}
	}
	for _, lang := range i18n.Languages() {
		tab := i18n.Keys(lang)
		var missing []string
		for _, k := range used {
			if _, ok := tab[k]; !ok {
				missing = append(missing, fmt.Sprintf("%q", k))
			}
		}
		if len(missing) > 0 {
			t.Errorf("%s: %d keys have no usable text:\n%s", lang, len(missing), strings.Join(missing, "\n"))
		}
	}
}

func TestTurkishOutput(t *testing.T) {
	g := newRig(t, `{"language":"tr","read_policy":{"allow":["15550101"]}}`)
	r := g.call(t, "wa_read", map[string]any{"chat": "15550101", "limit": 3})
	if !strings.Contains(r.Text, "Sohbet") || !strings.Contains(r.Text, "Sayfalama") || !strings.Contains(r.Text, "sesli mesaj") {
		t.Fatalf("not Turkish:\n%s", r.Text)
	}
}
