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
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The modes of the go command stand-in.
const (
	modeWrite   = "write"
	modeNothing = "nothing"
	modeFail    = "fail"
)

// goHelperArg separates the helper mode and the go command arguments from the
// test flags of a helper process.
const goHelperArg = "--go-helper"

// TestFeatureGoBuilderHelperProcess is not a test: it is the go command that the
// goBuilder tests start, a child of the test binary. Its mode is "write"
// (write the -o file with the environment it got), "nothing" (write
// nothing), or "fail" (fail with output). Run as a test, it returns.
func TestFeatureGoBuilderHelperProcess(t *testing.T) {
	t.Helper()
	i := slices.Index(os.Args, goHelperArg)
	if i < 0 {
		return
	}
	mode, args := os.Args[i+1], os.Args[i+2:]
	switch mode {
	case modeWrite:
		o := slices.Index(args, "-o")
		env := fmt.Sprintf("PWD=%s\nGOTMPDIR=%s\nGOCACHE=%s\nARGS=%s\n",
			os.Getenv("PWD"), os.Getenv("GOTMPDIR"), os.Getenv("GOCACHE"), strings.Join(args, " "))
		//nolint:gosec // G703: the -o path is a file of the parent test's temporary directory.
		if err := os.WriteFile(args[o+1], []byte(env), 0o600); err != nil {
			os.Exit(3)
		}
	case modeFail:
		if _, err := os.Stdout.WriteString("./p.go:3:1: undefined: x\n"); err != nil {
			os.Exit(4)
		}
		os.Exit(1)
	}
	os.Exit(0)
}

// helperGo returns the execContext of a goBuilder that starts the helper
// process in mode.
func helperGo(mode string) func(ctx context.Context, name string, args ...string) *exec.Cmd {
	return func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		//nolint:gosec // G204, G702: os.Args[0] is this test binary, the arguments are the test's own values, and no shell runs.
		return exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestFeatureGoBuilderHelperProcess$", "--", goHelperArg, mode}, args...)...)
	}
}

// TestFeatureGoBuilderBuild builds through a stand-in for the go command, and
// checks the command line, the environment, and how each outcome is
// reported.
func TestFeatureGoBuilderBuild(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		mode    string
		tags    string
		cancel  bool
		wantErr error
	}{
		"builds":      {mode: modeWrite, tags: "a,b"},
		"no_binary":   {mode: modeNothing, wantErr: ErrNoTestBinary},
		"fails":       {mode: modeFail},
		"run_is_over": {mode: modeWrite, cancel: true, wantErr: context.Canceled},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, goTmp := t.TempDir(), t.TempDir()
			bin := filepath.Join(t.TempDir(), "p.test")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			g := goBuilder{cache: "/cache", execContext: helperGo(tc.mode)}
			err := g.build(ctx, dir, goTmp, "/o.json", bin, tc.tags, "example.com/p")
			switch {
			case tc.wantErr != nil:
				if !errors.Is(err, tc.wantErr) {
					t.Errorf("build() = %v, want %v", err, tc.wantErr)
				}

				return
			case tc.mode == modeFail:
				if err == nil || !strings.Contains(err.Error(), "undefined: x") {
					t.Errorf("build() = %v, want the error with the output of the go command", err)
				}

				return
			case err != nil:
				t.Fatalf("build() = %v", err)
			}
			got, err := fs.ReadFile(os.DirFS(filepath.Dir(bin)), filepath.Base(bin))
			if err != nil {
				t.Fatal(err)
			}
			want := fmt.Sprintf("PWD=%s\nGOTMPDIR=%s\nGOCACHE=/cache\nARGS=test -c -vet=off -overlay=/o.json -o %s -tags a,b example.com/p\n", dir, goTmp, bin)
			if string(got) != want {
				t.Errorf("the go command got\n%s\nwant\n%s", got, want)
			}
		})
	}
}
