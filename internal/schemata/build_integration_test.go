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

package schemata_test

import (
	"context"
	"errors"
	"fmt"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/tools/go/packages"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// TestFeatureRewritePackage checks the type-check gate: which sites are placed,
// which are dropped and why, that placed and dropped together are exactly the
// input sites, and that the files returned type-check.
func TestFeatureRewritePackage(t *testing.T) {
	t.Parallel()
	type want struct {
		placed  []token.Token // tokens of the placed sites, in input order
		reason  string        // substring every dropped site's error holds
		dropped []token.Token
		helper  string // base name of the helper file
	}
	testCases := map[string]struct {
		dir, pattern string
		factory      schemata.RewriterFactory
		want         want
	}{
		"all_placed": {
			dir: twoPkgsDir, pattern: okPattern,
			want: want{placed: []token.Token{token.ADD}, helper: gremlinsHelper},
		},
		"prefix_taken_by_a_test_file": {
			dir: "testdata/prefixclash", pattern: ".",
			want: want{placed: []token.Token{token.ADD, token.LSS}, helper: "zz__gremlins2_schema.go"},
		},
		"nested_site_that_does_not_type_check_is_dropped_alone": {
			dir: twoPkgsDir, pattern: badPattern, factory: breakTok(token.MUL),
			want: want{
				placed: []token.Token{token.ADD, token.LSS}, helper: gremlinsHelper,
				dropped: []token.Token{token.MUL}, reason: undefinedNope,
			},
		},
		"outer_site_that_does_not_type_check_is_dropped_alone": {
			dir: twoPkgsDir, pattern: badPattern, factory: breakTok(token.ADD),
			want: want{
				placed: []token.Token{token.MUL, token.LSS}, helper: gremlinsHelper,
				dropped: []token.Token{token.ADD}, reason: undefinedNope,
			},
		},
		// The error is the outer site's; it is reported inside the nested
		// site's text, which is dropped first and restored once the outer
		// site is dropped.
		"nested_site_blamed_for_its_parents_error_is_retried": {
			dir: twoPkgsDir, pattern: badPattern, factory: blameChild(token.ADD),
			want: want{
				placed: []token.Token{token.MUL, token.LSS}, helper: gremlinsHelper,
				dropped: []token.Token{token.ADD}, reason: "cannot use",
			},
		},
		"refused_site_is_dropped_with_its_error": {
			dir: twoPkgsDir, pattern: badPattern, factory: refuseTok(token.LSS),
			want: want{
				placed: []token.Token{token.ADD, token.MUL}, helper: gremlinsHelper,
				dropped: []token.Token{token.LSS}, reason: schemata.ErrUnsupported.Error(),
			},
		},
		"unattributable_error_drops_package": {
			dir: twoPkgsDir, pattern: badPattern, factory: brokenHelper,
			want: want{
				dropped: []token.Token{token.ADD, token.MUL, token.LSS},
				reason:  unattributable,
			},
		},
		"module_go_version_below_1_21": {
			dir: oldGoDir, pattern: ".",
			want: want{dropped: []token.Token{token.ADD}, reason: "module go version < 1.21"},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pkg := loadPkg(t, tc.dir, tc.pattern)
			sites := pkgSites(pkg)
			factory := tc.factory
			if factory == nil {
				factory = schemata.NewRewriter
			}
			files, placed, dropped := schemata.RewritePackageWith(context.Background(), pkg, sites, "", factory)

			// placed + dropped is exactly the input, each site once.
			var got []string
			for _, s := range placed {
				got = append(got, siteKey(pkg.Fset, s))
			}
			for _, d := range dropped {
				got = append(got, siteKey(pkg.Fset, d.Site))
			}
			var in []string
			for _, s := range sites {
				in = append(in, siteKey(pkg.Fset, s))
			}
			slices.Sort(got)
			slices.Sort(in)
			if !slices.Equal(got, in) {
				t.Fatalf("placed+dropped = %v, input sites = %v", got, in)
			}

			var placedToks, droppedToks []token.Token
			for _, s := range placed {
				placedToks = append(placedToks, s.Tok)
			}
			for _, d := range dropped {
				droppedToks = append(droppedToks, d.Site.Tok)
				if d.Err == nil || !strings.Contains(d.Err.Error(), tc.want.reason) {
					t.Errorf("site %s dropped with %v, want reason containing %q", siteKey(pkg.Fset, d.Site), d.Err, tc.want.reason)
				}
			}
			slices.Sort(droppedToks)
			wantDropped := slices.Clone(tc.want.dropped)
			slices.Sort(wantDropped)
			if !slices.Equal(placedToks, tc.want.placed) || !slices.Equal(droppedToks, wantDropped) {
				t.Errorf("placed %v dropped %v, want placed %v dropped %v", placedToks, droppedToks, tc.want.placed, wantDropped)
			}

			if len(tc.want.placed) == 0 {
				if len(files) != 0 {
					t.Errorf("no site placed but %d files returned", len(files))
				}

				return
			}
			var helper string
			for path := range files {
				if !filepath.IsAbs(path) || filepath.Dir(path) != pkg.Dir {
					t.Errorf("file %s is not an absolute path in %s", path, pkg.Dir)
				}
				if strings.HasPrefix(filepath.Base(path), "zz_") {
					helper = filepath.Base(path)
				}
			}
			if helper != tc.want.helper {
				t.Errorf("helper file %q, want %q", helper, tc.want.helper)
			}
			checkOverlay(t, pkg.Dir, files)
		})
	}
}

