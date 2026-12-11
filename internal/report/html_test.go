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

package report_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/log"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
	"github.com/OpenRAE/go-rae-gremlins/internal/report"
	"github.com/OpenRAE/go-rae-gremlins/internal/report/internal"
)

// viewerSHA256 is the SHA-256 digest of the vendored viewer bundle that
// internal/report/viewer/README.md records.
const viewerSHA256 = "751fb010242b0b44e32d84fe7fe0b9ff1da182823b94f59f5c52b001fcfc163b"

const (
	htmlSource = "package p\n\nvar a = 1 >= 2\n"
	htmlModule = "example.com/p"
)

// The types below decode the payload of the report. encoding/json matches the
// camel-case keys of the schema to the field names.
type mtePosition struct {
	Line   int
	Column int
}

type mteLocation struct {
	Start mtePosition
	End   mtePosition
}

type mteMutant struct {
	ID           string
	MutatorName  string
	Status       string
	StatusReason string
	Location     mteLocation
}

type mteFile struct {
	Language string
	Source   string
	Mutants  []mteMutant
}

type mteThresholds struct {
	High int
	Low  int
}

type mteReport struct {
	SchemaVersion string
	Files         map[string]mteFile
	Thresholds    mteThresholds
}

var (
	dataBlock   = regexp.MustCompile(`(?s)<script id="report-data" type="application/json">(.*?)</script>`)
	inlineBlock = regexp.MustCompile(`(?s)<script>(.*?)</script>`)
	cspContent  = regexp.MustCompile(`<meta http-equiv="Content-Security-Policy" content="([^"]*)">`)
)

