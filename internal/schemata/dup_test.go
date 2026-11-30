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
	"errors"
	"go/ast"
	"go/token"
	"slices"
	"strings"
	"testing"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// beforeDuplicates is a rendered file without the function duplicates
// Render appends after its last line: the part whose lines must be the
// original's, one for one.
func beforeDuplicates(out []byte) []byte {
	if i := bytes.Index(out, []byte("\n\n//line :")); i >= 0 {
		return out[:i+1]
	}

	return out
}

// dupCase is a compile-time site and the file Render makes of it.
type dupCase struct {
	src  string // a file after "package p\n\n"
	tok  token.Token
	muts []mutation
	want string // the rendered file after "package p\n\n"; "" with refusal
	// refusal is a text the SiteError must hold when the site is refused.
	refusal string
}

// TestFeatureRenderDup checks the text of a duplicated function: the jump spliced
// after the original's opening brace, unnamed and blank parameters named in
// both, and the copy -- with only the site's operator mutated -- appended
// after a line directive that gives it the original's position.
func TestFeatureRenderDup(t *testing.T) {
	t.Parallel()
	ab := arithmeticBase
	cb := conditionalsBoundary
	cn := conditionalsNegation
	cases := map[string]dupCase{
		"const_decl": {
			src: "func f() int {\n\tconst k = 1 + 2\n\treturn k\n}\n", tok: token.ADD, muts: []mutation{ab},
			want: "func f() int {if _zzActive == 1 { return _zz_D1_f() };\n\tconst k = 1 + 2\n\treturn k\n}\n" +
				"\n//line :3:1\nfunc _zz_D1_f() int {\n\tconst k = 1 - 2\n\treturn k\n}\n",
		},
		"no_results": {
			src: "var sink int\n\nfunc f() {\n\tvar a [2 * 2]int\n\tsink = len(a)\n}\n", tok: token.MUL, muts: []mutation{ab},
			want: "var sink int\n\nfunc f() {if _zzActive == 1 { _zz_D1_f(); return };\n\tvar a [2 * 2]int\n\tsink = len(a)\n}\n" +
				"\n//line :5:1\nfunc _zz_D1_f() {\n\tvar a [2 / 2]int\n\tsink = len(a)\n}\n",
		},
		"two_dup_mutants": {
			src: "func f() bool { const k = 6 < 2; return k }\n", tok: token.LSS, muts: []mutation{cb, cn},
			want: "func f() bool {if _zzActive == 1 { return _zz_D1_f() };if _zzActive == 2 { return _zz_D2_f() }; const k = 6 < 2; return k }\n" +
				"\n//line :3:1\nfunc _zz_D1_f() bool { const k = 6 <= 2; return k }\n" +
				"\n//line :3:1\nfunc _zz_D2_f() bool { const k = 6 >= 2; return k }\n",
		},
		"double_negation": {
			src: "func f() bool { const k = !true; return k }\n", tok: token.NOT, muts: []mutation{invertLogical},
			want: "func f() bool {if _zzActive == 1 { return _zz_D1_f() }; const k = !true; return k }\n" +
				"\n//line :3:1\nfunc _zz_D1_f() bool { const k = !!true; return k }\n",
		},
		"method_unnamed": {
			src: "type T struct{}\n\nfunc (T) M(int, string) int { const k = 3 - 1; return k }\n", tok: token.SUB, muts: []mutation{ab},
			want: "type T struct{}\n\nfunc (_zz_a0 T) M(_zz_a1 int, _zz_a2 string) int {if _zzActive == 1 { return _zz_a0._zz_D1_M(_zz_a1, _zz_a2) }; const k = 3 - 1; return k }\n" +
				"\n//line :5:1\nfunc (_zz_a0 T) _zz_D1_M(_zz_a1 int, _zz_a2 string) int { const k = 3 + 1; return k }\n",
		},
		"blank_params_named_results": {
			src: "type T struct{}\n\nfunc (_ *T) M(a, _ int) (r int) { r = len([...]int{1 + 1: 7}) - a; return }\n", tok: token.ADD, muts: []mutation{ab},
			want: "type T struct{}\n\nfunc (_zz_a0 *T) M(a, _zz_a2 int) (r int) {if _zzActive == 1 { return _zz_a0._zz_D1_M(a, _zz_a2) }; r = len([...]int{1 + 1: 7}) - a; return }\n" +
				"\n//line :5:1\nfunc (_zz_a0 *T) _zz_D1_M(a, _zz_a2 int) (r int) { r = len([...]int{1 - 1: 7}) - a; return }\n",
		},
		"generic_variadic": {
			src: "func G[E any, F ~int](f F, xs ...E) int { var a [2 + 2]E; return len(a) + len(xs) + int(f) }\n", tok: token.ADD, muts: []mutation{ab},
			want: "func G[E any, F ~int](f F, xs ...E) int {if _zzActive == 1 { return _zz_D1_G[E, F](f, xs...) }; var a [2 + 2]E; return len(a) + len(xs) + int(f) }\n" +
				"\n//line :3:1\nfunc _zz_D1_G[E any, F ~int](f F, xs ...E) int { var a [2 - 2]E; return len(a) + len(xs) + int(f) }\n",
		},
		"map_key": {
			src: "func f() map[int]bool { return map[int]bool{2 - 1: true} }\n", tok: token.SUB, muts: []mutation{ab},
			want: "func f() map[int]bool {if _zzActive == 1 { return _zz_D1_f() }; return map[int]bool{2 - 1: true} }\n" +
				"\n//line :3:1\nfunc _zz_D1_f() map[int]bool { return map[int]bool{2 + 1: true} }\n",
		},
		"in_func_literal": {
			src: "func f() int {\n\treturn func() int { const k = 2 * 3; return k }()\n}\n", tok: token.MUL, muts: []mutation{ab},
			want: "func f() int {if _zzActive == 1 { return _zz_D1_f() };\n\treturn func() int { const k = 2 * 3; return k }()\n}\n" +
				"\n//line :3:1\nfunc _zz_D1_f() int {\n\treturn func() int { const k = 2 / 3; return k }()\n}\n",
		},
		// recover only in a closure the function defers, or a shadowing
		// local named recover: the function is still duplicated.
		"recover_in_closure": {
			src: "func f() (r int) { defer func() { _ = recover() }(); const k = 1 + 2; return k }\n", tok: token.ADD, muts: []mutation{ab},
			want: "func f() (r int) {if _zzActive == 1 { return _zz_D1_f() }; defer func() { _ = recover() }(); const k = 1 + 2; return k }\n" +
				"\n//line :3:1\nfunc _zz_D1_f() (r int) { defer func() { _ = recover() }(); const k = 1 - 2; return k }\n",
		},
		"recover_shadowed": {
			src: "func f() int { recover := func() int { return 0 }; const k = 1 + 2; return k + recover() }\n", tok: token.ADD, muts: []mutation{ab},
			want: "func f() int {if _zzActive == 1 { return _zz_D1_f() }; recover := func() int { return 0 }; const k = 1 + 2; return k + recover() }\n" +
				"\n//line :3:1\nfunc _zz_D1_f() int { recover := func() int { return 0 }; const k = 1 - 2; return k + recover() }\n",
		},
		"noinline": {
			src: "//go:noinline\nfunc f() int { const k = 2 * 3; return k }\n", tok: token.MUL, muts: []mutation{ab},
			want: "//go:noinline\nfunc f() int {if _zzActive == 1 { return _zz_D1_f() }; const k = 2 * 3; return k }\n" +
				"\n//line :4:1\nfunc _zz_D1_f() int { const k = 2 / 3; return k }\n",
		},
	}
	runDupCases(t, cases)
}

