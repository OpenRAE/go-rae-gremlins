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

package coverage_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/viper"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/coverage"
	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
	"github.com/OpenRAE/go-rae-gremlins/internal/log"
)

// mapRun is one BuildTestMap run of the fixture module with a fake go
// command.
type mapRun struct {
	cmd      fakeCommand
	cacheDir string
	root     string
	errOut   *bytes.Buffer
}

func newMapRun(t *testing.T, helper string) *mapRun {
	t.Helper()
	root := fixtureRoot(t)
	r := &mapRun{root: root, cacheDir: t.TempDir(), errOut: &bytes.Buffer{}}
	r.cmd = fakeGoCommandWith(helper, root, "", "", "")
	log.Init(&bytes.Buffer{}, r.errOut)
	t.Cleanup(log.Reset)

	return r
}

func (r *mapRun) build(ctx context.Context, t *testing.T) (*coverage.TestMap, error) {
	t.Helper()
	mod := gomodule.GoModule{Name: exampleModule, Root: r.root, CallingDir: "."}
	cov := coverage.NewWithCmd(r.cmd, t.TempDir(), t.TempDir(), mod, coverage.WithTestMapCacheDir(r.cacheDir))

	return cov.BuildTestMap(ctx)
}

// recordArgs wraps cmd and calls onCall with the command name and the
// arguments of each command before it starts.
func recordArgs(cmd fakeCommand, onCall func(name string, args []string)) fakeCommand {
	return func(ctx context.Context, name string, args ...string) *exec.Cmd {
		onCall(name, args)

		return cmd(ctx, name, args...)
	}
}

func TestFeatureTestMapTestsAreSortedByPackageAndName(t *testing.T) {
	r := newMapRun(t, "TestFeatureTestMapHelperProcess")

	tm, err := r.build(context.Background(), t)
	if err != nil {
		t.Fatalf("BuildTestMap() error = %v, want nil", err)
	}

	want := []coverage.TestID{
		{Pkg: exampleModule, Name: rangeAscending},
		{Pkg: exampleModule, Name: rangeDescending},
		{Pkg: exampleModule + "/vm", Name: sizeAscending},
	}
	if diff := cmp.Diff(want, tm.Tests()); diff != "" {
		t.Errorf("Tests() mismatch (-want +got):\n%s", diff)
	}
	if got := tm.Profile(coverage.TestID{Pkg: exampleModule, Name: "TestAbsent"}); got != nil {
		t.Errorf("Profile(absent test) = %v, want nil", got)
	}
}

// TestFeatureTestMapLogsNoErrorWhenAllSucceeds checks that a build whose
// commands, cache write, and binary removal succeed logs no error.
func TestFeatureTestMapLogsNoErrorWhenAllSucceeds(t *testing.T) {
	r := newMapRun(t, "TestFeatureTestMapHelperProcess")

	if _, err := r.build(context.Background(), t); err != nil {
		t.Fatalf("BuildTestMap() error = %v, want nil", err)
	}
	if got := r.errOut.String(); got != "" {
		t.Errorf("error log = %q, want empty", got)
	}
}

func TestFeatureTestMapLogsACacheWriteFailure(t *testing.T) {
	r := newMapRun(t, "TestFeatureTestMapHelperProcess")
	// A regular file in place of the cache directory makes the write fail.
	r.cacheDir = filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(r.cacheDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	tm, err := r.build(context.Background(), t)
	if err != nil {
		t.Fatalf("BuildTestMap() error = %v, want nil", err)
	}
	if tm.Len() != 3 {
		t.Errorf("Len() = %d, want 3: a cache failure must not lose the map", tm.Len())
	}
	if got := r.errOut.String(); !strings.Contains(got, "cannot write the test map cache") {
		t.Errorf("error log = %q, want the cache write failure", got)
	}
}

// TestFeatureTestMapWithoutABuildIDMapsButDoesNotCache checks that a test
// binary without a build ID is mapped, logged, and mapped again on the next
// run.
func TestFeatureTestMapWithoutABuildIDMapsButDoesNotCache(t *testing.T) {
	r := newMapRun(t, "TestFeatureTestMapHelperProcessNoBuildID")
	var mu sync.Mutex
	runs := 0
	r.cmd = recordArgs(r.cmd, func(_ string, args []string) {
		if slices.Contains(args, "-test.coverprofile") {
			mu.Lock()
			runs++
			mu.Unlock()
		}
	})

	for range 2 {
		tm, err := r.build(context.Background(), t)
		if err != nil {
			t.Fatalf("BuildTestMap() error = %v, want nil", err)
		}
		if !tm.Mapped(exampleModule) || tm.Len() != 3 {
			t.Fatalf("map without build IDs: Mapped = %t, Len = %d, want true and 3", tm.Mapped(exampleModule), tm.Len())
		}
	}
	if runs != 6 {
		t.Errorf("test runs over two builds = %d, want 6: no mapping may come from the cache", runs)
	}
	if got := r.errOut.String(); !strings.Contains(got, "cannot identify the test binary") {
		t.Errorf("error log = %q, want the build ID failure", got)
	}
}

// TestFeatureTestMapStopsOnCancel checks that a cancellation during each
// kind of command stops the build with the error of the context, and does
// not leave the package out of the map as if it could not be mapped.
func TestFeatureTestMapStopsOnCancel(t *testing.T) {
	testCases := map[string]func(name string, args []string) bool{
		"compile":  func(_ string, args []string) bool { return slices.Contains(args, "-c") },
		"build id": func(_ string, args []string) bool { return slices.Contains(args, "buildid") },
		"list":     func(_ string, args []string) bool { return slices.Contains(args, "-test.list") },
		"test run": func(_ string, args []string) bool { return slices.Contains(args, "-test.coverprofile") },
	}
	for name, stage := range testCases {
		t.Run(name, func(t *testing.T) {
			r := newMapRun(t, "TestFeatureTestMapHelperProcess")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r.cmd = recordArgs(r.cmd, func(cmdName string, args []string) {
				if stage(cmdName, args) {
					cancel()
				}
			})

			_, err := r.build(ctx, t)
			if !errors.Is(err, context.Canceled) {
				t.Errorf("BuildTestMap() error = %v, want context.Canceled", err)
			}
		})
	}
}

func TestFeatureTestMapGivesTheBuildTags(t *testing.T) {
	viper.Set(configuration.UnleashTagsKey, "a,b")
	defer viper.Reset()
	r := newMapRun(t, "TestFeatureTestMapHelperProcess")
	var mu sync.Mutex
	var commands []string
	r.cmd = recordArgs(r.cmd, func(name string, args []string) {
		if name == "go" && (slices.Contains(args, "list") || slices.Contains(args, "-c")) {
			mu.Lock()
			commands = append(commands, strings.Join(args, " "))
			mu.Unlock()
		}
	})

	if _, err := r.build(context.Background(), t); err != nil {
		t.Fatalf("BuildTestMap() error = %v, want nil", err)
	}
	if len(commands) != 3 {
		t.Fatalf("go list and go test -c commands = %d, want 3: %v", len(commands), commands)
	}
	for _, c := range commands {
		if !strings.Contains(c, "-tags a,b") {
			t.Errorf("command %q has no -tags a,b", c)
		}
	}
}

func TestFeatureTestMapHelperProcessNoBuildID(t *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	if command(os.Args) == "go" && hasFlag(os.Args, "buildid") {
		say(os.Stderr, "no build ID\n")
		os.Exit(1) // skipcq: RVV-A0003
	}
	respondAsGo(t, "", "")
}
