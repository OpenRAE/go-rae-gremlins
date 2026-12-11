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

// Package engine orchestrates mutation testing by discovering, applying, and testing mutations.
package engine

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/OpenRAE/go-rae-gremlins/internal/coverage"
	"github.com/OpenRAE/go-rae-gremlins/internal/diff"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine/workerpool"
	"github.com/OpenRAE/go-rae-gremlins/internal/exclusion"
	"github.com/OpenRAE/go-rae-gremlins/internal/log"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
	"github.com/OpenRAE/go-rae-gremlins/internal/report"
	"github.com/OpenRAE/go-rae-gremlins/internal/typeinfo"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
)

// Engine is the "engine" that performs the mutation testing.
//
// It traverses the AST of the project, finds which TokenMutator can be applied and
// performs the actual mutation testing.
type Engine struct {
	fs           fs.FS
	jDealer      ExecutorDealer
	codeData     CodeData
	mutantStream chan mutator.Mutator
	// pkgNames holds the package-level names of each directory that the
	// discovery read, by package name. Only the discovery goroutine uses it.
	pkgNames map[string]map[string]pkgNames
	module   gomodule.GoModule
	logger   report.MutantLogger
	// keepSource keeps the original source of each parsed file for the HTML
	// report. Run sets it from the configuration.
	keepSource bool
}

// CodeData is used to check if the mutant should be executed.
type CodeData struct {
	Cov coverage.Profile
	// Tests is the test map of test selection, or nil without it. The
	// discovery gives each mutant the tests of the map that cover it.
	Tests     TestProfiles
	Diff      diff.Diff
	Exclusion exclusion.Rules
	Targets   Targets
	// Facts are the operand facts of the module. The specs use them to
	// select only the operators whose mutants can build.
	Facts typeinfo.Facts
}

// Option for the Engine initialization.
type Option func(m Engine) Engine

// New instantiates an Engine.
//
// It gets a fs.FS on which to perform the analysis, a CodeData to
// check if the mutants are executable and a sets of Option.
func New(mod gomodule.GoModule, codeData CodeData, jDealer ExecutorDealer, opts ...Option) Engine {
	dirFS := os.DirFS(filepath.Join(mod.Root, mod.CallingDir))
	mut := Engine{
		module:   mod,
		jDealer:  jDealer,
		codeData: codeData,
		fs:       dirFS,
		logger:   report.NewLogger(),
	}
	for _, opt := range opts {
		mut = opt(mut)
	}

	return mut
}

// WithDirFs overrides the fs.FS of the module (mainly used for testing purposes).
func WithDirFs(dirFS fs.FS) Option {
	return func(m Engine) Engine {
		m.fs = dirFS

		return m
	}
}

// Run executes the mutation testing.
//
// It walks the fs.FS provided and checks every .go file which is not a test.
// For each file it gathers the mutants of the registered mutation types.
// A walk, open, or parse failure stops the discovery. When an executor fails,
// Run stops the discovery and schedules no new mutants. Run then returns the
// joined errors with the partial results, which the caller must not report as
// success. The results do not contain the failed mutants.
// When ctx is done, Run stops the discovery and the pending tests. Run returns
// only after the discovery and the workers it started have exited.
func (mu *Engine) Run(ctx context.Context) (report.Results, error) {
	runCtx, stop := context.WithCancel(ctx)
	defer stop()

	mu.mutantStream = make(chan mutator.Mutator)
	mu.pkgNames = make(map[string]map[string]pkgNames)
	mu.keepSource = configuration.Get[string](configuration.UnleashHTMLReportKey) != ""
	discoverErr := make(chan error, 1)
	go func() {
		defer close(mu.mutantStream)
		discoverErr <- mu.discover(runCtx)
	}()

	start := time.Now()
	res, execErr := mu.executeTests(runCtx, stop)
	err := <-discoverErr
	res.Elapsed = time.Since(start)
	res.Module = mu.module.Name
	res.SourceDir = filepath.Join(mu.module.Root, mu.module.CallingDir)

	var errs []error
	if err != nil {
		errs = append(errs, fmt.Errorf("discovering mutants: %w", err))
	}
	if execErr != nil {
		errs = append(errs, execErr)
	}

	return res, errors.Join(errs...)
}

