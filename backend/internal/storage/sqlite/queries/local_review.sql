-- name: ListLocalChanges :many
SELECT * FROM local_changes WHERE session_id = ? ORDER BY folder, repo;

-- name: DeleteLocalChanges :exec
DELETE FROM local_changes WHERE session_id = ?;

-- name: InsertLocalChange :exec
INSERT INTO local_changes (session_id, repo, folder, head_sha, tree_sha, base_sha, commit_sha, committed, branch, captured_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetLocalReviewProgress :one
SELECT * FROM local_review_progress WHERE session_id = ?;

-- name: PutLocalReviewProgress :exec
INSERT INTO local_review_progress (session_id, fixes, granted, stuck_at, stuck_on, approved_on, published_on) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (session_id) DO UPDATE SET
    fixes = excluded.fixes, granted = excluded.granted, stuck_at = excluded.stuck_at, stuck_on = excluded.stuck_on,
    approved_on = excluded.approved_on, published_on = excluded.published_on;
