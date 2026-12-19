# Install

Gremlins can be installed via pre-compiled binaries or from source.

## Pre compiled binaries

### :material-linux: Linux

We don't have public repositories yet. To install, you have to download the package appropriate to your architecture/OS
and install it "manually".

=== ":material-debian: deb"

    Download a `.deb` file appropriate for your ARCH from
    the [release page](https://github.com/go-gremlins/gremlins/releases/latest), then install with:

    ```sh
    dpkg -i gremlins_{{ release.full_version }}_linux_amd64.deb
    ```

=== ":material-redhat: rpm"

    Download a `.rpm` file appropriate for your ARCH from
    the [release page](https://github.com/go-gremlins/gremlins/releases/latest), then install with:

    ```sh
    rpm -i gremlins_{{ release.full_version }}_linux_amd64.rpm
    ```

=== ":material-linux: apk"

    Download an `.apk` file appropriate for your ARCH from the
    [release page](https://github.com/go-gremlins/gremlins/releases/latest),
    then install with:

    ```sh
    apk add --allow-untrusted \
      gremlins_{{ release.full_version }}_linux_amd64.apk
    ```

    The package isn't signed, hence `--allow-untrusted`.

=== ":material-arch: Arch Linux"

    Download a `.pkg.tar.zst` file appropriate for your ARCH from the
    [release page](https://github.com/go-gremlins/gremlins/releases/latest),
    then install with:

    ```sh
    pacman -U gremlins_{{ release.full_version }}_linux_amd64.pkg.tar.zst
    ```

### :material-apple: MacOS

On macOS and Linux, you can use [Homebrew](https://brew.sh/). Gremlins is distributed as a _cask_ from its own
_tap_:

```sh
brew tap go-gremlins/tap #(1)
brew trust go-gremlins/tap #(2)
brew install --cask go-gremlins/tap/gremlins
```

1. Doing this, your tap will refer directly to the Gremlins' _tap_ on GitHub. You can delete the _tap_ by
   "untapping" it:
   ```sh
   brew untap go-gremlins/tap
   ```
2. Homebrew asks you to trust a third-party tap before it installs from it.

If you installed the older Gremlins _formula_ (`brew install gremlins`), it no longer receives updates. Switch to the cask:

```sh
brew uninstall gremlins
brew trust go-gremlins/tap
brew install --cask go-gremlins/tap/gremlins
```

### :material-microsoft-windows: Windows

=== ":material-microsoft-windows: winget"

    Install with [winget](https://learn.microsoft.com/windows/package-manager/winget/):

    ```sh
    winget install GoGremlins.Gremlins
    ```

=== ":material-bucket: Scoop"

    Install with [Scoop](https://scoop.sh/) from the Gremlins bucket:

    ```sh
    scoop bucket add go-gremlins https://github.com/go-gremlins/scoop-bucket
    scoop install gremlins
    ```

=== ":material-folder-zip: zip"

    Download the zip archive for your architecture from
    the [release page](https://github.com/go-gremlins/gremlins/releases/latest),
    extract it and copy the `.exe` file somewhere in your execution `PATH`.

### :material-tools: mise

With [mise](https://mise.jdx.dev/), you can install Gremlins straight from the
release page:

```sh
mise use github:go-gremlins/gremlins@{{ release.full_version }}
```

### :material-docker: Docker

You can also run Gremlins using the official Docker image:

```shell
docker run --rm -v $(pwd):/app -w /app gogremlins/gremlins gremlins unleash .
```

### :material-bash: Manual install

Alternatively, you can download the binary for your OS/ARCH, _untar_ it.

For example, on GNU/Linux it could be:

```shell
tar -xvf gremlins_{{ release.full_version }}_linux_amd64.tar.gz
```

then copy it somewhere in `PATH`:

```shell
sudo cp gremlins_{{ release.full_version }}_linux_amd64/gremlins /usr/bin
```

### :material-shield-check: Verify the download

Each release is signed by the workflow that built it, with [cosign](https://docs.sigstore.dev/cosign/) keyless
signing, and carries a build provenance attestation. To check an archive you downloaded, first verify the checksum
file's signature, then the archive against the checksums:

```shell
cosign verify-blob \
  --certificate-identity 'https://github.com/go-gremlins/gremlins/.github/workflows/release.yml@refs/tags/v{{ release.full_version }}' \
  --certificate-oidc-issuer 'https://token.actions.githubusercontent.com' \
  --bundle checksums.txt.sigstore.json checksums.txt
sha256sum --check --ignore-missing checksums.txt
```

Or, with the GitHub CLI, check that the archive was built by the release workflow from this repository:

```shell
gh attestation verify gremlins_{{ release.full_version }}_linux_amd64.tar.gz --repo go-gremlins/gremlins
```

The attestation is also attached to the release as `provenance.intoto.jsonl`. Pass it with `--bundle` to check without
asking GitHub's API.

Each archive also has a software bill of materials (SBOM) next to it on the release page, named after the archive with
`.sbom.json` appended. It's an [SPDX](https://spdx.dev/) file that lists the Go modules the binary was built with, and
`checksums.txt` covers it as well. To check those modules for known vulnerabilities, pass it to a scanner such as
[Grype](https://github.com/anchore/grype):

```shell
grype sbom:gremlins_{{ release.full_version }}_linux_amd64.tar.gz.sbom.json
```

The Docker images are signed the same way:

```shell
cosign verify docker.io/gogremlins/gremlins:{{ release.full_version }} \
  --certificate-identity 'https://github.com/go-gremlins/gremlins/.github/workflows/release.yml@refs/tags/v{{ release.full_version }}' \
  --certificate-oidc-issuer 'https://token.actions.githubusercontent.com'
```

## From source

### :fontawesome-brands-golang: Go install

Gremlins can be installed with the Go install command. Only the [Go compiler](https://go.dev) is needed.

```sh
go install github.com/go-gremlins/gremlins/cmd/gremlins@v{{ release.full_version }}
```

### As a tool dependency

To use the same Gremlins version locally and in CI, add it as a tool dependency from the root of your Go module:

```sh
go get -tool github.com/go-gremlins/gremlins/cmd/gremlins@v{{ release.full_version }}
go tool gremlins unleash
```

The `tool` directive records the command in `go.mod`, which also pins the module version. Commit `go.mod` and
`go.sum` so other contributors use that version. This can add Gremlins' dependencies to both files; unlike
`go install ...@version`, it changes your module's dependency graph.

Go builds Gremlins with the module's Go toolchain on the first run, then reuses the cached build. Use
`go list -m github.com/go-gremlins/gremlins` to check the pinned version, since a source build can report `dev`.
The [coding-agent plugin](usage/agents.md#the-plugin) still needs a `gremlins` executable on your `PATH`; this
method doesn't install one there.

### :material-ninja: Ninja style

To build Gremlins you need the [Go compiler](https://go.dev), `make` and [golangci-lint](https://golangci-lint.run) for
linting. You can clone download the source tarball from
the [release page](https://github.com/go-gremlins/gremlins/releases/latest), then:

```sh
tar -xvf gremlins-{{ release.full_version }}.tar.gz
```

Ad then:

```sh
cd gremlins-{{ release.full_version }}
```

```sh
make
```

At this point, you can move the generated binary executable to a location of your choice.

## Coding agents

To let Claude Code, Codex, Antigravity CLI or Cursor run Gremlins and write the tests it asks for, install the
Gremlins plugin as well: see [Using Gremlins with coding agents](usage/agents.md).
