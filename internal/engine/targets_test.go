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

package engine_test

import (
	"context"
	"errors"
	"fmt"
	"regexp/syntax"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/coverage"
	"github.com/OpenRAE/go-rae-gremlins/internal/diff"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine"
	"github.com/OpenRAE/go-rae-gremlins/internal/exclusion"
	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
)

const (
	targetsFileExpr    = `^targets\.go$`
	p1CalcRunnable     = "p1/calc.go:3:33 ARITHMETIC_BASE RUNNABLE"
	siblingOtherFile   = "sibling_other.go"
	retainedStatusFile = "status_target.go"
)

func disableDescartesTypes() {
	for _, mt := range mutator.Types {
		if mt.IsDescartes() {
			configuration.Set(configuration.MutantTypeEnabledKey(mt), false)
		}
	}
}

func TestFeatureNewTargetsValidatesExpressions(t *testing.T) {
	t.Run("accepts empty and valid regular expressions including commas", func(t *testing.T) {
		targets, err := engine.NewTargets([]string{`^pkg/a{1,2}\.go$`}, []string{`^Cache\.Get{1,2}$`})
		if err != nil {
			t.Fatalf("NewTargets() error = %v, want nil", err)
		}
		if !targets.MatchFile("pkg/aa.go") {
			t.Errorf("MatchFile(%q) = false, want true", "pkg/aa.go")
		}
		if targets.MatchFile("pkg/aaa.go") {
			t.Errorf("MatchFile(%q) = true, want false", "pkg/aaa.go")
		}
	})

	t.Run("zero value and empty slices disable filtering", func(t *testing.T) {
		var zero engine.Targets
		if !zero.MatchFile("any/file.go") {
			t.Errorf("zero Targets.MatchFile(%q) = false, want true", "any/file.go")
		}
		empty, err := engine.NewTargets([]string{"unused"}[:0], nil)
		if err != nil {
			t.Fatalf("NewTargets([], nil) error = %v, want nil", err)
		}
		if !empty.MatchFile("any/file.go") {
			t.Errorf("empty Targets.MatchFile(%q) = false, want true", "any/file.go")
		}
	})

	t.Run("rejects empty items and malformed expressions with quoted diagnostics", func(t *testing.T) {
		testCases := map[string]struct {
			files      []string
			funcs      []string
			wantParts  []string
			wantSyntax bool
		}{
			"empty file item": {
				files:     []string{`^ok\.go$`, ""},
				wantParts: []string{`"` + configuration.UnleashIncludeFilesKey + `"`, "item #1", "empty"},
			},
			"empty function item": {
				funcs:     []string{""},
				wantParts: []string{`"` + configuration.UnleashIncludeFunctionsKey + `"`, "item #0", "empty"},
			},
			"malformed file expression with control characters": {
				files:      []string{"(\x1b\n\r"},
				wantParts:  []string{`"` + configuration.UnleashIncludeFilesKey + `"`, "item #0", `"(\x1b\n\r"`},
				wantSyntax: true,
			},
			"malformed function expression": {
				funcs:      []string{"^Ok$", "[unclosed"},
				wantParts:  []string{`"` + configuration.UnleashIncludeFunctionsKey + `"`, "item #1", `"[unclosed"`},
				wantSyntax: true,
			},
			"multiple errors across both keys": {
				files: []string{""},
				funcs: []string{"("},
				wantParts: []string{
					`"` + configuration.UnleashIncludeFilesKey + `"`,
					`"` + configuration.UnleashIncludeFunctionsKey + `"`,
				},
				wantSyntax: true,
			},
		}

		for name, tc := range testCases {
			t.Run(name, func(t *testing.T) {
				_, err := engine.NewTargets(tc.files, tc.funcs)
				if !errors.Is(err, engine.ErrInvalidTarget) {
					t.Fatalf("NewTargets(%q, %q) error = %v, want errors.Is(_, ErrInvalidTarget)", tc.files, tc.funcs, err)
				}
				var synErr *syntax.Error
				if got := errors.As(err, &synErr); got != tc.wantSyntax {
					t.Errorf("errors.As(err, *syntax.Error) = %t, want %t (err = %v)", got, tc.wantSyntax, err)
				}
				msg := err.Error()
				if strings.ContainsAny(msg, "\x1b\r") {
					t.Errorf("error contains unescaped control characters: %q", msg)
				}
				for _, part := range tc.wantParts {
					if !strings.Contains(msg, part) {
						t.Errorf("error = %q, want substring %s", msg, part)
					}
				}
			})
		}
	})
}

