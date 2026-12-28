-- +goose Up
-- +goose StatementBegin
CREATE TABLE docker_wait (
    session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
    reason     TEXT NOT NULL CHECK (reason IN ('docker', 'setup', 'disk', 'memory', 'idle')),
    detail     TEXT NOT NULL DEFAULT '',
    setup      TEXT NOT NULL DEFAULT '',
    resume     TEXT NOT NULL DEFAULT '' CHECK (resume IN ('', 'start', 'continue')),
    since      TIMESTAMP NOT NULL
);

CREATE TRIGGER docker_wait_cdc_insert
AFTER INSERT ON docker_wait
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, s.id, 'session_updated',
        json_object(
            'id', s.id,
            'activity', s.activity_state,
            'isTerminated', json(CASE WHEN s.is_terminated THEN 'true' ELSE 'false' END),
            'terminateOnPrMerge', json(CASE WHEN s.terminate_on_pr_merge THEN 'true' ELSE 'false' END),
            'previewUrl', s.preview_url,
            'previewRevision', s.preview_revision,
            'isPinned', json(CASE WHEN s.is_pinned THEN 'true' ELSE 'false' END),
            'mode', s.session_mode,
            'autoInjectReview', json(CASE WHEN s.auto_inject_review THEN 'true' ELSE 'false' END),
            'autoInjectCI', json(CASE WHEN s.auto_inject_ci THEN 'true' ELSE 'false' END),
            'autoReviewEnabled', json(CASE WHEN s.auto_review_enabled THEN 'true' ELSE 'false' END),
            'provisionState', s.provision_state
        ),
        CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = NEW.session_id;
END;

CREATE TRIGGER docker_wait_cdc_update
AFTER UPDATE ON docker_wait
WHEN OLD.reason <> NEW.reason OR OLD.detail <> NEW.detail
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, s.id, 'session_updated',
        json_object(
            'id', s.id,
            'activity', s.activity_state,
            'isTerminated', json(CASE WHEN s.is_terminated THEN 'true' ELSE 'false' END),
            'terminateOnPrMerge', json(CASE WHEN s.terminate_on_pr_merge THEN 'true' ELSE 'false' END),
            'previewUrl', s.preview_url,
            'previewRevision', s.preview_revision,
            'isPinned', json(CASE WHEN s.is_pinned THEN 'true' ELSE 'false' END),
            'mode', s.session_mode,
            'autoInjectReview', json(CASE WHEN s.auto_inject_review THEN 'true' ELSE 'false' END),
            'autoInjectCI', json(CASE WHEN s.auto_inject_ci THEN 'true' ELSE 'false' END),
            'autoReviewEnabled', json(CASE WHEN s.auto_review_enabled THEN 'true' ELSE 'false' END),
            'provisionState', s.provision_state
        ),
        CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = NEW.session_id;
END;

CREATE TRIGGER docker_wait_cdc_delete
AFTER DELETE ON docker_wait
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, s.id, 'session_updated',
        json_object(
            'id', s.id,
            'activity', s.activity_state,
            'isTerminated', json(CASE WHEN s.is_terminated THEN 'true' ELSE 'false' END),
            'terminateOnPrMerge', json(CASE WHEN s.terminate_on_pr_merge THEN 'true' ELSE 'false' END),
            'previewUrl', s.preview_url,
            'previewRevision', s.preview_revision,
            'isPinned', json(CASE WHEN s.is_pinned THEN 'true' ELSE 'false' END),
            'mode', s.session_mode,
            'autoInjectReview', json(CASE WHEN s.auto_inject_review THEN 'true' ELSE 'false' END),
            'autoInjectCI', json(CASE WHEN s.auto_inject_ci THEN 'true' ELSE 'false' END),
            'autoReviewEnabled', json(CASE WHEN s.auto_review_enabled THEN 'true' ELSE 'false' END),
            'provisionState', s.provision_state
        ),
        CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = OLD.session_id;
END;

