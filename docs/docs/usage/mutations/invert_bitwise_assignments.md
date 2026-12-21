---
title: Invert bitwise assignments
---

# Invert bitwise assignments <small>:material-sign-direction: default</small> <small>[:material-layers-triple: schemata](../commands/unleash/schemata.md#sites-the-rewrite-cant-place-yet)</small> <small>[:material-numeric-1-box-multiple: per-mutant](../commands/unleash/schemata.md#which-mutants-run-against-the-build)</small>

_Invert bitwise assignments_ will perform inversions on basic bit operations, and it assigns the result of the two left
and right operands to the left operand.

It is `INVERT_BITWISE_ASSIGNMENTS` in the [JSON report](../commands/unleash/index.md#output) and in mutant IDs, and `invert-bitwise-assignments` in flags,
config keys and [`//nomutant`](../nomutant-directive.md) directives. Its old names, `INVERT_BWASSIGN` and `invert-bwassign`, are
[deprecated](../../upgrading.md#deprecated-names): they still work in flags, config keys, directives and `--mutant`
until 2.0.

## Mutation table

| Original | Mutated |
|:--------:|:-------:|
|    &=    |   \|=   |
|    \|=   |    &=   |
|    ^=    |   &=    |
|   &^=    |   &=    |
|   >>=    |   <<=   |
|   <<=    |   >>=   |

## Examples

=== "Original"

    ```go
    a := 1
    a &= 1
    ```

=== "Mutated"

    ```go
    a := 1
    a |= 1
    ```
