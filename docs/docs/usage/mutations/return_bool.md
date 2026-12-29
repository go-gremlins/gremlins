---
title: Return bool
---

# Return bool <small>[:material-layers-triple: schemata](../commands/unleash/schemata.md#which-mutants-run-against-the-build)</small> <small>[:material-numeric-1-box-multiple: per-mutant](../commands/unleash/schemata.md#which-mutants-run-against-the-build)</small>

_Return bool_ replaces what a function whose one result is a `bool` returns
with `true`, and in a second mutant with `false`. A suite that only ever sees a
predicate answer one way passes with either constant, so a survivor names a
predicate whose `true` or `false` outcome no test checks.

## Mutation table

|      Original       |   Mutated    |
|:-------------------:|:------------:|
| `return <expr>`     | `return true`  |
| `return <expr>`     | `return false` |

A `return true` gets only the `false` mutant, and a `return false` only the
`true` one.

## Examples

=== "Original"

    ```go
    func isAdult(age int) bool {
        return age >= 18
    }
    ```

=== "Mutated"

    ```go
    func isAdult(age int) bool {
        return true
    }
    ```

## Skipped returns

Only a function with a single result of the predeclared type `bool` is
mutated, so not `(int, bool)`, nor a named type such as `type ok bool`. A bare
`return` of a named result has no expression to replace. A function literal's
returns are its own: a `func() bool` inside a function that returns an `int`
is mutated, and the returns of a `func() int` inside a `bool` function are
not.

## Last use of a variable or an import

Alone, a constant can leave a variable or an import unused, which the compiler
rejects. Gremlins type-checks the package with the edit, and where it doesn't
compile, the expression stays after the constant. It is never evaluated, so the
mutant returns the same constant. Where Gremlins can't type-check the file, as
one with `import "C"`, the expression always stays.

=== "Original"

    ```go
    func has(m map[string]int, k string) bool {
        _, ok := m[k]
        return ok
    }
    ```

=== "Mutated"

    ```go
    func has(m map[string]int, k string) bool {
        _, ok := m[k]
        return true || (ok)
    }
    ```

The other mutant is `return false && (ok)`.
