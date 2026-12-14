---
title: Mutations
---

# About Mutations

Mutations are the core of Gremlins' activity. Each mutation belongs to a group that defines its _flavour_. These
groups are called _mutation types_. Gremlins supports various _mutation types_, each comprising one or more mutations.

When Gremlins scans the source code under test, it looks for mutations and for each found mutation creates a _mutant_.
A _mutant_ is the "gremlin" that actually changes the source code.

Each _mutant type_ can be enabled or disabled, and only a subset of mutations is enabled by default.

| MutationType                                           | Default |
|--------------------------------------------------------|:-------:|
| [ARITHMETIC BASE](arithmetic_base.md)                  |   YES   |
| [CONDITIONALS BOUNDARY](conditionals_boundary.md)      |   YES   |
| [CONDITIONALS NEGATION](conditionals_negation.md)      |   YES   |
| [INCREMENT DECREMENT](increment_decrement.md)          |   YES   |
| [INVERT NEGATIVES ](invert_negatives.md)               |   YES   |
| [INVERT LOGICAL ](invert_logical.md)                   |   YES   |
| [INVERT LOOP CTRL ](invert_loop.md)                    |  FALSE  |
| [INVERT ASSIGNMENTS ](invert_assignments.md)           |   YES   |
| [INVERT BITWISE ](invert_bitwise.md)                   |  FALSE  |
| [INVERT BWASSIGN ](invert_bitwise_assignments.md)      |   YES   |
| [REMOVE_SELF_ASSIGNMENTS ](remove_self_assignments.md) |   YES   |
| [RETURN BOOL](return_bool.md)                          |  FALSE  |

## Mutants Gremlins does not generate

A mutant the Go compiler rejects is not a fault a test suite failed to catch, so Gremlins does not
generate one. The mutation tables say which rewrites are meaningful for a token on its own; whether
the result compiles also depends on things the token does not carry:

- **The operand types.** Go defines `+` on strings and nothing else on them, so
  [arithmetic base](arithmetic_base.md) and [invert assignments](invert_assignments.md) can map a
  token whose operands forbid the mutation.
- **The constant values around it.** `7 * 24` rewritten to `7 / 24` is the constant `0`, and a
  division by it further down the file no longer compiles.
- **The statements the enclosing function admits.** [invert loop ctrl](invert_loop.md) can turn a
  `break` in a `switch` into a `continue` outside any loop, or leave a function missing a return.

Gremlins type-checks each candidate mutant's whole package before emitting it. A package that does
not load and type-check as it stands is not checked: its mutants are generated and left to the
compiler, and a line naming the package says so. A mutant selected with `--mutant` is not checked
either, so its mutant ID always resolves.

[//]: # (@formatter:off)
!!! note "`go vet` is not the compiler"
    `go test` runs part of `go vet` before it builds, and reports a finding as a build failure.
    Its `bools` analyzer rejects what [invert logical](invert_logical.md) makes of
    `name == a || name == b` ("suspect and"), though that mutant is legal Go and a real change of
    behaviour. Gremlins runs the mutated tests with `-vet=off`.
[//]: # (@formatter:on)