func TestFeatureHTMLReportMapsEachStatus(t *testing.T) {
	testCases := map[mutator.Status]struct {
		wantStatus string
		wantReason string
		reason     string
	}{
		mutator.Killed:      {wantStatus: "Killed"},
		mutator.Lived:       {wantStatus: "Survived"},
		mutator.NotCovered:  {wantStatus: "NoCoverage"},
		mutator.NotViable:   {wantStatus: "CompileError"},
		mutator.TimedOut:    {wantStatus: "Timeout"},
		mutator.MemoryError: {wantStatus: "RuntimeError", wantReason: "Gremlins status: MEMORY ERROR. The test run passed the memory limit."},
		mutator.Skipped:     {wantStatus: "Ignored", wantReason: "Gremlins status: SKIPPED."},
		mutator.Equivalent: {
			wantStatus: "Ignored", reason: "same result",
			wantReason: "Gremlins status: EQUIVALENT. Reason: same result",
		},
		mutator.Runnable: {wantStatus: "Pending"},
	}
	if len(testCases) != len(allStatuses()) {
		t.Fatalf("the test has %d statuses, want all %d", len(testCases), len(allStatuses()))
	}
	for status, tc := range testCases {
		t.Run(status.String(), func(t *testing.T) {
			m := sourceMutant("p.go", htmlSource, 21, 23, mutator.ConditionalsBoundary, status)
			m.equivalentReason = tc.reason

			got := writeHTMLReport(t, report.Results{Module: htmlModule, Mutants: []mutator.Mutator{m}})

			want := mteReport{
				SchemaVersion: "2",
				Thresholds:    mteThresholds{High: 80, Low: 60},
				Files: map[string]mteFile{"p.go": {
					Language: "go",
					Source:   htmlSource,
					Mutants: []mteMutant{{
						ID: "1", MutatorName: "CONDITIONALS_BOUNDARY", Status: tc.wantStatus, StatusReason: tc.wantReason,
						Location: mteLocation{Start: mtePosition{3, 11}, End: mtePosition{3, 13}},
					}},
				}},
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("payload mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFeatureHTMLReportConvertsOffsetsToViewerPositions(t *testing.T) {
	testCases := map[string]struct {
		src        string
		sub        string
		start, end mtePosition
		whole      bool
	}{
		"ascii":                 {src: htmlSource, sub: ">=", start: mtePosition{3, 11}, end: mtePosition{3, 13}},
		"two-byte character":    {src: "package p\n\nvar a = \"é\" < \"f\"\n", sub: "<", start: mtePosition{3, 13}, end: mtePosition{3, 14}},
		"surrogate pair":        {src: "package p\n\nvar a = \"😀\" < \"f\"\n", sub: "<", start: mtePosition{3, 14}, end: mtePosition{3, 15}},
		"tab":                   {src: "package p\n\nfunc f(x int) {\n\tx++\n}\n", sub: "++", start: mtePosition{4, 3}, end: mtePosition{4, 5}},
		"carriage return":       {src: "package p\r\n\r\nvar a = 1 >= 2\r\n", sub: ">=", start: mtePosition{3, 11}, end: mtePosition{3, 13}},
		"line separator":        {src: "package p\n\n// a b\nvar a = 1 >= 2\n", sub: ">=", start: mtePosition{4, 11}, end: mtePosition{4, 13}},
		"range over many lines": {src: "package p\n\nfunc f() {\n\tprintln()\n}", whole: true, start: mtePosition{3, 1}, end: mtePosition{5, 2}},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			start, end := strings.Index(tc.src, "func"), len(tc.src)
			if !tc.whole {
				start = strings.Index(tc.src, tc.sub)
				end = start + len(tc.sub)
			}
			m := sourceMutant("p.go", tc.src, start, end, mutator.ArithmeticBase, mutator.Lived)

			got := writeHTMLReport(t, report.Results{Mutants: []mutator.Mutator{m}})

			want := mteLocation{Start: tc.start, End: tc.end}
			if diff := cmp.Diff(want, got.Files["p.go"].Mutants[0].Location); diff != "" {
				t.Errorf("location mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFeatureHTMLReportRejectsAnInvalidSource(t *testing.T) {
	testCases := map[string]stubMutant{
		"no source":           {status: mutator.Lived, mutantType: mutator.ArithmeticBase, position: fakePosition},
		"end before start":    sourceMutant("p.go", htmlSource, 23, 21, mutator.ArithmeticBase, mutator.Lived),
		"negative start":      sourceMutant("p.go", htmlSource, -1, 21, mutator.ArithmeticBase, mutator.Lived),
		"end after the text":  sourceMutant("p.go", htmlSource, 21, len(htmlSource)+1, mutator.ArithmeticBase, mutator.Lived),
		"start in a rune":     sourceMutant("p.go", "package p\n\nvar a = \"é\"\n", 21, 22, mutator.ArithmeticBase, mutator.Lived),
		"end in a rune":       sourceMutant("p.go", "package p\n\nvar a = \"é\"\n", 19, 21, mutator.ArithmeticBase, mutator.Lived),
		"invalid UTF-8 text":  sourceMutant("p.go", "package p\n\nvar a = \"\xff\" < 2\n", 24, 25, mutator.ArithmeticBase, mutator.Lived),
		"empty physical name": sourceMutant("", htmlSource, 21, 23, mutator.ArithmeticBase, mutator.Lived),
	}
	for name, m := range testCases {
		t.Run(name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "report.html")
			isolateConfig(t)
			configuration.Set(configuration.UnleashHTMLReportKey, output)
			initSilentLog(t)

			err := report.Do(report.Results{Mutants: []mutator.Mutator{m}})

			if err == nil {
				t.Error("Do() error = nil, want an error for the invalid source")
			}
			if _, statErr := os.Stat(output); statErr == nil {
				t.Errorf("report file %q exists, want no file", output)
			}
		})
	}
}

func TestFeatureHTMLReportGivesStableIDs(t *testing.T) {
	a := sourceMutant("p.go", htmlSource, 21, 23, mutator.ConditionalsBoundary, mutator.Lived)
	b := sourceMutant("p.go", htmlSource, 21, 23, mutator.ConditionalsNegation, mutator.Killed)
	c := sourceMutant("a.go", htmlSource, 21, 23, mutator.ConditionalsBoundary, mutator.Killed)

	first := writeHTMLReport(t, report.Results{Mutants: []mutator.Mutator{a, b, c}})
	second := writeHTMLReport(t, report.Results{Mutants: []mutator.Mutator{c, b, a}})

	if diff := cmp.Diff(first, second); diff != "" {
		t.Errorf("payload depends on the order of the mutants (-first +second):\n%s", diff)
	}
	ids := map[string]bool{}
	for _, f := range first.Files {
		for _, m := range f.Mutants {
			if ids[m.ID] {
				t.Errorf("ID %q is not unique", m.ID)
			}
			ids[m.ID] = true
		}
	}
	if len(ids) != 3 {
		t.Errorf("payload has %d IDs, want 3", len(ids))
	}
}

func TestFeatureHTMLReportPayloadMatchesTheSchema(t *testing.T) {
	var ms []mutator.Mutator
	for i, s := range allStatuses() {
		m := sourceMutant("dir/p.go", htmlSource, 21, 23, mutator.Types[i%len(mutator.Types)], s)
		m.equivalentReason = "reason"
		ms = append(ms, m)
	}
	page := renderHTML(t, report.Results{Module: htmlModule, Mutants: ms})
	data := dataBlock.FindSubmatch(page)
	if data == nil {
		t.Fatal("report has no data block")
	}
	payload, err := jsonschema.UnmarshalJSON(bytes.NewReader(data[1]))
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}

	if err := reportSchema(t).Validate(payload); err != nil {
		t.Errorf("payload does not match the schema: %v", err)
	}
}

func TestFeatureHTMLReportKeepsHostileTextAsData(t *testing.T) {
	const hostile = "</script><script>alert(1)</script><!--<script>"
	src := "package p\n\n// " + hostile + " \nvar a = 1 >= 2\n"
	start := strings.Index(src, ">=")
	m := sourceMutant("dir/"+hostile+".go", src, start, start+2, mutator.ConditionalsBoundary, mutator.Equivalent)
	m.equivalentReason = hostile

	page := renderHTML(t, report.Results{Module: hostile, Mutants: []mutator.Mutator{m}})

	if got := bytes.Count(page, []byte("<script")); got != 3 {
		t.Errorf("report has %d script tags, want 3: the viewer, the data, and the bootstrap", got)
	}
	got := decodePayload(t, page)
	f, ok := got.Files["dir/"+hostile+".go"]
	if !ok {
		t.Fatalf("payload files = %v, want the hostile file name", got.Files)
	}
	if f.Source != src {
		t.Errorf("source = %q, want %q", f.Source, src)
	}
	if want := "Gremlins status: EQUIVALENT. Reason: " + hostile; f.Mutants[0].StatusReason != want {
		t.Errorf("status reason = %q, want %q", f.Mutants[0].StatusReason, want)
	}
}

func TestFeatureHTMLReportEmbedsThePinnedViewerOffline(t *testing.T) {
	page := renderHTML(t, report.Results{Mutants: []mutator.Mutator{
		sourceMutant("p.go", htmlSource, 21, 23, mutator.ConditionalsBoundary, mutator.Lived),
	}})
	scripts := inlineBlock.FindAllSubmatch(page, -1)
	if len(scripts) != 2 {
		t.Fatalf("report has %d inline scripts, want the viewer and the bootstrap", len(scripts))
	}
	viewer := sha256.Sum256(scripts[0][1])
	if got := hex.EncodeToString(viewer[:]); got != viewerSHA256 {
		t.Errorf("viewer SHA-256 = %s, want the pinned %s", got, viewerSHA256)
	}
	csp := cspContent.FindSubmatch(page)
	if csp == nil {
		t.Fatal("report has no content security policy")
	}
	policy := html.UnescapeString(string(csp[1]))
	for _, directive := range []string{"default-src 'none'", "connect-src 'none'", "base-uri 'none'", "form-action 'none'"} {
		if !strings.Contains(policy, directive) {
			t.Errorf("policy %q does not contain %q", policy, directive)
		}
	}
	for _, s := range scripts {
		sum := sha256.Sum256(s[1])
		if want := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"; !strings.Contains(policy, want) {
			t.Errorf("policy %q does not allow the inline script with hash %s", policy, want)
		}
	}
	if strings.Contains(policy, "unsafe-eval") {
		t.Errorf("policy %q allows eval", policy)
	}
	if !bytes.Contains(page, []byte("Third-party notices")) || !bytes.Contains(page, []byte("Tailwind Labs")) {
		t.Error("report does not show the third-party notices")
	}
}

func TestFeatureHTMLReportShowsTheGremlinsMetrics(t *testing.T) {
	testCases := map[string]struct {
		dryRun  bool
		want    []string
		notWant []string
	}{
		"full run": {
			want: []string{
				"Gremlins test efficacy: 50.00%", "Gremlins mutations coverage: 66.67%",
				"counts TIMED OUT mutants as detected",
			},
			notWant: []string{"Dry run"},
		},
		"dry run": {
			dryRun:  true,
			want:    []string{"Dry run: no mutant test ran.", "Gremlins mutations coverage: 75.00%"},
			notWant: []string{"Gremlins test efficacy"},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			statuses := []mutator.Status{mutator.Killed, mutator.Lived, mutator.NotCovered, mutator.TimedOut}
			if tc.dryRun {
				statuses = []mutator.Status{mutator.Runnable, mutator.Runnable, mutator.Runnable, mutator.NotCovered}
			}
			var ms []mutator.Mutator
			for _, s := range statuses {
				ms = append(ms, sourceMutant("p.go", htmlSource, 21, 23, mutator.ConditionalsBoundary, s))
			}
			isolateConfig(t)
			configuration.Set(configuration.UnleashDryRunKey, tc.dryRun)

			page := string(renderHTMLWithConfig(t, report.Results{Mutants: ms}))

			for _, w := range tc.want {
				if !strings.Contains(page, w) {
					t.Errorf("report does not contain %q", w)
				}
			}
			for _, w := range tc.notWant {
				if strings.Contains(page, w) {
					t.Errorf("report contains %q", w)
				}
			}
		})
	}
}

func TestFeatureHTMLReportKeepsTheJSONReport(t *testing.T) {
	ms := []mutator.Mutator{
		sourceMutant("p.go", htmlSource, 21, 23, mutator.ConditionalsBoundary, mutator.Lived),
		sourceMutant("q.go", htmlSource, 21, 23, mutator.ConditionalsNegation, mutator.Killed),
	}
	dir := t.TempDir()
	read := func(page string) internal.OutputResult {
		t.Helper()
		isolateConfig(t)
		initSilentLog(t)
		output := filepath.Join(dir, "findings.json")
		configuration.Set(configuration.UnleashOutputKey, output)
		configuration.Set(configuration.UnleashHTMLReportKey, page)
		if err := report.Do(report.Results{Module: htmlModule, Mutants: ms}); err != nil {
			t.Fatalf("Do() error = %v", err)
		}
		//nolint:gosec // test code reading test output file
		data, err := os.ReadFile(output)
		if err != nil {
			t.Fatalf("read JSON report: %v", err)
		}
		var got internal.OutputResult
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("decode JSON report: %v", err)
		}

		return got
	}

	want := read("")
	got := read(filepath.Join(dir, "report.html"))

	opts := []cmp.Option{cmpopts.SortSlices(sortOutputFile), cmpopts.SortSlices(sortMutation)}
	if diff := cmp.Diff(want, got, opts...); diff != "" {
		t.Errorf("JSON report changes with the HTML report (-without +with):\n%s", diff)
	}
}

func TestFeatureHTMLReportWritesNothingWithoutMutants(t *testing.T) {
	output := filepath.Join(t.TempDir(), "report.html")
	isolateConfig(t)
	configuration.Set(configuration.UnleashHTMLReportKey, output)
	initSilentLog(t)

	if err := report.Do(report.Results{}); err != nil {
		t.Fatalf("Do() error = %v, want nil", err)
	}

	if _, err := os.Stat(output); err == nil {
		t.Errorf("report file %q exists, want no file", output)
	}
}

func TestFeatureHTMLReportFileIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file access uses ACLs, not mode bits")
	}
	output := filepath.Join(t.TempDir(), "report.html")
	isolateConfig(t)
	configuration.Set(configuration.UnleashHTMLReportKey, output)
	initSilentLog(t)
	m := sourceMutant("p.go", htmlSource, 21, 23, mutator.ConditionalsBoundary, mutator.Lived)

	if err := report.Do(report.Results{Mutants: []mutator.Mutator{m}}); err != nil {
		t.Fatalf("Do() error = %v", err)
	}

	info, err := os.Stat(output)
	if err != nil {
		t.Fatalf("stat report: %v", err)
	}
	if got := info.Mode().Perm(); got&0o077 != 0 {
		t.Errorf("report mode = %v, want no access for group and others", got)
	}
}

