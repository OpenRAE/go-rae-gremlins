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

package report_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/hectane/go-acl"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/execution"
	"github.com/OpenRAE/go-rae-gremlins/internal/log"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
	"github.com/OpenRAE/go-rae-gremlins/internal/report"
	"github.com/OpenRAE/go-rae-gremlins/internal/report/internal"
)

var fakePosition = newPosition("aFolder/aFile.go", 3, 12)

func TestRegressionSkippedMutantsDoNotFailThresholds(t *testing.T) {
	isolateConfig(t)
	configuration.Set(configuration.UnleashThresholdEfficacyKey, 80)
	configuration.Set(configuration.UnleashThresholdMCoverageKey, 90)
	log.Init(&bytes.Buffer{}, &bytes.Buffer{})
	t.Cleanup(log.Reset)

	data := report.Results{Mutants: []mutator.Mutator{
		stubMutant{status: mutator.Skipped, mutantType: mutator.ConditionalsNegation, position: fakePosition},
	}}
	if err := report.Do(data); err != nil {
		t.Fatalf("no mutations selected, threshold must not fail: %v", err)
	}
	data.Mutants = append(data.Mutants, stubMutant{
		status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition,
	})
	if err := report.Do(data); err == nil {
		t.Fatal("uncovered selected mutants must still fail thresholds")
	}
}

func TestRegressionDryRunFromEnvironment(t *testing.T) {
	isolateConfig(t)
	if err := configuration.Init([]string{t.TempDir()}); err != nil {
		t.Fatalf("configuration.Init error = %v, want nil", err)
	}
	t.Setenv("GREMLINS_UNLEASH_DRY_RUN", "true")
	configuration.Set(configuration.UnleashThresholdMCoverageKey, 90)
	log.Init(&bytes.Buffer{}, &bytes.Buffer{})
	t.Cleanup(log.Reset)

	data := report.Results{Mutants: []mutator.Mutator{
		stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
	}}
	if err := report.Do(data); err != nil {
		t.Errorf("report.Do in dry-run mode error = %v, want nil", err)
	}
}

