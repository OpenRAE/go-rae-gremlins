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
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/OpenRAE/go-rae-gremlins/internal/coverage"
	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
	"github.com/OpenRAE/go-rae-gremlins/internal/log"
)

// cacheHarness runs the map builder repeatedly against one cache directory,
// recording which tests each run actually executed. That record is the point:
// a run served from the cache and a run that rebuilt produce the same map, and
// only the commands issued tell them apart.
type cacheHarness struct {
	t        *testing.T
	cacheDir string
	pkgRoot  string
	logPath  string
	// testLog is the records of the test log of each fake test run.
	testLog string
}

func newCacheHarness(t *testing.T) *cacheHarness {
	t.Helper()

	log.Init(&bytes.Buffer{}, &bytes.Buffer{})
	t.Cleanup(log.Reset)

	return &cacheHarness{
		t:        t,
		cacheDir: t.TempDir(),
		pkgRoot:  fixtureRoot(t),
		logPath:  filepath.Join(t.TempDir(), "invocations.log"),
	}
}

// build maps the module once. buildIDs decides what `go tool buildid` reports,
// as "pkg=id" pairs; an unlisted package keeps a stable default.
func (h *cacheHarness) build(helper, buildIDs string) *coverage.TestMap {
	h.t.Helper()

	if err := os.Remove(h.logPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		h.t.Fatalf("os.Remove(invocation log) error = %v, want nil", err)
	}
	mod := gomodule.GoModule{Name: exampleModule, Root: h.pkgRoot, CallingDir: "."}
	cov := coverage.NewWithCmd(
		fakeGoCommandWith(helper, h.pkgRoot, buildIDs, h.logPath, h.testLog),
		h.t.TempDir(), h.t.TempDir(), mod,
		coverage.WithTestMapCacheDir(h.cacheDir))

	tm, err := cov.BuildTestMap(context.Background())
	if err != nil {
		h.t.Fatalf("BuildTestMap() error: %v", err)
	}

	return tm
}

// testsRun returns the tests the last build actually executed, sorted.
func (h *cacheHarness) testsRun() []string {
	h.t.Helper()

	data, err := os.ReadFile(h.logPath)
	if err != nil {
		return nil
	}
	var run []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if name, ok := strings.CutPrefix(line, "run "); ok {
			run = append(run, name)
		}
	}
	sort.Strings(run)

	return run
}

func (h *cacheHarness) cacheFile() string {
	h.t.Helper()

	var found string
	err := filepath.WalkDir(h.cacheDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".json") {
			found = path
		}

		return nil
	})
	if err != nil {
		h.t.Fatalf("walk the cache directory: %v", err)
	}
	if found == "" {
		h.t.Fatal("no cache file was written")
	}

	return found
}

func allTests() []string {
	return []string{rangeAscending, rangeDescending, sizeAscending}
}

func TestFeatureMapCacheReusesUnchangedPackages(t *testing.T) {
	h := newCacheHarness(t)

	first := h.build("TestFeatureTestMapHelperProcess", "")
	if diff := cmp.Diff(allTests(), h.testsRun()); diff != "" {
		t.Fatalf("the first build should run every test (-want +got):\n%s", diff)
	}

	second := h.build("TestFeatureTestMapHelperProcess", "")

	// Nothing changed, so nothing needed running — and the map is the same map.
	if got := h.testsRun(); len(got) != 0 {
		t.Errorf("want no test executed on the second build, got %v", got)
	}
	if diff := cmp.Diff(first.Union(), second.Union()); diff != "" {
		t.Errorf("the cached map covers different code (-want +got):\n%s", diff)
	}
	if first.Len() != second.Len() {
		t.Errorf("want %d tests from the cache, got %d", first.Len(), second.Len())
	}
	if !second.Mapped(exampleModule) || !second.Mapped("example.com/vm") {
		t.Error("a package served from the cache must still report as mapped")
	}
}

// The build ID is computed over the package's own source AND every dependency's,
// so a change anywhere beneath a package invalidates exactly the binaries that
// link it — which is what this stands for.
func TestFeatureMapCacheRemapsOnlyThePackageWhoseBuildIDChanged(t *testing.T) {
	h := newCacheHarness(t)

	h.build("TestFeatureTestMapHelperProcess", "")
	h.build("TestFeatureTestMapHelperProcess", "example.com/vm=changed-by-a-dependency")

	want := []string{sizeAscending}
	if diff := cmp.Diff(want, h.testsRun()); diff != "" {
		t.Errorf("only the changed package should be re-mapped (-want +got):\n%s", diff)
	}
}

func TestFeatureMapCacheDoesNotKeepAPackageItCouldNotMapWhole(t *testing.T) {
	h := newCacheHarness(t)

	first := h.build("TestFeatureTestMapHelperProcessFailingTest", "")
	if first.Mapped(exampleModule) {
		t.Fatal("the package with an unrunnable test should not be mapped")
	}

	// Caching a half-mapped package would make the gap permanent, so the next
	// run has to try it again.
	h.build("TestFeatureTestMapHelperProcessFailingTest", "")

	if got := h.testsRun(); !contains(got, rangeDescending) {
		t.Errorf("want the unmappable package retried, got %v", got)
	}
}