func TestFeatureHTMLReportRejectsAnUnsafeDestination(t *testing.T) {
	testCases := map[string]struct {
		setup func(t *testing.T, srcDir string) (page, jsonOut string)
	}{
		"same path as the JSON report": {
			setup: func(t *testing.T, _ string) (string, string) {
				t.Helper()
				out := filepath.Join(t.TempDir(), "out")

				return out, out
			},
		},
		"same file as the JSON report by another path": {
			setup: func(t *testing.T, _ string) (string, string) {
				t.Helper()
				dir := t.TempDir()
				out := filepath.Join(dir, "out")
				writeFile(t, out, "old")
				link := filepath.Join(dir, "link")
				if err := os.Link(out, link); err != nil {
					t.Skipf("hard links are not available: %v", err)
				}

				return link, out
			},
		},
		"a reported source file": {
			setup: func(t *testing.T, srcDir string) (string, string) {
				t.Helper()

				return filepath.Join(srcDir, "dir", "p.go"), ""
			},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			srcDir := t.TempDir()
			writeFile(t, filepath.Join(srcDir, "dir", "p.go"), htmlSource)
			page, jsonOut := tc.setup(t, srcDir)
			isolateConfig(t)
			configuration.Set(configuration.UnleashHTMLReportKey, page)
			configuration.Set(configuration.UnleashOutputKey, jsonOut)
			initSilentLog(t)
			m := sourceMutant("dir/p.go", htmlSource, 21, 23, mutator.ConditionalsBoundary, mutator.Lived)
			before := readDir(t, srcDir)

			err := report.Do(report.Results{SourceDir: srcDir, Mutants: []mutator.Mutator{m}})

			if err == nil || !strings.Contains(err.Error(), "html") {
				t.Errorf("Do() error = %v, want an error about the HTML report", err)
			}
			if diff := cmp.Diff(before, readDir(t, srcDir)); diff != "" {
				t.Errorf("source directory changed (-before +after):\n%s", diff)
			}
			if jsonOut != "" {
				//nolint:gosec // test code reading test output file
				if data, err := os.ReadFile(jsonOut); err == nil && string(data) != "old" {
					t.Errorf("JSON report %q was written, want no write before the check", jsonOut)
				}
			}
		})
	}
}

