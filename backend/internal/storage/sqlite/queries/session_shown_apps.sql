-- name: SetSessionShownApps :exec
INSERT INTO session_shown_apps (session_id, shown) VALUES (?, ?)
ON CONFLICT (session_id) DO UPDATE SET shown = excluded.shown, revision = revision + 1;

-- name: ListSessionShownApps :many
SELECT viewer.session_id, viewer.revision, CAST((
    SELECT json_group_array(live.id) FROM (
        SELECT worker.id FROM json_each(viewer.shown) AS j
        JOIN sessions AS worker ON worker.id = j.value AND worker.is_terminated = 0
        ORDER BY j.key
    ) AS live
) AS TEXT) AS shown
FROM session_shown_apps AS viewer WHERE viewer.shown <> '[]';
