// Package guard is the type-aware check that keeps the daemon receive-only.
// It type-checks our own packages with the compiler's export
// data, so aliases, method values, method expressions, promoted methods and
// calls split over lines are all seen as what they are.
//
// Rules:
//  1. Only package halyard/internal/waclient may refer to anything callable in
//     the WhatsApp client packages (whatsmeow, store, sqlstore, appstate,
//     socket), or to the client, device or container types.
//  2. waclient itself may call only the functions in Allowed.
//  3. Our code may not import reflect or use //go:linkname (ways around 1).
//     unsafe is allowed only where listed in UnsafeAllowed.
//  4. SQL in our code may not delete, drop, or rewrite archived rows.
//  5. The calls that send, upload or log out (Gated) may appear only inside a
//     function of the client package that takes a *approval.Approved, the
//     value only the verifier package can make valid. The read receipt call
//     (MarkRead) may appear only inside a function that takes a
//     *approval.ReadGrant, which only the verifier package makes (from a
//     confirmed approved send or the signed "private reading off" setting).
//  6. Calls in OnePlace may appear at most once in the client package, and
//     only called directly with exactly the arguments in Arity (MarkRead:
//     no receipt type, so never "played"; no method values).
//  7. A client, device or container value may not become an interface value
//     or a type argument, and no interface in our code may have a method that
//     would reach a library method rule 2 forbids or rule 5 gates (routes.go).
//
// Check needs Uses, Defs, Selections, Types and Instances in its types.Info.
package guard

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Sensitive packages: everything callable in them can talk to WhatsApp or
// touch the session.
var Sensitive = map[string]bool{
	"go.mau.fi/whatsmeow":                true,
	"go.mau.fi/whatsmeow/store":          true,
	"go.mau.fi/whatsmeow/store/sqlstore": true,
	"go.mau.fi/whatsmeow/appstate":       true,
	"go.mau.fi/whatsmeow/socket":         true,
}

// ClientPackage is the only package allowed to use the sensitive packages.
const ClientPackage = "halyard/internal/waclient"

// Allowed lists what ClientPackage may call, as "pkg.Recv.Name" or "pkg.Name".
var Allowed = map[string]bool{
	"whatsmeow.Client.ConnectContext":                    true,
	"whatsmeow.Client.Disconnect":                        true, // closes the socket; never logs out
	"whatsmeow.Client.IsConnected":                       true,
	"whatsmeow.Client.IsLoggedIn":                        true,
	"whatsmeow.Client.GetQRChannel":                      true,
	"whatsmeow.Client.AddEventHandlerWithSuccessStatus":  true,
	"whatsmeow.Client.Download":                          true,
	"whatsmeow.Client.DownloadHistorySync":               true,
	"whatsmeow.Client.ParseWebMessage":                   true,
	"whatsmeow.Client.SendProtocolMessageReceipt":        true, // history-sync receipt to the own phone only
	"whatsmeow.Client.SendHistorySyncServerErrorReceipt": true, // re-upload request to the own phone
	"whatsmeow.Client.GetJoinedGroups":                   true,
	"whatsmeow.Client.GetGroupInfo":                      true, // one group's members, for tags in a draft (reads only)
	"whatsmeow.Client.SetMediaHTTPClient":                true,
	"whatsmeow.Client.TryFetchPrivacySettings":           true, // reads the own privacy settings (read receipts on or off)
	"whatsmeow.NewClient":                                true,
	"whatsmeow.GetLatestVersion":                         true,
	"store.SetOSInfo":                                    true,
	"store.SetWAVersion":                                 true,
	"store.ContactStore.GetAllContacts":                  true,
	"store.LIDStore.GetPNForLID":                         true,
	"sqlstore.NewWithDB":                                 true,
	"sqlstore.Container.Upgrade":                         true,
	"sqlstore.Container.GetFirstDevice":                  true,
	// approved actions only (rule 5)
	"whatsmeow.Client.SendMessage": true,
	"whatsmeow.Client.Upload":      true,
	"whatsmeow.Client.Logout":      true,
	"whatsmeow.Client.MarkRead":    true, // read receipts with a grant only (rules 5 and 6)
}

// ApprovedType is the verifier-made approval.
const ApprovedType = "*halyard/internal/approval.Approved"

// GrantType is the verifier-made read grant.
const GrantType = "*halyard/internal/approval.ReadGrant"