// TestFeatureDupRefusals checks the compile-time sites that are not duplicated,
// each refused with its reason.
func TestFeatureDupRefusals(t *testing.T) {
	t.Parallel()
	ab := arithmeticBase
	cases := map[string]dupCase{
		"init":                 {src: "var sink int\n\nfunc init() { const k = 1 + 2; sink = k }\n", tok: token.ADD, muts: []mutation{ab}, refusal: "compile-time site in init"},
		"nosplit":              {src: "//go:nosplit\nfunc f() int { const k = 1 + 2; return k }\n", tok: token.ADD, muts: []mutation{ab}, refusal: "//go:nosplit"},
		"package_func_literal": {src: "var f = func() int { const k = 1 + 2; return k }\n", tok: token.ADD, muts: []mutation{ab}, refusal: "in a function literal outside a function declaration"},
		"package_const":        {src: "const k = 1 + 2\n", tok: token.ADD, muts: []mutation{ab}, refusal: "constant site in a const declaration"},
		"package_array_len":    {src: "var a [1 + 1]int\n", tok: token.ADD, muts: []mutation{ab}, refusal: "constant site in an array length"},
		"package_key":          {src: "var s = []int{1 + 1: 5}\n", tok: token.ADD, muts: []mutation{ab}, refusal: "constant composite literal key"},
		"signature_array_len":  {src: "func f(a [1 + 1]int) int { return len(a) }\n", tok: token.ADD, muts: []mutation{ab}, refusal: "constant site in an array length"},
		"blank_type_param":     {src: "func f[_ any]() int { const k = 1 + 2; return k }\n", tok: token.ADD, muts: []mutation{ab}, refusal: "blank type parameter"},
		"recover_direct":       {src: "var sink int\n\nfunc handler() { const k = 1 + 2; if recover() != nil { sink = k } }\n", tok: token.ADD, muts: []mutation{ab}, refusal: "calls recover"},
		"line_directive":       {src: "//line other.go:10\nfunc f() int { const k = 1 + 2; return k }\n", tok: token.ADD, muts: []mutation{ab}, refusal: "line directive"},
	}
	runDupCases(t, cases)
}

