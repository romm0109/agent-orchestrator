-- +goose NO TRANSACTION
-- +goose Up
-- +goose StatementBegin
PRAGMA foreign_keys=OFF;
PRAGMA legacy_alter_table=ON;
BEGIN IMMEDIATE;

CREATE TABLE reviewer_profile (
    id                 TEXT PRIMARY KEY,
    project_id         TEXT REFERENCES projects (id) ON DELETE CASCADE,
    name               TEXT NOT NULL CHECK (trim(name) <> ''),
    instructions       TEXT NOT NULL DEFAULT '',
    harness            TEXT NOT NULL,
    model              TEXT NOT NULL DEFAULT '',
    effort             TEXT NOT NULL DEFAULT '',
    capabilities       TEXT NOT NULL DEFAULT '{}',
    time_limit_minutes INTEGER NOT NULL CHECK (time_limit_minutes > 0),
    created_at         TIMESTAMP NOT NULL,
    updated_at         TIMESTAMP NOT NULL
);

CREATE UNIQUE INDEX idx_reviewer_profile_scope_name
    ON reviewer_profile (COALESCE(project_id, ''), lower(name));

CREATE INDEX idx_reviewer_profile_project ON reviewer_profile (project_id);

CREATE TABLE project_reviewer (
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    profile_id TEXT NOT NULL REFERENCES reviewer_profile (id) ON DELETE CASCADE,
    mode       TEXT NOT NULL CHECK (mode IN ('on_demand', 'automatic')),
    PRIMARY KEY (project_id, profile_id)
);

CREATE INDEX idx_project_reviewer_profile ON project_reviewer (profile_id);

CREATE TABLE review_next (
    id                        TEXT PRIMARY KEY,
    session_id                TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    project_id                TEXT NOT NULL REFERENCES projects (id),
    harness                   TEXT NOT NULL,
    pr_url                    TEXT NOT NULL DEFAULT '',
    reviewer_handle_id        TEXT NOT NULL DEFAULT '',
    agent_session_id          TEXT NOT NULL DEFAULT '',
    created_at                TIMESTAMP NOT NULL,
    updated_at                TIMESTAMP NOT NULL,
    reviewer_activity_state   TEXT NOT NULL DEFAULT '',
    reviewer_launch_id        TEXT NOT NULL DEFAULT '',
    interface_mode            TEXT NOT NULL DEFAULT 'tui' CHECK (interface_mode IN ('tui', 'chat')),
    provider_conversation_id  TEXT NOT NULL DEFAULT '',
    controller_generation     TEXT NOT NULL DEFAULT '',
    controller_error          TEXT NOT NULL DEFAULT '',
    is_archived               BOOLEAN NOT NULL DEFAULT FALSE,
    workspace_checkout_run_id TEXT NOT NULL DEFAULT '',
    profile_id                TEXT NOT NULL DEFAULT '',
    UNIQUE (session_id, harness, profile_id)
);

INSERT INTO review_next (
    id, session_id, project_id, harness, pr_url, reviewer_handle_id, agent_session_id,
    created_at, updated_at, reviewer_activity_state, reviewer_launch_id, interface_mode,
    provider_conversation_id, controller_generation, controller_error, is_archived,
    workspace_checkout_run_id
)
SELECT
    id, session_id, project_id, harness, pr_url, reviewer_handle_id, agent_session_id,
    created_at, updated_at, reviewer_activity_state, reviewer_launch_id, interface_mode,
    provider_conversation_id, controller_generation, controller_error, is_archived,
    workspace_checkout_run_id
FROM review;

DROP TABLE review;
ALTER TABLE review_next RENAME TO review;

CREATE INDEX idx_review_chat_active ON review(interface_mode, is_archived, updated_at, id);

CREATE INDEX idx_review_pr_url
    ON review (pr_url);

CREATE INDEX idx_review_project
    ON review (project_id);

CREATE INDEX idx_review_reviewer_handle ON review(reviewer_handle_id) WHERE reviewer_handle_id <> '';

