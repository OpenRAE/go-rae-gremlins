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

package engine_test

import (
	"context"
	"errors"
	"go/token"
	"io/fs"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/coverage"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine/workdir"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine/workerpool"
	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
)

var viperMutex sync.RWMutex

var (
	errApplyStub    = errors.New("apply stub error")
	errRollbackStub = errors.New("rollback stub error")
)

// goModFile is the name of the module file of a test module.
const goModFile = "go.mod"

func init() {
	viperMutex.Lock()
	viperReset()
}

func viperSet(set map[string]any) {
	viperMutex.Lock()
	for k, v := range set {
		configuration.Set(k, v)
	}
}

func viperReset() {
	configuration.Reset()
	for _, mt := range mutator.Types {
		configuration.Set(configuration.MutantTypeEnabledKey(mt), true)
	}
	viperMutex.Unlock()
}

// readFixture returns the content of the fixture file at the package-relative
// path and fails the test when the fixture is missing or cannot be read.
func readFixture(t *testing.T, fixture string) []byte {
	t.Helper()
	src, err := fs.ReadFile(os.DirFS("."), fixture)
	if err != nil {
		t.Fatalf("read fixture %q: %v", fixture, err)
	}

	return src
}

// loadFixture reads fixture into a virtual file system.
func loadFixture(t *testing.T, fixture, fromPackage string) (fstest.MapFS, gomodule.GoModule) {
	t.Helper()
	mapFS := fstest.MapFS{
		filenameFromFixture(fixture): {Data: readFixture(t, fixture)},
	}

	return mapFS, gomodule.GoModule{
		Name:       expectedModule,
		Root:       ".",
		CallingDir: fromPackage,
	}
}

func filenameFromFixture(fix string) string {
	// Strip testdata/ so the virtual path isn't excluded by Engine.Run's testdata exclusion.
	virtual := strings.TrimPrefix(fix, "testdata/")

	return strings.ReplaceAll(virtual, "_go", ".go")
}

type dealerStub struct {
	t         *testing.T
	fnGet     func(idf string) (string, error)
	discarded []string
}

func newWdDealerStub(t *testing.T) *dealerStub {
	t.Helper()

	return &dealerStub{t: t, fnGet: func(_ string) (string, error) {
		return t.TempDir(), nil
	}}
}

func (d *dealerStub) Get(idf string) (string, error) {
	return d.fnGet(idf)
}

func (d *dealerStub) Discard(idf string) error {
	d.discarded = append(d.discarded, idf)

	return nil
}

func (*dealerStub) Clean() {}

func (*dealerStub) WorkDir() string { return "/tmp" }

type executorDealerStub struct {
	errFor     func(mut mutator.Mutator) error
	gotMutants []mutator.Mutator
}

func newJobDealerStub(t *testing.T) *executorDealerStub {
	t.Helper()

	return &executorDealerStub{}
}

func (j *executorDealerStub) NewExecutor(
	mut mutator.Mutator, outCh chan<- engine.ExecutorResult, wg *sync.WaitGroup,
) workerpool.Executor {
	j.gotMutants = append(j.gotMutants, mut)
	var err error
	if j.errFor != nil {
		err = j.errFor(mut)
	}

	return &executorStub{
		mut:   mut,
		err:   err,
		outCh: outCh,
		wg:    wg,
	}
}

type executorStub struct {
	mut   mutator.Mutator
	err   error
	outCh chan<- engine.ExecutorResult
	wg    *sync.WaitGroup
}

func (j *executorStub) Start(_ context.Context, _ *workerpool.Worker) {
	j.outCh <- engine.ExecutorResult{Mutant: j.mut, Err: j.err}
	j.wg.Done()
}

type mutantStub struct {
	worDir         string
	pkg            string
	position       token.Position
	status         mutator.Status
	mutType        mutator.Type
	applyCalled    bool
	rollbackCalled bool
	covering       []coverage.TestID
	testsRun       []string

	hasApplyError    bool
	hasRollbackError bool
}

func (m *mutantStub) Type() mutator.Type {
	return m.mutType
}

func (m *mutantStub) SetType(mt mutator.Type) {
	m.mutType = mt
}

func (m *mutantStub) Status() mutator.Status {
	return m.status
}

func (m *mutantStub) SetStatus(s mutator.Status) {
	m.status = s
}

func (m *mutantStub) Position() token.Position {
	return m.position
}

func (m *mutantStub) EndPosition() token.Position {
	return m.position
}

func (*mutantStub) Pos() token.Pos {
	panic("not used in test")
}

func (m *mutantStub) Pkg() string {
	return m.pkg
}

func (m *mutantStub) SetWorkdir(w string) {
	m.worDir = w
}

func (m *mutantStub) Workdir() string {
	return m.worDir
}

func (m *mutantStub) Apply() error {
	m.applyCalled = true
	if m.hasApplyError {
		return errApplyStub
	}

	return nil
}

func (m *mutantStub) Rollback() error {
	m.rollbackCalled = true
	if m.hasRollbackError {
		return errRollbackStub
	}

	return nil
}

func (*mutantStub) OrigSnippet() []byte {
	return nil
}

func (*mutantStub) MutatedSnippet() []byte {
	return nil
}

func (*mutantStub) Source() mutator.Source {
	return mutator.Source{}
}

func (*mutantStub) EquivalentReason() string {
	return ""
}

func (m *mutantStub) CoveringTests() []coverage.TestID {
	return m.covering
}

func (m *mutantStub) TestsRun() []string {
	return m.testsRun
}

func (m *mutantStub) SetTestsRun(tests []string) {
	m.testsRun = tests
}

// blockingDealerStub creates executors that hold their worker until the run
// context is done, and then report nothing.
type blockingDealerStub struct {
	created atomic.Int32
}

func (j *blockingDealerStub) NewExecutor(
	_ mutator.Mutator, _ chan<- engine.ExecutorResult, wg *sync.WaitGroup,
) workerpool.Executor {
	j.created.Add(1)

	return &blockingExecutorStub{wg: wg}
}

type blockingExecutorStub struct {
	wg *sync.WaitGroup
}

func (j *blockingExecutorStub) Start(ctx context.Context, _ *workerpool.Worker) {
	<-ctx.Done()
	j.wg.Done()
}

// newExecutorDealer returns the executor dealer of mod for a coverage run
// that took elapsed, with no measured peak memory. Its test runs use the
// build cache of the go command, so a test that runs the real toolchain
// gets a cache that works.
func newExecutorDealer(
	t *testing.T, mod gomodule.GoModule, wdd workdir.Dealer, elapsed time.Duration, opts ...engine.ExecutorDealerOption,
) *engine.MutantExecutorDealer {
	t.Helper()

	return newExecutorDealerWithCache(t, mod, wdd, goBuildCache(t), elapsed, opts...)
}

// newExecutorDealerWithCache returns the executor dealer of mod with the
// build cache buildCache, for a coverage run that took elapsed, with no
// measured peak memory.
func newExecutorDealerWithCache(
	t *testing.T, mod gomodule.GoModule, wdd workdir.Dealer, buildCache string, elapsed time.Duration,
	opts ...engine.ExecutorDealerOption,
) *engine.MutantExecutorDealer {
	t.Helper()
	dealer, err := engine.NewExecutorDealer(mod, wdd, buildCache, coverage.Result{Elapsed: elapsed}, opts...)
	if err != nil {
		t.Fatalf("NewExecutorDealer() = %v, want nil", err)
	}

	return dealer
}
