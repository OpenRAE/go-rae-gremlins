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
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/tools/go/packages"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// cfgFor returns the build configuration of the module at modRoot, with a
// copy of the module in a new temporary directory, as the engine gives one.
func cfgFor(modRoot, workDir, tags string, timeout time.Duration) schemata.BuildConfig {
	copyDir, err := os.MkdirTemp("", "schemata-copy-*")
	if err == nil {
		err = os.CopyFS(copyDir, os.DirFS(modRoot))
	}
	if err != nil {
		panic(err)
	}

	return schemata.BuildConfig{ModRoot: modRoot, CopyDir: copyDir, WorkDir: workDir, Tags: tags, Timeout: timeout}
}

// loadPkg loads the package pattern of the fixture module dir the way the
// engine will hand it to RewritePackage.
func loadPkg(t *testing.T, dir, pattern string) *packages.Package {
	t.Helper()

	return loadPkgMode(t, dir, pattern, 0)
}

// loadPkgMode is loadPkg with extra load mode bits, such as NeedModule.
func loadPkgMode(t *testing.T, dir, pattern string, extra packages.LoadMode) *packages.Package {
	t.Helper()
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedTypes |
			packages.NeedTypesInfo | packages.NeedSyntax | extra,
		Dir: abs,
	}
	pkgs, err := packages.Load(cfg, pattern)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkgs) != 1 || len(pkgs[0].Errors) > 0 {
		t.Fatalf("load %s in %s: %d packages, errors %v", pattern, dir, len(pkgs), pkgs[0].Errors)
	}

	return pkgs[0]
}

// pkgSites discovers the default-mutator sites of every file of pkg and
// numbers their mutants from 1 across the package.
func pkgSites(pkg *packages.Package) []schemata.Site {
	var all []schemata.Site
	next := 0
	for _, f := range pkg.Syntax {
		sites, plain := discover(f)
		for _, s := range sites {
			for i := range s.Muts {
				s.Muts[i].ID += next
			}
			all = append(all, s)
		}
		next += len(plain)
	}

	return all
}

// breakTok returns a rewriter factory that wraps NewRewriter but rewrites
// every site whose token is tok into a call to an undefined helper, which
// does not type-check.
func breakTok(tok token.Token) schemata.RewriterFactory {
	return func(info *types.Info, sizes types.Sizes, files []*ast.File, prefix string, h *schemata.HelperSet) schemata.Rewriter {
		rw := schemata.NewRewriter(info, sizes, files, prefix, h)

		return func(s schemata.Site, inner func(ast.Node) string) (string, error) {
			if e, ok := s.Node.(*ast.BinaryExpr); ok && s.Tok == tok {
				return prefix + "Nope(" + inner(e.X) + ", " + inner(e.Y) + ")", nil
			}

			return rw(s, inner)
		}
	}
}

// refuseTok returns a rewriter factory that wraps NewRewriter but refuses
// every site whose token is tok.
func refuseTok(tok token.Token) schemata.RewriterFactory {
	return func(info *types.Info, sizes types.Sizes, files []*ast.File, prefix string, h *schemata.HelperSet) schemata.Rewriter {
		rw := schemata.NewRewriter(info, sizes, files, prefix, h)

		return func(s schemata.Site, inner func(ast.Node) string) (string, error) {
			if s.Tok == tok {
				return "", schemata.ErrUnsupported
			}

			return rw(s, inner)
		}
	}
}

// blameChild returns a rewriter factory that wraps NewRewriter but rewrites
// every site whose token is tok into a call whose second argument must be a
// string. The operand there is an int, and the error is reported at the
// operand's text: where the site's own text has a nested site, inside that
// nested site's, though the nested site is not at fault.
func blameChild(tok token.Token) schemata.RewriterFactory {
	return func(info *types.Info, sizes types.Sizes, files []*ast.File, prefix string, h *schemata.HelperSet) schemata.Rewriter {
		rw := schemata.NewRewriter(info, sizes, files, prefix, h)

		return func(s schemata.Site, inner func(ast.Node) string) (string, error) {
			if e, ok := s.Node.(*ast.BinaryExpr); ok && s.Tok == tok {
				h.AddRaw("func " + prefix + "Pair(a int, b string) int { return a + len(b) }")

				return prefix + "Pair(" + inner(e.X) + ", " + inner(e.Y) + ")", nil
			}

			return rw(s, inner)
		}
	}
}

