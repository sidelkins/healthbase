-- name: GetNutritionEntryByKey :one
SELECT * FROM nutrition_entries
WHERE source = ? AND dedupe_key = ?;

-- name: InsertNutritionEntry :one
INSERT INTO nutrition_entries (
    logged_at, local_date, name, meal, calories, protein_g, carbs_g, fat_g,
    source, external_id, dedupe_key, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateNutritionEntry :exec
UPDATE nutrition_entries SET
    logged_at = ?, local_date = ?, name = ?, meal = ?,
    calories = ?, protein_g = ?, carbs_g = ?, fat_g = ?, updated_at = ?
WHERE id = ?;

-- name: ListNutritionRange :many
SELECT * FROM nutrition_entries
WHERE local_date BETWEEN sqlc.arg(from_date) AND sqlc.arg(to_date)
ORDER BY local_date, logged_at, id;

-- name: ListNutritionKeys :many
SELECT id, dedupe_key FROM nutrition_entries
WHERE source = sqlc.arg(source)
  AND local_date >= sqlc.arg(from_date)
  AND local_date <= sqlc.arg(to_date);

-- name: DeleteNutritionEntry :execrows
DELETE FROM nutrition_entries WHERE id = ?;
