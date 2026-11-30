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

package engine_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/coverage"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine/workerpool"
	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
)

const (
	vmPkg   = "example.com/vm"
	rootPkg = "example.com"
	// subDir is a calling directory below the module root.
	subDir = "sub"
	// discoveryFile is the file name of discoverySource.
	discoveryFile = "p.go"
)

// selectorStub stands in for the test map: it knows which packages are
// mapped in full.
type selectorStub map[string]bool

func (s selectorStub) Mapped(pkg string) bool { return s[pkg] }

// dependentsStub stands in for the import graph.
type dependentsStub map[string][]string

func (d dependentsStub) Dependents(pkg string) []string { return d[pkg] }

// runRecord is the go test command that one executor ran, with the value of
// -timeout left out, and the directory that it ran in.
type runRecord struct {
	args string
}

type runRecorder struct {
	runs []runRecord
	cmds []*exec.Cmd
	m    sync.Mutex
}

func (r *runRecorder) exec(ctx context.Context, command string, args ...string) *exec.Cmd {
	r.m.Lock()
	defer r.m.Unlock()
	shown := make([]string, len(args))
	copy(shown, args)
	for i := range shown {
		if shown[i] == "-timeout" && i+1 < len(shown) {
			shown[i+1] = "T"
		}
	}
	cmd := fakeExecCommandSuccess(ctx, command, args...)
	r.runs = append(r.runs, runRecord{args: command + " " + strings.Join(shown, " ")})
	r.cmds = append(r.cmds, cmd)

	return cmd
}

// first returns the arguments and the directory of the first run. The
// executor sets the directory after it makes the command.
func (r *runRecorder) first() (string, string, int) {
	r.m.Lock()
	defer r.m.Unlock()
	if len(r.runs) == 0 {
		return "", "", 0
	}

	return r.runs[0].args, r.cmds[0].Dir, len(r.runs)
}

// selectionRun is one executor run of a mutant of vmPkg.
type selectionRun struct {
	sel        engine.TestSelector
	dependents engine.DependentFinder
	covering   []coverage.TestID
	callingDir string
	intMode    bool
	crossKey   bool
}

// run runs the executor of a runnable mutant of vmPkg once and returns the
// go test command, its directory, and the mutant.
func (sr selectionRun) run(t *testing.T) (string, string, *mutantStub) {
	t.Helper()
	viperSet(map[string]any{
		configuration.UnleashDryRunKey:       false,
		configuration.UnleashIntegrationMode: sr.intMode,
		configuration.UnleashCrossPackageKey: sr.crossKey,
	})
	t.Cleanup(viperReset)

	rec := &runRecorder{}
	callingDir := sr.callingDir
	if callingDir == "" {
		callingDir = "."
	}
	mod := gomodule.GoModule{Name: rootPkg, Root: ".", CallingDir: callingDir}
	opts := []engine.ExecutorDealerOption{engine.WithExecContext(rec.exec)}
	if sr.sel != nil {
		opts = append(opts, engine.WithTestSelection(sr.sel))
	}
	if sr.dependents != nil {
		opts = append(opts, engine.WithDependents(sr.dependents))
	}
	mjd := newExecutorDealer(t, mod, newWdDealerStub(t), expectedTimeout, opts...)
	mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ConditionalsBoundary, pkg: vmPkg, covering: sr.covering}

	outCh := make(chan engine.ExecutorResult, 1)
	wg := sync.WaitGroup{}
	wg.Add(1)
	res := startExecutor(t, mjd.NewExecutor(mut, outCh, &wg), &workerpool.Worker{Name: testWorkerName, ID: 1},
		outCh, &wg, "selection executor")
	if res.Err != nil {
		t.Fatalf("executor result error = %v, want nil", res.Err)
	}
	args, dir, n := rec.first()
	if n != 1 {
		t.Fatalf("go test runs = %d, want 1", n)
	}

	return args, dir, mut
}

