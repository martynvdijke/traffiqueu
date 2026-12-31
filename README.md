# Traffiqueu

Traffiqueu measures Google Routes API traffic-aware driving durations for a
configured Cartesian matrix of origins × destinations over time, so you can see
how commute times change across the day and week.

[![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Node](https://img.shields.io/badge/Node-26-339933?logo=node.js&logoColor=white)](https://nodejs.org/)

## Features

- **Origin × destination matrices** — each configuration defines origins and
  destinations; every pair is measured.
- **Time-of-day aware** — morning measures origin → destination, evening
  measures destination → origin.
- **Scheduled measurement** — every 15 minutes in configurable windows (default
  **07:00–09:00** and **16:00–18:00 Europe/Amsterdam**, Monday–Friday),
  start-inclusive / end-exclusive.
- **Configurable schedules** — per-config windows seeded from global defaults.
- **No fabricated data** — missed slots are not backfilled, and failed API
  requests fail visibly after retries.
- **Retention & dedup** — all measurements are kept indefinitely; deleting a
  config soft-deletes it so history stays in SQLite, and places are normalised
  and deduplicated to keep storage compact.
- **Shared workspace** — any user authenticated via Authelia OIDC can use it
  (no allowlist or group restriction). OIDC can be disabled for local/dev.
- **Google Maps data** — server-side proxy for Routes API
  (`computeRouteMatrix`) and Places API (New) autocomplete/details. The API key
  never reaches the browser.
- **CSV exports** — raw and summary CSV downloads, optionally filtered to a
  selected origin/destination pair.
- **Dashboard insights** — next/last run status strip, latest vs prior 7-day
  average delta, Today range preset, and per-pair drill-down.
- **Quick config actions** — run a config immediately (both directions, marked
  manual), duplicate a config, and pause/resume schedules.
- **Server-rendered UI** — Go templates with embedded, esbuild-bundled
  TypeScript; single binary, SQLite storage.

## How it works

1. A configuration stores a list of origins and destinations (resolved places)
   plus its measurement schedule.
2. On each scheduled slot the server enqueues a measurement run for every
   origin × destination pair.
3. Morning slots measure origin → destination; evening slots measure
   destination → origin.
4. Each Google API request is retried up to **3 attempts** with short backoff.
   If all attempts fail, the run/cell is recorded as failed with the error and
   **no duration is invented**; the gap remains visible in history and exports.
   Runs report `ok`, `partial` (some cells failed) or `failed`.
5. **No catch-up/backfill** — when the server is down or a slot is missed, that
   slot is simply not measured.
6. Results are stored in SQLite and exposed via the dashboard and CSV exports.

Default timezone is `Europe/Amsterdam`; default windows are `07:00–09:00` and
`16:00–18:00`, start-inclusive and end-exclusive. Measurement runs on weekdays
Monday–Friday. Windows, interval and timezone are configurable per
configuration and seeded from the global settings.

## Prerequisites

| Component | Version | Notes |
|-----------|---------|-------|
| Go | 1.27.5 (1.27+) | Backend runtime |
| GCC / SQLite dev | — | CGO build (`mattn/go-sqlite3`) |
| Node.js | 26 | Frontend build (esbuild) |
| Docker | 20.10+ | Optional, for container deployment |

Linux build dependencies:

```bash
sudo apt-get update && sudo apt-get install -y build-essential libsqlite3-dev
```

## Google Cloud setup

Enable both APIs in your Google Cloud project and create an API key:

- **Routes API** — used for `computeRouteMatrix`
- **Places API (New)** — used for address autocomplete and place details

The key is read from `GOOGLE_API_KEY` **on the server only** and is never sent
to the browser. Restrict the key to these two APIs (and to your server's IP if
possible).

## Environment variables

| Variable | Default | Description |
|----------|---------|-------------|
| `PORT` | `6270` | HTTP listen port |
| `DOCKER` | `false` (`true` in image) | Set inside the Docker image; adjusts defaults |
| `DB_PATH` | `/db/traffiqueu.db` in Docker, `./traffiqueu.db` locally | SQLite database path |
| `PUBLIC_BASE_URL` | — | Public URL used for absolute links and OIDC redirects |
| `GOOGLE_API_KEY` | — | Server-side Google API key (Routes + Places New) |
| `SESSION_TTL` | `2160h` | Session lifetime (Go duration) |
| `OIDC_ENABLED` | `false` | Enable Authelia/OIDC login; `false` = open local mode |
| `OIDC_ISSUER_URL` | — | OIDC issuer URL |
| `OIDC_CLIENT_ID` | — | OIDC client ID |
| `OIDC_CLIENT_SECRET_FILE` | — | Path to mounted client secret file (preferred) |
| `OIDC_CLIENT_SECRET` | — | Client secret value (fallback) |
| `OIDC_REDIRECT_URL` | — | Callback URL, e.g. `https://traffiqueu.example/api/auth/oidc/callback` |
| `OIDC_SCOPES` | `openid email profile groups` | Requested scopes |
| `OIDC_LOGOUT_URL` | — | Optional IdP logout URL |

See [`.env.example`](.env.example) for a commented template. Never commit a
populated `.env`.

## Local development

```bash
task install          # Go modules, npm install, Playwright chromium, frontend build
task run              # go run . (builds frontend first)
```

Or manually:

```bash
go mod download
npm install
npm run build:frontend
CGO_ENABLED=1 go build -o traffiqueu-server .
./traffiqueu-server
```

Open <http://localhost:6270>. With `OIDC_ENABLED=false` the app runs in open
local mode. Use `task build:frontend:dev` for development sourcemaps.

## Docker

```bash
task docker:build     # docker build . -t traffiqueu:local
```

The image is multi-stage:

- `node:26-alpine` builds the TypeScript with esbuild.
- `golang:1.27.5-alpine` compiles with CGO and embeds `static/` in the binary.
- `alpine:latest` runtime contains only the binary plus SQLite libraries,
  CA certificates and tzdata.

Run with compose (image `ghcr.io/martynvdijke/traffiqueu:latest`, also published
on Docker Hub as `martynvandijke/traffiqueu`):

```bash
docker compose up -d
```

The compose file uses named volumes for `/app` and `/db`, exposes no ports (put
it behind your reverse proxy), and sets the environment documented above.

## OIDC / Authelia

To require login, register an OIDC client in Authelia and set:

```bash
OIDC_ENABLED=true
OIDC_ISSUER_URL=https://authelia.example
OIDC_CLIENT_ID=traffiqueu
OIDC_CLIENT_SECRET_FILE=/run/secrets/oidc_client_secret
OIDC_REDIRECT_URL=https://traffiqueu.example/api/auth/oidc/callback
OIDC_SCOPES=openid email profile groups
OIDC_LOGOUT_URL=
```

Auth routes: `/api/auth/oidc/config`, `/api/auth/oidc/login`,
`/api/auth/oidc/callback`, `/api/auth/oidc/logout`.
Any authenticated user shares the workspace; there is no allowlist or group
requirement.

## Pages and API

Pages: `/`, `/configs`, `/configs/new`, `/configs/:id/edit`, `/settings`,
`/login`, `/healthz`.

| Method / path | Description |
|---------------|-------------|
| `/api/configs`, `/api/configs/:id` | Manage measurement configurations |
| `POST /api/configs/:id/run` | Queue an immediate manual run (morning + evening) |
| `POST /api/configs/:id/duplicate` | Duplicate a config (paused copy) |
| `/api/settings` | Global defaults (windows, timezone, etc.) |
| `/api/dashboard` | Dashboard data |
| `/api/me` | Current user/session info |
| `/api/places/autocomplete` | Proxy for Places API (New) autocomplete |
| `/api/places/details` | Proxy for Places API (New) details |
| `/api/export/raw.csv` | Raw measurements CSV (supports config/date/direction/status/pair filters) |
| `/api/export/summary.csv` | Summary CSV (supports config/date/direction/pair filters) |

## Tests

```bash
task test          # Go tests: go test -v ./...
task test:e2e      # Playwright e2e (removes local DB first)
task typecheck     # tsc --noEmit
```

Before pushing, run:

```bash
task pre-push      # gofmt, Go tests, TS typecheck, frontend build, Go binary build
```

## Architecture overview

```
.
├── main.go              # Entry point and server setup
├── version.go           # Build version (updated by semantic-release)
├── Dockerfile           # Multi-stage image build
├── docker-compose.yml   # Deployment example
├── Taskfile.yml         # Developer tasks
├── ts/                  # TypeScript sources (esbuild → static/js)
├── static/              # Embedded static assets and templates
├── tests/               # Playwright end-to-end tests
├── docs/                # Documentation site (Zensical)
└── .github/workflows/   # CI, release, docs, lint, renovate, stale branches
```

- Go server renders pages with Go templates and serves the JSON API.
- SQLite database via CGO; places are normalised/deduplicated.
- Frontend TypeScript is bundled to `static/js` and embedded with
  `//go:embed static`.
- Scheduling runs in-process; missed slots are never backfilled.
- CI runs Go tests, TypeScript typecheck, frontend build, Playwright e2e, a Go
  binary build and Docker image builds. Releases on `main` are automated with
  semantic-release (updating `package.json`, `version.go`, `CHANGELOG.md` and
  publishing Docker images).

## License

See [LICENSE](LICENSE).
