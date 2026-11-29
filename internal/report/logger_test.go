/*
 * Copyright 2024 The Gremlins Authors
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
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/log"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
	"github.com/OpenRAE/go-rae-gremlins/internal/report"
)

func Test_parseFilter(t *testing.T) {
	tests := []struct {
		filter string
		want   report.Filter
		err    error
	}{
		{
			filter: "lc",
			want: report.Filter{
				mutator.Lived:      struct{}{},
				mutator.NotCovered: struct{}{},
			},
		},
		{
			// 't' selects BOTH timeout kinds: a reader asking to see timed-out
			// mutants wants the ones whose run overran as much as the ones the
			// compile+run backstop claimed.
			filter: "tkvs",
			want: report.Filter{
				mutator.TimedOut:    struct{}{},
				mutator.RunTimedOut: struct{}{},
				mutator.Killed:      struct{}{},
				mutator.NotViable:   struct{}{},
				mutator.Skipped:     struct{}{},
			},
		},
		{
			filter: "r",
			want: report.Filter{
				mutator.Runnable: struct{}{},
			},
		},

		{
			filter: "e",
			want: report.Filter{
				mutator.Errored: struct{}{},
			},
		},
		{
			filter: "",
		},
		{
			filter: "lnc",
			want:   nil,
			err:    report.ErrInvalidFilter,
		},
	}
	for _, tt := range tests {
		t.Run(tt.filter, func(t *testing.T) {
			got, err := report.ParseFilter(tt.filter)
			if !errors.Is(err, tt.err) {
				t.Errorf("ParseFilter() error = %v, wantErr %v", err, tt.err)
			}

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ParseFilter() got = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseDiffFilter(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		input      string
		wantFilter report.Filter
		wantErr    error
	}{
		"should_return_nil_when_input_is_empty": {
			input: "",
		},
		"should_return_error_when_input_contains_invalid_character": {
			input:   "x",
			wantErr: report.ErrInvalidDiffFilter,
		},
		"should_return_error_when_invalid_character_is_mixed_with_valid": {
			input:   "lx",
			wantErr: report.ErrInvalidDiffFilter,
		},
		"should_return_filter_with_lived_when_input_is_l": {
			input:      "l",
			wantFilter: report.Filter{mutator.Lived: struct{}{}},
		},
		"should_return_filter_with_killed_when_input_is_k": {
			input:      "k",
			wantFilter: report.Filter{mutator.Killed: struct{}{}},
		},
		"should_return_filter_with_both_statuses_when_input_is_lk": {
			input:      "lk",
			wantFilter: report.Filter{mutator.Lived: struct{}{}, mutator.Killed: struct{}{}},
		},
		"should_deduplicate_repeated_characters": {
			input:      "ll",
			wantFilter: report.Filter{mutator.Lived: struct{}{}},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := report.ParseDiffFilter(tc.input)
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("ParseDiffFilter(%q) error = %v, want %v", tc.input, err, tc.wantErr)
			}

			if !reflect.DeepEqual(got, tc.wantFilter) {
				t.Errorf("ParseDiffFilter(%q) = %v, want %v", tc.input, got, tc.wantFilter)
			}
		})
	}
}

func TestLogger(t *testing.T) {
	out := &bytes.Buffer{}
	defer out.Reset()
	log.Init(out, &bytes.Buffer{})
	defer log.Reset()
	isolateConfig(t)

	m := stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsBoundary, position: fakePosition}

	configuration.Set(configuration.UnleashOutputStatusesKey, "lp")
	logger := report.NewLogger() // prints error

	logger.Mutant(m) // prints Not covered because no filter

	m.status = mutator.Killed

	configuration.Set(configuration.UnleashOutputStatusesKey, "")
	logger = report.NewLogger()

	logger.Mutant(m) // prints Killed because no filter

	configuration.Set(configuration.UnleashOutputStatusesKey, "l")
	logger = report.NewLogger()

	logger.Mutant(m) // Killed filtered

	m.status = mutator.Lived

	logger.Mutant(m) // prints Lived because no filter

	got := out.String()

	want := "output-statuses filter not applied: " + report.ErrInvalidFilter.Error() + "\n" +
		"   NOT COVERED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"        KILLED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n"

	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Mutant() output mismatch (-want +got):\n%s", diff)
	}
}

func TestLoggerOutputStatusesAndDiffStatusesTogether(t *testing.T) {
	t.Run("mutant filtered by output-statuses produces no output at all, even if diff-statuses would match", func(t *testing.T) {
		out := &bytes.Buffer{}
		errOut := &bytes.Buffer{}
		log.Init(out, errOut)
		defer log.Reset()

		isolateConfig(t)
		configuration.Set(configuration.UnleashOutputStatusesKey, "k")
		configuration.Set(configuration.UnleashOutputDiffStatusesKey, "l")

		logger := report.NewLogger()
		logger.Mutant(stubMutant{
			status:         mutator.Lived,
			mutantType:     mutator.ConditionalsBoundary,
			position:       fakePosition,
			originSnippet:  []byte("x > y\n"),
			mutatedSnippet: []byte("x >= y\n"),
		})

		if out.Len() > 0 {
			t.Errorf("Mutant() output = %q, want empty", out.String())
		}
		if errOut.Len() > 0 {
			t.Errorf("Mutant() error output = %q, want empty", errOut.String())
		}
	})

	t.Run("mutant passing output-statuses filter prints status and diff when diff-statuses matches", func(t *testing.T) {
		out := &bytes.Buffer{}
		log.Init(out, &bytes.Buffer{})
		defer log.Reset()

		isolateConfig(t)
		configuration.Set(configuration.UnleashOutputStatusesKey, "k")
		configuration.Set(configuration.UnleashOutputDiffStatusesKey, "k")

		logger := report.NewLogger()
		logger.Mutant(stubMutant{
			status:         mutator.Killed,
			mutantType:     mutator.ConditionalsBoundary,
			position:       fakePosition,
			originSnippet:  []byte("x > y\n"),
			mutatedSnippet: []byte("x >= y\n"),
		})

		got := out.String()
		statusLine := "        KILLED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n"
		if !strings.HasPrefix(got, statusLine) {
			t.Errorf("Mutant() output = %q, want prefix %q", got, statusLine)
		}
		if !strings.Contains(got, "-x > y") || !strings.Contains(got, "+x >= y") {
			t.Errorf("Mutant() output = %q, want the lines %q and %q", got, "-x > y", "+x >= y")
		}
	})
}

func TestLoggerOutputDiffStatuses(t *testing.T) {
	livedWithSnippets := stubMutant{
		status:         mutator.Lived,
		mutantType:     mutator.ConditionalsBoundary,
		position:       fakePosition,
		originSnippet:  []byte("x > y\n"),
		mutatedSnippet: []byte("x >= y\n"),
	}
	statusLine := "         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n"

	t.Run("prints diff when status matches output-diff-statuses", func(t *testing.T) {
		out := &bytes.Buffer{}
		log.Init(out, &bytes.Buffer{})
		defer log.Reset()
		isolateConfig(t)
		configuration.Set(configuration.UnleashOutputDiffStatusesKey, "l")

		logger := report.NewLogger()
		logger.Mutant(livedWithSnippets)

		got := out.String()
		if !strings.HasPrefix(got, statusLine) {
			t.Errorf("Mutant() output = %q, want prefix %q", got, statusLine)
		}
		if !strings.Contains(got, "-x > y") || !strings.Contains(got, "+x >= y") {
			t.Errorf("Mutant() output = %q, want the lines %q and %q", got, "-x > y", "+x >= y")
		}
	})

	t.Run("does not print diff when status does not match output-diff-statuses", func(t *testing.T) {
		out := &bytes.Buffer{}
		log.Init(out, &bytes.Buffer{})
		defer log.Reset()
		isolateConfig(t)
		configuration.Set(configuration.UnleashOutputDiffStatusesKey, "k")

		logger := report.NewLogger()
		logger.Mutant(livedWithSnippets)

		got := out.String()
		if got != statusLine {
			t.Errorf("Mutant() output = %q, want %q", got, statusLine)
		}
	})

	t.Run("does not print diff when output-diff-statuses is not set", func(t *testing.T) {
		isolateConfig(t)
		out := &bytes.Buffer{}
		log.Init(out, &bytes.Buffer{})
		defer log.Reset()

		logger := report.NewLogger()
		logger.Mutant(livedWithSnippets)

		got := out.String()
		if got != statusLine {
			t.Errorf("Mutant() output = %q, want %q", got, statusLine)
		}
	})
}

func TestFeatureParseFilterSelectsMemoryErrors(t *testing.T) {
	got, err := report.ParseFilter("m")
	if err != nil {
		t.Fatalf("ParseFilter(%q) = %v, want nil", "m", err)
	}
	want := report.Filter{mutator.MemoryError: struct{}{}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("ParseFilter(%q) mismatch (-want +got):\n%s", "m", diff)
	}
}