CREATE TRIGGER review_cdc_insert
AFTER INSERT ON review
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, NEW.session_id, 'session_updated',
        json_object(
            'id', NEW.session_id,
            'sessionId', NEW.session_id,
            'reviewId', NEW.id,
            'reviewSurface', json('true'),
            'harness', NEW.harness,
            'reviewerHandleId', NEW.reviewer_handle_id,
            'reviewerActivityState', NEW.reviewer_activity_state,
            'interfaceMode', NEW.interface_mode,
            'isArchived', json(CASE WHEN NEW.is_archived THEN 'true' ELSE 'false' END)
        ),
        CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = NEW.session_id;
END;

CREATE TRIGGER review_cdc_update
AFTER UPDATE OF harness, reviewer_handle_id, reviewer_activity_state, interface_mode, controller_error, is_archived ON review
WHEN OLD.harness <> NEW.harness
    OR OLD.reviewer_handle_id <> NEW.reviewer_handle_id
    OR OLD.reviewer_activity_state <> NEW.reviewer_activity_state
    OR OLD.interface_mode <> NEW.interface_mode
    OR OLD.controller_error <> NEW.controller_error
    OR OLD.is_archived <> NEW.is_archived
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, NEW.session_id, 'session_updated',
        json_object(
            'id', NEW.session_id,
            'sessionId', NEW.session_id,
            'reviewId', NEW.id,
            'reviewSurface', json('true'),
            'harness', NEW.harness,
            'reviewerHandleId', NEW.reviewer_handle_id,
            'reviewerActivityState', NEW.reviewer_activity_state,
            'interfaceMode', NEW.interface_mode,
            'isArchived', json(CASE WHEN NEW.is_archived THEN 'true' ELSE 'false' END)
        ),
        CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = NEW.session_id;
END;

CREATE TRIGGER review_conversation_branch_root_provider_update
AFTER UPDATE OF provider_conversation_id ON review
WHEN OLD.provider_conversation_id = '' AND NEW.provider_conversation_id <> ''
BEGIN
    UPDATE conversation_branches
    SET provider_conversation_id = NEW.provider_conversation_id
    WHERE parent_branch_id IS NULL AND provider_conversation_id = ''
      AND id IN (SELECT active_branch_id FROM conversations WHERE current_review_id = NEW.id);
END;

-- No foreign key: a run keeps its reviewer's name after the profile is deleted.
ALTER TABLE review_run ADD COLUMN profile_id TEXT NOT NULL DEFAULT '';
ALTER TABLE review_run ADD COLUMN reviewer_name TEXT NOT NULL DEFAULT '';
ALTER TABLE review_run ADD COLUMN time_limit_minutes INTEGER NOT NULL DEFAULT 0;

DROP INDEX idx_review_run_session_pr_sha_harness;
CREATE UNIQUE INDEX idx_review_run_session_pr_sha_reviewer
    ON review_run (session_id, pr_url, target_sha, harness, profile_id)
    WHERE target_sha != ''
        AND status IN ('queued', 'launching', 'running', 'cancelling');

COMMIT;
PRAGMA legacy_alter_table=OFF;
PRAGMA foreign_keys=ON;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM review WHERE profile_id <> '';
PRAGMA foreign_keys=OFF;
PRAGMA legacy_alter_table=ON;
BEGIN IMMEDIATE;

DROP INDEX idx_review_run_session_pr_sha_reviewer;
CREATE UNIQUE INDEX idx_review_run_session_pr_sha_harness
    ON review_run (session_id, pr_url, target_sha, harness)
    WHERE target_sha != ''
        AND status IN ('queued', 'launching', 'running', 'cancelling');

ALTER TABLE review_run DROP COLUMN time_limit_minutes;
ALTER TABLE review_run DROP COLUMN reviewer_name;
ALTER TABLE review_run DROP COLUMN profile_id;

