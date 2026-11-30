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

package schemata

import (
	"context"
	"errors"
	"fmt"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/tools/go/packages"
)

// prepareModule is a module of two packages, a and b, with one site each,
// written to a new directory. It returns the root and the candidates of
// the sites, a's first.
func prepareModuleFiles(t *testing.T) (string, []Candidate) {
	t.Helper()
	root, err := RealDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.22\n",
		"a/a.go": "package a\n\nfunc Add(x, y int) int { return x + y }\n",
		"b/b.go": "package b\n\nfunc Less(x, y int) bool { return x < y }\n",
	}
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cands := []Candidate{
		{File: filepath.Join(root, "a", "a.go"), Pkg: "example.com/m/a", Line: 3, Column: 35, Tok: token.ADD, Edit: tokEdit(token.SUB)},
		{File: filepath.Join(root, "b", "b.go"), Pkg: "example.com/m/b", Line: 3, Column: 37, Tok: token.LSS, Edit: tokEdit(token.LEQ)},
		{File: filepath.Join(root, "b", "b.go"), Pkg: "example.com/m/b", Line: 3, Column: 37, Tok: token.LSS, Edit: tokEdit(token.GEQ)},
	}

	return root, cands
}

// memLoad is a loadFunc that loads the packages of the patterns in the
// process.
func memLoad(t *testing.T) loadFunc {
	t.Helper()

	return func(_ context.Context, modRoot, _ string, patterns []string) ([]*packages.Package, error) {
		var out []*packages.Package
		for _, p := range patterns {
			rel := strings.TrimPrefix(p, "./")
			out = append(out, memPackage(t, filepath.Join(modRoot, filepath.FromSlash(rel)), "example.com/m/"+rel))
		}

		return out, nil
	}
}

// memRewrite is a rewriteFunc with the type check in the process.
func memRewrite(ctx context.Context, pkg *packages.Package, sites []Site, tags string) (map[string][]byte, []Site, []SiteError) {
	return rewritePackage(ctx, pkg, sites, tags, NewRewriter, memTypeCheck)
}

// fakeBuild is a buildFunc that writes no binary and fails the packages of
// fail with their error.
type fakeBuild struct {
	fail  map[string]error
	built []string
	mu    sync.Mutex
}

func (f *fakeBuild) build(_ context.Context, _, _, _, _, _, pkg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.built = append(f.built, pkg)

	return f.fail[pkg]
}

