---
title: Invert bitwise assignments
---

# Invert bitwise assignments <small>:material-sign-direction: default</small> <small>[:material-layers-triple: schemata](../commands/unleash/schemata.md#sites-the-rewrite-cant-place-yet)</small> <small>[:material-numeric-1-box-multiple: per-mutant](../commands/unleash/schemata.md#which-mutants-run-against-the-build)</small>

_Invert bitwise assignments_ will perform inversions on basic bit operations, and it assigns the result of the two left
and right operands to the left operand.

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
