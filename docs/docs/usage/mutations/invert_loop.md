---
title: Invert loop
---

# Invert loop control <small>:material-sign-direction: default</small> <small>[:material-layers-triple: schemata](../commands/unleash/schemata.md#sites-the-rewrite-cant-place-yet)</small> <small>[:material-numeric-1-box-multiple: per-mutant](../commands/unleash/schemata.md#which-mutants-run-against-the-build)</small>

_Invert loop control_ will perform inversions on control operations, which means a `continue` will become a `break`.

It is `INVERT_LOOP_CONTROL` in the [JSON report](../commands/unleash/index.md#output) and in mutant IDs,
and `invert-loop-control` in flags, config keys and [`//nomutant`](../nomutant-directive.md) directives.
Its old names, `INVERT_LOOPCTRL` and `invert-loopctrl`, are [deprecated](../../upgrading.md#deprecated-names): they
still work in flags, config keys, directives and `--mutant` until 2.0.

## Mutation table

[//]: # (@formatter:off)

|   Orig   | Mutation |
|:--------:|:--------:|
| continue |  break   |
|  break   | continue |

[//]: # (@formatter:on)

## Examples

=== "Original"

    ```go
    for i := 0; i < 3; i++ {
        continue
    }
    ```

=== "Mutated"

    ```go
    for i := 0; i < 3; i++ {
        break
    }
    ```

[//]: # (@formatter:off)
!!! note "Only where the statement is legal"
    `break` and `continue` are not interchangeable everywhere they both
    parse. A `break` inside a `switch` that no loop encloses becomes a
    `continue` that is not in a loop; a `continue` that is what keeps a
    `for {}` from terminating becomes a `break` that leaves the enclosing
    function missing a return. Gremlins type-checks a candidate mutant
    before emitting it, so neither is generated. See
    [about mutations](index.md#mutants-gremlins-does-not-generate).
[//]: # (@formatter:on)

## Skipped statements

A `continue` or `break` that ends a `switch` or `select` case, with
nothing after it in the loop body, gets no mutant. Inverting it only
changes whether the case or the loop iteration is left, and either way
the next iteration starts, so no test could tell the two apart.

=== "Not mutated"

    ```go
    for _, line := range lines {
        switch {
        case line == "":
            continue // break would also start the next iteration
        default:
            out = append(out, line)
        }
    }
    ```
