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

package report

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/aymanbagabas/go-udiff"
	"github.com/fatih/color"
	"github.com/hako/durafmt"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/execution"
	"github.com/OpenRAE/go-rae-gremlins/internal/log"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
	"github.com/OpenRAE/go-rae-gremlins/internal/report/internal"
)

var (
	fgRed      = color.New(color.FgRed).SprintFunc()
	fgGreen    = color.New(color.FgGreen).SprintFunc()
	fgHiGreen  = color.New(color.FgHiGreen).SprintFunc()
	fgHiBlack  = color.New(color.FgHiBlack).SprintFunc()
	fgHiYellow = color.New(color.FgYellow).SprintFunc()
)

// Results contains the list of mutator.Mutator to be reported
// and the time it took to discover and test them. SourceDir is the scanned
// directory. The source files of the mutants are relative to it.
type Results struct {
	Module    string
	SourceDir string
	Mutants   []mutator.Mutator
	Elapsed   time.Duration
}

type reportStatus struct {
	files map[string][]internal.Mutation

	elapsed   *durafmt.Durafmt
	module    string
	sourceDir string
	mutants   []mutator.Mutator

	killed     int
	lived      int
	timedOut   int
	memErrors  int
	notCovered int
	skipped    int
	notViable  int
	runnable   int
	equivalent int

	mutatorStatistics internal.MutatorType

	tEfficacy float64
	mCovered  float64
}

func newReport(results Results) (*reportStatus, bool) {
	if len(results.Mutants) == 0 {
		return nil, false
	}
	rep := &reportStatus{
		module:    results.Module,
		sourceDir: results.SourceDir,
		mutants:   results.Mutants,
		elapsed:   durafmt.Parse(results.Elapsed).LimitFirstN(2),
	}
	rep.files = make(map[string][]internal.Mutation)
	for _, m := range results.Mutants {
		rep.files[m.Position().Filename] = append(rep.files[m.Position().Filename], internal.Mutation{
			Line:             m.Position().Line,
			Column:           m.Position().Column,
			EndLine:          m.EndPosition().Line,
			EndColumn:        m.EndPosition().Column,
			Type:             m.Type().String(),
			Status:           m.Status().String(),
			EquivalentReason: m.EquivalentReason(),
		})

		reportMutationStatus(m, rep)
		reportMutatorType(m, rep)
	}
	if !rep.isDryRun() {
		if rep.killed > 0 {
			rep.tEfficacy = float64(rep.killed) / float64(rep.killed+rep.lived) * 100
		}
		if rep.killed+rep.lived > 0 {
			rep.mCovered = float64(rep.killed+rep.lived) / float64(rep.killed+rep.lived+rep.notCovered) * 100
		}
	} else if rep.runnable > 0 {
		rep.mCovered = float64(rep.runnable) / float64(rep.runnable+rep.notCovered) * 100
	}

	return rep, true
}

func reportMutationStatus(m mutator.Mutator, rep *reportStatus) {
	switch m.Status() {
	case mutator.Killed:
		rep.killed++
	case mutator.Lived:
		rep.lived++
	case mutator.NotCovered:
		rep.notCovered++
	case mutator.Skipped:
		rep.skipped++
	case mutator.TimedOut:
		rep.timedOut++
	case mutator.MemoryError:
		rep.memErrors++
	case mutator.NotViable:
		rep.notViable++
	case mutator.Runnable:
		rep.runnable++
	case mutator.Equivalent:
		rep.equivalent++
	}
}