// brokenHelper returns a rewriter factory that wraps NewRewriter but adds a
// helper declaration that does not type-check: an error in the helper file,
// inside no site.
func brokenHelper(info *types.Info, sizes types.Sizes, files []*ast.File, prefix string, h *schemata.HelperSet) schemata.Rewriter {
	rw := schemata.NewRewriter(info, sizes, files, prefix, h)

	return func(s schemata.Site, inner func(ast.Node) string) (string, error) {
		h.AddRaw("var " + prefix + "Broken int = \"not an int\"")

		return rw(s, inner)
	}
}

// siteKey identifies a site by its node, for accounting.
func siteKey(fset *token.FileSet, s schemata.Site) string {
	return fset.Position(s.Node.Pos()).String() + " " + s.Tok.String()
}

// checkOverlay requires the package in dir, with files laid over it, to
// type-check (its tests included), and every rewritten file to keep the line
// count of the original.
func checkOverlay(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	cfg := &packages.Config{
		Mode:    packages.NeedName | packages.NeedTypes | packages.NeedSyntax,
		Dir:     dir,
		Tests:   true,
		Overlay: files,
	}
	pkgs, err := packages.Load(cfg, ".")
	if err != nil {
		t.Fatal(err)
	}
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		for _, e := range p.Errors {
			t.Errorf("overlay does not type-check: %v", e)
		}
	})
	for path, content := range files {
		orig, err := os.ReadFile(path) //nolint:gosec // G304: a path RewritePackage returned, in a fixture
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(orig, content) {
			t.Errorf("%s returned unchanged", path)
		}
		if got, want := bytes.Count(beforeDuplicates(content), []byte("\n")), bytes.Count(orig, []byte("\n")); got != want {
			t.Errorf("%s: %d lines, original %d", path, got, want)
		}
	}
}

// mutantID returns the id of the mutant of type mt at the site with token tok.
func mutantID(t *testing.T, sites []schemata.Site, tok token.Token, mt mutation) int {
	t.Helper()
	for _, s := range sites {
		if s.Tok != tok {
			continue
		}
		for _, m := range s.Muts {
			for _, unary := range []bool{false, true} {
				if e, ok := fixtureEdit(mt, tok, unary); ok && slices.Equal(e.Values, m.Edit.Values) &&
					e.Kind == m.Edit.Kind && e.To == m.Edit.To {
					return m.ID
				}
			}
		}
	}
	t.Fatalf("no %s mutant at %s", mt, tok)

	return 0
}

// runTestBinary runs the test binary bin in dir with GREMLINS_MUTANT=id.
func runTestBinary(t *testing.T, bin, dir string, id int) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-test.timeout=50s")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GREMLINS_MUTANT="+strconv.Itoa(id))

	return cmd.CombinedOutput()
}

// snapshot reads every file under dir.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path) //nolint:gosec // G304: a file under the fixture module
		files[path] = string(b)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return files
}

// TestFeatureBinaryNamesDoNotCollide checks that import paths that sanitise alike
// still get distinct binaries.
func TestFeatureBinaryNamesDoNotCollide(t *testing.T) {
	t.Parallel()
	names := schemata.BinaryNames([]string{"a/b", "a_b", "a.b", "a/b/c", "a_b_c", "x"})
	seen := map[string]string{}
	for p, n := range names {
		if strings.ContainsAny(n, `/\`) {
			t.Errorf("%s: name %q holds a separator", p, n)
		}
		if q, dup := seen[n]; dup {
			t.Errorf("%s and %s share binary name %q", p, q, n)
		}
		seen[n] = p
	}
	if len(names) != 6 {
		t.Errorf("got %d names, want 6", len(names))
	}
}
