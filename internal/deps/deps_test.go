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

package deps_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/OpenRAE/go-rae-gremlins/internal/deps"
)

// recordEnv names the file where the fake go command writes its arguments,
// its directory, and its GOCACHE.
const recordEnv = "GREMLINS_DEPS_RECORD"

type record struct {
	Dir     string   `json:"dir"`
	Cache   string   `json:"cache"`
	Args    []string `json:"args"`
	Command string   `json:"command"`
}

func fakeGo(helper, recordPath string) func(ctx context.Context, name string, args ...string) *exec.Cmd {
	return func(ctx context.Context, name string, args ...string) *exec.Cmd {
		cs := append([]string{"-test.run=^" + helper + "$", "--", name}, args...)
		// #nosec G204 G702 - the test runs its own binary as the fake go command
		cmd := exec.CommandContext(ctx, os.Args[0], cs...)
		cmd.Env = []string{"GO_TEST_PROCESS=1", "GORACE=atexit_sleep_ms=0", recordEnv + "=" + recordPath}

		return cmd
	}
}

// TestFeatureNewListsTheWholeModule proves that New lists every package of
// the module from the module root, whatever directory the run mutates (issue
// #249). A dependent package outside the mutated directory is then found. It
// also checks the build tags and the build cache of the run.
func TestFeatureNewListsTheWholeModule(t *testing.T) {
	root := t.TempDir()
	recordPath := filepath.Join(t.TempDir(), "record.json")
	cfg := deps.Config{Root: root, BuildCache: filepath.Join(root, "cache"), Tags: "a,b"}

	g, err := deps.NewWithCmd(t.Context(), fakeGo("TestFeatureDepsHelperProcess", recordPath), cfg)
	if err != nil {
		t.Fatalf("NewWithCmd() error = %v, want nil", err)
	}

	data, err := os.ReadFile(recordPath) //nolint:gosec // the test's own temporary file
	if err != nil {
		t.Fatalf("read the record of the fake go command: %v", err)
	}
	var got record
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("decode the record of the fake go command: %v", err)
	}
	// macOS gives a temporary directory through a symbolic link.
	wantDir, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if got.Dir, err = filepath.EvalSymlinks(got.Dir); err != nil {
		t.Fatal(err)
	}
	want := record{
		Command: "go",
		Dir:     wantDir,
		Cache:   cfg.BuildCache,
		Args: []string{"list", "-buildvcs=false", "-tags", "a,b", "-f",
			`{{.ImportPath}}|{{join .Deps ","}}|{{join .TestImports ","}}|{{join .XTestImports ","}}`, "./..."},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("go list command mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"m"}, g.Dependents("m/vm")); diff != "" {
		t.Errorf("Dependents(m/vm) mismatch (-want +got):\n%s", diff)
	}
}

func TestFeatureNewFailsWhenGoListFails(t *testing.T) {
	cfg := deps.Config{Root: t.TempDir(), BuildCache: t.TempDir()}

	_, err := deps.NewWithCmd(t.Context(), fakeGo("TestFeatureDepsHelperProcessFailure", ""), cfg)

	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Errorf("NewWithCmd() error = %v, want an *exec.ExitError", err)
	}
}

func TestFeatureNewStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cfg := deps.Config{Root: t.TempDir(), BuildCache: t.TempDir()}

	if _, err := deps.NewWithCmd(ctx, fakeGo("TestFeatureDepsHelperProcess", ""), cfg); err == nil {
		t.Error("NewWithCmd(cancelled context) error = nil, want an error")
	}
}

func TestFeatureDepsHelperProcess(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]

			break
		}
	}
	if path := os.Getenv(recordEnv); path != "" {
		dir, err := os.Getwd()
		if err != nil {
			os.Exit(3) // skipcq: RVV-A0003
		}
		data, err := json.Marshal(record{Command: args[0], Args: args[1:], Dir: dir, Cache: os.Getenv("GOCACHE")})
		if err != nil {
			os.Exit(3) // skipcq: RVV-A0003
		}
		// #nosec G703 - the path comes from the environment that the test gave this process
		if err := os.WriteFile(path, data, 0o600); err != nil {
			os.Exit(3) // skipcq: RVV-A0003
		}
	}
	if _, err := io.WriteString(os.Stdout, "m|m/vm||\nm/vm|||\n"); err != nil {
		os.Exit(3) // skipcq: RVV-A0003
	}
	os.Exit(0) // skipcq: RVV-A0003
}

func TestFeatureDepsHelperProcessFailure(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	if _, err := io.WriteString(os.Stderr, "go: cannot load packages\n"); err != nil {
		os.Exit(3) // skipcq: RVV-A0003
	}
	os.Exit(1) // skipcq: RVV-A0003
}
