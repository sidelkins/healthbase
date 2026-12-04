-- name: SetStepsTotal :exec
INSERT INTO steps_daily (date, source, steps, updated_at)
VALUES (?, ?, ?, ?)
ON CONFLICT (date, source) DO UPDATE SET
    steps = excluded.steps,
    updated_at = excluded.updated_at;

-- name: AddStepsDelta :exec
INSERT INTO steps_daily (date, source, steps, updated_at)
VALUES (?, ?, ?, ?)
ON CONFLICT (date, source) DO UPDATE SET
    steps = steps_daily.steps + excluded.steps,
    updated_at = excluded.updated_at;

-- name: RecordStepsDelta :execrows
INSERT INTO steps_deltas (source, dedupe_key, date, steps, received_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (source, dedupe_key) DO NOTHING;

-- name: ListStepsRange :many
SELECT date, source, steps, updated_at
FROM steps_daily
WHERE date BETWEEN sqlc.arg(from_date) AND sqlc.arg(to_date)
ORDER BY date, source;