func TestRegressionHTMLReportReturnsWriteErrors(t *testing.T) {
	output := filepath.Join(t.TempDir(), "missing-parent", "report.html")
	isolateConfig(t)
	configuration.Set(configuration.UnleashHTMLReportKey, output)
	initSilentLog(t)
	m := sourceMutant("p.go", htmlSource, 21, 23, mutator.ConditionalsBoundary, mutator.Lived)

	err := report.Do(report.Results{Mutants: []mutator.Mutator{m}})

	if err == nil || !strings.Contains(err.Error(), output) {
		t.Errorf("Do() error = %v, want an error that names %q", err, output)
	}
}

// allStatuses returns each mutator.Status.
func allStatuses() []mutator.Status {
	var all []mutator.Status
	for s := mutator.NotCovered; s <= mutator.Equivalent; s++ {
		all = append(all, s)
	}

	return all
}

// sourceMutant returns a stub mutant with the source text and the byte range
// start to end in the file name.
func sourceMutant(name, text string, start, end int, mt mutator.Type, s mutator.Status) stubMutant {
	return stubMutant{
		status: s, mutantType: mt, position: fakePosition,
		source: mutator.Source{File: name, Text: []byte(text), Start: start, End: end},
	}
}

// writeHTMLReport writes the HTML report of results with no other settings,
// and returns its payload.
func writeHTMLReport(t *testing.T, results report.Results) mteReport {
	t.Helper()

	return decodePayload(t, renderHTML(t, results))
}