// TestFeaturePrepareInProcess runs prepare with the load, the type check, and the
// build in the process, and checks where each candidate ends and why.
func TestFeaturePrepareInProcess(t *testing.T) {
	t.Parallel()
	const a, b = "example.com/m/a", "example.com/m/b"
	errOnce := errors.New("flaky once")
	errLoad := errors.New("go list failed")
	cases := map[string]struct {
		change      func(root string, cands []Candidate) []Candidate
		load        func(t *testing.T) loadFunc
		fail        map[string]error
		nullFail    func(pkg string, call int) error
		wantPlaced  []int
		wantReasons map[int]string
		wantNoTests []string
	}{
		"placed": {wantPlaced: []int{1, 2, 3}},
		"outside_the_module_root": {
			change: func(_ string, cands []Candidate) []Candidate {
				cands[0].File = filepath.Join(string(filepath.Separator), "elsewhere", "x.go")

				return cands
			},
			wantPlaced: []int{2, 3}, wantReasons: map[int]string{1: "is not under the module root"},
		},
		"no_site_at_the_position": {
			change: func(_ string, cands []Candidate) []Candidate {
				cands[0].Line = 99

				return cands
			},
			wantPlaced: []int{2, 3}, wantReasons: map[int]string{1: "no + site"},
		},
		"token_not_the_sites": {
			change: func(_ string, cands []Candidate) []Candidate {
				cands[0].Tok = token.MUL

				return cands
			},
			wantPlaced: []int{2, 3}, wantReasons: map[int]string{1: "no * site"},
		},
		"import_path_not_the_directorys": {
			change: func(_ string, cands []Candidate) []Candidate {
				cands[0].Pkg = "example.com/m/other"

				return cands
			},
			wantPlaced: []int{2, 3}, wantReasons: map[int]string{1: "loads as example.com/m/a"},
		},
		"no_package_loaded": {
			load: func(t *testing.T) loadFunc {
				t.Helper()
				full := memLoad(t)

				return func(ctx context.Context, root, tags string, patterns []string) ([]*packages.Package, error) {
					pkgs, err := full(ctx, root, tags, patterns)

					return slices.DeleteFunc(pkgs, func(p *packages.Package) bool { return p.PkgPath == a }), err
				}
			},
			wantPlaced: []int{2, 3}, wantReasons: map[int]string{1: "no package loaded"},
		},
		"package_with_errors": {
			load: func(t *testing.T) loadFunc {
				t.Helper()
				full := memLoad(t)

				return func(ctx context.Context, root, tags string, patterns []string) ([]*packages.Package, error) {
					pkgs, err := full(ctx, root, tags, patterns)
					for _, p := range pkgs {
						if p.PkgPath == a {
							p.Errors = []packages.Error{{Msg: "broken import"}}
						}
					}

					return pkgs, err
				}
			},
			wantPlaced: []int{2, 3}, wantReasons: map[int]string{1: "broken import"},
		},
		"load_fails": {
			load: func(*testing.T) loadFunc {
				return func(context.Context, string, string, []string) ([]*packages.Package, error) {
					return nil, errLoad
				}
			},
			wantReasons: map[int]string{1: errLoad.Error(), 2: errLoad.Error(), 3: errLoad.Error()},
		},
		"build_fails": {
			fail:       map[string]error{b: errors.New("exit status 1\n./b.go:3: undefined: z")},
			wantPlaced: []int{1}, wantReasons: map[int]string{2: "does not compile", 3: "does not compile"},
		},
		"no_test_files": {
			fail:        map[string]error{b: fmt.Errorf("%w: %s", ErrNoTestBinary, b)},
			wantPlaced:  []int{1, 2, 3},
			wantNoTests: []string{b},
		},
		"null_run_fails_once": {
			nullFail: func(pkg string, call int) error {
				if pkg == a && call == 1 {
					return errOnce
				}

				return nil
			},
			wantPlaced: []int{1, 2, 3},
		},
		"null_run_fails_twice": {
			nullFail: func(pkg string, _ int) error {
				if pkg == b {
					return errors.New("boom first line\nsecond line")
				}

				return nil
			},
			wantPlaced: []int{1}, wantReasons: map[int]string{2: nullFailed + "boom first line", 3: nullFailed + "boom first line"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, cands := prepareModuleFiles(t)
			if tc.change != nil {
				cands = tc.change(root, cands)
			}
			load := memLoad(t)
			if tc.load != nil {
				load = tc.load(t)
			}
			fb := &fakeBuild{fail: tc.fail}
			calls := map[string]int{}
			var mu sync.Mutex
			nullRun := func(_ *Build, pkg, _ string) error {
				mu.Lock()
				calls[pkg]++
				call := calls[pkg]
				mu.Unlock()
				if tc.nullFail != nil {
					return tc.nullFail(pkg, call)
				}

				return nil
			}
			cfg := BuildConfig{ModRoot: root, CopyDir: root, WorkDir: t.TempDir(), Timeout: time.Minute}
			plan, err := prepare(context.Background(), cfg, cands, nullRun, prepareDeps{load: load, rewrite: memRewrite, build: fb.build})
			if err != nil {
				t.Fatal(err)
			}
			var placed []int
			for _, p := range plan.Placed {
				if p.ID != p.Index+1 {
					t.Errorf("candidate %d has id %d, want %d", p.Index, p.ID, p.Index+1)
				}
				placed = append(placed, p.ID)
			}
			if !slices.Equal(placed, tc.wantPlaced) {
				t.Errorf("placed %v, want %v; netted %v", placed, tc.wantPlaced, plan.Netted)
			}
			for _, n := range plan.Netted {
				if want, ok := tc.wantReasons[n.Index+1]; !ok || !strings.Contains(n.Reason, want) {
					t.Errorf("candidate %d netted with %q, want a reason with %q", n.Index, n.Reason, want)
				}
			}
			if len(plan.Placed)+len(plan.Netted) != len(cands) {
				t.Errorf("placed %d + netted %d, want %d candidates", len(plan.Placed), len(plan.Netted), len(cands))
			}
			for _, pkg := range tc.wantNoTests {
				if !plan.Build.NoTests[pkg] {
					t.Errorf("NoTests = %v, want %s", plan.Build.NoTests, pkg)
				}
			}
		})
	}
}

// TestFeaturePrepareInProcessStopsWithTheRun cancels the run before and during the
// null runs, and requires the error of the run.
func TestFeaturePrepareInProcessStopsWithTheRun(t *testing.T) {
	t.Parallel()
	cases := map[string]bool{"before": true, "during_the_null_runs": false}
	for name, before := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, cands := prepareModuleFiles(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if before {
				cancel()
			}
			nullRun := func(*Build, string, string) error {
				cancel()

				return context.Canceled
			}
			cfg := BuildConfig{ModRoot: root, CopyDir: root, WorkDir: t.TempDir(), Timeout: time.Minute}
			_, err := prepare(ctx, cfg, cands, nullRun, prepareDeps{load: memLoad(t), rewrite: memRewrite, build: (&fakeBuild{}).build})
			if !errors.Is(err, context.Canceled) {
				t.Errorf("prepare() = %v, want context.Canceled", err)
			}
		})
	}
}

func TestFeaturePrepareInProcessWithNothingToPlace(t *testing.T) {
	t.Parallel()
	plan, err := prepare(context.Background(), BuildConfig{}, nil, nil, prepareDeps{})
	if err != nil || len(plan.Placed) != 0 || len(plan.Netted) != 0 {
		t.Errorf("prepare() = %+v, %v; want an empty plan", plan, err)
	}
}
