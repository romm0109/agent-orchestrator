-- +goose Up
CREATE TABLE missions (
    id         TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    title      TEXT NOT NULL,
    details    TEXT NOT NULL DEFAULT '',
    assignee   TEXT NOT NULL CHECK (assignee IN ('agents', 'me')),
    created_by TEXT NOT NULL CHECK (created_by IN ('user', 'orchestrator')),
    reason     TEXT NOT NULL DEFAULT '',
    state      TEXT NOT NULL CHECK (state IN ('suggested', 'todo', 'in_progress', 'done', 'dismissed')),
    position   INTEGER NOT NULL,
    created_at TIMESTAMP NOT NULL,
    updated_at TIMESTAMP NOT NULL,
    done_at    TIMESTAMP
);

CREATE INDEX idx_missions_project ON missions (project_id, position);

CREATE TABLE mission_workers (
    mission_id TEXT NOT NULL REFERENCES missions (id) ON DELETE CASCADE,
    session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    added_at   TIMESTAMP NOT NULL,
    PRIMARY KEY (mission_id, session_id)
);

CREATE INDEX idx_mission_workers_session ON mission_workers (session_id);

-- +goose Down
DROP TABLE mission_workers;
DROP TABLE missions;
