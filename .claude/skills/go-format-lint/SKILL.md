---
name: go-format-lint
description: How to format and lint Go code in this repo. Use after writing or editing any Go file, and before committing Go changes.
---

# Go formatting and linting

Config lives in `.golangci.yml` (golangci-lint v2: formatters gofumpt and goimports, plus the linters listed there). Do not run bare `gofmt`, `goimports` or `gofumpt`; the config is the single source of truth.

1. Format: `golangci-lint fmt ./...`
2. Lint and auto-fix: `golangci-lint run --fix ./...`
3. Re-run `golangci-lint run ./...` and fix what is left by hand. A leftover is a real finding: do not add `//nolint` unless it names the linter and explains why (`//nolint:gosec // reason`).

Notes:
- Scope to the packages you touched when the tree is shared with other sessions (`golangci-lint run --fix ./pkg/foo/...`); `--fix` rewrites files, so never run it over files another session has uncommitted.
- Generated files (`zz_generated*`, `*_templ.go`, `ui/components`) are excluded; never hand-format them.
- The `e2e` build tag is already in the config.
- Commit only with a pathspec, per CLAUDE.md.
