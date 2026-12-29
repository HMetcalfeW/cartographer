# AGENTS.md — Coding Standards & AI Development Guidelines

This document defines the coding standards, testing expectations, and conventions for AI-assisted development on Cartographer. Any AI agent contributing to this codebase must follow these guidelines.

## Language & Toolchain

- **Go 1.27+** with modules enabled.
- **Linter**: `golangci-lint` — all code must pass with zero issues before committing.
- **Test framework**: `testing` stdlib + `github.com/stretchr/testify` (assert/require).
- **CLI framework**: Cobra.
- **CI**: GitHub Actions runs lint, test, and build on every PR to `main` and every push to `main`.

## Code Style

- Follow standard Go conventions: `gofmt`, `goimports`, short variable names in small scopes, clear naming in exported APIs.
- Prefer early returns over deep nesting.
- Keep functions focused — one responsibility per function. If a function exceeds ~50 lines, consider splitting it.
- Log with `log/slog` and key-value attributes. Libraries under `pkg/` log nothing at info level: `slog.Warn` for input that is ignored, `slog.Debug` for detail.
- Do not add comments that restate what the code does. Only comment on **why** something is done when the reason isn't obvious.
- Do not add docstrings, type annotations, or comments to code you didn't change.

## Writing

For command help, the README and comments:

- Use plain words and short sentences.
- For a command, say what it reads, what it prints and what its exit codes mean.
- Use one term for one thing: an **object** is a Kubernetes object, a **reference** is what an object needs from an object (itself or a part of it), a **finding** is what `check` reports, and **skipped** is what it counts and does not report. A **link** goes from an object to one that it refers to, selects or owns. The tree, the pictures and `why` show one link with all its reasons. `diff` and the JSON of `analyze` list one link for each reason.
- No sales words, such as "powerful", "seamless" or "simply".

## Testing Expectations

### Coverage
- **Target**: 85%+ overall, no exported function below 80%.
- Run `go test -coverprofile=coverage.out ./...` and `go tool cover -func=coverage.out` to verify.
- CI enforces lint, test, and build on every PR; `make test` fails under 85% total coverage.

### Test Structure
- **Unit tests** go in `_test.go` files alongside the code they test, in the same package (for internal functions) or `_test` package (for black-box testing of exported APIs).
- **Integration tests** exercise the full pipeline: YAML parsing → dependency analysis → output generation. Use embedded YAML constants, not external fixture files.
- **CLI integration tests** call `run(t, stdin, args...)` from `cmd/harness_test.go`, which runs `Main` with no config file or kubeconfig of the developer's in reach and returns the exit code, stdout and stderr.
- **Real-world tests** model manifests after actual Helm chart patterns (e.g., Bitnami `app.kubernetes.io/*` labels) to catch issues that synthetic tests miss.

### Test Quality
- Every new feature must include tests that verify both **positive** (correct matches) and **negative** (correct non-matches) behavior.
- Use table-driven tests for functions with multiple input/output cases.
- Use `t.Run()` subtests for logical grouping within a test function.
- Use `require` for preconditions that must hold (test aborts on failure). Use `assert` for the actual assertions being tested.
- Use `t.Helper()` in test helper functions so failure messages point to the calling test.
- Use `t.Cleanup()` for teardown instead of `defer` in test helpers.
- **All output formats** (DOT, Mermaid, JSON, PNG, SVG) must have integration tests for any new feature that affects graph output. Do not ship a feature tested in only one format.

### Test Naming
- `TestFunctionName` for basic unit tests.
- `TestFunctionName_SpecificScenario` for scenario-specific tests.
- `TestAnalyzeCommand_FeatureName_Format` for CLI integration tests (e.g., `TestAnalyzeCommand_MatchExpressions_MermaidStdout`).

## Architecture

### Package Layout
- `cmd/` — CLI commands (Cobra). Thin layer that parses flags and delegates to `pkg/`.
- `cmd/analyze.go` — The `analyze` subcommand.
- `cmd/version/` — The `version` subcommand. Version injected via `-ldflags` at build time.
- `pkg/dependency/` — Core dependency analysis engine: namespace-aware graph (`Graph{Nodes, Edges}`), reference rules, selectors, output generation.
- `pkg/parser/` — YAML parsing into Kubernetes unstructured objects.

### Adding New Dependency Handlers
When adding support for a new Kubernetes resource type (references of custom resources come from a `--refs` file and need no code; a reference of a popular custom kind is a row in `pkg/dependency/known.yaml`):
1. A field that names an object is a row in the rule tables in `pkg/dependency/rules.go`, usually `kindRules`; the flags on `rule` cover optional references, a namespace next to the name and a kind the reference chooses. What a row cannot express is an `add...` method on the builder that names each target through `resolve` (never build a target `Ref` by hand) and records the edge with `link`.
2. Rows need no dispatch of their own. Dispatch an `add...` method from `addReferences` in `rules.go`. Where the API marks the reference optional, set `canBeOptional` on the row or `Reason.Optional` in the method.
3. Add unit tests in `rules_test.go` or `handlers_test.go` with inline objects or YAML.
4. Add integration tests in `dependency_test.go` with embedded YAML manifests.
5. Add CLI integration tests in a `cmd/analyze_*_test.go` file covering all output formats.
6. Update the "Supported kinds" table in `README.md`.

### Label Selector Matching
- Selectors match within a namespace, and an omitted namespace on either side matches any.
- Selectors match pod labels: `addTarget` reads `spec.template.metadata.labels` (`spec.jobTemplate.spec.template...` for CronJob, `metadata.labels` for Pod), never the controller's own labels.
- Services use flat `map[string]string` selectors — build a `labels.Selector` with `labels.ValidatedSelectorFromSet`.
- NetworkPolicy and PDB use full `metav1.LabelSelector` — use `labelSelector`, which converts with the unstructured converter and `metav1.LabelSelectorAsSelector`. Do not hand-roll matchLabels or matchExpressions matching.

## Commit & Release Standards

- **Commit messages**: Use conventional commits (`feat`, `fix`, `test`, `ci`, `docs`, `refactor`). Include a scope in parentheses (e.g., `feat(dependency): add RBAC handler`).
- **Commit body**: Explain the **why**, not just the what. Keep the first line under 72 characters.
- **Merging**: Agents merge here. Only the session the maintainer is talking to, never a subagent, squash-merges its own scored PR with `gh pr merge <n> --squash --match-head-commit <scored sha>`, under the merge conditions in the `HMetcalfeW/agentic-workflows` playbook. The minimum score is the default in that repository's `implement` skill. Required checks: `build` and `integration`. These stay with the maintainer: tags, releases, PRs opened by anyone else (Dependabot included), and PRs that change merge rules, permissions, hooks, guards, `CODEOWNERS` or a release or publish workflow.
- **Releases**: Versioned via git tags. GoReleaser handles binary builds and Homebrew tap updates automatically on tag push.
- **Tag messages**: Include a one-line summary and a brief list of highlights.
- All tests must pass and lint must be clean before tagging a release.

## What Not To Do

- Do not introduce new dependencies without justification. Prefer stdlib where possible.
- Do not add feature flags or backward-compatibility shims — just change the code.
- Do not create helper utilities for one-time operations.
- Do not add error handling for scenarios that cannot happen.
- Do not modify files unrelated to the current task (no drive-by refactors).
- Do not create documentation files (README, etc.) unless explicitly requested.
- Do not skip pre-commit hooks or linting.
- Do not commit scratch files, temporary manifests, or debug output.
