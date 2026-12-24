# Mutant schemata

`--schemata` changes how Gremlins builds the tests it runs against each
mutant. It is the technique of R. H. Untch, A. J. Offutt and M. J. Harrold,
[*Mutation Analysis Using Mutant Schemata*][paper], ISSTA 1993,
pp. 139-148.

[paper]: https://doi.org/10.1145/154183.154265

## Which mutants run against the build

Every mutator type is supported. With `--schemata`, a mutant runs against the
schema build when the rewrite can place its site (see
[Sites the rewrite can't place yet](#sites-the-rewrite-cant-place-yet)), its
package builds rewritten, and every package its tests come from passes a
first run with no mutant switched on. Every other mutant runs once on the
*per-mutant runner*: one `go test`, and so one build, of its own, as without
the flag, and the log says why. Without the flag, every mutant runs on the
per-mutant runner. Each [mutation](../../mutations/index.md) page says which
runners it works with.

## One build per run, not one per mutant

Without the flag, each mutant's test run is a `go test` with that one mutant
laid over the source, so the package's tests are compiled again for every
mutant. On a module whose tests take long to build, compiling is most of the
run.

With the flag, Gremlins writes one *schema file* for each mutated file: the
original code with every mutation site replaced by a call to a small helper
that takes the site's mutant IDs. `a < b` becomes, in effect,
`_gLSS(7, 8, a, b)`, which returns `a < b` unless mutant 7 (`a <= b`) or
mutant 8 (`a >= b`) is the one switched on. Each package's tests are built
once with the schema files laid over the source, and each mutant's run starts
that same binary with the `GREMLINS_MUTANT` environment variable set to its
ID. The build that used to happen per mutant now happens once per package per
run.

A mutant's status comes from its tests, as with the per-mutant runner: `KILLED`
when one of them fails, `LIVED` when they all pass. The helper also records
that the switched-on mutant's code ran, so a run that never got there isn't
taken for either: see
[A mutant the tests never reach](#a-mutant-the-tests-never-reach).

The build has a bound of its own,
[`--schemata-build-timeout`](index.md#schemata-build-timeout), separate from
the per-mutant [`--compile-allowance`](index.md#compile-allowance).

## Sites the rewrite can't place yet

A site can only become a helper call where Go allows a function call, and where
the call does what the operator did:

- an operator in a constant the compiler needs while building: a `const`
  declaration, `iota` arithmetic, the length in an array type, such as the
  `+` in `[n + 1]int`, or an index in an array or slice literal;
- a mutant of a constant that doesn't compile, such as `1` for `-1` beside a
  `case 1`: the per-mutant runner finds it `NOT VIABLE`;
- an operator in a constant shift count, such as the `-` in `x << (n - 1)`
  with `n` a constant, or in a constant converted to a type parameter;
- an operator in a type constraint, such as the `|` in `~int | ~string`;
- an operator whose type can't be written at that place, such as an untyped
  constant shift whose type another package keeps unexported;
- a floating-point or complex `*` outside a conversion: the compiler may
  fuse it with a later add into one instruction that rounds once (on arm64,
  ppc64le, s390x and riscv64), which a helper call would round twice;
- an operator in a statement that makes a call after it, when it reads something
  the call may change or can panic: in `p.x*2 + p.next()` the compiler calls
  `next` before it reads `p.x`, and a helper call would read it first;
- an operand whose type the helper's constraint can't name.

The mutants at such sites run on the per-mutant runner, one `go test` each, and
the log names each one and why. So do the mutants of a package whose
rewritten files don't build, and those that take tests from a package whose
binary, on its first run with no mutant switched on, has a failing test or
panics, crashes, or is too slow or uses too much memory. Those tests pass
without the schema build (the coverage run or
[the check that replaces it](#no-coverage-run) shows it), so it is the build
that differs, and the per-mutant runner gives the verdict it would give without
the flag. The run ends
with a count of both, such as `Schemata: 1776 mutant(s) ran against the
schema build, 31 fell back to one build each`.

## No coverage run

A run normally starts by running all the tests, to see which code they cover,
how long they take, and that they pass. With `--schemata` and
[`--test-selection`](index.md#test-selection) (on by default) that run is
skipped: the test map already has the first two, and the tests' first run with
no mutant switched on shows the third. The log says for how many packages the
map stood in. A package it has no full answer for, such as one with a test that
fails while it is mapped, still gets a coverage run.

- Mutants that fall back to one build each have their tests run once with
  `go test` first, unless that first run already passed them.
- If a test fails, the run stops before any mutant, with exit code 1, as it does
  when the coverage run fails.
- Only the tests that some mutant needs are checked. A failing test that no
  mutant needs, or that is in a package without mutants, may not stop the run,
  so run `go test ./...` as a step of its own.
- When no mutant is tested, as in a [dry run](index.md#dry-run), nothing is
  checked and the summary says `Baseline: not verified`.

The coverage run stays with [`--cross-package`](index.md#cross-package),
[`--coverpkg`](index.md#cover-packages) or a `-coverpkg` in `GOFLAGS`,
[`--integration`](index.md#integration-mode) and
[`--coverage-profile-out`](index.md#coverage-profile-out), which need it.

## Results compared with the per-mutant runner

One measurement, on Gremlins' own tree in December 2026 (1,815 mutants, a
4-core machine), each run with an empty Go build cache and test map of its
own and `--schemata` run first: the per-mutant runner took 25 minutes 38
seconds and `--schemata` 14 minutes 6 seconds. 1,776 mutants ran against the
build and 31 fell back to one build each, among them 25 operators in a
constant expression and 5 floating-point `*`. Every mutant got the same
status from both runners, before `--schemata` recorded reach and placed
mutants in constants. The figures depend on the module and the machine; the
CI job below prints both run times on every change.

Gremlins checks this on every change to its main branch: a CI job runs its
own mutation tests with each runner and fails if any status differs for a
reason other than the next one.

### A mutant the tests never reach

The per-mutant runner only sees whether the tests passed. With `--schemata`,
Gremlins also knows whether the mutant's code ran, and two statuses differ
when it didn't:

| The mutant's tests | Per-mutant runner | `--schemata` |
|---|---|---|
| pass without running its code | `LIVED` | `NOT COVERED` |
| fail before running its code | `KILLED` | `ERRORED` |

- **`NOT COVERED`**: coverage counted the code as run, but the
  mutant's tests don't run it. There are three causes:
    - Go counts coverage per block, not per expression. In
      `if a && b+1 > 0`, where `a` is always false, the `+` counts as covered
      and no test evaluates it. Write a test that gets past `a`.
    - The tests picked for the mutant are the wrong ones: without
      [`--cross-package`](index.md#cross-package), only the mutant's own
      package is tested, though a test of another package may be what covers
      it.
    - The tests don't run the code every time.
- **`ERRORED`**: the tests failed for some other reason, so the failure says
  nothing about the mutant. The log names the tests that failed. A flaky test
  can do this, and so can tests that share a port, a file or a database: two
  workers run them at the same time, and they clash. If `--workers 1` makes the
  `ERRORED` mutants go away, that is the cause.

Both have `not_reached` as their `reason` in the [JSON report](index.md#output).
A mutant with tests in several packages is `LIVED` once one package's tests
reach it and none fails. A timeout, a crash or a run over the memory limit
keeps its own status, whether or not the code ran.

These statuses count as they always do: a `NOT COVERED` mutant lowers mutator
coverage instead of test efficacy, and an `ERRORED` one counts toward neither.
A run can therefore meet a threshold, or stop on
[`--fail-on`](index.md#fail-on), with one runner and not the other.

### Other differences

A test can also see a difference:

- A test that runs the go command, such as `go build` or `go run`, gets the
  schema build's overlay in `GOFLAGS` and `GREMLINS_MUTANT` in its
  environment, so what it builds has the rewritten source, and the mutant
  switched on. With the per-mutant runner it builds the original source.
- Each package's binary runs with that package's own timeout, where the
  per-mutant runner's one `go test` over several packages has one bound for all.
- A mutant's run stops at the first package whose tests kill it, so
  `killed_by` in the [JSON report](index.md#output) names the tests of that
  one package.

## Limits

- The flag has no effect in [integration mode](index.md#integration-mode) or
  a dry run.
- The [verdict cache](index.md#cache-dir) serves only the mutants tested
  without schemata.
- A test that starts a copy of its own binary, or a program built from the
  module, with an environment of its own runs that copy without the mutant, and
  the mutant's code running there isn't recorded.
- Code that depends on the order in which a program initialises its package
  variables can see another order in the schema build, in two cases: between
  packages, when one of them doesn't already depend on the `os` package, and
  for a variable such as `var limit = 2 * 3`, which the compiler otherwise sets
  before the program starts. A mutant can then get another status than with the
  per-mutant runner.
- When two operations of a statement would both panic, the build can panic on
  the other one. In `s[i] + 10/z`, with `i` out of range and `z` zero, the
  source fails on the index and the build on the division. Only a test that
  recovers and checks which panic it got can tell. It can pass here for a
  mutant that the per-mutant runner kills, or the other way round.
