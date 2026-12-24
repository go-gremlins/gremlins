# Configuration

Gremlins can be configured via (in order of precedence):

1. command flags
2. environment variables
3. configuration files

## Command flags

Flags have the higher priority and override all the other means of setting behaviours. Please refer to the specific
command documentation to learn how to use them.

## Configuration files

Gremlins can be configured with a configuration file.

### Location

The configuration file can be placed in (in order of precedence)

1. `./.gremlins.yaml` (the current directory)
2. The module root
3. `/etc/gremlins/.gremlins.yaml` (not on Windows)
4. `$XDG_CONFIG_HOME/gremlins/.gremlins.yaml`
5. `$HOME/.gremlins.yaml`

[//]: # (@formatter:off)
!!! hint
    `XDG_CONFIG_HOME` is usually `~/.config`.

[//]: # (@formatter:on)

### Override

The config file can be overridden with the `--config` flag.

```shell
gremlins unleash --config=myConfig.yaml
```

### Reference

Here is a complete configuration file with all the properties set to their
defaults. A key that is not in it, such as a misspelled one, is an error:
Gremlins names every unknown key and, when a known key is close, suggests it.
A config file that is not valid YAML is an error too. A renamed key keeps
working for a while, with a warning: see
[Deprecated names](../upgrading.md#deprecated-names).

```yaml
silent: false
unleash:
  integration: false
  dry-run: false
  tags: ""
  output: ""
  output-format: ""
  ci-output: ""
  diff: ""
  output-statuses: ""
  output-diff-statuses: ""
  coverpkg: ""
  coverage-profile: ""
  coverage-elapsed: ""
  coverage-profile-out: ""
  cross-package: false
  test-selection: true
  workers: 0 #(1)
  test-cpu: 0 #(2)
  timeout-coefficient: 0 #(3)
  timeout-min: 0s #(4)
  timeout-max: 0s #(9)
  compile-allowance: 2m0s #(10)
  retry-timed-out: false #(14)
  schemata: false #(16)
  schemata-build-timeout: 0s #(17)
  test-memory-limit: ""
  test-map-dir: "" #(15)
  test-map-workers: 0 #(8)
  test-map-groups: 0 #(20)
  cache-dir: "" #(13)
  cache-salt: ""
  cache-env-ignore: ""
  fail-on: "errored,flaky" #(7)
  confirm-kills: 0 #(12)
  detect-equivalent: false #(19)
  threshold: #(5)
    efficacy: 0
    mutant-coverage: 0
    min-mutants: 0
    packages: {} #(11)
  exclude-files: [] #(6)
  exclude-calls: [] #(18)

mutants:
  arithmetic-base:
    enabled: true
  conditionals-boundary:
    enabled: true
  conditionals-negation:
    enabled: true
  increment-decrement:
    enabled: true
  invert-assignments:
    enabled: true
  invert-bitwise:
    enabled: true
  invert-bitwise-assignments:
    enabled: true
  invert-negatives:
    enabled: true
  invert-logical:
    enabled: true
  invert-loop-control:
    enabled: true
  remove-self-assignments:
    enabled: true

```

1. By default `0`, which means that Gremlins will use the system CPUs number.
2. By default `0`, which means that no test process CPU will be enforced.
3. By default `0`, which means a default coefficient of `5` will be enforced.
4. By default `0s`, which means no floor. A value needs a unit, such as `30s`.
5. Thresholds are set by default to `0`, which means they are not enforced.
   A value must be between 0 and 100.
6. Excluded files are set by default to empty list, which means no files
   skipped except those Gremlins [never mutates](commands/unleash/index.md#exclude-files).
   To suppress mutations at a finer granularity (single statement, block, or file) without editing the configuration,
   see the [`//nomutant` directive](nomutant-directive.md).
7. By default `errored,flaky`: a mutant that ends in either status fails the
   run. Allowed values are `timed-out`, `errored` and `flaky`, comma-separated.
   `""` means no status fails the run by itself.
8. By default `0`: the test map of `test-selection` runs half as many of a
   package's tests at once as there are CPUs, at least one. `1` runs them one
   at a time. See [Test map workers](commands/unleash/index.md#test-map-workers).
   Formerly `map-workers`, which is deprecated and works until 2.0.
9. By default `0s`, which means no ceiling. A value needs a unit, such as `2m`.
10. By default `2m0s`: how long building a mutant's tests may take on top of
    its timeout. `0s` uses the default.
11. By default empty: the thresholds hold for the run as a whole. See
    [Package thresholds](#package-thresholds).
12. By default `0`, which means a kill is booked after one test run.
13. By default empty, which means no verdict cache. See the
    [`unleash` command](commands/unleash/index.md#cache-dir).
14. By default `false`. Set to `true` to run a mutant that times out once
    more, alone, before it is reported.
15. By default empty, which means the user cache directory (`os.UserCacheDir`, such as `~/.cache`
    on Linux). Set it to keep the test map in one fixed place, for example to save and restore it in CI.
    The map goes in `gremlins/testmap` under this directory. `unleash.cache-dir` is the separate mutant
    verdict cache. See [Test map dir](commands/unleash/index.md#test-map-dir). Formerly the top-level `cache-dir`,
    set by `GREMLINS_CACHE_DIR`; both are deprecated and work until 2.0.
16. By default `false`. Set to `true` to build every mutant into one set of
    test binaries. See the
    [`unleash` command](commands/unleash/index.md#schemata).
17. By default `0s`: with `schemata`, the one build may take
    `compile-allowance` for each package it builds, and at least 10 minutes.
    See the [`unleash` command](commands/unleash/index.md#schemata-build-timeout).
18. By default empty. List functions, such as `log.*` and `log/slog.*`, to skip the
    mutants inside the arguments of calls to them. See the
    [`unleash` command](commands/unleash/index.md#exclude-calls).
19. By default `false`. Set to `true` to report the `LIVED` mutants that compile
    to the same code as the original as `EQUIVALENT`, left out of test efficacy.
    See the [`unleash` command](commands/unleash/index.md#detect-equivalent).
20. By default `0`, which means the test map runs each test in its own process.
    See [Test map groups](commands/unleash/index.md#test-map-groups).

For further information check the specific command documentation.

[//]: # (@formatter:off)
!!! tip
    You can validate the configuration file using the provided JSON Schema (ex. using it in your editor). The schema
    can be found at [{{ config.site_url }}/schema/configuration.json]({{ config.site_url }}/schema/configuration.json). 

[//]: # (@formatter:on)

### Package thresholds

The thresholds are scored over the whole run, so one weak package can hide
behind strong ones. `packages` gives single packages their own thresholds:

```yaml
unleash:
  threshold:
    efficacy: 90
    mutant-coverage: 90
    packages:
      example.com/app/billing/...:
        efficacy: 100
        mutant-coverage: 100
      example.com/app/billing/legacy:
        efficacy: 80
```

- A key is an import path. A key ending in `/...` matches that package and
  every package below it. When several keys match a package, the most
  specific one wins: an exact key, then the longest `/...` key.
- Each matched package is scored on its own mutants, against the thresholds
  of its key. A threshold the key leaves out is the run-wide one, and a key
  with no thresholds at all holds the package to the run-wide ones on its own.
  The run-wide thresholds still hold for the run as a whole.
- A package below a threshold fails the run with the usual exit code: 10 for
  test efficacy, 11 for mutator coverage. The report prints every matched
  package with its counts, and names the package and the threshold it missed:

  ```text
  example.com/app/billing: efficacy 50.00% (1/2), mutator coverage 100.00% (2/2)
  example.com/app/billing: efficacy 50.00% (1/2) is below 100.00%
  ```

- A key that matches no package in the module is an error, so a typo or a
  moved package cannot drop its threshold. A run that does not reach a key's
  packages, such as `gremlins unleash ./cmd` or a `--diff` run, skips it.
- With `--diff`, a package may have a mutant or two in the run, so one LIVED
  mutant reads as 0% or 50%. `min-mutants`, or
  `--threshold-min-mutants`, holds a package to its thresholds
  only when it has at least that many mutants (KILLED, LIVED, EQUIVALENT or
  NOT COVERED); by default `0`, every package is held.

The keys are matched without regard to case, as the configuration file does
not keep it.

## Environment variables

Gremlins can be configured via environment variables as well. You can construct the variable name referring to the
configuration file format. They start with `GREMLINS_`, and each dot and dash becomes an underscore.

For example:

```yaml
mutants:
  arithmetic-base:
    enabled: true
```

Can be set with:

```shell
export GREMLINS_MUTANTS_ARITHMETIC_BASE_ENABLED=true
```