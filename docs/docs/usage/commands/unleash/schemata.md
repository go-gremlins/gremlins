# Mutant schemata

`--schemata` changes how Gremlins builds the tests it runs against each
mutant. It is the technique of R. H. Untch, A. J. Offutt and M. J. Harrold,
[*Mutation Analysis Using Mutant Schemata*][paper], ISSTA 1993,
pp. 139-148.

[paper]: https://doi.org/10.1145/154183.154265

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

A mutant's status comes from its tests, as with the default runner: `KILLED`
when one of them fails, `LIVED` when they all pass. The build has a bound of
its own, [`--schemata-build-timeout`](index.md#schemata-build-timeout),
separate from the per-mutant
[`--compile-allowance`](index.md#compile-allowance).

## Sites the rewrite can't place yet

A site can only become a helper call where Go allows a function call:

- an operator in a constant expression, whose value the compiler needs: a
  `const` declaration, an array length such as `len` of an array, `iota`
  arithmetic;
- an operator in a type constraint, such as the `|` in `~int | ~string`;
- an operator whose operands are both untyped without their context, such
  as `1<<n - 1` assigned to a `uint64`: as helper arguments they would be
  `int`;
- a floating-point or complex `*` outside a conversion: the compiler may
  fuse it with a later add into one instruction that rounds once (on arm64,
  ppc64le, s390x and riscv64), which a helper call would round twice;
- an operand whose type the helper's constraint can't name.

The mutants at such sites, and every mutant of a package whose rewritten
files don't build, are tested as without the flag, one `go test` each, and
the log names each one and why. The run ends with a count of both, such as
`Schemata: 1617 mutant(s) ran against the schema build, 18 fell back to one
build each`. So are the mutants of a package whose
binary fails, or is too slow or uses too much memory, on its first run with
no mutant switched on; a mutant whose selected tests fail with no mutant
switched on reaches no verdict and is `ERRORED`.

## Results compared with the default runner

On gremlins' own tree (1,819 mutants, a 4-core machine), the default runner
took 22 minutes 46 seconds and `--schemata` 10 minutes 10 seconds. The
rewrite placed 1,778 mutants; 30 fell back to one build each: 25 operators
in a constant expression and 5 floating-point `*`. Every mutant got the same
status from both runners.

Gremlins checks this on every change to its main branch: a CI job runs its
own mutation tests with each runner and fails if any status differs.

## Limits

- The flag has no effect in [integration mode](index.md#integration-mode) or
  a dry run.
- The [verdict cache](index.md#cache-dir) serves only the mutants tested
  without schemata.
- A test that starts a copy of its own binary, or a program built from the
  module, with an environment of its own runs that copy without the mutant.
