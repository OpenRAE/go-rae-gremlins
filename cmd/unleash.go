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

package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/MakeNowJust/heredoc"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/OpenRAE/go-rae-gremlins/cmd/internal/flags"
	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
	"github.com/OpenRAE/go-rae-gremlins/internal/coverage"
	"github.com/OpenRAE/go-rae-gremlins/internal/deps"
	"github.com/OpenRAE/go-rae-gremlins/internal/diff"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine"
	"github.com/OpenRAE/go-rae-gremlins/internal/engine/workdir"
	"github.com/OpenRAE/go-rae-gremlins/internal/exclusion"
	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
	"github.com/OpenRAE/go-rae-gremlins/internal/log"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
	"github.com/OpenRAE/go-rae-gremlins/internal/report"
	"github.com/OpenRAE/go-rae-gremlins/internal/typeinfo"
)

type unleashCmd struct {
	cmd *cobra.Command
}

const (
	commandName = "unleash"

	// buildCacheDir is the name of the Go build cache directory of a run in
	// its work directory.
	buildCacheDir = "gocache"

	paramDiff               = "diff"
	paramBuildTags          = "tags"
	paramCoverPackages      = "coverpkg"
	paramCoverageProfile    = "coverage-profile"
	paramCoverageElapsed    = "coverage-elapsed"
	paramCoveragePeak       = "coverage-peak-memory"
	paramDryRun             = "dry-run"
	paramDescartes          = "descartes"
	paramOutputStatuses     = "output-statuses"
	paramOutputDiffStatuses = "output-diff-statuses"
	paramOutput             = "output"
	paramHTMLReport         = "html-report"
	paramIntegrationMode    = "integration"
	paramSchemata           = "schemata"
	paramTestSelection      = "test-selection"
	paramCrossPackage       = "cross-package"
	paramExcludeFiles       = "exclude-files"
	paramIncludeFiles       = "include-files"
	paramIncludeFunctions   = "include-functions"
	paramTestCPU            = "test-cpu"
	paramWorkers            = "workers"
	paramTimeoutCoefficient = "timeout-coefficient"
	paramTimeoutMargin      = "timeout-safety-margin"
	paramTimeoutMin         = "timeout-min"
	paramMemoryBudget       = "memory-budget"

	// Thresholds.
	paramThresholdEfficacy  = "threshold-efficacy"
	paramThresholdMCoverage = "threshold-mcover"
)

func newUnleashCmd(ctx context.Context) (*unleashCmd, error) {
	cmd := &cobra.Command{
		Use:     fmt.Sprintf("%s [path]", commandName),
		Aliases: []string{"run", "r"},
		Args:    cobra.MaximumNArgs(1),
		Short:   "Unleash the gremlins",
		Long:    longExplainer(),
		RunE:    runUnleash(ctx),
	}

	if err := setFlagsOnCmd(cmd); err != nil {
		return nil, err
	}

	return &unleashCmd{cmd: cmd}, nil
}

func longExplainer() string {
	return heredoc.Doc(`
		Unleashes the gremlins and performs mutation testing on a Go module. It works by
		first gathering the coverage of the test suite and then analysing the source
		code to look for supported mutants.

		Unleash only tests covered mutants, since it doesn't make sense to test mutants
		that no test case is able to catch.

		In 'dry-run' mode, unleash gathers the coverage and analyses the source code,
		but it does not run the tests of each mutant. The coverage run still runs the
		tests.

		Thresholds are configurable quality gates that make gremlins exit with an error
		if those values are not met. Efficacy is the percent of KILLED mutants over
		the total KILLED and LIVED mutants. Mutant coverage is the percent of KILLED
		and LIVED mutants over the total KILLED, LIVED, and NOT COVERED mutants.
	`)
}

