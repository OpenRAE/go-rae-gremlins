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

package schemata_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// TestFeaturePrepareSlowBuildPlacesEveryMutant builds the twopkgs fixture with each
// package's build taking a long time within the bound of the build, and
// requires every mutant placed.
func TestFeaturePrepareSlowBuildPlacesEveryMutant(t *testing.T) {
	t.Parallel()
	mod := twoPkgsModule(t)
	c := streamCandidates(t, mod)
	f := &fakeBuilds{realOnNil: true, answer: func(ctx context.Context, pkg string, _ int) error {
		return slowFor(ctx, pkg, 200*time.Millisecond)
	}}
	runs := &nullRuns{mod: mod}
	plan, err := schemata.PrepareWith(context.Background(), cfgFor(mod.root, t.TempDir(), "", time.Minute), c.in, runs.run, f.build)
	if err != nil {
		t.Fatal(err)
	}
	checkAccounting(t, c.in, plan)
	if len(plan.Netted) != 0 || len(plan.Placed) != len(c.in) {
		t.Errorf("placed %d, netted %d (%v); want all %d placed", len(plan.Placed), len(plan.Netted), byPkg(c, plan).reasons, len(c.in))
	}
}

// TestFeaturePrepareNetsABuildThatTimesOutTwice gives the build of every package a
// bound it cannot finish within, and requires each built twice, its mutants
// netted, and the reason's first line to say the build timed out.
func TestFeaturePrepareNetsABuildThatTimesOutTwice(t *testing.T) {
	t.Parallel()
	mod := twoPkgsModule(t)
	c := streamCandidates(t, mod)
	f := &fakeBuilds{answer: func(ctx context.Context, pkg string, _ int) error {
		return slowFor(ctx, pkg, time.Hour)
	}}
	runs := &nullRuns{mod: mod}
	plan, err := schemata.PrepareWith(context.Background(), cfgFor(mod.root, t.TempDir(), "", 50*time.Millisecond), c.in, runs.run, f.build)
	if err != nil {
		t.Fatal(err)
	}
	checkAccounting(t, c.in, plan)
	if len(plan.Placed) != 0 {
		t.Errorf("placed %d, want none", len(plan.Placed))
	}
	for _, n := range plan.Netted {
		first, _, _ := strings.Cut(n.Reason, "\n")
		if !strings.Contains(first, "timed out") || !strings.Contains(first, "retry") {
			t.Errorf("reason %q, want its first line to say the build timed out after a retry", first)
		}
		if !strings.Contains(n.Reason, context.DeadlineExceeded.Error()) {
			t.Errorf("reason %q lost the build's error", n.Reason)
		}
	}
	for _, pkg := range []string{okPkg, badPkg} {
		if c := f.callsOf(pkg); c != 2 {
			t.Errorf("%s built %d times, want 2", pkg, c)
		}
	}
}
