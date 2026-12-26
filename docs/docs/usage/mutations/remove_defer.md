---
title: Remove defer
---

# Remove defer

_Remove defer_ drops the `defer` keyword, so the call runs where it is
written instead of when the function returns. The call still happens, only
too early: unlocking a mutex before the work it guards, or closing a file
the function goes on to use. A survivor shows that no test checks that a
resource stays usable until the function returns, or that cleanup runs
after the work it guards.

Unlike removing the call, the call itself is kept, so this mutant often
dies quickly: unlocking early commonly panics or races. The survivors are
the interesting ones.

## Mutation table

|       Original        |        Mutated         |
|:---------------------:|:----------------------:|
|    `defer f(...)`     |       `f(...)`         |
| `defer mu.Unlock()`   |    `mu.Unlock()`       |
| `defer func() {...}()` |  `func() {...}()`       |

## Examples

=== "Original"

    ```go
    mu.Lock()
    defer mu.Unlock()
    work()
    ```

=== "Mutated"

    ```go
    mu.Lock()
    mu.Unlock()
    work()
    ```

=== "Original"

    ```go
    defer func() {
        recover()
    }()
    ```

=== "Mutated"

    ```go
    func() {
        recover()
    }()
    ```

[//]: # (@formatter:off)
!!! note "A deferred literal runs at once"
    `defer func() {...}()` becomes an immediate call of the literal. A
    `recover()` inside it then catches nothing, because nothing is panicking
    where it is written, which is the behaviour this mutant exists to test.
[//]: # (@formatter:on)

_Remove defer_ is off by default. Enable it with
[`--remove-defer`](../commands/unleash/index.md#remove-defer), or with
`mutants.remove-defer.enabled: true` in the
[configuration file](../configuration.md).
