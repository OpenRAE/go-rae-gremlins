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
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/OpenRAE/go-rae-gremlins/internal/log"
	"github.com/OpenRAE/go-rae-gremlins/internal/process"
)

// TestID identifies one top-level test function by the package that declares it
// and its name.
type TestID struct {
	Pkg  string
	Name string
}

// String returns the test in the "package.TestName" form used in reports.
func (t TestID) String() string {
	return t.Pkg + "." + t.Name
}

// TestMap records what each test in the module executed, anywhere in the module.
//
// Go's coverage profile does not attribute blocks to the test that executed
// them, so this cannot be read out of one profile: it is built by running each
// test on its own, with coverage over the mutated code, and keeping the profile
// that run produced. That is why it is expensive, and why it is opt-in.
//
// The map is what makes test selection sound in both directions. Narrower: a
// test that never executes the mutated code cannot notice the mutation, so it
// does not need to run. Wider: a test in another package that does execute the
// code can notice it, and package scoping would never have run it.
type TestMap struct {
	profiles map[TestID]Profile
	mapped   map[string]struct{}
	elapsed  time.Duration
}

// Elapsed returns how long the map took to build.
func (t *TestMap) Elapsed() time.Duration {
	return t.elapsed
}

// Len returns the number of tests in the map.
func (t *TestMap) Len() int {
	return len(t.profiles)
}

// Mapped reports whether the tests of a package were mapped.
//
// A package that was not — its listing failed, or one of its tests produced no
// profile — cannot be selected from: what is missing from the map is exactly
// what would be silently skipped. Callers must fall back to running that
// package's whole suite, which is the behaviour without selection: never wrong,
// only slow.
func (t *TestMap) Mapped(pkg string) bool {
	_, ok := t.mapped[pkg]

	return ok
}

// Tests returns the tests in the map, ordered by package and then name so
// that a report reads the same way twice.
func (t *TestMap) Tests() []TestID {
	ids := make([]TestID, 0, len(t.profiles))
	for id := range t.profiles {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b TestID) int {
		return cmp.Or(strings.Compare(a.Pkg, b.Pkg), strings.Compare(a.Name, b.Name))
	})

	return ids
}

// Profile returns the blocks that the test id executed, or nil for a test
// that is not in the map.
func (t *TestMap) Profile(id TestID) Profile {
	return t.profiles[id]
}

// Union returns a single Profile holding every block any test executed.
//
// It widens the profile of the coverage run: a line that only another
// package's tests execute is covered in the union when the map covers it.
func (t *TestMap) Union() Profile {
	profiles := make([]Profile, 0, len(t.profiles))
	for _, p := range t.profiles {
		profiles = append(profiles, p)
	}

	return Merge(profiles...)
}

// listPattern selects the test functions a plain `go test` would run: Test, and
// also Example and Fuzz, which -run executes too. Benchmarks are deliberately
// left out, because -run does not run them and so they cannot kill a mutant.
const listPattern = "^(Test|Example|Fuzz)"

var testNameRe = regexp.MustCompile(`^(?:Test|Example|Fuzz)[\p{L}\p{N}_]*$`)

// testPackage is a package of the module as the map builder sees it: where its
// source lives, and the test binary compiled for it.
type testPackage struct {
	importPath string
	dir        string
	binary     string
	hasTests   bool
}

