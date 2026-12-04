# Healthbase

Healthbase is a small, single-user, self-hosted service that collects your
steps, nutrition and lifting data from several apps into one SQLite database,
keeps your adjustable goals, and answers "how far am I from my goals?" over a
REST API (with a generated OpenAPI 3.1 spec) and an MCP server. AI agents call
it to send nudges like "2,000 more steps to hit 10k" or "1,400 lb more quad
volume to beat last week": Healthbase does the math, the agents just phrase it.
It ships as one static Go binary (`healthbased`) in a distroless container.

> **Status:** early development. Phase 1 (skeleton) is done: configuration,
> database and migrations, token auth, health check, OpenAPI spec and Docker
> Compose. The data endpoints arrive in the next phases; see the
> [Roadmap](#roadmap).

## Features

Available now:

- Single static binary, SQLite (pure Go, no CGO), migrations applied on start
- Static bearer tokens with `ingest`, `read` and `admin` scopes
- OpenAPI 3.1 spec generated from the handler types
- `GET /healthz` and a Docker `HEALTHCHECK` that needs no shell or curl
- Structured JSON logs that never contain tokens; raw ingest payloads kept 30 days

Planned (see [Roadmap](#roadmap)):

- Steps from Apple Health (push via iOS automation), nutrition from
  OpenNutriTracker exports and quick-add, lifting sets from openGym
- Goals with history (`min`, `max`, `range`, `beat_previous`), per-muscle lifting goals
- `GET /v1/status/today` and `GET /v1/lifting/week-delta` for nudges
- MCP server (Streamable HTTP) exposing the same capabilities as the REST API
- Small admin web UI for goals, settings and exercise mapping

## Quick start

Requirements: Docker with Compose v2. A Go toolchain is optional; every
`make` target falls back to Docker images.

```sh
git clone https://github.com/sidelkins/healthbase.git
cd healthbase
make up            # creates deploy/.env from the example and deploy/data, then builds and starts
```

Or by hand:

```sh
cd deploy
cp .env.example .env
mkdir -p data      # must be writable by HEALTHBASE_UID:HEALTHBASE_GID (default 1000:1000)
docker compose up -d --build
docker compose ps  # STATUS should become "healthy"
```

No port is published by default: point your reverse proxy at the
`healthbased` service on port 8080 (see the commented Traefik and Caddy labels
in `deploy/docker-compose.yml`), or uncomment the `ports` line for local access.

### Creating a token

Tokens are static and live in `deploy/.env`. Generate a secret per client and
give each one only the scopes it needs:

```sh
openssl rand -hex 32
```

```sh
# deploy/.env
HEALTHBASE_TOKENS=rakazo:read:<secret1>;shortcut:ingest:<secret2>;me:read,ingest,admin:<secret3>
```

Then `docker compose up -d` to apply. The startup log lists the token names
(never the secrets).

### Admin password (for the web UI)

The web UI arrives in phase 6, but you can set its password now:

```sh
cd deploy
docker compose run --rm healthbased hashpw     # prompts twice, prints an argon2id hash
```

Put the hash in `deploy/.env` **in single quotes** (it contains `$`), and set a
session secret:

```sh
HEALTHBASE_ADMIN_PASSWORD_HASH='$argon2id$v=19$m=65536,t=3,p=4$...'
HEALTHBASE_SESSION_SECRET=<output of: openssl rand -base64 48>
```

## Configuration

All configuration comes from environment variables (`deploy/.env` under
Compose). Invalid values stop the service at startup with a list of every
problem.

| Variable | Default | Description |
| --- | --- | --- |
| `HEALTHBASE_TOKENS` | empty | API tokens, `name:scope1,scope2:secret` separated by `;`. Scopes: `ingest`, `read`, `admin`. Secrets need at least 32 characters. Names are `[A-Za-z0-9_.-]`, up to 64 characters. |
| `HEALTHBASE_ADMIN_PASSWORD_HASH` | empty | argon2id (from `healthbased hashpw`) or bcrypt hash. Enables the web UI login. |
| `HEALTHBASE_SESSION_SECRET` | empty | Session cookie signing key, at least 32 bytes. Required when the password hash is set. |
| `TZ` | `America/Chicago` | IANA time zone. Seeds the `timezone` setting on first start; afterwards the stored setting wins. |
| `HEALTHBASE_DB_PATH` | `/data/healthbase.db` | SQLite database file. |
| `HEALTHBASE_LISTEN` | `:8080` | HTTP listen address. |
| `HEALTHBASE_SOURCE_URL` | `https://github.com/sidelkins/healthbase` | Source code link returned by `GET /v1/about`. Point it at your fork if you run a modified version (AGPL section 13). |
| `OPENGYM_BASE_URL` | empty | openGym API base URL. Empty disables the adapter. |
| `OPENGYM_TOKEN` | empty | openGym API credential. |
| `OPENGYM_SYNC_INTERVAL` | `15m` | openGym pull interval (Go duration, at least `1m`). |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `HEALTHBASE_UID`, `HEALTHBASE_GID` | `1000` | Compose only: the user the container runs as, which must own `deploy/data`. |

Runtime settings (week start, day end hour, secondary muscle credit, steps
source priority) are stored in the database and will be editable through the
API and UI.

## API

The OpenAPI 3.1 document is served at `/openapi.json` and `/openapi.yaml`
(and as OpenAPI 3.0 at `/openapi-3.0.json` / `/openapi-3.0.yaml` for older
clients). Authenticated endpoints take `Authorization: Bearer <secret>`; a
missing or unknown token gets `401`, a token without the required scope `403`.
Errors use `application/problem+json`.

```sh
curl -s http://localhost:8080/healthz
# {"status":"ok"}

curl -s http://localhost:8080/v1/about
# {"name":"healthbase","version":"...","license":"AGPL-3.0-or-later","source_code":"https://github.com/sidelkins/healthbase"}

curl -s http://localhost:8080/openapi.yaml
```

Ingest, status and MCP examples will be added here as those phases land.

## Development

```sh
make test      # go test -race ./...
make lint      # golangci-lint
make run       # run locally on :8080 with the database in .dev/
make sqlc      # regenerate internal/db after editing migrations or queries
make licenses  # check dependency licenses are AGPL-compatible
make up / down / logs
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for the project layout, how to add an
adapter or importer, and the sign-off requirement.

## License

Copyright the Healthbase contributors. Licensed under the
[GNU Affero General Public License v3.0 or later](LICENSE)
(`AGPL-3.0-or-later`). If you run a modified version as a network service, you
must offer its source to its users; set `HEALTHBASE_SOURCE_URL` so
`GET /v1/about` points at it. Dependency licenses are listed in
[THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md).

## Roadmap

### Done

- [x] **Phase 1: Skeleton**
  - [x] Environment config with validation (all errors reported at once)
  - [x] Injectable clock
  - [x] SQLite (modernc, WAL) with embedded goose migrations run on startup; sqlc queries
  - [x] Bearer-token auth with `ingest` / `read` / `admin` scopes, constant-time comparison
  - [x] `GET /healthz`, `GET /v1/about`, `/openapi.json`, `/openapi.yaml`
  - [x] `healthbased healthcheck` and `hashpw` subcommands
  - [x] Distroless Docker image and Compose file
  - [x] Ingest log table with 30-day pruning, change log and sync state tables
  - [x] AGPL license, SPDX headers, dependency license check

### In progress

- [ ] **Phase 2: Steps, goals and `GET /v1/status/today`** (steps only)

### Planned

- [ ] **Phase 3: Nutrition**: batch ingest, quick-add, OpenNutriTracker import, nutrition in `status/today`
- [ ] **Phase 4: Lifting**: exercises and muscle mapping, seed file of ~100 lifts, sets ingest, `week-delta`, openGym adapter
- [ ] **Phase 5: MCP server** sharing the service layer with REST, OpenAPI polish, agent and iOS Shortcut examples
- [ ] **Phase 6: Web UI**: login, dashboard, goals with history and change log, settings, exercise mapping

### Ideas / help wanted

These are not being built yet. The notes on each source's API or export
situation are unverified and may be stale; check before starting. No GitHub
issues exist for them yet.

- [ ] **Apple Health nutrition bridge**: map dietary energy, protein, carbs
  and fat from Apple Health (`source=apple_health`) into nutrition entries, plus
  a `nutrition_source_priority` setting to reconcile the same meal arriving
  from two routes. Builds on the phase 2 steps automation.
- [ ] **MacroFactor**: no public API as far as we know. Likely route: file
  importer for its spreadsheet export, or the Apple Health bridge.
- [ ] **MyFitnessPal**: API appears closed to new developers. Likely route:
  CSV diary export importer, or Apple Health / Health Connect.
- [ ] **Cronometer** CSV export importer `good first issue` (after phase 3
  establishes the importer pattern).
- [ ] **Hevy** export importer, or its API if one is available to individuals.
- [ ] **Strong** CSV export importer `good first issue` (after phase 4).
- [ ] **FitNotes** CSV export importer `good first issue` (after phase 4).
- [ ] **Health Connect (Android)** as the Android counterpart of the Apple
  Health route.
