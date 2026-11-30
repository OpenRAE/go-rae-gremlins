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

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OpenRAE/go-rae-gremlins/internal/engine/workerpool"
	"github.com/OpenRAE/go-rae-gremlins/internal/log"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
	"github.com/OpenRAE/go-rae-gremlins/internal/process"
	"github.com/OpenRAE/go-rae-gremlins/internal/report"
	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// SchemataKeepEnv names the environment variable that keeps the schema build
// of a run. Set to a directory, the run copies into it, before its work
// directory is removed, every test binary (bin/), every rewritten or added
// source file (src/, relative to the module root) and index.json, which maps
// each placed mutant's id to its position, type and package, and each package
// to its kept binary. A kept binary runs a mutant in its package's directory
// with GREMLINS_MUTANT=<id>.
const SchemataKeepEnv = "GREMLINS_SCHEMATA_KEEP"

const (
	// schemataBuildID is the work directory dealer identifier of the
	// module copy that the schema build builds in.
	schemataBuildID = "schemata-build"
	// schemataNullID is the work directory dealer identifier of the module
	// copy that the null runs run in.
	schemataNullID = "schemata-null"
	// nullRunOutputLimit bounds the output of a null run that its error
	// keeps. The first lines say what failed.
	nullRunOutputLimit = 64 << 10
)

// schemataPrepareFunc makes the schema build of the candidates:
// schemata.Prepare's signature, and the seam the tests replace it through.
type schemataPrepareFunc func(ctx context.Context, cfg schemata.BuildConfig, candidates []schemata.Candidate,
	nullRun schemata.NullRunFunc) (schemata.Plan, error)

// schemataSkipReason returns why the run does not use schemata, or "" when it
// does: schemata is off, the run is a dry run, which runs no mutant, the run
// is in integration mode, where each mutant runs the tests of the whole
// module, or the run tests the dependent packages of each mutant.
func (m MutantExecutorDealer) schemataSkipReason() string {
	switch {
	case !m.schemata:
		return "off"
	case m.dryRun:
		return "a dry run"
	case m.integrationMode:
		return "integration mode"
	case m.selection.dependents != nil:
		// The schema build has a test binary for each package of a placed
		// mutant only, and a dependent package needs the mutant in its own
		// binary.
		return "cross-package testing"
	}

	return ""
}

// executeSchemata is executeTests with schemata. The schema build needs all
// the mutants, so it collects the stream first. The runnable mutants that
// the build places run with its test binaries, and every other mutant runs
// with the executor of NewExecutor, as without schemata. When ctx is done
// before the mutants run, it reports none and returns the error of ctx.
func (mu *Engine) executeSchemata(ctx context.Context, stop context.CancelFunc, d *MutantExecutorDealer) (report.Results, error) {
	all, ok := collect(ctx, mu.mutantStream)
	if !ok {
		return report.Results{}, ctx.Err()
	}
	placed, build, err := mu.prepareSchemata(ctx, d, all)
	if err != nil {
		// Only the end of the run ends the preparation: no mutant ran, so
		// the run reports none.
		return report.Results{}, err
	}

	return mu.execute(ctx, stop, feed(all), func(mut mutator.Mutator, outCh chan<- ExecutorResult, wg *sync.WaitGroup) workerpool.Executor {
		if p, ok := placed[mut]; ok {
			return d.newSchemaExecutor(p.mutant, p.id, build, outCh, wg)
		}

		return d.NewExecutor(mut, outCh, wg)
	})
}

// placedMutant is a mutant that the schema build places, and its id there.
type placedMutant struct {
	mutant *mutant
	id     int
}

// collect takes every mutant of stream until it closes. It returns false,
// without the rest, when ctx is done first.
func collect(ctx context.Context, stream <-chan mutator.Mutator) ([]mutator.Mutator, bool) {
	var all []mutator.Mutator
	for {
		select {
		case <-ctx.Done():
			return nil, false
		case m, ok := <-stream:
			if !ok {
				return all, true
			}
			all = append(all, m)
		}
	}
}

// feed returns a closed channel that holds muts, in order.
func feed(muts []mutator.Mutator) <-chan mutator.Mutator {
	ch := make(chan mutator.Mutator, len(muts))
	for _, m := range muts {
		ch <- m
	}
	close(ch)

	return ch
}

