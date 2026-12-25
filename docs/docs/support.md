# Go and platform support

## Go versions

| What | Supported Go releases |
| --- | --- |
| Building Gremlins from source, including with `go install` | The newest: Go 1.27 for this version |
| The toolchain that tests your module | The last two: Go 1.27 and 1.26 for this version |

This follows the [Go release policy](https://go.dev/doc/devel/release#policy), which supports each major Go release
until there are two newer ones. When a new Go release comes out, a following Gremlins release moves to it and drops the
oldest one.

**Building.** The [`go.mod` directive](https://github.com/go-gremlins/gremlins/blob/main/go.mod) sets the minimum, Go
1.27.0. The release binaries are built with it too.

**Your module.** A Gremlins binary needs `go` on the PATH to list, build and test the packages in your module. That can
be either of the two supported releases, whatever Go release built Gremlins. The `go` line in your module's `go.mod` can
name an older release, as long as the toolchain you run is a supported one.

If your module's `go` line is newer than the release Gremlins was built with, upgrade Gremlins: an older one can't
type-check the module, so it generates mutants that don't compile.

An older toolchain may work, but CI doesn't test it. If you hit a problem with one, check that it also happens on a
supported release before you report it.

CI tests both releases. The test workflow runs the whole suite with the newest one on every OS in the table below. A
separate job on Linux runs the end-to-end tests with a Gremlins built by the newest release and fixture modules tested
by the previous one.

## Release binaries and CI

The [release build matrix](https://github.com/go-gremlins/gremlins/blob/main/.goreleaser.yaml) builds the
following CLI binaries. The [CI test workflow](https://github.com/go-gremlins/gremlins/blob/main/.github/workflows/ci.yml)
runs `make cover` (the Go tests with the race detector and coverage) on one runner per OS. A release
binary for another architecture does not mean that CI runs the test suite on that architecture.

| OS | Release binaries (Go architecture names) | CI test runner |
| --- | --- | --- |
| Linux | `386`, `amd64`, `arm64` | `ubuntu-latest` (`amd64`) |
| macOS | `amd64`, `arm64` | `macOS-latest` (`arm64`) |
| Windows | `386`, `amd64`, `arm64` | `windows-latest` (`amd64`) |

See GitHub's [hosted runner reference](https://docs.github.com/en/actions/reference/runners/github-hosted-runners)
for the architecture behind each runner label.

### Coverage gaps

- The [self-mutation workflow](https://github.com/go-gremlins/gremlins/blob/main/.github/workflows/gremlins.yml)
  builds Gremlins and runs it against its own source only on Linux. It does not run on macOS or Windows.
- The test workflow installs `jj` for the Jujutsu integration test on Linux only. That test skips when
  `jj` is not available.
- On Windows, tests requiring Unix process signals, Unix file permissions, or symlink privileges do not
  provide the same coverage as on Unix. Windows-specific tests still run in the Windows job.

### What Windows doesn't have

Gremlins on Windows finds and tests the same mutants, apart from these differences:

- [`--test-memory-limit`](usage/commands/unleash/index.md#test-memory-limit) is accepted but not enforced. The run says
  so once.
- The [live progress view](usage/commands/unleash/progress.md) is off, because nobody has verified it on a Windows
  console. The plain progress line prints instead.
- A test process that something else ends, such as the system when memory runs out, looks like a failed test, so its
  mutant can be reported as `KILLED`. On Linux and macOS it is `ERRORED`, because the tests reached no verdict.
- There is no system-wide [configuration file](usage/configuration.md#location): `/etc/gremlins` is read only on other
  systems.

For installation options on each platform, see [Install](install.md). When reporting a platform-specific
bug, include the Gremlins version, `go version`, and the output of `go env GOOS GOARCH`.
