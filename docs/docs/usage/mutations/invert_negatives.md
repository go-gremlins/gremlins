---
title: Invert negatives
---

# Invert negatives <small>:material-sign-direction: default</small> <small>[:material-layers-triple: schemata](../commands/unleash/schemata.md#sites-the-rewrite-cant-place-yet)</small> <small>[:material-numeric-1-box-multiple: per-mutant](../commands/unleash/schemata.md#which-mutants-run-against-the-build)</small>

_Invert negatives_ will invert the sign of negative numbers, making them positive.

## Mutation table

|  Original  |  Mutated  |
|:----------:|:---------:|
|     -      |     +     |

## Examples

=== "Original"

    ```go
    func makeNegative(i int) int {
      return -i
    }
    ```

=== "Mutated"

    ```go
    func makeNegative(i int) int {
      return +i
    }
    ```
