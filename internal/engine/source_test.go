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

package engine_test

import (
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/coverage"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine"
	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
)

// TestFeatureRunKeepsTheSourceOnlyForTheHTMLReport checks that the mutants
// carry the original source of their file only when the HTML report is on,
// and that the results name the scan directory.
func TestFeatureRunKeepsTheSourceOnlyForTheHTMLReport(t *testing.T) {
	const fileName = "dir/p.go"
	const src = "package p\n\nvar a = 1 >= 2\n"
	testCases := map[string]struct {
		htmlReport string
		wantText   string
	}{
		"html report on":  {htmlReport: "report.html", wantText: src},
		"html report off": {htmlReport: "", wantText: ""},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			viperSet(map[string]any{
				configuration.UnleashDryRunKey:     true,
				configuration.UnleashHTMLReportKey: tc.htmlReport,
			})
			defer viperReset()
			mod := gomodule.GoModule{Name: expectedModule, Root: "root", CallingDir: subDir}
			sys := fstest.MapFS{fileName: {Data: []byte(src)}}
			mut := engine.New(mod, engine.CodeData{Cov: coverage.Profile{}}, newJobDealerStub(t), engine.WithDirFs(sys))
			res := runEngine(t, mut)

			if want := filepath.Join("root", subDir); res.SourceDir != want {
				t.Errorf("SourceDir = %q, want %q", res.SourceDir, want)
			}
			if len(res.Mutants) == 0 {
				t.Fatal("Run() gave no mutants, want at least one")
			}
			for _, m := range res.Mutants {
				checkKeptSource(t, m, fileName, tc.wantText)
			}
		})
	}
}

// checkKeptSource checks the source of m. An empty wantText means that the
// engine kept no source.
func checkKeptSource(t *testing.T, m mutator.Mutator, fileName, wantText string) {
	t.Helper()
	s := m.Source()
	if string(s.Text) != wantText {
		t.Errorf("Source().Text of %s = %q, want %q", m.Position(), s.Text, wantText)
	}
	if wantText != "" && s.File != fileName {
		t.Errorf("Source().File of %s = %q, want %q", m.Position(), s.File, fileName)
	}
}