func TestReport(t *testing.T) {
	const (
		testingLine  = "Mutation testing completed in 2 minutes 22 seconds\n"
		coverageLine = "Mutator coverage: 0.00%\n"
	)

	nrTestCases := []struct {
		name    string
		mutants []mutator.Mutator
		want    string
	}{
		{
			name: "reports findings in normal run",
			mutants: []mutator.Mutator{
				stubMutant{status: mutator.Lived, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.NotViable, mutantType: mutator.ConditionalsBoundary, position: fakePosition},
				stubMutant{status: mutator.TimedOut, mutantType: mutator.ConditionalsBoundary, position: fakePosition},
				stubMutant{status: mutator.Skipped, mutantType: mutator.ConditionalsBoundary, position: fakePosition},
			},
			want: "\n" +
				// Limit the time reporting to the first two units (millis are excluded)
				testingLine +
				"Killed: 1, Lived: 1, Not covered: 1\n" +
				"Timed out: 1, Memory errors: 0, Not viable: 1, Skipped: 1\n" +
				"Test efficacy: 50.00%\n" +
				"Mutator coverage: 66.67%\n",
		},
		{
			name: "reports findings with no coverage",
			mutants: []mutator.Mutator{
				stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
			},
			want: "\n" +
				// Limit the time reporting to the first two units (millis are excluded)
				testingLine +
				"Killed: 0, Lived: 0, Not covered: 1\n" +
				"Timed out: 0, Memory errors: 0, Not viable: 0, Skipped: 0\n" +
				"Test efficacy: 0.00%\n" +
				coverageLine,
		},
		{
			name: "reports findings with timeouts",
			mutants: []mutator.Mutator{
				stubMutant{status: mutator.TimedOut, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.TimedOut, mutantType: mutator.ConditionalsBoundary, position: fakePosition},
			},
			want: "\n" +
				// Limit the time reporting to the first two units (millis are excluded)
				testingLine +
				"Killed: 0, Lived: 0, Not covered: 0\n" +
				"Timed out: 2, Memory errors: 0, Not viable: 0, Skipped: 0\n" +
				"Test efficacy: 0.00%\n" +
				coverageLine,
		},
		{
			name:    "reports nothing if no result",
			mutants: []mutator.Mutator{},
			want: "\n" +
				"No results to report.\n",
		},
	}
	for _, tc := range nrTestCases {
		t.Run(tc.name, func(t *testing.T) {
			isolateConfig(t)
			out := &bytes.Buffer{}
			log.Init(out, &bytes.Buffer{})
			defer log.Reset()

			data := report.Results{
				Mutants: tc.mutants,
				Elapsed: (2 * time.Minute) + (22 * time.Second) + (123 * time.Millisecond),
			}

			if err := report.Do(data); err != nil {
				t.Fatalf("Do() error = %v, want nil", err)
			}

			got := out.String()

			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Do() output mismatch (-want +got):\n%s", diff)
			}
		})
	}

	drTestCases := []struct {
		name    string
		mutants []mutator.Mutator
		want    string
	}{
		{
			name: "reports findings in dry-run",
			mutants: []mutator.Mutator{
				stubMutant{status: mutator.Runnable, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.Runnable, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
			},
			want: "\n" +
				// Limit the time reporting to the first two units (millis are excluded)
				"Dry run completed in 2 minutes 22 seconds\n" +
				"Runnable: 2, Not covered: 1\n" +
				"Mutator coverage: 66.67%\n",
		},
		{
			name: "reports coverage zero in dry-run with timeout",
			mutants: []mutator.Mutator{
				stubMutant{status: mutator.TimedOut, mutantType: mutator.ConditionalsNegation, position: fakePosition},
			},
			want: "\n" +
				// Limit the time reporting to the first two units (millis are excluded)
				"Dry run completed in 2 minutes 22 seconds\n" +
				"Runnable: 0, Not covered: 0\n" +
				coverageLine,
		},
	}
	for _, tc := range drTestCases {
		t.Run(tc.name, func(t *testing.T) {
			isolateConfig(t)
			configuration.Set(configuration.UnleashDryRunKey, true)

			out := &bytes.Buffer{}
			log.Init(out, &bytes.Buffer{})
			defer log.Reset()

			data := report.Results{
				Mutants: tc.mutants,
				Elapsed: (2 * time.Minute) + (22 * time.Second) + (123 * time.Millisecond),
			}

			if err := report.Do(data); err != nil {
				t.Fatalf("Do() error = %v, want nil", err)
			}

			got := out.String()

			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Do() output mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func newPosition(filename string, col, line int) token.Position {
	return token.Position{
		Filename: filename,
		Offset:   0,
		Line:     line,
		Column:   col,
	}
}

func TestAssessment(t *testing.T) {
	testCases := []struct {
		value       any
		name        string
		confKey     string
		expectError bool
	}{
		// Efficacy-threshold as float64
		{
			name:        "efficacy < efficacy-threshold",
			confKey:     configuration.UnleashThresholdEfficacyKey,
			value:       float64(51),
			expectError: true,
		},
		{
			name:        "efficacy >= efficacy-threshold",
			confKey:     configuration.UnleashThresholdEfficacyKey,
			value:       float64(50),
			expectError: false,
		},
		{
			name:        "efficacy-threshold == 0",
			confKey:     configuration.UnleashThresholdEfficacyKey,
			value:       float64(0),
			expectError: false,
		},
		// Efficacy-threshold as float64
		{
			name:        "efficacy < efficacy-threshold",
			confKey:     configuration.UnleashThresholdEfficacyKey,
			value:       51,
			expectError: true,
		},
		// Mutator coverage-threshold as float
		{
			name:        "coverage < coverage-threshold",
			confKey:     configuration.UnleashThresholdMCoverageKey,
			value:       float64(51),
			expectError: true,
		},
		{
			name:        "coverage >= coverage-threshold",
			confKey:     configuration.UnleashThresholdMCoverageKey,
			value:       float64(50),
			expectError: false,
		},
		{
			name:        "coverage-threshold == 0",
			confKey:     configuration.UnleashThresholdMCoverageKey,
			value:       float64(0),
			expectError: false,
		},
		// Mutator coverage-threshold as int
		{
			name:        "coverage < coverage-threshold",
			confKey:     configuration.UnleashThresholdMCoverageKey,
			value:       51,
			expectError: true,
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			log.Init(&bytes.Buffer{}, &bytes.Buffer{})
			defer log.Reset()

			isolateConfig(t)
			configuration.Set(tc.confKey, tc.value)

			// Always 50%
			mutants := []mutator.Mutator{
				stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.Lived, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
			}
			data := report.Results{
				Mutants: mutants,
				Elapsed: 1 * time.Minute,
			}

			err := report.Do(data)

			if !tc.expectError {
				if err != nil {
					t.Errorf("Do() error = %v, want nil", err)
				}

				return
			}
			if err == nil {
				t.Fatal("Do() error = nil, want an ExitError")
			}
			var exitErr *execution.ExitError
			if errors.As(err, &exitErr) {
				if exitErr.ExitCode() == 0 {
					t.Errorf("Do() exit code = %d, want non-zero", exitErr.ExitCode())
				}
			} else {
				t.Errorf("Do() error = %v (%T), want an ExitError", err, err)
			}
		})
	}
}

func TestFeatureAssessmentEmptyResultsSkipsThreshold(t *testing.T) {
	t.Run("no mutants bypasses the threshold assessment", func(t *testing.T) {
		log.Init(&bytes.Buffer{}, &bytes.Buffer{})
		defer log.Reset()

		isolateConfig(t)
		configuration.Set(configuration.UnleashThresholdEfficacyKey, float64(100))

		err := report.Do(report.Results{})

		if err != nil {
			t.Errorf("Do(empty results) error = %v, want nil", err)
		}
	})
}

func TestMutantNoDiff(t *testing.T) {
	t.Run("does not print diff even when snippets are non-empty", func(t *testing.T) {
		out := &bytes.Buffer{}
		log.Init(out, &bytes.Buffer{})
		defer log.Reset()

		m := stubMutant{
			status:         mutator.Lived,
			mutantType:     mutator.ConditionalsBoundary,
			position:       fakePosition,
			originSnippet:  []byte("x > y\n"),
			mutatedSnippet: []byte("x >= y\n"),
		}
		report.Mutant(m)

		want := "       LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n"
		got := out.String()
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Mutant() output mismatch (-want +got):\n%s", diff)
		}
	})
}

func TestMutantDiff(t *testing.T) {
	testCases := map[string]struct {
		originSnippet  []byte
		mutatedSnippet []byte
		assertFunc     func(t *testing.T, out, errOut *bytes.Buffer)
	}{
		"should_print_nothing_when_both_snippets_are_empty": {
			assertFunc: func(t *testing.T, out, errOut *bytes.Buffer) {
				t.Helper()
				if errOut.Len() > 0 {
					t.Errorf("Mutant() error output = %q, want empty", errOut.String())
				}
				if out.Len() > 0 {
					t.Errorf("Mutant() output = %q, want empty", out.String())
				}
			},
		},
		"should_print_nothing_when_only_origin_snippet_is_empty": {
			mutatedSnippet: []byte("x >= y\n"),
			assertFunc: func(t *testing.T, out, errOut *bytes.Buffer) {
				t.Helper()
				if errOut.Len() > 0 {
					t.Errorf("Mutant() error output = %q, want empty", errOut.String())
				}
				if out.Len() > 0 {
					t.Errorf("Mutant() output = %q, want empty", out.String())
				}
			},
		},
		"should_print_nothing_when_only_mutated_snippet_is_empty": {
			originSnippet: []byte("x > y\n"),
			assertFunc: func(t *testing.T, out, errOut *bytes.Buffer) {
				t.Helper()
				if errOut.Len() > 0 {
					t.Errorf("Mutant() error output = %q, want empty", errOut.String())
				}
				if out.Len() > 0 {
					t.Errorf("Mutant() output = %q, want empty", out.String())
				}
			},
		},
		"should_print_nothing_when_snippets_are_identical": {
			originSnippet:  []byte("x > y\n"),
			mutatedSnippet: []byte("x > y\n"),
			assertFunc: func(t *testing.T, out, errOut *bytes.Buffer) {
				t.Helper()
				if errOut.Len() > 0 {
					t.Errorf("Mutant() error output = %q, want empty", errOut.String())
				}
				if out.Len() > 0 {
					t.Errorf("Mutant() output = %q, want empty", out.String())
				}
			},
		},
		"should_print_diff_when_snippets_differ": {
			originSnippet:  []byte("if x > y {\n  x = 10"),
			mutatedSnippet: []byte("if x >= y {\n  x = 10"),
			assertFunc: func(t *testing.T, out, errOut *bytes.Buffer) {
				t.Helper()
				if errOut.Len() > 0 {
					t.Errorf("Mutant() error output = %q, want empty", errOut.String())
				}
				want := "       -if x > y {\n       +if x >= y {\n          x = 10\n"
				got := out.String()
				if diff := cmp.Diff(want, got); diff != "" {
					t.Errorf("Mutant() output mismatch (-want +got):\n%s", diff)
				}
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			out := &bytes.Buffer{}
			errOut := &bytes.Buffer{}

			log.Init(out, errOut)
			defer log.Reset()

			m := stubMutant{
				status:         mutator.Lived,
				mutantType:     mutator.ConditionalsBoundary,
				position:       fakePosition,
				originSnippet:  tc.originSnippet,
				mutatedSnippet: tc.mutatedSnippet,
			}
			report.MutantDiff(m)

			tc.assertFunc(t, out, errOut)
		})
	}
}

func TestMutantLog(t *testing.T) {
	out := &bytes.Buffer{}
	defer out.Reset()
	log.Init(out, &bytes.Buffer{})
	defer log.Reset()

	m := stubMutant{status: mutator.Lived, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)
	m = stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)
	m = stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)
	m = stubMutant{status: mutator.Runnable, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)
	m = stubMutant{status: mutator.NotViable, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)
	m = stubMutant{status: mutator.TimedOut, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)
	m = stubMutant{status: mutator.MemoryError, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)
	m = stubMutant{status: mutator.Skipped, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)

	got := out.String()

	want := "" +
		"       LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"      KILLED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		" NOT COVERED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"    RUNNABLE CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"  NOT VIABLE CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"   TIMED OUT CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"MEMORY ERROR CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"     SKIPPED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n"

	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Mutant() output mismatch (-want +got):\n%s", diff)
	}
}

