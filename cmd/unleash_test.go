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

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/coverage"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine"
	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
)

func TestUnleash(t *testing.T) {
	c, err := newUnleashCmd(context.Background())
	if err != nil {
		t.Fatalf("newUnleashCmd() error = %v, want nil", err)
	}
	cmd := c.cmd

	if cmd.Name() != "unleash" {
		t.Errorf("newUnleashCmd().Name() = %q, want %q", cmd.Name(), "unleash")
	}

	flags := cmd.Flags()

	testCases := []struct {
		name      string
		shorthand string
		flagType  string
		defValue  string
	}{
		{
			name:     "arithmetic-base",
			flagType: boolType,
			defValue: trueValue,
		},
		{
			name:     "conditionals-boundary",
			flagType: boolType,
			defValue: trueValue,
		},
		{
			name:     "conditionals_negation",
			flagType: boolType,
			defValue: trueValue,
		},
		{
			name:     "coverpkg",
			flagType: stringType,
			defValue: "",
		},
		{
			name:      "diff",
			shorthand: "D",
			flagType:  stringType,
			defValue:  "",
		},
		{
			name:      "dry-run",
			shorthand: "d",
			flagType:  boolType,
			defValue:  falseValue,
		},
		{
			name:     "increment-decrement",
			flagType: boolType,
			defValue: trueValue,
		},
		{
			name:      "integration",
			shorthand: "i",
			flagType:  boolType,
			defValue:  falseValue,
		},
		{
			name:     "invert-assignments",
			flagType: boolType,
			defValue: falseValue,
		},
		{
			name:     "invert-bitwise",
			flagType: boolType,
			defValue: falseValue,
		},
		{
			name:     "invert-bwassign",
			flagType: boolType,
			defValue: falseValue,
		},

		{
			name:     "invert-logical",
			flagType: boolType,
			defValue: falseValue,
		},
		{
			name:     "invert-loopctrl",
			flagType: boolType,
			defValue: falseValue,
		},
		{
			name:     "invert-negatives",
			flagType: boolType,
			defValue: trueValue,
		},
		{
			name:      "output",
			shorthand: "o",
			flagType:  stringType,
			defValue:  "",
		},
		{
			name:     "remove-self-assignments",
			flagType: boolType,
			defValue: falseValue,
		},
		{
			name:      "tags",
			shorthand: "t",
			flagType:  stringType,
			defValue:  "",
		},
		{
			name:     "test-cpu",
			flagType: intType,
			defValue: "0",
		},
		{
			name:     "threshold-efficacy",
			flagType: "float64",
			defValue: "0",
		},
		{
			name:     "threshold-mcover",
			flagType: "float64",
			defValue: "0",
		},
		{
			name:     "timeout-coefficient",
			flagType: intType,
			defValue: "0",
		},

		{
			name:     "workers",
			flagType: intType,
			defValue: "0",
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			f := flags.Lookup(tc.name)
			if f == nil {
				t.Fatalf("flags.Lookup(%q) = nil, want a registered flag", tc.name)
			}
			if tc.shorthand != "" && f.Shorthand != tc.shorthand {
				t.Errorf("flag %q shorthand = %q, want %q", tc.name, f.Shorthand, tc.shorthand)
			}
			if f.Value.Type() != tc.flagType {
				t.Errorf("flag %q type = %q, want %q", tc.name, f.Value.Type(), tc.flagType)
			}
			if f.DefValue != tc.defValue {
				t.Errorf("flag %q default = %q, want %q", tc.name, f.DefValue, tc.defValue)
			}
		})
	}

	// test for MutantTypes flags
	for _, mt := range mutator.Types {
		s := strings.ToLower(mt.String())
		mtf := flags.Lookup(s)
		if mtf == nil {
			t.Errorf("flags.Lookup(%q) = nil, want a flag for mutant type %s", s, mt)

			continue
		}

		if mtf.Value.Type() != boolType {
			t.Errorf("flag %q type = %q, want %q", s, mtf.Value.Type(), boolType)
		}
		wantDef := fmt.Sprintf("%v", configuration.IsDefaultEnabled(mt))
		if mtf.DefValue != wantDef {
			t.Errorf("flag %q default = %q, want %q", s, mtf.DefValue, wantDef)
		}
	}
}