// prepareSchemata builds the schema build of the runnable mutants of all.
// It returns each placed mutant with its id, and the build. A mutant that the
// build does not place runs with go test: a failure to prepare the build is
// logged, and then no mutant is placed. The error is the context's, when it
// ends first.
func (mu *Engine) prepareSchemata(ctx context.Context, d *MutantExecutorDealer, all []mutator.Mutator) (map[mutator.Mutator]placedMutant, *schemata.Build, error) {
	root, err := schemata.RealDir(mu.module.Root)
	if err != nil {
		log.Errorf("Schemata: no real module root, so all mutants run with go test: %v\n", err)

		return nil, nil, nil
	}
	callingDir := filepath.Join(root, mu.module.CallingDir)
	var cands []schemata.Candidate
	var muts []*mutant
	perMutant := 0
	for _, m := range all {
		if m.Status() != mutator.Runnable {
			continue
		}
		mt, ok := m.(*mutant)
		var c schemata.Candidate
		if ok {
			c, ok = mt.candidate(callingDir)
		}
		if !ok {
			perMutant++

			continue
		}
		cands = append(cands, c)
		muts = append(muts, mt)
	}
	if len(cands) == 0 {
		return nil, nil, nil
	}

	cfg, err := d.schemataBuildConfig(root)
	if err != nil {
		log.Errorf("Schemata: %v, so all mutants run with go test\n", err)

		return nil, nil, nil
	}
	prepare := d.prepare
	if prepare == nil {
		prepare = schemata.Prepare
	}
	plan, err := prepare(ctx, cfg, cands, d.schemataNullRun(ctx))
	if err != nil {
		return nil, nil, err
	}
	placed := make(map[mutator.Mutator]placedMutant, len(plan.Placed))
	for _, p := range plan.Placed {
		placed[muts[p.Index]] = placedMutant{mutant: muts[p.Index], id: p.ID}
	}
	for _, n := range plan.Netted {
		m := muts[n.Index]
		log.Infof("Schemata: %s at %s runs with go test: %s\n", m.Type(), m.Position(), shortReason(n.Reason))
	}
	log.Infof("Schemata: %d mutants placed in the schema build, %d run with go test\n",
		len(plan.Placed), len(plan.Netted)+perMutant)
	if dir := os.Getenv(SchemataKeepEnv); dir != "" {
		if err := keepSchemata(dir, &plan.Build, plan.Placed, muts); err != nil {
			log.Errorf("Schemata: cannot keep the build in %s: %v\n", dir, err)
		} else {
			log.Infof("Schemata: build kept in %s\n", dir)
		}
	}

	return placed, &plan.Build, nil
}

// schemataBuildConfig returns the build configuration of the module at the
// absolute root. The build gets the fallback timeout of a test run: the
// coverage run built and ran the test binaries of all the packages in its
// baseline time.
func (m MutantExecutorDealer) schemataBuildConfig(root string) (schemata.BuildConfig, error) {
	copyDir, err := m.wdDealer.Get(schemataBuildID)
	if err != nil {
		return schemata.BuildConfig{}, fmt.Errorf("copy the module for the schema build: %w", err)
	}
	workDir, err := os.MkdirTemp(m.wdDealer.WorkDir(), "schemata-*")
	if err != nil {
		return schemata.BuildConfig{}, fmt.Errorf("make the schema build directory: %w", err)
	}

	return schemata.BuildConfig{
		ModRoot:    root,
		CopyDir:    copyDir,
		WorkDir:    workDir,
		Tags:       m.buildTags,
		BuildCache: m.buildCache,
		Timeout:    m.timeouts.fallback,
	}, nil
}

// shortReasonLimit bounds, in bytes, the reason that the log line of a mutant
// that runs with go test carries: a build failure's reason holds the
// compiler's whole output.
const shortReasonLimit = 200

// shortReason is the first line of reason, cut to at most shortReasonLimit
// bytes without splitting a character.
func shortReason(reason string) string {
	short, _, _ := strings.Cut(reason, "\n")
	if len(short) <= shortReasonLimit {
		return short
	}

	return strings.ToValidUTF8(short[:shortReasonLimit], "")
}

// packageDir returns the directory of the package pkg of the module in the
// module copy at root. It returns false when pkg is not a package of the
// module.
func (m MutantExecutorDealer) packageDir(root, pkg string) (string, bool) {
	if pkg == m.mod.Name {
		return root, true
	}
	rel, ok := strings.CutPrefix(pkg, m.mod.Name+"/")
	if !ok || rel == "" || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", false
	}

	return filepath.Join(root, filepath.FromSlash(rel)), true
}

