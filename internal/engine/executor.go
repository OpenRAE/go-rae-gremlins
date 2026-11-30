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

package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/coverage"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine/workdir"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine/workerpool"
	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
	"github.com/OpenRAE/go-rae-gremlins/internal/log"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
	"github.com/OpenRAE/go-rae-gremlins/internal/process"
)

// ExecutorDealer is the initializer for new workerpool.Executor.
type ExecutorDealer interface {
	// NewExecutor returns the workerpool.Executor of mut. The executor sends
	// one ExecutorResult to outCh and calls wg.Done when it completes.
	NewExecutor(mut mutator.Mutator, outCh chan<- ExecutorResult, wg *sync.WaitGroup) workerpool.Executor
}

// ExecutorResult is the outcome of one workerpool.Executor. Each executor
// sends exactly one result. Err is not nil when the executor could not
// produce a valid status for Mutant.
type ExecutorResult struct {
	Mutant mutator.Mutator
	Err    error
}

// MutantExecutorDealer is a ExecutorDealer for the initialisation of a mutantExecutor.
//
// By default, it sets uses exec.Command to perform the tests on the source
// code. This can be overridden, for example in tests.
//
// The apply and rollback functions are wrappers around the TokenMutator apply and
// rollback. These can be overridden with nop functions in tests. Not an
// ideal setup. In the future we can think of a better way to handle this.
type MutantExecutorDealer struct {
	wdDealer    workdir.Dealer
	execContext execContext
	timeouts    *timeoutPlan
	// schemaTimeouts is the timeout plan of the test runs of the schema
	// build. Its samples are runs of a prebuilt binary, without the build
	// time of a go test run.
	schemaTimeouts *timeoutPlan
	overlays       *overlayCache
	// prepare makes the schema build: schemata.Prepare, or nil for it.
	prepare         schemataPrepareFunc
	selection       selection
	mod             gomodule.GoModule
	buildTags       string
	buildCache      string
	memory          memoryPlan
	dryRun          bool
	integrationMode bool
	schemata        bool
	testCPU         int
}

// ExecutorDealerOption is the defining option for the initialisation of a ExecutorDealer.
type ExecutorDealerOption func(j MutantExecutorDealer) MutantExecutorDealer

// WithExecContext overrides the default exec.Command with a custom executor.
func WithExecContext(c execContext) ExecutorDealerOption {
	return func(m MutantExecutorDealer) MutantExecutorDealer {
		m.execContext = c

		return m
	}
}

// NewExecutorDealer initialises a MutantExecutorDealer. The elapsed time
// and the peak memory of baseline, the coverage run, give the fallback
// timeout and the memory limit of each mutant test run. Outside integration
// mode, the timeout of a package adapts to its passing test runs. Each mutant
// test run uses buildCache, an absolute path, as its Go build cache. It
// returns an error when it cannot find the memory budget.
func NewExecutorDealer(
	mod gomodule.GoModule, wdd workdir.Dealer, buildCache string, baseline coverage.Result,
	opts ...ExecutorDealerOption,
) (*MutantExecutorDealer, error) {
	buildTags := configuration.Get[string](configuration.UnleashTagsKey)
	dryRun := configuration.Get[bool](configuration.UnleashDryRunKey)
	integrationMode := configuration.Get[bool](configuration.UnleashIntegrationMode)
	testCPU := configuration.Get[int](configuration.UnleashTestCPUKey)
	minTimeout, err := configuration.ParseDuration(configuration.Get[string](configuration.UnleashTimeoutMinKey))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", configuration.UnleashTimeoutMinKey, err)
	}
	coefficient := configuration.Get[int](configuration.UnleashTimeoutCoefficientKey)
	margin := configuration.Get[int](configuration.UnleashTimeoutSafetyMarginKey)
	timeouts := newTimeoutPlan(baseline.Elapsed, minTimeout, coefficient, margin, !integrationMode)

	// Integration mode runs the complete test suite for each mutant, so it
	// halves the CPUs of each test run, as the worker pool halves the workers.
	if integrationMode && testCPU > 1 {
		testCPU /= 2
	}

	memory, err := newMemoryPlan(baseline.Peak, process.AvailableMemory)
	if err != nil {
		return nil, err
	}
	log.Infof("Memory limit of each test run: %d MiB, for %d test runs at a time\n", memory.limit>>20, cap(memory.slots))
	log.Infof("%s\n", timeouts)

	jd := MutantExecutorDealer{
		mod:             mod,
		wdDealer:        wdd,
		buildTags:       buildTags,
		buildCache:      buildCache,
		dryRun:          dryRun,
		integrationMode: integrationMode,
		testCPU:         testCPU,
		memory:          memory,
		timeouts:        timeouts,
		schemaTimeouts:  newTimeoutPlan(baseline.Elapsed, minTimeout, coefficient, margin, true),
		overlays:        newOverlayCache(),
		schemata:        configuration.Get[bool](configuration.UnleashSchemataKey),
		execContext:     exec.CommandContext,
	}

	for _, opt := range opts {
		jd = opt(jd)
	}

	return &jd, nil
}