func runUnleash(ctx context.Context) func(cmd *cobra.Command, args []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if err := configuration.Validate(); err != nil {
			return err
		}
		targets, err := compileTargets(cmd)
		if err != nil {
			return err
		}
		log.Infoln("Starting...")
		path, err := modulePath(args)
		if err != nil {
			return err
		}
		mod, err := gomodule.Init(path)
		if err != nil {
			return fmt.Errorf("not in a Go module: %w", err)
		}

		workDir, err := newWorkDir()
		if err != nil {
			return fmt.Errorf("impossible to create the workdir: %w", err)
		}
		defer cleanUp(workDir)
		if err := checkWorkDir(workDir, mod.Root); err != nil {
			return err
		}

		stopNotice := context.AfterFunc(ctx, func() {
			log.Infof("\nShutting down gracefully...\n")
		})
		defer stopNotice()

		results, err := run(ctx, mod, workDir, targets)
		if ctx.Err() != nil {
			return fmt.Errorf("mutation testing cancelled: %w", context.Cause(ctx))
		}
		if err != nil {
			return err
		}

		return report.Do(results)
	}
}

func compileTargets(cmd *cobra.Command) (engine.Targets, error) {
	files := stringArraySetting(cmd, paramIncludeFiles, configuration.UnleashIncludeFilesKey)
	funcs := stringArraySetting(cmd, paramIncludeFunctions, configuration.UnleashIncludeFunctionsKey)

	return engine.NewTargets(files, funcs)
}

func stringArraySetting(cmd *cobra.Command, flagName, cfgKey string) []string {
	if cmd != nil {
		if f := cmd.Flags().Lookup(flagName); f != nil && f.Changed {
			if sv, ok := f.Value.(pflag.SliceValue); ok {
				return sv.GetSlice()
			}
		}
	}

	return configuration.Get[[]string](cfgKey)
}

// modulePath returns the absolute directory of the target in args, or the
// current directory when args is empty.
func modulePath(args []string) (string, error) {
	if len(args) > 0 {
		return targetDir(args[0])
	}
	path, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("impossible to get the current directory: %w", err)
	}

	return path, nil
}

