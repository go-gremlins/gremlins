# Quick start

To execute a mutation test run, from the root of a Go module execute:

```sh
$ gremlins unleash #(1)
```

1. If `unleash` is too long to type for you, you can use `run` or `r` which will do the same.

If your module pins Gremlins [as a tool dependency](install.md#as-a-tool-dependency), run
`go tool gremlins unleash` instead.

Gremlins only tests mutations of parts of the code already covered by test cases. If a mutant is not covered, why bother
testing? You already know it will not be caught. In any case, Gremlins will report which mutations aren't covered.

Gremlins will report each mutation as:

- `RUNNABLE`: In _dry-run_ mode, a mutation that can be tested.
- `NOT COVERED`: A mutation not covered by tests; it will not be tested.
- `KILLED`: The mutation has been caught by the test suite.
- `LIVED`: The mutation hasn't been caught by the test suite.
- `TIMED OUT`: The tests timed out while testing the mutation: the mutation actually made the tests fail, but not
  explicitly.
  The deadline covers building the tests too,
  so it does not say which of the two took the time.
- `RUN TIMED OUT`: The tests started and ran past their timeout,
  as the test binary itself reported.
  A test that failed before then still makes the mutation `KILLED`.
  With `--retry-timed-out`, Gremlins runs a timed-out mutant once more,
  alone, before it reports either status.
- `NOT VIABLE`: The mutation makes the build fail.
- `ERRORED`: The test run reached no verdict: the test command, a build tool such as the compiler, or a test binary
  it ran was terminated by a signal (an out-of-memory kill, for instance), or `go test` failed without any test reaching a result (a package it could
  not load, or a test binary that could not start). The mutation was neither caught nor missed, so it counts toward
  neither test efficacy nor mutator coverage, and the run logs an error.
  With [`--schemata`](usage/commands/unleash/schemata.md#a-mutant-the-tests-never-reach),
  also a mutation whose tests failed before its code ran.
- `FLAKY`: With `--confirm-kills`, the tests killed the mutation,
  but a rerun of them passed. The kill cannot be trusted,
  so it counts toward neither test efficacy nor mutator coverage.
- `EQUIVALENT`: With [`--detect-equivalent`](usage/commands/unleash/index.md#detect-equivalent),
  a mutation that lived but compiles to the same code as the original.
  No test can kill it, so it is left out of test efficacy.