func ids(pairs ...string) []coverage.TestID {
	var out []coverage.TestID
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, coverage.TestID{Pkg: pairs[i], Name: pairs[i+1]})
	}

	return out
}

const goTest = "go test -timeout T -failfast -vet=off"

func TestFeatureSelectionRunsOnlyTheTestsThatExecuteTheMutant(t *testing.T) {
	got, _, mut := selectionRun{
		sel:      selectorStub{vmPkg: true},
		covering: ids(vmPkg, "TestSize", vmPkg, "TestClamp"),
	}.run(t)

	want := goTest + " -count=1 -run ^(TestSize|TestClamp)$ " + vmPkg
	if got != want {
		t.Errorf("go test command = %q, want %q", got, want)
	}
	wantTests := []string{vmPkg + ".TestSize", vmPkg + ".TestClamp"}
	if diff := cmp.Diff(wantTests, mut.TestsRun()); diff != "" {
		t.Errorf("TestsRun() mismatch (-want +got):\n%s", diff)
	}
}

// TestFeatureSelectionKeepsToTheMutatedPackageByDefault checks that without
// cross-package testing, a covering test of another package does not run.
func TestFeatureSelectionKeepsToTheMutatedPackageByDefault(t *testing.T) {
	got, _, _ := selectionRun{
		sel:      selectorStub{vmPkg: true, rootPkg: true},
		covering: ids(rootPkg, "TestRange", vmPkg, "TestSize"),
	}.run(t)

	want := goTest + " -count=1 -run ^(TestSize)$ " + vmPkg
	if got != want {
		t.Errorf("go test command = %q, want %q", got, want)
	}
}

// TestFeatureSelectionRunsCoveringTestsOfDependents checks one go test run for all
// the selected packages, with a name once in the pattern, and -p 1 for the
// memory limit of one mutant.
func TestFeatureSelectionRunsCoveringTestsOfDependents(t *testing.T) {
	got, _, mut := selectionRun{
		sel:        selectorStub{vmPkg: true, rootPkg: true},
		dependents: dependentsStub{vmPkg: {rootPkg}},
		covering:   ids(rootPkg, "TestSize", rootPkg, "TestRange", vmPkg, "TestSize"),
	}.run(t)

	want := goTest + " -p 1 -count=1 -run ^(TestSize|TestRange)$ " + rootPkg + " " + vmPkg
	if got != want {
		t.Errorf("go test command = %q, want %q", got, want)
	}
	wantTests := []string{rootPkg + ".TestSize", rootPkg + ".TestRange", vmPkg + ".TestSize"}
	if diff := cmp.Diff(wantTests, mut.TestsRun()); diff != "" {
		t.Errorf("TestsRun() mismatch (-want +got):\n%s", diff)
	}
}

func TestFeatureCrossPackageWithoutSelectionRunsTheWholeSuitesOfTheDependents(t *testing.T) {
	got, _, mut := selectionRun{dependents: dependentsStub{vmPkg: {rootPkg}}}.run(t)

	want := goTest + " -p 1 -count=1 " + vmPkg + " " + rootPkg
	if got != want {
		t.Errorf("go test command = %q, want %q", got, want)
	}
	if len(mut.TestsRun()) != 0 {
		t.Errorf("TestsRun() = %v, want none for whole suites", mut.TestsRun())
	}
}

