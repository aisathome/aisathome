// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"errors"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"sort"
	"strings"
	"testing"
)

// The most the Gateway struct, and the package around it, may have of each. Lower is welcome: lower the
// number here in the change that lowers it. Raising one needs a sentence in the pull request saying why
// the new state or method cannot live in its own type, or the new file in a package of its own under
// gateway/internal (CONTRIBUTING.md, "Gateway code").
const (
	maxGatewayFiles   = 86  // non-test .go files of package gateway, on every platform
	maxGatewayFields  = 74  // fields of Gateway (an embedded struct counts as one)
	maxRoutingFields  = 10  // fields of routingState, embedded in Gateway: its fields are not counted above
	maxGatewayMethods = 214 // methods declared on Gateway or *Gateway
	maxFilesGatewayMu = 12  // non-test files that use the field Gateway.mu (lock, unlock or any other use)
	maxFilesNodeMap   = 11  // non-test files that use the field Gateway.node (index, range, len, delete, ...)
	maxUsesGatewayMu  = 50  // uses of the field Gateway.mu in non-test files (Lock, Unlock, TryLock, any other use)
	// uses of nodeConn.routing in non-test files, outside the methods of routingState and the route
	// predicates in routingPredicates: a node's routing flags are guarded by the routing lock, and pick
	// hands out the node; later steps take this to zero.
	maxUsesNodeRouting = 24
	// functions without a receiver, in non-test files, with a parameter of type Gateway or *Gateway: a
	// method of Gateway in all but name, which maxGatewayMethods does not count
	maxGatewayFuncs = 25
	// methods of other types, in non-test files, with such a parameter
	maxGatewayParamMethods = 4
	// struct types other than Gateway, in non-test files, with a field of type Gateway or *Gateway (named
	// or embedded): their methods reach every field of Gateway through it
	maxGatewayHolders = 4
	// uses of the fields Gateway.accounts, Gateway.tasks and Gateway.sci in non-test files: the stores the
	// science endpoints reach through scienceAPI's own fields (tasks_http.go); a use through the gateway
	// ties one more piece of the gateway to them
	maxUsesGatewayStores = 235
	// _test.go files of package gateway (package clause gateway, not gateway_test): an internal test can
	// reach every field of Gateway, so a new test of the gateway goes in package gateway_test and drives
	// it through its exported API, and a test of a package under gateway/internal goes in that package
	maxGatewayTestFiles = 99
)

// storeFields are the fields of Gateway whose uses maxUsesGatewayStores counts.
var storeFields = []string{"accounts", "tasks", "sci"}

// routingPredicates are the methods of route that read a node's routing flags (nodeConn.routing). They
// are called with the routing lock held and take no lock themselves, so their uses of the flags are not
// counted against maxUsesNodeRouting.
var routingPredicates = map[string]bool{"allows": true, "own": true, "gatedBy": true, "scienceGated": true}

