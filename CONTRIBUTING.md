# Contributing to Healthbase

Thanks for helping. Healthbase is deliberately small: idiomatic, boring Go,
the standard library where it is enough, no ORMs, no global state.

## Running the tests

You need Docker. Go 1.27+ and golangci-lint are optional: the `make` targets
use them when installed and otherwise run them from Docker images.

```sh
make test   # go test -race -count=1 ./...
make lint   # golangci-lint (config in .golangci.yml)
make run    # local server on :8080, database in .dev/
```

Before opening a pull request, `make test lint` must pass. If you changed
dependencies, run `make licenses` and update `THIRD_PARTY_LICENSES.md`.

GitHub Actions runs `make test`, `make lint` and `make licenses`, checks that
`make sqlc` output is committed, and builds the Docker image on every pull
request.

## Layout

```
cmd/healthbased      main: serve, healthcheck, hashpw, version
internal/config       environment parsing and validation
internal/clock        injectable clock (Real and Fake)
internal/auth         bearer tokens, scopes, password hashing
internal/db           goose migrations (embedded), sqlc queries and generated code
internal/domain       pure functions: no I/O, trivially testable
internal/service      orchestrates db + domain; used by REST, MCP and the web UI
internal/httpapi      chi router, huma operations, auth middleware
internal/mcpserver    MCP tools over the service layer
internal/webui        templates, static assets, sessions, CSRF
internal/adapters/... pull sources (one package each)
internal/importers/.. file importers (one package each)
deploy/               Dockerfile, docker-compose.yml, .env.example
```

Rules that keep the three front ends (REST, MCP, web UI) consistent:

- Business logic lives in `internal/domain` (pure) and `internal/service`.
  Handlers and MCP tools only translate requests and call the service.
- All time logic takes the time from an injected `clock.Clock` and works in the
  configured time zone. Instants are stored in UTC, local dates as `YYYY-MM-DD`.
- Every ingest path is idempotent: re-sending the same data must not create
  duplicates.
- Anything the web UI can change, the REST API can change too, and the tests
  in `internal/webui` check that the UI, REST and MCP leave identical rows
  and change log entries.

## Changing the database

1. Add a new file in `internal/db/migrations/` (`000NN_description.sql`, with
   `-- +goose Up` and `-- +goose Down` sections). Never edit a migration that
   has been released.
2. Add or change queries in `internal/db/queries/*.sql`.
3. Run `make sqlc` and commit the generated files.

## Adding a pull adapter

A pull adapter fetches data from another service on a schedule (openGym is the
first one). It lives in `internal/adapters/<name>` and implements:

```go
type Adapter interface {
	Name() string
	Sync(ctx context.Context, since time.Time) error
}
```

The scheduler (`internal/adapters`) runs each adapter at its configured
interval with jitter and records the last attempt, success and error in
`sync_state` (`GET /v1/sync`). Register the job in `cmd/healthbased`. Read the
source's official API documentation or OpenAPI spec first; don't guess
endpoints, auth or field names. Write through the service layer, not the
database: for workouts, `Service.SyncSessions` makes each session's stored sets
match the source's, keyed by the source's stable ids. An adapter can keep a
cursor with `SetSyncCursor` to skip unchanged data (openGym stores the
profile revision). Test it against an `httptest` server that serves the
documented responses.

## Adding a file importer

A file importer reads an export (CSV, JSON or ZIP) uploaded to
`POST /v1/import/<name>`. Follow the OpenNutriTracker importer:

1. `internal/importers/<name>` only parses: it turns the file into plain
   records and knows nothing about the database or time zones. Work from the
   app's documented export format or a real sample, never guessed field names,
   and test it with a small anonymised sample.
2. A service function (see `internal/service/import.go`) maps the records to
   Healthbase's model and stores them through the same code as the ingest
   endpoints, using the app's own ids as `external_id`, all in one transaction.
3. A handler in `internal/httpapi` accepts the multipart upload.

Include a test showing that importing the same file twice changes nothing.

To propose a new source, open a "New integration request" issue first.

## Working on the web UI

- Templates are in `internal/webui/templates`: `layout.html` plus one file
  per page in `pages/`. Static files are in `internal/webui/static`. Both are
  embedded in the binary.
- Pages must work without JavaScript; htmx only enhances them. The Content
  Security Policy forbids inline `<script>` and `style=""`, so put styles in
  `static/style.css`.
- Every state-changing form posts a `csrf_token` field (see the existing
  forms) and redirects after success.
- htmx is vendored as `static/htmx.min.js` from the npm package
  (`htmx.org`). To update it, download the release tarball from the npm
  registry, check it against the registry's `integrity` hash, copy
  `package/dist/htmx.min.js`, and update the version in `layout.html` and
  `THIRD_PARTY_LICENSES.md`.
- The time zone list (`zones.txt`) is generated from Go's zoneinfo: run
  `go generate ./internal/webui` after upgrading Go.

## Code conventions

- Every Go file starts with `// SPDX-License-Identifier: AGPL-3.0-or-later`.
- Wrap errors with context (`fmt.Errorf("load goals: %w", err)`); pass
  `context.Context` through everything that does I/O.
- Log with `log/slog`. Never log tokens, password hashes or session secrets.
- Comments explain intent that isn't obvious from the code.
- Table-driven tests; use `clock.Fake` for anything time dependent.

## License and sign-off

Healthbase is licensed under AGPL-3.0-or-later. By contributing you agree that
your contribution is licensed under the same terms.

We use the [Developer Certificate of Origin](https://developercertificate.org/)
instead of a CLA. Sign off every commit to certify you wrote the change or have
the right to submit it:

```sh
git commit -s -m "Add Cronometer importer"
```

This adds a `Signed-off-by: Your Name <you@example.com>` trailer. Pull requests
with unsigned commits can't be merged.
