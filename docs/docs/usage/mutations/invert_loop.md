---
title: Invert loop
---

# Invert loop control

_Invert loop control_ will perform inversions on control operations, which means a `continue` will become a `break`.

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
