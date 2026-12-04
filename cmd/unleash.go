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
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/MakeNowJust/heredoc"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/go-gremlins/gremlins/cmd/internal/flags"
	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/deps"
	"github.com/go-gremlins/gremlins/internal/diff"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/engine/workdir"
	"github.com/go-gremlins/gremlins/internal/exclusion"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
)

type unleashCmd struct {
	cmd *cobra.Command
}

const (
	commandName = "unleash"

	paramDiff               = "diff"
	paramBuildTags          = "tags"
	paramCoverPackages      = "coverpkg"
	paramCoverageProfile    = "coverage-profile"
	paramCoverageProfileOut = "coverage-profile-out"
	paramCoverageElapsed    = "coverage-elapsed"
	paramDryRun             = "dry-run"
	paramOutputStatuses     = "output-statuses"
	paramOutputDiffStatuses = "output-diff-statuses"
	paramOutput             = "output"
	paramIntegrationMode    = "integration"
	paramExcludeFiles       = "exclude-files"
	paramTestCPU            = "test-cpu"
	paramWorkers            = "workers"
	paramTimeoutCoefficient = "timeout-coefficient"
	paramTestMemoryLimit    = "test-memory-limit"
	paramCrossPackage       = "cross-package"
	paramTestSelection      = "test-selection"
	paramMapWorkers         = "map-workers"
	paramFailOn             = "fail-on"
	paramTimeoutMin         = "timeout-min"

	// Thresholds.
	paramThresholdEfficacy  = "threshold-efficacy"
	paramThresholdMCoverage = "threshold-mcover"
)

