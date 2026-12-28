-- name: InsertWorkerQueueItem :execrows
INSERT INTO worker_queue (session_id, project_id, kind, payload, enqueued_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (session_id) DO NOTHING;

-- name: UpdateWorkerQueueItem :execrows
UPDATE worker_queue SET payload = ?, failed = ? WHERE session_id = ?;

-- name: DeleteWorkerQueueItem :exec
DELETE FROM worker_queue WHERE session_id = ?;

-- name: GetWorkerQueueItem :one
SELECT * FROM worker_queue WHERE session_id = ?;

-- name: ListWorkerQueue :many
SELECT q.* FROM worker_queue q
JOIN sessions s ON s.id = q.session_id
WHERE q.failed = 0 AND s.is_terminated = 0
ORDER BY q.id;

-- name: ListBusyWorkers :many
SELECT s.id FROM sessions s
WHERE s.project_id = ? AND s.kind = 'worker' AND s.is_terminated = 0 AND s.is_task_preparation = 0
  AND (s.activity_state = 'active' OR (s.provision_state = 'provisioning' AND NOT EXISTS (
      SELECT 1 FROM worker_queue q WHERE q.session_id = s.id AND q.kind = 'start' AND q.failed = 0
  )));
