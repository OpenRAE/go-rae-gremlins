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
	"bytes"
	"context"
	"errors"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

// rewriteCase is one in-process run of rewritePackage.
type rewriteCase struct {
	// setup returns the package and its sites.
	setup func(t *testing.T) (*packages.Package, []Site)
	// newRW is the rewriter factory, NewRewriter when nil.
	newRW rewriterFactory
	// check is the type checker, memTypeCheck when nil.
	check typeCheckFunc
	// wantDropped maps each dropped mutant id to the error it wraps.
	wantDropped map[int]error
	wantPlaced  []int
	// wantText is a text that the rewritten files must hold.
	wantText string
}

// TestFeatureRewritePackageInProcess runs rewritePackage over fixture packages
// with the type check in the process. It checks the placed and dropped
// mutants of each round rule: a type error drops the innermost site that
// holds it, a duplicate's or an added return's error drops its own mutant, an
// error in no site drops the package, and the package is refused when it
// cannot be rewritten.
func TestFeatureRewritePackageInProcess(t *testing.T) {
	t.Parallel()
	two := "package p\n\nfunc F(a, b int) int { return a + b }\n\nfunc G(a, b int) bool { return a < b }\n"
	twoPkg := func(t *testing.T) (*packages.Package, []Site) {
		t.Helper()
		pkg := memPackage(t, writePackage(t, "1.22", map[string]string{fixtureFile: two}), "example.com/p")

		return pkg, []Site{opSite(t, pkg, token.ADD, 1, tokEdit(token.SUB)), opSite(t, pkg, token.LSS, 2, tokEdit(token.LEQ))}
	}
	cases := map[string]rewriteCase{
		"placed": {
			setup: twoPkg, wantPlaced: []int{1, 2}, wantText: "return _gremlinsADD_SUB(1, a, b)",
		},
		"type_error_drops_its_site": {
			setup: twoPkg, newRW: breakTokens(token.LSS),
			wantPlaced: []int{1}, wantDropped: map[int]error{2: ErrTypeCheck},
		},
		"error_in_no_site_drops_the_package": {
			setup: twoPkg,
			check: func(context.Context, string, map[string][]byte, string) ([]typeError, error) {
				return []typeError{{file: "/elsewhere.go", offset: 0, msg: "broken"}}, nil
			},
			wantDropped: map[int]error{1: ErrUnattributable, 2: ErrUnattributable},
		},
		"type_check_fails": {
			setup: twoPkg,
			check: func(context.Context, string, map[string][]byte, string) ([]typeError, error) {
				return nil, errors.New("go list failed")
			},
			wantDropped: map[int]error{1: ErrUnattributable, 2: ErrUnattributable},
		},
		"old_go_version": {
			setup: func(t *testing.T) (*packages.Package, []Site) {
				t.Helper()
				pkg := memPackage(t, writePackage(t, "1.20", map[string]string{fixtureFile: two}), "example.com/p")

				return pkg, []Site{opSite(t, pkg, token.ADD, 1, tokEdit(token.SUB))}
			},
			wantDropped: map[int]error{1: ErrOldGoVersion},
		},
		"module_go_version": {
			setup: func(t *testing.T) (*packages.Package, []Site) {
				t.Helper()
				pkg := memPackage(t, writePackage(t, "", map[string]string{fixtureFile: two}), "example.com/p")
				pkg.Module = &packages.Module{GoVersion: "1.20"}

				return pkg, []Site{opSite(t, pkg, token.ADD, 1, tokEdit(token.SUB))}
			},
			wantDropped: map[int]error{1: ErrOldGoVersion},
		},
		"helper_file_exists": {
			setup: func(t *testing.T) (*packages.Package, []Site) {
				t.Helper()
				dir := writePackage(t, "1.22", map[string]string{fixtureFile: two, HelperFileName(prefixBase): "package p\n"})
				pkg := memPackage(t, dir, "example.com/p")

				return pkg, []Site{opSite(t, pkg, token.ADD, 1, tokEdit(token.SUB))}
			},
			wantDropped: map[int]error{1: ErrUnsupported},
		},
		"no_package_files": {
			setup: func(t *testing.T) (*packages.Package, []Site) {
				t.Helper()
				pkg, sites := twoPkg(t)
				pkg.Dir = ""

				return pkg, sites
			},
			wantDropped: map[int]error{1: errNoPackageFiles, 2: errNoPackageFiles},
		},
		"site_outside_the_directory": {
			setup: func(t *testing.T) (*packages.Package, []Site) {
				t.Helper()
				pkg, sites := twoPkg(t)
				other := memPackage(t, writePackage(t, "1.22", map[string]string{"q.go": two}), "example.com/q")
				// The node of other's file, at a position pkg's file set
				// does not hold in pkg's directory.
				pkg.Fset = other.Fset
				sites[1] = opSite(t, other, token.LSS, 2, tokEdit(token.LEQ))

				return pkg, sites
			},
			wantDropped: map[int]error{1: errNotInPackageDir, 2: errNotInPackageDir},
		},
		"added_return_error_drops_its_mutant": {
			setup: func(t *testing.T) (*packages.Package, []Site) {
				t.Helper()
				pkg, sites := twoPkg(t)
				fn := nodeAt(t, pkg, func(n ast.Node) bool {
					d, ok := n.(*ast.FuncDecl)

					return ok && d.Name.Name == "F"
				})
				ret := Site{Node: fn, Tok: token.FUNC, Muts: []Mutant{
					{ID: 3, Edit: Edit{Kind: AddReturn, Values: []string{"0"}}},
					{ID: 4, Edit: Edit{Kind: AddReturn, Values: []string{`"A"`}}},
				}}

				return pkg, append(sites, ret)
			},
			wantPlaced: []int{1, 2, 3}, wantDropped: map[int]error{4: ErrTypeCheck},
			wantText: "if _gremlinsActive == 3 { return 0 };",
		},
		"duplicate_error_drops_its_mutant": {
			setup: func(t *testing.T) (*packages.Package, []Site) {
				t.Helper()
				src := "package p\n\nfunc F() int {\n\tconst a uint8 = 200 - 100\n\tconst b = 6 < 2\n\tif b {\n\t\treturn 0\n\t}\n\treturn int(a)\n}\n"
				pkg := memPackage(t, writePackage(t, "1.22", map[string]string{fixtureFile: src}), "example.com/p")

				return pkg, []Site{
					opSite(t, pkg, token.SUB, 1, tokEdit(token.ADD)),
					opSite(t, pkg, token.LSS, 2, tokEdit(token.LEQ), tokEdit(token.GEQ)),
				}
			},
			// 200 + 100 overflows uint8: only the copy for mutant 1 fails.
			wantPlaced: []int{2, 3}, wantDropped: map[int]error{1: ErrTypeCheck},
			wantText: "func _gremlins_D2_F() int",
		},
	}
	runRewriteCases(t, cases)
}

