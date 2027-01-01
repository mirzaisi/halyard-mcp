package guard

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

type listed struct {
	ImportPath     string
	Dir            string
	Export         string
	GoFiles        []string
	IgnoredGoFiles []string
	// Files the type check cannot see. Our module may have none of them
	// (an assembly file could jump to a library symbol).
	CgoFiles, CFiles, CXXFiles, MFiles, HFiles, FFiles, SFiles, SwigFiles, SwigCXXFiles, SysoFiles []string
	Standard                                                                                       bool
	Module                                                                                         *struct{ Path string }
	Error                                                                                          *struct{ Err string }
	Incomplete                                                                                     bool // this package or a dependency cannot be listed
	Deps                                                                                           []string
}

// cannotBuild: the package, or a package it depends on, did not compile for
// this target (a compile error, like the toolkit's cgo guard, leaves no
// export data but does not mark the packages above it).
func cannotBuild(all map[string]*listed, p *listed) bool {
	if p.Error != nil || p.Incomplete {
		return true
	}
	for _, d := range p.Deps {
		if d == "unsafe" || d == "C" {
			continue
		}
		if dp := all[d]; dp == nil || dp.Export == "" || dp.Error != nil {
			return true
		}
	}
	return p.Export == ""
}

// target is one release build: GOOS, GOARCH and build tags, all with
// CGO_ENABLED=0 (AGENTS.md). The guard checks our packages for each, so a
// file only another system or a tag compiles is never skipped.
type target struct{ goos, goarch, tags string }

func (t target) String() string { return t.goos + "/" + t.goarch + " tags=" + t.tags }

// releaseTargets: windows/amd64, linux/amd64 and darwin/arm64, each with and
// without the window's `production` and `purego` tags.
var releaseTargets = func() []target {
	var out []target
	for _, os := range [][2]string{{"windows", "amd64"}, {"linux", "amd64"}, {"darwin", "arm64"}} {
		for _, tags := range []string{"", "production", "purego", "production,purego"} {
			out = append(out, target{os[0], os[1], tags})
		}
	}
	return out
}()

var hostTarget = target{"windows", "amd64", ""}

var (
	listMu sync.Mutex
	lists  = map[target]map[string]*listed{}
)

// listTarget runs `go list -e -export -deps` once per target for the whole
// module (and the whatsmeow packages the corpus needs). -e keeps packages
// that cannot build for a target (the window without purego off Windows
// needs cgo): they are reported with Error and cannot be linked either.
func listTarget(t *testing.T, tg target) map[string]*listed {
	t.Helper()
	listMu.Lock()
	defer listMu.Unlock()
	if l := lists[tg]; l != nil {
		return l
	}
	l := goList(t, tg, "")
	lists[tg] = l
	return l
}

// goList lists the module for one target; overlay, when set, is a
// `go list -overlay` file that adds probe files without writing them into
// the repository.
func goList(t *testing.T, tg target, overlay string) map[string]*listed {
	t.Helper()
	args := []string{"list", "-e", "-export", "-deps", "-json"}
	if overlay != "" {
		args = append(args, "-overlay", overlay)
	}
	if tg.tags != "" {
		args = append(args, "-tags", tg.tags)
	}
	args = append(args, "halyard/...", "go.mau.fi/whatsmeow/store/sqlstore", "reflect")
	cmd := exec.Command("go", args...)
	cmd.Dir = moduleRoot(t)
	cmd.Env = append(os.Environ(), "GOOS="+tg.goos, "GOARCH="+tg.goarch, "CGO_ENABLED=0", "GOFLAGS=-p=2")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Log(errb.String())
		t.Fatalf("go list %s: %v", tg, err)
	}
	l := map[string]*listed{}
	dec := json.NewDecoder(&out)
	for {
		var p listed
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("go list %s: %v", tg, err)
		}
		l[p.ImportPath] = &p
	}
	return l
}