func TestFeatureUnleashRejectsInvalidConfiguration(t *testing.T) {
	testCases := []struct {
		name    string
		workers string
	}{
		{name: "not an integer", workers: "four"},
		{name: "negative", workers: "-1"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			configuration.Reset()
			t.Cleanup(configuration.Reset)
			if err := configuration.Init([]string{t.TempDir()}); err != nil {
				t.Fatalf("configuration.Init error = %v, want nil", err)
			}
			t.Setenv("GREMLINS_UNLEASH_WORKERS", tc.workers)

			err := runUnleash(context.Background())(nil, []string{t.TempDir()})
			if err == nil {
				t.Fatal("runUnleash error = nil, want an invalid-value error")
			}
			if !strings.Contains(err.Error(), configuration.UnleashWorkersKey) {
				t.Errorf("runUnleash error = %q, want it to name %q", err, configuration.UnleashWorkersKey)
			}
		})
	}
}

func TestFeatureUnleashRequiresGoModule(t *testing.T) {
	configuration.Reset()
	t.Cleanup(configuration.Reset)
	if err := configuration.Init([]string{t.TempDir()}); err != nil {
		t.Fatalf("configuration.Init error = %v, want nil", err)
	}
	dir := t.TempDir()

	err := runUnleash(context.Background())(nil, []string{dir})
	if err == nil || !strings.Contains(err.Error(), "not in a Go module") {
		t.Errorf("runUnleash(%q) error = %v, want a not-in-a-Go-module error", dir, err)
	}
}

func TestFeatureRunBuildCache(t *testing.T) {
	workDir := filepath.Join(t.TempDir(), "gremlins-1")
	testCases := []struct {
		name  string
		cache string
		want  string
	}{
		{name: "a set GOCACHE keeps its value", cache: "/user/cache", want: "/user/cache"},
		{name: "an empty GOCACHE selects the work directory cache", want: filepath.Join(workDir, "gocache")},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GOCACHE", tc.cache)

			if got := runBuildCache(workDir); got != tc.want {
				t.Errorf("runBuildCache(%q) = %q, want %q", workDir, got, tc.want)
			}
		})
	}
	t.Run("an unset GOCACHE selects the work directory cache", func(t *testing.T) {
		t.Setenv("GOCACHE", "")
		if err := os.Unsetenv("GOCACHE"); err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(workDir, "gocache")

		if got := runBuildCache(workDir); got != want {
			t.Errorf("runBuildCache(%q) = %q, want %q", workDir, got, want)
		}
	})
}

