-- name: ListExercises :many
SELECT * FROM exercises ORDER BY name_key;

-- name: GetExercise :one
SELECT * FROM exercises WHERE id = ?;

-- name: InsertExercise :one
INSERT INTO exercises (name, name_key, aliases_json, created_at)
VALUES (?, ?, ?, ?)
RETURNING id;

-- name: SetExerciseAliases :exec
UPDATE exercises SET aliases_json = ? WHERE id = ?;

-- name: ListExerciseMuscles :many
SELECT * FROM exercise_muscles ORDER BY exercise_id, role, muscle;

-- name: DeleteExerciseMuscles :exec
DELETE FROM exercise_muscles WHERE exercise_id = ?;

-- name: InsertExerciseMuscle :exec
INSERT INTO exercise_muscles (exercise_id, muscle, role) VALUES (?, ?, ?);

-- name: GetSetByKey :one
SELECT * FROM sets WHERE source = ? AND dedupe_key = ?;

-- name: InsertSet :one
INSERT INTO sets (
    performed_at, local_date, exercise_id, reps, weight_lb, is_warmup,
    source, external_id, session_id, dedupe_key, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateSet :exec
UPDATE sets SET
    performed_at = ?, local_date = ?, exercise_id = ?, reps = ?, weight_lb = ?,
    is_warmup = ?, session_id = ?
WHERE id = ?;

-- name: ListSessionSetKeys :many
SELECT id, dedupe_key FROM sets
WHERE source = sqlc.arg(source) AND session_id = sqlc.arg(session_id);

-- name: ListSourceSessions :many
SELECT DISTINCT session_id FROM sets
WHERE source = sqlc.arg(source) AND session_id IS NOT NULL;

-- name: DeleteSet :exec
DELETE FROM sets WHERE id = ?;

-- name: DeleteSessionSets :execrows
DELETE FROM sets WHERE source = sqlc.arg(source) AND session_id = sqlc.arg(session_id);

-- name: ListSetsPerformedRange :many
SELECT * FROM sets
WHERE performed_at >= sqlc.arg(from_time)
  AND performed_at < sqlc.arg(to_time)
ORDER BY performed_at, id;

-- name: ListSetsDateRange :many
SELECT * FROM sets
WHERE local_date >= sqlc.arg(from_date)
  AND local_date <= sqlc.arg(to_date)
ORDER BY performed_at, id;

-- name: GetSyncState :one
SELECT * FROM sync_state WHERE adapter = ?;

-- name: UpsertSyncAttempt :exec
INSERT INTO sync_state (adapter, last_attempt_at) VALUES (?, ?)
ON CONFLICT (adapter) DO UPDATE SET last_attempt_at = excluded.last_attempt_at;

-- name: RecordSyncSuccess :exec
UPDATE sync_state SET last_success_at = ? WHERE adapter = ?;

-- name: SetSyncCursor :exec
INSERT INTO sync_state (adapter, cursor) VALUES (?, ?)
ON CONFLICT (adapter) DO UPDATE SET cursor = excluded.cursor;

-- name: RecordSyncError :exec
UPDATE sync_state SET last_error_at = ?, last_error = ? WHERE adapter = ?;

-- name: ListSyncStates :many
SELECT * FROM sync_state ORDER BY adapter;

-- name: ExerciseSetStats :many
SELECT exercise_id, COUNT(*) AS set_count, CAST(MAX(performed_at) AS TEXT) AS last_performed_at
FROM sets GROUP BY exercise_id;
