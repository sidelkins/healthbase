# Healthbase

Healthbase is a small, single-user, self-hosted service that collects your
steps, nutrition and lifting data from several apps into one SQLite database,
keeps your adjustable goals, and answers "how far am I from my goals?" over a
REST API (with a generated OpenAPI 3.1 spec) and an MCP server. AI agents call
it to send nudges like "2,000 more steps to hit 10k" or "1,400 lb more quad
volume to beat last week": Healthbase does the math, the agents just phrase it.
It ships as one static Go binary (`healthbased`) in a distroless container.

> **Status:** early development, all six planned phases are in: steps,
> nutrition, lifting, goals, settings, the REST API, the MCP server and the web
> UI. See the [Roadmap](#roadmap) for ideas beyond them.

## Features

Available now:

- Single static binary, SQLite (pure Go, no CGO), migrations applied on start
- Static bearer tokens with `ingest`, `read` and `admin` scopes
- OpenAPI 3.1 spec generated from the handler types
- `GET /healthz` and a Docker `HEALTHCHECK` that needs no shell or curl
- Structured JSON logs that never contain tokens; raw ingest payloads (including
  rejected ones) kept 30 days for debugging webhook formats
- Idempotent steps ingest from any source (`total` or `delta` mode), with the
  day's value taken as the max across sources or from a priority list
- Goals with history: `min`, `max`, `range` and `beat_previous`, each applying
  from an `effective_from` date, with per-muscle lifting goals; every goal and
  settings change is recorded with who made it
- `GET /v1/status/today`: goal, current, remaining or headroom, time left and
  the pace needed, computed in your time zone (DST-aware)
- Apple Health steps from an iPhone through an iOS Shortcuts automation
  ([setup guide](docs/ios-shortcut.md))
- Nutrition (kcal, protein, carbs, fat) from any source through an idempotent
  batch ingest, a quick-add endpoint for agents and shortcuts, and an
  importer for OpenNutriTracker's export (JSON or CSV)
- Lifting sets from any source (lb or kg), with exercise names resolved through
  aliases and about 100 common lifts mapped to muscle groups out of the box
- Workouts pulled from a self-hosted [openGym](https://github.com/DuarteSantos8/openGym)
- `GET /v1/lifting/week-delta`: weekly volume per muscle group against last
  week, paced to the same point in the week, with the volume and roughly the
  number of sets still needed to beat it
- [MCP server](#mcp) (Streamable HTTP at `/mcp`) with the same tokens and the
  same code paths as the REST API, so agents get identical numbers
- [Web UI](#web-ui) at `/ui` for goals (with history and the change log),
  settings and exercise mapping, plus a read-only dashboard; works on a phone
  and without JavaScript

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
`healthbased` service on port 8080, or uncomment the `ports` line for local
access. Keep deployment-specific settings such as proxy labels and networks in
`deploy/docker-compose.override.yml`, which is gitignored and picked up
automatically by `make up` and by `docker compose` run from `deploy/`. Copy
[`deploy/docker-compose.override.example.yml`](deploy/docker-compose.override.example.yml)
for a caddy-docker-proxy setup; Traefik labels are in `deploy/docker-compose.yml`.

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

The [web UI](#web-ui) is off until you set a password:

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

Restart, then open `/ui` (for example `https://health.example.com/ui`) and log
in with that password.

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
| `OPENGYM_BASE_URL` | empty | The address openGym is opened at, such as `https://gym.example.com`. Empty disables the adapter. Must be https, except for `localhost` or a container name on the same Docker network. |
| `OPENGYM_TOKEN` | empty | openGym API token (`ogt_…`) with Workouts set to See. Required with `OPENGYM_BASE_URL`. |
| `OPENGYM_SYNC_INTERVAL` | `15m` | openGym pull interval (Go duration, at least `1m`). |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `HEALTHBASE_UID`, `HEALTHBASE_GID` | `1000` | Compose only: the user the container runs as, which must own `deploy/data`. |

Runtime settings (time zone, week start, day end hour, secondary muscle
credit, steps source priority) are stored in the database and changed with
`PUT /v1/settings` or the web UI's Settings page. Every change is recorded in
the change log.

## API

The OpenAPI 3.1 document is served at `/openapi.json` and `/openapi.yaml`
(and as OpenAPI 3.0 at `/openapi-3.0.json` / `/openapi-3.0.yaml` for older
clients). Authenticated endpoints take `Authorization: Bearer <secret>`; a
missing or unknown token gets `401`, a token without the required scope `403`.
Errors use `application/problem+json`, and validation errors list each bad
field with its location (for example `body.source`).

| Endpoint | Scope | Purpose |
| --- | --- | --- |
| `POST /v1/ingest/steps` | ingest | Report a day's steps from one source |
| `GET /v1/status/today` | read | Today's progress, remaining amount and pace needed |
| `GET /v1/steps?from=&to=` | read | Daily steps for a date range (default: last 7 days) |
| `POST /v1/ingest/nutrition` | ingest | Store a batch of foods or meals from one source |
| `POST /v1/nutrition/quick` | ingest | Log something eaten just now |
| `POST /v1/import/opennutritracker[?prune=true]` | ingest | Import an OpenNutriTracker export (multipart field `file`) |
| `DELETE /v1/nutrition/{id}` | ingest | Delete a nutrition entry, such as a mistaken quick add |
| `GET /v1/nutrition?from=&to=&group=day\|entry` | read | Daily nutrition totals for a date range, optionally with entries |
| `POST /v1/ingest/sets` | ingest | Store a batch of lifting sets from one source |
| `GET /v1/lifting/week-delta?week=current\|previous\|YYYY-MM-DD` | read | Weekly volume per muscle group against last week |
| `GET /v1/sets?from=&to=&exercise=` | read | Lifting sets for a date range, optionally for one exercise |
| `GET /v1/exercises`, `GET /v1/exercises/unmapped` | read | Exercises with their muscles; those without muscles |
| `PUT /v1/exercises/{id}/muscles` | admin | Set an exercise's primary and secondary muscle groups |
| `GET /v1/exercises/{id}` | read | One exercise with its aliases and muscles |
| `POST /v1/exercises/{id}/aliases` | admin | Add another name for an exercise |
| `DELETE /v1/exercises/{id}/aliases?alias=` | admin | Remove one of an exercise's names |
| `GET /v1/sync` | read | When each pull adapter (openGym) last ran, and its last error |
| `GET /v1/goals[?history=true]` | read | Goals in force today, optionally every goal ever set |
| `PUT /v1/goals` | admin | Set a goal from a date onwards |
| `DELETE /v1/goals?metric=&muscle=&effective_from=` | admin | Remove a goal from a date onwards |
| `GET /v1/settings`, `PUT /v1/settings` | admin | Time zone, week start, day end hour, source priority |
| `GET /v1/changes?limit=` | read | Latest changes to goals, settings and exercises, with who made them |
| `GET /healthz`, `GET /v1/about` | none | Health check; version and source code link |
| `POST /mcp` | per tool | MCP server for AI agents; see [MCP](#mcp) |

The examples below assume the port is published on `localhost:8080` and the
tokens are in `$INGEST`, `$READ` and `$ADMIN`.

### Steps

```sh
curl -s -X POST localhost:8080/v1/ingest/steps \
  -H "Authorization: Bearer $INGEST" -H "Content-Type: application/json" \
  -d '{"steps": 7350, "source": "apple_health"}'
# {"date":"2026-12-03","source":"apple_health","mode":"total","source_steps":7350,"day_steps":7350,"duplicate":false}
```

- `date` (`YYYY-MM-DD`) defaults to today in the configured time zone.
- `mode: "total"` (the default) sets the source's count for the day. Sending
  the same total again changes nothing, and a lower total replaces a higher one,
  so send the device's running total whenever it changes.
- `mode: "delta"` adds `steps` to the source's count. Give each delta a unique
  `external_id` (for example the sample's start time). A re-sent delta with the
  same `external_id` is ignored; without one, two deltas with the same source,
  date and step count are treated as the same request.
- The day's effective count is the highest across sources, unless the
  `steps_source_priority` setting lists sources to prefer.

To send Apple Health steps from an iPhone, follow
[docs/ios-shortcut.md](docs/ios-shortcut.md). It sets up an iOS Shortcuts
automation that posts the day's total a few times a day; no extra app is
needed. Each run sends the same body as the curl example above:
`{"steps": <today's total>, "source": "apple_health", "mode": "total"}`.

### Nutrition

Energy is in kcal, and protein, carbs and fat in grams. Each entry needs at
least one of `calories`, `protein_g`, `carbs_g` or `fat_g`; values a source
doesn't report are stored as unknown and count as 0 in totals.

```sh
# Something eaten just now; returns the entry and the day's new totals.
curl -s -X POST localhost:8080/v1/nutrition/quick \
  -H "Authorization: Bearer $INGEST" -H "Content-Type: application/json" \
  -d '{"name": "Protein shake", "calories": 160, "protein_g": 30}'

# A batch from another app or script.
curl -s -X POST localhost:8080/v1/ingest/nutrition \
  -H "Authorization: Bearer $INGEST" -H "Content-Type: application/json" \
  -d '{"source": "my_script", "entries": [
        {"external_id": "2026-12-03-lunch", "logged_at": "2026-12-03T12:30:00-06:00",
         "name": "Chicken bowl", "meal": "lunch", "calories": 650, "protein_g": 45},
        {"date": "2026-12-02", "name": "Pizza", "calories": 900}]}'

# Daily totals for the last 7 days, or each day's entries too.
curl -s "localhost:8080/v1/nutrition" -H "Authorization: Bearer $READ"
curl -s "localhost:8080/v1/nutrition?from=2026-12-01&to=2026-12-03&group=entry" -H "Authorization: Bearer $READ"

# Delete an entry by the id returned above.
curl -s -X DELETE localhost:8080/v1/nutrition/42 -H "Authorization: Bearer $INGEST"
```

- Re-sending is safe. An entry with an `external_id` updates the stored entry
  with that id; without one, an entry identical to a stored one (same day,
  minute, name, meal and values) is ignored. For quick adds, give an
  `external_id` if your client retries requests more than a minute apart.
- `logged_at` defaults to now. With only `date`, the entry is logged at noon of
  that day. The entry counts towards `date`, or else `logged_at`'s day in the
  configured time zone.

#### OpenNutriTracker

In [OpenNutriTracker](https://github.com/simonoppowa/OpenNutriTracker), export
your data under Settings → Export / Import App Data → Export (JSON is the
app's recommended format; CSV works too), then upload the zip:

```sh
curl -s -X POST localhost:8080/v1/import/opennutritracker \
  -H "Authorization: Bearer $INGEST" -F file=@opennutritracker-export.zip
# {"source":"opennutritracker","format":"json","day_start_offset_minutes":0,"entries":412,
#  "from":"2026-06-01","to":"2026-12-03","inserted":412,"updated":0,"unchanged":0,"deleted":0}
```

- Importing the same export again changes nothing, and entries edited in the
  app since the last import are updated. Upload the latest export whenever you
  like.
- With `?prune=true`, entries imported earlier that the export no longer holds
  (deleted in the app) are removed. Only OpenNutriTracker entries between the
  export's first and last day are affected.
- The diary (`user_intake`) is imported; activities, recipes and the app's own
  goals are not. Calories and macros are computed the way the app computes
  them, from the logged amount and the food's values per 100 g.
- Entries are assigned to days the way the app shows them, including its "day
  starts at" setting. Times in the export have no time zone, so they are read
  in Healthbase's configured time zone.
- An export with any entry that doesn't parse is rejected as a whole, and
  nothing is stored.

### Lifting

A set's volume is reps × weight in lb; warm-ups are stored but add no volume.
Each exercise has primary and secondary muscle groups (chest, back, shoulders,
biceps, triceps, forearms, quads, hamstrings, glutes, calves, abs, traps): a
set counts fully towards its primary muscles and `secondary_muscle_credit`
(default 0.5) of it towards secondary ones.

```sh
# Sets from any app or script; unit is lb (default) or kg.
curl -s -X POST localhost:8080/v1/ingest/sets \
  -H "Authorization: Bearer $INGEST" -H "Content-Type: application/json" \
  -d '{"source": "my_script", "unit": "kg", "sets": [
        {"external_id": "w12-1", "exercise": "Squat", "reps": 5, "weight": 100,
         "performed_at": "2026-12-03T18:00:00-06:00", "session_id": "w12"},
        {"exercise": "Zercher Squat", "reps": 5, "weight": 80, "is_warmup": false}]}'

# This week against last week, per muscle group (week=current, previous or a date).
curl -s localhost:8080/v1/lifting/week-delta -H "Authorization: Bearer $READ"

# Raw sets, optionally for one exercise (by name or alias).
curl -s "localhost:8080/v1/sets?from=2026-11-24&exercise=squat" -H "Authorization: Bearer $READ"
```

One row of `week-delta`, on a Thursday night:

```json
{
  "muscle": "quads",
  "this_week_so_far": 4976,
  "last_week_total": 5952.5,
  "last_week_same_point": 5952.5,
  "ahead_of_last_week": -976.5,
  "needed_to_beat_last_week": 977.5,
  "avg_volume_per_set": 1190.5,
  "approx_sets_needed": 1,
  "goal": {"unit": "lb", "kind": "beat_previous", "goal": 5952.5, "current": 4976, "remaining": 977.5, "met": false, "...": "..."}
}
```

- `last_week_same_point` is last week's volume up to the same weekday and time
  as now, so early in the week you are compared with early last week.
  `needed_to_beat_last_week` is `max(0, last_week_total - this_week_so_far + 1)`.
- `approx_sets_needed` divides that by your average volume per set for the
  muscle over the 4 weeks before this one (sets where it is primary); it is
  `null` with fewer than 3 such sets.
- The first row, `all`, counts every set once in full, including exercises
  without muscles.
- Weeks start on the `week_start` setting (Monday by default) in the configured
  time zone.

Exercise names and aliases match ignoring case and extra spaces. An unknown
name creates an exercise without muscles: its sets count only towards `all`
until you map it.

```sh
curl -s localhost:8080/v1/exercises/unmapped -H "Authorization: Bearer $READ"
# {"exercises":[{"id":106,"name":"Zercher Squat","aliases":[],"sets":1,"last_performed_at":"2026-12-03T07:20:00-06:00"}]}

curl -s -X PUT localhost:8080/v1/exercises/106/muscles \
  -H "Authorization: Bearer $ADMIN" -H "Content-Type: application/json" \
  -d '{"primary": ["quads"], "secondary": ["glutes", "abs"]}'

# Another name for an exercise, for sets sent later under that name.
curl -s -X POST localhost:8080/v1/exercises/106/aliases \
  -H "Authorization: Bearer $ADMIN" -H "Content-Type: application/json" -d '{"alias": "zercher"}'
```

The starting exercises and their muscles are in
[`seed/exercises.json`](seed/exercises.json). Edits there apply on the next
start to exercises without muscles; mappings made through the API are never
overwritten.

#### openGym

Healthbase can pull finished workouts from a self-hosted
[openGym](https://github.com/DuarteSantos8/openGym) server.

1. In openGym, open Settings → Integrations → API tokens and make a token with
   **Workouts** set to **See** (everything else Off). Tokens expire after 7 to
   365 days; make a new one when it does.
2. Set `OPENGYM_BASE_URL` to the address you open openGym at and
   `OPENGYM_TOKEN` to the token, and restart. If both run on the same Docker
   network, `http://<openGym API container name>:3000` works too.

Every `OPENGYM_SYNC_INTERVAL` (default 15 minutes), Healthbase checks the
profile's revision and, when it changed, reads the workouts. `GET /v1/sync`
shows when it last ran and the last error.

- Each openGym workout becomes one session. Edits in openGym update its sets,
  and deleted workouts are removed.
- Only completed rep sets count: each side of a one-arm set and each drop of a
  drop set is its own set, a dumbbell exercise logged per dumbbell counts both
  dumbbells (as openGym's own volume does), and timed, cardio and distance sets
  are left out. Weights in kg are converted to lb.
- Exercise names and muscles come from a copy of openGym's exercise catalogue
  built into Healthbase, or from your own exercises' muscles in openGym. A
  Healthbase exercise that already has muscles (the seed list, or your
  mapping) keeps them.

### Status

```sh
curl -s localhost:8080/v1/status/today -H "Authorization: Bearer $READ"
```

```json
{
  "date": "2026-12-03",
  "timezone": "America/Chicago",
  "now": "2026-12-03T21:09:08.955572584-06:00",
  "day_end_hour": 22,
  "time_left_hours": 0.85,
  "steps": {
    "unit": "steps", "kind": "min", "goal": 10000, "goal_max": null,
    "current": 7350, "remaining": 2650, "headroom": null, "met": false, "over": false
  },
  "steps_source": "apple_health",
  "steps_per_hour_needed": 3127,
  "calories": {
    "unit": "kcal", "kind": "max", "goal": 2200, "goal_max": null,
    "current": 1650, "remaining": null, "headroom": 550, "met": true, "over": false
  },
  "protein": {
    "unit": "g", "kind": "min", "goal": 150, "goal_max": null,
    "current": 112, "remaining": 38, "headroom": null, "met": false, "over": false
  },
  "protein_g_per_hour_needed": 44.8,
  "nutrition_entries": 4,
  "last_nutrition_logged_at": "2026-12-03T18:40:00-06:00"
}
```

`remaining` is 0 once a `min` goal is met; `max` goals report `headroom`
instead, and `range` goals report both. Fields that don't apply are `null`
rather than missing. `steps_per_hour_needed` and `protein_g_per_hour_needed`
are `null` when there is no `min` or `range` goal, or when the day has ended
with something still to go. `last_nutrition_logged_at` helps tell "hasn't
eaten" from "hasn't logged yet".

### Goals and settings

```sh
# 10,000 steps a day from today; earlier days keep their previous goal.
curl -s -X PUT localhost:8080/v1/goals \
  -H "Authorization: Bearer $ADMIN" -H "Content-Type: application/json" \
  -d '{"metric": "steps_daily", "kind": "min", "target": 10000}'

# Scheduled change, and a calorie ceiling.
curl -s -X PUT localhost:8080/v1/goals -H "Authorization: Bearer $ADMIN" \
  -H "Content-Type: application/json" -d '{"metric": "steps_daily", "kind": "min", "target": 12000, "effective_from": "2027-01-01"}'
curl -s -X PUT localhost:8080/v1/goals -H "Authorization: Bearer $ADMIN" \
  -H "Content-Type: application/json" -d '{"metric": "calories_daily", "kind": "max", "target": 2200}'

curl -s "localhost:8080/v1/goals?history=true" -H "Authorization: Bearer $READ"

# Remove the calorie goal from today; earlier days keep it.
curl -s -X DELETE "localhost:8080/v1/goals?metric=calories_daily" -H "Authorization: Bearer $ADMIN"

# Settings: send only what you want to change.
curl -s -X PUT localhost:8080/v1/settings -H "Authorization: Bearer $ADMIN" \
  -H "Content-Type: application/json" -d '{"day_end_hour": 21, "steps_source_priority": ["apple_health"]}'
```

Metrics: `steps_daily` (steps), `calories_daily` (kcal), `protein_g_daily` (g)
and `lifting_volume_weekly` (lb). Kinds: `min`, `max`, `range` (with
`target_max`) and `beat_previous` (lifting only, no target). Setting a goal for
the same metric, muscle and `effective_from` again replaces it.

Removing a goal doesn't delete history: it records that there is no goal from
`effective_from` on, shown in goal history as kind `none`. Goals scheduled
after that date still take effect; to cancel one, remove it on its own date.
Removing a per-muscle lifting goal makes that muscle use the all-muscle goal
again. Removing a goal when none is in force returns `404`.

Every change to goals, settings and exercises is in the change log, with who
made it (`ui`, `api:<token name>` or `mcp:<token name>`) and the value before
and after:

```sh
curl -s "localhost:8080/v1/changes?limit=20" -H "Authorization: Bearer $READ"
```

## MCP

Healthbase is also an [MCP](https://modelcontextprotocol.io) server, at
`/mcp` on the same port, using the Streamable HTTP transport. It is stateless
(no session to keep) and answers with plain JSON. It takes the same
`Authorization: Bearer <secret>` tokens as the REST API, and a token is only
shown the tools its scopes allow. Every tool calls the same service code as the
matching REST endpoint, so the numbers always agree, and changes to goals and
exercise mappings are recorded in the change log as `mcp:<token name>`.

| Tool | Scope | Same as |
| --- | --- | --- |
| `get_status_today` | read | `GET /v1/status/today` |
| `get_lifting_week_delta` | read | `GET /v1/lifting/week-delta` |
| `get_goals` | read | `GET /v1/goals` |
| `query_steps` | read | `GET /v1/steps` |
| `query_nutrition` | read | `GET /v1/nutrition` |
| `query_sets` | read | `GET /v1/sets` |
| `list_unmapped_exercises` | read | `GET /v1/exercises/unmapped` |
| `quick_add_nutrition` | ingest | `POST /v1/nutrition/quick` |
| `set_goal` | admin | `PUT /v1/goals` |
| `clear_goal` | admin | `DELETE /v1/goals` |
| `map_exercise_muscles` | admin | `PUT /v1/exercises/{id}/muscles` |

Tool descriptions are written for the model: what each returns, in which
units, and when to use it. Invalid arguments come back as a tool error naming
the field, such as `invalid arguments (target_max: must be greater than or
equal to target)`, so the agent can correct itself.

### Connecting an agent

Create a token for the agent. A `read` token is enough for nudges; add
`ingest` to let it log food, and `admin` only if it should change goals or
exercise mappings.

```sh
openssl rand -hex 32
# HEALTHBASE_TOKENS=...;agent:read,ingest:<secret>
```

Then give your agent, whichever model or framework it uses, either of these:

- **MCP**: the URL `https://health.example.com/mcp` with the header
  `Authorization: Bearer <secret>`. Many clients take a JSON entry along these
  lines; check your client's documentation for its exact format:

  ```json
  {
    "mcpServers": {
      "healthbase": {
        "type": "http",
        "url": "https://health.example.com/mcp",
        "headers": { "Authorization": "Bearer <secret>" }
      }
    }
  }
  ```

- **OpenAPI**, for agents that call REST APIs from a spec:
  `https://health.example.com/openapi.json` (or `/openapi-3.0.json` for tools
  that don't read OpenAPI 3.1), with the same bearer header.

A system prompt along these lines works well: *"Call get_status_today and
get_lifting_week_delta. Report the computed numbers rather than doing your own
arithmetic, and nudge me about whatever is furthest behind."* The server also
sends similar guidance to clients as its MCP instructions.

### Trying it with curl

```sh
# Which tools this token can call.
curl -s localhost:8080/mcp -H "Authorization: Bearer $READ" \
  -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'

# Call a tool; the result is in result.structuredContent (and as text in result.content).
curl -s localhost:8080/mcp -H "Authorization: Bearer $READ" \
  -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_status_today","arguments":{}}}'
```

A real client sends `initialize` first; the server doesn't require it.

## Web UI

A small admin UI is served at `/ui` (and `/` redirects there) once
`HEALTHBASE_ADMIN_PASSWORD_HASH` and `HEALTHBASE_SESSION_SECRET` are set (see
[Admin password](#admin-password-for-the-web-ui)). It is server-rendered and
works without JavaScript; with it, a vendored copy of
[htmx](https://htmx.org) makes navigation and forms smoother. Nothing loads
from a CDN.

- **Dashboard** (read-only): today's steps, calories and protein against
  their goals, with what's left, the pace needed and when food was last
  logged; this week's lifting volume per muscle group against last week. It
  refreshes every minute.
- **Goals**: set a goal for any metric (and per muscle group for lifting)
  from a start date, edit or remove current goals, the full goal history
  including scheduled changes, and the latest change log entries.
- **Settings**: time zone, week start, day end hour, secondary muscle credit
  and steps source priority.
- **Exercises**: exercises that arrived under unknown names, a searchable
  list of all exercises, and per exercise its primary and secondary muscles
  and aliases.
- **Tokens**: the configured API token names and scopes (never the secrets).

The UI calls the same service functions as the REST API and the MCP tools,
so validation, goal history and the change log behave the same everywhere;
changes made in the UI are logged as `ui`.

Security: one admin password, no user accounts. The session cookie is
signed, `HttpOnly`, `SameSite=Lax` and `Secure` when the request came over
HTTPS (directly or with `X-Forwarded-Proto: https` from your proxy). Every
form carries a CSRF token and cross-site form posts are refused. After 5
failed logins from one address in 15 minutes (50 in total), logins are
refused until the window passes; behind a reverse proxy on a private address,
the client address is taken from `X-Forwarded-For`. A login lasts 7 days;
logging out ends that session, and changing the password ends all of them.
Pages are sent with a strict Content Security Policy and `Cache-Control:
no-store`.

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
- [x] **Phase 2: Steps, goals and status**
  - [x] `POST /v1/ingest/steps` with `total` and `delta` modes, idempotent
  - [x] Raw ingest requests logged, including rejected ones
  - [x] Goals with `effective_from` history, per-muscle overrides, validation
  - [x] Goal removal (`DELETE /v1/goals`) that keeps earlier days' goals
  - [x] `PUT /v1/goals`, `GET /v1/goals`, `GET/PUT /v1/settings`, change log with actor
  - [x] `GET /v1/status/today` (steps), `GET /v1/steps`
  - [x] API responses validated against the generated OpenAPI spec in tests
  - [x] Apple Health steps through an iOS Shortcuts automation ([guide](docs/ios-shortcut.md))
- [x] **Phase 3: Nutrition**
  - [x] `POST /v1/ingest/nutrition`: source-agnostic batch ingest, idempotent by external id or content hash
  - [x] `POST /v1/nutrition/quick` for agents and shortcuts; `DELETE /v1/nutrition/{id}` to undo a mistake
  - [x] OpenNutriTracker import (JSON or CSV export), re-import is a no-op, optional pruning of deleted entries
  - [x] `GET /v1/nutrition` with daily totals or entries
  - [x] Calories and protein in `GET /v1/status/today`, with `protein_g_per_hour_needed`
  - [x] GitHub Actions CI: tests, lint, license check, generated-code check, image build
- [x] **Phase 4: Lifting**
  - [x] Exercises with aliases and primary/secondary muscle groups; seed file of 104 common lifts
  - [x] `POST /v1/ingest/sets` (lb or kg), idempotent; unknown names listed by `GET /v1/exercises/unmapped`
  - [x] `PUT /v1/exercises/{id}/muscles`, `POST /v1/exercises/{id}/aliases`, `GET /v1/exercises`, `GET /v1/sets`
  - [x] `GET /v1/lifting/week-delta` with same-point pacing, needed-to-beat and approximate sets
  - [x] openGym pull adapter with an in-process scheduler; `GET /v1/sync`
- [x] **Phase 5: MCP**
  - [x] MCP server over Streamable HTTP at `/mcp` (official Go SDK), stateless, same bearer tokens
  - [x] 11 tools calling the same service functions as REST, including `clear_goal`; each token sees only the tools its scopes allow
  - [x] Change log actor `mcp:<token name>`; smoke test over Streamable HTTP
  - [x] OpenAPI polish: tag and field descriptions; README agent setup and curl examples
- [x] **Phase 6: Web UI**
  - [x] `/ui` with `html/template` and vendored htmx, embedded in the binary; works without JavaScript and on a phone
  - [x] Login with signed session cookies, CSRF tokens, login rate limiting, strict CSP
  - [x] Dashboard, goals (with history and change log), settings, exercises (muscles and aliases), token list
  - [x] Tests that a goal set in the UI, over REST and over MCP produces identical rows and change log entries
  - [x] `GET /v1/changes`, `GET /v1/exercises/{id}` and `DELETE /v1/exercises/{id}/aliases` so REST can do everything the UI does

### Ideas / help wanted

These are not being built yet. The notes on each source's API or export
situation are unverified and may be stale; check before starting. No GitHub
issues exist for them yet.

- [ ] **Apple Health nutrition bridge**: map dietary energy, protein, carbs
  and fat from Apple Health (`source=apple_health`) into nutrition entries, plus
  a `nutrition_source_priority` setting to reconcile the same meal arriving
  from two routes. Builds on the phase 2 steps automation.
- [ ] **Health Auto Export** adapter: an alternative to the Shortcuts
  automation that syncs in the background and covers more metrics. Needs a
  sample of the app's JSON before an adapter can be written.
- [ ] **MacroFactor**: no public API as far as we know. Likely route: file
  importer for its spreadsheet export, or the Apple Health bridge.
- [ ] **MyFitnessPal**: API appears closed to new developers. Likely route:
  CSV diary export importer, or Apple Health / Health Connect.
- [ ] **Cronometer** CSV export importer `good first issue`: follow the
  OpenNutriTracker importer in `internal/importers/opennutritracker`.
- [ ] **Hevy** export importer, or its API if one is available to individuals.
- [ ] **Strong** CSV export importer `good first issue`: map rows to
  `POST /v1/ingest/sets` like the OpenNutriTracker importer.
- [ ] **FitNotes** CSV export importer `good first issue`.
- [ ] **Health Connect (Android)** as the Android counterpart of the Apple
  Health route.