CREATE TABLE notifications_next (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    project_id TEXT REFERENCES projects(id) ON DELETE CASCADE,
    pr_url TEXT NOT NULL DEFAULT '',
    type TEXT NOT NULL CHECK (type IN (
        'needs_input', 'ready_to_merge', 'pr_merged', 'pr_closed_unmerged',
        'review_completed', 'review_changes_requested', 'orchestrator_message',
        'turn_finished', 'review_incomplete', 'plugin_question', 'plugin_failed',
        'docker_waiting'
    )),
    title TEXT NOT NULL,
    body TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'unread' CHECK (status IN ('read', 'unread')),
    created_at TIMESTAMP NOT NULL,
    resolved_at TIMESTAMP,
    dismissed_at TIMESTAMP,
    source_key TEXT NOT NULL DEFAULT ''
);

INSERT INTO notifications_next
SELECT id, session_id, project_id, pr_url, type, title, body, status,
       created_at, resolved_at, dismissed_at, source_key
FROM notifications;

DROP TABLE notifications;
ALTER TABLE notifications_next RENAME TO notifications;

CREATE INDEX idx_notifications_status_history
    ON notifications(status, created_at DESC, id DESC);
CREATE INDEX idx_notifications_history
    ON notifications(created_at DESC, id DESC);
CREATE INDEX idx_notifications_unresolved
    ON notifications(resolved_at, created_at DESC, id DESC);
CREATE INDEX idx_notifications_live_history
    ON notifications(created_at DESC, id DESC) WHERE dismissed_at IS NULL;
CREATE UNIQUE INDEX idx_notifications_open_dedupe
    ON notifications(session_id, type, pr_url)
    WHERE source_key = '' AND (status = 'unread' OR resolved_at IS NULL);
CREATE UNIQUE INDEX idx_notifications_source_dedupe
    ON notifications(source_key) WHERE source_key <> '';
CREATE INDEX idx_notifications_session ON notifications(session_id);
CREATE INDEX idx_notifications_project ON notifications (project_id);
CREATE INDEX idx_notifications_pr_url ON notifications (pr_url);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE docker_wait;

DELETE FROM notifications WHERE type = 'docker_waiting';

CREATE TABLE notifications_previous (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    project_id TEXT REFERENCES projects(id) ON DELETE CASCADE,
    pr_url TEXT NOT NULL DEFAULT '',
    type TEXT NOT NULL CHECK (type IN (
        'needs_input', 'ready_to_merge', 'pr_merged', 'pr_closed_unmerged',
        'review_completed', 'review_changes_requested', 'orchestrator_message',
        'turn_finished', 'review_incomplete', 'plugin_question', 'plugin_failed'
    )),
    title TEXT NOT NULL,
    body TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'unread' CHECK (status IN ('read', 'unread')),
    created_at TIMESTAMP NOT NULL,
    resolved_at TIMESTAMP,
    dismissed_at TIMESTAMP,
    source_key TEXT NOT NULL DEFAULT ''
);

INSERT INTO notifications_previous
SELECT id, session_id, project_id, pr_url, type, title, body, status,
       created_at, resolved_at, dismissed_at, source_key
FROM notifications;

DROP TABLE notifications;
ALTER TABLE notifications_previous RENAME TO notifications;

CREATE INDEX idx_notifications_status_history
    ON notifications(status, created_at DESC, id DESC);
CREATE INDEX idx_notifications_history
    ON notifications(created_at DESC, id DESC);
CREATE INDEX idx_notifications_unresolved
    ON notifications(resolved_at, created_at DESC, id DESC);
CREATE INDEX idx_notifications_live_history
    ON notifications(created_at DESC, id DESC) WHERE dismissed_at IS NULL;
CREATE UNIQUE INDEX idx_notifications_open_dedupe
    ON notifications(session_id, type, pr_url)
    WHERE source_key = '' AND (status = 'unread' OR resolved_at IS NULL);
CREATE UNIQUE INDEX idx_notifications_source_dedupe
    ON notifications(source_key) WHERE source_key <> '';
CREATE INDEX idx_notifications_session ON notifications(session_id);
CREATE INDEX idx_notifications_project ON notifications (project_id);
CREATE INDEX idx_notifications_pr_url ON notifications (pr_url);
-- +goose StatementEnd
