-- name: GetSetting :one
SELECT value FROM settings WHERE name = ?;

-- name: SetSetting :exec
INSERT INTO settings (name, value) VALUES (?, ?)
ON CONFLICT (name) DO UPDATE SET value = excluded.value;

-- name: InsertSettingIfMissing :exec
-- A value once made is never replaced: two starts racing keep the first.
INSERT INTO settings (name, value) VALUES (?, ?)
ON CONFLICT (name) DO NOTHING;