// reportToFileResults returns the results that testdata/normal_output.json describes.
func reportToFileResults() report.Results {
	mutants := []mutator.Mutator{
		stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: newPosition("file1.go", 3, 10)},
		stubMutant{status: mutator.Lived, mutantType: mutator.ArithmeticBase, position: newPosition("file1.go", 8, 20)},
		stubMutant{status: mutator.NotCovered, mutantType: mutator.IncrementDecrement, position: newPosition("file1.go", 7, 40)},
		stubMutant{status: mutator.NotViable, mutantType: mutator.InvertAssignments, position: newPosition("file1.go", 8, 10)},
		stubMutant{status: mutator.NotCovered, mutantType: mutator.InvertLoopCtrl, position: newPosition("file2.go", 3, 20)},
		stubMutant{status: mutator.Killed, mutantType: mutator.IncrementDecrement, position: newPosition("file2.go", 17, 44)},
		stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsBoundary, position: newPosition("file2.go", 3, 500)},
		stubMutant{status: mutator.Lived, mutantType: mutator.InvertBitwise, position: newPosition("file2.go", 3, 100)},
		stubMutant{status: mutator.Killed, mutantType: mutator.InvertBitwiseAssignments, position: newPosition("file2.go", 4, 10)},
		stubMutant{status: mutator.Lived, mutantType: mutator.InvertLogical, position: newPosition("file2.go", 4, 11)},
		stubMutant{status: mutator.NotViable, mutantType: mutator.InvertNegatives, position: newPosition("file3.go", 4, 200)},
		stubMutant{status: mutator.Killed, mutantType: mutator.RemoveSelfAssignments, position: newPosition("file3.go", 4, 100)},
	}

	return report.Results{
		Module:  "example.com/go/module",
		Mutants: mutants,
		Elapsed: (2 * time.Minute) + (22 * time.Second) + (123 * time.Millisecond),
	}
}

