-- name: CreatePhotographer :one
INSERT INTO photographers (name, name_key, url) VALUES (?, ?, ?)
RETURNING id;

-- name: GetPhotographer :one
SELECT * FROM photographers WHERE id = ?;

-- name: ListPhotographers :many
SELECT * FROM photographers ORDER BY name_key;

-- name: UpdatePhotographer :execrows
UPDATE photographers SET name = ?, name_key = ?, url = ? WHERE id = ?;

-- name: DeletePhotographer :execrows
DELETE FROM photographers WHERE id = ?;

-- name: GetPhotographerByNameKey :one
SELECT * FROM photographers WHERE name_key = ?;
