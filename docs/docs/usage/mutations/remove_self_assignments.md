---
title: Remove self-assignments
---

# Remove self-assignments <small>:material-sign-direction: default</small> <small>[:material-layers-triple: schemata](../commands/unleash/schemata.md#sites-the-rewrite-cant-place-yet)</small> <small>[:material-numeric-1-box-multiple: per-mutant](../commands/unleash/schemata.md#which-mutants-run-against-the-build)</small>

_Remove self-assignments_ will perform a trivial assignment, instead of assigning the result of the two left
and right operands to the left operand.

## Mutation table

|  Original  | Mutated |
|:----------:|:-------:|
|     +=     |    =    |
|     -=     |    =    |
|     *=     |    =    |
|     /=     |    =    |
|     %=     |    =    |
|     &=     |    =    |
|  &#124;=   |    =    |
|     ^=     |    =    |
|    <<=     |    =    |
|    \>>=    |    =    |
|    &^=     |    =    |

## Examples

=== "Original"

    ```go
    a := 1
    a += 2
    ```

=== "Mutated"

    ```go
    a := 1
    a = 2
    ```