// NewExecutor returns a new workerpool.Executor for the given mutator.Mutator.
// It gets an output channel of ExecutorResult and a sync.WaitGroup. The
// executor sends one result to the channel, and the wait group will be done
// when the executor is complete.
func (m MutantExecutorDealer) NewExecutor(
	mut mutator.Mutator, outCh chan<- ExecutorResult, wg *sync.WaitGroup,
) workerpool.Executor {
	mj := mutantExecutor{
		mutant:          mut,
		outCh:           outCh,
		wg:              wg,
		wdDealer:        m.wdDealer,
		module:          m.mod,
		dryRun:          m.dryRun,
		integrationMode: m.integrationMode,
		buildTags:       m.buildTags,
		buildCache:      m.buildCache,
		execContext:     m.execContext,
		testCPU:         m.testCPU,
		memory:          m.memory,
		timeouts:        m.timeouts,
		selection:       m.selection,
	}

	return &mj
}

type execContext = func(ctx context.Context, name string, args ...string) *exec.Cmd

type mutantExecutor struct {
	mutant          mutator.Mutator
	wdDealer        workdir.Dealer
	outCh           chan<- ExecutorResult
	wg              *sync.WaitGroup
	execContext     execContext
	timeouts        *timeoutPlan
	selection       selection
	module          gomodule.GoModule
	buildTags       string
	buildCache      string
	memory          memoryPlan
	dryRun          bool
	integrationMode bool
	testCPU         int
}

// Start is the implementation of the workerpool.Executor definition and is the
// method responsible for performing the actual mutation testing.
// The executor runs on its mutator.Mutator.
// If it is RUNNABLE, and it is not in dry-run mode, it will apply the mutation,
// run the tests and mark the TokenMutator as either KILLED or LIVED depending
// on the result. If the tests pass, it means the TokenMutator survived, so it
// will be LIVED, if the tests fail, the TokenMutator will be KILLED.
// The timeout of the test is managed outside the run of the test, using
// a context with timeout. This is done because the Go test command doesn't
// make it easy to distinguish failures from timeouts.
// Start sends one ExecutorResult for the mutant, unless ctx is done. A failure
// to get the working directory, apply the mutation, run the tests, or restore
// the source is sent as the result error. When ctx is done, the executor stops
// its test run, rolls back the mutation, and does not report the mutant.
func (m *mutantExecutor) Start(ctx context.Context, w *workerpool.Worker) {
	defer m.wg.Done()
	if ctx.Err() != nil {
		return
	}
	workerName := fmt.Sprintf("%s-%d", w.Name, w.ID)
	err := m.execute(ctx, workerName)
	if ctx.Err() != nil {
		return
	}
	m.outCh <- ExecutorResult{Mutant: m.mutant, Err: err}
}