// Gated calls may appear only in a function with a parameter of the given type.
var Gated = map[string]string{
	"whatsmeow.Client.SendMessage": ApprovedType,
	"whatsmeow.Client.Upload":      ApprovedType,
	"whatsmeow.Client.Logout":      ApprovedType,
	"whatsmeow.Client.MarkRead":    GrantType,
}

// OnePlace calls may appear once in the client package, called directly with
// Arity arguments.
var (
	OnePlace = map[string]bool{"whatsmeow.Client.MarkRead": true}
	Arity    = map[string]int{"whatsmeow.Client.MarkRead": 5}
)

// Getter methods of the library's message interfaces (data access only)
// may be used anywhere, e.g. DownloadableMessage.GetDirectPath.
var getter = regexp.MustCompile(`^Get[A-Z]\w*$`)

// Types that hold a live client or the session.
var sessionTypes = map[string]bool{
	"whatsmeow.Client": true, "store.Device": true, "sqlstore.Container": true,
}

// UnsafeAllowed lists packages that may import unsafe (and why).
var UnsafeAllowed = map[string]string{
	"halyard/internal/ipc": "unsafe.Sizeof for the Windows SECURITY_ATTRIBUTES length",
}

var badSQL = regexp.MustCompile(`(?i)\b(DELETE\s+FROM|DROP\s+(TABLE|TRIGGER|INDEX|VIEW)|TRUNCATE|REPLACE\s+INTO\s+(messages|message_events|media|chats|names|jid_links|transcripts|chat_summaries|audit)\b|UPDATE\s+(messages|message_events|media|media_failures|transcripts|transcript_failures|chat_summaries|audit|read_marks|reading_privacy)\b|INSERT\s+OR\s+REPLACE\s+INTO\s+(messages|message_events|media|transcripts|chat_summaries|audit|read_marks|reading_privacy)\b|PRAGMA\s+writable_schema|VACUUM\s*;)`)

func short(pkg string) string {
	if i := strings.LastIndexByte(pkg, '/'); i >= 0 {
		return pkg[i+1:]
	}
	return pkg
}

// funcName returns "pkg.Recv.Name" or "pkg.Name".
func funcName(f *types.Func) string {
	sig, _ := f.Type().(*types.Signature)
	if sig != nil && sig.Recv() != nil {
		t := sig.Recv().Type()
		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
		}
		if n, ok := t.(*types.Named); ok {
			return short(f.Pkg().Path()) + "." + n.Obj().Name() + "." + f.Name()
		}
		return short(f.Pkg().Path()) + ".?." + f.Name()
	}
	return short(f.Pkg().Path()) + "." + f.Name()
}