// TestFeatureSelectionFallsBackToTheWholeSuites checks each case where selection
// cannot be sure. Each one runs the whole suites of the packages. The
// unmapped dependent case is the regression of issue #249: the tests of a
// dependent that is not mapped were skipped, and a mutant that only they kill
// was LIVED.
func TestFeatureSelectionFallsBackToTheWholeSuites(t *testing.T) {
	longNames := make([]string, 0, 2000)
	for i := range 2000 {
		longNames = append(longNames, vmPkg, fmt.Sprintf("TestWithAVeryLongNameNumber%04d", i))
	}
	testCases := map[string]struct {
		run  selectionRun
		want string
	}{
		"the mutated package is not mapped": {
			run:  selectionRun{sel: selectorStub{}, covering: ids(vmPkg, "TestSize")},
			want: goTest + " -count=1 " + vmPkg,
		},
		"a dependent package is not mapped": {
			run: selectionRun{
				sel:        selectorStub{vmPkg: true},
				dependents: dependentsStub{vmPkg: {rootPkg}},
				covering:   ids(vmPkg, "TestSize"),
			},
			want: goTest + " -p 1 -count=1 " + vmPkg + " " + rootPkg,
		},
		"no covering test": {
			run:  selectionRun{sel: selectorStub{vmPkg: true}},
			want: goTest + " -count=1 " + vmPkg,
		},
		"only another package covers it": {
			run:  selectionRun{sel: selectorStub{vmPkg: true, rootPkg: true}, covering: ids(rootPkg, "TestRange")},
			want: goTest + " -count=1 " + vmPkg,
		},
		"the pattern is too long for one argument": {
			run:  selectionRun{sel: selectorStub{vmPkg: true}, covering: ids(longNames...)},
			want: goTest + " -count=1 " + vmPkg,
		},
		"integration mode": {
			run:  selectionRun{sel: selectorStub{vmPkg: true}, covering: ids(vmPkg, "TestSize"), intMode: true},
			want: goTest + " -p 1 ./...",
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			got, _, mut := tc.run.run(t)
			if got != tc.want {
				t.Errorf("go test command = %q, want %q", got, tc.want)
			}
			if len(mut.TestsRun()) != 0 {
				t.Errorf("TestsRun() = %v, want none for whole suites", mut.TestsRun())
			}
		})
	}
}

// TestFeatureSelectionKeepsAPatternAtTheLimit checks the exact limit of the
// -run pattern: 16 KiB selects, and one more byte runs the whole suite.
func TestFeatureSelectionKeepsAPatternAtTheLimit(t *testing.T) {
	const limit = 16 << 10
	// The pattern is "^(" + name + ")$".
	atLimit := "Test" + strings.Repeat("A", limit-len("^()$")-len("Test"))
	testCases := map[string]struct {
		name string
		want string
	}{
		"a pattern at the limit selects":        {name: atLimit, want: goTest + " -count=1 -run ^(" + atLimit + ")$ " + vmPkg},
		"a longer pattern runs the whole suite": {name: atLimit + "A", want: goTest + " -count=1 " + vmPkg},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			got, _, _ := selectionRun{sel: selectorStub{vmPkg: true}, covering: ids(vmPkg, tc.name)}.run(t)
			if got != tc.want {
				t.Errorf("go test command = %.80q..., want %.80q...", got, tc.want)
			}
		})
	}
}

// TestFeatureSelectionRunsTheModuleWhenThePackageListIsTooLong checks that
// a command line longer than the platform limit runs ./... from the module
// root with the same tests (issue #249).
func TestFeatureSelectionRunsTheModuleWhenThePackageListIsTooLong(t *testing.T) {
	var many []string
	for i := range 1000 {
		many = append(many, fmt.Sprintf("example.com/a/rather/long/package/path/number%04d", i))
	}
	got, dir, mut := selectionRun{dependents: dependentsStub{vmPkg: many}, callingDir: subDir}.run(t)

	want := goTest + " -p 1 -count=1 ./..."
	if got != want {
		t.Errorf("go test command = %q, want %q", got, want)
	}
	// The mutant works in the calling directory "sub" of the module copy.
	if wantDir := filepath.Dir(mut.Workdir()); dir != wantDir {
		t.Errorf("go test command Dir = %q, want the module root of the copy %q", dir, wantDir)
	}
}

