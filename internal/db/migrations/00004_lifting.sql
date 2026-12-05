-- SPDX-License-Identifier: AGPL-3.0-or-later

-- +goose Up
-- Exercises are matched by name or alias, compared lowercase with single
-- spaces (name_key). aliases_json is a JSON array of strings.
CREATE TABLE exercises (
    id           INTEGER PRIMARY KEY,
    name         TEXT NOT NULL,
    name_key     TEXT NOT NULL UNIQUE,
    aliases_json TEXT NOT NULL DEFAULT '[]',
    created_at   TEXT NOT NULL
) STRICT;

-- Which muscle groups an exercise trains. A set's volume is credited in full
-- to primary muscles and by the secondary_muscle_credit setting to secondary ones.
CREATE TABLE exercise_muscles (
    exercise_id INTEGER NOT NULL REFERENCES exercises (id) ON DELETE CASCADE,
    muscle      TEXT NOT NULL,
    role        TEXT NOT NULL CHECK (role IN ('primary', 'secondary')),
    PRIMARY KEY (exercise_id, muscle)
) STRICT;

-- One set as performed. weight_lb is the external load in pounds (0 for
-- bodyweight); volume is reps * weight_lb, warm-ups excluded. session_id groups
-- a workout's sets so a source can replace them when the workout is edited.
-- dedupe_key is "id:<external_id>" or "hash:<sha256 of the set's content>".
CREATE TABLE sets (
    id           INTEGER PRIMARY KEY,
    performed_at TEXT NOT NULL,
    local_date   TEXT NOT NULL,
    exercise_id  INTEGER NOT NULL REFERENCES exercises (id),
    reps         INTEGER NOT NULL CHECK (reps >= 0),
    weight_lb    REAL NOT NULL CHECK (weight_lb >= 0),
    is_warmup    INTEGER NOT NULL DEFAULT 0 CHECK (is_warmup IN (0, 1)),
    source       TEXT NOT NULL,
    external_id  TEXT,
    session_id   TEXT,
    dedupe_key   TEXT NOT NULL,
    created_at   TEXT NOT NULL,
    UNIQUE (source, dedupe_key)
) STRICT;
CREATE INDEX sets_performed_at ON sets (performed_at);
CREATE INDEX sets_local_date ON sets (local_date);
CREATE INDEX sets_session ON sets (source, session_id);

-- +goose Down
DROP TABLE sets;
DROP TABLE exercise_muscles;
DROP TABLE exercises;
