/*
 * Copyright 2022 The Gremlins Authors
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

package engine

import (
	"go/ast"
	"go/token"
	"path"
	"strings"

	"github.com/OpenRAE/go-rae-gremlins/internal/coverage"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
)

// maxRunPattern is the longest -run pattern of a test run. A longer pattern
// can pass the limit of one command argument: 128 KiB on Linux, and 32 KiB
// for the full command line on Windows. A run with more covering tests runs
// the whole test suites.
const maxRunPattern = 16 << 10

// maxCommandLine is the longest go test command line. A longer list of
// packages runs ./... from the module root, which runs the same tests and
// more.
const maxCommandLine = 24 << 10

// TestSelector tells if the tests of a package are known in full. Test
// selection uses only the packages whose tests are all in the test map.
type TestSelector interface {
	// Mapped reports whether the tests of a package are known in full.
	Mapped(pkg string) bool
}

// DependentFinder gives the packages that depend on a package, through their
// own code or through their tests.
type DependentFinder interface {
	// Dependents returns the packages that depend on pkg, without pkg.
	Dependents(pkg string) []string
}

// TestProfiles gives the tests of a test map and the profile of each test.
// coverage.TestMap gives them.
type TestProfiles interface {
	// Tests returns the tests of the map in a stable order.
	Tests() []coverage.TestID
	// Profile returns the blocks that the test id executed.
	Profile(id coverage.TestID) coverage.Profile
}

// coveredMutant is a mutant that knows the tests of the test map that execute
// it. The discovery gives this to each runnable mutant.
type coveredMutant interface {
	CoveringTests() []coverage.TestID
}

// WithTestSelection turns on test selection: a mutant runs only the tests
// that execute it, when the tests of every tested package are known.
func WithTestSelection(sel TestSelector) ExecutorDealerOption {
	return func(m MutantExecutorDealer) MutantExecutorDealer {
		m.selection.tests = sel

		return m
	}
}

// WithDependents turns on cross-package testing: a mutant also runs the tests
// of the packages that depend on its package.
func WithDependents(d DependentFinder) ExecutorDealerOption {
	return func(m MutantExecutorDealer) MutantExecutorDealer {
		m.selection.dependents = d

		return m
	}
}

// selection decides which packages and which tests run against a mutant.
type selection struct {
	tests      TestSelector
	dependents DependentFinder
}

// testRun is the one go test run that gives the status of a mutant: the
// packages to test and the tests to run in them. Empty tests means the whole
// test suites. fromRoot runs ./... from the module root.
type testRun struct {
	pkgs     []string
	tests    []string
	names    []string
	fromRoot bool
}

// pattern returns the -run pattern of the run, or "" for the whole suites.
func (r testRun) pattern() string {
	if len(r.tests) == 0 {
		return ""
	}

	return "^(" + strings.Join(r.tests, "|") + ")$"
}

// key returns the timeout key of the run. The timeout plan keeps samples for
// each key, and runs with the same packages and tests take the same time. A
// whole suite run of one package has the package as its key.
func (r testRun) key() string {
	k := strings.Join(r.pkgs, " ")
	if p := r.pattern(); p != "" {
		k += " -run " + p
	}

	return k
}

// plan returns the test run of m.
//
// The packages are the package of m and, with cross-package testing, the
// packages that depend on it. With test selection, the tests are the covering
// tests of m in these packages. Each case that cannot select with certainty
// runs the whole test suites of the packages: a package whose tests are not
// all mapped, a mutant with no covering test in the packages, and a pattern
// that is too long. This can only cost time, and never misses a test that
// can kill the mutant.
func (s selection) plan(m mutator.Mutator) testRun {
	pkg := m.Pkg()
	pkgs := []string{pkg}
	if s.dependents != nil {
		pkgs = append(pkgs, s.dependents.Dependents(pkg)...)
	}
	whole := testRun{pkgs: pkgs}
	if s.tests == nil {
		return whole
	}
	for _, p := range pkgs {
		if !s.tests.Mapped(p) {
			return whole
		}
	}
	cm, ok := m.(coveredMutant)
	if !ok {
		return whole
	}
	ids := keepIn(cm.CoveringTests(), pkgs)
	if len(ids) == 0 {
		return whole
	}

	var run testRun
	seenPkg := make(map[string]struct{}, len(ids))
	seenName := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := seenPkg[id.Pkg]; !ok {
			seenPkg[id.Pkg] = struct{}{}
			run.pkgs = append(run.pkgs, id.Pkg)
		}
		// The -run pattern applies to every package of the run, so a name
		// shared by two packages runs in both. That runs more tests, never
		// fewer, and it saves a go test run for each package.
		if _, ok := seenName[id.Name]; !ok {
			seenName[id.Name] = struct{}{}
			run.tests = append(run.tests, id.Name)
		}
		run.names = append(run.names, id.String())
	}
	if len(run.pattern()) > maxRunPattern {
		return whole
	}

	return run
}

// keepIn returns the tests of ids that are in one of pkgs.
func keepIn(ids []coverage.TestID, pkgs []string) []coverage.TestID {
	in := make(map[string]struct{}, len(pkgs))
	for _, p := range pkgs {
		in[p] = struct{}{}
	}
	var kept []coverage.TestID
	for _, id := range ids {
		if _, ok := in[id.Pkg]; ok {
			kept = append(kept, id)
		}
	}

	return kept
}

// testCoverage gives the tests of a test map that execute a position of one
// parsed file. It uses the rules of fileCoverage with the profile of each
// test, so a test covers a mutant exactly when the profile of that test alone
// makes the mutant runnable.
type testCoverage struct {
	ids  []coverage.TestID
	covs []fileCoverage
}

// newTestCoverage returns the test coverage of file. tests is nil without
// test selection. A test that ran no code of the package of the file cannot
// cover a position of the file, so it is left out.
func newTestCoverage(set *token.FileSet, file *ast.File, tests TestProfiles, built bool) testCoverage {
	if tests == nil {
		return testCoverage{}
	}
	dir := path.Dir(set.Position(file.Package).Filename)
	var tc testCoverage
	for _, id := range tests.Tests() {
		profile := tests.Profile(id)
		if !profile.IsDirCovered(dir) {
			continue
		}
		tc.ids = append(tc.ids, id)
		tc.covs = append(tc.covs, newFileCoverage(set, file, profile, built))
	}

	return tc
}

// covering returns the tests that cover pos, in the order of the test map.
func (tc testCoverage) covering(pos token.Pos) []coverage.TestID {
	var ids []coverage.TestID
	for i, c := range tc.covs {
		if c.isCovered(pos) {
			ids = append(ids, tc.ids[i])
		}
	}

	return ids
}
