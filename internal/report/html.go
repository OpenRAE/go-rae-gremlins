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

package report

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	_ "embed" // The viewer and its notices are embedded files.
	"encoding/base64"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
)

// viewerJS is the unchanged viewer bundle of mutation-testing-elements.
// viewer/README.md records its release and digest.
//
//go:embed viewer/mutation-test-elements.js
var viewerJS string

//go:embed viewer/THIRD_PARTY_NOTICES.txt
var viewerNotices string

// bootstrapJS gives the payload to the viewer. It parses the data block as
// JSON, so no text of the payload runs as code.
const bootstrapJS = `document.querySelector("mutation-test-report-app").report = ` +
	`JSON.parse(document.getElementById("report-data").textContent);`

// The schema version and the display bands of the viewer. The bands only
// color the viewer score. The Gremlins thresholds set the exit code.
const (
	viewerSchemaVersion = "2"
	viewerHighBand      = 80
	viewerLowBand       = 60
)

// contentPolicy allows only the two inline scripts of the report, and no
// network access.
var contentPolicy = "default-src 'none'; script-src " + scriptHash(viewerJS) + " " + scriptHash(bootstrapJS) +
	"; style-src 'unsafe-inline'; img-src data:; connect-src 'none'; base-uri 'none'; form-action 'none'"

