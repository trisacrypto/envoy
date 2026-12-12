# Project Overview & Stack

- A server node that implements the TRISA and TRP protocols and provides a web user interface and admin API for users to perform travel rule transactions.
- Language: Go 1.27+ (see `go.mod` for the exact version; CI uses the same version via `go-version-file`)
- Architecture: Go HTTP service with binaries in `cmd` (`cmd/envoy` is the server and admin CLI, `cmd/fsi` is a local development and testing tool) and common code in `pkg`.
- Web UI: server-rendered Go templates with htmx in `pkg/web/templates` and JavaScript/CSS in `pkg/web/static` (no frontend build step).
- Storage: SQLite (`pkg/store/sqlite`) behind the `pkg/store` interfaces, with a callback-based mock in `pkg/store/mock`.

## Commands

- Test all: `go test -race ./...`
- Lint & format: `staticcheck ./...` and `gofmt -s -w .`
- Build: `go build ./cmd/...`
- Tidy modules: `go mod tidy`
- Vulnerability scan: `go run golang.org/x/vuln/cmd/govulncheck@latest ./...`
- Lint workflows: `actionlint .github/workflows/*.yaml`
- CI is defined in `.github/workflows` (`tests.yaml` runs lint, tests, and build; `container.yaml` builds the Docker image).

## Go Conventions

- Always pass `context.Context` as the first parameter in I/O or network functions.
- Use `any` instead of `interface{}`.
- Do not use `errors.New` inside of functions, instead define errors as variables in an `errors.go` file and return the variable.
- Web handlers that make more than one store call for a request (e.g. retrieve, then update) must do so in a single transaction: `tx, err := s.store.Begin(ctx, nil)`, `defer tx.Rollback()`, call the `tx` methods, then `tx.Commit()`.
- Database schema changes go in a new numbered migration, `pkg/store/sqlite/migrations/NNNN_snake_case_name.sql`, wrapped in `BEGIN;`/`COMMIT;`. Never edit a migration that has already been released, and add new migrations to the expected list in `pkg/store/sqlite/schema_test.go`.
- The API docs in `pkg/web/templates/docs/openapi/` are maintained by hand: update `openapi.yaml` and `openapi.json` together and keep them in sync.
- Update this file when project conventions change.

## Testing Rules

- Co-locate unit tests (`*_test.go`) next to implementation files.
- Prefer table-driven tests using `t.Run` subtests (`s.Run` inside testify suites so that the suite hooks run).
- Add a regression test for every bug fix when practical.
- Use "github.com/stretchr/testify/require" for assertion statements in tests
- Every require assertion must have a message explaining why the assertion is needed or what the assertion is testing for.
- testify silently ignores suite hooks whose names don't exactly match its interfaces (e.g. `SetupSubTest`, `TearDownSuite`). Add a compile-time assertion for every hook a suite defines, e.g. `var _ suite.SetupSubTest = (*storeTestSuite)(nil)`.
- Web handler tests (`pkg/web`) use the mock store callbacks. The test server has the UI disabled, so UI-only and htmx handlers are tested by calling the handler directly with a `gin.CreateTestContext` context.

# PR Instructions

- If working on a Shortcut story, make sure the branch is `sc-XXXX/feature` where XXXX is the story number and feature is a slugified short description of the feature.
- If working on a Shortcut story, make sure `FIXES SC-XXXX` is in the body of the git commit message.
- When working on a story, make sure it is added to the current sprint and assigned an owner if it doesn't have one, and move it to the "Working on it" column in Shortcut. Ensure all stories being worked on have an effort estimate of 1, 2, 3, 5, 8, or 13 points.
- Use conventional commits to describe the type of change, prefix the PR title with [FEAT] for features or [FIX] for bug fixes. You can also use the [CHORE], [DOCS], [STYLE], [REFACTOR], [PERF], and [TEST] prefixes where appropriate.
- Always run `staticcheck ./...` and `go test -race ./...` before committing.

## Git and attribution

- Don't stage or commit anything unless I explicitly ask you to.
- Never add attribution to commits, pull requests, or drafted text. That means no "Generated with ..." footers and no Co-Authored-By trailers.
- Never commit secrets such as `.env` files or local `*.db` databases.

# Improve these instructions

Suggest improvements only when a task reveals a concrete, reusable gap or conflict. Explain the proposed change and ask before editing unless already requested. Otherwise stay silent: do not announce "no improvements," invent suggestions, or repeat guidance already captured here. Keep this general so that any local or remote agent can use it as a reference, no matter the provider.
