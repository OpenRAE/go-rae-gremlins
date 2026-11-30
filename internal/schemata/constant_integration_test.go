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
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"strconv"
	"testing"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// TestFeatureConstantFormsBehave renders every default-mutator site of the app
// package of testdata/constant -- constant-valued sites in every context the
// forms distinguish, with types only foo can name -- and requires the
// refusals to be exactly the marked sites, and the schema binary, run with
// each mutant id (and with none), to print what the plain token mutant
// prints. A refused site keeps its text, so its mutants leave the schema
// printing what the original prints, and never record a reach. It renders
// with Render alone, so app keeps math used outside the sites (func Pi):
// RewritePackage's repair of an import a rewrite left unused is
// TestFeatureRewritePackageBlanksAnImportARewriteLeftUnused, in imports_test.go.
func TestFeatureConstantFormsBehave(t *testing.T) {
	t.Parallel()
	fooSrc, src, driver := readFixture(t, "foo/foo.go"), readFixture(t, "app/app.go"), readFixture(t, "app/app_test.go")
	fset := token.NewFileSet()
	fooFile, err := parser.ParseFile(fset, "foo/foo.go", fooSrc, 0)
	if err != nil {
		t.Fatal(err)
	}
	fooPkg, err := (&types.Config{Importer: importer.Default()}).Check("fixture/foo", fset, []*ast.File{fooFile}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(fset, "app/app.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	info := newInfo()
	conf := types.Config{Importer: fixtureImporter{"fixture/foo": fooPkg}}
	if _, err := conf.Check("fixture/app", fset, []*ast.File{f}, info); err != nil {
		t.Fatal(err)
	}
	df, err := parser.ParseFile(fset, "app/app_test.go", driver, 0)
	if err != nil {
		t.Fatal(err)
	}

	sites, plain := discover(f)
	sites = schemata.GroupConstantSites(info, []*ast.File{f}, sites)
	prefix := schemata.ChoosePrefix([]*ast.File{f, df})
	h := &schemata.HelperSet{}
	out, errs := schemata.Render(fset, fset.File(f.Pos()), src, sites, schemata.NewRewriter(info, nil, []*ast.File{f}, prefix, h))
	want := refusedMarkers(t, src)
	refused := map[token.Pos]bool{}
	refusedLines := map[int]bool{}
	for _, e := range errs {
		// A constant group is refused as one site, for each of its members.
		members := e.Site.Members
		if len(members) == 0 {
			members = []schemata.Site{e.Site}
		}
		for _, s := range members {
			_, _, pos, _, ok := fixtureTypes(s.Node)
			if !ok {
				t.Fatalf("site %T is not an operator node", s.Node)
			}
			line := fset.Position(pos).Line
			if !errors.Is(e.Err, schemata.ErrUnsupported) || want[line] != s.Tok.String() {
				t.Errorf("line %d: %s site refused: %v", line, s.Tok, e.Err)
			}
			refused[pos] = true
			refusedLines[line] = true
		}
	}
	for line, op := range want {
		if !refusedLines[line] {
			t.Errorf("line %d: %s site rewritten, want ErrUnsupported", line, op)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	if got, want := bytes.Count(beforeDuplicates(out), []byte("\n")), bytes.Count(src, []byte("\n")); got != want {
		t.Fatalf("rewrite has %d lines, original %d", got, want)
	}
	helpers, err := h.File("app", prefix)
	if err != nil {
		t.Fatalf("helper file: %v\n%s", err, helpers)
	}
	module := map[string][]byte{"foo/foo.go": fooSrc, "app/app_test.go": driver}
	schemaFiles := maps.Clone(module)
	schemaFiles["app/app.go"] = out
	schemaFiles["app/gremlins_schemata.go"] = helpers
	schemaBin := buildApp(t, schemaFiles)
	origFiles := maps.Clone(module)
	origFiles["app/app.go"] = src
	origBin := buildApp(t, origFiles)
	orig := runFixture(t, origBin)

	t.Run("id0", func(t *testing.T) {
		t.Parallel()
		if got := runFixture(t, schemaBin); !bytes.Equal(got, orig) {
			t.Errorf("schema without a mutant printed\n%s\nthe original printed\n%s", got, orig)
		}
	})
	for _, p := range plain {
		name := fmt.Sprintf("id%d_%s_%s_line%d", p.id, p.mt, p.tok, fset.Position(p.pos).Line)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := runFixture(t, schemaBin, "GREMLINS_MUTANT="+strconv.Itoa(p.id))
			if refused[p.pos] {
				if !bytes.Equal(got, orig) {
					t.Errorf("refused site's mutant %d changed the schema:\n%s", p.id, got)
				}

				return
			}
			mutated := maps.Clone(module)
			mutated["app/app.go"] = p.apply(fset, src)
			want := runFixture(t, buildApp(t, mutated))
			if bytes.Equal(want, orig) {
				t.Errorf("plain mutant %d prints what the original prints: the fixture does not observe it", p.id)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("schema with mutant %d printed\n%s\nthe plain mutant printed\n%s", p.id, got, want)
			}
		})
	}
}
