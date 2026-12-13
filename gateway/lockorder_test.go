// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"sort"
	"strings"
	"testing"
)

// lockOrderSides are the types whose own lock is taken while the routing lock (routingState.mu) is held,
// and never held when it is taken (the lock order at routingState): their methods run with their lock
// held, so nothing they reach may take the routing lock.
var lockOrderSides = []string{"AccountStore", "unrecordedHolds"}

// lockOrderFieldCalls are the calls through a function-valued field that TestLockOrder cannot follow, each
// with the reason it is safe. A new one in code that runs under the accounts side's lock, or that the
// registry calls back with the routing lock held, fails the test until it is listed here.
var lockOrderFieldCalls = map[string]string{
	"AccountStore.own": "set only by SetOwn, whose argument the test follows as code run under AccountStore.mu",
}

// TestLockOrder checks, on the package's call graph, the order written at routingState between the routing
// lock (routingState.mu, which is also the node registry's lock) and the accounts side: the routing lock
// first, then AccountStore.mu or unrecordedHolds.mu, never the reverse. The registry reads the accounts
// with mu held (a node's hold, its chat rules, whether its token still counts), so one path in the reverse
// order could deadlock the gateway. It fails when:
//   - a method of AccountStore or unrecordedHolds, or a function passed to one (update's argument,
//     SetOwn's), reaches a use of routingState.mu: those run with the accounts side's lock held;
//   - a function passed to a method of routingState (Gateway.nodeHeld, Gateway.rulesFor, a token check)
//     reaches one: the registry calls them back with mu held, and mu is not reentrant;
//   - a function outside those types that uses AccountStore.mu or unrecordedHolds.mu itself
//     (hostHoldCovers) reaches one: it is checked as if it were one of their methods.
//
// A function reaches every function it refers to, called or not, and every function literal inside it,
// so a path it reports may never run; a path is missed only through a call of a function-valued field (each
// must be listed in lockOrderFieldCalls) or of an interface method. A function passed in a variable is
// followed to the function literals assigned to it in the same function, and a method of AccountStore or
// unrecordedHolds may hand its own function parameter on to another (its callers' arguments are
// followed); any other function value in a variable fails the test, since it cannot be followed. TestLockOrderCatches shows each rule
// failing on code that breaks it.
func TestLockOrder(t *testing.T) {
	t.Parallel()
	pkg, info, files := typeCheckGateway(t)
	got := lockOrderViolations(pkg, info, files)
	for _, v := range got {
		t.Error(v)
	}
	if len(got) > 0 {
		t.Log("The lock order is written at routingState (routing_state.go): routingState.mu first, then the\n" +
			"accounts side. Read what the registry needs from the accounts before taking mu, or pass it a function\n" +
			"that takes only the accounts side's locks.")
	}
}