func TestReportToFile(t *testing.T) {
	outFile := "findings.json"
	data := reportToFileResults()
	f, err := os.ReadFile("testdata/normal_output.json")
	if err != nil {
		t.Fatalf("os.ReadFile error = %v", err)
	}
	want := internal.OutputResult{}
	if err := json.Unmarshal(f, &want); err != nil {
		t.Fatalf("json.Unmarshal error = %v", err)
	}

	t.Run("it writes on file when output is set", func(t *testing.T) {
		outDir := t.TempDir()
		output := filepath.Join(outDir, outFile)
		isolateConfig(t)
		configuration.Set(configuration.UnleashOutputKey, output)

		if err := report.Do(data); err != nil {
			t.Fatalf("Do() error = %v, want nil", err)
		}

		//nolint:gosec // test code reading test output file
		file, err := os.ReadFile(output)
		if err != nil {
			t.Fatalf("os.ReadFile(report output) error = %v, want nil", err)
		}

		var got internal.OutputResult
		err = json.Unmarshal(file, &got)
		if err != nil {
			t.Fatalf("json.Unmarshal(report output) error = %v, want nil", err)
		}

		opts := []cmp.Option{cmpopts.SortSlices(sortOutputFile), cmpopts.SortSlices(sortMutation)}
		if diff := cmp.Diff(want, got, opts...); diff != "" {
			t.Errorf("report output file mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("it doesn't write on file when output isn't set", func(t *testing.T) {
		isolateConfig(t)
		outDir := t.TempDir()
		output := filepath.Join(outDir, outFile)

		if err := report.Do(data); err != nil {
			t.Fatalf("Do() error = %v, want nil", err)
		}

		//nolint:gosec // test code reading test output
		_, err := os.ReadFile(output)
		if err == nil {
			t.Error("os.ReadFile(report output) error = nil, want a not-found error")
		}
	})
}

// TestFeatureReportToFileKeepsAZeroEndPosition checks that the report has the
// end fields also for a mutant without an end position.
func TestFeatureReportToFileKeepsAZeroEndPosition(t *testing.T) {
	output := filepath.Join(t.TempDir(), "findings.json")
	isolateConfig(t)
	configuration.Set(configuration.UnleashOutputKey, output)
	m := stubMutant{
		status:     mutator.Killed,
		mutantType: mutator.ExtremeVoid,
		position:   newPosition("file1.go", 3, 10),
		noEnd:      true,
	}

	if err := report.Do(report.Results{Mutants: []mutator.Mutator{m}}); err != nil {
		t.Fatalf("Do() error = %v, want nil", err)
	}

	//nolint:gosec // test code reading test output file
	got, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("os.ReadFile(report output) error = %v, want nil", err)
	}
	want := `"line":10,"column":3,"end_line":0,"end_column":0`
	if !strings.Contains(string(got), want) {
		t.Errorf("report = %s, want it to contain %s", got, want)
	}
}

func TestRegressionReportToFileReturnsCreateErrors(t *testing.T) {
	outFile := "findings.json"
	data := reportToFileResults()
	testCases := []struct {
		outDir func(t *testing.T) string
		name   string
	}{
		{
			name: "missing parent directory",
			outDir: func(t *testing.T) string {
				t.Helper()

				return filepath.Join(t.TempDir(), "missing-parent")
			},
		},
		{
			name: "directory not writeable",
			outDir: func(t *testing.T) string {
				t.Helper()

				return notWriteableDir(t)
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			output := filepath.Join(tc.outDir(t), outFile)
			isolateConfig(t)
			configuration.Set(configuration.UnleashOutputKey, output)

			err := report.Do(data)
			if err == nil || !strings.Contains(err.Error(), output) {
				t.Errorf("report.Do error = %v, want an error that names %q", err, output)
			}

			//nolint:gosec // test code reading test output
			if _, err := os.ReadFile(output); err == nil {
				t.Errorf("report file %q exists, want no file", output)
			}
		})
	}
}

// isolateConfig resets the shared configuration and registers the reset
// before the case changes it, so each case starts and ends with no settings.
func isolateConfig(t *testing.T) {
	t.Helper()
	configuration.Reset()
	t.Cleanup(configuration.Reset)
}

// notWriteableDir returns a directory that the test process cannot write.
// It skips the case when the platform or user ignores the permission change.
func notWriteableDir(t *testing.T) string {
	t.Helper()
	outPath := t.TempDir()
	chmod := os.Chmod
	if runtime.GOOS == "windows" {
		chmod = acl.Chmod
	}
	t.Cleanup(func() {
		if err := chmod(outPath, 0o700); err != nil {
			t.Errorf("restore permissions of %q: %v", outPath, err)
		}
	})
	if err := chmod(outPath, 0o000); err != nil {
		t.Fatalf("chmod %q error = %v", outPath, err)
	}
	probe, err := os.CreateTemp(outPath, "probe-")
	if err == nil {
		if err := probe.Close(); err != nil {
			t.Fatalf("close probe file: %v", err)
		}
		t.Skip("directory permissions do not block writes on this platform or user")
	}
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("probe write error = %v, want a permission error", err)
	}

	return outPath
}

