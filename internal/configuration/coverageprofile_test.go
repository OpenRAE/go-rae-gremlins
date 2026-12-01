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

package configuration

import (
	"strings"
	"testing"
)

const (
	envCoverageProfile  = "GREMLINS_UNLEASH_COVERAGE_PROFILE"
	envCoverageElapsed  = "GREMLINS_UNLEASH_COVERAGE_ELAPSED"
	flagCoverageProfile = "--coverage-profile=cover.out"
	flagCoverageElapsed = "--coverage-elapsed=2m"
)

// TestFeatureValidateRejectsInvalidCoverageProfileSettings checks that
// Validate rejects each invalid value and each incomplete pair of the
// coverage profile settings, from each configuration source (issue #252).
func TestFeatureValidateRejectsInvalidCoverageProfileSettings(t *testing.T) {
	testCases := []struct {
		env     map[string]string
		name    string
		config  string
		flags   []string
		wantKey string
	}{
		{
			name:    "profile without elapsed from file",
			config:  "unleash:\n  coverage-profile: cover.out\n",
			wantKey: UnleashCoverageElapsedKey,
		},
		{
			name:    "profile with empty elapsed from flags",
			flags:   []string{flagCoverageProfile, "--coverage-elapsed="},
			wantKey: UnleashCoverageElapsedKey,
		},
		{
			name:    "elapsed not a duration from environment",
			env:     map[string]string{envCoverageProfile: "cover.out", envCoverageElapsed: "ages"},
			wantKey: UnleashCoverageElapsedKey,
		},
		{
			name:    "elapsed without a unit from file",
			config:  "unleash:\n  coverage-profile: cover.out\n  coverage-elapsed: 90\n",
			wantKey: UnleashCoverageElapsedKey,
		},
		{
			name:    "zero elapsed from flags",
			flags:   []string{flagCoverageProfile, "--coverage-elapsed=0s"},
			wantKey: UnleashCoverageElapsedKey,
		},
		{
			name:    "negative elapsed from flags",
			flags:   []string{flagCoverageProfile, "--coverage-elapsed=-1s"},
			wantKey: UnleashCoverageElapsedKey,
		},
		{
			name:    "elapsed without profile from flag",
			flags:   []string{flagCoverageElapsed},
			wantKey: UnleashCoverageElapsedKey,
		},
		{
			name:    "peak memory without profile from file",
			config:  "unleash:\n  coverage-peak-memory: 300M\n",
			wantKey: UnleashCoveragePeakMemoryKey,
		},
		{
			name: "peak memory not a size from flags",
			flags: []string{
				flagCoverageProfile, flagCoverageElapsed, "--coverage-peak-memory=lots",
			},
			wantKey: UnleashCoveragePeakMemoryKey,
		},
		{
			name: "zero peak memory from flags",
			flags: []string{
				flagCoverageProfile, flagCoverageElapsed, "--coverage-peak-memory=0",
			},
			wantKey: UnleashCoveragePeakMemoryKey,
		},
		{
			name:    "profile list from file",
			config:  "unleash:\n  coverage-profile: [cover.out]\n  coverage-elapsed: 2m\n",
			wantKey: UnleashCoverageProfileKey,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			initIsolated(t, writeConfig(t, tc.config))
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			bindFlags(t, tc.flags)

			err := Validate()
			if err == nil {
				t.Fatal("Validate() error = nil, want an invalid-value error")
			}
			if !strings.Contains(err.Error(), `"`+tc.wantKey+`"`) {
				t.Errorf("Validate() error = %q, want it to name key %q", err, tc.wantKey)
			}
		})
	}
}

// TestFeatureValidateAcceptsCoverageProfileSettings checks that Validate
// accepts the complete settings from any mix of sources, and the empty
// defaults of the configuration reference.
func TestFeatureValidateAcceptsCoverageProfileSettings(t *testing.T) {
	testCases := []struct {
		env    map[string]string
		name   string
		config string
		flags  []string
	}{
		{
			name: "empty defaults from file",
			config: "unleash:\n  coverage-profile: \"\"\n  coverage-elapsed: \"\"\n" +
				"  coverage-peak-memory: \"\"\n",
		},
		{
			name:   "profile and elapsed from file",
			config: "unleash:\n  coverage-profile: cover.out\n  coverage-elapsed: 2m42s\n",
		},
		{
			name: "all settings from flags",
			flags: []string{
				flagCoverageProfile, "--coverage-elapsed=90s", "--coverage-peak-memory=300M",
			},
		},
		{
			name:  "profile from environment and elapsed from flag",
			env:   map[string]string{envCoverageProfile: "cover.out"},
			flags: []string{"--coverage-elapsed=1ms"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			initIsolated(t, writeConfig(t, tc.config))
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			bindFlags(t, tc.flags)

			if err := Validate(); err != nil {
				t.Errorf("Validate() error = %v, want nil", err)
			}
		})
	}
}
