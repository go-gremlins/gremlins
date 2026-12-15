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

Makes Gremlins work in _silent mode_, which means only errors will be reported on STDOUT. This is useful in CI runs
when you don't want to clutter the log, but just read the results from a file or check the exit error code in
combination with a threshold configuration.

With `--silent` Gremlins still prints a [progress line](unleash/progress.md) every 30 seconds.

!!! warning
    Apart from errors, Gremlins prints only the 30-second progress line on STDERR, so a quiet log doesn't mean it is
    unresponsive.

```shell
gremlins <command> --silent
```
