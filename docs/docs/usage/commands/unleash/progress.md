# Progress

While `gremlins unleash` runs, it reports how far it has got. Progress goes to stderr. With `--output -`, which puts the
report on stdout, everything else goes to stderr too, so stdout carries nothing but the report.

There are two forms.

On a terminal, a live two-line status stays at the bottom of the screen and redraws every 200ms. Result lines scroll
above it, and the status is erased when the run ends:

```text
⠼ [█████████░░░░░░░░░░░] 45%
142/310 · 12m40s · killed 98 · lived 31 · timed out 2 · errored 1 · slowest 1m12s/2m40s engine/engine.go:212
```

Everywhere else (CI, a pipe, `gremlins unleash 2>log`), and always on Windows, Gremlins prints the second line alone,
without colour, every 30 seconds:

```text
142/310 · 12m40s · killed 98 · lived 31 · timed out 2 · errored 1 · slowest 1m12s/2m40s engine/engine.go:212
```

With [`--silent`](../index.md#silent) there is no live view, even on a terminal, but the plain line still prints every 30
seconds. With `--dry-run` nothing runs, so there is no progress. There is no final progress line; the report that
follows has the totals.

## Fields

- `142/310`: mutants with a verdict, out of the mutants to test. Mutants that are `NOT COVERED` or `SKIPPED` before
  testing starts pass through instantly and are not counted.
- `12m40s`: time since Gremlins started running mutants.
- `killed`, `lived`, `timed out`, `errored`: how many mutants have each status so far. `timed out` includes
  `RUN TIMED OUT`, and `errored` includes mutants killed by `--test-memory-limit`.
- `slowest`: the `go test` run that has used the largest share of its deadline at the moment, its elapsed time against
  that deadline, and the position of the mutant. It is left out when no run is in progress.

`NOT VIABLE`, `FLAKY`, `EQUIVALENT` and `SKIPPED` mutants count in the first number but have no field of their own, so the four
counts may not add up to it.

A `TIMED OUT` mutant held back for `--retry-timed-out` is not done yet. It counts only when the retry gives its verdict,
so the bar stays below 100% while the retries run, and `slowest` names the mutant being retried.

## Reading slowest

The deadline is per `go test` run: the mutant's test timeout plus an allowance for compiling. When the timeout comes
from several packages' own times, under `--cross-package`, it is counted once per package with tests; the whole run's
timeout, as in integration mode, is counted once. Each `--confirm-kills` rerun and each timed-out retry is a new run, so
its clock restarts from zero. A verdict served from the cache never starts a run and never shows up here. On a terminal,
`slowest` turns yellow once the run has used 80% of its deadline.

- **A slow run.** The count keeps climbing and `slowest` changes from one line to the next. To see whether the job will
  fit its CI time limit, compare the elapsed time and the count with it: 142 of 310 mutants in 12m40s points to about 28
  minutes in total.
- **Timeouts eating the budget.** `slowest` sits close to its deadline, in yellow, and the count barely moves. Each such
  mutant takes the full deadline before it is judged, and the usual cause is a mutant that turned a loop into an
  infinite one. The position tells you where to look. See [workers](workers.md#timeout-coefficient) for the timeout
  settings.
- **A real hang.** `slowest` goes more than 10 seconds past its deadline. A timed-out run can overshoot by a second or
  two while Gremlins kills it, but not by this much. That is a bug in Gremlins: please report it with the position shown.
