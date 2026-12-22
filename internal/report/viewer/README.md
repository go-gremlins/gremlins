# Report viewer

`mutation-test-elements.js` is the report viewer of
[mutation-testing-elements](https://github.com/stryker-mutator/mutation-testing-elements), by the Stryker Mutator team,
under the Apache License 2.0 in [LICENSE](LICENSE). It bundles other projects, whose notices are in
[THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES). Gremlins puts it, unmodified, in every HTML report, so that a report opens
with no network. The license and the notices go with it, in a comment of the page and in the release archives.

| Package   | `mutation-testing-elements` on npm                                                                |
|-----------|---------------------------------------------------------------------------------------------------|
| Version   | 3.9.0                                                                                             |
| File      | `dist/mutation-test-elements.js`                                                                  |
| Integrity | `sha512-3G4GhBO8Wc/ZrqOJ5uT8AbM1h/ew9kfX0MIlpy59gWu/amMZyKH3TreKAOMwwXNibhZMOL7A3n5nFvhYWLdtYQ==` |

To update it, run `npm pack mutation-testing-elements@<version>`, check that the integrity it prints is the one npm
lists, copy the file and `LICENSE` from the package, and update the table. Then bring `THIRD_PARTY_NOTICES` up to date:
the package names no bundled project, so go by the `devDependencies` in its `package.json` and by the imports and
comments in `packages/elements/src` at that version's tag.
