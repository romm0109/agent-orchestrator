-- name: ListPullRequestReminderProjects :many
SELECT * FROM pull_request_reminder_projects;

-- name: StartPullRequestReminders :exec
INSERT INTO pull_request_reminder_projects (project_id, since) VALUES (?, ?)
ON CONFLICT (project_id) DO NOTHING;

-- name: StopPullRequestReminders :exec
DELETE FROM pull_request_reminder_projects WHERE project_id = ?;

-- name: ListPullRequestReminders :many
SELECT * FROM pull_request_reminders;

-- name: PutPullRequestReminder :exec
INSERT INTO pull_request_reminders (session_id, reminded_at, notified_at, changes) VALUES (?, ?, ?, ?)
ON CONFLICT (session_id) DO UPDATE SET
    reminded_at = excluded.reminded_at, notified_at = excluded.notified_at, changes = excluded.changes;

-- name: SkipPullRequest :exec
INSERT INTO pull_request_reminders (session_id, skipped_at) VALUES (?, ?)
ON CONFLICT (session_id) DO UPDATE SET skipped_at = excluded.skipped_at;