func TestFeatureUnleashReportsCancellation(t *testing.T) {
	configuration.Reset()
	t.Cleanup(configuration.Reset)
	if err := configuration.Init([]string{t.TempDir()}); err != nil {
		t.Fatalf("configuration.Init error = %v, want nil", err)
	}
	dir := t.TempDir()
	goMod := []byte("module example.com/cancel\n\ngo 1.25\n")
	if err := os.WriteFile(filepath.Join(dir, goModFile), goMod, 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := runUnleash(ctx)(nil, []string{dir})

	if !errors.Is(err, context.Canceled) {
		t.Errorf("runUnleash(cancelled context) error = %v, want %v", err, context.Canceled)
	}
	if err != nil && !strings.Contains(err.Error(), "mutation testing cancelled") {
		t.Errorf("runUnleash(cancelled context) error = %q, want it to report the cancellation", err)
	}
}

func TestFeatureModulePath(t *testing.T) {
	targets := []struct {
		name   string
		target string
		// want is relative to the current directory.
		want string
		// wantRoot expects the root directory of the volume of the current
		// directory.
		wantRoot bool
		// wantErr expects an error that names the target.
		wantErr bool
	}{
		{name: "directory", target: "some/path", want: filepath.Join("some", "path")},
		{name: "package pattern of the current directory", target: "./...", want: "."},
		{name: "package pattern of a directory", target: "some/path/...", want: filepath.Join("some", "path")},
		{name: "package pattern of the root directory", target: "/...", wantRoot: true},
		{name: "wildcard in a name", target: "some/pa...", wantErr: true},
		{name: "wildcard in the middle", target: "some/.../path", wantErr: true},
		{name: "bare wildcard", target: "...", wantErr: true},
		{name: "missing directory", target: "some/missing", wantErr: true},
		{name: "package pattern of a missing directory", target: "some/missing/...", wantErr: true},
		{name: "file", target: "some/file.go", wantErr: true},
	}
	for _, tc := range targets {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			cwd, err := os.Getwd()
			if err != nil {
				t.Fatalf("os.Getwd error = %v", err)
			}
			if err := os.MkdirAll(filepath.Join(cwd, "some", "path"), 0o700); err != nil {
				t.Fatalf("os.MkdirAll error = %v", err)
			}
			if err := os.WriteFile(filepath.Join(cwd, "some", "file.go"), nil, 0o600); err != nil {
				t.Fatalf("os.WriteFile error = %v", err)
			}

			got, err := modulePath([]string{tc.target})

			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), tc.target) {
					t.Errorf("modulePath([%s]) = %q, %v; want an error that names %q", tc.target, got, err, tc.target)
				}

				return
			}
			want := filepath.Join(cwd, tc.want)
			if tc.wantRoot {
				want = filepath.VolumeName(cwd) + string(filepath.Separator)
			}
			if err != nil || got != want {
				t.Errorf("modulePath([%s]) = %q, %v; want %q, nil", tc.target, got, err, want)
			}
		})
	}

	t.Run("current directory", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		want, err := os.Getwd()
		if err != nil {
			t.Fatalf("os.Getwd error = %v", err)
		}

		got, err := modulePath(nil)
		if err != nil || got != want {
			t.Errorf("modulePath(nil) = %q, %v; want %q, nil", got, err, want)
		}
	})

	t.Run("current directory removed", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("only Linux os.Getwd fails after removal of the current directory")
		}
		dir := filepath.Join(t.TempDir(), "removed")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("os.Mkdir(%q) error = %v", dir, err)
		}
		t.Chdir(dir)
		t.Setenv("PWD", "")
		if err := os.Remove(dir); err != nil {
			t.Fatalf("os.Remove(%q) error = %v", dir, err)
		}

		got, err := modulePath(nil)
		if err == nil {
			t.Errorf("modulePath(nil) = %q, nil; want an error", got)
		}
	})
}

func TestRegressionUnleashFailsOnUnparsableSource(t *testing.T) {
	configuration.Reset()
	t.Cleanup(configuration.Reset)
	if err := configuration.Init([]string{t.TempDir()}); err != nil {
		t.Fatalf("configuration.Init error = %v, want nil", err)
	}
	configuration.Set(configuration.UnleashDryRunKey, true)

	// The build constraint keeps broken.go out of the coverage run, so only
	// the mutant discovery reads and parses it.
	dir := t.TempDir()
	files := map[string]string{
		goModFile: "module example.com/broken\n\ngo 1.25\n",
		"pass.go": "package broken\n\nfunc Pass(a int) bool { return a > 0 }\n",
		"pass_test.go": "package broken\n\nimport \"testing\"\n\n" +
			"func TestPass(t *testing.T) {\n\tif !Pass(1) {\n\t\tt.Fail()\n\t}\n}\n",
		"broken.go": "//go:build ignore\n\npackage broken\n\nfunc broken() {\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	err := runUnleash(context.Background())(nil, []string{dir})
	if err == nil || !strings.Contains(err.Error(), "broken.go") {
		t.Errorf("runUnleash(%q) error = %v, want a parse error that names broken.go", dir, err)
	}
}

func TestFeatureUnleashKeepsCallerDirectory(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command on a temporary module")
	}
	testCases := []struct {
		name string
		// callerDir and args are relative to the workspace.
		callerDir string
		args      []string
	}{
		{
			name:      "relative module argument",
			callerDir: ".",
			args:      []string{workspaceModule},
		},
		{
			name:      "subdirectory invocation",
			callerDir: filepath.Join(workspaceModule, "pkg"),
		},
		{
			name:      "package pattern of the current directory",
			callerDir: workspaceModule,
			args:      []string{"./..."},
		},
		{
			name:      "package pattern of a module directory",
			callerDir: ".",
			args:      []string{"mod/pkg/..."},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			workspace := newUnleashWorkspace(t)
			t.Chdir(filepath.Join(workspace, tc.callerDir))
			callerDir, err := os.Getwd()
			if err != nil {
				t.Fatalf("os.Getwd error = %v", err)
			}
			configuration.Reset()
			t.Cleanup(configuration.Reset)
			if err := configuration.Init([]string{t.TempDir()}); err != nil {
				t.Fatalf("configuration.Init error = %v, want nil", err)
			}
			configuration.Set(configuration.UnleashDryRunKey, true)
			configuration.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsBoundary), true)
			configuration.Set(configuration.UnleashOutputKey, "report.json")

			if err := runUnleash(context.Background())(nil, tc.args); err != nil {
				t.Fatalf("runUnleash(%v) error = %v, want nil", tc.args, err)
			}

			if got, err := os.Getwd(); err != nil || got != callerDir {
				t.Errorf("working directory after runUnleash = %q, %v; want %q, nil", got, err, callerDir)
			}
			if _, err := os.Stat(filepath.Join(callerDir, "report.json")); err != nil {
				t.Errorf("report in the caller directory: %v", err)
			}
			if callerDir != filepath.Join(workspace, workspaceModule) {
				if _, err := os.Stat(filepath.Join(workspace, workspaceModule, "report.json")); err == nil {
					t.Error("report written to the module root, want the caller directory")
				}
			}
		})
	}
}

