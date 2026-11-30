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

package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/coverage"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine/workdir"
	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
	"github.com/OpenRAE/go-rae-gremlins/internal/log"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// The module of the in-process schemata runs.
const (
	modulePath = "example.com/m"
	moduleFile = "p.go"
)

// binaryHelperArg separates the mode of a test binary stand-in from the test
// flags of its helper process.
const binaryHelperArg = "--schema-binary"

// schemataModule is the source of the module of the in-process schemata
// runs: two covered functions, three mutants of the default types.
const schemataModule = "package m\n\nfunc Add(a, b int) int { return a + b }\n\nfunc Less(a, b int) bool { return a < b }\n"

// TestFeatureSchemaBinaryHelperProcess is not a test: it is the test binary of a
// schema build that the in-process schemata runs start. It fails when the
// active mutant has an odd id, and passes otherwise. In mode "fail-null" it
// also fails without a mutant. It exits 3 when the run does not give it the
// overlay in GOFLAGS, and 4 when PWD does not name its directory. Run as a
// test, it returns. In mode "gotest" it is the go command, and passes.
func TestFeatureSchemaBinaryHelperProcess(t *testing.T) {
	t.Helper()
	i := slices.Index(os.Args, binaryHelperArg)
	if i < 0 {
		return
	}
	if os.Args[i+1] == "gotest" {
		os.Exit(0)
	}
	if !strings.Contains(os.Getenv("GOFLAGS"), "-overlay=") {
		os.Exit(3)
	}
	if wd, err := os.Getwd(); err != nil || os.Getenv("PWD") != wd {
		os.Exit(4)
	}
	id, err := strconv.Atoi(os.Getenv(schemata.MutantEnv))
	switch {
	case err != nil && os.Args[i+1] == "fail-null":
		os.Exit(1)
	case err == nil && id%2 == 1:
		os.Exit(1)
	}
	os.Exit(0)
}

// helperBinary returns the execContext that starts the test binary stand-in
// in mode, for a schema run and a null run. For the go test run of a mutant
// that the schema build does not place, it starts the stand-in in the mode
// "gotest", which passes.
func helperBinary(mode string) execContext {
	return func(ctx context.Context, name string, _ ...string) *exec.Cmd {
		run := mode
		if name == "go" {
			run = "gotest"
		}

		//nolint:gosec // G204, G702: os.Args[0] is this test binary, the arguments are the test's own values, and no shell runs.
		return exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFeatureSchemaBinaryHelperProcess$", "--", binaryHelperArg, run)
	}
}

// schemataRunFixture is an engine with schemata over the module of
// schemataModule, with a fake schema build.
type schemataRunFixture struct {
	dealer *MutantExecutorDealer
	tests  TestProfiles
	log    *bytes.Buffer
	root   string
}

// newSchemataRunFixture writes the module and returns the engine fixture,
// with the test binary stand-in in mode and the schema build of prepare.
func newSchemataRunFixture(t *testing.T, mode string, prepare schemataPrepareFunc) *schemataRunFixture {
	t.Helper()
	// The default types only, whatever the other tests of the package set.
	for _, mt := range mutator.Types {
		key := configuration.MutantTypeEnabledKey(mt)
		prev := configuration.Get[bool](key)
		t.Cleanup(func() { configuration.Set(key, prev) })
		configuration.Set(key, configuration.IsDefaultEnabled(mt))
	}
	root := t.TempDir()
	for name, content := range map[string]string{"go.mod": "module example.com/m\n\ngo 1.22\n", moduleFile: schemataModule} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mod := gomodule.GoModule{Name: modulePath, Root: root, CallingDir: "."}
	wdd := workdir.NewCachedDealer(t.TempDir(), root)
	t.Cleanup(wdd.Clean)
	out := &bytes.Buffer{}
	log.Init(out, &bytes.Buffer{})
	t.Cleanup(log.Reset)

	return &schemataRunFixture{
		root: root,
		log:  out,
		dealer: &MutantExecutorDealer{
			wdDealer:       wdd,
			execContext:    helperBinary(mode),
			timeouts:       newTimeoutPlan(10*time.Second, 0, 5, 0, true),
			schemaTimeouts: newTimeoutPlan(10*time.Second, 0, 5, 0, true),
			overlays:       newOverlayCache(),
			mod:            mod,
			buildCache:     t.TempDir(),
			memory:         memoryPlan{slots: make(chan struct{}, 4)},
			schemata:       true,
			prepare:        prepare,
		},
	}
}

