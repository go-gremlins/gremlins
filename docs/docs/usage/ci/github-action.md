---
title: GitHub Action
render_macros: false
---

# GitHub Action

Gremlins can be used in [GitHub Actions](https://github.com/features/actions) through the
official [Run gremlins unleash action](https://github.com/marketplace/actions/run-gremlins-unleash).

Long runs print a [progress line](../commands/unleash/progress.md) every 30 seconds, so you can see how far a job has got.

## Example usage

```yaml
name: gremlins

on:
  pull_request:
  push:

jobs:
  gremlins:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@v7
        with:
          go-version: stable
      - uses: go-gremlins/gremlins-action@v2
        with:
          version: latest
          args: --tags="tag1,tag2"
          workdir: test/dir
```

To pin the action to an exact commit, as some organizations require, use the release's commit SHA and keep the
version in a comment so Dependabot can update it:

```yaml
      - uses: go-gremlins/gremlins-action@9b296c3e06c03adbf216c63ebdcdbb6e78aa94e6 # v2.0.1
```

The action verifies every Gremlins archive it downloads against the
release's `checksums.txt` and fails the step if the SHA-256 does not match.
From Gremlins 0.9.2, it also checks that `checksums.txt` was signed by the
Gremlins release workflow, and fails the step if the signature is missing or
wrong. This needs Sigstore's public keys, from `tuf-repo-cdn.sigstore.dev`: if
the runner can't fetch them, the action logs a warning and relies on the
checksum alone. Behind a proxy, set `NODE_USE_ENV_PROXY: 1` in the step's `env`
so that the keys are fetched through `HTTPS_PROXY`.

## Use the version pinned by your module

If your module already [declares Gremlins as a Go tool dependency](../../install.md#as-a-tool-dependency), you can
run that version without the action. After checking out the code and setting up Go, add a step in the module directory:

```yaml
- run: go tool gremlins unleash
```

## Customization

| Name          | Type     | Default        | Description                   |
|---------------|----------|----------------|-------------------------------|
| `version`[^1] | `string` | `latest`       | Gremlins version to use       |
| `args`        | `string` |                | Flags for `gremlins unleash`  |
| `workdir`     | `string` | `.`            | Working dir, relative to root |
| `token`[^2]   | `string` |                | Deprecated, ignored           |
| `cache`       | `bool`   | `false`        | Cache the test map[^3]        |

[^1]: Can be `latest`, a fixed version like `v0.1.2` or `0.1.2`, or a semver range like `~0.2`, which resolves to
    the newest matching release (e.g. `v0.2.2`).
[^2]: The action resolves and downloads Gremlins from github.com without a token, on GitHub Enterprise too. Runners need
    to reach `github.com` and `release-assets.githubusercontent.com`.
[^3]: See [Caching the test map](#caching-the-test-map).

## Outputs

The action passes [`--ci-output`](../commands/unleash/index.md#ci-output) to expose the results of the run as step
outputs. They are set even when a threshold fails the step, and left unset when Gremlins fails before reporting (a
build error, a failing test baseline), finds no mutants in scope, or is given a `--diff` that matches no file in the
run.

| Output                  | Description                                 |
|-------------------------|---------------------------------------------|
| `test-efficacy`         | Test efficacy, in percent                   |
| `mutations-coverage`    | Mutations coverage, in percent              |
| `mutants-total`[^4]     | Every mutant, whatever its status           |
| `mutants-killed`        | Killed mutants                              |
| `mutants-lived`         | Lived mutants                               |
| `mutants-not-covered`   | Not covered mutants                         |
| `mutants-not-viable`    | Not viable mutants                          |
| `mutants-timed-out`     | Timed out mutants                           |
| `mutants-run-timed-out` | Run timed out mutants                       |
| `mutants-errored`       | Errored mutants                             |
| `mutants-flaky`         | Flaky mutants                               |
| `mutants-equivalent`    | Equivalent mutants                          |
| `mutants-skipped`       | Skipped mutants                             |
| `mutants-runnable`      | Runnable mutants (dry run)                  |
| `report`                | Absolute path of the `--output` report      |

[^4]: The per-status outputs add up to `mutants-total`.

`report` is set only when you pass [`--output`](../commands/unleash/index.md#output). A later step reads the outputs
through the step's `id`:

```yaml
    - id: gremlins
      uses: go-gremlins/gremlins-action@v2
    - env:
        EFFICACY: ${{ steps.gremlins.outputs.test-efficacy }}
      run: echo "Test efficacy: $EFFICACY%"
```

## Pull requests

To mutate only the code a pull request changes, pass [`--diff`](../commands/unleash/index.md#diff) the base branch.
Check out the full history, so the base branch is there to diff against:

```yaml
name: gremlins

on:
  pull_request:

jobs:
  gremlins:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
        with:
          fetch-depth: 0
      - uses: actions/setup-go@v7
        with:
          go-version: stable
      - uses: go-gremlins/gremlins-action@v2
        with:
          args: --diff "origin/${{ github.base_ref }}"
```

## Code scanning

To see the `LIVED` mutants as code scanning alerts, write a [SARIF report](../commands/unleash/index.md#sarif) and
upload it. The run on `main` covers the whole module, and a pull request only what it changes:

```yaml
name: gremlins

on:
  pull_request:
  push:
    branches: [main]

jobs:
  gremlins:
    runs-on: ubuntu-latest
    permissions:
      contents: read
      security-events: write
    steps:
      - uses: actions/checkout@v7
        with:
          fetch-depth: 0
      - uses: actions/setup-go@v7
        with:
          go-version: stable
      - uses: go-gremlins/gremlins-action@v2
        with:
          args: --output mutants.sarif ${{ github.base_ref && format('--diff "origin/{0}"', github.base_ref) }}
      - uses: github/codeql-action/upload-sarif@v4
        if: ${{ !cancelled() && hashFiles('mutants.sarif') != '' }}
        with:
          sarif_file: mutants.sarif
          category: gremlins
```

The `if` uploads the report also when a threshold fails the step, and skips the upload when Gremlins wrote no report.
With `workdir`, the report is in that directory, so put it in both paths, as in `test/dir/mutants.sarif`.

If you split the run with `--shard`, upload the report of
[`gremlins merge`](../commands/merge.md#in-github-actions) instead.

## Caching the test map

With [`--test-selection`](../commands/unleash/index.md#test-selection) on (the default), Gremlins builds a map of
which tests execute which lines. Building it is slow, and every CI runner starts without one. Set `cache: true` to keep the map between
runs:

```yaml
      - uses: go-gremlins/gremlins-action@v2
        with:
          cache: true
```

The action restores the map before the run and saves it after, even when the run fails its thresholds. It sets the
variable your Gremlins version reads, `GREMLINS_UNLEASH_TEST_MAP_DIR`, to `$RUNNER_TEMP/gremlins-cache`, or caches your
own directory if the workflow sets that variable. The variable takes precedence over an `unleash.test-map-dir` set in
`.gremlins.yaml`, so with `cache: true` Gremlins keeps its map in the cached directory. Don't pass
[`--test-map-dir`](../commands/unleash/index.md#test-map-dir) in `args` with `cache: true`: the flag wins over the
variable, and the action would cache the wrong directory.

If the workflow sets `GREMLINS_CACHE_DIR`, the variable's [deprecated](../../upgrading.md#deprecated-names) name, the
action still caches that directory, and Gremlins prints a warning about it.

Pull requests restore maps saved on their base branch, so runs on `main` warm the cache for every pull request.

Each run saves a new cache entry, and GitHub evicts the oldest once the repository reaches its cache limit (10 GB by
default). Only the test map is cached: the verdict cache ([`--cache-dir`](../commands/unleash/index.md#cache-dir))
stays yours to manage.

## Runaway mutants

A mutant can turn a loop into one that never ends and allocates on every pass. With a worker per CPU, a few of those
can use up the runner's memory before their timeout fires, and the job dies with no result. Cap each mutant's test run
with [`--test-memory-limit`](../commands/unleash/index.md#test-memory-limit):

```yaml
      - uses: go-gremlins/gremlins-action@v2
        with:
          args: --test-memory-limit=2G
```

Gremlins ends a test run that goes over the limit and reports its mutant as `ERRORED`, then goes on with the rest.
Choose a limit that, multiplied by the number of [workers](../commands/unleash/workers.md), fits in the runner's
memory. Such a mutant fails the step (see [Failing the build](#failing-the-build)).

## Failing the build

The step fails whenever Gremlins exits with a non-zero code. To fail the job when mutation testing results are
too low, pass Gremlins' thresholds in `args`:

```yaml
      - uses: go-gremlins/gremlins-action@v2
        with:
          args: --threshold-efficacy 80 --threshold-mutant-coverage 70
```

Gremlins exits with an error when test efficacy or mutant coverage (in percent) is below the given value.

Errored, flaky and timed out mutants count toward neither. Errored and flaky ones fail the step by default. Timed out
ones do not, so a run can pass with mutants the tests never judged. To fail on them too, use
[`--fail-on`](../commands/unleash/index.md#fail-on):

```yaml
      - uses: go-gremlins/gremlins-action@v2
        with:
          args: --fail-on timed-out,errored,flaky
```

The [exit code reference](../commands/unleash/index.md#exit-codes) says what each code means.

[//]: # (@formatter:off)
!!! note
    With `version: latest`, the action runs the newest Gremlins release, which can add failure codes or change what
    this page describes. Pin a version or a range for stable behavior, and read [Upgrading](../../upgrading.md)
    before you move it.
[//]: # (@formatter:on)