func TestRegressionUnleashFailsWhenReportCannotBeWritten(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command on a temporary module")
	}
	workspace := newUnleashWorkspace(t)
	configuration.Reset()
	t.Cleanup(configuration.Reset)
	if err := configuration.Init([]string{t.TempDir()}); err != nil {
		t.Fatalf("configuration.Init error = %v, want nil", err)
	}
	output := filepath.Join(t.TempDir(), "missing-parent", "result.json")
	configuration.Set(configuration.UnleashDryRunKey, true)
	configuration.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsBoundary), true)
	configuration.Set(configuration.UnleashOutputKey, output)

	modDir := filepath.Join(workspace, workspaceModule)
	err := runUnleash(context.Background())(nil, []string{modDir})
	if err == nil || !strings.Contains(err.Error(), output) {
		t.Errorf("runUnleash(%q) error = %v, want an error that names %q", modDir, err, output)
	}
}

// TestFeatureUnleashWritesTheHTMLReport checks that a run writes the HTML
// report with the original source of each file that has a mutant, by its
// path relative to the scanned directory.
func TestFeatureUnleashWritesTheHTMLReport(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command on a temporary module")
	}
	workspace := newUnleashWorkspace(t)
	configuration.Reset()
	t.Cleanup(configuration.Reset)
	if err := configuration.Init([]string{t.TempDir()}); err != nil {
		t.Fatalf("configuration.Init error = %v, want nil", err)
	}
	output := filepath.Join(t.TempDir(), "report.html")
	configuration.Set(configuration.UnleashDryRunKey, true)
	configuration.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsBoundary), true)
	configuration.Set(configuration.UnleashHTMLReportKey, output)

	modDir := filepath.Join(workspace, workspaceModule)
	if err := runUnleash(context.Background())(nil, []string{modDir}); err != nil {
		t.Fatalf("runUnleash(%q) error = %v, want nil", modDir, err)
	}

	//nolint:gosec // test code reading test output file
	page, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("read HTML report: %v", err)
	}
	source := `"pkg/pkg.go":{"language":"go","source":"package pkg\n\nfunc Less(a, b int) bool { return a \u003c b }\n"`
	if !strings.Contains(string(page), source) {
		t.Errorf("HTML report does not contain the source of pkg/pkg.go as %s", source)
	}
}

// workspaceModule is the directory of the module in the workspace of
// newUnleashWorkspace.
const workspaceModule = "mod"

