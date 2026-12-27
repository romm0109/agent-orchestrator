-- +goose Up
-- +goose StatementBegin
CREATE TABLE reviewer_proposal (
    id          TEXT PRIMARY KEY,
    session_id  TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    project_id  TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    change      TEXT NOT NULL CHECK (json_valid(change)),
    state       TEXT NOT NULL CHECK (state IN ('pending', 'approved', 'declined')),
    reviewer_id TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMP NOT NULL,
    answered_at TIMESTAMP
);
CREATE INDEX idx_reviewer_proposal_session ON reviewer_proposal (session_id);
CREATE INDEX idx_reviewer_proposal_project ON reviewer_proposal (project_id);

CREATE TRIGGER reviewer_profile_cdc_insert
AFTER INSERT ON reviewer_profile
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT id, NULL, 'session_updated', json_object('kind', 'reviewers', 'projectId', id), datetime('now')
    FROM projects WHERE archived_at IS NULL AND (NEW.project_id IS NULL OR id = NEW.project_id);
END;

CREATE TRIGGER reviewer_profile_cdc_update
AFTER UPDATE ON reviewer_profile
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT id, NULL, 'session_updated', json_object('kind', 'reviewers', 'projectId', id), datetime('now')
    FROM projects WHERE archived_at IS NULL AND (NEW.project_id IS NULL OR id = NEW.project_id);
END;

CREATE TRIGGER reviewer_profile_cdc_delete
AFTER DELETE ON reviewer_profile
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT id, NULL, 'session_updated', json_object('kind', 'reviewers', 'projectId', id), datetime('now')
    FROM projects WHERE archived_at IS NULL AND (OLD.project_id IS NULL OR id = OLD.project_id);
END;

CREATE TRIGGER project_reviewer_cdc_insert
AFTER INSERT ON project_reviewer
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    VALUES (NEW.project_id, NULL, 'session_updated', json_object('kind', 'reviewers', 'projectId', NEW.project_id), datetime('now'));
END;

CREATE TRIGGER project_reviewer_cdc_update
AFTER UPDATE ON project_reviewer
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    VALUES (NEW.project_id, NULL, 'session_updated', json_object('kind', 'reviewers', 'projectId', NEW.project_id), datetime('now'));
END;

CREATE TRIGGER project_reviewer_cdc_delete
AFTER DELETE ON project_reviewer
WHEN EXISTS (SELECT 1 FROM projects WHERE id = OLD.project_id)
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    VALUES (OLD.project_id, NULL, 'session_updated', json_object('kind', 'reviewers', 'projectId', OLD.project_id), datetime('now'));
END;

CREATE TRIGGER reviewer_proposal_cdc_insert
AFTER INSERT ON reviewer_proposal
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    VALUES (NEW.project_id, NULL, 'session_updated', json_object('kind', 'reviewers', 'projectId', NEW.project_id), datetime('now'));
END;

CREATE TRIGGER reviewer_proposal_cdc_update
AFTER UPDATE ON reviewer_proposal
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    VALUES (NEW.project_id, NULL, 'session_updated', json_object('kind', 'reviewers', 'projectId', NEW.project_id), datetime('now'));
END;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER reviewer_proposal_cdc_update;
DROP TRIGGER reviewer_proposal_cdc_insert;
DROP TRIGGER project_reviewer_cdc_delete;
DROP TRIGGER project_reviewer_cdc_update;
DROP TRIGGER project_reviewer_cdc_insert;
DROP TRIGGER reviewer_profile_cdc_delete;
DROP TRIGGER reviewer_profile_cdc_update;
DROP TRIGGER reviewer_profile_cdc_insert;
DROP TABLE reviewer_proposal;
-- +goose StatementEnd
