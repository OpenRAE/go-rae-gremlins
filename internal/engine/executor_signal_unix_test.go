//go:build unix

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
	"os/exec"
	"strings"
	"testing"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
)

// signalCase is a go command stand-in script and the result that the
// executor must give for it.
type signalCase struct {
	name       string
	script     string
	wantErr    string
	wantStatus mutator.Status
}

// TestRegressionExecutorSignaledTestRunIsNotKilled runs a go command
// stand-in that gives the result of a test run. A signal that terminated the
// go command, the test binary, or the linker must give a result error and no
// status, never KILLED or NOT VIABLE (issue #253).
func TestRegressionExecutorSignaledTestRunIsNotKilled(t *testing.T) {
	runSignalCases(t, []signalCase{
		{
			name:    "signal terminates the go command",
			script:  "kill -KILL $$",
			wantErr: "go command: signal: killed",
		},
		{
			name:    "signal terminates the test binary",
			script:  `printf 'signal: terminated\nFAIL\tprobe\t0.003s\nFAIL\n'; exit 1`,
			wantErr: "go test output: signal: terminated",
		},
		{
			name:    "signal terminates the linker",
			script:  `printf 'probe.test: /go/pkg/tool/link: signal: killed\nFAIL\tprobe [build failed]\nFAIL\n'; exit 1`,
			wantErr: "go test output: signal: killed",
		},
	})
}

// TestFeatureExecutorFailedTestRunKeepsItsStatus runs the go command stand-in
// with a failed test run that no signal terminated. A failed test stays
// KILLED and a build failure stays NOT VIABLE with the signal check.
func TestFeatureExecutorFailedTestRunKeepsItsStatus(t *testing.T) {
	runSignalCases(t, []signalCase{
		{
			name:       "failed test",
			script:     `printf -- '--- FAIL: TestF (0.00s)\nFAIL\nFAIL\tprobe\t0.003s\nFAIL\n'; exit 1`,
			wantStatus: mutator.Killed,
		},
		{
			name:       "build failure",
			script:     `printf '# probe\n./p.go:3:1: syntax error\nFAIL\tprobe [build failed]\nFAIL\n'; exit 1`,
			wantStatus: mutator.NotViable,
		},
	})
}

// runSignalCases runs one executor for each case with its go command
// stand-in and checks the result.
func runSignalCases(t *testing.T, testCases []signalCase) {
	t.Helper()
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			viperSet(map[string]any{configuration.UnleashDryRunKey: false})
			defer viperReset()
			goCommand := func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
				//nolint:gosec // G204: the script is a constant of the test table, not an outside input.
				return exec.CommandContext(ctx, "/bin/sh", "-c", tc.script)
			}
			mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ConditionalsBoundary, pkg: expectedModule}

			got := runExecutorOnce(t, newWdDealerStub(t), goCommand, mut)

			checkSignalResult(t, tc, got.Err, mut)
		})
	}
}

// checkSignalResult checks the result error and the mutant of tc.
func checkSignalResult(t *testing.T, tc signalCase, err error, mut *mutantStub) {
	t.Helper()
	if tc.wantErr == "" {
		if err != nil {
			t.Fatalf("result error = %v, want nil", err)
		}
		if mut.status != tc.wantStatus {
			t.Errorf("mutant status = %v, want %v", mut.status, tc.wantStatus)
		}

		return
	}
	if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
		t.Errorf("result error = %v, want an error that names %q", err, tc.wantErr)
	}
	checkFailedMutant(t, mut, true, true)
}