// TestFeatureRewritePackageRepairsAnUnusedImport rewrites a constant site whose
// only use of an import the constant form folds away, and requires the
// import blanked in a second round, the site placed.
func TestFeatureRewritePackageRepairsAnUnusedImport(t *testing.T) {
	t.Parallel()
	src := "package p\n\nimport \"math\"\n\nfunc F(x int) int { return x * (math.MaxInt8 + 1) }\n"
	cases := map[string]rewriteCase{
		"blanked": {
			setup: func(t *testing.T) (*packages.Package, []Site) {
				t.Helper()
				pkg := memPackage(t, writePackage(t, "1.22", map[string]string{fixtureFile: src}), "example.com/p")

				return pkg, []Site{opSite(t, pkg, token.ADD, 1, tokEdit(token.SUB))}
			},
			wantPlaced: []int{1}, wantText: "import _ \"math\"",
		},
	}
	runRewriteCases(t, cases)
}

// TestFeatureRewritePackageRetriesAChildOfADroppedParent reports an error in the
// child's text first, as an inference error of the parent's call is reported
// at its argument, and then in the parent's own text. The child, dropped in
// the first round, gets one more round once its parent is dropped, and is
// placed.
func TestFeatureRewritePackageRetriesAChildOfADroppedParent(t *testing.T) {
	t.Parallel()
	src := "package p\n\nfunc F(a, b, c int) bool { return a+b < c }\n"
	setup := func(t *testing.T) (*packages.Package, []Site) {
		t.Helper()
		pkg := memPackage(t, writePackage(t, "1.22", map[string]string{fixtureFile: src}), "example.com/p")

		return pkg, []Site{opSite(t, pkg, token.LSS, 1, tokEdit(token.LEQ)), opSite(t, pkg, token.ADD, 2, tokEdit(token.SUB))}
	}
	rounds := 0
	check := func(ctx context.Context, dir string, overlay map[string][]byte, tags string) ([]typeError, error) {
		rounds++
		at := map[int]string{1: "_gremlinsADD_SUB(", 2: "_gremlinsLSS_LEQ("}[rounds]
		for path, content := range overlay {
			if i := bytes.Index(content, []byte(at)); at != "" && i >= 0 {
				return []typeError{{file: path, offset: i, msg: "cannot infer T"}}, nil
			}
		}

		return memTypeCheck(ctx, dir, overlay, tags)
	}
	pkg, sites := setup(t)
	files, placed, dropped := rewritePackage(context.Background(), pkg, sites, "", NewRewriter, check)
	if got := mutantIDs(placed); !slices.Equal(got, []int{2}) {
		t.Errorf("placed %v, want the child's mutant 2", got)
	}
	if len(dropped) != 1 || dropped[0].Site.Muts[0].ID != 1 || !errors.Is(dropped[0].Err, ErrTypeCheck) {
		t.Errorf("dropped %v, want the parent's mutant 1 alone", dropped)
	}
	if !containsText(files, "_gremlinsADD_SUB(2, a, b) < c") {
		t.Errorf("files lack the child's rewrite:\n%s", joinFiles(files))
	}
}

