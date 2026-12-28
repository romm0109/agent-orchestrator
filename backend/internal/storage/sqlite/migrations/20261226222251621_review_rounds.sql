-- +goose Up
-- +goose StatementBegin
CREATE TABLE review_round (
    id           TEXT PRIMARY KEY,
    session_id   TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    project_id   TEXT REFERENCES projects (id) ON DELETE CASCADE,
    pr_url       TEXT NOT NULL,
    target_sha   TEXT NOT NULL,
    status       TEXT NOT NULL CHECK (status IN ('open', 'ended')),
    started_at   TIMESTAMP NOT NULL,
    ended_at     TIMESTAMP,
    delivered_at TIMESTAMP
);

CREATE INDEX idx_review_round_session ON review_round (session_id, started_at);
CREATE INDEX idx_review_round_project ON review_round (project_id);
CREATE INDEX idx_review_round_undelivered ON review_round (started_at) WHERE delivered_at IS NULL;

CREATE TABLE review_round_reviewer (
    id             TEXT PRIMARY KEY,
    round_id       TEXT NOT NULL REFERENCES review_round (id) ON DELETE CASCADE,
    session_id     TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    pr_url         TEXT NOT NULL,
    profile_id     TEXT NOT NULL DEFAULT '',
    name           TEXT NOT NULL DEFAULT '',
    harness        TEXT NOT NULL DEFAULT '',
    trigger_source TEXT NOT NULL,
    status         TEXT NOT NULL CHECK (status IN (
        'waiting', 'running', 'approved', 'changes_requested', 'failed', 'skipped', 'cancelled'
    )),
    reason         TEXT NOT NULL DEFAULT '',
    detail         TEXT NOT NULL DEFAULT '',
    target_sha     TEXT NOT NULL,
    run_id         TEXT NOT NULL DEFAULT '',
    retries        INTEGER NOT NULL DEFAULT 0,
    retry_at       TIMESTAMP,
    request        TEXT NOT NULL DEFAULT '{}',
    queued_at      TIMESTAMP NOT NULL,
    started_at     TIMESTAMP,
    ended_at       TIMESTAMP
);

CREATE INDEX idx_review_round_reviewer_round ON review_round_reviewer (round_id, queued_at);
CREATE INDEX idx_review_round_reviewer_session ON review_round_reviewer (session_id);

CREATE TABLE review_held_feedback (
    session_id TEXT PRIMARY KEY REFERENCES sessions (id) ON DELETE CASCADE,
    items      TEXT NOT NULL,
    updated_at TIMESTAMP NOT NULL
);

CREATE TRIGGER review_round_cdc_insert
AFTER INSERT ON review_round
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, NEW.session_id, 'session_updated',
        json_object('id', NEW.session_id, 'sessionId', NEW.session_id, 'reviewRound', json('true')),
        CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = NEW.session_id;
END;

CREATE TRIGGER review_round_cdc_update
AFTER UPDATE ON review_round
WHEN OLD.status <> NEW.status OR OLD.target_sha <> NEW.target_sha OR OLD.delivered_at IS NOT NEW.delivered_at
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, NEW.session_id, 'session_updated',
        json_object('id', NEW.session_id, 'sessionId', NEW.session_id, 'reviewRound', json('true')),
        CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = NEW.session_id;
END;

CREATE TRIGGER review_round_reviewer_cdc_insert
AFTER INSERT ON review_round_reviewer
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, NEW.session_id, 'session_updated',
        json_object('id', NEW.session_id, 'sessionId', NEW.session_id, 'reviewRound', json('true')),
        CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = NEW.session_id;
END;

CREATE TRIGGER review_round_reviewer_cdc_update
AFTER UPDATE ON review_round_reviewer
WHEN OLD.status <> NEW.status OR OLD.run_id <> NEW.run_id OR OLD.retry_at IS NOT NEW.retry_at
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, NEW.session_id, 'session_updated',
        json_object('id', NEW.session_id, 'sessionId', NEW.session_id, 'reviewRound', json('true')),
        CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = NEW.session_id;
END;

CREATE TABLE notifications_next (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    project_id TEXT REFERENCES projects(id) ON DELETE CASCADE,
    pr_url TEXT NOT NULL DEFAULT '',
    type TEXT NOT NULL CHECK (type IN (
        'needs_input', 'ready_to_merge', 'pr_merged', 'pr_closed_unmerged',
        'review_completed', 'review_changes_requested', 'orchestrator_message',
        'turn_finished', 'review_incomplete'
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
DROP TABLE review_held_feedback;
DROP TABLE review_round_reviewer;
DROP TABLE review_round;

DELETE FROM notifications WHERE type = 'review_incomplete';

CREATE TABLE notifications_previous (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    project_id TEXT REFERENCES projects(id) ON DELETE CASCADE,
    pr_url TEXT NOT NULL DEFAULT '',
    type TEXT NOT NULL CHECK (type IN (
        'needs_input', 'ready_to_merge', 'pr_merged', 'pr_closed_unmerged',
        'review_completed', 'review_changes_requested', 'orchestrator_message',
        'turn_finished'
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
