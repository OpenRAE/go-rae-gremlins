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
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/tools/go/packages"

	"github.com/OpenRAE/go-rae-gremlins/internal/log"
)

// Candidate is one mutant to place in the schema build.
type Candidate struct {
	Edit Edit
	// File is the absolute path of the file of the mutant.
	File string
	// Pkg is the import path of the package of the mutant.
	Pkg string
	// Line and Column are the physical position of the operator of the
	// mutant, or of the func keyword of an AddReturn mutant. //line
	// directives do not change them.
	Line, Column int
	// Tok is the operator of the mutant, or token.FUNC for an AddReturn
	// mutant.
	Tok token.Token
}

// Placed is a candidate compiled into the schema build: its test binary
// runs it when MutantEnv is ID.
type Placed struct {
	Index int
	ID    int
}

// Netted is a candidate that the schema build does not run, and why.
type Netted struct {
	Reason string
	Index  int
}

// Plan is how the candidates of a run execute: the schema build, the
// candidates placed in it, and the candidates netted out of it. Placed and
// Netted are in candidate order.
type Plan struct {
	Build  Build
	Placed []Placed
	Netted []Netted
}

// NullRunFunc runs the test binary bin of the package pkg of the build b
// once, with no mutant selected. It runs the binary where a mutant runs, in
// a copy of the module: never in the original module, which Prepare does not
// write to.
type NullRunFunc func(b *Build, pkg, bin string) error

// nullFailed prefixes the reason of a candidate netted by a failing null run.
const nullFailed = "null-mutant run failed: "

// Prepare places the candidates in one schema build of the module.
//
// The candidates get the ids 1..N in their order. The candidates of one
// package at one operator, or at one function, form one Site. Each package
// is loaded with cfg.Tags and rewritten, and each package with a placed site
// has its test binary built as BuildAll builds it. A package with no test
// files has none, and is no failure. Each binary then runs once without a
// mutant through nullRun, and once more if that fails.
//
// A candidate is netted when it maps to no site in the loaded source, when
// the rewrite drops its site, when its package's rewritten files cannot be
// written, or when the build or the second null run of its package fails.
// Every candidate ends in exactly one of Placed and Netted. Prepare writes
// nothing outside cfg.WorkDir. The error is the context's, when it ends
// first.
func Prepare(ctx context.Context, cfg BuildConfig, candidates []Candidate, nullRun NullRunFunc) (Plan, error) {
	return prepare(ctx, cfg, candidates, nullRun, prepareDeps{
		load:    loadPackages,
		rewrite: RewritePackage,
		build:   goBuilder{cache: cfg.BuildCache}.build,
	})
}

// loadFunc loads the packages that the patterns name, under modRoot:
// loadPackages's signature.
type loadFunc func(ctx context.Context, modRoot, tags string, patterns []string) ([]*packages.Package, error)

// rewriteFunc rewrites the sites of one loaded package: RewritePackage's
// signature.
type rewriteFunc func(ctx context.Context, pkg *packages.Package, sites []Site, tags string) (map[string][]byte, []Site, []SiteError)

// prepareDeps are the steps of Prepare that run the go command: the seams
// the tests replace them through.
type prepareDeps struct {
	load    loadFunc
	rewrite rewriteFunc
	build   buildFunc
}

// prepare is Prepare with its go command steps done by deps.
func prepare(ctx context.Context, cfg BuildConfig, candidates []Candidate, nullRun NullRunFunc, deps prepareDeps) (Plan, error) {
	if err := ctx.Err(); err != nil {
		return Plan{}, err
	}
	if len(candidates) == 0 {
		return Plan{}, nil
	}
	p := &preparer{root: cfg.ModRoot, cands: candidates, reasons: make([]string, len(candidates)), deps: deps}
	rewritten, placedPkgs := p.rewrite(ctx, cfg.Tags)
	// The loads end early when ctx does, netting what they did not finish.
	if err := ctx.Err(); err != nil {
		return Plan{}, err
	}
	var plan Plan
	if len(placedPkgs) > 0 {
		start := time.Now()
		b, errs := buildAll(ctx, cfg, rewritten, placedPkgs, deps.build)
		log.Infof("Schemata: built %d test binaries in %s\n", len(b.Binaries), time.Since(start).Round(time.Millisecond))
		if err := ctx.Err(); err != nil {
			return Plan{}, err
		}
		failed := map[string]string{}
		for pkg, err := range errs {
			failed[pkg] = err.Error()
		}
		if err := p.nullCheck(ctx, &b, failed, nullRun); err != nil {
			return Plan{}, err
		}
		p.netFailed(failed)
		plan.Build = b
	}
	for i, r := range p.reasons {
		if r != "" {
			plan.Netted = append(plan.Netted, Netted{Index: i, Reason: r})

			continue
		}
		plan.Placed = append(plan.Placed, Placed{Index: i, ID: i + 1})
	}

	return plan, nil
}