// TestFeatureBuildAll builds schema copies: every package that builds has a test
// binary running the schema, a package that does not build is reported
// without costing the others theirs, and the original module is untouched.
func TestFeatureBuildAll(t *testing.T) {
	t.Parallel()
	type pkgCase struct {
		pattern, importPath string
		broken              []byte // replaces the package's one source file
		wantErr             bool
		addTok              bool // the package has a + site whose mutant fails its test
	}
	testCases := map[string]struct {
		dir  string
		pkgs []pkgCase
	}{
		"prefix_taken": {
			dir:  "testdata/prefixclash",
			pkgs: []pkgCase{{pattern: ".", importPath: "prefixclash", addTok: true}},
		},
		"one_package_fails_build": {
			dir: twoPkgsDir,
			pkgs: []pkgCase{
				{pattern: okPattern, importPath: okPkg, addTok: true},
				{pattern: badPattern, importPath: badPkg, broken: []byte("package bad\n\nfunc F() int { return undefined }\n"), wantErr: true},
			},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			modRoot, err := filepath.Abs(tc.dir)
			if err != nil {
				t.Fatal(err)
			}
			rewritten := map[string]map[string][]byte{}
			ids := map[string]int{}
			var testPkgs, wantRewritten []string
			for _, p := range tc.pkgs {
				pkg := loadPkg(t, tc.dir, p.pattern)
				testPkgs = append(testPkgs, p.importPath)
				var files map[string][]byte
				if p.broken != nil {
					files = map[string][]byte{pkg.GoFiles[0]: p.broken}
				} else {
					sites := pkgSites(pkg)
					var dropped []schemata.SiteError
					files, _, dropped = schemata.RewritePackage(context.Background(), pkg, sites, "")
					if len(dropped) > 0 {
						t.Fatalf("%s: sites dropped: %v", p.importPath, dropped)
					}
					if p.addTok {
						ids[p.importPath] = mutantID(t, sites, token.ADD, arithmeticBase)
					}
				}
				rewritten[p.importPath] = files
				for path := range files {
					rel, err := filepath.Rel(modRoot, path)
					if err != nil {
						t.Fatal(err)
					}
					wantRewritten = append(wantRewritten, rel)
				}
			}
			before := snapshot(t, modRoot)

			b, errs := schemata.BuildAll(context.Background(), cfgFor(modRoot, t.TempDir(), "", 5*time.Minute), rewritten, testPkgs)

			if after := snapshot(t, modRoot); !maps.Equal(before, after) {
				t.Error("BuildAll changed the original module")
			}
			slices.Sort(wantRewritten)
			if !slices.Equal(b.Rewritten, wantRewritten) {
				t.Errorf("Rewritten = %v, want %v", b.Rewritten, wantRewritten)
			}
			for _, p := range tc.pkgs {
				bin, built := b.Binaries[p.importPath]
				if gotErr := errs[p.importPath] != nil; gotErr != p.wantErr || built == p.wantErr {
					t.Errorf("%s: error %v, binary %q; want error %v", p.importPath, errs[p.importPath], bin, p.wantErr)

					continue
				}
				if p.wantErr {
					continue
				}
				pkgDir := filepath.Join(b.Dir, filepath.FromSlash(strings.TrimPrefix(p.pattern, "./")))
				if out, err := runTestBinary(t, bin, pkgDir, 0); err != nil {
					t.Errorf("%s with no mutant: %v\n%s", p.importPath, err, out)
				}
				if p.addTok {
					if out, err := runTestBinary(t, bin, pkgDir, ids[p.importPath]); err == nil {
						t.Errorf("%s with the + mutant active passed; the binary is not the schema\n%s", p.importPath, out)
					}
				}
			}
			for p, err := range errs {
				if !slices.ContainsFunc(tc.pkgs, func(c pkgCase) bool { return c.importPath == p }) {
					t.Errorf("error for unrequested package %q: %v", p, err)
				}
			}
		})
	}
}