// BuildTestMap runs every test in the map scope on its own and records what
// each one executed.
//
// The work is per package rather than per test: the test binary is compiled
// once with coverage over the mutated code, then run once per test. Going
// through `go test` for each test instead costs a full go invocation every
// time — measured at ~400ms against ~8ms for a run of the compiled binary, so
// the invocation, not the test, was most of the map.
//
// A package whose tests cannot all be mapped is left out of the map rather than
// half-recorded, so that callers can tell "no test covers this" from "we did
// not look". The cancellation of ctx stops the running command and returns
// the error of ctx.
func (c *Coverage) BuildTestMap(ctx context.Context) (*TestMap, error) {
	start := time.Now()

	pkgs, err := c.listPackages(ctx)
	if err != nil {
		return nil, err
	}

	key := cacheKey(c.mapScope(), c.buildTags, c.coverPkg, c.crossPackage)
	path, pathErr := c.cachePath()
	cache := newMapCache(key)
	if pathErr == nil {
		cache = loadCache(path, key)
	}
	// The cache is rebuilt from what this run saw rather than updated in place,
	// so a package that has gone away does not keep its mapping alive forever.
	next := newMapCache(key)

	tm := &TestMap{
		profiles: make(map[TestID]Profile),
		mapped:   make(map[string]struct{}),
	}

	log.Infof("Mapping the tests of %d packages to the code they execute...\n", len(pkgs))

	done, reused := 0, 0
	for i := range pkgs {
		pkg := &pkgs[i]
		// A package with no test files is mapped by having nothing to map. That
		// is a complete answer, not a missing one, and saying so lets a mutant
		// there still be judged by covering tests in other packages.
		if !pkg.hasTests {
			tm.mapped[pkg.importPath] = struct{}{}

			continue
		}
		res, err := c.mapPackage(ctx, pkg, tm, cache, next)
		if err != nil {
			return nil, err
		}
		done += res.tests
		if res.cached {
			reused += res.tests
		}
		if res.mapped {
			tm.mapped[pkg.importPath] = struct{}{}
		}
	}
	if pathErr == nil {
		if err := next.save(path); err != nil {
			log.Errorf("cannot write the test map cache: %v\n", err)
		}
	}
	tm.elapsed = time.Since(start)
	log.Infof("Mapped %d of %d tests in %s (%d reused from the cache)\n", tm.Len(), done, tm.elapsed, reused)

	return tm, nil
}

// mapResult says what became of one package: how many tests it had, whether
// they came from the cache, and whether the package can be selected from.
type mapResult struct {
	tests  int
	cached bool
	mapped bool
}

// mapPackage compiles a package's test binary once and runs each of its tests
// against it, unless the cache already holds a mapping made from a binary with
// the same build ID and from test inputs with the same contents. It returns an
// error only when ctx is done.
func (c *Coverage) mapPackage(ctx context.Context, pkg *testPackage, tm *TestMap, cache, next *mapCache) (mapResult, error) {
	binary, err := c.compileTests(ctx, pkg.importPath)
	if err != nil {
		return mapResult{}, c.unmapped(ctx, "cannot compile the tests of %s, so it will run its whole suite: %v\n",
			pkg.importPath, err)
	}
	pkg.binary = binary
	defer func() {
		// The binary is in the run work directory, which the run removes.
		if err := os.Remove(binary); err != nil {
			log.Errorf("cannot remove the test binary of %s: %v\n", pkg.importPath, err)
		}
	}()

	// Without an identity for the binary the mapping can neither be trusted
	// from the cache nor written to it; it is still made, just not remembered.
	id, err := c.buildID(ctx, binary)
	if err != nil {
		if ctx.Err() != nil {
			return mapResult{}, ctx.Err()
		}
		log.Errorf("cannot identify the test binary of %s, so its mapping will not be cached: %v\n",
			pkg.importPath, err)
	}
	if entry, ok := cache.reusable(pkg.importPath, id, c.inputEnv(pkg.dir)); ok {
		for name, profile := range entry.Tests {
			tm.profiles[TestID{Pkg: pkg.importPath, Name: name}] = profile
		}
		next.Packages[pkg.importPath] = entry

		return mapResult{tests: len(entry.Tests), cached: true, mapped: true}, nil
	}

	names, err := c.listTests(ctx, pkg)
	if err != nil {
		return mapResult{}, c.unmapped(ctx, "cannot list the tests of %s, so it will run its whole suite: %v\n",
			pkg.importPath, err)
	}

	inputs := newInputCollector(c.mod.Root)
	mapped := make(map[string]Profile, len(names))
	for _, name := range names {
		profile, err := c.profileForTest(ctx, pkg, name, inputs)
		if err != nil {
			// A partial package is discarded rather than kept, so that "the map
			// has no test here" always means "no test covers this line", never
			// "we did not look". Selecting from half a package would silently
			// skip the other half, and caching half of it would make that
			// permanent.
			return mapResult{tests: len(names)}, c.unmapped(ctx, "cannot map %s.%s, so %s will run its whole suite: %v\n",
				pkg.importPath, name, pkg.importPath, err)
		}
		mapped[name] = profile
	}
	for name, profile := range mapped {
		tm.profiles[TestID{Pkg: pkg.importPath, Name: name}] = profile
	}
	c.remember(next, pkg, id, inputs, mapped)

	return mapResult{tests: len(names), mapped: true}, nil
}

