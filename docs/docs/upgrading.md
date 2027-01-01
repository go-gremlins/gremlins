# Upgrading

What to check when you move to a newer Gremlins, release by release. If you skip releases, read every section
between the version you have and the one you install, oldest first.

Each section lists changes that can break a script, a CI job or a configuration, and changes that can move your scores
and so trip a threshold that passed before. [What stays stable](stability.md) says what a release may and may not break.

## Deprecated names

When a flag, a configuration key or a `GREMLINS_*` variable is renamed, the old name keeps working until the next major
release. A run that uses it prints a warning on the standard error that names the replacement:

```text
WARNING: --old-name is deprecated, use --new-name
```

- `gremlins unleash --help` lists only the new flag.
- Flags still win over variables, and variables over the configuration file, whichever name each one uses. When both
  names are set in the same place, the new one wins and the warning says so.
- [`--silent`](usage/commands/index.md#silent) hides the warnings.
- After the next major release, the old configuration key fails the run with an error that names its replacement.
- After the next major release, an old mutator name in a `//nomutant` directive is reported as an unknown type and
  ignored, so the mutants it suppressed are tested again, and an old `--mutant` ID matches no mutant and fails the run.

These names are deprecated and work until 2.0:

| | Deprecated | Use |
|---|---|---|
| Flag | `--threshold-mcover` | `--threshold-mutant-coverage` |
| Flag | `--map-workers` | `--test-map-workers` |
| Configuration key | `unleash.map-workers` | `unleash.test-map-workers` |
| Variable | `GREMLINS_UNLEASH_MAP_WORKERS` | `GREMLINS_UNLEASH_TEST_MAP_WORKERS` |
| Configuration key | `cache-dir` (top level) | `unleash.test-map-dir` |
| Variable | `GREMLINS_CACHE_DIR` | `GREMLINS_UNLEASH_TEST_MAP_DIR` |
| Short flag | `-S` | `--output-statuses` |
| Flag | `--invert-bwassign` | `--invert-bitwise-assignments` |
| Configuration key | `mutants.invert-bwassign.enabled` | `mutants.invert-bitwise-assignments.enabled` |
| Variable | `GREMLINS_MUTANTS_INVERT_BWASSIGN_ENABLED` | `GREMLINS_MUTANTS_INVERT_BITWISE_ASSIGNMENTS_ENABLED` |
| `//nomutant` directive | `invert-bwassign` | `invert-bitwise-assignments` |
| `--mutant` ID | `INVERT_BWASSIGN` | `INVERT_BITWISE_ASSIGNMENTS` |
| Flag | `--invert-loopctrl` | `--invert-loop-control` |
| Configuration key | `mutants.invert-loopctrl.enabled` | `mutants.invert-loop-control.enabled` |
| Variable | `GREMLINS_MUTANTS_INVERT_LOOPCTRL_ENABLED` | `GREMLINS_MUTANTS_INVERT_LOOP_CONTROL_ENABLED` |
| `//nomutant` directive | `invert-loopctrl` | `invert-loop-control` |
| `--mutant` ID | `INVERT_LOOPCTRL` | `INVERT_LOOP_CONTROL` |

`unleash.cache-dir`, the verdict cache, keeps its name.

## 0.11.0

### Breaking changes

- **Two mutators have new names in the [JSON report](usage/commands/unleash/index.md#output).** `INVERT_BWASSIGN` is
  now `INVERT_BITWISE_ASSIGNMENTS` and `INVERT_LOOPCTRL` is now `INVERT_LOOP_CONTROL`, in each mutant's `type` and
  `id`, in the console, and in `--ci-output`. In `mutator_statistics`, `invert_loop_ctrl` is now `invert_loop_control`.
  A script that matches the old names must use the new ones. Their old names still work as input: see
  [Deprecated names](#deprecated-names).
- **[`--exclude-files`](usage/commands/unleash/index.md#exclude-files) always matches the path from the module root.**
  It used to match the path from the directory you named or ran it in, or from the closest one that holds them all, so
  `gremlins unleash -E "^db/gen/" ./db` excluded nothing. A pattern written for the shorter path, such as `^gen/` there,
  must now spell out the whole one. A pattern with no `^` may now match more, because it sees the parent directories
  too: `gremlins unleash -E "internal/" ./internal/db` used to test `db`, and now excludes every file. A run with no
  mutants exits 0, so a CI job could pass without testing anything. Start such a pattern with `^` and the path from the
  module root. Runs of the whole module are unaffected.
- **An `--output` file whose name ends in `.jsonl` now holds [JSON Lines](usage/commands/unleash/index.md#output-format)**,
  one line per mutant and a last one for the run, instead of a single JSON object. One whose name ends in `.html` or
  `.htm` now holds a [page](usage/commands/unleash/index.md#html), and one in `.sarif` a
  [SARIF report](usage/commands/unleash/index.md#sarif). To keep the JSON report under such a name, put its
  type before it: `-o json=report.jsonl`.
- **An [`--output`](usage/commands/unleash/index.md#output) file with a `=` in its name needs a path.** The text before
  the `=` is now the type of the report, so `-o a=b.json` stops with exit code 1. Write `-o ./a=b.json`.
- **`unleash.output` in the `config` of the [JSON report](usage/commands/unleash/index.md#output) is now a list**, since
  a run can write several reports. Each entry has its type and its path, such as `json=/path/to/report.json`. It used to
  be the path alone.
- **A run whose unmutated tests fail now writes a report.** It used to leave none. The report has no mutants, its
  `baseline.status` is `failed` and its `verdict` doesn't pass; the exit code is still 1. A script that took a missing
  report to mean red tests must read `baseline.status` instead. The `sarif`, `html` and `elements` formats write none.
- **Gremlins now mutates the files that the build tags in `GOFLAGS` select**, and follows the `GOOS`, `GOARCH` and
  `CGO_ENABLED` set with `go env -w`. It used to follow only `--tags` and the environment, so it could mutate files that
  weren't in the build and miss some that were. With such settings your scores can move.
- **A [saved coverage profile](usage/commands/unleash/index.md#coverage-profile-out) is refused when the
  build settings differ**, such as `GOFLAGS`, `CGO_ENABLED`, `GOOS`, `GOARCH` or the Go version, as it already was with
  other `--tags`. A profile saved by an earlier version doesn't record them, so it's refused too: gather it again.
- **An `-overlay` in `GOFLAGS` stops the run with exit code 1**, with `--dry-run` too. The mutants used to be tested
  without the overlay, so their statuses could be wrong. Remove it from `GOFLAGS` to run Gremlins.
- **An unknown letter in [`--output-statuses`](usage/commands/unleash/index.md#statuses-output) or
  [`--output-diff-statuses`](usage/commands/unleash/index.md#diff-statuses-output) stops the run with exit code 1.** The
  filter used to be ignored, with a note that `--silent` hid. The same goes for `unleash.output-statuses` and
  `unleash.output-diff-statuses` in the configuration file.
- **[`--fail-on`](usage/commands/unleash/index.md#fail-on) is `errored,flaky` by default.** It used to be empty. A run
  with an `ERRORED` mutant that passed before now exits 12, unless a threshold fails first, and so does one where
  [`--confirm-kills`](usage/commands/unleash/index.md#confirm-kills) finds a `FLAKY` one. An `ERRORED` mutant means its
  run broke, so the tests never judged it. With `--test-memory-limit`, a mutant that loops forever and keeps allocating
  is `ERRORED` on every run, so a healthy project can exit 12 each time: put `//nomutant` on that line, or give a list
  without `errored`. Timed-out mutants still don't fail the run. To go back, pass `--fail-on=` or set
  `unleash.fail-on: ""` in the [configuration](usage/configuration.md). A list you already set is unaffected.
- **The coverage run of a [`--diff`](usage/commands/unleash/index.md#diff) run takes only the changed packages' tests**,
  instead of every test in the module, so a failing test elsewhere no longer stops it with exit code 1. A CI job that
  relied on `--diff` to catch failing tests now passes: run `go test ./...` as a step of its own. When the changes leave
  no test to run, as a docs change does, `baseline_verified` is now `false`, where it used to be `true`. Nothing is built
  then either, so a changed package that has no tests and doesn't compile no longer stops the run.
- **With [`--cross-package`](usage/commands/unleash/index.md#cross-package), a `--diff` run also takes the tests of the
  packages that depend on the changed ones**, even outside the path you name. If one of those tests fails, the run now
  stops with exit code 1.

### Your scores may change

- `invert-bitwise` and `invert-loop-control` are on by default, so every mutator now is except `flip-booleans`, which is off by default. Turn either off with
  `mutants.<name>.enabled: false` in the [configuration](usage/configuration.md#reference).
- With [`--schemata`](usage/commands/unleash/index.md#schemata), some `LIVED` mutants are now `NOT COVERED` and some
  `KILLED` ones `ERRORED`: those whose code never ran in their tests. Both have the `reason` `not_reached` in the JSON
  report. Test efficacy and mutator coverage can move, and a run can fail on an `ERRORED` mutant where it passed: see
  [A mutant the tests never reach](usage/commands/unleash/schemata.md#a-mutant-the-tests-never-reach).
- A mutant in code that a `//line` directive attributes to another file, as in goyacc's output, can go from `LIVED` to
  `KILLED`. When such a mutant was run and that file existed, its code went in the wrong file, so it was always
  `LIVED`. With Go 1.27 most of them don't run: they are `NOT COVERED`, as before.
- With [`--integration`](usage/commands/unleash/index.md#integration-mode), code in a function that only another package's
  tests run is now covered, so its mutants are tested instead of `NOT COVERED`. Mutator coverage goes up, and test
  efficacy can move either way. The run takes longer by the mutants it now tests, and the coverage run, and the timeouts
  that come from it, can take longer too. A coverage profile saved with `--integration` and no `--coverpkg` no longer
  matches: gather it again. To count only some packages, set
  [`--coverpkg`](usage/commands/unleash/index.md#cover-packages).
- [`--test-selection`](usage/commands/unleash/index.md#test-selection) now builds its map with the `-short` and `-skip` in
  `GOFLAGS`, and a `-run` there turns it off. Some statuses were wrong with these flags, so they can change. With
  `--cross-package` and a `-run`, a mutant that only another package's tests reach is now `NOT COVERED`, unless you set
  [`--coverpkg`](usage/commands/unleash/index.md#cover-packages).

## 0.10.0

### Your scores may change

- **[`--test-selection`](usage/commands/unleash/index.md#test-selection) is on by default.** Each mutant runs only the
  tests that execute its line, instead of its package's whole suite. A line that the whole suite never reaches but a
  test run alone does, for example because an earlier test changes shared state, is now tested instead of
  NOT COVERED. The first run builds a map of which tests execute which lines and caches it under `gremlins/testmap` in
  the user cache directory. On a large module that takes minutes, so keep the map between CI runs (see
  [Caching the test map](usage/ci/github-action.md#caching-the-test-map)). To go back to whole suites, pass
  `--test-selection=false` or set `unleash.test-selection: false` in the [configuration](usage/configuration.md).

### Other changes

- **Some names changed.** The old ones still work, with a warning: see [Deprecated names](#deprecated-names). The test
  map stays in `gremlins/testmap` under the directory you set, so a map you already cache is still used.
- **The `config` object of the [JSON report](usage/commands/unleash/index.md#output) uses the new key names**, whichever
  name set the value: `unleash.test-map-dir` instead of `cache-dir`, and `unleash.test-map-workers` instead of
  `unleash.map-workers`.
- **[`--test-map-workers`](usage/commands/unleash/index.md#test-map-workers), formerly `--map-workers`, defaults to half the
  CPUs.** The test-selection map runs that many of a package's tests at once, so a cold map builds faster. A test that
  fails or skips beside others is run again alone, and the map keeps that run. An explicit `0`, which used to mean one,
  now means half the CPUs too. Set `--test-map-workers=1` to map one test at a time as before.

## 0.9.0

### Breaking changes

- **`mutants_total` counts every mutant.** In the [JSON report](usage/commands/unleash/index.md#output) and in
  [`--ci-output`](usage/commands/unleash/index.md#ci-output) (`mutants-total`), the total used to count only LIVED,
  KILLED and NOT VIABLE mutants. It now counts every mutant, whatever its status, and the per-status counts add up to
  it. A script that needs the old number can add killed, lived and not viable. The report carries `schema_version: 1`.
- **`--diff` in a jj repository takes a jj revision.** In a Jujutsu repository, colocated with git or not,
  [`--diff`](usage/commands/unleash/index.md#diff) is read as a jj revision. A git ref like `origin/main` becomes
  `main@origin`. Git-only repositories and CI checkouts are unaffected, and a colocated repository without `jj` on the
  `PATH` still uses git.

### Your scores may change

- `invert-logical`, `invert-assignments`, `remove-self-assignments` and `invert-bwassign` are on by default. Turn any of
  them off with `mutants.<name>.enabled: false` in the [configuration](usage/configuration.md#reference).
- Gremlins no longer generates mutants the compiler would reject, and `go vet` no longer decides any, so there are
  fewer NOT VIABLE mutants.
- Each mutant's timeout comes from its own package's test time, at least 60 seconds and at most the whole run's. A fast
  package with a slow failure path can see more RUN TIMED OUT;
  [`--timeout-min`](usage/commands/unleash/index.md#timeout-min) raises the floor.
- A mutant outside a function body, such as `var limit = size * 2`, is tested when its package has tests, instead of
  being NOT COVERED.

## 0.8.0

### Breaking changes

- **Homebrew moved to a cask**, and the old formula no longer receives updates. See [MacOS](install.md#macos) for the
  commands to switch.
- **Docker images are tagged only `X.Y.Z` and `latest`**, both multi-arch. The `-amd64`, `-arm64` and `-386` tags are
  no longer pushed.
- **An unknown key in `.gremlins.yaml` fails the run.** The error suggests the closest known key.
- **New exit codes.** A run exits with 19 when mutants ran but the tests judged none of them, and with 20 when `--diff`
  changed Go files but the run walked none of them. A script that treats any non-zero code as a test failure should
  check the [exit codes](usage/commands/unleash/index.md#exit-codes).

### Your scores may change

- Files under `testdata/` and `vendor/` are no longer mutated, since `go test ./...` skips them too.

## 0.7.0

### Breaking changes

- **Go 1.27 or later** is needed to build or `go install` Gremlins.
- **Threshold flags take effect.** [`--threshold-efficacy`](usage/commands/unleash/index.md#threshold-efficacy) and
  [`--threshold-mcover`](usage/commands/unleash/index.md#threshold-mutant-coverage) passed on the command line used to
  be ignored, so a run that passed may now exit with 10 or 11. A run that lands exactly on a threshold passes.
- **`go install ...@v0.6.0` fails** with a checksum mismatch when it fetches from GitHub directly, because the v0.6.0
  tag was moved after release. Install 0.7.0 or later.
