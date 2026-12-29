# Contributing to Gremlins

First, thanks for you wanting to contribute, the Gremlins project welcomes contributors!

## What can I contribute?

### Report bugs

Bug reports are always welcome. Before submitting one, please verify that a similar bug hasn't been already reported. If
it already exists, consider to comment there instead of opening a new one.

#### To submit a good bug report

Use the appropriate template to submit bugs.

- Use a clear and descriptive title.
- Describe each step to reproduce using as much detail as you can.
- Describe the behaviour you observed after following the steps.
- Explain why it is different from the behaviour you would expect.

### Suggest enhancements

Before making a feature request/enhancement request, please verify that there isn't already a request for the same or
very similar feature. If a similar enhancement request already exists, you can expand on it via comments.
There is a specific issue type for feature requests.

### Send pull requests

Pull request are welcome, but it's not guaranteed they will be accepted. We are quite strict on code quality, style and
code metrics, bear with us if we ask you to make changes before accepting your PR.

## Becoming a contributor

Gremlins is fully developed on GitHub and the best way to contribute is by forking the repository and, once you complete
your work, opening a _pull request_.

### Before contributing

All contributions are welcome, but, before submitting any significant change, it is better to coordinate with the
Gremlins' team before starting the work. It is a good idea to start at
the [issue tracker](https://github.com/go-gremlins/gremlins/issues) and file a new issue or claim an existing one.

### Open an issue

Apart from trivial changes, every contribution to the Gremlins should be linked to an issue. Feel free to propose a
change and expose your plans, so that everyone can contribute in its validation, and the chances of your _pull request_
being accepted will increase.

### Submit a contribution

Gremlins is released with semantic versioning and
follows [GitHub flow](https://docs.github.com/en/get-started/quickstart/github-flow), with the only difference that we
open release branches when there is a _fix version_ to release.

When you open a _pull request_, a series of automatic checks kicks off: the linter, the test suite on Linux, macOS and
Windows, CodeQL, and Gremlins run on its own code. A pull request is merged only when they pass.

At this point, a member of the Gremlins team will review your code, possibly will
discuss with you to understand it better, maybe ask for some changes and so on. Please expect that this process will be
more thorough if you are a first time contributor: we need to know each other.

Feel free to make more than one commit in your _pull request_, but bear in mind that once it has been properly reviewed
and accepted, all the commits will be squashed into one before merging. This way we can maintain a linear commit
history.

Before a release, the code base will be frozen and no _pull request_ will be accepted until the release is done, with
the only exception of bug fixes. If you send a _pull request_ during a code freeze, you will have to wait a little more
before seeing it merged.

### What a pull request needs

- **Go style.** Code follows [Effective Go](https://go.dev/doc/effective_go) and
  the [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments). It is formatted with `gofmt`, and imports are
  grouped with `make goimports`.
- **A clean lint.** `make lint` passes: [golangci-lint](https://golangci-lint.run) with the repository's
  [`.golangci.yml`](https://github.com/go-gremlins/gremlins/blob/main/.golangci.yml), with no new `//nolint` unless the
  comment next to it says why.
- **Tests.** Every change comes with tests: a bug fix with a test that fails without it, a feature with tests for its
  behaviour. `make test` (the whole suite, with the race detector) passes. Fixtures go in `testdata/` directories.
- **Docs.** A change to a flag, a config key, the report, an exit code or anything else users see updates the docs in
  `docs/docs` in the same pull request.
- **One topic.** A pull request does one thing. Unrelated fixes go in their own.

`make all` runs the lint, the tests and the build in one go.

### Adding a mutator

A mutant must behave the same whether it runs in a build of its own or in the one build
of [`--schemata`](https://gremlins.dev/latest/usage/commands/unleash/schemata/). A new type in `mutator.Types` brings:

1. **The plain mutant**: what `Apply` writes, which the per-mutant runner tests. A mutator that swaps one operator is an
   entry in `internal/engine/mappings.go`. One that changes a statement is a case in `StatementMutations`, in
   `internal/engine/statements.go`: it lists the edits to the statement's source, and both runners make the mutant from
   that list. If the edits can leave a variable or an import unused, give `Fallback` edits that do the same and always
   compile.
2. **Its schemata form**, in `internal/schemata`: code that does what the source does, or what the plain mutant does
   when the mutant is switched on. Where the mutant takes effect, the form calls the generated `Reached`, which is how
   Gremlins tells a mutant that lived from one no test ran; the helpers do it themselves. A site the form can't handle
   is refused with `ErrUnsupported`, and its mutant runs on the per-mutant runner. If the mutator has no form at all,
   add it to `perMutantOnly` in `internal/schemata/mutators_test.go` with the reason, and skip the next step. The
   Schemata column of the table in `docs/docs/usage/mutations/index.md` says which of the two it is, and a test holds it
   to that list.
3. **A fixture**: a module in `internal/schemata/testdata/<name>/` with `go.mod`, the package in `<name>_go`, and a
   `TestPrint` in `<name>_test_go` that prints what each function returns for chosen values. Add it to `fixtures` in
   `mutators_test.go` with the mutators it covers, or add functions to a fixture that is there.

`TestEveryMutatorHasAFixture` fails for a type with neither a fixture nor a reason. There is no other test to write:
`TestSchemaMatchesPlain` runs the fixture's `TestPrint` under every mutant in both builds and compares the output, and
`FuzzSchemaMatchesPlain` calls its functions with random values. Without `-fuzz`, only Linux runs that target's seeds,
because they take minutes on Windows. For those to work:

- Functions take their operands as parameters: numbers, strings, booleans, and slices, arrays, maps, structs, pointers and
  parameterless functions of them. A `func() int` parameter prints its name when it is called, so the output shows the
  order of evaluation. At least one function with a mutant of the new type needs such parameters.
- `TestPrint` calls each function with values that make every mutant print something else than the original. A mutant that
  can't, because it changes nothing, goes in the fixture's `silent` list.
- Functions keep no state between calls, and end under every mutant. A loop that a mutant could run forever needs a second
  condition.

### If the fuzz job fails

The [Fuzz workflow](https://github.com/go-gremlins/gremlins/actions/workflows/fuzz.yml) runs each fuzz target for 20
minutes twice a week. When a target finds an input that fails it, the job uploads the input as an artifact named
`fuzz-<Target>` and opens an issue, `Fuzz: <Target> found a failing input`, or comments on it if it is already open.

1. Download the input into the package's corpus and reproduce it:

   ```shell
   gh run download <run-id> -n fuzz-FuzzSchemaTypeChecks -D internal/schemata/testdata/fuzz/
   go test -run 'FuzzSchemaTypeChecks/<file>' ./internal/schemata/
   ```

2. Decide what is wrong: the code, or the target's own check. A target can expect something that doesn't hold.
3. Fix it with the input committed under `testdata/fuzz/<Target>/` in the same pull request. `go test` runs every file
   there, so the input fails before the fix and guards against the bug coming back after it. When the target's check was
   wrong, fix the check and commit the input anyway.
4. Shrink the input by hand to the smallest case that still fails, and put that case in the issue.

An input of `FuzzSchemaMatchesPlain` starts with the hash of the function it calls, so it keeps its meaning until that
function is renamed. The failure names the function and its values: add the call to the fixture's `TestPrint` too.

To fuzz a target locally, run `go test -run '^$' -fuzz '^FuzzX$' -fuzztime 1m ./internal/engine/`.

### Commit messages

Commit messages, and the titles of pull requests, follow [Conventional Commits](https://www.conventionalcommits.org).
Here is an example:

```
fix(engine): stop a mutant's tests when its build is killed

Expand on what and how it is done, possibly spanning multiple lines and
being descriptive.

Fixes #123
```

#### First line

The first line is `type(scope): summary`. The type is one of `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`,
`ci` or `chore`; the scope, which is optional, is the package or area affected (`engine`, `report`, `unleash`, ...).
The summary is short and written as if it answered the question "This commit changes Gremlins to ...". A breaking
change adds `!` after the scope: `feat(unleash)!: ...`.

The first line is separated from the rest by a blank line. Pull requests are squashed when merged, and the pull
request's title becomes the first line of the commit, so the title follows the same format.

#### Message body

The message body expands on the first line, adding details in a descriptive way. Try to use correct grammar and
punctuation, and don't use Markdown, HTML or other markup languages.

#### Reference

If the commit is related to an issue (most of the time it does), you can add a reference in the
format `KEYWORD #ISSUE_NUMBER`. This
helps [GitHub link](https://docs.github.com/en/issues/tracking-your-work-with-issues/linking-a-pull-request-to-an-issue#linking-a-pull-request-to-an-issue-using-a-keyword)
the commit to the appropriate issue and update its status.

The recognized keywords are:

- close
- closes
- closed
- fix
- fixes
- fixed
- resolve
- resolves
- resolved

Sometimes the team members as well forget to respect all of these rules, but we do our best to be consistent. If you
forget or make mistakes, we will help during the review process.