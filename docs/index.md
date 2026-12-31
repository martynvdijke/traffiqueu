# Traffiqueu

Traffiqueu measures Google Routes API traffic-aware driving durations for a
configured Cartesian matrix of origins × destinations over time, so you can see
how commute times change across the day and week.

See the [project README](https://github.com/martynvdijke/traffiqueu#readme) for
the full overview, configuration, deployment and API reference.

## How measurement works

- Each configuration defines a set of origins and destinations. Traffiqueu
  measures every origin → destination pair (Cartesian product).
- Weekday schedules run every 15 minutes in the configured windows. The default
  windows are **07:00–09:00** (morning) and **16:00–18:00** (evening) in
  **Europe/Amsterdam** on Monday–Friday.
- Morning measures origin → destination; evening measures destination → origin.
- Windows are **start-inclusive and end-exclusive**. Each configuration can set
  its own schedule, seeded from global defaults.
- There is **no catch-up or backfill**: if the server was off or a slot was
  missed, that slot is simply absent and shows as a gap.
- Failures retry up to **3 attempts** per slot / Google API request with short
  backoff. After that a failed run/cell is recorded with its error and **no
  fabricated duration**, so gaps remain visible.

## Data and retention

- All measurements are kept indefinitely; deleting a config soft-deletes it, so
  its historical measurements remain in SQLite.
- Places are normalised and deduplicated in a shared schema to keep storage
  efficient (no lossy compression library is needed for the current schema).
- The workspace is shared by all authenticated users. When `OIDC_ENABLED=true`
  (Authelia OIDC), any authenticated user may use it — there is no allowlist or
  group requirement. `OIDC_ENABLED=false` is the default for local development
  and runs in open local mode.
- Raw and summary data can be exported as CSV; both support a selected
  origin/destination pair filter.
- Dashboard extras: next/last run status, latest vs prior 7-day average delta,
  Today preset, per-pair drill-down, manual “Run now” (both directions, stored
  with `trigger=manual`), duplicate config, and quick pause/resume.

## Architecture

- **Backend**: Go (1.27) HTTP server serving server-rendered Go templates and a
  JSON API. SQLite via CGO (`mattn/go-sqlite3`).
- **Frontend**: TypeScript bundled with esbuild into `static/js` and embedded in
  the Go binary via `//go:embed static`.
- **Scheduling**: in-process scheduler dispatches measurement slots on the
  configured timezone.
- **Google APIs**: the backend proxies Google Routes API (`computeRouteMatrix`)
  and Places API (New). `GOOGLE_API_KEY` stays server-side and is never sent to
  the browser.

## Pages and API

Pages: `/`, `/configs`, `/configs/new`, `/configs/:id/edit`, `/settings`,
`/login`, `/healthz`.

Auth endpoints: `/api/auth/oidc/config`, `/api/auth/oidc/login`,
`/api/auth/oidc/callback`, `/api/auth/oidc/logout`. The login page is `/login`.

API endpoints: `/api/configs`, `/api/configs/:id`,
`POST /api/configs/:id/run`, `POST /api/configs/:id/duplicate`,
`/api/settings`, `/api/dashboard`, `/api/me`, `/api/places/autocomplete`,
`/api/places/details`, `/api/export/raw.csv`, `/api/export/summary.csv`.

## Deployment

Use the published image `ghcr.io/martynvdijke/traffiqueu:latest` (also
`martynvandijke/traffiqueu`) with the provided `docker-compose.yml`. The
container listens on port **6270**, stores its SQLite database at
`/db/traffiqueu.db`, and serves all static assets embedded in the binary.
For public deployments behind Authelia, set `OIDC_ENABLED=true` and mount the
client secret at `OIDC_CLIENT_SECRET_FILE`.
