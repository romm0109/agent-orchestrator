-- name: ListPluginWorkerFacts :many
SELECT s.id, s.project_id, s.display_name, s.activity_state, s.activity_last_at, t.turn_started_at, t.turn_ended_at
FROM sessions s LEFT JOIN worker_turns t ON t.session_id = s.id
WHERE s.kind = 'worker' AND s.is_terminated = 0 AND s.is_task_preparation = 0 AND s.provision_state = 'ready'
  AND s.requested_output <> 'routine';

-- name: ListPluginPRFacts :many
SELECT pr.url, pr.number, pr.title, pr.source_branch, pr.head_sha, pr.ci_state, pr.is_merged, pr.is_closed,
       s.id AS session_id, s.project_id, s.display_name
FROM pr JOIN sessions s ON s.id = pr.session_id
WHERE s.kind = 'worker' AND s.is_task_preparation = 0 AND s.requested_output <> 'routine'
  AND (s.is_terminated = 0 OR s.updated_at > sqlc.arg(ended_after));

-- name: ListPluginReviewFacts :many
-- The reviewers of each open worker's latest ended round per pull request.
SELECT r.id, r.pr_url, rr.name, rr.status, CAST(COALESCE(run.body, '') AS TEXT) AS body
FROM review_round r JOIN sessions s ON s.id = r.session_id
JOIN review_round_reviewer rr ON rr.round_id = r.id
LEFT JOIN review_run run ON run.id = rr.run_id
WHERE s.kind = 'worker' AND s.is_terminated = 0
  AND r.id = (SELECT latest.id FROM review_round latest
              WHERE latest.session_id = r.session_id AND latest.pr_url = r.pr_url AND latest.status = 'ended'
                AND EXISTS (SELECT 1 FROM review_round_reviewer reviewer WHERE reviewer.round_id = latest.id)
              ORDER BY latest.ended_at DESC, latest.id DESC LIMIT 1)
ORDER BY r.id, rr.queued_at, rr.id;

-- name: ListPluginSeen :many
SELECT subject, value FROM plugin_seen WHERE plugin_id = ?;

-- name: PutPluginSeen :exec
INSERT INTO plugin_seen (plugin_id, subject, value, session_id) VALUES (?, ?, ?, ?)
ON CONFLICT(plugin_id, subject) DO UPDATE SET value = excluded.value, session_id = excluded.session_id;

-- name: DeletePluginSeen :exec
DELETE FROM plugin_seen WHERE plugin_id = ?;

-- name: InsertPluginWorkflow :exec
INSERT INTO plugin_workflows (id, plugin_id, code_hash, session_id, project_id, event, data, turn_at, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: PrunePluginWorkflows :exec
DELETE FROM plugin_workflows WHERE state <> 'open' AND id IN (
    SELECT old.id FROM plugin_workflows old
    WHERE old.plugin_id = sqlc.arg(plugin_id) AND old.session_id = sqlc.arg(session_id)
    ORDER BY old.created_at DESC, old.id DESC LIMIT -1 OFFSET 20
);

-- name: GetPluginWorkflow :one
SELECT * FROM plugin_workflows WHERE id = ?;

-- name: ListOpenPluginWorkflows :many
SELECT * FROM plugin_workflows WHERE state = 'open' ORDER BY created_at, id;

-- name: ListPluginWorkflowsBySession :many
SELECT * FROM plugin_workflows WHERE session_id = ? ORDER BY created_at DESC, id DESC;

-- name: ListPluginStepsBySession :many
SELECT st.* FROM plugin_workflow_steps st JOIN plugin_workflows w ON w.id = st.workflow_id
WHERE w.session_id = ? ORDER BY st.workflow_id, st.position;

-- name: EndPluginWorkflow :execrows
UPDATE plugin_workflows SET state = ?, reason = ?, ended_at = ? WHERE id = ? AND state = 'open';

-- name: StopPluginSteps :exec
UPDATE plugin_workflow_steps SET state = 'stopped', ended_at = ?
WHERE workflow_id = ? AND state IN ('running', 'waiting');

-- name: ReopenPluginWorkflow :execrows
UPDATE plugin_workflows SET state = 'open', reason = '', ended_at = NULL, code_hash = ?, retried_at = ?
WHERE id = ? AND state = 'failed';

-- name: DeleteUnfinishedPluginSteps :exec
DELETE FROM plugin_workflow_steps
WHERE workflow_id = ? AND (state = 'failed' OR (state <> 'done' AND kind NOT IN ('message', 'sendBack', 'startWorker', 'notify')));

-- name: ResumeStoppedPluginSteps :exec
UPDATE plugin_workflow_steps SET state = 'running', ended_at = NULL WHERE workflow_id = ? AND state = 'stopped';

-- name: DeleteRepeatablePluginSteps :exec
DELETE FROM plugin_workflow_steps
WHERE workflow_id = ? AND kind NOT IN ('message', 'sendBack', 'startWorker', 'notify');

-- name: GetPluginStep :one
SELECT * FROM plugin_workflow_steps WHERE workflow_id = ? AND name = ?;

-- name: StartPluginStep :exec
INSERT INTO plugin_workflow_steps (workflow_id, name, position, kind, state, input, started_at)
SELECT w.id, sqlc.arg(name), (SELECT COUNT(*) FROM plugin_workflow_steps other WHERE other.workflow_id = w.id),
       sqlc.arg(kind), sqlc.arg(state), sqlc.arg(input), sqlc.arg(started_at)
FROM plugin_workflows w WHERE w.id = sqlc.arg(workflow_id) AND w.state = 'open'
ON CONFLICT(workflow_id, name) DO UPDATE SET started_at = excluded.started_at;

-- name: EndPluginStep :execrows
UPDATE plugin_workflow_steps SET state = ?, result = ?, error = ?, ended_at = ?
WHERE workflow_id = ? AND name = ? AND state IN ('running', 'waiting');

-- name: ListPluginSendBacks :many
SELECT state, ended_at, retried_at FROM plugin_workflows
WHERE plugin_id = ? AND session_id = ? AND event = ? AND state <> 'cancelled' AND id <> sqlc.arg(except_id)
ORDER BY created_at DESC, id DESC LIMIT 20;

-- name: DeletePluginWorkflows :exec
DELETE FROM plugin_workflows WHERE plugin_id = ?;
