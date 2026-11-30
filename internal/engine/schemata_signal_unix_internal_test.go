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

package engine

import (
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"

	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
)

// TestRegressionRunBinarySignaledRunIsNotKilled runs a test binary stand-in
// on the schemata path. A signal that terminated the test binary must give
// errSignaled and no status, never KILLED (issue #253). A failed test stays
// KILLED and a passed test stays LIVED.
func TestRegressionRunBinarySignaledRunIsNotKilled(t *testing.T) {
	testCases := []struct {
		name       string
		script     string
		wantErr    error
		wantStatus mutator.Status
	}{
		{name: "SIGKILL", script: "kill -KILL $$", wantErr: errSignaled},
		{name: "SIGTERM", script: "kill -TERM $$", wantErr: errSignaled},
		{name: "failed test", script: "exit 1", wantStatus: mutator.Killed},
		{name: "passed test", script: "exit 0", wantStatus: mutator.Lived},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			d := MutantExecutorDealer{
				execContext: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
					//nolint:gosec // G204: the script is a constant of the test table, not an outside input.
					return exec.CommandContext(ctx, "/bin/sh", "-c", tc.script)
				},
				schemaTimeouts: newTimeoutPlan(10*time.Second, 0, 5, 0, true),
				memory:         memoryPlan{slots: make(chan struct{}, 1)},
			}

			got, err := d.runBinary(context.Background(), modulePath, "m.test", t.TempDir(), nil, nil)

			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("runBinary() error = %v, want %v", err, tc.wantErr)
			}
			if got != tc.wantStatus {
				t.Errorf("runBinary() status = %v, want %v", got, tc.wantStatus)
			}
		})
	}
}