func reportMutatorType(m mutator.Mutator, rep *reportStatus) {
	switch m.Type() {
	case mutator.ArithmeticBase:
		rep.mutatorStatistics.ArithmeticBase++
	case mutator.ConditionalsNegation:
		rep.mutatorStatistics.ConditionalsNegation++
	case mutator.ConditionalsBoundary:
		rep.mutatorStatistics.ConditionalsBoundary++
	case mutator.IncrementDecrement:
		rep.mutatorStatistics.IncrementDecrement++
	case mutator.InvertAssignments:
		rep.mutatorStatistics.InvertAssignments++
	case mutator.InvertBitwiseAssignments:
		rep.mutatorStatistics.InvertBitwiseAssignments++
	case mutator.InvertBitwise:
		rep.mutatorStatistics.InvertBitwise++
	case mutator.InvertLogical:
		rep.mutatorStatistics.InvertLogical++
	case mutator.InvertLoopCtrl:
		rep.mutatorStatistics.InvertLoopCtrl++
	case mutator.InvertNegatives:
		rep.mutatorStatistics.InvertNegatives++
	case mutator.RemoveSelfAssignments:
		rep.mutatorStatistics.RemoveSelfAssignments++
	case mutator.ExtremeVoid:
		rep.mutatorStatistics.ExtremeVoid++
	case mutator.ExtremeZero:
		rep.mutatorStatistics.ExtremeZero++
	case mutator.ExtremeConstant:
		rep.mutatorStatistics.ExtremeConstant++
	}
}

func (*reportStatus) isDryRun() bool {
	return configuration.Get[bool](configuration.UnleashDryRunKey)
}

func (r *reportStatus) reportFindings() error {
	if r.isDryRun() {
		r.dryRunReport()
	} else {
		r.fullRunReport()
	}
	if err := r.checkDestinations(); err != nil {
		return err
	}
	if err := r.fileReport(); err != nil {
		return err
	}

	return r.htmlReport()
}

// fileReport writes the JSON report to the configured output path.
// It returns nil when no output path is configured.
func (r *reportStatus) fileReport() error {
	output := configuration.Get[string](configuration.UnleashOutputKey)
	if output == "" {
		return nil
	}
	files := make([]internal.OutputFile, 0, len(r.files))
	for fName, mutations := range r.files {
		of := internal.OutputFile{Filename: fName}
		of.Mutations = append(of.Mutations, mutations...)
		files = append(files, of)
	}

	result := internal.OutputResult{
		GoModule:          r.module,
		TestEfficacy:      r.tEfficacy,
		MutationsCoverage: r.mCovered,
		MutantsTotal:      r.lived + r.killed + r.notViable,
		MutantsKilled:     r.killed,
		MutantsLived:      r.lived,
		MutantsNotViable:  r.notViable,
		MutantsNotCovered: r.notCovered,
		MutantsEquivalent: r.equivalent,
		ElapsedTime:       r.elapsed.Duration().Seconds(),
		MutatorStatistics: r.mutatorStatistics,
		Files:             files,
	}

	jsonResult, err := json.Marshal(result)
	if err != nil {
		return fmt.Errorf("impossible to encode the report: %w", err)
	}

	return writeReportFile(output, 0o666, jsonResult)
}

// writeReportFile replaces the file name with a new file that contains data.
// It writes a temporary file with perm, before the umask, in the same
// directory, and renames it to name. So it never writes through a link to
// another file. It refuses a name that is not a regular file.
func writeReportFile(name string, perm os.FileMode, data []byte) error {
	if err := checkReportDestination(name); err != nil {
		return err
	}
	tmp, err := createTempFile(name, perm)
	if err != nil {
		return fmt.Errorf("impossible to create the report file %s: %w", name, err)
	}
	_, err = tmp.Write(data)
	if err != nil {
		err = fmt.Errorf("impossible to write the report file %s: %w", name, err)
	}
	if cErr := tmp.Close(); cErr != nil && err == nil {
		err = fmt.Errorf("impossible to close the report file %s: %w", name, cErr)
	}
	if err == nil {
		if rErr := os.Rename(tmp.Name(), name); rErr != nil {
			err = fmt.Errorf("impossible to create the report file %s: %w", name, rErr)
		}
	}
	if err != nil {
		if rmErr := os.Remove(tmp.Name()); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("remove the temporary report file: %w", rmErr))
		}
	}

	return err
}

