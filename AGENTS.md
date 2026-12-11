# Project Overview & Stack
- A server node that implements the TRISA and TRP protocols and provides a web user interface and admin API for users to perform travel rule transactions.
- Language: Go 1.26+ (see `go.mod` for exact toolchain)
- Architecture: Go HTTP service with binary built in cmd and common code in pkg

# Commands
- Test all: `go test -race ./...`
- Lint & format: `staticcheck ./...` and `gofmt -s -w .`
- Tidy modules: `go mod tidy`

# Go Conventions
- Always pass `context.Context` as the first parameter in I/O or network functions.
- Use `any` instead of `interface{}`.
- Do not use `errors.New` inside of functions, instead define errors as variables in an `errors.go` file and return the variable.

# Testing Rules
- Find the CI plan in the .github/workflows folder.
- Co-locate unit tests (`*_test.go`) next to implementation files.
- Prefer table-driven tests using `t.Run` subtests.
- Add a regression test for every bug fix when practical.
- Use "github.com/stretchr/testify/require" for assertion statements in tests
- Every require assertion must have a message explaining why the assertion is needed or what the assertion is testing for.

# PR Instructions
- If working on shortcut story make sure the branch is sc-XXXX/feature where XXXX is the story number and feature is a slugified short description of the feature.
- If working on a shortcut story make sure FIXES SC-XXXX is in the body of the git commit message.
- When working on a story, make sure it is added to the current sprint, and assigned the owner if not already assigned, move it to the working on it column in shortcut. Ensure all stories being worked on have an effort estimate of 1, 2, 3, 5, 8, or 13 points.
- Use conventional commits to describe the type of change, prefix the PR title with [FEAT] for features or [FIX] for bug fixes. You can also use the [CHORE], [DOCS], [STYLE], [REFACTOR], [PERF], and [TEST] prefixes where appropriate.
- Always run `staticcheck ./...` and `go test -race ./...` before committing.