// discover walks the module file system and sends the mutants of each Go
// source file to the mutant stream. It returns the first walk, open, or parse
// error. It stops without an error when ctx is done.
func (mu *Engine) discover(ctx context.Context) error {
	return fs.WalkDir(mu.fs, ".", func(walkPath string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return fs.SkipAll
		}
		if err != nil {
			return err
		}
		if d.IsDir() {
			if walkPath != "." && mu.skipDir(walkPath, d.Name()) {
				return fs.SkipDir
			}

			return nil
		}

		isGoCode := filepath.Ext(walkPath) == ".go" && !strings.HasSuffix(walkPath, "_test.go") && !goIgnored(d.Name())
		if !isGoCode || mu.codeData.Exclusion.IsFileExcluded(walkPath) || !mu.codeData.Targets.MatchFile(walkPath) {
			return nil
		}

		return mu.runOnFile(ctx, walkPath)
	})
}

// skipDir reports whether dirPath is a testdata tree, a vendor tree, a tree
// that the go tool ignores, or the root of a nested Go module. None of these
// belong to the module being mutated, so Run must not descend into them.
func (mu *Engine) skipDir(dirPath, name string) bool {
	if name == "testdata" || name == "vendor" || goIgnored(name) {
		return true
	}

	_, err := fs.Stat(mu.fs, path.Join(dirPath, "go.mod"))

	return err == nil
}

// goIgnored reports whether the go tool ignores a file or directory with
// name: it ignores names that start with "." or "_".
func goIgnored(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

// sourceFile is a parsed Go file of the module and the data that decides the
// status of its mutants.
type sourceFile struct {
	*parsedFile
	directives fileDirectives
	pkg        string
	cov        fileCoverage
	tests      testCoverage
}

func (mu *Engine) runOnFile(ctx context.Context, fileName string) error {
	set := token.NewFileSet()
	src, file, err := mu.parseFile(set, fileName)
	if err != nil {
		return err
	}
	names := fileNames(mu.packageNames(path.Dir(fileName), file.Name.Name), file)
	scope := fileScope{facts: mu.fileFacts(set, file, fileName), pkg: names}
	dirs, err := bindDirectives(set, file, src, scope)
	if err != nil {
		return err
	}

	built, err := mu.hostBuilds(fileName)
	if err != nil {
		return err
	}
	sf := &sourceFile{
		parsedFile: &parsedFile{set: set, file: file, name: fileName, text: mu.sourceText(src)},
		directives: dirs,
		pkg:        mu.pkgName(fileName),
		cov:        newFileCoverage(set, file, mu.codeData.Cov, built),
		tests:      newTestCoverage(set, file, mu.codeData.Tests, built),
	}
	// Collect all the mutants of the file before the first one is sent. A
	// running mutant changes the shared AST, so the discovery must not read
	// the AST after that.
	selected := mu.codeData.Targets.selectedDecls(file)
	var mutants []*mutant
	inspectTokens(file, scope, func(n *NodeToken) bool {
		if ctx.Err() != nil {
			return false
		}
		if !selected.includes(n) {
			return true
		}
		mutants = append(mutants, mu.findMutations(sf, n)...)

		return true
	})
	if ctx.Err() != nil {
		return fs.SkipAll
	}
	for _, tm := range mutants {
		select {
		case mu.mutantStream <- tm:
		case <-ctx.Done():
			return fs.SkipAll
		}
	}

	return nil
}

// sourceText returns src when the run keeps the source for the HTML report,
// or nil.
func (mu *Engine) sourceText(src []byte) []byte {
	if !mu.keepSource {
		return nil
	}

	return src
}

// fileFacts returns the operand facts of the parsed file by position.
// fileName is slash-separated and relative to the calling directory, and the
// facts use the name relative to the module root.
func (mu *Engine) fileFacts(set *token.FileSet, file *ast.File, fileName string) operatorFacts {
	byOffset := mu.codeData.Facts.File(path.Join(filepath.ToSlash(mu.module.CallingDir), fileName))
	if len(byOffset) == 0 {
		return nil
	}
	tf := set.File(file.Pos())
	facts := make(operatorFacts, len(byOffset))
	for offset, f := range byOffset {
		if offset >= 0 && offset <= tf.Size() {
			facts[tf.Pos(offset)] = f
		}
	}

	return facts
}

// parseFile reads and parses a Go file of the module file system. It
// returns the source and the parsed file.
func (mu *Engine) parseFile(set *token.FileSet, fileName string) ([]byte, *ast.File, error) {
	f, err := mu.fs.Open(fileName)
	if err != nil {
		return nil, nil, err
	}
	src, err := io.ReadAll(f)
	if err != nil {
		err = fmt.Errorf("read %s: %w", fileName, err)
	}
	if closeErr := f.Close(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("close: %w", closeErr))
	}
	if err != nil {
		return nil, nil, err
	}
	file, err := parser.ParseFile(set, fileName, src, parser.ParseComments)
	if err != nil {
		return nil, nil, err
	}

	return src, file, nil
}