// newUnleashWorkspace returns a directory that contains the module mod with
// one tested package in mod/pkg.
func newUnleashWorkspace(t *testing.T) string {
	t.Helper()
	workspace := t.TempDir()
	pkgTest := "package pkg\n\nimport \"testing\"\n\n" +
		"func TestLess(t *testing.T) {\n" +
		"\tif !Less(1, 2) {\n\t\tt.Error(\"Less(1, 2) = false\")\n\t}\n}\n"
	files := map[string]string{
		filepath.Join(workspaceModule, goModFile):            "module example.com/mod\n\ngo 1.21\n",
		filepath.Join(workspaceModule, "pkg", "pkg.go"):      "package pkg\n\nfunc Less(a, b int) bool { return a < b }\n",
		filepath.Join(workspaceModule, "pkg", "pkg_test.go"): pkgTest,
	}
	for name, content := range files {
		path := filepath.Join(workspace, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("os.MkdirAll error = %v", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("os.WriteFile error = %v", err)
		}
	}

	return workspace
}

func TestFeatureUnleashRegistersHTMLReportFlag(t *testing.T) {
	c, err := newUnleashCmd(context.Background())
	if err != nil {
		t.Fatalf("newUnleashCmd() = %v, want nil", err)
	}
	f := c.cmd.Flags().Lookup("html-report")
	if f == nil {
		t.Fatal("flag html-report is not registered")
	}
	if got := f.Value.Type(); got != stringType {
		t.Errorf("html-report type = %q, want %q", got, stringType)
	}
	if f.DefValue != "" {
		t.Errorf("html-report default = %q, want empty", f.DefValue)
	}
}

func TestFeatureUnleashRegistersMemoryBudgetFlag(t *testing.T) {
	c, err := newUnleashCmd(context.Background())
	if err != nil {
		t.Fatalf("newUnleashCmd() = %v, want nil", err)
	}
	f := c.cmd.Flags().Lookup("memory-budget")
	if f == nil {
		t.Fatal("flag memory-budget is not registered")
	}
	if got := f.Value.Type(); got != "string" {
		t.Errorf("memory-budget type = %q, want %q", got, "string")
	}
	if f.DefValue != "" {
		t.Errorf("memory-budget default = %q, want empty", f.DefValue)
	}
}

// TestRegressionUnleashCreatesOnlyMutantsThatBuild checks, from the type load
// to the report, that the run creates no mutant that cannot build and no
// second mutant with the same change. See
// docs/adr/0011-mutant-eligibility-type-information.md.
func TestRegressionUnleashCreatesOnlyMutantsThatBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command on a temporary module")
	}
	dir := t.TempDir()
	files := map[string]string{
		goModFile: "module example.com/built\n\ngo 1.25\n",
		"built.go": "package built\n\nconst n uint = 2\n\n" +
			"func Ops(a, b int, s, t string, x int64, p bool) (int, string, int64, *int) {\n" +
			"\ta = -a + b\n" + // 6: unary - and binary +
			"\ts = s + t\n" + // 7: string +
			"\ts += t\n" + // 8: string +=
			"\tx <<= n\n" + // 9: typed constant count
			"\tx >>= n\n" + // 10: typed constant count
			"\tq := &a\n" + // 11: unary &
			"\tswitch {\n\tcase p:\n\t\tbreak\n\t}\n" + // 14: break outside a loop
			"\treturn a, s, x, q\n}\n",
		"built_test.go": "package built\n\nimport \"testing\"\n\n" +
			"func TestOps(t *testing.T) {\n\t_, _, _, _ = Ops(1, 2, \"a\", \"b\", 1, true)\n}\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	configuration.Reset()
	t.Cleanup(configuration.Reset)
	if err := configuration.Init([]string{t.TempDir()}); err != nil {
		t.Fatalf("configuration.Init error = %v, want nil", err)
	}
	outDir := t.TempDir()
	configuration.Set(configuration.UnleashDryRunKey, true)
	configuration.Set(configuration.UnleashOutputKey, filepath.Join(outDir, "report.json"))
	for _, mt := range []mutator.Type{
		mutator.ArithmeticBase, mutator.InvertNegatives, mutator.InvertAssignments,
		mutator.RemoveSelfAssignments, mutator.InvertBitwise, mutator.InvertLoopCtrl,
	} {
		configuration.Set(configuration.MutantTypeEnabledKey(mt), true)
	}

	if err := runUnleash(context.Background())(nil, []string{dir}); err != nil {
		t.Fatalf("runUnleash(%q) error = %v, want nil", dir, err)
	}

	want := []string{"6 ARITHMETIC_BASE", "6 INVERT_NEGATIVES", "8 REMOVE_SELF_ASSIGNMENTS"}
	if diff := cmp.Diff(want, reportMutants(t, outDir)); diff != "" {
		t.Errorf("report mutants mismatch (-want +got):\n%s", diff)
	}
}

