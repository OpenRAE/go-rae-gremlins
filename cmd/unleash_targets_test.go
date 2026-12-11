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
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine"
)

func TestFeatureUnleashRegistersTargetFlags(t *testing.T) {
	c, err := newUnleashCmd(context.Background())
	if err != nil {
		t.Fatalf("newUnleashCmd() error = %v, want nil", err)
	}
	for _, name := range []string{"include-files", "include-functions", "include_files", "include.functions"} {
		t.Run(name, func(t *testing.T) {
			f := c.cmd.Flags().Lookup(name)
			if f == nil {
				t.Fatalf("flags.Lookup(%q) = nil, want a registered flag", name)
			}
			if got := f.Value.Type(); got != "stringArray" {
				t.Errorf("flag %q type = %q, want %q", name, got, "stringArray")
			}
			if f.DefValue != "[]" {
				t.Errorf("flag %q default = %q, want %q", name, f.DefValue, "[]")
			}
		})
	}
}

func TestFeatureUnleashRejectsInvalidTargetsBeforeCoverage(t *testing.T) {
	testCases := map[string]struct {
		env     map[string]string
		config  string
		args    []string
		wantKey string
	}{
		"empty include-files flag": {
			args:    []string{"--" + paramIncludeFiles, ""},
			wantKey: configuration.UnleashIncludeFilesKey,
		},
		"empty include-functions flag": {
			args:    []string{"--" + paramIncludeFunctions, ""},
			wantKey: configuration.UnleashIncludeFunctionsKey,
		},
		"malformed include-files flag": {
			args:    []string{"--" + paramIncludeFiles, "[unclosed"},
			wantKey: configuration.UnleashIncludeFilesKey,
		},
		"malformed include-functions environment": {
			env:     map[string]string{"GREMLINS_UNLEASH_INCLUDE_FUNCTIONS": "("},
			wantKey: configuration.UnleashIncludeFunctionsKey,
		},
		"empty include-files item in YAML": {
			config:  "unleash:\n  include-files:\n    - \"\"\n",
			wantKey: configuration.UnleashIncludeFilesKey,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			modDir, marker := writeInvalidTargetModule(t, tc.config)
			t.Chdir(modDir)

			initIsolatedConfiguration(t, tc.config)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}

			c, err := newUnleashCmd(context.Background())
			if err != nil {
				t.Fatalf("newUnleashCmd() error = %v, want nil", err)
			}
			c.cmd.SetArgs(slices.Concat(tc.args, []string{modDir}))

			assertInvalidTargetBeforeCoverage(t, c.cmd.Execute(), tc.wantKey, marker)
		})
	}
}

func writeInvalidTargetModule(t *testing.T, config string) (string, string) {
	t.Helper()
	modDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "coverage-ran")
	testSrc := fmt.Sprintf(
		"package p\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\n"+
			"func TestMarker(t *testing.T) {\n"+
			"\t_ = os.WriteFile(%q, []byte(\"ran\"), 0o600)\n"+
			"\tt.Fatal(\"coverage must not run\")\n}\n",
		marker,
	)
	files := map[string]string{
		goModFile:        "module example.com/invalidtargets\n\ngo 1.25\n",
		"p.go":           "package p\n\nfunc F(a int) int { return a + 1 }\n",
		"p_test.go":      testSrc,
		".gremlins.yaml": config,
	}
	for fName, content := range files {
		if err := os.WriteFile(filepath.Join(modDir, fName), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return modDir, marker
}

func assertInvalidTargetBeforeCoverage(t *testing.T, err error, wantKey, marker string) {
	t.Helper()
	if !errors.Is(err, engine.ErrInvalidTarget) {
		t.Fatalf("Execute() error = %v, want errors.Is(_, engine.ErrInvalidTarget)", err)
	}
	if !strings.Contains(err.Error(), `"`+wantKey+`"`) {
		t.Errorf("Execute() error = %q, want it to name %q", err, wantKey)
	}
	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("coverage test marker stat = %v, want not exist (coverage should not run)", statErr)
	}
}

func TestFeatureUnleashFiltersTargetsEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command on a temporary module")
	}

	modDir := t.TempDir()
	files := map[string]string{
		goModFile: "module example.com/targets\n\ngo 1.25\n",
		filepath.Join("sub", "store", "cache1.go"): "package store\n\n" +
			"type Cache[T any] struct{}\n\n" +
			"func (c *Cache[T]) Get1(a int) int { return a + 1 }\n" +
			"func (c Cache[T]) Uncovered(a int) int { return a + 2 }\n",
		filepath.Join("sub", "store", "cache2.go"): "package store\n\n" +
			"func Helper(a int) int { return a + 3 }\n",
		filepath.Join("sub", "other", "cache1.go"): "package other\n\n" +
			"func Other(a int) int { return a + 4 }\n",
	}
	for name, content := range files {
		full := filepath.Join(modDir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	callerDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(callerDir, ".gremlins.yaml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(callerDir)
	profile := "mode: set\nexample.com/targets/sub/store/cache1.go:5.36,5.52 1 1\n"
	profilePath := filepath.Join(callerDir, "cover.out")
	if err := os.WriteFile(profilePath, []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("subdirectory target with comma quantifier regexes and dry-run mcover threshold", func(t *testing.T) {
		initIsolatedConfiguration(t, "")
		outDir := t.TempDir()
		c, err := newUnleashCmd(context.Background())
		if err != nil {
			t.Fatalf("newUnleashCmd() error = %v, want nil", err)
		}
		subTarget := filepath.Join(modDir, "sub")
		c.cmd.SetArgs([]string{
			"--" + paramDryRun,
			"--" + paramOutput, filepath.Join(outDir, "report.json"),
			"--" + paramCoverageProfile, profilePath,
			"--" + paramCoverageElapsed, "1s",
			"--arithmetic-base",
			"--" + paramIncludeFiles, `^store/cache[12]{1,1}\.go$`,
			"--" + paramIncludeFunctions, `^Cache\.Get[12]{1,1}$`,
			"--" + paramThresholdMCoverage, "100",
			subTarget,
		})

		if err := c.cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v, want nil", err)
		}

		want := []string{"store/cache1.go:5 ARITHMETIC_BASE RUNNABLE"}
		if diff := cmp.Diff(want, reportFileLineStatuses(t, outDir)); diff != "" {
			t.Errorf("report mutants mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("selected uncovered function fails mutant coverage threshold with exit code 11", func(t *testing.T) {
		initIsolatedConfiguration(t, "")
		c, err := newUnleashCmd(context.Background())
		if err != nil {
			t.Fatalf("newUnleashCmd() error = %v, want nil", err)
		}
		c.cmd.SetArgs([]string{
			"--" + paramCoverageProfile, profilePath,
			"--" + paramCoverageElapsed, "1s",
			"--arithmetic-base",
			"--" + paramIncludeFiles, `^sub/store/cache1\.go$`,
			"--" + paramIncludeFunctions, `^Cache\.Uncovered$`,
			"--" + paramThresholdMCoverage, "100",
			modDir,
		})

		err = c.cmd.Execute()
		var exitErr interface{ ExitCode() int }
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 11 {
			t.Fatalf("Execute() error = %v, want ExitCode() == 11", err)
		}
	})

	t.Run("empty selection keeps existing output file and skips thresholds", func(t *testing.T) {
		initIsolatedConfiguration(t, "")
		outDir := t.TempDir()
		reportPath := filepath.Join(outDir, "report.json")
		const previous = `{"previous":true}`
		if err := os.WriteFile(reportPath, []byte(previous), 0o600); err != nil {
			t.Fatal(err)
		}

		c, err := newUnleashCmd(context.Background())
		if err != nil {
			t.Fatalf("newUnleashCmd() error = %v, want nil", err)
		}
		c.cmd.SetArgs([]string{
			"--" + paramDryRun,
			"--" + paramOutput, reportPath,
			"--" + paramCoverageProfile, profilePath,
			"--" + paramCoverageElapsed, "1s",
			"--" + paramIncludeFunctions, `^DoesNotExist$`,
			"--" + paramThresholdMCoverage, "100",
			"--" + paramThresholdEfficacy, "100",
			modDir,
		})

		if err := c.cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v, want nil", err)
		}

		got := string(reportFile(t, outDir))
		if got != previous {
			t.Errorf("report file after empty selection = %q, want %q", got, previous)
		}
	})
}

func reportFileLineStatuses(t *testing.T, dir string) []string {
	t.Helper()
	data := reportFile(t, dir)
	var got struct {
		Files []struct {
			FileName  string `json:"file_name"`
			Mutations []struct {
				Type   string `json:"type"`
				Status string `json:"status"`
				Line   int    `json:"line"`
			} `json:"mutations"`
		} `json:"files"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("decoding the report: %v", err)
	}
	var out []string
	for _, f := range got.Files {
		for _, m := range f.Mutations {
			out = append(out, fmt.Sprintf("%s:%d %s %s", f.FileName, m.Line, m.Type, m.Status))
		}
	}
	slices.Sort(out)

	return out
}