// packageNames returns the package-level names that the Go files of the
// directory dir declare in the package pkg. The go command builds the package
// of dir and its tests from these files. The names also include the names of
// files that the host build excludes, so a name can hide a predeclared
// identifier that only another build shadows. That makes fewer functions
// eligible, never a wrong mutant. packageNames returns nil, which means
// unknown names, when a Go file of dir is not a regular file or cannot be
// read or parsed. It does not read such a file, and it reports no error,
// because discovery does not need the file.
func (mu *Engine) packageNames(dir, pkg string) pkgNames {
	if mu.pkgNames == nil {
		mu.pkgNames = make(map[string]map[string]pkgNames)
	}
	byPkg, ok := mu.pkgNames[dir]
	if !ok {
		byPkg = mu.readPackageNames(dir)
		mu.pkgNames[dir] = byPkg
	}
	if byPkg == nil {
		return nil
	}

	return byPkg[pkg]
}

// readPackageNames returns the package-level names of the Go files of the
// directory dir by package name. It returns nil when a Go file of dir is not
// a regular file or cannot be read or parsed.
func (mu *Engine) readPackageNames(dir string) map[string]pkgNames {
	entries, err := fs.ReadDir(mu.fs, dir)
	if err != nil {
		return nil
	}
	byPkg := make(map[string]pkgNames)
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".go" || goIgnored(e.Name()) {
			continue
		}
		if !e.Type().IsRegular() {
			return nil
		}
		name := path.Join(dir, e.Name())
		src, err := fs.ReadFile(mu.fs, name)
		if err != nil {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
		if err != nil {
			return nil
		}
		names, ok := byPkg[file.Name.Name]
		if !ok {
			names = pkgNames{}
			byPkg[file.Name.Name] = names
		}
		addPackageNames(names, file)
	}

	return byPkg
}

// hostBuilds tells if the host build with the configured build tags includes
// a Go file of the module file system. It applies the file name suffixes and
// the build constraints of the file, as the go command does.
func (mu *Engine) hostBuilds(fileName string) (bool, error) {
	ctx := build.Default
	ctx.BuildTags = strings.FieldsFunc(configuration.Get[string](configuration.UnleashTagsKey), func(r rune) bool {
		return r == ',' || r == ' '
	})
	ctx.JoinPath = path.Join
	ctx.OpenFile = func(name string) (io.ReadCloser, error) { return mu.fs.Open(name) }

	ok, err := ctx.MatchFile(path.Dir(fileName), path.Base(fileName))
	if err != nil {
		return false, fmt.Errorf("matching build constraints: %w", err)
	}

	return ok, nil
}

// findMutations returns the mutants of node with their status, in
// registration order. It does not create the mutants of disabled or ignored
// types.
func (mu *Engine) findMutations(sf *sourceFile, node *NodeToken) []*mutant {
	var mutants []*mutant
	var covering []coverage.TestID
	coveringFound := false
	for mt := range builtins.eligibleTypes(node) {
		if !configuration.IsMutantTypeEnabled(mt) || sf.directives.ignores.ignored(node.TokPos, mt) {
			continue
		}
		tm := builtins.newMutant(sf.parsedFile, sf.pkg, node, mt)
		status := mu.mutationStatus(sf.cov, node)
		if reason, ok := sf.directives.equivalents[equivalentKey{pos: node.TokPos, mt: mt}]; ok {
			tm.SetEquivalentReason(reason)
			if status != mutator.Skipped {
				status = mutator.Equivalent
			}
		}
		tm.SetStatus(status)
		if status == mutator.Runnable {
			if !coveringFound {
				covering, coveringFound = sf.tests.covering(node.coverPos()), true
			}
			tm.covering = covering
		}
		mutants = append(mutants, tm)
	}

	return mutants
}