// run runs the engine of the fixture and returns its mutants by type and
// line.
func (f *schemataRunFixture) run(ctx context.Context, t *testing.T) (map[string]mutator.Mutator, error) {
	t.Helper()
	cov := coverage.Profile{moduleFile: {{StartLine: 3, StartCol: 1, EndLine: 5, EndCol: 50}}}
	eng := New(f.dealer.mod, CodeData{Cov: cov, Tests: f.tests}, f.dealer)
	res, err := eng.Run(ctx)
	got := map[string]mutator.Mutator{}
	for _, m := range res.Mutants {
		got[m.Type().String()+"@"+strconv.Itoa(m.Position().Line)] = m
	}

	return got, err
}

// fakeBuild returns a schema build in a new directory: a binary and the
// rewritten p.go of the module package.
func fakeBuild(t *testing.T, cfg schemata.BuildConfig) schemata.Build {
	t.Helper()
	src := t.TempDir()
	bin := filepath.Join(t.TempDir(), "m.test")
	for path, content := range map[string]string{bin: "binary", filepath.Join(src, moduleFile): schemataModule} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return schemata.Build{
		Dir: cfg.CopyDir, Src: src, Rewritten: []string{moduleFile},
		Binaries: map[string]string{modulePath: bin}, NoTests: map[string]bool{},
	}
}

// TestFeatureSchemataRunInProcess runs the engine with schemata over a fake schema
// build that places two mutants and nets the third. It requires the placed
// mutants judged by the test binary with their ids, their snippets taken,
// the netted mutant judged with go test, the summary logged, and the build
// kept.
func TestFeatureSchemataRunInProcess(t *testing.T) {
	keep := filepath.Join(t.TempDir(), "kept")
	t.Setenv(SchemataKeepEnv, keep)
	var gotCfg schemata.BuildConfig
	var gotCands []schemata.Candidate
	var nullErr error
	f := newSchemataRunFixture(t, "pass", func(_ context.Context, cfg schemata.BuildConfig, cands []schemata.Candidate,
		nullRun schemata.NullRunFunc,
	) (schemata.Plan, error) {
		gotCfg, gotCands = cfg, cands
		b := fakeBuild(t, cfg)
		nullErr = nullRun(&b, modulePath, b.Binaries[modulePath])
		plan := schemata.Plan{Build: b}
		for i := range cands[:len(cands)-1] {
			plan.Placed = append(plan.Placed, schemata.Placed{Index: i, ID: i + 1})
		}
		plan.Netted = []schemata.Netted{{Index: len(cands) - 1, Reason: "schemata: no site\nmore"}}

		return plan, nil
	})
	got, err := f.run(context.Background(), t)
	if err != nil {
		t.Fatal(err)
	}
	if nullErr != nil {
		t.Errorf("null run: %v", nullErr)
	}
	root, err := schemata.RealDir(f.root)
	if err != nil {
		t.Fatal(err)
	}
	if gotCfg.ModRoot != root || gotCfg.CopyDir == "" || gotCfg.WorkDir == "" || gotCfg.BuildCache != f.dealer.buildCache {
		t.Errorf("build configuration %+v, want the real module root %s, a copy, a work directory, and the build cache", gotCfg, root)
	}
	if len(gotCands) != 3 || gotCands[0].File != filepath.Join(root, moduleFile) || gotCands[0].Pkg != modulePath {
		t.Errorf("candidates %+v, want the three mutants of p.go", gotCands)
	}
	want := map[string]mutator.Status{
		// Mutant 1 has an odd id: its binary run fails.
		"ARITHMETIC_BASE@3": mutator.Killed,
		// Mutant 2 has an even id: its binary run passes.
		"CONDITIONALS_BOUNDARY@5": mutator.Lived,
		// The netted mutant runs with go test, which the stand-in passes.
		"CONDITIONALS_NEGATION@5": mutator.Lived,
	}
	for k, w := range want {
		m, ok := got[k]
		if !ok {
			t.Errorf("no mutant %s in %v", k, got)

			continue
		}
		if m.Status() != w {
			t.Errorf("%s: %s, want %s", k, m.Status(), w)
		}
		if len(m.OrigSnippet()) == 0 || len(m.MutatedSnippet()) == 0 {
			t.Errorf("%s has no snippets", k)
		}
	}
	for _, line := range []string{
		"Schemata: 2 mutants placed in the schema build, 1 run with go test\n",
		"Schemata: CONDITIONALS_NEGATION at p.go:5:37 runs with go test: schemata: no site\n",
		"Schemata: build kept in " + keep + "\n",
	} {
		if !strings.Contains(f.log.String(), line) {
			t.Errorf("log lacks %q:\n%s", line, f.log.String())
		}
	}
	checkKeptIndex(t, keep)
}

