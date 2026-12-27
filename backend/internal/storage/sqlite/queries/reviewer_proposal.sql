-- name: InsertReviewerProposal :exec
INSERT INTO reviewer_proposal (id, session_id, project_id, change, state, created_at) VALUES (?, ?, ?, ?, 'pending', ?);

-- name: GetReviewerProposal :one
SELECT * FROM reviewer_proposal WHERE id = ?;

-- name: ListPendingReviewerProposals :many
SELECT * FROM reviewer_proposal WHERE state = 'pending' ORDER BY created_at, id;

-- name: AnswerReviewerProposal :execrows
UPDATE reviewer_proposal SET state = ?, reviewer_id = ?, answered_at = ? WHERE id = ? AND state = sqlc.arg(was);