func newUnleashCmd(ctx context.Context) (*unleashCmd, error) {
	cmd := &cobra.Command{
		Use:     fmt.Sprintf("%s [path...]", commandName),
		Aliases: []string{"run", "r"},
		Args:    cobra.ArbitraryArgs,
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

		With several paths, one run covers them all: coverage, the test map and the
		report span every path, which must all be in the same module.

		Unleash only tests covered mutants, since it doesn't make sense to test mutants 
		that no test case is able to catch.

		In 'dry-run' mode, unleash only performs the analysis of the source code, but it
		doesn't actually perform the test.

		Thresholds are configurable quality gates that make gremlins exit with an error 
		if those values are not met. Efficacy is the percent of KILLED mutants over
		the total KILLED and LIVED mutants. Mutant coverage is the percent of total
		KILLED + LIVED mutants, over the total mutants.
	`)
}

func runUnleash(ctx context.Context) func(cmd *cobra.Command, args []string) error {
	return func(_ *cobra.Command, args []string) error {
		if _, err := configuration.GetDuration(configuration.UnleashTimeoutMinKey); err != nil {
			return err
		}
		if _, err := report.FailOnStatuses(); err != nil {
			return err
		}
		memoryLimit, err := engine.TestMemoryLimit()
		if err != nil {
			return err
		}
		log.Infoln("Starting...")
		if memoryLimit != 0 && !engine.MemoryLimitEnforced {
			log.Infof("--%s is not enforced on %s: test runs have no memory limit\n", paramTestMemoryLimit, runtime.GOOS)
		}
		if configuration.Get[string](configuration.UnleashDiffRef) != "" && configuration.Get[string](configuration.UnleashFailOnKey) == "" {
			log.Infoln("Warning: --diff without --fail-on: the run can pass while changed mutants time out or error")
		}
		if len(args) == 0 {
			path, _ := os.Getwd()
			args = []string{path}
		}
		mod, err := gomodule.Init(args...)
		if err != nil {
			return fmt.Errorf("not in a Go module: %w", err)
		}

		workDir, err := os.MkdirTemp(os.TempDir(), "gremlins-")
		if err != nil {
			return fmt.Errorf("impossible to create the workdir: %w", err)
		}
		defer cleanUp(workDir)

		wg := &sync.WaitGroup{}
		wg.Add(1)
		var results report.Results
		go runWithCancel(ctx, wg, func(c context.Context) {
			results, err = run(c, mod, workDir)
		})
		wg.Wait()
		// An interrupted run has judged only part of the module, so it must not pass.
		if ctx.Err() != nil {
			return fmt.Errorf("run interrupted: %w", ctx.Err())
		}
		if err != nil {
			return err
		}

		return report.Do(results)
	}
}

func runWithCancel(ctx context.Context, wg *sync.WaitGroup, runner func(c context.Context)) {
	c, cancel := context.WithCancel(ctx)
	go func() {
		<-ctx.Done()
		log.Infof("\nShutting down gracefully...\n")
		cancel()
	}()
	runner(c)
	wg.Done()
}

func cleanUp(wd string) {
	if err := os.RemoveAll(wd); err != nil {
		log.Errorf("impossible to remove temporary folder: %s\n\t%s", err, wd)
	}
}

// guardWorkers runs one mutant at a time when the unmutated runs of the tests
// changed the module: every worker tests its mutant in the module itself, so
// two of them running such tests at once could collide.
func guardWorkers(changed []string) {
	if len(changed) == 0 || configuration.Get[int](configuration.UnleashWorkersKey) == 1 {
		return
	}
	shown := changed
	more := ""
	if len(changed) > 3 {
		shown = changed[:3]
		more = fmt.Sprintf(" and %d more", len(changed)-3)
	}
	log.Infof("the tests wrote into the module (%s%s): running one mutant at a time, so that workers cannot collide\n",
		strings.Join(shown, ", "), more)
	configuration.Set(configuration.UnleashWorkersKey, 1)
}

func run(ctx context.Context, mod gomodule.GoModule, workDir string) (report.Results, error) {
	fDiff, err := diff.New(mod)
	if err != nil {
		return report.Results{}, err
	}

	c := coverage.New(workDir, mod)

	exclude, err := exclusion.New()
	if err != nil {
		return report.Results{}, err
	}

	// The workers share the module, so a suite that writes into it could
	// collide with itself.
	before := gomodule.TakeSnapshot(mod.Root, workDir)
	cProfile, err := c.Run()
	if err != nil {
		return report.Results{}, fmt.Errorf("failed to gather coverage: %w", err)
	}

	graph, err := dependents(mod)
	if err != nil {
		return report.Results{}, err
	}
	var opts []engine.ExecutorDealerOption
	if graph != nil {
		opts = append(opts, engine.WithDependents(graph))
	}
	selection, covered, err := testSelection(c, cProfile.Profile)
	if err != nil {
		return report.Results{}, err
	}
	if selection != nil {
		opts = append(opts, selection)
	}
	guardWorkers(before.Changed(gomodule.TakeSnapshot(mod.Root, workDir)))

	wdDealer := workdir.NewCachedDealer(workDir)
	defer wdDealer.Clean()

	jDealer := engine.NewExecutorDealer(mod, wdDealer, cProfile.Elapsed, opts...)

	codeData := engine.CodeData{
		Cov:       covered,
		Diff:      fDiff,
		Exclusion: exclude,
	}

	mut := engine.New(mod, codeData, jDealer)
	results := mut.Run(ctx)
	results.BaselineUnverified = cProfile.BaselineUnverified

	return results, nil
}

// dependents returns the module's import graph when --cross-package is on, and
// nil otherwise. Integration mode already runs the whole module, so it needs none.
func dependents(mod gomodule.GoModule) (*deps.Graph, error) {
	if !configuration.Get[bool](configuration.UnleashCrossPackageKey) ||
		configuration.Get[bool](configuration.UnleashIntegrationMode) {
		return nil, nil
	}
	graph, err := deps.New(exec.Command, mod.Root, configuration.Get[string](configuration.UnleashTagsKey))
	if err != nil {
		return nil, fmt.Errorf("failed to resolve the module's dependents: %w", err)
	}

	return graph, nil
}

// testSelection builds the test map when --test-selection is on and returns the
// executor option and the profile widened by what the map saw.
func testSelection(c *coverage.Coverage, profile coverage.Profile) (engine.ExecutorDealerOption, coverage.Profile, error) {
	if !configuration.Get[bool](configuration.UnleashTestSelectionKey) {
		return nil, profile, nil
	}
	if configuration.Get[bool](configuration.UnleashIntegrationMode) {
		// Integration mode runs the whole module for every mutant.
		log.Infoln("test-selection has no effect in integration mode: every mutant runs the whole module")

		return nil, profile, nil
	}
	testMap, err := c.BuildTestMap()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to map tests to the code they execute: %w", err)
	}
	// Widen the profile rather than replace it, so unmapped packages stay runnable.
	return engine.WithTestSelection(testMap), coverage.Merge(profile, testMap.Union()), nil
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

	fls := []*flags.Flag{
		{Name: paramDryRun, CfgKey: configuration.UnleashDryRunKey, Shorthand: "d", DefaultV: false, Usage: "find mutations but do not executes tests"},
		{Name: paramOutputStatuses, CfgKey: configuration.UnleashOutputStatusesKey, Shorthand: "S", DefaultV: "", Usage: "print only statuses from this flag, allowed values - 'lctkvsre'"},
		{Name: paramOutputDiffStatuses, CfgKey: configuration.UnleashOutputDiffStatusesKey, DefaultV: "", Usage: "print diff for mutants with these statuses, allowed values - 'lk'"},
		{Name: paramBuildTags, CfgKey: configuration.UnleashTagsKey, Shorthand: "t", DefaultV: "", Usage: "a comma-separated list of build tags"},
		{Name: paramCoverPackages, CfgKey: configuration.UnleashCoverPkgKey, DefaultV: "", Usage: "a comma-separated list of package patterns"},
		{Name: paramCoverageProfile, CfgKey: configuration.UnleashCoverageProfileKey, DefaultV: "", Usage: "reuse a pre-computed coverage profile instead of gathering coverage (requires --coverage-elapsed unless Gremlins saved it)"},
		{Name: paramCoverageElapsed, CfgKey: configuration.UnleashCoverageElapsedKey, DefaultV: "", Usage: "how long the test run that produced --coverage-profile took, e.g. '2m42s'; read from the profile's fingerprint when Gremlins saved it"},
		{Name: paramCoverageProfileOut, CfgKey: configuration.UnleashCoverageProfileOutKey, DefaultV: "", Usage: "save the coverage profile of a green run here, with a fingerprint of the tree, for a later --coverage-profile"},
		{Name: paramDiff, CfgKey: configuration.UnleashDiffRef, Shorthand: "D", DefaultV: "", Usage: "diff branch or commit"},
		{Name: paramOutput, CfgKey: configuration.UnleashOutputKey, Shorthand: "o", DefaultV: "", Usage: "set the output file for machine readable results"},
		{Name: paramIntegrationMode, CfgKey: configuration.UnleashIntegrationMode, Shorthand: "i", DefaultV: false, Usage: "makes Gremlins run the complete test suite for each mutation"},
		{Name: paramExcludeFiles, CfgKey: configuration.UnleashExcludeFiles, Shorthand: "E", DefaultV: []string{}, Usage: "exclude files from Gremlins run by filepath regexp"},
		{Name: paramThresholdEfficacy, CfgKey: configuration.UnleashThresholdEfficacyKey, DefaultV: float64(0), Usage: "threshold for code-efficacy percent"},
		{Name: paramThresholdMCoverage, CfgKey: configuration.UnleashThresholdMCoverageKey, DefaultV: float64(0), Usage: "threshold for mutant-coverage percent"},
		{Name: paramWorkers, CfgKey: configuration.UnleashWorkersKey, DefaultV: 0, Usage: "the number of workers to use in mutation testing"},
		{Name: paramTestCPU, CfgKey: configuration.UnleashTestCPUKey, DefaultV: 0, Usage: "the number of CPUs to allow each test run to use"},
		{Name: paramTimeoutCoefficient, CfgKey: configuration.UnleashTimeoutCoefficientKey, DefaultV: 0, Usage: "the coefficient by which the timeout is increased"},
		{Name: paramTestMemoryLimit, CfgKey: configuration.UnleashTestMemoryLimitKey, DefaultV: "", Usage: "cap on the resident memory of each mutant's go test and test binary, in bytes with an optional M or G suffix (e.g. 2G); a run over it is ended and the mutant is ERRORED. Not enforced on Windows; empty or 0 means no limit"},
		{Name: paramFailOn, CfgKey: configuration.UnleashFailOnKey, DefaultV: "", Usage: "a comma-separated list of statuses that fail the run when any mutant ends in one, allowed values - 'timed-out', 'errored'"},
		{Name: paramCrossPackage, CfgKey: configuration.UnleashCrossPackageKey, DefaultV: false, Usage: "also run the tests of the packages that depend on the mutated one"},
		{Name: paramTestSelection, CfgKey: configuration.UnleashTestSelectionKey, DefaultV: false, Usage: "run only the tests that execute the mutated line"},
		{Name: paramMapWorkers, CfgKey: configuration.UnleashMapWorkersKey, DefaultV: 1, Usage: "how many of a package's tests --test-selection's map runs at once, each in its own process; above 1, a test that fails or skips beside others is re-run alone"},
		{Name: paramTimeoutMin, CfgKey: configuration.UnleashTimeoutMinKey, DefaultV: time.Duration(0), Usage: "the floor under each mutant's timeout, regardless of how fast the test suite is"},
	}

	for _, f := range fls {
		err := flags.Set(cmd, f)
		if err != nil {
			return err
		}
	}

	return setMutantTypeFlags(cmd)
}

func setMutantTypeFlags(cmd *cobra.Command) error {
	for _, mt := range mutator.Types {
		name := mt.String()
		usage := fmt.Sprintf("enable %q mutants", name)
		param := strings.ReplaceAll(name, "_", "-")
		param = strings.ToLower(param)
		confKey := configuration.MutantTypeEnabledKey(mt)

		err := flags.Set(cmd, &flags.Flag{
			Name:     param,
			CfgKey:   confKey,
			DefaultV: configuration.IsDefaultEnabled(mt),
			Usage:    usage,
		})
		if err != nil {
			return err
		}
	}

	return nil
}
