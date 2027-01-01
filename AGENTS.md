# AGENTS.md

## Purpose
This guide defines repository-specific instructions for coding agents working in this project.
Use it to keep changes aligned with existing code style and CI behavior.

## Operating Defaults
- Be direct and concise. Avoid filler.
- If something is wrong, say so and propose a fix. If no safe fix exists yet, state that clearly.
- For non-trivial code changes, state a short approach before implementing.
- Do not guess repository structure, behavior, or conventions. Inspect relevant files first.
- Primary implementation languages in this repo are Go and Bash. Apply language-appropriate idioms and tooling.

## Instruction and Reference Order
When task-specific direction is missing, use this lookup order:
1. This file (`AGENTS.md`)
2. Task-relevant docs in the repository, especially:
   - `README.md`
   - `cmd/goProbe/README.md`
   - `cmd/goQuery/README.md`
   - `cmd/global-query/README.md`
   - `cmd/gpctl/README.md`
   - `cmd/gpdb/README.md`
   - `pkg/query/README.md`
   - `examples/README.md`
   - `plugins/contrib/README.md`
3. CI workflows and release pipelines as source of truth for verification and packaging behavior:
   - `.github/workflows/ci-pr.yml`
   - `.github/workflows/ci-push.yml`
   - `.github/workflows/build-packages.yml`
4. Existing patterns in nearby code

## Project Layout
- Language: Go (`go 1.26`, see `go.mod`)
- Module: `github.com/els0r/goProbe/v4`
- Workspace: `go.work` includes `.` and `./plugins/contrib`
- Primary binaries:
  - `./cmd/goProbe`
  - `./cmd/goQuery`
  - `./cmd/global-query`
  - `./cmd/gpctl`
  - `./cmd/gpdb`
  - `./cmd/goquery_completion` (legacy bash completer, built by `./...` but not packaged; see README "Shell completion")
- Primary code folders:
  - `pkg/` (API, capture, query, goDB, results, shared types)
  - `plugins/` (resolver/querier plugin registration)

## Build Commands
Run commands from repository root.

### CI-equivalent builds
- `GOOS=linux GOARCH=amd64 go build -tags jsoniter -v ./...`
- `GOOS=linux GOARCH=amd64 go build -tags jsoniter,slimcap_nomock -v ./...`
- `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags jsoniter -v ./...`

### Build individual binaries
- `go build -tags jsoniter -o goProbe ./cmd/goProbe`
- `go build -tags jsoniter -o goQuery ./cmd/goQuery`
- `go build -tags jsoniter -o global-query ./cmd/global-query`
- `go build -tags jsoniter -o gpctl ./cmd/gpctl`
- `go build -tags jsoniter -o gpdb ./cmd/gpdb`

### Release-like builds (workflow parity)
- `GOOS=linux GOARCH=amd64 go build -a -tags jsoniter,slimcap_nomock -pgo=auto -o goProbe ./cmd/goProbe`
- `GOOS=linux GOARCH=amd64 go build -a -tags jsoniter -pgo=auto -o global-query ./cmd/global-query`
- `GOOS=linux GOARCH=amd64 go build -a -pgo=auto -o goQuery ./cmd/goQuery`
- `GOOS=linux GOARCH=amd64 go build -a -pgo=auto -o gpctl ./cmd/gpctl`
- `GOOS=linux GOARCH=amd64 go build -a -pgo=auto -o gpdb ./cmd/gpdb`

## Test Commands

### Scope for agents
Test the packages you touched, with the package-level and single-test commands below. Do not run these as part of regular work; they exhaust a development machine, and CI runs them on every pull request (`.github/workflows/ci-pr.yml`):
- the full test suite (`./...`), with or without `-race`
- the E2E tests (`pkg/e2etest`), which `./...` includes

Run them locally only when the user explicitly asks for it. Report them as left to CI, not as passed.

### Full and CI variants (CI only)
- `go test -tags jsoniter -v ./...`
- `go test -tags jsoniter,slimcap_nomock -v ./...`
- `CGO_ENABLED=0 go test -tags jsoniter -v ./...`
- `go test -tags jsoniter -race -v ./...`