// preparer holds the netting state of one Prepare: reasons[i] is the reason
// candidate i (id i+1) is netted, "" while it is placed.
type preparer struct {
	deps    prepareDeps
	root    string
	cands   []Candidate
	reasons []string
	// pkgOf is the import path of the loaded package of each candidate.
	pkgOf []string
}

func (p *preparer) net(i int, reason string) {
	if p.reasons[i] == "" {
		p.reasons[i] = reason
	}
}

// rewrite loads the candidates' packages and rewrites each, netting what it
// cannot place. It returns the rewritten files by import path and the
// import paths of the packages with a placed site, in candidate order.
func (p *preparer) rewrite(ctx context.Context, tags string) (map[string]map[string][]byte, []string) {
	p.pkgOf = make([]string, len(p.cands))
	dirs := make([]string, len(p.cands))
	var patterns []string
	for i, c := range p.cands {
		dirs[i] = filepath.Dir(filepath.Clean(c.File))
		// A directory outside the module root cannot be loaded as one of its
		// packages; its candidates alone are netted.
		pattern, ok := loadPattern(p.root, dirs[i])
		if !ok {
			p.net(i, fmt.Sprintf("schemata: %s is not under the module root %s", dirs[i], p.root))

			continue
		}
		patterns = append(patterns, pattern)
	}
	pkgs, err := p.deps.load(ctx, p.root, tags, patterns)
	if err != nil {
		for i := range p.cands {
			p.net(i, err.Error())
		}

		return nil, nil
	}

	byDir := map[string]*packages.Package{}
	for _, lp := range pkgs {
		if lp.Dir != "" {
			byDir[filepath.Clean(lp.Dir)] = lp
		}
	}
	var order []*packages.Package
	groups := map[*packages.Package][]int{}
	for i, c := range p.cands {
		if p.reasons[i] != "" {
			continue
		}
		lp := byDir[dirs[i]]
		switch {
		case lp == nil:
			p.net(i, "schemata: no package loaded from "+dirs[i])
		case lp.PkgPath != c.Pkg:
			p.net(i, fmt.Sprintf("schemata: package %s loads as %s", c.Pkg, lp.PkgPath))
		case len(lp.Errors) > 0:
			p.net(i, fmt.Sprintf("schemata: load %s: %v", lp.PkgPath, lp.Errors[0]))
		default:
			if _, ok := groups[lp]; !ok {
				order = append(order, lp)
			}
			groups[lp] = append(groups[lp], i)
			p.pkgOf[i] = lp.PkgPath
		}
	}

	rewritten := map[string]map[string][]byte{}
	var placedPkgs []string
	for _, lp := range order {
		sites := p.sites(lp, groups[lp])
		files, placed, dropped := p.deps.rewrite(ctx, lp, sites, tags)
		for _, d := range dropped {
			for _, mu := range d.Site.Muts {
				p.net(mu.ID-1, d.Err.Error())
			}
		}
		if len(placed) > 0 {
			rewritten[lp.PkgPath] = files
			placedPkgs = append(placedPkgs, lp.PkgPath)
		}
	}

	return rewritten, placedPkgs
}

// tokenKey is where a site's token sits, by physical position.
type tokenKey struct {
	file         string
	line, column int
}