// TestGatewayRatchets keeps the Gateway struct and its package from growing: the package's files, the
// struct's fields and methods, the files that reach its routing lock (mu) and its node map (node)
// directly, and the uses of that lock. Every file of the package shares one namespace and can reach
// every field of Gateway, so a file added here is code the compiler keeps apart from nothing; a package
// under gateway/internal has a boundary. A use inside
// a method of routingState, the type that owns them, does not count: those are the routing state's own.
// It also counts the uses of a node's routing flags (nodeConn.routing) outside that type's methods and
// the route predicates that read them under its lock (routingPredicates). A routing: key in a nodeConn
// literal is not a use: it sets the flags of a node not yet shared (connector.pilotProbe).
//
// Three more numbers keep code from going around the cap on methods: the functions without a receiver
// that take the gateway as a parameter (func f(g *Gateway, ...)), the methods of other types that do, and
// the struct types that hold a pointer back to it. All reach all of Gateway, as a method does. They count
// by the type the parameter or field resolves to, whatever it is named and through an alias; a function
// counts once however many such parameters it has, and a type declared inside a function counts too. A
// function literal, and a parameter or field whose type only contains Gateway (a slice, a func, a defined
// pointer type), do not count.
//
// Two more keep the gateway's tests and its stores from spreading: the uses of the stores Gateway holds
// for the science endpoints (accounts, tasks, sci), counted by the field they resolve to as the uses of
// mu are (a key of a Gateway literal that sets one counts too), and the test files of package gateway
// itself.
//
// It parses the package's non-test files as the Linux build sees them and type-checks them with go/types,
// so a use counts by the field it resolves to, whatever the variable is called (g.mu, gw.mu, rl.g.mu) and
// however the line is written; a field named mu or node of another type does not count. Imports are not
// loaded (only this package's own types matter, and the test stays fast and needs no toolchain), so a
// selector named mu or node whose operand's type comes from an import cannot be resolved: it counts too,
// and a gap in the typing can only raise a count, never hide a use.
func TestGatewayRatchets(t *testing.T) {
	t.Parallel()
	pkg, info, files := typeCheckGateway(t)
	obj, _ := pkg.Scope().Lookup("Gateway").(*types.TypeName)
	if obj == nil {
		t.Fatal("type Gateway not found")
	}
	named := obj.Type().(*types.Named)
	st := named.Underlying().(*types.Struct)
	// mu and node are Gateway's own fields or promoted from an embedded struct (routingState): a use
	// counts by the field it resolves to either way.
	fields := map[*types.Var]string{}
	for _, name := range []string{"mu", "node"} {
		if f, _, _ := types.LookupFieldOrMethod(named, true, pkg, name); f != nil {
			if v, ok := f.(*types.Var); ok && v.IsField() {
				fields[v] = name
			}
		}
	}
	if len(fields) != 2 {
		t.Fatal("Gateway's fields mu and node not found")
	}
	stores, storeNames := map[*types.Var]bool{}, map[string]bool{}
	for _, name := range storeFields {
		if f, _, _ := types.LookupFieldOrMethod(named, true, pkg, name); f != nil {
			if v, ok := f.(*types.Var); ok && v.IsField() {
				stores[v], storeNames[name] = true, true
			}
		}
	}
	if len(stores) != len(storeFields) {
		t.Fatalf("Gateway's fields %v not all found", storeFields)
	}
	rsObj, _ := pkg.Scope().Lookup("routingState").(*types.TypeName)
	if rsObj == nil {
		t.Fatal("type routingState not found")
	}
	rs := rsObj.Type().Underlying().(*types.Struct)

	ncObj, _ := pkg.Scope().Lookup("nodeConn").(*types.TypeName)
	if ncObj == nil {
		t.Fatal("type nodeConn not found")
	}
	routingField, _, _ := types.LookupFieldOrMethod(ncObj.Type(), true, pkg, "routing")
	if v, ok := routingField.(*types.Var); !ok || !v.IsField() {
		t.Fatal("nodeConn's field routing not found")
	}
	routeObj, _ := pkg.Scope().Lookup("route").(*types.TypeName)
	if routeObj == nil {
		t.Fatal("type route not found")
	}
	for name := range routingPredicates {
		if m, _, _ := types.LookupFieldOrMethod(types.NewPointer(routeObj.Type()), true, pkg, name); m == nil {
			t.Errorf("routingPredicates names %s, which is not a method of route: update the list", name)
		}
	}

	uses := map[string]map[string]bool{"mu": {}, "node": {}} // field -> files that use it
	count := map[string]int{}                                // field -> uses, across all files
	for name, f := range files {
		for _, decl := range f.Decls {
			// own: a method of routingState, whose uses of its own fields do not count; predicate: a
			// route predicate of routingPredicates, whose uses of nodeConn.routing do not count.
			own, predicate := false, false
			if fd, ok := decl.(*ast.FuncDecl); ok && fd.Recv != nil && len(fd.Recv.List) == 1 {
				switch receiverType(fd.Recv.List[0].Type) {
				case "routingState":
					own = true
				case "route":
					predicate = routingPredicates[fd.Name.Name]
				}
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				// A key of a Gateway literal sets a store as a use reads one. A Gateway literal is always
				// of this package's type, so its keys always resolve.
				if kv, ok := n.(*ast.KeyValueExpr); ok {
					if id, ok := kv.Key.(*ast.Ident); ok {
						if v, ok := info.Uses[id].(*types.Var); ok && stores[v] {
							count["stores"]++
						}
					}
					return true
				}
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				s := info.Selections[sel]
				switch {
				case s != nil && s.Kind() == types.FieldVal:
					if s.Obj() == routingField {
						if !own && !predicate {
							count["routing"]++
						}
					} else if field, ok := fields[s.Obj().(*types.Var)]; ok && !own {
						uses[field][name] = true
						count[field]++
					} else if stores[s.Obj().(*types.Var)] {
						count["stores"]++
					}
				case s == nil && (uses[sel.Sel.Name] != nil || sel.Sel.Name == "routing" || storeNames[sel.Sel.Name]):
					// Not resolved: a qualified name (pkg.mu), or an operand whose type comes from an import.
					if id, ok := sel.X.(*ast.Ident); ok {
						if _, isPkg := info.Uses[id].(*types.PkgName); isPkg {
							return true
						}
					}
					switch {
					case sel.Sel.Name == "routing":
						if !own && !predicate {
							count["routing"]++
						}
					case storeNames[sel.Sel.Name]:
						count["stores"]++
					case !own:
						uses[sel.Sel.Name][name] = true
						count[sel.Sel.Name]++
					}
				}
				return true
			})
		}
	}

	// funcs: the functions without a receiver that take the gateway; methods: the methods of other types
	// that do; holders: the struct types that hold it. The maps name them for the failure message; the
	// numbers are counted apart, since two declarations in one file may share a name (methods of two
	// types, types declared in two functions).
	funcs, methods, holders := map[string]bool{}, map[string]bool{}, map[string]bool{}
	nFuncs, nMethods, nHolders := 0, 0, 0
	isGateway := func(typ types.Type) bool {
		if p, ok := types.Unalias(typ).(*types.Pointer); ok {
			typ = p.Elem()
		}
		return types.Unalias(typ) == types.Type(named)
	}
	for name, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncDecl:
				fn, _ := info.Defs[x.Name].(*types.Func)
				if fn == nil {
					return true
				}
				sig := fn.Type().(*types.Signature)
				into, n, what := funcs, &nFuncs, x.Name.Name
				if recv := sig.Recv(); recv != nil {
					if isGateway(recv.Type()) {
						return true // counted by maxGatewayMethods
					}
					into, n, what = methods, &nMethods, receiverType(x.Recv.List[0].Type)+"."+what
				}
				for i := 0; i < sig.Params().Len(); i++ {
					if isGateway(sig.Params().At(i).Type()) {
						into[name+": "+what] = true
						*n++
						break
					}
				}
			case *ast.TypeSpec:
				tn, _ := info.Defs[x.Name].(*types.TypeName)
				if tn == nil || tn == obj {
					return true
				}
				// An alias counts only when it names a struct written in place (type h = struct{...}): an
				// alias of a declared type is that type, counted where it is declared.
				typ := tn.Type()
				if tn.IsAlias() {
					typ = types.Unalias(typ)
				} else {
					typ = typ.Underlying()
				}
				if s, ok := typ.(*types.Struct); ok {
					for i := 0; i < s.NumFields(); i++ {
						if isGateway(s.Field(i).Type()) {
							holders[name+": "+x.Name.Name] = true
							nHolders++
							break
						}
					}
				}
			}
			return true
		})
	}

	const (
		fileHint = "Code that needs none of the gateway's core types goes in a package of its own under\n" +
			"gateway/internal. Raising this needs a sentence in the pull request saying which of those types\n" +
			"the new file needs (CONTRIBUTING.md, \"Gateway code\")."
		growHint = "Raising one needs a sentence in the pull request saying why the new state or method cannot\n" +
			"live in its own type (CONTRIBUTING.md, \"Gateway code\")."
		lockHint = "The routing state is moving behind one type whose own methods alone take this lock: new code\n" +
			"goes through that type's operations instead of locking g.mu itself, and a decision on guarded\n" +
			"state re-reads it under the lock where the decision is made (CONTRIBUTING.md, \"A snapshot is\n" +
			"advisory\")."
		reachHint = "A function that takes the gateway, or a type that holds it, reaches all of Gateway, as a method\n" +
			"does. New code keeps its state in its own type and asks the rest of the gateway for the few things\n" +
			"it needs through a small interface that Gateway implements, as scienceAPI does with scienceHost\n" +
			"(tasks_http.go). This number only goes down (CONTRIBUTING.md, \"Gateway code\")."
		storeHint = "New code that needs the accounts, the task queues or the science database takes them as fields\n" +
			"of its own type, as scienceAPI does, instead of reaching them through the gateway. This number only\n" +
			"goes down (CONTRIBUTING.md, \"Gateway code\")."
		testHint = "A new test of the gateway goes in package gateway_test and drives it through its exported API; a\n" +
			"test of a package under gateway/internal goes in that package (CONTRIBUTING.md, \"Gateway code\")."
	)
	check := func(what string, got, limit int, files map[string]bool, hint string) {
		t.Helper()
		switch {
		case got > limit:
			list := ""
			if files != nil {
				list = " (" + strings.Join(sortedKeys(files), ", ") + ")"
			}
			t.Errorf("%s: %d, more than the %d this test allows%s.\n"+
				"Lower numbers are welcome, and the number should then be lowered in this test.\n%s",
				what, got, limit, list, hint)
		case got < limit:
			t.Logf("%s: %d, below the %d allowed: lower the number in this test", what, got, limit)
		}
	}
	check("non-test files of package gateway", countGatewayFiles(t), maxGatewayFiles, nil, fileHint)
	check("fields of Gateway", st.NumFields(), maxGatewayFields, nil, growHint)
	check("fields of routingState", rs.NumFields(), maxRoutingFields, nil, growHint)
	check("methods of Gateway", named.NumMethods(), maxGatewayMethods, nil, growHint)
	check("non-test files using Gateway.mu", len(uses["mu"]), maxFilesGatewayMu, uses["mu"], growHint)
	check("non-test files using Gateway.node", len(uses["node"]), maxFilesNodeMap, uses["node"], growHint)
	check("uses of Gateway.mu in non-test files", count["mu"], maxUsesGatewayMu, nil, lockHint)
	check("uses of nodeConn.routing outside routingState and the route predicates", count["routing"],
		maxUsesNodeRouting, nil, lockHint)
	check("functions without a receiver that take the gateway", nFuncs, maxGatewayFuncs, funcs, reachHint)
	check("methods of other types that take the gateway", nMethods, maxGatewayParamMethods, methods, reachHint)
	check("struct types that hold the gateway", nHolders, maxGatewayHolders, holders, reachHint)
	check("uses of Gateway.accounts, Gateway.tasks and Gateway.sci in non-test files", count["stores"],
		maxUsesGatewayStores, nil, storeHint)
	check("test files of package gateway", countGatewayTestFiles(t), maxGatewayTestFiles, nil, testHint)
}