// targetDir returns the absolute directory of target. The target is a
// directory, or the package pattern <dir>/..., which selects the same
// packages as <dir>. Other forms return an error that names the target.
func targetDir(target string) (string, error) {
	dir := filepath.ToSlash(target)
	if strings.HasSuffix(dir, "/...") {
		dir = strings.TrimSuffix(dir, "...")
	}
	if strings.Contains(dir, "...") {
		return "", fmt.Errorf("the target %q is not a directory or a <dir>/... package pattern", target)
	}
	path, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("impossible to resolve the target %q: %w", target, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("the target %q is not a directory: %w", target, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("the target %q is not a directory", target)
	}

	return path, nil
}

// newWorkDir makes the temporary work directory of a run and returns its
// absolute path. The go commands of the run run in other directories, so a
// relative path in the work directory would point to a different directory.
func newWorkDir() (string, error) {
	tmp, err := filepath.Abs(os.TempDir())
	if err != nil {
		return "", err
	}

	return os.MkdirTemp(tmp, "gremlins-")
}

// checkWorkDir returns an error when workDir is inside the module root. The
// copies of the module in workDir would then copy workDir into themselves.
// Both paths are absolute. It resolves symbolic links, so an alias of a
// directory in the module also fails.
func checkWorkDir(workDir, root string) error {
	realWorkDir, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		return fmt.Errorf("impossible to resolve the workdir: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("impossible to resolve the module root: %w", err)
	}
	if rel, err := filepath.Rel(realRoot, realWorkDir); err == nil && filepath.IsLocal(rel) {
		return fmt.Errorf("the workdir %s is inside the module %s: use a temporary directory outside the module",
			workDir, root)
	}

	return nil
}

// runBuildCache returns the Go build cache of a run with the work directory
// workDir. A GOCACHE environment variable keeps its value. Without it, the
// run uses a new cache in workDir, so the run does not add to the default
// build cache, and the removal of workDir removes the cache.
func runBuildCache(workDir string) string {
	if cache := os.Getenv("GOCACHE"); cache != "" {
		return cache
	}

	return filepath.Join(workDir, buildCacheDir)
}

func cleanUp(wd string) {
	if err := os.RemoveAll(wd); err != nil {
		log.Errorf("impossible to remove temporary folder: %s\n\t%s", err, wd)
	}
}

// run runs the mutation testing of mod in workDir, an absolute path. All go
// commands of the run use the build cache of runBuildCache. The caller
// removes workDir.
func run(ctx context.Context, mod gomodule.GoModule, workDir string, targets engine.Targets) (report.Results, error) {
	fDiff, err := diff.New(filepath.Join(mod.Root, mod.CallingDir))
	if err != nil {
		return report.Results{}, err
	}

	buildCache := runBuildCache(workDir)
	covOpts, err := coverageOptions()
	if err != nil {
		return report.Results{}, err
	}
	c := coverage.New(workDir, buildCache, mod, covOpts...)

	exclude, err := exclusion.New()
	if err != nil {
		return report.Results{}, err
	}

	cProfile, err := c.Run(ctx)
	if err != nil {
		return report.Results{}, fmt.Errorf("failed to gather coverage: %w", err)
	}

	tags := configuration.Get[string](configuration.UnleashTagsKey)
	facts, err := typeinfo.Load(ctx, mod.Root, scanPattern(mod), tags, buildCache)
	if err != nil {
		return report.Results{}, fmt.Errorf("failed to load the package types: %w", err)
	}

	codeData := engine.CodeData{
		Cov:       cProfile.Profile,
		Diff:      fDiff,
		Exclusion: exclude,
		Targets:   targets,
		Facts:     facts,
	}
	opts, err := selectionOptions(ctx, c, mod, buildCache, &codeData)
	if err != nil {
		return report.Results{}, err
	}

	wdDealer := workdir.NewCachedDealer(workDir, mod.Root)
	defer wdDealer.Clean()

	jDealer, err := engine.NewExecutorDealer(mod, wdDealer, buildCache, cProfile, opts...)
	if err != nil {
		return report.Results{}, err
	}

	mut := engine.New(mod, codeData, jDealer)

	return mut.Run(ctx)
}

// coverageOptions returns the coverage option of a supplied profile, or no
// option when the configuration has no profile. configuration.Validate
// already checked the values.
func coverageOptions() ([]coverage.Option, error) {
	path := configuration.Get[string](configuration.UnleashCoverageProfileKey)
	if path == "" {
		return nil, nil
	}
	elapsed, err := configuration.ParseDuration(configuration.Get[string](configuration.UnleashCoverageElapsedKey))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", configuration.UnleashCoverageElapsedKey, err)
	}
	var peak uint64
	if s := configuration.Get[string](configuration.UnleashCoveragePeakMemoryKey); s != "" {
		peak, err = configuration.ParseSize(s)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", configuration.UnleashCoveragePeakMemoryKey, err)
		}
	}

	return []coverage.Option{coverage.WithProfile(coverage.SuppliedProfile{Path: path, Elapsed: elapsed, Peak: peak})}, nil
}

// selectionOptions returns the executor dealer options of cross-package
// testing and test selection, and adds the test map to codeData.
//
// Cross-package testing needs only the import graph of the module, from one
// go list. Test selection needs the test map, which runs each test alone. The
// coverage of the map widens the coverage of codeData: the union holds each
// line that a test of the map executes, also when the coverage run did not
// see it.
func selectionOptions(
	ctx context.Context, c *coverage.Coverage, mod gomodule.GoModule, buildCache string, codeData *engine.CodeData,
) ([]engine.ExecutorDealerOption, error) {
	var opts []engine.ExecutorDealerOption
	if requested(configuration.UnleashCrossPackageKey, paramCrossPackage) {
		tags := configuration.Get[string](configuration.UnleashTagsKey)
		graph, err := deps.New(ctx, deps.Config{Root: mod.Root, BuildCache: buildCache, Tags: tags})
		if err != nil {
			return nil, fmt.Errorf("failed to find the dependent packages: %w", err)
		}
		opts = append(opts, engine.WithDependents(graph))
	}
	if requested(configuration.UnleashTestSelectionKey, paramTestSelection) {
		testMap, err := c.BuildTestMap(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to map the tests to the code they execute: %w", err)
		}
		opts = append(opts, engine.WithTestSelection(testMap))
		codeData.Tests = testMap
		codeData.Cov = coverage.Merge(codeData.Cov, testMap.Union())
	}

	return opts, nil
}