// renderHTML writes the HTML report of results with no other settings and
// returns the file.
func renderHTML(t *testing.T, results report.Results) []byte {
	t.Helper()
	isolateConfig(t)

	return renderHTMLWithConfig(t, results)
}

// renderHTMLWithConfig writes the HTML report of results with the current
// settings and returns the file.
func renderHTMLWithConfig(t *testing.T, results report.Results) []byte {
	t.Helper()
	output := filepath.Join(t.TempDir(), "report.html")
	configuration.Set(configuration.UnleashHTMLReportKey, output)
	initSilentLog(t)
	if err := report.Do(results); err != nil {
		t.Fatalf("Do() error = %v, want nil", err)
	}
	//nolint:gosec // test code reading test output file
	page, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("read HTML report: %v", err)
	}

	return page
}

func decodePayload(t *testing.T, page []byte) mteReport {
	t.Helper()
	data := dataBlock.FindSubmatch(page)
	if data == nil {
		t.Fatal("report has no data block")
	}
	var got mteReport
	if err := json.Unmarshal(data[1], &got); err != nil {
		t.Fatalf("decode payload: %v", err)
	}

	return got
}

func reportSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	c := jsonschema.NewCompiler()
	schema, err := c.Compile("testdata/mutation-testing-report-schema.json")
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}

	return schema
}