// checkKeptIndex requires the kept build in keep to index two placed
// mutants, the binary and the rewritten source.
func checkKeptIndex(t *testing.T, keep string) {
	t.Helper()
	data, err := fs.ReadFile(os.DirFS(keep), "index.json")
	if err != nil {
		t.Fatal(err)
	}
	var idx keptIndex
	if err := json.Unmarshal(data, &idx); err != nil {
		t.Fatal(err)
	}
	if len(idx.Mutants) != 2 || idx.Mutants[0].ID != 1 || idx.Mutants[0].Type != "ARITHMETIC_BASE" {
		t.Errorf("kept mutants %+v, want the two placed mutants", idx.Mutants)
	}
	for _, rel := range []string{filepath.Join("bin", "m.test"), filepath.Join("src", moduleFile)} {
		if _, err := os.Stat(filepath.Join(keep, rel)); err != nil {
			t.Errorf("kept build lacks %s: %v", rel, err)
		}
	}
}

// TestFeatureSchemataRunInProcessCases runs the engine with schemata where the
// schema build has no test binary for the package, where the null run
// fails, and where the run ends during the preparation.
func TestFeatureSchemataRunInProcessCases(t *testing.T) {
	placeAll := func(b schemata.Build, cands []schemata.Candidate) schemata.Plan {
		plan := schemata.Plan{Build: b}
		for i := range cands {
			plan.Placed = append(plan.Placed, schemata.Placed{Index: i, ID: i + 1})
		}

		return plan
	}
	t.Run("no_test_files", func(t *testing.T) {
		f := newSchemataRunFixture(t, "fail-null", func(_ context.Context, cfg schemata.BuildConfig, cands []schemata.Candidate,
			_ schemata.NullRunFunc,
		) (schemata.Plan, error) {
			b := fakeBuild(t, cfg)
			b.Binaries, b.NoTests = map[string]string{}, map[string]bool{modulePath: true}

			return placeAll(b, cands), nil
		})
		got, err := f.run(context.Background(), t)
		if err != nil {
			t.Fatal(err)
		}
		for k, m := range got {
			if m.Status() != mutator.Lived {
				t.Errorf("%s: %s, want LIVED, as go test passes a package without test files", k, m.Status())
			}
		}
	})
	t.Run("null_run_fails", func(t *testing.T) {
		var nullErr error
		f := newSchemataRunFixture(t, "fail-null", func(_ context.Context, cfg schemata.BuildConfig, cands []schemata.Candidate,
			nullRun schemata.NullRunFunc,
		) (schemata.Plan, error) {
			b := fakeBuild(t, cfg)
			nullErr = nullRun(&b, modulePath, b.Binaries[modulePath])
			plan := schemata.Plan{Build: b}
			for i := range cands {
				plan.Netted = append(plan.Netted, schemata.Netted{Index: i, Reason: "the null run failed"})
			}

			return plan, nil
		})
		if _, err := f.run(context.Background(), t); err != nil {
			t.Fatal(err)
		}
		if nullErr == nil || !strings.Contains(nullErr.Error(), "without a mutant: KILLED") {
			t.Errorf("null run error %v, want the failed tests without a mutant", nullErr)
		}
	})
	t.Run("missing_binary", func(t *testing.T) {
		f := newSchemataRunFixture(t, "pass", func(_ context.Context, cfg schemata.BuildConfig, cands []schemata.Candidate,
			_ schemata.NullRunFunc,
		) (schemata.Plan, error) {
			b := fakeBuild(t, cfg)
			b.Binaries = map[string]string{}

			return placeAll(b, cands), nil
		})
		if _, err := f.run(context.Background(), t); err == nil || !strings.Contains(err.Error(), "no schema test binary") {
			t.Errorf("Run() = %v, want the error of a placed mutant without a binary", err)
		}
	})
	t.Run("run_ends_during_preparation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f := newSchemataRunFixture(t, "pass", func(context.Context, schemata.BuildConfig, []schemata.Candidate,
			schemata.NullRunFunc,
		) (schemata.Plan, error) {
			cancel()

			return schemata.Plan{}, context.Canceled
		})
		got, err := f.run(ctx, t)
		if !errors.Is(err, context.Canceled) || len(got) != 0 {
			t.Errorf("Run() = %d mutants, %v; want none and the cancellation", len(got), err)
		}
	})
}

