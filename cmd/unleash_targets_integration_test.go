//go:build integration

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
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestFeatureUnleashFiltersTargetsAcrossExecutionModes(t *testing.T) {
	modDir := t.TempDir()
	files := map[string]string{
		goModFile: "module example.com/targetmodes\n\ngo 1.25\n",
		filepath.Join("store", "store.go"): "package store\n\n" +
			"type Store struct{}\n\n" +
			"func (s Store) Killed(a int) int { return a + 1 }\n" +
			"func (s Store) Lived(a int) int { return a + 2 }\n" +
			"func CrossOnly(a int) int { return a + 3 }\n",
		filepath.Join("store", "store_test.go"): "package store\n\nimport \"testing\"\n\n" +
			"func TestStoreKilled(t *testing.T) {\n" +
			"\tif got := (Store{}).Killed(4); got != 5 {\n" +
			"\t\tt.Fatalf(\"Killed(4) = %d, want 5\", got)\n" +
			"\t}\n" +
			"}\n\n" +
			"func TestStoreLived(_ *testing.T) {\n" +
			"\t_ = (Store{}).Lived(4)\n" +
			"}\n",
		filepath.Join("consumer", "consumer.go"): "package consumer\n\n" +
			"import \"example.com/targetmodes/store\"\n\n" +
			"func Use(a int) int { return store.CrossOnly(a) }\n",
		filepath.Join("consumer", "consumer_test.go"): "package consumer\n\nimport \"testing\"\n\n" +
			"func TestUse(t *testing.T) {\n" +
			"\tif got := Use(10); got != 13 {\n" +
			"\t\tt.Fatalf(\"Use(10) = %d, want 13\", got)\n" +
			"\t}\n" +
			"}\n",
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
	if err := os.WriteFile(filepath.Join(modDir, ".gremlins.yaml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(modDir)

	const targetStoreFileExpr = `^store/store\.go$`
	testCases := map[string]struct {
		extraArgs []string
		want      []string
	}{
		"schemata and test-selection": {
			extraArgs: []string{
				"--" + paramSchemata,
				"--" + paramTestSelection,
				"--" + paramIncludeFiles, targetStoreFileExpr,
				"--" + paramIncludeFunctions, `^Store\.Killed$`,
			},
			want: []string{"store/store.go:5 ARITHMETIC_BASE KILLED"},
		},
		"cross-package testing": {
			extraArgs: []string{
				"--" + paramCrossPackage,
				"--" + paramIncludeFiles, targetStoreFileExpr,
				"--" + paramIncludeFunctions, `^CrossOnly$`,
			},
			want: []string{"store/store.go:7 ARITHMETIC_BASE KILLED"},
		},
		"integration mode": {
			extraArgs: []string{
				"--" + paramIntegrationMode,
				"--" + paramCoverPackages, "./store/...",
				"--" + paramIncludeFiles, targetStoreFileExpr,
				"--" + paramIncludeFunctions, `^CrossOnly$`,
			},
			want: []string{"store/store.go:7 ARITHMETIC_BASE KILLED"},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			initIsolatedConfiguration(t, "")
			outDir := t.TempDir()
			c, err := newUnleashCmd(context.Background())
			if err != nil {
				t.Fatalf("newUnleashCmd() error = %v, want nil", err)
			}
			args := []string{
				"--" + paramOutput, filepath.Join(outDir, "report.json"),
				"--" + paramThresholdEfficacy, "100",
				"--" + paramThresholdMCoverage, "100",
			}
			args = append(args, tc.extraArgs...)
			args = append(args, modDir)
			c.cmd.SetArgs(args)

			if err := c.cmd.Execute(); err != nil {
				t.Fatalf("Execute() error = %v, want nil", err)
			}

			if diff := cmp.Diff(tc.want, reportFileLineStatuses(t, outDir)); diff != "" {
				t.Errorf("report mutants mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
