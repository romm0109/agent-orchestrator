-- +goose Up
-- +goose StatementBegin
CREATE TABLE session_local_clones (
    session_id   TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    path         TEXT NOT NULL,
    last_used_at TIMESTAMP NOT NULL,
    PRIMARY KEY (session_id, path)
);

CREATE TRIGGER session_local_clones_cdc_insert
AFTER INSERT ON session_local_clones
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

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER session_local_clones_cdc_insert;
DROP TABLE session_local_clones;
-- +goose StatementEnd