### Push workflow variant (CI only)
- `go test -tags jsoniter -v $(go list ./... | grep -v /pkg/e2etest)` followed by `go test -tags jsoniter -v ./pkg/e2etest -args -skip-benchmarks` (`-skip-benchmarks` is only defined by `pkg/e2etest`, see below; every other package rejects it, and placed before the package list it keeps `./...` from being read as packages)

### Package-level testing
- `go test -tags jsoniter -v ./pkg/query`
- `go test -tags jsoniter -v ./pkg/goDB/engine`

### Run a single test
- `go test -tags jsoniter -run '^TestPrepareArgs$' -v ./pkg/query`

### Run a single subtest
- `go test -tags jsoniter -run '^TestPrepareArgs/valid query args$' -v ./pkg/query`

### Discover test names in a package
- `go test -list . ./pkg/query`

### E2E package specifics (`pkg/e2etest`, CI only)
- Package defines custom test-binary flag `-skip-benchmarks`
- Pass custom flags after `-args`
- `go test -tags jsoniter -v ./pkg/e2etest -args -skip-benchmarks`
- `go test -tags jsoniter -run '^TestE2EBasic$' -v ./pkg/e2etest`

## Lint, Format, and Static Analysis
No Go lint workflow runs in CI (dev setup indicates `golangci-lint` + `staticcheck`). PRs do run `helm lint`, `helm template` and `ct lint --check-version-increment` on `charts/goquery-ui` (`.github/workflows/ci-pr.yml`), so chart changes must bump `version:` in `Chart.yaml`.
- `gofmt -w <changed-files>`
- `goimports -w <changed-files>`
- `go vet ./...`
- `golangci-lint run ./...`
If `golangci-lint` is unavailable, at minimum run `go test` and `go vet` for touched packages.

## Build Tags and Platform Notes
- Common tags: `jsoniter`, `slimcap_nomock`
- Compression toggles: `goprobe_noliblz4`, `goprobe_nolibzstd`
- CGO-free mode is supported with `CGO_ENABLED=0`
- OS-specific files are selected via `//go:build` tags (`linux`, `darwin`, `!linux`, etc.)

## Design and Code Style Guidelines

### System design principles
- Prefer KISS solutions. Add complexity only when it clearly improves correctness, maintainability, or performance.
- Favor clear control flow. Use guard clauses and early returns to avoid deep nesting.
- Keep cyclomatic complexity low. Flatten branching and extract focused helpers.
- Apply DRY with judgment. Reduce duplication, but avoid introducing unnecessary abstractions or dependencies.
- Prefer small focused files and functions; avoid growing already large files when extraction is practical.

### Imports
- Group imports in standard order: stdlib, first-party, third-party
- First-party imports use `github.com/els0r/goProbe/v4/...`
- Use aliases only when improving clarity or avoiding collisions
- Use side-effect imports (`_`) only for explicit registration behavior

### Formatting and file structure
- Always run `gofmt`; run `goimports` when import lists change
- Keep package names lowercase and concise
- Prefer small focused functions over deep nesting
- Preserve local style in legacy files unless refactoring is requested

### Types and interfaces
- Prefer concrete types unless an interface is required by consumers/tests
- Keep interfaces close to usage sites (example: `query.Runner`)
- Use functional options where pattern already exists in this repo
- Prefer typed constants for flags, statuses, and domain identifiers

### Naming
- Exported identifiers: `PascalCase`; unexported: `camelCase`
- Preserve acronym casing already used (`DB`, `API`, `IP`, `ID`, `URL`)
- Prefer descriptive suffixes (`Config`, `Runner`, `Handler`, `Error`)
- Boolean names should read naturally (`Enabled`, `Is...`, `Has...`, `Disable...`)

### Error handling
- Never ignore returned errors
- Return errors instead of panicking in production code paths
- Wrap errors with `%w` for context
- Use `errors.Is` / `errors.As` for typed branching
- Keep structured validation errors where established (`huma.ErrorModel`)
- Top-level CLI entrypoints may terminate via fatal logging

### Logging, context, and concurrency
- Use `github.com/els0r/telemetry/logging` for service/runtime logging
- Prefer structured fields (`Info("log message", "key1", value1, "key2", value2, ...)`)
- Accept `context.Context` as first argument for cancellable/blocking work
- Propagate cancellation and clean up derived contexts (`defer cancel()`)
- Protect shared mutable state with mutexes or confinement