var htmlTemplate = template.Must(template.New("report").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="{{.Policy}}">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Gremlins mutation testing report{{with .Module}}: {{.}}{{end}}</title>
<script>{{.Viewer}}</script>
</head>
<body>
<header>
<h1>Gremlins mutation testing report</h1>
{{with .Module}}<p>Module: {{.}}</p>{{end}}
{{if .DryRun}}<p>Dry run: no mutant test ran. Gremlins mutations coverage: {{.Coverage}}.</p>
{{else}}<p>Gremlins test efficacy: {{.Efficacy}}. Gremlins mutations coverage: {{.Coverage}}.</p>
{{end}}<p>The Gremlins thresholds use these values.
The viewer below calculates its mutation score with other rules:
it counts TIMED OUT mutants as detected and NOT COVERED mutants as not detected.</p>
</header>
<mutation-test-report-app title-postfix="Gremlins"></mutation-test-report-app>
<footer>
<details><summary>Third-party notices</summary><pre>{{.Notices}}</pre></details>
</footer>
<script id="report-data" type="application/json">{{.Report}}</script>
<script>{{.Bootstrap}}</script>
</body>
</html>
`))

// The types below are the part of the mutation-testing-elements report schema
// that Gremlins writes.
//
//nolint:tagliatelle // The mutation-testing-elements schema sets these camel-case keys.
type viewerReport struct {
	Files         map[string]viewerFile `json:"files"`
	SchemaVersion string                `json:"schemaVersion"`
	Thresholds    viewerThresholds      `json:"thresholds"`
}

type viewerThresholds struct {
	High int `json:"high"`
	Low  int `json:"low"`
}

type viewerFile struct {
	Language string         `json:"language"`
	Source   string         `json:"source"`
	Mutants  []viewerMutant `json:"mutants"`
}

//nolint:tagliatelle // The mutation-testing-elements schema sets these camel-case keys.
type viewerMutant struct {
	ID           string         `json:"id"`
	MutatorName  string         `json:"mutatorName"`
	Status       string         `json:"status"`
	StatusReason string         `json:"statusReason,omitempty"`
	Location     viewerLocation `json:"location"`
}

type viewerLocation struct {
	Start viewerPosition `json:"start"`
	End   viewerPosition `json:"end"`
}

// viewerPosition is a one-based line and a one-based column in UTF-16 code
// units, as the viewer counts them.
type viewerPosition struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

type htmlPage struct {
	Report    viewerReport
	Viewer    template.JS
	Bootstrap template.JS
	Policy    string
	Module    string
	Efficacy  string
	Coverage  string
	Notices   string
	DryRun    bool
}

// sourceMutant is a mutant and its source.
type sourceMutant struct {
	m   mutator.Mutator
	src mutator.Source
}

// htmlReport writes the HTML report to the configured path. It returns nil
// when no path is configured.
func (r *reportStatus) htmlReport() error {
	output := configuration.Get[string](configuration.UnleashHTMLReportKey)
	if output == "" {
		return nil
	}
	report, err := r.viewerReport()
	if err != nil {
		return fmt.Errorf("html report: %w", err)
	}
	page := htmlPage{
		Report: report,
		//nolint:gosec // The viewer is the embedded upstream bundle, not input.
		Viewer:    template.JS(viewerJS),
		Bootstrap: bootstrapJS,
		Policy:    contentPolicy,
		Module:    r.module,
		Efficacy:  percent(r.tEfficacy),
		Coverage:  percent(r.mCovered),
		Notices:   viewerNotices,
		DryRun:    r.isDryRun(),
	}
	var buf bytes.Buffer
	if err := htmlTemplate.Execute(&buf, page); err != nil {
		return fmt.Errorf("html report: %w", err)
	}
	if err := writeReportFile(output, 0o600, buf.Bytes()); err != nil {
		return fmt.Errorf("html report: %w", err)
	}

	return nil
}

// checkDestinations returns an error, before any report is written, when a
// report destination is not a regular file, or when the HTML report would
// write the JSON report or a reported source file.
func (r *reportStatus) checkDestinations() error {
	jsonOut := configuration.Get[string](configuration.UnleashOutputKey)
	if jsonOut != "" {
		if err := checkReportDestination(jsonOut); err != nil {
			return err
		}
	}
	output := configuration.Get[string](configuration.UnleashHTMLReportKey)
	if output == "" {
		return nil
	}
	if err := checkReportDestination(output); err != nil {
		return fmt.Errorf("html report: %w", err)
	}
	if jsonOut != "" && sameFile(output, jsonOut) {
		return fmt.Errorf("html report %q: the JSON report uses the same file", output)
	}
	checked := make(map[string]bool)
	for _, m := range r.mutants {
		name := m.Source().File
		if name == "" || checked[name] {
			continue
		}
		checked[name] = true
		if sameFile(output, filepath.Join(r.sourceDir, filepath.FromSlash(name))) {
			return fmt.Errorf("html report %q: the file is a reported source file", output)
		}
	}

	return nil
}

// sameFile reports whether the paths a and b name the same file. Paths of
// files that do not exist yet are the same when their directories, with the
// links resolved, and their names are the same.
func sameFile(a, b string) bool {
	if resolveDir(a) == resolveDir(b) {
		return true
	}
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)

	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// resolveDir returns the absolute path of name with the symbolic links of its
// directory resolved. It returns the cleaned path when they cannot be resolved.
func resolveDir(name string) string {
	abs, err := filepath.Abs(name)
	if err != nil {
		return filepath.Clean(name)
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return abs
	}

	return filepath.Join(dir, filepath.Base(abs))
}

// viewerName returns the file name that the pinned viewer uses for name. The
// viewer splits names at slashes and backslashes and drops empty parts.
func viewerName(name string) string {
	return strings.Join(strings.FieldsFunc(name, func(r rune) bool { return r == '/' || r == '\\' }), "/")
}

// viewerReport returns the payload of the viewer. The IDs follow the order of
// the file, the range, the type, and the status of each mutant, so they do not
// depend on the order in which the mutants ran.
func (r *reportStatus) viewerReport() (viewerReport, error) {
	mutants := make([]sourceMutant, 0, len(r.mutants))
	for _, m := range r.mutants {
		mutants = append(mutants, sourceMutant{m: m, src: m.Source()})
	}
	slices.SortFunc(mutants, func(a, b sourceMutant) int {
		return cmp.Or(
			cmp.Compare(a.src.File, b.src.File),
			cmp.Compare(a.src.Start, b.src.Start),
			cmp.Compare(a.src.End, b.src.End),
			cmp.Compare(a.m.Type(), b.m.Type()),
			cmp.Compare(a.m.Status(), b.m.Status()),
		)
	})

	report := viewerReport{
		SchemaVersion: viewerSchemaVersion,
		Thresholds:    viewerThresholds{High: viewerHighBand, Low: viewerLowBand},
		Files:         make(map[string]viewerFile),
	}
	var lines sourceLines
	physical := make(map[string]string)
	for i, sm := range mutants {
		if err := checkSource(sm, lines); err != nil {
			return viewerReport{}, err
		}
		if sm.src.File != lines.name {
			lines = newSourceLines(sm.src)
			key := viewerName(sm.src.File)
			if other, ok := physical[key]; ok {
				return viewerReport{}, fmt.Errorf("the viewer shows the files %s and %s as one file", other, sm.src.File)
			}
			physical[key] = sm.src.File
		}
		location, err := lines.location(sm.src.Start, sm.src.End)
		if err != nil {
			return viewerReport{}, fmt.Errorf("%s at %s: %w", sm.m.Type(), sm.m.Position(), err)
		}
		status, reason := viewerStatus(sm.m)
		f, ok := report.Files[sm.src.File]
		if !ok {
			f = viewerFile{Language: "go", Source: string(sm.src.Text)}
		}
		f.Mutants = append(f.Mutants, viewerMutant{
			ID:           strconv.Itoa(i + 1),
			MutatorName:  sm.m.Type().String(),
			Status:       status,
			StatusReason: reason,
			Location:     location,
		})
		report.Files[sm.src.File] = f
	}

	return report, nil
}

// checkSource returns an error when the source of the mutant is missing, is
// not valid UTF-8, or differs from the source of the previous mutant of the
// same file.
func checkSource(sm sourceMutant, previous sourceLines) error {
	switch {
	case sm.src.File == "" || sm.src.Text == nil:
		return fmt.Errorf("%s at %s has no source", sm.m.Type(), sm.m.Position())
	case sm.src.File == previous.name && !bytes.Equal(sm.src.Text, previous.text):
		return fmt.Errorf("%s at %s: the mutants of %s have different sources", sm.m.Type(), sm.m.Position(), sm.src.File)
	case sm.src.File != previous.name && !utf8.Valid(sm.src.Text):
		return fmt.Errorf("source %s is not valid UTF-8", sm.src.File)
	default:
		return nil
	}
}

// sourceLines gives the viewer positions in the source of one file. Only a
// line feed starts a line, as in the source display of the viewer.
type sourceLines struct {
	name   string
	text   []byte
	starts []int
}

func newSourceLines(src mutator.Source) sourceLines {
	starts := []int{0}
	for i, b := range src.Text {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}

	return sourceLines{name: src.File, text: src.Text, starts: starts}
}

func (s sourceLines) location(start, end int) (viewerLocation, error) {
	if start > end {
		return viewerLocation{}, fmt.Errorf("source range %d to %d ends before it starts", start, end)
	}
	from, err := s.position(start)
	if err != nil {
		return viewerLocation{}, err
	}
	to, err := s.position(end)
	if err != nil {
		return viewerLocation{}, err
	}

	return viewerLocation{Start: from, End: to}, nil
}

// position returns the viewer position of the byte offset off. The column
// counts UTF-16 code units and does not count a carriage return, as the
// viewer does.
func (s sourceLines) position(off int) (viewerPosition, error) {
	if off < 0 || off > len(s.text) {
		return viewerPosition{}, fmt.Errorf("source offset %d is outside the %d bytes of %s", off, len(s.text), s.name)
	}
	if off < len(s.text) && !utf8.RuneStart(s.text[off]) {
		return viewerPosition{}, fmt.Errorf("source offset %d is in a UTF-8 sequence of %s", off, s.name)
	}
	line, found := slices.BinarySearch(s.starts, off)
	if !found {
		line--
	}
	column := 1
	for _, r := range string(s.text[s.starts[line]:off]) {
		if r != '\r' {
			column += utf16.RuneLen(r)
		}
	}

	return viewerPosition{Line: line + 1, Column: column}, nil
}

// viewerStatus returns the viewer status of the mutant. A status reason keeps
// the Gremlins status when the viewer has no exact status for it.
func viewerStatus(m mutator.Mutator) (status, reason string) {
	switch m.Status() {
	case mutator.Killed:
		return "Killed", ""
	case mutator.Lived:
		return "Survived", ""
	case mutator.NotCovered:
		return "NoCoverage", ""
	case mutator.NotViable:
		return "CompileError", ""
	case mutator.TimedOut:
		return "Timeout", ""
	case mutator.MemoryError:
		return "RuntimeError", "Gremlins status: MEMORY ERROR. The test run passed the memory limit."
	case mutator.Skipped:
		return "Ignored", "Gremlins status: SKIPPED."
	case mutator.Equivalent:
		return "Ignored", "Gremlins status: EQUIVALENT. Reason: " + m.EquivalentReason()
	case mutator.Runnable:
		return "Pending", ""
	default:
		panic(fmt.Sprintf("viewerStatus: unknown mutant status %v", m.Status()))
	}
}

func percent(v float64) string {
	return strconv.FormatFloat(v, 'f', 2, 64) + "%"
}

// scriptHash returns the content security policy source of an inline script.
func scriptHash(script string) string {
	sum := sha256.Sum256([]byte(script))

	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}
