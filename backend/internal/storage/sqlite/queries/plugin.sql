-- name: ListPlugins :many
SELECT * FROM plugins ORDER BY id;

-- name: GetPlugin :one
SELECT * FROM plugins WHERE id = ?;

-- name: PutPlugin :exec
INSERT INTO plugins (id, enabled, approved_hash, approved_uses, all_projects, project_ids, reload_on_save, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
    enabled = excluded.enabled,
    approved_hash = excluded.approved_hash,
    approved_uses = excluded.approved_uses,
    all_projects = excluded.all_projects,
    project_ids = excluded.project_ids,
    reload_on_save = excluded.reload_on_save,
    updated_at = excluded.updated_at;

-- name: DeletePlugin :exec
DELETE FROM plugins WHERE id = ?;

-- name: DeletePluginValues :exec
DELETE FROM plugin_values WHERE plugin_id = ?;

-- name: GetPluginValue :one
SELECT value FROM plugin_values WHERE plugin_id = ? AND key = ?;

-- name: ListPluginKeys :many
SELECT key FROM plugin_values WHERE plugin_id = ? ORDER BY key;

-- name: PluginValuesSize :one
SELECT CAST(COALESCE(SUM(LENGTH(CAST(key AS BLOB)) + LENGTH(CAST(value AS BLOB))), 0) AS INTEGER) AS size
FROM plugin_values WHERE plugin_id = sqlc.arg(plugin_id) AND key <> sqlc.arg(except_key);

-- name: PutPluginValue :exec
INSERT INTO plugin_values (plugin_id, key, value) VALUES (?, ?, ?)
ON CONFLICT(plugin_id, key) DO UPDATE SET value = excluded.value;

-- name: DeletePluginValue :exec
DELETE FROM plugin_values WHERE plugin_id = ? AND key = ?;
