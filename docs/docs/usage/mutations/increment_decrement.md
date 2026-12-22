---
title: Increment decrement
---

# Increment decrement <small>:material-sign-direction: default</small> <small>[:material-layers-triple: schemata](../commands/unleash/schemata.md#sites-the-rewrite-cant-place-yet)</small> <small>[:material-numeric-1-box-multiple: per-mutant](../commands/unleash/schemata.md#which-mutants-run-against-the-build)</small>

_Increment decrement_ will invert the sign of the increment or decrement.

## Mutation table

|  Original  |  Mutated  |
|:----------:|:---------:|
|     ++     |    --     |
|     --     |    ++     |

## Examples

=== "Original"
    ```go
    for i := 0; i < 10; i++ {
      // Do something
    }
    ```

=== "Mutated"

    ```go
    for i := 0; i < 10; i-- {
      // Do something
    }
    ```