// TestFeatureCrossPackageSettingWithoutDependentsDoesNotPanic checks that
// the cross-package setting alone does not make the executor read a nil
// dependency graph (issue #249). The option, not the setting, turns on
// cross-package testing.
func TestFeatureCrossPackageSettingWithoutDependentsDoesNotPanic(t *testing.T) {
	got, _, _ := selectionRun{crossKey: true}.run(t)

	want := goTest + " -count=1 " + vmPkg
	if got != want {
		t.Errorf("go test command = %q, want %q", got, want)
	}
}

// discoverySource has an extreme mutant site, an if condition, and a switch
// case expression. The coverage profile has no block for the func keyword or
// for a case expression.
const discoverySource = `package p

func clamp(a int) int {
	if a > 10 {
		return 10
	}
	return a
}

func kind(a int) string {
	switch {
	case a < 0:
		return "neg"
	}
	return "pos"
}
`

// testProfilesStub is a test map with fixed profiles.
type testProfilesStub map[coverage.TestID]coverage.Profile

func (s testProfilesStub) Tests() []coverage.TestID {
	keys := make([]coverage.TestID, 0, len(s))
	for k := range s {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b coverage.TestID) int { return strings.Compare(a.String(), b.String()) })

	return keys
}

func (s testProfilesStub) Profile(id coverage.TestID) coverage.Profile { return s[id] }

// TestFeatureDiscoveryGivesTheCoveringTests checks that each runnable mutant
// gets the tests whose profile alone makes it runnable (issue #249). The
// extreme mutants are at the func keyword, and the case expression has no
// block, so a lookup of the mutant position finds no test. The covering tests
// use the coverage position of the mutant status instead.
func TestFeatureDiscoveryGivesTheCoveringTests(t *testing.T) {
	clampTest := coverage.TestID{Pkg: rootPkg, Name: "TestClamp"}
	kindTest := coverage.TestID{Pkg: "example.com/other", Name: "TestKind"}
	idleTest := coverage.TestID{Pkg: rootPkg, Name: "TestIdle"}
	tests := testProfilesStub{
		clampTest: {discoveryFile: {{StartLine: 4, StartCol: 2, EndLine: 4, EndCol: 12}, {StartLine: 4, StartCol: 12, EndLine: 6, EndCol: 3}}},
		// The body of the case clause ran, so its case expression ran.
		kindTest: {discoveryFile: {{StartLine: 11, StartCol: 2, EndLine: 11, EndCol: 10}, {StartLine: 12, StartCol: 13, EndLine: 13, EndCol: 15}}},
		// A test that ran other code of the package covers no mutant here.
		idleTest: {"q.go": {{StartLine: 3, StartCol: 1, EndLine: 3, EndCol: 9}}},
	}
	var union []coverage.Profile
	for _, id := range tests.Tests() {
		union = append(union, tests[id])
	}
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()
	mod := gomodule.GoModule{Name: rootPkg, Root: ".", CallingDir: "."}
	sys := fstest.MapFS{discoveryFile: {Data: []byte(discoverySource)}}
	codeData := engine.CodeData{Cov: coverage.Merge(union...), Tests: tests}
	res := runEngine(t, engine.New(mod, codeData, newJobDealerStub(t), engine.WithDirFs(sys)))

	got := make(map[string][]coverage.TestID)
	for _, m := range res.Mutants {
		if m.Status() != mutator.Runnable {
			t.Errorf("mutant %s at %v status = %s, want RUNNABLE", m.Type(), m.Position(), m.Status())

			continue
		}
		cm, ok := m.(interface{ CoveringTests() []coverage.TestID })
		if !ok {
			t.Fatalf("mutant %T has no CoveringTests method", m)
		}
		got[fmt.Sprintf("%d:%d", m.Position().Line, m.Position().Column)] = cm.CoveringTests()
	}
	want := map[string][]coverage.TestID{
		"3:1":  {clampTest},
		"4:7":  {clampTest},
		"10:1": {kindTest},
		"12:9": {kindTest},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("covering tests by mutant position mismatch (-want +got):\n%s", diff)
	}
}