// Check reports every rule break in one type-checked package.
func Check(fset *token.FileSet, pkgPath string, files []*ast.File, info *types.Info) []string {
	var hits []string
	add := func(pos token.Pos, f string, a ...any) {
		p := fset.Position(pos)
		hits = append(hits, fmt.Sprintf("%s:%d: %s", shortFile(p.Filename), p.Line, fmt.Sprintf(f, a...)))
	}
	oneUses := map[string][]*ast.Ident{}
	for id, obj := range info.Uses {
		if obj == nil || obj.Pkg() == nil || !Sensitive[obj.Pkg().Path()] {
			continue
		}
		switch o := obj.(type) {
		case *types.Func:
			name := funcName(o)
			if getter.MatchString(o.Name()) && isInterfaceMethod(o) {
				continue
			}
			if pkgPath != ClientPackage {
				add(id.Pos(), "%s used outside %s", name, ClientPackage)
			} else if !Allowed[name] {
				add(id.Pos(), "%s is not on the allowlist", name)
			} else if want := Gated[name]; want != "" && !inFuncWith(files, info, id.Pos(), want) {
				add(id.Pos(), "%s outside a function that takes %s", name, want)
			}
			if OnePlace[name] && pkgPath == ClientPackage {
				oneUses[name] = append(oneUses[name], id)
			}
		case *types.TypeName:
			if sessionTypes[short(o.Pkg().Path())+"."+o.Name()] && pkgPath != ClientPackage {
				add(id.Pos(), "type %s.%s used outside %s", short(o.Pkg().Path()), o.Name(), ClientPackage)
			}
		}
	}
	// rule 6: one call site, a direct call, the exact argument count
	if len(oneUses) > 0 {
		direct := directCalls(files)
		for name, ids := range oneUses {
			if len(ids) > 1 {
				for _, id := range ids {
					add(id.Pos(), "%s appears %d times; it is allowed at exactly one place", name, len(ids))
				}
			}
			for _, id := range ids {
				if n, ok := direct[id]; !ok {
					add(id.Pos(), "%s must be called directly (no method value or expression)", name)
				} else if n < 0 {
					add(id.Pos(), "%s called with a spread slice; exactly %d arguments are allowed (no receipt type)", name, Arity[name])
				} else if n != Arity[name] {
					add(id.Pos(), "%s called with %d arguments; exactly %d are allowed (no receipt type)", name, n, Arity[name])
				}
			}
		}
	}
	hits = append(hits, interfaceRoutes(fset, files, info)...)
	// the client package must not hand a client, device or container out:
	// no exported function, method or field may carry those types
	if pkgPath == ClientPackage {
		for id, obj := range info.Defs {
			if obj == nil || !obj.Exported() {
				continue
			}
			if _, ok := obj.(*types.TypeName); ok {
				continue
			}
			ts := types.TypeString(obj.Type(), nil)
			for st := range sessionTypes {
				parts := strings.SplitN(st, ".", 2)
				if strings.Contains(ts, parts[0]+"."+parts[1]) && strings.Contains(ts, "go.mau.fi/whatsmeow") {
					add(id.Pos(), "exported %s exposes %s", obj.Name(), st)
				}
			}
		}
	}
	// promoted or interface-reached methods show up as selections
	for sel, s := range info.Selections {
		f, ok := s.Obj().(*types.Func)
		if !ok || f.Pkg() == nil || !Sensitive[f.Pkg().Path()] {
			continue
		}
		if getter.MatchString(f.Name()) && isInterfaceMethod(f) {
			continue
		}
		if pkgPath != ClientPackage {
			add(sel.Sel.Pos(), "%s reached outside %s", funcName(f), ClientPackage)
		}
	}
	for _, file := range files {
		for _, imp := range file.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			switch p {
			case "reflect":
				add(imp.Pos(), "import of reflect")
			case "unsafe":
				if UnsafeAllowed[pkgPath] == "" {
					add(imp.Pos(), "import of unsafe")
				}
			}
		}
		for _, cg := range file.Comments {
			for _, c := range cg.List {
				if strings.HasPrefix(c.Text, "//go:linkname") {
					add(c.Pos(), "go:linkname directive")
				}
			}
		}
		if pkgPath == "halyard/internal/guard" {
			continue // the rule text itself
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil {
					if m := badSQL.FindString(s); m != "" {
						add(lit.Pos(), "SQL %q", m)
					}
				}
			}
			return true
		})
	}
	sort.Strings(hits)
	return hits
}

// directCalls maps the method name of every call written as x.Name(args)
// to its argument count (-1 when it spreads a slice with ...).
func directCalls(files []*ast.File) map[*ast.Ident]int {
	out := map[*ast.Ident]int{}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok {
					if c.Ellipsis.IsValid() {
						out[sel.Sel] = -1
					} else {
						out[sel.Sel] = len(c.Args)
					}
				}
			}
			return true
		})
	}
	return out
}

// inFuncWith reports whether pos lies in a top-level function or method
// with a parameter of type want (closures inside it count as inside).
func inFuncWith(files []*ast.File, info *types.Info, pos token.Pos, want string) bool {
	for _, f := range files {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil || pos < fd.Pos() || pos > fd.End() {
				continue
			}
			for _, fld := range fd.Type.Params.List {
				for _, n := range fld.Names {
					if obj := info.Defs[n]; obj != nil && types.TypeString(obj.Type(), nil) == want {
						return true
					}
				}
			}
			return false
		}
	}
	return false
}

func isInterfaceMethod(f *types.Func) bool {
	sig, _ := f.Type().(*types.Signature)
	if sig == nil || sig.Recv() == nil {
		return false
	}
	_, ok := sig.Recv().Type().Underlying().(*types.Interface)
	return ok
}

func shortFile(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if i := strings.Index(p, "/internal/"); i >= 0 {
		return p[i+1:]
	}
	if i := strings.Index(p, "/cmd/"); i >= 0 {
		return p[i+1:]
	}
	return p
}