// createTempFile creates a new file with a random name next to name.
func createTempFile(name string, perm os.FileMode) (*os.File, error) {
	const attempts = 10
	var err error
	for range attempts {
		var f *os.File
		tmp := name + "." + rand.Text() + ".tmp"
		//nolint:gosec // The name is next to the configured report path.
		f, err = os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}

	return nil, err
}

// checkReportDestination returns an error when name exists and is not a
// regular file. A symbolic link is not a regular file.
func checkReportDestination(name string) error {
	info, err := os.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("impossible to create the report file %s: %w", name, err)
	case !info.Mode().IsRegular():
		return fmt.Errorf("impossible to create the report file %s: it is not a regular file", name)
	default:
		return nil
	}
}

func (r *reportStatus) dryRunReport() {
	notCovered := fgHiYellow(r.notCovered)
	runnable := fgGreen(r.runnable)
	log.Infoln("")
	log.Infof("Dry run completed in %s\n", r.elapsed.String())
	log.Infof("Runnable: %s, Not covered: %s\n", runnable, notCovered)
	r.equivalentReport()
	log.Infof("Mutator coverage: %.2f%%\n", r.mCovered)
}

func (r *reportStatus) fullRunReport() {
	killed := fgHiGreen(r.killed)
	lived := fgRed(r.lived)
	timedOut := fgGreen(r.timedOut)
	memErrors := fgGreen(r.memErrors)
	notViable := fgHiBlack(r.notViable)
	skipped := fgHiBlack(r.skipped)
	notCovered := fgHiYellow(r.notCovered)
	log.Infoln("")
	log.Infof("Mutation testing completed in %s\n", r.elapsed.String())
	log.Infof("Killed: %s, Lived: %s, Not covered: %s\n", killed, lived, notCovered)
	log.Infof("Timed out: %s, Memory errors: %s, Not viable: %s, Skipped: %s\n", timedOut, memErrors, notViable, skipped)
	r.equivalentReport()
	log.Infof("Test efficacy: %.2f%%\n", r.tEfficacy)
	log.Infof("Mutator coverage: %.2f%%\n", r.mCovered)
}

// equivalentReport logs the count of the equivalent mutants, when there are
// any.
func (r *reportStatus) equivalentReport() {
	if r.equivalent > 0 {
		log.Infof("Equivalent: %s\n", fgHiBlack(r.equivalent))
	}
}

func (r *reportStatus) assess(tEfficacy, rCoverage float64) error {
	if r.isDryRun() {
		return nil
	}

	et := configuration.Get[float64](configuration.UnleashThresholdEfficacyKey)
	if et > 0 && tEfficacy < et {
		return execution.NewExitErr(execution.EfficacyThreshold)
	}
	ct := configuration.Get[float64](configuration.UnleashThresholdMCoverageKey)
	if ct > 0 && rCoverage < ct {
		return execution.NewExitErr(execution.MutantCoverageThreshold)
	}

	return nil
}

// Do generates the report of the Results received.
// This function uses the log package in gremlins to write to the
// chosen io.Writer, so it is necessary to call log.Init before
// the report generation.
//
// An empty Results skips the threshold assessment and always returns nil,
// since there are no mutants to compute an efficacy or coverage percent from.
// Results with only skipped and equivalent mutants also skip it. The efficacy
// and coverage percents do not count equivalent mutants.
//
// Do returns an error when the configured JSON output file or HTML report
// cannot be created, written, or closed. It returns an error, and writes no
// report file, when the HTML report would write the JSON output file or a
// reported source file.
func Do(results Results) error {
	rep, ok := newReport(results)
	if !ok {
		log.Infoln("\nNo results to report.")

		return nil
	}
	if err := rep.reportFindings(); err != nil {
		return err
	}
	if rep.skipped+rep.equivalent == len(results.Mutants) {
		return nil
	}

	return rep.assess(rep.tEfficacy, rep.mCovered)
}

