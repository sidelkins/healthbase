-- name: ListSettings :many
SELECT key, value, updated_at FROM settings ORDER BY key;

-- name: GetSetting :one
SELECT key, value, updated_at FROM settings WHERE key = ?;

-- name: UpsertSetting :exec
INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at;

-- name: InsertSettingIfMissing :exec
INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
ON CONFLICT (key) DO NOTHING;