// runDupCases renders each case's first site with tok through NewRewriter.
func runDupCases(t *testing.T, cases map[string]dupCase) {
	t.Helper()
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := []byte("package p\n\n" + tc.src)
			fset := token.NewFileSet()
			f, info := typeCheck(t, fset, pkgFile, src)
			var node ast.Node
			unary := false
			ast.Inspect(f, func(n ast.Node) bool {
				if _, tok, _, u, ok := fixtureTypes(n); ok && tok == tc.tok && node == nil {
					node, unary = n, u
				}

				return true
			})
			if node == nil {
				t.Fatalf("no node with %s", tc.tok)
			}
			site := schemata.Site{Node: node, Tok: tc.tok}
			for i, mt := range tc.muts {
				site.Muts = append(site.Muts, fixtureMutant(i+1, mt, tc.tok, unary))
			}
			out, errs := schemata.Render(fset, fset.File(f.Pos()), src, []schemata.Site{site},
				schemata.NewRewriter(info, nil, []*ast.File{f}, testPrefix, &schemata.HelperSet{}))
			if tc.want == "" {
				if len(errs) != 1 || !errors.Is(errs[0].Err, schemata.ErrUnsupported) || !strings.Contains(errs[0].Err.Error(), tc.refusal) {
					t.Errorf("errors %v; want one ErrUnsupported holding %q", errs, tc.refusal)
				}
				if !bytes.Equal(out, src) {
					t.Errorf("refused site changed the file:\n%s", out)
				}

				return
			}
			if len(errs) != 0 {
				t.Fatalf("site refused: %v", errs)
			}
			if got := strings.TrimPrefix(string(out), "package p\n\n"); got != tc.want {
				t.Errorf("rendered\n%s\nwant\n%s", got, tc.want)
			}
			if got, want := bytes.Count(beforeDuplicates(out), []byte("\n")), bytes.Count(src, []byte("\n")); got != want {
				t.Errorf("original part has %d lines, the original %d", got, want)
			}
			typeCheck(t, token.NewFileSet(), pkgFile, slices.Concat(out, stubHelpers))
		})
	}
}

// stubHelpers declares the helpers a duplicate's jump calls, for a
// type-check of a rendered file without the helper file.
var stubHelpers = []byte("\nvar _zzActive int\n")
