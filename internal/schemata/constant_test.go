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
	"bufio"
	"bytes"
	"errors"
	"go/ast"
	"go/importer"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// fixtureImporter resolves the fixture's own packages before the standard
// library.
type fixtureImporter map[string]*types.Package

func (m fixtureImporter) Import(path string) (*types.Package, error) {
	if p, ok := m[path]; ok {
		return p, nil
	}

	return importer.Default().Import(path)
}

// readFixture reads testdata/constant/name.
func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "constant", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}

	return b
}

// refusedMarkers maps each line of src carrying "// refused <op>" to op.
func refusedMarkers(t *testing.T, src []byte) map[int]string {
	t.Helper()
	out := map[int]string{}
	sc := bufio.NewScanner(bytes.NewReader(src))
	for line := 1; sc.Scan(); line++ {
		_, after, ok := strings.Cut(sc.Text(), "// refused ")
		if !ok {
			continue
		}
		op, _, _ := strings.Cut(after, ":")
		out[line] = op
	}

	return out
}

// buildApp writes files as the fixture module and compiles the app
// package's test binary.
func buildApp(t *testing.T, files map[string][]byte) string {
	t.Helper()
	files = maps.Clone(files) // writeModule adds go.mod
	dir := writeModule(t, files)
	bin := filepath.Join(dir, "app.test")
	if out, err := goCmd(t, dir, nil, "test", "-c", "-o", bin, "./app"); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	return bin
}

// TestFeatureRenderRefusesAMultiLineWitness checks that a witness (the callee or
// assignment target a float constant's type is inferred from) spanning lines
// is refused by Render's newline check, not spliced in to move every later
// line: the site's own text holds no newline for the replacement to keep. A
// multi-line operand is kept on its lines.
func TestFeatureRenderRefusesAMultiLineWitness(t *testing.T) {
	t.Parallel()
	const head = "package p\n\nimport \"math\"\n\ntype b struct{ r float64 }\n\nvar _ = math.Abs\n\n"
	cases := map[string]struct {
		body    string
		refused bool
	}{
		"one_line_callee":    {body: "func f() float64 {\n\treturn math.Abs(1.5 * 2)\n}\n"},
		"multi_line_callee":  {body: "func f() float64 {\n\treturn math.\n\t\tAbs(1.5 * 2)\n}\n", refused: true},
		"multi_line_operand": {body: "func f() float64 {\n\treturn math.Abs(1.5 *\n\t\t2)\n}\n"},
		"multi_line_target":  {body: "func f(v b) {\n\tv.\n\t\tr = 1.5 * 2\n}\n", refused: true},
		"one_line_target":    {body: "func f(v b) {\n\tv.r =\n\t\t1.5 * 2\n}\n"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := []byte(head + tc.body)
			fset := token.NewFileSet()
			f, info := typeCheck(t, fset, pkgFile, src)
			var sites []schemata.Site
			ast.Inspect(f, func(n ast.Node) bool {
				if be, ok := n.(*ast.BinaryExpr); ok && be.Op == token.MUL {
					sites = append(sites, schemata.Site{Node: be, Tok: be.Op,
						Muts: []schemata.Mutant{fixtureMutant(1, arithmeticBase, token.MUL, false)}})
				}

				return true
			})
			if len(sites) != 1 {
				t.Fatalf("found %d sites, want 1", len(sites))
			}
			out, errs := schemata.Render(fset, fset.File(f.Pos()), src, sites,
				schemata.NewRewriter(info, nil, []*ast.File{f}, testPrefix, &schemata.HelperSet{}))
			if got, want := bytes.Count(out, []byte("\n")), bytes.Count(src, []byte("\n")); got != want {
				t.Errorf("output has %d lines, the source %d", got, want)
			}
			switch {
			case tc.refused && (len(errs) != 1 || !errors.Is(errs[0].Err, schemata.ErrNewlineChanged)):
				t.Errorf("SiteErrors = %v, want the newline check's", errs)
			case tc.refused && !bytes.Equal(out, src):
				t.Errorf("a refused site changed the source:\n%s", out)
			case !tc.refused && len(errs) != 0:
				t.Errorf("SiteErrors = %v, want none", errs)
			case !tc.refused && bytes.Equal(out, src):
				t.Error("the site was not rewritten")
			}
		})
	}
}
