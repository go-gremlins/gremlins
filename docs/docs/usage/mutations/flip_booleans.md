---
title: Flip booleans
---

# Flip booleans <small>[:material-layers-triple: schemata](../commands/unleash/schemata.md#sites-the-rewrite-cant-place-yet)</small> <small>[:material-numeric-1-box-multiple: per-mutant](../commands/unleash/schemata.md#which-mutants-run-against-the-build)</small>

_Flip booleans_ turns a `true` literal into `false`, and a `false` into `true`. It is off by default: turn it on
with `--flip-booleans` or the `flip-booleans` key of the configuration.

## Mutation table

| Original | Mutated |
|:--------:|:-------:|
|  true    |  false  |
|  false   |  true   |

## Examples

=== "Original"

    ```go
    func parse(s string) Options {
      return Options{Strict: false, Input: s}
    }
    ```

=== "Mutated"

    ```go
    func parse(s string) Options {
      return Options{Strict: true, Input: s}
    }
    ```

## Literals that are not mutated

- A literal in a `const` declaration: flipping it would change every use of the constant, which is not what a test of
  one place checks.
- A field or method named `true` or `false` (including a method declaration and a key of a struct literal), and a
  variable that shadows one in the same file: they are not the predeclared constants. A `true` or `false` declared at
  package level in another file is not detected.
- A key of a `map[bool]` literal whose flip would repeat another key of the literal, which Go rejects.
