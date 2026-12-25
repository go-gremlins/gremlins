---
title: Conditionals boundary
---

# Conditionals boundary <small>:material-sign-direction: default</small> <small>[:material-layers-triple: schemata](../commands/unleash/schemata.md#sites-the-rewrite-cant-place-yet)</small> <small>[:material-numeric-1-box-multiple: per-mutant](../commands/unleash/schemata.md#which-mutants-run-against-the-build)</small>

_Conditionals boundaries_ modify the boundary of a conditional, which means that exclusive/inclusive ranges will be
inverted.

## Mutation table

|  Original  |  Mutated  |
|:----------:|:---------:|
|     \>     |    \>=    |
|    \>=     |    \>     |
|     <      |    <=     |
|     <=     |     <     |

## Examples

=== "Original"
    ```go
    if a > b {
      // Do something
    }
    ```

=== "Mutated"

    ```go
    if a >= b {
      // Do something
    }
    ```
