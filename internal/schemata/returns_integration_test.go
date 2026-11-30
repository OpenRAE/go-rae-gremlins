//go:build integration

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

package schemata_test

import (
	"bytes"
	"context"
	"errors"
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// TestFeatureAddReturnBehave renders the AddReturn sites of a fixture and its
// operator sites into one schema binary, and requires it to print, under
// each mutant id, what the plain mutant prints: the function with the return
// statement before its other statements.
func TestFeatureAddReturnBehave(t *testing.T) {
	t.Parallel()
	src := []byte(`package p

import "fmt"

var log []string

// Note appends to log.
func Note(s string) {
	log = append(log, s)
}

// Pair returns x+1 and an error for a negative x.
func Pair(x int) (int, error) {
	if x < 0 {
		return 0, fmt.Errorf("negative")
	}
	return x + 1, nil
}

// Named has named results.
func Named(ok bool) (n int, s string) {
	n, s = 7, "seven"
	if !ok {
		n = 0
	}
	return
}
`)
	driver := []byte(`package p

import (
	"fmt"
	"testing"
)

func TestPrint(t *testing.T) {
	Note("a")
	fmt.Println("Note:", log)
	v, err := Pair(2)
	fmt.Println("Pair:", v, err)
	v, err = Pair(-1)
	fmt.Println("PairNeg:", v, err != nil)
	n, s := Named(true)
	fmt.Println("Named:", n, s)
}
`)
	fset := token.NewFileSet()
	f, info := typeCheck(t, fset, pkgFile, src)
	sites, plain := discoverFor(f, []mutation{arithmeticBase, conditionalsBoundary})
	type ret struct {
		fn   string
		edit schemata.Edit
	}
	rets := []ret{
		{"Note", addReturn()}, {"Pair", addReturn("0", "nil")}, {"Pair", addReturn("1", "nil")},
		{"Named", addReturn("0", `""`)}, {"Named", addReturn("1", `"A"`)},
	}
	next := len(plain) + 1
	byFn := map[string]*schemata.Site{}
	var order []string
	for _, r := range rets {
		s, ok := byFn[r.fn]
		if !ok {
			fs := funcSite(t, f, r.fn)
			s = &fs
			byFn[r.fn] = s
			order = append(order, r.fn)
		}
		s.Muts = append(s.Muts, schemata.Mutant{ID: next, Edit: r.edit})
		next++
	}
	for _, fn := range order {
		sites = append(sites, *byFn[fn])
	}
	h := &schemata.HelperSet{}
	out, errs := schemata.Render(fset, fset.File(f.Pos()), src, sites, schemata.NewRewriter(info, nil, []*ast.File{f}, testPrefix, h))
	if len(errs) != 0 {
		t.Fatalf("sites refused: %v", errs)
	}
	schemaBin := buildFixture(t, map[string][]byte{pkgFile: out, pkgTestFile: driver, schemataFile: helperFile(t, h, "p", testPrefix)})
	orig := runFixture(t, buildFixture(t, map[string][]byte{pkgFile: src, pkgTestFile: driver}))
	if got := runFixture(t, schemaBin); !bytes.Equal(got, orig) {
		t.Errorf("schema without a mutant printed\n%s\nthe original printed\n%s", got, orig)
	}
	for _, p := range plain {
		t.Run("op"+strconv.Itoa(p.id), func(t *testing.T) {
			t.Parallel()
			want := runFixture(t, buildFixture(t, map[string][]byte{pkgFile: p.apply(fset, src), pkgTestFile: driver}))
			if got := runFixture(t, schemaBin, "GREMLINS_MUTANT="+strconv.Itoa(p.id)); !bytes.Equal(got, want) {
				t.Errorf("schema with mutant %d printed\n%s\nthe plain mutant printed\n%s", p.id, got, want)
			}
		})
	}
	for _, fn := range order {
		s := byFn[fn]
		decl, ok := s.Node.(*ast.FuncDecl)
		if !ok {
			t.Fatalf("site of %s is a %T", fn, s.Node)
		}
		for _, m := range s.Muts {
			t.Run(fn+strconv.Itoa(m.ID), func(t *testing.T) {
				t.Parallel()
				stmt := "return"
				if len(m.Edit.Values) > 0 {
					stmt += " " + strings.Join(m.Edit.Values, ", ")
				}
				off := fset.Position(decl.Body.Lbrace).Offset + 1
				mutated := slices.Concat(src[:off:off], []byte(stmt+";"), src[off:])
				want := runFixture(t, buildFixture(t, map[string][]byte{pkgFile: mutated, pkgTestFile: driver}))
				if bytes.Equal(want, orig) {
					t.Fatalf("plain mutant %d prints what the original prints: the fixture does not observe it", m.ID)
				}
				if got := runFixture(t, schemaBin, "GREMLINS_MUTANT="+strconv.Itoa(m.ID)); !bytes.Equal(got, want) {
					t.Errorf("schema with mutant %d printed\n%s\nthe plain mutant printed\n%s", m.ID, got, want)
				}
			})
		}
	}
}

// TestFeatureRewritePackageAddReturnTypeError checks that a return statement that
// does not type-check drops its own mutant, and no other.
func TestFeatureRewritePackageAddReturnTypeError(t *testing.T) {
	t.Parallel()
	src := "package p\n\nfunc F(x int) int {\n\treturn x + 1\n}\n"
	dir := writeModule(t, map[string][]byte{
		pkgFile:     []byte(src),
		pkgTestFile: []byte("package p\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { _ = F(1) }\n"),
	})
	pkg := loadPkg(t, dir, ".")
	sites := pkgSites(pkg)
	fs := funcSite(t, pkg.Syntax[0], "F", addReturn("0"), addReturn(`"A"`))
	for i := range fs.Muts {
		fs.Muts[i].ID = 100 + i
	}
	sites = append(sites, fs)
	_, placed, dropped := schemata.RewritePackage(context.Background(), pkg, sites, "")
	if len(dropped) != 1 || len(dropped[0].Site.Muts) != 1 || dropped[0].Site.Muts[0].ID != 101 || !errors.Is(dropped[0].Err, schemata.ErrTypeCheck) {
		t.Fatalf("dropped %v, want mutant 101 alone, for a type error", dropped)
	}
	var ids []int
	for _, s := range placed {
		for _, m := range s.Muts {
			ids = append(ids, m.ID)
		}
	}
	slices.Sort(ids)
	if want := []int{1, 100}; !slices.Equal(ids, want) {
		t.Errorf("placed %v, want %v", ids, want)
	}
}
