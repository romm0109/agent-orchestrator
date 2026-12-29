-- +goose Up
-- +goose StatementBegin
CREATE TABLE local_changes (
    session_id  TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    repo        TEXT NOT NULL,
    folder      TEXT NOT NULL,
    head_sha    TEXT NOT NULL,
    tree_sha    TEXT NOT NULL,
    base_sha    TEXT NOT NULL,
    commit_sha  TEXT NOT NULL,
    committed   BOOLEAN NOT NULL,
    branch      TEXT NOT NULL,
    captured_at TIMESTAMP NOT NULL,
    PRIMARY KEY (session_id, repo)
);

CREATE TABLE local_review_progress (
    session_id   TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
    fixes        INTEGER NOT NULL DEFAULT 0,
    granted      BOOLEAN NOT NULL DEFAULT FALSE,
    stuck_at     TIMESTAMP,
    stuck_on     TEXT NOT NULL DEFAULT '',
    approved_on  TEXT NOT NULL DEFAULT '',
    published_on TEXT NOT NULL DEFAULT ''
);

CREATE TRIGGER local_changes_cdc_insert
AFTER INSERT ON local_changes
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, s.id, 'session_updated',
        json_object('id', s.id, 'sessionId', s.id, 'reviewRound', json('true')),
        CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = NEW.session_id;
END;

CREATE TRIGGER local_review_progress_cdc_insert
AFTER INSERT ON local_review_progress
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, s.id, 'session_updated',
        json_object('id', s.id, 'sessionId', s.id, 'reviewRound', json('true')),
        CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = NEW.session_id;
END;

CREATE TRIGGER local_review_progress_cdc_update
AFTER UPDATE ON local_review_progress
WHEN OLD.fixes <> NEW.fixes OR OLD.stuck_on <> NEW.stuck_on OR OLD.approved_on <> NEW.approved_on
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, s.id, 'session_updated',
        json_object('id', s.id, 'sessionId', s.id, 'reviewRound', json('true')),
        CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = NEW.session_id;
END;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE local_review_progress;
DROP TABLE local_changes;
-- +goose StatementEnd
