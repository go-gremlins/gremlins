---
title: Conditionals negation
---

# Conditionals negation <small>:material-sign-direction: default</small> <small>[:material-layers-triple: schemata](../commands/unleash/schemata.md#sites-the-rewrite-cant-place-yet)</small> <small>[:material-numeric-1-box-multiple: per-mutant](../commands/unleash/schemata.md#which-mutants-run-against-the-build)</small>

_Conditionals negation_ inverts the conditional direction, which means a `==` will become a `!=`.

## Mutation table

|  Original  | Mutated  |
|:----------:|:--------:|
|     ==     |    !=    |
|     !=     |    ==    |
|     \>     |    <=    |
|     <=     |    \>    |
|     <      |   \>=    |
|    \>=     |    <     |

## Examples

=== "Original"
    ```go
    if a == b {
      // Do something
    }
    ```

=== "Mutated"

    ```go
    if a != b {
      // Do something
    }
    ```
