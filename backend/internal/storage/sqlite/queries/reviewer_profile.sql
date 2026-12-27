-- name: InsertReviewerProfile :exec
INSERT INTO reviewer_profile (id, project_id, name, instructions, harness, model, effort, capabilities, time_limit_minutes, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateReviewerProfile :execrows
UPDATE reviewer_profile SET name = ?, instructions = ?, harness = ?, model = ?, effort = ?, capabilities = ?, time_limit_minutes = ?, updated_at = ?
WHERE id = ?;

-- name: DeleteReviewerProfile :execrows
DELETE FROM reviewer_profile WHERE id = ?;

-- name: GetReviewerProfile :one
SELECT * FROM reviewer_profile WHERE id = ?;

-- name: ListReviewerProfiles :many
SELECT * FROM reviewer_profile ORDER BY lower(name), id;

-- name: ListProjectReviewers :many
SELECT profile_id, mode FROM project_reviewer WHERE project_id = ?;

-- name: SetProjectReviewer :exec
INSERT INTO project_reviewer (project_id, profile_id, mode) VALUES (?, ?, ?)
ON CONFLICT (project_id, profile_id) DO UPDATE SET mode = excluded.mode;

-- name: DeleteProjectReviewer :exec
DELETE FROM project_reviewer WHERE project_id = ? AND profile_id = ?;
