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

package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/coverage"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine/workdir"
	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
	"github.com/OpenRAE/go-rae-gremlins/internal/log"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
	"github.com/OpenRAE/go-rae-gremlins/internal/typeinfo"
)

// schemataRun is the outcome of one engine run over a fixture module: the
// status of each mutant by position and type, and the info log.
type schemataRun struct {
	statuses map[string]mutator.Status
	log      string
}

// runFixtureModule runs the engine over the fixture module at root, named
// name, with every mutation type enabled and the settings of extra, as the
// unleash command wires it: a coverage run, the type facts, and the executor
// dealer of the coverage result.
//
// It captures the process-wide log and holds the configuration lock.
func runFixtureModule(t *testing.T, root, name string, extra map[string]any) schemataRun {
	t.Helper()
	run, err := runFixtureModuleErr(t, root, name, extra)
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	return run
}

// runFixtureModuleErr is runFixtureModule, but it returns the error of the
// engine run with the mutants that the run reported.
func runFixtureModuleErr(t *testing.T, root, name string, extra map[string]any) (schemataRun, error) {
	t.Helper()
	// A generous margin: the adaptive timeout of a loaded machine must not
	// stop a passing run, on either path, or the statuses differ for it.
	settings := map[string]any{configuration.UnleashTimeoutSafetyMarginKey: 10}
	maps.Copy(settings, extra)
	viperSet(settings)
	defer viperReset()
	out := &bytes.Buffer{}
	log.Init(out, &bytes.Buffer{})
	defer log.Reset()

	ctx := context.Background()
	mod := gomodule.GoModule{Name: name, Root: root, CallingDir: "."}
	workDir := t.TempDir()
	buildCache := goBuildCache(t)
	cov, err := coverage.New(workDir, buildCache, mod).Run(ctx)
	if err != nil {
		t.Fatalf("coverage: %v", err)
	}
	facts, err := typeinfo.Load(ctx, root, "./...", "", buildCache)
	if err != nil {
		t.Fatalf("type facts: %v", err)
	}
	wdd := workdir.NewCachedDealer(workDir, root)
	defer wdd.Clean()
	dealer, err := engine.NewExecutorDealer(mod, wdd, buildCache, cov)
	if err != nil {
		t.Fatal(err)
	}
	eng := engine.New(mod, engine.CodeData{Cov: cov.Profile, Facts: facts}, dealer)
	res, err := eng.Run(ctx)
	statuses := map[string]mutator.Status{}
	for _, m := range res.Mutants {
		statuses[fmt.Sprintf("%s %s", m.Position(), m.Type())] = m.Status()
	}

	return schemataRun{statuses: statuses, log: out.String()}, err
}

// schemataCounts reads the placed and the go test counts of the schemata
// summary line of a run log.
var schemataCounts = regexp.MustCompile(`Schemata: (\d+) mutants placed in the schema build, (\d+) run with go test`)

// TestFeatureSchemataParity runs the engine over testdata/parity without and
// with schemata, every mutation type enabled, and requires every mutant to get
// the same status both ways, with every runnable mutant placed in the schema
// build.
//
// It is not parallel: it holds the configuration lock and captures the log.
func TestFeatureSchemataParity(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the mutation testing of a fixture module twice")
	}
	root, err := filepath.Abs("testdata/parity")
	if err != nil {
		t.Fatal(err)
	}
	legacy := runFixtureModule(t, root, "parity", nil)
	if strings.Contains(legacy.log, "Schemata:") {
		t.Errorf("the run without schemata logs schemata:\n%s", legacy.log)
	}
	// The fixture is evidence only if the statuses it compares vary.
	seen := map[mutator.Status]int{}
	types := map[mutator.Type]bool{}
	for k, s := range legacy.statuses {
		seen[s]++
		for _, mt := range mutator.Types {
			if strings.HasSuffix(k, " "+mt.String()) {
				types[mt] = true
			}
		}
	}
	for _, s := range []mutator.Status{mutator.Killed, mutator.Lived, mutator.NotCovered, mutator.TimedOut} {
		if seen[s] == 0 {
			t.Errorf("the fixture gives no %s mutant: %v", s, legacy.statuses)
		}
	}
	for _, mt := range mutator.Types {
		if !types[mt] {
			t.Errorf("the fixture has no %s mutant", mt)
		}
	}
	runnable := len(legacy.statuses) - seen[mutator.NotCovered] - seen[mutator.Skipped]
	// The child program alone kills Triple's mutant, and os.Exit(0) alone
	// kills Quit's: each is a case that the schema path must carry.
	for fn, op := range map[string]string{"Triple": "x * 3", "Quit": "a % b"} {
		key := fmt.Sprintf("calc/calc.go:%d:%d %s", lineOf(t, root, fn), columnOf(t, root, fn, op), mutator.ArithmeticBase)
		if got := legacy.statuses[key]; got != mutator.Killed {
			t.Errorf("%s: %s without schemata, want KILLED: the fixture does not observe it", key, got)
		}
	}

	keep := filepath.Join(t.TempDir(), "kept")
	t.Setenv(engine.SchemataKeepEnv, keep)
	withSchemata := runFixtureModule(t, root, "parity", map[string]any{configuration.UnleashSchemataKey: true})
	for _, k := range slices.Sorted(maps.Keys(legacy.statuses)) {
		if got, want := withSchemata.statuses[k], legacy.statuses[k]; got != want {
			t.Errorf("%s: %s with schemata, %s without", k, got, want)
		}
	}
	if len(withSchemata.statuses) != len(legacy.statuses) {
		t.Errorf("%d mutants with schemata, %d without", len(withSchemata.statuses), len(legacy.statuses))
	}
	m := schemataCounts.FindStringSubmatch(withSchemata.log)
	if m == nil {
		t.Fatalf("the run with schemata logs no summary:\n%s", withSchemata.log)
	}
	if placed, err := strconv.Atoi(m[1]); err != nil || placed != runnable || m[2] != "0" {
		t.Errorf("placed %s, run with go test %s; want all %d runnable mutants placed\n%s", m[1], m[2], runnable, withSchemata.log)
	}
	checkKept(t, keep, runnable)
}

