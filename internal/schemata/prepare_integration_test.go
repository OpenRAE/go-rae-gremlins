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
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

func TestFeaturePrepare(t *testing.T) {
	t.Parallel()
	mod := prepareModule(t)
	c := streamCandidates(t, mod)
	// The build gives real paths, so compare them with the real workDir.
	workDir, err := schemata.RealDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, b, cp, d := prepareMod+"/a", prepareMod+"/b", prepareMod+"/c", prepareMod+"/d"
	runs := &nullRuns{mod: mod, fail: func(pkg string, call int) error {
		switch pkg {
		case a:
			if call == 1 {
				return errors.New("flaky once")
			}
		case cp:
			return errors.New("boom first line\nsecond line")
		}

		return nil
	}}

	plan, err := schemata.Prepare(context.Background(), buildConfig(mod, workDir), c.in, runs.run)
	if err != nil {
		t.Fatal(err)
	}
	checkAccounting(t, c.in, plan)

	g := byPkg(c, plan)
	if got := strings.Join(g.placed[a], ","); got != "ARITHMETIC_BASE,INVERT_LOGICAL" {
		t.Errorf("placed in a = %s, want ARITHMETIC_BASE,INVERT_LOGICAL (the retried null run passes)", got)
	}
	if got := strings.Join(g.netted[a], ","); got != "INVERT_ASSIGNMENTS,REMOVE_SELF_ASSIGNMENTS" {
		t.Errorf("netted in a = %s, want the unsupported += mutants", got)
	}
	for _, r := range g.reasons[a] {
		if !strings.Contains(r, schemata.ErrUnsupported.Error()) {
			t.Errorf("a's netted reason %q does not name the unsupported site", r)
		}
	}
	if got := strings.Join(g.placed[b], ","); got != "ARITHMETIC_BASE" {
		t.Errorf("placed in b = %s, want the mutant of its '-' (its test reads the original source)", got)
	}
	if len(g.placed[cp]) != 0 || len(g.netted[cp]) != 2 {
		t.Errorf("c: placed %v netted %v, want both mutants netted", g.placed[cp], g.netted[cp])
	}
	for _, r := range g.reasons[cp] {
		if r != "null-mutant run failed: boom first line" {
			t.Errorf("c's netted reason = %q", r)
		}
	}
	if got := strings.Join(g.placed[d], ","); got != "ARITHMETIC_BASE" || !plan.Build.NoTests[d] {
		t.Errorf("placed in d = %s, NoTests %v; want its mutant placed in a package without test files", got, plan.Build.NoTests)
	}

	// One null run per built binary; a second only after a failure. A
	// package without test files has no binary and no null run.
	for pkg, calls := range map[string]int{a: 2, b: 1, cp: 2, d: 0} {
		if runs.calls[pkg] != calls {
			t.Errorf("null runs of %s = %d, want %d", pkg, runs.calls[pkg], calls)
		}
	}
	for _, p := range []string{a, b, cp} {
		bin, ok := plan.Build.Binaries[p]
		if !ok {
			t.Fatalf("no binary for %s", p)
		}
		if !strings.HasPrefix(bin, workDir) || !strings.HasPrefix(plan.Build.Src, workDir) {
			t.Errorf("build output %s / %s is outside workDir %s", bin, plan.Build.Src, workDir)
		}
		// The null run gets the build, for the overlay its go commands need.
		got := runs.builds[bin]
		if got == nil || got.Dir != plan.Build.Dir || got.Src != plan.Build.Src || got.Binaries[p] != bin || !slices.Equal(got.Rewritten, plan.Build.Rewritten) {
			t.Errorf("null run of %s was handed build %+v, want %+v", p, got, plan.Build)
		}
	}
	checkBesideRewrittenFails(t, mod, plan, b)
}

func TestFeaturePrepareNets(t *testing.T) {
	t.Parallel()
	a, b := prepareMod+"/a", prepareMod+"/b"
	outside := filepath.Join(os.TempDir(), "gremlins-outside-the-module", "x.go")
	testCases := map[string]struct {
		change func(*schemata.Candidate)
		// wantNetted maps a package to a substring every netted reason of
		// it contains; its candidates must all be netted.
		wantNetted map[string]string
		wantPlaced []string
	}{
		"a candidate at no site of the loaded source": {
			change:     func(c *schemata.Candidate) { c.Line = 999 },
			wantNetted: map[string]string{b: "no - site"},
			wantPlaced: []string{a},
		},
		"a candidate whose token is not the site's": {
			change:     func(c *schemata.Candidate) { c.Tok = token.ADD },
			wantNetted: map[string]string{b: "no + site"},
			wantPlaced: []string{a},
		},
		// Only that package's candidates are netted: the other's are placed.
		"a candidate in a directory outside the module root": {
			change:     func(c *schemata.Candidate) { c.File = outside },
			wantNetted: map[string]string{b: "is not under the module root"},
			wantPlaced: []string{a},
		},
		"a candidate whose import path is not its directory's": {
			change:     func(c *schemata.Candidate) { c.Pkg = prepareMod + "/elsewhere" },
			wantNetted: map[string]string{prepareMod + "/elsewhere": "elsewhere"},
			wantPlaced: []string{a},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mod := prepareModule(t)
			c := streamCandidates(t, mod).filter(func(cand schemata.Candidate, mt string) bool {
				return (cand.Pkg == a || cand.Pkg == b) && mt != "INVERT_ASSIGNMENTS" && mt != "REMOVE_SELF_ASSIGNMENTS"
			})
			for i := range c.in {
				if c.in[i].Pkg == b {
					tc.change(&c.in[i])
				}
			}
			runs := &nullRuns{mod: mod}
			plan, err := schemata.Prepare(context.Background(), buildConfig(mod, t.TempDir()), c.in, runs.run)
			if err != nil {
				t.Fatal(err)
			}
			checkAccounting(t, c.in, plan)
			g := byPkg(c, plan)
			for p, want := range tc.wantNetted {
				if len(g.placed[p]) != 0 || len(g.netted[p]) == 0 {
					t.Errorf("%s: placed %v netted %v, want all netted", p, g.placed[p], g.netted[p])
				}
				for _, r := range g.reasons[p] {
					if !strings.Contains(r, want) {
						t.Errorf("%s netted with %q, want it to contain %q", p, r, want)
					}
				}
			}
			for _, p := range tc.wantPlaced {
				if len(g.netted[p]) != 0 || len(g.placed[p]) == 0 {
					t.Errorf("%s: placed %v netted %v (%v), want all placed", p, g.placed[p], g.netted[p], g.reasons[p])
				}
			}
		})
	}
}

