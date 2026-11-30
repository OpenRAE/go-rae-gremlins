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

package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// Arguments that the tests expect in the go test command line.
const (
	goTestArg       = "test"
	failFastArg     = "-failfast"
	vetOffArg       = "-vet=off"
	allPackagesArg  = "./..."
	timeoutArg      = "-timeout"
	countArg        = "-count=1"
	expectedTimeout = "12s"
	examplePackage  = "example.com/my/package"
)

func TestGetTestArgs(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		buildTags       string
		timeout         time.Duration
		testCPU         int
		integrationMode bool
		pkg             string
		want            []string
	}{
		"should_not_include_tags_flag_when_build_tags_are_empty": {
			timeout: 10 * time.Second,
			pkg:     examplePackage,
			want:    []string{goTestArg, timeoutArg, expectedTimeout, failFastArg, vetOffArg, countArg, examplePackage},
		},
		"should_include_tags_flag_when_build_tags_are_set": {
			buildTags: "tag1,tag2",
			timeout:   10 * time.Second,
			pkg:       examplePackage,
			want: []string{
				goTestArg, "-tags", "tag1,tag2", timeoutArg, expectedTimeout, failFastArg, vetOffArg, countArg, examplePackage,
			},
		},
		"should_compute_timeout_as_two_seconds_plus_execution_time": {
			timeout: 30 * time.Second,
			pkg:     examplePackage,
			want:    []string{goTestArg, timeoutArg, "32s", failFastArg, vetOffArg, countArg, examplePackage},
		},
		"should_not_include_cpu_flag_when_test_cpu_is_zero": {
			timeout: 10 * time.Second,
			testCPU: 0,
			pkg:     examplePackage,
			want:    []string{goTestArg, timeoutArg, expectedTimeout, failFastArg, vetOffArg, countArg, examplePackage},
		},
		"should_include_cpu_flag_when_test_cpu_is_nonzero": {
			timeout: 10 * time.Second,
			testCPU: 4,
			pkg:     examplePackage,
			want:    []string{goTestArg, timeoutArg, expectedTimeout, failFastArg, vetOffArg, "-cpu", "4", countArg, examplePackage},
		},
		"should_use_package_path_when_integration_mode_is_disabled": {
			timeout:         10 * time.Second,
			integrationMode: false,
			pkg:             examplePackage,
			want:            []string{goTestArg, timeoutArg, expectedTimeout, failFastArg, vetOffArg, countArg, examplePackage},
		},
		"should_use_dot_dot_dot_path_when_integration_mode_is_enabled": {
			timeout:         10 * time.Second,
			integrationMode: true,
			pkg:             examplePackage,
			want:            []string{goTestArg, timeoutArg, expectedTimeout, failFastArg, vetOffArg, "-p", "1", allPackagesArg},
		},
		"should_include_all_flags_when_all_options_are_configured": {
			buildTags:       "integration",
			timeout:         10 * time.Second,
			testCPU:         2,
			integrationMode: true,
			pkg:             examplePackage,
			want: []string{
				goTestArg, "-tags", "integration", timeoutArg, expectedTimeout, failFastArg, vetOffArg,
				"-cpu", "2", "-p", "1", allPackagesArg,
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			sut := &mutantExecutor{
				buildTags:       tc.buildTags,
				testCPU:         tc.testCPU,
				integrationMode: tc.integrationMode,
			}

			run := testRun{pkgs: []string{tc.pkg}}
			if tc.integrationMode {
				run = testRun{pkgs: []string{allPackagesArg}, fromRoot: true}
			}
			if diff := cmp.Diff(tc.want, sut.getTestArgs(run, tc.timeout)); diff != "" {
				t.Errorf("getTestArgs() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// testX is a test name of the test run tests.
const testX = "TestX"

func TestFeatureTestRunKey(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		run  testRun
		want string
	}{
		"a whole suite of one package is the package": {run: testRun{pkgs: []string{examplePackage}}, want: examplePackage},
		"whole suites of packages":                    {run: testRun{pkgs: []string{"a", "b"}}, want: "a b"},
		"selected tests":                              {run: testRun{pkgs: []string{"a"}, tests: []string{testX, "TestY"}}, want: "a -run ^(TestX|TestY)$"},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := tc.run.key(); got != tc.want {
				t.Errorf("key() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestFeatureFitKeepsACommandAtTheLimit checks the exact limit of the go test
// command line: a command of maxCommandLine bytes runs as it is, and one
// more byte runs ./... from the module root.
func TestFeatureFitKeepsACommandAtTheLimit(t *testing.T) {
	t.Parallel()

	m := &mutantExecutor{}
	base := commandLength(m.getTestArgs(testRun{pkgs: []string{"a", ""}}, maxTimeout))
	// The empty package name stands for the second package; give it the
	// bytes up to the limit.
	atLimit := testRun{pkgs: []string{"a", strings.Repeat("p", maxCommandLine-base)}}
	if got := commandLength(m.getTestArgs(atLimit, maxTimeout)); got != maxCommandLine {
		t.Fatalf("command length = %d, want %d", got, maxCommandLine)
	}

	if got := m.fit(atLimit); got.fromRoot {
		t.Errorf("fit(command of %d bytes).fromRoot = true, want false", maxCommandLine)
	}
	over := testRun{pkgs: []string{"a", strings.Repeat("p", maxCommandLine-base+1)}, tests: []string{testX}}
	got := m.fit(over)
	want := testRun{pkgs: []string{allPackagesArg}, tests: []string{testX}, fromRoot: true}
	if diff := cmp.Diff(want, got, cmp.AllowUnexported(testRun{})); diff != "" {
		t.Errorf("fit(command of %d bytes) mismatch (-want +got):\n%s", maxCommandLine+1, diff)
	}
}
