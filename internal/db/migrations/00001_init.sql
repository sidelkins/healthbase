-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Infrastructure tables. Domain tables (steps, goals, nutrition, lifting) are
-- added by the migrations of the phases that use them.
--
-- Conventions: instants are TEXT in UTC, formatted 2006-01-02T15:04:05.000000Z
-- so they sort lexically; local calendar dates are TEXT YYYY-MM-DD.

-- +goose Up
CREATE TABLE settings (
    key        TEXT PRIMARY KEY NOT NULL,
    value      TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;

-- Raw ingest payloads, kept for 30 days to debug webhook formats.
CREATE TABLE ingest_log (
    id           INTEGER PRIMARY KEY,
    source       TEXT NOT NULL,
    endpoint     TEXT NOT NULL,
    received_at  TEXT NOT NULL,
    content_type TEXT NOT NULL DEFAULT '',
    payload      BLOB NOT NULL,
    result       TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX ingest_log_received_at ON ingest_log (received_at);

-- Audit trail of goal and settings changes.
-- actor is 'ui', 'api:<token name>' or 'mcp:<token name>'.
CREATE TABLE change_log (
    id          INTEGER PRIMARY KEY,
    changed_at  TEXT NOT NULL,
    actor       TEXT NOT NULL,
    entity      TEXT NOT NULL,
    entity_key  TEXT NOT NULL DEFAULT '',
    before_json TEXT,
    after_json  TEXT
) STRICT;
CREATE INDEX change_log_changed_at ON change_log (changed_at);

-- Last run of each pull adapter.
CREATE TABLE sync_state (
    adapter         TEXT PRIMARY KEY NOT NULL,
    last_attempt_at TEXT,
    last_success_at TEXT,
    last_error_at   TEXT,
    last_error      TEXT NOT NULL DEFAULT '',
    cursor          TEXT NOT NULL DEFAULT ''
) STRICT;

-- +goose Down
DROP TABLE sync_state;
DROP TABLE change_log;
DROP TABLE ingest_log;
DROP TABLE settings;
