---
title: Merge
render_macros: false
---

# Merge

`merge` puts a run split with [`--shard`](unleash/index.md#shard) back together. It reads the
[JSON or JSON Lines report](unleash/index.md#output) of every shard and judges the whole run:

```shell
gremlins unleash --shard 1/2 --threshold-efficacy 80 --output shard-1.json   # on one machine
gremlins unleash --shard 2/2 --threshold-efficacy 80 --output shard-2.json   # on another
gremlins merge shard-1.json shard-2.json --output report.json
```

It prints the mutants and the scores, checks the thresholds and [`--fail-on`](unleash/index.md#fail-on), and exits with
the [code](unleash/index.md#exit-codes) the run would have had without `--shard`. It needs only the reports, not the
code or Go.

The thresholds, `--fail-on` and which mutants to print are those the shards ran with, from their flags or their
configuration file. Give every shard the same settings, except those that belong to its machine: the outputs, the
workers, `--silent`, the coverage profile, and where the test map and the verdict cache are kept.

`merge` exits 1, without a report, when it can't vouch for the whole run:

- a shard's report is missing, or given twice;
- a shard's unmutated tests failed, or it was interrupted;
- the shards are not of the same run: their code, the paths they test, their `--diff`, any other setting not listed
  above, their platform, Go version, `GOFLAGS`, `CGO_ENABLED` or Gremlins version differ;
- the shards have a setting this version of Gremlins doesn't know;
- you asked for `sarif`, and a shard with a LIVED mutant ran a Gremlins too old to put its SARIF result in the report.

The code is every Go file, `go.mod`, `go.sum` and what is under `testdata`, outside hidden directories. A change to
another file your tests read, such as an embedded template or one in a directory that a symbolic link leads to, goes
unnoticed: run every shard on the same commit.

Each shard reads the code before its tests run. If your tests write into `testdata`, shards that run one after the other
in the same checkout see different code, and `merge` refuses them: restore the checkout before each shard.

In the merged report, `elapsed_time` is that of the slowest shard, `timeout` and `package_timeouts` are the longest any
shard allowed, and `config`, `environment` and `test_map` are those of the first report given.

## Flags

### Output

:material-flag: `--output`/`-o` · :material-sign-direction: Default: empty

Writes the merged report to this file, or to standard output with `-`, in the format an unsplit run
[writes](unleash/index.md#output). It can't be one of the reports to merge, so keep it out of their glob. Repeat the
flag to write several.

The [format](unleash/index.md#output-format) is `json`, `jsonl` or `sarif`, by the file's extension or by a type before a
`=`, as in `--output jsonl=-`. The shards' reports can be `json` or `jsonl`, and hold what `merge` needs to write
[SARIF](unleash/index.md#sarif) without a checkout. `merge` can't write `html` and `elements`: they show the replacement
of every mutant, and the reports don't have it for the mutants that never ran.

### CI output

:material-flag: `--ci-output` · :material-sign-direction: Default: empty

Appends the results of the whole run as `key=value` lines to this file, as for [`unleash`](unleash/index.md#ci-output).

## In GitHub Actions

A matrix job tests the shards and a last job merges them:

```yaml
jobs:
  shard:
    runs-on: ubuntu-latest
    strategy:
      fail-fast: false
      matrix:
        shard: [1, 2, 3, 4]
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@v7
        with:
          go-version: stable
      - uses: go-gremlins/gremlins-action@v2
        with:
          args: --shard ${{ matrix.shard }}/4 --output shard-${{ matrix.shard }}.json --threshold-efficacy 80
      - uses: actions/upload-artifact@v7
        with:
          name: shard-${{ matrix.shard }}
          path: shard-${{ matrix.shard }}.json

  merge:
    needs: shard
    if: always()
    runs-on: ubuntu-latest
    permissions:
      contents: read
      security-events: write
    steps:
      - uses: actions/setup-go@v7
        with:
          go-version: stable
      - uses: actions/download-artifact@v8
        with:
          pattern: shard-*
          merge-multiple: true
      - run: go run github.com/go-gremlins/gremlins/cmd/gremlins@latest merge -o mutants.sarif shard-*.json
      - uses: github/codeql-action/upload-sarif@v4
        if: ${{ !cancelled() && hashFiles('mutants.sarif') != '' }}
        with:
          sarif_file: mutants.sarif
          category: gremlins
```

The last step shows the LIVED mutants as [code scanning](../ci/github-action.md#code-scanning) alerts, also when a
threshold fails the merge. If you don't use code scanning, leave out that step, `-o mutants.sarif` and `permissions`.

Make `merge` the required check, and keep its `if: always()`. Without it, GitHub skips `merge` when a shard fails and
counts a skipped check as passed. With it, `merge` runs and fails because a report is missing.

`go run` exits 1 for every failure. To tell the [exit codes](unleash/index.md#exit-codes) apart, install the binary
first.

## Gather coverage once

Every shard first gathers coverage and maps the tests, as an unsplit run does. On Gremlins itself that is about 1m45s
for each shard, on 4 cores. Run it once and share the result, and each shard starts in seconds:

```shell
# once, before the shards
gremlins unleash --dry-run --coverage-profile-out cover/profile --test-map-dir cover/map

# in each shard, with the cover directory copied over
gremlins unleash --shard 1/4 --output shard-1.json --coverage-profile cover/profile --test-map-dir cover/map
```

Copy the whole directory: the [profile](unleash/index.md#coverage-profile-out)'s fingerprint is in a file next to it,
and Gremlins refuses the profile if the code has changed since, or if the build settings differ, such as the Go version,
the platform, `GOFLAGS`, `CGO_ENABLED` or the C compiler. The [test map](unleash/index.md#test-map-dir) is reused
only where the module is checked out at the same path, as it is on the runners of a CI system; anywhere else the shard
builds its own. Leave the `cover` directory out of version control.
