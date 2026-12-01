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

package coverage_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/OpenRAE/go-rae-gremlins/internal/coverage"
	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
)

// suppliedProfile is a profile of the module example.com. The entry of the
// module "pkg" has the name of a module directory, so it must not match it.
const suppliedProfile = "mode: set\n" +
	"example.com/pkg/file1.go:47.2,48.16 2 1\n" +
	"example.com/pkg/file1.go:48.4,49.20 2 0\n" +
	"example.com/file2.go:52.2,53.16 2 1\n" +
	"pkg/file1.go:10.2,11.16 2 1\n"

// TestFeatureCoverageRunReadsSuppliedProfile checks that with a supplied
// profile, Run returns the profile and the supplied measurements, and does
// not run the coverage go test (issue #252). The module download and the
// build-cache preparation still run.
func TestFeatureCoverageRunReadsSuppliedProfile(t *testing.T) {
	testCases := []struct {
		name string
		peak uint64
	}{
		{name: "with peak memory", peak: 300 << 20},
		{name: "without peak memory", peak: 0},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			callerDir := t.TempDir()
			t.Chdir(callerDir)
			writeFile(t, filepath.Join(callerDir, "cover.out"), suppliedProfile)
			mod := gomodule.GoModule{Name: exampleModule, Root: t.TempDir(), CallingDir: "."}
			holder := &commandHolder{}
			supplied := coverage.SuppliedProfile{Path: "cover.out", Elapsed: 2*time.Minute + 42*time.Second, Peak: tc.peak}
			cov := coverage.NewWithCmd(fakeExecCommandSuccess(t, holder), t.TempDir(), testBuildCache, mod,
				coverage.WithProfile(supplied))

			got, err := cov.Run(t.Context())
			if err != nil {
				t.Fatalf("Run() error = %v, want nil", err)
			}

			want := coverage.Result{
				Profile: coverage.Profile{
					"pkg/file1.go": {{StartLine: 47, StartCol: 2, EndLine: 48, EndCol: 16}},
					"file2.go":     {{StartLine: 52, StartCol: 2, EndLine: 53, EndCol: 16}},
				},
				Elapsed: supplied.Elapsed,
				Peak:    tc.peak,
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("Run() result mismatch (-want +got):\n%s", diff)
			}
			wantCommands := []string{goModDownload, "go list -buildvcs=false -export -deps -test ./..."}
			var gotCommands []string
			for _, e := range holder.events {
				gotCommands = append(gotCommands, "go "+strings.Join(e.args, " "))
			}
			if diff := cmp.Diff(wantCommands, gotCommands); diff != "" {
				t.Errorf("Run() commands mismatch (-want +got):\n%s", diff)
			}
			assertCallerDirKept(t, callerDir, holder, mod.Root)
		})
	}
}

// TestFeatureCoverageRunRejectsInvalidSuppliedProfile checks that Run
// rejects a supplied profile that it cannot read or parse before it starts
// a go command. The error names the path and does not show the contents of
// the file.
func TestFeatureCoverageRunRejectsInvalidSuppliedProfile(t *testing.T) {
	const secret = "SECRET-CONTENT"
	testCases := []struct {
		wantErr error
		setup   func(t *testing.T, path string)
		name    string
	}{
		{
			name:    "file does not exist",
			setup:   func(*testing.T, string) {},
			wantErr: fs.ErrNotExist,
		},
		{
			name: "directory",
			setup: func(t *testing.T, path string) {
				t.Helper()
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: coverage.ErrInvalidProfile,
		},
		{
			name: "empty file",
			setup: func(t *testing.T, path string) {
				t.Helper()
				writeFile(t, path, "")
			},
			wantErr: coverage.ErrInvalidProfile,
		},
		{
			name: "no mode line",
			setup: func(t *testing.T, path string) {
				t.Helper()
				writeFile(t, path, secret+"\n")
			},
			wantErr: coverage.ErrInvalidProfile,
		},
		{
			name: "block line not valid",
			setup: func(t *testing.T, path string) {
				t.Helper()
				writeFile(t, path, "mode: set\nexample.com/file.go:"+secret+"\n")
			},
			wantErr: coverage.ErrInvalidProfile,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cover.out")
			tc.setup(t, path)
			mod := gomodule.GoModule{Name: exampleModule, Root: t.TempDir(), CallingDir: "."}
			holder := &commandHolder{}
			supplied := coverage.SuppliedProfile{Path: path, Elapsed: time.Second}
			cov := coverage.NewWithCmd(fakeExecCommandSuccess(t, holder), t.TempDir(), testBuildCache, mod,
				coverage.WithProfile(supplied))

			_, err := cov.Run(t.Context())

			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Run() error = %v, want %v", err, tc.wantErr)
			}
			// An error of the os package has the raw path; Gremlins quotes it.
			if !strings.Contains(err.Error(), path) && !strings.Contains(err.Error(), strconv.Quote(path)) {
				t.Errorf("Run() error = %q, want it to name %q", err, path)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("Run() error = %q, want no file contents", err)
			}
			if len(holder.events) != 0 {
				t.Errorf("Run() started %d go commands, want 0", len(holder.events))
			}
		})
	}
}

// TestFeatureCoverageRunSuppliedProfileFailsWhenDownloadFails checks that a
// failed module download fails the run also with a supplied profile.
func TestFeatureCoverageRunSuppliedProfileFailsWhenDownloadFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cover.out")
	writeFile(t, path, suppliedProfile)
	mod := gomodule.GoModule{Name: exampleModule, Root: t.TempDir(), CallingDir: "."}
	supplied := coverage.SuppliedProfile{Path: path, Elapsed: time.Second}
	cov := coverage.NewWithCmd(fakeExecCommandFailure(t, 0), t.TempDir(), testBuildCache, mod,
		coverage.WithProfile(supplied))

	_, err := cov.Run(t.Context())

	if err == nil || !strings.Contains(err.Error(), "impossible to download modules") {
		t.Errorf("Run() error = %v, want a download error", err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
