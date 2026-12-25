<p align="center" style="text-align: center">
  <img alt="Gremlins mascotte" src="docs/docs/assets/images/gremlins_mascotte.png" />
  <h1 align="center" style="text-align: center">Gremlins</h1>
  <p align="center" style="text-align: center">A mutation testing tool for Go</p>
</p>

[![GitHub Workflow Status](https://img.shields.io/github/actions/workflow/status/go-gremlins/gremlins/ci.yml?logo=github)](https://github.com/go-gremlins/gremlins/actions/workflows/ci.yml)
[![Mutation testing badge](https://img.shields.io/endpoint?style=flat&url=https%3A%2F%2Fbadge-api.stryker-mutator.io%2Fgithub.com%2Fgo-gremlins%2Fgremlins%2Fmain)](https://dashboard.stryker-mutator.io/reports/github.com/go-gremlins/gremlins/main)
[![Codecov](https://img.shields.io/codecov/c/github/go-gremlins/gremlins?logo=codecov)](https://codecov.io/gh/go-gremlins/gremlins)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/go-gremlins/gremlins/badge)](https://scorecard.dev/viewer/?uri=github.com/go-gremlins/gremlins)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/18275/badge)](https://www.bestpractices.dev/projects/18275)
[![FOSSA Status](https://app.fossa.com/api/projects/git%2Bgithub.com%2Fgo-gremlins%2Fgremlins.svg?type=shield)](https://app.fossa.com/projects/git%2Bgithub.com%2Fgo-gremlins%2Fgremlins?ref=badge_shield)

Gremlins is a mutation testing tool for Go. It makes small changes to your code, runs your tests against each one, and
reports the changes no test noticed. Use it on tests you write yourself, on tests a coding agent writes for you, and as a
quality gate in CI. Each mutant runs only the tests that reach it, and `--diff` limits a run to the code a change
touched.

![](docs/docs/assets/images/gremlins-term.webp)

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
**From GitHub Repository**. [Using Gremlins with coding agents](https://gremlins.dev/latest/usage/agents/)
covers updates and what the plugin does, and the source is in
[go-gremlins/gremlins-agent-plugin](https://github.com/go-gremlins/gremlins-agent-plugin).

## Gremlins version

Gremlins is still in its 0.x.x release, which, as per SemVer, doesn't guarantee backward compatibility. What this
means for Gremlins is that configuration flags and/or configuration files can change among minor releases. This may
be important if you use Gremlins in automated builds, for example in _continuous integration_ pipelines.

Also, while in 0.x.x releases, only the current minor release will be maintained; if we are in v0.2.0, no patch
releases will be provided for the v0.1.0 line.
Once Gremlins will reach it's 1.x.x release, it will start to be backward compatible, and we'll decide how many
releases to maintain at the same time (ex. up to two minors before, as Go itself does).

## What is Mutation Testing

Code coverage is unreliable as a measure of test quality. It is too easy to have tests that exercise a piece of code but
don't test anything at all.

_Mutation testing_ works by mutating the code exercised by the tests and verifying if the mutation is caught by
the test suite. Imagine _gremlins_ going into your code and messing around: will your test suit catch their damage?

Here is a nice [intro to mutation testing](https://pedrorijo.com/blog/intro-mutation/).

## Why it matters when agents write the tests

Coding agents write tests quickly, and the tests they write compile, pass and push coverage up. None of that shows
whether a test would fail if the code were wrong. When the same agent writes the code and its tests, the tests often
check what the code does, mistakes included, so a green suite can hide exactly the bugs you hoped it would catch.

Mutation testing answers that question. Gremlins turns a `>` into `>=`, a `+` into `-`, a `continue` into a
`break`, and runs the tests again. If they still pass, the mutant LIVED: no test pins that behaviour. The result doesn't
depend on how convincing the tests look or how closely someone reviewed them, and Gremlins uses no model and no network.

For an agent, each surviving mutant is a concrete task. It comes with its file, line and change, and the
JSON report adds the function, the line before and after, and the tests that reached it without failing. The agent
writes a test, then reruns that one mutant by its ID with `--mutant` to check it's KILLED now, without running the
whole module again. `--diff` keeps a run to what the change touched, and the
[exit codes](https://gremlins.dev/latest/usage/commands/unleash/#exit-codes) tell a pass apart from a run that tested
nothing.
The [Gremlins plugin](https://github.com/go-gremlins/gremlins-agent-plugin) runs this loop for you in Claude Code,
Codex, Antigravity CLI and Cursor; [Using Gremlins with coding agents](https://gremlins.dev/latest/usage/agents/)
explains it step by step.

## How to use Gremlins

Please refer to the [documentation](https://gremlins.dev) for instructions on how to obtain, configure and use Gremlins.

### Quick start

This is just to get you started, do not forget to check the complete [documentation](https://gremlins.dev).

Download the pre-built binary for your OS/ARCH from
the [release page](https://github.com/go-gremlins/gremlins/releases/latest)
and put it somewhere in the `PATH`, then:

```shell
gremlins unleash
```

Gremlins will report each mutation as:

- `RUNNABLE`: In _dry-run_ mode, a mutation that can be tested.
- `NOT COVERED`: A mutation not covered by tests; it will not be tested.
- `KILLED`: The mutation has been caught by the test suite.
- `LIVED`: The mutation hasn't been caught by the test suite.
- `TIMED OUT`: The tests timed out while testing the mutation: the mutation actually made the tests fail, but not
  explicitly. The deadline covers building the tests too.
- `RUN TIMED OUT`: The tests started and ran past their timeout, as the test binary itself reported.
- `NOT VIABLE`: The mutation makes the build fail.
- `ERRORED`: The test command was stopped by a signal, so the tests reached no verdict.
- `FLAKY`: The tests killed the mutation once, but a rerun with `--confirm-kills` passed.
- `EQUIVALENT`: The mutation lived, but `--detect-equivalent` found that it compiles to the same code, so no test can
  kill it.
- `SKIPPED`: The mutation wasn't tested: it's outside `--diff`, suppressed with `//nomutant`, or the run was
  interrupted first.

## What inspired Gremlins

Mutation testing exists since the early days of computer science, so loads of papers and articles do exists. Gremlins is
inspired from those.

Among the existing mutation testing tools, Gremlins is inspired especially by [PITest](https://pitest.org/).

### Other Mutation Testing tools for Go

There is not much around, except from:

- [go-mutesting](https://github.com/avito-tech/go-mutesting#list-of-mutators)

## Contributing

See [contributing](docs/CONTRIBUTING.md).

## License

Gremlins is licensed under the [Apache 2.0 License](LICENSE).
The Gremlins documentation is licensed
under [CC BY-SA 4.0](http://creativecommons.org/licenses/by-sa/4.0/?ref=chooser-v1).
