-- name: SetSessionShownApps :exec
INSERT INTO session_shown_apps (session_id, shown) VALUES (?, ?)
ON CONFLICT (session_id) DO UPDATE SET shown = excluded.shown, revision = revision + 1;

-- name: ListSessionShownApps :many
SELECT * FROM session_shown_apps WHERE shown <> '[]';
