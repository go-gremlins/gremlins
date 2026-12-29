This file provides guidance to Claude Code (claude.ai/code) when
working with code in this repository.

## Project Overview

Gremlins is a mutation testing tool for Go that validates test
effectiveness by introducing mutations to source code and verifying if
tests catch them. It works best on small to medium-sized Go modules
(microservices).

## Essential Commands

### Build & Test

```bash
# Build the binary
make build                    # Creates dist/bin/gremlins

# Run all tests with race detector
make test                     # go test -race ./...

# Run specific package tests
go test -race ./internal/engine/...

# Run single test
go test -race ./internal/engine/ -run TestEngineFindMutations

# Fuzz one target (CI runs them weekly)
go test -run '^$' -fuzz '^FuzzX$' -fuzztime 1m ./internal/engine/

# Generate coverage report
make cover                    # Creates coverage.out
```

### Linting & Formatting

```bash
# Run linter (golangci-lint)
make lint

# Format imports (with local package priority)
make goimports

# Fix struct field alignment
make fieldalignment
```

### Running Gremlins

```bash
# Basic mutation testing
gremlins unleash              # Or: gremlins run, gremlins r

# Dry-run mode (find mutations without testing)
gremlins unleash --dry-run    # Or: -d

# Configuration file
# Uses .gremlins.yaml in project root
```

### Development Workflow

```bash
# Install required tools
make requirements

# Full development cycle
make all                      # lint + test + build

# Create snapshot release
make snap                     # lint + test + snapshot

# Clean build artifacts
make clean
```

## Architecture

### Core Components

**Engine (`internal/engine/`)**

- Main orchestrator for mutation testing
- Walks AST to find mutation opportunities
- Coordinates mutant execution via worker pool
- Entry point: `Engine.Run(ctx)` traverses files, finds mutants,
  executes tests

**Mutator (`internal/mutator/`)**

- Defines mutation types and their interface
- Types: `ArithmeticBase`, `ConditionalsBoundary`,
  `ConditionalsNegation`, `IncrementDecrement`, `InvertAssignments`,
  `InvertBitwise`, `InvertBitwiseAssignments`, `InvertLogical`,
  `InvertLoopControl`, `InvertNegatives`, `RemoveSelfAssignments`,
  `ReturnBool`
- Status values: `NotCovered`, `Runnable`, `Skipped`, `Lived`,
  `Killed`, `NotViable`, `TimedOut`
- Each mutator implements: `Apply(dir)` (writes the mutated file and a
  `go test -overlay` file into dir; the source is never written)

**Coverage (`internal/coverage/`)**

- Determines which mutations are covered by tests
- Only covered mutations are tested (uncovered mutations can't be
  caught)

**Executor (`internal/engine/executor.go`)**

- Applies single mutation, runs tests, captures results
- Handles test timeouts and viability checks
- Runs `go test -overlay` in the module itself; each worker writes its
  mutant into a temporary directory of its own

**Report (`internal/report/`)**

- Formats and outputs mutation testing results
- Supports console output and machine-readable formats
- Calculates efficacy and mutation coverage metrics

**Configuration (`internal/configuration/`)**

- Manages settings via flags, config file (.gremlins.yaml), and
  environment
- Uses Viper for configuration handling
- Controls which mutation types are enabled

### Key Flows

**Mutation Testing Flow:**

1. `cmd/unleash.go` → `run()` initializes components
2. Coverage analysis determines testable code
3. `Engine.Run()` walks file tree, parses Go AST
4. For each token, check `TokenMutantType` mapping for applicable
   mutations; `StatementMutations` lists the ones that change a
   statement instead (`internal/engine/statements.go`)
5. Create mutators with status (`Runnable`, `NotCovered`, `Skipped`)
6. Worker pool processes runnable mutants:
   - Apply mutation via `Mutator.Apply()` into the worker's directory
   - Run tests with `-overlay`, in the module
   - Set status: `Killed` (tests failed), `Lived` (tests passed),
     `TimedOut`, `NotViable` (build failed)
7. Report results with efficacy/coverage metrics

**Adding New Mutation Type:**

1. Add new constant to `mutator.Type` in `internal/mutator/mutator.go`
2. List it in `Types` and describe it in `typeInfos`, with its name and
   whether it is on by default; its flag and configuration key follow
3. For an operator swap, add token mappings in
   `internal/engine/mappings.go` (`TokenMutantType`, `tokenMutations`)
4. For a change to a statement, list its source edits in
   `StatementMutations` in `internal/engine/statements.go`
5. Count it in the report: `MutatorType` in
   `internal/report/internal/structure.go` and `outputMutatorStatistics` in
   `internal/report/json.go`
6. Give it a schemata form and a fixture, or a reason to have none, as in
   "Adding a mutator" in `docs/CONTRIBUTING.md`

### Important Patterns

- **Token-based mutations**: Uses Go's AST and token positions to
  identify and apply mutations
- **Overlay isolation**: The module is never copied or written; the go
  command's `-overlay` lays each mutated file over the original
- **Worker pool**: Concurrent mutation execution with configurable
  parallelism
- **Configuration cascade**: Flags override config file, which
  overrides defaults
- **Context cancellation**: Graceful shutdown on SIGINT/SIGTERM via
  `ctxDoneOnSignal()`

## Keeping Gremlins, its docs and the agent plugin in sync

The agent skill lives in go-gremlins/gremlins-agent-plugin. It drives
`gremlins unleash` through `--diff`, `--mutant`, the JSON report (`-o <file>`)
and `gremlins unleash --help`, and tells users how to install Gremlins.

If a change here alters any of that (a flag the skill uses, a JSON field
or status, an exit code or the help text that explains it, an install
method), update the docs in the same change, then propose opening a pull
request against go-gremlins/gremlins-agent-plugin that updates the skill
and its `README.md`, linked from this repo's pull request.

## Testing Conventions

- All test files use `_test.go` suffix
- Tests use table-driven approach where applicable
- Race detector always enabled: `-race` flag
- Test names follow pattern: `Test<ComponentName><Behavior>`
- Use `testdata/` directories for test fixtures

## Module Structure

```text
cmd/                    - CLI commands (main.go, unleash.go, merge.go, cobra setup)
internal/
  configuration/        - Config handling (Viper-based)
  coverage/            - Test coverage analysis
  diff/                - Git diff integration for incremental testing
  engine/              - Core mutation engine and AST traversal
  exclusion/           - File/pattern exclusion rules
  execution/           - Test execution primitives
  gomodule/            - Go module detection and info
  log/                 - Logging utilities
  mutator/             - Mutation definitions and interface
  procgroup/           - Run a command in its own process group, kill the tree
  report/              - Result formatting and output
  schemata/            - Mutant schemata: all mutants in one test build
  shard/               - Which share of a run's mutants a machine tests
```

## Quality Standards

- Go 1.27+ required
- Comprehensive linter configuration (`.golangci.yml`) with 30+
  enabled rules
- Test coverage tracked (Codecov integration)
- All commits must pass: lint, tests, build
- Mutation testing runs on itself (`.gremlins.yaml` configured)