// schemaEnv returns the environment of a test binary of build b with the
// overlay of the module copy that it runs in: the environment of Gremlins
// with the GOTMPDIR and the GOCACHE of a go test run of a mutant, and the
// overlay in GOFLAGS, so that a test that runs the go command builds the
// source of the binary. id is the active mutant, or 0 for none. exec.Cmd
// uses the last value of a duplicate variable.
func (m MutantExecutorDealer) schemaEnv(overlay string, id int) []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, schemata.MutantEnv+"=")
	})
	env = append(env,
		"GOTMPDIR="+m.wdDealer.WorkDir(),
		"GOCACHE="+m.buildCache,
		"GOFLAGS="+strings.TrimSpace(os.Getenv("GOFLAGS")+" -overlay="+overlay),
	)
	if id != 0 {
		env = append(env, schemata.MutantEnv+"="+strconv.Itoa(id))
	}

	return env
}

// testBinaryArgs returns the arguments of a test binary for a test run with
// timeout: the flags that go test gives the binary of a mutant run, in their
// -test. form. go test always adds -test.paniconexit0, so a test that calls
// os.Exit(0) fails.
func (m MutantExecutorDealer) testBinaryArgs(timeout time.Duration) []string {
	args := []string{
		"-test.timeout=" + (testTimeoutGrace + timeout).String(),
		"-test.failfast",
		"-test.paniconexit0",
	}
	if m.testCPU != 0 {
		args = append(args, "-test.cpu="+strconv.Itoa(m.testCPU))
	}

	return args
}

// runBinary waits for a free slot of the memory budget and runs the test
// binary bin in dir with env, within the timeout of pkg in the schema
// timeout plan. It classifies the result as runTests classifies a go test
// run: a run that passes its memory limit is MEMORY ERROR, a run that passes
// its timeout is TIMED OUT, a failed run is KILLED, and a passed run is
// LIVED, whose elapsed time is a timeout sample of pkg. A prebuilt binary
// cannot fail to build. An error not caused by the test run itself is
// returned as an error. A run that a signal from outside Gremlins terminated
// is such an error: the tests gave no result. extra adds arguments to the
// binary, such as the -test.run pattern of test selection. A selected run is
// a part of the test suite of pkg, so the timeout of pkg also bounds it.
func (m MutantExecutorDealer) runBinary(
	ctx context.Context, pkg, bin, dir string, env []string, out *headWriter, extra ...string,
) (mutator.Status, error) {
	release, err := m.memory.reserve(ctx)
	if err != nil {
		return 0, err
	}
	defer release()

	timeout := m.schemaTimeouts.timeout(pkg)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := m.execContext(ctx, bin, append(m.testBinaryArgs(timeout), extra...)...)
	cmd.Dir = dir
	// With an Env, exec.Cmd does not set PWD. A test that runs the go
	// command passes its directory on to it.
	cmd.Env = append(slices.Clone(env), "PWD="+dir)
	if out != nil {
		cmd.Stdout = out
		cmd.Stderr = out
	}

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
		if !exitErr.Exited() {
			return 0, fmt.Errorf("failed to run the test binary of %s: %w: %w", pkg, errSignaled, exitErr)
		}

		return mutator.Killed, nil
	}
	if err != nil {
		return 0, fmt.Errorf("failed to run the test binary of %s: %w", pkg, err)
	}
	m.schemaTimeouts.record(pkg, elapsed)

	return mutator.Lived, nil
}

// schemataNullRun returns the null run of Prepare. It runs a test binary
// with no mutant in the directory of its package in a copy of the module,
// never in the module itself, where a test that writes into its directory
// would leave files. A passed null run is a timeout sample of the package.
func (m MutantExecutorDealer) schemataNullRun(ctx context.Context) schemata.NullRunFunc {
	return func(b *schemata.Build, pkg, bin string) error {
		root, err := m.wdDealer.Get(schemataNullID)
		if err == nil {
			root, err = schemata.RealDir(root)
		}
		if err != nil {
			return fmt.Errorf("copy the module for the null runs: %w", err)
		}
		dir, ok := m.packageDir(root, pkg)
		if !ok {
			return fmt.Errorf("%s is not a package of module %s", pkg, m.mod.Name)
		}
		overlay, err := m.overlays.get(b, root, m.wdDealer.WorkDir())
		if err != nil {
			return err
		}
		out := &headWriter{limit: nullRunOutputLimit}
		status, err := m.runBinary(ctx, pkg, bin, dir, m.schemaEnv(overlay, 0), out)
		switch {
		case err != nil:
			return err
		case status != mutator.Lived:
			return fmt.Errorf("%s: the tests of %s without a mutant: %s\n%s", filepath.Base(bin), pkg, status, out.String())
		}

		return nil
	}
}

