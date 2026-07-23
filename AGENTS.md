# Repository Guidelines

## Project Structure & Module Organization

This repository is currently an empty scaffold; no application source, tests, or build configuration have been added. Keep the root uncluttered as the Kubernetes CLI takes shape. Place executable code under `cmd/`, reusable packages under `internal/` (or the language's conventional source directory), and tests beside the code they exercise or in `tests/` for end-to-end scenarios. Store deployment examples in `examples/`, documentation in `docs/`, and non-code fixtures in `testdata/`. Do not commit generated binaries, local cluster credentials, or editor state.

## Build, Test, and Development Commands

No build or test runner is configured yet. When introducing one, provide a single discoverable entry point such as a `Makefile` and keep this section current. Recommended targets are:

- `make build` — compile the CLI into `bin/`.
- `make test` — run the complete automated test suite.
- `make lint` — run formatters, static analysis, and configuration checks.
- `make run ARGS="version"` — execute the CLI locally with sample arguments.

Until these targets exist, document exact language-specific commands in the pull request that adds the toolchain.

## Coding Style & Naming Conventions

Use the standard formatter and linter for the chosen language; formatting should be automated, not hand-tuned. Prefer small packages with clear responsibilities. Use lowercase directory names, descriptive command names such as `cluster-list`, and filenames consistent with ecosystem conventions. Keep Kubernetes resource handling explicit, return actionable errors, and avoid hidden global state. Never embed kubeconfig contents, tokens, namespaces, or cluster addresses in source.

## Testing Guidelines

Add tests with every behavior change. Favor unit tests for parsing and command logic, then integration tests for Kubernetes API interactions. Use fixtures from `testdata/` and mock external clusters where practical. Name tests after observable behavior, for example `TestConfigLoad_MissingContext`. Bug fixes should include a regression test. Run the full test and lint commands before requesting review.

## Commit & Pull Request Guidelines

No usable Git history is present to establish a repository-specific convention. Use concise, imperative commit subjects, optionally with Conventional Commit prefixes, such as `feat: add context selector` or `fix: handle expired credentials`. Keep commits focused. Pull requests should explain the problem and solution, list verification commands, link related issues, and call out user-visible CLI or configuration changes. Include terminal output for changed command behavior; screenshots are only needed for visual documentation changes.
