-- +goose Up
-- +goose StatementBegin
CREATE TABLE plugin_workflows (
    id         TEXT      PRIMARY KEY,
    plugin_id  TEXT      NOT NULL,
    code_hash  TEXT      NOT NULL,
    session_id TEXT      NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    project_id TEXT      NOT NULL DEFAULT '',
    event      TEXT      NOT NULL,
    data       TEXT      NOT NULL CHECK (json_valid(data)),
    turn_at    TIMESTAMP,
    state      TEXT      NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'passed', 'sent_back', 'failed', 'cancelled')),
    reason     TEXT      NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL,
    retried_at TIMESTAMP,
    ended_at   TIMESTAMP
);
CREATE INDEX idx_plugin_workflows_session ON plugin_workflows (session_id, created_at DESC);
CREATE INDEX idx_plugin_workflows_open ON plugin_workflows (plugin_id) WHERE state = 'open';

CREATE TABLE plugin_workflow_steps (
    workflow_id TEXT      NOT NULL REFERENCES plugin_workflows (id) ON DELETE CASCADE,
    name        TEXT      NOT NULL,
    position    INTEGER   NOT NULL,
    kind        TEXT      NOT NULL,
    state       TEXT      NOT NULL CHECK (state IN ('running', 'waiting', 'done', 'failed', 'stopped')),
    input       TEXT      NOT NULL DEFAULT 'null' CHECK (json_valid(input)),
    result      TEXT      NOT NULL DEFAULT 'null' CHECK (json_valid(result)),
    error       TEXT      NOT NULL DEFAULT '',
    started_at  TIMESTAMP NOT NULL,
    ended_at    TIMESTAMP,
    PRIMARY KEY (workflow_id, name)
);

CREATE TABLE plugin_seen (
    plugin_id  TEXT NOT NULL,
    subject    TEXT NOT NULL,
    value      TEXT NOT NULL,
    session_id TEXT REFERENCES sessions (id) ON DELETE CASCADE,
    PRIMARY KEY (plugin_id, subject)
) WITHOUT ROWID;
CREATE INDEX idx_plugin_seen_session ON plugin_seen (session_id);

CREATE TRIGGER plugin_workflows_cdc_insert
AFTER INSERT ON plugin_workflows
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, s.id, 'session_updated', json_object('id', s.id, 'pluginWorkflowId', NEW.id), CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = NEW.session_id AND s.project_id IS NOT NULL;
END;

CREATE TRIGGER plugin_workflows_cdc_update
AFTER UPDATE OF state ON plugin_workflows
WHEN OLD.state <> NEW.state
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, s.id, 'session_updated', json_object('id', s.id, 'pluginWorkflowId', NEW.id), CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = NEW.session_id AND s.project_id IS NOT NULL;
END;

CREATE TRIGGER plugin_workflow_steps_cdc_insert
AFTER INSERT ON plugin_workflow_steps
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, s.id, 'session_updated', json_object('id', s.id, 'pluginWorkflowId', NEW.workflow_id), CURRENT_TIMESTAMP
    FROM plugin_workflows w JOIN sessions s ON s.id = w.session_id WHERE w.id = NEW.workflow_id AND s.project_id IS NOT NULL;
END;

CREATE TRIGGER plugin_workflow_steps_cdc_update
AFTER UPDATE OF state ON plugin_workflow_steps
WHEN OLD.state <> NEW.state
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, s.id, 'session_updated', json_object('id', s.id, 'pluginWorkflowId', NEW.workflow_id), CURRENT_TIMESTAMP
    FROM plugin_workflows w JOIN sessions s ON s.id = w.session_id WHERE w.id = NEW.workflow_id AND s.project_id IS NOT NULL;
END;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE plugin_seen;
DROP TABLE plugin_workflow_steps;
DROP TABLE plugin_workflows;
-- +goose StatementEnd
