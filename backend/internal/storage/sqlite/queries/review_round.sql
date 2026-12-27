-- name: SaveReviewRound :exec
INSERT INTO review_round (id, session_id, project_id, pr_url, target_sha, status, started_at, ended_at, delivered_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET
    target_sha = excluded.target_sha,
    status = excluded.status,
    ended_at = excluded.ended_at,
    delivered_at = COALESCE(review_round.delivered_at, excluded.delivered_at);

-- name: SaveReviewRoundReviewer :exec
INSERT INTO review_round_reviewer (id, round_id, session_id, pr_url, profile_id, name, harness, trigger_source, status, reason, detail, target_sha, run_id, retries, retry_at, request, queued_at, started_at, ended_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET
    name = excluded.name,
    harness = excluded.harness,
    trigger_source = excluded.trigger_source,
    status = excluded.status,
    reason = excluded.reason,
    detail = excluded.detail,
    target_sha = excluded.target_sha,
    run_id = excluded.run_id,
    retries = excluded.retries,
    retry_at = excluded.retry_at,
    request = excluded.request,
    started_at = excluded.started_at,
    ended_at = excluded.ended_at;

-- name: ListUndeliveredReviewRounds :many
SELECT * FROM review_round WHERE delivered_at IS NULL ORDER BY started_at, id;

-- name: ListReviewRoundsBySession :many
SELECT * FROM review_round WHERE session_id = ? ORDER BY started_at, id;

-- name: ListReviewRoundReviewersByRounds :many
SELECT * FROM review_round_reviewer
WHERE round_id IN (SELECT CAST(j.value AS TEXT) FROM json_each(sqlc.arg(round_ids)) AS j)
ORDER BY queued_at, id;

-- name: SaveReviewRoundPlugin :exec
INSERT INTO review_round_plugin (round_id, workflow_id, name, target_sha, released, joined_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (round_id, workflow_id) DO UPDATE SET
    target_sha = excluded.target_sha,
    released = excluded.released,
    joined_at = excluded.joined_at;

-- name: ListReviewRoundPluginsByRounds :many
SELECT p.round_id, p.workflow_id, p.name, p.target_sha, p.released, p.joined_at, w.plugin_id, w.event, w.state, w.reason,
       CAST(COALESCE((SELECT json_extract(st.input, '$.message') FROM plugin_workflow_steps st
                      WHERE st.workflow_id = w.id AND st.kind = 'sendBack' AND st.state = 'done'
                      ORDER BY st.position DESC LIMIT 1), '') AS TEXT) AS message
FROM review_round_plugin p JOIN plugin_workflows w ON w.id = p.workflow_id
WHERE p.round_id IN (SELECT CAST(j.value AS TEXT) FROM json_each(sqlc.arg(round_ids)) AS j)
ORDER BY p.joined_at, p.workflow_id;

-- name: MarkReviewRoundDelivered :exec
UPDATE review_round SET delivered_at = ? WHERE id = ? AND status = 'ended' AND delivered_at IS NULL;

-- name: ListCurrentRoundReviewersBySessions :many
-- Reviewers that still hold a PR's newest commit back: waiting for a start, or
-- ended without a review of it. The newest entry per reviewer decides.
SELECT entry.* FROM review_round_reviewer entry
JOIN pr ON pr.url = entry.pr_url
WHERE entry.session_id IN (SELECT CAST(j.value AS TEXT) FROM json_each(sqlc.arg(session_ids)) AS j)
  AND pr.head_sha != ''
  AND (entry.status IN ('waiting', 'running') OR (entry.status IN ('failed', 'skipped', 'cancelled') AND entry.target_sha = pr.head_sha))
ORDER BY entry.queued_at, entry.id;

-- name: ListCurrentRoundPluginsBySessions :many
-- What each plugin made of a PR's newest commit, oldest first. The newest row
-- per plugin and event decides.
SELECT r.session_id, r.pr_url, w.id, w.plugin_id, w.event, w.state, p.released, p.joined_at
FROM review_round_plugin p
JOIN review_round r ON r.id = p.round_id
JOIN plugin_workflows w ON w.id = p.workflow_id
JOIN pr ON pr.url = r.pr_url
WHERE r.session_id IN (SELECT CAST(j.value AS TEXT) FROM json_each(sqlc.arg(session_ids)) AS j)
  AND pr.head_sha != '' AND (p.target_sha = pr.head_sha OR (w.state = 'open' AND NOT p.released))
ORDER BY p.joined_at, p.workflow_id;

-- name: SaveReviewHeldFeedback :exec
INSERT INTO review_held_feedback (session_id, items, updated_at) VALUES (?, ?, ?)
ON CONFLICT (session_id) DO UPDATE SET items = excluded.items, updated_at = excluded.updated_at;

-- name: DeleteReviewHeldFeedback :exec
DELETE FROM review_held_feedback WHERE session_id = ?;

-- name: GetReviewHeldFeedback :one
SELECT items FROM review_held_feedback WHERE session_id = ?;

-- name: ListActiveReviewersByProject :many
-- Each reviewer working right now, once however many PRs it is reviewing.
SELECT DISTINCT review_run.session_id, review_run.harness, review_run.profile_id
FROM review_run JOIN sessions ON sessions.id = review_run.session_id
WHERE sessions.project_id = ? AND review_run.status IN ('queued', 'launching', 'running', 'cancelling');

-- name: LatestRateLimitedReviewRun :one
SELECT ended_at FROM review_run
WHERE harness = ? AND status = 'failed' AND failure_reason = 'rate_limited' AND ended_at IS NOT NULL
ORDER BY ended_at DESC LIMIT 1;
