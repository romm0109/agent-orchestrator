-- +goose Up
-- +goose StatementBegin
CREATE TABLE docker_setup (
    project_id  TEXT PRIMARY KEY REFERENCES projects (id) ON DELETE CASCADE,
    approved    TEXT CHECK (approved IS NULL OR json_valid(approved)),
    approved_at TIMESTAMP,
    proposed    TEXT CHECK (proposed IS NULL OR json_valid(proposed)),
    proposed_by TEXT NOT NULL DEFAULT '',
    proposed_at TIMESTAMP,
    tried       TEXT CHECK (tried IS NULL OR json_valid(tried))
);

CREATE TRIGGER docker_setup_forget_removed_project
AFTER UPDATE OF archived_at ON projects
WHEN NEW.archived_at IS NOT NULL AND OLD.archived_at IS NULL
BEGIN
    DELETE FROM docker_setup WHERE project_id = NEW.id;
END;

CREATE TRIGGER docker_setup_cdc_insert
AFTER INSERT ON docker_setup
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    VALUES (NEW.project_id, NULL, 'session_updated', json_object('kind', 'docker_setup', 'projectId', NEW.project_id), datetime('now'));
END;

CREATE TRIGGER docker_setup_cdc_update
AFTER UPDATE ON docker_setup
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    VALUES (NEW.project_id, NULL, 'session_updated', json_object('kind', 'docker_setup', 'projectId', NEW.project_id), datetime('now'));
END;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER docker_setup_cdc_update;
DROP TRIGGER docker_setup_cdc_insert;
DROP TRIGGER docker_setup_forget_removed_project;
DROP TABLE docker_setup;
-- +goose StatementEnd