func sortOutputFile(x, y internal.OutputFile) bool {
	return x.Filename < y.Filename
}

func sortMutation(x, y internal.Mutation) bool {
	if x.Line == y.Line {
		return x.Column < y.Column
	}

	return x.Line < y.Line
}

type stubMutant struct {
	position         token.Position
	status           mutator.Status
	mutantType       mutator.Type
	originSnippet    []byte
	mutatedSnippet   []byte
	testsRun         []string
	equivalentReason string
	source           mutator.Source
	noEnd            bool
}

func (s stubMutant) Type() mutator.Type {
	return s.mutantType
}

func (stubMutant) SetType(_ mutator.Type) {
	panic("implement me")
}

func (s stubMutant) Status() mutator.Status {
	return s.status
}

func (stubMutant) SetStatus(_ mutator.Status) {
	panic("implement me")
}

func (s stubMutant) Position() token.Position {
	return s.position
}

func (s stubMutant) EndPosition() token.Position {
	if s.noEnd {
		return token.Position{}
	}
	p := s.position
	p.Column++

	return p
}

func (stubMutant) Pos() token.Pos {
	return 123
}

func (stubMutant) Pkg() string {
	panic("implement me")
}

func (stubMutant) SetWorkdir(_ string) {
	panic("implement me")
}

