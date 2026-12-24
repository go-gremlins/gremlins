# Workers

Gremlins works in parallel mode. It uses some sensible defaults, but it may be necessary to tweak them in your specific
use case. Finding the correct settings mandates a little trial and error, and we are still learning how to get the most
of it.

The first setting you should be aware of is the number of _workers_ (`--workers`). By default, Gremlins uses the number
of available CPU cores. This value is correct most of the time, but if you notice an excessive number of mutations going
into `TIMED OUT`, you may try to decrease this value.

If you decrease this value, you may also try to increase the number of CPU cores available to each test
run (`--test-cpu`). This is equivalent to the `-cpu` flag of the Go test tool, but for each mutation test. Gremlins
doesn't enforce this by default.

A rule of thumb may be setting it so that the sum of _workers_ and _test CPU_ is equal to the total number of cores
of the machine.

The symptom of a run excessively stressed is the number of mutants going into `TIMED OUT`. You should tweak the two
values above until your runs stabilize on a low and constant number of `TIMED OUT` mutants. To understand what could be
your correct value, you can run Gremlins with a single worker and see the results.

With `--retry-timed-out`, Gremlins runs each timed-out mutant once more,
alone, after the others are done, so a mutant that timed out only because the
machine was busy gets a real verdict. The ones still timed out after that
timed out twice.

## Tests that write into the module

Every worker runs its mutant's tests in the module itself, so two workers can run the same test at the same time.
Before testing any mutant, Gremlins checks whether running the tests changed any file or directory in the module. If
they did, for example a test that creates a file in its package directory rather than in `t.TempDir()`, Gremlins logs
what changed and runs one mutant at a time, so that those tests cannot collide. An update to an existing
`go.sum` or `go.work.sum` doesn't count, because the `go` command makes it itself, under a lock. When that command
creates one of them, its directory changes too, so that run still tests one mutant at a time.

The check watches only the tests Gremlins runs before the mutants: the coverage run and, unless `--test-selection=false`,
the tests it maps. With [`--coverage-profile`](index.md#coverage-profile) the coverage run is skipped, so unless tests are
mapped the check sees no change and the workers stay parallel. If your tests write into the module, pass
`--workers 1` alongside `--coverage-profile`. With [`--schemata`](schemata.md#no-coverage-run) the test map can replace
the coverage run, and the check then watches the tests that run with no mutant instead.

## Tests that read their own source

Gremlins never changes a file on disk: it lays each mutated file over the original with `go test -overlay`, which
applies to the build only. A test that reads a `.go` file of the module while it runs sees the original code, not the
mutant.

## Timeout coefficient

Another setting you may want to tweak is the _timeout coefficient_. This is the multiplier applied to the time a
mutant's package took to run its tests in the coverage run, to get the timeout of the mutant's tests (see
[Timeout coefficient](index.md#timeout-coefficient)). The default value should be ok, but if you see too much tests
timing out, then you may try to play a little with this value. Don't increase it too much though, or the run might
become excessively slow. It defaults to 5.

If your test suite takes a lot of time to run, you may want to tweak this setting to _decrease_ the coefficient.

## Integration mode

_Integration mode_ is quite heavy on the CPU in parallel mode. For this reason, Gremlins halves the values for workers
and _test CPU_ if it is running in _integration mode_. So, if you set, for example, 4 workers, it will run effectively
with 2. And same goes for _test CPU_.