// pkgName returns the import path of the package that fileName belongs to.
// The package is the directory of the file, relative to the module root. The
// package declaration name does not identify the directory, for example for a
// main package. fileName is slash-separated and relative to the calling
// directory, as fs.WalkDir reports it.
func (mu *Engine) pkgName(fileName string) string {
	dir := path.Join(filepath.ToSlash(mu.module.CallingDir), path.Dir(fileName))
	if dir == "." {
		return mu.module.Name
	}

	return mu.module.Name + "/" + dir
}

// mutationStatus returns the status of a new mutant of node. A mutant whose
// source span is outside the diff, or that no test run can cover, is skipped.
// The diff has physical lines, so //line directives do not change the span.
// Coverage of the coverage position of node then tells if the mutant is
// runnable or not covered.
func (mu *Engine) mutationStatus(cov fileCoverage, node *NodeToken) mutator.Status {
	start, end := node.span()
	pos := node.coverPos()
	switch {
	case !mu.codeData.Diff.IsRangeChanged(cov.set.PositionFor(start, false), cov.set.PositionFor(end, false)) ||
		!cov.isObservable(pos):
		return mutator.Skipped
	case cov.isCovered(pos):
		return mutator.Runnable
	default:
		return mutator.NotCovered
	}
}

// executeTests runs an executor for each mutant of the stream on a worker
// pool. With schemata, it runs the mutants that the schema build places with
// its test binaries (see executeSchemata). It stops the pool when the stream
// ends or ctx is done, and returns after all the started executors have
// reported. When an executor fails, executeTests calls stop, so the discovery
// ends and no new mutant is scheduled. It returns the joined executor errors.
func (mu *Engine) executeTests(ctx context.Context, stop context.CancelFunc) (report.Results, error) {
	if d, ok := mu.jDealer.(*MutantExecutorDealer); ok && d.schemata {
		reason := d.schemataSkipReason()
		if reason == "" {
			return mu.executeSchemata(ctx, stop, d)
		}
		log.Infof("Schemata: not used in %s\n", reason)
	}

	return mu.execute(ctx, stop, mu.mutantStream, mu.jDealer.NewExecutor)
}

// newExecutorFunc returns the executor of a mutant, as
// ExecutorDealer.NewExecutor does.
type newExecutorFunc func(mut mutator.Mutator, outCh chan<- ExecutorResult, wg *sync.WaitGroup) workerpool.Executor

// execute runs the executor of newExecutor for each mutant of stream on a
// worker pool, as executeTests describes.
func (mu *Engine) execute(ctx context.Context, stop context.CancelFunc, stream <-chan mutator.Mutator,
	newExecutor newExecutorFunc,
) (report.Results, error) {
	pool := workerpool.Initialize("mutator")
	pool.Start(ctx)

	var mutants []mutator.Mutator
	var errs []error
	outCh := make(chan ExecutorResult)
	wg := &sync.WaitGroup{}
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer pool.Stop()
		submit(ctx, pool, stream, newExecutor, outCh, wg)
	}()

	go func() {
		wg.Wait()
		close(outCh)
	}()

	for r := range outCh {
		if r.Err != nil {
			errs = append(errs, r.Err)
			stop()

			continue
		}
		mu.logger.Mutant(r.Mutant)
		mutants = append(mutants, r.Mutant)
	}

	if len(errs) > 0 {
		return results(mutants), fmt.Errorf("mutation testing failed: %w", errors.Join(errs...))
	}

	return results(mutants), nil
}

// submit adds the executor of newExecutor to the pool for each mutant of
// stream, until the stream ends or ctx is done.
func submit(ctx context.Context, pool *workerpool.Pool, stream <-chan mutator.Mutator, newExecutor newExecutorFunc,
	outCh chan<- ExecutorResult, wg *sync.WaitGroup,
) {
	for {
		var mut mutator.Mutator
		select {
		case <-ctx.Done():
			return
		case m, ok := <-stream:
			if !ok {
				return
			}
			mut = m
		}
		wg.Add(1)
		if !pool.AppendExecutor(ctx, newExecutor(mut, outCh, wg)) {
			wg.Done()

			return
		}
	}
}

func results(m []mutator.Mutator) report.Results {
	return report.Results{Mutants: m}
}