func (stubMutant) Workdir() string {
	panic("implement me")
}

func (stubMutant) Apply() error {
	panic("implement me")
}

func (stubMutant) Rollback() error {
	panic("implement me")
}

func (s stubMutant) OrigSnippet() []byte {
	return s.originSnippet
}

func (s stubMutant) MutatedSnippet() []byte {
	return s.mutatedSnippet
}

func (s stubMutant) EquivalentReason() string {
	return s.equivalentReason
}

func (s stubMutant) TestsRun() []string {
	return s.testsRun
}

func (stubMutant) SetTestsRun([]string) {}

func (s stubMutant) Source() mutator.Source {
	return s.source
}

func TestFeatureMutantLogNamesTheTestsASurvivingMutantSurvived(t *testing.T) {
	const livedLine = "       LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n"
	testCases := map[string]struct {
		status   mutator.Status
		testsRun []string
		want     string
	}{
		"a surviving mutant says what did not catch it": {
			status:   mutator.Lived,
			testsRun: []string{"example.com.TestRange", "example.com/vm.TestSize"},
			want: livedLine +
				"         not caught by: example.com.TestRange, example.com/vm.TestSize\n",
		},
		// The whole suite ran, so there is no shorter answer than "your tests".
		"nothing is added when the whole suite ran": {
			status: mutator.Lived,
			want:   livedLine,
		},
		"a killed mutant needs no account of what caught it": {
			status:   mutator.Killed,
			testsRun: []string{"example.com.TestRange"},
			want:     "      KILLED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n",
		},
		"a list at the limit is complete": {
			status:   mutator.Lived,
			testsRun: []string{"p.T1", "p.T2", "p.T3", "p.T4", "p.T5"},
			want:     livedLine + "         not caught by: p.T1, p.T2, p.T3, p.T4, p.T5\n",
		},
		"a long list is cut short and counted": {
			status:   mutator.Lived,
			testsRun: []string{"p.T1", "p.T2", "p.T3", "p.T4", "p.T5", "p.T6", "p.T7"},
			want: livedLine +
				"         not caught by: p.T1, p.T2, p.T3, p.T4, p.T5 (+2 more)\n",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			isolateConfig(t)
			out := &bytes.Buffer{}
			log.Init(out, &bytes.Buffer{})
			defer log.Reset()

			report.Mutant(stubMutant{
				status:     tc.status,
				mutantType: mutator.ConditionalsBoundary,
				position:   fakePosition,
				testsRun:   tc.testsRun,
			})

			if got := out.String(); got != tc.want {
				t.Errorf("Mutant() output = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRegressionThresholdFlags(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		code      int
	}{
		{"efficacy", configuration.UnleashThresholdEfficacyKey, 10},
		{"coverage", configuration.UnleashThresholdMCoverageKey, 11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, threshold := range []string{"50", "50.5"} {
				t.Run(threshold, func(t *testing.T) {
					isolateConfig(t)
					log.Init(&bytes.Buffer{}, &bytes.Buffer{})
					t.Cleanup(log.Reset)
					flags := pflag.NewFlagSet("threshold", pflag.ContinueOnError)
					flags.Float64("threshold", 0, "threshold percent")
					if err := viper.BindPFlag(tc.key, flags.Lookup("threshold")); err != nil {
						t.Fatal(err)
					}
					if err := flags.Parse([]string{"--threshold", threshold}); err != nil {
						t.Fatal(err)
					}
					data := report.Results{Mutants: []mutator.Mutator{
						stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: fakePosition},
						stubMutant{status: mutator.Lived, mutantType: mutator.ConditionalsNegation, position: fakePosition},
						stubMutant{status: mutator.Lived, mutantType: mutator.ConditionalsNegation, position: fakePosition},
						stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
						stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
						stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
						stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
					}}
					var exitErr *execution.ExitError
					err := report.Do(data)
					if !errors.As(err, &exitErr) {
						t.Fatalf("Do() error = %v, want an ExitError with code %d", err, tc.code)
					}
					if exitErr.ExitCode() != tc.code {
						t.Fatalf("Do() exit code = %d, want %d", exitErr.ExitCode(), tc.code)
					}
				})
			}
		})
	}
}

func TestFeatureReportCountsMemoryErrorsApartFromKilledAndLived(t *testing.T) {
	isolateConfig(t)
	out := &bytes.Buffer{}
	log.Init(out, &bytes.Buffer{})
	defer log.Reset()

	data := report.Results{
		Mutants: []mutator.Mutator{
			stubMutant{status: mutator.MemoryError, mutantType: mutator.IncrementDecrement, position: fakePosition},
			stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: fakePosition},
		},
		Elapsed: (2 * time.Minute) + (22 * time.Second),
	}
	if err := report.Do(data); err != nil {
		t.Fatalf("Do() = %v, want nil", err)
	}

	want := "\n" +
		"Mutation testing completed in 2 minutes 22 seconds\n" +
		"Killed: 1, Lived: 0, Not covered: 0\n" +
		"Timed out: 0, Memory errors: 1, Not viable: 0, Skipped: 0\n" +
		"Test efficacy: 100.00%\n" +
		"Mutator coverage: 100.00%\n"
	if diff := cmp.Diff(want, out.String()); diff != "" {
		t.Errorf("Do() output mismatch (-want +got):\n%s", diff)
	}
}