// newSchemaExecutor returns the executor of mut, whose id in the schema
// build b is id.
func (m MutantExecutorDealer) newSchemaExecutor(mut *mutant, id int, b *schemata.Build,
	outCh chan<- ExecutorResult, wg *sync.WaitGroup,
) workerpool.Executor {
	return &schemaExecutor{dealer: m, mutant: mut, id: id, build: b, outCh: outCh, wg: wg}
}

// schemaExecutor runs one placed mutant with the test binary of its package
// in the schema build. It does not change the module copy of its worker,
// which keeps the original source: the binary runs in it, so a test that
// reads source files or test data sees what it sees on the go test path.
type schemaExecutor struct {
	mutant *mutant
	build  *schemata.Build
	outCh  chan<- ExecutorResult
	wg     *sync.WaitGroup
	dealer MutantExecutorDealer
	id     int
}

// Start is the implementation of workerpool.Executor. It sends one
// ExecutorResult for the mutant, unless ctx is done, as mutantExecutor.Start
// does.
func (s *schemaExecutor) Start(ctx context.Context, w *workerpool.Worker) {
	defer s.wg.Done()
	if ctx.Err() != nil {
		return
	}
	err := s.execute(ctx, fmt.Sprintf("%s-%d", w.Name, w.ID))
	if ctx.Err() != nil {
		return
	}
	s.outCh <- ExecutorResult{Mutant: s.mutant, Err: err}
}

// execute takes the snippets of the mutant, runs its test binary, and sets
// its status. A package without test files passes, as go test passes it.
// When ctx is done, execute does not set the status.
func (s *schemaExecutor) execute(ctx context.Context, workerName string) error {
	d := s.dealer
	rootDir, err := d.wdDealer.Get(workerName)
	if err != nil {
		return fmt.Errorf("get working directory for worker %s: %w", workerName, err)
	}
	s.mutant.SetWorkdir(filepath.Join(rootDir, d.mod.CallingDir))
	if s.mutant.Status() != mutator.Runnable {
		return nil
	}
	if err := s.mutant.takeSnippets(); err != nil {
		return fmt.Errorf("take the snippets of mutation at %s: %w", s.mutant.Position(), err)
	}

	status, err := s.run(ctx, rootDir)
	if err != nil {
		return fmt.Errorf("run tests of mutation at %s: %w", s.mutant.Position(), err)
	}
	if ctx.Err() == nil {
		s.mutant.SetStatus(status)
	}

	return nil
}

// run runs the test binary of the package of the mutant, with the mutant
// active, in the directory of the file of the mutant in the module copy at
// rootDir: the directory where go test runs the binary. With test selection,
// the binary runs only the covering tests of the mutant.
func (s *schemaExecutor) run(ctx context.Context, rootDir string) (mutator.Status, error) {
	d := s.dealer
	pkg := s.mutant.Pkg()
	if s.build.NoTests[pkg] {
		return mutator.Lived, nil
	}
	bin, ok := s.build.Binaries[pkg]
	if !ok {
		return 0, fmt.Errorf("no schema test binary of %s", pkg)
	}
	root, err := schemata.RealDir(rootDir)
	if err != nil {
		return 0, err
	}
	dir := filepath.Join(root, d.mod.CallingDir, filepath.FromSlash(s.mutant.fileDir()))
	overlay, err := d.overlays.get(s.build, root, d.wdDealer.WorkDir())
	if err != nil {
		return 0, err
	}

	var extra []string
	if run := d.selection.plan(s.mutant); run.pattern() != "" {
		s.mutant.SetTestsRun(run.names)
		extra = append(extra, "-test.run="+run.pattern())
	}

	return d.runBinary(ctx, pkg, bin, dir, d.schemaEnv(overlay, s.id), nil, extra...)
}

// overlayCache holds, for each schema build and module copy, the overlay
// file that lays the rewritten files of the build over the files of the
// copy. A test that runs the go command then builds the source that the
// binary was built from.
type overlayCache struct {
	files map[overlayKey]string
	mu    sync.Mutex
}

type overlayKey struct {
	build *schemata.Build
	root  string
}

func newOverlayCache() *overlayCache {
	return &overlayCache{files: map[overlayKey]string{}}
}

