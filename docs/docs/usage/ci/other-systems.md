---
title: Other CI systems and Git hooks
---

# Other CI systems and Git hooks

Use one POSIX script to run Gremlins across CI systems and local pre-push hooks. Examples assume Go 1.27, `git`, full history, and module root execution.

## Shared script

Save `ci/gremlins.sh` and run `sh ci/gremlins.sh main` with your target base branch.

```sh
#!/bin/sh
set -eu

base="$1"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

git fetch origin "+refs/heads/$base:refs/remotes/origin/$base"
GOBIN="$tmp" go install github.com/go-gremlins/gremlins/cmd/gremlins@v{{ release.full_version }}
"$tmp/gremlins" unleash --diff "origin/$base" --threshold-efficacy 80 -o gremlins.json
```

The `trap` removes the temporary `GOBIN` directory while preserving the exit status. [`--diff`](../commands/unleash/index.md#diff) scopes mutations to changes from the fetched `origin` base ref. [`--threshold-efficacy`](../commands/unleash/index.md#threshold-efficacy) uses `80` as an example threshold that exits non-zero to fail the job when unmet, alongside [`--fail-on`](../commands/unleash/index.md#fail-on) options. [`-o`](../commands/unleash/index.md#output) writes `gremlins.json` for artifact retention.

## GitLab CI

Add a merge request job to `.gitlab-ci.yml` with full history and artifact retention on failure.

```yaml
gremlins:
  image: golang:1.27
  variables:
    GIT_DEPTH: '0'
  rules:
    - if: '$CI_PIPELINE_SOURCE == "merge_request_event"'
  script:
    - sh ci/gremlins.sh "$CI_MERGE_REQUEST_TARGET_BRANCH_NAME"
  artifacts:
    when: always
    paths:
      - gremlins.json
```

## Buildkite

Add a PR step to `.buildkite/pipeline.yml` with `$$` escaping so the base branch expands at runtime.

```yaml
steps:
  - label: gremlins
    if: build.pull_request.id != null
    command: sh ci/gremlins.sh "$$BUILDKITE_PULL_REQUEST_BASE_BRANCH"
    artifact_paths:
      - gremlins.json
```

## CircleCI

Add `.circleci/config.yml` for GitHub OAuth projects using `CIRCLE_PULL_REQUEST` and assuming `main` as target. Non-PR runs halt cleanly, and `store_artifacts` retains `gremlins.json` even on failure.

```yaml
version: 2.1
jobs:
  gremlins:
    docker:
      - image: cimg/go:1.27
    steps:
      - checkout
      - run: '[ -n "${CIRCLE_PULL_REQUEST:-}" ] || circleci-agent step halt'
      - run: sh ci/gremlins.sh main
      - store_artifacts:
          path: gremlins.json
workflows:
  gremlins:
    jobs:
      - gremlins
```

## pre-commit

Add a local pre-push hook targeting `main` to `.pre-commit-config.yaml`, then run `pre-commit install --hook-type pre-push`.

```yaml
repos:
  - repo: local
    hooks:
      - id: gremlins
        name: gremlins
        entry: sh ci/gremlins.sh main
        language: system
        stages: [pre-push]
        pass_filenames: false
        always_run: true
```

## Lefthook

Add a pre-push hook targeting `main` to `lefthook.yml`, then run `lefthook install`.

```yaml
pre-push:
  commands:
    gremlins:
      run: sh ci/gremlins.sh main
```
