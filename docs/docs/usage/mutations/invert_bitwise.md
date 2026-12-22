---
title: Invert bitwise
---

# Invert bitwise <small>:material-sign-direction: default</small> <small>[:material-layers-triple: schemata](../commands/unleash/schemata.md#sites-the-rewrite-cant-place-yet)</small> <small>[:material-numeric-1-box-multiple: per-mutant](../commands/unleash/schemata.md#which-mutants-run-against-the-build)</small>

_Invert bitwise_ will perform inversions on basic bit operations.

## Mutation table

| Original | Mutated |
|:--------:|:-------:|
|    &     |    \|   |
|    \|    |    &    |
|    ^     |    &    |
|    &^    |    &    |
|    >>    |   <<    |
|    <<    |   >>    |

## Examples

=== "Original"

    ```go
    a := 1 & 2
    ```

=== "Mutated"

    ```go
    a := 1 | 2
    ```

[//]: # (@formatter:off)

!!! note "Only the infix operators"
    In prefix position `&x` is address-of and `^x` is bitwise complement,
    so they are left alone: mutating them would only produce code that
    does not compile.

[//]: # (@formatter:on)