// countGatewayFiles is the number of non-test .go files in this directory, whatever platform they build
// for.
func countGatewayFiles(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if name := e.Name(); !e.IsDir() && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			n++
		}
	}
	return n
}

// countGatewayTestFiles is the number of _test.go files in this directory whose package clause is
// gateway (not gateway_test), whatever platform they build for.
func countGatewayTestFiles(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	n := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.PackageClauseOnly)
		if err != nil {
			t.Fatal(err)
		}
		if f.Name.Name == "gateway" {
			n++
		}
	}
	return n
}

// receiverType is the name of a method's receiver type: T for T, *T, T[P] and *T[P].
func receiverType(e ast.Expr) string {
	if star, ok := e.(*ast.StarExpr); ok {
		e = star.X
	}
	switch x := e.(type) {
	case *ast.IndexExpr:
		e = x.X
	case *ast.IndexListExpr:
		e = x.X
	}
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

// typeCheckGateway parses this package's non-test files for linux/amd64 and type-checks them without
// loading their imports. The errors that follow from the missing imports are expected and ignored.
func typeCheckGateway(t *testing.T) (*types.Package, *types.Info, map[string]*ast.File) {
	t.Helper()
	ctxt := build.Default
	ctxt.GOOS, ctxt.GOARCH = "linux", "amd64"
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	var list []*ast.File
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if ok, err := ctxt.MatchFile(".", name); err != nil {
			t.Fatal(err)
		} else if !ok {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = f
		list = append(list, f)
	}
	pkg, info := typeCheckFiles(fset, list)
	return pkg, info, files
}

// typeCheckFiles type-checks list as package gateway without loading its imports, recording the
// selections, the uses and the definitions of identifiers.
func typeCheckFiles(fset *token.FileSet, list []*ast.File) (*types.Package, *types.Info) {
	conf := types.Config{Importer: noImports{}, Error: func(error) {}}
	info := &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}, Uses: map[*ast.Ident]types.Object{},
		Defs: map[*ast.Ident]types.Object{}}
	pkg, _ := conf.Check("gateway", fset, list, info)
	return pkg, info
}

// noImports loads no package; go/types then stands in a placeholder for each import.
type noImports struct{}

func (noImports) Import(string) (*types.Package, error) {
	return nil, errors.New("imports are not loaded")
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
