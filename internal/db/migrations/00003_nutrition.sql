-- SPDX-License-Identifier: AGPL-3.0-or-later

-- +goose Up
-- One food or meal as logged. Nutrient columns are NULL when the source did
-- not report the value (summed as 0). local_date is the day the entry counts
-- towards, which for some sources differs from logged_at's calendar day.
-- dedupe_key is "id:<external_id>" or "hash:<sha256 of the entry's content>",
-- so re-sending an entry never stores it twice.
CREATE TABLE nutrition_entries (
    id          INTEGER PRIMARY KEY,
    logged_at   TEXT NOT NULL,
    local_date  TEXT NOT NULL,
    name        TEXT,
    meal        TEXT,
    calories    REAL,
    protein_g   REAL,
    carbs_g     REAL,
    fat_g       REAL,
    source      TEXT NOT NULL,
    external_id TEXT,
    dedupe_key  TEXT NOT NULL,
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL,
    UNIQUE (source, dedupe_key)
) STRICT;
CREATE INDEX nutrition_entries_local_date ON nutrition_entries (local_date, logged_at);

-- +goose Down
DROP TABLE nutrition_entries;