// execute applies the mutation, runs the tests, and restores the source as
// one operation. When the apply or the restoration fails, the source in the
// worker directory is unknown, so execute discards that directory. The next
// executor of the worker then gets a new copy of the module. When ctx is done,
// execute does not set the mutant status.
func (m *mutantExecutor) execute(ctx context.Context, workerName string) error {
	rootDir, err := m.wdDealer.Get(workerName)
	if err != nil {
		return fmt.Errorf("get working directory for worker %s: %w", workerName, err)
	}

	workingDir := filepath.Join(rootDir, m.module.CallingDir)
	m.mutant.SetWorkdir(workingDir)

	if m.mutant.Status() != mutator.Runnable || m.dryRun {
		return nil
	}

	if err := m.mutant.Apply(); err != nil {
		return m.discard(workerName, fmt.Errorf("apply mutation at %s: %w", m.mutant.Position(), err))
	}

	status, runErr := m.runTests(ctx, rootDir)
	if runErr != nil {
		runErr = fmt.Errorf("run tests of mutation at %s: %w", m.mutant.Position(), runErr)
	}

	if err := m.mutant.Rollback(); err != nil {
		restoreErr := fmt.Errorf("restore mutation at %s: %w", m.mutant.Position(), err)

		return m.discard(workerName, errors.Join(runErr, restoreErr))
	}

	if runErr != nil {
		return runErr
	}

	if ctx.Err() == nil {
		m.mutant.SetStatus(status)
	}

	return nil
}

// discard removes the working directory of workerName and returns cause
// joined with any discard error.
func (m *mutantExecutor) discard(workerName string, cause error) error {
	if err := m.wdDealer.Discard(workerName); err != nil {
		return errors.Join(cause, fmt.Errorf("discard working directory of worker %s: %w", workerName, err))
	}

	return cause
}

// runTests waits for a free slot of the memory budget, runs the tests of the
// mutant, and classifies the mutant status from the result. The test run of
// the mutant is its package, or with test selection and cross-package testing
// the packages and tests that selection gives. The timeout of the run is
// selected and starts when the slot is free. The elapsed time of a LIVED test
// run is a timeout sample of the run. A test run that passes its memory limit
// is MEMORY ERROR. A mutant whose package does not compile must be NOT
// VIABLE, not KILLED: the test suite never ran, so it has no opinion on the
// mutation. go test exits 1 for both a build failure and a genuine assertion
// failure, so the exit code alone cannot distinguish them; the
// classification reads the compiler's own "[build failed]"/"[setup failed]"
// markers from the output instead.
// An error not caused by the test run itself (for example a missing `go`
// executable) is returned as an error rather than folded into a status, so
// an infrastructure failure is never reported as a passing mutant. A test
// run that a signal from outside Gremlins terminated is such an error: the
// tests gave no result, so the run is not KILLED and not NOT VIABLE.
func (m *mutantExecutor) runTests(ctx context.Context, rootDir string) (mutator.Status, error) {
	release, err := m.memory.reserve(ctx)
	if err != nil {
		return 0, err
	}
	defer release()

	run, key := m.testRun()
	m.mutant.SetTestsRun(run.names)
	timeout := m.timeouts.timeout(key)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := m.execContext(ctx, "go", m.getTestArgs(run, timeout)...)
	cmd.Dir = m.mutant.Workdir()
	if run.fromRoot {
		cmd.Dir = rootDir
	}
	// exec.Cmd uses the last value of a duplicate variable, so GOTMPDIR and
	// GOCACHE replace the values in the environment of Gremlins.
	cmd.Env = append(cmd.Env, os.Environ()...)
	cmd.Env = append(cmd.Env, fmt.Sprintf("GOTMPDIR=%s", m.wdDealer.WorkDir()), "GOCACHE="+m.buildCache)

	markers := newMarkerWriter(buildFailureMarkers)
	signals := &signalWriter{}
	output := io.MultiWriter(markers, signals)
	cmd.Stdout = output
	cmd.Stderr = output

	start := time.Now()
	usage, err := process.RunBounded(cmd, m.memory.limit)
	elapsed := time.Since(start)

	if usage.OverLimit {
		return mutator.MemoryError, nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return mutator.TimedOut, nil
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		status, err := getTestFailedStatus(exitErr, markers, signals)
		if err != nil {
			return 0, fmt.Errorf("failed to run tests for %s: %w", key, err)
		}

		return status, nil
	}

	if err != nil {
		return 0, fmt.Errorf("failed to run tests for %s: %w", key, err)
	}
	m.timeouts.record(key, elapsed)

	return mutator.Lived, nil
}

