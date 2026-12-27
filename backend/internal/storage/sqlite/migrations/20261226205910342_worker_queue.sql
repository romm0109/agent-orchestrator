-- +goose Up
-- Work held by a project's worker limit, oldest first by id. A 'start' is a
-- worker that has not launched; a 'message' is automatic input for an idle one.
CREATE TABLE worker_queue (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id TEXT NOT NULL UNIQUE REFERENCES sessions(id) ON DELETE CASCADE,
    project_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('start', 'message')),
    payload TEXT NOT NULL,
    failed INTEGER NOT NULL DEFAULT 0 CHECK (failed IN (0, 1)),
    enqueued_at TIMESTAMP NOT NULL
);

-- +goose StatementBegin
CREATE TRIGGER worker_queue_cdc_insert
AFTER INSERT ON worker_queue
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
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER worker_queue_cdc_delete
AFTER DELETE ON worker_queue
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
-- +goose StatementEnd

-- +goose Down
DROP TABLE worker_queue;
