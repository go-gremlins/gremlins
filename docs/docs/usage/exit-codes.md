# Exit codes

Every exit code Gremlins uses. Scripts and agents can rely on them: a code keeps its meaning across releases.

| Code | Meaning                                                                                                   |
|------|-----------------------------------------------------------------------------------------------------------|
| 0    | The run passed. With [`--mutant`](commands/unleash/index.md#mutant), every selected mutant was KILLED.     |
| 1    | Gremlins could not run: an invalid flag or configuration, no Go module, a coverage run that failed, or a `--mutant` ID that matches no mutant or several. |
| 10   | Test efficacy is below [`--threshold-efficacy`](commands/unleash/index.md#threshold-efficacy).            |
| 11   | Mutant coverage is below [`--threshold-mcover`](commands/unleash/index.md#threshold-mutant-coverage).      |
| 12   | A mutant ended in a status listed in [`--fail-on`](commands/unleash/index.md#fail-on).                     |
| 13   | `--mutant`: a selected mutant LIVED.                                                                      |
| 14   | `--mutant`: a selected mutant is NOT COVERED.                                                             |
| 15   | `--mutant`: a selected mutant TIMED OUT.                                                                  |
| 16   | `--mutant`: a selected mutant is NOT VIABLE.                                                              |
| 17   | `--mutant`: a selected mutant ERRORED.                                                                    |
| 18   | `--mutant`: a selected mutant was SKIPPED.                                                                |

When `--mutant` selects several mutants that end differently, the code is that of the most urgent status, in this
order: ERRORED (17), TIMED OUT (15), NOT VIABLE (16), SKIPPED (18), NOT COVERED (14), LIVED (13). A mutant with no
verdict comes before one that needs a test.
