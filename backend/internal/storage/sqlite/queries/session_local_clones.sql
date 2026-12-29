-- name: ListSessionLocalClones :many
SELECT * FROM session_local_clones ORDER BY last_used_at DESC, path;

-- name: RecordSessionLocalClone :exec
INSERT INTO session_local_clones (session_id, path, last_used_at) VALUES (?, ?, ?)
ON CONFLICT (session_id, path) DO UPDATE SET last_used_at = excluded.last_used_at;
