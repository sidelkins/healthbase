-- SPDX-License-Identifier: AGPL-3.0-or-later

-- +goose Up
-- Step count per local day and source. The effective value for a day is
-- derived from these rows (max across sources, or steps_source_priority).
CREATE TABLE steps_daily (
    date       TEXT NOT NULL,
    source     TEXT NOT NULL,
    steps      INTEGER NOT NULL CHECK (steps >= 0),
    updated_at TEXT NOT NULL,
    PRIMARY KEY (date, source)
) STRICT;

-- Applied "delta" step ingests, so a re-sent delta is not counted twice.
-- dedupe_key is "id:<external_id>" or "hash:<sha256 of date, steps>".
CREATE TABLE steps_deltas (
    id          INTEGER PRIMARY KEY,
    source      TEXT NOT NULL,
    dedupe_key  TEXT NOT NULL,
    date        TEXT NOT NULL,
    steps       INTEGER NOT NULL,
    received_at TEXT NOT NULL,
    UNIQUE (source, dedupe_key)
) STRICT;

-- Goals apply from effective_from (inclusive) until a later row for the same
-- metric and muscle. muscle is NULL for goals that apply to all muscles.
CREATE TABLE goals (
    id             INTEGER PRIMARY KEY,
    metric         TEXT NOT NULL,
    kind           TEXT NOT NULL,
    target         REAL,
    target_max     REAL,
    muscle         TEXT,
    effective_from TEXT NOT NULL,
    created_at     TEXT NOT NULL
) STRICT;
CREATE UNIQUE INDEX goals_metric_muscle_from ON goals (metric, IFNULL(muscle, ''), effective_from);

-- +goose Down
DROP TABLE goals;
DROP TABLE steps_deltas;
DROP TABLE steps_daily;
