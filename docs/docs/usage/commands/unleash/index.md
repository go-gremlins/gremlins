# Unleash

The main command used in Gremlins is `unleash`, that _unleashes_ the _gremlins_ and starts a mutation test of your code.
If `unleash` is too long to type for you, you can use its aliases `run` and `r`.

To execute a mutation testing run just type

```shell
gremlins unleash
```

To test only some packages, name them. Each path covers its directory and everything below it, and several paths
share one run: one coverage run, one test map and one report for all of them. The paths must be in the same module.

```shell
gremlins unleash ./internal/engine ./cmd/...
```

If the module build requires tags

```shell
gremlins unleash --tags "tag1,tag2"
```

Gremlins mutates only the files the `go` command compiles with these tags, or with the ones in `GOFLAGS` when you give
none, and with the `GOOS`, `GOARCH` and `CGO_ENABLED` that `go env` shows. A file
whose `//go:build` line is false there, or whose name ends in another platform's `_GOOS` or `_GOARCH` suffix (such as
`proc_windows.go` on Linux), is left out of the run: no test run there can reach its code, so its mutants would
only count as not covered. To test such a file, run Gremlins where it is built, or with the tag that builds it.

## Exit codes

Every exit code `unleash` uses. Scripts and agents can rely on them: a code keeps its meaning across releases.
See [What stays stable](../../../stability.md#exit-codes).

| Code | Meaning                                                                                                                  |
|------|--------------------------------------------------------------------------------------------------------------------------|
| 0    | The run passed, or no mutant was in scope (the report says nothing was tested); with `--mutant`, every mutant was KILLED |
| 1    | Gremlins could not run (see below)                                                                                       |
| 10   | Test efficacy is below `--threshold-efficacy`, or a package's is below its threshold                                     |
| 11   | Mutator coverage is below `--threshold-mutant-coverage`, or a package's is below its threshold                           |
| 12   | A mutant ended in a status listed in `--fail-on`                                                                         |
| 13   | `--mutant`: a mutant LIVED                                                                                               |
| 14   | `--mutant`: a mutant is NOT COVERED                                                                                      |
| 15   | `--mutant`: a mutant TIMED OUT, or its RUN TIMED OUT                                                                     |
| 16   | `--mutant`: a mutant is NOT VIABLE                                                                                       |
| 17   | `--mutant`: a mutant ERRORED                                                                                             |
| 18   | `--mutant`: a mutant was SKIPPED                                                                                         |
| 19   | Mutants were run, but every one ended `TIMED OUT`, `RUN TIMED OUT`, `ERRORED`, `NOT VIABLE` or `FLAKY`: the tests judged none of them |
| 20   | `--diff` changed Go files, but none of them is a file the run walked; the files are listed                               |
| 21   | `--mutant`: a mutant is FLAKY                                                                                            |
| 22   | `--mutant`: a mutant is EQUIVALENT, so no test can kill it                                                               |
| 130  | The run was interrupted by SIGINT or SIGTERM before it finished                                                          |

`gremlins unleash --help` lists the same codes, for the version installed.

Gremlins could not run (1): an invalid flag or configuration, no Go module, an `-overlay` in `GOFLAGS`, a coverage run
that failed, or a `--mutant` ID that matches no mutant or several.

Code 19 is returned whatever `--fail-on` says, and before a threshold failure.

With [`--shard`](#shard), codes 10, 11, 12 and 19 come from [`gremlins merge`](../merge.md), which judges the whole
run; a shard that tested its share exits 0.

On the first SIGINT or SIGTERM, the mutants still being tested are stopped and logged as SKIPPED, and the run exits
130. A second signal stops Gremlins at once.

With [`--mutant`](#mutant), the code comes from the selected mutants (0, 13 to 18, 21, or 22) rather than from the
thresholds, `--fail-on` or code 19. When they end differently, it is that of the most urgent status: ERRORED (17),
FLAKY (21), TIMED OUT or RUN TIMED OUT (15), NOT VIABLE (16), SKIPPED (18), NOT COVERED (14), LIVED (13),
EQUIVALENT (22). A mutant with no verdict comes before one that needs a test, and that one before a mutant no test can
kill.

## Mutant IDs

Every mutant has an ID, printed after it in the console and written as `id` in the [JSON output](#output):

```
         LIVED CONDITIONALS_BOUNDARY at cli.go:42:9 [internal/cli/cli.go:parseArgs:CONDITIONALS_BOUNDARY#2]
```

It is made of the file, relative to the module root; the enclosing function (`Type.Method` for a method, the
declared name for a package-level `var`, `const` or `type`); the mutant type; and `#n`, counting the mutants of that
type in that function in source order. The ID stays the same across runs, whatever directory Gremlins is run from,
and across edits outside the function, including ones that move its lines. It changes when the file is renamed or
moved, when the function or its receiver type is renamed, or when a mutant of the same type is added or removed
earlier in the same function. An upgrade of Gremlins can also change it: see
[What stays stable](../../../stability.md#mutant-ids).

## Why a mutant is NOT COVERED

Most NOT COVERED mutants sit on code no test runs, and a test that runs it covers them. Some sit where Go's coverage
profile has no block, so even code the tests run can't show as covered. Gremlins prints the reason under those
mutants, and writes it as `coverage_reason` in the [JSON output](#output):

```
 NOT COVERED ARITHMETIC_BASE at limits.go:3:18 [limits.go:maxSize:ARITHMETIC_BASE#1]
   outside a function body, and no test of its package ran: add a test to the package, or suppress it with ...
```

- **Outside a function body**: package-level `const`, `var` and `type` declarations and function signatures. They
  have no blocks, but they run whenever a test of their package does, so their mutants are tested, with the whole
  package's tests, once the package has a test file or the profile shows its code ran. Without either, add a test
  to the package, or suppress the mutant with a `//nomutant` directive.
- **A switch case**: a case condition has no block of its own, so it counts as covered only once a test selects its
  clause, a later clause or the default. A test fixes this one: add it, or rewrite the switch as `if`/`else`.
- **A later expression of a case list**: in `case a, b+1:`, the clause can run because `a` matched, so only a later
  clause or the default shows that `b+1` was evaluated. A test that reaches one fixes it, or give the expression a
  case of its own.

A NOT COVERED mutant with no reason needs a test that runs its line. With [`--schemata`](#schemata), one whose `reason`
is `not_reached` is in a block the coverage run did run, but its own code didn't run: a condition such as the `a` of
`a && b+1 > 0` stopped before it, or the tests that run it weren't the ones picked for the mutant. See
[A mutant the tests never reach](schemata.md#a-mutant-the-tests-never-reach).

## Flags

`unleash` supports several flags to fine tune its behaviour.

### Arithmetic base

:material-flag: `--arithmetic-base` · :material-sign-direction: Default: `true`

Enables/disables the [ARITHMETIC BASE](../../mutations/arithmetic_base.md) mutant type.

```shell
gremlins unleash --arithmetic-base=false
```

### Cache dir

:material-flag: `--cache-dir` · :material-sign-direction: Default: `""` (no verdict cache)

A directory, outside the module, in which Gremlins keeps each mutant's verdict under a key
derived from the content of everything the verdict depends on. A later run over the same content
reuses the verdict instead of running the mutant's tests again.

To set the directory without this flag, use `unleash.cache-dir` in the configuration file or
`GREMLINS_UNLEASH_CACHE_DIR`. The test map has its own setting, [`--test-map-dir`](#test-map-dir).

The key holds the Gremlins binary, the Go toolchain and its build environment, every variable of
the environment but `PWD`, `OLDPWD`, `SHLVL`, `_`, `GOTMPDIR` and those
[`--cache-env-ignore`](#cache-env-ignore) names, [`--cache-salt`](#cache-salt), `--tags`,
`--test-cpu`, the tests that judge the mutant (with [`--test-selection`](#test-selection), the
selected ones), the mutated file's content, and the content of the tested package's
`go list -deps -test` closure: the files that build each package outside the module and its
module's `go.mod`, every file of each package directory inside it, up to a nested module and
leaving out hidden directories and other packages' test files, every file a package or its tests
embed, and `go.mod`, `go.sum`, `vendor/modules.txt` and any `go.work`.

The test binary also runs with `-test.testlogfile`, the log `go test` keeps for its own result
cache, and `-test.memprofile`, which the binary writes only once that log is complete. The entry
records a digest of every file the tests opened or looked at, a missing one included, and of every
variable they read; a lookup misses when any of them differs, except a variable the key leaves out.
A file outside the module that the tests opened by its absolute path ties the entry to the checkout
that kept it, and nothing is kept when one of the files changed after the tests started. A verdict
is kept only from a test binary that completed its log. `LIVED` is kept from a `go test` that
passed, as `go test`'s own cache keeps passing runs. A `KILLED` could come from one flaky failure,
and would then be served until something in the key changed, so it is kept only under
[`--confirm-kills`](#confirm-kills), once every rerun killed it too; without that flag a killed
mutant is tested again on every run.

What an initialiser or a `TestMain` reads before the tests start leaves no trace in the log. A file
it reads outside the package directories of the closure, such as `../testdata/shared.json`, is
therefore not in the key: when such a file can change a verdict, put its digest in
[`--cache-salt`](#cache-salt), or leave the cache off.

The directory holds nothing but entries, each a small JSON file, so it is safe to delete at any
time, or to prune by age: a missing entry is a miss. A run that crashed can leave `.entry-*`
temporary files, which can go too.

```shell
gremlins unleash --cache-dir="$HOME/.cache/gremlins"
```

[//]: # (@formatter:off)
!!! tip
    When you run Gremlins again and again on your machine, for example while you write tests for `LIVED` mutants, add
    [`--confirm-kills`](#confirm-kills) so that kills are kept too:

    ```shell
    gremlins unleash --cache-dir="$HOME/.cache/gremlins" --confirm-kills=1
    ```

    The first run is slower, because it tests every kill twice. A later one tests again only the mutants of the packages
    you changed and of those that depend on them, and the mutants whose verdict is never kept, such as timed-out ones.
    Without `--confirm-kills` only `LIVED` verdicts are kept, which saves little when your tests kill most mutants.

    A variable that differs from one terminal to the next, such as `TERM_SESSION_ID`, makes every lookup miss: name it
    in [`--cache-env-ignore`](#cache-env-ignore).
[//]: # (@formatter:on)

[//]: # (@formatter:off)
!!! note
    The timeout is not part of the key, so a kept verdict is the one reached under the run that
    kept it. The cache is not used in [integration mode](#integration-mode), nor for a mutant
    whose tests span several packages under [`--cross-package`](#cross-package): every test
    binary would write the same log.
[//]: # (@formatter:on)

### Cache env ignore

:material-flag: `--cache-env-ignore` · :material-sign-direction: Default: `""`

A comma-separated list of environment variables left out of every cache key and lookup, each a name
or a prefix ending in `*`. Because the key holds the whole environment, a variable that changes on
every run, such as a CI job's identifier, makes every lookup miss until it is listed here. List
only variables that can't change a verdict: a kept one is served whatever their values, even when a
test reads them.

```shell
gremlins unleash --cache-dir="$HOME/.cache/gremlins" --cache-env-ignore="GITHUB_RUN_*,CI_JOB_ID"
```

### Cache salt

:material-flag: `--cache-salt` · :material-sign-direction: Default: `""`

A string entered into every cache key, for what can change a verdict outside Gremlins' view:
files an initialiser or a `TestMain` reads outside the closure's package directories, what a
process started by a test reads, anything reached over a network, or a `go test -exec` wrapper.

```shell
gremlins unleash --cache-dir="$HOME/.cache/gremlins" --cache-salt="$(sha256sum testdata.db)"
```

### CI output

:material-flag: `--ci-output` · :material-sign-direction: Default: empty

Appends the results of the run to the given file as `key=value` lines. This is
the format of GitHub's `$GITHUB_OUTPUT` file, and the flag is meant for
[gremlins-action](https://github.com/go-gremlins/gremlins-action), which passes
it to expose the results as step outputs:

```shell
gremlins unleash --ci-output "$GITHUB_OUTPUT"
```

Relative paths start in the directory where you run Gremlins, and the file's
directory is made if it doesn't exist. The file is appended to, never truncated, and gets lines like these:

```
test-efficacy=85.71
mutations-coverage=92.30
mutants-total=40
mutants-killed=30
mutants-lived=5
mutants-not-covered=3
mutants-not-viable=2
mutants-timed-out=0
mutants-run-timed-out=0
mutants-errored=0
mutants-flaky=0
mutants-equivalent=0
mutants-skipped=0
mutants-runnable=0
report=/path/to/report.json
```

`mutants-total` counts every mutant, whatever its status, and the other
`mutants-*` keys, one per status, add up to it.

`report` is the absolute path of the [`--output`](#output) file. With several,
it is the first in `json` or `jsonl`, or the first of all when none is. It is
left out when no report goes to a file. The lines are written even when a threshold fails
the run, but not when Gremlins fails before reporting or when no mutant is in
scope. `--output` and `--silent` work as they do without this flag.

With [`--shard`](#shard), the scores and counts are those of that share alone.
gremlins-action always passes this flag, so the outputs of a sharded step are
partial too: for those of the whole run, pass `--ci-output` to
[`gremlins merge`](../merge.md#ci-output).

The key names are stable: new keys may be added, but none is renamed or removed.

### Conditionals-boundary

:material-flag: `--conditionals-boundary` · :material-sign-direction: Default: `true`

Enables/disables the [CONDITIONALS BOUNDARY](../../mutations/conditionals_boundary.md) mutant type.

```shell
gremlins unleash --conditionals_boundary=false
```

### Conditionals negation

:material-flag: `--conditionals-negation` · :material-sign-direction: Default: `true`

Enables/disables the [CONDITIONALS NEGATION](../../mutations/conditionals_negation.md) mutant type.

```shell
gremlins unleash --conditionals_negation=false
```

### Confirm kills

:material-flag: `--confirm-kills` · :material-sign-direction: Default: `0`

Runs a KILLED mutant's tests this many more times before the kill is booked. A
test that fails at random, or only in some orders, reads as a kill when the
failure falls on a mutant's run, which raises test efficacy without any test
having caught the mutant. With this flag a mutant stays KILLED only if every
rerun kills it too. If a rerun passes, the mutant is `FLAKY`, which counts
toward neither test efficacy nor mutator coverage; if a rerun reaches no
verdict, the mutant takes that rerun's status (`TIMED OUT` or `ERRORED`). The
log names the rerun either way. A flaky kill fails the run by default: see
[`--fail-on`](#fail-on). It costs up to this many more test runs per killed mutant.

```shell
gremlins unleash --confirm-kills=2
```

### Cover packages

:material-flag: `--coverpkg` · :material-sign-direction: Default: empty

Apply coverage analysis in each test to packages matching the patterns.
The default is for each test to analyze only the package being tested, or the
whole module in [integration mode](#integration-mode).

```shell
gremlins unleash --coverpkg "./internal/...,./pkg/..."
```

### Coverage profile

:material-flag: `--coverage-profile` · :material-sign-direction: Default: empty

Reuses a pre-computed Go coverage profile instead of gathering coverage.

Gremlins normally starts by running the whole test suite (with [`--diff`](#diff), that of the
changed packages) to find out which code
is covered, since there is no point mutating code no test exercises. A caller
that has just run that suite itself — a CI pipeline with its own coverage gate,
for instance — is paying for it twice, and on a large suite the coverage run can
cost more than the mutation testing that follows it.

The coverage run is also the baseline check: if the unmutated tests fail or
don't build, the run stops. Reusing a profile skips that run, so Gremlins
checks the profile instead:

- A profile saved by [`--coverage-profile-out`](#coverage-profile-out) carries a
  fingerprint of the tree and settings of the green run that produced it. It is
  refused if any Go file, `go.mod`, `go.sum` or `testdata` file has changed
  since, or if the build tags, cover packages, paths or build settings differ.
  The build settings are the Go version and the `go env` variables that change a
  build, such as `GOFLAGS`, `CGO_ENABLED`, `GOOS` and `GOARCH`. The baseline is
  verified.
- Any other profile is refused if it names a file the module does not hold, or
  a block past the end of its file. Nothing shows that the suite it came from
  passed, so the summary says `Baseline: not verified` and the JSON output has
  `"baseline_verified": false`.

Requires `--coverage-elapsed`, unless Gremlins saved the profile.

```shell
go test ./... -coverprofile coverage.out -count=1
gremlins unleash --coverage-profile coverage.out --coverage-elapsed 2m42s
```

For [integration mode](#integration-mode), add `-coverpkg ./...` to that `go test`. Without it the profile counts each
package's own tests alone, and Gremlins doesn't warn that code only other packages' tests run is `NOT COVERED`.

### Coverage profile out

:material-flag: `--coverage-profile-out` · :material-sign-direction: Default: empty

Saves the coverage profile of a green coverage run at this path, with a
fingerprint next to it (`<path>.gremlins.json`) that records the tree, the
settings, the run's duration and each package's test time. A later run passes
the same path to `--coverage-profile` to skip the coverage run with a verified
baseline. A run whose tests fail saves nothing. The file's directory is made if
it doesn't exist.

```shell
gremlins unleash --coverage-profile-out coverage.out ./internal/engine
gremlins unleash --coverage-profile coverage.out ./internal/engine
```

### Coverage elapsed

:material-flag: `--coverage-elapsed` · :material-sign-direction: Default: empty

How long the test run that produced `--coverage-profile` took.

Gremlins derives the per-mutant timeout from the duration of the coverage run
(see [Timeout coefficient](#timeout-coefficient)), which it cannot measure when
it did not perform that run. Supplying a duration far below the real one makes
mutants that the tests do in fact kill get reported as `TIMED OUT` instead.
The duration also stands in for the package test times a saved profile
records, so every mutant gets the timeout it gives.

The value is any Go duration string.

```shell
gremlins unleash --coverage-profile coverage.out --coverage-elapsed 90s
```

### Cross package

:material-flag: `--cross-package` · :material-sign-direction: Default: `false`

By default a mutant is tested only by the tests of its own package. A test in another package
that exercises the mutated code never runs, so a mutant your suite does catch can be reported
as `LIVED`.

With this flag Gremlins also runs the tests of every package in the module that **depends on**
the mutated one, through its code or through its tests, in the same `go test` invocation. The
dependents come from a single `go list`, so no extra coverage run is needed.

It is off by default because it is slower: each dependent package is rebuilt and its tests run
for every mutant. It has no effect in [integration mode](#integration-mode), which already runs
the whole module.

```shell
gremlins unleash --cross-package
```

[//]: # (@formatter:off)
!!! tip
    A line executed only by another package's tests is `NOT COVERED` and never tested. Add
    [`--coverpkg`](#cover-packages) with your module's packages so the coverage run counts it,
    or keep [`--test-selection`](#test-selection) on (the default), whose map sees those lines.
    A `-run` in `GOFLAGS` turns the selection off, so there is no map: set `--coverpkg` then.
[//]: # (@formatter:on)

### Detect equivalent

:material-flag: `--detect-equivalent` · :material-sign-direction: Default: `false`

Some mutants can't change what the code does, so no test can ever kill them: `x * 1` turned into `x / 1` is still `x`.
They end up `LIVED`, pull test efficacy down and can fail a threshold that no test would fix.

With this flag, Gremlins compiles the package of each `LIVED` mutant once more, with the mutant and without running
anything, and compares the result with the compiled original. If the compiler made the same code of both, the mutant is
reported as `EQUIVALENT`. It is left out of test efficacy. It still counts as covered in mutator coverage, so
the flag never lowers that score.

```shell
gremlins unleash --detect-equivalent
```

An `EQUIVALENT` mutant is certain, for the platform and the build tags of the run. A `LIVED` one is not certain to need
a test: the compiler finds only some equivalent mutants, since two pieces of code can differ and still always do the
same. In `if a > b { return a }; return b`, turning `>` into `>=` changes nothing, but it does change the comparison the
compiler writes. Silence such a mutant with a [`//nomutant`](../../nomutant-directive.md) directive.

A few mutants are never checked, and stay `LIVED`, because the compiled package doesn't show all they do: those in a
generic function or a method of a generic type, which the compiler turns into code only where it is used, and those
outside a declared function's body, such as in a constant that only other packages read.

It costs one compile of a package per `LIVED` mutant, plus one per package that has any. The tests don't run again. If a
compile fails, the log says so and the mutant stays `LIVED`. When the original of a package fails to compile three
times, Gremlins stops trying, and every mutant left in that package stays `LIVED`.

### Exclude files

:material-flag: `--exclude-files/-E` · :material-sign-direction: Default: empty

Allows to exclude generated or not important files.

If a file's path matches a regular expression, it is skipped from execution and threshold calculation. The path starts
at the module root, with `/` between directories, whichever packages the run is given. The file names in the console and
in the report start at the directory the run is given instead, so take the path from a mutant's ID, which has all of it.

Whatever this flag says, Gremlins never mutates test files, `vendor` directories, directories whose names start with `.`
or `_`, nested modules, and files the `go` command does not build here. It leaves out `testdata` directories too, unless
the run is given a directory inside one. By default it mutates everything else, generated code included.

```shell
gremlins unleash --exclude-files "_(gen|wrap).go"
```

You can provide a few rules. File is skipped if matches any regexp.

```shell
gremlins unleash -E "_(gen|wrap).go$" -E "^(generate|wrap)/" -E "internal/super_old/"
```

### Exclude calls

:material-flag: `--exclude-calls` · :material-sign-direction: Default: empty

Skips the mutants inside the arguments of calls to the given functions. It is meant for logging and debugging calls,
whose arguments are rarely worth a test.

```shell
gremlins unleash --exclude-calls 'log.*,log/slog.*,fmt.Print*'
```

```go
slog.Info("done", "left", total-done) // the subtraction is SKIPPED
logger.Info("done", "left", total-done) // SKIPPED too, when logger is a *slog.Logger
```

A pattern is the package's import path, a dot, and the name of a function or of a type and its method. Each `*` in the
name stands for any text. Separate several patterns with commas, or repeat the flag; in the configuration file,
`unleash.exclude-calls` is a list.

| Pattern | Calls it matches |
|---|---|
| `log.*` | Every function of `log`, and every method of its types, such as `(*log.Logger).Printf` |
| `log/slog.Logger.*` | The methods of `slog.Logger`, whatever the variable is called |
| `fmt.Print*` | `fmt.Print`, `fmt.Printf` and `fmt.Println` |
| `example.com/app/internal/debug.Dump` | One function of your own |

- The function is found from the types, so an import alias, a dot import or an embedded logger doesn't matter. A
  method called through an interface is matched under the interface, not under the type behind it. A call through a
  local variable or a struct field that holds a function is not matched, nor is a method of an interface without a
  name, such as `interface{ Trace(int) }`.
- Everything between the call's parentheses is skipped, including nested calls, except the bodies of function literals:
  a mutant there is skipped only when a matching call inside the body holds it. The code around the call, such as an
  `if` that guards it, is not skipped either.
- The mutants are reported as `SKIPPED`, with the reason `excluded_call` in the [JSON report](#output), so they count
  in neither the test efficacy nor the mutator coverage. To skip a single place, use a
  [`//nomutant` directive](../../nomutant-directive.md).

### Diff

:material-flag: `--diff`/`-D` · :material-sign-direction: Default: empty

Run tests only for mutants inside the changes between the current state and a base. The default is each mutant
covered by tests.

How the base is read depends on the repository:

- In a git repository, the base is a git reference, such as a branch or a commit. The diff runs from the merge base
  with it, and files git doesn't track yet count as changed.
- When the nearest repository above the module has a `.jj` directory, colocated with git or not, Gremlins asks jj
  and reads the base as a jj revision, such as `trunk()`, `@-` or a change ID. The diff runs from
  `fork_point(<base> | @)` to the working copy `@`. A remote bookmark is written `main@origin`, not `origin/main`.
  If `jj` isn't on the `PATH`, a colocated repository falls back to git.
- Outside any git or jj repository, the run stops with an error.

The coverage run takes only the tests of the packages where a Go file changed, tests and deleted files included, and with
[`--cross-package`](#cross-package) those of the packages that depend on them. A failing test anywhere else doesn't stop
the run. All the tests run with [`--coverpkg`](#cover-packages) or a `-coverpkg` in `GOFLAGS`, in
[integration mode](#integration-mode) and with [`--coverage-profile-out`](#coverage-profile-out).

If the changes touch no mutant, for example a change to docs or tests only, no mutant is tested: the run says so
and exits with code 0, whatever the thresholds. No test runs either when the changes leave no package with tests to run,
so the summary says `Baseline: not verified`. That is so for changes to docs, to files under `testdata`, to packages
without tests, or that only delete a package. Mutants of the changes that are not covered still fail
`--threshold-mutant-coverage`.

If the diff changes Go files but none of them is a file the run walks, for example because the paths do not meet,
the run lists them and exits with code 20. With an empty `--fail-on`, a `--diff` run can pass while its changed
mutants time out or error, so Gremlins warns about it.

#### Branch merge base

```shell
gremlins unleash --diff "origin/main"
```

#### Commit

```shell
gremlins unleash --diff "b62af323"
```

#### PR

```shell
gremlins unleash --diff "origin/$GITHUB_BASE_REF"
```

Use `actions/checkout@v7` with `fetch-depth: 0` to fetch all history.

#### Jujutsu

```shell
gremlins unleash --diff "trunk()"
gremlins unleash --diff "main@origin"
```

### Dry run

:material-flag:`--dry-run`/`-d` · :material-sign-direction: Default: false

Lists the mutants without testing them. The tests still run once, to gather the coverage that tells `RUNNABLE` mutants
from `NOT COVERED` ones, and again to build the [test map](#test-selection) when it isn't cached. Reuse a
[`--coverage-profile`](#coverage-profile) to skip the coverage run.

```shell
gremlins unleash --dry-run
```

### Statuses output

:material-flag: `--output-statuses` · :material-sign-direction: Default: empty - show all

The short form `-S` is [deprecated](../../../upgrading.md#deprecated-names) and works until 2.0.

Prints only the mutants with these statuses, one [letter](#filter-letters) each. Use it to see the important findings
of a big project. The [`--output`](#output) report and the summary still count every mutant.

Any other letter stops the run before it starts, with exit code 1.

### Examples

#### Show only `LIVED` and `NOT COVERED`

```shell
gremlins unleash --output-statuses "lc"
```

Output

```
         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3
   NOT COVERED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3
```

#### Filter out `SKIPPED` and `KILLED`

```shell
gremlins unleash --output-statuses lctv
```

Output

```
         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3
   NOT COVERED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3
    NOT VIABLE CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3
     TIMED OUT CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3
```

### Filter letters

- `l` - LIVED
- `c` - NOT COVERED
- `t` - TIMED OUT and RUN TIMED OUT
- `k` - KILLED
- `v` - NOT VIABLE
- `s` - SKIPPED
- `r` - RUNNABLE
- `e` - ERRORED
- `f` - FLAKY
- `q` - EQUIVALENT

### Diff statuses output

:material-flag: `--output-diff-statuses` · :material-sign-direction: Default: empty - no diffs shown

Prints a unified diff of the original vs mutated code snippet for mutants whose status matches
the filter. Only `l` (LIVED) and `k` (KILLED) are accepted — other statuses are not valid because
diffs are only meaningful for mutants that were actually executed and had their source changed. Any other
letter stops the run before it starts, with exit code 1.

This flag works in combination with `--output-statuses`: a mutant that is hidden by
`--output-statuses` will produce no output at all — no status line and no diff.

#### Examples

##### Show diff for survived mutants

```shell
gremlins unleash --output-diff-statuses l
```

Output

```
         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3
         -x > y
         +x >= y
```

##### Show diff for both lived and killed mutants

```shell
gremlins unleash --output-diff-statuses lk
```

### Filter letters

- `l` - LIVED
- `k` - KILLED

### Fail on

:material-flag: `--fail-on` · :material-sign-direction: Default: `errored,flaky`

A comma-separated list of statuses that fail the run with exit code 12 when
any mutant ends in one of them, even if the thresholds are met. The allowed
values are `timed-out` (TIMED OUT or RUN TIMED OUT), `errored` and `flaky`. None of them counts toward test
efficacy or mutator coverage, so a run whose list leaves one out can pass with
mutants the tests never judged. A threshold failure (exit code 10 or 11) is
reported first.

By default a mutant whose run broke (`ERRORED`) or whose kill did not repeat (`FLAKY`, only with
[`--confirm-kills`](#confirm-kills)) fails the run, and a timed-out one does not: a mutant that loops forever
times out in a healthy run too. With [`--test-memory-limit`](#test-memory-limit), a healthy run can have `ERRORED`
mutants as well: one that loops forever and allocates on every pass goes over the limit each time. Suppress it with a
[`//nomutant` directive](../../nomutant-directive.md) on its line, or leave `errored` out of the list. The list you give
replaces the default one, so name every status that should fail the run:

```shell
gremlins unleash --fail-on=timed-out,errored,flaky
```

To let no status fail the run, pass an empty list with `--fail-on=` or set `unleash.fail-on: ""` in the
[configuration](../../configuration.md). An empty `GREMLINS_UNLEASH_FAIL_ON` counts as not set.

### Increment decrement

:material-flag: `--increment-decrement` · :material-sign-direction: Default: `true`

Enables/disables the [INCREMENT DECREMENT](../../mutations/increment_decrement.md) mutant type.

```shell
gremlins unleash --increment-decrement=false
```

### Integration mode

:material-flag:`--integration`/`-i` · :material-sign-direction: Default: false

In _normal mode_, Gremlins executes only the tests of the packages where the mutant is found.
This is done to optimize the performance, running less test cases for each mutation.

The drawback of this approach lies in the fact that if a mutation in a package influences the tests
of another package, this is not caught by Gremlins. In general, this is an acceptable drawback
because packages should rely on their own tests, not on the tests of other packages.

Nonetheless, there may be cases where you may want to run all the test suite for each mutation, for
example if you are analysing integration or E2E tests. In this scenario, you can enable _integration mode_.
However, you should be aware that integration mode is generally much slower, and you can also get
slightly different results depending on your test suite.

The coverage run then counts the whole module too, so code in a function that only another package's tests run is
covered and its mutants are tested. A mutant in a package-level `const` or `var` can still be `NOT COVERED` when its
package has no tests, even if another package's test would kill it: Go's coverage profile has no blocks there. See
[Why a mutant is NOT COVERED](#why-a-mutant-is-not-covered). Set [`--coverpkg`](#cover-packages) to count fewer
packages.

```shell
gremlins unleash --integration
```

### Invert assignments

:material-flag: `--invert-assignments` · :material-sign-direction: Default: `true`

Enables/disables the [INVERT ASSIGNMENTS](../../mutations/invert_assignments.md) mutant type.

```shell
gremlins unleash --invert-assignments
```

### Invert bitwise

:material-flag: `--invert-bitwise` · :material-sign-direction: Default: `true`

Enables/disables the [INVERT BITWISE](../../mutations/invert_bitwise.md) mutant type.

```shell
gremlins unleash --invert-bitwise=false
```

### Invert bitwise assignments

:material-flag: `--invert-bitwise-assignments` · :material-sign-direction: Default: `true`

Formerly `--invert-bwassign`, which is [deprecated](../../../upgrading.md#deprecated-names) and works until 2.0.

Enables/disables the [INVERT BITWISE ASSIGNMENTS](../../mutations/invert_bitwise_assignments.md) mutant type.

```shell
gremlins unleash --invert-bitwise-assignments=false
```

### Invert logical operators

:material-flag: `--invert-logical` · :material-sign-direction: Default: `true`

Enables/disables the [INVERT LOGICAL](../../mutations/invert_logical.md) mutant type.

```shell
gremlins unleash --invert_logical
```

### Invert loop control

:material-flag: `--invert-loop-control` · :material-sign-direction: Default: `true`

Formerly `--invert-loopctrl`, which is [deprecated](../../../upgrading.md#deprecated-names) and works until 2.0.

Enables/disables the [INVERT LOOP CONTROL](../../mutations/invert_loop.md) mutant type.

```shell
gremlins unleash --invert-loop-control=false
```

### Flip booleans

:material-flag: `--flip-booleans` · :material-sign-direction: Default: `false`

Enables/disables the [FLIP BOOLEANS](../../mutations/flip_booleans.md) mutant type, which turns a `true`
literal into `false` and the other way round. Literals in `const` declarations are not mutated.

```shell
gremlins unleash --flip-booleans
```

### Invert negatives

:material-flag: `--invert-negatives` · :material-sign-direction: Default: `true`

Enables/disables the [INVERT NEGATIVES](../../mutations/invert_negatives.md) mutant type.

```shell
gremlins unleash --invert_negatives=false
```

### Mutant

:material-flag: `--mutant` · :material-sign-direction: Default: empty

Tests only the mutants with these [IDs](#mutant-ids), comma-separated, so a test written to kill one can be checked in
seconds instead of rerunning everything. A unique prefix of an ID is enough.

There is no coverage run, and `--diff` does not apply. With [`--test-selection`](#test-selection) on (the default),
only the tests the test map lists for the mutant run, and a mutant the map says no test reaches is NOT COVERED without
running anything. With `--test-selection=false`, each mutant's package tests run once against it, so a mutant no test
reaches is LIVED. With no coverage run to
derive a timeout from, a mutant times out after `--timeout-min`, or 5 minutes when it is not set, or at
`--timeout-max` when that is lower.

Without a [coverage profile](#coverage-profile), the summary says `Baseline: not verified` and the JSON report has
`"baseline_verified": false`. A KILLED mutant alone cannot tell you whether the unmutated tests passed.

The status of each mutant is printed, and `--output` writes the usual JSON report. The exit code is 0 when every
mutant is KILLED, and otherwise names the most urgent status among them (13 to 18, or 21, see [Exit codes](#exit-codes)).

Thresholds and `--fail-on` do not apply. An ID that matches no mutant, or a prefix that matches several, is an error
that names the candidates, so a stale ID never passes by testing nothing. IDs change when the code they name changes
(see [Mutant IDs](#mutant-ids)), so rerun Gremlins to list the current ones.

```shell
gremlins unleash --mutant 'internal/cli/cli.go:parseArgs:CONDITIONALS_BOUNDARY#2,internal/cli/cli.go:parseArgs:CONDITIONALS_NEGATION#1'
```

### Output

:material-flag: `--output`/`-o` · :material-sign-direction: Default: empty

Writes the results to this file, in a machine readable format. Its directory is made if it doesn't exist.

```shell
gremlins unleash --output=output.json
```

With `-`, the report goes to standard output and the run's progress to standard error, so a script or an agent
can pipe it without a temporary file:

```shell
gremlins unleash --output - | jq '.files[].mutations[] | select(.status == "LIVED")'
```

To write to a file that is itself named `-`, give it a path: `--output ./-`.

To write several reports in one run, repeat the flag:

```shell
gremlins unleash -o report.json -o mutants.sarif -o elements=mutation.json
```

The file's extension picks the [format](#output-format), or a type before a `=` names it, as in `elements=mutation.json`.
Only one report can go to standard output, and two can't go to the same file. To write to a file
with a `=` in its name, give it a path: `--output ./a=b.json`.

If one report can't be written, the others still are, and the run exits 1. The `verdict` in those is still the one of the
mutants and can say `"pass": true`, so rely on the [exit code](#exit-codes).

In the [configuration file](../../configuration.md), `unleash.output` takes one value or a list. The flag replaces that
list, so `--output=` writes no report. The `GREMLINS_UNLEASH_OUTPUT` variable holds one output only.

The JSON report has the following structure:

[//]: # (@formatter:off)

```json
{
  "schema_version": 1,
  //(1)
  "go_module": "github.com/go-gremlins/gremlins",
  "test_efficacy": 82.00,
  //(2)
  "mutations_coverage": 80.00,
  //(3)
  "mutants_total": 102,
  //(4)
  "mutants_killed": 82,
  "mutants_lived": 8,
  "mutants_not_viable": 2,
  //(5)
  "mutants_not_covered": 10,
  "mutants_timed_out": 0,
  "mutants_run_timed_out": 0,
  "mutants_errored": 0,
  "mutants_flaky": 0,
  "mutants_equivalent": 0,
  "mutants_skipped": 0,
  "mutants_runnable": 0,
  "elapsed_time": 123.456,
  "baseline_verified": true,
  "baseline": {"status": "passed"},
  //(22)
  //(6)
  "verdict": {
    "pass": false,
    "exit_code": 10,
    "reasons": ["below efficacy-threshold"],
    "tested": 92,
    "matched_files": 3
  },
  //(14)
  "timeout": 12.5,
  //(15)
  "package_timeouts": {"github.com/go-gremlins/gremlins": 12.5},
  //(23)
  "shard": {"index": 2, "count": 5, "digest": "9f86d081884c7d65...", "sarif": {}},
  //(24)
  "environment": {"os": "linux", "arch": "amd64", "go": "go1.27.5", "gremlins": "v0.11.0", "goflags": "", "cgo_enabled": "1"},
  //(25)
  "diff": {
    "base": "origin/main",
    "files": [
      {"file_name": "myFile.go", "changes": [{"start_line": 8, "end_line": 12}], "walked": true}
    ]
  },
  //(16)
  "test_map": {"tests": 120, "mapped": 118, "reused": 96},
  //(17)
  "config": {"unleash.workers": 4, "unleash.diff": "origin/main"},
  //(18)
  "files": [
    {
      "file_name": "myFile.go",
      "mutations": [
        {
          "id": "myFile.go:parseArgs:CONDITIONALS_NEGATION#1",
          //(7)
          "line": 10,
          "column": 8,
          //(8)
          "end_line": 10,
          "end_column": 10,
          "type": "CONDITIONALS_NEGATION",
          "status": "LIVED",
          "package": "github.com/go-gremlins/gremlins",
          "function": "parseArgs",
          //(9)
          "original": "\tif len(args) == 0 {",
          //(10)
          "mutated": "\tif len(args) != 0 {",
          "tests_run": ["github.com/go-gremlins/gremlins.TestParseArgs"],
          //(11)
          "elapsed": 1.82,
          "timeout_used": 12.5
          //(19)
        },
        {
          "id": "myFile.go:parseArgs:ARITHMETIC_BASE#1",
          "line": 14,
          "column": 12,
          "end_line": 14,
          "end_column": 13,
          "type": "ARITHMETIC_BASE",
          "status": "SKIPPED",
          "package": "github.com/go-gremlins/gremlins",
          "function": "parseArgs",
          "reason": "suppressed",
          "reason_detail": "the offset is checked by the caller"
          //(20)
        },
        {
          "id": "myFile.go:maxSize:ARITHMETIC_BASE#1",
          "line": 3,
          "column": 18,
          "end_line": 3,
          "end_column": 19,
          "type": "ARITHMETIC_BASE",
          "status": "NOT COVERED",
          "package": "github.com/go-gremlins/gremlins",
          "coverage_reason": "outside a function body, and no test of its package ran: ..."
          //(12)
        },
        {
          "id": "myFile.go:parseArgs:CONDITIONALS_BOUNDARY#1",
          "line": 14,
          "column": 9,
          "end_line": 14,
          "end_column": 10,
          "type": "CONDITIONALS_BOUNDARY",
          "status": "KILLED",
          "killed_by": ["github.com/go-gremlins/gremlins.TestParseArgs"],
          //(13)
          "retried": true
          //(21)
        }
      ]
    }
  ]
}
```

[//]: # (@formatter:on)

1. The version of this format. It works like a major version number: it goes up only when a field is removed, renamed
   or changes meaning, or when an existing value is removed or renamed. A minor release of Gremlins can add fields and
   values without changing it. See [What stays stable](../../../stability.md#json-report).
2. This is a percentage expressed as floating point number.
3. This is a percentage expressed as floating point number.
4. Every mutant in `files`, whatever its status. The `mutants_*` status counts add up to it.
5. NOT VIABLE mutants are excluded from test efficacy and mutations coverage.
6. The elapsed time is expressed in seconds, expressed as floating point number.
7. The mutant's stable ID, also printed after each mutant in the console. See [Mutant IDs](#mutant-ids).
8. Where the mutated operator ends: `end_column` is the column just past it, so `line`:`column` to `end_line`:`end_column` is the text the mutant rewrites.
9. The declaration that holds the mutant, as in its [ID](#mutant-ids).
10. `original` and `mutated` are the lines the mutant rewrites, before and after. They are set only for mutants that
    were run, so not for NOT COVERED, SKIPPED or dry-run ones.
11. The tests run against the mutant when [`--test-selection`](#test-selection) narrowed them; for a LIVED mutant,
    the tests that reached it and still passed. Absent when the package's whole suite ran, and on an EQUIVALENT
    mutant, which no test can kill.
12. On a NOT COVERED mutant whose line the coverage profile can't show as run, why, and whether a test or a code
    change fixes it; see [Why a mutant is NOT COVERED](#why-a-mutant-is-not-covered). Absent otherwise.
13. On a KILLED mutant, the top-level tests that failed against it, as `<import path>.<test name>`. Tests run with
    `-failfast`, so usually this is the first test of each package that failed. Absent when the run named none, such
    as a test binary that crashed before a test failed, or a kill served from a cache entry written before this field.
14. Whether the run passes, and if not the exit code it ends with and why. For a [`--mutant`](#mutant) run that is the
    mutants' own verdict, as the process exits. `tested` counts every mutant that is neither NOT COVERED nor SKIPPED,
    including one whose status came from the [verdict cache](#cache-dir); `matched_files` the changed Go files the run
    walked under `--diff`, and otherwise the files with a mutant. The report is written for every run that ends with a
    verdict, including one with no mutants in scope and a `--diff` that matched no file, and for one that stopped
    because the unmutated tests failed. A run removes the report an earlier run left at the same path before it checks
    its settings, so a missing report always means a failure. So does a [JSON Lines](#output-format) report without its
    final `run` line: that run didn't finish. Only a command line or a configuration file Gremlins cannot read stops it
    sooner, with exit code 1 and the old reports left in place. An unknown `--output` type and two outputs with the same
    file count as such. A directory as `--output` stops the run before it starts; a link or a device such as
    `/dev/stdout` is written through and never removed. When one of several reports can't be written, the run exits 1,
    but the verdict in the others is still the one of the mutants and can say `"pass": true`.
15. The longest any mutant's tests were allowed, in seconds: the whole run's timeout. A mutant whose packages
    all have their own time from the coverage run gets a shorter one, in `timeout_used`. See
    [Timeout coefficient](#timeout-coefficient).
16. Only with [`--diff`](#diff): the base, and each changed Go file with its changed lines. `walked` is false for a
    file the run never reached, such as one outside the packages given.
17. Only with [`--test-selection`](#test-selection) on (the default): how many tests the map tried, how many it holds and how many
    came from its cache.
18. Every setting the run read, after flags, the config file and defaults, keyed as in the
    [configuration file](../../configuration.md), plus `unleash.mutant`. `unleash.workers` is the number of workers
    the run used, so a `--workers` of 0 shows as one for each CPU.
19. In seconds, set once the mutant's tests ran: how long they took, reruns for
    [`--confirm-kills`](#confirm-kills) included, and how long each run was allowed.
20. Why the mutant has its status, when the status does not say: `timeout`, `memory_limit`
    ([`--test-memory-limit`](#test-memory-limit)), `signal`, `no_failing_test` (go test failed, but no test did) or
    `start_failed` for a TIMED OUT, RUN TIMED OUT or ERRORED mutant; `apply_failed` for one that could not be written; `build_failed`
    for NOT VIABLE; `suppressed` for one a
    [`//nomutant`](../../nomutant-directive.md) directive SKIPPED, with the directive's note in `reason_detail`;
    `excluded_call` for one SKIPPED by [`--exclude-calls`](#exclude-calls), with the function in `reason_detail`;
    `not_in_diff` for one SKIPPED because `--diff` did not change its line; `cached` for one whose status came from
    the [verdict cache](#cache-dir), with no run to time; `not_reached` for one whose tests ran with
    [`--schemata`](#schemata) and never reached its code: NOT COVERED when they passed, ERRORED when they failed.
    `reason_detail` otherwise holds the signal, the memory used, the error, the tests that failed or the first line
    of go's output.
21. Present only when the status comes from a second run, after the first
    timed out. See [Retry timed out](#retry-timed-out).
22. Whether the unmutated tests passed: `passed`, `failed`, or `not_verified` when nothing showed them passing, with
    the reason in `reason`. `failed` also covers a package or a test that doesn't build. `reason` then names the first
    ten that failed, tests as `<import path>.<test name>`. Such a run stops there: its report holds no mutants, and its
    `verdict` doesn't pass. `baseline_verified` is true only for `passed`. See [Coverage profile](#coverage-profile).
    With [`--diff`](#diff), it covers only the tests that run took: usually those of the changed packages.
23. How long, in seconds, the tests of each package are allowed, from the package's own time in the coverage run. A
    mutant whose tests span several packages gets the longest of theirs, and one with a package that has no time of
    its own gets `timeout`. Packages with no tests are left out: they run none. `timeout_used` can be shorter: under
    [`--test-selection`](#test-selection) it follows the tests selected, and [`--retry-timed-out`](#retry-timed-out)
    shortens the first run. Absent when one fixed timeout holds for every mutant, which `timeout` then gives: with
    `--mutant` and in [integration mode](#integration-mode).
24. Only with [`--shard`](#shard): the share of the mutants this report holds. `digest` covers the module's code and
    the mutants of every shard, so shards of the same run have the same one. `sarif` has the [SARIF](#sarif) result of
    each LIVED mutant, by its ID, for `merge` to write that format. A shard isn't judged, so its report has no
    `verdict`, unless the shard itself failed: that of the [merged report](../merge.md) is the run's.
25. What the run tested with: the platform, the Go version, `GOFLAGS` and `CGO_ENABLED`, as `go env` gives them in the
    module, and the version of Gremlins, `(devel)` for a build that recorded none.

[//]: # (@formatter:off)
!!! warning
    The JSON output file is not _pretty printed_; it is optimised for machine reading.
[//]: # (@formatter:on)

### Output format

The type before the `=` in [`--output`](#output) names the format of the report, as in `--output json=report.txt`.
Without a type the file's extension selects it, and standard output gets `json`.

| Type       | Extension       | What it is                                                                   |
|------------|-----------------|------------------------------------------------------------------------------|
| `json`     | any other       | The report described in [Output](#output)                                    |
| `jsonl`    | `.jsonl`        | The same report as [JSON Lines](#json-lines), written while the run goes on  |
| `sarif`    | `.sarif`        | The LIVED mutants as [SARIF 2.1.0](#sarif), for code scanning                |
| `html`     | `.html`, `.htm` | A [page](#html) that shows each mutant in the source                         |
| `elements` | none            | The [JSON format](#mutation-testing-elements) of Stryker and its dashboard   |

A [shard](#shard) and [`merge`](../merge.md) can't write every type:

| Type               | Run without `--shard` | Shard | `merge` |
|--------------------|-----------------------|-------|---------|
| `json`, `jsonl`    | Yes                   | Yes   | Yes     |
| `sarif`            | Yes                   | No    | Yes     |
| `html`, `elements` | Yes                   | No    | No      |

#### JSON Lines

With `jsonl`, Gremlins writes one line for each mutant as soon as it has its final status, so a script or an agent can
act on the first survivors while the run goes on:

```shell
gremlins unleash --output jsonl=- | jq -c 'select(.status == "LIVED") | {id, original, mutated}'
```

Each line is a JSON object whose `event` says what it holds:

```json
{"event":"mutant","file_name":"myFile.go","id":"myFile.go:parseArgs:CONDITIONALS_NEGATION#1","status":"LIVED"}
{"event":"run","schema_version":1,"mutants_total":1,"mutants_lived":1,"verdict":{"pass":true,"tested":1}}
```

- `mutant`: the fields of an entry of `mutations`, with the `file_name` of the file that holds it. Mutants come in the
  order they finish.
- `run`: the last line, with every other field of the report but `files`.

The examples above leave out most fields. A file whose last line is not a `run` isn't a finished run: it was
interrupted or it failed, so don't read the mutants it holds as the whole result.

#### SARIF

```shell
gremlins unleash --diff origin/main --output mutants.sarif
```

One result per LIVED mutant, here only those on a changed line, for tools such as GitHub code scanning. The rule is the
mutator, with a link to its page in these docs, and the message names the operator before and after. File paths start at
the root of the git or jj repository, or at the module root outside one. Columns count UTF-16 code units. The
[mutant ID](#mutant-ids) is the `primaryLocationLineHash` in `partialFingerprints`.

The report leaves out every other mutant, such as those that are NOT COVERED, TIMED OUT, ERRORED or FLAKY, and the
verdict of the run. A [dry run](#dry-run) writes an empty list of results, the same as a run with no survivors, so rely
on the [exit code](#exit-codes) to know whether a run passed, and don't upload the report of a dry run.

To show the mutants in GitHub code scanning, see [Code scanning](../../ci/github-action.md#code-scanning). Before you
upload a report from a workflow of your own:

- No file is written when the unmutated tests fail, or when [`--diff`](#diff) changed Go files and none of them is in
  the run. Upload only when the file exists.
- A [`--mutant`](#mutant) run reports only the mutants you picked. Don't upload it: code scanning can take the missing
  ones as fixed and close their alerts.
- GitHub's upload action logs a warning about an "inconsistent fingerprint value" for each mutant, because the
  fingerprint is the mutant ID and not the action's own hash of the line. You can ignore it.

#### HTML

```shell
gremlins unleash --output report.html
```

The page lists the files with their scores, and shows each mutant in its source, with the code it put there and the
tests that ran against it. It is one file that needs no network, so it can be kept as a CI artifact. It holds the
source of every file with a mutant, and the run's settings, such as the path given to [`--output`](#output): share it
as you would share the code.

The page is the viewer of [mutation-testing-elements](https://github.com/stryker-mutator/mutation-testing-elements),
which other mutation testing tools use too, and its scores are that project's, not Gremlins'. Its _mutation score_ counts
a timed-out mutant as detected and a NOT COVERED one as undetected, while [test efficacy](#threshold-efficacy) leaves
both out. Its colors change at 60 and 80, whatever the thresholds of the run.

#### mutation-testing-elements

```shell
gremlins unleash --output elements=mutation.json
```

The data behind the HTML page, in the
[JSON format](https://github.com/stryker-mutator/mutation-testing-elements/tree/master/packages/report-schema) that
Stryker and other tools share, for whatever reads it, such as the Stryker dashboard. The statuses map as follows; the
reason of a mutant, where it has one, is in `statusReason`:

| Gremlins                     | mutation-testing-elements                                                      |
|------------------------------|--------------------------------------------------------------------------------|
| `KILLED`                     | `Killed`                                                                       |
| `LIVED`                      | `Survived`                                                                     |
| `NOT COVERED`                | `NoCoverage`                                                                   |
| `TIMED OUT`, `RUN TIMED OUT` | `Timeout`                                                                      |
| `NOT VIABLE`                 | `CompileError`                                                                 |
| `ERRORED`, `FLAKY`           | `RuntimeError`, which the score leaves out; `statusReason` starts with `FLAKY` |
| `SKIPPED`                    | `Ignored`                                                                      |
| `EQUIVALENT`                 | `Ignored`, which the score leaves out; `statusReason` starts with `EQUIVALENT` |
| `RUNNABLE`                   | `Pending`                                                                      |

`coveredBy` holds the tests that [`--test-selection`](#test-selection) ran against the mutant, and `testFiles` groups
the tests by package, under a name such as `example.com/pkg/*_test.go`, since Gremlins doesn't know the file of each.
`config` holds the run's settings.

A mutant is shown in the file it changes, even where a `//line` directive makes `json` and `jsonl` name another one. Its
`replacement` includes the parentheses Gremlins adds to keep the grouping, so `a || b || c` can become `(a || b) && c`.

Unlike `json` and `jsonl`, `sarif`, `html` and `elements` can't say why a run tested nothing. They write no report when
the unmutated tests fail, or when [`--diff`](#diff) changed Go files and none of them is in the run.

### Remove self-assignments

:material-flag: `--remove-self-assignments` · :material-sign-direction: Default: `true`

Enables/disables the [REMOVE_SELF ASSIGNMENTS](../../mutations/remove_self_assignments.md) mutant type.

```shell
gremlins unleash --remove-self-assignments
```

### Retry timed out

:material-flag: `--retry-timed-out` · :material-sign-direction: Default: `false`

A mutant can time out only because the machine was busy, for instance with
the other workers' tests. With this flag, once every other mutant is done,
Gremlins runs each `TIMED OUT` or `RUN TIMED OUT` mutant once more, one at a
time, and reports the verdict of that run. In the
[JSON output](#output) such a mutant has `"retried": true`.

Since a timed-out mutant gets a second run, the first run of each mutant
lowers the 60-second floor under a timeout from its package's own time, or from
its selected tests' time under [`--test-selection`](#test-selection), to 10
seconds (see [Timeout coefficient](#timeout-coefficient)). The second run keeps
the 60 seconds over the same time, so a mutant that timed out only because the
floor was short still gets its verdict.

A mutant that ran with nothing beside it, with one worker or under
[`--mutant`](#mutant), is not run again: a second run would only repeat it,
so its one run keeps the 60-second floor. A mutant that really hangs times out
twice, so each one costs a second timeout.

```shell
gremlins unleash --retry-timed-out
```

### Schemata

:material-flag: `--schemata` · :material-sign-direction: Default: `false`

Without this flag, every mutant's test run builds the package's tests again,
with that one mutant in them. With it, Gremlins rewrites each mutated package
once, so that every mutant is in the code behind a switch, builds each test
binary once, and runs that binary once per mutant with only that mutant
switched on. On a module whose tests take long to build, most of a run's time
goes away.
[Mutant schemata](schemata.md) explains the technique, the sites it can't
place yet and how its results compare with the per-mutant runner.

The binaries run in the module's own package directories, as `go test` runs
them, so tests that read their testdata see what they always see. A mutant's
status comes from its tests, as without the flag: `KILLED` when one fails,
`LIVED` when they all pass. If the mutant's code never ran, a pass is
`NOT COVERED` and a failure `ERRORED`: see
[A mutant the tests never reach](schemata.md#a-mutant-the-tests-never-reach).
At the end of the run the log says how many mutants ran against the schema
build and how many fell back to a build of their own.

Before any mutant runs, each binary runs once with no mutant switched on,
with every test the run's mutants select in its package, within the bound a
mutant's run of them gets. A mutant the rewrite cannot place, whose package
does not build rewritten, or that selects a package whose binary fails that
first run (a failing test, a panic, a crash, too slow or too much memory)
is tested as without this flag, one `go test` of its own; the log says why.
The flag has no effect in [integration mode](#integration-mode) or a dry run,
and the [verdict cache](#cache-dir) serves only the mutants tested without
it. The one build has its own bound,
[`--schemata-build-timeout`](#schemata-build-timeout).

A mutant is switched on through the `GREMLINS_MUTANT` environment variable,
so a test that starts a copy of its own binary, or a program built from the
module, with an environment of its own runs that copy without the mutant.

```shell
gremlins unleash --schemata
```

### Schemata build timeout

:material-flag: `--schemata-build-timeout` · :material-sign-direction: Default: `0s`

With [`--schemata`](#schemata), every test binary is built once, before any
mutant runs. This bounds that build. `0s` gives it
[`--compile-allowance`](#compile-allowance) for each package it builds, and
never less than 10 minutes. A package whose build the bound cuts off is
built once more, with half as many builds at a time and a fresh bound; if
that is cut off too, its mutants are tested as without `--schemata`.

```shell
gremlins unleash --schemata --schemata-build-timeout=20m
```

### Shard

:material-flag: `--shard` · :material-sign-direction: Default: empty

Tests only one share of the mutants, written `i/n`, so that `n` machines or CI jobs split a run too long for one:

```shell
gremlins unleash --shard 2/5 --output shard-2.json
```

The share comes from a hash of each [mutant's ID](#mutant-ids), so every machine splits the run the same way, and an
edit moves only the mutants whose ID it changes.

A shard sees too few mutants to be judged, so it exits 0 whatever its scores and the statuses in
[`--fail-on`](#fail-on). Once every shard is done, [`gremlins merge`](../merge.md) combines their reports into the
report of the whole run, checks the thresholds the shards were given and exits with the run's code. A shard therefore
needs [`--output`](#output), except in a [dry run](#dry-run), and can write only `json` and `jsonl`; `merge` can write
[more types](#output-format). It can't be combined with [`--mutant`](#mutant).

`--shard` is a flag only: the configuration file and the environment can't set it, because a run that is always a shard
would always pass.

Each shard gathers coverage and builds the test map for itself. See
[Gather coverage once](../merge.md#gather-coverage-once) to spare it that.

### Tags

:material-flag: `--tags`/`-t` · :material-sign-direction: Default: empty

Sets the `go` command build tags. They replace the ones in `GOFLAGS`, which count when you leave this flag out.

```shell
gremlins unleash --tags "tag1,tag2"
```

### Test CPU

:material-flag: `--test-cpu` · :material-sign-direction: Default: `0`

[//]: # (@formatter:off)
!!! tip
    To understand better the use of these flag, check [workers](workers.md)
[//]: # (@formatter:on)

This flag overrides the number of CPUs the Go test tool will utilize. By default, Gremlins doesn't set this value.
A negative value is rejected.

```shell
gremlins unleash --test-cpu=1
```

### Test map dir

:material-flag: `--test-map-dir` · :material-sign-direction: Default: `""` (the user cache directory)

The test map records which of your tests execute which lines, so that [`--test-selection`](#test-selection) can pick
the tests to run for each mutant.

This flag names the directory Gremlins keeps the map **under**, not the map's own directory: the files go in
`gremlins/testmap` inside it. With `--test-map-dir=/var/cache`, they are in `/var/cache/gremlins/testmap`. By default
that directory is the user cache directory, such as `~/.cache` on Linux.

Set it to keep the map in a fixed place, for example to save and restore it in CI:

```shell
gremlins unleash --test-map-dir="$RUNNER_TEMP/gremlins-cache"
```

To set it without this flag, use `unleash.test-map-dir` in the configuration file or `GREMLINS_UNLEASH_TEST_MAP_DIR`.
It does not turn on the verdict cache, which is [`--cache-dir`](#cache-dir).

The top-level key `cache-dir` and the variable `GREMLINS_CACHE_DIR` are
[deprecated](../../../upgrading.md#deprecated-names) and work until 2.0.

### Test map workers

:material-flag: `--test-map-workers` · :material-sign-direction: Default: `0` (half the CPUs)

Formerly `--map-workers`, which is [deprecated](../../../upgrading.md#deprecated-names) and works until 2.0.

How many of a package's tests the [test map](#test-map-dir) runs at once, each in
its own process. `0` means half the CPUs, at least one; `1` maps one test at a time.

Above one, each mapping run passes `-test.v` so that Gremlins can see a skip. A test that fails
or skips beside others is run again alone, and that run is the one the map keeps, so tests that
share a port, a database or a file in the module cannot change the map by running side by side;
they only cost a second run. If a test still fails alone, its package runs its whole suite for
every mutant, as it does with one worker.

Lower it when the tests are heavy enough that several at once would exhaust memory or a shared
service:

```shell
gremlins unleash --test-map-workers=1
```

### Test memory limit

:material-flag: `--test-memory-limit` · :material-sign-direction: Default: `""` (no limit)

A cap on the memory each mutant's test run may use. A mutant can turn a loop
into one that never ends and allocates on every pass, and with a worker per
CPU a few of those can exhaust the machine before the timeout ends them.

While a run is going, Gremlins measures the resident memory (RSS) of its whole
process group, which is `go test`, the compiler and linker it starts, and the
test binary, a few times a second. Once that is over the limit, Gremlins ends
the group, logs the position, the limit and what it measured, and reports the
mutant as `ERRORED`: the run reached no verdict, so it counts toward neither
test efficacy nor mutator coverage. Such a mutant goes over the limit on every
run, and `ERRORED` fails the run by default: see [`--fail-on`](#fail-on) for
the way out.

The value is a number of bytes with an optional `M` (MiB) or `G` (GiB)
suffix, such as `2G` or `2500M`. Empty or `0` means no limit. A malformed
value stops the run before it starts. Gremlins itself and the coverage run
are not capped.

```shell
gremlins unleash --test-memory-limit=2G
```

Leave room for the toolchain: the `go` command and the linker count toward the
limit too, and a limit they go over makes every mutant `ERRORED`. Because it
counts resident memory, address space the Go runtime or `-race` only reserves
does not count toward it.

On Windows the flag is accepted and not enforced, and the run says so once.

### Test selection

:material-flag: `--test-selection` · :material-sign-direction: Default: `true`

Gremlins runs only the tests that execute the mutated line, in one `go test` with a `-run`
pattern. When a mutant survives, the report names the tests that ran against it:

```
         LIVED CONDITIONALS_BOUNDARY at vm/vm.go:6:10
           not caught by: example.com/vm.TestSize, example.com/vm.TestClamp
```

Go's coverage profile does not record which test executed a block, so Gremlins builds a map
first: it compiles each package's test binary once and runs each test on its own with coverage.
This is the test map: "test" here means your tests, while in `--test-cpu` and `--test-memory-limit`
it means the process that runs them. The map is cached under `gremlins/testmap` in the user cache
directory, or in the one [`--test-map-dir`](#test-map-dir) names, and
[`--test-map-workers`](#test-map-workers) sets how many tests run at once to build it.
The map keeps one file per package of each module checkout, so a run scoped to one package keeps
the rest of the map. A package is re-mapped only when what its test binary is built from or a file
under its `testdata` directory
changes. On an unchanged tree the map costs one `go env` and two `go list` for the run, then a
parse of each package's files and a hash of its in-module dependencies, embedded files and
`testdata`, with no compile and no test runs. Under `--cross-package` or `--coverpkg` each
package is still compiled, and reused only when its test binary's build ID is unchanged. Two
edits made in place are not seen: to the Go toolchain under the same version, and to a dependency
in the module cache (made writable with `-modcacherw`). Clear the map after one. When a package's
own functions change, only the tests that executed a changed function, and the changed tests
themselves, are re-mapped. Any other change re-maps the whole package: to a constant, variable,
type, import or test helper, to a method's or init's presence, receiver or signature, to a new
function named like a builtin, to `TestMain`, to a dependency, an embedded file, a `testdata`
file (fuzz corpora included) or the build settings, and any change under `--cross-package` or
`--coverpkg`. A package that does not load leaves the others' narrowing alone.

The map also records how long each test's run took, and a mutant's timeout
comes from the time of the tests it runs, added up, instead of its whole
package's, with the same rule and floor (see
[Timeout coefficient](#timeout-coefficient)), and never longer than the
package's. A mutant that only a fast test reaches no longer waits as long as
one under the package's slowest test. The time includes starting the test
binary and recording coverage, so it errs long. A mutant whose tests the map
has no time for, such as one from a cache written by an older Gremlins, keeps
its package's timeout.

To test each mutant with every test of its package instead, turn selection off:

```shell
gremlins unleash --test-selection=false
```

The two flags compose:

| flags | what runs for a mutant in package P |
|---|---|
| neither (the default) | P's tests that execute the mutated line |
| `--test-selection=false` | P's whole test suite |
| `--cross-package` | the tests in P and its dependents that execute the mutated line |
| `--cross-package --test-selection=false` | the whole suites of P and of the packages that depend on P |

With `--cross-package` the map covers the whole module, since a test that reaches the mutant can
be anywhere; without it, only the scanned packages are mapped. With `--diff` the map covers only
the packages of the changed files under the run's targets, which are the only ones that hold
mutants, and with `--cross-package` their dependents, whose tests can be selected for them.

[//]: # (@formatter:off)
!!! note
    Selection is used only where the map is complete. A package whose tests cannot all be mapped
    runs its whole suite, as does a mutant the map names no test for. The flag has no effect in
    [integration mode](#integration-mode), and a `-run` in `GOFLAGS` turns it off. The map is built with
    the `-short` and `-skip` in `GOFLAGS`, and cached apart for each set of them. Neither the build ID nor the `testdata` hash sees
    state outside them, such as a file outside `testdata`, a database or the clock; delete the
    cache directory to force a full re-map.
[//]: # (@formatter:on)

### Threshold efficacy

:material-flag: `--threshold-efficacy` · :material-sign-direction: Default: 0

When set, it makes Gremlins exit with an error (code 10) if the _test efficacy_
is below the threshold. The threshold is satisfied when the actual efficacy is
greater than or equal to the configured value (so `--threshold-efficacy 100`
is met when every reached mutant is killed). By default it is zero, which
means no efficacy fails the run. A run with no killed or lived mutant
has no efficacy and does not fail this threshold. The value must be between 0 and 100.

The _test efficacy_ is calculated as `KILLED / (KILLED + LIVED)` and assesses how effective are the tests.

```shell
gremlins unleash --threshold-efficacy 80
```

### Threshold min mutants

:material-flag: `--threshold-min-mutants` · :material-sign-direction: Default: 0

How many mutants (KILLED, LIVED, EQUIVALENT or NOT COVERED) a package listed under `unleash.threshold.packages` needs before its
own thresholds hold. It has no effect on the thresholds of the run as a whole. By default it is zero, which holds every
listed package. See [Package thresholds](../../configuration.md#package-thresholds).

```shell
gremlins unleash --diff origin/main --threshold-min-mutants 5
```

### Threshold mutant coverage

:material-flag: `--threshold-mutant-coverage` · :material-sign-direction: Default: 0

Formerly `--threshold-mcover`, which is [deprecated](../../../upgrading.md#deprecated-names) and works until 2.0.

When set, it makes Gremlins exit with an error (code 11) if the
_mutant coverage_ is below the threshold. The threshold is satisfied when the
actual coverage is greater than or equal to the configured value. By default
it is zero, which means no coverage fails the run. A run with no
killed, lived, equivalent or not covered mutant does not fail this threshold. The value must be between 0 and 100.

The _mutant coverage_ is calculated as `(KILLED + LIVED) / (KILLED + LIVED + NOT_COVERED)` and assesses how many mutants
are covered by tests. With [`--detect-equivalent`](#detect-equivalent), an EQUIVALENT mutant counts as a LIVED one does here.

```shell
gremlins unleash --threshold-mutant-coverage 80
```

Both thresholds can also be set for single packages in the configuration
file: see [Package thresholds](../../configuration.md#package-thresholds).

### Timeout coefficient

:material-flag: `--timeout-coefficient` · :material-sign-direction:
Default: `0` (uses default value of `5`)

[//]: # (@formatter:off)
!!! tip
    To understand better the use of these flag, check [workers](workers.md)
[//]: # (@formatter:on)

Gremlins determines the timeout for each Go test run by multiplying by a
coefficient the time the tests took in the coverage run. The default
coefficient is `5`, which can be overridden with this flag (`0` means use
the default).

The whole run's timeout comes from the time of the whole coverage run. To
ensure reasonable timeouts even when the tests are very fast, Gremlins
enforces a minimum base time of 1 second before applying the coefficient. For
example:

- Coverage run takes 500ms → timeout = max(500ms, 1s) × 5 = 5 seconds
- Coverage run takes 2s → timeout = 2s × 5 = 10 seconds

Each mutant then gets a timeout from its own package's time instead, as
`go test` reports it on the package's `ok` line, with the same rule. That
timeout is then raised to at least 60 seconds, since a mutant in a fast suite
can still wait on a fixed delay, such as a `time.After`, before a test fails it.
It is never longer than the whole run's timeout, which can bring it below 60
seconds, except when the coverage run of a [`--diff`](#diff) run takes only
some packages' tests: then the whole run's timeout has the same floor.
So a package's time only shortens the timeout of a mutant in a package
much faster than the whole suite. For example, with a coverage run of 10
minutes, whose timeout is 50 minutes:

- The package's tests take 2s → timeout = max(2s × 5, 60s) = 60 seconds
- The package's tests take 30s → timeout = 30s × 5 = 2.5 minutes

Under [`--test-selection`](#test-selection), the default, a mutant runs only
the tests that execute its line, and its timeout comes from those tests' times
in the test map, added up, with the same rule and the same floor. It is never
longer than its package's timeout. For example, in a package whose tests take
30s, so whose timeout is 2.5 minutes:

- The mutant's tests took 200ms in the map → timeout = max(1s × 5, 60s) = 60 seconds
- They took 20s → timeout = 20s × 5 = 100 seconds
- They took 40s → timeout = min(40s × 5, 2.5 minutes) = 2.5 minutes

A mutant the map has no times for, such as one from a map cached by an older
Gremlins, or one that runs its package's whole suite, keeps its package's
timeout. The map times each test alone, while mutants run side by side, and a
map restored from a cache keeps the times of the machine that made it; the
package's timeout caps both.

[`--timeout-min`](#timeout-min) replaces the 60-second floor, under both a
package's time and the selected tests'. Under
[`--retry-timed-out`](#retry-timed-out), a mutant's first run gets a floor of
10 seconds instead, and only a mutant that times out pays the 60 seconds, on
its second run, whose timeout still comes from the selected tests' time.

A mutant whose tests span several packages, under
[`--cross-package`](#cross-package), gets the longest of their timeouts. A
package without tests runs none, so it does not change the timeout. The whole
run's timeout takes the place of the package's in
[integration mode](#integration-mode), which runs every package's tests, and
in three cases Gremlins reports before it runs the mutants:

- A mutant that runs the tests of a package outside the coverage run, which
  `--cross-package` can add when you name some packages: Gremlins names those
  packages. Under [`--test-selection`](#test-selection), a mutant runs only the
  tests the coverage run mapped, so it does not run theirs.
- A package whose `ok` line in the `go test` output has no time Gremlins can
  read: Gremlins names it.
- A [`--coverage-profile`](#coverage-profile) that brings no package times,
  because Gremlins did not save it or because
  [`--coverage-elapsed`](#coverage-elapsed) is set: every mutant uses the
  whole run's timeout.

[//]: # (@formatter:off)
!!! note "After upgrading"
    Per-package timeouts are shorter than the whole run's. If the count of
    `RUN TIMED OUT` mutants jumps after upgrading, check those mutants first:
    a timed-out mutant does not count toward test efficacy or mutator
    coverage, so the scores can drop and a threshold or
    [`--fail-on=timed-out`](#fail-on) can fail a run that passed before.
    [`--timeout-min`](#timeout-min) raises the floor for suites that need
    more time.
[//]: # (@formatter:on)

The timeout bounds the test run, from when the test binary starts, so a slow
build does not use it up; a mutant whose tests run past it is RUN TIMED OUT,
unless one of them had already failed, which makes it KILLED.
Building the tests may take up to [`--compile-allowance`](#compile-allowance)
more, and a mutant still unfinished at that deadline is TIMED OUT.

```shell
gremlins unleash --timeout-coefficient=10
```

### Compile allowance

:material-flag: `--compile-allowance` · :material-sign-direction: Default: `2m`

How long a mutant's test command may take on top of its
[timeout](#timeout-coefficient), to build the tests. The timeout is enforced
by the test binary, from when it starts; this deadline stops a build that
never ends. A mutant still running at the deadline is TIMED OUT, since nothing
says whether its build or its tests used the time. When a mutant's tests span
several packages, under [`--cross-package`](#cross-package), and its timeout
comes from their own times, the deadline counts the timeout once per package
with tests, since `go test` may run their test binaries one after another. The
whole run's timeout already covers every package, so it is counted once.

The value needs a unit, such as `5m`; `0` uses the default.

```shell
gremlins unleash --compile-allowance=5m
```

### Timeout min

:material-flag: `--timeout-min` · :material-sign-direction: Default: `0s`

A floor under each mutant's timeout:
`timeout = max(test time × coefficient, timeout-min)`. Use it when a fast
suite gives a bound too tight for mutants that hit slower failure paths. It
also replaces the 60-second floor under a timeout from a package's own time
(see [Timeout coefficient](#timeout-coefficient)), lower or higher, on the
first run of a mutant as on its second.

The value needs a unit, such as `30s` or `2m`. Gremlins rejects a bare number
like `30`, and `0` (the default) means no floor.

```shell
gremlins unleash --timeout-min=30s
```

### Timeout max

:material-flag: `--timeout-max` · :material-sign-direction: Default: `0s`

A ceiling over each mutant's timeout:
`timeout = min(max(test time × coefficient, timeout-min), timeout-max)`.
The ceiling also caps the whole run's timeout, which caps a timeout from a
package's own time, so a ceiling below 60 seconds wins over that timeout's
60-second floor.
The coefficient gives the longest bound to the slowest suites, and a mutant
that never ends, such as a loop that appends forever, can use that time to run
the machine out of memory. Like the timeout it caps, the ceiling bounds the
test run, not the build, which gets [`--compile-allowance`](#compile-allowance)
on top: a mutant whose tests run past it is RUN TIMED OUT.

The value needs a unit, such as `2m`. `0` (the default) means no ceiling; a
ceiling below `--timeout-min` is rejected. It also lowers the timeout of a
[`--mutant`](#mutant) run.

```shell
gremlins unleash --timeout-max=2m
```

[//]: # (@formatter:off)
!!! note "Result Consistency"
    You may observe small fluctuations in the number of
    killed/lived/timed-out mutants between runs (typically ±2-4 mutants).
    This is normal and can be caused by:
    - **Race conditions**: Mutations may introduce or remove race
      conditions that behave differently each run
    - **Timing-sensitive tests**: Tests involving timeouts, concurrency,
      or I/O timing
    - **System variations**: CPU scheduling, system load, and other
      OS-level factors
    These minor variations do not indicate a problem with the mutation
    testing process. Large variations or progressive degradation would
    indicate an issue.
[//]: # (@formatter:on)

### Workers

:material-flag: `--workers` · :material-sign-direction: Default: `0`

[//]: # (@formatter:off)
!!! tip
    To understand better the use of these flag, check [workers](workers.md)
[//]: # (@formatter:on)

Gremlins runs in parallel mode, which means that more than one test at a time will be performed, based on the number of
CPU cores available.

By default, Gremlins uses one worker for each CPU core, and in _integration mode_ half as many.

The `--workers` flag allows to override the number of CPUs to use (`0` means use the default, a negative value is
rejected).

```shell
gremlins unleash --workers=4
```
