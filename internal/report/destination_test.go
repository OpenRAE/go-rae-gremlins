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

package report_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/log"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
	"github.com/OpenRAE/go-rae-gremlins/internal/report"
)

// TestRegressionJSONReportDoesNotWriteThroughLinks checks that the JSON report
// does not write through a symbolic link or into the other name of a
// hard-linked file. Before the fix, the report truncated the linked file.
func TestRegressionJSONReportDoesNotWriteThroughLinks(t *testing.T) {
	testCases := map[string]struct {
		link    func(target, name string) error
		wantErr bool
	}{
		"symbolic link": {link: os.Symlink, wantErr: true},
		"hard link":     {link: os.Link},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			victim := filepath.Join(dir, "victim")
			writeFile(t, victim, "keep")
			output := filepath.Join(dir, "out.json")
			if err := tc.link(victim, output); err != nil {
				t.Skipf("links are not available: %v", err)
			}
			isolateConfig(t)
			configuration.Set(configuration.UnleashOutputKey, output)
			log.Init(&bytes.Buffer{}, &bytes.Buffer{})
			t.Cleanup(log.Reset)
			m := stubMutant{status: mutator.Lived, mutantType: mutator.ConditionalsBoundary, position: fakePosition}

			err := report.Do(report.Results{Mutants: []mutator.Mutator{m}})

			if (err != nil) != tc.wantErr {
				t.Errorf("Do() error = %v, want an error: %t", err, tc.wantErr)
			}
			checkLinkedFile(t, victim)
			if tc.wantErr {
				want := map[string]string{victim: "keep", output: "link to " + victim}
				if diff := cmp.Diff(want, readDir(t, dir)); diff != "" {
					t.Errorf("files changed (-want +got):\n%s", diff)
				}
			}
		})
	}
}

// checkLinkedFile checks that the linked file victim keeps its content.
func checkLinkedFile(t *testing.T, victim string) {
	t.Helper()
	//nolint:gosec // test code reading test files
	data, err := os.ReadFile(victim)
	if err != nil || string(data) != "keep" {
		t.Errorf("linked file = %q, %v, want it unchanged", data, err)
	}
}

func writeFile(t *testing.T, name, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatalf("create %s: %v", filepath.Dir(name), err)
	}
	if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// readDir returns the content of each file under dir by path, and the
// target of each symbolic link. It does not follow links.
func readDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			files[p] = "link to " + target

			return err
		}
		//nolint:gosec // test code reading test files
		data, err := os.ReadFile(p)
		files[p] = string(data)

		return err
	})
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}

	return files
}
