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
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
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
	"github.com/go-gremlins/gremlins/internal/execution"
	"github.com/go-gremlins/gremlins/internal/goflags"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
	"github.com/go-gremlins/gremlins/internal/shard"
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
	paramCIOutput           = "ci-output"
	paramIntegrationMode    = "integration"
	paramExcludeFiles       = "exclude-files"
	paramExcludeCalls       = "exclude-calls"
	paramTestCPU            = "test-cpu"
	paramWorkers            = "workers"
	paramTimeoutCoefficient = "timeout-coefficient"
	paramTestMemoryLimit    = "test-memory-limit"
	paramCrossPackage       = "cross-package"
	paramTestSelection      = "test-selection"
	paramTestMapDir         = "test-map-dir"
	paramTestMapWorkers     = "test-map-workers"
	paramFailOn             = "fail-on"
	paramConfirmKills       = "confirm-kills"
	paramDetectEquivalent   = "detect-equivalent"
	paramTimeoutMin         = "timeout-min"
	paramTimeoutMax         = "timeout-max"
	paramCompileAllowance   = "compile-allowance"
	paramRetryTimedOut      = "retry-timed-out"
	paramSchemata           = "schemata"
	paramSchemataBuild      = "schemata-build-timeout"
	paramMutant             = "mutant"
	paramShard              = "shard"
	paramCacheDir           = "cache-dir"
	paramCacheSalt          = "cache-salt"
	paramCacheEnvIgnore     = "cache-env-ignore"

	// Thresholds.
	paramThresholdEfficacy   = "threshold-efficacy"
	paramThresholdMCoverage  = "threshold-mutant-coverage"
	paramThresholdMinMutants = "threshold-min-mutants"
)