// lineOf returns the line of the declaration of the function fn in
// calc/calc.go of the fixture module at root.
func lineOf(t *testing.T, root, fn string) int {
	t.Helper()
	src, err := fs.ReadFile(os.DirFS(root), "calc/calc.go")
	if err != nil {
		t.Fatal(err)
	}
	for i, l := range strings.Split(string(src), "\n") {
		if strings.HasPrefix(l, "func "+fn+"(") {
			return i + 1
		}
	}
	t.Fatalf("no function %s", fn)

	return 0
}

// columnOf returns the column of the operator of expr on the line of fn.
func columnOf(t *testing.T, root, fn, expr string) int {
	t.Helper()
	src, err := fs.ReadFile(os.DirFS(root), "calc/calc.go")
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Split(string(src), "\n")[lineOf(t, root, fn)-1]
	at := strings.Index(line, expr)
	if at < 0 {
		t.Fatalf("no %q on the line of %s", expr, fn)
	}

	return at + strings.IndexAny(expr, "*%") + 1
}

// checkKept requires the kept build of a run to hold an index of n placed
// mutants, each binary it names, and the rewritten source.
func checkKept(t *testing.T, keep string, n int) {
	t.Helper()
	data, err := fs.ReadFile(os.DirFS(keep), "index.json")
	if err != nil {
		t.Fatalf("kept build: %v", err)
	}
	var idx struct {
		Binaries map[string]string `json:"binaries"`
		Source   string            `json:"source"`
		Mutants  []struct {
			Position string `json:"position"`
			Type     string `json:"type"`
			ID       int    `json:"id"`
		} `json:"mutants"`
	}
	if err := json.Unmarshal(data, &idx); err != nil {
		t.Fatal(err)
	}
	if len(idx.Mutants) != n {
		t.Errorf("kept index lists %d mutants, want %d", len(idx.Mutants), n)
	}
	for pkg, bin := range idx.Binaries {
		if _, err := os.Stat(bin); err != nil {
			t.Errorf("kept binary of %s: %v", pkg, err)
		}
	}
	if _, err := os.Stat(idx.Source); err != nil {
		t.Errorf("kept source: %v", err)
	}
}

// TestFeatureSchemataNullRunLeavesTheModuleTree runs schemata over a module
// whose test writes into its working directory, and requires the module tree
// to stay as it was: the null runs and the mutant runs run in copies.
//
// It is not parallel: it holds the configuration lock and captures the log.
func TestFeatureSchemataNullRunLeavesTheModuleTree(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the mutation testing of a fixture module")
	}
	src, err := filepath.Abs("testdata/nullcopy")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "nullcopy")
	if err := os.CopyFS(root, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	run := runFixtureModule(t, root, "nullcopy", map[string]any{configuration.UnleashSchemataKey: true})
	if _, err := os.Stat(filepath.Join(root, "w", "out.txt")); err == nil {
		t.Error("a run wrote out.txt into the module tree")
	}
	m := schemataCounts.FindStringSubmatch(run.log)
	if m == nil || m[1] == "0" || m[2] != "0" {
		t.Errorf("summary %v, want every mutant placed:\n%s", m, run.log)
	}
	for k, s := range run.statuses {
		if strings.Contains(k, "ARITHMETIC_BASE") && s != mutator.Killed {
			t.Errorf("%s: %s, want KILLED", k, s)
		}
	}
}

// TestFeatureSchemataNotUsed runs with schemata where no mutant runs, in a
// dry run, and where each mutant runs the whole module, in integration mode,
// and requires the log to say why the run does not use it.
//
// It is not parallel: it holds the configuration lock and captures the log.
func TestFeatureSchemataNotUsed(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the mutation testing of a fixture module")
	}
	src, err := filepath.Abs("testdata/nullcopy")
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		setting string
		want    string
	}{
		"dry_run":     {setting: configuration.UnleashDryRunKey, want: "Schemata: not used in a dry run\n"},
		"integration": {setting: configuration.UnleashIntegrationMode, want: "Schemata: not used in integration mode\n"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "nullcopy")
			if err := os.CopyFS(root, os.DirFS(src)); err != nil {
				t.Fatal(err)
			}
			run := runFixtureModule(t, root, "nullcopy", map[string]any{configuration.UnleashSchemataKey: true, tc.setting: true})
			if !strings.Contains(run.log, tc.want) {
				t.Errorf("log lacks %q:\n%s", tc.want, run.log)
			}
			if schemataCounts.MatchString(run.log) {
				t.Errorf("a run without schemata logs a summary:\n%s", run.log)
			}
		})
	}
}
