-- name: ListWorkerQuestionScopes :many
SELECT * FROM worker_question_scopes;

-- name: StartWorkerQuestionScope :exec
INSERT INTO worker_question_scopes (scope, since) VALUES (?, ?)
ON CONFLICT (scope) DO NOTHING;

-- name: StopWorkerQuestionScope :exec
DELETE FROM worker_question_scopes WHERE scope = ?;

-- name: ListWorkerQuestions :many
SELECT * FROM worker_questions;

-- name: PutWorkerQuestion :exec
INSERT INTO worker_questions (session_id, asked_at, waits, settled_at, reminded_at, notified_at, changes) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (session_id) DO UPDATE SET
    asked_at = excluded.asked_at, waits = excluded.waits, settled_at = excluded.settled_at,
    reminded_at = excluded.reminded_at, notified_at = excluded.notified_at, changes = excluded.changes;

-- name: SkipPullRequest :exec
INSERT INTO worker_questions (session_id, skipped_at) VALUES (?, ?)
ON CONFLICT (session_id) DO UPDATE SET skipped_at = excluded.skipped_at;
