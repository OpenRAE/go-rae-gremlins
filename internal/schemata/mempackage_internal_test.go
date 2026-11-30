/*
 * Copyright 2026 The Gremlins Authors
 *
 *    Licensed under the Apache License, Version 2.0 (the "License");
 *    you may not use this file except in compliance with the License.
 *    You may obtain a copy of the License at
 *
 *        http://www.apache.org/licenses/LICENSE-2.0
 *
 *    Unless required by applicable law or agreed to in writing, software
 *    distributed under the License is distributed on an "AS IS" BASIS,
 *    WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *    See the License for the specific language governing permissions and
 *    limitations under the License.
 */

package schemata

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

// The tests of this file load and type-check packages in the process, with
// the same results as go/packages and the go command give for the small
// fixtures, so that they run no subprocess.

// stubPackages are the sources of the imports that the fixtures use.
var stubPackages = map[string]string{
	"math":    "package math\n\nconst MaxInt8 = 1<<7 - 1\n\nconst MaxFloat64 = 0x1p1023 * (1 + (1 - 0x1p-52))\n\nfunc Abs(x float64) float64 { return x }\n",
	"strings": "package strings\n\nfunc ToUpper(s string) string { return s }\n",
	"os":      "package os\n\nfunc Getenv(key string) string { return key }\n",
	"strconv": "package strconv\n\nfunc Atoi(s string) (int, error) { return len(s), nil }\n",
}

// stubImporter type-checks the stub of an imported package.
type stubImporter struct {
	done map[string]*types.Package
}

func (s *stubImporter) Import(path string) (*types.Package, error) {
	if p, ok := s.done[path]; ok {
		return p, nil
	}
	src, ok := stubPackages[path]
	if !ok {
		return nil, fmt.Errorf("no stub of package %q", path)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path+".go", src, 0)
	if err != nil {
		return nil, err
	}
	p, err := (&types.Config{}).Check(path, fset, []*ast.File{f}, nil)
	if err != nil {
		return nil, err
	}
	if s.done == nil {
		s.done = map[string]*types.Package{}
	}
	s.done[path] = p

	return p, nil
}

// writePackage writes the files of a fixture package into a new directory,
// with a go.mod of goVersion when goVersion is not empty, and returns its
// real path.
func writePackage(t *testing.T, goVersion string, files map[string]string) string {
	t.Helper()
	dir, err := RealDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if goVersion != "" {
		files["go.mod"] = "module example.com/p\n\ngo " + goVersion + "\n"
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return dir
}

// memPackage loads the package in dir in the process, as loadPackages
// loads it: its non-test Go files, parsed with comments and type-checked.
func memPackage(t *testing.T, dir, pkgPath string) *packages.Package {
	t.Helper()
	fset := token.NewFileSet()
	files, err := parseDir(fset, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Implicits:  map[ast.Node]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Scopes:     map[ast.Node]*types.Scope{},
		Instances:  map[*ast.Ident]types.Instance{},
	}
	sizes := types.SizesFor("gc", "amd64")
	conf := types.Config{Importer: &stubImporter{}, Sizes: sizes}
	tpkg, err := conf.Check(pkgPath, fset, files, info)
	if err != nil {
		t.Fatalf("type-check %s: %v", dir, err)
	}

	return &packages.Package{
		ID: pkgPath, PkgPath: pkgPath, Name: tpkg.Name(), Dir: dir,
		Fset: fset, Syntax: files, Types: tpkg, TypesInfo: info, TypesSizes: sizes,
	}
}

// parseDir parses the non-test Go files of dir, each from overlay when it
// names the file, and the files that overlay adds to dir.
func parseDir(fset *token.FileSet, dir string, overlay map[string][]byte) ([]*ast.File, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go") {
			names = append(names, filepath.Join(dir, e.Name()))
		}
	}
	for p := range overlay {
		if filepath.Dir(p) == dir && !slices.Contains(names, p) {
			names = append(names, p)
		}
	}
	slices.Sort(names)
	files := make([]*ast.File, 0, len(names))
	for _, name := range names {
		var src any
		if content, ok := overlay[name]; ok {
			src = content
		}
		f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}

	return files, nil
}

// memTypeCheck is a typeCheckFunc that type-checks the package in dir in the
// process, with overlay laid over its files, and gives each error the raw
// position typeCheck gives it.
func memTypeCheck(_ context.Context, dir string, overlay map[string][]byte, _ string) ([]typeError, error) {
	fset := token.NewFileSet()
	files, err := parseDir(fset, dir, overlay)
	if err != nil {
		return nil, err
	}
	var out []typeError
	conf := types.Config{
		Importer: &stubImporter{},
		Sizes:    types.SizesFor("gc", "amd64"),
		Error: func(err error) {
			var te types.Error
			if errors.As(err, &te) {
				pos := te.Fset.PositionFor(te.Pos, false)
				out = append(out, typeError{file: pos.Filename, offset: pos.Offset, msg: te.Error()})
			}
		},
	}
	// conf.Error collects each error; Check returns the first of them.
	if _, err := conf.Check("example.com/p", fset, files, nil); err != nil && len(out) == 0 {
		return nil, err
	}

	return out, nil
}

// nodeAt returns the first node of pkg for which keep is true.
func nodeAt(t *testing.T, pkg *packages.Package, keep func(ast.Node) bool) ast.Node {
	t.Helper()
	var found ast.Node
	for _, f := range pkg.Syntax {
		ast.Inspect(f, func(n ast.Node) bool {
			if found == nil && n != nil && keep(n) {
				found = n
			}

			return found == nil
		})
	}
	if found == nil {
		t.Fatal("no node of the fixture matches")
	}

	return found
}

// opSite returns the site of the first binary or unary expression of pkg
// with the operator tok, with a mutant for each edit, from id first.
func opSite(t *testing.T, pkg *packages.Package, tok token.Token, first int, edits ...Edit) Site {
	t.Helper()
	n := nodeAt(t, pkg, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BinaryExpr:
			return n.Op == tok
		case *ast.UnaryExpr:
			return n.Op == tok
		}

		return false
	})
	s := Site{Node: n, Tok: tok}
	for i, e := range edits {
		s.Muts = append(s.Muts, Mutant{ID: first + i, Edit: e})
	}

	return s
}

// tokEdit returns the edit that replaces an operator with to.
func tokEdit(to token.Token) Edit {
	return Edit{Kind: ReplaceToken, To: to}
}