// requested tells if the boolean setting key is on and has an effect. In
// integration mode, each mutant runs the tests of the whole module, so test
// selection and cross-package testing have no effect.
func requested(key, flag string) bool {
	if !configuration.Get[bool](key) {
		return false
	}
	if configuration.Get[bool](configuration.UnleashIntegrationMode) {
		log.Infof("--%s has no effect in integration mode: each mutant runs the tests of the whole module\n", flag)

		return false
	}

	return true
}

// scanPattern returns the package pattern of the directory that the run
// scans for mutants, relative to the module root.
func scanPattern(mod gomodule.GoModule) string {
	if mod.CallingDir == "." {
		return "./..."
	}

	return "./" + filepath.ToSlash(mod.CallingDir) + "/..."
}

func setFlagsOnCmd(cmd *cobra.Command) error {
	cmd.Flags().SortFlags = false
	cmd.Flags().SetNormalizeFunc(func(_ *pflag.FlagSet, name string) pflag.NormalizedName {
		from := []string{".", "_"}
		to := "-"
		for _, sep := range from {
			name = strings.ReplaceAll(name, sep, to)
		}

		return pflag.NormalizedName(name)
	})

	for _, f := range unleashFlags() {
		if err := flags.Set(cmd, f); err != nil {
			return err
		}
	}

	return nil
}

