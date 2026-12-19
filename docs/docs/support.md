# Go and platform support

## Go toolchains

Building this version of Gremlins from source, including with `go install`, requires Go 1.27.0 or later.
The [`go.mod` directive](https://github.com/go-gremlins/gremlins/blob/main/go.mod) sets this minimum, and
CI uses it to select the toolchain for testing Gremlins itself.

A pre-built Gremlins binary still needs `go` on the PATH to list and test packages in your module. Use a
toolchain that meets your module's `go` directive. For the same coverage as Gremlins CI, use the release's
build toolchain if it also supports your module. A module can declare an older Go language version
without using an older toolchain. For example, the end-to-end test fixtures declare Go 1.21, but CI
runs them with the same toolchain it uses for Gremlins itself. Gremlins CI does not test separate Go
toolchain versions.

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

For installation options on each platform, see [Install](install.md). When reporting a platform-specific
bug, include the Gremlins version, `go version`, and the output of `go env GOOS GOARCH`.
