# What stays stable

What scripts, CI jobs and tools can rely on when they use Gremlins, and what each kind of release can change.

Gremlins follows [semantic versioning](https://semver.org/). For everything listed under
[What Gremlins promises](#what-gremlins-promises), that means:

| Release | What it can do |
|---|---|
| Patch, such as 1.2.3 to 1.2.4 | Fix bugs. It adds nothing new and breaks nothing. |
| Minor, such as 1.2 to 1.3 | Add flags, configuration keys, exit codes, report fields and values, and deprecate names. It breaks nothing. |
| Major, such as 1.2 to 2.0 | Break things, and remove deprecated names. |

Before 1.0, a minor release can also break things, and [Upgrading](upgrading.md) lists each break under that release.

## What Gremlins promises

### Flags and configuration

The names and meaning of the [flags](usage/commands/unleash/index.md), [configuration keys](usage/configuration.md) and
`GREMLINS_*` variables, and their default values. The same goes for the
[`//nomutant` directive](usage/nomutant-directive.md) and the mutator names it takes.

New flags, keys and variables arrive in a minor release, never in a patch.

### Exit codes

Each of the [exit codes](usage/commands/unleash/index.md#exit-codes) keeps its meaning. A new code arrives in a minor
release, never in a patch. Treat a code you don't know as a failure.

### JSON report

The [JSON report](usage/commands/unleash/index.md#output) carries a `schema_version`. It works like a major version
number: it goes up only for a change that breaks the scripts that read the report. A new field or value comes with a
minor release of Gremlins, never with a patch, and doesn't change it.

| Change to the report | `schema_version` | Release, from 1.0 on |
|---|---|---|
| A field is removed or renamed | Goes up | Major |
| An existing value of a field such as `type` or `status` is removed or renamed | Goes up | Major |
| A field keeps its name but changes meaning | Goes up | Major |
| A field is added | Stays the same | Minor |
| A new value is added, such as the `type` of a new mutator | Stays the same | Minor |

A script that reads the report should therefore ignore the fields it doesn't know, and accept a `type` or `status` it
has never seen.

Before 1.0, a name in the report can change in a minor release without a new `schema_version`;
[Upgrading](upgrading.md) lists it.

The report holds only current names. When a name changes, the old one is not written beside the new one.

The keys inside the `config` object are the exception: they are the configuration keys the run read, so when a key is
[deprecated](#deprecation), `config` uses its new name from that release on, without a new `schema_version`.

The key names [`--ci-output`](usage/commands/unleash/index.md#ci-output) writes are stable too: a minor release can add
keys, but none is renamed or removed.

### Mutant IDs

The format of a [mutant ID](usage/commands/unleash/index.md#mutant-ids) is stable:
`path/file.go:Function:MUTATOR_TYPE#n`. So is the ID of a mutant, for the same code on the same version of Gremlins.

An ID can change when you upgrade:

- When a mutator is renamed, all of its IDs change with it. The old IDs still work with
  [`--mutant`](usage/commands/unleash/index.md#mutant) until the next major release.
- When a minor release teaches a mutator a new mutation, or a bug fix stops it reporting one, `#n` can shift, because it
  counts the mutants of that type in the function. The old ID can then select a different mutant.

If you store IDs, list them again after an upgrade.

## Deprecation

A flag, a configuration key or a variable is deprecated in a minor release and removed in the next major one. Until
then the old name works as input, and a run that uses it prints a warning naming the replacement. See [Deprecated
names](upgrading.md#deprecated-names) for the current list.

Renaming a mutator also changes its `type` in the JSON report, so from 1.0 on a mutator gets a new name only in a major
release. Its old name then works as input until the major release after that.

## What Gremlins doesn't promise

Any release, patches included, can change:

- The console output, including the wording of logs, warnings and errors. Read the JSON report instead.
- The [progress line](usage/commands/unleash/progress.md).
- How long a run takes, and the times it reports.
- Your scores, when a bug fix corrects which mutants are reported or how they are judged. For example, a patch can stop
  reporting mutants that can't compile.

Only a minor or major release makes Gremlins find more kinds of mutants, with a new mutator or a new mutation in an
existing one. That can lower your scores too.

Either way, a threshold that passed can fail after an upgrade. [Upgrading](upgrading.md) lists the changes that move
scores.
