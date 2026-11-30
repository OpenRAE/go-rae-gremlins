//go:build integration && linux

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
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// TestFeatureBuildAllKillsTheWholeBuildAtTheDeadline cancels a build while the
// compiler is running -- the first build and the retry a build cut off gets
// -- and requires that no process of it survives and that it leaves no
// go-build work directory behind.
func TestFeatureBuildAllKillsTheWholeBuildAtTheDeadline(t *testing.T) {
	t.Parallel()
	modRoot := slowModule(t)
	workDir := t.TempDir()

	start := time.Now()
	_, errs := schemata.BuildAll(context.Background(), cfgFor(modRoot, workDir, "", time.Second), nil, []string{"slow"})
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("BuildAll returned after %s with a 1s timeout and one retry", elapsed)
	}
	if !errors.Is(errs["slow"], context.DeadlineExceeded) {
		t.Fatalf("error %v, want the deadline", errs["slow"])
	}

	// A killed process can take a moment to leave the process table.
	var left []string
	for deadline := time.Now().Add(500 * time.Millisecond); ; time.Sleep(50 * time.Millisecond) {
		if left = processesUnder(t, workDir); len(left) == 0 || time.Now().After(deadline) {
			break
		}
	}
	if len(left) > 0 {
		t.Errorf("processes of the cancelled build survive:\n%s", strings.Join(left, "\n"))
	}

	err := filepath.WalkDir(workDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && strings.HasPrefix(d.Name(), "go-build") {
			t.Errorf("leftover work directory %s", path)

			return filepath.SkipDir
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
