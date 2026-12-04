-- name: ListGoals :many
SELECT id, metric, kind, target, target_max, muscle, effective_from, created_at
FROM goals
ORDER BY metric, IFNULL(muscle, ''), effective_from, created_at, id;

-- name: GetGoalAt :one
SELECT id, metric, kind, target, target_max, muscle, effective_from, created_at
FROM goals
WHERE metric = sqlc.arg(metric) AND muscle IS sqlc.narg(muscle) AND effective_from = sqlc.arg(effective_from);

-- name: InsertGoal :one
INSERT INTO goals (metric, kind, target, target_max, muscle, effective_from, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id, metric, kind, target, target_max, muscle, effective_from, created_at;

-- name: ReplaceGoal :one
UPDATE goals
SET kind = ?, target = ?, target_max = ?, created_at = ?
WHERE id = ?
RETURNING id, metric, kind, target, target_max, muscle, effective_from, created_at;