// checkPackage type-checks one listed package for its target and returns
// the guard's findings.
func checkPackage(t *testing.T, tg target, all map[string]*listed, path string, overlay map[string]string) []string {
	t.Helper()
	p := all[path]
	if p == nil {
		t.Fatalf("%s: %s not listed", tg, path)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, f := range p.GoFiles {
		name := filepath.Join(p.Dir, f)
		var src any
		if repl, ok := overlay[name]; ok {
			b, err := os.ReadFile(repl)
			if err != nil {
				t.Fatal(err)
			}
			src = b
		}
		af, err := parser.ParseFile(fset, name, src, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, af)
	}
	if len(files) == 0 {
		return nil
	}
	info := typeCheckFor(t, tg, all, path, fset, files)
	return Check(fset, path, files, info)
}

// Three probes, added through `go list -overlay` (nothing is
// written into the repository): a linux-only file and a production-tagged
// file in the client package that send and log out without an approval, and
// a package under the git-ignored scratch/ folder. Each is caught for the
// target that compiles it.
func TestGuardCatchesOtherTargetAndScratchProbes(t *testing.T) {
	if testing.Short() {
		t.Skip("lists the module for two targets")
	}
	root := moduleRoot(t)
	corpus := func(name string) string {
		p, err := filepath.Abs(filepath.Join("testdata", "bypass", name))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	linuxFile := filepath.Join(root, "internal", "waclient", "zz_r4probe_linux.go")
	tagFile := filepath.Join(root, "internal", "waclient", "zz_r4probe_tagged.go")
	scratchFile := filepath.Join(root, "scratch", "zzr4probe", "zz.go")
	repl := map[string]string{
		linuxFile:   corpus("waclient_send_other_os.go.txt"),
		tagFile:     corpus("waclient_send_tagged.go.txt"),
		scratchFile: corpus("scratch_send.go.txt"),
	}
	ov, _ := json.Marshal(map[string]map[string]string{"Replace": repl})
	overlay := filepath.Join(t.TempDir(), "overlay.json")
	if err := os.WriteFile(overlay, ov, 0o600); err != nil {
		t.Fatal(err)
	}
	caught := func(tg target, path, file string) {
		t.Helper()
		all := goList(t, tg, overlay)
		hits := checkPackage(t, tg, all, path, repl)
		for _, h := range hits {
			if strings.Contains(h, filepath.Base(file)) {
				t.Logf("%s: %s", tg, h)
				return
			}
		}
		t.Errorf("%s: %s was not caught (%d other findings: %v)", tg, filepath.Base(file), len(hits), hits)
	}
	caught(target{"linux", "amd64", ""}, ClientPackage, linuxFile)
	caught(target{"windows", "amd64", "production"}, ClientPackage, tagFile)
	caught(hostTarget, "halyard/scratch/zzr4probe", scratchFile)
}

// load is the host listing (the bypass corpus is checked against it).
func load(t *testing.T) map[string]*listed { return listTarget(t, hostTarget) }

func moduleRoot(t *testing.T) string {
	dir, _ := os.Getwd()
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

func typeCheck(t *testing.T, all map[string]*listed, path string, fset *token.FileSet, files []*ast.File) *types.Info {
	t.Helper()
	return typeCheckFor(t, hostTarget, all, path, fset, files)
}

func typeCheckFor(t *testing.T, tg target, all map[string]*listed, path string, fset *token.FileSet, files []*ast.File) *types.Info {
	t.Helper()
	imp := importer.ForCompiler(fset, "gc", func(p string) (io.ReadCloser, error) {
		lp := all[p]
		if lp == nil || lp.Export == "" {
			return nil, os.ErrNotExist
		}
		return os.Open(lp.Export)
	})
	info := &types.Info{Uses: map[*ast.Ident]types.Object{}, Defs: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{},
		Types: map[ast.Expr]types.TypeAndValue{}, Instances: map[*ast.Ident]types.Instance{}}
	conf := types.Config{Importer: imp, Sizes: types.SizesFor("gc", tg.goarch)}
	if _, err := conf.Check(path, fset, files, info); err != nil {
		t.Fatalf("type-check %s (%s): %v", path, tg, err)
	}
	return info
}

// unseenFiles are the files of a module package the type check cannot read.
func unseenFiles(p *listed) []string {
	var out []string
	for _, group := range [][]string{p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.FFiles, p.SFiles, p.SwigFiles, p.SwigCXXFiles, p.SysoFiles} {
		out = append(out, group...)
	}
	return out
}

// coverage collects, over every target, which module Go files were type-
// checked and which were only ever ignored by a build constraint.
type coverage struct{ checked, ignored map[string]bool }

func newCoverage() *coverage {
	return &coverage{checked: map[string]bool{}, ignored: map[string]bool{}}
}

func (c *coverage) add(p *listed, typeChecked bool) {
	for _, f := range p.GoFiles {
		if typeChecked {
			c.checked[filepath.Join(p.Dir, f)] = true
		} else {
			c.ignored[filepath.Join(p.Dir, f)] = true
		}
	}
	for _, f := range p.IgnoredGoFiles {
		if strings.HasSuffix(f, "_test.go") {
			continue // never linked into a program
		}
		c.ignored[filepath.Join(p.Dir, f)] = true
	}
}

// never lists the files no target type-checked.
func (c *coverage) never() []string {
	var out []string
	for f := range c.ignored {
		if !c.checked[f] {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

// The repo itself must pass, for every release target and tag set: no module
// package is skipped (no scratch exclusion), no file the type check cannot
// read (assembly, cgo, C, syso) exists, and every non-test Go file of the
// module is type-checked under at least one target.
func TestRepoIsReceiveOnly(t *testing.T) {
	cov := newCoverage()
	seen := map[string]bool{} // targets with the same file sets as an earlier one need no second check
	for _, tg := range releaseTargets {
		all := listTarget(t, tg)
		var sig []string
		for path, p := range all {
			if p.Module != nil && p.Module.Path == "halyard" {
				sig = append(sig, path+":"+strings.Join(p.GoFiles, ","))
			}
		}
		sort.Strings(sig)
		key := tg.goos + tg.goarch + strings.Join(sig, ";")
		n, broken := 0, 0
		for path, p := range all {
			if p.Module == nil || p.Module.Path != "halyard" {
				continue
			}
			for _, f := range unseenFiles(p) {
				t.Errorf("%s: %s is not Go source the guard can type-check (%s)", path, f, tg)
			}
			if cannotBuild(all, p) {
				// It cannot build for this target, so no binary for it links
				// it; its files count as not checked here.
				cov.add(p, false)
				broken++
				continue
			}
			cov.add(p, true)
			if seen[key] {
				continue
			}
			fset := token.NewFileSet()
			var files []*ast.File
			for _, f := range p.GoFiles {
				af, err := parser.ParseFile(fset, filepath.Join(p.Dir, f), nil, parser.ParseComments)
				if err != nil {
					t.Fatal(err)
				}
				files = append(files, af)
			}
			if len(files) == 0 {
				continue
			}
			info := typeCheckFor(t, tg, all, path, fset, files)
			for _, h := range Check(fset, path, files, info) {
				t.Errorf("%s: %s", tg, h)
			}
			n++
		}
		if !seen[key] && n < 10 {
			t.Fatalf("%s: checked only %d packages", tg, n)
		}
		seen[key] = true
		t.Logf("%s: %d packages type-checked (0: same files as an earlier target), %d cannot build for it", tg, n, broken)
	}
	for _, f := range cov.never() {
		t.Errorf("%s is type-checked for no release target", f)
	}
	// Files the host build alone never compiles are among the checked ones.
	root := moduleRoot(t)
	for _, f := range []string{"internal/ipc/pipe_unix.go", "internal/daemon/os_other.go", "internal/appshell/detach_other.go",
		"app/window/production.go", "app/window/devguard.go"} {
		if !cov.checked[filepath.Join(root, filepath.FromSlash(f))] {
			t.Errorf("%s was not type-checked", f)
		}
	}
}

// The coverage bookkeeping itself: a file only one target compiles counts as
// checked once that target was checked, a file only a broken package or an
// unknown tag compiles does not.
func TestCoverageFindsFilesNoTargetChecks(t *testing.T) {
	c := newCoverage()
	c.add(&listed{Dir: "w", GoFiles: []string{"a.go", "os_windows.go"}, IgnoredGoFiles: []string{"os_linux.go", "zz_tag.go"}}, true)
	c.add(&listed{Dir: "w", GoFiles: []string{"a.go", "os_linux.go"}, IgnoredGoFiles: []string{"os_windows.go", "zz_tag.go"}}, true)
	c.add(&listed{Dir: "b", GoFiles: []string{"x.go"}}, false)
	got := strings.Join(c.never(), " ")
	want := strings.Join([]string{filepath.Join("b", "x.go"), filepath.Join("w", "zz_tag.go")}, " ")
	if got != want {
		t.Fatalf("never checked: %q, want %q", got, want)
	}
	if u := unseenFiles(&listed{SFiles: []string{"jump_amd64.s"}, SysoFiles: []string{"r.syso"}, CgoFiles: []string{"c.go"}}); len(u) != 3 {
		t.Fatalf("unseen files: %v", u)
	}
}

// Every file in the bypass corpus must be caught.
func TestBypassCorpusIsCaught(t *testing.T) {
	all := load(t)
	matches, _ := filepath.Glob(filepath.Join("testdata", "bypass", "*.go.txt"))
	if len(matches) < 10 {
		t.Fatalf("corpus has %d files", len(matches))
	}
	for _, m := range matches {
		src, err := os.ReadFile(m)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, filepath.Base(m), src, parser.ParseComments)
		if err != nil {
			t.Fatalf("%s: %v", m, err)
		}
		// pretend to be an ordinary package, except files named waclient_*,
		// which pretend to be the client package itself
		path := "halyard/internal/evil"
		if strings.HasPrefix(filepath.Base(m), "waclient_") {
			path = ClientPackage
		}
		info := typeCheck(t, all, path, fset, []*ast.File{f})
		if hits := Check(fset, path, []*ast.File{f}, info); len(hits) == 0 {
			t.Errorf("%s was not caught", filepath.Base(m))
		} else {
			t.Logf("%s: %s", filepath.Base(m), hits[0])
		}
	}
}