// testRun returns the test run of the mutant and its timeout key. Integration
// mode runs ./... from the module root, with the package of the mutant as
// the key. A run whose command line is too long also runs ./... from the
// module root, with the same tests.
func (m *mutantExecutor) testRun() (testRun, string) {
	pkg := m.mutant.Pkg()
	if m.integrationMode {
		return testRun{pkgs: []string{"./..."}, fromRoot: true}, pkg
	}
	run := m.fit(m.selection.plan(m.mutant))

	return run, run.key()
}

// fit returns run, or the same tests of ./... from the module root when the
// command line of run is longer than maxCommandLine.
func (m *mutantExecutor) fit(run testRun) testRun {
	if commandLength(m.getTestArgs(run, maxTimeout)) > maxCommandLine {
		return testRun{pkgs: []string{"./..."}, tests: run.tests, names: run.names, fromRoot: true}
	}

	return run
}

// commandLength returns the length of the go command line with args.
func commandLength(args []string) int {
	n := len("go")
	for _, a := range args {
		n += 1 + len(a)
	}

	return n
}

// getTestArgs returns the go test arguments of run with timeout. Outside
// integration mode, -count=1 makes go test run the tests and not report a
// cached result, so the elapsed time is a true timeout sample. go test reports
// a finding of its vet checks as a build failure. A mutant that vet flags is
// valid Go, so -vet=off lets the tests and not vet give its status. A run of
// more than one package tests one package at a time, which keeps it within
// the memory limit of one mutant.
func (m *mutantExecutor) getTestArgs(run testRun, timeout time.Duration) []string {
	args := []string{"test"}
	if m.buildTags != "" {
		args = append(args, "-tags", m.buildTags)
	}
	// Here we add some seconds to the timeout to be sure it's gremlins that catches the test
	// timeout and not the test itself. The timeout on the test prevents the test.* processes
	// from hanging forever.
	args = append(args, "-timeout", (testTimeoutGrace + timeout).String())
	args = append(args, "-failfast", "-vet=off")

	if m.testCPU != 0 {
		args = append(args, "-cpu", fmt.Sprintf("%d", m.testCPU))
	}

	if run.fromRoot || len(run.pkgs) > 1 {
		args = append(args, "-p", "1")
	}
	if !m.integrationMode {
		args = append(args, "-count=1")
	}
	if p := run.pattern(); p != "" {
		args = append(args, "-run", p)
	}

	return append(args, run.pkgs...)
}

// buildFailureMarkers are the markers cmd/go prints in place of a test's
// PASS/FAIL line when the package under test, or one of its dependencies,
// did not build or initialize.
var buildFailureMarkers = [][]byte{
	[]byte("[build failed]"),
	[]byte("[setup failed]"),
}

// getTestFailedStatus classifies a failed test run from the exit status of
// the go command and from its output. A signal that terminated the go
// command, or that the output shows for the test binary, the compiler, or
// the linker, gives errSignaled. The signal check comes before the build
// failure markers, because go test gives a terminated compiler or linker as
// a build failure.
func getTestFailedStatus(
	exitErr *exec.ExitError, markers *markerWriter, signals *signalWriter,
) (mutator.Status, error) {
	if !exitErr.Exited() {
		return 0, fmt.Errorf("%w: go command: %w", errSignaled, exitErr)
	}
	if status := signals.signaled(); status != "" {
		return 0, fmt.Errorf("%w: go test output: %s", errSignaled, status)
	}
	if markers.found() {
		return mutator.NotViable, nil
	}

	return mutator.Killed, nil
}