// unleashFlags returns the flags of the unleash command with their
// configuration keys and defaults. The mutant type flags come last.
func unleashFlags() []*flags.Flag {
	fls := []*flags.Flag{
		{
			Name: paramDryRun, CfgKey: configuration.UnleashDryRunKey, Shorthand: "d", DefaultV: false,
			Usage: "find mutants but do not run their tests (the coverage run still runs the tests)",
		},
		{
			Name: paramDescartes, CfgKey: configuration.UnleashDescartesKey, DefaultV: false,
			Usage: "run only the Descartes extreme mutation types, whatever the mutant type flags are",
		},
		{
			Name: paramOutputStatuses, CfgKey: configuration.UnleashOutputStatusesKey, Shorthand: "S", DefaultV: "",
			Usage: "print only statuses from this flag, allowed values - 'lctmkvsre'",
		},
		{
			Name: paramOutputDiffStatuses, CfgKey: configuration.UnleashOutputDiffStatusesKey, DefaultV: "",
			Usage: "print diff for mutants with these statuses, allowed values - 'lk'",
		},
		{
			Name: paramBuildTags, CfgKey: configuration.UnleashTagsKey, Shorthand: "t", DefaultV: "",
			Usage: "a comma-separated list of build tags",
		},
		{
			Name: paramCoverPackages, CfgKey: configuration.UnleashCoverPkgKey, DefaultV: "",
			Usage: "a comma-separated list of package patterns",
		},
		{
			Name: paramCoverageProfile, CfgKey: configuration.UnleashCoverageProfileKey, DefaultV: "",
			Usage: "read this Go coverage profile and do not run the coverage tests (needs --coverage-elapsed)",
		},
		{
			Name: paramCoverageElapsed, CfgKey: configuration.UnleashCoverageElapsedKey, DefaultV: "",
			Usage: "the time of the test run that wrote --coverage-profile, such as 2m30s",
		},
		{
			Name: paramCoveragePeak, CfgKey: configuration.UnleashCoveragePeakMemoryKey, DefaultV: "",
			Usage: "the peak memory of the test run that wrote --coverage-profile, such as 300M " +
				"(default: unknown, so one mutant test run at a time)",
		},
		{
			Name: paramDiff, CfgKey: configuration.UnleashDiffRef, Shorthand: "D", DefaultV: "",
			Usage: "diff branch or commit",
		},
		{
			Name: paramOutput, CfgKey: configuration.UnleashOutputKey, Shorthand: "o", DefaultV: "",
			Usage: "set the output file for machine readable results",
		},
		{
			Name: paramHTMLReport, CfgKey: configuration.UnleashHTMLReportKey, DefaultV: "",
			Usage: "write an HTML report to this file. It contains the source of each file with a mutant",
		},
		{
			Name: paramIntegrationMode, CfgKey: configuration.UnleashIntegrationMode, Shorthand: "i", DefaultV: false,
			Usage: "makes Gremlins run the complete test suite for each mutation",
		},
		{
			Name: paramSchemata, CfgKey: configuration.UnleashSchemataKey, DefaultV: false,
			Usage: "build the test binary of each package once and run each mutant with it (mutant schemata)",
		},
		{
			Name: paramTestSelection, CfgKey: configuration.UnleashTestSelectionKey, DefaultV: false,
			Usage: "run only the tests that execute each mutant, from a map of the code that each test executes",
		},
		{
			Name: paramCrossPackage, CfgKey: configuration.UnleashCrossPackageKey, DefaultV: false,
			Usage: "also run the tests of the packages that depend on the package of each mutant",
		},
		{
			Name: paramExcludeFiles, CfgKey: configuration.UnleashExcludeFiles, Shorthand: "E", DefaultV: []string(nil),
			Usage: "exclude files from Gremlins run by filepath regexp",
		},
		{
			Name: paramIncludeFiles, CfgKey: configuration.UnleashIncludeFilesKey, DefaultV: []string(nil),
			Usage: "include only files whose path matches a Go regular expression",
		},
		{
			Name: paramIncludeFunctions, CfgKey: configuration.UnleashIncludeFunctionsKey, DefaultV: []string(nil),
			Usage: "include only functions or methods (Type.Method) whose name matches a Go regular expression",
		},
		{
			Name: paramThresholdEfficacy, CfgKey: configuration.UnleashThresholdEfficacyKey, DefaultV: float64(0),
			Usage: "threshold for code-efficacy percent",
		},
		{
			Name: paramThresholdMCoverage, CfgKey: configuration.UnleashThresholdMCoverageKey, DefaultV: float64(0),
			Usage: "threshold for mutant-coverage percent",
		},
		{
			Name: paramWorkers, CfgKey: configuration.UnleashWorkersKey, DefaultV: 0,
			Usage: "the number of workers to use in mutation testing",
		},
		{
			Name: paramTestCPU, CfgKey: configuration.UnleashTestCPUKey, DefaultV: 0,
			Usage: "the number of CPUs to allow each test run to use",
		},
		{
			Name: paramTimeoutCoefficient, CfgKey: configuration.UnleashTimeoutCoefficientKey, DefaultV: 0,
			Usage: "the coefficient by which the timeout is increased",
		},
		{
			Name: paramTimeoutMargin, CfgKey: configuration.UnleashTimeoutSafetyMarginKey, DefaultV: 0,
			Usage: "the multiplier of the longest passing test run of a package that gives its timeout (default 2)",
		},
		{
			Name: paramTimeoutMin, CfgKey: configuration.UnleashTimeoutMinKey, DefaultV: "",
			Usage: "the shortest timeout of each test run, such as 30s or 1m30s (default: no minimum)",
		},
		{
			Name: paramMemoryBudget, CfgKey: configuration.UnleashMemoryBudgetKey, DefaultV: "",
			Usage: "the memory that all the mutant test runs can use together, such as 512M or 2G " +
				"(default: the smaller of 1G and half of the available memory)",
		},
	}

	return append(fls, mutantTypeFlags()...)
}

// mutantTypeFlags returns one enable flag for each mutant type.
func mutantTypeFlags() []*flags.Flag {
	fls := make([]*flags.Flag, 0, len(mutator.Types))
	for _, mt := range mutator.Types {
		name := mt.String()
		param := strings.ToLower(strings.ReplaceAll(name, "_", "-"))
		fls = append(fls, &flags.Flag{
			Name:     param,
			CfgKey:   configuration.MutantTypeEnabledKey(mt),
			DefaultV: configuration.IsDefaultEnabled(mt),
			Usage:    fmt.Sprintf("enable %q mutants", name),
		})
	}

	return fls
}
