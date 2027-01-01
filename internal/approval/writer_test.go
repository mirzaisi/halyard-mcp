package approval

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The store has one writer connection (internal/archive/store.go). A read or
// write through it while a transaction of the same daemon holds it waits for
// ever, and every other write of the daemon waits behind it: no press, no
// draft, no audit row, no scheduled message.

// A card's Cancel as the first card call after a restart answers, also
// when the card switch has not been read yet in this run.
func TestCardCancelAfterRestart(t *testing.T) {
	g := newRig(t)
	v := g.draft(alice, "from the card")
	p, _ := g.prepareAt(v.ID, g.at(time.Hour), PlaceCard)
	out, err := g.m.Approve(ctx(), p)
	if err != nil || out.State != "scheduled" {
		t.Fatal(out, err)
	}
	r := g.row(out.Action)
	g.restart()
	g.m.cardMu.Lock()
	g.m.card = nil // not read yet in this run
	g.m.cardMu.Unlock()
	done := make(chan error, 1)
	go func() {
		a, err := g.m.ScheduleCancel(ctx(), ScheduleActIn{ID: out.Action, Hash: r.hash, Token: p.Token, Place: PlaceCard})
		if err == nil && a.Outcome != SchedCancelled {
			t.Errorf("cancel: %+v", a)
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a card's Cancel after a restart did not answer: it waits for the store's writer that its own transaction holds")
	}
	if g.row(out.Action).state != SchedCancelled {
		t.Fatalf("row: %s", g.row(out.Action).state)
	}
}

// The card switch is read when the manager starts, so no later first read
// waits for the writer (a long write, or a transaction of the same daemon).
func TestCardSwitchReadAtStart(t *testing.T) {
	g := newRig(t)
	if _, err := g.m.CardSet(ctx(), false); err != nil {
		t.Fatal(err)
	}
	g.restart()
	tx, err := g.db.BeginTx(ctx(), nil)
	if err != nil {
		t.Fatal(err)
	}
	stop := time.AfterFunc(4*time.Second, func() { _ = tx.Rollback() })
	defer func() { stop.Stop(); _ = tx.Rollback() }()
	start := time.Now()
	s := g.m.CardGet(ctx())
	if d := time.Since(start); d > time.Second {
		t.Errorf("the first read of the card switch after a start waited %s for the writer", d)
	}
	if s.Switch != CardSwitchOff || s.On {
		t.Errorf("switch after the restart: %+v", s)
	}
}

// writerHelpers are this package's methods that use the store's writer
// themselves; called inside a transaction, they wait for it.
var writerHelpers = map[string]bool{"audit": true, "cardOn": true, "CardGet": true, "rowProof": true, "approvedHash": true,
	"lastOutcome": true, "settleRestored": true}

// No code of the daemon reaches the writer inside its own transaction:
// after a BeginTx, until its Commit or Rollback, and in every function that
// is handed the *sql.Tx, there is no use of a store handle's writer (X.DB
// other than X.DB.Read and X.DB.Session) and no call of a helper that uses it.
func TestNoWriterCallInsideATransaction(t *testing.T) {
	root := ".." // internal/
	fset := token.NewFileSet()
	var bad []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			var typ *ast.FuncType
			var body *ast.BlockStmt
			switch fn := n.(type) {
			case *ast.FuncDecl:
				typ, body = fn.Type, fn.Body
			case *ast.FuncLit:
				typ, body = fn.Type, fn.Body
			default:
				return true
			}
			if body == nil {
				return true
			}
			if takesTx(typ) {
				bad = append(bad, writerUses(fset, []ast.Stmt{body})...)
			}
			ast.Inspect(body, func(n ast.Node) bool {
				if _, ok := n.(*ast.FuncLit); ok {
					return false // looked at on its own
				}
				if b, ok := n.(*ast.BlockStmt); ok {
					for i, s := range b.List {
						if beginsTx(s) {
							bad = append(bad, writerUses(fset, b.List[i+1:])...)
						}
					}
				}
				return true
			})
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bad {
		t.Errorf("the store's writer is used while a transaction holds it: %s", b)
	}
}

func takesTx(typ *ast.FuncType) bool {
	for _, p := range typ.Params.List {
		if st, ok := p.Type.(*ast.StarExpr); ok {
			if sel, ok := st.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "Tx" {
				return true
			}
		}
	}
	return false
}

func beginsTx(s ast.Stmt) bool {
	as, ok := s.(*ast.AssignStmt)
	if !ok || len(as.Rhs) != 1 {
		return false
	}
	c, ok := as.Rhs[0].(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := c.Fun.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "BeginTx"
}

// writerUses looks at stmts in order; in each statement list it stops after
// the transaction's Commit or a Rollback that is not deferred. A function
// literal inside is looked at as well: it may run inside the transaction.
func writerUses(fset *token.FileSet, stmts []ast.Stmt) []string {
	var out []string
	var list func([]ast.Stmt)
	var node func(ast.Node)
	endCall := func(e ast.Expr) bool {
		c, ok := e.(*ast.CallExpr)
		if !ok {
			return false
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		return ok && (sel.Sel.Name == "Commit" || sel.Sel.Name == "Rollback")
	}
	// the transaction ends with this statement (or nothing follows it)
	ends := func(s ast.Stmt) bool {
		switch v := s.(type) {
		case *ast.ExprStmt:
			return endCall(v.X)
		case *ast.AssignStmt:
			return len(v.Rhs) == 1 && endCall(v.Rhs[0])
		case *ast.IfStmt:
			if as, ok := v.Init.(*ast.AssignStmt); ok && len(as.Rhs) == 1 {
				return endCall(as.Rhs[0])
			}
		case *ast.ReturnStmt:
			return true
		}
		return false
	}
	list = func(ss []ast.Stmt) {
		for _, s := range ss {
			node(s)
			if ends(s) {
				return
			}
		}
	}
	node = func(n ast.Node) {
		ast.Inspect(n, func(x ast.Node) bool {
			switch v := x.(type) {
			case *ast.BlockStmt:
				if v != n {
					list(v.List)
					return false
				}
			case *ast.CaseClause:
				list(v.Body)
				return false
			case *ast.CommClause:
				list(v.Body)
				return false
			case *ast.SelectorExpr:
				if inner, ok := v.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "DB" && (v.Sel.Name == "Read" || v.Sel.Name == "Session") {
					return false // the readers, or whatsmeow's own pool
				}
				if v.Sel.Name == "DB" {
					out = append(out, fset.Position(v.Pos()).String())
					return false
				}
			case *ast.CallExpr:
				if sel, ok := v.Fun.(*ast.SelectorExpr); ok && writerHelpers[sel.Sel.Name] {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "m" {
						out = append(out, fset.Position(v.Pos()).String()+" ("+sel.Sel.Name+")")
					}
				}
			}
			return true
		})
	}
	if len(stmts) == 1 {
		if b, ok := stmts[0].(*ast.BlockStmt); ok {
			list(b.List)
			return out
		}
	}
	list(stmts)
	return out
}