// Mutant logs a mutator.Mutator.
// It reports the mutant.Status, the mutator.Type and its position.
// This function uses the log package in gremlins to write to the
// chosen io.Writer, so it is necessary to call log.Init before
// the report generation.
func Mutant(m mutator.Mutator) {
	status := m.Status().String()
	switch m.Status() {
	case mutator.Killed, mutator.Runnable:
		status = fgHiGreen(m.Status())
	case mutator.Lived:
		status = fgRed(m.Status())
	case mutator.NotCovered:
		status = fgHiYellow(m.Status())
	case mutator.TimedOut, mutator.MemoryError:
		status = fgGreen(m.Status())
	case mutator.NotViable, mutator.Skipped, mutator.Equivalent:
		status = fgHiBlack(m.Status())
	}
	log.Infof("%s%s %s at %s\n", padding(m.Status()), status, m.Type(), m.Position())
	reportTestsRun(m)
}

// maxReportedTests bounds the list. A mutant covered by fifty tests makes its
// point with the first few, and the count says the rest are there.
const maxReportedTests = 5

// reportTestsRun names the tests a surviving mutant survived.
//
// A LIVED verdict without it is what made go-gremlins/gremlins#224 a bug report
// rather than a fix: the output said the mutant survived without saying what
// had been run against it, so "your tests are wrong" and "these tests did not
// cover it" looked identical. With test selection the list is the difference.
func reportTestsRun(m mutator.Mutator) {
	if m.Status() != mutator.Lived {
		return
	}
	tests := m.TestsRun()
	if len(tests) == 0 {
		return
	}
	shown, extra := tests, ""
	if len(shown) > maxReportedTests {
		shown = shown[:maxReportedTests]
		extra = fmt.Sprintf(" (+%d more)", len(tests)-maxReportedTests)
	}
	log.Infof("%s  not caught by: %s%s\n", padding(m.Status()), strings.Join(shown, ", "), extra)
}

// MutantDiff logs the unified diff between the original and mutated code snippets.
// This function uses the log package in gremlins to write to the
// chosen io.Writer, so it is necessary to call log.Init before
// the report generation.
func MutantDiff(m mutator.Mutator) {
	diff, err := generateDiff(m)
	if err != nil {
		log.Errorf("failed to generate diff for mutant: %s", err.Error())

		return
	}
	for _, line := range diff {
		log.Infof("%s%s\n", padding(m.Status()), line)
	}
}

// generateDiff returns a colored unified diff string for a survived mutant,
// or an empty string if no diff is available.
func generateDiff(m mutator.Mutator) ([]string, error) {
	original := m.OrigSnippet()
	mutated := m.MutatedSnippet()
	if len(original) == 0 || len(mutated) == 0 {
		return nil, nil
	}

	diffText, err := udiff.ToUnified("Original", "Mutated", string(original), udiff.Bytes(original, mutated), 3)
	if err != nil {
		return nil, fmt.Errorf("failed to generate diff: %w", err)
	}

	lines := strings.Split(diffText, "\n")
	if len(lines) <= 3 {
		return nil, nil
	}

	diffBuilder := make([]string, 0, len(lines)-3)
	for _, line := range lines {
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "---"):
			continue
		case strings.HasPrefix(line, "+++"):
			continue
		case strings.HasPrefix(line, "@@"):
			continue
		case strings.Contains(line, "No newline at end of file"):
			continue
		case strings.HasPrefix(line, "-"):
			diffBuilder = append(diffBuilder, fgRed(line))
		case strings.HasPrefix(line, "+"):
			diffBuilder = append(diffBuilder, fgGreen(line))
		default:
			diffBuilder = append(diffBuilder, fgHiBlack(line))
		}
	}

	return diffBuilder, nil
}

func padding(s mutator.Status) string {
	var pad string
	padLen := 12 - len(s.String())
	for i := 0; i < padLen; i++ {
		pad += " "
	}

	return pad
}