// TestFeatureBuildAllReportsMissingTestFiles checks that a package without tests
// is recorded as having none, with neither an error nor a binary path that
// does not exist.
func TestFeatureBuildAllReportsMissingTestFiles(t *testing.T) {
	t.Parallel()
	modRoot, err := filepath.Abs(oldGoDir)
	if err != nil {
		t.Fatal(err)
	}
	b, errs := schemata.BuildAll(context.Background(), cfgFor(modRoot, t.TempDir(), "", 5*time.Minute), nil, []string{"oldgo"})
	if _, ok := b.Binaries["oldgo"]; ok || errs["oldgo"] != nil || !b.NoTests["oldgo"] {
		t.Errorf("binary %v, error %v, NoTests %v; want oldgo recorded as having no tests", b.Binaries, errs["oldgo"], b.NoTests)
	}
}

// TestFeatureBuildAllEmbedsOriginalSourcePaths builds a package whose test reads the
// file runtime.Caller names for a function of the rewritten file, and runs it
// with no mutant and under a mutant of that file: the file it reads must hold
// the original source, as it does without schemata, not the rewrite.
func TestFeatureBuildAllEmbedsOriginalSourcePaths(t *testing.T) {
	t.Parallel()
	modRoot := writeModule(t, map[string][]byte{
		"caller/caller.go": []byte("package caller\n\nimport \"runtime\"\n\n" +
			"// Add returns a plus b.\nfunc Add(a, b int) int { return a + b }\n\n" +
			"// Here is the file it is declared in, as runtime.Caller reports it.\n" +
			"func Here() string {\n\t_, file, _, _ := runtime.Caller(0)\n\n\treturn file\n}\n"),
		"caller/caller_test.go": []byte("package caller\n\nimport (\n\t\"os\"\n\t\"strings\"\n\t\"testing\"\n)\n\n" +
			"func TestHere(t *testing.T) {\n\tsrc, err := os.ReadFile(Here())\n\tif err != nil {\n\t\tt.Fatal(err)\n\t}\n" +
			"\tif strings.Contains(string(src), \"_gremlins\") || !strings.Contains(string(src), \"return a + b\") {\n" +
			"\t\tt.Fatalf(\"%s does not hold the original source:\\n%s\", Here(), src)\n\t}\n}\n"),
	})
	pkg := loadPkg(t, modRoot, "./caller")
	sites := pkgSites(pkg)
	files, _, dropped := schemata.RewritePackage(context.Background(), pkg, sites, "")
	if len(dropped) > 0 {
		t.Fatalf("sites dropped: %v", dropped)
	}
	b, errs := schemata.BuildAll(context.Background(), cfgFor(modRoot, t.TempDir(), "", 5*time.Minute), map[string]map[string][]byte{"fixture/caller": files}, []string{"fixture/caller"})
	if err := errs["fixture/caller"]; err != nil {
		t.Fatal(err)
	}
	id := mutantID(t, sites, token.ADD, arithmeticBase)
	for name, active := range map[string]int{"no_mutant": 0, "caller_reads_original_source": id} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if out, err := runTestBinary(t, b.Binaries["fixture/caller"], filepath.Join(b.Dir, "caller"), active); err != nil {
				t.Errorf("mutant %d: %v\n%s", active, err, out)
			}
		})
	}
}

// TestFeatureBuildAllHonoursTimeout checks that the timeout bounds the build and its
// retry: a timeout already spent fails every package, as timed out.
func TestFeatureBuildAllHonoursTimeout(t *testing.T) {
	t.Parallel()
	modRoot, err := filepath.Abs(twoPkgsDir)
	if err != nil {
		t.Fatal(err)
	}
	_, errs := schemata.BuildAll(context.Background(), cfgFor(modRoot, t.TempDir(), "", time.Nanosecond), nil, []string{okPkg, badPkg})
	for _, p := range []string{okPkg, badPkg} {
		if !errors.Is(errs[p], context.DeadlineExceeded) {
			t.Errorf("%s: error %v, want the deadline", p, errs[p])
		}
		if want := "schemata: build " + p + " timed out after a retry\n"; !strings.HasPrefix(fmt.Sprint(errs[p]), want) {
			t.Errorf("%s: error %q, want it to start %q", p, errs[p], want)
		}
	}
}

