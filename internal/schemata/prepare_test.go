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
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

const prepareMod = "example.com/prepare"

// fixtureModule is a fixture module: its name and its absolute root.
type fixtureModule struct {
	name, root string
}

// prepareModule is the prepare fixture.
func prepareModule(t *testing.T) fixtureModule {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("testdata", "prepare"))
	if err != nil {
		t.Fatal(err)
	}

	return fixtureModule{name: prepareMod, root: root}
}

// candidates are the candidates of a fixture module, with the mutation type
// of each, by index.
type candidates struct {
	in  []schemata.Candidate
	mts []string
}

// streamCandidates finds the candidates of every non-test file of mod, as
// the engine's walk does, in walk order: each operator with its fixture
// mutation types, at its physical position.
func streamCandidates(t *testing.T, mod fixtureModule) candidates {
	t.Helper()
	var out candidates
	err := fs.WalkDir(os.DirFS(mod.root), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".go" || strings.HasSuffix(p, "_test.go") {
			return err
		}
		file := filepath.Join(mod.root, filepath.FromSlash(p))
		src, err := os.ReadFile(file) //nolint:gosec // G304: a fixture file
		if err != nil {
			return err
		}
		set := token.NewFileSet()
		f, err := parser.ParseFile(set, file, src, parser.ParseComments)
		if err != nil {
			return err
		}
		pkg := mod.name
		if dir := path.Dir(p); dir != "." {
			pkg += "/" + dir
		}
		ast.Inspect(f, func(n ast.Node) bool {
			mts, tok, pos, unary, ok := fixtureTypes(n)
			if !ok {
				return true
			}
			at := set.PositionFor(pos, false)
			for _, mt := range mts {
				edit, _ := fixtureEdit(mt, tok, unary)
				out.in = append(out.in, schemata.Candidate{
					Edit: edit, File: file, Pkg: pkg, Line: at.Line, Column: at.Column, Tok: tok,
				})
				out.mts = append(out.mts, mt.String())
			}

			return true
		})

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return out
}

// filter returns the candidates that keep accepts.
func (c candidates) filter(keep func(schemata.Candidate, string) bool) candidates {
	var out candidates
	for i, cand := range c.in {
		if keep(cand, c.mts[i]) {
			out.in = append(out.in, cand)
			out.mts = append(out.mts, c.mts[i])
		}
	}

	return out
}

// buildConfig returns the build configuration of mod in workDir.
func buildConfig(mod fixtureModule, workDir string) schemata.BuildConfig {
	return cfgFor(mod.root, workDir, "", 2*time.Minute)
}

// realNullRun runs bin in pkgDir without GREMLINS_MUTANT, and fails with its
// output.
func realNullRun(bin, pkgDir string) error {
	cmd := exec.CommandContext(context.Background(), bin, "-test.count=1")
	cmd.Dir = pkgDir
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GREMLINS_MUTANT=") })
	out, err := cmd.CombinedOutput()
	if err != nil {
		return errors.Join(err, errors.New(string(out)))
	}

	return nil
}

// nullRuns records the null runs Prepare makes, runs each in the package's
// directory of the fixture module, and fails them on demand.
type nullRuns struct {
	calls map[string]int // by package
	// builds is the build each binary's null run was handed.
	builds map[string]*schemata.Build
	fail   func(pkg string, call int) error
	mod    fixtureModule
	mu     sync.Mutex
}

func (n *nullRuns) run(b *schemata.Build, pkg, bin string) error {
	n.mu.Lock()
	if n.calls == nil {
		n.calls = map[string]int{}
		n.builds = map[string]*schemata.Build{}
	}
	n.calls[pkg]++
	call := n.calls[pkg]
	n.builds[bin] = b
	n.mu.Unlock()
	if n.fail != nil {
		if err := n.fail(pkg, call); err != nil {
			return err
		}
	}
	rel := strings.TrimPrefix(strings.TrimPrefix(pkg, n.mod.name), "/")

	return realNullRun(bin, filepath.Join(n.mod.root, filepath.FromSlash(rel)))
}

// checkAccounting asserts every candidate is in exactly one of placed and
// netted, that placed ids are the 1-based candidate positions, and that
// every netted candidate has a reason.
func checkAccounting(t *testing.T, in []schemata.Candidate, plan schemata.Plan) {
	t.Helper()
	seen := map[int]bool{}
	for _, p := range plan.Placed {
		if seen[p.Index] {
			t.Errorf("candidate %d accounted twice", p.Index)
		}
		seen[p.Index] = true
		if p.ID != p.Index+1 {
			t.Errorf("candidate %d: id %d, want %d", p.Index, p.ID, p.Index+1)
		}
	}
	for _, n := range plan.Netted {
		if seen[n.Index] {
			t.Errorf("candidate %d accounted twice", n.Index)
		}
		seen[n.Index] = true
		if n.Reason == "" {
			t.Errorf("candidate %d netted without a reason", n.Index)
		}
	}
	if len(plan.Placed)+len(plan.Netted) != len(in) {
		t.Errorf("placed %d + netted %d != %d candidates", len(plan.Placed), len(plan.Netted), len(in))
	}
	for i := range in {
		if !seen[i] {
			t.Errorf("candidate %d is neither placed nor netted", i)
		}
	}
}

// planByPkg is a plan's mutation types, and netted reasons, by package.
type planByPkg struct {
	placed, netted, reasons map[string][]string
}

func byPkg(c candidates, plan schemata.Plan) planByPkg {
	g := planByPkg{placed: map[string][]string{}, netted: map[string][]string{}, reasons: map[string][]string{}}
	for _, p := range plan.Placed {
		pkg := c.in[p.Index].Pkg
		g.placed[pkg] = append(g.placed[pkg], c.mts[p.Index])
	}
	for _, n := range plan.Netted {
		pkg := c.in[n.Index].Pkg
		g.netted[pkg] = append(g.netted[pkg], c.mts[n.Index])
		g.reasons[pkg] = append(g.reasons[pkg], n.Reason)
	}

	return g
}

// checkBesideRewrittenFails requires the binary of pkg, b's, to fail in a
// directory holding b's rewritten source, where the helper file sits beside
// it: the fixture's original-source check is then not vacuous.
func checkBesideRewrittenFails(t *testing.T, mod fixtureModule, plan schemata.Plan, pkg string) {
	t.Helper()
	dst := t.TempDir()
	for _, dir := range []string{filepath.Join(mod.root, "b"), filepath.Join(plan.Build.Src, "b")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			data, err := os.ReadFile(filepath.Join(dir, e.Name())) //nolint:gosec // G304: a fixture or build file
			if err == nil {
				err = os.WriteFile(filepath.Join(dst, e.Name()), data, 0o600) //nolint:gosec // G703: a test temp dir
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := realNullRun(plan.Build.Binaries[pkg], dst); err == nil {
		t.Error("b's binary passes beside the rewritten source: the original-source check proves nothing")
	}
}