// reportMutants returns the line and type of each mutant of the JSON report
// report.json in dir, sorted.
func reportMutants(t *testing.T, dir string) []string {
	t.Helper()
	data := reportFile(t, dir)
	var got struct {
		Files []struct {
			Mutations []struct {
				Type string `json:"type"`
				Line int    `json:"line"`
			} `json:"mutations"`
		} `json:"files"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("decoding the report: %v", err)
	}
	var lines []string
	for _, f := range got.Files {
		for _, m := range f.Mutations {
			lines = append(lines, fmt.Sprintf("%d %s", m.Line, m.Type))
		}
	}
	slices.Sort(lines)

	return lines
}

// reportFile returns the contents of the JSON report report.json in dir.
func reportFile(t *testing.T, dir string) []byte {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Errorf("closing the report directory: %v", err)
		}
	})
	data, err := root.ReadFile("report.json")
	if err != nil {
		t.Fatalf("reading the report: %v", err)
	}

	return data
}

// TestFeatureUnleashDescartesFlags checks the flags of ADR 0012: the
// --descartes group flag and the flags of the three extreme types. All are
// boolean flags that are false by default.
func TestFeatureUnleashDescartesFlags(t *testing.T) {
	c, err := newUnleashCmd(context.Background())
	if err != nil {
		t.Fatalf("newUnleashCmd() error = %v, want nil", err)
	}
	for _, name := range []string{"descartes", "extreme-void", "extreme-zero", "extreme-constant"} {
		t.Run(name, func(t *testing.T) {
			f := c.cmd.Flags().Lookup(name)
			if f == nil {
				t.Fatalf("flags.Lookup(%q) = nil, want a registered flag", name)
			}
			if f.Value.Type() != boolType {
				t.Errorf("flag %q type = %q, want %q", name, f.Value.Type(), boolType)
			}
			if f.DefValue != falseValue {
				t.Errorf("flag %q default = %q, want %q", name, f.DefValue, falseValue)
			}
		})
	}
}

// TestFeatureSelectionOptions checks the options of test selection and
// cross-package testing: an error when the module cannot be listed, and no
// option in integration mode, where each mutant runs the whole module.
func TestFeatureSelectionOptions(t *testing.T) {
	testCases := map[string]struct {
		key         string
		integration bool
		wantErr     string
	}{
		"cross-package fails when go list fails": {
			key: configuration.UnleashCrossPackageKey, wantErr: "failed to find the dependent packages",
		},
		"test selection fails when go list fails": {
			key: configuration.UnleashTestSelectionKey, wantErr: "failed to map the tests to the code they execute",
		},
		"cross-package has no effect in integration mode": {
			key: configuration.UnleashCrossPackageKey, integration: true,
		},
		"test selection has no effect in integration mode": {
			key: configuration.UnleashTestSelectionKey, integration: true,
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			configuration.Reset()
			t.Cleanup(configuration.Reset)
			configuration.Set(tc.key, true)
			configuration.Set(configuration.UnleashIntegrationMode, tc.integration)
			// The directory has no go.mod, so go list fails.
			mod := gomodule.GoModule{Name: "example.com/none", Root: t.TempDir(), CallingDir: "."}
			buildCache := t.TempDir()
			c := coverage.New(t.TempDir(), buildCache, mod)
			codeData := engine.CodeData{}

			opts, err := selectionOptions(t.Context(), c, mod, buildCache, &codeData)

			if tc.wantErr == "" {
				if err != nil || len(opts) != 0 || codeData.Tests != nil {
					t.Errorf("selectionOptions() = %d options, test map %v, error %v; want none", len(opts), codeData.Tests, err)
				}

				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("selectionOptions() error = %v, want an error with %q", err, tc.wantErr)
			}
		})
	}
}