func TestFeatureMapCacheRebuildsWhenTheFileIsUnusable(t *testing.T) {
	testCases := map[string]func(path string) error{
		"corrupt json": func(path string) error {
			return os.WriteFile(path, []byte("{not json"), 0o600)
		},
		"a cache written by another version": func(path string) error {
			return os.WriteFile(path, []byte(`{"version":999,"key":"x","packages":{}}`), 0o600)
		},
		"a cache gathered under a different coverage scope": func(path string) error {
			return os.WriteFile(path, []byte(`{"version":2,"key":"other","packages":{}}`), 0o600)
		},
		"no cache file at all": os.Remove,
	}

	for name, corrupt := range testCases {
		t.Run(name, func(t *testing.T) {
			h := newCacheHarness(t)
			h.build("TestFeatureTestMapHelperProcess", "")

			if err := corrupt(h.cacheFile()); err != nil {
				t.Fatalf("cannot set up the case: %v", err)
			}

			tm := h.build("TestFeatureTestMapHelperProcess", "")

			// A cache that cannot be read costs a rebuild, never a wrong map and
			// never a failed run.
			if diff := cmp.Diff(allTests(), h.testsRun()); diff != "" {
				t.Errorf("want a full rebuild (-want +got):\n%s", diff)
			}
			if tm.Len() != 3 {
				t.Errorf("want the full map after the rebuild, got %d tests", tm.Len())
			}
		})
	}
}

func TestFeatureMapCacheSurvivesTheRoundTripExactly(t *testing.T) {
	h := newCacheHarness(t)

	first := h.build("TestFeatureTestMapHelperProcess", "")
	second := h.build("TestFeatureTestMapHelperProcess", "")

	pos := token.Position{Filename: vmFile, Line: clampedLine, Column: 3}
	if diff := cmp.Diff(coveringTests(first, pos), coveringTests(second, pos)); diff != "" {
		t.Errorf("the cached map answers differently (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(first.Union(), second.Union()); diff != "" {
		t.Errorf("the cached union differs (-want +got):\n%s", diff)
	}
}

// TestFeatureMapCacheRemapsWhenATestInputChanges proves that the cache checks the
// inputs that the test log records, which the build ID does not cover (issue
// #249). A changed file in the module or a changed environment variable must
// map the package again.
func TestFeatureMapCacheRemapsWhenATestInputChanges(t *testing.T) {
	testCases := map[string]struct {
		change func(t *testing.T, h *cacheHarness)
		want   []string
	}{
		"an opened file changes": {
			change: func(t *testing.T, h *cacheHarness) {
				t.Helper()
				writeFixture(t, filepath.Join(h.pkgRoot, "vm", "testdata", "input.txt"), "changed")
			},
			want: allTests(),
		},
		"an opened file is removed": {
			change: func(t *testing.T, h *cacheHarness) {
				t.Helper()
				if err := os.Remove(filepath.Join(h.pkgRoot, "vm", "testdata", "input.txt")); err != nil {
					t.Fatalf("os.Remove(input.txt) error = %v, want nil", err)
				}
			},
			want: allTests(),
		},
		"a read environment variable changes": {
			change: func(t *testing.T, _ *cacheHarness) {
				t.Helper()
				t.Setenv("GREMLINS_TEST_INPUT", "changed")
			},
			want: allTests(),
		},
		"nothing changes": {
			change: func(*testing.T, *cacheHarness) {},
			want:   nil,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GREMLINS_TEST_INPUT", "original")
			h := newCacheHarness(t)
			writeFixture(t, filepath.Join(h.pkgRoot, "vm", "testdata", "input.txt"), "original")
			// The fake binaries run in their package directories: the root
			// package reads ../vm/testdata/input.txt after a chdir.
			h.testLog = "getenv GREMLINS_TEST_INPUT;chdir ..;open vm/testdata/input.txt;stat vm/testdata"
			h.build("TestFeatureTestMapHelperProcess", "")

			tc.change(t, h)
			h.build("TestFeatureTestMapHelperProcess", "")

			if diff := cmp.Diff(tc.want, h.testsRun()); diff != "" {
				t.Errorf("tests run after the change mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// TestFeatureMapCacheIgnoresFilesOutsideTheModule proves that a file outside the
// module root, such as a temporary file of a test, does not stop the reuse.
func TestFeatureMapCacheIgnoresFilesOutsideTheModule(t *testing.T) {
	h := newCacheHarness(t)
	outside := filepath.Join(t.TempDir(), "tmpfile")
	h.testLog = "open " + outside
	h.build("TestFeatureTestMapHelperProcess", "")

	writeFixture(t, outside, "written by the test")
	h.build("TestFeatureTestMapHelperProcess", "")

	if got := h.testsRun(); len(got) != 0 {
		t.Errorf("tests run after a change outside the module = %v, want none", got)
	}
}

// TestFeatureMapCacheDoesNotKeepAPackageWithoutATestLog proves that a mapping whose
// inputs are unknown is not reused.
func TestFeatureMapCacheDoesNotKeepAPackageWithoutATestLog(t *testing.T) {
	h := newCacheHarness(t)
	h.testLog = "none"
	h.build("TestFeatureTestMapHelperProcess", "")
	tm := h.build("TestFeatureTestMapHelperProcess", "")

	if diff := cmp.Diff(allTests(), h.testsRun()); diff != "" {
		t.Errorf("tests run without test logs mismatch (-want +got):\n%s", diff)
	}
	if !tm.Mapped(exampleModule) || !tm.Mapped("example.com/vm") {
		t.Error("a package without a test log must still be mapped")
	}
}

func writeFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("os.MkdirAll(%s) error = %v, want nil", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("os.WriteFile(%s) error = %v, want nil", path, err)
	}
}

func contains(haystack []string, needle string) bool {
	for _, h := range haystack {
		if h == needle {
			return true
		}
	}

	return false
}