// unmapped logs why a package is left out of the map and returns nil, or
// returns the error of ctx when ctx is done: a cancelled run is not a package
// that could not be mapped.
func (c *Coverage) unmapped(ctx context.Context, format string, args ...any) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	log.Errorf(format, args...)

	return nil
}

// remember puts the mapping of pkg in next when it can be checked on a later
// run: it needs the build ID of the binary and a complete record of the test
// inputs.
func (c *Coverage) remember(next *mapCache, pkg *testPackage, id string, inputs *inputCollector, mapped map[string]Profile) {
	if id == "" {
		return
	}
	in, ok := inputs.inputs()
	if !ok {
		log.Infof("the tests of %s did not record what they read, so their mapping will not be cached\n", pkg.importPath)

		return
	}
	sum, ok := in.hash(c.inputEnv(pkg.dir))
	if !ok {
		log.Infof("cannot read the inputs of the tests of %s, so their mapping will not be cached\n", pkg.importPath)

		return
	}
	next.Packages[pkg.importPath] = cachedPackage{BuildID: id, Inputs: in, InputsHash: sum, Tests: mapped}
}

// mapScope is the package pattern whose tests the map runs.
//
// Without --cross-package a mutant is only ever judged by its own package's
// tests, so mapping anything outside the scanned path would be work nobody
// reads. With it, a test that kills a mutant can be anywhere in the module.
func (c *Coverage) mapScope() string {
	return c.testPath()
}

// goListFormat asks for what the builder needs about every package: where it
// is, and whether it has tests of either kind.
const goListFormat = `{{.ImportPath}}	{{.Dir}}	{{len .TestGoFiles}}	{{len .XTestGoFiles}}`

func (c *Coverage) listPackages(ctx context.Context) ([]testPackage, error) {
	args := []string{"list", "-buildvcs=false"}
	if c.buildTags != "" {
		args = append(args, "-tags", c.buildTags)
	}
	args = append(args, "-f", goListFormat, c.mapScope())
	cmd := c.goCommand(ctx, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := process.Run(cmd); err != nil {
		return nil, fmt.Errorf("impossible to list the packages of the module: %w\n%s", err, out.String())
	}

	return parsePackageList(out.String()), nil
}

// parsePackageList reads the tab-separated output of `go list -f goListFormat`.
// Anything that does not have the expected shape is skipped rather than
// guessed at: go writes build diagnostics to the same stream.
func parsePackageList(out string) []testPackage {
	var pkgs []testPackage
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 4 {
			continue
		}
		internal, err := strconv.Atoi(fields[2])
		if err != nil {
			continue
		}
		external, err := strconv.Atoi(fields[3])
		if err != nil {
			continue
		}
		pkgs = append(pkgs, testPackage{
			importPath: fields[0],
			dir:        fields[1],
			hasTests:   internal+external > 0,
		})
	}
	slices.SortFunc(pkgs, func(a, b testPackage) int { return strings.Compare(a.importPath, b.importPath) })

	return pkgs
}