// TestFeatureReportCountsExtremeTypes checks the JSON statistics of the
// extreme mutation types of ADR 0012. The field names are a downstream
// contract.
func TestFeatureReportCountsExtremeTypes(t *testing.T) {
	isolateConfig(t)
	output := filepath.Join(t.TempDir(), "findings.json")
	configuration.Set(configuration.UnleashOutputKey, output)
	mutants := []mutator.Mutator{
		stubMutant{status: mutator.Killed, mutantType: mutator.ExtremeVoid, position: newPosition("file1.go", 3, 1)},
		stubMutant{status: mutator.Killed, mutantType: mutator.ExtremeZero, position: newPosition("file1.go", 7, 1)},
		stubMutant{status: mutator.Lived, mutantType: mutator.ExtremeZero, position: newPosition("file1.go", 9, 1)},
		stubMutant{status: mutator.Killed, mutantType: mutator.ExtremeConstant, position: newPosition("file1.go", 7, 1)},
		stubMutant{status: mutator.Lived, mutantType: mutator.ExtremeConstant, position: newPosition("file1.go", 9, 1)},
		stubMutant{status: mutator.NotCovered, mutantType: mutator.ExtremeConstant, position: newPosition("file1.go", 11, 1)},
	}

	if err := report.Do(report.Results{Module: "example.com/m", Mutants: mutants}); err != nil {
		t.Fatalf("Do() error = %v, want nil", err)
	}
	//nolint:gosec // test code reading test output file
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("os.ReadFile(report output) error = %v, want nil", err)
	}
	var got struct {
		Statistics map[string]int `json:"mutator_statistics"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("json.Unmarshal(report output) error = %v, want nil", err)
	}

	want := map[string]int{"extreme_void": 1, "extreme_zero": 2, "extreme_constant": 3}
	if diff := cmp.Diff(want, got.Statistics); diff != "" {
		t.Errorf("mutator_statistics mismatch (-want +got):\n%s", diff)
	}
}