// TestLockOrderCatches runs the check on a small package that breaks each of its rules once, and on code
// that keeps them, so that a check which stopped finding anything would fail here.
func TestLockOrderCatches(t *testing.T) {
	t.Parallel()
	const src = `package gateway

type mutex struct{}

func (*mutex) Lock()   {}
func (*mutex) Unlock() {}

type routingState struct {
	mu mutex
	n  int
}

type AccountStore struct {
	mu  mutex
	own func(string) bool
	cb  func()
}

type unrecordedHolds struct{ mu mutex }

type Gateway struct {
	routingState
	accounts *AccountStore
	unrec    unrecordedHolds
}

func (rs *routingState) apply(held func(id string) bool) { rs.mu.Lock(); held("x"); rs.mu.Unlock() }
func (rs *routingState) count() int                     { rs.mu.Lock(); defer rs.mu.Unlock(); return rs.n }

func (g *Gateway) heldGood(id string) bool { return g.accounts.isHeld(id) || g.unrec.has(id) }
func (g *Gateway) heldBad(id string) bool  { return g.count() > 0 }
func (g *Gateway) sweep() {
	g.apply(g.heldGood)
	g.apply(g.heldBad)
	g.apply(func(string) bool { g.mu.Lock(); return false })
	_ = g.count() // not passed: called before apply takes the lock
	held := g.heldGood
	g.apply(held)
}

func (s *AccountStore) isHeld(string) bool  { s.mu.Lock(); defer s.mu.Unlock(); return s.own("x") }
func (s *AccountStore) notify(g *Gateway)   { s.mu.Lock(); defer s.mu.Unlock(); s.helper(g) }
func (s *AccountStore) helper(g *Gateway)   { _ = g.count() }
func (s *AccountStore) update(fn func())    { s.mu.Lock(); defer s.mu.Unlock(); fn() }
func (s *AccountStore) fire()               { s.cb() }
func (u *unrecordedHolds) has(string) bool  { u.mu.Lock(); defer u.mu.Unlock(); return false }
func (g *Gateway) edit()                    { g.accounts.update(func() { g.mu.Lock() }) }
func (g *Gateway) editGood()                { g.accounts.update(func() { _ = g.accounts.cb }) }
func (g *Gateway) editVar()                 { bad := func() { g.mu.Lock() }; g.accounts.update(bad) }
func (s *AccountStore) wrap(fn func())      { s.update(fn) } // handed on: its callers' arguments are followed
func (g *Gateway) peek()                    { g.accounts.mu.Lock(); defer g.accounts.mu.Unlock(); _ = g.count() }
func (g *Gateway) peekGood()                { g.accounts.mu.Lock(); defer g.accounts.mu.Unlock() }
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "src.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	pkg, info := typeCheckFiles(fset, []*ast.File{f})
	got := lockOrderViolations(pkg, info, map[string]*ast.File{"src.go": f})
	want := []string{
		"AccountStore.fire calls AccountStore.cb, a function-valued field",
		"AccountStore.helper reaches the routing lock: AccountStore.helper → routingState.count, which uses routingState.mu",
		"AccountStore.notify reaches the routing lock: AccountStore.notify → AccountStore.helper → routingState.count, which uses routingState.mu",
		"Gateway.heldBad (passed to routingState.apply in Gateway.sweep) reaches the routing lock: Gateway.heldBad → routingState.count, which uses routingState.mu",
		"Gateway.sweep passes held, a function in a variable, to routingState.apply",
		"Gateway.peek (uses AccountStore.mu) reaches the routing lock: Gateway.peek → routingState.count, which uses routingState.mu",
		"a function literal (passed to AccountStore.update in Gateway.edit) reaches the routing lock: it uses routingState.mu",
		"a function literal (passed to AccountStore.update in Gateway.editVar) reaches the routing lock: it uses routingState.mu",
		"a function literal (passed to routingState.apply in Gateway.sweep) reaches the routing lock: it uses routingState.mu",
	}
	for _, w := range want {
		if !slices.ContainsFunc(got, func(g string) bool { return strings.HasPrefix(g, w) }) {
			t.Errorf("missed: %s", w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %d findings, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
}

// lockOrderViolations applies TestLockOrder's rules to a type-checked package, one line per finding.
func lockOrderViolations(pkg *types.Package, info *types.Info, files map[string]*ast.File) []string {
	field := func(typ, name string) *types.Var {
		obj, _ := pkg.Scope().Lookup(typ).(*types.TypeName)
		if obj == nil {
			return nil
		}
		f, _, _ := types.LookupFieldOrMethod(obj.Type(), true, pkg, name)
		v, _ := f.(*types.Var)
		return v
	}
	routingMu := field("routingState", "mu")
	if routingMu == nil {
		return []string{"routingState.mu not found"}
	}
	sideMu := map[*types.Var]string{}
	for _, s := range lockOrderSides {
		v := field(s, "mu")
		if v == nil {
			return []string{s + ".mu not found"}
		}
		sideMu[v] = s
	}
	recvName := func(fn *types.Func) string {
		recv := fn.Type().(*types.Signature).Recv()
		if recv == nil {
			return ""
		}
		t := recv.Type()
		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
		}
		if n, ok := t.(*types.Named); ok && n.Obj().Pkg() == pkg {
			return n.Obj().Name()
		}
		return ""
	}
	funcName := func(fn *types.Func) string {
		if r := recvName(fn); r != "" {
			return r + "." + fn.Name()
		}
		return fn.Name()
	}

	// Every function declared with a body, by its object; and its name for the findings.
	decls := map[*types.Func]*ast.FuncDecl{}
	names := map[ast.Node]string{}
	var ordered []*ast.FuncDecl // in file order, files sorted: findings come out the same each run
	fileNames := make([]string, 0, len(files))
	for name := range files {
		fileNames = append(fileNames, name)
	}
	sort.Strings(fileNames)
	for _, name := range fileNames {
		for _, d := range files[name].Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			if fn, ok := info.Defs[fd.Name].(*types.Func); ok {
				decls[fn] = fd
				names[fd] = funcName(fn)
				ordered = append(ordered, fd)
			}
		}
	}

	// walk lists what body refers to (functions declared in the package), whether it uses the routing lock,
	// and the function-valued fields it calls.
	walk := func(body ast.Node) (refs []*ast.FuncDecl, takes bool, fieldCalls []string) {
		ast.Inspect(body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				if s := info.Selections[x]; s != nil && s.Kind() == types.FieldVal && s.Obj() == routingMu {
					takes = true
				}
			case *ast.Ident:
				if fn, ok := info.Uses[x].(*types.Func); ok && decls[fn] != nil {
					refs = append(refs, decls[fn])
				}
			case *ast.CallExpr:
				sel, ok := ast.Unparen(x.Fun).(*ast.SelectorExpr)
				if !ok {
					break
				}
				s := info.Selections[sel]
				if s == nil || s.Kind() != types.FieldVal {
					break
				}
				if _, isFunc := s.Obj().Type().Underlying().(*types.Signature); !isFunc {
					break
				}
				owner := s.Recv()
				if p, ok := owner.(*types.Pointer); ok {
					owner = p.Elem()
				}
				if n, ok := owner.(*types.Named); ok {
					fieldCalls = append(fieldCalls, n.Obj().Name()+"."+sel.Sel.Name)
				}
			}
			return true
		})
		return refs, takes, fieldCalls
	}

	type root struct {
		name string
		body ast.Node
	}
	var roots []root
	// passed lists the functions an argument hands over: function literals, and declared functions it
	// names without calling them there (g.nodeHeld, not g.nodeHeld(id)).
	passed := func(arg ast.Expr) (lits []*ast.FuncLit, funcs []*ast.FuncDecl, vars []*types.Var) {
		called := map[*ast.Ident]bool{}
		ast.Inspect(arg, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncLit:
				lits = append(lits, x)
				return false
			case *ast.CallExpr:
				switch f := ast.Unparen(x.Fun).(type) {
				case *ast.Ident:
					called[f] = true
				case *ast.SelectorExpr:
					called[f.Sel] = true
				}
			case *ast.Ident:
				if called[x] {
					break
				}
				switch o := info.Uses[x].(type) {
				case *types.Func:
					if decls[o] != nil {
						funcs = append(funcs, decls[o])
					}
				case *types.Var:
					if _, isFunc := o.Type().Underlying().(*types.Signature); isFunc {
						vars = append(vars, o)
					}
				}
			}
			return true
		})
		return lits, funcs, vars
	}
	var out []string
	for _, fd := range ordered {
		fn := info.Defs[fd.Name].(*types.Func)
		recv := recvName(fn)
		if slices.Contains(lockOrderSides, recv) {
			roots = append(roots, root{names[fd], fd})
		}
		// Rule 3: a function that takes the accounts side's lock itself is checked as its methods are.
		usedOutside := map[string]bool{}
		ast.Inspect(fd, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if s := info.Selections[sel]; s != nil && s.Kind() == types.FieldVal {
					if side, ok := sideMu[s.Obj().(*types.Var)]; ok && side != recv {
						usedOutside[side] = true
					}
				}
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			callee := (*types.Func)(nil)
			switch f := ast.Unparen(call.Fun).(type) {
			case *ast.Ident:
				callee, _ = info.Uses[f].(*types.Func)
			case *ast.SelectorExpr:
				callee, _ = info.Uses[f.Sel].(*types.Func)
			}
			if callee == nil {
				return true
			}
			cr := recvName(callee)
			if cr != "routingState" && !slices.Contains(lockOrderSides, cr) {
				return true
			}
			where := " (passed to " + funcName(callee) + " in " + names[fd] + ")"
			for _, arg := range call.Args {
				lits, funcs, vars := passed(arg)
				for _, v := range vars {
					if assigned := assignedLits(info, fd, v); len(assigned) > 0 {
						lits = append(lits, assigned...)
						continue
					}
					if isParam(info, fd, v) && slices.Contains(lockOrderSides, recv) && slices.Contains(lockOrderSides, cr) {
						continue // handed on: the arguments of its callers are followed
					}
					out = append(out, names[fd]+" passes "+v.Name()+", a function in a variable, to "+funcName(callee)+
						": the check cannot follow it; pass a function literal or a named function")
				}
				for _, l := range lits {
					names[l] = "a function literal" + where
					roots = append(roots, root{names[l], l})
				}
				for _, d := range funcs {
					roots = append(roots, root{names[d] + where, d})
				}
			}
			return true
		})
		for _, side := range sortedKeys(usedOutside) {
			roots = append(roots, root{names[fd] + " (uses " + side + ".mu)", fd})
		}
	}

	// Rules 1 and 2: from each root, breadth first, until a use of the routing lock.
	seenField := map[string]bool{}
	for _, r := range roots {
		parent := map[ast.Node]ast.Node{r.body: nil}
		queue := []ast.Node{r.body}
		for len(queue) > 0 {
			n := queue[0]
			queue = queue[1:]
			refs, takes, fieldCalls := walk(n)
			for _, fc := range fieldCalls {
				if _, ok := lockOrderFieldCalls[fc]; !ok && !seenField[fc] {
					seenField[fc] = true
					out = append(out, names[n]+" calls "+fc+", a function-valued field the check cannot follow, "+
						"with "+r.name+"'s lock order to keep: list it in lockOrderFieldCalls with the reason it is safe")
				}
			}
			if takes {
				if n == r.body && parent[n] == nil {
					if _, lit := n.(*ast.FuncLit); lit {
						out = append(out, r.name+" reaches the routing lock: it uses routingState.mu")
						break
					}
				}
				var path []string
				for p := n; p != nil; p = parent[p] {
					path = append(path, names[p])
				}
				slices.Reverse(path)
				out = append(out, r.name+" reaches the routing lock: "+strings.Join(path, " → ")+
					", which uses routingState.mu")
				break
			}
			for _, d := range refs {
				if _, ok := parent[d]; !ok {
					parent[d] = n
					queue = append(queue, d)
				}
			}
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// assignedLits are the function literals assigned to v in fd (v := func..., v = func..., var v = func...).
func assignedLits(info *types.Info, fd *ast.FuncDecl, v *types.Var) []*ast.FuncLit {
	var lits []*ast.FuncLit
	is := func(e ast.Expr) bool {
		id, ok := e.(*ast.Ident)
		return ok && (info.Defs[id] == v || info.Uses[id] == v)
	}
	ast.Inspect(fd, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			if len(x.Lhs) == len(x.Rhs) {
				for i, l := range x.Lhs {
					if lit, ok := x.Rhs[i].(*ast.FuncLit); ok && is(l) {
						lits = append(lits, lit)
					}
				}
			}
		case *ast.ValueSpec:
			if len(x.Names) == len(x.Values) {
				for i, name := range x.Names {
					if lit, ok := x.Values[i].(*ast.FuncLit); ok && is(name) {
						lits = append(lits, lit)
					}
				}
			}
		}
		return true
	})
	return lits
}

// isParam reports whether v is one of fd's parameters.
func isParam(info *types.Info, fd *ast.FuncDecl, v *types.Var) bool {
	for _, f := range fd.Type.Params.List {
		for _, name := range f.Names {
			if info.Defs[name] == v {
				return true
			}
		}
	}
	return false
}