// compileTests builds the package's test binary once, instrumented for coverage
// of the mutated code. Every test of the package then runs against this one
// binary.
func (c *Coverage) compileTests(ctx context.Context, importPath string) (string, error) {
	binary, err := filepath.Abs(filepath.Join(c.workDir, strings.NewReplacer("/", "_", ".", "_").Replace(importPath)+".test"))
	if err != nil {
		return "", err
	}
	args := []string{"test", "-c", "-o", binary}
	if c.buildTags != "" {
		args = append(args, "-tags", c.buildTags)
	}
	args = append(args, "-coverpkg", c.testMapCoverPkg(importPath), importPath)

	cmd := c.goCommand(ctx, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := process.Run(cmd); err != nil {
		return "", fmt.Errorf("%w\n%s", err, out.String())
	}

	return binary, nil
}

// testCommand returns a run of the test binary of pkg with args, in the
// package directory, where `go test` runs it. The run uses the build cache
// of c, as the go commands do, so a test that runs the go command does not
// write to the default cache.
func (c *Coverage) testCommand(ctx context.Context, pkg *testPackage, args ...string) *exec.Cmd {
	cmd := c.cmdContext(ctx, pkg.binary, args...)
	cmd.Dir = pkg.dir
	// exec.Cmd uses the last value of a duplicate variable. With an Env,
	// exec.Cmd does not set PWD, and a test that runs the go command passes
	// its directory on to it.
	cmd.Env = append(cmd.Environ(), "GOCACHE="+c.buildCache, "PWD="+pkg.dir)

	return cmd
}

// inputEnv returns the value of an environment variable as the test binaries
// of the package in dir see it.
func (c *Coverage) inputEnv(dir string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		switch name {
		case "GOCACHE":
			return c.buildCache, true
		case "PWD":
			return dir, true
		default:
			return os.LookupEnv(name)
		}
	}
}

// listTests asks the compiled binary which tests it holds, which is the same
// set `go test` would run and costs nothing extra to ask.
func (c *Coverage) listTests(ctx context.Context, pkg *testPackage) ([]string, error) {
	cmd := c.testCommand(ctx, pkg, "-test.list", listPattern)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := process.Run(cmd); err != nil {
		return nil, fmt.Errorf("%w\n%s", err, out.String())
	}

	return parseTestNames(out.String()), nil
}

// parseTestNames keeps the lines of `-test.list` output that are test names.
// The binary also writes diagnostics there — "warning: GOCOVERDIR not set" for
// one — and none of them can be mistaken for a name.
func parseTestNames(out string) []string {
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if testNameRe.MatchString(line) {
			names = append(names, line)
		}
	}

	return names
}

// testTimeout matches the default `go test` applies, so that a test hanging
// during mapping fails the way it would have anyway rather than never
// returning.
const testTimeout = 10 * time.Minute

// profileForTest runs the test name of pkg alone and returns the blocks it
// executed. It adds what the test read, from its test log, to inputs.
func (c *Coverage) profileForTest(ctx context.Context, pkg *testPackage, name string, inputs *inputCollector) (Profile, error) {
	// The binary runs in the package directory, so the paths must be absolute.
	profilePath, err := filepath.Abs(filepath.Join(c.workDir, "testmap.cov"))
	if err != nil {
		return nil, err
	}
	logPath, err := filepath.Abs(filepath.Join(c.workDir, "testmap.log"))
	if err != nil {
		return nil, err
	}
	// A run that writes no log must not leave the log of the previous test.
	if err := os.Remove(logPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	cmd := c.testCommand(ctx, pkg,
		"-test.run", "^"+regexp.QuoteMeta(name)+"$",
		"-test.timeout", testTimeout.String(),
		"-test.paniconexit0",
		"-test.coverprofile", profilePath,
		"-test.testlogfile", logPath)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := process.Run(cmd); err != nil {
		return nil, fmt.Errorf("%w\n%s", err, out.String())
	}

	testLog, err := os.ReadFile(logPath) //nolint:gosec // G304: the path is Gremlins' own working directory
	if err != nil {
		testLog = nil
	}
	inputs.add(testLog, pkg.dir)

	profile, err := os.ReadFile(profilePath) //nolint:gosec // G304: the path is Gremlins' own working directory
	if err != nil {
		return nil, err
	}

	return c.parse(bytes.NewReader(profile))
}

// testMapCoverPkg is the coverage scope a package's tests are mapped under.
//
// With --cross-package it is the scanned packages: the point is to see a test
// in one package executing the mutated code in another. Without it, a test is
// only ever asked about its own package's code, and instrumenting more would
// cost time to record coverage nothing will read.
func (c *Coverage) testMapCoverPkg(importPath string) string {
	if c.coverPkg != "" {
		return c.coverPkg
	}
	if c.crossPackage && !c.integrationMode {
		return c.scanPath()
	}

	return importPath
}
