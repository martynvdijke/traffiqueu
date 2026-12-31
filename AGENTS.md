# Agent Instructions

## Workflow

- Work on feature branches (e.g. `feat/...`, `fix/...`); never push directly to
  `main`.
- Open a pull request and squash-merge it once checks are green.
- Write Conventional Commits (`feat: ...`, `fix: ...`, `chore: ...`,
  `refactor: ...`). Releases on `main` are automated by semantic-release based
  on commit messages.

## Pre-Push Checklist

Before pushing any changes, always run:

```bash
task pre-push
```

This runs:

1. Go formatting (`go fmt ./...`)
2. Go tests (`go test -v ./...`)
3. TypeScript typecheck (`npm run typecheck`)
4. Frontend build (`npm run build:frontend`)
5. Go binary build (`go build -o traffiqueu-server .`)

## Individual Commands

```bash
task test              # Run Go tests only
task test:e2e          # Run Playwright end-to-end tests only
task fmt               # Run Go formatting only
task typecheck         # TypeScript typecheck
task build:frontend    # Build frontend (esbuild)
task build:frontend:dev
task build             # Build frontend + Go binary
task run               # Run locally (builds frontend first)
task docker:build      # Build Docker image traffiqueu:local
task clean             # Remove build artifacts and local DB
```

## Installation

Install task from <https://taskfile.dev>:

```bash
go install github.com/go-task/task/v3/cmd/task@latest
```

Then install dependencies:

```bash
task install
```

## Running Tests Directly

### Go tests

```bash
go test ./...
```

### Playwright tests

```bash
rm -f traffiqueu.db*
npx playwright test
```