func TestFeatureEngineFiltersFiles(t *testing.T) {
	sys := fstest.MapFS{
		"root.go":                   {Data: []byte("package p\n\nfunc Root(a int) int { return a + 1 }\n")},
		"p1/calc.go":                {Data: []byte("package p1\n\nfunc Calc(a int) int { return a + 1 }\n")},
		"p2/calc.go":                {Data: []byte("package p2\n\nfunc Calc(a int) int { return a * 2 }\n")},
		"a/b/deep.go":               {Data: []byte("package deep\n\nfunc Deep(a int) int { return a - 1 }\n")},
		"spoof.go":                  {Data: []byte("package p\n//line p1/calc.go:1\nfunc Spoof(a int) int { return a / 2 }\n")},
		"p1/calc_test.go":           {Data: []byte("package p1\n\nfunc TestCalc(a int) int { return a + 1 }\n")},
		"testdata/fix.go":           {Data: []byte("package fix\n\nfunc Fix(a int) int { return a + 1 }\n")},
		"vendor/v/v.go":             {Data: []byte("package v\n\nfunc V(a int) int { return a + 1 }\n")},
		"_ignored.go":               {Data: []byte("package p\n\nfunc Ign(a int) int { return a + 1 }\n")},
		".hidden/h.go":              {Data: []byte("package h\n\nfunc H(a int) int { return a + 1 }\n")},
		"nested/go.mod":             {Data: []byte("module example.com/nested\n\ngo 1.25\n")},
		"nested/n.go":               {Data: []byte("package nested\n\nfunc N(a int) int { return a + 1 }\n")},
		"unselected_bad_dir/bad.go": {Data: []byte("package bad\n//gremlins:unknown\nfunc Bad(a int) int { return a + 1 }\n")},
	}
	cov := coverage.Profile{
		"root.go":     {{StartLine: 1, StartCol: 1, EndLine: 10, EndCol: 1}},
		"p1/calc.go":  {{StartLine: 1, StartCol: 1, EndLine: 10, EndCol: 1}},
		"p2/calc.go":  {{StartLine: 1, StartCol: 1, EndLine: 10, EndCol: 1}},
		"a/b/deep.go": {{StartLine: 1, StartCol: 1, EndLine: 10, EndCol: 1}},
	}

	testCases := map[string]struct {
		include []string
		exclude []string
		want    []string
	}{
		"duplicate basename narrowed by path": {
			include: []string{`^p1/calc\.go$`},
			want:    []string{p1CalcRunnable},
		},
		"OR across expressions without duplicates and deep directory descent": {
			include: []string{`^a/b/deep\.go$`, `deep\.go$`, `^root\.go$`},
			want: []string{
				"a/b/deep.go:3:33 ARITHMETIC_BASE RUNNABLE",
				"root.go:3:33 ARITHMETIC_BASE RUNNABLE",
			},
		},
		"exclusions win over inclusions": {
			include: []string{`calc\.go$`},
			exclude: []string{`^p2/`},
			want:    []string{p1CalcRunnable},
		},
		"broad inclusion keeps test vendor testdata hidden and nested module exclusions": {
			include: []string{`^(root|p1/calc|testdata/fix|vendor/v/v|_ignored|\.hidden/h|nested/n)\.go$|_test\.go$`},
			want: []string{
				p1CalcRunnable,
				"root.go:3:33 ARITHMETIC_BASE RUNNABLE",
			},
		},
		"no match gives empty selection": {
			include: []string{`^missing\.go$`},
			want:    nil,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			viperSet(map[string]any{
				configuration.UnleashDryRunKey:    true,
				configuration.UnleashExcludeFiles: tc.exclude,
			})
			disableDescartesTypes()
			defer viperReset()

			excl, err := exclusion.New()
			if err != nil {
				t.Fatalf("exclusion.New() error = %v, want nil", err)
			}
			targets, err := engine.NewTargets(tc.include, nil)
			if err != nil {
				t.Fatalf("NewTargets() error = %v, want nil", err)
			}
			mod := gomodule.GoModule{Name: expectedModule, Root: ".", CallingDir: "."}
			codeData := engine.CodeData{Cov: cov, Exclusion: excl, Targets: targets}
			mut := engine.New(mod, codeData, newJobDealerStub(t), engine.WithDirFs(sys))
			res, err := mut.Run(context.Background())
			if err != nil {
				t.Fatalf("Run() error = %v, want nil", err)
			}

			if diff := cmp.Diff(tc.want, formatMutants(res.Mutants)); diff != "" {
				t.Errorf("mutants mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFeatureEngineFiltersFunctionsAndMethods(t *testing.T) {
	const src = `package p

var pkgValue = 1 + 2
var pkgClosure = func(a int) int { return a + 3 }

func Extern(a [1 + 1]int) int

func init() {
	_ = 1 + 1
}

func init() {
	_ = 2 + 2
}

func Free(a int) int {
	inner := func(b int) int {
		return b * 2
	}
	return inner(a) + 1
}

func free(a int) int {
	return a - 1
}

type Cache struct{}

func (c Cache) Get(a int) int { return a + 10 }
func (c *Cache) Put(a int) int { return a + 20 }
func (c (*Cache)) Del(a int) int { return a + 30 }

type Box[T any] struct{}

func (b Box[T]) Val(a int) int { return a + 40 }
func (b *Box[T]) Ptr(a int) int { return a + 50 }

type Pair[K comparable, V any] struct{}

func (p Pair[K, V]) First(a int) int { return a + 60 }
func (p *(Pair[K, V])) Second(a int) int { return a + 70 }

func Left(a int) int { return a + 80 }; func Right(a int) int { return a + 90 }
func Sig(a [1 + 1]int) int { return a[0] + 100 }
`
	sys := fstest.MapFS{
		"targets.go":     {Data: []byte(src)},
		siblingOtherFile: {Data: []byte("package p\n\nfunc init() { _ = 3 + 3 }\nfunc Free(a int) int { return a + 99 }\n")},
	}
	cov := coverage.Profile{
		"targets.go":     {{StartLine: 1, StartCol: 1, EndLine: 60, EndCol: 1}},
		siblingOtherFile: {{StartLine: 1, StartCol: 1, EndLine: 10, EndCol: 1}},
	}

	testCases := map[string]struct {
		files     []string
		funcs     []string
		descartes bool
		want      []string
	}{
		"bodyless declaration has no selected candidates": {
			files: []string{targetsFileExpr},
			funcs: []string{`^Extern$`},
			want:  nil,
		},
		"package-level initializers included when function filter is omitted": {
			files: []string{targetsFileExpr},
			want: []string{
				"targets.go:13:8 ARITHMETIC_BASE RUNNABLE",
				"targets.go:18:12 ARITHMETIC_BASE RUNNABLE",
				"targets.go:20:18 ARITHMETIC_BASE RUNNABLE",
				"targets.go:24:11 ARITHMETIC_BASE RUNNABLE",
				"targets.go:29:42 ARITHMETIC_BASE RUNNABLE",
				"targets.go:30:43 ARITHMETIC_BASE RUNNABLE",
				"targets.go:31:45 ARITHMETIC_BASE RUNNABLE",
				"targets.go:35:43 ARITHMETIC_BASE RUNNABLE",
				"targets.go:36:44 ARITHMETIC_BASE RUNNABLE",
				"targets.go:3:18 ARITHMETIC_BASE RUNNABLE",
				"targets.go:40:49 ARITHMETIC_BASE RUNNABLE",
				"targets.go:41:53 ARITHMETIC_BASE RUNNABLE",
				"targets.go:43:33 ARITHMETIC_BASE RUNNABLE",
				"targets.go:43:74 ARITHMETIC_BASE RUNNABLE",
				"targets.go:44:15 ARITHMETIC_BASE SKIPPED",
				"targets.go:44:42 ARITHMETIC_BASE RUNNABLE",
				"targets.go:4:45 ARITHMETIC_BASE RUNNABLE",
				"targets.go:6:18 ARITHMETIC_BASE SKIPPED",
				"targets.go:9:8 ARITHMETIC_BASE RUNNABLE",
			},
		},
		"free function is case-sensitive and includes nested closure": {
			files: []string{targetsFileExpr},
			funcs: []string{`^Free$`},
			want: []string{
				"targets.go:18:12 ARITHMETIC_BASE RUNNABLE",
				"targets.go:20:18 ARITHMETIC_BASE RUNNABLE",
			},
		},
		"value pointer and parenthesized receivers normalize to Type.Method": {
			files: []string{targetsFileExpr},
			funcs: []string{`^Cache\.(Get|Put|Del)$`},
			want: []string{
				"targets.go:29:42 ARITHMETIC_BASE RUNNABLE",
				"targets.go:30:43 ARITHMETIC_BASE RUNNABLE",
				"targets.go:31:45 ARITHMETIC_BASE RUNNABLE",
			},
		},
		"generic value and pointer receivers normalize to base Type.Method": {
			files: []string{targetsFileExpr},
			funcs: []string{`^Box\.(Val|Ptr)$`, `^Pair\.(First|Second)$`},
			want: []string{
				"targets.go:35:43 ARITHMETIC_BASE RUNNABLE",
				"targets.go:36:44 ARITHMETIC_BASE RUNNABLE",
				"targets.go:40:49 ARITHMETIC_BASE RUNNABLE",
				"targets.go:41:53 ARITHMETIC_BASE RUNNABLE",
			},
		},
		"repeated init declarations narrowed by file AND function filter": {
			files: []string{targetsFileExpr},
			funcs: []string{`^init$`},
			want: []string{
				"targets.go:13:8 ARITHMETIC_BASE RUNNABLE",
				"targets.go:9:8 ARITHMETIC_BASE RUNNABLE",
			},
		},
		"neighboring functions on one line isolate tokens and Descartes mutants": {
			files:     []string{targetsFileExpr},
			funcs:     []string{`^Right$`},
			descartes: true,
			want: []string{
				"targets.go:43:41 EXTREME_CONSTANT RUNNABLE",
				"targets.go:43:41 EXTREME_ZERO RUNNABLE",
			},
		},
		"neighboring functions on one line isolate body token mutants": {
			files: []string{targetsFileExpr},
			funcs: []string{`^Right$`},
			want: []string{
				"targets.go:43:74 ARITHMETIC_BASE RUNNABLE",
			},
		},
		"selected function excludes parameter type expression and includes body": {
			files: []string{targetsFileExpr},
			funcs: []string{`^Sig$`},
			want: []string{
				"targets.go:44:42 ARITHMETIC_BASE RUNNABLE",
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			viperSet(map[string]any{
				configuration.UnleashDryRunKey:    true,
				configuration.UnleashDescartesKey: tc.descartes,
			})
			if !tc.descartes {
				disableDescartesTypes()
			}
			defer viperReset()

			targets, err := engine.NewTargets(tc.files, tc.funcs)
			if err != nil {
				t.Fatalf("NewTargets() error = %v, want nil", err)
			}
			mod := gomodule.GoModule{Name: expectedModule, Root: ".", CallingDir: "."}
			codeData := engine.CodeData{Cov: cov, Targets: targets}
			mut := engine.New(mod, codeData, newJobDealerStub(t), engine.WithDirFs(sys))
			res, err := mut.Run(context.Background())
			if err != nil {
				t.Fatalf("Run() error = %v, want nil", err)
			}

			if diff := cmp.Diff(tc.want, formatMutants(res.Mutants)); diff != "" {
				t.Errorf("mutants mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFeatureEnginePreservesSiblingFactsDirectivesAndStatusRules(t *testing.T) {
	t.Run("unselected sibling file still shadows predeclared identifier", func(t *testing.T) {
		viperSet(map[string]any{
			configuration.UnleashDryRunKey:    true,
			configuration.UnleashDescartesKey: true,
		})
		defer viperReset()

		sys := fstest.MapFS{
			"selected.go": {Data: []byte("package p\n\nfunc Ok(a int) bool {\n\treturn a > 0\n}\n")},
			"shadow.go":   {Data: []byte("package p\n\nvar true = 2 > 1\n")},
		}
		targets, err := engine.NewTargets([]string{`^selected\.go$`}, []string{`^Ok$`})
		if err != nil {
			t.Fatalf("NewTargets() error = %v, want nil", err)
		}
		mod := gomodule.GoModule{Name: expectedModule, Root: ".", CallingDir: "."}
		cov := coverage.Profile{"selected.go": {{StartLine: 4, StartCol: 2, EndLine: 4, EndCol: 14}}}
		mut := engine.New(mod, engine.CodeData{Cov: cov, Targets: targets}, newJobDealerStub(t), engine.WithDirFs(sys))
		res, err := mut.Run(context.Background())
		if err != nil {
			t.Fatalf("Run() error = %v, want nil", err)
		}

		// shadow.go shadows predeclared true, so EXTREME_CONSTANT is not eligible.
		want := []string{"selected.go:3:1 EXTREME_ZERO RUNNABLE"}
		if diff := cmp.Diff(want, formatMutants(res.Mutants)); diff != "" {
			t.Errorf("mutants mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("invalid directive in unselected function of retained file still fails", func(t *testing.T) {
		viperSet(map[string]any{configuration.UnleashDryRunKey: true})
		defer viperReset()

		const src = `package p

func Selected(a int) int {
	return a + 1
}

func Unselected(a int) int {
	//gremlins:unknown
	return a + 2
}
`
		targets, err := engine.NewTargets([]string{`^retained\.go$`}, []string{`^Selected$`})
		if err != nil {
			t.Fatalf("NewTargets() error = %v, want nil", err)
		}
		mod := gomodule.GoModule{Name: expectedModule, Root: ".", CallingDir: "."}
		sys := fstest.MapFS{"retained.go": {Data: []byte(src)}}
		mut := engine.New(mod, engine.CodeData{Targets: targets}, newJobDealerStub(t), engine.WithDirFs(sys))
		_, err = mut.Run(context.Background())
		if !errors.Is(err, engine.ErrDirective) {
			t.Fatalf("Run() error = %v, want errors.Is(_, ErrDirective)", err)
		}
	})

	t.Run("diff ignore equivalent line directive and test map rules hold inside selected function", func(t *testing.T) {
		viperSet(map[string]any{configuration.UnleashDryRunKey: true})
		disableDescartesTypes()
		defer viperReset()

		const src = `package p

func Selected(a int) int {
	x := a + 1 //gremlins:ignore ARITHMETIC_BASE
	y := x + 2 //gremlins:equivalent ARITHMETIC_BASE unchanged outside diff
	z := y + 3 //gremlins:equivalent ARITHMETIC_BASE Algebraically identical
//line generated.go:200
	w := z + 4
	return w + 5
}

func Unselected(a int) int {
	return a + 6
}
`
		targets, err := engine.NewTargets([]string{`^status_target\.go$`}, []string{`^Selected$`})
		if err != nil {
			t.Fatalf("NewTargets() error = %v, want nil", err)
		}
		testID := coverage.TestID{Pkg: expectedModule, Name: "TestSelected"}
		cov := coverage.Profile{
			retainedStatusFile: {{StartLine: 4, StartCol: 1, EndLine: 6, EndCol: 30}},
			"generated.go":     {{StartLine: 199, StartCol: 1, EndLine: 200, EndCol: 30}},
		}
		testMap := testProfilesStub{
			testID: cov,
		}
		// Physical lines 4, 6, 8, and 9 are in diff; physical line 5 is outside diff so SKIPPED wins over EQUIVALENT.
		d := diff.Diff{
			retainedStatusFile: {
				{StartLine: 4, EndLine: 4},
				{StartLine: 6, EndLine: 9},
			},
		}
		mod := gomodule.GoModule{Name: expectedModule, Root: ".", CallingDir: "."}
		sys := fstest.MapFS{retainedStatusFile: {Data: []byte(src)}}
		codeData := engine.CodeData{Cov: cov, Tests: testMap, Diff: d, Targets: targets}
		mut := engine.New(mod, codeData, newJobDealerStub(t), engine.WithDirFs(sys))
		res, err := mut.Run(context.Background())
		if err != nil {
			t.Fatalf("Run() error = %v, want nil", err)
		}

		want := []string{
			"generated.go:200:0 ARITHMETIC_BASE RUNNABLE",
			"generated.go:201:0 ARITHMETIC_BASE NOT COVERED",
			"status_target.go:5:9 ARITHMETIC_BASE SKIPPED",
			"status_target.go:6:9 ARITHMETIC_BASE EQUIVALENT",
		}
		if diff := cmp.Diff(want, formatMutants(res.Mutants)); diff != "" {
			t.Errorf("mutants mismatch (-want +got):\n%s", diff)
		}
		for _, m := range res.Mutants {
			if m.Status() == mutator.Runnable {
				cm, ok := m.(interface{ CoveringTests() []coverage.TestID })
				if !ok {
					t.Fatalf("mutant %T has no CoveringTests method", m)
				}
				if diff := cmp.Diff([]coverage.TestID{testID}, cm.CoveringTests()); diff != "" {
					t.Errorf("runnable mutant covering tests mismatch (-want +got):\n%s", diff)
				}
			}
		}
	})
}

func formatMutants(mutants []mutator.Mutator) []string {
	if len(mutants) == 0 {
		return nil
	}
	got := make([]string, 0, len(mutants))
	for _, m := range mutants {
		p := m.Position()
		got = append(got, fmt.Sprintf("%s:%d:%d %s %s", p.Filename, p.Line, p.Column, m.Type(), m.Status()))
	}
	slices.Sort(got)

	return got
}
