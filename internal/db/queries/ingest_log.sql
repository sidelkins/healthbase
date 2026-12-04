-- name: InsertIngestLog :one
INSERT INTO ingest_log (source, endpoint, received_at, content_type, payload, result)
VALUES (?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: SetIngestLogResult :exec
UPDATE ingest_log SET result = ? WHERE id = ?;

-- name: PruneIngestLog :execrows
DELETE FROM ingest_log WHERE received_at < ?;
