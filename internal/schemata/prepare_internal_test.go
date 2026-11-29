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
	"testing"
)

// TestFeatureNetFailedNetsTheCandidatesOfAFailedPackage nets each still-placed
// candidate of a package whose build, null run, or rewritten files failed,
// and keeps the candidates of the other packages and a reason given first.
func TestFeatureNetFailedNetsTheCandidatesOfAFailedPackage(t *testing.T) {
	t.Parallel()
	const writeErr = "schemata: write p/p.go: permission denied"
	testCases := map[string]struct {
		failed  map[string]string
		reasons []string
		want    []string
	}{
		"package_write_failed": {
			failed:  map[string]string{modP: writeErr},
			reasons: []string{"", "", ""},
			want:    []string{writeErr, writeErr, ""},
		},
		"other_package_failed": {
			failed:  map[string]string{"m/q": buildFailed},
			reasons: []string{"", "", ""},
			want:    []string{"", "", buildFailed},
		},
		"earlier_reason_kept": {
			failed:  map[string]string{modP: buildFailed},
			reasons: []string{"no site", "", ""},
			want:    []string{"no site", buildFailed, ""},
		},
		"nothing_failed": {
			reasons: []string{"", "", ""},
			want:    []string{"", "", ""},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &preparer{
				cands:   make([]Candidate, 3),
				reasons: tc.reasons,
				pkgOf:   []string{modP, modP, "m/q"},
			}
			p.netFailed(tc.failed)
			for i, want := range tc.want {
				if p.reasons[i] != want {
					t.Errorf("candidate %d (%s): reason %q, want %q", i, p.pkgOf[i], p.reasons[i], want)
				}
			}
		})
	}
}