// mappedStub is a TestSelector whose mapped packages are the keys with true.
type mappedStub map[string]bool

func (m mappedStub) Mapped(pkg string) bool { return m[pkg] }

// profilesStub is a test map with fixed profiles, in the order of ids.
type profilesStub struct {
	profiles map[coverage.TestID]coverage.Profile
	ids      []coverage.TestID
}

func (p profilesStub) Tests() []coverage.TestID { return p.ids }

func (p profilesStub) Profile(id coverage.TestID) coverage.Profile { return p.profiles[id] }

// TestFeatureSchemataRunsTheCoveringTests checks that with test selection,
// the test binary of a placed mutant runs only the covering tests of the
// mutant (issue #249), and that the null run runs the whole suite.
func TestFeatureSchemataRunsTheCoveringTests(t *testing.T) {
	addTest := coverage.TestID{Pkg: modulePath, Name: "TestAdd"}
	lessTest := coverage.TestID{Pkg: modulePath, Name: "TestLess"}
	f := newSchemataRunFixture(t, "pass", func(_ context.Context, cfg schemata.BuildConfig, cands []schemata.Candidate,
		nullRun schemata.NullRunFunc,
	) (schemata.Plan, error) {
		b := fakeBuild(t, cfg)
		if err := nullRun(&b, modulePath, b.Binaries[modulePath]); err != nil {
			return schemata.Plan{}, err
		}
		plan := schemata.Plan{Build: b}
		for i := range cands {
			plan.Placed = append(plan.Placed, schemata.Placed{Index: i, ID: 2 * (i + 1)})
		}

		return plan, nil
	})
	f.tests = profilesStub{
		ids: []coverage.TestID{addTest, lessTest},
		profiles: map[coverage.TestID]coverage.Profile{
			addTest:  {moduleFile: {{StartLine: 3, StartCol: 1, EndLine: 3, EndCol: 50}}},
			lessTest: {moduleFile: {{StartLine: 5, StartCol: 1, EndLine: 5, EndCol: 50}}},
		},
	}
	f.dealer.selection = selection{tests: mappedStub{modulePath: true}}
	var mu sync.Mutex
	var runs [][]string
	inner := f.dealer.execContext
	f.dealer.execContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		mu.Lock()
		runs = append(runs, slices.Clone(args))
		mu.Unlock()

		return inner(ctx, name, args...)
	}

	got, err := f.run(context.Background(), t)
	if err != nil {
		t.Fatal(err)
	}

	var patterns []string
	for _, args := range runs {
		p := ""
		for _, a := range args {
			if v, ok := strings.CutPrefix(a, "-test.run="); ok {
				p = v
			}
		}
		patterns = append(patterns, p)
	}
	slices.Sort(patterns)
	// The null run and the three placed mutants.
	want := []string{"", "^(TestAdd)$", "^(TestLess)$", "^(TestLess)$"}
	if diff := cmp.Diff(want, patterns); diff != "" {
		t.Errorf("-test.run patterns of the binary runs mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{modulePath + ".TestAdd"}, got["ARITHMETIC_BASE@3"].TestsRun()); diff != "" {
		t.Errorf("TestsRun() of ARITHMETIC_BASE@3 mismatch (-want +got):\n%s", diff)
	}
}
