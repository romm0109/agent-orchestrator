-- +goose Up
-- +goose StatementBegin
CREATE TABLE plugins (
    id             TEXT      PRIMARY KEY,
    enabled        BOOLEAN   NOT NULL DEFAULT FALSE,
    approved_hash  TEXT      NOT NULL DEFAULT '',
    approved_uses  TEXT      NOT NULL DEFAULT '{}' CHECK (json_valid(approved_uses)),
    all_projects   BOOLEAN   NOT NULL DEFAULT FALSE,
    project_ids    TEXT      NOT NULL DEFAULT '[]' CHECK (json_valid(project_ids)),
    reload_on_save BOOLEAN   NOT NULL DEFAULT FALSE,
    updated_at     TIMESTAMP NOT NULL
);

CREATE TABLE plugin_values (
    plugin_id TEXT NOT NULL,
    key       TEXT NOT NULL,
    value     TEXT NOT NULL CHECK (json_valid(value)),
    PRIMARY KEY (plugin_id, key)
) WITHOUT ROWID;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE plugin_values;
DROP TABLE plugins;
-- +goose StatementEnd
