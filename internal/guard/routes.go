package guard

// Rule 7: a call through an interface that our own code defines
// belongs to our package, not to the library, so rules 2 and 5 do not see
// it. A client, device or container value therefore may not become an
// interface value or a type argument anywhere, and no interface type in our
// code may have a method through which such a value could reach a library
// method that rule 2 does not allow or rule 5 gates (interfaces declared in
// this module; any other interface needs a conversion first).

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strings"
)

// sessionNamed returns the session type t is or points to, or nil.
func sessionNamed(t types.Type) *types.Named {
	if t == nil {
		return nil
	}
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := t.(*types.Named)
	if !ok || n.Obj().Pkg() == nil || !Sensitive[n.Obj().Pkg().Path()] {
		return nil
	}
	if !sessionTypes[short(n.Obj().Pkg().Path())+"."+n.Obj().Name()] {
		return nil
	}
	return n
}

func sessionName(n *types.Named) string { return short(n.Obj().Pkg().Path()) + "." + n.Obj().Name() }

// opaque reports whether a value of the target type hides what it holds
// from rules 2 and 5: an interface or a type parameter.
func opaque(t types.Type) bool {
	if t == nil {
		return false
	}
	if _, ok := t.(*types.TypeParam); ok {
		return true
	}
	_, ok := t.Underlying().(*types.Interface)
	return ok
}

