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

// addReturn returns the AddReturn edit with values.
func addReturn(values ...string) schemata.Edit {
	return schemata.Edit{Kind: schemata.AddReturn, Values: values}
}

// funcSite returns the AddReturn site of the function declaration name of f,
// with a mutant for each edit, from id 1.
func funcSite(t *testing.T, f *ast.File, name string, edits ...schemata.Edit) schemata.Site {
	t.Helper()
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == name {
			s := schemata.Site{Node: fn, Tok: token.FUNC}
			for i, e := range edits {
				s.Muts = append(s.Muts, schemata.Mutant{ID: i + 1, Edit: e})
			}

			return s
		}
	}
	t.Fatalf("no function %s", name)

	return schemata.Site{}
}

// TestRenderAddReturn checks the text of an AddReturn site: the statement of
// each mutant spliced after the opening brace of the function, on that line,
// and the operator sites of the body rendered as without it.
func TestRenderAddReturn(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		src     string // a file after "package p\n\n"
		fn      string
		edits   []schemata.Edit
		ops     bool // render the operator sites of the file too
		want    string
		refusal string
	}{
		"void": {
			src: "var sink int\n\nfunc f(x int) {\n\tsink = x\n}\n", fn: "f", edits: []schemata.Edit{addReturn()},
			want: "var sink int\n\nfunc f(x int) {if _zzActive == 1 { return };\n\tsink = x\n}\n",
		},
		"two_return_mutants": {
			src: "func f(x int) (int, error) {\n\treturn x, nil\n}\n", fn: "f",
			edits: []schemata.Edit{addReturn("0", "nil"), addReturn("1", "nil")},
			want:  "func f(x int) (int, error) {if _zzActive == 1 { return 0, nil };if _zzActive == 2 { return 1, nil };\n\treturn x, nil\n}\n",
		},
		"with_an_operator_site": {
			src: "func f(x int) int {\n\treturn x + 1\n}\n", fn: "f", edits: []schemata.Edit{addReturn("0")}, ops: true,
			want: "func f(x int) int {if _zzActive == 2 { return 0 };\n\treturn _zzADD_SUB(1, x, 1)\n}\n",
		},
		"method_one_line": {
			src: "type T struct{}\n\nfunc (T) M() string { return \"a\" }\n", fn: "M", edits: []schemata.Edit{addReturn(`""`)},
			want: "type T struct{}\n\nfunc (T) M() string {if _zzActive == 1 { return \"\" }; return \"a\" }\n",
		},
		"token_edit": {
			src: "func f() int { return 1 }\n", fn: "f", edits: []schemata.Edit{replace(token.ADD)},
			refusal: "edit of kind",
		},
		"value_over_lines": {
			src: "func f() int { return 1 }\n", fn: "f", edits: []schemata.Edit{addReturn("1 +\n2")},
			refusal: "over several lines",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := []byte("package p\n\n" + tc.src)
			fset := token.NewFileSet()
			f, info := typeCheck(t, fset, pkgFile, src)
			sites := []schemata.Site{funcSite(t, f, tc.fn, tc.edits...)}
			if tc.ops {
				ops, _ := discover(f)
				for i := range ops {
					for j := range ops[i].Muts {
						ops[i].Muts[j].ID += len(tc.edits)
					}
				}
				// The operator site first: the ids are not in source order.
				sites = append(ops, sites...)
				for i := range sites[0].Muts {
					sites[0].Muts[i].ID = i + 1
				}
				sites[1].Muts[0].ID = len(sites[0].Muts) + 1
			}
			out, errs := schemata.Render(fset, fset.File(f.Pos()), src, sites,
				schemata.NewRewriter(info, nil, []*ast.File{f}, testPrefix, &schemata.HelperSet{}))
			if tc.refusal != "" {
				if len(errs) != 1 || !errors.Is(errs[0].Err, schemata.ErrUnsupported) || !strings.Contains(errs[0].Err.Error(), tc.refusal) {
					t.Errorf("errors %v; want one ErrUnsupported holding %q", errs, tc.refusal)
				}
				if !bytes.Equal(out, src) {
					t.Errorf("refused site changed the file:\n%s", out)
				}

				return
			}
			if len(errs) != 0 {
				t.Fatalf("sites refused: %v", errs)
			}
			if got := strings.TrimPrefix(string(out), "package p\n\n"); got != tc.want {
				t.Errorf("rendered\n%s\nwant\n%s", got, tc.want)
			}
			if got, want := bytes.Count(out, []byte("\n")), bytes.Count(src, []byte("\n")); got != want {
				t.Errorf("rendered file has %d lines, the original %d", got, want)
			}
		})
	}
}

// TestAddReturnBehave renders the AddReturn sites of a fixture and its
// operator sites into one schema binary, and requires it to print, under
// each mutant id, what the plain mutant prints: the function with the return
// statement before its other statements.
func TestAddReturnBehave(t *testing.T) {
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

// TestRewritePackageAddReturnTypeError checks that a return statement that
// does not type-check drops its own mutant, and no other.
func TestRewritePackageAddReturnTypeError(t *testing.T) {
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