// get returns the overlay file of build for the module copy at root. It
// writes the file into tmpDir the first time.
func (c *overlayCache) get(build *schemata.Build, root, tmpDir string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := overlayKey{build: build, root: root}
	if p, ok := c.files[key]; ok {
		return p, nil
	}
	p, err := writeOverlayFile(build, root, tmpDir)
	if err != nil {
		return "", err
	}
	c.files[key] = p

	return p, nil
}

// writeOverlayFile writes into tmpDir the overlay file that lays each file of
// build.Rewritten, under root and under build.Dir, over the same file, and
// returns its absolute path. build.Dir is in it because the binaries were
// built there: runtime.Caller in a test names a file of build.Dir, and a test
// that runs the go command from that directory must build the rewrite.
func writeOverlayFile(build *schemata.Build, root, tmpDir string) (string, error) {
	replace := make(map[string]string, 2*len(build.Rewritten))
	for _, rel := range build.Rewritten {
		replace[filepath.Join(root, rel)] = filepath.Join(build.Src, rel)
		replace[filepath.Join(build.Dir, rel)] = filepath.Join(build.Src, rel)
	}
	data, err := json.Marshal(struct{ Replace map[string]string }{replace})
	if err != nil {
		return "", fmt.Errorf("overlay: %w", err)
	}
	f, err := os.CreateTemp(tmpDir, "schemata-overlay-*.json")
	if err != nil {
		return "", fmt.Errorf("overlay: %w", err)
	}
	p := f.Name()
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		p, err = filepath.Abs(p)
	}
	if err != nil {
		return "", fmt.Errorf("overlay: %w", err)
	}
	// GOFLAGS is split on spaces and has no quoting.
	if strings.ContainsAny(p, " \t\n") {
		return "", fmt.Errorf("overlay path %q has white space and cannot go in GOFLAGS", p)
	}

	return p, nil
}

// headWriter keeps the first limit bytes written to it. os/exec writes
// Stdout and Stderr from one goroutine when they are the same writer.
type headWriter struct {
	buf   []byte
	limit int
}

func (w *headWriter) Write(p []byte) (int, error) {
	if room := w.limit - len(w.buf); room > 0 {
		w.buf = append(w.buf, p[:min(room, len(p))]...)
	}

	return len(p), nil
}

func (w *headWriter) String() string {
	return string(w.buf)
}

// keptIndex is the index.json of a kept schema build.
type keptIndex struct {
	Binaries map[string]string `json:"binaries"`
	Source   string            `json:"source"`
	Mutants  []keptMutant      `json:"mutants"`
}

type keptMutant struct {
	Position string `json:"position"`
	Type     string `json:"type"`
	Package  string `json:"package"`
	ID       int    `json:"id"`
}

// keepSchemata copies build into dir, as SchemataKeepEnv describes. muts are
// the candidates of the build, which placed indexes. An os.Root confines each
// read to the build and each write to dir.
func keepSchemata(dir string, b *schemata.Build, placed []schemata.Placed, muts []*mutant) (err error) {
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	//nolint:gosec // G703: SchemataKeepEnv is the directory that the operator selects for the kept build; no privilege boundary.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	keep, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, keep.Close()) }()
	idx := keptIndex{Binaries: map[string]string{}, Source: filepath.Join(dir, "src")}
	for _, pkg := range slices.Sorted(maps.Keys(b.Binaries)) {
		bin := b.Binaries[pkg]
		dst := filepath.Join("bin", filepath.Base(bin))
		if err := copyInto(keep, filepath.Dir(bin), filepath.Base(bin), dst, 0o700); err != nil {
			return err
		}
		idx.Binaries[pkg] = filepath.Join(dir, dst)
	}
	for _, rel := range b.Rewritten {
		if err := copyInto(keep, b.Src, rel, filepath.Join("src", rel), 0o600); err != nil {
			return err
		}
	}
	for _, p := range placed {
		m := muts[p.Index]
		idx.Mutants = append(idx.Mutants, keptMutant{
			ID: p.ID, Position: m.Position().String(), Type: m.Type().String(), Package: m.Pkg(),
		})
	}
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}

	return keep.WriteFile("index.json", data, 0o600)
}

// copyInto copies the file name of the directory srcDir to the path dst of
// the root dstRoot with mode perm, and makes the directory of dst.
func copyInto(dstRoot *os.Root, srcDir, name, dst string, perm os.FileMode) (err error) {
	src, err := os.OpenRoot(srcDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, src.Close()) }()
	data, err := src.ReadFile(name)
	if err != nil {
		return err
	}
	if err := dstRoot.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}

	return dstRoot.WriteFile(dst, data, perm)
}