// runRewriteCases runs each case and checks its placed and dropped mutants.
func runRewriteCases(t *testing.T, cases map[string]rewriteCase) {
	t.Helper()
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pkg, sites := tc.setup(t)
			newRW, check := tc.newRW, tc.check
			if newRW == nil {
				newRW = NewRewriter
			}
			if check == nil {
				check = memTypeCheck
			}
			files, placed, dropped := rewritePackage(context.Background(), pkg, sites, "", newRW, check)
			if got := mutantIDs(placed); !slices.Equal(got, tc.wantPlaced) {
				t.Errorf("placed %v, want %v; dropped %v", got, tc.wantPlaced, dropped)
			}
			gotDropped := map[int]error{}
			for _, d := range dropped {
				for _, m := range d.Site.Muts {
					gotDropped[m.ID] = d.Err
				}
			}
			for id, want := range tc.wantDropped {
				if got, ok := gotDropped[id]; !ok || !errors.Is(got, want) {
					t.Errorf("mutant %d dropped with %v, want %v", id, got, want)
				}
			}
			if len(gotDropped) != len(tc.wantDropped) {
				t.Errorf("dropped %v, want %v", gotDropped, tc.wantDropped)
			}
			if len(placed) == 0 && len(files) != 0 {
				t.Errorf("no site placed, but %d files returned", len(files))
			}
			if tc.wantText != "" && !containsText(files, tc.wantText) {
				t.Errorf("files lack %q:\n%s", tc.wantText, joinFiles(files))
			}
			checkLineCounts(t, pkg.Dir, files)
		})
	}
}

// checkLineCounts requires each rewritten file of dir to have the lines of
// the original before the function duplicates.
func checkLineCounts(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	for path, content := range files {
		orig, err := os.ReadFile(path) //nolint:gosec // G304: a file that rewritePackage returned, in a test directory
		if errors.Is(err, os.ErrNotExist) {
			continue // the helper file
		}
		if err != nil {
			t.Fatal(err)
		}
		if i := bytes.Index(content, []byte("\n\n//line :")); i >= 0 {
			content = content[:i+1]
		}
		if got, want := bytes.Count(content, []byte("\n")), bytes.Count(orig, []byte("\n")); got != want {
			t.Errorf("%s: %d lines, the original %d", filepath.Base(path), got, want)
		}
		if filepath.Dir(path) != dir {
			t.Errorf("file %s is not in %s", path, dir)
		}
	}
}

// breakTokens returns a rewriter factory that wraps NewRewriter but rewrites
// each binary site with the token tok into a call of an undefined helper.
func breakTokens(tok token.Token) rewriterFactory {
	return func(info *types.Info, sizes types.Sizes, files []*ast.File, prefix string, h *HelperSet) Rewriter {
		rw := NewRewriter(info, sizes, files, prefix, h)

		return func(s Site, inner func(ast.Node) string) (string, error) {
			if e, ok := s.Node.(*ast.BinaryExpr); ok && s.Tok == tok {
				return prefix + "Nope(" + inner(e.X) + ", " + inner(e.Y) + ")", nil
			}

			return rw(s, inner)
		}
	}
}

// mutantIDs returns the sorted mutant ids of sites.
func mutantIDs(sites []Site) []int {
	var ids []int
	for _, s := range sites {
		for _, m := range s.Muts {
			ids = append(ids, m.ID)
		}
	}
	slices.Sort(ids)

	return ids
}

// containsText reports whether a file of files holds text.
func containsText(files map[string][]byte, text string) bool {
	for _, content := range files {
		if bytes.Contains(content, []byte(text)) {
			return true
		}
	}

	return false
}

// joinFiles returns the files, each after its name, for a failure message.
func joinFiles(files map[string][]byte) string {
	parts := make([]string, 0, len(files))
	for path, content := range files {
		parts = append(parts, "== "+filepath.Base(path)+"\n"+string(content))
	}
	slices.Sort(parts)

	return strings.Join(parts, "\n")
}
