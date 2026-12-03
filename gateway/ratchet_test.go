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

// The most the Gateway struct may have of each. Lower is welcome: lower the number here in the change
// that lowers it. Raising one needs a sentence in the pull request saying why the new state or method
// cannot live in its own type (CONTRIBUTING.md, "Gateway code").
const (
	maxGatewayFields  = 74  // fields of Gateway (an embedded struct counts as one)
	maxRoutingFields  = 10  // fields of routingState, embedded in Gateway: its fields are not counted above
	maxGatewayMethods = 272 // methods declared on Gateway or *Gateway
	maxFilesGatewayMu = 17  // non-test files that use the field Gateway.mu (lock, unlock or any other use)
	maxFilesNodeMap   = 15  // non-test files that use the field Gateway.node (index, range, len, delete, ...)
	maxUsesGatewayMu  = 114 // uses of the field Gateway.mu in non-test files (Lock, Unlock, TryLock, any other use)
)

// TestGatewayRatchets keeps the Gateway struct from growing: its fields, its methods, the files that
// reach its routing lock (mu) and its node map (node) directly, and the uses of that lock.
//
// It parses the package's non-test files as the Linux build sees them and type-checks them with go/types,
// so a use counts by the field it resolves to, whatever the variable is called (g.mu, gw.mu, rl.g.mu) and
// however the line is written; a field named mu or node of another type does not count. Imports are not
// loaded (only this package's own types matter, and the test stays fast and needs no toolchain), so a
// selector named mu or node whose operand's type comes from an import cannot be resolved: it counts too,
// and a gap in the typing can only raise a count, never hide a use.
func TestGatewayRatchets(t *testing.T) {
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
	rsObj, _ := pkg.Scope().Lookup("routingState").(*types.TypeName)
	if rsObj == nil {
		t.Fatal("type routingState not found")
	}
	rs := rsObj.Type().Underlying().(*types.Struct)

	uses := map[string]map[string]bool{"mu": {}, "node": {}} // field -> files that use it
	count := map[string]int{}                                // field -> uses, across all files
	for name, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			s := info.Selections[sel]
			switch {
			case s != nil && s.Kind() == types.FieldVal:
				if field, ok := fields[s.Obj().(*types.Var)]; ok {
					uses[field][name] = true
					count[field]++
				}
			case s == nil && uses[sel.Sel.Name] != nil:
				// Not resolved: a qualified name (pkg.mu), or an operand whose type comes from an import.
				if id, ok := sel.X.(*ast.Ident); ok {
					if _, isPkg := info.Uses[id].(*types.PkgName); isPkg {
						return true
					}
				}
				uses[sel.Sel.Name][name] = true
				count[sel.Sel.Name]++
			}
			return true
		})
	}

	const (
		growHint = "Raising one needs a sentence in the pull request saying why the new state or method cannot\n" +
			"live in its own type (CONTRIBUTING.md, \"Gateway code\")."
		lockHint = "The routing state is moving behind one type whose own methods alone take this lock: new code\n" +
			"goes through that type's operations instead of locking g.mu itself, and a decision on guarded\n" +
			"state re-reads it under the lock where the decision is made (CONTRIBUTING.md, \"A snapshot is\n" +
			"advisory\")."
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
	check("fields of Gateway", st.NumFields(), maxGatewayFields, nil, growHint)
	check("fields of routingState", rs.NumFields(), maxRoutingFields, nil, growHint)
	check("methods of Gateway", named.NumMethods(), maxGatewayMethods, nil, growHint)
	check("non-test files using Gateway.mu", len(uses["mu"]), maxFilesGatewayMu, uses["mu"], growHint)
	check("non-test files using Gateway.node", len(uses["node"]), maxFilesNodeMap, uses["node"], growHint)
	check("uses of Gateway.mu in non-test files", count["mu"], maxUsesGatewayMu, nil, lockHint)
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
	conf := types.Config{Importer: noImports{}, Error: func(error) {}}
	info := &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}, Uses: map[*ast.Ident]types.Object{}}
	pkg, _ := conf.Check("gateway", fset, list, info)
	return pkg, info, files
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
