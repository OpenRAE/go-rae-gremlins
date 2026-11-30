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
	"context"
	"errors"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"testing"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// TestFeatureDupBehave is TestFeatureFormsBehave for the sites placed by duplicating the
// enclosing function: const declarations, array lengths and constant
// composite literal keys inside function bodies. Every mutant of
// testdata/dup is placed, and under each the schema prints what the plain
// mutant prints -- a panic in a duplicate on the original's line.
func TestFeatureDupBehave(t *testing.T) {
	t.Parallel()
	fx := renderFixture(t, "dup", formsMutators)
	if len(fx.gone) != 0 {
		t.Errorf("fixture has mutants that do not compile: %v", fx.gone)
	}
	var lss int
	for _, p := range fx.plain {
		if p.tok == token.LSS {
			lss++
		}
	}
	// TwoMutants has two mutants at one <, each placed by a duplicate of
	// its own.
	if lss != 2 {
		t.Errorf("fixture has %d mutants at a <, want 2", lss)
	}
	fx.runBehave(t, []string{
		"LocalConstArray: 12\n", "LocalConstIota: [1 2 4]\n", "LocalConstTypedFloat: 3\n", "ArrayLenLiteral: 8\n",
		"ArrayIndexKey: [0 0 0 9]\n", "MapKey: map[2:a]\n", "Method: 2\n", "Generic: 7\n", "RecoverInCopy: 8\n",
		"PanicLine: 8\n", "TwoMutants: 4\n",
	})
}

// TestFeatureRewritePackageDupTypeError checks that a type error in a duplicate
// drops the mutant the duplicate belongs to, and no other: not the site's
// other mutants, not the function's other sites, not the package.
func TestFeatureRewritePackageDupTypeError(t *testing.T) {
	t.Parallel()
	src := "package p\n\nfunc F() int {\n\tconst a uint8 = 200 - 100\n\tconst b = 6 < 2\n\tif b {\n\t\treturn 0\n\t}\n\treturn int(a)\n}\n"
	// A mutant is named by its line and the token of its edit.
	type mutantKey struct {
		line int
		to   token.Token
	}
	line4, line5 := 4, 5
	testCases := map[string]struct {
		// breakMutant, when set, is a mutant whose duplicate is made not to
		// type-check.
		breakMutant *mutantKey
		dropped     []mutantKey
	}{
		// 200 + 100 overflows uint8: a's mutant fails, b's two are placed.
		"overflowing_copy": {dropped: []mutantKey{{line4, token.ADD}}},
		// One of b's two duplicates is broken: its other mutant stays.
		"one_mutant_of_a_site": {
			breakMutant: &mutantKey{line5, token.GEQ},
			dropped:     []mutantKey{{line4, token.ADD}, {line5, token.GEQ}},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := writeModule(t, map[string][]byte{
				pkgFile:     []byte(src),
				pkgTestFile: []byte("package p\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { _ = F() }\n"),
			})
			pkg := loadPkg(t, dir, ".")
			sites := pkgSites(pkg)
			key := func(s schemata.Site, m schemata.Mutant) mutantKey {
				return mutantKey{pkg.Fset.Position(s.Node.Pos()).Line, m.Edit.To}
			}
			factory := schemata.RewriterFactory(schemata.NewRewriter)
			if tc.breakMutant != nil {
				factory = func(info *types.Info, sizes types.Sizes, files []*ast.File, prefix string, h *schemata.HelperSet) schemata.Rewriter {
					rw := schemata.NewRewriter(info, sizes, files, prefix, h)

					return func(s schemata.Site, inner func(ast.Node) string) (string, error) {
						out, err := rw(s, inner)
						for _, m := range s.Muts {
							if key(s, m) == *tc.breakMutant {
								err = schemata.BreakDupMutant(err, m.ID)
							}
						}

						return out, err
					}
				}
			}
			files, placed, dropped := schemata.RewritePackageWith(context.Background(), pkg, sites, "", factory)

			var in, got, gotDropped []mutantKey
			for _, s := range sites {
				for _, m := range s.Muts {
					in = append(in, key(s, m))
				}
			}
			for _, s := range placed {
				for _, m := range s.Muts {
					got = append(got, key(s, m))
				}
			}
			for _, d := range dropped {
				if !errors.Is(d.Err, schemata.ErrTypeCheck) {
					t.Errorf("%v dropped with %v, want ErrTypeCheck", d.Site.Muts, d.Err)
				}
				for _, m := range d.Site.Muts {
					gotDropped = append(gotDropped, key(d.Site, m))
				}
			}
			got = append(got, gotDropped...)
			cmp := func(a, b mutantKey) int { return a.line*100 + int(a.to) - b.line*100 - int(b.to) }
			for _, l := range [][]mutantKey{in, got, gotDropped, tc.dropped} {
				slices.SortFunc(l, cmp)
			}
			if !slices.Equal(got, in) {
				t.Errorf("placed+dropped = %v, input mutants = %v", got, in)
			}
			if !slices.Equal(gotDropped, tc.dropped) {
				t.Errorf("dropped %v, want %v", gotDropped, tc.dropped)
			}
			checkOverlay(t, pkg.Dir, files)
		})
	}
}