func TestFeaturePrepareWithNothingToPlace(t *testing.T) {
	t.Parallel()
	mod := prepareModule(t)
	runs := &nullRuns{mod: mod}
	plan, err := schemata.Prepare(context.Background(), buildConfig(mod, t.TempDir()), nil, runs.run)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Placed) != 0 || len(plan.Netted) != 0 || len(plan.Build.Binaries) != 0 || len(runs.calls) != 0 {
		t.Errorf("empty input gave %+v and %d null runs", plan, len(runs.calls))
	}
}

func TestFeaturePrepareStopsWhenCancelled(t *testing.T) {
	t.Parallel()
	mod := prepareModule(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runs := &nullRuns{mod: mod}
	if _, err := schemata.Prepare(ctx, buildConfig(mod, t.TempDir()), streamCandidates(t, mod).in, runs.run); !errors.Is(err, context.Canceled) {
		t.Errorf("Prepare on a cancelled context: err = %v, want context.Canceled", err)
	}
}

// TestFeaturePrepareStopsLoadingWhenCancelled cancels Prepare while it loads and
// type-checks the fixture's packages and requires it to return the
// context's error within two seconds: the loads must honour the context.
func TestFeaturePrepareStopsLoadingWhenCancelled(t *testing.T) {
	t.Parallel()
	mod := prepareModule(t)
	in := streamCandidates(t, mod).in
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	runs := &nullRuns{mod: mod}
	_, err := schemata.Prepare(ctx, buildConfig(mod, t.TempDir()), in, runs.run)
	if el := time.Since(start); !errors.Is(err, context.Canceled) || el > 2*time.Second {
		t.Errorf("Prepare cancelled during its loads: err = %v after %s, want context.Canceled within 2s", err, el)
	}
}

// TestFeaturePrepareLineDirective places a mutant on a line that a line directive
// moves onto another operator of its own file: candidates name physical
// positions, which a line directive does not change, so each mutant is
// placed at its own operator.
func TestFeaturePrepareLineDirective(t *testing.T) {
	t.Parallel()
	src := "package l\n\nfunc Add(a, b int) int { return a + b }\nfunc Mul(a, b int) int { return a * b }\nfunc Sub(a, b int) int { return a /*line l.go:3:35*/- b }\n"
	dir := writeModule(t, map[string][]byte{
		"l/l.go": []byte(src),
		"l/l_test.go": []byte("package l\n\nimport \"testing\"\n\nfunc TestL(t *testing.T) {\n" +
			"\tif Add(2, 3) != 5 || Mul(2, 3) != 6 || Sub(3, 1) != 2 {\n\t\tt.Error(\"wrong\")\n\t}\n}\n"),
	})
	mod := fixtureModule{name: "fixture", root: dir}
	c := streamCandidates(t, mod).filter(func(cand schemata.Candidate, _ string) bool { return cand.Line >= 4 })
	if len(c.in) != 2 {
		t.Fatalf("%d candidates, want Mul's and Sub's", len(c.in))
	}
	runs := &nullRuns{mod: mod}
	plan, err := schemata.Prepare(context.Background(), buildConfig(mod, t.TempDir()), c.in, runs.run)
	if err != nil {
		t.Fatal(err)
	}
	checkAccounting(t, c.in, plan)
	if len(plan.Placed) != 2 {
		t.Errorf("placed %d, netted %v; want both placed", len(plan.Placed), plan.Netted)
	}
	// Mutant 2, Sub's - replaced with +, changes Sub(3, 1) only.
	bin := plan.Build.Binaries["fixture/l"]
	out, err := runTestBinary(t, bin, filepath.Join(dir, "l"), 2)
	if err == nil || !strings.Contains(string(out), "wrong") {
		t.Errorf("Sub's mutant: %v\n%s\nwant the test to fail", err, out)
	}
}
