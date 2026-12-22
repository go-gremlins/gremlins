# What stays stable

What scripts, CI jobs and tools can rely on when they use Gremlins, and what can change in any release.

From 1.0 on, nothing listed under [What Gremlins promises](#what-gremlins-promises) breaks within a major version: a
change that breaks it ships only in the next major release. Before 1.0, a minor release can break it, and
[Upgrading](upgrading.md) lists each break under that release.

## What Gremlins promises

### Flags and configuration

The names and meaning of the [flags](usage/commands/unleash/index.md), [configuration keys](usage/configuration.md) and
`GREMLINS_*` variables, and their default values. The same goes for the
[`//nomutant` directive](usage/nomutant-directive.md) and the mutator names it takes.

New flags and keys can appear in any release.

### Exit codes

Each of the [exit codes](usage/commands/unleash/index.md#exit-codes) keeps its meaning. A new code can appear for a new
feature, so treat a code you don't know as a failure.

### JSON report

The [JSON report](usage/commands/unleash/index.md#output) carries a `schema_version`. This is what changes it:

| Change to the report | `schema_version` |
|---|---|
| A field is removed or renamed | Goes up |
| An existing value of a field such as `type` or `status` is removed or renamed | Goes up |
| A field keeps its name but changes meaning | Goes up |
| A field is added | Stays the same |
| A new value is added, such as the `type` of a new mutator | Stays the same |

A script that reads the report should therefore ignore the fields it doesn't know, and accept a `type` or `status` it
has never seen.

From 1.0 on, `schema_version` goes up only in a major release. Before 1.0, a name in the report can change in a minor
release without a new `schema_version`; [Upgrading](upgrading.md) lists it.

The report holds only current names. When a name changes, the old one is not written beside the new one.

The keys inside the `config` object are the exception: they are the configuration keys the run read, so when a key is
[deprecated](#deprecation), `config` uses its new name from that release on, without a new `schema_version`.

The key names [`--ci-output`](usage/commands/unleash/index.md#ci-output) writes are stable too: new keys can be added,
but none is renamed or removed.

### Mutant IDs

The format of a [mutant ID](usage/commands/unleash/index.md#mutant-ids) is stable:
`path/file.go:Function:MUTATOR_TYPE#n`. So is the ID of a mutant, for the same code on the same version of Gremlins.

An ID can change when you upgrade:

- When a mutator is renamed, all of its IDs change with it. The old IDs still work with
  [`--mutant`](usage/commands/unleash/index.md#mutant) until the next major release.
- When a mutator learns a new mutation, or stops reporting one that can't compile, `#n` can shift, because it counts
  the mutants of that type in the function. The old ID can then select a different mutant.

If you store IDs, list them again after an upgrade.

## Deprecation

A flag, a configuration key or a variable is deprecated in a minor release and removed in the next major one. Until
then the old name works as input, and a run that uses it prints a warning naming the replacement. See [Deprecated
names](upgrading.md#deprecated-names) for the current list.

Renaming a mutator also changes its `type` in the JSON report, so from 1.0 on a mutator gets a new name only in a major
release. Its old name then works as input until the major release after that.

## What can change in any release

- The console output, including the wording of logs, warnings and errors. Read the JSON report instead.
- The [progress line](usage/commands/unleash/progress.md).
- How long a run takes, and the times it reports.
- Which mutants a mutator finds. A release can find more of them, or stop reporting ones that can't compile, so your
  scores can move and a threshold that passed can fail. [Upgrading](upgrading.md) lists the changes that do this.