func newUnleashCmd(ctx context.Context) (*unleashCmd, error) {
	cmd := &cobra.Command{
		Use:     fmt.Sprintf("%s [path...]", commandName),
		Aliases: []string{"run", "r"},
		Args:    cobra.ArbitraryArgs,
		Short:   "Unleash the gremlins",
		Long:    longExplainer(),
		PreRun: func(cmd *cobra.Command, _ []string) {
			warnDeprecated(cmd.Flags(), configuration.RenamedSettings())
		},
		RunE: runUnleash(ctx),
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

		In 'dry-run' mode, unleash gathers the coverage, builds the test map and lists
		the mutants, but it doesn't test them.

		Thresholds are configurable quality gates that make gremlins exit with an error 
		if those values are not met. Efficacy is the percent of KILLED mutants over
		the total KILLED and LIVED mutants. Mutant coverage is the percent of KILLED
		and LIVED mutants over the total KILLED, LIVED and NOT COVERED mutants.
	`) + exitCodesHelp()
}

// exitCodesHelp lists every exit code in --help, so scripts and agents can read
// what they mean from the binary they run, without the docs.
func exitCodesHelp() string {
	return "\nExit codes:\n" +
		"    0  the run passed, or no mutant was in scope, so nothing was tested; with --mutant, every mutant was KILLED; with --shard, whatever the scores\n" +
		"    1  Gremlins could not run: an invalid flag or configuration, no Go module, an -overlay in GOFLAGS, a failed coverage run, or a --mutant ID that matches no mutant or several\n" +
		execution.Explain() +
		"  130  the run was interrupted by SIGINT or SIGTERM\n"
}

func runUnleash(ctx context.Context) func(cmd *cobra.Command, args []string) error {
	return func(_ *cobra.Command, args []string) error {
		// Before any check that can fail, so no failure leaves an old report.
		outputs, err := clearOutputs()
		if err != nil {
			return err
		}
		if err := checkTimeoutBounds(); err != nil {
			return err
		}
		if _, err := configuration.GetDuration(configuration.UnleashCompileAllowanceKey); err != nil {
			return err
		}
		if _, err := configuration.GetDuration(configuration.UnleashSchemataBuildTimeoutKey); err != nil {
			return err
		}
		if err := checkStatuses(); err != nil {
			return err
		}
		if configuration.Get[int](configuration.UnleashConfirmKillsKey) < 0 {
			return errors.New("--confirm-kills: want 0 or more reruns")
		}
		if configuration.Get[int](configuration.UnleashWorkersKey) < 0 {
			return errors.New("--workers: want 0 or more workers")
		}
		if configuration.Get[int](configuration.UnleashTestCPUKey) < 0 {
			return errors.New("--test-cpu: want 0 or more CPUs")
		}
		share, err := runShard(outputs)
		if err != nil {
			return err
		}
		memoryLimit, err := engine.TestMemoryLimit()
		if err != nil {
			return err
		}
		reserveStdout(outputs)
		if err := resolveOutputs(); err != nil {
			return err
		}
		stream := report.NewStream(outputs)
		defer func() { _ = stream.Close() }()
		log.Infoln("Starting...")
		if memoryLimit != 0 && !engine.MemoryLimitEnforced { //nomutant:conditionals-negation only Windows gets here, and its tests kill it
			log.Infof("--%s is not enforced on %s: test runs have no memory limit\n", paramTestMemoryLimit, runtime.GOOS)
		}
		if configuration.Get[string](configuration.UnleashDiffRef) != "" && configuration.Get[string](configuration.UnleashFailOnKey) == "" {
			log.Infoln("Warning: --diff with an empty --fail-on: the run can pass while changed mutants time out or error")
		}
		if len(args) == 0 {
			path, _ := os.Getwd()
			args = []string{path}
		}
		mod, err := gomodule.Init(args...)
		if err != nil {
			return fmt.Errorf("not in a Go module: %w", err)
		}
		if err := report.CheckThresholds(mod.Name, mod.Root); err != nil {
			return err
		}
		if err := resolveCacheDir(mod.Root); err != nil {
			return err
		}
		env, tree, err := origin(mod.Root, share)
		if err != nil {
			return err
		}
		if err := checkOverlay(env.GoFlags); err != nil {
			return err
		}
		prefixes, err := mutantPrefixes()
		if err != nil {
			return err
		}
		mod, sel, err := selectMutants(mod, prefixes)
		if err != nil {
			return err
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
			results, err = run(c, mod, workDir, env.GoFlags, sel, engine.WithJudged(stream.Mutant), engine.WithShard(share, tree))
		})
		wg.Wait()
		// An interrupted run has judged only part of the module, so it must not pass.
		if ctx.Err() != nil {
			return fmt.Errorf("run interrupted: %w", ctx.Err())
		}
		results.Stream, results.Shard, results.Environment = stream, share, env
		var red *coverage.BaselineError
		if errors.As(err, &red) {
			results.Module = mod.Name

			return report.BaselineFailed(results, err)
		}
		if err != nil {
			return err
		}
		results.MutantRun = len(sel.ids) > 0 && !configuration.Get[bool](configuration.UnleashDryRunKey)

		return report.Do(results)
	}
}

// checkStatuses refuses a status that means nothing in the settings that list
// them: --fail-on, --output-statuses and --output-diff-statuses.
func checkStatuses() error {
	if _, err := report.FailOnStatuses(); err != nil {
		return err
	}

	return report.CheckStatusFilters()
}

// runShard reads --shard. A shard passes whatever its scores, so one whose
// report nobody can merge is refused.
func runShard(outputs []report.Output) (shard.Shard, error) {
	s, err := shard.Parse(configuration.Get[string](configuration.UnleashShardKey))
	if err != nil {
		return s, fmt.Errorf("--%s: %w", paramShard, err)
	}
	if !s.Split() {
		return s, nil
	}
	if configuration.Get[string](configuration.UnleashMutantKey) != "" {
		return s, fmt.Errorf("--%s cannot split the mutants --%s picks: use one or the other", paramShard, paramMutant)
	}
	if len(outputs) == 0 && !configuration.Get[bool](configuration.UnleashDryRunKey) {
		return s, fmt.Errorf("--%s needs --%s: 'gremlins %s' checks the thresholds over the shards' reports", paramShard, paramOutput, mergeName)
	}

	return s, report.CheckShardFormat(outputs)
}

// origin is what the run tests with and, for a shard, the hash of the code it
// tests. It must be read before the tests, which may write into the module.
func origin(root string, share shard.Shard) (*report.Environment, string, error) {
	env, err := environment(root)
	if err != nil || !share.Split() {
		return env, "", err
	}
	tree, err := coverage.TreeHash(root)
	if err != nil {
		return nil, "", fmt.Errorf("cannot hash the module for --%s: %w", paramShard, err)
	}

	return env, tree, nil
}

// warnDeprecated passes the value of each deprecated flag on to the one that
// replaced it, and warns about every deprecated flag, config key and variable
// in use. It must run before any setting is read.
func warnDeprecated(fs *pflag.FlagSet, table []configuration.Renamed) {
	for _, w := range append(flags.ApplyRenamed(fs, table), configuration.DeprecationWarnings()...) {
		log.Warnf("%s\n", w)
	}
}

// resolveOutputs checks the files the run writes besides --output, which
// clearOutputs checks.
func resolveOutputs() error {
	if err := resolveCIOutput(); err != nil {
		return err
	}

	return resolveCoverageProfileOut()
}

// resolveCIOutput checks --ci-output before the run. An existing file is left
// alone, since it is only appended to.
func resolveCIOutput() error {
	return resolveOutputFile(paramCIOutput, configuration.UnleashCIOutputKey)
}

// resolveCoverageProfileOut checks --coverage-profile-out before the coverage
// run. An existing profile stays until a green run replaces it.
func resolveCoverageProfileOut() error {
	return resolveOutputFile(paramCoverageProfileOut, configuration.UnleashCoverageProfileOutKey)
}

// resolveOutputFile makes the file that the flag param names under key
// absolute, before the coverage run changes directory. It refuses a directory,
// and makes the one the file goes in when the file doesn't exist.
func resolveOutputFile(param, key string) error {
	output := configuration.Get[string](key)
	if output == "" {
		return nil
	}
	abs, err := filepath.Abs(output)
	if err != nil {
		return fmt.Errorf("cannot resolve --%s: %w", param, err)
	}
	configuration.Set(key, abs)
	info, err := os.Stat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return makeOutputDir(param, abs)
	}
	if err != nil {
		return fmt.Errorf("cannot read --%s: %w", param, err)
	}
	if info.IsDir() {
		return fmt.Errorf("--%s %s is a directory: name the file to write", param, abs)
	}

	return nil
}

// makeOutputDir makes the directory that holds the file of the flag param. The
// file is written after the tests or the mutants have run, too late to find that
// it can't be.
func makeOutputDir(param, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("cannot make the directory of --%s: %w", param, err)
	}

	return nil
}

// reserveStdout keeps the run's own messages off standard output when a report
// goes there. A reader that closes the pipe then ends the run, unless there are
// other outputs: those are still written.
func reserveStdout(outputs []report.Output) {
	if !slices.ContainsFunc(outputs, func(o report.Output) bool { return o.Path == report.Stdout }) {
		return
	}
	log.InfoToErr()
	if outliveStdout(outputs) {
		// Caught, the signal becomes a write error. signal.Ignore would do that
		// too, but the test processes would inherit it.
		signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	}
}

// outliveStdout reports whether outputs, one of them on standard output, has
// others to write once its reader is gone.
func outliveStdout(outputs []report.Output) bool {
	return len(outputs) > 1
}

// clearOutputs returns the reports to write, once it has made --output absolute,
// since the coverage run changes directory, and removed the reports an earlier
// run left there. A run that fails before it reports then leaves no file, rather
// than a stale one that may say the run passed. An output it refuses doesn't
// keep it from clearing the others.
func clearOutputs() ([]report.Output, error) {
	outputs, err := report.Outputs()
	if err != nil {
		return nil, err
	}
	values := make([]string, 0, len(outputs))
	var errs []error
	for _, o := range outputs {
		values = append(values, o.String())
		if o.Path != report.Stdout {
			errs = append(errs, clearOutputFile(o.Path))
		}
	}
	configuration.Set(configuration.UnleashOutputKey, values)

	return outputs, errors.Join(errs...)
}

// clearOutputFile removes the report at abs. A directory is refused before the
// run, since the report could not be written there, and a missing parent
// directory is made.
func clearOutputFile(abs string) error {
	info, err := os.Lstat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return makeOutputDir(paramOutput, abs)
	}
	if err != nil {
		return fmt.Errorf("cannot read --%s: %w", paramOutput, err)
	}
	if info.IsDir() {
		return fmt.Errorf("--%s %s is a directory: name the report file", paramOutput, abs)
	}
	// Only a report is removed: a link or a device such as /dev/stdout is
	// written through, as before.
	if !info.Mode().IsRegular() {
		return nil
	}
	if err := os.Remove(abs); err != nil {
		return fmt.Errorf("cannot remove the previous --%s file: %w", paramOutput, err)
	}

	return nil
}

// mutantSelection is what --mutant picked: the IDs, and the packages that hold
// them as directories relative to the module root.
type mutantSelection struct {
	ids  []string
	dirs []string
}

// mutantPrefixes are the comma-separated IDs or ID prefixes of --mutant.
func mutantPrefixes() ([]string, error) {
	flag := configuration.Get[string](configuration.UnleashMutantKey)
	var prefixes []string
	for _, p := range strings.Split(flag, ",") {
		if p = strings.TrimSpace(p); p != "" {
			p, warning := engine.CurrentMutantID(p)
			if warning != "" {
				log.Warnf("%s\n", warning)
			}
			prefixes = append(prefixes, p)
		}
	}
	if prefixes == nil && strings.TrimSpace(flag) != "" {
		// Running everything in place of the mutants asked for would pass on nothing.
		return nil, fmt.Errorf("--mutant %q names no mutant", flag)
	}

	return prefixes, nil
}

// selectMutants resolves each ID or unique ID prefix against the whole module.
// Without any, the run is not narrowed and mod is returned as it is.
func selectMutants(mod gomodule.GoModule, prefixes []string) (gomodule.GoModule, mutantSelection, error) {
	var sel mutantSelection
	if prefixes == nil {
		return mod, sel, nil
	}
	exclude, err := exclusion.New()
	if err != nil {
		return mod, sel, err
	}
	// IDs are module-wide, whatever packages the run was given, and do not
	// depend on viability, so discovery type-checks nothing.
	mod.CallingDir, mod.Targets = ".", nil
	discovery := engine.New(mod, engine.CodeData{Exclusion: exclude}, nil, engine.WithViability(nil))
	found, err := discovery.Discover()
	if err != nil {
		return mod, sel, fmt.Errorf("cannot list the module's mutants for --%s: %w", paramMutant, err)
	}
	var ids []string
	for _, m := range found {
		ids = append(ids, m.ID())
	}
	for _, prefix := range prefixes {
		id, err := engine.MatchMutantID(ids, prefix)
		if err != nil {
			return mod, sel, err
		}
		sel.ids = append(sel.ids, id)
		// Not from the mutant's Position: a //line directive can move that.
		file, _, _ := strings.Cut(id, ":")
		if dir := path.Dir(file); !slices.Contains(sel.dirs, dir) {
			sel.dirs = append(sel.dirs, dir)
		}
	}

	return mod, sel, nil
}

// resolveCacheDir makes --cache-dir absolute before the coverage run changes
// directory, and refuses one inside the module, where the tests run.
func resolveCacheDir(modRoot string) error {
	dir := configuration.Get[string](configuration.UnleashCacheDirKey)
	if dir == "" {
		return nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("cannot resolve --%s: %w", paramCacheDir, err)
	}
	root, err := filepath.Abs(modRoot)
	if err != nil {
		return fmt.Errorf("cannot resolve the module root: %w", err)
	}
	if rel, err := filepath.Rel(root, abs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("--%s %s lies inside the module %s; put it outside", paramCacheDir, abs, root)
	}
	configuration.Set(configuration.UnleashCacheDirKey, abs)

	return nil
}

func runWithCancel(ctx context.Context, wg *sync.WaitGroup, runner func(c context.Context)) {
	// Once the run is over, a cancelled ctx has nothing left to shut down.
	said := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		log.Infof("\nShutting down gracefully...\n")
		close(said)
	})
	runner(ctx)
	if !stop() {
		<-said
	}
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

// testMapCacheDir is --test-map-dir, made absolute so it still points at the
// same place after coverage moves into the module root, or "" when it is unset.
func testMapCacheDir() (string, error) {
	dir := configuration.Get[string](configuration.UnleashTestMapDirKey)
	if dir == "" {
		return "", nil
	}

	return filepath.Abs(dir)
}

// moduleSnapshot records the module, leaving out the work directory and a
// cache directory that lives inside the module, so cache writes are not
// mistaken for the tests changing the tree.
func moduleSnapshot(root, workDir, cacheDir string) gomodule.Snapshot {
	skip := []string{workDir}
	if cacheDir != "" {
		skip = append(skip, cacheDir)
	}

	return gomodule.TakeSnapshot(root, skip...)
}

func run(ctx context.Context, mod gomodule.GoModule, workDir, goFlags string, sel mutantSelection, engineOpts ...engine.Option) (report.Results, error) {
	var fDiff diff.Diff
	covOpts := []coverage.Option{coverage.WithGoFlags(goFlags)}
	var opts []engine.ExecutorDealerOption
	if len(sel.ids) > 0 {
		// Selected mutants skip the coverage run and --diff, and map only their
		// own packages' tests.
		covOpts = append(covOpts, coverage.WithoutProfile(), coverage.WithPackages(sel.dirs...))
		engineOpts = append(engineOpts, engine.WithMutantIDs(sel.ids...))
		opts = append(opts, engine.WithTimeout(mutantTimeout()))
	} else {
		var err error
		if fDiff, err = diff.New(mod); err != nil {
			return report.Results{}, err
		}
	}

	cacheDir, err := testMapCacheDir()
	if err != nil {
		return report.Results{}, err
	}
	if cacheDir != "" {
		// Create it before the first snapshot. A cold run otherwise creates the
		// directory while writing the map, and that new directory changes the
		// module the coverage run is watching.
		if err := os.MkdirAll(cacheDir, 0o750); err != nil {
			return report.Results{}, fmt.Errorf("cannot create the test map cache directory %s: %w", cacheDir, err)
		}
		covOpts = append(covOpts, coverage.WithTestMapCacheDir(cacheDir))
	}
	graph, err := dependents(mod)
	if err != nil {
		return report.Results{}, err
	}
	if fDiff != nil {
		covOpts = append(covOpts, coverage.WithMapPackages(diffPackages(mod, fDiff.ChangedGoFiles(), graph)...),
			coverage.WithCoverageOf(diffPackages(mod, fDiff.TouchedGoFiles(), graph)...))
	}
	// The workers share the module, so a suite that writes into it could
	// collide with itself. Saving --coverage-profile-out is Gremlins writing,
	// so it falls between two comparisons.
	var before gomodule.Snapshot
	var changed []string
	covOpts = append(covOpts, coverage.WithAroundSave(func(save func() error) error {
		changed = before.Changed(moduleSnapshot(mod.Root, workDir, cacheDir))
		err := save()
		before = moduleSnapshot(mod.Root, workDir, cacheDir)

		return err
	}))
	c := coverage.New(workDir, mod, covOpts...)

	exclude, err := exclusion.New()
	if err != nil {
		return report.Results{}, err
	}
	excludeCalls, err := exclusion.NewCalls()
	if err != nil {
		return report.Results{}, err
	}

	before = moduleSnapshot(mod.Root, workDir, cacheDir)
	cProfile, err := c.Run()
	if err != nil {
		return report.Results{}, fmt.Errorf("failed to gather coverage: %w", err)
	}

	if graph != nil {
		opts = append(opts, engine.WithDependents(graph))
	}
	testMap, covered, err := testSelection(c, goFlags, cProfile.Profile)
	if err != nil {
		return report.Results{}, err
	}
	if testMap != nil {
		opts = append(opts, engine.WithTestSelection(testMap))
	}
	if sel.ids != nil && !mapsAll(testMap, mod, sel.dirs) {
		// Without a map that saw every selected package, nothing says what the
		// mutants' tests reach, so each is tested.
		covered = nil
	}
	changed = append(changed, before.Changed(moduleSnapshot(mod.Root, workDir, cacheDir))...)
	slices.Sort(changed)
	guardWorkers(slices.Compact(changed))

	wdDealer := workdir.NewCachedDealer(workDir)
	defer wdDealer.Clean()

	p := report.NewProgress(time.Now)
	opts = append(opts, engine.WithTestRunProgress(p), engine.WithPackageElapsed(cProfile.PackageElapsed))
	engineOpts = append(engineOpts, engine.WithProgress(p))
	if cProfile.Partial {
		opts = append(opts, engine.WithPartialCoverage())
	}
	jDealer := engine.NewExecutorDealer(ctx, mod, wdDealer, cProfile.Elapsed, opts...)

	codeData := engine.CodeData{
		Cov:           covered,
		Diff:          fDiff,
		Exclusion:     exclude,
		ExcludedCalls: excludeCalls,
	}

	mut := engine.New(mod, codeData, jDealer, engineOpts...)
	dryRun := configuration.Get[bool](configuration.UnleashDryRunKey)
	silent := configuration.Get[bool](configuration.GremlinsSilentKey)
	stop := startProgress(p, progressModeFor(dryRun, silent, liveViewPossible()))
	// Deferred, so that a panic in the run still restores the logger and
	// clears the status lines.
	defer stop()
	results := mut.Run(ctx)
	if hits, stores, ok := jDealer.CacheStats(); ok {
		log.Infof("verdict cache: %d verdict(s) reused, %d stored\n", hits, stores)
	}
	results.BaselineUnverified = cProfile.BaselineUnverified
	results.Timeout = jDealer.Timeout()
	results.PackageTimeouts = jDealer.PackageTimeouts()
	if fDiff != nil {
		results.DiffBase = configuration.Get[string](configuration.UnleashDiffRef)
	}
	if testMap != nil {
		tests, reused := testMap.Stats()
		results.TestMap = &report.TestMapStats{Tests: tests, Mapped: testMap.Len(), Reused: reused}
	}

	return results, nil
}

// mutantTimeout bounds a --mutant run: --timeout-min, or 5 minutes, since
// without a coverage run there is no baseline to derive a timeout from. A
// --timeout-max below that lowers it.
func mutantTimeout() time.Duration {
	// runUnleash has already rejected a value it cannot read.
	d, _ := configuration.GetDuration(configuration.UnleashTimeoutMinKey)
	if d <= 0 {
		d = 5 * time.Minute
	}
	if ceiling, _ := configuration.GetDuration(configuration.UnleashTimeoutMaxKey); ceiling > 0 {
		d = min(d, ceiling)
	}

	return d
}

// checkTimeoutBounds rejects a --timeout-min or --timeout-max it cannot read,
// a negative ceiling, and a ceiling below the floor.
func checkTimeoutBounds() error {
	floor, err := configuration.GetDuration(configuration.UnleashTimeoutMinKey)
	if err != nil {
		return err
	}
	ceiling, err := configuration.GetDuration(configuration.UnleashTimeoutMaxKey)
	if err != nil {
		return err
	}
	if ceiling < 0 || (ceiling > 0 && ceiling < floor) {
		return fmt.Errorf("%s: %s must be 0 (no ceiling) or at least %s (%s)",
			configuration.UnleashTimeoutMaxKey, ceiling, configuration.UnleashTimeoutMinKey, floor)
	}

	return nil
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

// diffPackages are the packages of the files under the run's targets, which a
// --diff names, and with --cross-package their dependents, whose tests
// selection also reads. A file's import path is its directory under the module,
// as the engine derives it. A directory go list skips, such as testdata, is
// never mapped whatever this returns.
func diffPackages(mod gomodule.GoModule, files []string, graph *deps.Graph) []string {
	var pkgs []string
	for _, file := range files {
		file = filepath.ToSlash(file)
		if strings.HasPrefix(file, "../") || !mod.Covers(file) {
			continue
		}
		dir := path.Dir(path.Join(filepath.ToSlash(mod.CallingDir), file))
		pkg := mod.Name
		if dir != "." {
			pkg += "/" + dir
		}
		pkgs = append(pkgs, pkg)
		if graph != nil {
			pkgs = append(pkgs, graph.Dependents(pkg)...)
		}
	}
	slices.Sort(pkgs)

	return slices.Compact(pkgs)
}

// mapsAll reports whether the test map saw every test of the packages in dirs.
func mapsAll(testMap *coverage.TestMap, mod gomodule.GoModule, dirs []string) bool {
	if testMap == nil {
		return false
	}
	for _, dir := range dirs {
		if !testMap.Mapped(path.Join(mod.Name, dir)) {
			return false
		}
	}

	return true
}

// testSelection builds the test map when --test-selection is on and returns it
// with the profile widened by what the map saw.
func testSelection(c *coverage.Coverage, goFlags string, profile coverage.Profile) (*coverage.TestMap, coverage.Profile, error) {
	if !configuration.Get[bool](configuration.UnleashTestSelectionKey) {
		return nil, profile, nil
	}
	if configuration.Get[bool](configuration.UnleashIntegrationMode) {
		// Integration mode runs the whole module for every mutant. Say so only
		// to someone who asked for selection, not on every run by default.
		if configuration.IsSet(configuration.UnleashTestSelectionKey) {
			log.Infoln("test-selection has no effect in integration mode: every mutant runs the whole module")
		}

		return nil, profile, nil
	}
	if len(goflags.TestFlags(goFlags, "run")) > 0 {
		// Selecting tests would replace it: the go command takes only one -run.
		log.Infoln("a -run in GOFLAGS turns test-selection off")

		return nil, profile, nil
	}
	testMap, err := c.BuildTestMap()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to map tests to the code they execute: %w", err)
	}
	// Widen the profile rather than replace it, so unmapped packages stay runnable.
	return testMap, coverage.Merge(profile, testMap.Union()), nil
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
		{Name: paramDryRun, CfgKey: configuration.UnleashDryRunKey, Shorthand: "d", DefaultV: false, Usage: "list the mutants without testing them; the tests still run to gather the coverage, unless --coverage-profile is given, and to build the test map, unless it is cached"},
		{Name: paramOutputStatuses, CfgKey: configuration.UnleashOutputStatusesKey, DefaultV: "", Usage: "print only the mutants with these statuses, one letter each: l LIVED, c NOT COVERED, t TIMED OUT, k KILLED, v NOT VIABLE, s SKIPPED, r RUNNABLE, e ERRORED, f FLAKY, q EQUIVALENT; empty means all; the report always has every mutant"},
		{Name: paramOutputDiffStatuses, CfgKey: configuration.UnleashOutputDiffStatusesKey, DefaultV: "", Usage: "print the diff of the mutants with these statuses: l LIVED, k KILLED; empty means none"},
		{Name: paramBuildTags, CfgKey: configuration.UnleashTagsKey, Shorthand: "t", DefaultV: "", Usage: "a comma-separated list of build tags"},
		{Name: paramCoverPackages, CfgKey: configuration.UnleashCoverPkgKey, DefaultV: "", Usage: "a comma-separated list of patterns of the packages whose code the coverage run measures in every test; empty means each test measures its own package, or the whole module with --integration"},
		{Name: paramCoverageProfile, CfgKey: configuration.UnleashCoverageProfileKey, DefaultV: "", Usage: "reuse a pre-computed coverage profile instead of gathering coverage (requires --coverage-elapsed unless Gremlins saved it)"},
		{Name: paramCoverageElapsed, CfgKey: configuration.UnleashCoverageElapsedKey, DefaultV: "", Usage: "how long the test run that produced --coverage-profile took, e.g. '2m42s'; read from the profile's fingerprint when Gremlins saved it"},
		{Name: paramCoverageProfileOut, CfgKey: configuration.UnleashCoverageProfileOutKey, DefaultV: "", Usage: "save the coverage profile of a green run here, with a fingerprint of the tree, for a later --coverage-profile"},
		{Name: paramDiff, CfgKey: configuration.UnleashDiffRef, Shorthand: "D", DefaultV: "", Usage: "diff base: a git ref, or a jj revision in a jj repository"},
		{Name: paramOutput, CfgKey: configuration.UnleashOutputKey, Shorthand: "o", DefaultV: []string{}, Usage: "write a machine readable report to this file, or to standard output with -; repeat the flag for several. The extension picks the format, .jsonl, .html or .sarif, and json for any other; type=file names it, allowed types - 'json', 'jsonl' for one line per mutant as it finishes, 'elements' for the mutation-testing-elements JSON that Stryker uses, 'html' for a page to open in a browser, 'sarif' for the LIVED mutants as SARIF 2.1.0"},
		{Name: paramCIOutput, CfgKey: configuration.UnleashCIOutputKey, DefaultV: "", Usage: "append the results as key=value lines to this file; meant for gremlins-action, which passes $GITHUB_OUTPUT"},
		{Name: paramIntegrationMode, CfgKey: configuration.UnleashIntegrationMode, Shorthand: "i", DefaultV: false, Usage: "makes Gremlins run the complete test suite for each mutation; code in a function is covered when any test in the module runs it"},
		{Name: paramExcludeFiles, CfgKey: configuration.UnleashExcludeFiles, Shorthand: "E", DefaultV: []string{}, Usage: "leave out the files whose path from the module root matches this regexp; repeat the flag for several"},
		{Name: paramExcludeCalls, CfgKey: configuration.UnleashExcludeCalls, DefaultV: []string{}, Usage: "a comma-separated list of functions, by import path and name with '*' as a wildcard, such as 'log.*,log/slog.*'; mutants inside the arguments of calls to them are SKIPPED"},
		{Name: paramThresholdEfficacy, CfgKey: configuration.UnleashThresholdEfficacyKey, DefaultV: float64(0), Usage: "fail the run when test efficacy is below this percent; 0 is off"},
		{Name: paramThresholdMCoverage, CfgKey: configuration.UnleashThresholdMCoverageKey, DefaultV: float64(0), Usage: "fail the run when mutant coverage is below this percent; 0 is off"},
		{Name: paramThresholdMinMutants, CfgKey: configuration.UnleashThresholdMinMutantsKey, DefaultV: 0, Usage: "how many mutants a package in unleash.threshold.packages needs before its thresholds hold; 0 holds every package"},
		{Name: paramWorkers, CfgKey: configuration.UnleashWorkersKey, DefaultV: 0, Usage: "the number of workers to use in mutation testing"},
		{Name: paramTestCPU, CfgKey: configuration.UnleashTestCPUKey, DefaultV: 0, Usage: "the number of CPUs to allow each test run to use"},
		{Name: paramTimeoutCoefficient, CfgKey: configuration.UnleashTimeoutCoefficientKey, DefaultV: 0, Usage: "the coefficient by which the timeout is increased"},
		{Name: paramTestMemoryLimit, CfgKey: configuration.UnleashTestMemoryLimitKey, DefaultV: "", Usage: "cap on the resident memory of each mutant's go test and test binary, in bytes with an optional M or G suffix (e.g. 2G); a run over it is ended and the mutant is ERRORED. Not enforced on Windows; empty or 0 means no limit"},
		{Name: paramFailOn, CfgKey: configuration.UnleashFailOnKey, DefaultV: "errored,flaky", Usage: "a comma-separated list of statuses that fail the run when any mutant ends in one, allowed values - 'timed-out', 'errored', 'flaky'; empty means none"},
		{Name: paramConfirmKills, CfgKey: configuration.UnleashConfirmKillsKey, DefaultV: 0, Usage: "run a KILLED mutant's tests this many more times; a mutant a rerun passes is FLAKY instead, and one a rerun reaches no verdict on keeps that status. 0 is off"},
		{Name: paramDetectEquivalent, CfgKey: configuration.UnleashDetectEquivalentKey, DefaultV: false, Usage: "compile each LIVED mutant once more, and report it as EQUIVALENT, left out of test efficacy, when the compiler makes the same code of it as of the original"},
		{Name: paramCrossPackage, CfgKey: configuration.UnleashCrossPackageKey, DefaultV: false, Usage: "also run the tests of the packages that depend on the mutated one"},
		{Name: paramTestSelection, CfgKey: configuration.UnleashTestSelectionKey, DefaultV: true, Usage: "run only the tests that execute the mutated line"},
		{Name: paramTestMapDir, CfgKey: configuration.UnleashTestMapDirKey, DefaultV: "", Usage: "keep the map of which tests execute which lines, which --test-selection uses, under this directory, in gremlins/testmap; empty means the user cache directory"},
		{Name: paramTestMapWorkers, CfgKey: configuration.UnleashTestMapWorkersKey, DefaultV: 0, Usage: "how many of a package's tests --test-selection's map runs at once, each in its own process; 0 means half the CPUs; above 1, a test that fails or skips beside others is re-run alone"},
		{Name: paramMutant, CfgKey: configuration.UnleashMutantKey, DefaultV: "", Usage: "test only the mutants with these comma-separated IDs (or unique ID prefixes), as printed after each mutant; exits 0 only if all are killed"},
		{Name: paramShard, CfgKey: configuration.UnleashShardKey, DefaultV: "", Usage: "test only share i of n of the mutants, written i/n, e.g. '2/5'; needs --output, and 'gremlins merge' combines the shards' reports and checks the thresholds"},
		{Name: paramCacheDir, CfgKey: configuration.UnleashCacheDirKey, DefaultV: "", Usage: "keep each mutant's verdict in this directory, outside the module, and reuse it while nothing it depends on changes; empty means no cache"},
		{Name: paramCacheSalt, CfgKey: configuration.UnleashCacheSaltKey, DefaultV: "", Usage: "a string entered into every verdict cache key, for anything outside Gremlins' view that can change a verdict"},
		{Name: paramCacheEnvIgnore, CfgKey: configuration.UnleashCacheEnvIgnoreKey, DefaultV: "", Usage: "a comma-separated list of environment variables, by name or by a prefix ending in '*', left out of every verdict cache key and lookup"},
		{Name: paramTimeoutMin, CfgKey: configuration.UnleashTimeoutMinKey, DefaultV: time.Duration(0), Usage: "the floor under each mutant's timeout, regardless of how fast the test suite is"},
		{Name: paramTimeoutMax, CfgKey: configuration.UnleashTimeoutMaxKey, DefaultV: time.Duration(0), Usage: "the ceiling over each mutant's timeout, regardless of how slow the test suite is; 0 means none"},
		{Name: paramCompileAllowance, CfgKey: configuration.UnleashCompileAllowanceKey, DefaultV: engine.DefaultCompileAllowance, Usage: "how long a mutant's tests may take to build, on top of the timeout on their run; 0 uses the default"},
		{Name: paramRetryTimedOut, CfgKey: configuration.UnleashRetryTimedOutKey, DefaultV: false, Usage: "run each TIMED OUT or RUN TIMED OUT mutant once more, alone, once the others are done, and report that run's verdict, unless nothing ran beside it"},
		{Name: paramSchemata, CfgKey: configuration.UnleashSchemataKey, DefaultV: false, Usage: "build every mutant into one set of test binaries, switched on one at a time at run time, instead of building the tests once per mutant"},
		{Name: paramSchemataBuild, CfgKey: configuration.UnleashSchemataBuildTimeoutKey, DefaultV: time.Duration(0), Usage: "with --schemata, the bound on building every test binary once; 0 means --compile-allowance for each package built, at least 10 minutes"},
	}

	fls = append(fls, mutantTypeFlags()...)

	for _, f := range fls {
		err := flags.Set(cmd, f)
		if err != nil {
			return err
		}
	}

	return flags.SetRenamed(cmd.Flags(), fls, configuration.RenamedSettings())
}

func mutantTypeFlags() []*flags.Flag {
	fls := make([]*flags.Flag, 0, len(mutator.Types))
	for _, mt := range mutator.Types {
		name := mt.String()
		fls = append(fls, &flags.Flag{
			Name:     configuration.TypeConfigName(name),
			CfgKey:   configuration.MutantTypeEnabledKey(mt),
			DefaultV: mt.EnabledByDefault(),
			Usage:    fmt.Sprintf("enable %q mutants", name),
		})
	}

	return fls
}
