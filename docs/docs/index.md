![Gremlins mascotte](assets/images/gremlins_mascotte.png){ align=right }

# Welcome to Gremlins

Gremlins is a mutation testing tool for Go. It makes small changes to your code, runs your tests against each one, and
reports the changes no test noticed. Use it on tests you write yourself, on tests a coding agent writes for you, and as a
quality gate in CI.

On large modules, [`--test-selection`](usage/commands/unleash/index.md#test-selection) runs only the tests that reach
each mutant, and [`--diff`](usage/commands/unleash/index.md#diff) limits a run to the code a change touched.

![](assets/images/gremlins-term.webp)

## Use it with your coding agent

The Gremlins plugin lets Claude Code, Codex, Antigravity CLI and Cursor run Gremlins on a change, write a test for
each mutant that survived, and prove each test by rerunning that mutant. It needs Gremlins 0.9.0 or later.

```text
# Claude Code
/plugin marketplace add go-gremlins/gremlins-agent-plugin
/plugin install gremlins@gremlins

# Codex: then install Gremlins from the Plugins directory
codex plugin marketplace add go-gremlins/gremlins-agent-plugin

# Antigravity CLI
agy plugin install https://github.com/go-gremlins/gremlins-agent-plugin
```

In Cursor, add `https://github.com/go-gremlins/gremlins-agent-plugin` from **Customize**, **Plugins**,
**From GitHub Repository**. [Using Gremlins with coding agents](usage/agents.md)
covers updates and what the plugin does, and the source is in
[go-gremlins/gremlins-agent-plugin](https://github.com/go-gremlins/gremlins-agent-plugin).

[//]: # (@formatter:off)
!!! warning
    Gremlins is still in its 0.x.x release, which, as per SemVer, doesn't guarantee backward compatibility. What this 
    means for Gremlins is that configuration flags and/or configuration files can change among minor releases. This may
    be important if you use Gremlins in automated builds, for example in _continuous integration_ pipelines.

    Also, while in 0.x.x releases, only the current minor release will be maintained; if we are in v0.2.0, no patch
    releases will be provided for the v0.1.0 line.
    Once Gremlins will reach it's 1.x.x release, it will start to be backward compatible, and we'll decide how many
    releases to maintain at the same time (ex. up to two minors before, as Go itself does).

[//]: # (@formatter:on)

## What is Mutation Testing

Code coverage is unreliable as a measure of test quality. It is too easy to have tests that exercise a piece of code but
don't test anything at all. Mutation testing works by mutating the code exercised by the tests and verifying if the
mutation is caught by the test suite. Imagine gremlins going into your code and messing around: will your test suit
catch their damage?

## Why it matters when agents write the tests

Coding agents write tests quickly, and the tests they write compile, pass and push coverage up. None of that shows
whether a test would fail if the code were wrong. When the same agent writes the code and its tests, the tests often
check what the code does, mistakes included, so a green suite can hide exactly the bugs you hoped it would catch.

Mutation testing answers that question. Gremlins turns a `>` into `>=`, a `+` into `-`, a `continue` into a
`break`, and runs the tests again. If they still pass, the mutant LIVED: no test pins that behaviour. The result doesn't
depend on how convincing the tests look or how closely someone reviewed them, and Gremlins uses no model and no network.

For an agent, each surviving mutant is a concrete task. It comes with its file, line and change, and the
[JSON report](usage/commands/unleash/index.md#output) adds the function, the line before and after, and the tests that
reached it without failing. The agent writes a test, then reruns that one mutant by its ID with
[`--mutant`](usage/commands/unleash/index.md#mutant) to check it's KILLED now, without running the whole module again.
[`--diff`](usage/commands/unleash/index.md#diff) keeps a run to what the change touched, and the
[exit codes](usage/commands/unleash/index.md#exit-codes) tell a pass apart from a run that tested nothing.
The [Gremlins plugin](https://github.com/go-gremlins/gremlins-agent-plugin) runs this loop for you in Claude Code,
Codex, Antigravity CLI and Cursor; [Using Gremlins with coding agents](usage/agents.md) explains it step by step.

## Features

- Tests only the mutants your tests reach, and with `--test-selection` runs only the tests that reach each one
- Limits a run to the code a change or a pull request touched, with `--diff`
- Eleven [mutation types](usage/mutations/index.md), nine of them on by default
- Gives each mutant a stable ID, so a single mutant can be rerun with `--mutant`
- Writes a JSON report with what's needed to fix a surviving mutant
- A plugin for Claude Code, Codex, Antigravity CLI and Cursor that finds the surviving mutants of a change and
  writes the tests that kill them
- Works as a quality gate in CI, with thresholds and documented exit codes
- YAML configuration, with flags to override it
