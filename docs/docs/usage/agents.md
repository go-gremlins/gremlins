# Using Gremlins with coding agents

A coding agent can run Gremlins on its own change, write a test for each mutant that LIVED, and prove each test by
rerunning that one mutant. Everything it needs comes from the `gremlins` binary: a JSON report, a rerun by mutant ID,
and exit codes it can act on. No model or network is involved on Gremlins' side.

The quickest way to set that up is the Gremlins plugin, which teaches the loop below to Claude Code, Codex,
Antigravity CLI and Cursor. This page covers the plugin first, then the loop itself, for anyone driving Gremlins from
another agent or a script.

## The plugin

The plugin lives in [go-gremlins/gremlins-agent-plugin](https://github.com/go-gremlins/gremlins-agent-plugin). It
needs Gremlins on the `PATH`. A build from source (`gremlins --version` prints `dev`) also works, but the plugin can't
check its version. A [Go tool dependency](../install.md#as-a-tool-dependency) alone does not satisfy that check.
If you're scripting the loop without the plugin, replace `gremlins` in the commands below with `go tool gremlins`.

[//]: # (@formatter:off)
=== "Claude Code"

    ```text
    /plugin marketplace add go-gremlins/gremlins-agent-plugin
    /plugin install gremlins@gremlins
    ```

    Ask Claude to check your tests with Gremlins, or run `/gremlins:gremlins`. Third-party marketplaces don't
    update on their own: run `claude plugin update gremlins@gremlins`, or turn on auto-update for the marketplace
    in `/plugin`.

=== "Codex"

    ```sh
    codex plugin marketplace add go-gremlins/gremlins-agent-plugin
    ```

    Then install Gremlins from the Plugins directory. To update, run `codex plugin marketplace upgrade`.

=== "Antigravity CLI"

    ```sh
    agy plugin install https://github.com/go-gremlins/gremlins-agent-plugin
    ```

=== "Cursor"

    In Cursor, open **Customize**, choose **Plugins**, then **From GitHub Repository**, and enter
    `https://github.com/go-gremlins/gremlins-agent-plugin`.
[//]: # (@formatter:on)

Then ask the agent whether your tests are good enough, or to run Gremlins on your change. The plugin:

1. checks that Gremlins is installed and recent enough. If it isn't and [mise](https://mise.jdx.dev/) is available,
   the agent offers to install it with mise, and waits for your answer;
2. runs Gremlins on what your branch changed, against the trunk or the base you name, in a git repository or a jj
   repository colocated with git. Ask for the whole module, or name packages, and it runs on those instead: it tells
   you how many mutants that is and asks before starting, then reports the results by package and asks where to
   begin. If your change has nothing to test, it asks whether to run on the whole module;
3. writes or strengthens a test for each mutant that LIVED, and reruns that mutant to prove the test kills it;
4. reruns the whole change, then reports the numbers from the report, the mutants it killed and with which tests, and
   the ones it left alone and why.

It only changes test files. If a new test fails against your code, it stops and tells you: that's a bug, and fixing it
is your call. The one exception is a [`//nomutant:`](nomutant-directive.md) directive, which it adds only with a
reason a reviewer can check, and lists in its report.

## The loop

### 1. Run on the change

```sh
dir="$(mktemp -d)"
gremlins unleash --silent --diff origin/main -o "$dir/report.json"
```

[`--diff`](commands/unleash/index.md#diff) limits the run to the code the branch changed, including uncommitted and
untracked files. [`--silent`](commands/index.md#silent) drops the line Gremlins prints per mutant and the summary,
which are all in the report, and keeps errors and the progress line. `-o` writes the
[JSON report](commands/unleash/index.md#output) to a file, here outside the repo so that it doesn't end up in the
change. `-o -` writes it to stdout instead, but agents' shells often merge stdout and stderr, so a file is safer. On a
long run, a file named `report.jsonl` gets
[one line per mutant as it finishes](commands/unleash/index.md#output-format), to start on the first survivors early.
Its last line, whose `event` is `run`, holds the totals and the verdict: a file without it isn't a finished run.

To test the whole module, or some packages, pass their paths instead of `--diff`; they must all be in the same
module. Such a run can take far longer than a change: add [`--dry-run`](commands/unleash/index.md#dry-run) first,
whose report counts the mutants (`mutants_runnable`, `mutants_not_covered`) without running any test.

### 2. Read the report

Each entry of `files[]` has a `file_name` and its `mutations[]`. The fields an agent needs for each mutant:

| Field | What it holds |
|---|---|
| `id` | A stable ID, for `--mutant`. Editing test files doesn't change it. |
| `status` | `LIVED`, `KILLED`, `NOT COVERED`, `TIMED OUT`, `RUN TIMED OUT`, `NOT VIABLE`, `ERRORED`, `FLAKY`, `EQUIVALENT` or `SKIPPED`. |
| `line`, `column`, `function` | Where the mutant is. |
| `original`, `mutated` | The line before and after the change. |
| `tests_run` | With `--test-selection` on (the default), the tests that reached the mutant and still passed: the first ones to strengthen. |
| `coverage_reason` | For a `NOT COVERED` mutant, why no test reaches it, and whether a test or a code change fixes that. |
| `killed_by` | For a `KILLED` mutant, the tests that failed against it. After `--mutant`, it shows whether the new test is the one that killed it. |
| `reason`, `reason_detail` | Why the mutant has its status when the status alone doesn't say: `timeout`, `memory_limit`, `build_failed`, `not_in_diff`, `suppressed`, `excluded_call` and so on, with the specifics. |

The top level has the run's totals: `test_efficacy`, `mutations_coverage`, `mutants_total`, `mutants_killed`,
`mutants_lived` and `mutants_not_covered`. An agent should quote those as they are, not compute or remember them.

`mutants_total` counts every mutant, whatever its status, and the `mutants_*` counts for each status add up to it.

`verdict` says how the run was judged: `pass`, and `exit_code` and `reasons` when it didn't. Gremlins writes a report for
every run that reaches a verdict, including one with no mutant in scope, and removes the old one when a run starts, so a
missing report means Gremlins failed, and so does a `.jsonl` one without its final `run` line. When the unmutated tests
fail or don't build, the report has no mutants, `baseline.status` is `failed` and `baseline.reason` names what failed:
fix that first. A passing run whose mutants are all `SKIPPED` tested nothing: say so rather than
call it a pass.

### 3. Write the test, then prove it

```sh
gremlins unleash --silent --mutant <id> -o "$dir/mutant.json"
```

[`--mutant`](commands/unleash/index.md#mutant) tests only that mutant, and exits 0 only if it is KILLED. Any other
[exit code](commands/unleash/index.md#exit-codes) names the status it ended in; `gremlins unleash --help` lists them
all for the version installed. Before keeping a test, it's worth asking what wrong implementation would still pass it.

### 4. Rerun the change

When every mutant is handled, run step 1 again, and report from that last report.

## What not to chase

Not every mutant that isn't KILLED needs a test:

- `NOT COVERED` needs a test that reaches the code, unless its `coverage_reason` says a code change is the only fix.
  Report those instead of making the change. With the `reason` `not_reached`, the block counts as
  covered, but the mutant's own code didn't run. Look first for a condition that stops the evaluation before it: in
  `if a && b+1 > 0`, write a test where `a` is true. If nothing does, a test does reach the code, but it isn't one of
  those picked for the mutant: see
  [A mutant the tests never reach](commands/unleash/schemata.md#a-mutant-the-tests-never-reach).
- `TIMED OUT` and `RUN TIMED OUT`: rerun the mutant alone with `--mutant` before believing it. A slow machine or
  too many workers can cause it.
- `ERRORED` points to resources (memory, disk, [workers](commands/unleash/workers.md)), not to tests, unless its
  `reason` is `not_reached`: then a test failed before it got to the mutant, and that test is worth reporting.
- `FLAKY` is a kill that didn't repeat: the test is flaky, and that's worth reporting.
- `NOT VIABLE` mutants don't compile, and `SKIPPED` ones are out of scope. Leave both alone.
- `LIVED` with the `reason` `no_difference`: the mutant's code ran, but gave the original's result every time. Don't
  add an assertion to those tests: write one with a value that tells the two apart, such as two equal ones for a
  `CONDITIONALS_BOUNDARY`. If there is none, it's equivalent.
- A mutant that behaves like the original for every input is probably equivalent, and no test can kill it. In
  `if a > b { return a }; return b`, turning `>` into `>=` changes nothing, since `a == b` returns the same value
  either way. Leave it, or silence it with a `//nomutant:` directive and the reason. With
  [`--detect-equivalent`](commands/unleash/index.md#detect-equivalent), Gremlins marks some of these `EQUIVALENT`
  itself: leave those alone, and don't look for a test.

## Long runs

A run can take longer than an agent's command timeout. Agents that can should run Gremlins in the background and
watch its stderr, where a [progress line](commands/unleash/progress.md) appears every 30 seconds:

- the first count keeps climbing: the run is slow but healthy;
- `slowest` stays close to its deadline while the count barely moves: timeouts are eating the run;
- `slowest` goes more than 10 seconds past its deadline: Gremlins is stuck, which is a bug worth reporting with the
  position it shows.
