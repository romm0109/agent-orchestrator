-- name: SetDockerWait :exec
INSERT INTO docker_wait (session_id, reason, detail, setup, resume, since)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (session_id) DO UPDATE SET
    since = CASE WHEN reason = excluded.reason THEN since ELSE excluded.since END,
    reason = excluded.reason, detail = excluded.detail, setup = excluded.setup, resume = excluded.resume;

-- name: DeleteDockerWait :exec
DELETE FROM docker_wait WHERE session_id = ?;

-- name: GetDockerWait :one
SELECT * FROM docker_wait WHERE session_id = ?;

-- name: ListDockerWaits :many
SELECT w.* FROM docker_wait w
JOIN sessions s ON s.id = w.session_id
WHERE s.is_terminated = 0
ORDER BY w.since, w.session_id;