func initSilentLog(t *testing.T) {
	t.Helper()
	log.Init(&bytes.Buffer{}, &bytes.Buffer{})
	t.Cleanup(log.Reset)
}

func writeFile(t *testing.T, name, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatalf("create %s: %v", filepath.Dir(name), err)
	}
	if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// readDir returns the content of each file under dir by path, and the
// target of each symbolic link. It does not follow links.
func readDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			files[p] = "link to " + target

			return err
		}
		//nolint:gosec // test code reading test files
		data, err := os.ReadFile(p)
		files[p] = string(data)

		return err
	})
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}

	return files
}

func TestRegressionHTMLReportRejectsFileNamesThatTheViewerMerges(t *testing.T) {
	output := filepath.Join(t.TempDir(), "report.html")
	isolateConfig(t)
	configuration.Set(configuration.UnleashHTMLReportKey, output)
	initSilentLog(t)
	ms := []mutator.Mutator{
		sourceMutant("pkg/a.go", htmlSource, 21, 23, mutator.ConditionalsBoundary, mutator.Lived),
		sourceMutant(`pkg\a.go`, htmlSource, 21, 23, mutator.ConditionalsBoundary, mutator.Killed),
	}

	err := report.Do(report.Results{Mutants: ms})

	if err == nil || !strings.Contains(err.Error(), `pkg\a.go`) {
		t.Errorf("Do() error = %v, want an error that names the merged file", err)
	}
	if _, statErr := os.Stat(output); statErr == nil {
		t.Errorf("report file %q exists, want no file", output)
	}
}

