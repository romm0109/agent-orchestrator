-- name: ListMissions :many
SELECT * FROM missions WHERE project_id = ? ORDER BY position, created_at DESC, id;

-- name: ListMissionWorkers :many
SELECT w.mission_id, w.session_id FROM mission_workers w
JOIN missions m ON m.id = w.mission_id
WHERE m.project_id = ? ORDER BY w.added_at, w.session_id;

-- name: InsertMission :exec
INSERT INTO missions (id, project_id, title, details, assignee, created_by, reason, state, position, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateMission :exec
UPDATE missions SET title = ?, details = ?, assignee = ?, state = ?, position = ?, updated_at = ?, done_at = ? WHERE id = ?;

-- name: SetMissionPosition :exec
UPDATE missions SET position = ? WHERE id = ?;

-- name: FinishMission :exec
UPDATE missions SET state = 'done', done_at = ?, updated_at = ? WHERE id = ? AND state = 'in_progress';

-- name: AddMissionWorker :exec
INSERT INTO mission_workers (mission_id, session_id, added_at) VALUES (?, ?, ?)
ON CONFLICT (mission_id, session_id) DO NOTHING;
