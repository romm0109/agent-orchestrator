-- name: ListLocalServices :many
SELECT * FROM local_services ORDER BY created_at, id;

-- name: InsertLocalService :exec
INSERT INTO local_services (id, project_id, name, config, asked_by, created_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: UpdateLocalService :execrows
UPDATE local_services SET name = ?, config = ?, asked_by = ? WHERE id = ?;

-- name: DeleteLocalService :exec
DELETE FROM local_services WHERE id = ?;

-- name: GetLocalServiceFolder :one
SELECT state FROM local_service_folders WHERE folder = ?;

-- name: PutLocalServiceFolder :exec
INSERT INTO local_service_folders (folder, state) VALUES (?, ?)
ON CONFLICT (folder) DO UPDATE SET state = excluded.state;
