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

package coverage

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
)

// Values of the test map tests.
const (
	testModule      = "example.com"
	testVMPkg       = "example.com/vm"
	internalPattern = "./internal/..."
	testOne         = "TestOne"
	srcDir          = "/src"
)

func TestFeatureParsePackageList(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		out  string
		want []testPackage
	}{
		"reads the import path, the directory and whether there are tests": {
			out: "example.com\t/src\t2\t0\nexample.com/vm\t/src/vm\t0\t1\n",
			want: []testPackage{
				{importPath: testModule, dir: srcDir, hasTests: true},
				{importPath: testVMPkg, dir: "/src/vm", hasTests: true},
			},
		},
		// A package with no test files is not an error and not a gap: it has
		// nothing to map, which is a complete answer.
		"a package with no test files of either kind has no tests": {
			out:  "example.com/empty\t/src/empty\t0\t0\n",
			want: []testPackage{{importPath: "example.com/empty", dir: "/src/empty", hasTests: false}},
		},
		"packages come back in a stable order": {
			out: "example.com/vm\t/src/vm\t1\t0\nexample.com\t/src\t1\t0\n",
			want: []testPackage{
				{importPath: testModule, dir: srcDir, hasTests: true},
				{importPath: testVMPkg, dir: "/src/vm", hasTests: true},
			},
		},
		// go writes build diagnostics to the same stream, and none of them have
		// the shape of a package line.
		"anything that is not a package line is skipped": {
			out: "go: downloading example.com v1.0.0\nexample.com\t/src\t1\t0\n" +
				"# example.com/broken\nexample.com/x\t/src/x\tnot-a-number\t0\n",
			want: []testPackage{{importPath: testModule, dir: srcDir, hasTests: true}},
		},
		"no output at all yields no packages": {
			out:  "",
			want: nil,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := parsePackageList(tc.out)
			if diff := cmp.Diff(tc.want, got, cmp.AllowUnexported(testPackage{})); diff != "" {
				t.Errorf("parsePackageList() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFeatureParseTestNames(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		out  string
		want []string
	}{
		"keeps the names the binary listed": {
			out:  "TestOne\nExampleTwo\nFuzzThree\n",
			want: []string{testOne, "ExampleTwo", "FuzzThree"},
		},
		// The binary writes this to the same stream when it is coverage-built
		// but not given a GOCOVERDIR, which is exactly how it is listed here.
		"drops the GOCOVERDIR warning the binary prints while listing": {
			out:  "TestOne\nwarning: GOCOVERDIR not set, no coverage data emitted\n",
			want: []string{testOne},
		},
		"drops anything else that is not a test name": {
			out:  "BenchmarkOne\nTestOne\n--- FAIL: something\n",
			want: []string{testOne},
		},
		"no output at all yields no names": {
			out:  "",
			want: nil,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tc.want, parseTestNames(tc.out)); diff != "" {
				t.Errorf("parseTestNames() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFeatureTestMapCoverPkg(t *testing.T) {
	t.Parallel()

	const pkg = "example.com/internal/vm"

	// Without --cross-package a test is only ever asked about its own package's
	// code, so instrumenting the rest of the module would record coverage that
	// nothing reads.
	t.Run("covers only the package being mapped", func(t *testing.T) {
		t.Parallel()

		c := &Coverage{}
		if got := c.testMapCoverPkg(pkg); got != pkg {
			t.Errorf("want %s, got %s", pkg, got)
		}
	})

	// With it, the point is to see a test in one package executing the
	// mutated code in another, so every binary instruments the scanned
	// packages.
	t.Run("covers the scanned packages for cross-package", func(t *testing.T) {
		t.Parallel()

		c := &Coverage{crossPackage: true, mod: gomodule.GoModule{CallingDir: "internal/vm"}}
		if got := c.testMapCoverPkg(pkg); got != "./internal/vm/..." {
			t.Errorf("testMapCoverPkg(%s) = %s, want ./internal/vm/...", pkg, got)
		}
	})

	t.Run("honours a configured cover-pkg either way", func(t *testing.T) {
		t.Parallel()

		for _, c := range []*Coverage{{coverPkg: internalPattern}, {coverPkg: internalPattern, crossPackage: true}} {
			if got := c.testMapCoverPkg(pkg); got != internalPattern {
				t.Errorf("want ./internal/..., got %s", got)
			}
		}
	})
}

func TestFeatureMapScope(t *testing.T) {
	t.Parallel()

	mod := gomodule.GoModule{Name: testModule, Root: ".", CallingDir: "internal/vm"}

	t.Run("maps only the scanned path when mutants stay in their package", func(t *testing.T) {
		t.Parallel()

		c := &Coverage{mod: mod}
		if got := c.mapScope(); got != "./internal/vm/..." {
			t.Errorf("want ./internal/vm/..., got %s", got)
		}
	})

	// A test that kills a cross-package mutant can be anywhere, so a listing
	// narrowed to the scanned path could not see it.
	t.Run("maps the whole module for cross-package", func(t *testing.T) {
		t.Parallel()

		c := &Coverage{mod: mod, crossPackage: true}
		if got := c.mapScope(); got != "./..." {
			t.Errorf("mapScope() = %s, want ./...", got)
		}
	})
}

func TestFeatureCacheKeyChangesWithWhatItCovers(t *testing.T) {
	t.Parallel()

	base := cacheKey("./...", "", "", false)

	// Each of these changes what a profile means, across every package at
	// once: the scope decides which packages appear in it, the build tags
	// decide which files exist at all, and the coverage packages and the
	// cross-package mode decide which code a profile records.
	if cacheKey(internalPattern, "", "", false) == base {
		t.Error("a different scope must not share a cache")
	}
	if cacheKey("./...", "integration", "", false) == base {
		t.Error("different build tags must not share a cache")
	}
	if cacheKey("./...", "", internalPattern, false) == base {
		t.Error("different coverage packages must not share a cache")
	}
	if cacheKey("./...", "", "", true) == base {
		t.Error("a cross-package map must not share a cache with a package map")
	}
	if cacheKey("./...", "", "", false) != base {
		t.Error("the same inputs must give the same key")
	}
}

func TestFeatureLoadCacheIsEmptyRatherThanWrong(t *testing.T) {
	t.Parallel()

	entry := cachedPackage{BuildID: "id", Tests: map[string]Profile{
		testOne: {"a.go": {{StartLine: 1, StartCol: 2, EndLine: 3, EndCol: 4}}},
	}}

	t.Run("a cache written with the same key round-trips", func(t *testing.T) {
		t.Parallel()

		path := filepath.Join(t.TempDir(), "testmap.json")
		written := &mapCache{Version: cacheVersion, Key: "k", Packages: map[string]cachedPackage{"p": entry}}
		if err := written.save(path); err != nil {
			t.Fatalf("save() error: %v", err)
		}

		if diff := cmp.Diff(written, loadCache(path, "k")); diff != "" {
			t.Errorf("cache round-trip mismatch (-want +got):\n%s", diff)
		}
	})

	// Every one of these costs a rebuild, which is what happens without a cache
	// at all. None of them is worth failing a run for, and none may yield a
	// half-read map.
	unusable := map[string]struct {
		content string
		key     string
		write   bool
	}{
		"a file that is not there":     {write: false, key: "k"},
		"a file that is not json":      {write: true, content: "{not json", key: "k"},
		"a cache from another version": {write: true, content: `{"version":999,"key":"k","packages":{"p":{}}}`, key: "k"},
		"a cache under another key":    {write: true, content: `{"version":2,"key":"other","packages":{"p":{}}}`, key: "k"},
		"a cache with no packages map": {write: true, content: `{"version":2,"key":"k"}`, key: "k"},
	}
	for name, tc := range unusable {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "testmap.json")
			if tc.write {
				if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
					t.Fatalf("cannot write the case: %v", err)
				}
			}

			got := loadCache(path, tc.key)

			if len(got.Packages) != 0 {
				t.Errorf("want an empty cache, got %d packages", len(got.Packages))
			}
			if got.Version != cacheVersion || got.Key != tc.key {
				t.Errorf("want a usable empty cache, got version %d key %q", got.Version, got.Key)
			}
		})
	}
}

func TestFeatureCachePathIsOutsideTheModule(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	c := &Coverage{cacheDir: dir, mod: gomodule.GoModule{Name: testModule, Root: "."}}

	path, err := c.cachePath()
	if err != nil {
		t.Fatalf("cachePath() error: %v", err)
	}
	if !strings.HasPrefix(path, dir) {
		t.Errorf("want the cache under %s, got %s", dir, path)
	}

	// Two checkouts of the same module must not share a map: the same code at
	// two paths can still map differently, and the second would inherit it.
	other := &Coverage{cacheDir: dir, mod: gomodule.GoModule{Name: testModule, Root: t.TempDir()}}
	otherPath, err := other.cachePath()
	if err != nil {
		t.Fatalf("cachePath() error: %v", err)
	}
	if path == otherPath {
		t.Error("two checkouts of the same module must not share a cache file")
	}
}

func TestFeatureInputCollectorReadsTheTestLog(t *testing.T) {
	t.Parallel()

	// Temporary directories give absolute paths on every platform.
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "f")
	pkgDir := filepath.Join(root, "vm")
	testCases := map[string]struct {
		logs []string
		want testInputs
		ok   bool
	}{
		"records environment variables, opened files and stats in the module": {
			logs: []string{"# test log\ngetenv HOME\nopen testdata/a.txt\nstat " + filepath.Join(root, "go.mod") + "\n"},
			want: testInputs{
				Env:  []string{"HOME"},
				Open: []string{filepath.Join(pkgDir, "testdata", "a.txt")},
				Stat: []string{filepath.Join(root, "go.mod")},
			},
			ok: true,
		},
		"resolves a relative path after a chdir": {
			logs: []string{"# test log\nchdir ..\nopen x.txt\n"},
			want: testInputs{Open: []string{filepath.Join(root, "x.txt")}},
			ok:   true,
		},
		"leaves out a path outside the module": {
			logs: []string{"# test log\nopen " + outside + "\nopen ../../passwd\n"},
			want: testInputs{},
			ok:   true,
		},
		"joins the inputs of several test runs once each": {
			logs: []string{"# test log\ngetenv A\n", "# test log\ngetenv A\ngetenv B\n"},
			want: testInputs{Env: []string{"A", "B"}},
			ok:   true,
		},
		"a missing test log makes the inputs unknown": {
			logs: []string{"# test log\n", ""},
			ok:   false,
		},
		"an unknown record makes the inputs unknown": {
			logs: []string{"# test log\nexec something\n"},
			ok:   false,
		},
		"a record without a name makes the inputs unknown": {
			logs: []string{"# test log\ngetenv\n"},
			ok:   false,
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c := newInputCollector(root)
			for _, l := range tc.logs {
				c.add([]byte(l), pkgDir)
			}
			got, ok := c.inputs()
			if ok != tc.ok {
				t.Fatalf("inputs() ok = %v, want %v", ok, tc.ok)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("inputs() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFeatureTestInputsHashFollowsTheContents(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"A": "1"}
	lookup := func(name string) (string, bool) {
		v, ok := env[name]

		return v, ok
	}
	in := testInputs{Env: []string{"A", "UNSET"}, Open: []string{file, dir, filepath.Join(dir, "missing")}}
	base, ok := in.hash(lookup)
	if !ok {
		t.Fatal("hash() ok = false, want true")
	}

	if again, _ := in.hash(lookup); again != base {
		t.Errorf("hash() of the same inputs = %s, want %s", again, base)
	}
	env["A"] = "2"
	if got, _ := in.hash(lookup); got == base {
		t.Error("hash() did not change when an environment variable changed")
	}
	env["A"] = "1"
	if err := os.WriteFile(file, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := in.hash(lookup); got == base {
		t.Error("hash() did not change when an opened file changed")
	}
}

// TestFeatureCachePathDefaultsToTheUserCacheDirectory checks the default
// location and that a relative module root names the same checkout as its
// absolute path.
func TestFeatureCachePathDefaultsToTheUserCacheDirectory(t *testing.T) {
	cacheHome := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	t.Setenv("HOME", cacheHome)
	t.Setenv("LocalAppData", cacheHome)
	base, err := os.UserCacheDir()
	if err != nil {
		t.Fatalf("os.UserCacheDir() error = %v, want nil", err)
	}
	abs, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}

	rel := &Coverage{mod: gomodule.GoModule{Name: testModule, Root: "."}}
	got, err := rel.cachePath()
	if err != nil {
		t.Fatalf("cachePath() error = %v, want nil", err)
	}
	if !strings.HasPrefix(got, filepath.Join(base, "gremlins", "testmap")) {
		t.Errorf("cachePath() = %s, want a file in %s", got, filepath.Join(base, "gremlins", "testmap"))
	}
	absolute := &Coverage{mod: gomodule.GoModule{Name: testModule, Root: abs}}
	other, err := absolute.cachePath()
	if err != nil {
		t.Fatalf("cachePath() of the absolute root error = %v, want nil", err)
	}
	if other != got {
		t.Errorf("cachePath() of the absolute root = %s, want %s of the relative root", other, got)
	}
}

func TestFeatureCachePathFailsWithoutAUserCacheDirectory(t *testing.T) {
	for _, name := range []string{"XDG_CACHE_HOME", "HOME", "LocalAppData", "home"} {
		t.Setenv(name, "")
	}
	if _, err := os.UserCacheDir(); err == nil {
		t.Skip("the platform gives a user cache directory without these variables")
	}

	c := &Coverage{mod: gomodule.GoModule{Name: testModule, Root: "."}}
	if got, err := c.cachePath(); err == nil {
		t.Errorf("cachePath() = %s, want an error", got)
	}
}

// TestFeatureInputCollectorResolvesARelativeRoot checks that a relative
// module root keeps the files below it.
func TestFeatureInputCollectorResolvesARelativeRoot(t *testing.T) {
	abs, err := filepath.Abs(filepath.Join("testdata", "x.txt"))
	if err != nil {
		t.Fatal(err)
	}
	c := newInputCollector(".")
	c.add([]byte("# test log\nopen "+abs+"\n"), ".")

	got, ok := c.inputs()
	if !ok {
		t.Fatal("inputs() ok = false, want true")
	}
	if diff := cmp.Diff([]string{abs}, got.Open); diff != "" {
		t.Errorf("inputs().Open mismatch (-want +got):\n%s", diff)
	}
}

func TestFeatureTestInputsHashFollowsADirectoryListing(t *testing.T) {
	dir := t.TempDir()
	in := testInputs{Open: []string{dir}}
	before, ok := in.hash(os.LookupEnv)
	if !ok {
		t.Fatal("hash() ok = false, want true")
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if after, _ := in.hash(os.LookupEnv); after == before {
		t.Error("hash() did not change when a file was added to an opened directory")
	}
}

func TestFeatureTestIDString(t *testing.T) {
	t.Parallel()

	id := TestID{Pkg: testVMPkg, Name: "TestSize"}
	if got := id.String(); got != "example.com/vm.TestSize" {
		t.Errorf("String() = %q, want %q", got, "example.com/vm.TestSize")
	}
}

// TestFeatureDescribeStatTellsAnErrorFromAMissingFile checks that a stat that
// fails for another reason than a missing file has its own description, so a
// change between the two cases changes the hash.
func TestFeatureDescribeStatTellsAnErrorFromAMissingFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("the test needs a directory that the user cannot search")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	// The directory stays empty, so the cleanup of t.TempDir can remove it
	// without a search permission.
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}

	missing := describeStat(filepath.Join(dir, "missing"))
	denied := describeStat(filepath.Join(locked, "file"))
	if missing != "missing" {
		t.Errorf("describeStat(missing file) = %q, want %q", missing, "missing")
	}
	if !strings.HasPrefix(denied, "error ") {
		t.Errorf("describeStat(file in a locked directory) = %q, want an error description", denied)
	}
}