// TestFeatureRewritePackageGoVersionFromTheLoadedModule checks the module's go
// version where Prepare reads it: from pkg.Module, which a NeedModule load
// fills -- not from the go.mod on disk, which is the fallback for a package
// loaded without it.
func TestFeatureRewritePackageGoVersionFromTheLoadedModule(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		dir, pattern string
		moduleGoVer  string // overrides the loaded Module.GoVersion, if set
		wantDropped  string // the reason every site is dropped with, or "" when placed
	}{
		"loaded_old_module":            {dir: oldGoDir, pattern: ".", wantDropped: "module go version < 1.21 (go 1.20)"},
		"loaded_current_module":        {dir: twoPkgsDir, pattern: okPattern},
		"module_version_beats_go_mod":  {dir: twoPkgsDir, pattern: okPattern, moduleGoVer: "1.20", wantDropped: "module go version < 1.21 (go 1.20)"},
		"module_version_beats_old_mod": {dir: oldGoDir, pattern: ".", moduleGoVer: "1.22"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pkg := loadPkgMode(t, tc.dir, tc.pattern, packages.NeedModule)
			if pkg.Module == nil || pkg.Module.GoVersion == "" {
				t.Fatalf("a NeedModule load gave no go version: %+v", pkg.Module)
			}
			if tc.moduleGoVer != "" {
				pkg.Module.GoVersion = tc.moduleGoVer
			}
			sites := pkgSites(pkg)
			_, placed, dropped := schemata.RewritePackageWith(context.Background(), pkg, sites, "", schemata.NewRewriter)
			if tc.wantDropped == "" {
				for _, d := range dropped {
					if errors.Is(d.Err, schemata.ErrOldGoVersion) {
						t.Errorf("dropped for the go version: %v", d.Err)
					}
				}
				if len(placed) == 0 {
					t.Errorf("nothing placed; dropped %v", dropped)
				}

				return
			}
			if len(placed) != 0 || len(dropped) != len(sites) {
				t.Fatalf("placed %d dropped %d, want all %d dropped", len(placed), len(dropped), len(sites))
			}
			for _, d := range dropped {
				if !errors.Is(d.Err, schemata.ErrOldGoVersion) || !strings.Contains(d.Err.Error(), tc.wantDropped) {
					t.Errorf("dropped with %v, want %q", d.Err, tc.wantDropped)
				}
			}
		})
	}
}

// TestFeatureBuildAllThroughSymbolicLinks builds with the module copy and the work
// directory given by symbolic links, as the temporary directory of macOS
// is, and requires the binary to run the rewritten source: the go command
// sees the real paths, which the overlay must name.
func TestFeatureBuildAllThroughSymbolicLinks(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("a symbolic link needs a privilege on Windows")
	}
	modRoot, err := filepath.Abs(twoPkgsDir)
	if err != nil {
		t.Fatal(err)
	}
	pkg := loadPkg(t, twoPkgsDir, okPattern)
	sites := pkgSites(pkg)
	files, _, dropped := schemata.RewritePackage(context.Background(), pkg, sites, "")
	if len(dropped) > 0 {
		t.Fatalf("sites dropped: %v", dropped)
	}
	id := mutantID(t, sites, token.ADD, arithmeticBase)
	cfg := cfgFor(modRoot, t.TempDir(), "", 5*time.Minute)
	links := t.TempDir()
	for name, target := range map[string]*string{"copy": &cfg.CopyDir, "work": &cfg.WorkDir} {
		link := filepath.Join(links, name)
		if err := os.Symlink(*target, link); err != nil {
			t.Fatal(err)
		}
		*target = link
	}

	b, errs := schemata.BuildAll(context.Background(), cfg, map[string]map[string][]byte{okPkg: files}, []string{okPkg})

	bin, ok := b.Binaries[okPkg]
	if !ok {
		t.Fatalf("no binary: %v", errs)
	}
	pkgDir := filepath.Join(b.Dir, "ok")
	if out, err := runTestBinary(t, bin, pkgDir, id); err == nil {
		t.Errorf("the binary passed with the + mutant active: the overlay did not apply\n%s", out)
	}
}
