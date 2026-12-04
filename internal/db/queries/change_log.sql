-- name: InsertChangeLog :exec
INSERT INTO change_log (changed_at, actor, entity, entity_key, before_json, after_json)
VALUES (?, ?, ?, ?, ?, ?);

-- name: ListChangeLog :many
SELECT id, changed_at, actor, entity, entity_key, before_json, after_json
FROM change_log
ORDER BY changed_at DESC, id DESC
LIMIT ?;