### Testing
- Prefer table-driven tests with clear `t.Run` names
- Use `require` for preconditions and `assert` for value checks
- Keep tests deterministic unless explicitly e2e/integration by design

## Writing: Outcomes, Not History
Applies to docs, issues, PR descriptions, commit messages and code comments.
- State the current behaviour and what the reader must do.
- No prior-state narration ("previously", "now", "instead of", "anyway") and no old-to-new mapping tables.
- Migration steps only when the reader must perform them, written as actions.
- Issues and PR descriptions are specifications: they state the outcome in place once the work is merged (behaviour, scope, acceptance) and the rationale a reviewer needs to judge it. They omit the process story: what was considered and dropped, drafts, corrections made along the way, "fixed in this revision" remarks. A reader who was not in the conversation must lose nothing by their absence.
- PR descriptions state the outcome; narration (the path taken, alternatives tried, verification runs, review notes) goes in PR comments. Squash merges make the description the commit message.
- No backwards-compatibility shims, notes or promises unless a named consumer depends on them.
- Exceptions: ADRs record context and rejected alternatives; a fix's commit message names the defect it removes; a breaking change states what users must change.
- Before publishing, delete every sentence about the past. If the reader lost nothing they need, it stays deleted.

## Dependency Policy
- Do not add dependencies without stating why existing stdlib/current dependencies are insufficient.
- Keep dependency changes minimal and task-scoped.
- Avoid new dependencies for simple convenience wrappers.

## Generated Code
- `pkg/version/version.go` -> `go generate` may update `pkg/version/git_version.go`
- `pkg/goDB/protocols/protocols.go` -> generated protocol lookup tables
- `plugins/contrib/contrib_gen.go` (`go:generate` directive) -> `gen.go` writes `plugins/contrib/contrib_generated.go` (gitignored contrib import)
- `pkg/goDB/engine/gen.go` -> benchmark generation hook
- Do not manually edit generated files unless explicitly requested

## Do Not
- Do not generate code that ignores error returns.
- Do not add dependencies without documenting rationale.
- Do not guess project structure; inspect the repository first.
- Do not manually edit generated files unless explicitly requested.
- Do not add boilerplate explanations for standard library behavior unless the task asks for explanation.

## PR Title Convention
PR titles follow [Conventional Commits v1.0.0](https://www.conventionalcommits.org/en/v1.0.0/): `<type>[optional scope][!]: <description>`.
Validated by `.github/workflows/pr-naming-rules.yml`:
- Regex: `^(feat|fix|build|chore|ci|docs|style|refactor|perf|test|revert)(\([a-z0-9._/-]+\))?!?: \S.*`
- Minimum length: 32
- Maximum length: 512
- Breaking changes: `!` after the type/scope (e.g. `feat(api)!: drop v3 query endpoint`)

Examples:
- `feat(query): group flows by network prefix per IP family`
- `fix(capture): handle interface removal during rotation`
- `chore(deps): bump golang.org/x/net from 0.53.0 to 0.55.0`

Dependabot (security updates only, see `.github/dependabot.yml`) titles its PRs `chore(deps): bump …`.

## Releasing
A release is an annotated tag `vX.Y.Z[-rc.N]` pushed from `main`, by `scripts/release.sh` or by hand (README "Releases"); nothing is committed. The tag push publishes the GitHub release with notes from `scripts/release-notes.sh` (git-cliff, `cliff.toml`). Procedure, flags and versioning rules: `.claude/skills/release/SKILL.md`. Background: ADR 0005. Changes to the release scripts or `cliff.toml` must pass `scripts/test-release.sh`.

## Agent Completion Checklist
1. For non-trivial changes, state a brief approach before implementation.
2. Run `gofmt`/`goimports` on changed Go files.
3. Run focused tests for touched packages. Leave the full suite, its `-race` run and the E2E tests to CI (see "Scope for agents").
4. Run at least one CI-equivalent build command with relevant tags.
5. Update docs/examples when behavior, APIs, or flags change.
6. If generators are affected, run `go generate` and re-test impacted packages.
7. Report exactly which verification commands were run.