// interfaceRoutes reports every rule 7 break in one package.
func interfaceRoutes(fset *token.FileSet, files []*ast.File, info *types.Info) []string {
	var hits []string
	add := func(pos token.Pos, f string, a ...any) {
		p := fset.Position(pos)
		hits = append(hits, fmt.Sprintf("%s:%d: %s", shortFile(p.Filename), p.Line, fmt.Sprintf(f, a...)))
	}
	typeOf := func(e ast.Expr) types.Type {
		if e == nil {
			return nil
		}
		if tv, ok := info.Types[e]; ok {
			return tv.Type
		}
		return nil
	}
	flow := func(e ast.Expr, target types.Type) {
		if n := sessionNamed(typeOf(e)); n != nil && opaque(target) {
			add(e.Pos(), "a %s value becomes %s (rule 7)", sessionName(n), types.TypeString(target, nil))
		}
	}
	for _, f := range files {
		var results []*types.Tuple // the results of the enclosing functions
		var visit func(n ast.Node) bool
		visit = func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncDecl:
				var res *types.Tuple
				if obj, ok := info.Defs[x.Name].(*types.Func); ok {
					res = obj.Type().(*types.Signature).Results()
				}
				if x.Body != nil {
					results = append(results, res)
					ast.Inspect(x.Body, visit)
					results = results[:len(results)-1]
				}
				return false
			case *ast.FuncLit:
				var res *types.Tuple
				if sig, ok := typeOf(x).(*types.Signature); ok {
					res = sig.Results()
				}
				results = append(results, res)
				ast.Inspect(x.Body, visit)
				results = results[:len(results)-1]
				return false
			case *ast.AssignStmt:
				if len(x.Lhs) == len(x.Rhs) {
					for i := range x.Lhs {
						flow(x.Rhs[i], typeOf(x.Lhs[i]))
					}
				}
			case *ast.ValueSpec:
				if x.Type != nil {
					for _, v := range x.Values {
						flow(v, typeOf(x.Type))
					}
				}
			case *ast.ReturnStmt:
				if k := len(results); k > 0 && results[k-1] != nil && results[k-1].Len() == len(x.Results) {
					for i, e := range x.Results {
						flow(e, results[k-1].At(i).Type())
					}
				}
			case *ast.SendStmt:
				if t := typeOf(x.Chan); t != nil {
					if ch, ok := t.Underlying().(*types.Chan); ok {
						flow(x.Value, ch.Elem())
					}
				}
			case *ast.CompositeLit:
				compositeFlows(x, typeOf(x), flow)
			case *ast.CallExpr:
				if tv, ok := info.Types[x.Fun]; ok && tv.IsType() {
					for _, a := range x.Args {
						flow(a, tv.Type) // a conversion such as any(cli)
					}
					break
				}
				sig, ok := typeOf(x.Fun).(*types.Signature)
				if !ok {
					break
				}
				np := sig.Params().Len()
				for i, a := range x.Args {
					var target types.Type
					switch {
					case sig.Variadic() && i >= np-1:
						last := sig.Params().At(np - 1).Type()
						if x.Ellipsis.IsValid() {
							target = last
						} else if sl, ok := last.(*types.Slice); ok {
							target = sl.Elem()
						}
					case i < np:
						target = sig.Params().At(i).Type()
					}
					flow(a, target)
				}
			}
			return true
		}
		ast.Inspect(f, visit)
	}
	// a session type as a type argument: it would be reached through the
	// type parameter's constraint
	for id, inst := range info.Instances {
		for i := 0; i < inst.TypeArgs.Len(); i++ {
			if n := sessionNamed(inst.TypeArgs.At(i)); n != nil {
				add(id.Pos(), "%s is a type argument of %s (rule 7)", sessionName(n), id.Name)
			}
		}
	}
	// interfaces with a method that would dispatch to a forbidden or gated
	// library method of a session type this package can see
	seen := map[*types.Named]bool{}
	for _, tv := range info.Types {
		if n := sessionNamed(tv.Type); n != nil {
			seen[n] = true
		}
	}
	if len(seen) == 0 {
		return hits
	}
	checked := map[*types.Interface]bool{}
	checkIface := func(pos token.Pos, it *types.Interface) {
		if checked[it] {
			return
		}
		checked[it] = true
		for i := 0; i < it.NumMethods(); i++ {
			m := it.Method(i)
			if m.Pkg() == nil || !strings.HasPrefix(m.Pkg().Path(), "halyard/") {
				// interfaces of the standard library or other modules (io.Closer,
				// ...) can only hold a session value after a conversion, which
				// the first part of this rule reports
				continue
			}
			ms := m.Type().(*types.Signature)
			for n := range seen {
				obj, _, _ := types.LookupFieldOrMethod(types.NewPointer(n), true, m.Pkg(), m.Name())
				lf, ok := obj.(*types.Func)
				if !ok || lf.Pkg() == nil || !Sensitive[lf.Pkg().Path()] {
					continue
				}
				name := funcName(lf)
				if Allowed[name] && Gated[name] == "" {
					continue
				}
				ls := lf.Type().(*types.Signature)
				if types.Identical(types.NewSignatureType(nil, nil, nil, ls.Params(), ls.Results(), ls.Variadic()),
					types.NewSignatureType(nil, nil, nil, ms.Params(), ms.Results(), ms.Variadic())) {
					add(pos, "the interface method %s would reach %s (rule 7)", m.Name(), name)
				}
			}
		}
	}
	for e, tv := range info.Types {
		if tv.Type == nil {
			continue
		}
		if it, ok := tv.Type.Underlying().(*types.Interface); ok {
			checkIface(e.Pos(), it)
		}
		if tp, ok := tv.Type.(*types.TypeParam); ok {
			if it, ok := tp.Constraint().Underlying().(*types.Interface); ok {
				checkIface(e.Pos(), it)
			}
		}
	}
	for id, obj := range info.Defs {
		if obj == nil || obj.Type() == nil {
			continue
		}
		if it, ok := obj.Type().Underlying().(*types.Interface); ok {
			checkIface(id.Pos(), it)
		}
	}
	return hits
}

// compositeFlows applies flow to every element of a composite literal of
// type t, with the element's target type.
func compositeFlows(x *ast.CompositeLit, t types.Type, flow func(ast.Expr, types.Type)) {
	if t == nil {
		return
	}
	u := t.Underlying()
	if p, ok := u.(*types.Pointer); ok {
		u = p.Elem().Underlying()
	}
	for i, el := range x.Elts {
		val := el
		var target types.Type
		kv, isKV := el.(*ast.KeyValueExpr)
		if isKV {
			val = kv.Value
		}
		switch tu := u.(type) {
		case *types.Struct:
			if isKV {
				if id, ok := kv.Key.(*ast.Ident); ok {
					for j := 0; j < tu.NumFields(); j++ {
						if tu.Field(j).Name() == id.Name {
							target = tu.Field(j).Type()
						}
					}
				}
			} else if i < tu.NumFields() {
				target = tu.Field(i).Type()
			}
		case *types.Slice:
			target = tu.Elem()
		case *types.Array:
			target = tu.Elem()
		case *types.Map:
			target = tu.Elem()
			if isKV {
				flow(kv.Key, tu.Key())
			}
		}
		flow(val, target)
	}
}
