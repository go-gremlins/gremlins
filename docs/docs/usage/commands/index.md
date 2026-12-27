---
title: The gremlins command
---

# Gremlins

The `gremlins` command works with command and flags. Think of commands as verbs and flags as adjectives.

```shell
gremlins <command> [flags]
```

If you type

```shell
gremlins
```

a short usage summary will be printed.

At any time, you can get further help writing

```shell
gremlins help <command>
```

## Global flags

Global flags are not command specific.

### Config

:material-flag:`--config` · :material-sign-direction: Default: empty

Overrides the configuration file.

```shell
gremlins <command> --config=config.yml
```

### Silent

:material-flag:`--silent`/`-s` · :material-sign-direction: Default: false

Prints only errors and the [progress line](unleash/progress.md), every 30 seconds, both on standard error. This is
useful in CI runs when you don't want to clutter the log, but just read the results from a file or check the exit code
in combination with a threshold configuration. A report sent to standard output with
[`--output -`](unleash/index.md#output) is still written.

```shell
gremlins <command> --silent
```