// siteNodes returns the node and the token of each operator, and of each
// function declaration with a body, of the files, by physical position.
func siteNodes(fset *token.FileSet, files []*ast.File) map[tokenKey]Site {
	nodes := map[tokenKey]Site{}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			var pos token.Pos
			var tok token.Token
			switch n := n.(type) {
			case *ast.BinaryExpr:
				pos, tok = n.OpPos, n.Op
			case *ast.UnaryExpr:
				pos, tok = n.OpPos, n.Op
			case *ast.IncDecStmt:
				pos, tok = n.TokPos, n.Tok
			case *ast.AssignStmt:
				pos, tok = n.TokPos, n.Tok
			case *ast.BranchStmt:
				pos, tok = n.TokPos, n.Tok
			case *ast.FuncDecl:
				if n.Body == nil {
					return true
				}
				pos, tok = n.Pos(), token.FUNC
			default:
				return true
			}
			at := fset.PositionFor(pos, false)
			nodes[tokenKey{filepath.Clean(at.Filename), at.Line, at.Column}] = Site{Node: n, Tok: tok}

			return true
		})
	}

	return nodes
}

// sites maps the candidates idx of lp to the sites of its syntax, one Site
// per token, in candidate order; a candidate at no site of its token is
// netted.
func (p *preparer) sites(lp *packages.Package, idx []int) []Site {
	nodes := siteNodes(lp.Fset, lp.Syntax)
	var sites []Site
	at := map[tokenKey]int{}
	for _, i := range idx {
		c := p.cands[i]
		k := tokenKey{filepath.Clean(c.File), c.Line, c.Column}
		n, ok := nodes[k]
		if !ok || n.Tok != c.Tok {
			p.net(i, fmt.Sprintf("schemata: no %s site at %s:%d:%d in the loaded source", c.Tok, k.file, k.line, k.column))

			continue
		}
		mu := Mutant{ID: i + 1, Edit: c.Edit}
		if s, ok := at[k]; ok {
			sites[s].Muts = append(sites[s].Muts, mu)

			continue
		}
		at[k] = len(sites)
		n.Muts = []Mutant{mu}
		sites = append(sites, n)
	}

	return sites
}

// nullCheck runs every built binary once with no mutant selected, and once
// more on failure; a second failure marks the package failed.
func (p *preparer) nullCheck(ctx context.Context, b *Build, failed map[string]string, nullRun NullRunFunc) error {
	for _, pkg := range slices.Sorted(maps.Keys(b.Binaries)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		bin := b.Binaries[pkg]
		if nullRun(b, pkg, bin) == nil {
			continue
		}
		if err := nullRun(b, pkg, bin); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			failed[pkg] = nullFailed + firstLine(err)
		}
	}

	return nil
}

// netFailed nets every still-placed candidate whose package failed.
// BuildAll records a failure to write a package's rewritten files under
// that package too, and then no binary compiles its mutants in.
func (p *preparer) netFailed(failed map[string]string) {
	for i := range p.cands {
		if r, ok := failed[p.pkgOf[i]]; ok && p.reasons[i] == "" {
			p.net(i, r)
		}
	}
}

// loadPattern is the go/packages pattern, relative to modRoot, of the
// package in directory dir, or false when dir is not under modRoot.
func loadPattern(modRoot, dir string) (string, bool) {
	rel, err := filepath.Rel(modRoot, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}

	return "./" + filepath.ToSlash(rel), true
}

// loadPackages loads the packages the patterns name, under modRoot, with
// what RewritePackage needs, under ctx.
func loadPackages(ctx context.Context, modRoot, tags string, patterns []string) ([]*packages.Package, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	slices.Sort(patterns)
	patterns = slices.Compact(patterns)
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes |
			packages.NeedTypesInfo | packages.NeedTypesSizes | packages.NeedModule | packages.NeedDeps | packages.NeedImports,
		Context: ctx,
		Dir:     modRoot,
	}
	if tags != "" {
		cfg.BuildFlags = []string{"-tags", tags}
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, fmt.Errorf("schemata: load packages: %w", err)
	}

	return pkgs, nil
}

// firstLine is the first non-empty line of err's message.
func firstLine(err error) string {
	for _, l := range strings.Split(err.Error(), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}

	return "no output"
}