// TestRegressionReportsDoNotWriteThroughLinks checks that neither report
// writes through a symbolic link or into another link of a hard-linked file,
// and that Gremlins rejects aliases of the two destinations before it writes
// either report.
func TestRegressionReportsDoNotWriteThroughLinks(t *testing.T) {
	type paths struct{ json, html, victim string }
	symlink := func(t *testing.T, target, name string) {
		t.Helper()
		if err := os.Symlink(target, name); err != nil {
			t.Skipf("symbolic links are not available: %v", err)
		}
	}
	testCases := map[string]struct {
		setup   func(t *testing.T, dir string) paths
		wantErr bool
	}{
		"JSON report at a symbolic link": {
			setup: func(t *testing.T, dir string) paths {
				t.Helper()
				victim := filepath.Join(dir, "victim")
				writeFile(t, victim, "keep")
				symlink(t, victim, filepath.Join(dir, "out.json"))

				return paths{json: filepath.Join(dir, "out.json"), victim: victim}
			},
			wantErr: true,
		},
		"HTML report at a symbolic link": {
			setup: func(t *testing.T, dir string) paths {
				t.Helper()
				victim := filepath.Join(dir, "victim")
				writeFile(t, victim, "keep")
				symlink(t, victim, filepath.Join(dir, "out.html"))

				return paths{html: filepath.Join(dir, "out.html"), victim: victim}
			},
			wantErr: true,
		},
		"HTML report at a directory": {
			setup: func(t *testing.T, dir string) paths {
				t.Helper()
				out := filepath.Join(dir, "out.html")
				if err := os.Mkdir(out, 0o700); err != nil {
					t.Fatalf("create %s: %v", out, err)
				}

				return paths{html: out}
			},
			wantErr: true,
		},
		"HTML report at a dangling link to the new JSON report": {
			setup: func(t *testing.T, dir string) paths {
				t.Helper()
				jsonOut := filepath.Join(dir, "out.json")
				symlink(t, jsonOut, filepath.Join(dir, "out.html"))

				return paths{json: jsonOut, html: filepath.Join(dir, "out.html")}
			},
			wantErr: true,
		},
		"new reports in one directory by two names": {
			setup: func(t *testing.T, dir string) paths {
				t.Helper()
				reports := filepath.Join(dir, "reports")
				if err := os.Mkdir(reports, 0o700); err != nil {
					t.Fatalf("create %s: %v", reports, err)
				}
				symlink(t, reports, filepath.Join(dir, "alias"))

				return paths{json: filepath.Join(reports, "out"), html: filepath.Join(dir, "alias", "out")}
			},
			wantErr: true,
		},
		"hard-linked JSON report": {
			setup: func(t *testing.T, dir string) paths {
				t.Helper()
				victim := filepath.Join(dir, "victim")
				writeFile(t, victim, "keep")
				if err := os.Link(victim, filepath.Join(dir, "out.json")); err != nil {
					t.Skipf("hard links are not available: %v", err)
				}

				return paths{json: filepath.Join(dir, "out.json"), victim: victim}
			},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			p := tc.setup(t, dir)
			isolateConfig(t)
			configuration.Set(configuration.UnleashOutputKey, p.json)
			configuration.Set(configuration.UnleashHTMLReportKey, p.html)
			initSilentLog(t)
			m := sourceMutant("p.go", htmlSource, 21, 23, mutator.ConditionalsBoundary, mutator.Lived)
			before := readDir(t, dir)

			err := report.Do(report.Results{Mutants: []mutator.Mutator{m}})

			if tc.wantErr {
				if err == nil {
					t.Error("Do() error = nil, want an error for the destination")
				}
				if diff := cmp.Diff(before, readDir(t, dir)); diff != "" {
					t.Errorf("files changed (-before +after):\n%s", diff)
				}

				return
			}
			if err != nil {
				t.Fatalf("Do() error = %v, want nil", err)
			}
			if data, err := os.ReadFile(p.victim); err != nil || string(data) != "keep" {
				t.Errorf("linked file = %q, %v, want it unchanged", data, err)
			}
		})
	}
}
