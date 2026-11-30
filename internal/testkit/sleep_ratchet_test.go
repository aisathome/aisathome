// SPDX-License-Identifier: Apache-2.0
package testkit

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// maxTestSleeps is the most time.Sleep calls the module's Go tests may have. A sleep that waits for the
// code under test is a flaky test waiting to happen: wait for the condition (Eventually, Never), or
// for an event. Lower is welcome: lower the number here in the change that lowers it. Raising it
// needs a sentence in the pull request saying why the sleep paces the test itself and waits for
// nothing.
const maxTestSleeps = 146

// TestSleepRatchet counts the calls to time.Sleep (by the package they resolve to, whatever the import
// is named) in the module's _test.go files.
func TestSleepRatchet(t *testing.T) {
	root, err := moduleRoot()
	if err != nil {
		t.Fatal(err)
	}
	perFile := map[string]int{}
	total := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		n, err := sleeps(path)
		if err != nil {
			return err
		}
		if n > 0 {
			rel, _ := filepath.Rel(root, path)
			perFile[filepath.ToSlash(rel)] = n
			total += n
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if total > maxTestSleeps {
		files := make([]string, 0, len(perFile))
		for f, n := range perFile {
			files = append(files, f+": "+strconv.Itoa(n))
		}
		sort.Strings(files)
		t.Fatalf("%d time.Sleep calls in tests, at most %d: wait for a condition (testkit.Eventually, testkit.Never) or an event instead.\n%s",
			total, maxTestSleeps, strings.Join(files, "\n"))
	}
	if total < maxTestSleeps {
		t.Logf("%d time.Sleep calls in tests, below the ratchet's %d: lower maxTestSleeps", total, maxTestSleeps)
	}
}

// sleeps counts the calls to the standard library's time.Sleep in one Go file.
func sleeps(path string) (int, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		return 0, err
	}
	names := map[string]bool{} // what the file calls the package "time"
	for _, imp := range f.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p == "time" {
			name := "time"
			if imp.Name != nil {
				name = imp.Name.Name
			}
			names[name] = true
		}
	}
	n := 0
	ast.Inspect(f, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Sleep" {
			if id, ok := sel.X.(*ast.Ident); ok && names[id.Name] {
				n++
			}
		}
		return true
	})
	return n, nil
}

// moduleRoot is the directory of the go.mod above this package.
func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fs.ErrNotExist
		}
		dir = parent
	}
}
