//go:build integration && unix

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

package engine_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine/workdir"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine/workerpool"
	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
)

// signalProbe is a module whose test binary terminates itself with SIGKILL
// when Add is mutated, as a kernel OOM kill terminates a test binary. The
// tests never fail.
var signalProbe = map[string]string{
	goModFile:  "module signalprobe\n\ngo 1.25\n",
	"probe.go": "package signalprobe\n\nfunc Add(a, b int) int { return a + b }\n",
	"probe_test.go": `package signalprobe

import (
	"os"
	"syscall"
	"testing"
)

func TestAdd(t *testing.T) {
	if Add(1, 2) != 3 {
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	}
}
`,
}

// TestRegressionRunWithSignaledTestBinaryFails runs the engine with the real
// go toolchain over signalProbe, on the go test path and on the schemata
// path. The terminated test binary must fail the run, and no mutant may be
// KILLED (issue #253).
//
// It is not parallel: it holds the configuration lock and captures the log.
func TestRegressionRunWithSignaledTestBinaryFails(t *testing.T) {
	for _, withSchemata := range []bool{false, true} {
		name := "go test"
		if withSchemata {
			name = "schemata"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, signalProbe)

			run, err := runFixtureModuleErr(t, root, "signalprobe",
				map[string]any{configuration.UnleashSchemataKey: withSchemata})

			if err == nil || !strings.Contains(err.Error(), "signal: killed") {
				t.Errorf("Run() error = %v, want an error that names signal: killed", err)
			}
			for k, s := range run.statuses {
				if s == mutator.Killed {
					t.Errorf("%s: %s, want no KILLED mutant", k, s)
				}
			}
		})
	}
}

// TestRegressionExecutorSignaledLinkerIsNotNotViable runs the test of a
// mutant with the real go toolchain and a -toolexec wrapper that terminates
// the linker with SIGKILL. go test gives the terminated linker as a build
// failure, but the mutant built, so the result must be an error and not NOT
// VIABLE (issue #253).
func TestRegressionExecutorSignaledLinkerIsNotNotViable(t *testing.T) {
	viperSet(map[string]any{configuration.UnleashDryRunKey: false})
	defer viperReset()
	root := t.TempDir()
	writeFiles(t, root, signalProbe)
	wrapper := filepath.Join(t.TempDir(), "killlink.sh")
	script := "#!/bin/sh\ncase \"$1\" in\n*/link) case \"$2\" in -V*) ;; *) kill -KILL $$ ;; esac ;;\nesac\nexec \"$@\"\n"
	//nolint:gosec // G306: the -toolexec wrapper must be executable.
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatalf("write the -toolexec wrapper: %v", err)
	}
	t.Setenv("GOFLAGS", "-toolexec="+wrapper)

	mod := gomodule.GoModule{Name: "signalprobe", Root: root, CallingDir: "."}
	wdDealer := workdir.NewCachedDealer(t.TempDir(), mod.Root)
	defer wdDealer.Clean()
	mjd := newExecutorDealer(t, mod, wdDealer, expectedTimeout)
	mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ArithmeticBase, pkg: "signalprobe"}
	outCh := make(chan engine.ExecutorResult, 1)
	wg := sync.WaitGroup{}
	wg.Add(1)

	mjd.NewExecutor(mut, outCh, &wg).Start(context.Background(), &workerpool.Worker{Name: testWorkerName, ID: 1})
	waitWithin(t, &wg, "executor join")

	got := recvWithin(t, outCh, "executor result")
	if got.Err == nil || !strings.Contains(got.Err.Error(), "signal: killed") {
		t.Errorf("result error = %v, want an error that names signal: killed", got.Err)
	}
	if mut.status != mutator.Runnable {
		t.Errorf("mutant status = %v, want %v", mut.status, mutator.Runnable)
	}
}
