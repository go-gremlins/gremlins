# Report viewer

`mutation-test-elements.js` is the report viewer of
[mutation-testing-elements](https://github.com/stryker-mutator/mutation-testing-elements), by the Stryker Mutator team,
under the Apache License 2.0 in [LICENSE](LICENSE). It bundles other projects, whose notices are in
[THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES). Gremlins puts it, unmodified, in every HTML report, so that a report opens
with no network. The license and the notices go with it, in a comment of the page and in the release archives.

`package.json` names the version of the `mutation-testing-elements` npm package, and `package-lock.json` its hash.
Dependabot opens a pull request for a new version, and CI fails there until the copy is updated too: run `make viewer`,
which needs npm, and commit the result.

Then bring `THIRD_PARTY_NOTICES` up to date: the package names no bundled project, so go by the `devDependencies` in its
`package.json` and by the imports and comments in `packages/elements/src` at that version's tag.
