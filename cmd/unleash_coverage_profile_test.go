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

package cmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
)

// goModFile is the name of the module file of a test module.
const goModFile = "go.mod"

// TestFeatureUnleashRegistersCoverageProfileFlags checks the flags of issue
// #252. All are string flags with an empty default, which selects the
// coverage run.
func TestFeatureUnleashRegistersCoverageProfileFlags(t *testing.T) {
	c, err := newUnleashCmd(context.Background())
	if err != nil {
		t.Fatalf("newUnleashCmd() error = %v, want nil", err)
	}
	for _, name := range []string{"coverage-profile", "coverage-elapsed", "coverage-peak-memory"} {
		t.Run(name, func(t *testing.T) {
			f := c.cmd.Flags().Lookup(name)
			if f == nil {
				t.Fatalf("flags.Lookup(%q) = nil, want a registered flag", name)
			}
			if got := f.Value.Type(); got != "string" {
				t.Errorf("flag %q type = %q, want %q", name, got, "string")
			}
			if f.DefValue != "" {
				t.Errorf("flag %q default = %q, want empty", name, f.DefValue)
			}
		})
	}
}

func TestFeatureUnleashRejectsIncompleteCoverageProfileSettings(t *testing.T) {
	configuration.Reset()
	t.Cleanup(configuration.Reset)
	if err := configuration.Init([]string{t.TempDir()}); err != nil {
		t.Fatalf("configuration.Init error = %v, want nil", err)
	}
	t.Setenv("GREMLINS_UNLEASH_COVERAGE_PROFILE", "cover.out")

	err := runUnleash(context.Background())(nil, []string{t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), configuration.UnleashCoverageElapsedKey) {
		t.Errorf("runUnleash error = %v, want an error that names %q", err, configuration.UnleashCoverageElapsedKey)
	}
}

// TestFeatureUnleashUsesSuppliedCoverageProfile checks, from the flags to the
// report, that the run uses the supplied profile and does not run the
// coverage tests. The test of the module fails, so a coverage run fails the
// run. The profile covers Less, so its mutants are RUNNABLE in a dry run. The
// relative profile path starts at the current directory, not at the module.
func TestFeatureUnleashUsesSuppliedCoverageProfile(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command on a temporary module")
	}
	modDir := t.TempDir()
	files := map[string]string{
		goModFile: "module example.com/supplied\n\ngo 1.25\n",
		"less.go": "package supplied\n\nfunc Less(a, b int) bool { return a < b }\n",
		"less_test.go": "package supplied\n\nimport \"testing\"\n\n" +
			"func TestFail(t *testing.T) {\n\tt.Fatal(\"the coverage run must not run the tests\")\n}\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(modDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	callerDir := t.TempDir()
	t.Chdir(callerDir)
	profile := "mode: set\nexample.com/supplied/less.go:3.26,3.44 1 1\n"
	if err := os.WriteFile(filepath.Join(callerDir, "cover.out"), []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	configuration.Reset()
	t.Cleanup(configuration.Reset)
	if err := configuration.Init([]string{t.TempDir()}); err != nil {
		t.Fatalf("configuration.Init error = %v, want nil", err)
	}
	outDir := t.TempDir()
	c, err := newUnleashCmd(context.Background())
	if err != nil {
		t.Fatalf("newUnleashCmd() error = %v, want nil", err)
	}
	// The flags go through the real command, so a flag that binds the wrong
	// configuration key fails the test.
	c.cmd.SetArgs([]string{
		"--dry-run", "--output", filepath.Join(outDir, "report.json"),
		"--coverage-profile", "cover.out", "--coverage-elapsed", "2s", "--coverage-peak-memory", "100M",
		"--conditionals-boundary", "--conditionals-negation", modDir,
	})

	if err := c.cmd.Execute(); err != nil {
		t.Fatalf("unleash %s error = %v, want nil", modDir, err)
	}

	want := []string{"CONDITIONALS_BOUNDARY RUNNABLE", "CONDITIONALS_NEGATION RUNNABLE"}
	if diff := cmp.Diff(want, reportStatuses(t, outDir)); diff != "" {
		t.Errorf("report statuses mismatch (-want +got):\n%s", diff)
	}
}

// reportStatuses returns the type and status of each mutant of the JSON
// report report.json in dir, sorted.
func reportStatuses(t *testing.T, dir string) []string {
	t.Helper()
	data := reportFile(t, dir)
	var got struct {
		Files []struct {
			Mutations []struct {
				Type   string `json:"type"`
				Status string `json:"status"`
			} `json:"mutations"`
		} `json:"files"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("decoding the report: %v", err)
	}
	var statuses []string
	for _, f := range got.Files {
		for _, m := range f.Mutations {
			statuses = append(statuses, m.Type+" "+m.Status)
		}
	}
	slices.Sort(statuses)

	return statuses
}
