-- name: GetDockerSetup :one
SELECT * FROM docker_setup WHERE project_id = ?;

-- name: ProposeDockerSetup :exec
INSERT INTO docker_setup (project_id, proposed, proposed_by, proposed_at) VALUES (?, ?, ?, ?)
ON CONFLICT (project_id) DO UPDATE SET
    proposed = excluded.proposed, proposed_by = excluded.proposed_by, proposed_at = excluded.proposed_at;

-- name: ApproveDockerSetup :execrows
UPDATE docker_setup
SET approved = proposed, approved_at = ?, proposed = NULL, proposed_by = '', proposed_at = NULL
WHERE project_id = ? AND proposed = sqlc.arg(expected);

-- name: DeclineDockerSetup :execrows
UPDATE docker_setup SET proposed = NULL, proposed_by = '', proposed_at = NULL
WHERE project_id = ? AND proposed = sqlc.arg(expected);

-- name: SaveDockerTry :exec
INSERT INTO docker_setup (project_id, tried) VALUES (?, ?)
ON CONFLICT (project_id) DO UPDATE SET tried = excluded.tried;
