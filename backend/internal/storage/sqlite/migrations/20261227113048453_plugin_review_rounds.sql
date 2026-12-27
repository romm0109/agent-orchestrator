-- +goose Up
-- +goose StatementBegin
CREATE TABLE review_round_plugin (
    round_id    TEXT      NOT NULL REFERENCES review_round (id) ON DELETE CASCADE,
    workflow_id TEXT      NOT NULL REFERENCES plugin_workflows (id) ON DELETE CASCADE,
    name        TEXT      NOT NULL,
    target_sha  TEXT      NOT NULL,
    released    BOOLEAN   NOT NULL DEFAULT FALSE,
    joined_at   TIMESTAMP NOT NULL,
    PRIMARY KEY (round_id, workflow_id)
);
CREATE INDEX idx_review_round_plugin_workflow ON review_round_plugin (workflow_id);

CREATE TRIGGER review_round_plugin_cdc_insert
AFTER INSERT ON review_round_plugin
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, s.id, 'session_updated',
        json_object('id', s.id, 'sessionId', s.id, 'reviewRound', json('true')),
        CURRENT_TIMESTAMP
    FROM review_round r JOIN sessions s ON s.id = r.session_id WHERE r.id = NEW.round_id;
END;

CREATE TRIGGER review_round_plugin_cdc_update
AFTER UPDATE ON review_round_plugin
WHEN OLD.released <> NEW.released OR OLD.target_sha <> NEW.target_sha
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, s.id, 'session_updated',
        json_object('id', s.id, 'sessionId', s.id, 'reviewRound', json('true')),
        CURRENT_TIMESTAMP
    FROM review_round r JOIN sessions s ON s.id = r.session_id WHERE r.id = NEW.round_id;
END;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE review_round_plugin;
-- +goose StatementEnd