CREATE TABLE review_previous (
    id                        TEXT PRIMARY KEY,
    session_id                TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    project_id                TEXT NOT NULL REFERENCES projects (id),
    harness                   TEXT NOT NULL,
    pr_url                    TEXT NOT NULL DEFAULT '',
    reviewer_handle_id        TEXT NOT NULL DEFAULT '',
    agent_session_id          TEXT NOT NULL DEFAULT '',
    created_at                TIMESTAMP NOT NULL,
    updated_at                TIMESTAMP NOT NULL,
    reviewer_activity_state   TEXT NOT NULL DEFAULT '',
    reviewer_launch_id        TEXT NOT NULL DEFAULT '',
    interface_mode            TEXT NOT NULL DEFAULT 'tui' CHECK (interface_mode IN ('tui', 'chat')),
    provider_conversation_id  TEXT NOT NULL DEFAULT '',
    controller_generation     TEXT NOT NULL DEFAULT '',
    controller_error          TEXT NOT NULL DEFAULT '',
    is_archived               BOOLEAN NOT NULL DEFAULT FALSE,
    workspace_checkout_run_id TEXT NOT NULL DEFAULT '',
    UNIQUE (session_id, harness)
);

INSERT INTO review_previous
SELECT
    id, session_id, project_id, harness, pr_url, reviewer_handle_id, agent_session_id,
    created_at, updated_at, reviewer_activity_state, reviewer_launch_id, interface_mode,
    provider_conversation_id, controller_generation, controller_error, is_archived,
    workspace_checkout_run_id
FROM review
WHERE profile_id = '';

DROP TABLE review;
ALTER TABLE review_previous RENAME TO review;

CREATE INDEX idx_review_chat_active ON review(interface_mode, is_archived, updated_at, id);

CREATE INDEX idx_review_pr_url
    ON review (pr_url);

CREATE INDEX idx_review_project
    ON review (project_id);

CREATE INDEX idx_review_reviewer_handle ON review(reviewer_handle_id) WHERE reviewer_handle_id <> '';

CREATE TRIGGER review_cdc_insert
AFTER INSERT ON review
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, NEW.session_id, 'session_updated',
        json_object(
            'id', NEW.session_id,
            'sessionId', NEW.session_id,
            'reviewId', NEW.id,
            'reviewSurface', json('true'),
            'harness', NEW.harness,
            'reviewerHandleId', NEW.reviewer_handle_id,
            'reviewerActivityState', NEW.reviewer_activity_state,
            'interfaceMode', NEW.interface_mode,
            'isArchived', json(CASE WHEN NEW.is_archived THEN 'true' ELSE 'false' END)
        ),
        CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = NEW.session_id;
END;

CREATE TRIGGER review_cdc_update
AFTER UPDATE OF harness, reviewer_handle_id, reviewer_activity_state, interface_mode, controller_error, is_archived ON review
WHEN OLD.harness <> NEW.harness
    OR OLD.reviewer_handle_id <> NEW.reviewer_handle_id
    OR OLD.reviewer_activity_state <> NEW.reviewer_activity_state
    OR OLD.interface_mode <> NEW.interface_mode
    OR OLD.controller_error <> NEW.controller_error
    OR OLD.is_archived <> NEW.is_archived
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT s.project_id, NEW.session_id, 'session_updated',
        json_object(
            'id', NEW.session_id,
            'sessionId', NEW.session_id,
            'reviewId', NEW.id,
            'reviewSurface', json('true'),
            'harness', NEW.harness,
            'reviewerHandleId', NEW.reviewer_handle_id,
            'reviewerActivityState', NEW.reviewer_activity_state,
            'interfaceMode', NEW.interface_mode,
            'isArchived', json(CASE WHEN NEW.is_archived THEN 'true' ELSE 'false' END)
        ),
        CURRENT_TIMESTAMP
    FROM sessions s WHERE s.id = NEW.session_id;
END;

CREATE TRIGGER review_conversation_branch_root_provider_update
AFTER UPDATE OF provider_conversation_id ON review
WHEN OLD.provider_conversation_id = '' AND NEW.provider_conversation_id <> ''
BEGIN
    UPDATE conversation_branches
    SET provider_conversation_id = NEW.provider_conversation_id
    WHERE parent_branch_id IS NULL AND provider_conversation_id = ''
      AND id IN (SELECT active_branch_id FROM conversations WHERE current_review_id = NEW.id);
END;

DROP TABLE project_reviewer;
DROP TABLE reviewer_profile;

COMMIT;
PRAGMA legacy_alter_table=OFF;
PRAGMA foreign_keys=ON;
-- +goose StatementEnd
